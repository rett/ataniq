package rbstate_test

import (
	"bytes"
	"crypto/ed25519"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbstate"
	"ataniq/internal/renderbroker/witnessd"
)

// The witness judge of the core's tests (rbstate.WitnessJudge, halt_test.go):
// witnessd's own journal in a temporary folder, reached in process.
func init() { rbstate.WitnessJudge = judge }

// judge opens a witness in a private folder under t's temporary folder,
// holding seed as the owner's amendment of a new broker's genesis.
func judge(t *testing.T, seed []byte, key ed25519.PublicKey) rbstate.Witness {
	t.Helper()
	doc, err := rbstate.ParseWitness(seed)
	if err != nil {
		t.Fatal(err)
	}
	first, err := (&rbstate.WitnessDoc{Version: rbstate.WitnessVersion, Generation: 1, Policy: doc.Policy,
		Envelopes: map[string]*rbstate.WitnessEntry{}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "witness-state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	w, err := witnessd.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Genesis(0, first, key); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := witnessd.Amend(dir, seed); err != nil {
		t.Fatal(err)
	}
	if w, err = witnessd.Open(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	return judged{w}
}

// judged sends each save as the witness client does (witnessd client.go
// SaveWitness): a generation when only the generation rose by one, a commit
// when only prepared summaries were marked committed, a prepare otherwise.
type judged struct{ w *witnessd.Witness }

func (j judged) LoadWitness() ([]byte, error) {
	s, err := j.w.Read(0)
	return s.Witness, err
}

func (j judged) SaveWitness(wire []byte, ev rbstate.Evidence) error {
	s, err := j.w.Read(0)
	if err != nil {
		return err
	}
	cur, err := rbstate.ParseWitness(s.Witness)
	if err != nil {
		return err
	}
	next, err := rbstate.ParseWitness(wire)
	if err != nil {
		return err
	}
	var got witnessd.State
	switch {
	case raisedOnly(cur, wire):
		got, err = j.w.NextGeneration(s.Seq)
	case committedOnly(s.Witness, cur, next):
		got, err = j.w.Commit(s.Seq, wire)
	default:
		got, err = j.w.Prepare(s.Seq, wire, ev)
	}
	if err != nil {
		return err
	}
	if got.Digest != rbjson.ByteDigest(wire) {
		return fmt.Errorf("the witness holds %s, not the saved document", got.Digest)
	}
	return nil
}

// raisedOnly tells whether wire is cur with only the generation raised by
// one.
func raisedOnly(cur *rbstate.WitnessDoc, wire []byte) bool {
	c, err := cur.Clone()
	if err != nil {
		return false
	}
	c.Generation++
	want, err := c.Encode()
	return err == nil && bytes.Equal(want, wire)
}

// committedOnly tells whether next is cur with at least one prepared
// current summary marked committed and nothing else changed.
func committedOnly(curWire []byte, cur, next *rbstate.WitnessDoc) bool {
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
	wire, err := back.Encode()
	return flipped > 0 && err == nil && bytes.Equal(wire, curWire)
}
