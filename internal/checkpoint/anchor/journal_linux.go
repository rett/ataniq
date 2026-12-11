package anchor

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"syscall"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbsig"
)

var ErrDamaged = errors.New("anchor: damaged journal")

const (
	journalName = "journal"
	tipName     = "tip"
	stageName   = "pending"
)

type frame struct {
	Format    string             `json:"format"`
	Epoch     uint64             `json:"epoch,string"`
	Capacity  int                `json:"capacity"`
	Seq       uint64             `json:"seq,string"`
	Previous  string             `json:"previous"`
	Operation *operation         `json:"operation"`
	Signature *rbsig.EdSignature `json:"signature,omitempty"`
}

type disk struct {
	dir, file *os.File
	store     *Store
	last      string
	io        diskIO
}

// Keep the fault boundary at the filesystem calls. A write can be short
// even when the directory entry for its destination is already durable.
type diskIO struct {
	write  func(*os.File, []byte) (int, error)
	sync   func(*os.File) error
	rename func(int, string, int, string) error
}

var localIO = diskIO{(*os.File).Write, (*os.File).Sync, syscall.Renameat}

// Create provisions a new journal in an existing private, service-owned
// directory. Open only opens an existing store. Both hold an exclusive flock
// on the directory until Close.
func Create(dir string, cfg Config) (*Store, error) { return start(dir, cfg, true, localIO) }
func Open(dir string, cfg Config) (*Store, error)   { return start(dir, cfg, false, localIO) }

func start(path string, cfg Config, create bool, ops diskIO) (*Store, error) {
	s, err := NewMemory(cfg)
	if err != nil {
		return nil, err
	}
	dir, err := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	d := &disk{dir: dir, store: s, io: ops}
	defer func() {
		if err != nil {
			d.close()
		}
	}()
	if err = private(dir, true); err != nil {
		return nil, err
	}
	if err = syscall.Flock(d.fd(), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, err
	}
	var genesis []byte
	genesis, err = d.frame(0, nil)
	if err != nil {
		return nil, err
	}
	d.last = rbjson.ByteDigest(genesis)
	if create {
		err = d.create(genesis)
	} else {
		err = d.replay(genesis)
	}
	if err != nil {
		return nil, err
	}
	s.log = d
	return s, nil
}

func private(f *os.File, dir bool) error {
	var st syscall.Stat_t
	if err := syscall.Fstat(int(f.Fd()), &st); err != nil {
		return err
	}
	if st.Uid == uint32(os.Geteuid()) && (dir && st.Mode == syscall.S_IFDIR|0700 ||
		!dir && st.Mode == syscall.S_IFREG|0600 && st.Nlink == 1) {
		return nil
	}
	return fmt.Errorf("anchor: unsafe permissions or type for %s", f.Name())
}

func (d *disk) fd() int { return int(d.dir.Fd()) }

func (d *disk) open(name string, flags int) (*os.File, error) {
	fd, err := syscall.Openat(d.fd(), name, flags|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	if err := private(f, false); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func (d *disk) read(name string) ([]byte, error) {
	f, err := d.open(name, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxWire+1))
	if len(b) > maxWire {
		return nil, ErrDamaged
	}
	return b, err
}

func (d *disk) close() error {
	var err error
	if d.file != nil {
		err = d.file.Close()
	}
	return errors.Join(err, d.dir.Close())
}

func (d *disk) frame(seq uint64, op *operation) ([]byte, error) {
	f := frame{Format: "render-anchor-journal/1", Epoch: d.store.cfg.Epoch, Capacity: d.store.cfg.Capacity, Seq: seq, Previous: d.last, Operation: op}
	return sign(&f, &f.Signature, d.store.sign)
}

// The tip is the publication point. Create can resume after a crash before
// publication if the journal is empty and the staged genesis matches.
func (d *disk) create(genesis []byte) error {
	if _, err := d.read(tipName); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return err
		}
		return fs.ErrExist
	}
	file, err := d.open(journalName, os.O_RDWR|os.O_APPEND)
	if err == nil {
		d.file = file
		if err := d.checkUnpublished(file, genesis); err != nil {
			return err
		}
	} else if errors.Is(err, fs.ErrNotExist) {
		if err := d.stage(genesis); err != nil {
			return err
		}
		d.file, err = d.open(journalName, os.O_RDWR|os.O_APPEND|os.O_CREATE|os.O_EXCL)
		if err != nil {
			return err
		}
	} else {
		return err
	}
	if err := d.io.sync(d.file); err != nil {
		return err
	}
	if err := d.io.sync(d.dir); err != nil {
		return err
	}
	return d.publish()
}

func (d *disk) checkUnpublished(file *os.File, genesis []byte) error {
	st, err := file.Stat()
	if err != nil {
		return err
	}
	staged, err := d.read(stageName)
	if err != nil || st.Size() != 0 || !bytes.Equal(staged, genesis) {
		return ErrDamaged
	}
	return nil
}

func (d *disk) write(f *os.File, b []byte) error {
	n, err := d.io.write(f, b)
	if err == nil && n != len(b) {
		return io.ErrShortWrite
	}
	return err
}

func (d *disk) stage(b []byte) error {
	f, err := d.open(stageName, os.O_RDWR|os.O_CREATE)
	if err != nil {
		return err
	}
	// Check ownership, type and link count before changing the file.
	if err = f.Truncate(0); err == nil {
		err = d.write(f, b)
	}
	if err == nil {
		err = d.io.sync(f)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return d.io.sync(d.dir)
}

func (d *disk) publish() error {
	if err := d.io.rename(d.fd(), stageName, d.fd(), tipName); err != nil {
		return err
	}
	return d.io.sync(d.dir)
}

func (d *disk) append(op operation, seq uint64) error {
	b, err := d.frame(seq, &op)
	if err != nil {
		return err
	}
	if err := d.stage(b); err != nil {
		return err
	}
	if err := d.write(d.file, append(bytes.Clone(b), '\n')); err != nil {
		return err
	}
	if err := d.io.sync(d.file); err != nil {
		return err
	}
	if err := d.publish(); err != nil {
		return err
	}
	d.last = rbjson.ByteDigest(b)
	return nil
}

func (d *disk) verifyFrame(b []byte) (frame, error) {
	var f frame
	if decode(b, &f) != nil || verify(d.store.pub, b, f.Signature) != nil ||
		f.Format != "render-anchor-journal/1" || f.Capacity != d.store.cfg.Capacity || f.Epoch != d.store.cfg.Epoch {
		return f, ErrDamaged
	}
	return f, nil
}

func (d *disk) replay(genesis []byte) error {
	tip, err := d.read(tipName)
	if errors.Is(err, fs.ErrNotExist) {
		// Only an unpublished creation can have a journal without a tip.
		f, openErr := d.open(journalName, os.O_RDONLY)
		if errors.Is(openErr, fs.ErrNotExist) {
			return err
		}
		if openErr != nil {
			return openErr
		}
		defer f.Close()
		if checkErr := d.checkUnpublished(f, genesis); checkErr != nil {
			return checkErr
		}
		return err
	}
	if err != nil {
		return err
	}
	t, err := d.verifyFrame(tip)
	if err != nil || t.Seq == 0 && !bytes.Equal(tip, genesis) {
		return ErrDamaged
	}
	d.file, err = d.open(journalName, os.O_RDWR|os.O_APPEND)
	if errors.Is(err, fs.ErrNotExist) {
		return errors.Join(ErrDamaged, err)
	}
	if err != nil {
		return err
	}
	in := bufio.NewReaderSize(d.file, maxWire+1)
	var committed int64
	for d.store.seq < t.Seq {
		line, err := in.ReadSlice('\n')
		if err != nil {
			return fmt.Errorf("%w at sequence %d: %w", ErrDamaged, d.store.seq+1, err)
		}
		b := line[:len(line)-1]
		f, err := d.next(b)
		if err != nil || f.Seq == t.Seq && !bytes.Equal(tip, b) {
			return ErrDamaged
		}
		if err := d.store.replayOperation(*f.Operation); err != nil {
			return err
		}
		d.last = rbjson.ByteDigest(b)
		committed += int64(len(line))
	}
	// A crash before the tip rename can leave part or all of exactly the
	// staged successor beyond the committed prefix. Reject unrelated bytes.
	tail, err := io.ReadAll(io.LimitReader(in, maxWire+2))
	if err != nil {
		return err
	}
	if len(tail) > 0 {
		pending, err := d.read(stageName)
		if err != nil {
			return errors.Join(ErrDamaged, err)
		}
		if _, err := d.next(pending); err != nil || !bytes.HasPrefix(append(pending, '\n'), tail) {
			return ErrDamaged
		}
		if err := d.file.Truncate(committed); err != nil {
			return err
		}
	}
	// Make the chosen prefix durable before discarding recovery evidence.
	if err := d.io.sync(d.file); err != nil {
		return err
	}
	if err := syscall.Unlinkat(d.fd(), stageName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return d.io.sync(d.dir)
}

func (d *disk) next(b []byte) (frame, error) {
	f, err := d.verifyFrame(b)
	if err != nil || f.Seq != d.store.seq+1 || f.Previous != d.last || f.Operation == nil {
		return f, ErrDamaged
	}
	return f, nil
}

func (s *Store) replayOperation(op operation) error {
	var r Record
	switch op.Kind {
	case "enroll":
		id, err := rbsig.KeyID(op.Public)
		if err != nil || id != op.KeyID || s.slots[id] != nil || op.Record != nil || op.Receipt != nil {
			return ErrDamaged
		}
	case "retire":
		sl := s.slots[op.KeyID]
		if sl == nil || sl.Retired || op.Public != nil || op.Record != nil || op.Receipt != nil {
			return ErrDamaged
		}
	case "advance":
		rec, sl, reason := s.classify(op.Record)
		if reason != "" || rec.BrokerKeyID != op.KeyID || bytes.Equal(sl.record, op.Record) || op.Public != nil {
			return ErrDamaged
		}
		a, err := VerifyAdvance(s.pub, s.cfg.Epoch, op.Record, op.Receipt)
		if err != nil || a.Format != receiptFormat || a.StoreSeq != s.seq+1 {
			return ErrDamaged
		}
		r = rec
	default:
		return ErrDamaged
	}
	s.apply(op, r)
	return nil
}
