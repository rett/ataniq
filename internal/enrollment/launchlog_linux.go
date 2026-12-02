package enrollment

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/checkpoint"
)

// launchPin is what the store knows of the launch log file it opened: the
// inode it named, the size it last wrote or read, and the change time then.
// Like the ledger's pin, it is checked against the name before each write.
type launchPin struct {
	device, inode uint64
	size          int64
	changed       syscall.Timespec
}

func pinOf(st syscall.Stat_t) launchPin {
	return launchPin{uint64(st.Dev), st.Ino, st.Size, st.Ctim}
}

func (p launchPin) matches(st syscall.Stat_t) bool {
	return p == pinOf(st)
}

// launchState is the launch log of an open store.
type launchState struct {
	dir *fileLedger // the binding directory, pinned for the store's life
	log *launchrec.Log
	pin launchPin
	// latest is the sequence of the latest launch of each role of each row.
	latest map[latestKey]uint64
	// broken is set when a record was added to log in memory and its write
	// is not known to be on disk. The store answers nothing from the log then.
	broken bool
}

type latestKey struct {
	key  assignment.Key
	role string
}

// latestOf finds the latest launch of each role of each row in a replayed log.
func latestOf(l *launchrec.Log) (map[latestKey]uint64, error) {
	n, _ := l.Head()
	latest := make(map[latestKey]uint64)
	for i, line := range l.Since(0, int(n)) {
		r, err := launchrec.Decode(line)
		if err != nil {
			return nil, refuse(LaunchLogCorrupt, err)
		}
		latest[latestKey{r.Key, r.Role}] = uint64(i) + 1
	}
	return latest, nil
}

// launchPlan is what start works out by reading the launch log and its head
// file, before it asks the witness for anything. Applying it writes.
type launchPlan struct {
	log   *launchrec.Log
	head  checkpoint.LaunchHead
	pin   launchPin // of the file as read; zero on the first start
	found bool      // the log file exists
	// create is the header line to publish on the first start.
	create []byte
	// tail is a torn tail to copy to tailName and cut off after keep bytes.
	tail      []byte
	tailName  string
	tailSaved bool
	keep      int64
	// writeHead says the head file is absent or one behind.
	writeHead bool
}

// readLaunchFile reads the launch log whole.
func (f *fileLedger) readLaunchFile() (data []byte, pin launchPin, found bool, err error) {
	file, st, err := f.open(launchLogName, syscall.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return nil, launchPin{}, false, nil
	}
	if err != nil {
		return nil, launchPin{}, false, refuse(Insecure, err)
	}
	defer file.Close()
	if st.Size > maxLaunchLog {
		return nil, launchPin{}, true, refuse(LaunchLogCorrupt, errors.New("the log is longer than the store reads"))
	}
	data = make([]byte, st.Size)
	if _, err := io.ReadFull(file, data); err != nil {
		return nil, launchPin{}, true, refuse(Interrupted, err)
	}
	return data, pinOf(st), true, nil
}

// readLaunchHeadFile reads the head file. A file longer than the head file can
// be comes back as the first bytes past the bound, which do not parse.
func (d *fileLedger) readLaunchHeadFile() (raw []byte, found bool, err error) {
	file, st, err := d.open(launchHeadName, syscall.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, refuse(Insecure, err)
	}
	defer file.Close()
	raw = make([]byte, min(st.Size, maxLaunchHead+1))
	if _, err := io.ReadFull(file, raw); err != nil {
		return nil, true, refuse(Interrupted, err)
	}
	return raw, true, nil
}

// planLaunchLog reads the launch log and its head file and decides what the
// start must do, changing nothing. It opens and pins the binding directory.
// Every refusal of the head-file rules is made here, so that a refusal leaves
// the files as the owner needs them for evidence.
func (s *Store) planLaunchLog(at assignment.Checkpoint) (*launchPlan, error) {
	fl, ok := s.files.(*fileLedger)
	if !ok {
		return nil, refuse(Unknown, errors.New("the launch log needs a file root"))
	}
	dir, err := documentParent(filepath.Join(s.cfg.BindingDir, launchHeadName))
	if err != nil {
		return nil, err
	}
	dir.fault = s.fault
	s.launch = &launchState{dir: dir}

	data, pin, found, err := fl.readLaunchFile()
	if err != nil {
		return nil, err
	}
	raw, headFound, err := dir.readLaunchHeadFile()
	if err != nil {
		return nil, err
	}
	p := &launchPlan{pin: pin, found: found}
	if !found {
		if headFound {
			return nil, refuse(LaunchLogMissing, errors.New("a head file names a log that is not in the state root"))
		}
		// The first start. Nothing is written until the witness comparison.
		line, err := launchrec.EncodeHeader(headerFor(s.b.Header, newName()))
		if err != nil {
			return nil, refuse(IdentityMismatch, err)
		}
		if p.log, err = s.replayLog(line, at); err != nil {
			return nil, err
		}
		p.create, p.writeHead = line, true
		p.head = logHead(p.log)
		return p, nil
	}

	complete, tail := launchrec.SplitTorn(data)
	if len(complete) == 0 {
		return nil, refuse(LaunchLogCorrupt, errors.New("the log has no complete header line"))
	}
	if p.log, err = s.replayLog(complete, at); err != nil {
		return nil, err
	}
	p.head = logHead(p.log)
	n := p.head.Sequence
	switch {
	case !headFound && n == 0:
		// The first start was interrupted between its two writes. A log with
		// no record has issued nothing, so nothing can have been rolled back.
		p.writeHead = true
	case !headFound:
		return nil, refuse(LaunchHeadMissing, errors.New("the log holds records and its head file is absent"))
	default:
		head, ok := parseLaunchHead(raw)
		if !ok {
			return nil, refuse(LaunchLogFork, errors.New("the head file is not a head file"))
		}
		if head.LogID != p.head.LogID {
			return nil, refuse(LaunchLogFork, errors.New("the head file names another log"))
		}
		before := launchrec.HeaderHash(complete[:bytes.IndexByte(complete, '\n')+1])
		if n >= 2 {
			before = launchrec.ChainHash(p.log.Since(n-2, 1)[0])
		}
		if p.writeHead, err = headRule(n, p.head.ChainHash, before, head); err != nil {
			return nil, err
		}
	}
	if len(tail) > 0 {
		p.tail, p.keep = bytes.Clone(tail), int64(len(complete))
		p.tailName = fmt.Sprintf("%s%d", launchTornPrefix, n+1)
		if p.tailSaved, err = fl.sameTornCopy(p.tailName, p.tail); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// sameTornCopy reports whether the copy of a torn tail already exists with the
// same bytes (a crash between the copy and the cut). Another content is the
// owner's.
func (f *fileLedger) sameTornCopy(name string, tail []byte) (bool, error) {
	file, st, err := f.open(name, syscall.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, refuse(Insecure, err)
	}
	defer file.Close()
	if st.Size != int64(len(tail)) {
		return false, refuse(LaunchLogCorrupt, fmt.Errorf("%s exists with other contents", name))
	}
	have := make([]byte, len(tail))
	if _, err := io.ReadFull(file, have); err != nil || !bytes.Equal(have, tail) {
		return false, refuse(LaunchLogCorrupt, fmt.Errorf("%s exists with other contents", name))
	}
	return true, nil
}

// applyLaunchPlan writes what the plan says: the first start's log, the torn
// tail's copy and cut, and the head file. It runs after the witness comparison
// and before the session is claimed.
func (s *Store) applyLaunchPlan(p *launchPlan) error {
	fl := s.files.(*fileLedger)
	size := p.pin.size
	if p.create != nil {
		err := fl.publish(launchLogName, func(syscall.Stat_t) ([]byte, error) { return p.create, nil })
		if err == nil {
			err = after(s.fault, "launch-log.created")
		}
		if err != nil {
			return refuse(Interrupted, err)
		}
		size = int64(len(p.create))
	}
	if p.tail != nil {
		if err := fl.moveLaunchTail(p); err != nil {
			return err
		}
		size = p.keep
	}
	if p.writeHead {
		if err := s.launch.dir.checkPath(); err != nil {
			return err
		}
		if err := s.launch.dir.writeLaunchHead(p.head); err != nil {
			return refuse(Interrupted, err)
		}
	}
	file, st, err := fl.open(launchLogName, syscall.O_RDONLY)
	if err != nil {
		return refuse(Insecure, err)
	}
	_ = file.Close()
	if st.Size != size || (p.found && (uint64(st.Dev) != p.pin.device || st.Ino != p.pin.inode)) {
		return refuse(IdentityMismatch, errors.New("the launch log changed while it was opened"))
	}
	latest, err := latestOf(p.log)
	if err != nil {
		return err
	}
	s.launch.log, s.launch.pin, s.launch.latest = p.log, pinOf(st), latest
	return nil
}

// moveLaunchTail copies the torn tail aside and cuts the log back to its last
// LF. The copy is complete and synced before the cut begins, so a crash
// between them leaves both, and the next start goes straight to the cut.
func (f *fileLedger) moveLaunchTail(p *launchPlan) error {
	if !p.tailSaved {
		file, err := f.createFile(p.tailName, p.tail, "launch-torn")
		if err != nil {
			return refuse(Interrupted, err)
		}
		if err := file.Close(); err != nil {
			return refuse(Interrupted, err)
		}
	} else if err := f.dir.Sync(); err != nil {
		return refuse(Interrupted, err)
	}
	file, st, err := f.open(launchLogName, syscall.O_RDWR)
	if err != nil {
		return refuse(Insecure, err)
	}
	defer file.Close()
	if !p.pin.matches(st) {
		return refuse(IdentityMismatch, errors.New("the launch log changed while it was opened"))
	}
	err = file.Truncate(p.keep)
	if err == nil {
		err = after(f.fault, "launch-torn.truncated")
	}
	if err == nil {
		err = file.Sync()
	}
	if err == nil {
		err = f.dir.Sync()
	}
	if err != nil {
		return refuse(Interrupted, err)
	}
	return nil
}

// writeLaunchHead replaces the head file: a temporary file, written and synced,
// renamed over the name, and the directory synced. The binding directory holds
// nothing else of the store's, and nothing else of it is touched.
func (d *fileLedger) writeLaunchHead(h checkpoint.LaunchHead) error {
	fd := int(d.dir.Fd())
	if err := syscall.Unlinkat(fd, launchHeadTmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, _, err := d.open(launchHeadTmp, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL)
	if err != nil {
		return err
	}
	if _, err = file.Write(formatLaunchHead(h)); err == nil {
		err = after(d.fault, "launch-head.written")
	}
	if err == nil {
		err = file.Sync()
	}
	if err == nil {
		err = after(d.fault, "launch-head.file-synced")
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	if err = syscall.Renameat(fd, launchHeadTmp, fd, launchHeadName); err != nil {
		return err
	}
	if err = after(d.fault, "launch-head.renamed"); err != nil {
		return err
	}
	if err = d.dir.Sync(); err != nil {
		return err
	}
	return after(d.fault, "launch-head.rename-synced")
}

func (l *launchState) close() error {
	if l == nil || l.dir == nil {
		return nil
	}
	err := l.dir.close()
	l.dir = nil
	return err
}

// writeLaunch makes a record durable: the line appended and synced, then the
// head file replaced. The names are checked against what the store pinned
// before anything is written.
func (s *Store) writeLaunch(line []byte, head checkpoint.LaunchHead) error {
	fl := s.files.(*fileLedger)
	if err := fl.checkPath(); err != nil {
		return err
	}
	if err := s.launch.dir.checkPath(); err != nil {
		return err
	}
	pin, err := fl.appendLaunch(s.launch.pin, line)
	if err != nil {
		return err
	}
	s.launch.pin = pin
	if err := s.launch.dir.writeLaunchHead(head); err != nil {
		return refuse(Interrupted, err)
	}
	return nil
}

// appendLaunch appends one line to the launch log, which must still be the file
// the store pinned, at the size it last knew, and returns the new pin.
func (f *fileLedger) appendLaunch(pin launchPin, line []byte) (launchPin, error) {
	file, st, err := f.open(launchLogName, syscall.O_APPEND|syscall.O_WRONLY)
	if errors.Is(err, os.ErrNotExist) {
		return pin, refuse(IdentityMismatch, err)
	}
	if err != nil {
		return pin, refuse(Insecure, err)
	}
	defer file.Close()
	if !pin.matches(st) {
		return pin, refuse(IdentityMismatch, errors.New("the named launch log is not the file the store opened"))
	}
	if err := f.persist(file, line, "launch-append"); err != nil {
		return pin, refuse(Interrupted, err)
	}
	st, err = inspect(file, false)
	if err != nil {
		return pin, err
	}
	return pinOf(st), nil
}
