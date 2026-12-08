package leadlifecycle

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/assignment/wire"
	"ataniq/internal/dispatch"
	"ataniq/internal/dispatch/admission"
	"ataniq/internal/homeclient"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// The test doubles of the home seam: a fake home that seals, with the rig's
// home key, the record the home would issue for a bind, and a fake live source
// over the rig's registry. Neither opens a socket or writes, except where a
// test makes the fake home act as the home client does for a late record.

// dSession is a home session of the tests: a fence and the key ID of a made-up
// session key.
func dSession(fence, seed byte) launchrec.Session {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize)).Public().(ed25519.PublicKey)
	return launchrec.Session{Fence: uint64(fence), SessionKeyID: wire.KeyID(key), WitnessRevision: 12}
}

func sessionText(s launchrec.Session) string {
	return homeclient.SessionText(homeclient.WitnessSession{SessionKeyID: s.SessionKeyID, Fence: s.Fence})
}

// homeErr is a refusal of the home client with its reason.
func homeErr(reason string) error {
	return &homeclient.Error{Reason: reason, Detail: "made up by the test"}
}

// fakeHome is a test double of [Home].
type fakeHome struct {
	m *mRig

	mu    sync.Mutex
	binds []homeclient.BindRequest
	// records are the records Bind returned, in order.
	records                         []launchrec.Verified
	bindCalls, validCalls, srcCalls int
	// bindErr refuses every Bind with it.
	bindErr error
	// expireAtBind makes Bind act as the home client does for a record that
	// came back past its window.
	expireAtBind bool
	// session is the session the records name.
	session launchrec.Session
	// valid is what StillValid returns.
	valid error
	// edit changes a record before it is sealed.
	edit func(*launchrec.Record)
	// forbid fails the test on any call.
	forbid bool
	// role is the role of the last Bind.
	role leadrole.Role
}

func (h *fakeHome) called(what string) {
	if h.forbid {
		h.m.t.Errorf("the home's %s was called", what)
	}
}

// Bind implements [Home]: it records the request and returns the record the
// home would issue for it, sealed and verified, without writing anything.
func (h *fakeHome) Bind(ctx context.Context, req homeclient.BindRequest) (launchrec.Verified, error) {
	h.mu.Lock()
	h.bindCalls++
	h.binds = append(h.binds, req)
	bindErr, expire, session, edit := h.bindErr, h.expireAtBind, h.session, h.edit
	h.mu.Unlock()
	h.called("Bind")
	if bindErr != nil {
		return launchrec.Verified{}, bindErr
	}
	role, err := leadrole.Parse(req.Role)
	if err != nil {
		return launchrec.Verified{}, err
	}
	var decision *launchrec.Decision
	if raw := bytes.TrimSpace(req.Decision); len(raw) != 0 && string(raw) != "null" {
		decision = &launchrec.Decision{}
		if err := json.Unmarshal(raw, decision); err != nil {
			return launchrec.Verified{}, err
		}
	}
	d := h.m.dRig
	l := d.seal(role, func(r *launchrec.Record) {
		r.RequestID, r.Key, r.Head, r.PublicDigest = req.RequestID, req.Key, req.Head, req.PublicDigest
		r.Role, r.ProfileDigest, r.Decision, r.Session = req.Role, req.ProfileDigest, decision, session
		r.Parent = nil
		if p := req.Parent; p != nil {
			r.Parent = &launchrec.Parent{RoleEpoch: p.Epoch, LaunchIntent: p.Intent}
		}
		if edit != nil {
			edit(r)
		}
	})
	v := launchrec.Verified{
		Record: l.rec, Line: l.line, LaunchID: l.id, TupleDigest: l.rec.Unit.TupleDigest,
		HolderUnit: l.name(unitid.Holder), WorkloadUnit: l.name(unitid.Workload),
	}
	h.mu.Lock()
	h.role = role
	h.mu.Unlock()
	if expire {
		if _, err := d.reg.BeginLaunchBound(role, v.Line); err != nil {
			return launchrec.Verified{}, homeErr(homeclient.ReasonRegistryWrite)
		}
		if _, err := d.reg.RecordOutcomeWith(role, v.LaunchIntent, v.RoleEpoch, leadregistry.OutcomeExpiredUnsent,
			leadregistry.UnitEvidence{}, leadregistry.OutcomeOptions{}); err != nil {
			return launchrec.Verified{}, homeErr(homeclient.ReasonRegistryWrite)
		}
		return launchrec.Verified{}, homeErr(homeclient.ReasonExpiredUnsent)
	}
	h.mu.Lock()
	h.records = append(h.records, v)
	h.mu.Unlock()
	return v, nil
}

// StillValid implements [Home].
func (h *fakeHome) StillValid(v launchrec.Verified) error {
	h.mu.Lock()
	h.validCalls++
	err := h.valid
	h.mu.Unlock()
	h.called("StillValid")
	return err
}

// LiveSource implements [Home].
func (h *fakeHome) LiveSource() admission.LiveSource {
	h.mu.Lock()
	h.srcCalls++
	h.mu.Unlock()
	h.called("LiveSource")
	return h.m.src
}

func (h *fakeHome) lastRole() leadrole.Role {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.role
}

// last is the record of the last Bind that returned one.
func (h *fakeHome) last() launchrec.Verified {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.records) == 0 {
		h.m.t.Fatal("the home bound no record")
	}
	return h.records[len(h.records)-1]
}

// counts are the calls of the home's three methods and of the live source.
func (h *fakeHome) counts() [4]int {
	h.mu.Lock()
	b, v, s := h.bindCalls, h.validCalls, h.srcCalls
	h.mu.Unlock()
	return [4]int{b, v, s, h.m.src.count()}
}

// fakeSource is a test double of the admission's live source: the row of the
// record's key with the test's holder, and the live facts, whose launch is read
// from the registry's current intent of the role at the time of the call.
type fakeSource struct {
	m *mRig

	mu    sync.Mutex
	calls int
	err   error
	// holder is the row's holder.
	holder assignment.Binding
	// session is the live session.
	session string
	// head, when set, changes the row's head.
	head func(assignment.Head) assignment.Head
	// launch, when set, replaces the launch read from the registry.
	launch func(assignment.LaunchID) assignment.LaunchID
	// seen are the launches the calls returned, in order.
	seen []assignment.LaunchID
	// forbid fails the test on any call.
	forbid bool
}

func (s *fakeSource) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// Snapshot implements admission.LiveSource.
func (s *fakeSource) Snapshot(ctx context.Context) (admission.Snapshot, error) {
	s.mu.Lock()
	s.calls++
	err, holder, session, headOf, launchOf, forbid := s.err, s.holder, s.session, s.head, s.launch, s.forbid
	s.mu.Unlock()
	if forbid {
		s.m.t.Error("the live source was called")
	}
	if err != nil {
		return admission.Snapshot{}, err
	}
	role := s.m.home.lastRole()
	e, err := s.m.reg.Get(role)
	if err != nil {
		return admission.Snapshot{}, err
	}
	if e.Assignment == nil {
		return admission.Snapshot{}, errors.New("the role has no define with an assignment")
	}
	head := e.Assignment.Head
	if headOf != nil {
		head = headOf(head)
	}
	live := assignment.LiveFacts{Activation: true, Session: session, LiveRoutes: []string{homeclient.RouteHome}}
	if in := e.Intent; in != nil {
		live.Launch = assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID}
		live.LaunchKey, live.LaunchGeneration, live.LaunchBindingID = head.Key, head.Generation, head.BindingID
	}
	if launchOf != nil {
		live.Launch = launchOf(live.Launch)
	}
	s.mu.Lock()
	s.seen = append(s.seen, live.Launch)
	s.mu.Unlock()
	return admission.Snapshot{Row: assignment.Row{Head: head, Holder: holder, PublicDigest: e.Assignment.PublicDigest}, Live: live}, nil
}

// countingBoundary counts the entries into the boundary it wraps.
type countingBoundary struct {
	inner dispatch.Boundary
	mu    sync.Mutex
	n     int
}

func (b *countingBoundary) Start(ctx context.Context, in dispatch.Intent) (dispatch.StartStatus, string, error) {
	b.mu.Lock()
	b.n++
	b.mu.Unlock()
	return b.inner.Start(ctx, in)
}

func (b *countingBoundary) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.n
}

// Ways a start-holder ends that only the launcher's start has: consumed and
// sent and then an error that is not a lost reply, and consumed and never
// sent.
const (
	sendSentFails = "sent-fails"
	sendNotSent   = "not-sent"
)

// mRig is the managed rig with a fake home: its controller has a Home, and the
// test launcher's start-holder starts the holder in the fake manager.
type mRig struct {
	*dRig
	home *fakeHome
	src  *fakeSource
	// holder is the daemon's binding of the row, without its ID.
	holder assignment.Binding

	mu sync.Mutex
	// how is the way the next start-holder ends; "" is sendOK.
	how string
	// beforeStart runs at every start-holder, before anything is consumed.
	beforeStart func(name string)
	nreq        int
}

func newMRig(t *testing.T) *mRig {
	t.Helper()
	d := newDRig(t)
	m := &mRig{dRig: d}
	m.holder = assignment.Binding{
		Authority: d.id.Authority, Conversation: "conv-0001", Incarnation: d.id.Incarnation,
		Kind: "managed", Store: launchrec.DaemonStore,
	}
	sess := dSession(7, 7)
	m.home = &fakeHome{m: m, session: sess}
	m.src = &fakeSource{m: m, session: sessionText(sess)}
	d.home = m.home
	d.fl.onStart = m.startHolder
	d.restart()
	return m
}

// define defines the role and makes its row's holder the daemon's binding.
func (m *mRig) define(role leadrole.Role) {
	m.t.Helper()
	m.dRig.define(role)
	h := m.holder
	h.ID = "bind-" + role.Project()
	m.src.mu.Lock()
	m.src.holder = h
	m.src.mu.Unlock()
}

// testDecision is a seat-start object of the tests.
var testDecision = json.RawMessage(`{"card_id":"cc-0001","card_sha256":"` + hex64("5a6b7c8d") +
	`","decided_at":"2026-03-01T10:00:00Z","kind":"` + launchrec.DecisionKindSeatStart + `"}`)

// req is a bound start of the role with a new request ID: a lead's carries a
// decision.
func (m *mRig) req(role leadrole.Role) BoundStart {
	m.mu.Lock()
	m.nreq++
	n := m.nreq
	m.mu.Unlock()
	h := m.holder
	h.ID = "bind-" + role.Project()
	r := BoundStart{Role: role, RequestID: fmt.Sprintf("%032x", 0xa000+n), Holder: h}
	if role.Kind() == leadrole.KindLead {
		r.Decision = testDecision
	}
	return r
}

// start runs StartBound with the fake clock driven. A crash of the hook
// (a panic with a crashSignal) is recovered and returned as crashed.
func (m *mRig) start(req BoundStart) (e leadregistry.Entry, err error) {
	m.t.Helper()
	return m.startCtx(context.Background(), req)
}

func (m *mRig) startCtx(ctx context.Context, req BoundStart) (e leadregistry.Entry, err error) {
	m.t.Helper()
	m.drive(func() { e, err = m.ctl.StartBound(ctx, req) })
	return e, err
}

// mustLaunch starts the role with a fresh request and fails the test unless it
// launched.
func (m *mRig) mustLaunch(role leadrole.Role) (*dLaunch, leadregistry.Entry) {
	m.t.Helper()
	e, err := m.start(m.req(role))
	noErr(m.t, err)
	if e.Intent == nil || e.Intent.Outcome != leadregistry.OutcomeLaunched {
		m.t.Fatalf("the start did not launch: %+v", e.Intent)
	}
	return m.launchOf(m.home.last()), e
}

func (m *mRig) launchOf(v launchrec.Verified) *dLaunch {
	m.t.Helper()
	role, err := leadrole.Parse(v.Role)
	noErr(m.t, err)
	return &dLaunch{role: role, rec: v.Record, line: v.Line, id: v.LaunchID, tup: v.Tuple()}
}

// startHolder is the launcher's start-holder for the test launcher: it
// consumes both names of the launch on the first start, marks the holder sent
// and starts it in the fake manager the way m.how says, and answers as the
// client would. A name it consumed before is refused.
func (m *mRig) startHolder(line []byte, name string) (leadunit.State, error) {
	m.mu.Lock()
	hook, how := m.beforeStart, m.how
	m.mu.Unlock()
	if hook != nil {
		hook(name)
	}
	rec, err := launchrec.Decode(line)
	if err != nil {
		return leadunit.State{}, err
	}
	role, err := leadrole.Parse(rec.Role)
	if err != nil {
		return leadunit.State{}, err
	}
	if m.fl.name(name) != nil {
		return leadunit.State{}, errors.New("launcher refused: consumed")
	}
	m.consume(&dLaunch{role: role, rec: rec, line: line, id: rec.LaunchID(), tup: rec.Tuple()})
	switch how {
	case sendNotSent:
		return leadunit.State{}, errors.New("launcher refused: the start was not sent")
	case "holder-preflight-refused":
		m.fl.markSent(name)
		return leadunit.State{}, ErrHolderPreflight
	case sendSentFails:
		m.fl.markSent(name)
		return leadunit.State{}, errors.New("launcher refused after the send: start-failed")
	}
	n := m.fl.name(name)
	m.fl.markSent(name)
	if err := m.fake.PlaceGoFile(n.spec.GoFile); err != nil {
		return leadunit.State{}, err
	}
	switch how {
	case sendLostReply:
		m.fake.LoseNextStartReply(name)
	case sendDropped:
		m.fake.DropNextStart(name)
	case sendLate:
		m.fake.LateNextStart(name)
	}
	return m.fake.Start(context.Background(), n.spec)
}

// startCalls counts the test launcher's start calls per name.
func (m *mRig) startCalls() map[string]int {
	out := map[string]int{}
	for _, c := range m.fl.callsOf("start") {
		out[c.name]++
	}
	return out
}

func (m *mRig) setHow(how string) {
	m.mu.Lock()
	m.how = how
	m.mu.Unlock()
}
