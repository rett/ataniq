package leaddaemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"maps"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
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

// The tests of lead.send with send composed through the test seam, so that
// they hold in every build. devlaunch_send_linux_test.go holds the dev
// build's own waiver check, devlaunch_off_send_linux_test.go the other builds'.

type sendInject struct {
	target string
	launch deskcontrol.LaunchID
	id     string
	text   string
}

// sendHolderFake stands in for the holders of lead.send and counts the
// requests it gets.
type sendHolderFake struct {
	mu       sync.Mutex
	takes    bool
	statuses int
	injects  []sendInject
	answer   func(id, text string) (wire.Response, error)
	// ctx is the context of the latest status request: an authenticated
	// request's, with its principal and connection.
	ctx context.Context
	// inStatus, when set, runs in each status request before it answers.
	inStatus func()
	// atStatus is as inStatus, with the target of the request.
	atStatus func(target string)
}

func (f *sendHolderFake) takesMessages(ctx context.Context, _ clientapi.Principal, target string, _ deskcontrol.LaunchID) bool {
	f.mu.Lock()
	f.statuses++
	// The question's own context ends with its bound; the kept one has its
	// principal and connection and no deadline.
	f.ctx = context.WithoutCancel(ctx)
	takes, hook, atStatus := f.takes, f.inStatus, f.atStatus
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	if atStatus != nil {
		atStatus(target)
	}
	return takes
}

func (f *sendHolderFake) inject(_ context.Context, _ clientapi.Principal, target string, launch deskcontrol.LaunchID, id, text string) (wire.Response, error) {
	f.mu.Lock()
	f.injects = append(f.injects, sendInject{target, launch, id, text})
	answer := f.answer
	f.mu.Unlock()
	return answer(id, text)
}

func (f *sendHolderFake) set(takes bool, answer func(id, text string) (wire.Response, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.takes = takes
	if answer != nil {
		f.answer = answer
	}
}

func (f *sendHolderFake) calls() []sendInject {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.injects)
}

func sendAnswer(o wire.InjectOutcome, r wire.InjectReason, w wire.InjectWritten) func(string, string) (wire.Response, error) {
	return func(string, string) (wire.Response, error) {
		return wire.Response{OK: true, Inject: &wire.InjectResult{Outcome: o, Reason: r, Written: w}}, nil
	}
}

var injectSubmitted = sendAnswer(wire.InjectOutcomeSubmitted, wire.InjectReasonNone, wire.InjectWrittenWhole)

type sendFixture struct {
	*windowFixture
	holder *sendHolderFake
	mu     sync.Mutex
	permit error
	epoch  uint64
	// others holds the launched leads beside alpha, by project.
	others map[string]sendLead
}

// sendLead is a lead as a send names it.
type sendLead struct{ target, launch string }

// newSendFixture composes the managed desk with send among its operations,
// through the test seam of the waiver check, and a launched lead whose holder
// takes messages and submits every message, and one more such lead for each
// project of more.
func newSendFixture(t *testing.T, more ...string) *sendFixture {
	t.Helper()
	f := newSendFixtureWith(t, func(x *mrRun, f *sendFixture) {
		x.cfg.sendPermit = func() error {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.permit
		}
	}, more...)
	if !f.m.sendBuilt {
		t.Fatalf("the desk was composed without send\nlog:\n%s", f.x.log)
	}
	return f
}

// newSendFixtureWith is the managed desk over a launched lead, and one for
// each project of more, with the fake holders of a send and the run's
// configuration changed by before.
func newSendFixtureWith(t *testing.T, before func(*mrRun, *sendFixture), more ...string) *sendFixture {
	t.Helper()
	r := newControlRig(t)
	r.define("alpha")
	_, in := r.requested("alpha")
	others := map[string]sendLead{}
	for _, project := range more {
		r.define(project)
		_, in := r.requested(project)
		others[project] = sendLead{string(r.target(project)), fmt.Sprintf("launch/%d/%s", in.Epoch, in.ID)}
	}
	x := newMRRun(t, r)
	f := &sendFixture{holder: &sendHolderFake{takes: true, answer: injectSubmitted}, others: others}
	before(x, f)
	x.cfg.sendHolders = f.holder
	w := &mrWitness{}
	w.sess.SessionKeyID, w.sess.Fence = x.home.session()
	x.cfg.Home.Witness = w
	f.windowFixture = composeWindowFixture(t, x, fmt.Sprintf("launch/%d/%s", in.Epoch, in.ID), more...)
	f.homeSession()
	return f
}

// homeSession gives the daemon the home session that every admission but a
// stop's needs.
func (f *sendFixture) homeSession() {
	f.t.Helper()
	if err := f.m.home.LaunchCheck(context.Background()); err != nil {
		f.t.Fatal(err)
	}
}

// commands counts the journal's admitted and outcome records: what a send
// that is refused before its admission must leave as it is.
func (f *sendFixture) commands() int {
	k := f.kinds()
	return k[string(controljournal.KindAdmitted)] + k[string(controljournal.KindOutcome)]
}

func (f *sendFixture) setPermit(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.permit = err
}

// openWindow opens a window that allows ops on the lead, as a verified seat
// decision would, and keeps its epoch.
func (f *sendFixture) openWindow(ops ...deskcontrol.Op) {
	f.t.Helper()
	p := f.x.r.owner()
	info, err := f.m.desk.Request(p, f.m.desk.State(p).Conn, deskcontrol.WindowRequest{Ops: ops, Targets: f.m.targetsOf(p), Nonce: cgNonce})
	if err != nil {
		f.t.Fatal(err)
	}
	win, err := f.m.desk.DecideVerified(info.ID, true, fixtureDecision)
	if err != nil {
		f.t.Fatal(err)
	}
	f.epoch = win.Window.Epoch
}

func (f *sendFixture) params(id, uncertain, text string) string {
	f.t.Helper()
	return f.paramsTo(f.launch, id, uncertain, text)
}

// paramsTo is params for a lead's launch.
func (f *sendFixture) paramsTo(launch, id, uncertain, text string) string {
	f.t.Helper()
	b, err := json.Marshal(clientapi.LeadSend{Version: 1, CommandID: id, Launch: launch, WindowEpoch: f.epoch, UncertainID: uncertain, Text: text})
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

func (f *sendFixture) send(id, uncertain, text string) clientapi.Response {
	f.t.Helper()
	return f.ask(clientapi.OpLeadSend, f.params(id, uncertain, text))
}

// receipt sends and reads the admitted receipt.
func (f *sendFixture) receipt(id, uncertain, text string) clientapi.LeadReceipt {
	f.t.Helper()
	r := f.send(id, uncertain, text)
	got, err := clientapi.DecodeDeskReceipt(r.Result, id)
	if !r.OK || err != nil {
		f.t.Fatalf("lead.send %s = %+v %+v, %v\nlog:\n%s", id, r, r.Error, err, f.x.log)
	}
	return got
}

func (f *sendFixture) want(id, uncertain, result, reason string) {
	f.t.Helper()
	got := f.receipt(id, uncertain, "hello")
	if want := (clientapi.LeadReceipt{Result: result, Reason: reason, Launch: f.launch}); got != want {
		f.t.Fatalf("lead.send %s: receipt %+v, want %+v", id, got, want)
	}
}

// wantUnsettled is want for a send that the lock refused: its receipt names
// lock, the uncertain send that the launch is held for.
func (f *sendFixture) wantUnsettled(id, uncertain, lock string) {
	f.t.Helper()
	got := f.receipt(id, uncertain, "hello")
	if want := (clientapi.LeadReceipt{Result: resultNotDone, Reason: clientapi.SendUnsettled, Launch: f.launch, UncertainID: lock}); got != want {
		f.t.Fatalf("lead.send %s: receipt %+v, want %+v", id, got, want)
	}
}

// refused holds a send that is refused: forbidden, or refused before its
// admission with a reason of the list. forbidden and refusedBefore say which.
func (f *sendFixture) refused(r clientapi.Response) {
	f.t.Helper()
	ok := r.Error != nil && r.Error.Code == clientapi.CodeForbidden
	if !r.OK && r.Error != nil && !ok {
		reason, before := clientapi.SendRefusalReason(&clientapi.Error{Code: r.Error.Code, Message: r.Error.Message})
		ok = before && reason != ""
	}
	if r.OK || !ok {
		f.t.Fatalf("a send that should be refused: %+v %+v", r, r.Error)
	}
}

// forbidden holds a send that is refused as forbidden, as a request that
// does not decode is.
func (f *sendFixture) forbidden(r clientapi.Response) {
	f.t.Helper()
	if r.OK || r.Error == nil || r.Error.Code != clientapi.CodeForbidden {
		f.t.Fatalf("a send that should be forbidden: %+v %+v", r, r.Error)
	}
}

// refusedBefore holds a send refused before its admission for reason: the
// refusal of its own, whose message is the reason.
func (f *sendFixture) refusedBefore(r clientapi.Response, reason string) {
	f.t.Helper()
	if r.OK || r.Error == nil || r.Error.Code != clientapi.CodeSendRefused || r.Error.Message != reason {
		f.t.Fatalf("a send that should be refused before its admission for %q: %+v %+v", reason, r, r.Error)
	}
}

// restart stops the composed daemon's stores and composes it again on the
// same state, with a fresh control connection.
func (f *sendFixture) restart() {
	f.t.Helper()
	f.m.home.Close()
	f.m.reg.Close()
	f.m.closeStores()
	f.m = composeDeskFixture(f.t, f.x)
	p := openOpsPeer(f.t, f.x, f.x.r.owner())
	p.launch = f.launch
	f.opsPeer = p
	f.homeSession()
}

func (f *sendFixture) journalBytes() []byte {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join(f.x.r.state, "control", controljournal.FileName))
	if err != nil {
		f.t.Fatal(err)
	}
	return b
}

// kinds counts the journal's records by kind, and its admissions by
// operation.
func (f *sendFixture) kinds() map[string]int {
	f.t.Helper()
	out := map[string]int{}
	err := controljournal.Replay(bytes.NewReader(f.journalBytes()), func(r controljournal.Record) error {
		out[string(r.Kind)]++
		if r.Kind == controljournal.KindAdmitted {
			out["admitted "+string(r.Op)]++
		}
		return nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *sendFixture) command(id string) controljournal.Command {
	f.t.Helper()
	c, ok := f.m.journal.Lookup(controljournal.Principal(f.x.r.owner()), id)
	if !ok {
		f.t.Fatalf("no command %s in the journal", id)
	}
	return c
}

func TestManagedSend(t *testing.T) {
	t.Run("DoneWithOneRequest", testSendDone)
	t.Run("Results", testSendResults)
	t.Run("ResultWords", testSendResultWords)
	t.Run("UncertainLocksTheLaunch", testSendLock)
	t.Run("UnsettledNamesTheUncertainSend", testSendUnsettledNames)
	t.Run("RestartReadsTheLocks", testSendRestart)
	t.Run("LockAfterALostOutcome", testSendLockLostOutcome)
	t.Run("TwoSendsAtOnce", testSendAtOnce)
	t.Run("EndLetsGo", testSendEndLetsGo)
	t.Run("NotOfferedSpendsNothing", testSendNotOffered)
	t.Run("WaiverCheckedAtEachSend", testSendPermit)
	t.Run("SixAMinute", testSendRate)
	t.Run("TextInNoSink", testSendText)
	t.Run("RepeatAndRecovery", testSendRepeat)
	t.Run("MalformedSpendsNothing", testSendMalformed)
	t.Run("WindowOffersSend", testSendOffer)
	t.Run("NoDecisionStartEnrolmentOrIntake", testSendPorts)
	t.Run("HolderRequests", testSendHolders)
	t.Run("Imports", testSendImports)
	t.Run("AdmitRefusals", testSendAdmitRefusals)
}

// testSendAdmitRefusals holds which refusals of the admission are a send's
// refusal before admission: only those named, which Admit returns before it
// appends the admitted record. Every other one answers forbidden.
func testSendAdmitRefusals(t *testing.T) {
	before := map[error]string{
		deskcontrol.ErrNoHomeSession: clientapi.SendRefusedNoSession,
		deskcontrol.ErrNoWindow:      clientapi.SendRefusedWindow,
		deskcontrol.ErrTargetNotHeld: clientapi.SendRefusedWindow,
		deskcontrol.ErrOpNotAllowed:  clientapi.SendRefusedWindow,
		deskcontrol.ErrLocked:        clientapi.SendRefusedWindow,
		deskcontrol.ErrNoConnection:  clientapi.SendRefusedWindow,
		deskcontrol.ErrBadRequest:    clientapi.SendRefusedAdmission,
		deskcontrol.ErrRandomness:    clientapi.SendRefusedAdmission,
	}
	for err, want := range before {
		if got, ok := admitRefusal(err); !ok || got != want {
			t.Errorf("%v: %q %v, want %q", err, got, ok, want)
		}
	}
	for _, err := range []error{
		deskcontrol.ErrAlreadyAdmitted, deskcontrol.ErrCommandConflict, deskcontrol.ErrRate,
		fmt.Errorf("%w: %w", deskcontrol.ErrJournal, errors.New("disk")),
		// ErrJournal wraps the log's error, which may itself name a listed one.
		fmt.Errorf("%w: %w", deskcontrol.ErrJournal, deskcontrol.ErrNoWindow),
		errors.New("an error a later Admit adds"), nil,
	} {
		if got, ok := admitRefusal(err); ok || got != "" {
			t.Errorf("%v: %q %v, want forbidden", err, got, ok)
		}
	}
}

func testSendDone(t *testing.T) {
	f := newSendFixture(t)
	f.openWindow(deskcontrol.OpStop, deskcontrol.OpSend)
	before := f.kinds()
	text := "first line\nsecond line"
	got := f.receipt("s1", "", text)
	if got != (clientapi.LeadReceipt{Result: resultDone, Launch: f.launch}) {
		t.Fatalf("receipt %+v", got)
	}
	calls := f.holder.calls()
	header, _ := clientapi.SendHeader("s1")
	if len(calls) != 1 || calls[0].id != "s1" || calls[0].text != header+"\n"+text || calls[0].target != f.target ||
		"launch/"+string(calls[0].launch) != f.launch {
		t.Fatalf("holder requests %+v", calls)
	}
	after := f.kinds()
	if after["admitted send"] != before["admitted send"]+1 || after[string(controljournal.KindOutcome)] != before[string(controljournal.KindOutcome)]+1 {
		t.Fatalf("journal kinds %v, then %v", before, after)
	}
	c := f.command("s1")
	s := clientapi.LeadSend{Version: 1, CommandID: "s1", Launch: f.launch, WindowEpoch: f.epoch, Text: text}
	if c.State != controljournal.StateDone || c.Op != controljournal.OpSend || c.PayloadDigest != commandAdmission(s.Command(), f.target, deskcontrol.OpSend).PayloadDigest ||
		c.ExpectedTurn != controljournal.TurnToken(0, false) {
		t.Fatalf("journal command %+v", c)
	}
}

func testSendResults(t *testing.T) {
	transport := func(string, string) (wire.Response, error) { return wire.Response{}, errors.New("connection reset") }
	refusal := func(code string) func(string, string) (wire.Response, error) {
		return func(string, string) (wire.Response, error) { return wire.Response{Code: code}, nil }
	}
	for _, tc := range []struct {
		name           string
		answer         func(string, string) (wire.Response, error)
		result, reason string
	}{
		{"submitted", injectSubmitted, resultDone, ""},
		{"not ready", sendAnswer(wire.InjectOutcomeNotNow, wire.InjectReasonNotReady, wire.InjectWrittenNothing), resultNotDone, clientapi.SendNotReady},
		{"dialog", sendAnswer(wire.InjectOutcomeNotNow, wire.InjectReasonBlocked, wire.InjectWrittenNothing), resultNotDone, clientapi.SendBlocked},
		{"composer", sendAnswer(wire.InjectOutcomeNotNow, wire.InjectReasonComposer, wire.InjectWrittenNothing), resultNotDone, clientapi.SendComposer},
		{"untested", sendAnswer(wire.InjectOutcomeRefused, wire.InjectReasonUntested, wire.InjectWrittenNothing), resultNotDone, clientapi.SendUntested},
		{"text", sendAnswer(wire.InjectOutcomeRefused, wire.InjectReasonText, wire.InjectWrittenNothing), resultNotDone, clientapi.SendTextRefused},
		{"disabled", refusal(wire.CodeDisabled), resultNotDone, clientapi.SendDisabled},
		{"not submitted", sendAnswer(wire.InjectOutcomeUncertain, wire.InjectReasonNotSubmitted, wire.InjectWrittenPartial), resultUncertain, "not-submitted"},
		{"died", sendAnswer(wire.InjectOutcomeUncertain, wire.InjectReasonDied, wire.InjectWrittenUnknown), resultUncertain, "died"},
		{"busy", refusal(wire.CodeBusy), resultUncertain, sendUnproven},
		{"wrong epoch", refusal(wire.CodeWrongEpoch), resultUncertain, sendUnproven},
		{"bare ok", func(string, string) (wire.Response, error) { return wire.Response{OK: true}, nil }, resultUncertain, sendUnproven},
		{"lost", transport, resultUncertain, sendUnproven},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSendFixture(t)
			f.holder.set(true, tc.answer)
			f.openWindow(deskcontrol.OpSend)
			f.want("s1", "", tc.result, tc.reason)
			if c := f.command("s1"); string(c.State) != tc.result || c.Reason != tc.reason {
				t.Fatalf("journal %+v", c)
			}
		})
	}
}

func testSendResultWords(t *testing.T) {
	// The holder's reason words are the receipt's.
	for got, want := range map[string]wire.InjectReason{
		clientapi.SendNotReady: wire.InjectReasonNotReady, clientapi.SendBlocked: wire.InjectReasonBlocked,
		clientapi.SendUntested: wire.InjectReasonUntested, clientapi.SendTextRefused: wire.InjectReasonText,
		clientapi.SendComposer: wire.InjectReasonComposer,
	} {
		if got != string(want) {
			t.Errorf("receipt word %q, holder word %q", got, want)
		}
	}
	if clientapi.SendDisabled != wire.CodeDisabled {
		t.Errorf("receipt word %q, holder code %q", clientapi.SendDisabled, wire.CodeDisabled)
	}
	// Every combination of the wire, and a result the wire refuses.
	for _, tc := range []struct {
		r              wire.InjectResult
		result, reason string
	}{
		{wire.InjectResult{Outcome: wire.InjectOutcomeSubmitted, Written: wire.InjectWrittenWhole}, resultDone, ""},
		{wire.InjectResult{Outcome: wire.InjectOutcomeUncertain, Reason: wire.InjectReasonDied, Written: wire.InjectWrittenNothing}, resultUncertain, "died"},
		{wire.InjectResult{Outcome: wire.InjectOutcomeUncertain, Reason: wire.InjectReasonDied, Written: wire.InjectWrittenWhole}, resultUncertain, "died"},
		{wire.InjectResult{Outcome: wire.InjectOutcomeNotNow, Reason: wire.InjectReasonNotReady, Written: wire.InjectWrittenPartial}, resultUncertain, sendUnproven},
		{wire.InjectResult{Outcome: wire.InjectOutcomeSubmitted, Written: wire.InjectWrittenNothing}, resultUncertain, sendUnproven},
	} {
		r := tc.r
		if result, reason := sendResult(wire.Response{OK: true, Inject: &r}, nil); result != tc.result || reason != tc.reason {
			t.Errorf("%+v read as %s %q, want %s %q", r, result, reason, tc.result, tc.reason)
		}
	}
}

func testSendLock(t *testing.T) {
	f := newSendFixture(t)
	f.openWindow(deskcontrol.OpSend)
	f.holder.set(true, func(string, string) (wire.Response, error) { return wire.Response{}, context.DeadlineExceeded })
	f.want("u1", "", resultUncertain, sendUnproven)
	f.holder.set(true, injectSubmitted)
	// The launch is locked: neither a send without the ID nor one that names
	// another reaches the holder.
	f.wantUnsettled("s2", "", "u1")
	f.wantUnsettled("s3", "s2", "u1")
	if n := len(f.holder.calls()); n != 1 {
		t.Fatalf("%d holder requests, want 1", n)
	}
	// A send that names it proceeds; its own uncertain result locks again.
	f.holder.set(true, sendAnswer(wire.InjectOutcomeUncertain, wire.InjectReasonNotSubmitted, wire.InjectWrittenPartial))
	f.want("s4", "u1", resultUncertain, "not-submitted")
	f.wantUnsettled("s5", "u1", "s4")
	f.holder.set(true, injectSubmitted)
	f.want("s6", "s4", resultDone, "")
	// The seventh send of the minute waits for the next.
	f.x.cfg.Clock.(*leadunit.FakeClock).Advance(time.Minute)
	f.want("s7", "", resultDone, "")
	if n := len(f.holder.calls()); n != 4 {
		t.Fatalf("%d holder requests, want 4", n)
	}

	// The lock belongs to the launch: an admission of the target's current
	// launch drops the locks of its other launches, which have ended, and
	// it and the send's result leave the other targets' alone.
	ss := &managedSends{locks: map[sendLaunch]string{{"t", "1/a"}: "old", {"u", "1/a"}: "other"}}
	ss.dropEnded(sendLaunch{"t", "2/b"})
	if !reflect.DeepEqual(ss.locks, map[sendLaunch]string{{"u", "1/a"}: "other"}) {
		t.Fatalf("locks %v", ss.locks)
	}
	ss.settle(sendLaunch{"t", "2/b"}, "new", resultDone)
	if !reflect.DeepEqual(ss.locks, map[sendLaunch]string{{"u", "1/a"}: "other"}) {
		t.Fatalf("locks %v", ss.locks)
	}
	ss.settle(sendLaunch{"t", "2/b"}, "new", resultUncertain)
	if !reflect.DeepEqual(ss.locks, map[sendLaunch]string{{"u", "1/a"}: "other", {"t", "2/b"}: "new"}) {
		t.Fatalf("locks %v", ss.locks)
	}
}

// testSendUnsettledNames holds that the refusal of a send to a locked launch
// names the uncertain send, which settles nothing, and that a receipt read from
// the journal names nothing.
func testSendUnsettledNames(t *testing.T) {
	f := newSendFixture(t)
	f.openWindow(deskcontrol.OpSend)
	f.holder.set(true, sendLost)
	f.want("u1", "", resultUncertain, sendUnproven)
	f.holder.set(true, injectSubmitted)
	f.wantUnsettled("s2", "", "u1")

	// The same command again, and its lookup, read the journal.
	f.want("s2", "", resultNotDone, clientapi.SendUnsettled)
	q, err := json.Marshal(clientapi.ReceiptLookup{Op: clientapi.OpLeadSend, Command: clientapi.LeadSend{Version: 1, CommandID: "s2", Launch: f.launch, WindowEpoch: f.epoch, Text: "hello"}.Command()})
	if err != nil {
		t.Fatal(err)
	}
	looked := f.ask(clientapi.OpReceiptLookup, string(q))
	got, err := clientapi.DecodeDeskReceipt(looked.Result, "s2")
	if want := (clientapi.LeadReceipt{Result: resultNotDone, Reason: clientapi.SendUnsettled, Launch: f.launch}); err != nil || got != want {
		t.Fatalf("lead.receipt = %+v, %v, want %+v", got, err, want)
	}
	if got, n := f.locks(), len(f.holder.calls()); !reflect.DeepEqual(got, f.lockOf("u1")) || n != 1 {
		t.Fatalf("locks %v after %d holder requests, want u1 after 1", got, n)
	}

	// A wrong name is refused and gets the right one, which opens the launch.
	refusal := f.receipt("s3", "s2", "hello")
	if refusal.Result != resultNotDone || refusal.UncertainID != "u1" {
		t.Fatalf("a send that names another message: %+v", refusal)
	}
	f.want("s4", refusal.UncertainID, resultDone, "")
	calls := f.holder.calls()
	if n := len(calls); n != 2 || calls[1].id != "s4" || strings.Contains(calls[1].text, "u1") {
		t.Fatalf("holder requests %+v", calls)
	}
	f.want("s5", "", resultDone, "")

	// Another principal's send can hold the launch under this command's own ID.
	// The receipt then names nothing, and the next one names it.
	ss := f.sends()
	ss.mu.Lock()
	for at := range f.lockOf("s5") {
		ss.locks[at] = "s6"
	}
	ss.mu.Unlock()
	f.want("s6", "", resultNotDone, clientapi.SendUnsettled)
	f.x.cfg.Clock.(*leadunit.FakeClock).Advance(time.Minute)
	f.wantUnsettled("s7", "", "s6")
}

func testSendRestart(t *testing.T) {
	f := newSendFixture(t)
	f.openWindow(deskcontrol.OpSend)
	// The daemon stops between the holder's answer and the outcome: the
	// admitted record has no outcome.
	f.holder.set(true, func(string, string) (wire.Response, error) {
		f.m.journal.Close()
		return injectSubmitted("", "")
	})
	f.want("lost", "", resultUncertain, "journal-unavailable")
	if c := f.command("lost"); c.State != controljournal.StateUncertain || c.Reason != "journal-unavailable" {
		t.Fatalf("journal %+v", c)
	}
	f.holder.set(true, injectSubmitted)

	f.restart()
	if c := f.command("lost"); c.State != controljournal.StateUncertain || c.Reason != controljournal.ReasonRestart {
		t.Fatalf("after the restart %+v", c)
	}
	f.openWindow(deskcontrol.OpSend)
	f.wantUnsettled("a1", "", "lost")
	if n := len(f.holder.calls()); n != 1 {
		t.Fatalf("%d holder requests, want 1", n)
	}

	// A refused send settles nothing, after a restart too.
	f.restart()
	f.openWindow(deskcontrol.OpSend)
	f.wantUnsettled("b1", "", "lost")
	f.want("b2", "lost", resultDone, "")

	// The uncertain send that a later send settled locks nothing again.
	f.restart()
	f.openWindow(deskcontrol.OpSend)
	f.want("c1", "", resultDone, "")
	if n := len(f.holder.calls()); n != 3 {
		t.Fatalf("%d holder requests, want 3", n)
	}
}

// sends is the send state of the composed desk.
func (f *sendFixture) sends() *managedSends {
	f.t.Helper()
	ops, ok := f.x.desk.h.(*deskOperations)
	if !ok || ops.sends == nil {
		f.t.Fatal("the desk has no send state")
	}
	return ops.sends
}

// locks is the running daemon's locks.
func (f *sendFixture) locks() map[sendLaunch]string {
	ss := f.sends()
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return maps.Clone(ss.locks)
}

// lockOf is the lock that names the send id on its launch alone, as the
// journal names the launch.
func (f *sendFixture) lockOf(id string) map[sendLaunch]string {
	f.t.Helper()
	return map[sendLaunch]string{{deskcontrol.Target(f.target).JournalID(), f.command(id).LaunchID}: id}
}

// loseNextOutcome makes the next command's outcome record fail as on a
// closed journal, after its admission was synced: the outcome writes nothing.
// keepJournal opens the journal for writing again.
func (f *sendFixture) loseNextOutcome() {
	j := f.m.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	j.fault = func(stage string) error {
		// The admission's last step: commit holds j.mu.
		if stage == "sync" {
			j.active, j.fault = false, nil
		}
		return nil
	}
}

func (f *sendFixture) keepJournal() {
	j := f.m.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	j.active = true
}

// testSendLockLostOutcome holds one lock rule for a running daemon and a
// restart: the lock names the launch's latest send that the journal holds
// uncertain, also a send that the lock refused when its not-done outcome
// was not recorded.
func testSendLockLostOutcome(t *testing.T) {
	// lockedThenLost leaves u1 uncertain and then s2, which the lock refused
	// and whose outcome is lost: the running daemon's lock names s2. In the
	// journal s2 is admitted with no outcome record at all, as the daemon's
	// stop between its admission and its outcome leaves it.
	lockedThenLost := func(t *testing.T) *sendFixture {
		f := newSendFixture(t)
		f.openWindow(deskcontrol.OpSend)
		f.holder.set(true, func(string, string) (wire.Response, error) { return wire.Response{}, errors.New("lost") })
		f.want("u1", "", resultUncertain, sendUnproven)
		f.holder.set(true, injectSubmitted)
		f.loseNextOutcome()
		f.want("s2", "", resultUncertain, "journal-unavailable")
		f.keepJournal()
		if c := f.command("s2"); c.State != controljournal.StatePending {
			t.Fatalf("s2 in the journal: %+v", c)
		}
		if n := len(f.holder.calls()); n != 1 {
			t.Fatalf("%d holder requests, want 1", n)
		}
		if got := f.locks(); !reflect.DeepEqual(got, f.lockOf("s2")) {
			t.Fatalf("locks %v, want s2", got)
		}
		return f
	}

	t.Run("Running", func(t *testing.T) {
		f := lockedThenLost(t)
		// A send that names u1 is refused; its recorded refusal leaves the
		// lock on s2.
		f.wantUnsettled("s3", "u1", "s2")
		if got := f.locks(); !reflect.DeepEqual(got, f.lockOf("s2")) {
			t.Fatalf("locks %v after a refused send", got)
		}
		f.want("s4", "s2", resultDone, "")
		f.want("s5", "", resultDone, "")
		if n := len(f.holder.calls()); n != 3 {
			t.Fatalf("%d holder requests, want 3", n)
		}
	})

	t.Run("Restart", func(t *testing.T) {
		f := lockedThenLost(t)
		before := f.kinds()
		f.restart()
		if c := f.command("s2"); c.State != controljournal.StateUncertain || c.Reason != controljournal.ReasonRestart {
			t.Fatalf("s2 after the restart: %+v", c)
		}
		if after := f.kinds(); after[string(controljournal.KindOutcome)] != before[string(controljournal.KindOutcome)] {
			t.Fatalf("outcome records %d, then %d", before[string(controljournal.KindOutcome)], after[string(controljournal.KindOutcome)])
		}
		if got := f.locks(); !reflect.DeepEqual(got, f.lockOf("s2")) {
			t.Fatalf("locks after the restart %v, want s2", got)
		}
		f.openWindow(deskcontrol.OpSend)
		f.wantUnsettled("r1", "u1", "s2")
		if n := len(f.holder.calls()); n != 1 {
			t.Fatalf("%d holder requests, want 1", n)
		}
		f.want("r2", "s2", resultDone, "")
	})
}

// sendReply is the answer of a direct call of the handler.
type sendReply struct {
	receipt   clientapi.LeadReceipt
	admission string
}

// sendWaitLimit is the real time that a wait of a test's own goroutine may
// take: ten seconds, as the messages say.
const sendWaitLimit = 10 * time.Second

// sendWait reads ch, or fails the test after sendWaitLimit.
func sendWait[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(sendWaitLimit):
		t.Fatalf("no %s within ten seconds", what)
		panic("unreachable")
	}
}

// sendGive gives v to ch, or fails the test after sendWaitLimit: nobody waited
// for it.
func sendGive[T any](t *testing.T, ch chan<- T, v T, what string) {
	t.Helper()
	select {
	case ch <- v:
	case <-time.After(sendWaitLimit):
		t.Fatalf("nobody took %s within ten seconds", what)
	}
}

// sendWaitIn reads ch in a goroutine that is not the test's, or returns false
// once ended is closed (atOnce.ended). It has no testing.T, which such a
// goroutine could use after the test, and no time limit of its own: every wait
// of the test's own goroutine has one, and when that fails, ended closes.
func sendWaitIn[T any](ended <-chan struct{}, ch <-chan T) (T, bool) {
	select {
	case v := <-ch:
		return v, true
	case <-ended:
		var zero T
		return zero, false
	}
}

// sendQuiet holds that ch gives nothing for a short real time: the call it
// answers is still waiting.
func sendQuiet[T any](t *testing.T, ch <-chan T, what string) {
	t.Helper()
	select {
	case v := <-ch:
		t.Fatalf("%s answered early: %v", what, v)
	case <-time.After(50 * time.Millisecond):
	}
}

// atOnce is a desk whose sends can be called side by side: one connection
// answers one request at a time, so the handler is called directly, with
// the context of an authenticated request that the holder fake kept.
type atOnce struct {
	*sendFixture
	ctx context.Context
	ops *deskOperations
	// entered gets the message ID of each inject request that blocks, and
	// release its answer, by sendGive. release has no buffer: an answer that
	// nobody waits for must fail the test and not lie there unseen.
	entered chan string
	release chan func(string, string) (wire.Response, error)
	// ended is closed when the test ends, by a failure too: whatever holds a
	// send for the test then lets it go. A cleanup closes it and not a defer,
	// since a constructor cannot defer for its caller.
	ended chan struct{}
	// sent holds the sends that callTo started. Only the test's own goroutine
	// calls callTo, and the cleanup runs after it, so sent needs no lock.
	sent []sentCall
}

// sentCall is a send that callTo started: done is closed once it has answered.
type sentCall struct {
	id   string
	done chan struct{}
}

func newAtOnce(t *testing.T, more ...string) *atOnce {
	f := newSendFixture(t, more...)
	f.openWindow(deskcontrol.OpSend)
	f.want("w0", "", resultDone, "")
	f.holder.mu.Lock()
	ctx := f.holder.ctx
	f.holder.mu.Unlock()
	ops, ok := f.x.desk.h.(*deskOperations)
	if ctx == nil || !ok {
		t.Fatal("no request context or no handler")
	}
	a := &atOnce{sendFixture: f, ctx: ctx, ops: ops, entered: make(chan string, 4),
		release: make(chan func(string, string) (wire.Response, error)), ended: make(chan struct{})}
	// Registered after the fixture's cleanups, so it runs before them: every
	// send has its outcome in a journal that is still open.
	t.Cleanup(func() {
		close(a.ended)
		limit := time.After(sendWaitLimit)
		for _, c := range a.sent {
			select {
			case <-c.done:
			case <-limit:
				t.Errorf("the send %s did not end within ten seconds after its test", c.id)
				return
			}
		}
	})
	return a
}

// blockInject makes the inject request for id wait for release, or for the end
// of the test; every other is submitted.
func (a *atOnce) blockInject(id string) {
	a.holder.set(true, func(got, text string) (wire.Response, error) {
		if got != id {
			return injectSubmitted(got, text)
		}
		a.entered <- got
		answer, ok := sendWaitIn(a.ended, a.release)
		if !ok {
			return wire.Response{}, errors.New("never released")
		}
		return answer(got, text)
	})
}

// call runs one send to alpha in its own goroutine.
func (a *atOnce) call(id, uncertain string) <-chan sendReply {
	a.t.Helper()
	return a.callTo(sendLead{a.target, a.launch}, id, uncertain)
}

// callTo runs one send to lead in its own goroutine. A refusal is answered as
// a receipt whose result names its code and whose reason is its message.
func (a *atOnce) callTo(lead sendLead, id, uncertain string) <-chan sendReply {
	a.t.Helper()
	out := make(chan sendReply, 1)
	raw := json.RawMessage(a.paramsTo(lead.launch, id, uncertain, "hello"))
	done := make(chan struct{})
	a.sent = append(a.sent, sentCall{id, done})
	go func() {
		defer close(done)
		v, fail := a.ops.send(a.ctx, lead.target, raw)
		if fail != nil {
			out <- sendReply{receipt: clientapi.LeadReceipt{Result: "refused " + string(fail.Code), Reason: fail.Message}}
			return
		}
		b, err := json.Marshal(v)
		got, derr := clientapi.DecodeDeskReceipt(b, id)
		var adm struct {
			Admission string `json:"admission"`
		}
		if err != nil || derr != nil || json.Unmarshal(b, &adm) != nil {
			out <- sendReply{receipt: clientapi.LeadReceipt{Result: fmt.Sprintf("unreadable %s", b)}}
			return
		}
		out <- sendReply{got, adm.Admission}
	}()
	return out
}

func (a *atOnce) injects() int { return len(a.holder.calls()) }

// testSendAtOnce holds sends that arrive while another is in progress.
func testSendAtOnce(t *testing.T) {
	done := clientapi.LeadReceipt{Result: resultDone}
	// The same command twice, the second while the first is in the holder's
	// status call: the second waits for the first and gets its receipt.
	t.Run("SameIDWhileInStatus", func(t *testing.T) {
		a := newAtOnce(t)
		inStatus, out := make(chan struct{}), make(chan struct{})
		a.holder.mu.Lock()
		a.holder.inStatus = func() {
			a.holder.mu.Lock()
			a.holder.inStatus = nil
			a.holder.mu.Unlock()
			close(inStatus)
			sendWaitIn(a.ended, out)
		}
		a.holder.mu.Unlock()
		first := a.call("c1", "")
		sendWait(t, inStatus, "the status call")
		second := a.call("c1", "")
		sendQuiet(t, second, "the second send")
		close(out)
		r1, r2 := sendWait(t, first, "the first reply"), sendWait(t, second, "the second reply")
		done.Launch = a.launch
		if r1.receipt != done || r2 != r1 || r1.admission == "" {
			t.Fatalf("replies %+v and %+v", r1, r2)
		}
		if n := a.injects(); n != 2 {
			t.Fatalf("%d inject requests, want 2 (w0 and c1)", n)
		}
	})

	// The same command twice, the second while the first is in the
	// holder's inject call: the second gets the admitted command's pending
	// receipt at once, and a repeat after the first ended its receipt.
	t.Run("SameIDWhileInHolder", func(t *testing.T) {
		a := newAtOnce(t)
		a.blockInject("c1")
		first := a.call("c1", "")
		sendWait(t, a.entered, "the inject request")
		r2 := sendWait(t, a.call("c1", ""), "the second reply")
		if r2.receipt != (clientapi.LeadReceipt{Result: resultUncertain, Reason: "in-progress"}) {
			t.Fatalf("the second reply %+v", r2)
		}
		sendGive(t, a.release, injectSubmitted, "the answer to c1")
		r1 := sendWait(t, first, "the first reply")
		done.Launch = a.launch
		if r1.receipt != done || r2.admission != r1.admission {
			t.Fatalf("replies %+v and %+v", r1, r2)
		}
		if r3 := sendWait(t, a.call("c1", ""), "the repeat"); r3 != r1 {
			t.Fatalf("the repeat %+v, want %+v", r3, r1)
		}
		if n := a.injects(); n != 2 {
			t.Fatalf("%d inject requests, want 2 (w0 and c1)", n)
		}
	})

	// Another send to the same launch while the first is in the holder waits
	// for it, and then sees its result.
	for _, c := range []struct {
		name   string
		answer func(string, string) (wire.Response, error)
		first  clientapi.LeadReceipt
		second clientapi.LeadReceipt
		calls  int
	}{
		{"FirstUncertain", func(string, string) (wire.Response, error) { return wire.Response{}, errors.New("lost") },
			clientapi.LeadReceipt{Result: resultUncertain, Reason: sendUnproven},
			clientapi.LeadReceipt{Result: resultNotDone, Reason: clientapi.SendUnsettled, UncertainID: "d1"}, 2},
		{"FirstDone", injectSubmitted, clientapi.LeadReceipt{Result: resultDone}, clientapi.LeadReceipt{Result: resultDone}, 3},
	} {
		t.Run("OtherIDWhileInHolder"+c.name, func(t *testing.T) {
			a := newAtOnce(t)
			a.blockInject("d1")
			first := a.call("d1", "")
			sendWait(t, a.entered, "the inject request")
			second := a.call("d2", "")
			sendQuiet(t, second, "the second send")
			sendGive(t, a.release, c.answer, "the answer to d1")
			r1, r2 := sendWait(t, first, "the first reply"), sendWait(t, second, "the second reply")
			c.first.Launch, c.second.Launch = a.launch, a.launch
			if r1.receipt != c.first || r2.receipt != c.second {
				t.Fatalf("replies %+v and %+v, want %+v and %+v", r1.receipt, r2.receipt, c.first, c.second)
			}
			if n := a.injects(); n != c.calls {
				t.Fatalf("%d inject requests, want %d", n, c.calls)
			}
		})
	}
}

// testSendEndLetsGo holds that a test which ends with sends still held leaves
// none behind: each is let go and has answered before the stores close. The
// inner test returns in the middle, which stands for a failure there: a return
// and a Fatal run the same cleanups.
func testSendEndLetsGo(t *testing.T) {
	// left is the reply of a send whose test has ended. It is there at once or
	// the send still runs.
	left := func(t *testing.T, ch <-chan sendReply, id string) clientapi.LeadReceipt {
		t.Helper()
		select {
		case r := <-ch:
			return r.receipt
		default:
			t.Fatalf("a send outlived its test: %s", id)
			panic("unreachable")
		}
	}

	// One send waits in the holder, another for the launch's lock.
	t.Run("InHolder", func(t *testing.T) {
		var launch string
		var first, second <-chan sendReply
		if !t.Run("Middle", func(t *testing.T) {
			a := newAtOnce(t)
			launch = a.launch
			a.blockInject("c1")
			first = a.call("c1", "")
			sendWait(t, a.entered, "the inject request")
			second = a.call("c2", "")
			sendQuiet(t, second, "the second send")
		}) {
			return
		}
		// The reason journal-unavailable would say that the journal was closed
		// before the send had its outcome.
		if got, want := left(t, first, "c1"), (clientapi.LeadReceipt{Result: resultUncertain, Reason: sendUnproven, Launch: launch}); got != want {
			t.Errorf("the send in the holder: %+v, want %+v", got, want)
		}
		if got, want := left(t, second, "c2"), (clientapi.LeadReceipt{Result: resultNotDone, Reason: clientapi.SendUnsettled, Launch: launch, UncertainID: "c1"}); got != want {
			t.Errorf("the send that waited for it: %+v, want %+v", got, want)
		}
	})

	// The send waits in the question, and takes a while to end once it is let
	// go: an end that does not wait for it is seen.
	t.Run("InQuestion", func(t *testing.T) {
		var reply <-chan sendReply
		if !t.Run("Middle", func(t *testing.T) {
			a := newAtOnce(t)
			asked, never := make(chan struct{}), make(chan struct{})
			a.setAtStatus(func(string) {
				close(asked)
				sendWaitIn(a.ended, never)
				time.Sleep(500 * time.Millisecond)
			})
			reply = a.call("c1", "")
			sendWait(t, asked, "the question")
		}) {
			return
		}
		// Its result is not judged: the question ran past its bound.
		left(t, reply, "c1")
	})
}

func testSendNotOffered(t *testing.T) {
	f := newSendFixture(t)
	f.openWindow(deskcontrol.OpSend)
	f.holder.set(false, nil)
	before := f.journalBytes()
	for i := range 3 {
		f.refusedBefore(f.send("n"+strconv.Itoa(i), "", "hello"), clientapi.SendRefusedNotOffered)
	}
	if !bytes.Equal(before, f.journalBytes()) || len(f.holder.calls()) != 0 {
		t.Fatal("a send to a lead that is not offered wrote or reached the holder")
	}
	// It spent nothing: six sends still pass once the holder takes messages.
	f.holder.set(true, nil)
	for i := range 6 {
		f.want("y"+strconv.Itoa(i), "", resultDone, "")
	}
}

func testSendPermit(t *testing.T) {
	f := newSendFixture(t)
	f.openWindow(deskcontrol.OpSend)
	f.want("s1", "", resultDone, "")
	f.setPermit(errSendNotPermitted)
	before := f.journalBytes()
	f.refusedBefore(f.send("s2", "", "hello"), clientapi.SendRefusedWaiver)
	if !bytes.Equal(before, f.journalBytes()) || len(f.holder.calls()) != 1 {
		t.Fatal("a send that the waiver does not permit wrote or reached the holder")
	}
	f.setPermit(nil)
	f.want("s3", "", resultDone, "")
}

func testSendRate(t *testing.T) {
	f := newSendFixture(t)
	f.holder.set(true, sendAnswer(wire.InjectOutcomeNotNow, wire.InjectReasonNotReady, wire.InjectWrittenNothing))
	f.openWindow(deskcontrol.OpSend)
	for i := range maxSendsPerMinute {
		f.want("r"+strconv.Itoa(i), "", resultNotDone, clientapi.SendNotReady)
	}
	// The rate is checked before the question: a holder that takes no messages
	// is not asked, and the reason is the rate.
	statuses := func() int {
		f.holder.mu.Lock()
		defer f.holder.mu.Unlock()
		return f.holder.statuses
	}
	f.holder.set(false, nil)
	before, asked := f.commands(), statuses()
	f.refusedBefore(f.send("over", "", "hello"), clientapi.SendRefusedRate)
	if f.commands() != before || len(f.holder.calls()) != maxSendsPerMinute || statuses() != asked {
		t.Fatal("a seventh send in a minute wrote or reached the holder")
	}
	f.holder.set(true, nil)
	f.x.cfg.Clock.(*leadunit.FakeClock).Advance(time.Minute)
	f.want("later", "", resultNotDone, clientapi.SendNotReady)
}

func testSendText(t *testing.T) {
	const marker = "zebra-quartz-marker"
	f := newSendFixture(t)
	f.openWindow(deskcontrol.OpSend)
	var answers [][]byte
	keep := func(r clientapi.Response) {
		b, _ := json.Marshal(r)
		answers = append(answers, b)
	}
	text := "look at " + marker + "\nand " + marker
	keep(f.send("t1", "", text))
	f.holder.set(true, func(string, string) (wire.Response, error) { return wire.Response{}, errors.New("lost") })
	keep(f.send("t2", "", text))
	keep(f.send("t3", "", text))
	keep(f.send("t1", "", text))
	keep(f.send("t1", "", text+"!"))
	keep(f.send("t4", "", "\x01"+marker))
	f.m.desk.CloseFromSeat(f.x.r.owner())
	keep(f.send("t2", "", text))
	q, _ := json.Marshal(clientapi.ReceiptLookup{Op: clientapi.OpLeadSend, Command: clientapi.LeadSend{Version: 1, CommandID: "t2", Launch: f.launch, WindowEpoch: f.epoch, Text: text}.Command()})
	keep(f.ask(clientapi.OpReceiptLookup, string(q)))
	if calls := f.holder.calls(); len(calls) != 2 || !strings.Contains(calls[0].text, marker) {
		t.Fatalf("holder requests %d", len(calls))
	}
	for name, sink := range map[string][]byte{"journal": f.journalBytes(), "log": []byte(f.x.log.String()), "answers": bytes.Join(answers, nil)} {
		if bytes.Contains(sink, []byte(marker)) {
			t.Errorf("the %s holds the text", name)
		}
	}
	if s := fmt.Sprint(clientapi.LeadSend{Text: text}); strings.Contains(s, marker) {
		t.Errorf("a formatted send holds the text: %s", s)
	}
}

func testSendRepeat(t *testing.T) {
	f := newSendFixture(t)
	f.openWindow(deskcontrol.OpSend)
	first := f.send("s1", "", "hello")
	if !first.OK {
		t.Fatalf("lead.send = %+v", first)
	}
	// The same command again gets its receipt and sends nothing.
	if again := f.send("s1", "", "hello"); !again.OK || !bytes.Equal(again.Result, first.Result) {
		t.Fatalf("repeat = %+v", again)
	}
	// Another text under the same ID is another command.
	if conflict := f.send("s1", "", "other"); conflict.OK || conflict.Error == nil || conflict.Error.Code != "command-conflict" {
		t.Fatalf("changed text = %+v", conflict)
	}
	f.m.desk.CloseFromSeat(f.x.r.owner())
	if late := f.send("s1", "", "hello"); !late.OK || !bytes.Equal(late.Result, first.Result) {
		t.Fatalf("after the window closed = %+v", late)
	}
	q, _ := json.Marshal(clientapi.ReceiptLookup{Op: clientapi.OpLeadSend, Command: clientapi.LeadSend{Version: 1, CommandID: "s1", Launch: f.launch, WindowEpoch: f.epoch, Text: "hello"}.Command()})
	if looked := f.ask(clientapi.OpReceiptLookup, string(q)); !looked.OK || !bytes.Equal(looked.Result, first.Result) {
		t.Fatalf("lead.receipt = %+v", looked)
	}
	if n := len(f.holder.calls()); n != 1 {
		t.Fatalf("%d holder requests, want 1", n)
	}
	// With the window closed, a new send is refused before its admission.
	f.refusedBefore(f.send("s2", "", "hello"), clientapi.SendRefusedWindow)
}

func testSendMalformed(t *testing.T) {
	f := newSendFixture(t)
	f.openWindow(deskcontrol.OpSend)
	before := f.commands()
	for _, params := range []string{
		strings.Replace(f.params("m1", "", "hello"), `"hello"`, `"tab\there"`, 1),
		strings.Replace(f.params("m1", "", "hello"), `"hello"`, `"  \n "`, 1),
		strings.Replace(f.params("m1", "", "hello"), `"m1"`, `"Upper"`, 1),
		strings.Replace(f.params("m1", "", "hello"), `}`, `,"extra":1}`, 1),
		f.params("m1", "m1", "hello"),
	} {
		f.forbidden(f.ask(clientapi.OpLeadSend, params))
	}
	if f.commands() != before || len(f.holder.calls()) != 0 {
		t.Fatal("a malformed send wrote or reached the holder")
	}
}

func testSendOffer(t *testing.T) {
	f := newSendFixture(t)
	s, _ := f.status()
	if !slices.Equal(s.OfferedOps, []string{"stop", "start", "send"}) || !s.Offers(clientapi.WindowOpSend) {
		t.Fatalf("offered %v", s.OfferedOps)
	}
	f.holder.set(false, nil)
	if s, fields := f.status(); s.OfferedOps != nil || fields["offered_ops"] != nil {
		t.Fatalf("offered %v to a lead whose holder takes no messages", s.OfferedOps)
	}
	params := strings.Replace(f.windowFixture.params(), `"ops":["stop","start"]`, `"ops":["stop","send"]`, 1)
	if r := f.ask(clientapi.OpWindowRequest, params); r.OK || len(f.seat.pendingIDs()) != 0 {
		t.Fatalf("a window with send for a lead that is not offered: %+v", r)
	}
	f.holder.set(true, nil)
	f.setPermit(errSendNotPermitted)
	if r := f.ask(clientapi.OpWindowRequest, params); r.OK || len(f.seat.pendingIDs()) != 0 {
		t.Fatalf("a window with send that the waiver does not permit: %+v", r)
	}
	f.setPermit(nil)
	r := f.ask(clientapi.OpWindowRequest, params)
	ids := f.seat.pendingIDs()
	if !r.OK || len(ids) != 1 {
		t.Fatalf("window.request = %+v, cards %v", r, ids)
	}
	f.approveWindow(ids[0])
	w := f.m.desk.State(f.x.r.owner()).Window
	if w == nil || !slices.Equal(w.Ops, []deskcontrol.Op{deskcontrol.OpStop, deskcontrol.OpSend}) {
		t.Fatalf("window %+v", w)
	}
	f.epoch = w.Epoch
	hello := f.ask(clientapi.OpHello, `{}`)
	var caps clientapi.ManagedHelloResult
	if !hello.OK || json.Unmarshal(hello.Result, &caps) != nil || !slices.Contains(caps.Capabilities[f.target], clientapi.OpLeadSend) {
		t.Fatalf("hello = %s", hello.Result)
	}
	f.want("s1", "", resultDone, "")
}

func testSendPorts(t *testing.T) {
	f := newSendFixture(t)
	f.openWindow(deskcontrol.OpStop, deskcontrol.OpSend)
	// A card that a send could decide: a start card under the open window,
	// pending on the seat, whose decider counts its calls.
	p := f.x.r.owner()
	var decided atomic.Int64
	decider := func(bool, controlcard.Decision, time.Time) error { decided.Add(1); return nil }
	if _, err := f.seat.svc.RaiseStart(p, f.m.desk.State(p).Conn, f.epoch, cgNonce, cgStartBlock(), decider); err != nil {
		t.Fatal(err)
	}
	cards, events, desk := f.seat.state().Pending, f.seat.cardEvents(), f.m.desk.State(p)
	if len(cards) != 1 || cards[0].Kind != "start" || desk.Window == nil ||
		len(events) == 0 || events[len(events)-1].Kind != CardRaised || events[len(events)-1].Card != cards[0].ID {
		t.Fatalf("no pending card: %v, events %v, desk %+v", cards, events, desk)
	}
	kinds := f.kinds()
	brokerKinds, _ := f.x.broker.counts()
	binds := f.x.home.binds.Load()
	// Every result: done, not-done, uncertain, unsettled and the settling send.
	f.want("p1", "", resultDone, "")
	f.holder.set(true, sendAnswer(wire.InjectOutcomeNotNow, wire.InjectReasonBlocked, wire.InjectWrittenNothing))
	f.want("p2", "", resultNotDone, clientapi.SendBlocked)
	f.holder.set(true, func(string, string) (wire.Response, error) { return wire.Response{}, errors.New("lost") })
	f.want("p3", "", resultUncertain, sendUnproven)
	f.wantUnsettled("p4", "", "p3")
	f.holder.set(true, injectSubmitted)
	f.want("p5", "p3", resultDone, "")
	f.holder.set(false, nil)
	f.refused(f.send("p6", "", "hello"))

	after := f.kinds()
	for kind, n := range after {
		want := kinds[kind]
		switch kind {
		case string(controljournal.KindAdmitted), "admitted send", string(controljournal.KindOutcome):
			want += 5
		}
		if n != want {
			t.Errorf("journal records of kind %q: %d, then %d", kind, kinds[kind], n)
		}
	}
	nowKinds, _ := f.x.broker.counts()
	if !reflect.DeepEqual(brokerKinds, nowKinds) || f.x.home.binds.Load() != binds {
		t.Error("a send reached the launcher or bound a start at the home")
	}
	// The card is still pending and undecided, the seat saw no decision or
	// any other card event, and the window is the one the sends used.
	if got := f.seat.state().Pending; !reflect.DeepEqual(cards, got) {
		t.Errorf("pending cards %v, then %v", cards, got)
	}
	if got := f.seat.cardEvents(); !reflect.DeepEqual(events, got) {
		t.Errorf("card events %v, then %v", events, got)
	}
	if n := decided.Load(); n != 0 {
		t.Errorf("the card's decider ran %d times", n)
	}
	if now := f.m.desk.State(p); now.Window == nil || now.Window.Epoch != desk.Window.Epoch || now.Pending != nil {
		t.Errorf("desk %+v, then %+v", desk, now)
	}
	// The managed build has no intake port: lead intake is the exchange
	// mirror's own command, and this daemon reaches nothing of it.
}

// checkNoSend holds a desk composed without send: a window request that names
// send is refused and raises no card, the desk takes no window with it, the
// window status offers nothing beyond stop and start, no capability lists the
// operation, and lead.send, also as a receipt lookup, is answered as an
// unknown operation is, reaching no holder and writing no command.
func checkNoSend(t *testing.T, f *sendFixture) {
	t.Helper()
	if f.m.sendBuilt {
		t.Fatal("the desk was composed with send")
	}
	params := strings.Replace(f.windowFixture.params(), `"ops":["stop","start"]`, `"ops":["stop","send"]`, 1)
	if r := f.ask(clientapi.OpWindowRequest, params); r.OK || len(f.seat.pendingIDs()) != 0 {
		t.Fatalf("a window request that names send: %+v", r)
	}
	p := f.x.r.owner()
	for _, ops := range [][]deskcontrol.Op{{deskcontrol.OpSend}, {deskcontrol.OpStop, deskcontrol.OpSend}} {
		if _, err := f.m.desk.Request(p, f.m.desk.State(p).Conn, deskcontrol.WindowRequest{Ops: ops, Targets: f.m.targetsOf(p), Nonce: cgNonce}); !errors.Is(err, deskcontrol.ErrBadRequest) {
			t.Fatalf("the desk took a window request for %v: %v", ops, err)
		}
	}
	if s, fields := f.status(); s.OfferedOps != nil || fields["offered_ops"] != nil {
		t.Fatalf("offered %v", s.OfferedOps)
	}
	f.openWindow(deskcontrol.OpStop)
	before := f.commands()
	hello := f.ask(clientapi.OpHello, `{}`)
	if !hello.OK || bytes.Contains(hello.Result, []byte(clientapi.OpLeadSend)) {
		t.Fatalf("hello = %s", hello.Result)
	}
	answer := func(r clientapi.Response) string {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	params = f.params("s1", "", "hello")
	if sent, unknown := answer(f.ask(clientapi.OpLeadSend, params)), answer(f.ask("lead.unknown", params)); sent != unknown {
		t.Fatalf("lead.send is answered %s, an unknown operation %s", sent, unknown)
	}
	q, _ := json.Marshal(clientapi.ReceiptLookup{Op: clientapi.OpLeadSend, Command: clientapi.LeadSend{Version: 1, CommandID: "s1", Launch: f.launch, WindowEpoch: f.epoch, Text: "hello"}.Command()})
	if r := f.ask(clientapi.OpReceiptLookup, string(q)); r.OK {
		t.Fatalf("lead.receipt of a send = %+v", r)
	}
	f.holder.mu.Lock()
	statuses := f.holder.statuses
	f.holder.mu.Unlock()
	if f.commands() != before || len(f.holder.calls()) != 0 || statuses != 0 {
		t.Fatal("a desk without send wrote a command or asked a holder")
	}
	if w := f.m.desk.State(p).Window; w == nil {
		t.Fatal("the unknown operations closed the window")
	}
}

// testSendHolders holds the composed holders of a send: the holder of a
// launch this daemon released, one authenticated exchange each, a status
// request or an inject request with the message ID and the text and no other
// member.
func testSendHolders(t *testing.T) {
	x := vhReleased(t)
	v := newVHView(t, x)
	launch := deskLaunchOf(x.binding.Epoch, x.binding.Intent)
	hs := managedSendHolders{views: v.source}
	ctx := context.Background()
	request := func(seen []*pk4Seen) wire.Request {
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

	for _, takes := range []bool{false, true} {
		fake := x.fake()
		fake.status.TakesMessages = takes
		v.controlNet = pk4NewNet(fake.peer)
		if got := hs.takesMessages(ctx, vrOwner, v.target, launch); got != takes {
			t.Fatalf("takes messages %v, want %v", got, takes)
		}
		if req := request(v.controlNet.wait(t)); !reflect.DeepEqual(req, wire.Request{Op: wire.OpStatus, Epoch: x.binding.Epoch}) {
			t.Fatalf("status request %+v", req)
		}
	}

	fake := x.fake()
	answer := wire.Response{OK: true, Inject: &wire.InjectResult{Outcome: wire.InjectOutcomeSubmitted, Written: wire.InjectWrittenWhole}}
	fake.answer = func(wire.LaunchAuthOffer, wire.LaunchAuthProof) []byte {
		b, err := wire.EncodeResponse(answer)
		if err != nil {
			panic(err)
		}
		return b
	}
	v.controlNet = pk4NewNet(fake.peer)
	text := "[ataniq-msg id=m1 from=ataniq kind=desk]\nhello"
	resp, err := hs.inject(ctx, vrOwner, v.target, launch, "m1", text)
	if err != nil || !reflect.DeepEqual(resp, answer) {
		t.Fatalf("inject = %+v, %v", resp, err)
	}
	if req := request(v.controlNet.wait(t)); !reflect.DeepEqual(req, wire.Request{Op: wire.OpInject, Epoch: x.binding.Epoch, MessageID: "m1", Text: text}) {
		t.Fatalf("inject request %+v", req)
	}

	// Another launch, another principal and an unreleased holder dial
	// nothing.
	opened := len(v.opened)
	other := deskLaunchOf(x.binding.Epoch+1, x.binding.Intent)
	if _, err := hs.inject(ctx, vrOwner, v.target, other, "m2", text); err == nil || hs.takesMessages(ctx, vrOwner, v.target, other) {
		t.Fatal("a send reached the holder of another launch")
	}
	if _, err := hs.inject(ctx, vrOther, v.target, launch, "m2", text); err == nil {
		t.Fatal("a send reached a holder that is not the principal's row")
	}
	if len(v.opened) != opened {
		t.Fatalf("opened %d holder sockets", len(v.opened)-opened)
	}
	unreleased := newVHView(t, vhObserved(t))
	if (managedSendHolders{views: unreleased.source}).takesMessages(ctx, vrOwner, unreleased.target, launch) || len(unreleased.opened) != 0 {
		t.Fatal("a holder that was not released was asked")
	}
}

// deskClient makes the desk's own client (clientapi.OpenDesk) the owner's
// control connection of the composed desk, in place of the fixture's raw one,
// whose window ends with it.
func (f *sendFixture) deskClient() (*clientapi.DeskClient, net.Conn) {
	f.t.Helper()
	f.c.Close()
	return f.deskClientAgain()
}

// sendBy sends "hello" as id through the desk client.
func (f *sendFixture) sendBy(d *clientapi.DeskClient, id string) (clientapi.LeadReceipt, error) {
	return f.sendTextBy(d, id, "hello")
}

// sendTextBy sends text as id through the desk client.
func (f *sendFixture) sendTextBy(d *clientapi.DeskClient, id, text string) (clientapi.LeadReceipt, error) {
	var raw json.RawMessage
	err := d.Call(context.Background(), f.target, clientapi.OpLeadSend,
		clientapi.LeadSend{Version: 1, CommandID: id, Launch: f.launch, WindowEpoch: f.epoch, Text: text}, &raw)
	if err != nil {
		return clientapi.LeadReceipt{}, err
	}
	return clientapi.DecodeDeskReceipt(raw, id)
}

// TestManagedSendRefusedDeskClient holds, through the desk's own client
// against the daemon's handler, that every send refused before its admission
// is the typed refusal with its reason, which admits and writes nothing and
// leaves the connection and the window, and that an admitted send whose
// answer is lost is still one whose outcome the desk does not know.
func TestManagedSendRefusedDeskClient(t *testing.T) {
	// refusedFor sends id and holds the refusal: its reason, and nothing
	// admitted, written or sent.
	refusedFor := func(t *testing.T, f *sendFixture, d *clientapi.DeskClient, id, reason string) {
		t.Helper()
		before, calls := f.journalBytes(), len(f.holder.calls())
		_, err := f.sendBy(d, id)
		got, refused := clientapi.SendRefusalReason(err)
		var typed *clientapi.Error
		if !refused || got != reason || !errors.As(err, &typed) || errors.Is(err, clientapi.ErrBadResponse) {
			t.Fatalf("send %s: %v, want the refusal %q", id, err, reason)
		}
		if !bytes.Equal(before, f.journalBytes()) || len(f.holder.calls()) != calls {
			t.Fatalf("send %s: the refusal wrote to the journal or reached the holder", id)
		}
		if strings.Contains(err.Error(), "hello") {
			t.Fatalf("send %s: the error holds the text: %v", id, err)
		}
	}
	// open is the desk client with a window that allows send.
	open := func(t *testing.T) (*sendFixture, *clientapi.DeskClient) {
		f := newSendFixture(t)
		d, _ := f.deskClient()
		f.openWindow(deskcontrol.OpStop, deskcontrol.OpSend)
		return f, d
	}
	// unknown holds the answer the desk reads as an outcome unknown: the
	// client's ErrBadResponse that names the command, never a refusal.
	unknown := func(t *testing.T, err error, id string) {
		t.Helper()
		var typed *clientapi.Error
		_, refused := clientapi.SendRefusalReason(err)
		if refused || errors.As(err, &typed) || !errors.Is(err, clientapi.ErrBadResponse) || !strings.Contains(err.Error(), "Outcome unknown for command "+id) {
			t.Fatalf("send %s: %v, want an outcome unknown", id, err)
		}
		if strings.Contains(err.Error(), "hello") || strings.Contains(err.Error(), "another text") {
			t.Fatalf("send %s: the error holds the text: %v", id, err)
		}
	}
	// sendsAgain holds that the connection and the window went on: the next
	// send with a new command ID is done.
	sendsAgain := func(t *testing.T, f *sendFixture, d *clientapi.DeskClient, id string) {
		t.Helper()
		if got, err := f.sendBy(d, id); err != nil || got.Result != resultDone {
			t.Fatalf("send %s after the refusal: %+v, %v", id, got, err)
		}
	}

	t.Run("Waiver", func(t *testing.T) {
		f, d := open(t)
		f.setPermit(errSendNotPermitted)
		refusedFor(t, f, d, "w1", clientapi.SendRefusedWaiver)
		f.setPermit(nil)
		sendsAgain(t, f, d, "w2")
	})
	t.Run("SeventhInAMinute", func(t *testing.T) {
		f, d := open(t)
		for i := range maxSendsPerMinute {
			if got, err := f.sendBy(d, "r"+strconv.Itoa(i)); err != nil || got.Result != resultDone {
				t.Fatalf("send %d: %+v, %v", i, got, err)
			}
		}
		refusedFor(t, f, d, "r6", clientapi.SendRefusedRate)
		f.x.cfg.Clock.(*leadunit.FakeClock).Advance(time.Minute)
		sendsAgain(t, f, d, "r7")
	})
	t.Run("NotOffered", func(t *testing.T) {
		f, d := open(t)
		f.holder.set(false, nil)
		refusedFor(t, f, d, "n1", clientapi.SendRefusedNotOffered)
		f.holder.set(true, nil)
		sendsAgain(t, f, d, "n2")
	})
	t.Run("NoHomeSession", func(t *testing.T) {
		f, d := open(t)
		f.m.home.Close()
		refusedFor(t, f, d, "h1", clientapi.SendRefusedNoSession)
	})
	t.Run("WindowClosed", func(t *testing.T) {
		f, d := open(t)
		f.m.desk.CloseFromSeat(f.x.r.owner())
		refusedFor(t, f, d, "c1", clientapi.SendRefusedWindow)
		f.openWindow(deskcontrol.OpSend)
		sendsAgain(t, f, d, "c2")
	})
	t.Run("WindowExpired", func(t *testing.T) {
		f, d := open(t)
		f.x.cfg.Clock.(*leadunit.FakeClock).Advance(24 * time.Hour)
		if f.m.desk.State(f.x.r.owner()).Window != nil {
			t.Fatal("the window did not expire")
		}
		refusedFor(t, f, d, "e1", clientapi.SendRefusedWindow)
	})
	t.Run("WindowWithoutSend", func(t *testing.T) {
		f, d := open(t)
		f.m.desk.CloseFromSeat(f.x.r.owner())
		f.openWindow(deskcontrol.OpStop)
		refusedFor(t, f, d, "o1", clientapi.SendRefusedWindow)
	})
	t.Run("LeadEndedAfterTheStatus", func(t *testing.T) {
		// The daemon's own holders: the status offered send, and then the
		// lead ended, its holder's registry entry closed and its socket gone.
		x := newSBRig(t)
		d, _ := x.deskClient()
		x.openWindow(deskcontrol.OpSend)
		x.set(sbTakes)
		if s, _ := x.sbStatusOn(d); !s.Offers(clientapi.WindowOpSend) {
			t.Fatalf("the status offered %v", s.OfferedOps)
		}
		x.endLead()
		x.set(sbMissing)
		refusedFor(t, x.sendFixture, d, "l1", clientapi.SendRefusedNotOffered)
	})
	t.Run("LostAnswerAfterAdmission", func(t *testing.T) {
		f := newSendFixture(t)
		var withhold atomic.Bool
		d := f.deskClientWithheld(&withhold)
		f.openWindow(deskcontrol.OpSend)
		// The answer is withheld: the principal check after the handler
		// fails while the holder takes the message.
		f.holder.set(true, func(id, text string) (wire.Response, error) {
			withhold.Store(true)
			return injectSubmitted(id, text)
		})
		_, err := f.sendBy(d, "x1")
		unknown(t, err, "x1")
		if c := f.command("x1"); c.Op != controljournal.OpSend || c.State != controljournal.StateDone {
			t.Fatalf("journal %+v", c)
		}
	})
	t.Run("JournalFailsAtTheAdmission", func(t *testing.T) {
		f, d := open(t)
		j := f.m.journal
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
		before := f.journalBytes()
		_, err := f.sendBy(d, "j1")
		unknown(t, err, "j1")
		if !bytes.Equal(before, f.journalBytes()) || len(f.holder.calls()) != 0 || j.Available() {
			t.Fatal("the failed admission wrote, reached the holder or left the journal usable")
		}
		// The same ID again, and a new one, while the journal stays unusable:
		// the daemon cannot say that they were not admitted.
		_, err = f.sendBy(d, "j1")
		unknown(t, err, "j1")
		f.m.desk.CloseFromSeat(f.x.r.owner())
		_, err = f.sendBy(d, "j1")
		unknown(t, err, "j1")
		_, err = f.sendBy(d, "j2")
		unknown(t, err, "j2")
		if len(f.holder.calls()) != 0 {
			t.Fatal("a send reached the holder")
		}
	})
	t.Run("BreakGlass", func(t *testing.T) {
		f := newSendFixture(t)
		d, _ := f.deskClient()
		p := f.x.r.owner()
		_, err := f.m.desk.BreakGlass(deskcontrol.BreakGlassRequest{Principal: p, ConnHash: deskcontrol.HashConn(f.m.desk.State(p).Conn),
			Targets: []deskcontrol.Target{deskcontrol.Target(f.target)}, Ops: []deskcontrol.Op{deskcontrol.OpStop}, Duration: time.Minute},
			func(deskcontrol.Window) error { return nil })
		if w := f.m.desk.State(p).Window; err != nil || w == nil || !w.BreakGlass {
			t.Fatalf("no break-glass window: %v", err)
		}
		before := f.journalBytes()
		_, err = f.sendBy(d, "b1")
		unknown(t, err, "b1")
		if !bytes.Equal(before, f.journalBytes()) || len(f.holder.calls()) != 0 {
			t.Fatal("the send under break-glass wrote to the journal or reached the holder")
		}
	})
	t.Run("WindowEndsWhileTheHolderIsAsked", func(t *testing.T) {
		// The window offered send at the capability check and ended while
		// the handler asked the holder: the refusal keeps its reason.
		for _, tc := range []struct {
			takes  bool
			reason string
		}{{false, clientapi.SendRefusedNotOffered}, {true, clientapi.SendRefusedWindow}} {
			f, d := open(t)
			f.holder.set(tc.takes, nil)
			f.holder.inStatus = func() {
				f.holder.inStatus = nil
				f.m.desk.CloseFromSeat(f.x.r.owner())
			}
			// The window's close is journaled; no command is.
			commands := f.commands()
			_, err := f.sendBy(d, "q1")
			var typed *clientapi.Error
			if got, refused := clientapi.SendRefusalReason(err); !refused || got != tc.reason || !errors.As(err, &typed) {
				t.Fatalf("q1: %v, want the refusal %q", err, tc.reason)
			}
			if f.commands() != commands || len(f.holder.calls()) != 0 {
				t.Fatal("q1 was admitted or reached the holder")
			}
			if f.m.desk.State(f.x.r.owner()).Window != nil {
				t.Fatal("the window did not end")
			}
		}
	})
	t.Run("ReusedCommandID", func(t *testing.T) {
		f, d := open(t)
		if got, err := f.sendTextBy(d, "s1", "hello"); err != nil || got.Result != resultDone {
			t.Fatalf("s1: %+v, %v", got, err)
		}
		f.m.desk.CloseFromSeat(f.x.r.owner())
		// Without a window the send goes to the journal's answer: the same
		// send gets its receipt, the same ID with another text is not told
		// "not sent", and an ID the journal does not know is.
		if got, err := f.sendTextBy(d, "s1", "hello"); err != nil || got.Result != resultDone {
			t.Fatalf("s1 again: %+v, %v", got, err)
		}
		_, err := f.sendTextBy(d, "s1", "another text")
		unknown(t, err, "s1")
		refusedFor(t, f, d, "s2", clientapi.SendRefusedWindow)
		if n := len(f.holder.calls()); n != 1 {
			t.Fatalf("%d holder requests, want 1", n)
		}
	})
	t.Run("SendInTheHandler", func(t *testing.T) {
		f, d := open(t)
		sendsAgain(t, f, d, "a1")
		ctx := f.holder.ctx
		f.m.desk.CloseFromSeat(f.x.r.owner())
		ops := f.x.desk.h.(*deskOperations)
		// A send of b1 is in the handler (on a connection that ended, say):
		// a request for b1 that RefuseSend gets is not told "not sent".
		leave := f.sends().enter(f.x.r.owner(), "b1")
		if got := ops.RefuseSend(ctx, f.target, json.RawMessage(f.params("b1", "", "hello"))); got != nil {
			t.Fatalf("a send in the handler was refused: %+v", got)
		}
		if got := ops.RefuseSend(ctx, f.target, json.RawMessage(f.params("b2", "", "hello"))); got == nil || got.Message != clientapi.SendRefusedWindow {
			t.Fatalf("another command ID: %+v", got)
		}
		leave()
		if got := ops.RefuseSend(ctx, f.target, json.RawMessage(f.params("b1", "", "hello"))); got == nil || got.Message != clientapi.SendRefusedWindow {
			t.Fatalf("b1 once it left the handler: %+v", got)
		}
	})
}

// deskClientAgain opens a desk client once the last control connection ended.
func (f *sendFixture) deskClientAgain() (*clientapi.DeskClient, net.Conn) {
	f.t.Helper()
	return f.deskClientOn(f.x.desk.srv)
}

// deskClientWithheld closes the fixture's connection and opens a desk client
// over a server of the daemon's own handler and desk whose principal check
// fails once withhold is set: an answer the handler gives after that is
// withheld, as after a withdrawn enrolment, and the desk gets forbidden.
func (f *sendFixture) deskClientWithheld(withhold *atomic.Bool) *clientapi.DeskClient {
	f.t.Helper()
	f.c.Close()
	srv := clientapi.NewManagedServer(f.x.desk.h, clientapi.ManagedOptions{
		ResolvePrincipal: func(_ context.Context, c net.Conn) (clientapi.Principal, error) {
			if withhold.Load() {
				return clientapi.Principal{}, errors.New("the enrolment was withdrawn")
			}
			return c.(mrConn).p, nil
		},
		Gate: f.m.desk, OnClose: f.m.desk.OnClose, LivenessInterval: time.Hour,
	})
	d, _ := f.deskClientOn(srv)
	return d
}

// deskClientOn opens a desk client served by srv once the last control
// connection ended.
func (f *sendFixture) deskClientOn(server *clientapi.ManagedServer) (*clientapi.DeskClient, net.Conn) {
	f.t.Helper()
	p := f.x.r.owner()
	for deadline := time.Now().Add(10 * time.Second); f.m.desk.State(p).HasConn; {
		if time.Now().After(deadline) {
			f.t.Fatal("the last control connection did not end")
		}
		time.Sleep(time.Millisecond)
	}
	conn, cli := net.Pipe()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		server.ServeConn(context.Background(), mrConn{conn, p})
	}()
	d, err := clientapi.OpenDesk(cli)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { d.Close(); <-ended })
	return d, cli
}

// testSendImports holds what the send file may reach: the imports of the
// stop's file and of the view's holders, and nothing that decides cards,
// starts a lead, enrols a key or takes in a lead's work.
func testSendImports(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "managed_send_linux.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		got = append(got, p)
	}
	want := []string{
		"context", "encoding/json", "errors", "io", "strings", "sync", "time",
		"ataniq/internal/clientapi", "ataniq/internal/controljournal", "ataniq/internal/deskcontrol",
		"ataniq/internal/leadholder/wire", "ataniq/internal/leadregistry", "ataniq/internal/leadrole", "ataniq/internal/unitid",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("imports %v, want %v", got, want)
	}
}
