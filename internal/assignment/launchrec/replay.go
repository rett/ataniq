package launchrec

import (
	"bytes"
	"crypto/ed25519"
	"math"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/wire"
)

// roleKey is what the epoch counters count: a role of a row. A coordinator is
// counted apart from its lead because its role text differs.
type roleKey struct {
	key  assignment.Key
	role string
}

// Log is the launch log replayed: its header, its chain head, the latest
// launch of each (key, role) and the index of request IDs. It is built by
// Replay and grown by Append, one rule for both, and holds no file. It is not
// safe for concurrent use: the launch log store holds its own lock.
type Log struct {
	header     Header
	headerHash string
	pub        ed25519.PublicKey

	lines   [][]byte
	records []Record
	chain   string // the chain hash of the last record, or the header hash
	ledger  uint64 // the ledger sequence of the last record

	latest    map[roleKey]int
	byRequest map[string]int
}

// SplitTorn splits file after its last LF: complete is every whole line and
// tail is the bytes after the last LF, a line that was never acknowledged
// because the reply follows the sync. Both alias file. A file with no LF is all
// tail, and a complete file has an empty tail.
func SplitTorn(file []byte) (complete, tail []byte) {
	i := bytes.LastIndexByte(file, '\n')
	return file[:i+1], file[i+1:]
}

func corrupt(seq uint64, check string, cause error) *Error {
	e := fail(ReasonCorrupt, "record %d: %s", seq, check)
	e.cause = cause
	return e
}

func corruptHeader(check string, cause error) *Error {
	e := fail(ReasonCorrupt, "header: %s", check)
	e.cause = cause
	return e
}

// Replay rebuilds the Log from the whole file, in N1's order. Every line must
// end in LF: a final line without one is ReasonTorn, with the byte offset of
// the cut in Error.Offset, so that the launch log store can move it aside;
// this package never truncates or writes. Then each failure is ReasonCorrupt
// with a detail that names the check and the record's sequence:
//
//  1. the header decodes, key_id is the pinned key's, and the header names the
//     ledger;
//  2. each record: signature, unit derivation, sequence from 1 with no gap,
//     previous_hash (the header hash for record 1, then the previous chain
//     hash), log_id, and key.home equal to the header's authority;
//  3. ledger.ledger_id is the header's, ledger.sequence never decreases and
//     never exceeds at.Sequence;
//  4. role_epoch rises strictly per (key, role);
//  5. supersedes is null for the first launch of (key, role) and otherwise
//     names the role's latest role_epoch and launch_intent;
//  6. request_id was not used by an earlier record.
//
// pub is the home key the caller pinned. Replay verifies every signature and
// trusts nothing in the file but what those checks establish.
func Replay(file []byte, pub ed25519.PublicKey, ledger assignment.Header, at assignment.Checkpoint) (*Log, error) {
	complete, tail := SplitTorn(file)
	if len(tail) > 0 {
		e := fail(ReasonTorn, "the last line has no final LF, at offset %d", len(complete))
		e.Offset = len(complete)
		return nil, e
	}
	if len(complete) == 0 {
		return nil, corruptHeader("the log is empty", nil)
	}
	headerLine, rest, _ := bytes.Cut(complete, []byte("\n"))
	headerLine = complete[:len(headerLine)+1]
	h, err := DecodeHeader(headerLine)
	if err != nil {
		return nil, corruptHeader("does not decode", err)
	}
	if wire.KeyID(pub) != h.KeyID {
		return nil, corruptHeader("key_id is not the pinned key's", nil)
	}
	if err := h.MatchLedger(ledger); err != nil {
		return nil, corruptHeader("names another ledger", err)
	}
	l := &Log{
		header:     h,
		headerHash: HeaderHash(headerLine),
		pub:        pub,
		latest:     map[roleKey]int{},
		byRequest:  map[string]int{},
	}
	l.chain = l.headerHash
	for len(rest) > 0 {
		i := bytes.IndexByte(rest, '\n')
		if err := l.Append(rest[:i+1], at); err != nil {
			return nil, err
		}
		rest = rest[i+1:]
	}
	return l, nil
}

// Append applies checks 2 to 6 of Replay to one more line, so that the home
// and the daemon's catch-up keep one rule. The line is a whole record line with
// its LF. A refused Append leaves the Log unchanged.
func (l *Log) Append(line []byte, at assignment.Checkpoint) error {
	n := uint64(len(l.records)) + 1
	r, err := VerifySignature(l.pub, line)
	if err != nil {
		return corrupt(n, "signature", err)
	}
	if err := CheckUnit(r); err != nil {
		return corrupt(n, "unit", err)
	}
	switch {
	case r.Sequence != n:
		return corrupt(n, "sequence is not the next one", nil)
	case r.PreviousHash != l.chain:
		return corrupt(n, "previous_hash is not the chain head", nil)
	case r.LogID != l.header.LogID:
		return corrupt(n, "log_id is another log's", fail(ReasonForeignLog, "log_id: differs from the header's"))
	case r.Key.Home != l.header.Authority:
		return corrupt(n, "key.home is not the header's authority", nil)
	case r.Ledger.LedgerID != l.header.LedgerID:
		return corrupt(n, "ledger.ledger_id is not the header's", nil)
	case r.Ledger.Sequence < l.ledger:
		return corrupt(n, "ledger.sequence falls below the previous record's", nil)
	case r.Ledger.Sequence > at.Sequence:
		return corrupt(n, "ledger.sequence is above the ledger checkpoint", nil)
	}
	rk := roleKey{r.Key, r.Role}
	last, seen := l.latest[rk]
	if seen {
		prev := l.records[last]
		switch {
		case r.RoleEpoch <= prev.RoleEpoch:
			return corrupt(n, "role_epoch does not rise for its role", nil)
		case r.Supersedes == nil || r.Supersedes.RoleEpoch != prev.RoleEpoch || r.Supersedes.LaunchIntent != prev.LaunchIntent:
			return corrupt(n, "supersedes is not the role's latest launch", nil)
		}
	} else if r.Supersedes != nil {
		return corrupt(n, "supersedes is set for the first launch of its role", nil)
	}
	if _, used := l.byRequest[r.RequestID]; used {
		return corrupt(n, "request_id was used by an earlier record", nil)
	}

	l.lines = append(l.lines, bytes.Clone(line))
	l.records = append(l.records, r)
	l.chain = ChainHash(line)
	l.ledger = r.Ledger.Sequence
	l.latest[rk] = len(l.records) - 1
	l.byRequest[r.RequestID] = len(l.records) - 1
	return nil
}

// Header returns the log's header.
func (l *Log) Header() Header { return l.header }

// Head returns the sequence and the chain hash of the last record. A log with
// no record has sequence 0 and the header hash.
func (l *Log) Head() (sequence uint64, chainHash string) {
	return uint64(len(l.records)), l.chain
}

// Latest returns the latest launch of a role of a row.
func (l *Log) Latest(key assignment.Key, role string) (Record, bool) {
	i, ok := l.latest[roleKey{key, role}]
	if !ok {
		return Record{}, false
	}
	return l.records[i].clone(), true
}

// Lookup returns the record that has the request ID and its stored line, byte
// for byte, with its LF: the reply to a retry after a lost reply.
func (l *Log) Lookup(requestID string) (Record, []byte, bool) {
	i, ok := l.byRequest[requestID]
	if !ok {
		return Record{}, nil, false
	}
	return l.records[i].clone(), bytes.Clone(l.lines[i]), true
}

// Since returns the stored lines of the records after sequence seq, in order,
// at most limit of them. A limit of 0 or less returns none.
func (l *Log) Since(seq uint64, limit int) [][]byte {
	if limit <= 0 || seq >= uint64(len(l.lines)) {
		return nil
	}
	rest := l.lines[seq:]
	if len(rest) > limit {
		rest = rest[:limit]
	}
	out := make([][]byte, len(rest))
	for i, line := range rest {
		out[i] = bytes.Clone(line)
	}
	return out
}

// NextEpoch returns the role epoch the home draws for the next launch of a role
// of a row: the last one plus one, and 1 for a role not yet in the log. A
// role at the largest epoch gets ReasonEpochExhausted.
func (l *Log) NextEpoch(key assignment.Key, role string) (uint64, error) {
	i, ok := l.latest[roleKey{key, role}]
	if !ok {
		return 1, nil
	}
	last := l.records[i].RoleEpoch
	if last == math.MaxUint64 {
		return 0, fail(ReasonEpochExhausted, "role_epoch: the role is at the largest epoch")
	}
	return last + 1, nil
}
