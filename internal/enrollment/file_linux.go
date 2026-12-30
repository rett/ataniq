package enrollment

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const ledgerName = "events.v1.jsonl"
const stageName = "advance.pending"
const receiptName = "advance.receipt"

// FileRoot names an existing, owner-protected directory under trusted
// ancestors. Every component is opened without following symlinks. Flock on
// the directory serializes cooperating enrollments, writers and starters.
type FileRoot struct {
	Path string
}

// What identifies an open file. Only tests replace these, to stand for a
// reboot that renumbers devices or for another filesystem at the path.
var (
	fstat   = syscall.Fstat
	fstatfs = unix.Fstatfs
)

// filesystemID reads f_fsid of the filesystem that holds the open file.
func filesystemID(f *os.File) (uint64, error) {
	var st unix.Statfs_t
	if err := fstatfs(int(f.Fd()), &st); err != nil {
		return 0, fmt.Errorf("filesystem identifier: %w", err)
	}
	return fsidOf(st), nil
}

// fsidOf joins the two 32-bit words of f_fsid, the first one high, which is the
// order in which stat -f -c %i prints them. Go gives the words as signed
// integers. Each is taken as unsigned first, so that a high bit in the second
// does not reach the first. The order is part of the version 2 records.
func fsidOf(st unix.Statfs_t) uint64 {
	return uint64(uint32(st.Fsid.Val[0]))<<32 | uint64(uint32(st.Fsid.Val[1]))
}

const directoryFlags = syscall.O_RDONLY | syscall.O_DIRECTORY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC

// Linux O_PATH is absent from the frozen syscall package on amd64.
const pathDirectoryFlags = 0x200000 | directoryFlags

func openDirectory(path string) (*fileLedger, error) {
	flags := pathDirectoryFlags
	if path == "/" {
		flags = directoryFlags
	}
	fd, err := syscall.Open("/", flags, 0)
	if err != nil {
		return nil, refuse(Insecure, err)
	}
	l := &fileLedger{dir: os.NewFile(uintptr(fd), "/"), path: path}
	names := strings.FieldsFunc(path, func(r rune) bool { return r == '/' })
	for i, name := range names {
		if i == len(names)-1 {
			flags = directoryFlags
		}
		next, err := syscall.Openat(int(l.dir.Fd()), name, flags, 0)
		if err != nil {
			return nil, errors.Join(refuse(Insecure, err), l.close())
		}
		l.parents = append(l.parents, l.dir)
		l.dir = os.NewFile(uintptr(next), name)
	}
	return l, nil
}

func (root FileRoot) openRoot() (*fileLedger, error) {
	path, err := filepath.Abs(root.Path)
	if err != nil || root.Path == "" {
		return nil, refuse(Insecure, err)
	}
	l, err := openDirectory(path)
	if err != nil {
		return nil, err
	}
	st, err := inspect(l.dir, true)
	if err != nil {
		return nil, errors.Join(err, l.close())
	}
	l.live.device = identityV1{RootDevice: uint64(st.Dev), RootInode: st.Ino}
	l.live.filesystem.RootInode = st.Ino
	// A version 1 store needs no identifier, so a failure waits for a use.
	l.live.filesystem.RootFilesystem, l.live.err = filesystemID(l.dir)
	return l, nil
}

func (root FileRoot) lock(fault Fault) (lockedLedger, error) {
	l, err := root.openRoot()
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(l.dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		r := Insecure
		if errors.Is(err, syscall.EWOULDBLOCK) {
			r = Occupied
		}
		return nil, errors.Join(refuse(r, err), l.close())
	}
	l.fault = fault
	return l, nil
}

func (f *fileLedger) rootPath() string { return f.path }

type fileLedger struct {
	path        string
	parents     []*os.File
	dir, ledger *os.File
	live        liveIdentity
	size        int64
	changed     syscall.Timespec
	fault       Fault
}

func inspect(f *os.File, directory bool) (syscall.Stat_t, error) {
	var st syscall.Stat_t
	if err := fstat(int(f.Fd()), &st); err != nil {
		return st, refuse(Insecure, err)
	}
	return st, checkOwnerMode(st, directory, f.Name())
}

func checkOwnerMode(st syscall.Stat_t, directory bool, name string) error {
	want := uint32(syscall.S_IFREG | 0600)
	if directory {
		want = syscall.S_IFDIR | 0700
	}
	if st.Mode != want || int(st.Uid) != os.Geteuid() || (!directory && st.Nlink != 1) {
		return refuse(Insecure, fmt.Errorf("unexpected owner, mode or link count on %s", name))
	}
	return nil
}

func (f *fileLedger) open(name string, flags int) (*os.File, syscall.Stat_t, error) {
	var st syscall.Stat_t
	fd, err := syscall.Openat(int(f.dir.Fd()), name, flags|syscall.O_CLOEXEC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, st, err
	}
	file := os.NewFile(uintptr(fd), name)
	if flags&(syscall.O_CREAT|syscall.O_EXCL) == syscall.O_CREAT|syscall.O_EXCL {
		if err := file.Chmod(0600); err != nil {
			return nil, st, errors.Join(err, file.Close())
		}
	}
	st, err = inspect(file, false)
	if err != nil {
		_ = file.Close()
		return nil, st, err
	}
	return file, st, nil
}

func (f *fileLedger) persist(file *os.File, data []byte, op string) error {
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := after(f.fault, op+".written"); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := after(f.fault, op+".file-synced"); err != nil {
		return err
	}
	if err := f.dir.Sync(); err != nil {
		return err
	}
	return after(f.fault, op+".dir-synced")
}

func (f *fileLedger) createFile(name string, data []byte, op string) (*os.File, error) {
	file, _, err := f.open(name, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL)
	if err != nil {
		return nil, err
	}
	if err = after(f.fault, op+".created"); err == nil {
		err = f.persist(file, data, op)
	}
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

func (f *fileLedger) readLedger() (io.Reader, liveIdentity, error) {
	file, st, err := f.open(ledgerName, syscall.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		// A scratch registry is never a candidate for automatic conversion.
		legacy, _, e := f.open("registry.jsonl", syscall.O_RDONLY)
		if e == nil {
			_ = legacy.Close()
			return nil, liveIdentity{}, refuse(Legacy, nil)
		}
		return nil, liveIdentity{}, refuse(MissingHeader, err)
	}
	if err != nil {
		return nil, liveIdentity{}, refuse(Insecure, err)
	}
	if f.ledger != nil {
		_ = f.ledger.Close()
	}
	f.ledger = file
	f.size, f.changed = st.Size, st.Ctim
	f.live.device.LedgerDevice, f.live.device.LedgerInode = uint64(st.Dev), st.Ino
	f.live.filesystem.LedgerInode = st.Ino
	f.live.filesystem.LedgerFilesystem, err = filesystemID(file)
	live := f.live
	live.err = errors.Join(live.err, err)
	return file, live, nil
}

// Check the name as well as the open descriptor across calls to the witness.
func (f *fileLedger) check() error {
	if _, err := inspect(f.dir, true); err != nil {
		return err
	}
	if err := f.checkPath(); err != nil {
		return err
	}
	held, err := inspect(f.ledger, false)
	if err != nil {
		return err
	}
	if err := f.checkLedger(held); err != nil {
		return err
	}
	file, st, err := f.open(ledgerName, syscall.O_RDONLY)
	if err != nil {
		return refuse(Insecure, err)
	}
	defer func() { _ = file.Close() }()
	return f.checkLedger(st)
}

func (f *fileLedger) checkPath() error {
	// Verify each named edge relative to its pinned parent. This also catches
	// replacement of an ancestor with a symlink back to the original tree.
	child := f.dir
	for i := len(f.parents) - 1; i >= 0; i-- {
		parent := f.parents[i]
		fd, err := syscall.Openat(int(parent.Fd()), child.Name(), pathDirectoryFlags, 0)
		if err != nil {
			return refuse(IdentityMismatch, err)
		}
		var held, named syscall.Stat_t
		err = syscall.Fstat(fd, &named)
		_ = syscall.Close(fd)
		if err != nil {
			return refuse(Insecure, err)
		}
		if err := syscall.Fstat(int(child.Fd()), &held); err != nil {
			return refuse(Insecure, err)
		}
		if held.Dev != named.Dev || held.Ino != named.Ino {
			return refuse(IdentityMismatch, nil)
		}
		child = parent
	}
	return nil
}

// checkLedger compares a file with the ledger this process opened. The device
// number is sound here: it cannot change while the descriptor is open.
func (f *fileLedger) checkLedger(st syscall.Stat_t) error {
	if uint64(st.Dev) != f.live.device.LedgerDevice || st.Ino != f.live.device.LedgerInode || st.Size != f.size || st.Ctim != f.changed {
		return refuse(IdentityMismatch, nil)
	}
	return nil
}

// The base64-encoded record and checkpoint intent each have a 64 KiB limit.
// Include both encodings, the signature, key and JSON framing.
const stageLimit = 192 << 10

func (f *fileLedger) receipt() ([]byte, error) { return f.readOptional(receiptName) }
func (f *fileLedger) stage() ([]byte, error)   { return f.readOptional(stageName) }
func (f *fileLedger) readOptional(name string) ([]byte, error) {
	file, st, err := f.open(name, syscall.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, refuse(Insecure, err)
	}
	defer func() { _ = file.Close() }()
	if st.Size > stageLimit {
		return nil, refuse(Interrupted, fmt.Errorf("oversize %s", name))
	}
	b, err := io.ReadAll(io.LimitReader(file, stageLimit+1))
	if err != nil || int64(len(b)) != st.Size {
		return nil, refuse(Interrupted, err)
	}
	return b, nil
}

func (f *fileLedger) saveStage(b []byte) error {
	file, err := f.createFile(stageName, b, "stage")
	if err != nil {
		return err
	}
	return file.Close()
}

func (f *fileLedger) append(b []byte) error {
	file, st, err := f.open(ledgerName, syscall.O_APPEND|syscall.O_WRONLY)
	if err != nil {
		return err
	}
	if err := f.checkLedger(st); err != nil {
		_ = file.Close()
		return err
	}
	err = f.persist(file, b, "append")
	if err == nil {
		st, err = inspect(file, false)
		f.size += int64(len(b))
		f.changed = st.Ctim
		if err == nil {
			err = f.checkLedger(st)
		}
	}
	return errors.Join(err, file.Close())
}

// discardTail takes back the last record appended, b, after the witness
// refused the advance that carried it and committed nothing. It removes exactly
// those bytes, and only when they are the end of the ledger this handle last
// observed, so the file never loses a record that anything has accepted.
func (f *fileLedger) discardTail(b []byte) error {
	file, st, err := f.open(ledgerName, syscall.O_RDWR)
	if err != nil {
		return err
	}
	err = f.truncateTail(file, st, b)
	return errors.Join(err, file.Close())
}

func (f *fileLedger) truncateTail(file *os.File, st syscall.Stat_t, b []byte) error {
	if err := f.checkLedger(st); err != nil {
		return err
	}
	n := int64(len(b))
	if n == 0 || n > st.Size {
		return refuse(Interrupted, errors.New("no appended record to discard"))
	}
	tail := make([]byte, n)
	if _, err := file.ReadAt(tail, st.Size-n); err != nil || !bytes.Equal(tail, b) {
		return refuse(Interrupted, err)
	}
	if err := file.Truncate(st.Size - n); err != nil {
		return err
	}
	if err := after(f.fault, "discard.truncated"); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := f.dir.Sync(); err != nil {
		return err
	}
	st, err := inspect(file, false)
	if err != nil {
		return err
	}
	f.size, f.changed = st.Size, st.Ctim
	return f.checkLedger(st)
}

// Keep one replacement slot. The intact stage can reconstruct the receipt
// after any interruption up to the rename and directory sync.
func (f *fileLedger) saveReceipt(raw []byte) error {
	const temp = receiptName + ".tmp"
	fd := int(f.dir.Fd())
	if err := syscall.Unlinkat(fd, temp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := f.createFile(temp, raw, "receipt")
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := syscall.Renameat(fd, temp, fd, receiptName); err != nil {
		return err
	}
	if err := after(f.fault, "receipt.renamed"); err != nil {
		return err
	}
	if err := f.dir.Sync(); err != nil {
		return err
	}
	return after(f.fault, "receipt.rename-synced")
}

func (f *fileLedger) clearStage() error {
	if err := syscall.Unlinkat(int(f.dir.Fd()), stageName); err != nil {
		return err
	}
	if err := after(f.fault, "stage.removed"); err != nil {
		return err
	}
	if err := f.dir.Sync(); err != nil {
		return err
	}
	return after(f.fault, "stage.removal-synced")
}

func (f *fileLedger) close() error {
	var err error
	if f.ledger != nil {
		err = f.ledger.Close()
	}
	for _, parent := range f.parents {
		err = errors.Join(err, parent.Close())
	}
	return errors.Join(err, f.dir.Close())
}
