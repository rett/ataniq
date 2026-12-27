package seatlink

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/seatapp"
	"ataniq/internal/seatgate"
)

const testDisplayID = "0123456789abcdef"

// ctlHeld is a control card the fake desk holds.
type ctlHeld struct {
	raw     []byte
	digest  string
	state   string
	expires time.Time
}

// controlDesk is the daemon's side of seat.control, as the link takes it: a
// held card list and a state. The decisions are the decision desk's, which
// hangs its verbs here.
type controlDesk struct {
	mu    sync.Mutex
	gate  string
	cards map[string]ctlHeld
	state ctlStateResult
	// What it was asked: the verbs, their params and the acts.
	verbs []string
	acts  []ctlAct
	wire  [][]byte
	// What it answers beside the above: a code for an act, the card an
	// unlock raises, and a change to the show's answer.
	actCode    string
	actCard    string
	tamperShow func(*ctlShowResult)
	// rawState, when set, is the state's answer as it goes on the wire.
	rawState json.RawMessage
	// verb answers a verb the desk does not know, with the desk's lock held,
	// and other an operation that is not seat.control.
	verb  func(verb string, params json.RawMessage) (json.RawMessage, error)
	other func(op string, params json.RawMessage) (json.RawMessage, error)
}

func (d *controlDesk) calls() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.verbs...)
}

func (d *controlDesk) handle(_ context.Context, _ seatgate.Peer, op string, params json.RawMessage) (json.RawMessage, error) {
	if op != OpControl {
		if d.other != nil {
			return d.other(op, params)
		}
		return nil, seatgate.NewCodedError(codeUnknownOp)
	}
	var head struct {
		Verb string `json:"verb"`
	}
	if json.Unmarshal(params, &head) != nil {
		return nil, seatgate.NewCodedError("bad-params")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.verbs = append(d.verbs, head.Verb)
	d.wire = append(d.wire, append([]byte(nil), params...))
	switch head.Verb {
	case ctlVerbState:
		var q ctlState
		if seatgate.DecodeStrict(params, &q) != nil {
			return nil, seatgate.NewCodedError("bad-params")
		}
		if d.rawState != nil {
			return d.rawState, nil
		}
		return json.Marshal(d.state)
	case ctlVerbShow:
		var q ctlShow
		if seatgate.DecodeStrict(params, &q) != nil {
			return nil, seatgate.NewCodedError("bad-params")
		}
		h, ok := d.cards[q.Card]
		if !ok {
			return nil, seatgate.NewCodedError(codeApprovalVoid)
		}
		res := ctlShowResult{Card: h.raw, SHA256: h.digest, ExpiresAt: record.FormatTime(h.expires), State: h.state}
		if d.tamperShow != nil {
			d.tamperShow(&res)
		}
		return json.Marshal(res)
	case ctlVerbAct:
		var q ctlAct
		if seatgate.DecodeStrict(params, &q) != nil {
			return nil, seatgate.NewCodedError("bad-params")
		}
		d.acts = append(d.acts, q)
		if d.actCode != "" {
			return nil, seatgate.NewCodedError(d.actCode)
		}
		return json.Marshal(ctlActResult{Card: d.actCard})
	}
	// The verbs of the decisions are the decision desk's (controldecide_test.go).
	if d.verb != nil {
		return d.verb(head.Verb, params)
	}
	return nil, seatgate.NewCodedError("bad-params")
}

// ctlRig is a gate that serves the control desk, and a link to it with the
// gate's pin.
type ctlRig struct {
	desk *controlDesk
	link *Daemon
	gate *gate
	seat seatgate.Identity
	now  time.Time
}

func newCtlRig(t *testing.T, caps ...string) *ctlRig {
	t.Helper()
	if caps == nil {
		caps = []string{"control"}
	}
	r := &ctlRig{desk: &controlDesk{cards: map[string]ctlHeld{}}, now: time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)}
	seat := newIdentity(t, "seat")
	r.seat = seat
	r.gate = serveGateCaps(t, []string{seat.Fingerprint()}, caps, r.desk.handle)
	r.desk.gate = r.gate.id.Fingerprint()
	r.link = dialPinned(t, r.gate, seat)
	r.link.gnow = func() time.Time { return r.now }
	return r
}

// hold makes the desk hold the card, in its canonical bytes, in the state
// given, ending 15 minutes after the rig's time.
func (r *ctlRig) hold(t *testing.T, c controlcard.Card, state string) {
	t.Helper()
	raw, err := controlcard.Encode(c)
	if err != nil {
		t.Fatal(err)
	}
	r.desk.mu.Lock()
	r.desk.cards[c.ID] = ctlHeld{raw: raw, digest: record.Digest(raw), state: state, expires: r.now.Add(15 * time.Minute)}
	r.desk.mu.Unlock()
}

func (r *ctlRig) digest(id string) string {
	r.desk.mu.Lock()
	defer r.desk.mu.Unlock()
	return r.desk.cards[id].digest
}

// show reads a card through the link, as the Card page does.
func (r *ctlRig) show(t *testing.T, id string) seatapp.ControlCard {
	t.Helper()
	c, err := r.link.ControlCard(context.Background(), id)
	if err != nil {
		t.Fatalf("show %s: %v", id, err)
	}
	return c
}

// ctlCard builds the common fields of a control card of the kind, for the
// gate the rig's desk is.
func mkCard(gate, kind, id, code string) controlcard.Card {
	c := controlcard.Card{
		Schema: controlcard.Schema, Kind: kind, ID: id, Code: code,
		Home:      controlcard.Home{Name: "tools home", Gate: gate},
		Desk:      controlcard.Desk{Account: "ataniq-desk-owner", Principal: "desk:owner"},
		Requested: "2026-11-22T11:50:07Z", SeatKeys: 2,
	}
	if kind != controlcard.KindUnlock {
		c.Desk.Conn = &controlcard.Conn{Hash: strings.Repeat("c", 64), Nonce: strings.Repeat("ab", 8), Opened: "2026-11-22T11:41:55Z", Count: 1}
	}
	return c
}

func mkLead(project string) controlcard.Lead {
	return controlcard.Lead{Authority: strings.Repeat("9", 64), Project: project, Role: "lead", Generation: "4", BindingID: "b-5e21"}
}

func mkWindow(gate string) controlcard.Card {
	c := mkCard(gate, controlcard.KindWindow, "cc-win-0001", "K7Q-4MZ")
	c.Window = &controlcard.Window{
		Targets: []controlcard.Target{
			{Lead: mkLead("tools"), Launch: &controlcard.Launch{RoleEpoch: "12", Intent: "a3f09c" + strings.Repeat("0", 26)}},
			{Lead: mkLead("web"), Launch: &controlcard.Launch{RoleEpoch: "3", Intent: "77c1e0" + strings.Repeat("1", 26)}},
		},
		Ops: []string{controlcard.OpStop, controlcard.OpStart}, IdleSeconds: 1800, AbsoluteSeconds: 28800, ClosesBy: "2026-11-22T19:50:07Z",
		LastClosed: &controlcard.Closed{At: "2026-11-22T09:58:00Z", Reason: "idle"}, Held: 2,
	}
	return c
}

func mkRenew(gate string) controlcard.Card {
	c := mkWindow(gate)
	c.ID, c.Kind, c.Code = "cc-renew-0001", controlcard.KindRenew, "R5T-8WD"
	c.Window.OtherWindowOpen = true
	c.Renew = &controlcard.Renew{Epoch: 3, Opened: "2026-11-22T10:43:00Z", Operations: 14,
		Queued: []controlcard.Queued{{Lead: mkLead("tools"), Count: 2}}}
	return c
}

func mkStart(gate string) controlcard.Card {
	c := mkCard(gate, controlcard.KindStart, "cc-start-0001", "R2D-9XK")
	c.Start = &controlcard.Start{
		WindowOpened: "2026-11-22T10:43:00Z", WindowEpoch: 3,
		Key:  controlcard.Key{Home: strings.Repeat("9", 64), Project: "tools", Role: "lead"},
		Head: controlcard.Head{BindingID: "b-5e21", Generation: "4"}, Role: "lead",
		Supersedes:    &controlcard.Supersedes{RoleEpoch: "12", Intent: "a3f09c" + strings.Repeat("0", 26), Outcome: "stopped"},
		ProfileDigest: strings.Repeat("7", 64),
		Definition:    controlcard.Definition{Revision: "7", SHA256: strings.Repeat("5", 64)},
		Provider: controlcard.Provider{Name: "provider-a", Build: "2.1.119", PermissionMode: "accept-edits", Class: "edit",
			RemoteControlOff: true, WorkspaceHooksOff: true, HookSettingsReadOnly: true},
		Sandbox:   controlcard.Sandbox{Profile: "lead-default", Revision: "4", Egress: "provider-only", EgressRevision: "2"},
		Workspace: "tools/main", Budget: "provider budget: 62% of the day left",
	}
	return c
}

func mkUnlock(gate string) controlcard.Card {
	c := mkCard(gate, controlcard.KindUnlock, "cc-unlock-0001", "M3P-6HJ")
	c.Unlock = &controlcard.Unlock{LockedAt: "2026-11-22T11:30:00Z", LockedBy: controlcard.LockedBySeat, Held: 3, BrakeRestored: true}
	return c
}

func mustTime(s string) time.Time {
	t, err := record.ParseTime(s)
	if err != nil {
		panic(err)
	}
	return t
}

// TestN4 holds the link's side of the desk's control cards: the cards built
// from the daemon's bytes, the state of the banner, the seat's acts, the
// unlock card, and the control challenge a decision is drawn over.
func TestN4(t *testing.T) {
	t.Run("WindowCardShowsFirstLaunch", func(t *testing.T) {
		c := mkWindow(strings.Repeat("a", 64))
		c.Window.Targets[1].Launch = nil
		digest, err := controlcard.Digest(c)
		if err != nil {
			t.Fatal(err)
		}
		got := viewOfControl(c, digest, mustTime("2026-11-22T12:05:07Z"), "pending")
		if !got.Whole() || len(got.Window.Leads) != 2 || got.Window.Leads[0].Launch != "12·a3f09c" || got.Window.Leads[1].Launch != "" {
			t.Fatalf("window leads: %+v", got.Window)
		}
	})
	t.Run("WindowCardShowsAllFields", func(t *testing.T) {
		r := newCtlRig(t)
		r.hold(t, mkWindow(r.desk.gate), "pending")
		r.hold(t, mkRenew(r.desk.gate), "pending")
		got := r.show(t, "cc-win-0001")
		want := seatapp.ControlCard{
			ID: "cc-win-0001", Kind: "window", Code: "K7Q-4MZ", BindingSHA256: r.digest("cc-win-0001"),
			Requested: mustTime("2026-11-22T11:50:07Z"), Expires: r.now.Add(15 * time.Minute),
			HomeName: "tools home", Gate: r.desk.gate, Account: "ataniq-desk-owner", Principal: "desk:owner",
			Conn:     &seatapp.ControlConn{Opened: mustTime("2026-11-22T11:41:55Z"), Count: 1},
			SeatKeys: 2,
			Window: &seatapp.ControlWindowCard{
				Leads: []seatapp.ControlLead{
					{Project: "tools", Role: "lead", Authority: strings.Repeat("9", 64), Launch: "12·a3f09c"},
					{Project: "web", Role: "lead", Authority: strings.Repeat("9", 64), Launch: "3·77c1e0"},
				},
				Ops: []string{"stop", "start"}, IdleSeconds: 1800, AbsoluteSeconds: 28800, ClosesBy: mustTime("2026-11-22T19:50:07Z"),
				LastClosed: mustTime("2026-11-22T09:58:00Z"), LastClosedReason: "idle", Held: 2,
			},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("window card\n got %+v\nwant %+v", got, want)
		}
		if !got.Whole() {
			t.Error("a card the daemon wrote is not whole")
		}
		renew := r.show(t, "cc-renew-0001")
		if rn := renew.Renew; renew.Kind != "renew" || rn == nil || rn.Epoch != 3 || rn.Operations != 14 || rn.Opened != mustTime("2026-11-22T10:43:00Z") ||
			len(rn.Queued) != 1 || rn.Queued[0] != (seatapp.ControlQueued{Project: "tools", Role: "lead", Authority: strings.Repeat("9", 64), Count: 2}) ||
			renew.Window == nil || !renew.Window.OtherWindowOpen {
			t.Errorf("renew card %+v", renew)
		}
		// The card was asked for by its id alone, and the gate was asked once each.
		if v := r.desk.calls(); !reflect.DeepEqual(v, []string{"show", "show"}) {
			t.Errorf("calls %v", v)
		}
		wire := r.desk.wire[0]
		if string(wire) != `{"verb":"show","card":"cc-win-0001"}` {
			t.Errorf("params %s", wire)
		}
	})

	t.Run("StartCardShowsAllFields", func(t *testing.T) {
		r := newCtlRig(t)
		r.hold(t, mkStart(r.desk.gate), "pending")
		got := r.show(t, "cc-start-0001")
		want := &seatapp.ControlStartCard{
			WindowOpened: mustTime("2026-11-22T10:43:00Z"), WindowEpoch: 3,
			Project: "tools", Role: "lead", Authority: strings.Repeat("9", 64),
			Supersedes: "12·a3f09c", Outcome: "stopped", Generation: "4", BindingID: "b-5e21", ProfileDigest: strings.Repeat("7", 64),
			DefinitionRevision: "7", DefinitionSHA256: strings.Repeat("5", 64),
			Provider: "provider-a", Build: "2.1.119", PermissionMode: "accept-edits", Class: "edit",
			RemoteControlOff: true, WorkspaceHooksOff: true, HookSettingsReadOnly: true,
			Sandbox: "lead-default", SandboxRevision: "4", Egress: "provider-only", EgressRevision: "2",
			Workspace: "tools/main", Budget: "provider budget: 62% of the day left",
		}
		if !reflect.DeepEqual(got.Start, want) {
			t.Errorf("start block\n got %+v\nwant %+v", got.Start, want)
		}
		if got.Kind != "start" || got.Code != "R2D-9XK" || got.Window != nil || got.Unlock != nil {
			t.Errorf("start card %+v", got)
		}
		// A role's first launch follows nothing.
		c := mkStart(r.desk.gate)
		c.Start.Supersedes = nil
		r.hold(t, c, "pending")
		if first := r.show(t, "cc-start-0001"); first.Start.Supersedes != "" || first.Start.Outcome != "" {
			t.Errorf("a first launch follows %q", first.Start.Supersedes)
		}
	})

	t.Run("ApproveWithheldWhenTruncated", n4ApproveWithheld)

	t.Run("BannerWhileOpen", func(t *testing.T) {
		r := newCtlRig(t)
		r.desk.state = ctlStateResult{
			Desks:       []ctlDesk{{Principal: "desk:owner", Account: "ataniq-desk-owner", Window: &ctlWindow{Epoch: 3, Opened: "2026-11-22T10:43:00Z", Leads: 2, Operations: 14}}},
			Pending:     []ctlPending{{ID: "cc-start-0001", Kind: "start", Code: "R2D-9XK", Principal: "desk:owner", Asked: "2026-11-22T11:55:00Z", ExpiresAt: "2026-11-22T12:10:00Z"}},
			Credentials: []ctlKey{{ID: testDisplayID, Kind: "platform-passkey", Paired: "2026-11-22T08:00:00Z", New: true}},
		}
		if !r.link.ControlOffered() {
			t.Fatal("a gate with control is not offered")
		}
		ctx := context.Background()
		st, err := r.link.ControlState(ctx)
		if err != nil {
			t.Fatal(err)
		}
		want := seatapp.ControlState{
			Desks: []seatapp.ControlDesk{{Principal: "desk:owner", Account: "ataniq-desk-owner",
				Window: &seatapp.ControlWindow{Epoch: 3, Opened: mustTime("2026-11-22T10:43:00Z"), Leads: 2, Operations: 14}}},
			Pending:     []seatapp.ControlItem{{ID: "cc-start-0001", Kind: "start", Code: "R2D-9XK", Principal: "desk:owner", Asked: mustTime("2026-11-22T11:55:00Z"), Expires: mustTime("2026-11-22T12:10:00Z")}},
			Credentials: []seatapp.ControlCredential{{ID: testDisplayID, Kind: "platform-passkey", Paired: mustTime("2026-11-22T08:00:00Z"), New: true}},
		}
		if !reflect.DeepEqual(st, want) {
			t.Errorf("state\n got %+v\nwant %+v", st, want)
		}
		// The gate is asked once in controlFresh, whoever asks.
		for i := 0; i < 5; i++ {
			if _, err := r.link.ControlState(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if v := r.desk.calls(); len(v) != 1 {
			t.Errorf("the gate was asked %v for the banner of 6 pages", v)
		}
		// The window closes at the desk; the link learns of it when its
		// memory ages out, and not before.
		r.desk.mu.Lock()
		r.desk.state.Desks[0].Window = nil
		r.desk.mu.Unlock()
		r.now = r.now.Add(controlFresh - time.Second)
		if st, _ := r.link.ControlState(ctx); st.Desks[0].Window == nil {
			t.Error("the link asked the gate before its memory aged out")
		}
		r.now = r.now.Add(2 * time.Second)
		if st, _ := r.link.ControlState(ctx); st.Desks[0].Window != nil {
			t.Error("a closed window is still open after the memory aged out")
		}
		if v := r.desk.calls(); len(v) != 2 {
			t.Errorf("calls %v", v)
		}
		// A gate that does not list "control" is not asked, and offers nothing.
		bare := newCtlRig(t, "read")
		if bare.link.ControlOffered() {
			t.Error("a gate without control is offered")
		}
		if _, err := bare.link.ControlState(ctx); !errors.Is(err, seatapp.ErrNotOffered) {
			t.Errorf("state without control: %v", err)
		}
		if v := bare.desk.calls(); len(v) != 0 {
			t.Errorf("a gate without control was asked %v", v)
		}
	})

	t.Run("LockFromSeat", func(t *testing.T) {
		r := newCtlRig(t)
		ctx := context.Background()
		if _, err := r.link.ControlState(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := r.link.ControlAct(ctx, seatapp.ControlActRequest{Credential: testDisplayID, Act: "lock", Principal: "desk:owner"}); err != nil {
			t.Fatalf("lock: %v", err)
		}
		if string(r.desk.wire[len(r.desk.wire)-1]) != `{"credential":"`+testDisplayID+`","verb":"act","act":"lock","principal":"desk:owner","epoch":0}` {
			t.Errorf("params %s", r.desk.wire[len(r.desk.wire)-1])
		}
		// An act drops what the link kept, so the next banner is the desk's.
		if _, err := r.link.ControlState(ctx); err != nil {
			t.Fatal(err)
		}
		if v := r.desk.calls(); !reflect.DeepEqual(v, []string{"state", "act", "state"}) {
			t.Errorf("calls %v", v)
		}
		// Acts and names the wire does not take are not sent.
		before := len(r.desk.calls())
		for _, a := range []seatapp.ControlActRequest{
			{Credential: testDisplayID, Act: "approve", Principal: "desk:owner"},
			{Credential: testDisplayID, Act: "lock", Principal: "Desk:Owner"},
			{Credential: testDisplayID, Act: "lock", Principal: ""},
			{Credential: testDisplayID, Act: "lock", Principal: "desk:owner", Epoch: 3},
			{Credential: testDisplayID, Act: "unlock", Principal: "desk:owner", Epoch: 1},
		} {
			if _, err := r.link.ControlAct(ctx, a); !errors.Is(err, errControlCall) {
				t.Errorf("%+v: %v", a, err)
			}
		}
		if len(r.desk.calls()) != before {
			t.Error("a call the wire does not take was sent")
		}
	})

	t.Run("CloseFromSeat", func(t *testing.T) {
		r := newCtlRig(t)
		ctx := context.Background()
		if _, err := r.link.ControlAct(ctx, seatapp.ControlActRequest{Credential: testDisplayID, Act: "close", Principal: "desk:owner", Epoch: 3}); err != nil {
			t.Fatalf("close: %v", err)
		}
		if string(r.desk.wire[0]) != `{"credential":"`+testDisplayID+`","verb":"act","act":"close","principal":"desk:owner","epoch":3}` {
			t.Errorf("params %s", r.desk.wire[0])
		}
		for _, epoch := range []int{0, -1, controlcard.MaxCount + 1} {
			if _, err := r.link.ControlAct(ctx, seatapp.ControlActRequest{Credential: testDisplayID, Act: "close", Principal: "desk:owner", Epoch: epoch}); !errors.Is(err, errControlCall) {
				t.Errorf("epoch %d: %v", epoch, err)
			}
		}
		// A window that is not the one named is stale; the codes map.
		for code, want := range map[string]error{
			"window-changed": seatapp.ErrControlStale, codeUnknownOp: seatapp.ErrNotOffered, "busy": seatapp.ErrBusy,
			"rate-limited": seatapp.ErrBusy, codeTooManyRefusals: seatapp.ErrBusy,
		} {
			r.desk.mu.Lock()
			r.desk.actCode = code
			r.desk.mu.Unlock()
			if _, err := r.link.ControlAct(ctx, seatapp.ControlActRequest{Credential: testDisplayID, Act: "close", Principal: "desk:owner", Epoch: 2}); !errors.Is(err, want) {
				t.Errorf("code %s: %v, want %v", code, err, want)
			}
		}
		r.desk.mu.Lock()
		r.desk.actCode = "no-such-thing"
		r.desk.mu.Unlock()
		var refused *RefusedError
		if _, err := r.link.ControlAct(ctx, seatapp.ControlActRequest{Credential: testDisplayID, Act: "close", Principal: "desk:owner", Epoch: 2}); !errors.As(err, &refused) || refused.Code != "no-such-thing" {
			t.Errorf("another code: %v", err)
		}
		// A close answers no card.
		r.desk.mu.Lock()
		r.desk.actCode, r.desk.actCard = "", "cc-unlock-0001"
		r.desk.mu.Unlock()
		if _, err := r.link.ControlAct(ctx, seatapp.ControlActRequest{Credential: testDisplayID, Act: "close", Principal: "desk:owner", Epoch: 3}); !errors.Is(err, errControlAnswer) {
			t.Errorf("a close that answers a card: %v", err)
		}
	})

	t.Run("BrakeOffFromSeat", func(t *testing.T) {
		r := newCtlRig(t)
		if _, err := r.link.ControlAct(context.Background(), seatapp.ControlActRequest{Credential: testDisplayID, Act: "brake-off", Principal: "desk:owner"}); err != nil {
			t.Fatalf("brake off: %v", err)
		}
		if string(r.desk.wire[0]) != `{"credential":"`+testDisplayID+`","verb":"act","act":"brake-off","principal":"desk:owner","epoch":0}` {
			t.Errorf("params %s", r.desk.wire[0])
		}
		// A link whose connection dropped sends nothing and says so.
		off := newCtlRig(t, "read")
		if _, err := off.link.ControlAct(context.Background(), seatapp.ControlActRequest{Credential: testDisplayID, Act: "brake-off", Principal: "desk:owner"}); !errors.Is(err, seatapp.ErrNotOffered) {
			t.Errorf("a gate without control: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := r.link.ControlAct(ctx, seatapp.ControlActRequest{Credential: testDisplayID, Act: "brake-off", Principal: "desk:owner"}); !errors.Is(err, seatapp.ErrDaemonUnavailable) {
			t.Errorf("an ended context: %v", err)
		}
		if len(r.desk.calls()) != 1 {
			t.Errorf("calls %v", r.desk.calls())
		}
	})

	t.Run("UnlockCard", func(t *testing.T) {
		p := newPhoneCtlRig(t)
		r := p.ctlRig
		ctx := context.Background()
		// The unlock asks the gate for the card, which the seat then reads.
		r.desk.actCard = "cc-unlock-0001"
		r.hold(t, mkUnlock(r.desk.gate), "pending")
		res, err := r.link.ControlAct(ctx, seatapp.ControlActRequest{Credential: testDisplayID, Act: "unlock", Principal: "desk:owner"})
		if err != nil || res.Card != "cc-unlock-0001" {
			t.Fatalf("unlock: %+v %v", res, err)
		}
		c := r.show(t, res.Card)
		wantUnlock := &seatapp.ControlUnlockCard{LockedAt: mustTime("2026-11-22T11:30:00Z"), LockedBy: "seat", Held: 3, BrakeRestored: true}
		if c.Kind != "unlock" || !reflect.DeepEqual(c.Unlock, wantUnlock) || c.Conn != nil || c.Window != nil || c.Code != "M3P-6HJ" {
			t.Errorf("unlock card %+v", c)
		}
		// An answer that names no control card is no card.
		for _, id := range []string{"", "ap-20261122-0001", "cc-", "cc-UP"} {
			r.desk.mu.Lock()
			r.desk.actCard = id
			r.desk.mu.Unlock()
			if _, err := r.link.ControlAct(ctx, seatapp.ControlActRequest{Credential: testDisplayID, Act: "unlock", Principal: "desk:owner"}); !errors.Is(err, errControlAnswer) {
				t.Errorf("an unlock answered %q: %v", id, err)
			}
		}
		unlockDecision(t, p, c)
	})

	t.Run("CountsLabelledReported", func(t *testing.T) {
		r := newCtlRig(t)
		ctx := context.Background()
		// The link adds, drops and changes no count: each is the card's,
		// which the daemon reports.
		w := mkWindow(r.desk.gate)
		w.Window.Held, w.SeatKeys, w.Desk.Conn.Count = 7, 5, 2
		r.hold(t, w, "pending")
		c := r.show(t, w.ID)
		if c.Window.Held != 7 || c.SeatKeys != 5 || c.Conn.Count != 2 {
			t.Errorf("counts %d %d %d", c.Window.Held, c.SeatKeys, c.Conn.Count)
		}
		rn := mkRenew(r.desk.gate)
		rn.Renew.Operations, rn.Renew.Queued[0].Count = 41, 9
		r.hold(t, rn, "pending")
		if c := r.show(t, rn.ID); c.Renew.Operations != 41 || c.Renew.Queued[0].Count != 9 {
			t.Errorf("renew counts %+v", c.Renew)
		}
		// A count the gate reports out of range is not a count the seat shows.
		r.desk.state = ctlStateResult{Desks: []ctlDesk{{Principal: "desk:owner", Account: "a", Window: &ctlWindow{Epoch: 1, Opened: "2026-11-22T10:43:00Z", Leads: 1, Operations: 14}}}}
		if st, err := r.link.ControlState(ctx); err != nil || st.Desks[0].Window.Operations != 14 {
			t.Errorf("state %+v %v", st, err)
		}
		for name, mod := range map[string]func(*ctlWindow){
			"operations too many": func(w *ctlWindow) { w.Operations = controlcard.MaxCount + 1 },
			"operations negative": func(w *ctlWindow) { w.Operations = -1 },
			"leads negative":      func(w *ctlWindow) { w.Leads = -1 },
			"no epoch":            func(w *ctlWindow) { w.Epoch = 0 },
			"bad time":            func(w *ctlWindow) { w.Opened = "yesterday" },
		} {
			r.now = r.now.Add(controlFresh + time.Second)
			win := ctlWindow{Epoch: 1, Opened: "2026-11-22T10:43:00Z", Leads: 1, Operations: 14}
			mod(&win)
			r.desk.mu.Lock()
			r.desk.state.Desks[0].Window = &win
			r.desk.mu.Unlock()
			if _, err := r.link.ControlState(ctx); !errors.Is(err, errControlAnswer) {
				t.Errorf("%s: %v", name, err)
			}
		}
	})
}

// ctlStateWire is the state a daemon writes for one waiting window card of the
// code.
func ctlStateWire(t *testing.T, code string) string {
	t.Helper()
	b, err := ownerwire.EncodeSeatControlResult(ownerwire.SeatControlResult{Verb: ownerwire.ControlVerbState, State: &ownerwire.SeatControlState{
		Pending: []ownerwire.ControlPending{{ID: "cc-win-0001", Kind: "window", Code: code, Principal: "desk:owner",
			Asked: "2026-11-22T11:50:07Z", ExpiresAt: "2026-11-22T12:05:07Z"}}}})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestControlStateCode: a waiting card is listed with the code of the wire. One
// whose code is missing, as from a daemon that does not know the field, or of
// another form is listed without a code, all else as it was, and its card still
// opens with the code of its bytes. A code that is no text, or that is given
// twice or under another name, is an answer the link does not take.
func TestControlStateCode(t *testing.T) {
	const field = `"code":"K7Q-4MZ",`
	good := ctlStateWire(t, "K7Q-4MZ")
	if strings.Count(good, field) != 1 {
		t.Fatalf("the state has no code: %s", good)
	}
	with := func(s string) json.RawMessage { return json.RawMessage(strings.Replace(good, field, s, 1)) }
	for name, tc := range map[string]struct{ field, code string }{
		"a code":         {field, "K7Q-4MZ"},
		"missing":        {"", ""},
		"empty":          {`"code":"",`, ""},
		"null":           {`"code":null,`, ""},
		"no dash":        {`"code":"K7Q4MZ",`, ""},
		"small letters":  {`"code":"k7q-4mz",`, ""},
		"a letter O":     {`"code":"K7Q-4MO",`, ""},
		"too long":       {`"code":"K7Q-4MZ-8",`, ""},
		"a control byte": {`"code":"K7Q-4M\u001b",`, ""},
		"markup":         {`"code":"<b>K7Q-4MZ</b>",`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := newCtlRig(t)
			r.hold(t, mkWindow(r.desk.gate), "pending")
			r.desk.rawState = with(tc.field)
			st, err := r.link.ControlState(context.Background())
			want := []seatapp.ControlItem{{ID: "cc-win-0001", Kind: "window", Code: tc.code, Principal: "desk:owner",
				Asked: mustTime("2026-11-22T11:50:07Z"), Expires: mustTime("2026-11-22T12:05:07Z")}}
			if err != nil || !reflect.DeepEqual(st.Pending, want) {
				t.Fatalf("listed %+v (%v), want %+v", st.Pending, err, want)
			}
			if c := r.show(t, st.Pending[0].ID); c.Code != "K7Q-4MZ" {
				t.Errorf("the card's page has the code %q", c.Code)
			}
		})
	}
	for _, f := range []string{`"code":7,`, `"code":["K7Q-4MZ"],`, `"Code":"K7Q-4MZ",`, field + field} {
		r := newCtlRig(t)
		r.desk.rawState = with(f)
		if st, err := r.link.ControlState(context.Background()); err == nil || len(st.Pending) != 0 {
			t.Errorf("%s: listed %+v", f, st.Pending)
		}
	}
}

// TestControlStateCodeOlderSeat: a seat that does not know the code reads the
// answer of a daemon that sends it with the same strict decoder, and refuses
// it whole: it lists nothing rather than something it did not understand.
func TestControlStateCodeOlderSeat(t *testing.T) {
	type olderPending struct {
		ID        string `json:"id"`
		Kind      string `json:"kind"`
		Principal string `json:"principal"`
		Asked     string `json:"asked"`
		ExpiresAt string `json:"expires_at"`
	}
	type olderState struct {
		Desks       []ctlDesk      `json:"desks"`
		Pending     []olderPending `json:"pending"`
		Credentials []ctlKey       `json:"credentials"`
	}
	wire := ctlStateWire(t, "K7Q-4MZ")
	var newer, older olderState
	if err := seatgate.DecodeStrict(json.RawMessage(wire), &newer); err == nil {
		t.Errorf("an older seat read %+v", newer)
	}
	if err := seatgate.DecodeStrict(json.RawMessage(strings.Replace(wire, `"code":"K7Q-4MZ",`, "", 1)), &older); err != nil || len(older.Pending) != 1 {
		t.Errorf("an older seat does not read an older daemon: %+v %v", older, err)
	}
}

// TestControlCardIsBuiltOnlyFromWhatItChecks: the card the phone shows is
// built from bytes that are their digest's, that decode with package
// controlcard, that are its canonical form, that are the card asked for and
// that name the gate the link is pinned to; any other answer is no card.
func TestControlCardIsBuiltOnlyFromWhatItChecks(t *testing.T) {
	r := newCtlRig(t)
	ctx := context.Background()
	r.hold(t, mkWindow(r.desk.gate), "pending")
	other := mkWindow(strings.Repeat("e", 64))
	other.ID = "cc-win-0002"
	r.hold(t, other, "pending")
	r.hold(t, mkRenew(r.desk.gate), "pending")
	pretty := func(res *ctlShowResult) { // the same card in another spelling: not its canonical bytes
		var m map[string]any
		json.Unmarshal(res.Card, &m)
		res.Card, _ = json.MarshalIndent(m, "", " ")
		res.SHA256 = record.Digest(res.Card)
	}
	for name, tc := range map[string]struct {
		id     string
		tamper func(*ctlShowResult)
	}{
		"bytes are not the digest's": {"cc-win-0001", func(res *ctlShowResult) { res.SHA256 = strings.Repeat("0", 64) }},
		"another card's bytes":       {"cc-win-0001", func(res *ctlShowResult) { res.Card = []byte(`{"schema":"x"}`); res.SHA256 = record.Digest(res.Card) }},
		"not canonical":              {"cc-win-0001", pretty},
		"bytes cut":                  {"cc-win-0001", func(res *ctlShowResult) { res.Card = res.Card[:len(res.Card)-3]; res.SHA256 = record.Digest(res.Card) }},
		"another id": {"cc-win-0001", func(res *ctlShowResult) {
			res.Card, res.SHA256 = r.desk.cards["cc-renew-0001"].raw, r.desk.cards["cc-renew-0001"].digest
		}},
		"a card of another gate":     {"cc-win-0002", nil},
		"a time that is not a time":  {"cc-win-0001", func(res *ctlShowResult) { res.ExpiresAt = "soon" }},
		"a state that is not a word": {"cc-win-0001", func(res *ctlShowResult) { res.State = "Pending now" }},
		"no state":                   {"cc-win-0001", func(res *ctlShowResult) { res.State = "" }},
	} {
		t.Run(name, func(t *testing.T) {
			r.desk.mu.Lock()
			r.desk.tamperShow = tc.tamper
			r.desk.mu.Unlock()
			if c, err := r.link.ControlCard(ctx, tc.id); !errors.Is(err, errControlAnswer) {
				t.Errorf("%+v %v", c, err)
			}
			if _, ok := r.link.shownControl(tc.id); ok {
				t.Error("the link kept a card it refused")
			}
		})
	}
	// A card the gate does not hold is no card; an id that is not a control
	// card's is not sent.
	r.desk.mu.Lock()
	r.desk.tamperShow = nil
	r.desk.mu.Unlock()
	before := len(r.desk.calls())
	if _, err := r.link.ControlCard(ctx, "cc-none-0001"); !errors.Is(err, seatapp.ErrNoCard) {
		t.Errorf("absent card: %v", err)
	}
	for _, id := range []string{"", "ap-20261122-0001", "cc-", "CC-A", "cc-" + strings.Repeat("a", 49)} {
		if _, err := r.link.ControlCard(ctx, id); !errors.Is(err, seatapp.ErrNoCard) {
			t.Errorf("%q: %v", id, err)
		}
	}
	if got := len(r.desk.calls()) - before; got != 1 {
		t.Errorf("%d calls for the absent card and the ids that are none", got)
	}
	// An ended card is shown as ended, with its state.
	r.hold(t, mkUnlock(r.desk.gate), "approved")
	if c := r.show(t, "cc-unlock-0001"); !c.Ended || c.State != "approved" {
		t.Errorf("an approved card: %+v", c)
	}
}

func TestSkillBindingView(t *testing.T) {
	c := controlcard.Card{Start: &controlcard.Start{Skills: &controlcard.Skills{InstructionSHA256: strings.Repeat("a", 64), Packs: []controlcard.SkillPack{{Name: "sample", SHA256: strings.Repeat("b", 64)}}, More: 2}}}
	v := viewOfControl(c, "", time.Time{}, "pending")
	if !v.Start.SkillsPinned || v.Start.SkillsMore != 2 || v.Start.InstructionSHA256 != strings.Repeat("a", 64) || len(v.Start.Skills) != 1 || v.Start.Skills[0].Name != "sample" || v.Start.Skills[0].SHA256 != strings.Repeat("b", 64) {
		t.Fatalf("view: %+v", v.Start)
	}
}

func TestKeyAddView(t *testing.T) {
	c := mkCard(strings.Repeat("a", 64), controlcard.KindKeyAdd, "cc-add", "P8A-6HJ")
	c.Desk = controlcard.Desk{}
	k := &controlcard.AddKey{
		Principal: "seat-owner", ID: testDisplayID, CredentialSHA256: testDisplayID + strings.Repeat("b", 48),
		KeySHA256: strings.Repeat("c", 64), Words: strings.Fields("acorn bridge cedar delta ember falcon garden harbor"),
		Kind: "vault-passkey", AAGUID: strings.Join([]string{"d548826e", "79b4", "db40", "a3d8", "11116f7e8349"}, "-"), BackupEligible: true,
		Expires: "2026-11-22T11:55:07Z",
	}
	c.AddKey = k
	digest, err := controlcard.Digest(c)
	if err != nil {
		t.Fatal(err)
	}
	expires := mustTime(k.Expires)
	v := viewOfControl(c, digest, expires, "pending")
	want := &seatapp.ControlAddKeyCard{
		Principal: k.Principal, ID: k.ID, CredentialSHA256: k.CredentialSHA256, KeySHA256: k.KeySHA256,
		Words: k.Words, Kind: k.Kind, Model: "Bitwarden", AAGUID: k.AAGUID, BackupEligible: true, Expires: expires,
	}
	if !v.Whole() || !reflect.DeepEqual(v.AddKey, want) || v.Kind != seatapp.ControlKindKeyAdd ||
		v.Gate != c.Home.Gate || !v.Requested.Equal(mustTime(c.Requested)) || !v.Expires.Equal(expires) {
		t.Fatalf("key addition: %+v, block %+v", v, v.AddKey)
	}
	v.AddKey.Words[0] = "other"
	if k.Words[0] != "acorn" {
		t.Fatal("the view can change the remembered card")
	}
	v = viewOfControl(c, digest, expires.Add(time.Minute), "pending")
	if v.Whole() || !v.AddKey.Expires.Equal(expires) {
		t.Fatal("a conflicting deadline hid the signed expiry or permitted approval")
	}
	if got := claimedModel("00112233-4455-6677-8899-aabbccddeeff"); got != "unknown" {
		t.Errorf("unlisted model: %q", got)
	}
	k.Kind, k.AAGUID = "passkey", ""
	digest, err = controlcard.Digest(c)
	if err != nil {
		t.Fatal(err)
	}
	v = viewOfControl(c, digest, expires, "pending")
	if !v.Whole() || v.AddKey.AAGUID != "" || v.AddKey.Model != "unknown" {
		t.Fatalf("zero AAGUID: %+v", v.AddKey)
	}
}

func TestKeyAddWire(t *testing.T) {
	p := ctlPending{ID: "cc-add", Kind: "key-add", Asked: "2026-11-22T11:55:00Z", ExpiresAt: "2026-11-22T12:00:00Z"}
	r := ctlStateResult{Pending: []ctlPending{p}}
	if state, err := controlStateOf(r); err != nil || state.Pending[0].Kind != "key-add" {
		t.Fatalf("pending add: %+v (%v)", state, err)
	}
	r.Pending[0].Principal = "desk:owner"
	if _, err := controlStateOf(r); err == nil {
		t.Fatal("accepted a key change with a desk")
	}
	for word, want := range map[string]error{"key-probation": seatapp.ErrKeyProbation, "clock-back": seatapp.ErrClockBack} {
		err := &seatgate.RemoteError{Code: word}
		if mapCall(t.Context(), OpControl, err, controlCodes) != want || mapDecideVia(OpControl, err) != want {
			t.Errorf("lost refusal %s", word)
		}
	}
}

func TestControlCredentialRefusalDocs(t *testing.T) {
	src, err := os.ReadFile("control.go")
	if err != nil {
		t.Fatal(err)
	}
	table, _, _ := strings.Cut(string(src), "const (")
	for _, row := range []string{
		"key-revoked, key-unknown seatapp.ErrKeyRevoked",
		"key-probation seatapp.ErrKeyProbation",
		"clock-back seatapp.ErrClockBack",
		"removal-target-unavailable seatapp.ErrRemovalTargetUnavailable",
	} {
		if !strings.Contains(strings.Join(strings.Fields(table), " "), row) {
			t.Errorf("credential refusal table is missing %q", row)
		}
	}
}

func TestControlActRevocationResponse(t *testing.T) {
	for _, tc := range []struct {
		code string
		req  seatapp.ControlActRequest
		want error
	}{
		{"key-unknown", seatapp.ControlActRequest{Act: "lock", Principal: "desk:owner"}, seatapp.ErrKeyRevoked},
		{"key-revoked", seatapp.ControlActRequest{Act: "lock", Principal: "desk:owner"}, seatapp.ErrKeyRevoked},
		{"removal-target-unavailable", seatapp.ControlActRequest{Act: "key-remove", RemoveKeyID: "fedcba9876543210"}, seatapp.ErrRemovalTargetUnavailable},
	} {
		t.Run(tc.code, func(t *testing.T) {
			desk := &controlDesk{actCode: tc.code}
			link, _ := pipeLink(t, newIdentity(t, "seat"), []string{CapControl}, desk.handle)
			tc.req.Credential = testDisplayID
			if _, err := link.ControlAct(t.Context(), tc.req); !errors.Is(err, tc.want) {
				t.Fatalf("act: %v, want %v", err, tc.want)
			}
		})
	}
}
