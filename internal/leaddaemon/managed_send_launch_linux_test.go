package leaddaemon

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadunit"
)

// The tests of the locks of lead.send: one send at a time for each launch and
// for each command ID, and one rate over all leads. The desk has two launched
// leads, alpha and beta.

func newTwoLeads(t *testing.T) (a *atOnce, beta sendLead) {
	t.Helper()
	a = newAtOnce(t, "beta")
	return a, a.others["beta"]
}

// setAtStatus makes hook run in each status request, with its target.
func (a *atOnce) setAtStatus(hook func(target string)) {
	a.holder.mu.Lock()
	defer a.holder.mu.Unlock()
	a.holder.atStatus = hook
}

// injectsTo counts the inject requests to the holder of target.
func (a *atOnce) injectsTo(target string) int {
	n := 0
	for _, c := range a.holder.calls() {
		if c.target == target {
			n++
		}
	}
	return n
}

// noKeyedLocks holds that no send left a command or launch lock behind. Every
// call has answered.
func (a *atOnce) noKeyedLocks() {
	a.t.Helper()
	ss := a.sends()
	ss.commands.mu.Lock()
	defer ss.commands.mu.Unlock()
	ss.launches.mu.Lock()
	defer ss.launches.mu.Unlock()
	if len(ss.commands.held) != 0 || len(ss.launches.held) != 0 {
		a.t.Fatalf("locks left behind: commands %v, launches %v", ss.commands.held, ss.launches.held)
	}
}

func sendLost(string, string) (wire.Response, error) { return wire.Response{}, errors.New("lost") }

func TestSendPerLaunchOtherLeadDuringInject(t *testing.T) {
	a, beta := newTwoLeads(t)
	a.blockInject("a1")
	first := a.call("a1", "")
	sendWait(t, a.entered, "the inject request to alpha")
	other := sendWait(t, a.callTo(beta, "b1", ""), "the reply of the send to beta")
	if want := (clientapi.LeadReceipt{Result: resultDone, Launch: beta.launch}); other.receipt != want {
		t.Fatalf("the send to beta: %+v, want %+v", other.receipt, want)
	}
	sendQuiet(t, first, "the send to alpha")
	sendGive(t, a.release, injectSubmitted, "the answer to a1")
	if got := sendWait(t, first, "the reply of the send to alpha"); got.receipt != (clientapi.LeadReceipt{Result: resultDone, Launch: a.launch}) {
		t.Fatalf("the send to alpha: %+v", got.receipt)
	}
	a.noKeyedLocks()
}

func TestSendPerLaunchOtherLeadDuringQuestion(t *testing.T) {
	a, beta := newTwoLeads(t)
	asked, out := make(chan struct{}), make(chan struct{})
	a.setAtStatus(func(target string) {
		if target == a.target {
			close(asked)
			sendWaitIn(a.ended, out)
		}
	})
	first := a.call("a1", "")
	sendWait(t, asked, "the question to alpha")
	other := sendWait(t, a.callTo(beta, "b1", ""), "the reply of the send to beta")
	if want := (clientapi.LeadReceipt{Result: resultDone, Launch: beta.launch}); other.receipt != want {
		t.Fatalf("the send to beta: %+v, want %+v", other.receipt, want)
	}
	select {
	case got := <-first:
		t.Fatalf("the send to alpha answered in the question: %+v", got)
	default:
	}
	close(out)
	// Its result is not judged: the question may have run past its bound.
	sendWait(t, first, "the reply of the send to alpha")
	a.noKeyedLocks()
}

func TestSendPerLaunchSameLaunchWaits(t *testing.T) {
	a, beta := newTwoLeads(t)
	a.blockInject("a1")
	first := a.call("a1", "")
	sendWait(t, a.entered, "the inject request to alpha")
	second := a.call("a2", "")
	sendQuiet(t, second, "the second send to alpha")
	if got := sendWait(t, a.callTo(beta, "b1", ""), "the reply of the send to beta"); got.receipt.Result != resultDone {
		t.Fatalf("the send to beta: %+v", got.receipt)
	}
	sendQuiet(t, second, "the second send to alpha")
	before := a.injectsTo(a.target)
	sendGive(t, a.release, sendLost, "the answer to a1")
	r1, r2 := sendWait(t, first, "the first reply"), sendWait(t, second, "the second reply")
	if r1.receipt != (clientapi.LeadReceipt{Result: resultUncertain, Reason: sendUnproven, Launch: a.launch}) ||
		r2.receipt != (clientapi.LeadReceipt{Result: resultNotDone, Reason: clientapi.SendUnsettled, Launch: a.launch, UncertainID: "a1"}) {
		t.Fatalf("replies %+v and %+v", r1.receipt, r2.receipt)
	}
	if n := a.injectsTo(a.target); n != before {
		t.Fatalf("%d inject requests to alpha, then %d: the locked send reached the holder", before, n)
	}
	a.noKeyedLocks()
}

func TestSendPerLaunchSameIDOtherLead(t *testing.T) {
	a, beta := newTwoLeads(t)
	admitted := a.kinds()["admitted send"]
	asked, out := make(chan struct{}), make(chan struct{})
	var betaAsked atomic.Int32
	a.setAtStatus(func(target string) {
		if target != a.target {
			betaAsked.Add(1)
			return
		}
		close(asked)
		sendWaitIn(a.ended, out)
	})
	first := a.call("c1", "")
	sendWait(t, asked, "the question to alpha")
	second := a.callTo(beta, "c1", "")
	sendQuiet(t, second, "the send of the same ID to beta")
	close(out)
	r1, r2 := sendWait(t, first, "the first reply"), sendWait(t, second, "the second reply")
	if r1.receipt != (clientapi.LeadReceipt{Result: resultDone, Launch: a.launch}) || r2.receipt.Result != "refused command-conflict" {
		t.Fatalf("replies %+v and %+v", r1.receipt, r2.receipt)
	}
	if n := a.kinds()["admitted send"] - admitted; n != 1 {
		t.Fatalf("%d admissions of one command ID", n)
	}
	if betaAsked.Load() != 0 || a.injectsTo(beta.target) != 0 {
		t.Fatal("the conflicting send reached beta's holder")
	}
	a.noKeyedLocks()
}

// TestSendPerLaunchRateAcrossLeads holds the rate when two sends, one to each
// lead, both pass the first check with one place left. Both are in the
// question together, which has a bound of real time: a round in which a busy
// machine made one of them miss it proves nothing of the refusal's reason and
// is run again in the next minute. No round may admit a seventh send.
func TestSendPerLaunchRateAcrossLeads(t *testing.T) {
	a, beta := newTwoLeads(t)
	p := a.x.r.owner()
	const rounds = 5
	for round := range rounds {
		a.x.cfg.Clock.(*leadunit.FakeClock).Advance(time.Minute)
		admitted := a.kinds()["admitted send"]
		for i := range maxSendsPerMinute - 1 {
			a.want(fmt.Sprintf("s%d-%d", round, i), "", resultDone, "")
		}
		var asked atomic.Int32
		both := make(chan struct{})
		a.setAtStatus(func(string) {
			if asked.Add(1) == 2 {
				close(both)
			}
			sendWaitIn(a.ended, both)
		})
		toAlpha, toBeta := a.call(fmt.Sprintf("a%d", round), ""), a.callTo(beta, fmt.Sprintf("b%d", round), "")
		r1, r2 := sendWait(t, toAlpha, "the reply of the send to alpha").receipt, sendWait(t, toBeta, "the reply of the send to beta").receipt
		a.setAtStatus(nil)
		if n := a.kinds()["admitted send"] - admitted; n > maxSendsPerMinute {
			t.Fatalf("%d sends admitted in one minute: %+v and %+v", n, r1, r2)
		}
		late := clientapi.LeadReceipt{Result: "refused " + string(clientapi.CodeSendRefused), Reason: clientapi.SendRefusedNotOffered}
		if (r1 == late || r2 == late) && round < rounds-1 {
			t.Logf("round %d: a question ran past its bound: %+v and %+v", round, r1, r2)
			continue
		}
		done, over := r1, r2
		if done.Result != resultDone {
			done, over = r2, r1
		}
		if done.Result != resultDone || over != (clientapi.LeadReceipt{Result: "refused " + string(clientapi.CodeSendRefused), Reason: clientapi.SendRefusedRate}) {
			t.Fatalf("replies %+v and %+v, want one done and one refused for the rate", r1, r2)
		}
		if n := a.kinds()["admitted send"] - admitted; n != maxSendsPerMinute {
			t.Fatalf("%d sends admitted, want %d", n, maxSendsPerMinute)
		}
		break
	}
	// The refusal counted toward the close of the window, as the first
	// check's does: one fewer of the desk's limit closes it now.
	conn := a.m.desk.State(p).Conn
	for range deskcontrol.DefaultRefusalsToClose - 2 {
		a.m.desk.NoteRefusal(p, conn)
	}
	if a.m.desk.State(p).Window == nil {
		t.Fatal("the window closed early: more than one refusal was counted")
	}
	a.m.desk.NoteRefusal(p, conn)
	if a.m.desk.State(p).Window != nil {
		t.Fatal("the rate refusal after the question was not counted")
	}
	a.noKeyedLocks()
}

func TestSendPerLaunchUncertainLocksOneLead(t *testing.T) {
	a, beta := newTwoLeads(t)
	a.holder.set(true, sendLost)
	a.want("a1", "", resultUncertain, sendUnproven)
	a.holder.set(true, injectSubmitted)
	if got := sendWait(t, a.callTo(beta, "b1", ""), "the reply of the send to beta"); got.receipt != (clientapi.LeadReceipt{Result: resultDone, Launch: beta.launch}) {
		t.Fatalf("the send to beta: %+v", got.receipt)
	}
	// The send to beta settled nothing of alpha's.
	a.wantUnsettled("a2", "", "a1")
	if got := a.locks(); !reflect.DeepEqual(got, a.lockOf("a1")) {
		t.Fatalf("locks %v, want a1 on alpha alone", got)
	}
	a.want("a3", "a1", resultDone, "")
	a.noKeyedLocks()
}

// Each refusal names the message that holds up its own lead, and the name of
// another lead's opens nothing.
func TestSendPerLaunchUnsettledNamesItsOwnLead(t *testing.T) {
	a, beta := newTwoLeads(t)
	alpha := sendLead{a.target, a.launch}
	send := func(lead sendLead, id, uncertain string, want clientapi.LeadReceipt) {
		t.Helper()
		want.Launch = lead.launch
		if got := sendWait(t, a.callTo(lead, id, uncertain), "the reply of "+id); got.receipt != want {
			t.Fatalf("%s: %+v, want %+v", id, got.receipt, want)
		}
	}
	lost := clientapi.LeadReceipt{Result: resultUncertain, Reason: sendUnproven}
	done := clientapi.LeadReceipt{Result: resultDone}
	names := func(id string) clientapi.LeadReceipt {
		return clientapi.LeadReceipt{Result: resultNotDone, Reason: clientapi.SendUnsettled, UncertainID: id}
	}
	a.holder.set(true, sendLost)
	send(alpha, "a1", "", lost)
	send(beta, "b1", "", lost)
	a.holder.set(true, injectSubmitted)
	send(alpha, "a2", "", names("a1"))
	send(beta, "b2", "", names("b1"))
	send(alpha, "a3", "b1", names("a1"))
	// The fixture's own send was the first of six in this minute.
	a.x.cfg.Clock.(*leadunit.FakeClock).Advance(time.Minute)
	send(beta, "b3", "a1", names("b1"))
	send(alpha, "a4", "a1", done)
	send(beta, "b4", "", names("b1"))
	send(beta, "b5", "b1", done)
	a.noKeyedLocks()
}

// TestSendPerLaunchLateResultKeepsTheNewLock holds that a send of an ended
// launch, which may finish after a send of the target's new launch, leaves the
// new launch's lock, and that the next admission drops what it left.
func TestSendPerLaunchLateResultKeepsTheNewLock(t *testing.T) {
	ended, current, other := sendLaunch{"t", "1/a"}, sendLaunch{"t", "2/b"}, sendLaunch{"u", "1/a"}
	p := clientapi.Principal{Issuer: "i", ClientID: "desk"}
	for _, tc := range []struct {
		result string
		late   map[sendLaunch]string
	}{
		{resultDone, map[sendLaunch]string{current: "new", other: "o"}},
		{resultUncertain, map[sendLaunch]string{ended: "old", current: "new", other: "o"}},
	} {
		ss := &managedSends{now: time.Now, spent: map[clientapi.Principal][]time.Time{}, locks: map[sendLaunch]string{current: "new", other: "o"}}
		ss.settle(ended, "old", tc.result)
		if !reflect.DeepEqual(ss.locks, tc.late) {
			t.Fatalf("after a late %s result: locks %v, want %v", tc.result, ss.locks, tc.late)
		}
		// A refused admission drops nothing and spends nothing.
		if _, _, _, err := ss.admit(p, current, func() (deskcontrol.Admission, error) {
			return deskcontrol.Admission{}, deskcontrol.ErrNoWindow
		}); !errors.Is(err, deskcontrol.ErrNoWindow) || !reflect.DeepEqual(ss.locks, tc.late) || len(ss.spent[p]) != 0 {
			t.Fatalf("a refused admission: %v, locks %v, spent %v", err, ss.locks, ss.spent[p])
		}
		_, lock, locked, err := ss.admit(p, current, func() (deskcontrol.Admission, error) { return deskcontrol.Admission{}, nil })
		if err != nil || !locked || lock != "new" || len(ss.spent[p]) != 1 {
			t.Fatalf("the next admission: lock %q %v, spent %v, %v", lock, locked, ss.spent[p], err)
		}
		if want := (map[sendLaunch]string{current: "new", other: "o"}); !reflect.DeepEqual(ss.locks, want) {
			t.Fatalf("after the next admission: locks %v, want %v", ss.locks, want)
		}
	}
}

func TestSendKeyedLockLeavesNoEntry(t *testing.T) {
	var l keyedLock[string]
	entries := func() int {
		l.mu.Lock()
		defer l.mu.Unlock()
		return len(l.held)
	}

	// Two keys are held side by side, and one key by one caller.
	unlockA := l.lock("a")
	gotB, gotA := make(chan func(), 1), make(chan func(), 1)
	go func() { gotB <- l.lock("b") }()
	unlockB := sendWait(t, gotB, "lock of another key")
	go func() { gotA <- l.lock("a") }()
	select {
	case <-gotA:
		t.Fatal("two callers hold one key")
	case <-time.After(50 * time.Millisecond):
	}
	unlockA()
	unlockA = sendWait(t, gotA, "lock of the freed key")
	if n := entries(); n != 2 {
		t.Fatalf("%d entries with two keys held", n)
	}
	unlockA()
	unlockB()
	if n := entries(); n != 0 {
		t.Fatalf("%d entries with no key held", n)
	}

	keys := []string{"a", "b", "c"}
	inside := make([]atomic.Int32, len(keys))
	var overlaps atomic.Int32
	var wg sync.WaitGroup
	for g := range 48 {
		wg.Go(func() {
			for i := range 200 {
				k := (g + i) % len(keys)
				unlock := l.lock(keys[k])
				if inside[k].Add(1) != 1 {
					overlaps.Add(1)
				}
				inside[k].Add(-1)
				unlock()
			}
		})
	}
	wg.Wait()
	if n := overlaps.Load(); n != 0 {
		t.Fatalf("%d times two callers were inside one key", n)
	}
	if n := entries(); n != 0 {
		t.Fatalf("%d entries left behind", n)
	}
}
