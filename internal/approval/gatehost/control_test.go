package gatehost

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/seatgate"
)

// allPorts is one fake that is every port the handler knows: the service's
// pairing and reads, its login and decision, its wait and extended wait, the
// chat port and the thread store. A control handler made with it must still
// reach nothing of it but the pairing and the login, and it counts every call
// that reaches any part.
type allPorts struct {
	*fakePort
	*fakeSeat
	mu    sync.Mutex
	extra []string
}

func newAllPorts() *allPorts {
	return &allPorts{fakePort: &fakePort{open: true, code: pairCode}, fakeSeat: &fakeSeat{}}
}

func (a *allPorts) note(op string) {
	a.mu.Lock()
	a.extra = append(a.extra, op)
	a.mu.Unlock()
}

func (a *allPorts) WaitPending(context.Context, string) (ownerwire.SeatWaitResult, error) {
	a.note(ownerwire.OpSeatWait)
	return ownerwire.SeatWaitResult{}, nil
}

func (a *allPorts) WaitPendingChat(context.Context, string, int64, ownerwire.ChatCursorSource) (ownerwire.SeatWaitResult, error) {
	a.note(ownerwire.OpSeatWait)
	return ownerwire.SeatWaitResult{}, nil
}

func (a *allPorts) Chat(context.Context, ownerwire.SeatChatParams) (ownerwire.SeatChatResult, error) {
	a.note(ownerwire.OpSeatChat)
	return ownerwire.SeatChatResult{}, nil
}

func (a *allPorts) Genesis(context.Context, ownerwire.SeatGenesisParams) (ownerwire.SeatGenesisResult, error) {
	a.note(ownerwire.OpSeatGenesis)
	return ownerwire.SeatGenesisResult{}, nil
}

func (a *allPorts) ChatCursor(context.Context) (int64, error) { return 1, nil }
func (a *allPorts) ChatCursorChanged() <-chan struct{}        { return nil }

// calls is how many calls reached any part of the fake.
func (a *allPorts) calls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.fakePort.seen()) + len(a.fakeSeat.seen()) + len(a.extra)
}

var (
	_ Port         = (*allPorts)(nil)
	_ SeatPort     = (*allPorts)(nil)
	_ WaitPort     = (*allPorts)(nil)
	_ ChatWaitPort = (*allPorts)(nil)
	_ ChatPort     = (*allPorts)(nil)
	_ GenesisPort  = (*allPorts)(nil)
)

// controlParams are params the operation's decoder takes, for any operation
// the tests of the control handler name; `{}` for one with no decoder here.
func controlParams(t testing.TB, op string) json.RawMessage {
	t.Helper()
	switch op {
	case ownerwire.OpSeatPair, ownerwire.OpList, ownerwire.OpShow, ownerwire.OpPaths, ownerwire.OpPatch:
		return validParams(t, op)
	case ownerwire.OpSeatLoginChallenge, ownerwire.OpSeatLogin, ownerwire.OpSeatChallenge, ownerwire.OpSeatDecide,
		ownerwire.OpSeatWait, ownerwire.OpSeatGenesis, ownerwire.OpSeatChat:
		return seatParams(t, op)
	}
	return json.RawMessage(`{}`)
}

// newControl makes a control handler over pair and login with the seat's key
// pinned, on a hand-moved clock.
func newControl(t *testing.T, pair PairPort, login LoginPort) (*Handler, *logBook, *testClock) {
	t.Helper()
	lb := &logBook{}
	h, err := NewControl(pair, login, theGate, func(fp string) bool { return fp == seatFP || fp == secondFP }, lb.logf)
	if err != nil {
		t.Fatal(err)
	}
	clk := &testClock{t: h.now()}
	h.now = clk.now
	return h, lb, clk
}

func TestControlHandler(t *testing.T) {
	t.Run("ServesExactlyItsOperations", func(t *testing.T) {
		if got, want := ControlCaps(), []string{"pair", "login"}; !slices.Equal(got, want) {
			t.Fatalf("ControlCaps %q, want %q", got, want)
		}
		served := []string{ownerwire.OpSeatPair, ownerwire.OpSeatLoginChallenge, ownerwire.OpSeatLogin}
		if got := ControlOperations(); !slices.Equal(got, served) {
			t.Fatalf("ControlOperations %q, want %q", got, served)
		}
		ops := slices.Concat(ownerwire.Operations(), ownerwire.GateOperations(), []string{"seat.control", "seat.nope"})
		if !slices.Contains(ops, ownerwire.OpSeatPair) || !slices.Contains(ops, ownerwire.OpSeatWait) {
			t.Fatal("the list of operations is not the wire's")
		}
		seenOp := map[string]bool{}
		for _, op := range ops {
			if seenOp[op] {
				continue
			}
			seenOp[op] = true
			// One handler for each operation: the refusals of each count.
			a := newAllPorts()
			h, _, _ := newControl(t, a.fakePort, a.fakeSeat)
			if !slices.Equal(h.Caps(), ControlCaps()) {
				t.Fatalf("Caps %q, want %q", h.Caps(), ControlCaps())
			}
			out, err := h.Handle(context.Background(), seat, op, controlParams(t, op))
			if slices.Contains(served, op) {
				if err != nil || out == nil {
					t.Errorf("%s: %s, %v", op, out, err)
				}
				if n := len(a.fakePort.seen()) + len(a.fakeSeat.seen()); n != 1 {
					t.Errorf("%s reached the ports %d times", op, n)
				}
				continue
			}
			if out != nil || codeOfErr(err) != CodeUnknownOp {
				t.Errorf("%s: %s, %v", op, out, err)
			}
			if n := a.calls(); n != 0 {
				t.Errorf("%s reached a port %d times", op, n)
			}
		}
	})

	t.Run("NoReadCapability", func(t *testing.T) {
		a := newAllPorts()
		h, lb, _ := newControl(t, a, a)
		for _, op := range []string{ownerwire.OpList, ownerwire.OpShow, ownerwire.OpPaths, ownerwire.OpPatch,
			ownerwire.OpSeatWait, ownerwire.OpSeatGenesis, ownerwire.OpSeatChat} {
			// Three refusals of each, so the bound is reset between them.
			h.bound = bound{}
			for _, params := range []json.RawMessage{controlParams(t, op), nil, json.RawMessage(`not json`)} {
				if out, err := h.Handle(context.Background(), seat, op, params); out != nil || codeOfErr(err) != CodeUnknownOp {
					t.Errorf("%s: %s, %v", op, out, err)
				}
			}
		}
		if n := a.calls(); n != 0 {
			t.Errorf("the fake was called %d times", n)
		}
		for _, c := range []string{CapRead, CapWatch, CapWaitChat, CapGenesis, CapChat, CapDecide} {
			if slices.Contains(h.Caps(), c) {
				t.Errorf("Caps %q hold %s", h.Caps(), c)
			}
		}
		for _, l := range lb.all() {
			if !strings.Contains(l, "an unknown operation refused unknown-op") {
				t.Errorf("log %q", l)
			}
		}
	})

	t.Run("NoQargiDecide", func(t *testing.T) {
		a := newAllPorts()
		h, _, _ := newControl(t, a, a)
		for _, op := range []string{ownerwire.OpSeatChallenge, ownerwire.OpSeatDecide} {
			if out, err := h.Handle(context.Background(), seat, op, controlParams(t, op)); out != nil || codeOfErr(err) != CodeUnknownOp {
				t.Errorf("%s: %s, %v", op, out, err)
			}
		}
		if n := a.calls(); n != 0 {
			t.Errorf("the fake was called %d times: %+v", n, a.fakeSeat.seen())
		}
		if slices.Contains(h.Caps(), CapDecide) {
			t.Errorf("Caps %q hold decide", h.Caps())
		}
	})

	t.Run("UnpinnedPeerRefused", func(t *testing.T) {
		for _, peer := range []seatgate.Peer{{Fingerprint: otherFP}, {}, {Fingerprint: strings.ToUpper(seatFP)}, {Fingerprint: seatFP[:16]}} {
			// A handler for each peer: the peers with no valid fingerprint
			// share one count of the refusal bound.
			a := newAllPorts()
			h, lb, _ := newControl(t, a.fakePort, a.fakeSeat)
			for _, op := range ControlOperations() {
				if out, err := h.Handle(context.Background(), peer, op, controlParams(t, op)); out != nil || codeOfErr(err) != CodeNotPinned {
					t.Errorf("%q %s: %s, %v", peer.Fingerprint, op, out, err)
				}
			}
			if n := a.calls(); n != 0 {
				t.Errorf("%q: a port was called %d times", peer.Fingerprint, n)
			}
			// Each counts: the bound shuts the peer out past RefusalBound.
			ops := ControlOperations()
			for i := 3; i < RefusalBound; i++ {
				if _, err := h.Handle(context.Background(), peer, ops[i%3], controlParams(t, ops[i%3])); codeOfErr(err) != CodeNotPinned {
					t.Fatalf("%q, try %d: %v", peer.Fingerprint, i, err)
				}
			}
			if _, err := h.Handle(context.Background(), peer, ops[0], controlParams(t, ops[0])); codeOfErr(err) != CodeTooManyRefusals {
				t.Errorf("%q past the bound: %v", peer.Fingerprint, err)
			}
			if n := h.Counts()[CodeNotPinned]; n != RefusalBound {
				t.Errorf("%q: %d not-pinned answers counted, want %d", peer.Fingerprint, n, RefusalBound)
			}
			for _, l := range lb.all() {
				if !strings.Contains(l, "refused not-pinned") && !strings.Contains(l, "was refused") {
					t.Errorf("log %q", l)
				}
			}
			if n := a.calls(); n != 0 {
				t.Errorf("%q: a port was called %d times", peer.Fingerprint, n)
			}
		}
	})

	t.Run("NewRejectsMissingParts", func(t *testing.T) {
		pair, login := &fakePort{}, &fakeSeat{}
		bad := func(f func(*ownerwire.Gate)) ownerwire.Gate {
			g := theGate
			f(&g)
			return g
		}
		for name, c := range map[string]struct {
			pair   PairPort
			login  LoginPort
			g      ownerwire.Gate
			pinned func(string) bool
		}{
			"nil pair port":    {nil, login, theGate, pinnedOnly},
			"nil login port":   {pair, nil, theGate, pinnedOnly},
			"nil pin check":    {pair, login, theGate, nil},
			"zero gate":        {pair, login, ownerwire.Gate{}, pinnedOnly},
			"bad instance":     {pair, login, bad(func(g *ownerwire.Gate) { g.Instance = "abc" }), pinnedOnly},
			"upper instance":   {pair, login, bad(func(g *ownerwire.Gate) { g.Instance = strings.ToUpper(g.Instance) }), pinnedOnly},
			"http origin":      {pair, login, bad(func(g *ownerwire.Gate) { g.Origin = "http://seat.example" }), pinnedOnly},
			"rpid not host":    {pair, login, bad(func(g *ownerwire.Gate) { g.RPID = "other.example" }), pinnedOnly},
			"origin with port": {pair, login, bad(func(g *ownerwire.Gate) { g.Origin, g.RPID = "https://seat.example:8443", "seat.example:8443" }), pinnedOnly},
		} {
			if h, err := NewControl(c.pair, c.login, c.g, c.pinned, nil); err == nil || h != nil {
				t.Errorf("%s: handler %v, error %v", name, h, err)
			}
		}
		// And a good set makes one, with no log.
		h, err := NewControl(pair, login, theGate, pinnedOnly, nil)
		if err != nil || h == nil {
			t.Fatalf("a good set: %v", err)
		}
		if _, err := h.Handle(context.Background(), seat, "owner.nothing", nil); codeOfErr(err) != CodeUnknownOp {
			t.Errorf("with no log: %v", err)
		}
	})

	t.Run("PairOtherRelyingPartyRefused", func(t *testing.T) {
		f := &fakePort{open: true, code: pairCode}
		h, _, _ := newControl(t, f, &fakeSeat{})
		for _, rp := range []string{"other.example", "seat.example.evil", "example"} {
			if _, err := h.Handle(context.Background(), seat, ownerwire.OpSeatPair, registeredPair(t, rp)); codeOfErr(err) != CodeCredentialInvalid {
				t.Fatalf("%s: %v", rp, err)
			}
		}
		if n := len(f.seen()); n != 0 {
			t.Fatalf("the port had %d calls", n)
		}
		// The gate's own relying party, and a pairing with no registration
		// (an empty RPID), reach the port.
		if _, err := h.Handle(context.Background(), seat, ownerwire.OpSeatPair, registeredPair(t, theGate.RPID)); err != nil {
			t.Fatalf("the gate's own relying party: %v", err)
		}
		f.mu.Lock()
		f.open = true
		f.mu.Unlock()
		if _, err := h.Handle(context.Background(), seat, ownerwire.OpSeatPair, validParams(t, ownerwire.OpSeatPair)); err != nil {
			t.Fatalf("no registration: %v", err)
		}
		if c := f.seen(); len(c) != 2 || c[0].pair.RPID != theGate.RPID || c[1].pair.RPID != "" {
			t.Fatalf("the port saw %+v", c)
		}
	})

	t.Run("LoginGetsGateAndSeatSource", func(t *testing.T) {
		s := &fakeSeat{}
		f := &fakePort{}
		h, _, _ := newControl(t, f, s)
		want := ownerwire.Source{Surface: "seat", Session: seatFP[:16]}
		for _, op := range []string{ownerwire.OpSeatLoginChallenge, ownerwire.OpSeatLogin} {
			if _, err := h.Handle(context.Background(), seat, op, seatParams(t, op)); err != nil {
				t.Fatalf("%s: %v", op, err)
			}
		}
		calls := s.seen()
		if len(calls) != 2 || calls[0].op != ownerwire.OpSeatLoginChallenge || calls[1].op != ownerwire.OpSeatLogin {
			t.Fatalf("calls %+v", calls)
		}
		for _, c := range calls {
			// The whole value: no decider, and nothing of the peer but the
			// session its key names.
			if c.src != want || c.src.Decider || c.gate != theGate {
				t.Errorf("%s: %+v %+v", c.op, c.src, c.gate)
			}
		}
		if calls[1].login.ChallengeID != anID {
			t.Errorf("login params %+v", calls[1].login)
		}
		// The pairing is handed the same source.
		f.mu.Lock()
		f.open, f.code = true, pairCode
		f.mu.Unlock()
		if _, err := h.Handle(context.Background(), seat, ownerwire.OpSeatPair, validParams(t, ownerwire.OpSeatPair)); err != nil {
			t.Fatal(err)
		}
		if c := f.seen(); len(c) != 1 || c[0].src != want {
			t.Errorf("the pairing was handed %+v", c)
		}
	})

	t.Run("ErrorsAreAnsweredAsForTheOthers", func(t *testing.T) {
		for _, c := range []struct {
			op   string
			err  error
			code string
		}{
			{ownerwire.OpSeatLogin, svcErrChallengeStale, "challenge-stale"},
			{ownerwire.OpSeatLogin, svcErrKeyUnknown, "key-unknown"},
			{ownerwire.OpSeatLoginChallenge, svcErrKeysUnavailable, "keys-unavailable"},
			{ownerwire.OpSeatLoginChallenge, svcErrNotSeat, "failed"},
		} {
			s := &fakeSeat{err: c.err}
			h, lb, _ := newControl(t, &fakePort{}, s)
			_, err := h.Handle(context.Background(), seat, c.op, seatParams(t, c.op))
			if codeOfErr(err) != c.code {
				t.Errorf("%s %v: %v", c.op, c.err, err)
			}
			if l := lb.all(); len(l) != 1 || !strings.Contains(l[0], c.op+" refused "+c.code) {
				t.Errorf("%s %v: log %q", c.op, c.err, l)
			}
		}
		// A login that fails does not count against the bound; a bad
		// params of the pairing does not either.
		s := &fakeSeat{err: svcErrKeyUnknown}
		h, _, _ := newControl(t, &fakePort{}, s)
		for i := 0; i < 4*RefusalBound; i++ {
			if _, err := h.Handle(context.Background(), seat, ownerwire.OpSeatLogin, seatParams(t, ownerwire.OpSeatLogin)); codeOfErr(err) != "key-unknown" {
				t.Fatalf("try %d: %v", i, err)
			}
		}
	})

	t.Run("NilPortIsUnknownOp", func(t *testing.T) {
		// The second guard behind the capability check: a route whose port is
		// not there answers unknown-op and dereferences nothing.
		all := map[string]bool{CapPair: true, CapRead: true, CapLogin: true, CapDecide: true, CapWatch: true, CapGenesis: true, CapChat: true}
		h := &Handler{pinned: pinnedOnly, log: func(string, ...any) {}, now: (&testClock{}).now, caps: all, counts: map[string]int64{}}
		for op := range opCaps {
			if out, err := h.Handle(context.Background(), seat, op, controlParams(t, op)); out != nil || codeOfErr(err) != CodeUnknownOp {
				t.Errorf("%s: %s, %v", op, out, err)
			}
			// Each refusal counts against the bound, so a fresh bound each.
			h.bound = bound{}
		}
	})
}
