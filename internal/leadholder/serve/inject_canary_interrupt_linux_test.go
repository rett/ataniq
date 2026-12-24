//go:build linux && (ataniq_canary || ataniq_devlaunch)

package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/wire"
)

// interruptMark is in every error and panic value a test's interrupter makes.
const interruptMark = "sample-cause-71c0d2ab"

// fakeInterrupter is an Interrupter that counts its calls and does what fn
// says; without one it says that the key was written.
type fakeInterrupter struct {
	fn      func(ctx context.Context) error
	entered chan struct{} // one send per call, when set
	n       atomic.Int32
}

func (f *fakeInterrupter) Interrupt(ctx context.Context) error {
	f.n.Add(1)
	if f.entered != nil {
		f.entered <- struct{}{}
	}
	if f.fn == nil {
		return nil
	}
	return f.fn(ctx)
}

func (f *fakeInterrupter) calls() int { return int(f.n.Load()) }

// interruptEnv is a holder whose control server was given i, and d when it is
// not nil.
func interruptEnv(t *testing.T, i Interrupter, d Deliverer) *env {
	t.Helper()
	return canaryEnv(t, d, func(o *envOpts) {
		o.cfg = func(c *Config) { c.Interrupter = i }
	})
}

// One request is one call and a bare ok. The command event is the only event,
// and the interrupter's context is bounded by the interrupt's time.
func TestInterruptCallsOnce(t *testing.T) {
	var left atomic.Int64
	i := &fakeInterrupter{fn: func(ctx context.Context) error {
		if deadline, ok := ctx.Deadline(); ok {
			left.Store(int64(time.Until(deadline)))
		}
		return nil
	}}
	e := interruptEnv(t, i, nil)
	if r := e.mustControl(interruptReq("int-1")); r != (wire.Response{OK: true}) {
		t.Fatalf("answer %+v, want a bare ok", r)
	}
	evs := e.interruptCommands("int-1")
	if len(evs) != 1 || evs[0].Outcome != "ok" || evs[0].CommandID != "int-1" {
		t.Errorf("command events %+v", evs)
	}
	e.noInjectEvents("int-1")
	if n := e.count(cntControlOther); n != 0 {
		t.Errorf("the refusal counter is %d", n)
	}
	if i.calls() != 1 {
		t.Errorf("%d calls", i.calls())
	}
	if InterruptTimeout != 3*time.Second {
		t.Errorf("InterruptTimeout is %v", InterruptTimeout)
	}
	if d := time.Duration(left.Load()); d <= 0 || d > InterruptTimeout {
		t.Errorf("the context had %v left, want at most %v", d, InterruptTimeout)
	}
	// A request for another epoch does not reach the interrupter.
	req := interruptReq("int-old")
	req.Epoch = testEpoch + 1
	if r := e.mustControl(req); r.Code != wire.CodeWrongEpoch || i.calls() != 1 {
		t.Errorf("another epoch: %+v, %d calls", r, i.calls())
	}
}

// Each answer of the contract, with a fixed text: nothing of an error or of a
// panic value is in the answer or in the event log, and the next interrupt can
// start.
func TestInterruptAnswers(t *testing.T) {
	disabled := wire.Response{Code: wire.CodeDisabled, Text: "interrupt is disabled"}
	busy := wire.Response{Code: wire.CodeBusy, Text: "the interrupt key was not written"}
	unproven := wire.Response{Code: wire.CodeInterruptUnproven, Text: "it is not known whether the interrupt key was written"}
	returns := func(err error) func(context.Context) error {
		return func(context.Context) error { return err }
	}
	for _, c := range []struct {
		name string
		fn   func(context.Context) error
		want wire.Response
	}{
		{"off", returns(ErrInterruptOff), disabled},
		{"off, wrapped", returns(fmt.Errorf("%s: %w", interruptMark, ErrInterruptOff)), disabled},
		{"not written", returns(ErrInterruptNotWritten), busy},
		{"not written, wrapped", returns(fmt.Errorf("%s: %w", interruptMark, ErrInterruptNotWritten)), busy},
		{"another error", returns(errors.New(interruptMark)), unproven},
		{"the context's error", returns(context.DeadlineExceeded), unproven},
		{"a panic", func(context.Context) error { panic(interruptMark) }, unproven},
		{"a panic with an error of the contract", func(context.Context) error { panic(ErrInterruptNotWritten) }, unproven},
		{"an exit", func(context.Context) error { runtime.Goexit(); return nil }, unproven},
	} {
		t.Run(c.name, func(t *testing.T) {
			i := &fakeInterrupter{fn: c.fn}
			e := interruptEnv(t, i, nil)
			for n, cmd := range []string{"int-1", "int-2"} {
				r := e.mustControl(interruptReq(cmd))
				if r != c.want {
					t.Fatalf("%s: answer %+v, want %+v", cmd, r, c.want)
				}
				if i.calls() != n+1 {
					t.Fatalf("%s: %d calls", cmd, i.calls())
				}
				b, err := json.Marshal(r)
				if err != nil || strings.Contains(string(b), interruptMark) {
					t.Errorf("the answer holds the cause: %s, %v", b, err)
				}
			}
			evs := e.interruptCommands("int-2")
			if len(evs) != 2 || evs[0].Outcome != c.want.Code || evs[1].Outcome != c.want.Code {
				t.Errorf("command events %+v", evs)
			}
			e.noInjectEvents("int-2")
			raw, err := os.ReadFile(filepath.Join(e.logDir, eventlog.FileName))
			if err != nil || strings.Contains(string(raw), interruptMark) {
				t.Errorf("the event log holds the cause (%v)", err)
			}
		})
	}
}

// waitInterrupt is the answer of an interrupt that another goroutine asked for.
func waitInterrupt(t *testing.T, answer <-chan wire.Response) wire.Response {
	t.Helper()
	select {
	case r := <-answer:
		return r
	case <-time.After(patience):
		t.Fatal("no answer to the interrupt")
	}
	return wire.Response{}
}

// Busy means that the interrupter was not called.
func TestInterruptBusy(t *testing.T) {
	t.Run("while a delivery runs", func(t *testing.T) {
		release := make(chan struct{})
		d := &fakeDeliverer{entered: make(chan struct{}, 1), fn: func(context.Context, string, string) wire.InjectResult {
			<-release
			return submitted()
		}}
		i := &fakeInterrupter{}
		e := interruptEnv(t, i, d)
		sent := make(chan wire.Response, 1)
		go func() { sent <- e.srv.dispatch(injectReq("inj-1")) }()
		<-d.entered
		r := e.mustControl(interruptReq("int-1"))
		close(release)
		if want := (wire.Response{Code: wire.CodeBusy, Text: "a delivery is running"}); r != want || i.calls() != 0 {
			t.Errorf("answer %+v, want %+v; %d calls", r, want, i.calls())
		}
		if r := waitInterrupt(t, sent); !r.OK || r.Inject == nil || *r.Inject != submitted() {
			t.Errorf("the delivery: %+v", r)
		}
		if r := e.mustControl(interruptReq("int-2")); !r.OK || i.calls() != 1 {
			t.Errorf("after the delivery: %+v, %d calls", r, i.calls())
		}
	})
	t.Run("while an interrupt runs", func(t *testing.T) {
		release := make(chan struct{})
		i := &fakeInterrupter{entered: make(chan struct{}, 4), fn: func(context.Context) error {
			<-release
			return nil
		}}
		d := &fakeDeliverer{}
		e := interruptEnv(t, i, d)
		// The checks below may take longer than an interrupt's own time.
		e.srv.inj.interruptTimeout.Store(int64(2 * patience))
		first := make(chan wire.Response, 1)
		go func() { first <- e.srv.dispatch(interruptReq("int-1")) }()
		<-i.entered
		r := e.mustControl(interruptReq("int-2"))
		// A delivery is not refused for the interrupt.
		sent := e.mustControl(injectReq("inj-1"))
		close(release)
		if want := (wire.Response{Code: wire.CodeBusy, Text: "an interrupt is running"}); r != want || i.calls() != 1 {
			t.Errorf("answer %+v, want %+v; %d calls", r, want, i.calls())
		}
		if !sent.OK || sent.Inject == nil || *sent.Inject != submitted() || d.calls() != 1 {
			t.Errorf("the delivery: %+v, %d calls", sent, d.calls())
		}
		if r := waitInterrupt(t, first); r != (wire.Response{OK: true}) {
			t.Errorf("the first interrupt: %+v", r)
		}
		if r := e.mustControl(interruptReq("int-3")); !r.OK || i.calls() != 2 {
			t.Errorf("after the first: %+v, %d calls", r, i.calls())
		}
	})
	t.Run("while the holder closes", func(t *testing.T) {
		want := wire.Response{Code: wire.CodeBusy, Text: "the holder is closing"}
		i := &fakeInterrupter{}
		e := interruptEnv(t, i, nil)
		e.srv.mu.Lock()
		e.srv.finishing = true
		e.srv.mu.Unlock()
		if r := e.srv.interrupt(interruptReq("int-1")); r != want {
			t.Errorf("while finishing: %+v", r)
		}
		if err := e.srv.Close(); err != nil {
			t.Fatal(err)
		}
		e.srv.mu.Lock()
		e.srv.finishing = false
		e.srv.mu.Unlock()
		if r := e.srv.interrupt(interruptReq("int-2")); r != want {
			t.Errorf("after the close: %+v", r)
		}
		if i.calls() != 0 {
			t.Errorf("%d calls", i.calls())
		}
	})
}

// An interrupter that has not returned at the end of its time, or when the
// holder closes, is answered interrupt-unproven. It may still write, so further
// requests are busy until it returns, and then the next one is called.
func TestInterruptOutlastsItsTime(t *testing.T) {
	// The first call outlasts its context until release; any later one returns.
	stuck := func() (i *fakeInterrupter, release, ended chan struct{}) {
		release, ended = make(chan struct{}), make(chan struct{}, 1)
		i = &fakeInterrupter{entered: make(chan struct{}, 4)}
		i.fn = func(ctx context.Context) error {
			if i.calls() > 1 {
				return nil
			}
			<-ctx.Done()
			ended <- struct{}{}
			<-release
			return nil
		}
		return i, release, ended
	}
	t.Run("its time", func(t *testing.T) {
		i, release, ended := stuck()
		e := interruptEnv(t, i, nil)
		e.srv.inj.interruptTimeout.Store(int64(150 * time.Millisecond))
		if r := e.mustControl(interruptReq("int-slow")); r != interruptUnproven() {
			t.Fatalf("answer %+v", r)
		}
		<-ended
		for _, cmd := range []string{"int-2", "int-3"} {
			if r := e.mustControl(interruptReq(cmd)); r.OK || r.Code != wire.CodeBusy {
				t.Errorf("while it runs: %+v", r)
			}
		}
		if i.calls() != 1 {
			t.Errorf("%d calls", i.calls())
		}
		close(release)
		poll(t, func() string { return "the interrupter to return" }, func() bool { return !e.srv.inj.interrupting.Load() })
		// The next one is called, and has time enough to be answered ok.
		e.srv.inj.interruptTimeout.Store(int64(2 * patience))
		if r := e.mustControl(interruptReq("int-4")); r != (wire.Response{OK: true}) || i.calls() != 2 {
			t.Errorf("after it returned: %+v, %d calls", r, i.calls())
		}
		evs := e.interruptCommands("int-4")
		if len(evs) != 4 || evs[0].Outcome != wire.CodeInterruptUnproven || evs[3].Outcome != "ok" {
			t.Errorf("command events %+v", evs)
		}
	})
	t.Run("the holder closes", func(t *testing.T) {
		i, release, ended := stuck()
		defer close(release)
		e := interruptEnv(t, i, nil)
		e.srv.inj.interruptTimeout.Store(int64(2 * patience))
		answer := make(chan wire.Response, 1)
		go func() { answer <- e.srv.interrupt(interruptReq("int-close")) }()
		<-i.entered
		if err := e.srv.Close(); err != nil {
			t.Fatal(err)
		}
		if r := waitInterrupt(t, answer); r != interruptUnproven() {
			t.Errorf("answer %+v", r)
		}
		select {
		case <-ended:
		case <-time.After(patience):
			t.Error("the interrupter's context did not end at the close")
		}
	})
}

// A result that came with the end of the time, or with the close of the holder,
// is the answer. The hook holds the handler after it has seen the end and before
// its last look, a window of a few instructions, until the result is there.
func TestInterruptResultInTheLastLookWindow(t *testing.T) {
	for _, c := range []struct {
		name   string
		err    error
		closes bool
		want   wire.Response
	}{
		{"written, its time ends", nil, false, wire.Response{OK: true}},
		{"not written, its time ends", ErrInterruptNotWritten, false, wire.Response{Code: wire.CodeBusy, Text: "the interrupt key was not written"}},
		{"written, the holder closes", nil, true, wire.Response{OK: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			release := make(chan struct{})
			i := &fakeInterrupter{entered: make(chan struct{}, 1), fn: func(ctx context.Context) error {
				<-ctx.Done()
				<-release // still running when the handler sees the end
				return c.err
			}}
			e := interruptEnv(t, i, nil)
			hooked := 0
			e.srv.inj.beforeLastLook = func(done <-chan wire.Response) {
				hooked++
				close(release)
				poll(t, func() string { return "the interrupter's result" }, func() bool { return len(done) == 1 })
			}
			closed := make(chan error, 1)
			if c.closes {
				e.srv.inj.interruptTimeout.Store(int64(2 * patience))
				go func() {
					<-i.entered
					closed <- e.srv.Close()
				}()
			} else {
				e.srv.inj.interruptTimeout.Store(int64(50 * time.Millisecond))
				closed <- nil
			}
			// Called here, not through the socket, so the hook runs in the
			// test's goroutine.
			r := e.srv.interrupt(interruptReq("int-window"))
			if hooked != 1 || i.calls() != 1 {
				t.Fatalf("the handler saw the end %d times, with %d calls, want once and one", hooked, i.calls())
			}
			if r != c.want {
				t.Errorf("answer %+v, want the interrupter's %+v", r, c.want)
			}
			if err := <-closed; err != nil {
				t.Error(err)
			}
		})
	}
}

// The status says takes_interrupt exactly while an interrupter was given and
// its TakesInterrupt says yes, and follows that answer at every request.
// Without either, and for a deliverer alone as the canary holder gives it, the
// member is not written.
func TestInterruptStatus(t *testing.T) {
	read := func(t *testing.T, e *env) (string, bool) {
		t.Helper()
		raw, _ := statusJSON(t, e)
		st := e.mustControl(wire.Request{Op: wire.OpStatus, Epoch: testEpoch}).Status
		if st == nil {
			t.Fatal("the answer carries no status")
		}
		return raw, st.TakesInterrupt
	}
	t.Run("both given", func(t *testing.T) {
		var on atomic.Bool
		i := &fakeInterrupter{}
		e := canaryEnv(t, nil, func(o *envOpts) {
			o.cfg = func(c *Config) { c.Interrupter, c.TakesInterrupt = i, on.Load }
		})
		for _, want := range []bool{false, true, false, true} {
			on.Store(want)
			raw, got := read(t, e)
			if got != want || strings.Contains(raw, `"takes_interrupt"`) != want || strings.Contains(raw, "takes_messages") {
				t.Errorf("with the answer %v the status says %v: %s", want, got, raw)
			}
		}
		if i.calls() != 0 {
			t.Errorf("a status called the interrupter %d times", i.calls())
		}
	})
	yes := func() bool { return true }
	for name, give := range map[string]func(*Config){
		"interrupter only":       func(c *Config) { c.Interrupter = &fakeInterrupter{} },
		"no interrupter":         func(c *Config) { c.TakesInterrupt = yes },
		"deliverer only":         func(c *Config) { c.Deliverer = &fakeDeliverer{} },
		"messages, no interrupt": func(c *Config) { c.Deliverer, c.TakesMessages = &fakeDeliverer{}, yes },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, "raw; say READY; wait", func(o *envOpts) { o.cfg = give })
			waitScreen(t, e.sess, "READY")
			if raw, got := read(t, e); got || strings.Contains(raw, "takes_interrupt") {
				t.Errorf("the status says takes_interrupt: %s", raw)
			}
		})
	}
}
