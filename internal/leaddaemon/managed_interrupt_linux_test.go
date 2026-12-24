package leaddaemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadunit"
)

// The tests of lead.interrupt with interrupt composed through the test seams,
// so that they hold in every build. managed_interrupt_ask_linux_test.go holds
// the question and the readings alone, devlaunch_interrupt_linux_test.go the
// dev build's waiver, devlaunch_off_interrupt_linux_test.go the other builds.

type intrKey struct {
	target string
	launch deskcontrol.LaunchID
	id     string
}

// intrHolderFake stands in for the holders of lead.interrupt and counts the
// requests it gets.
type intrHolderFake struct {
	mu    sync.Mutex
	asked int
	keys  []intrKey
	// says answers whether a target's lead takes an interrupt; nil says yes.
	says func(ctx context.Context, target string) bool
	// answer is the holder's answer to an interrupt; nil says that the key
	// was written.
	answer func() (wire.Response, error)
}

func (f *intrHolderFake) takesInterrupt(ctx context.Context, _ clientapi.Principal, target string, _ deskcontrol.LaunchID) bool {
	f.mu.Lock()
	f.asked++
	says := f.says
	f.mu.Unlock()
	return says == nil || says(ctx, target)
}

func (f *intrHolderFake) interrupt(_ context.Context, _ clientapi.Principal, target string, launch deskcontrol.LaunchID, id string) (wire.Response, error) {
	f.mu.Lock()
	f.keys = append(f.keys, intrKey{target, launch, id})
	answer := f.answer
	f.mu.Unlock()
	if answer == nil {
		return wire.Response{OK: true}, nil
	}
	return answer()
}

func (f *intrHolderFake) set(says func(context.Context, string) bool, answer func() (wire.Response, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.says, f.answer = says, answer
}

func (f *intrHolderFake) seen() (asked int, keys []intrKey) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asked, slices.Clone(f.keys)
}

func intrSaysNo(context.Context, string) bool { return false }

// intrFixture is the managed desk with interrupt among its operations, over
// a launched lead whose holder takes one and writes every key.
type intrFixture struct {
	*sendFixture
	keys *intrHolderFake
	// refusal is the interrupt's permit, under the send fixture's mu.
	refusal error
}

// newIntrFixture composes the desk with interrupt, and with send only when
// sendPermit is nil.
func newIntrFixture(t *testing.T, sendPermit error, more ...string) *intrFixture {
	t.Helper()
	x := &intrFixture{keys: &intrHolderFake{}}
	x.sendFixture = newSendFixtureWith(t, func(run *mrRun, f *sendFixture) {
		read := func(err *error) func() error {
			return func() error {
				f.mu.Lock()
				defer f.mu.Unlock()
				return *err
			}
		}
		f.permit = sendPermit
		run.cfg.sendPermit, run.cfg.interruptPermit = read(&f.permit), read(&x.refusal)
		run.cfg.interruptHolders = x.keys
	}, more...)
	if !x.m.interruptBuilt || x.m.sendBuilt != (sendPermit == nil) ||
		!strings.Contains(x.x.log.String(), "interrupt: on: a control window may allow interrupt to a lead whose holder takes it") {
		t.Fatalf("composed with interrupt %v, send %v\nlog:\n%s", x.m.interruptBuilt, x.m.sendBuilt, x.x.log)
	}
	return x
}

func (x *intrFixture) setRefusal(err error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.refusal = err
}

func (x *intrFixture) advance(d time.Duration) { x.x.cfg.Clock.(*leadunit.FakeClock).Advance(d) }

// intrCommand is the request of an interrupt of the fixture's lead.
func (f *sendFixture) intrCommand(id string) clientapi.LeadCommand {
	return clientapi.LeadCommand{Version: 1, CommandID: id, Launch: f.launch, WindowEpoch: f.epoch}
}

func (f *sendFixture) intrParams(v any) string {
	f.t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

func (f *sendFixture) intr(id string) clientapi.Response {
	f.t.Helper()
	return f.ask(clientapi.OpLeadInterrupt, f.intrParams(f.intrCommand(id)))
}

// intrWant holds an admitted interrupt: its receipt and the journal's record.
func (f *sendFixture) intrWant(id, result, reason string) {
	f.t.Helper()
	r := f.intr(id)
	got, err := clientapi.DecodeDeskReceipt(r.Result, id)
	if want := (clientapi.LeadReceipt{Result: result, Reason: reason, Launch: f.launch}); !r.OK || err != nil || got != want {
		f.t.Fatalf("lead.interrupt %s = %+v %+v, %v, want %+v\nlog:\n%s", id, got, r.Error, err, want, f.x.log)
	}
	if c := f.command(id); c.Op != controljournal.OpInterrupt || string(c.State) != result || c.Reason != reason {
		f.t.Fatalf("journal %+v", c)
	}
}

// intrRefused holds an interrupt that is refused, with nothing admitted and no
// key asked of k: interrupt-refused for reason, or forbidden for no reason.
func (f *sendFixture) intrRefused(k *intrHolderFake, id, reason string) {
	f.t.Helper()
	commands := f.commands()
	_, before := k.seen()
	r := f.intr(id)
	ok := !r.OK && r.Error != nil
	if reason == "" {
		ok = ok && r.Error.Code == clientapi.CodeForbidden
	} else {
		ok = ok && r.Error.Code == clientapi.CodeInterruptRefused && r.Error.Message == reason
	}
	if !ok {
		f.t.Fatalf("lead.interrupt %s = %+v %+v, want a refusal for %q", id, r, r.Error, reason)
	}
	if _, after := k.seen(); f.commands() != commands || len(after) != len(before) {
		f.t.Fatalf("the refused interrupt %s wrote a command or reached the holder", id)
	}
}

func (f *sendFixture) intrHello() []string {
	f.t.Helper()
	r := f.ask(clientapi.OpHello, `{}`)
	var caps clientapi.ManagedHelloResult
	if !r.OK || json.Unmarshal(r.Result, &caps) != nil {
		f.t.Fatalf("hello = %+v", r)
	}
	return caps.Capabilities[f.target]
}

func TestManagedInterrupt(t *testing.T) {
	t.Run("DoneWithOneRequest", testIntrDone)
	t.Run("Results", testIntrResults)
	t.Run("WaiverCheckedAtEachUse", func(t *testing.T) {
		x := newIntrFixture(t, errSendNotPermitted)
		x.openWindow(deskcontrol.OpInterrupt)
		x.setRefusal(errInterruptNotPermitted)
		x.intrRefused(x.keys, "i1", clientapi.SendRefusedWaiver)
		if asked, _ := x.keys.seen(); asked != 0 {
			t.Fatal("a waiver that does not permit an interrupt asked the holder")
		}
		x.setRefusal(nil)
		x.intrWant("i2", resultDone, "")
	})
	t.Run("NotOffered", func(t *testing.T) {
		x := newIntrFixture(t, errSendNotPermitted)
		x.openWindow(deskcontrol.OpInterrupt)
		if s, _ := x.status(); !s.Offers(clientapi.WindowOpInterrupt) {
			t.Fatalf("offered %v", s.OfferedOps)
		}
		// The earlier yes counts for nothing: neither when the holder now
		// says no, nor when it hangs, as one behind a still picture may, and
		// answers too late.
		x.keys.set(intrSaysNo, nil)
		x.intrRefused(x.keys, "i1", clientapi.SendRefusedNotOffered)
		x.keys.set(func(ctx context.Context, _ string) bool { <-ctx.Done(); return true }, nil)
		x.intrRefused(x.keys, "i2", clientapi.SendRefusedNotOffered)
	})
	t.Run("NoWindow", func(t *testing.T) {
		x := newIntrFixture(t, errSendNotPermitted)
		x.epoch = 1
		x.intrRefused(x.keys, "i1", "")
		x.openWindow(deskcontrol.OpInterrupt)
		x.m.desk.CloseFromSeat(x.x.r.owner())
		x.intrRefused(x.keys, "i2", "")
	})
	t.Run("WindowWithoutInterrupt", func(t *testing.T) {
		x := newIntrFixture(t, nil)
		x.openWindow(deskcontrol.OpStop, deskcontrol.OpStart, deskcontrol.OpSend)
		x.intrRefused(x.keys, "i1", "")
	})
	t.Run("NoHomeSession", func(t *testing.T) {
		x := newIntrFixture(t, errSendNotPermitted)
		x.openWindow(deskcontrol.OpInterrupt)
		x.m.home.Close()
		x.intrRefused(x.keys, "i1", clientapi.SendRefusedNoSession)
	})
	t.Run("OnePerFiveSeconds", func(t *testing.T) {
		if clientapi.InterruptSpacing != deskcontrol.DefaultInterruptSpacing {
			t.Fatalf("the desk's spacing is %v, the daemon's %v", clientapi.InterruptSpacing, deskcontrol.DefaultInterruptSpacing)
		}
		x := newIntrFixture(t, errSendNotPermitted)
		x.openWindow(deskcontrol.OpInterrupt)
		x.intrWant("i1", resultDone, "")
		x.advance(clientapi.InterruptSpacing - time.Nanosecond)
		x.intrRefused(x.keys, "i2", clientapi.SendRefusedRate)
		x.advance(time.Nanosecond)
		x.intrWant("i3", resultDone, "")
	})
	t.Run("MalformedIsCounted", func(t *testing.T) {
		x := newIntrFixture(t, errSendNotPermitted)
		x.openWindow(deskcontrol.OpInterrupt)
		before := x.commands()
		params := strings.Replace(x.intrParams(x.intrCommand("i1")), `}`, `,"extra":1}`, 1)
		if r := x.ask(clientapi.OpLeadInterrupt, params); r.OK || r.Error == nil || r.Error.Code != clientapi.CodeForbidden {
			t.Fatalf("a malformed interrupt = %+v %+v", r, r.Error)
		}
		if asked, keys := x.keys.seen(); x.commands() != before || asked != 0 || len(keys) != 0 {
			t.Fatal("a malformed interrupt wrote a command or reached the holder")
		}
		// It was counted once: one refusal fewer than the limit now closes
		// the window, and two fewer do not.
		p := x.x.r.owner()
		conn := x.m.desk.State(p).Conn
		for range deskcontrol.DefaultRefusalsToClose - 2 {
			x.m.desk.NoteRefusal(p, conn)
		}
		if x.m.desk.State(p).Window == nil {
			t.Fatal("the malformed interrupt was counted more than once")
		}
		x.m.desk.NoteRefusal(p, conn)
		if x.m.desk.State(p).Window != nil {
			t.Fatal("the malformed interrupt was not counted")
		}
	})
	t.Run("JournalRefusesTheAdmission", func(t *testing.T) {
		x := newIntrFixture(t, errSendNotPermitted)
		x.openWindow(deskcontrol.OpInterrupt)
		j := x.m.journal
		j.mu.Lock()
		j.fault = func(stage string) error {
			// The admission's pin check, before its record: commit holds
			// j.mu, and the failure breaks the journal.
			if stage == "read" {
				j.fault = nil
				return errors.New("the pin cannot be read")
			}
			return nil
		}
		j.mu.Unlock()
		x.intrRefused(x.keys, "i1", "")
		if asked, _ := x.keys.seen(); asked != 1 || j.Available() {
			t.Fatalf("the interrupt did not fail at its admission: asked %d, journal available %v", asked, j.Available())
		}
	})
	t.Run("RepeatAndRecovery", testIntrRepeat)
	t.Run("NotBehindASend", testIntrNotBehindASend)
	t.Run("WindowOffersInterrupt", testIntrOffer)
	t.Run("NoDecisionOrStart", testIntrPorts)
	t.Run("BreakGlassHasNone", func(t *testing.T) {
		x := newIntrFixture(t, nil)
		p := x.x.r.owner()
		if _, err := x.m.desk.BreakGlass(deskcontrol.BreakGlassRequest{Principal: p, ConnHash: deskcontrol.HashConn(x.m.desk.State(p).Conn),
			Targets: []deskcontrol.Target{deskcontrol.Target(x.target)}, Ops: []deskcontrol.Op{deskcontrol.OpStop}, Duration: time.Minute},
			func(deskcontrol.Window) error { return nil }); err != nil {
			t.Fatal(err)
		}
		w := x.m.desk.State(p).Window
		if w == nil || !w.BreakGlass || !slices.Equal(w.Ops, []deskcontrol.Op{deskcontrol.OpStop}) {
			t.Fatalf("window %+v", w)
		}
		if caps := x.intrHello(); !slices.Contains(caps, clientapi.OpLeadStop) || slices.Contains(caps, clientapi.OpLeadInterrupt) {
			t.Fatalf("capabilities %v", caps)
		}
		x.epoch = w.Epoch
		x.intrRefused(x.keys, "i1", "")
	})
}

func testIntrDone(t *testing.T) {
	x := newIntrFixture(t, errSendNotPermitted)
	x.openWindow(deskcontrol.OpStop, deskcontrol.OpInterrupt)
	p := x.x.r.owner()
	idle, before := x.m.desk.State(p).Window.IdleDeadline, x.kinds()
	x.advance(time.Second)
	x.intrWant("i1", resultDone, "")
	launch := deskcontrol.LaunchID(strings.TrimPrefix(x.launch, "launch/"))
	if _, keys := x.keys.seen(); !slices.Equal(keys, []intrKey{{x.target, launch, "i1"}}) {
		t.Fatalf("holder requests %+v", keys)
	}
	before[string(controljournal.KindAdmitted)]++
	before["admitted interrupt"]++
	before[string(controljournal.KindOutcome)]++
	if after := x.kinds(); !reflect.DeepEqual(before, after) {
		t.Fatalf("journal kinds %v, want %v", after, before)
	}
	if w := x.m.desk.State(p).Window; w == nil || !w.IdleDeadline.Equal(idle.Add(time.Second)) {
		t.Fatalf("the interrupt did not move the idle deadline from %v: %+v", idle, w)
	}
	// No message went to the lead.
	if n := len(x.holder.calls()); n != 0 {
		t.Fatalf("%d messages", n)
	}
}

func testIntrResults(t *testing.T) {
	x := newIntrFixture(t, errSendNotPermitted)
	x.openWindow(deskcontrol.OpInterrupt)
	for i, tc := range []struct {
		resp           wire.Response
		err            error
		result, reason string
	}{
		{wire.Response{OK: true}, nil, resultDone, ""},
		{wire.Response{Code: wire.CodeBusy}, nil, resultNotDone, clientapi.InterruptBusy},
		{wire.Response{Code: wire.CodeInterruptUnproven}, nil, resultUncertain, clientapi.InterruptUnproven},
		// The uncertain one before it locks nothing: this one is admitted.
		{wire.Response{}, errors.New("connection reset"), resultUncertain, clientapi.InterruptUnproven},
	} {
		x.keys.set(nil, func() (wire.Response, error) { return tc.resp, tc.err })
		x.intrWant(fmt.Sprintf("i%d", i), tc.result, tc.reason)
		if _, keys := x.keys.seen(); len(keys) != i+1 {
			t.Fatalf("%d holder requests after %d interrupts", len(keys), i+1)
		}
		x.advance(clientapi.InterruptSpacing)
	}
}

func testIntrRepeat(t *testing.T) {
	x := newIntrFixture(t, errSendNotPermitted)
	x.openWindow(deskcontrol.OpInterrupt)
	cmd := x.intrCommand("i1")
	params := x.intrParams(cmd)
	lookup := x.intrParams(clientapi.ReceiptLookup{Op: clientapi.OpLeadInterrupt, Command: cmd})

	// A status read gives the context of an authenticated request.
	var authenticated context.Context
	x.keys.set(func(ctx context.Context, _ string) bool { authenticated = context.WithoutCancel(ctx); return true }, nil)
	if s, _ := x.status(); !s.Offers(clientapi.WindowOpInterrupt) || authenticated == nil {
		t.Fatalf("offered %v", s.OfferedOps)
	}
	x.keys.set(nil, nil)
	// Between the request's first journal lookup and its question, at its
	// first waiver check, another with the same ID is admitted and answered.
	// That runs outside the question, whose bound is real time. The request
	// then asks the holder, Admit refuses it, and it reads the receipt.
	ops := x.x.desk.h.(*deskOperations)
	permit := ops.interrupts.permit
	var once bool
	var inner any
	var fail *clientapi.ErrorBody
	ops.interrupts.permit = func() error {
		if !once {
			once = true
			inner, fail = ops.interrupt(authenticated, x.target, json.RawMessage(params))
		}
		return permit()
	}
	first := x.ask(clientapi.OpLeadInterrupt, params)
	if b, err := json.Marshal(inner); !first.OK || fail != nil || err != nil || !bytes.Equal(b, first.Result) {
		t.Fatalf("two requests at once = %+v %+v and %s %+v", first, first.Error, b, fail)
	}
	// The status read and both requests asked, so the outer one passed the
	// question and reached Admit; only the inner one wrote a key.
	if asked, keys := x.keys.seen(); asked != 3 || len(keys) != 1 {
		t.Fatalf("the holder was asked %d times and got %+v", asked, keys)
	}
	if got, err := clientapi.DecodeDeskReceipt(first.Result, "i1"); err != nil || got.Result != resultDone {
		t.Fatalf("receipt %+v, %v", got, err)
	}

	same := func(when string) {
		t.Helper()
		if r := x.ask(clientapi.OpLeadInterrupt, params); !r.OK || !bytes.Equal(r.Result, first.Result) {
			t.Fatalf("%s: repeat = %+v %+v", when, r, r.Error)
		}
		if r := x.ask(clientapi.OpReceiptLookup, lookup); !r.OK || !bytes.Equal(r.Result, first.Result) {
			t.Fatalf("%s: lead.receipt = %+v %+v", when, r, r.Error)
		}
	}
	same("under the window")
	// The receipt is read before the waiver and before the question.
	x.setRefusal(errInterruptNotPermitted)
	x.keys.set(intrSaysNo, nil)
	same("while the waiver refuses and the holder takes none")
	x.setRefusal(nil)
	x.keys.set(nil, nil)
	other := cmd
	other.WindowEpoch++
	if r := x.ask(clientapi.OpLeadInterrupt, x.intrParams(other)); r.OK || r.Error == nil || r.Error.Code != "command-conflict" {
		t.Fatalf("another payload = %+v %+v", r, r.Error)
	}
	x.m.desk.CloseFromSeat(x.x.r.owner())
	same("after the window closed")
	x.restart()
	same("after a restart")
	if _, keys := x.keys.seen(); len(keys) != 1 || x.kinds()["admitted interrupt"] != 1 {
		t.Fatalf("holder requests %+v, journal %v", keys, x.kinds())
	}
}

// testIntrNotBehindASend holds that an interrupt waits for none of the sends'
// locks, while a send to the same lead hangs in its holder call, and that no
// status read, send, brake or stop waits for an interrupt in its own.
func testIntrNotBehindASend(t *testing.T) {
	x := newIntrFixture(t, nil)
	x.openWindow(deskcontrol.OpStop, deskcontrol.OpSend, deskcontrol.OpInterrupt)
	x.want("w0", "", resultDone, "")
	x.holder.mu.Lock()
	ctx := x.holder.ctx
	x.holder.mu.Unlock()
	a := &atOnce{sendFixture: x.sendFixture, ctx: ctx, ops: x.x.desk.h.(*deskOperations), entered: make(chan string, 4),
		release: make(chan func(string, string) (wire.Response, error)), ended: make(chan struct{})}
	t.Cleanup(func() {
		close(a.ended)
		limit := time.After(sendWaitLimit)
		for _, c := range a.sent {
			select {
			case <-c.done:
			case <-limit:
				t.Errorf("%s did not end within ten seconds after its test", c.id)
				return
			}
		}
	})
	// direct calls the handler and returns the receipt's result, or what else
	// it answered.
	direct := func(op, id, params string) string {
		v, fail := a.ops.HandleManaged(ctx, x.target, op, json.RawMessage(params))
		b, err := json.Marshal(v)
		got, derr := clientapi.DecodeDeskReceipt(b, id)
		if fail != nil || err != nil || derr != nil {
			return fmt.Sprintf("%s %+v %v", b, fail, derr)
		}
		return got.Result
	}
	interrupt := func(id string) <-chan string {
		params := x.intrParams(x.intrCommand(id))
		out, done := make(chan string, 1), make(chan struct{})
		a.sent = append(a.sent, sentCall{id, done})
		go func() {
			defer close(done)
			out <- direct(clientapi.OpLeadInterrupt, id, params)
		}()
		return out
	}

	a.blockInject("s1")
	sent := a.call("s1", "")
	sendWait(t, a.entered, "holder call of the send")
	if got := sendWait(t, interrupt("i1"), "answer to the interrupt"); got != resultDone {
		t.Fatalf("the interrupt beside a send: %s", got)
	}
	if c := x.command("s1"); c.State != controljournal.StatePending {
		t.Fatalf("the send ended before the interrupt: %+v", c)
	}
	sendGive(t, a.release, injectSubmitted, "the holder's answer")
	if got := sendWait(t, sent, "answer to the send"); got.receipt.Result != resultDone {
		t.Fatalf("the send beside an interrupt: %+v", got)
	}

	// The others run inside the interrupt's holder call: one that waited for
	// the interrupt would never end.
	x.advance(clientapi.InterruptSpacing)
	status := fmt.Sprintf(`{"v":1,"launch":%q}`, x.launch)
	send, brake, stop := x.params("s2", "", "hello"), x.stopParams("b1", 0), x.stopParams("t1", x.epoch)
	var beside []string
	x.keys.set(nil, func() (wire.Response, error) {
		_, fail := a.ops.HandleManaged(ctx, x.target, clientapi.OpWindowStatus, json.RawMessage(status))
		beside = []string{fmt.Sprint(fail == nil), direct(clientapi.OpLeadSend, "s2", send),
			direct(clientapi.OpBrakeStop, "b1", brake), direct(clientapi.OpLeadStop, "t1", stop)}
		return wire.Response{OK: true}, nil
	})
	if got := sendWait(t, interrupt("i2"), "answer to the interrupt with others beside it"); got != resultDone {
		t.Fatalf("the interrupt with others beside it: %s", got)
	}
	if want := []string{"true", resultDone, resultDone, resultDone}; !slices.Equal(beside, want) {
		t.Fatalf("a status read, a send, a brake and a stop beside an interrupt: %q", beside)
	}
}

func testIntrOffer(t *testing.T) {
	window := func(x *intrFixture, ops string, launches ...sendLead) clientapi.Response {
		var targets []string
		for _, l := range append([]sendLead{{x.target, x.launch}}, launches...) {
			targets = append(targets, fmt.Sprintf(`{"target":%q,"launch_id":%q}`, l.target, l.launch))
		}
		return x.ask(clientapi.OpWindowRequest, fmt.Sprintf(`{"targets":[%s],"ops":[%s],"nonce":%q}`, strings.Join(targets, ","), ops, cgNonce))
	}
	noCard := func(t *testing.T, x *intrFixture, why, ops string, launches ...sendLead) {
		t.Helper()
		if r := window(x, ops, launches...); r.OK || len(x.seat.pendingIDs()) != 0 {
			t.Fatalf("a window for %s, %s: %+v", ops, why, r)
		}
	}
	offered := func(t *testing.T, x *intrFixture, want ...string) {
		t.Helper()
		if s, fields := x.status(); !slices.Equal(s.OfferedOps, want) || (fields["offered_ops"] != nil) != (want != nil) {
			t.Fatalf("offered %v, want %v", s.OfferedOps, want)
		}
	}

	t.Run("InterruptAlone", func(t *testing.T) {
		x := newIntrFixture(t, errSendNotPermitted, "beta")
		offered(t, x, "stop", "start", "interrupt")
		if slices.Contains(x.intrHello(), clientapi.OpLeadInterrupt) {
			t.Fatal("the capability is there without a window")
		}
		const ops = `"stop","interrupt"`
		x.keys.set(func(_ context.Context, target string) bool { return target == x.target }, nil)
		noCard(t, x, "of which one lead takes none", ops, x.others["beta"])
		x.keys.set(intrSaysNo, nil)
		offered(t, x)
		noCard(t, x, "which the holder does not take", ops)
		x.keys.set(nil, nil)
		x.setRefusal(errInterruptNotPermitted)
		offered(t, x)
		noCard(t, x, "which the waiver does not permit", ops)
		x.setRefusal(nil)
		r := window(x, ops)
		ids := x.seat.pendingIDs()
		if !r.OK || len(ids) != 1 {
			t.Fatalf("window.request = %+v, cards %v", r, ids)
		}
		x.approveWindow(ids[0])
		w := x.m.desk.State(x.x.r.owner()).Window
		if w == nil || !slices.Equal(w.Ops, []deskcontrol.Op{deskcontrol.OpStop, deskcontrol.OpInterrupt}) {
			t.Fatalf("window %+v", w)
		}
		x.epoch = w.Epoch
		if !slices.Contains(x.intrHello(), clientapi.OpLeadInterrupt) {
			t.Fatal("no capability under a window that lists interrupt")
		}
		x.intrWant("i1", resultDone, "")
	})
	t.Run("BesideSend", func(t *testing.T) {
		x := newIntrFixture(t, nil)
		offered(t, x, "stop", "start", "send", "interrupt")
		const ops = `"stop","send","interrupt"`
		x.keys.set(intrSaysNo, nil)
		offered(t, x, "stop", "start", "send")
		noCard(t, x, "with send alone offered", ops)
		x.keys.set(nil, nil)
		x.holder.set(false, nil)
		offered(t, x, "stop", "start", "interrupt")
		noCard(t, x, "with interrupt alone offered", ops)
		x.openWindow(deskcontrol.OpStop, deskcontrol.OpSend)
		if slices.Contains(x.intrHello(), clientapi.OpLeadInterrupt) {
			t.Fatal("the capability is there under a window that does not list interrupt")
		}
		// A locked desk is offered nothing, and no holder is asked for it.
		p := x.x.r.owner()
		if err := x.m.desk.LockFromSeat(p); err != nil {
			t.Fatal(err)
		}
		again := openOpsPeer(t, x.x, p)
		again.launch = x.launch
		x.opsPeer = again
		x.holder.set(true, nil)
		before, _ := x.keys.seen()
		if s, _ := x.status(); !s.Locked || s.OfferedOps != nil {
			t.Fatalf("a locked desk's status %+v", s)
		}
		if asked, _ := x.keys.seen(); asked != before {
			t.Fatal("the status of a locked desk asked the holder")
		}
	})
}

func testIntrPorts(t *testing.T) {
	x := newIntrFixture(t, errSendNotPermitted)
	x.openWindow(deskcontrol.OpStop, deskcontrol.OpInterrupt)
	// A card that an interrupt could decide: a start card under the open
	// window, pending on the seat, whose decider counts its calls.
	p := x.x.r.owner()
	var decided atomic.Int64
	decider := func(bool, controlcard.Decision, time.Time) error { decided.Add(1); return nil }
	if _, err := x.seat.svc.RaiseStart(p, x.m.desk.State(p).Conn, x.epoch, cgNonce, cgStartBlock(), decider); err != nil {
		t.Fatal(err)
	}
	cards, events, epoch := x.seat.state().Pending, x.seat.cardEvents(), x.epoch
	if len(cards) != 1 || cards[0].Kind != "start" || len(events) == 0 {
		t.Fatalf("no pending card: %v, events %v", cards, events)
	}
	kinds := x.kinds()
	brokerKinds, _ := x.x.broker.counts()
	binds := x.x.home.binds.Load()

	// Every result, and a refusal.
	x.intrWant("p1", resultDone, "")
	for i, resp := range []wire.Response{{Code: wire.CodeDisabled}, {Code: wire.CodeInterruptUnproven}} {
		x.advance(clientapi.InterruptSpacing)
		x.keys.set(nil, func() (wire.Response, error) { return resp, nil })
		if r := x.intr(fmt.Sprintf("q%d", i)); !r.OK {
			t.Fatalf("lead.interrupt = %+v", r.Error)
		}
	}
	x.keys.set(intrSaysNo, nil)
	x.intrRefused(x.keys, "p4", clientapi.SendRefusedNotOffered)

	for _, k := range []string{string(controljournal.KindAdmitted), "admitted interrupt", string(controljournal.KindOutcome)} {
		kinds[k] += 3
	}
	if after := x.kinds(); !reflect.DeepEqual(kinds, after) {
		t.Errorf("journal records %v, want %v", after, kinds)
	}
	if now, _ := x.x.broker.counts(); !reflect.DeepEqual(brokerKinds, now) || x.x.home.binds.Load() != binds {
		t.Error("an interrupt reached the launcher or bound a start at the home")
	}
	if got := x.seat.state().Pending; !reflect.DeepEqual(cards, got) {
		t.Errorf("pending cards %v, then %v", cards, got)
	}
	if got := x.seat.cardEvents(); !reflect.DeepEqual(events, got) || decided.Load() != 0 {
		t.Errorf("card events %v, then %v; %d decisions", events, got, decided.Load())
	}
	if now := x.m.desk.State(p); now.Window == nil || now.Window.Epoch != epoch || now.Pending != nil {
		t.Errorf("desk %+v", now)
	}
}

// intrBoundSends and intrBoundKeys keep the deadline of the question they are
// asked. With late they answer yes only when that question ends.
type intrBoundSends struct {
	sendHolders
	late  bool
	until time.Time
}

func (f *intrBoundSends) takesMessages(ctx context.Context, _ clientapi.Principal, _ string, _ deskcontrol.LaunchID) bool {
	f.until, _ = ctx.Deadline()
	if f.late {
		<-ctx.Done()
	}
	return true
}

type intrBoundKeys struct {
	interruptHolders
	until time.Time
}

func (f *intrBoundKeys) takesInterrupt(ctx context.Context, _ clientapi.Principal, _ string, _ deskcontrol.LaunchID) bool {
	f.until, _ = ctx.Deadline()
	<-ctx.Done()
	return true
}

// TestManagedInterruptSharedBound: the send's and the interrupt's question of
// one status read, and of one window request, have one end, so holders that
// never answer cost one sendQuestionBound.
func TestManagedInterruptSharedBound(t *testing.T) {
	x := newIntrFixture(t, nil)
	s, k := &intrBoundSends{late: true}, &intrBoundKeys{}
	ss := x.sends()
	ss.mu.Lock()
	ss.holders = s
	ss.mu.Unlock()
	x.x.desk.h.(*deskOperations).interrupts.holders = k
	shared := func(what string) {
		t.Helper()
		if s.until.IsZero() || !s.until.Equal(k.until) {
			t.Fatalf("%s: the send's question ends at %v, the interrupt's at %v", what, s.until, k.until)
		}
		s.until, k.until = time.Time{}, time.Time{}
	}
	if st, fields := x.status(); st.OfferedOps != nil || fields["offered_ops"] != nil {
		t.Fatalf("offered %v", st.OfferedOps)
	}
	shared("window.status")

	// The first no ends a window request, so here the send is offered.
	s.late = false
	params := strings.Replace(x.windowFixture.params(), `"ops":["stop","start"]`, `"ops":["stop","send","interrupt"]`, 1)
	if r := x.ask(clientapi.OpWindowRequest, params); r.OK || len(x.seat.pendingIDs()) != 0 {
		t.Fatalf("window.request = %+v", r)
	}
	shared("window.request")
}

// checkNoInterrupt holds a desk composed without interrupt, whose fake holders
// of one are k: the desk refuses the word, no status offers it, no capability
// lists it, and lead.interrupt and its receipt lookup are answered as an
// unknown operation is, reaching no holder and writing no command.
func checkNoInterrupt(t *testing.T, f *sendFixture, k *intrHolderFake) {
	t.Helper()
	if ops := f.x.desk.h.(*deskOperations); f.m.interruptBuilt || ops.interrupts != nil || strings.Contains(f.x.log.String(), "interrupt: on") {
		t.Fatalf("the desk was composed with interrupt\nlog:\n%s", f.x.log)
	}
	params := strings.Replace(f.windowFixture.params(), `"ops":["stop","start"]`, `"ops":["stop","interrupt"]`, 1)
	if r := f.ask(clientapi.OpWindowRequest, params); r.OK || len(f.seat.pendingIDs()) != 0 {
		t.Fatalf("a window request that names interrupt: %+v", r)
	}
	p := f.x.r.owner()
	if _, err := f.m.desk.Request(p, f.m.desk.State(p).Conn, deskcontrol.WindowRequest{Ops: []deskcontrol.Op{deskcontrol.OpInterrupt},
		Targets: f.m.targetsOf(p), Nonce: cgNonce}); !errors.Is(err, deskcontrol.ErrBadRequest) {
		t.Fatalf("the desk took a window request for interrupt: %v", err)
	}
	if s, _ := f.status(); s.Offers(clientapi.WindowOpInterrupt) {
		t.Fatalf("offered %v", s.OfferedOps)
	}
	f.openWindow(deskcontrol.OpStop)
	before := f.commands()
	if caps := f.intrHello(); slices.Contains(caps, clientapi.OpLeadInterrupt) {
		t.Fatalf("capabilities %v", caps)
	}
	cmd := f.intrCommand("i1")
	// More than the refusals that close a window: none of these is counted.
	for range deskcontrol.DefaultRefusalsToClose {
		if got, unknown := f.intrParams(f.intr("i1")), f.intrParams(f.ask("lead.unknown", f.intrParams(cmd))); got != unknown {
			t.Fatalf("lead.interrupt is answered %s, an unknown operation %s", got, unknown)
		}
		lookup := func(op string) string {
			return f.intrParams(f.ask(clientapi.OpReceiptLookup, f.intrParams(clientapi.ReceiptLookup{Op: op, Command: cmd})))
		}
		if got, unknown := lookup(clientapi.OpLeadInterrupt), lookup("lead.unknown"); got != unknown {
			t.Fatalf("the lookup of an interrupt is answered %s, of an unknown operation %s", got, unknown)
		}
	}
	if asked, keys := k.seen(); f.commands() != before || asked != 0 || len(keys) != 0 {
		t.Fatal("a desk without interrupt wrote a command or asked a holder")
	}
	if f.m.desk.State(p).Window == nil {
		t.Fatal("the unknown operations closed the window")
	}
}
