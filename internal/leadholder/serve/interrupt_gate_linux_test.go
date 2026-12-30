//go:build linux

package serve

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/wire"
)

func interruptReq(cmd string) wire.Request {
	return wire.Request{Op: wire.OpInterrupt, Epoch: testEpoch, CommandID: cmd}
}

// interruptCommands waits for the command event of cmd and returns every
// command event of an interrupt there is. Events are written in order, so
// everything the request caused is before its command event.
func (e *env) interruptCommands(cmd string) []eventlog.Event {
	e.t.Helper()
	e.waitEvent("the command "+cmd, func(ev eventlog.Event) bool { return ev.Event == "state" && ev.CommandID == cmd })
	var out []eventlog.Event
	for _, ev := range e.eventsNow() {
		if ev.Event == "state" && ev.State == "command" && ev.Reason == "interrupt" {
			out = append(out, ev)
		}
	}
	return out
}

// Every build: a holder that was given no interrupter answers disabled. The
// one event is the command's, no counter moves, nothing reaches the terminal,
// and the status does not name the member.
func TestInterruptWithoutInterrupter(t *testing.T) {
	e := newEnv(t, "raw; say READY; echo 1; wait")
	waitScreen(t, e.sess, "READY")
	waitQuiet(t, e.sess)
	before := e.srv.allCounters()

	r := e.mustControl(interruptReq("int-none"))
	if want := (wire.Response{Code: wire.CodeDisabled, Text: "interrupt is disabled"}); r != want {
		t.Fatalf("answer %+v, want %+v", r, want)
	}
	evs := e.interruptCommands("int-none")
	if len(evs) != 1 || evs[0].Outcome != "disabled" || evs[0].CommandID != "int-none" {
		t.Errorf("command events %+v", evs)
	}
	for _, ev := range e.eventsNow() {
		if ev.Event == "inject" {
			t.Errorf("an inject event: %+v", ev)
		}
	}
	waitQuiet(t, e.sess)
	if after := e.srv.allCounters(); !reflect.DeepEqual(after, before) {
		t.Errorf("the counters moved: %v, then %v", before, after)
	}

	st, err := json.Marshal(e.srv.status())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(st), "takes_interrupt") {
		t.Errorf("the status names the member: %s", st)
	}
	if got := e.mustControl(wire.Request{Op: wire.OpStatus, Epoch: testEpoch}).Status; got == nil || got.TakesInterrupt {
		t.Errorf("the status is %+v", got)
	}

	// The first input the lead reads is the writer's: nothing came before it.
	w := e.attach(wire.RoleWriter)
	w.waitSnapshots(1)
	w.input("z")
	waitRX(t, e.sess, "z")
}

// Every build: a request for another epoch is refused before the operation is
// looked at, so there is no command event.
func TestInterruptWrongEpoch(t *testing.T) {
	e := newEnv(t, "raw; say READY; wait")
	waitScreen(t, e.sess, "READY")
	req := interruptReq("int-old")
	req.Epoch = testEpoch + 1
	if r := e.mustControl(req); r.OK || r.Code != wire.CodeWrongEpoch {
		t.Fatalf("answer %+v", r)
	}
	e.waitEvent("the refusal", func(ev eventlog.Event) bool {
		return ev.Event == "refusal" && ev.Reason == "wrong-epoch" && ev.CommandID == "int-old"
	})
	if n := e.count(cntControlEpoch); n != 1 {
		t.Errorf("the epoch counter is %d", n)
	}
	// The next command's event comes after everything the first one caused.
	if evs := e.interruptCommandsAfter("int-next"); len(evs) != 1 || evs[0].CommandID != "int-next" {
		t.Errorf("command events %+v", evs)
	}
}

// interruptCommandsAfter sends one more interrupt, named cmd, and returns every
// interrupt's command event up to and with its own.
func (e *env) interruptCommandsAfter(cmd string) []eventlog.Event {
	e.t.Helper()
	e.mustControl(interruptReq(cmd))
	return e.interruptCommands(cmd)
}
