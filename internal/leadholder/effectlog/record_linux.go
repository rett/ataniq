package effectlog

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
)

const formatVersion = 1

// maxLine bounds one encoded line, with its checksum and newline. The longest
// real line (a consume with a 128-byte ID, a digest and an outcome) is about
// 300 bytes.
const maxLine = 512

// A consume line carries at most an ID, a digest and an outcome; an outcome
// line follows an entry at most twice. So an entry takes at most three lines.
const linesPerEntry = 3

func maxFileBytes(maxEntries int) int64 {
	return maxLine + int64(maxEntries)*linesPerEntry*maxLine
}

type record struct {
	T       string `json:"t"`
	V       int    `json:"v,omitempty"`
	Store   string `json:"s,omitempty"`
	Floor   uint64 `json:"f,omitempty"`
	Epoch   uint64 `json:"e,omitempty"`
	ID      string `json:"i,omitempty"`
	Digest  string `json:"d,omitempty"`
	Outcome string `json:"o,omitempty"`
}

func frame(r record) []byte {
	payload, err := json.Marshal(r)
	if err != nil {
		panic(err) // a struct of strings and integers cannot fail
	}
	line := fmt.Appendf(nil, "%08x %s\n", crc32.ChecksumIEEE(payload), payload)
	if len(line) > maxLine {
		panic("effectlog: record over the line bound")
	}
	return line
}

func encodeHeader(storeID string, floor uint64) []byte {
	return frame(record{T: "h", V: formatVersion, Store: storeID, Floor: floor})
}

func encodeConsume(e Entry) []byte {
	return frame(record{T: "c", Epoch: e.Epoch, ID: e.ID, Digest: hex.EncodeToString(e.Digest[:])})
}

func encodeOutcome(epoch uint64, id string, o Outcome) []byte {
	return frame(record{T: "o", Epoch: epoch, ID: id, Outcome: string(o)})
}

var errBadLine = errors.New("bad line")

// unframe checks the checksum and reads the record. It accepts only the
// canonical encoding, so no unknown field, trailing byte or reordering passes.
func unframe(line []byte) (record, error) {
	var r record
	if len(line) < 10 || line[8] != ' ' || len(line) > maxLine {
		return r, errBadLine
	}
	payload := line[9:]
	if string(line[:8]) != fmt.Sprintf("%08x", crc32.ChecksumIEEE(payload)) {
		return r, errBadLine
	}
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return r, errBadLine
	}
	canon, err := json.Marshal(r)
	if err != nil || !bytes.Equal(canon, payload) {
		return r, errBadLine
	}
	return r, nil
}

func validStoreID(s string) bool {
	if len(s) != 32 {
		return false
	}
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 16 && hex.EncodeToString(b) == s
}

// state is the result of a replay.
type state struct {
	storeID   string
	epoch     uint64
	entries   map[string]*Entry
	order     []string
	validSize int64 // bytes up to and including the last complete line
}

// replay reads a whole file. A final segment without a newline is a torn
// write and is left out of validSize; every other defect is ErrCorrupt.
func replay(data []byte) (state, error) {
	st := state{entries: make(map[string]*Entry)}
	corrupt := func(n int, why string) (state, error) {
		return state{}, fmt.Errorf("%w: line %d: %s", ErrCorrupt, n, why)
	}
	var off int64
	n := 0
	for len(data) > 0 {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break // torn tail
		}
		n++
		line := data[:i+1]
		data = data[i+1:]
		off += int64(len(line))
		r, err := unframe(line[:i])
		if err != nil {
			return corrupt(n, "checksum or record")
		}
		if n == 1 {
			if r.T != "h" || r.V != formatVersion || !validStoreID(r.Store) || r.Epoch != 0 || r.ID != "" || r.Digest != "" || r.Outcome != "" {
				return corrupt(n, "header")
			}
			st.storeID, st.epoch = r.Store, r.Floor
			st.validSize = off
			continue
		}
		if r.Epoch == 0 || r.Epoch < st.epoch || r.V != 0 || r.Store != "" || r.Floor != 0 || !validID(r.ID) {
			return corrupt(n, "epoch or ID")
		}
		if r.Epoch > st.epoch {
			// Entries of a lower epoch are forgotten, as advance does. Compaction
			// normally makes this unreachable; the replay stays total.
			st.epoch = r.Epoch
			st.entries = make(map[string]*Entry)
			st.order = nil
		}
		switch r.T {
		case "c":
			var d Digest
			b, err := hex.DecodeString(r.Digest)
			if err != nil || len(b) != len(d) || hex.EncodeToString(b) != r.Digest {
				return corrupt(n, "digest")
			}
			copy(d[:], b)
			if d == (Digest{}) {
				return corrupt(n, "digest")
			}
			if _, dup := st.entries[r.ID]; dup {
				return corrupt(n, "duplicate ID")
			}
			o := Outcome(r.Outcome)
			if o == "" {
				o = OutcomeConsumed
			} else if !knownOutcome(o) {
				return corrupt(n, "outcome")
			}
			st.entries[r.ID] = &Entry{Epoch: r.Epoch, ID: r.ID, Digest: d, Outcome: o}
			st.order = append(st.order, r.ID)
		case "o":
			e, ok := st.entries[r.ID]
			if !ok || r.Digest != "" {
				return corrupt(n, "outcome for an unknown ID")
			}
			if !allowed(e.Outcome, Outcome(r.Outcome)) {
				return corrupt(n, "illegal transition")
			}
			e.Outcome = Outcome(r.Outcome)
		default:
			return corrupt(n, "record type")
		}
		st.validSize = off
	}
	if n == 0 {
		return state{}, fmt.Errorf("%w: no header", ErrCorrupt)
	}
	return st, nil
}
