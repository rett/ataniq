package leaddaemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/wire"
)

// The tests of the daemon's parts of an interrupt, which hold in every build.
// devlaunch_interrupt_linux_test.go holds the dev build's waiver check,
// devlaunch_off_interrupt_linux_test.go the other builds'.

// intrAskRequest returns the one request of the one proved connection of seen.
func intrAskRequest(t *testing.T, seen []*pk4Seen) wire.Request {
	t.Helper()
	if len(seen) != 1 || !seen[0].proved || len(seen[0].frames) != 3 {
		t.Fatalf("expected one proved connection with one request, got %d", len(seen))
	}
	req, err := wire.DecodeRequest(seen[0].frames[2])
	if err != nil {
		t.Fatal(err)
	}
	return req
}

// TestInterruptHolderRequests holds the composed holders of an interrupt: the
// holder of a launch this daemon released, one authenticated exchange each, a
// status request or an interrupt request with the epoch and the command ID
// and no other member, and no second request when the answer is lost.
func TestInterruptHolderRequests(t *testing.T) {
	x := vhReleased(t)
	v := newVHView(t, x)
	launch := deskLaunchOf(x.binding.Epoch, x.binding.Intent)
	hs := managedSendHolders{views: v.source}
	ctx := context.Background()

	for _, takes := range []bool{false, true} {
		fake := x.fake()
		// A holder that takes messages says nothing about an interrupt.
		fake.status.TakesMessages, fake.status.TakesInterrupt = !takes, takes
		v.controlNet = pk4NewNet(fake.peer)
		if got := hs.takesInterrupt(ctx, vrOwner, v.target, launch); got != takes {
			t.Fatalf("takes an interrupt %v, want %v", got, takes)
		}
		if req := intrAskRequest(t, v.controlNet.wait(t)); !reflect.DeepEqual(req, wire.Request{Op: wire.OpStatus, Epoch: x.binding.Epoch}) {
			t.Fatalf("status request %+v", req)
		}
	}

	want := wire.Request{Op: wire.OpInterrupt, Epoch: x.binding.Epoch, CommandID: "i1"}
	for _, answer := range []wire.Response{{OK: true}, {Code: wire.CodeBusy, Text: "busy"}} {
		fake := x.fake()
		fake.answer = func(wire.LaunchAuthOffer, wire.LaunchAuthProof) []byte {
			b, err := wire.EncodeResponse(answer)
			if err != nil {
				panic(err)
			}
			return b
		}
		v.controlNet = pk4NewNet(fake.peer)
		resp, err := hs.interrupt(ctx, vrOwner, v.target, launch, "i1")
		if err != nil || !reflect.DeepEqual(resp, answer) {
			t.Fatalf("interrupt = %+v, %v, want %+v", resp, err, answer)
		}
		if req := intrAskRequest(t, v.controlNet.wait(t)); !reflect.DeepEqual(req, want) {
			t.Fatalf("interrupt request %+v, want %+v", req, want)
		}
	}

	// An answer that is no response is an error, after one request.
	fake := x.fake()
	fake.answer = func(wire.LaunchAuthOffer, wire.LaunchAuthProof) []byte { return []byte(`{"ok":false}`) }
	v.controlNet = pk4NewNet(fake.peer)
	if resp, err := hs.interrupt(ctx, vrOwner, v.target, launch, "i1"); err == nil {
		t.Fatalf("an answer that is no response gave %+v", resp)
	}
	if req := intrAskRequest(t, v.controlNet.wait(t)); !reflect.DeepEqual(req, want) {
		t.Fatalf("interrupt request %+v, want %+v", req, want)
	}

	// Another launch, another principal and an unreleased holder dial
	// nothing.
	opened := len(v.opened)
	other := deskLaunchOf(x.binding.Epoch+1, x.binding.Intent)
	for _, tc := range []struct {
		name   string
		p      clientapi.Principal
		launch deskcontrol.LaunchID
	}{{"another launch", vrOwner, other}, {"another principal", vrOther, launch}} {
		if hs.takesInterrupt(ctx, tc.p, v.target, tc.launch) {
			t.Errorf("%s: the holder was asked", tc.name)
		}
		if _, err := hs.interrupt(ctx, tc.p, v.target, tc.launch, "i2"); err == nil {
			t.Errorf("%s: an interrupt reached the holder", tc.name)
		}
	}
	if len(v.opened) != opened {
		t.Fatalf("opened %d holder sockets", len(v.opened)-opened)
	}
	y := vhObserved(t)
	unreleased := newVHView(t, y)
	hs, launch = managedSendHolders{views: unreleased.source}, deskLaunchOf(y.binding.Epoch, y.binding.Intent)
	if hs.takesInterrupt(ctx, vrOwner, unreleased.target, launch) {
		t.Error("a holder that was not released was asked")
	}
	if _, err := hs.interrupt(ctx, vrOwner, unreleased.target, launch, "i2"); !errors.Is(err, errViewNotReleased) {
		t.Errorf("an interrupt of a holder that was not released: %v", err)
	}
	if len(unreleased.opened) != 0 {
		t.Fatalf("opened %d sockets of a holder that was not released", len(unreleased.opened))
	}
}

// TestInterruptCallBound holds the bound of an admitted interrupt's request to
// a holder that takes the request: one that never answers is given up at
// interruptCallBound, uncertain and after one request, and one that answers
// late, but inside the bound, is heard. The time is the bubble's: no test waits.
func TestInterruptCallBound(t *testing.T) {
	x := vhReleased(t)
	v := newVHView(t, x)
	hs, launch := managedSendHolders{views: v.source}, deskLaunchOf(x.binding.Epoch, x.binding.Intent)
	ok, err := wire.EncodeResponse(wire.Response{OK: true})
	if err != nil {
		t.Fatal(err)
	}
	want := wire.Request{Op: wire.OpInterrupt, Epoch: x.binding.Epoch, CommandID: "i1"}
	// call sends one interrupt to a holder that answers it with ok when
	// answer returns, and holds the reading, the time taken and the one request.
	call := func(t *testing.T, answer func(ended <-chan struct{}), took time.Duration, result string) {
		ended := make(chan struct{})
		fake := x.fake()
		fake.answer = func(wire.LaunchAuthOffer, wire.LaunchAuthProof) []byte { answer(ended); return ok }
		v.controlNet = pk4NewNet(fake.peer)
		start := time.Now()
		resp, err := hs.interrupt(context.Background(), vrOwner, v.target, launch, "i1")
		spent := time.Since(start)
		close(ended)
		if got, _ := interruptResult(resp, err); got != result || spent != took {
			t.Errorf("interrupt = %+v, %v: %s after %v, want %s after %v", resp, err, got, spent, result, took)
		}
		if req := intrAskRequest(t, v.controlNet.wait(t)); !reflect.DeepEqual(req, want) {
			t.Errorf("interrupt request %+v, want %+v", req, want)
		}
	}

	t.Run("a holder that never answers", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			call(t, func(ended <-chan struct{}) { <-ended }, interruptCallBound, resultUncertain)
		})
	})
	t.Run("a holder that answers late", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			late := interruptCallBound - time.Second
			call(t, func(<-chan struct{}) { time.Sleep(late) }, late, resultDone)
		})
	})
}

// TestInterruptDialsOnce holds that the request of an admitted interrupt tries
// the real dial once: a holder whose socket is gone or refuses leaves it
// uncertain at once. The dial's clock is a fake one that nobody advances, so a
// second try would wait for the call's whole bound.
func TestInterruptDialsOnce(t *testing.T) {
	for _, mode := range []sbMode{sbMissing, sbRefused} {
		t.Run(mode.String(), func(t *testing.T) {
			x := newSBRig(t)
			ss := x.sends()
			ss.mu.Lock()
			hs := ss.holders.(managedSendHolders)
			ss.mu.Unlock()
			launch := deskcontrol.LaunchID(strings.TrimPrefix(x.launch, "launch/"))
			call := func(id, want string) {
				t.Helper()
				start := time.Now()
				resp, err := hs.interrupt(context.Background(), x.x.r.owner(), x.target, launch, id)
				took := time.Since(start)
				if got, _ := interruptResult(resp, err); got != want || took >= sbDesk {
					t.Fatalf("interrupt %s = %+v, %v: %s after %v, want %s under %v", id, resp, err, got, took, want, sbDesk)
				}
				// settled holds that the dial never slept for a retry.
				x.settled(id)
			}
			// The way to the holder is whole before its socket goes.
			x.set(sbTakes)
			call("i1", resultDone)
			x.set(mode)
			call("i2", resultUncertain)
		})
	}
}

// intrAskFake stands in for the holders of an interrupt. It is asked by one
// goroutine, as offers does.
type intrAskFake struct {
	t *testing.T
	// says answers for a target; nil says yes.
	says func(ctx context.Context, target string) bool
	// asked holds the refs in the order asked, deadline the end of the
	// latest question's context.
	asked    []deskcontrol.TargetRef
	deadline time.Time
}

func (f *intrAskFake) takesInterrupt(ctx context.Context, p clientapi.Principal, target string, launch deskcontrol.LaunchID) bool {
	f.asked = append(f.asked, deskcontrol.TargetRef{Target: deskcontrol.Target(target), Launch: launch})
	var ok bool
	if f.deadline, ok = ctx.Deadline(); !ok {
		f.t.Error("the question has no bound")
	}
	if retries(ctx) {
		f.t.Error("the question's dial may try again")
	}
	if p != vrOwner {
		f.t.Errorf("asked for %+v", p)
	}
	return f.says == nil || f.says(ctx, target)
}

func (f *intrAskFake) interrupt(context.Context, clientapi.Principal, string, deskcontrol.LaunchID, string) (wire.Response, error) {
	f.t.Error("the question sent an interrupt")
	return wire.Response{}, errors.New("not asked for")
}

func TestInterruptOffers(t *testing.T) {
	a := deskcontrol.TargetRef{Target: "a", Launch: "1/a"}
	b := deskcontrol.TargetRef{Target: "b", Launch: "1/b"}
	allow := func() error { return nil }
	notB := func(_ context.Context, target string) bool { return target != "b" }

	for _, tc := range []struct {
		name  string
		says  func(context.Context, string) bool
		refs  []deskcontrol.TargetRef
		want  bool
		asked []deskcontrol.TargetRef
	}{
		{"one", nil, []deskcontrol.TargetRef{a}, true, []deskcontrol.TargetRef{a}},
		{"each once", nil, []deskcontrol.TargetRef{a, b, a, b}, true, []deskcontrol.TargetRef{a, b}},
		{"one says no", notB, []deskcontrol.TargetRef{a, b}, false, []deskcontrol.TargetRef{a, b}},
		{"the first no ends it", notB, []deskcontrol.TargetRef{b, a}, false, []deskcontrol.TargetRef{b}},
		{"one has no launch", nil, []deskcontrol.TargetRef{a, {Target: "b"}}, false, []deskcontrol.TargetRef{a}},
		{"no ref", nil, nil, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &intrAskFake{t: t, says: tc.says}
			i := &managedInterrupts{permit: allow, holders: f}
			if got := i.offers(context.Background(), vrOwner, tc.refs...); got != tc.want || !slices.Equal(f.asked, tc.asked) {
				t.Fatalf("offers %v after asking %v, want %v after %v", got, f.asked, tc.want, tc.asked)
			}
		})
	}

	t.Run("permit read at each question", func(t *testing.T) {
		var refusal error
		f := &intrAskFake{t: t}
		i := &managedInterrupts{permit: func() error { return refusal }, holders: f}
		if !i.offers(context.Background(), vrOwner, a) {
			t.Fatal("a permitted interrupt is not offered")
		}
		refusal, f.asked = errors.New("refused"), nil
		if i.offers(context.Background(), vrOwner, a) || f.asked != nil {
			t.Fatalf("a refusing permit offers an interrupt or asked %v", f.asked)
		}
	})

	t.Run("nil offers none", func(t *testing.T) {
		if (*managedInterrupts)(nil).offers(context.Background(), vrOwner, a) {
			t.Fatal("a nil *managedInterrupts offers an interrupt")
		}
	})

	// late answers only when the question ends, and then says yes: the
	// answer is too late to count.
	late := func(ctx context.Context, _ string) bool { <-ctx.Done(); return true }

	t.Run("a late holder ends with the bound", func(t *testing.T) {
		f := &intrAskFake{t: t, says: late}
		i := &managedInterrupts{permit: allow, holders: f}
		before := time.Now()
		got := i.offers(context.Background(), vrOwner, a, b)
		after := time.Now()
		if got || !slices.Equal(f.asked, []deskcontrol.TargetRef{a}) {
			t.Fatalf("offers %v after asking %v", got, f.asked)
		}
		if f.deadline.Before(before.Add(sendQuestionBound)) || f.deadline.After(after) {
			t.Fatalf("the question ends %v after its start, want %v", f.deadline.Sub(before), sendQuestionBound)
		}
	})

	t.Run("a late holder ends with the caller's shorter bound", func(t *testing.T) {
		f := &intrAskFake{t: t, says: late}
		i := &managedInterrupts{permit: allow, holders: f}
		ctx, cancel := context.WithTimeout(context.Background(), sendQuestionBound/10)
		defer cancel()
		if i.offers(ctx, vrOwner, a) {
			t.Fatal("a holder that answered too late is offered an interrupt")
		}
		if own, _ := ctx.Deadline(); !f.deadline.Equal(own) {
			t.Fatalf("the question ends %v after the caller's bound", f.deadline.Sub(own))
		}
	})

	t.Run("a holder that never answers", func(t *testing.T) {
		x := vhReleased(t)
		v := newVHView(t, x)
		v.controlNet = pk4NewNet(func(conn net.Conn, _ *wire.Reader, _ *pk4Seen) { io.Copy(io.Discard, conn) })
		i := &managedInterrupts{permit: allow, holders: managedSendHolders{views: v.source}}
		start := time.Now()
		if i.offers(context.Background(), vrOwner, deskcontrol.TargetRef{Target: deskcontrol.Target(v.target), Launch: deskLaunchOf(x.binding.Epoch, x.binding.Intent)}) {
			t.Fatal("a holder that never answers is offered an interrupt")
		}
		// Far under the control exchange's own bound, with room for a busy
		// machine. wait holds that the connection is closed.
		if took := time.Since(start); took >= managedControlTimeout/3 {
			t.Fatalf("the question took %v", took)
		}
		if n := len(v.controlNet.wait(t)); n != 1 {
			t.Fatalf("%d connections, want 1", n)
		}
	})
}

// TestInterruptResult holds the reading of each answer: done only for an ok
// answer, not-done only for a refusal that says nothing was written, and
// uncertain for everything else.
func TestInterruptResult(t *testing.T) {
	lost := errors.New("connection reset")
	for _, tc := range []struct {
		name           string
		resp           wire.Response
		err            error
		result, reason string
	}{
		{"ok", wire.Response{OK: true}, nil, resultDone, ""},
		{"disabled", wire.Response{Code: wire.CodeDisabled}, nil, resultNotDone, clientapi.InterruptDisabled},
		{"busy", wire.Response{Code: wire.CodeBusy}, nil, resultNotDone, clientapi.InterruptBusy},
		{"wrong epoch", wire.Response{Code: wire.CodeWrongEpoch}, nil, resultNotDone, "launch-changed"},
		{"unproven", wire.Response{Code: wire.CodeInterruptUnproven}, nil, resultUncertain, clientapi.InterruptUnproven},
		{"bad request", wire.Response{Code: wire.CodeBadRequest}, nil, resultUncertain, clientapi.InterruptUnproven},
		{"another code", wire.Response{Code: "a-later-code"}, nil, resultUncertain, clientapi.InterruptUnproven},
		{"empty answer", wire.Response{}, nil, resultUncertain, clientapi.InterruptUnproven},
		{"lost", wire.Response{}, lost, resultUncertain, clientapi.InterruptUnproven},
		{"ok with an error", wire.Response{OK: true}, lost, resultUncertain, clientapi.InterruptUnproven},
		{"busy with an error", wire.Response{Code: wire.CodeBusy}, lost, resultUncertain, clientapi.InterruptUnproven},
	} {
		if result, reason := interruptResult(tc.resp, tc.err); result != tc.result || reason != tc.reason {
			t.Errorf("%s: %q %q, want %q %q", tc.name, result, reason, tc.result, tc.reason)
		}
	}
}

// TestInterruptRefusal holds which refusals of the admission are an
// interrupt's refusal before its admission: the rate and those that
// admitRefusal names. No other error is one, and none of those has a body.
func TestInterruptRefusal(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{deskcontrol.ErrRate, clientapi.SendRefusedRate},
		{fmt.Errorf("refused: %w", deskcontrol.ErrRate), clientapi.SendRefusedRate},
		{deskcontrol.ErrNoHomeSession, clientapi.SendRefusedNoSession},
		{deskcontrol.ErrNoWindow, clientapi.SendRefusedWindow},
		{deskcontrol.ErrTargetNotHeld, clientapi.SendRefusedWindow},
		{deskcontrol.ErrOpNotAllowed, clientapi.SendRefusedWindow},
		{deskcontrol.ErrLocked, clientapi.SendRefusedWindow},
		{deskcontrol.ErrNoConnection, clientapi.SendRefusedWindow},
		{deskcontrol.ErrBadRequest, clientapi.SendRefusedAdmission},
		{deskcontrol.ErrRandomness, clientapi.SendRefusedAdmission},
	} {
		body, before := interruptRefusal(tc.err)
		if !before || body == nil || body.Code != clientapi.CodeInterruptRefused || body.Message != tc.want {
			t.Errorf("%v: %+v %v, want the refusal %q", tc.err, body, before, tc.want)
		}
	}
	for _, err := range []error{
		deskcontrol.ErrJournal, deskcontrol.ErrAlreadyAdmitted, deskcontrol.ErrCommandConflict,
		// ErrJournal wraps the log's error, which may itself name a listed one.
		fmt.Errorf("%w: %w", deskcontrol.ErrJournal, deskcontrol.ErrRate),
		fmt.Errorf("%w: %w", deskcontrol.ErrJournal, deskcontrol.ErrNoWindow),
		errors.New("an error a later Admit adds"), nil,
	} {
		if body, before := interruptRefusal(err); before || body != nil {
			t.Errorf("%v: %+v %v, want no refusal before the admission", err, body, before)
		}
	}
}
