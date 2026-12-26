package leaddaemon

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"ataniq/internal/controljournal"
	"ataniq/internal/controljournal/deskevent"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/instanceid"
	"ataniq/internal/leadlock"
	"golang.org/x/sys/unix"
)

const controlPin = "control.pin"
const controlSeal = controlPin + ".tmp"

// InitManagedControl provisions a new managed incarnation. The initializer
// holds the state root and daemon locks and calls this only for an identity
// it just created or explicitly restored, never on a retry with an existing
// identity. A partial publication requires owner review.
func InitManagedControl(root *os.File, binding instanceid.Binding) error {
	return initManagedControl(root, binding, time.Now)
}

func initManagedControl(root *os.File, binding instanceid.Binding, now func() time.Time) error {
	id, err := instanceid.LoadRoot(root)
	if err != nil {
		return err
	}
	state := root.Name()
	info, err := root.Stat()
	if err != nil {
		return err
	}
	if cur, e := os.Lstat(state); e != nil || !os.SameFile(info, cur) || id.Binding != binding {
		return errors.New("managed init: instance changed")
	}
	for _, name := range []string{RegistryDirName, SeatGateDirName, "control", controlPin, controlSeal} {
		if _, err := os.Lstat(filepath.Join(state, name)); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("managed init: cannot establish absence of %s", name)
		}
	}
	j, err := openManagedJournal(state, filepath.Join(state, "control"), filepath.Join(state, SeatGateDirName), binding, controljournal.Options{Now: now, Rand: rand.Reader}, true, "", nil)
	if err != nil {
		return err
	}
	return j.Close()
}

// Never promote the underlying methods. Readers and writers must both
// wait for the independent pin checkpoint under mu.
type managedJournal struct {
	log            *controljournal.Journal
	mu             sync.Mutex
	pin, history   *os.File
	uid            uint32
	prefix, issuer string
	digest         hash.Hash
	size           int64
	lines          uint64
	active         bool
	newest         time.Time
	adds           []controljournal.OpenKeyAdd
	clock          spendClock
	fault          func(string) error // tests only

	// acceptedSeal is the digest of the seal that this open accepted, the
	// one closeSealed gave for the run before. Empty after a refused open
	// and for a new journal. It never changes after the open.
	acceptedSeal string
}

func controlFile(path string, flags int, uid uint32) (*os.File, error) {
	fd, err := unix.Openat2(unix.AT_FDCWD, path, &unix.OpenHow{
		Flags:   uint64(flags | unix.O_CLOEXEC | unix.O_NONBLOCK | unix.O_NOCTTY),
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	if _, err := checkControlFile(f, uid); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func checkControlFile(f *os.File, uid uint32) (os.FileInfo, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	st := info.Sys().(*syscall.Stat_t)
	now, err := os.Lstat(f.Name())
	if err != nil || !os.SameFile(now, info) || st.Nlink != 1 || st.Uid != uid || info.Mode() != 0600 {
		return nil, errors.New("unsafe or replaced control file")
	}
	return info, nil
}

func (m *managedDaemon) openJournal() (*managedJournal, *deskcontrol.Desk, error) {
	boot, err := m.BootID()
	if err != nil {
		return nil, nil, err
	}
	if boot == "" {
		return nil, nil, errors.New("missing boot identity")
	}
	var desk *deskcontrol.Desk
	restore := func(j *managedJournal) error {
		var err error
		desk, err = m.newDesk(j)
		return err
	}
	opts := controljournal.Options{Now: m.Clock.Now, Rand: m.cfg.Rand}
	j, err := openManagedJournal(m.StateDir, m.cfg.ControlDir, m.cfg.GateDir, m.cfg.Instance.Binding, opts, false, boot, restore)
	if err != nil {
		return nil, nil, err
	}
	return j, desk, nil
}

func openManagedJournal(state, dir, gate string, binding instanceid.Binding, opts controljournal.Options, create bool, boot string, restore func(*managedJournal) error) (_ *managedJournal, err error) {
	if dir != filepath.Join(state, "control") || gate != filepath.Join(state, SeatGateDirName) {
		return nil, errors.New("invalid managed control or gate directory")
	}
	root, err := instanceid.OpenRoot(state, false)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	idOnDisk, err := instanceid.LoadRoot(root)
	if err != nil {
		return nil, err
	}
	if idOnDisk.Binding != binding {
		return nil, errors.New("control binding differs from state identity")
	}
	j := &managedJournal{uid: uint32(os.Geteuid())}
	defer func() {
		if err != nil {
			j.release()
		}
	}()
	if create {
		j.pin, err = os.OpenFile(filepath.Join(state, controlPin), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return nil, err
		}
		if err = root.Sync(); err != nil {
			return nil, err
		}
		for _, path := range []string{dir, gate} {
			if err = os.Mkdir(path, 0700); err != nil {
				return nil, err
			}
		}
		if err = root.Sync(); err != nil {
			return nil, err
		}
		j.log, err = controljournal.Create(dir, opts)
		if err != nil {
			return nil, err
		}
	} else {
		j.pin, err = controlFile(filepath.Join(state, controlPin), unix.O_RDWR, j.uid)
		if err != nil {
			return nil, fmt.Errorf("damaged or partial managed state: control pin: %w", err)
		}
	}
	id, _, err := j.inspect(state, binding)
	if err != nil {
		return nil, err
	}
	var accepted string
	if !create {
		// Open appends a run. A refusal during recovery must leave the
		// previous run sealed so a corrected clock can retry it.
		if accepted, err = j.recoverSealed(boot, opts.Now, restore); err != nil {
			return nil, err
		}
		j.log, err = controljournal.Open(dir, opts)
		if err != nil {
			return nil, err
		}
		line, e := io.ReadAll(io.NewSectionReader(j.history, j.size, controljournal.DefaultMaxLine+1))
		if e != nil {
			return nil, e
		}
		rec, e := controljournal.Decode(line)
		if e != nil || rec.Kind != controljournal.KindRun || rec.RunID != j.log.Info().RunID || rec.N != j.lines+1 {
			return nil, errors.New("unexpected change while opening control journal")
		}
		j.lines++
	}
	if got := j.log.Info(); got.JournalID != id || got.RecoveredBytes != 0 {
		return nil, errors.New("control journal changed during open")
	}
	// Durable before any listener or authority is published. Every live
	// checkpoint stays armed, including after a successful unlock.
	if err = j.checkpoint(); err != nil {
		return nil, err
	}
	if !create {
		// Recheck the live bytes and pin, including uniqueness of the new
		// run ID, without applying the restrictions a second time.
		if err = j.recoverDesk(func(deskcontrol.Restriction) error { return nil }); err != nil {
			return nil, err
		}
		if err = j.verifyPin(); err != nil {
			return nil, err
		}
	}
	j.adds = j.log.OpenKeyAdds()
	j.acceptedSeal = accepted
	j.active = true
	return j, nil
}

// inspect is shared with the stopped reader. It never opens for append,
// recovers a tail, creates a marker or changes ownership.
func (j *managedJournal) inspect(state string, binding instanceid.Binding) (string, bool, error) {
	dir := filepath.Join(state, "control")
	for _, path := range []string{state, dir, filepath.Join(state, SeatGateDirName)} {
		fd, err := unix.Openat2(unix.AT_FDCWD, path, &unix.OpenHow{Flags: unix.O_DIRECTORY | unix.O_RDONLY | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS})
		if err != nil {
			return "", false, err
		}
		var st unix.Stat_t
		err = unix.Fstat(fd, &st)
		unix.Close(fd)
		if err != nil || st.Uid != j.uid || st.Mode&07777 != 0700 {
			return "", false, errors.New("unsafe managed control directory")
		}
	}
	if _, e := os.Lstat(filepath.Join(state, controlSeal)); !errors.Is(e, os.ErrNotExist) {
		return "", false, errors.New("cannot exclude partial control seal")
	}
	if _, e := os.Lstat(filepath.Join(dir, controljournal.FileName+".tmp")); !errors.Is(e, os.ErrNotExist) {
		return "", false, errors.New("cannot exclude partial control journal publication")
	}
	var err error
	j.history, err = controlFile(filepath.Join(dir, controljournal.FileName), unix.O_RDONLY, j.uid)
	if err != nil {
		return "", false, err
	}
	info, err := checkControlFile(j.history, j.uid)
	if err != nil {
		return "", false, err
	}
	st := info.Sys().(*syscall.Stat_t)
	var id string
	var run, keyAdd bool
	j.digest = sha256.New()
	err = controljournal.Replay(io.TeeReader(j.history, j.digest), func(r controljournal.Record) error {
		j.lines = r.N
		if r.At.After(j.newest) {
			j.newest = r.At
		}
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
		return "", false, err
	}
	if !run {
		return "", false, errors.New("missing initial control run")
	}
	if err = checkKeyAddMarker(dir, keyAdd, j.uid); err != nil {
		return "", false, err
	}
	j.size = info.Size()
	j.issuer = binding.Authority
	j.prefix = fmt.Sprintf("v2 %s %s %d %s ", binding.Authority, binding.Incarnation, st.Ino, id)
	return id, keyAdd, nil
}

// VerifyStoppedControl takes the existing daemon lock without writing it.
// Supply the trusted configured binding and daemon UID, even as root.
// A true result means key-add history. An error always vetoes rollback.
// Keep the daemon stopped through replacement.
func VerifyStoppedControl(state string, uid uint32, binding instanceid.Binding) (bool, error) {
	if !filepath.IsAbs(state) || filepath.Clean(state) != state || binding.Authority == "" || binding.Incarnation == "" {
		return false, errors.New("invalid managed control identity")
	}
	lock, err := controlFile(leadlock.DaemonPath(state), unix.O_RDONLY, uid)
	if err != nil {
		return false, err
	}
	defer lock.Close()
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return false, err
	}
	if _, err = checkControlFile(lock, uid); err != nil {
		return false, err
	}
	j := &managedJournal{uid: uid}
	defer j.release()
	j.pin, err = controlFile(filepath.Join(state, controlPin), unix.O_RDONLY, uid)
	if err != nil {
		return false, err
	}
	_, used, err := j.inspect(state, binding)
	if err != nil {
		return false, err
	}
	if err = j.readClean(); err != nil {
		return false, err
	}
	if _, err = checkControlFile(lock, uid); err != nil {
		return false, err
	}
	return used, nil
}

func checkKeyAddMarker(dir string, used bool, uid uint32) error {
	f, err := controlFile(filepath.Join(dir, "key-add.used"), unix.O_RDONLY, uid)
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
	return j.verifyValue(j.value())
}

func (j *managedJournal) verifyValue(want string) error {
	if err := j.hit("read"); err != nil {
		return err
	}
	buf := make([]byte, len(want))
	info, err := checkControlFile(j.pin, j.uid)
	if err != nil {
		return err
	}
	if _, err := j.pin.ReadAt(buf, 0); err != nil || info.Size() != int64(len(buf)) || string(buf) != want {
		return errors.New("control journal does not match its pin")
	}
	return nil
}

func (j *managedJournal) checkpoint() error {
	info, err := checkControlFile(j.history, j.uid)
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
	if _, err := checkControlFile(j.pin, j.uid); err != nil {
		return err
	}
	if err := j.writePin(j.pin, j.value()); err != nil {
		return err
	}
	j.newest = j.log.NewestAt()
	return nil
}

func (j *managedJournal) hit(stage string) error {
	if j.fault != nil {
		return j.fault(stage)
	}
	return nil
}

func (j *managedJournal) writePin(f *os.File, value string) error {
	if err := j.hit("write"); err != nil {
		return err
	}
	if _, err := f.WriteAt([]byte(value), 0); err != nil {
		return err
	}
	if err := f.Truncate(int64(len(value))); err != nil {
		return err
	}
	if err := j.hit("sync"); err != nil {
		return err
	}
	return f.Sync()
}

func (j *managedJournal) commit(kind controljournal.Kind, write func() error) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !j.active {
		return controljournal.ErrClosed
	}
	if !j.log.Available() {
		return controljournal.ErrBroken
	}
	if err := j.verifyPin(); err != nil {
		j.log.Break()
		return err
	}
	if err := write(); err != nil {
		return err
	}
	j.lines++
	if err := j.clock.append(j.lines); err != nil {
		j.log.Break()
		return err
	}
	if err := j.checkpoint(); err != nil {
		j.log.Break()
		return err
	}
	if kind == controljournal.KindKeyAdd {
		j.adds = j.log.OpenKeyAdds()
	}
	return nil
}

func (j *managedJournal) Event(r controljournal.Record) error {
	return j.commit(r.Kind, func() error { return j.log.Event(r) })
}

func (j *managedJournal) appendDeskEvent(e deskcontrol.Event) error {
	return j.commit(controljournal.Kind(e.Kind), func() error {
		return deskevent.Appender(j.log, nil)(e)
	})
}

// recoverDesk checks that the replay used exactly the inspected bytes.
func (j *managedJournal) recoverDesk(visit func(deskcontrol.Restriction) error) error {
	sum := sha256.New()
	src := io.TeeReader(io.NewSectionReader(j.history, 0, j.size), sum)
	if err := deskevent.Recover(src, j.issuer, func(r deskcontrol.Restriction) error {
		r.Age = j.clock.age(r.Line)
		if r.Kind == deskcontrol.EventOpened || r.Kind == deskcontrol.EventRenewed {
			r.Age = time.Hour
			if at := j.clock.Start; at != nil {
				r.Age = j.clock.Tick - *at
			}
		}
		return visit(r)
	}); err != nil {
		return err
	}
	if !bytes.Equal(sum.Sum(nil), j.digest.Sum(nil)) {
		return errors.New("control journal changed during desk recovery")
	}
	return nil
}

func (j *managedJournal) AppendAdmitted(r deskcontrol.AdmittedRecord) error {
	return j.commit(controljournal.KindAdmitted, func() error { return deskevent.Admissions(j.log).AppendAdmitted(r) })
}

func (j *managedJournal) Outcome(o controljournal.Outcome) error {
	return j.commit(controljournal.KindOutcome, func() error { return j.log.Outcome(o) })
}

// Keep the admission identity on an uncertain write. Dropping the lookup
// would invite a second dispatch. The log index alone can already say done
// while its pin checkpoint is still in progress or has failed.
func (j *managedJournal) Lookup(p controljournal.Principal, id string) (controljournal.Command, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	err := j.hit("lookup")
	c, ok := j.log.Lookup(p, id)
	if ok && (err != nil || !j.log.Available()) {
		c.State, c.Reason, c.OutcomeLaunchID = controljournal.StateUncertain, "journal-unavailable", ""
	}
	return c, ok
}

func (j *managedJournal) Available() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.active && j.log.Available()
}

func (j *managedJournal) Break() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.log.Break()
}

func (j *managedJournal) NewestAt() time.Time {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.newest
}

// Only used by the startup sweep, before serving.
func (j *managedJournal) OpenKeyAdds() []controljournal.OpenKeyAdd {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.adds)
}

// Close is the joined shutdown path. A broken run never clears the
// fence, even if the failed write left apparently valid bytes behind.
func (j *managedJournal) Close() error {
	_, _, err := j.closeSealed()
	return err
}

// closeSealed is Close, and also tells whether this call sealed the
// journal. Only then is digest set: the SHA-256, in hex, of every byte of
// the sealed pin. A broken or inactive journal is not sealed although err
// is nil. After any error the seal is not claimed, even if its rename
// already took effect.
func (j *managedJournal) closeSealed() (digest string, sealed bool, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.active && j.log.Available() {
		if err = j.verifyPin(); err == nil {
			if err = j.log.Close(); err == nil {
				digest, err = j.seal()
				sealed = err == nil
			}
		}
	}
	j.active = false
	if err = errors.Join(err, j.release()); err != nil {
		return "", false, err
	}
	return digest, sealed, nil
}

func (j *managedJournal) release() error {
	var err error
	if j.log != nil {
		err = j.log.Close()
	}
	for _, f := range []*os.File{j.history, j.pin} {
		if f != nil {
			err = errors.Join(err, f.Close())
		}
	}
	j.history, j.pin = nil, nil
	return err
}
