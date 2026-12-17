package leaddaemon

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"ataniq/internal/controljournal"
	"ataniq/internal/controljournal/deskevent"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/instanceid"
	"ataniq/internal/leadlock"
	"golang.org/x/sys/unix"
)

const controlPin = "control.pin"

// Sample before taking the daemon lock or opening the registry (both create
// files). Only a fresh managed init has none of these stores. Under the
// daemon lock, exclusive creation below still has to win every name.
func (m *managedDaemon) firstManagedStart() bool {
	for _, path := range []string{leadlock.DaemonPath(m.StateDir), filepath.Join(m.StateDir, RegistryDirName),
		m.cfg.GateDir, m.cfg.ControlDir, filepath.Join(m.StateDir, controlPin)} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}

// managedJournal serializes the journal's durable writes with the independent
// pin in the state root. Hash only the appended bytes. A cut between syncs
// leaves a mismatch and refuses service, even for a canonical shorter file.
type managedJournal struct {
	*controljournal.Journal
	mu           sync.Mutex
	pin, history *os.File
	prefix       string
	issuer       string
	digest       hash.Hash
	size         int64
}

func controlFile(path string, flags int) (*os.File, error) {
	fd, err := unix.Openat2(unix.AT_FDCWD, path, &unix.OpenHow{
		Flags:   uint64(flags | unix.O_CLOEXEC | unix.O_NONBLOCK | unix.O_NOCTTY),
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	if _, err := checkControlFile(f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func checkControlFile(f *os.File) (os.FileInfo, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	st := info.Sys().(*syscall.Stat_t)
	now, err := os.Lstat(f.Name())
	if err != nil || !os.SameFile(now, info) || st.Nlink != 1 || st.Uid != uint32(os.Geteuid()) || info.Mode() != 0600 {
		return nil, errors.New("unsafe or replaced control file")
	}
	return info, nil
}

func (m *managedDaemon) openJournal() (_ *managedJournal, err error) {
	if filepath.Dir(m.cfg.ControlDir) != m.StateDir || filepath.Dir(m.cfg.GateDir) != m.StateDir {
		return nil, errors.New("control and gate must be direct children of the state folder")
	}
	root, err := instanceid.OpenRoot(m.StateDir, false)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	j := &managedJournal{digest: sha256.New()}
	defer func() {
		if err != nil {
			j.Close()
		}
	}()
	pin := filepath.Join(m.StateDir, controlPin)
	dir := m.cfg.ControlDir
	opts := controljournal.Options{Now: m.Clock.Now, Rand: m.cfg.Rand}
	if m.freshControl {
		j.pin, err = os.OpenFile(pin, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return nil, err
		}
		if err = root.Sync(); err != nil {
			return nil, err
		}
		for _, path := range []string{dir, m.cfg.GateDir} {
			if err = os.Mkdir(path, 0700); err != nil {
				return nil, err
			}
		}
		if err = root.Sync(); err != nil {
			return nil, err
		}
		j.Journal, err = controljournal.Create(dir, opts)
	} else {
		j.pin, err = controlFile(pin, unix.O_RDWR)
		if err != nil {
			return nil, fmt.Errorf("damaged or partial managed state: control pin: %w", err)
		}
	}
	if err != nil {
		return nil, err
	}
	for _, path := range []string{dir, m.cfg.GateDir} {
		d, e := instanceid.OpenRoot(path, false)
		if e != nil {
			return nil, e
		}
		d.Close()
	}
	// Open can remove a leftover publication link. An interrupted
	// publication is never an established managed store.
	if _, e := os.Lstat(filepath.Join(dir, controljournal.FileName+".tmp")); !errors.Is(e, os.ErrNotExist) {
		return nil, errors.New("cannot exclude partial control journal publication")
	}
	j.history, err = controlFile(filepath.Join(dir, controljournal.FileName), unix.O_RDONLY)
	if err != nil {
		return nil, err
	}
	info, err := checkControlFile(j.history)
	if err != nil {
		return nil, err
	}
	st := info.Sys().(*syscall.Stat_t)
	var id string
	var run, keyAdd bool
	err = controljournal.Replay(io.TeeReader(j.history, j.digest), func(r controljournal.Record) error {
		switch r.Kind {
		case controljournal.KindHeader:
			if r.Format != controljournal.Format {
				return errors.New("legacy control journal")
			}
			id = r.JournalID
		case controljournal.KindRun:
			run = true
		case controljournal.KindKeyAdd:
			keyAdd = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !run {
		return nil, errors.New("missing initial control run")
	}
	if err = checkKeyAddMarker(dir, keyAdd); err != nil {
		return nil, err
	}
	j.size = info.Size()
	j.issuer = m.cfg.Instance.Authority
	j.prefix = fmt.Sprintf("v1 %s %s %d %s ", m.cfg.Instance.Authority, m.cfg.Instance.Incarnation, st.Ino, id)
	if !m.freshControl {
		if err = j.verifyPin(); err != nil {
			return nil, err
		}
		j.Journal, err = controljournal.Open(dir, opts)
		if err != nil {
			return nil, err
		}
		// Only this open's run line may have appeared since verification.
		line, e := io.ReadAll(io.NewSectionReader(j.history, j.size, controljournal.DefaultMaxLine+1))
		if e != nil {
			return nil, e
		}
		rec, e := controljournal.Decode(line)
		if e != nil || rec.Kind != controljournal.KindRun || rec.RunID != j.Info().RunID {
			return nil, errors.New("unexpected change while opening control journal")
		}
	}
	if got := j.Info(); got.JournalID != id || got.RecoveredBytes != 0 {
		return nil, errors.New("control journal changed during open")
	}
	if err = j.checkpoint(); err != nil {
		return nil, err
	}
	return j, nil
}

func checkKeyAddMarker(dir string, used bool) error {
	f, err := controlFile(filepath.Join(dir, "key-add.used"), unix.O_RDONLY)
	if !used && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !used || info.Size() != 0 {
		return errors.New("inconsistent key-add marker")
	}
	return nil
}

func (j *managedJournal) value() string {
	return fmt.Sprintf("%s%x\n", j.prefix, j.digest.Sum(nil))
}

func (j *managedJournal) verifyPin() error {
	want := j.value()
	buf := make([]byte, len(want))
	info, err := checkControlFile(j.pin)
	if err != nil {
		return err
	}
	if _, err := j.pin.ReadAt(buf, 0); err != nil || info.Size() != int64(len(buf)) || string(buf) != want {
		return errors.New("control journal does not match its pin")
	}
	return nil
}

func (j *managedJournal) checkpoint() error {
	info, err := checkControlFile(j.history)
	if err != nil {
		return err
	}
	if info.Size() < j.size || info.Size() > controljournal.DefaultMaxSize {
		return errors.New("invalid control journal size")
	}
	if _, err := io.CopyN(j.digest, j.history, info.Size()-j.size); err != nil {
		return err
	}
	j.size = info.Size()
	if _, err := checkControlFile(j.pin); err != nil {
		return err
	}
	if _, err := j.pin.WriteAt([]byte(j.value()), 0); err != nil {
		return err
	}
	return j.pin.Sync()
}

func (j *managedJournal) commit(write func() error) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.pin == nil {
		return controljournal.ErrClosed
	}
	if err := j.verifyPin(); err != nil {
		j.Break()
		return err
	}
	if err := write(); err != nil {
		return err
	}
	if err := j.checkpoint(); err != nil {
		j.Break()
		return err
	}
	return nil
}

func (j *managedJournal) Event(r controljournal.Record) error {
	return j.commit(func() error { return j.Journal.Event(r) })
}

func (j *managedJournal) appendDeskEvent(e deskcontrol.Event) error {
	return j.commit(func() error {
		// Revocations take effect even if the journal is broken. Invalidate
		// the pin first. Only a successful append can make it valid again.
		if e.Kind == deskcontrol.EventLocked || e.Kind == deskcontrol.EventBrakeOff {
			if _, err := j.pin.WriteAt([]byte{'!'}, 0); err != nil {
				j.Break()
				return err
			}
			if err := j.pin.Sync(); err != nil {
				j.Break()
				return err
			}
		}
		return deskevent.Appender(j.Journal, nil)(e)
	})
}

// recoverDesk is called once, before publishing any writer or listener.
func (j *managedJournal) recoverDesk(visit func(deskcontrol.Restriction) error) error {
	sum := sha256.New()
	src := io.TeeReader(io.NewSectionReader(j.history, 0, j.size), sum)
	if err := deskevent.Recover(src, j.issuer, visit); err != nil {
		return err
	}
	if !bytes.Equal(sum.Sum(nil), j.digest.Sum(nil)) {
		return errors.New("control journal changed during desk recovery")
	}
	return j.verifyPin()
}

func (j *managedJournal) AppendAdmitted(r deskcontrol.AdmittedRecord) error {
	return j.commit(func() error { return deskevent.Admissions(j.Journal).AppendAdmitted(r) })
}

func (j *managedJournal) Admitted(a controljournal.Admitted) error {
	return j.commit(func() error { return j.Journal.Admitted(a) })
}

func (j *managedJournal) Outcome(o controljournal.Outcome) error {
	return j.commit(func() error { return j.Journal.Outcome(o) })
}

func (j *managedJournal) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	var err error
	if j.Journal != nil {
		err = j.Journal.Close()
	}
	for _, f := range []*os.File{j.history, j.pin} {
		if f != nil {
			err = errors.Join(err, f.Close())
		}
	}
	j.history, j.pin = nil, nil
	return err
}
