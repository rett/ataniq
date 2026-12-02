package homeserve

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/checkpoint"
	"ataniq/internal/enrollment"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
)

func init() {
	addCases(
		homeCase{"FreshnessBounds", testFreshnessBounds},
		homeCase{"ReadyServesSessionAndView", testReadyServesSessionAndView},
		homeCase{"SnapshotRowsEveryKey", testSnapshotRowsEveryKey},
		homeCase{"NonceViewVerifiesAtClient", testNonceViewVerifiesAtClient},
		homeCase{"FencedStopsIssuing", testFencedStopsIssuing},
		homeCase{"StoreReasonsMapped", testStoreReasonsMapped},
		homeCase{"LookupPageFitsFrame", testLookupPageFitsFrame},
		homeCase{"WatchWakesOnChanged", testWatchWakesOnChanged},
		homeCase{"WatchSendsOnlyHeldPairs", testWatchSendsOnlyHeldPairs},
		homeCase{"WatchPairOneSnapshot", testWatchPairOneSnapshot},
		homeCase{"ReceiptTextExact", testReceiptTextExact},
		homeCase{"BudgetClockUnderLock", testBudgetClockUnderLock},
	)
}

// testFreshnessBounds checks the judge at the edges of its rule.
func testFreshnessBounds(t *testing.T) {
	r := newRig(t)
	view, ok := r.store.LastWitnessView()
	if !ok {
		t.Fatal("no view")
	}
	at := r.ledger().Checkpoint()
	sb, sr := view.SentBoottimeNS, view.SentRealtimeNS
	f, skew := uint64(F), uint64(ClockSkewLimit)
	for _, c := range []struct {
		name       string
		boot, real uint64
		fresh      bool
	}{
		{"at the send", sb, sr, true},
		{"age F", sb + f, sr + f, true},
		{"age F plus 1 ns", sb + f + 1, sr + f + 1, false},
		{"boot before the send", sb - 1, sr, false},
		{"real ahead by the limit", sb + 10e9, sr + 10e9 + skew, true},
		{"real ahead by the limit plus 1 ns", sb + 10e9, sr + 10e9 + skew + 1, false},
		{"real behind by the limit", sb + 10e9, sr + 10e9 - skew, true},
		{"real behind by the limit plus 1 ns", sb + 10e9, sr + 10e9 - skew - 1, false},
		{"real back by the limit", sb, sr - skew, true},
		{"real back by the limit plus 1 ns", sb, sr - skew - 1, false},
	} {
		if got := staleAt(view, at, c.boot, c.real) == ""; got != c.fresh {
			t.Errorf("%s: fresh %v, want %v (%s)", c.name, got, c.fresh, staleAt(view, at, c.boot, c.real))
		}
	}
	retired := view
	retired.View.Current.Status = checkpoint.Retired
	if staleAt(retired, at, sb, sr) == "" {
		t.Error("a retired view is fresh")
	}
	behind := at
	behind.Sequence++
	if staleAt(view, behind, sb, sr) == "" {
		t.Error("a view behind the ledger is fresh")
	}
}

func testReadyServesSessionAndView(t *testing.T) {
	r := newRig(t)
	rb, err := r.be.Ready(r.ctx, r.session())
	must(t, err)
	view, _ := r.store.LastWitnessView()
	cur := view.View.Current
	if rb.SessionKeyID != cur.SessionKeyID || uint64(rb.Fence) != cur.Fence || rb.SessionKeyID == "" {
		t.Fatalf("ready names session %q fence %d, the store %q %d", rb.SessionKeyID, rb.Fence, cur.SessionKeyID, cur.Fence)
	}
	w := rb.Witness
	if w.BootID != testBoot || w.NonceBound || w.State != checkpoint.Active || uint64(w.SentBoottimeNS) != view.SentBoottimeNS ||
		w.FreshReceipt != FormatReceipt(view.View.Fresh) {
		t.Fatalf("ready's view %+v", w)
	}
	if n := r.witness.reads.Load(); n != 1 {
		t.Fatalf("ready made %d witness reads, want 1", n)
	}
	// Empty the bucket: five more reads, then none.
	for range ReadBudget - 1 {
		_, err := r.be.Ready(r.ctx, r.session())
		must(t, err)
	}
	if n := r.witness.reads.Load(); n != ReadBudget {
		t.Fatalf("%d reads, want %d", n, ReadBudget)
	}
	installed, _ := r.store.LastWitnessView()
	rb, err = r.be.Ready(r.ctx, r.session())
	must(t, err)
	if n := r.witness.reads.Load(); n != ReadBudget {
		t.Fatalf("ready with an empty bucket read the witness: %d reads", n)
	}
	if uint64(rb.Witness.SentBoottimeNS) != installed.SentBoottimeNS || rb.Witness.FreshReceipt != FormatReceipt(installed.View.Fresh) ||
		rb.Witness.NonceBound {
		t.Fatal("ready with an empty bucket did not serve the installed view")
	}

	// No view at all and no token: witness-stale, retry.
	bare := newRigWithoutView(t)
	bare.be.bucket = bucket{started: true, tokens: 0, stamp: bare.clock.Boottime()}
	_, err = bare.be.Ready(bare.ctx, bare.session())
	if ref := refused(t, err, homegate.CodeWitnessStale); !ref.Retry {
		t.Fatal("witness-stale without retry")
	}
	if bare.witness.reads.Load() != 0 {
		t.Fatal("ready without a token read the witness")
	}
}

// newRigWithoutView is a rig whose backend has refreshed nothing.
func newRigWithoutView(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	// A store started again has no view: close this one, let the owner
	// release the session and start with a new one.
	r.restart()
	return r
}

// restart closes the store, lets the owner release its witness session and
// starts it again with a new session key, with a new backend over it. Nothing
// is refreshed.
func (r *rig) restart() {
	t := r.t
	t.Helper()
	r.be.Close()
	must(t, r.store.Close())
	q := checkpoint.ReadRequest{Slot: r.b.Slot}
	rand.Read(q.Challenge[:])
	admin := r.w.Administration()
	v, err := admin.Read(r.ctx, q)
	must(t, err)
	m := checkpoint.Mutation{Expected: v.Current}
	rand.Read(m.ID[:])
	_, err = admin.Release(r.ctx, m)
	must(t, err)
	session := newKey(t)
	c, err := r.w.Connect(r.b.Slot, r.home, session, pubOf(r.witKey))
	must(t, err)
	r.witness = &countingWitness{SessionClient: c.(checkpoint.SessionClient)}
	r.store, err = enrollment.StartWithLaunchLog(r.ctx, enrollment.FileRoot{Path: r.root}, r.b, r.witness, session, nil, nil,
		enrollment.LaunchLog{BindingDir: r.bindDir, HomeKey: r.home, Clock: r.clock})
	must(t, err)
	t.Cleanup(func() { r.store.Close() })
	r.spy = &spyStore{Store: r.store, refreshed: make(chan struct{}, 1)}
	cfg := r.be.cfg
	cfg.Store = r.spy
	r.be, err = New(cfg)
	must(t, err)
	t.Cleanup(func() { r.be.Close() })
	r.witness.reads.Store(0)
}

func testSnapshotRowsEveryKey(t *testing.T) {
	r := newRig(t, "beta", "alpha")
	body, err := r.be.Snapshot(r.ctx, r.session(), homegate.SnapshotRequest{Keys: homegate.Raw(`"all"`)})
	must(t, err)
	if len(body.Rows) != 2 {
		t.Fatalf("%d rows, want 2", len(body.Rows))
	}
	for i, p := range []string{"alpha", "beta"} {
		row := r.row(p)
		got := body.Rows[i]
		if string(got.Head) != string(raw(t, row.Head)) || string(got.Holder) != string(raw(t, row.Holder)) ||
			got.PublicDigest != row.PublicDigest || got.Envelope != "" {
			t.Fatalf("row %d is not %s's: %+v", i, p, got)
		}
	}
	var holder assignment.Binding
	must(t, frame.Unmarshal(body.Rows[0].Holder, &holder, frame.MaxFrame))
	if holder != r.holder("alpha") {
		t.Fatalf("the holder is not the daemon's whole binding: %+v", holder)
	}
	at := r.ledger().Checkpoint()
	if uint64(body.Ledger.Sequence) != at.Sequence || body.Ledger.Digest != at.Digest {
		t.Fatal("the snapshot's ledger is not the store's")
	}

	keys := raw(t, []assignment.Key{r.key("alpha"), r.key("gamma")})
	body, err = r.be.Snapshot(r.ctx, r.session(), homegate.SnapshotRequest{Keys: keys})
	must(t, err)
	if len(body.Rows) != 1 || string(body.Rows[0].Head) != string(raw(t, r.row("alpha").Head)) {
		t.Fatalf("a key list with an unknown key: %+v", body.Rows)
	}
	for _, bad := range []string{`{"home":"x"}`, `"some"`, `[{"home":"x"}]`, `null`} {
		_, err = r.be.Snapshot(r.ctx, r.session(), homegate.SnapshotRequest{Keys: homegate.Raw(bad)})
		refused(t, err, homegate.CodeMalformed)
	}
}

func testNonceViewVerifiesAtClient(t *testing.T) {
	r := newRig(t)
	conn := r.mustDial()
	nonce := make([]byte, 32)
	rand.Read(nonce)
	body, err := conn.Snapshot(r.ctx, homegate.Raw(`"all"`), hex.EncodeToString(nonce))
	must(t, err)
	w := body.Witness
	if !w.NonceBound || w.BootID != testBoot || w.State != checkpoint.Active {
		t.Fatalf("the nonce snapshot's view %+v", w)
	}
	receipt, err := ParseReceipt(w.FreshReceipt)
	must(t, err)
	installed, _ := r.store.LastWitnessView()
	if uint64(w.SentBoottimeNS) != installed.SentBoottimeNS {
		t.Fatal("the view is not the read the store installed")
	}
	verify := func(nonce []byte) error {
		q := checkpoint.ReadRequest{Slot: r.b.Slot, Challenge: checkpoint.ID(conn.Transcript().Challenge(nonce))}
		_, err := checkpoint.VerifySlotView(r.b.WitnessPin, checkpoint.OpSessionRead, q,
			checkpoint.View{Current: installed.View.Current, Fresh: receipt})
		return err
	}
	must(t, verify(nonce))
	other := slices.Clone(nonce)
	other[0] ^= 1
	if verify(other) == nil {
		t.Fatal("the receipt verifies under another nonce's challenge")
	}
	if FormatReceipt(receipt) != w.FreshReceipt {
		t.Fatal("the receipt text does not round-trip")
	}
	for _, bad := range []string{"", ".", "abc", "abc.", ".abc", "a=b.c", "abc.d.e", "ab+c.def"} {
		if _, err := ParseReceipt(bad); err == nil {
			t.Errorf("ParseReceipt accepted %q", bad)
		}
	}
}

func testFencedStopsIssuing(t *testing.T) {
	r := newRig(t)
	before := r.logState()
	// The owner releases the slot: the home's session is gone.
	q := checkpoint.ReadRequest{Slot: r.b.Slot}
	rand.Read(q.Challenge[:])
	v, err := r.w.Administration().Read(r.ctx, q)
	must(t, err)
	m := checkpoint.Mutation{Expected: v.Current}
	rand.Read(m.ID[:])
	_, err = r.w.Administration().Release(r.ctx, m)
	must(t, err)
	if err := r.be.Refresh(r.ctx); !errors.Is(err, ErrFenced) {
		t.Fatalf("the refresh after the release: %v", err)
	}
	select {
	case <-r.be.Fenced():
	default:
		t.Fatal("Fenced is not closed")
	}
	_, err = r.be.BindLaunch(r.ctx, r.session(), homegate.BindLaunchBody{RequestID: reqID(1)})
	if ref := refused(t, err, homegate.CodeWitnessFenced); ref.Retry {
		t.Fatal("witness-fenced with retry")
	}
	_, err = r.be.Snapshot(r.ctx, r.session(), homegate.SnapshotRequest{Keys: homegate.Raw(`"all"`), Nonce: hexOf("nonce", 64)})
	refused(t, err, homegate.CodeWitnessFenced)
	_, err = r.be.Ready(r.ctx, r.session())
	refused(t, err, homegate.CodeWitnessFenced)
	_, err = r.be.LookupLaunch(r.ctx, r.session(), homegate.LookupLaunchRequest{RequestID: reqID(1)})
	refused(t, err, homegate.CodeWitnessFenced)
	_, err = r.be.Watch(r.ctx, r.session(), homegate.WatchRequest{})
	refused(t, err, homegate.CodeWitnessFenced)
	if err := r.be.Run(r.ctx); !errors.Is(err, ErrFenced) {
		t.Fatalf("Run of a fenced backend: %v", err)
	}
	r.unchanged(before)
}

// fakeStore answers every call with err, and a page of lines.
type fakeStore struct {
	Store
	err   error
	lines [][]byte
	head  checkpoint.LaunchHead
}

func (f *fakeStore) LookupLaunch(context.Context, string) ([]byte, checkpoint.LaunchHead, bool, error) {
	return nil, f.head, false, f.err
}

func (f *fakeStore) LaunchesSince(_ context.Context, seq uint64, limit int) ([][]byte, checkpoint.LaunchHead, error) {
	if f.err != nil {
		return nil, f.head, f.err
	}
	return f.lines[:min(limit, len(f.lines))], f.head, nil
}

func fakeBackend(t *testing.T, s Store) *Backend {
	t.Helper()
	r := &rig{t: t}
	be, err := New(Config{Store: s, Binding: enrollment.Binding{Header: assignment.Header{Authority: testAuthority}},
		Daemon: homegate.DaemonPin{Authority: testAuthority, Store: "ataniqd"}, BootID: testBoot,
		Clock: &fakeClock{boot: startBoot, real: startReal}, Epochs: &memEpochs{}, Activation: r.readActivation})
	must(t, err)
	return be
}

func testStoreReasonsMapped(t *testing.T) {
	cause := errors.New("cause with a value: 0123456789abcdef")
	for _, c := range []struct {
		err   error
		code  string
		retry bool
		wait  time.Duration
	}{
		{&enrollment.Error{Reason: enrollment.Busy, Err: cause}, homegate.CodeBusy, true, 250 * time.Millisecond},
		{&enrollment.Error{Reason: enrollment.WitnessStale}, homegate.CodeWitnessStale, true, 0},
		{&enrollment.Error{Reason: enrollment.RequestConflict}, homegate.CodeRequestConflict, false, 0},
		{&enrollment.Error{Reason: enrollment.EpochExhausted, Err: cause}, homegate.CodeEpochExhausted, false, 0},
		{&enrollment.Error{Reason: enrollment.InvalidLaunch, Err: cause}, homegate.CodeMalformed, false, 0},
		{&enrollment.Error{Reason: enrollment.Closed}, homegate.CodeHomeClosed, true, 0},
		{&enrollment.Error{Reason: enrollment.Interrupted, Err: cause}, homegate.CodeHomeClosed, true, 0},
		{&enrollment.Error{Reason: enrollment.IdentityMismatch}, homegate.CodeHomeClosed, true, 0},
		{context.Canceled, homegate.CodeHomeClosed, true, 0},
		{cause, homegate.CodeHomeClosed, true, 0},
		{&homegate.Refusal{Code: homegate.CodeBusy, Detail: "as it was", Retry: true, RetryAfter: time.Second}, homegate.CodeBusy, true, time.Second},
		{&enrollment.Error{Reason: enrollment.WitnessFenced}, homegate.CodeWitnessFenced, false, 0},
		{&enrollment.Error{Reason: enrollment.Retired, Err: cause}, homegate.CodeWitnessFenced, false, 0},
	} {
		be := fakeBackend(t, &fakeStore{err: c.err})
		_, err := be.LookupLaunch(t.Context(), homegate.Session{}, homegate.LookupLaunchRequest{RequestID: reqID(1)})
		ref := refused(t, err, c.code)
		if ref.Retry != c.retry || ref.RetryAfter != c.wait || strings.Contains(ref.Detail, "0123456789abcdef") {
			t.Errorf("%v: %+v", c.err, ref)
		}
		fenced := false
		select {
		case <-be.Fenced():
			fenced = true
		default:
		}
		if fenced != (c.code == homegate.CodeWitnessFenced) {
			t.Errorf("%v: fenced %v", c.err, fenced)
		}
	}
}

func testLookupPageFitsFrame(t *testing.T) {
	// 64 records of near 8 KiB: canonical JSON lines with their LF.
	var lines [][]byte
	for i := range homegate.MaxLookupLimit {
		pad := strings.Repeat(string(rune('a'+i%26)), 8<<10-40)
		lines = append(lines, []byte(`{"n":"`+reqID(i)+`","pad":"`+pad+`"}`+"\n"))
	}
	head := checkpoint.LaunchHead{LogID: hexOf("log", 32), Sequence: 64, ChainHash: hexOf("chain", 64)}
	be := fakeBackend(t, &fakeStore{lines: lines, head: head})
	since, limit := frame.Counter(0), frame.Counter(homegate.MaxLookupLimit)
	req := homegate.LookupLaunchRequest{Seq: 7, Since: &since, Limit: &limit}
	body, err := be.LookupLaunch(t.Context(), homegate.Session{}, req)
	must(t, err)
	n := len(body.Records)
	if n < 1 || n >= homegate.MaxLookupLimit {
		t.Fatalf("a page of %d records", n)
	}
	for i, rec := range body.Records {
		if string(rec)+"\n" != string(lines[i]) {
			t.Fatalf("record %d is not the stored line without its LF", i)
		}
	}
	if uint64(body.Head.Sequence) != head.Sequence || body.Head.ChainHash != head.ChainHash {
		t.Fatal("the page's head is not the log's")
	}
	// The whole signed reply fits a frame, and one record more would not.
	sig, err := homegate.KeySigner(newKey(t)).Sign(homegate.NamespaceReply, []byte("a reply"))
	must(t, err)
	reply := homegate.LookupLaunchReply{LookupLaunchReplyBody: homegate.LookupLaunchReplyBody{Seq: req.Seq, LookupLaunchBody: body}, HomeSig: sig}
	if _, err := frame.Marshal(reply, frame.MaxFrame); err != nil {
		t.Fatalf("the reply does not fit a frame: %v", err)
	}
	body.Records = append(body.Records, lines[n][:len(lines[n])-1])
	reply.LookupLaunchBody = body
	if _, err := frame.Marshal(reply, frame.MaxFrame); err == nil {
		t.Fatal("the page is not the longest that fits")
	}
}

func recv(t *testing.T, ch <-chan homegate.Change) homegate.Change {
	t.Helper()
	c, ok := <-ch
	if !ok {
		t.Fatal("the watch is closed")
	}
	return c
}

func empty(t *testing.T, ch <-chan homegate.Change, what string) {
	t.Helper()
	select {
	case c, ok := <-ch:
		t.Fatalf("%s: got %+v (open %v)", what, c, ok)
	default:
	}
}

func testWatchWakesOnChanged(t *testing.T) {
	r := newRig(t)
	at := frame.Counter(r.ledger().Checkpoint().Sequence)
	behind, err := r.be.Watch(r.ctx, r.session(), homegate.WatchRequest{AfterLedger: at - 1})
	must(t, err)
	if got := recv(t, behind); got != (homegate.Change{Ledger: at}) {
		t.Fatalf("a watch opened behind got %+v", got)
	}
	ctx, cancel := contextWithCancel(t)
	current, err := r.be.Watch(ctx, r.session(), homegate.WatchRequest{AfterLedger: at})
	must(t, err)
	empty(t, current, "a watch at the current pair")

	// Two owner advances, each followed by Changed; one watcher reads each,
	// the other reads only at the end and gets the newest pair alone.
	r.seed("beta")
	r.be.Changed()
	mid := frame.Counter(r.ledger().Checkpoint().Sequence)
	if got := recv(t, behind); got != (homegate.Change{Ledger: mid}) {
		t.Fatalf("after the first advance %+v", got)
	}
	r.seed("gamma")
	r.be.Changed()
	r.be.Changed()
	end := frame.Counter(r.ledger().Checkpoint().Sequence)
	if recv(t, behind) != (homegate.Change{Ledger: end}) || recv(t, current) != (homegate.Change{Ledger: end}) {
		t.Fatal("the watchers did not get the newest pair")
	}
	empty(t, current, "a slow watcher")
	empty(t, behind, "a pair sent twice")

	cancel()
	if _, ok := <-current; ok {
		t.Fatal("the watch is open after its context ended")
	}
	r.be.Close()
	if _, ok := <-behind; ok {
		t.Fatal("the watch is open after Close")
	}
	_, err = r.be.Watch(r.ctx, r.session(), homegate.WatchRequest{})
	refused(t, err, homegate.CodeHomeClosed)
}

// testWatchSendsOnlyHeldPairs: a watch whose after pair is ahead of the
// home in one member is woken by the other, and gets the pair the home
// holds, never one made of the caller's cursor; a later move of the member
// the caller was ahead in still wakes it (N1 section 2.5).
func testWatchSendsOnlyHeldPairs(t *testing.T) {
	r := newRig(t)
	r.bindOK(r.body(reqID(1), "alpha"))
	at := frame.Counter(r.ledger().Checkpoint().Sequence)
	w, err := r.be.Watch(r.ctx, r.session(), homegate.WatchRequest{AfterLedger: at + 100, AfterLaunch: 0})
	must(t, err)
	if got := recv(t, w); got != (homegate.Change{Ledger: at, Launch: 1}) {
		t.Fatalf("a watch ahead in the ledger got %+v", got)
	}
	r.seed("beta")
	r.be.Changed()
	next := frame.Counter(r.ledger().Checkpoint().Sequence)
	if got := recv(t, w); got != (homegate.Change{Ledger: next, Launch: 1}) {
		t.Fatalf("after an advance of the ledger %+v", got)
	}
	r.be.Changed()
	empty(t, w, "a pair sent twice")
}

// splitStore is the rig's store with a hook that runs once, when armed,
// right after the first read of a head: what happens there happens between
// that read and the rest of the wake, whichever reads the wake makes.
type splitStore struct {
	Store
	armed   atomic.Bool
	between func()
}

func (s *splitStore) after() {
	if s.armed.CompareAndSwap(true, false) {
		s.between()
	}
}

func (s *splitStore) Ledger() (assignment.Ledger, error) {
	l, err := s.Store.Ledger()
	s.after()
	return l, err
}

func (s *splitStore) LaunchHead() (checkpoint.LaunchHead, error) {
	h, err := s.Store.LaunchHead()
	s.after()
	return h, err
}

func (s *splitStore) Heads() (assignment.Checkpoint, checkpoint.LaunchHead, error) {
	l, h, err := s.Store.Heads()
	s.after()
	return l, h, err
}

// testWatchPairOneSnapshot: the pair a wake sends is one the home held at
// one instant. With the ledger advanced and then a launch issued between a
// wake's read of the ledger and of the launch head, and no wake in between,
// the watch never gets the old ledger with the new launch (N1 section 2.5).
func testWatchPairOneSnapshot(t *testing.T) {
	r := newRig(t)
	l0 := frame.Counter(r.ledger().Checkpoint().Sequence)
	h0 := frame.Counter(r.head().Sequence)
	split := &splitStore{Store: r.spy}
	split.between = func() {
		r.seed("beta")
		must(t, r.be.Refresh(r.ctx))
		body := r.body(reqID(1), "alpha")
		_, err := r.store.BindLaunch(r.ctx, enrollment.LaunchRequest{ID: body.RequestID, Body: raw(t, body)},
			func(v enrollment.IssueView) (launchrec.Record, error) { return r.be.issue(v, body, r.readActivation()) })
		must(t, err)
	}
	be, err := New(Config{Store: split, Binding: r.b, Daemon: r.pin, BootID: testBoot, Clock: r.clock,
		Activation: r.readActivation, Epochs: r.epochs, Ticks: r.tickSource})
	must(t, err)
	t.Cleanup(func() { be.Close() })
	w, err := be.Watch(r.ctx, r.session(), homegate.WatchRequest{AfterLedger: l0, AfterLaunch: h0})
	must(t, err)
	empty(t, w, "a watch at the home's pair")

	split.armed.Store(true)
	be.Changed()
	l1 := frame.Counter(r.ledger().Checkpoint().Sequence)
	if l1 <= l0 || frame.Counter(r.head().Sequence) != h0+1 {
		t.Fatalf("the case needs the ledger and then the launch head moved: ledger %d to %d", l0, l1)
	}
	// Held, in order: (l0..l1, h0), then (l1, h0+1).
	held := func(c homegate.Change) bool {
		return c.Launch == h0 && c.Ledger >= l0 && c.Ledger <= l1 || c == homegate.Change{Ledger: l1, Launch: h0 + 1}
	}
	select {
	case c := <-w:
		if !held(c) {
			t.Fatalf("the watch got %+v, a pair the home never held", c)
		}
	default:
	}
	be.Changed()
	if got := recv(t, w); got != (homegate.Change{Ledger: l1, Launch: h0 + 1}) {
		t.Fatalf("after the next wake %+v", got)
	}
}

// testReceiptTextExact: ParseReceipt takes only the text FormatReceipt
// writes. The base64 decoder skips CR and LF, so a line break anywhere is
// refused before it decodes.
func testReceiptTextExact(t *testing.T) {
	sig := base64.RawURLEncoding.EncodeToString([]byte("a signature of some length"))
	text := FormatReceipt(checkpoint.Receipt{Body: []byte(`{"a receipt body":"of some length"}`), Signature: []byte(sig)})
	if _, err := ParseReceipt(text); err != nil {
		t.Fatalf("the formatted text: %v", err)
	}
	dot := strings.IndexByte(text, '.')
	for _, at := range []int{0, 4, dot, dot + 1, dot + 5, len(text)} {
		for _, br := range []string{"\n", "\r", "\r\n"} {
			bad := text[:at] + br + text[at:]
			if _, err := ParseReceipt(bad); err == nil {
				t.Errorf("ParseReceipt accepted %q", bad)
			}
		}
	}
}

// gatedClock is a fake clock whose first boot-time reading, once armed,
// waits after it read the time until it is let go.
type gatedClock struct {
	fakeClock
	armed   atomic.Bool
	sampled chan struct{}
	release chan struct{}
}

func (c *gatedClock) Boottime() uint64 {
	v := c.fakeClock.Boottime()
	if c.armed.CompareAndSwap(true, false) {
		close(c.sampled)
		<-c.release
	}
	return v
}

// testBudgetClockUnderLock: a read delayed after it read the boot clock
// cannot rewind the bucket behind a newer read, so one interval refills it
// once (N1 section 2.4).
func testBudgetClockUnderLock(t *testing.T) {
	clock := &gatedClock{fakeClock: fakeClock{boot: startBoot, real: startReal},
		sampled: make(chan struct{}), release: make(chan struct{})}
	be, err := New(Config{Store: &fakeStore{}, Binding: enrollment.Binding{Header: assignment.Header{Authority: testAuthority}},
		Daemon: homegate.DaemonPin{Authority: testAuthority, Store: "ataniqd"}, BootID: testBoot,
		Clock: clock, Epochs: &memEpochs{}, Activation: offState})
	must(t, err)
	for i := range ReadBudget {
		if !be.takeRead() {
			t.Fatalf("read %d of a full bucket refused", i+1)
		}
	}
	var took atomic.Int64
	take := func() {
		if be.takeRead() {
			took.Add(1)
		}
	}
	// A reads the clock one interval on, then waits; B reads it two on.
	clock.advance(ReadRefill, ReadRefill)
	clock.armed.Store(true)
	a := make(chan struct{})
	go func() { take(); close(a) }()
	<-clock.sampled
	clock.advance(ReadRefill, ReadRefill)
	b := make(chan struct{})
	go func() { take(); close(b) }()
	// B finishes first unless A holds the bucket while it reads the clock.
	select {
	case <-b:
	case <-time.After(200 * time.Millisecond):
	}
	close(clock.release)
	<-a
	<-b
	take()
	if n := took.Load(); n != 2 {
		t.Fatalf("%d reads in two intervals of an empty bucket, want 2", n)
	}
}
