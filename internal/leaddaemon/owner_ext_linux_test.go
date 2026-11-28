//go:build linux && ataniq_ownerchannel

package leaddaemon

import (
	"context"
	"encoding/json"
	"testing"

	"ataniq/internal/approval/ownerchannel"
	"ataniq/internal/approval/ownerwire"
)

// newSeatOnlyRig starts the daemon with the owner channel's SeatOnly set: a
// daemon whose desk is never a decider.
func newSeatOnlyRig(t *testing.T) *ownerRig {
	t.Helper()
	r := newUnstartedOwnerRig(t)
	r.oc.SeatOnly = true
	r.run = r.e.startDaemon(r.config())
	return r
}

// TestDeskNeverDeciderDaemon: on a daemon whose channel has SeatOnly set the console that
// holds the decider's place sends owner.decide and is refused "seat-only",
// with the text "decide on the seat"; the service sees no decision, and
// nothing is journaled. The decider's place is still given and the pairing
// writes still work, because they need it.
func TestDeskNeverDeciderDaemon(t *testing.T) {
	r := newSeatOnlyRig(t)
	fakePairService(r.svc)
	c := r.dial()
	r.mustBeDecider(c, ownerSession)

	_, err := r.decide(c, ownerFrame("ap-one"))
	ce := wantOwnerCode(t, err, "seat-only")
	if ce.Message != "decide on the seat" {
		t.Fatalf("the refusal says %q", ce.Message)
	}
	if got := r.svc.decided(); len(got) != 0 {
		t.Fatalf("the service saw %d decisions", len(got))
	}

	// A connection that is not the decider is refused the same way, and the
	// service is not asked to journal its frame either.
	other := r.dial()
	_, err = r.decide(other, ownerFrame("ap-two"))
	wantOwnerCode(t, err, "seat-only")
	if got := r.svc.decided(); len(got) != 0 {
		t.Fatalf("the service saw %d decisions", len(got))
	}
	for _, call := range r.svc.called() {
		if call == "decide" {
			t.Fatalf("the service was asked to decide: %v", r.svc.called())
		}
	}

	// Both refusals are told from a not-decider refusal by their counter.
	r.wantCounts(map[string]uint64{"granted": 1})
	if got := r.oc.Counts().DecisionSeatOnly.Load(); got != 2 {
		t.Fatalf("%d seat-only refusals counted, want 2", got)
	}

	// The rest of the channel is the service's, unchanged.
	var start ownerwire.PairStartResult
	if err := c.Call(ownerCtx(t), ownerwire.OpPairStart, ownerwire.PairStartParams{Replace: true}, &start); err != nil || start.Code != pairTestCode {
		t.Fatalf("pair-start: %v, %v", start, err)
	}
	if err := c.Call(ownerCtx(t), ownerwire.OpBeat, nil, nil); err != nil {
		t.Fatalf("beat: %v", err)
	}
	var list ownerwire.Listing
	if err := c.Call(ownerCtx(t), ownerwire.OpList, nil, &list); err != nil {
		t.Fatalf("list: %v", err)
	}
	if res, err := r.askDecider(c, ownerConsoleClient, ownerSession); err != nil || !res.Decider {
		t.Fatalf("the decider's place was lost: %+v, %v", res, err)
	}
	if got := len(r.svc.decided()); got != 0 {
		t.Fatalf("the service saw %d decisions", got)
	}
}

// TestZeroDecideDaemonFloodIsBounded: frames sent past DecisionRefusalBound end
// the connection, as a connection that is not the decider is ended, and none
// of them, a malformed frame included, reaches the service.
func TestZeroDecideDaemonFloodIsBounded(t *testing.T) {
	r := newSeatOnlyRig(t)
	c := r.dial()
	r.mustBeDecider(c, ownerSession)
	for i := 0; i < DecisionRefusalBound; i++ {
		_, err := r.decide(c, ownerFrame("ap-noise"))
		wantOwnerCode(t, err, "seat-only")
	}
	if r.oc.Counts().DecisionFlooded.Load() != 0 {
		t.Fatal("closed within the bound")
	}
	if _, err := r.decide(c, ownerFrame("ap-noise")); err == nil {
		t.Fatal("a frame past the bound was taken")
	}
	if err := c.Call(context.Background(), ownerwire.OpDecide, json.RawMessage(`{"nonsense":1}`), nil); err == nil {
		t.Fatal("the connection is still open")
	}
	if got := len(r.svc.decided()); got != 0 {
		t.Fatalf("%d frames reached the service", got)
	}
	// The refusals are the seat-only counter's, not the not-decider's.
	r.wantCounts(map[string]uint64{"granted": 1, "decision-flooded": 1})
	if got := r.oc.Counts().DecisionSeatOnly.Load(); got != DecisionRefusalBound+1 {
		t.Fatalf("%d seat-only refusals counted, want %d", got, DecisionRefusalBound+1)
	}
	// A new connection is refused the same way, and the daemon goes on.
	_, err := r.decide(r.dial(), ownerFrame("ap-new"))
	wantOwnerCode(t, err, "seat-only")
}

// TestZeroDecideServiceRefusesWithoutAsking holds closeDecide on its own: its
// Decide refuses and never reaches the service under it, a nil service stays
// nil, a second wrap is the first, and the other operations are the service's.
func TestZeroDecideServiceRefusesWithoutAsking(t *testing.T) {
	if closeDecide(nil) != nil {
		t.Fatal("closeDecide(nil) is not nil")
	}
	inner := &ownerFake{}
	svc := closeDecide(inner)
	if again := closeDecide(svc); again != svc {
		t.Fatal("a second wrap made another service")
	}
	res, err := svc.Decide(context.Background(), ownerchannel.Source{Surface: "console", Decider: true}, ownerFrame("ap-one"))
	if err != errSeatOnly || res != (ownerwire.DecideResult{}) {
		t.Fatalf("Decide = %+v, %v", res, err)
	}
	if _, err := svc.List(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := inner.called(); len(got) != 1 || got[0] != "list" {
		t.Fatalf("the service was asked %v, want only the list", got)
	}
}

// TestDeskNeverDeciderOffByDefault: a daemon whose channel leaves SeatOnly
// unset keeps the route it had: the decider's decision reaches the service, so
// that the scratch trial's daemon is as it was until its channel sets it.
func TestDeskNeverDeciderOffByDefault(t *testing.T) {
	r := newOwnerRig(t)
	c := r.dial()
	r.mustBeDecider(c, ownerSession)
	if _, err := r.decide(c, ownerFrame("ap-one")); err != nil {
		t.Fatal(err)
	}
	if got := len(r.svc.decided()); got != 1 {
		t.Fatalf("the service saw %d decisions", got)
	}
}

// outsideWrapper is a service layered over another as a wrapper outside this
// package is: a struct embedding the OwnerService interface, with no method of
// the package's own.
type outsideWrapper struct{ OwnerService }

// TestDeskNeverDeciderSurvivesAWrapper: the early refusal is the extension's
// own setting and does not ask the service its type, so a service that Build
// returns wrapped by a type of another package, over the seat-only service or
// under it, any number of times, keeps it: owner.decide is refused before the
// frame is read, a malformed frame included, the flood bound applies, and the
// service is not asked.
func TestDeskNeverDeciderSurvivesAWrapper(t *testing.T) {
	r := newUnstartedOwnerRig(t)
	build := r.oc.Build
	r.oc.Build = func() (OwnerService, func() error, error) {
		svc, closer, err := build()
		// Wrapped twice, with the seat-only service between the layers.
		return outsideWrapper{outsideWrapper{closeDecide(outsideWrapper{svc})}}, closer, err
	}
	r.oc.SeatOnly = true
	r.run = r.e.startDaemon(r.config())
	c := r.dial()
	r.mustBeDecider(c, ownerSession)

	_, err := r.decide(c, ownerFrame("ap-one"))
	wantOwnerCode(t, err, "seat-only")
	// A frame that would not pass its own form is refused as seat-only too: it
	// was not read, so it was not counted invalid.
	err = c.Call(ownerCtx(t), ownerwire.OpDecide, json.RawMessage(`{"nonsense":1}`), nil)
	wantOwnerCode(t, err, "seat-only")
	if got := r.oc.Counts().DecisionSeatOnly.Load(); got != 2 {
		t.Fatalf("%d seat-only refusals counted, want 2", got)
	}
	r.wantCounts(map[string]uint64{"granted": 1})

	// The flood bound is the same: the frames past it end the connection.
	for i := 2; i < DecisionRefusalBound; i++ {
		_, err := r.decide(c, ownerFrame("ap-noise"))
		wantOwnerCode(t, err, "seat-only")
	}
	if r.oc.Counts().DecisionFlooded.Load() != 0 {
		t.Fatal("closed within the bound")
	}
	if _, err := r.decide(c, ownerFrame("ap-noise")); err == nil {
		t.Fatal("a frame past the bound was taken")
	}
	r.wantCounts(map[string]uint64{"granted": 1, "decision-flooded": 1})
	if got := r.oc.Counts().DecisionSeatOnly.Load(); got != DecisionRefusalBound+1 {
		t.Fatalf("%d seat-only refusals counted, want %d", got, DecisionRefusalBound+1)
	}
	if got := r.svc.decided(); len(got) != 0 {
		t.Fatalf("the service saw %d decisions", len(got))
	}
	for _, call := range r.svc.called() {
		if call == "decide" {
			t.Fatalf("the service was asked to decide: %v", r.svc.called())
		}
	}
}
