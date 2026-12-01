package launcher

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"

	"golang.org/x/sys/unix"

	"ataniq/internal/homegate/frame"
)

// syncFile makes a file's content durable. It is the one place the record
// syncs, so a test can count and order the syncs. Only a test replaces it,
// restoring it with t.Cleanup.
var syncFile = func(f *os.File) error { return f.Sync() }

var (
	// ErrBusy is returned when another writer holds the consumed record's
	// lock: one launcher only appends to the record.
	ErrBusy = errors.New("launcher: the consumed record is locked by another writer")
	// errDegraded is returned by a write that the degraded mode refuses.
	errDegraded = errors.New("launcher: the consumed record is not trusted")
)

// maxConsumedFile is the most bytes of the record the launcher replays.
const maxConsumedFile = 256 << 20

// anchorFile is the run anchor: the head of the record as of the last append,
// in this boot. /run is not restored and lasts one boot.
type anchorFile struct {
	BootID string `json:"boot_id"`
	Hash   string `json:"hash"`
	Seq    uint64 `json:"seq"`
}

// consumedStore is the open record: its lock, its file, its replayed state and
// whether the launcher may trust it. The server's mutex orders every call.
type consumedStore struct {
	cfg    *Config
	bootID string
	sd, rd *os.File // the state and run folders
	lock   *os.File
	file   *os.File // the record, for appends
	st     *consumedState

	// degraded is set when the chain or the anchor does not agree: starts,
	// observations, fences, retires and queries are refused and nothing is
	// written. why says in a few words what disagreed.
	degraded bool
	why      string
	// failed is set by a write that did not complete; the record is then not
	// appended to again until the launcher is restarted.
	failed error
}

// openFolder makes the folder rel below root with the mode when it is absent,
// then opens it under the rules of the trust root. Its parent must exist and
// pass them.
func openFolder(root, rel string, mode os.FileMode) (*os.File, error) {
	parent, base := path.Split(rel)
	parent = path.Clean(parent)
	if parent == "." {
		return nil, &trustError{rel, "has no parent folder"}
	}
	pf, err := openTrusted(root, parent, classDir)
	if err != nil {
		return nil, err
	}
	merr := unix.Mkdirat(int(pf.Fd()), base, uint32(mode.Perm()))
	pf.Close()
	if merr != nil && !errors.Is(merr, unix.EEXIST) {
		return nil, &trustError{rel, "cannot be made"}
	}
	d, err := openTrusted(root, rel, classDir)
	if err != nil {
		return nil, err
	}
	if merr == nil {
		if err := d.Chmod(mode.Perm()); err != nil {
			d.Close()
			return nil, &trustError{rel, "cannot be given its mode"}
		}
		if err := syncFile(d); err != nil {
			d.Close()
			return nil, &trustError{rel, "cannot be synced"}
		}
	}
	return d, nil
}

// openAt opens the entry name of the folder d without following a link.
func openAt(d *os.File, name string, flags int, mode uint32) (*os.File, error) {
	fd, err := unix.Openat(int(d.Fd()), name, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC, mode)
	if err != nil {
		return nil, &os.PathError{Op: "openat", Path: name, Err: err}
	}
	return os.NewFile(uintptr(fd), name), nil
}

// checkPrivate holds an opened file of the launcher's own state to its rules:
// regular, owned by rootUID, and closed to group and others.
func checkPrivate(f *os.File) error {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || int(st.Uid) != rootUID || st.Mode&0o077 != 0 {
		return fmt.Errorf("%s is not a regular file of root's, closed to others", f.Name())
	}
	return nil
}

// openConsumed opens the record: it makes the state and run folders and the go
// folder when they are absent, takes the lock, replays the file and decides,
// from the chain and the run anchor, whether the record may be trusted. A
// record that may not is a degraded store, not an error. It then closes what a
// restart must close: the open names of an older boot (boot-ended) and the
// names that were consumed and never sent (never-sent).
func openConsumed(cfg *Config) (c *consumedStore, err error) {
	c = &consumedStore{cfg: cfg}
	defer func() {
		if err != nil {
			c.Close()
			c = nil
		}
	}()
	if c.bootID, err = cfg.Clock.BootID(); err != nil || !validBootID(c.bootID) {
		return c, errors.New("launcher: the boot identity is not readable")
	}
	stateRel, err := relOf(cfg.Layout.LauncherState)
	if err != nil {
		return c, err
	}
	runRel, err := relOf(cfg.Layout.LauncherRun)
	if err != nil {
		return c, err
	}
	if c.sd, err = openFolder(cfg.Root, stateRel, stateFolderMode); err != nil {
		return c, err
	}
	if c.rd, err = openFolder(cfg.Root, runRel, runFolderMode); err != nil {
		return c, err
	}
	gd, err := openFolder(cfg.Root, runRel+"/"+goFolderName, goFolderMode)
	if err != nil {
		return c, err
	}
	gd.Close()

	if c.lock, err = openAt(c.sd, consumedLockName, unix.O_RDWR|unix.O_CREAT, consumedFileMode); err != nil {
		return c, err
	}
	if err = checkPrivate(c.lock); err != nil {
		return c, err
	}
	if err = unix.Flock(int(c.lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			return c, ErrBusy
		}
		return c, fmt.Errorf("launcher: the consumed record's lock: %w", err)
	}

	if err = c.openFile(); err != nil {
		return c, err
	}
	if err = c.decide(); err != nil {
		return c, err
	}
	return c, nil
}

// openFile opens the record for appends, creating it with its header, and
// replays it. A torn last line is moved aside and cut: an append that was not
// synced never led to a start.
func (c *consumedStore) openFile() error {
	f, err := openAt(c.sd, consumedFileName, unix.O_RDWR|unix.O_APPEND|unix.O_CREAT, consumedFileMode)
	if err != nil {
		return err
	}
	c.file = f
	if err := checkPrivate(f); err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConsumedFile+1))
	if err != nil || len(data) > maxConsumedFile {
		return errors.New("launcher: the consumed record cannot be read within its size")
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		keep := 0
		for i := len(data) - 1; i >= 0; i-- {
			if data[i] == '\n' {
				keep = i + 1
				break
			}
		}
		if err := c.moveTorn(data[keep:]); err != nil {
			return err
		}
		if err := f.Truncate(int64(keep)); err != nil {
			return err
		}
		if err := syncFile(f); err != nil {
			return err
		}
		data = data[:keep]
	}
	if len(data) == 0 {
		return c.writeHeader()
	}
	st, err := replay(data)
	if err != nil {
		c.degrade("the chain is broken: " + err.Error())
		return nil
	}
	c.st = st
	return nil
}

// moveTorn writes the torn tail to the side file, replacing an older one.
func (c *consumedStore) moveTorn(tail []byte) error {
	t, err := openAt(c.sd, tornFileName, unix.O_WRONLY|unix.O_CREAT|unix.O_TRUNC, consumedFileMode)
	if err != nil {
		return err
	}
	defer t.Close()
	if _, err := t.Write(tail); err != nil {
		return err
	}
	if err := syncFile(t); err != nil {
		return err
	}
	return syncFile(c.sd)
}

// writeHeader writes the header of a new record and makes it and its folder
// durable.
func (c *consumedStore) writeHeader() error {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return err
	}
	line, err := encodeLine(headerLine{Format: headerFormat, LauncherID: hex.EncodeToString(id[:]), Version: recordVersion})
	if err != nil {
		return err
	}
	if _, err := c.file.Write(line); err != nil {
		return err
	}
	if err := syncFile(c.file); err != nil {
		return err
	}
	if err := syncFile(c.sd); err != nil {
		return err
	}
	st, err := newState(line[:len(line)-1])
	if err != nil {
		return err
	}
	c.st = st
	return nil
}

func (c *consumedStore) degrade(why string) {
	c.degraded = true
	if c.why == "" {
		c.why = why
	}
}

// readAnchor reads the run anchor: absent, present, or present and unreadable.
func (c *consumedStore) readAnchor() (a anchorFile, present bool, err error) {
	f, err := openAt(c.rd, consumedHeadName, unix.O_RDONLY, 0)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return anchorFile{}, false, nil
		}
		return anchorFile{}, true, err
	}
	defer f.Close()
	if err := checkPrivate(f); err != nil {
		return anchorFile{}, true, err
	}
	b, err := io.ReadAll(io.LimitReader(f, 1024))
	if err != nil || len(b) == 0 || b[len(b)-1] != '\n' {
		return anchorFile{}, true, errors.New("the run anchor is not a line")
	}
	if err := frame.Unmarshal(b[:len(b)-1], &a, 1024); err != nil || !validBootID(a.BootID) || !isLowerHex(a.Hash, 64) {
		return anchorFile{}, true, errors.New("the run anchor is not canonical")
	}
	return a, true, nil
}

// writeAnchor replaces the run anchor with the head of the record: a temporary
// file in the same folder, synced, renamed over it, and the folder synced.
func (c *consumedStore) writeAnchor() error {
	line, err := encodeLine(anchorFile{BootID: c.bootID, Hash: c.st.headHash, Seq: c.st.headSeq})
	if err != nil {
		return err
	}
	const tmp = consumedHeadName + ".tmp"
	f, err := openAt(c.rd, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_TRUNC, consumedFileMode)
	if err != nil {
		return err
	}
	_, werr := f.Write(line)
	serr := syncFile(f)
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		return err
	}
	if err := unix.Renameat(int(c.rd.Fd()), tmp, int(c.rd.Fd()), consumedHeadName); err != nil {
		return err
	}
	return syncFile(c.rd)
}

// decide applies the anchor rules to the replayed record, and does what a
// restart owes it. Anything that disagrees is the degraded mode: nothing is
// written, and the server serves only the stops of recorded invocations.
func (c *consumedStore) decide() error {
	if c.degraded {
		return nil
	}
	a, present, aerr := c.readAnchor()
	switch {
	case aerr != nil:
		c.degrade("the run anchor cannot be read")
		return nil
	case present && a.BootID != c.bootID:
		c.degrade("the run anchor is of another boot")
		return nil
	case present:
		switch {
		case a.Seq == c.st.headSeq && a.Hash == c.st.headHash:
		case a.Seq+1 == c.st.headSeq && c.st.prevHash == a.Hash:
			// One record ahead of the anchor: the append was synced and the
			// anchor was not written. The one repair.
			if err := c.writeAnchor(); err != nil {
				return err
			}
		default:
			c.degrade("the record's head is not the run anchor's")
			return nil
		}
	case c.st.lastConsumedBoot() == c.bootID:
		c.degrade("the run anchor is missing within the boot")
		return nil
	default:
		// A new boot: transient units do not survive it, so every open name
		// of an older boot is over.
		for _, n := range c.st.openNames() {
			if n.launch.bootID != c.bootID {
				if err := c.appendRec(&bootEndedRec{Name: n.name}, false); err != nil {
					return err
				}
			}
		}
		if err := c.writeAnchor(); err != nil {
			return err
		}
	}
	// A name that was consumed and never sent never reached the manager.
	for _, n := range c.st.openNames() {
		if !n.sent {
			if err := c.appendRec(&neverSentRec{Name: n.name}, true); err != nil {
				return err
			}
		}
	}
	return nil
}

// appendRec appends a record: it takes the next sequence number and the chain
// hash of the line before, checks the record against the state, writes the line
// with O_APPEND and syncs the file before it returns. With anchor it then
// replaces the run anchor. A write that does not complete leaves the record
// closed to further appends until a restart replays it.
func (c *consumedStore) appendRec(r record, anchor bool) error {
	switch {
	case c.degraded:
		return errDegraded
	case c.failed != nil:
		return c.failed
	}
	b := r.base()
	b.Seq, b.PrevHash, b.Kind = c.st.headSeq+1, c.st.headHash, r.kind()
	line, err := encodeLine(r)
	if err != nil {
		return fmt.Errorf("launcher: the consumed record cannot encode a %s record: %w", r.kind(), err)
	}
	commit, err := c.st.accept(r, line[:len(line)-1])
	if err != nil {
		return fmt.Errorf("launcher: the consumed record refuses a %s record: %w", r.kind(), err)
	}
	if n, err := c.file.Write(line); err != nil || n != len(line) {
		c.failed = fmt.Errorf("launcher: the consumed record cannot be written: %v", err)
		return c.failed
	}
	if err := syncFile(c.file); err != nil {
		c.failed = fmt.Errorf("launcher: the consumed record cannot be synced: %v", err)
		return c.failed
	}
	commit()
	if anchor {
		if err := c.writeAnchor(); err != nil {
			c.failed = fmt.Errorf("launcher: the run anchor cannot be written: %v", err)
			return c.failed
		}
	}
	return nil
}

// noteActivation makes the highest accepted activation epoch durable: it appends
// an activation record, synced and anchored, unless the record already holds
// exactly this epoch and digest. An epoch that is not higher than the one held
// is refused by the replay rules, never appended. start-holder calls it before
// the consumed record of the launch it accepts.
func (c *consumedStore) noteActivation(epoch uint64, digest string) error {
	if epoch == c.st.seenEpoch && digest == c.st.seenDigest {
		return nil
	}
	return c.appendRec(&activationRec{Digest: digest, Epoch: frame.Counter(epoch)}, true)
}

// Close releases the files and the lock.
func (c *consumedStore) Close() {
	if c == nil {
		return
	}
	for _, f := range []*os.File{c.file, c.lock, c.rd, c.sd} {
		if f != nil {
			f.Close()
		}
	}
}
