package homeserve

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
)

func init() {
	addCases(
		homeCase{"StaleThenFresh", testStaleThenFresh},
		homeCase{"SuspendCountsAsAge", testSuspendCountsAsAge},
		homeCase{"ClockDisagreementStale", testClockDisagreementStale},
		homeCase{"RelaunchHeadUnchanged", testRelaunchHeadUnchanged},
		homeCase{"LeadNeedsDecision", testLeadNeedsDecision},
		homeCase{"CoordinatorUnderParent", testCoordinatorUnderParent},
		homeCase{"CoordinatorWrongParent", testCoordinatorWrongParent},
		homeCase{"RequestIDLookupFirst", testRequestIDLookupFirst},
		homeCase{"NullUnitThroughGate", testNullUnitThroughGate},
		homeCase{"UnitFromClientRefused", testUnitFromClientRefused},
		homeCase{"RowConditionsRefused", testRowConditionsRefused},
		homeCase{"SupersedesMustBeLatest", testSupersedesMustBeLatest},
		homeCase{"SupersedesOutcomeRegistryWord", testSupersedesOutcomeRegistryWord},
		homeCase{"RegistryBehindRefused", testRegistryBehindRefused},
		homeCase{"RoleOutsideKeyRefused", testRoleOutsideKeyRefused},
		homeCase{"BootIDMismatchRefused", testBootIDMismatchRefused},
		homeCase{"SnapshotWithoutViewServesLog", testSnapshotWithoutViewServesLog},
		homeCase{"LookupNeedsNoFreshView", testLookupNeedsNoFreshView},
		homeCase{"WatchFanOut", testWatchFanOut},
		homeCase{"ReconnectLoopDoesNotStarveRefresh", testReconnectLoopDoesNotStarveRefresh},
	)
}

func testStaleThenFresh(t *testing.T) {
	r := newRig(t)
	r.run()
	b := r.body(reqID(1), "alpha")
	r.clock.advance(F+1, F+1)
	if ref := r.bindRefused(b, homegate.CodeWitnessStale); !ref.Retry {
		t.Fatal("witness-stale without retry")
	}
	r.tick()
	if rec := r.bindOK(b); rec.RequestID != reqID(1) || rec.Sequence != 1 {
		t.Fatalf("record %d for %s", rec.Sequence, rec.RequestID)
	}
}

func testSuspendCountsAsAge(t *testing.T) {
	r := newRig(t)
	r.clock.advance(F+1, F+1)
	r.bindRefused(r.body(reqID(1), "alpha"), homegate.CodeWitnessStale)
	must(t, r.be.Refresh(r.ctx))
	r.clock.advance(F, F)
	r.bindOK(r.body(reqID(1), "alpha"))
}

func testClockDisagreementStale(t *testing.T) {
	r := newRig(t)
	const s = 1_000_000_000
	r.clock.advance(10*s, 16*s)
	r.bindRefused(r.body(reqID(1), "alpha"), homegate.CodeWitnessStale)
	must(t, r.be.Refresh(r.ctx))
	// Real time going back 6 s against boot time.
	r.clock.advance(10*s, 4*s)
	r.bindRefused(r.body(reqID(1), "alpha"), homegate.CodeWitnessStale)
	must(t, r.be.Refresh(r.ctx))
	r.clock.advance(10*s, 15*s)
	r.bindOK(r.body(reqID(1), "alpha"))
}

func testRelaunchHeadUnchanged(t *testing.T) {
	r := newRig(t)
	row, at := r.row("alpha"), r.ledger().Checkpoint()
	first := r.bindOK(r.body(reqID(1), "alpha"))
	b := r.body(reqID(2), "alpha")
	supersede(t, &b, first)
	second := r.bindOK(b)
	switch {
	case first.RoleEpoch != 1 || second.RoleEpoch != 2:
		t.Fatalf("role epochs %d and %d", first.RoleEpoch, second.RoleEpoch)
	case first.LaunchIntent == second.LaunchIntent || first.Unit.Name == second.Unit.Name:
		t.Fatal("the two launches share an intent or a unit name")
	case second.Supersedes == nil || second.Supersedes.LaunchIntent != first.LaunchIntent:
		t.Fatal("the relaunch does not name the first launch")
	}
	if r.row("alpha") != row || r.ledger().Checkpoint() != at {
		t.Fatal("a launch changed the row or the ledger")
	}
}

func testLeadNeedsDecision(t *testing.T) {
	r := newRig(t)
	b := r.body(reqID(1), "alpha")
	b.Decision = homegate.Raw("null")
	r.bindRefused(b, homegate.CodeDecisionMissing)
	rec := r.bindOK(r.body(reqID(2), "alpha"))
	if rec.Decision == nil || *rec.Decision != seatDecision {
		t.Fatalf("the record's decision %+v", rec.Decision)
	}
}

func parentOf(rec launchrec.Record) *launchrec.Parent {
	return &launchrec.Parent{LaunchIntent: rec.LaunchIntent, RoleEpoch: rec.RoleEpoch}
}

func testCoordinatorUnderParent(t *testing.T) {
	r := newRig(t)
	lead := r.bindOK(r.body(reqID(1), "alpha"))
	rec := r.bindOK(r.coordBody(reqID(2), "alpha", "feature-one", parentOf(lead)))
	if rec.Parent == nil || *rec.Parent != *parentOf(lead) || rec.Decision != nil {
		t.Fatalf("parent %+v, decision %+v", rec.Parent, rec.Decision)
	}
	unit, err := launchrec.DeriveUnit(rec)
	must(t, err)
	if rec.Unit != unit || rec.Tuple().Role != "alpha/coord/feature-one" || rec.Tuple().Parent == nil {
		t.Fatal("the unit does not derive from the coordinator's tuple")
	}
	if rec.Unit.Name == lead.Unit.Name {
		t.Fatal("the coordinator has the lead's unit")
	}
}

func testCoordinatorWrongParent(t *testing.T) {
	r := newRig(t, "alpha", "beta")
	first := r.bindOK(r.body(reqID(1), "alpha"))
	otherIntent := parentOf(first)
	otherIntent.LaunchIntent = hexOf("another intent", 32)
	otherEpoch := parentOf(first)
	otherEpoch.RoleEpoch++
	n := 10
	refuse := func(project string, p *launchrec.Parent) {
		t.Helper()
		n++
		r.bindRefused(r.coordBody(reqID(n), project, "feature-one", p), homegate.CodeDecisionMissing)
	}
	refuse("alpha", otherIntent)
	refuse("alpha", otherEpoch)
	b := r.body(reqID(2), "alpha")
	supersede(t, &b, first)
	r.bindOK(b)
	// The lead was launched again: its older launch is no parent.
	refuse("alpha", parentOf(first))
	// beta has no lead launch at all.
	refuse("beta", parentOf(first))
}

func testRequestIDLookupFirst(t *testing.T) {
	r := newRig(t)
	b := r.body(reqID(1), "alpha")
	line, err := r.bind(b)
	must(t, err)
	first := r.verify(line).Record
	relaunch := r.body(reqID(2), "alpha")
	supersede(t, &relaunch, first)
	r.bindOK(relaunch)
	// The record is removed, the view goes stale and the log moved on.
	r.setState(offState())
	r.clock.advance(F+1, F+1)
	issues := r.spy.issues.Load()
	again, err := r.bind(b)
	must(t, err)
	if !bytes.Equal(again, line) {
		t.Fatal("the known request ID did not get its stored record")
	}
	if r.spy.issues.Load() != issues {
		t.Fatal("the issue checks ran for a known request ID")
	}
	other := b
	other.ProfileDigest = hexOf("another profile", 64)
	r.bindRefused(other, homegate.CodeRequestConflict)
	other = b
	d := seatDecision
	d.CardID = "cc-20261201-0002"
	other.Decision = raw(t, d)
	r.bindRefused(other, homegate.CodeRequestConflict)
	if r.spy.issues.Load() != issues {
		t.Fatal("the issue checks ran for a conflicting request")
	}
}

func testNullUnitThroughGate(t *testing.T) {
	r := newRig(t)
	conn := r.mustDial()
	b := r.body(reqID(1), "alpha")
	if b.Parent != nil || string(b.Unit) != "null" || string(b.Supersedes) != "null" {
		t.Fatal("the body is not the home client's")
	}
	sent, err := frame.Marshal(b, frame.MaxFrame)
	must(t, err)
	digest, err := launchrec.RequestDigest(sent)
	must(t, err)
	line, err := conn.BindLaunch(r.ctx, b)
	must(t, err)
	v := r.verify(line)
	unit, err := launchrec.DeriveUnit(v.Record)
	must(t, err)
	if v.Record.Unit != unit || v.Record.RequestDigest != digest || v.Record.RequestID != b.RequestID {
		t.Fatal("the record's unit or request digest is not what the client derives")
	}
}

func testUnitFromClientRefused(t *testing.T) {
	r := newRig(t)
	derived, err := frame.Marshal(map[string]string{"name": "ataniq-h-0123456789abcdef.service", "tuple_digest": hexOf("tuple", 64)}, frame.MaxFrame)
	must(t, err)
	for i, unit := range []string{`{}`, string(derived), `"ataniq-h-0123456789abcdef.service"`} {
		b := r.body(reqID(i+1), "alpha")
		b.Unit = homegate.Raw(unit)
		if ref := r.bindRefused(b, homegate.CodeMalformed); !strings.HasPrefix(ref.Detail, "unit:") {
			t.Fatalf("refused for %q", ref.Detail)
		}
	}
}

func testRowConditionsRefused(t *testing.T) {
	r := newRig(t)
	edit := func(f func(*assignment.Row)) func(assignment.Ledger, assignment.Key) (assignment.Row, bool) {
		return func(l assignment.Ledger, k assignment.Key) (assignment.Row, bool) {
			row, ok := l.Row(k)
			f(&row)
			return row, ok
		}
	}
	head := func(f func(*assignment.Head)) func(*homegate.BindLaunchBody) {
		return func(b *homegate.BindLaunchBody) {
			h := r.row("alpha").Head
			f(&h)
			b.Head = raw(t, h)
		}
	}
	for i, c := range []struct {
		name string
		row  func(*assignment.Row)
		body func(*homegate.BindLaunchBody)
		code string
	}{
		{"no row", nil, func(b *homegate.BindLaunchBody) {
			b.Key = raw(t, r.key("gamma"))
			b.Role = "gamma/lead"
		}, homegate.CodeNotHolder},
		{"holder authority", func(w *assignment.Row) { w.Holder.Authority = hexOf("other", 64) }, nil, homegate.CodeNotHolder},
		{"holder store", func(w *assignment.Row) { w.Holder.Store = "other-store" }, nil, homegate.CodeNotHolder},
		{"holder incarnation", func(w *assignment.Row) { w.Holder.Incarnation = hexOf("other", 32) }, nil, homegate.CodeNotHolder},
		{"legacy holder", func(w *assignment.Row) { w.Holder.Kind = "legacy" }, nil, homegate.CodeNotHolder},
		{"holder with launch members", func(w *assignment.Row) {
			w.Holder.RoleEpoch, w.Holder.LaunchIntent = 1, hexOf("intent", 32)
		}, nil, homegate.CodeNotHolder},
		{"generation", nil, head(func(h *assignment.Head) { h.Generation++ }), homegate.CodeHeadChanged},
		{"binding ID", nil, head(func(h *assignment.Head) { h.BindingID = "binding-other" }), homegate.CodeHeadChanged},
		{"revision", nil, head(func(h *assignment.Head) { h.Revision++ }), homegate.CodeHeadChanged},
		{"frozen", func(w *assignment.Row) { w.Head.Phase = assignment.PhaseFrozen },
			head(func(h *assignment.Head) { h.Phase = assignment.PhaseFrozen }), homegate.CodeFreezePending},
		{"closed", func(w *assignment.Row) { w.Head.Phase = assignment.PhaseCommittedClosed },
			head(func(h *assignment.Head) { h.Phase = assignment.PhaseCommittedClosed }), homegate.CodePhaseClosed},
		{"public digest", nil, func(b *homegate.BindLaunchBody) { b.PublicDigest = hexOf("other digest", 64) }, homegate.CodeDigestMismatch},
	} {
		b := r.body(reqID(i+1), "alpha")
		if c.body != nil {
			c.body(&b)
		}
		r.be.row = assignment.Ledger.Row
		if c.row != nil {
			r.be.row = edit(c.row)
		}
		t.Run(strings.ReplaceAll(c.name, " ", "-"), func(t *testing.T) { r.t = t; r.bindRefused(b, c.code) })
	}
	r.t = t
	r.be.row = assignment.Ledger.Row
	r.bindOK(r.body(reqID(99), "alpha"))
}

func testSupersedesMustBeLatest(t *testing.T) {
	r := newRig(t, "alpha", "beta")
	first := r.bindOK(r.body(reqID(1), "alpha"))
	b := r.body(reqID(2), "alpha")
	supersede(t, &b, first)
	second := r.bindOK(b)

	r.bindRefused(r.body(reqID(3), "alpha"), homegate.CodePredecessorOpen)
	b = r.body(reqID(4), "alpha")
	supersede(t, &b, first)
	r.bindRefused(b, homegate.CodePredecessorOpen)
	b = r.body(reqID(5), "alpha")
	other := second
	other.LaunchIntent = hexOf("another intent", 32)
	supersede(t, &b, other)
	r.bindRefused(b, homegate.CodePredecessorOpen)
	b = r.body(reqID(6), "beta")
	supersede(t, &b, first)
	r.bindRefused(b, homegate.CodePredecessorOpen)
}

// testSupersedesOutcomeRegistryWord: the home signs, in supersedes, only an
// outcome the registry records, so the home client can write it back when
// it recovers a lost outcome from the log (N1 section 1.4).
func testSupersedesOutcomeRegistryWord(t *testing.T) {
	r := newRig(t)
	prev := r.bindOK(r.body(reqID(1), "alpha"))
	n := 1
	for _, word := range []string{"unrecognized", "stopped", "pending", "", "Launched", "launched-"} {
		n++
		b := r.body(reqID(n), "alpha")
		supersedeWith(t, &b, prev, word)
		r.bindRefused(b, homegate.CodeMalformed)
	}
	for _, word := range []string{"launched", "adopted", "failed", "abandoned", "expired-unsent"} {
		n++
		b := r.body(reqID(n), "alpha")
		supersedeWith(t, &b, prev, word)
		prev = r.bindOK(b)
		if prev.Supersedes == nil || prev.Supersedes.Outcome != word {
			t.Fatalf("the record does not name the outcome %q", word)
		}
	}
}

func testRegistryBehindRefused(t *testing.T) {
	r := newRig(t)
	first := r.bindOK(r.body(reqID(1), "alpha"))
	for i, seq := range []uint64{0, 2} {
		b := r.body(reqID(i+2), "alpha")
		supersede(t, &b, first)
		b.RegistryLaunchSeq = frame.Counter(seq)
		r.bindRefused(b, homegate.CodeRegistryBehind)
	}
}

func testRoleOutsideKeyRefused(t *testing.T) {
	r := newRig(t)
	for i, role := range []string{"otherproject/lead", "supervisor", "Alpha/lead", "alpha/lead ", "alpha//lead", "alpha/coord/feature-one"} {
		b := r.body(reqID(i+1), "alpha")
		b.Role = role
		b.Decision = homegate.Raw("null")
		ref := r.bindRefused(b, homegate.CodeMalformed)
		if !strings.HasPrefix(ref.Detail, "role:") && !strings.HasPrefix(ref.Detail, "parent:") {
			t.Fatalf("%s: refused for %q", role, ref.Detail)
		}
	}
}

func testBootIDMismatchRefused(t *testing.T) {
	r := newRig(t)
	b := r.body(reqID(1), "alpha")
	b.BootID = otherBoot
	if ref := r.bindRefused(b, homegate.CodeMalformed); !strings.HasPrefix(ref.Detail, "boot_id:") {
		t.Fatalf("refused for %q", ref.Detail)
	}
}

func testSnapshotWithoutViewServesLog(t *testing.T) {
	r := newRig(t)
	first := r.bindOK(r.body(reqID(1), "alpha"))
	b := r.body(reqID(2), "alpha")
	supersede(t, &b, first)
	second := r.bindOK(b)
	r.restart()
	if _, ok := r.store.LastWitnessView(); ok {
		t.Fatal("the restarted store has a view")
	}
	body, err := r.be.Snapshot(r.ctx, r.session(), homegate.SnapshotRequest{Keys: homegate.Raw(`"all"`)})
	must(t, err)
	w := body.Witness
	if w.State != "none" || w.NonceBound || w.FreshReceipt != "" || w.SentBoottimeNS != 0 || w.BootID != testBoot {
		t.Fatalf("the view without a view: %+v", w)
	}
	h := r.head()
	if uint64(body.LaunchLog.Sequence) != h.Sequence || body.LaunchLog.ChainHash != h.ChainHash || h.Sequence != 2 {
		t.Fatalf("launch log %+v, the store's %+v", body.LaunchLog, h)
	}
	latest, ok := body.LatestLaunch["alpha/lead"]
	if !ok || len(body.LatestLaunch) != 1 || r.verify(latest).Record.LaunchIntent != second.LaunchIntent {
		t.Fatal("latest_launch is not the lead's second launch")
	}
	since, limit := frame.Counter(0), frame.Counter(homegate.MaxLookupLimit)
	page, err := r.be.LookupLaunch(r.ctx, r.session(), homegate.LookupLaunchRequest{Since: &since, Limit: &limit})
	must(t, err)
	lines := bytes.SplitAfter(r.logBytes(), []byte("\n"))[1:3]
	if len(page.Records) != 2 || string(page.Records[0])+"\n" != string(lines[0]) || string(page.Records[1])+"\n" != string(lines[1]) {
		t.Fatal("the lookup by sequence is not the log's records")
	}
}

func testLookupNeedsNoFreshView(t *testing.T) {
	r := newRig(t)
	line, err := r.bind(r.body(reqID(1), "alpha"))
	must(t, err)
	r.clock.advance(F+1, F+1)
	r.setState(offState())
	byID, err := r.be.LookupLaunch(r.ctx, r.session(), homegate.LookupLaunchRequest{RequestID: reqID(1)})
	must(t, err)
	if len(byID.Records) != 1 || !bytes.Equal(byID.Records[0], line) || byID.Head.Sequence != 1 {
		t.Fatal("the lookup by request ID did not answer the record")
	}
	since, limit := frame.Counter(0), frame.Counter(1)
	page, err := r.be.LookupLaunch(r.ctx, r.session(), homegate.LookupLaunchRequest{Since: &since, Limit: &limit})
	must(t, err)
	if len(page.Records) != 1 || !bytes.Equal(page.Records[0], line) {
		t.Fatal("the lookup by sequence did not answer the record")
	}
	none, err := r.be.LookupLaunch(r.ctx, r.session(), homegate.LookupLaunchRequest{RequestID: reqID(9)})
	must(t, err)
	if len(none.Records) != 0 || none.Head.Sequence != 1 || none.Head.ChainHash != r.head().ChainHash {
		t.Fatal("an unknown request ID did not answer no record and the head")
	}
}

func testWatchFanOut(t *testing.T) {
	r := newRig(t)
	ledgerSeq := frame.Counter(r.ledger().Checkpoint().Sequence)
	req := homegate.WatchRequest{AfterLedger: ledgerSeq, AfterLaunch: 0}
	ctxA, cancelA := contextWithCancel(t)
	a, err := r.be.Watch(ctxA, r.session(), req)
	must(t, err)
	bw, err := r.be.Watch(r.ctx, r.session(), req)
	must(t, err)
	empty(t, a, "a watch at the current pair")

	first := r.bindOK(r.body(reqID(1), "alpha"))
	want := homegate.Change{Ledger: ledgerSeq, Launch: 1}
	if recv(t, a) != want {
		t.Fatal("watcher a missed the bind")
	}
	b := r.body(reqID(2), "alpha")
	supersede(t, &b, first)
	r.bindOK(b)
	want.Launch = 2
	if recv(t, a) != want || recv(t, bw) != want {
		t.Fatal("the watchers did not get the newest pair")
	}
	empty(t, bw, "a watcher that read nothing got more than the newest pair")

	// The owner advances the ledger; the command calls Changed.
	r.seed("beta")
	r.be.Changed()
	want.Ledger = frame.Counter(r.ledger().Checkpoint().Sequence)
	if recv(t, a) != want || recv(t, bw) != want {
		t.Fatal("Changed did not wake the watchers")
	}

	cancelA()
	if _, ok := <-a; ok {
		t.Fatal("a got a change after its context ended")
	}
	empty(t, bw, "the other watch after one ended")
	r.be.Close()
	if _, ok := <-bw; ok {
		t.Fatal("the watch is open after Close")
	}
}

func testReconnectLoopDoesNotStarveRefresh(t *testing.T) {
	r := newRig(t)
	r.run()
	r.witness.reads.Store(0)
	var last homegate.WitnessView
	for range 20 {
		conn := r.mustDial()
		nonce := make([]byte, 32)
		rand.Read(nonce)
		body, err := conn.Snapshot(r.ctx, homegate.Raw(`"all"`), hex.EncodeToString(nonce))
		must(t, err)
		last = body.Witness
		conn.Close()
	}
	if n := r.witness.reads.Load(); n != ReadBudget {
		t.Fatalf("twenty handshakes and snapshots made %d witness reads, want %d", n, ReadBudget)
	}
	if last.NonceBound {
		t.Fatal("a snapshot past the budget is nonce-bound")
	}
	r.tick()
	if n := r.witness.reads.Load(); n != ReadBudget+1 {
		t.Fatalf("the tick made no read of its own: %d reads", n)
	}
	r.bindOK(r.body(reqID(1), "alpha"))
	nonceSnap := func() bool {
		body, err := r.be.Snapshot(r.ctx, r.session(), homegate.SnapshotRequest{Keys: homegate.Raw(`"all"`), Nonce: hexOf("nonce", 64)})
		must(t, err)
		return body.Witness.NonceBound
	}
	if nonceSnap() {
		t.Fatal("the refresh gave the bucket a read")
	}
	r.clock.advance(ReadRefill, ReadRefill)
	if !nonceSnap() || nonceSnap() {
		t.Fatal("ten seconds did not give back exactly one read")
	}
}
