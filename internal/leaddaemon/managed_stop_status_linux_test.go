package leaddaemon

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
)

func TestRootStopStatusChecksGrant(t *testing.T) {
	now := time.Unix(123456, 0)
	h := deskOperations{replyTime: replyClock(func() time.Time { return now })}
	p := clientapi.Principal{Issuer: "test-home", ClientID: "desk:owner"}
	conn := clientapi.ConnID{1}
	row := clientapi.DirectoryRow{Target: "lead", Launch: &clientapi.DirectoryLaunch{Epoch: 7, Intent: strings.Repeat("a", 32)}}
	w := deskcontrol.Window{
		BreakGlass: true, Principal: p, Conn: conn, Epoch: 4, Ops: []deskcontrol.Op{deskcontrol.OpStop},
		Targets:      []deskcontrol.TargetRef{{Target: "lead", Launch: rowLaunch(row)}},
		IdleDeadline: now.Add(time.Minute), AbsoluteDeadline: now.Add(2 * time.Minute),
	}
	st := deskcontrol.State{HasConn: true, Conn: conn, Window: &w}
	s, ok := h.rootStopStatus(st, p, conn, row)
	if !ok || s.Target != row.Target || s.Launch != row.Launch.ID() || s.Epoch != w.Epoch ||
		!s.ExpiresAt.Equal(w.IdleDeadline) || s.Coordinators != nil {
		t.Fatalf("status = %+v, %v", s, ok)
	}
	for name, change := range map[string]func(*deskcontrol.State, *clientapi.DirectoryRow){
		"no parent":              func(s *deskcontrol.State, _ *clientapi.DirectoryRow) { s.HasConn = false },
		"other parent":           func(s *deskcontrol.State, _ *clientapi.DirectoryRow) { s.Conn[0]++ },
		"locked":                 func(s *deskcontrol.State, _ *clientapi.DirectoryRow) { s.Locked = true },
		"closed":                 func(s *deskcontrol.State, _ *clientapi.DirectoryRow) { s.Window = nil },
		"other principal":        func(s *deskcontrol.State, _ *clientapi.DirectoryRow) { s.Window.Principal.ClientID = "desk:other" },
		"other grant connection": func(s *deskcontrol.State, _ *clientapi.DirectoryRow) { s.Window.Conn[0]++ },
		"seat":                   func(s *deskcontrol.State, _ *clientapi.DirectoryRow) { s.Window.BreakGlass = false },
		"request":                func(s *deskcontrol.State, _ *clientapi.DirectoryRow) { s.Window.Request = "seat" },
		"no epoch":               func(s *deskcontrol.State, _ *clientapi.DirectoryRow) { s.Window.Epoch = 0 },
		"no Stop": func(s *deskcontrol.State, _ *clientapi.DirectoryRow) {
			s.Window.Ops = []deskcontrol.Op{deskcontrol.OpSend}
		},
		"idle":           func(s *deskcontrol.State, _ *clientapi.DirectoryRow) { s.Window.IdleDeadline = now },
		"absolute":       func(s *deskcontrol.State, _ *clientapi.DirectoryRow) { s.Window.AbsoluteDeadline = now },
		"other target":   func(_ *deskcontrol.State, r *clientapi.DirectoryRow) { r.Target = "other" },
		"missing launch": func(_ *deskcontrol.State, r *clientapi.DirectoryRow) { r.Launch = nil },
		"changed intent": func(_ *deskcontrol.State, r *clientapi.DirectoryRow) {
			r.Launch = &clientapi.DirectoryLaunch{Epoch: 7, Intent: strings.Repeat("b", 32)}
		},
	} {
		state, window, current := st, w, row
		state.Window = &window
		change(&state, &current)
		if _, ok := h.rootStopStatus(state, p, conn, current); ok {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestRootStopStatusParent(t *testing.T) {
	x, m, peer := stopFixture(t, false)
	hello := func() []string {
		r := mrAsk(t, peer.c, peer.br, "", clientapi.OpHello)
		var h clientapi.ManagedHelloResult
		if !r.OK || json.Unmarshal(r.Result, &h) != nil {
			t.Fatal(r)
		}
		return h.Capabilities[peer.target]
	}
	const op = clientapi.OpWindowStopStatus
	params := fmt.Sprintf(`{"v":1,"launch":%q}`, peer.launch)
	if slices.Contains(hello(), op) || peer.ask(op, params).OK {
		t.Fatal("stop status without root window")
	}
	if m.admin == nil {
		t.Fatal("missing fixture admin")
	}
	opened, err := m.admin.open(AdminOpenParams{
		Conn: deskcontrol.HashConn(m.desk.State(x.r.owner()).Conn)[:16], Targets: []string{peer.target},
		Ops: []string{"stop"}, Minutes: 5, Reason: "fixture emergency",
	})
	if err != nil {
		t.Fatal(err)
	}
	ops := hello()
	if !slices.Contains(ops, op) || !slices.Contains(ops, clientapi.OpLeadStop) || !slices.Contains(ops, clientapi.OpBrakeStop) {
		t.Fatal(ops)
	}
	for _, denied := range []string{clientapi.OpWindowStatus, clientapi.OpStartRequest, clientapi.OpLeadStart, clientapi.OpWindowRequest} {
		if slices.Contains(ops, denied) || peer.ask(denied, params).OK {
			t.Errorf("offered or served %s", denied)
		}
	}
	for _, bad := range []string{`{"v":1,"launch":""}`, strings.Replace(params, "}", `,"v":1}`, 1),
		fmt.Sprintf(`{"v":1,"launch":"launch/999/%s"}`, strings.Repeat("b", 32))} {
		if peer.ask(op, bad).OK {
			t.Errorf("accepted %s", bad)
		}
	}
	r := peer.ask(op, params)
	s, err := clientapi.DecodeDeskStopStatus(r.Result, peer.target, peer.launch)
	if !r.OK || err != nil || s.Epoch != uint64(opened.WindowEpoch) || s.Coordinators == nil || *s.Coordinators != 0 {
		t.Fatalf("status = %+v, %v", r, err)
	}
	cmd := peer.stopParams("root-stop", s.Epoch)
	expectStop(t, peer.ask(clientapi.OpLeadStop, cmd))
	m.desk.CloseFromSeat(x.r.owner())
	if slices.Contains(hello(), op) || peer.ask(op, params).OK {
		t.Fatal("stop status after close")
	}
	expectStop(t, peer.ask(clientapi.OpReceiptLookup, `{"op":"lead.stop","command":`+cmd+`}`))
}
