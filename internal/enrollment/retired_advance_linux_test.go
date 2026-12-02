package enrollment

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	cp "ataniq/internal/checkpoint"
)

func init() {
	addLaunchLogCases(launchLogCase{"AdvanceRetiredStops", testAdvanceRetiredStops})
}

// testAdvanceRetiredStops: an advance whose read finds the slot retired
// answers Retired, stages and appends nothing, and stops the store as a
// WitnessView read does: the installed view is still the old active one, yet
// no bind reaches the issuing code after it (N1 section 2.4).
func testAdvanceRetiredStops(t *testing.T) {
	l := newLfix(t)
	s := l.readyOpen(t, nil)
	line := l.bindOK(t, s, reqID(1), "project").Line
	e := l.seed(t, s, "second")
	m := cp.Mutation{ID: id(), Expected: l.state(t)}
	_, err := l.w.Administration().Retire(l.ctx, cp.Retirement{Mutation: m, DispositionDigest: strings.Repeat("b", 64)})
	check(t, err)
	if _, ok := s.LastWitnessView(); !ok {
		t.Fatal("the case needs the old view still installed")
	}
	ledger := contents(t, l.ledgerPath())

	_, err = AppendAndAdvance(l.ctx, s, e)
	want(t, err, Retired)
	var re *Error
	if !errors.As(err, &re) || re.Reason != Retired {
		t.Fatalf("the advance answered %v", err)
	}
	if !bytes.Equal(contents(t, l.ledgerPath()), ledger) {
		t.Fatal("a refused advance appended to the ledger")
	}
	if _, err := os.Lstat(l.stagePath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused advance staged a record", err)
	}

	calls := 0
	_, err = l.tryBind(s, reqID(2), "project", &calls)
	want(t, err, WitnessFenced)
	if calls != 0 || l.records(t) != 1 {
		t.Fatal("a retired store issued")
	}
	_, err = s.Ledger()
	want(t, err, Closed)
	if got, _, found, err := s.LookupLaunch(l.ctx, reqID(1)); err != nil || !found || !bytes.Equal(got, line) {
		t.Fatal("lookup on a retired store", err)
	}
}
