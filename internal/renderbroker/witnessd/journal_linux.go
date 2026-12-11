package witnessd

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"syscall"

	"ataniq/internal/renderbroker/rbjson"
)

// JournalName is the journal's file name in the state folder.
const JournalName = "journal"

// journalFormat is the format every mark names.
const journalFormat = "render-witness-journal/1"

// maxJournalBytes bounds the journal an open reads.
const maxJournalBytes = 1 << 31

var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// mark is one line of the journal. Its members are in canonical order.
type mark struct {
	BrokerKey  ed25519.PublicKey `json:"broker_key,omitempty"`
	Format     string            `json:"format"`
	Generation int64             `json:"generation"`
	Kind       string            `json:"kind"`
	Prev       *string           `json:"prev"`
	Seq        int64             `json:"seq"`
	Witness    *string           `json:"witness"`
}

// witness is the digest the mark names, "" for none.
func (m *mark) witness() string {
	if m == nil || m.Witness == nil {
		return ""
	}
	return *m.Witness
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// encode returns the mark's line, without its newline, in canonical form.
func (m mark) encode() ([]byte, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return rbjson.Canonicalize(raw)
}

func lineHash(line []byte) string {
	sum := sha256.Sum256(line)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// journal is the open journal file. Its file is opened for appending; every
// mark is written in one call and synced before the document changes.
type journal struct {
	f *os.File
	// heads holds the hash of every mark, by sequence - 1.
	heads     [][sha256.Size]byte
	brokerKey ed25519.PublicKey // from the most recent genesis
	// last and prev are the last two marks; nil when absent.
	last, prev *mark
	// beforePrev is the document an abandon of prev must restore.
	beforePrev string
	size       int64
}

func (j *journal) seq() int64 { return int64(len(j.heads)) }

// head is the hash of the last mark, "" for an empty journal.
func (j *journal) head() string { return j.at(j.seq()) }

// at is the hash of the mark at seq, "" when there is none.
func (j *journal) at(seq int64) string {
	if seq < 1 || seq > j.seq() {
		return ""
	}
	return "sha256:" + hex.EncodeToString(j.heads[seq-1][:])
}

// openJournal opens or creates the journal in the state folder held open as
// dir, checks every mark and the chain, and drops a last line cut short.
func openJournal(dir *os.File) (_ *journal, err error) {
	fd, err := syscall.Openat(int(dir.Fd()), JournalName,
		syscall.O_RDWR|syscall.O_APPEND|syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, fmt.Errorf("%w: the journal is a symbolic link", ErrNotPrivate)
		}
		return nil, fmt.Errorf("witnessd: open the journal: %w", err)
	}
	f := os.NewFile(uintptr(fd), JournalName)
	defer func() {
		if err != nil {
			f.Close()
		}
	}()
	if err := checkPrivate(fd, false, "the journal"); err != nil {
		return nil, err
	}
	if err := dir.Sync(); err != nil {
		return nil, fmt.Errorf("witnessd: sync the state folder: %w", err)
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return nil, err
	}
	if st.Size > maxJournalBytes {
		return nil, fmt.Errorf("%w: the journal holds %d bytes", ErrDamaged, st.Size)
	}
	data := make([]byte, st.Size)
	if _, err := io.ReadFull(io.NewSectionReader(f, 0, st.Size), data); err != nil {
		return nil, fmt.Errorf("witnessd: read the journal: %w", err)
	}
	j := &journal{f: f}
	whole := bytes.LastIndexByte(data, '\n') + 1
	if whole > 0 {
		for i, line := range bytes.Split(data[:whole-1], []byte{'\n'}) {
			m, err := j.check(line)
			if err != nil {
				return nil, fmt.Errorf("%w: journal line %d: %w", ErrDamaged, i+1, err)
			}
			j.push(m, line)
		}
	}
	if whole < len(data) {
		// A last line cut short: its write never completed, so it was never
		// synced and its change never reached the document.
		if err := f.Truncate(int64(whole)); err != nil {
			return nil, fmt.Errorf("witnessd: drop the journal's cut line: %w", err)
		}
		if err := f.Sync(); err != nil {
			return nil, fmt.Errorf("witnessd: sync the journal: %w", err)
		}
	}
	j.size = int64(whole)
	return j, nil
}

// check reads one line as the next mark of the chain.
func (j *journal) check(line []byte) (*mark, error) {
	var m mark
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil {
		return nil, err
	}
	if d.More() {
		return nil, errors.New("trailing data")
	}
	again, err := m.encode()
	if err != nil || !bytes.Equal(again, line) {
		return nil, errors.New("not a canonical mark")
	}
	switch {
	case m.Kind == MarkGenesis && len(m.BrokerKey) != ed25519.PublicKeySize:
		return nil, ErrBrokerKey
	case m.Kind != MarkGenesis && m.BrokerKey != nil:
		return nil, errors.New("broker key outside genesis")
	case m.Format != journalFormat:
		return nil, errors.New("unknown format")
	case !markKinds[m.Kind]:
		return nil, fmt.Errorf("unknown kind %q", m.Kind)
	case m.Seq != j.seq()+1:
		return nil, fmt.Errorf("sequence %d, not %d", m.Seq, j.seq()+1)
	case (m.Prev == nil) != (j.seq() == 0) || (m.Prev != nil && *m.Prev != j.head()):
		return nil, errors.New("not chained to the mark before it")
	case m.Witness != nil && !digestPattern.MatchString(*m.Witness):
		return nil, errors.New("not a document digest")
	case m.Generation < 0:
		return nil, errors.New("negative generation")
	}
	return &m, nil
}

func (j *journal) push(m *mark, line []byte) {
	if m.Kind == MarkGenesis {
		j.brokerKey = bytes.Clone(m.BrokerKey)
	}
	j.heads = append(j.heads, sha256.Sum256(line))
	j.beforePrev, j.prev, j.last = j.prev.witness(), j.last, m
}

// next is the mark that follows the journal: kind, the generation and the
// digest of the document after it.
func (j *journal) next(kind string, generation int64, witness string) mark {
	return nextMark(j.seq(), j.head(), kind, generation, witness)
}

func nextMark(seq int64, head, kind string, generation int64, witness string) mark {
	return mark{Format: journalFormat, Generation: generation, Kind: kind, Prev: optional(head),
		Seq: seq + 1, Witness: optional(witness)}
}

// append writes m in one call and syncs the journal. An error leaves the
// journal unknown: the caller stops serving.
func (j *journal) append(m mark, at func(string) error) error {
	line, err := m.encode()
	if err != nil {
		return err
	}
	if err := at("journal write"); err != nil {
		return err
	}
	n, err := j.f.Write(append(line, '\n'))
	if err != nil {
		return fmt.Errorf("witnessd: write the journal: %w", err)
	}
	if n != len(line)+1 {
		return errors.New("witnessd: the journal was written in part")
	}
	if err := at("journal sync"); err != nil {
		return err
	}
	if err := j.f.Sync(); err != nil {
		return fmt.Errorf("witnessd: sync the journal: %w", err)
	}
	j.size += int64(n)
	j.push(&m, line)
	return nil
}

func (j *journal) close() error { return j.f.Close() }

// checkPrivate refuses what is not this user's own plain file or folder, or
// what the group or others can reach.
func checkPrivate(fd int, dir bool, what string) error {
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return fmt.Errorf("witnessd: %s: %w", what, err)
	}
	want, kind := uint32(syscall.S_IFREG), "file"
	if dir {
		want, kind = syscall.S_IFDIR, "folder"
	}
	switch {
	case st.Mode&syscall.S_IFMT != want:
		return fmt.Errorf("%w: %s is not a plain %s", ErrNotPrivate, what, kind)
	case int(st.Uid) != os.Geteuid():
		return fmt.Errorf("%w: %s belongs to user %d", ErrNotPrivate, what, st.Uid)
	case st.Mode&0o077 != 0:
		return fmt.Errorf("%w: %s has mode %04o", ErrNotPrivate, what, st.Mode&0o7777)
	}
	return nil
}
