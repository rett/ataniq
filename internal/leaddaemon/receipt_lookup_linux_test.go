package leaddaemon

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
)

func lookupParams(t *testing.T, op string, cmd clientapi.LeadCommand) string {
	t.Helper()
	raw, err := json.Marshal(clientapi.ReceiptLookup{Op: op, Command: cmd})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestLostReplyAfterAdmission(t *testing.T) {
	// The fake home is down. Only in-memory pipes carry desk and launcher traffic.
	x, m, p := stopFixture(t, true)
	owner := x.r.owner()
	cmd := clientapi.LeadCommand{Version: 1, CommandID: "lost", Launch: p.launch}
	q := lookupParams(t, clientapi.OpBrakeStop, cmd)
	// The brake is offered. Looking up a fresh ID must not spend it.
	if r := p.ask(clientapi.OpReceiptLookup, q); r.OK || r.Error == nil || r.Error.Code != clientapi.CodeForbidden {
		t.Fatalf("missing command: %+v", r)
	}
	if _, ok := m.journal.Lookup(controljournal.Principal(owner), cmd.CommandID); ok {
		t.Fatal("lookup admitted a command")
	}
	if _, err := fmt.Fprintf(p.c, `{"protocol":"ataniq.client/2","request_id":"r","target":%q,"op":"lead.brake-stop","params":%s}`+"\n",
		p.target, p.stopParams(cmd.CommandID, 0)); err != nil {
		t.Fatal(err)
	}
	// Leave the response unread until the journal records the effect.
	cgEventually(t, "completed brake", func() bool {
		c, ok := m.journal.Lookup(controljournal.Principal(owner), cmd.CommandID)
		return ok && c.State == controljournal.StateDone
	})
	p.c.Close()
	cgEventually(t, "parent closed", func() bool { return !m.desk.State(owner).HasConn })
	before, asked := x.broker.counts()
	if len(asked) != 1 {
		t.Fatalf("launcher queries for the single requested dispatch: %v", asked)
	}
	p = openOpsPeer(t, x, owner)
	for range 2 {
		r := p.ask(clientapi.OpReceiptLookup, q)
		expectStop(t, r)
		got, err := clientapi.DecodeDeskReceipt(r.Result, cmd.CommandID)
		if err != nil || got.Launch != cmd.Launch {
			t.Fatalf("wrong recovered receipt: %+v, %v", got, err)
		}
	}
	if after, _ := x.broker.counts(); !maps.Equal(before, after) || m.desk.State(owner).Window != nil {
		t.Fatal("lookup reached the launcher or restored a window")
	}
}

func TestReceiptLookupBinding(t *testing.T) {
	x, m, p := stopFixture(t, true)
	owner := x.r.owner()
	cmd := clientapi.LeadCommand{Version: 1, CommandID: "start", Launch: p.launch, WindowEpoch: 7, Card: "cc-" + strings.Repeat("a", 32)}
	req := commandAdmission(cmd, p.target, deskcontrol.OpStart)
	if err := m.journal.AppendAdmitted(deskcontrol.AdmittedRecord{
		Principal: owner, Seq: 1, AdmissionID: strings.Repeat("a", 32), CommandID: cmd.CommandID,
		ConnHash: deskcontrol.HashConn(m.desk.State(owner).Conn), Epoch: req.Epoch, Target: req.Ref.Target,
		Launch: req.Ref.Launch, Op: req.Op, PayloadDigest: req.PayloadDigest,
	}); err != nil {
		t.Fatal(err)
	}
	q := lookupParams(t, clientapi.OpLeadStart, cmd)
	r := p.ask(clientapi.OpReceiptLookup, q)
	got, err := clientapi.DecodeDeskReceipt(r.Result, cmd.CommandID)
	if err != nil || got.Result != "uncertain" || got.Reason != "receipt-pending" {
		t.Fatalf("pending receipt: %+v, %v", got, err)
	}

	other := owner
	other.ClientID = "desk:other"
	peer := openOpsPeer(t, x, other)
	refused := func(p opsPeer, params string) {
		t.Helper()
		if r := p.ask(clientapi.OpReceiptLookup, params); r.OK || r.Error == nil || r.Error.Code != clientapi.CodeForbidden || len(r.Result) != 0 {
			t.Fatalf("lookup disclosed a receipt: %+v", r)
		}
	}
	refused(peer, q)
	info, err := m.desk.Request(owner, m.desk.State(owner).Conn, deskcontrol.WindowRequest{
		Ops: []deskcontrol.Op{deskcontrol.OpStop}, Targets: m.targetsOf(owner), Nonce: cgNonce,
	})
	if err != nil {
		t.Fatal(err)
	}
	win, err := m.desk.DecideVerified(info.ID, true, fixtureDecision)
	if err != nil || win.Window == nil {
		t.Fatal("window", err)
	}
	wrong := p
	wrong.target = string(x.r.target("beta"))
	refused(wrong, q)
	for _, change := range []func(*clientapi.LeadCommand){
		func(c *clientapi.LeadCommand) { c.CommandID = "another" },
		func(c *clientapi.LeadCommand) { c.WindowEpoch++ },
		func(c *clientapi.LeadCommand) { c.Launch = "" },
		func(c *clientapi.LeadCommand) { c.Card = "cc-" + strings.Repeat("b", 32) },
	} {
		bad := cmd
		change(&bad)
		refused(p, lookupParams(t, clientapi.OpLeadStart, bad))
	}
	stop := cmd
	stop.Card = ""
	refused(p, lookupParams(t, clientapi.OpLeadStop, stop))
	refused(p, "{}")
	if !reflect.DeepEqual(m.desk.State(owner).Window, win.Window) {
		t.Fatal("lookup refusals changed the window")
	}
	if err := m.journal.Outcome(controljournal.Outcome{Issuer: owner.Issuer, ClientID: owner.ClientID,
		CommandID: cmd.CommandID, Result: "not-done", Reason: "launch-changed"}); err != nil {
		t.Fatal(err)
	}
	r = p.ask(clientapi.OpReceiptLookup, q)
	if got, err := clientapi.DecodeDeskReceipt(r.Result, cmd.CommandID); err != nil || got.Result != "not-done" {
		t.Fatalf("settled receipt: %+v, %v", got, err)
	}
}
