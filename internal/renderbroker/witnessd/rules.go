package witnessd

import (
	"bytes"
	"errors"
	"fmt"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbstate"
)

// The kinds of journal mark.
const (
	// MarkGenesis records the first document of an empty witness.
	MarkGenesis = "genesis"
	// MarkPrepare records a change: the prepared summaries of a write, or a
	// change that names no envelope.
	MarkPrepare = "prepare"
	// MarkCommit marks prepared summaries committed, and changes nothing
	// else.
	MarkCommit = "commit"
	// MarkGeneration raises the instance generation by one.
	MarkGeneration = "generation"
	// MarkAbandon records, at an open, that the last change never reached
	// the document, and names the document as it is.
	MarkAbandon = "abandon"
	// MarkAmend records an owner's offline replacement of the document
	// (Amend).
	MarkAmend = "amend"
)

var markKinds = map[string]bool{MarkGenesis: true, MarkPrepare: true, MarkCommit: true, MarkGeneration: true,
	MarkAbandon: true, MarkAmend: true}

// ErrHistory refuses a change that would rewrite the witness's history.
// Nothing is written.
var ErrHistory = errors.New("witnessd: the change would rewrite the witness's history")

func history(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrHistory, fmt.Sprintf(format, a...))
}

// digest is the sha256 of a document's bytes, "" for none.
func digest(wire []byte) string {
	if wire == nil {
		return ""
	}
	return rbjson.ByteDigest(wire)
}

// parse reads a witness document, which must be canonical.
func parse(wire []byte) (*rbstate.WitnessDoc, error) {
	w, err := rbstate.ParseWitness(wire)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMalformed, err)
	}
	return w, nil
}

// checkGenesis accepts only a new broker's witness: generation 1, no clock
// floor, audit 0 and no envelope.
func checkGenesis(next *rbstate.WitnessDoc) error {
	switch {
	case next.Generation != 1:
		return history("a first document has generation %d, not 1", next.Generation)
	case next.LastTime != nil:
		return history("a first document has a clock floor")
	case next.Audit != 0:
		return history("a first document has audit sequence %d", next.Audit)
	case len(next.Envelopes) != 0:
		return history("a first document holds %d envelopes", len(next.Envelopes))
	}
	return nil
}

// checkChange refuses a change from cur to next that would rewrite history
// (the package comment lists the rules). The generation is compared by the
// caller: a prepare and a commit keep it, an amendment never lowers it.
func checkChange(cur, next *rbstate.WitnessDoc) error {
	if cur.LastTime != nil && (next.LastTime == nil || rbstate.Behind(cur, *next.LastTime)) {
		return history("the clock floor would go back")
	}
	if next.Audit < cur.Audit {
		return history("the audit sequence would go back from %d to %d", cur.Audit, next.Audit)
	}
	for id, we := range cur.Envelopes {
		nwe := next.Envelopes[id]
		if nwe == nil {
			return history("envelope %s would be removed", id)
		}
		if we.Retired != nil && !keepsRetirement(cur, next, *we.Retired, nwe.Retired) {
			return history("envelope %s: its retirement would be lifted or moved", id)
		}
		if was := committedHead(we); committedHead(nwe) < was {
			return history("envelope %s: its committed head would go back from %d", id, was)
		}
	}
	return nil
}

// keepsRetirement tells whether a retirement by was kept as now: the same,
// or moved to an envelope the change witnesses for the first time (a
// successor that replaces a stranded one retires the predecessor anew).
func keepsRetirement(cur, next *rbstate.WitnessDoc, by string, now *string) bool {
	switch {
	case now == nil:
		return false
	case *now == by:
		return true
	}
	_, before := cur.Envelopes[*now]
	_, after := next.Envelopes[*now]
	return !before && after
}

// committedHead is the receipt sequence of an envelope's committed summary:
// the current one when it is committed, else the previous one. It is -1 for
// a summary with no receipt, and -2 for none.
func committedHead(we *rbstate.WitnessEntry) int64 {
	s := we.Current
	if s == nil || !s.Committed {
		s = we.Previous
	}
	switch {
	case s == nil:
		return -2
	case s.Head == nil:
		return -1
	}
	return s.Head.Sequence
}

// isCommit tells whether next is cur with at least one prepared current
// summary marked committed and nothing else changed.
func isCommit(curWire []byte, cur, next *rbstate.WitnessDoc) bool {
	back, err := next.Clone()
	if err != nil {
		return false
	}
	flipped := 0
	for id, nwe := range back.Envelopes {
		cwe := cur.Envelopes[id]
		if cwe == nil || cwe.Current == nil || cwe.Current.Committed || nwe.Current == nil || !nwe.Current.Committed {
			continue
		}
		nwe.Current.Committed = false
		flipped++
	}
	if flipped == 0 {
		return false
	}
	wire, err := back.Encode()
	return err == nil && bytes.Equal(wire, curWire)
}

// raised is cur with the generation raised by one.
func raised(cur *rbstate.WitnessDoc) ([]byte, *rbstate.WitnessDoc, error) {
	next, err := cur.Clone()
	if err != nil {
		return nil, nil, err
	}
	next.Generation++
	wire, err := next.Encode()
	if err != nil {
		return nil, nil, err
	}
	return wire, next, nil
}

// isGeneration tells whether next is cur with only the generation raised by
// one.
func isGeneration(curWire []byte, cur, next *rbstate.WitnessDoc, nextWire []byte) bool {
	if next.Generation != cur.Generation+1 {
		return false
	}
	want, _, err := raised(cur)
	return err == nil && bytes.Equal(want, nextWire)
}

// classify names the request that turns the witness cur into next: genesis
// on an empty witness, generation, commit or prepare.
func classify(curWire []byte, cur *rbstate.WitnessDoc, nextWire []byte, next *rbstate.WitnessDoc) string {
	switch {
	case curWire == nil:
		return MarkGenesis
	case isGeneration(curWire, cur, next, nextWire):
		return MarkGeneration
	case isCommit(curWire, cur, next):
		return MarkCommit
	}
	return MarkPrepare
}
