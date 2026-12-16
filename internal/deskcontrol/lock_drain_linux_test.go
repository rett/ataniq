package deskcontrol

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/viewwire"
)

func init() {
	n4("LockClosesViews", testLockClosesViews)
	n4("LockMidStartAbandoned", testLockMidStartAbandoned)
}

func testLockClosesViews(t *testing.T) {
	var m *clientapi.ManagedServer
	r := newRig(t, func(cfg *Config) {
		cfg.EndConn = func(_ Principal, id ConnID) { m.End(id) }
	})
	m = clientapi.NewManagedServer(serverHandler{}, clientapi.ManagedOptions{
		ResolvePrincipal: func(_ context.Context, c net.Conn) (Principal, error) { return c.(principalConn).p, nil },
		Gate:             r.d, OnClose: r.d.OnClose, WriteTimeout: time.Second,
		ServeView: func(ctx context.Context, v *clientapi.ViewStream) {
			<-ctx.Done()
			var enc viewwire.Encoder
			line, err := enc.End(viewwire.EndClosing)
			if err == nil {
				_ = v.Send(line)
			}
			v.Close()
		},
	})
	parent := serve(t, m, deskP)
	if !parent.ask(t, `{"protocol":"ataniq.client/2","request_id":"p","frame":"open","kind":"control"}`).OK {
		t.Fatal("control refused")
	}
	conn := r.d.State(deskP).Conn
	var views []*peer
	for _, target := range []Target{"a", "b", "slow"} {
		r.rows.set(deskP, target, "L1")
		token, err := r.d.IssueView(deskP, conn, ref(target, "L1"))
		if err != nil {
			t.Fatal(err)
		}
		v := serve(t, m, deskP)
		if !v.ask(t, `{"protocol":"ataniq.client/2","request_id":"v","frame":"open","kind":"view-stream","token":"`+token+`"}`).OK {
			t.Fatal("view refused")
		}
		views = append(views, v)
	}
	locked := make(chan error, 1)
	go func() { locked <- r.d.LockFromConsole(deskP, conn) }()
	// The third peer never reads. It must not hold the other two open.
	for _, v := range views[:2] {
		_, err := viewwire.NewReader(v.br).Next()
		var end *viewwire.EndError
		if !errors.As(err, &end) || end.Reason != viewwire.EndClosing {
			t.Fatalf("view ended with %v, want closing", err)
		}
		if _, err := v.br.ReadByte(); err != io.EOF {
			t.Fatalf("after closing: %v, want EOF", err)
		}
	}
	if err := <-locked; err != nil || !parent.waitEnded(time.Second) {
		t.Fatalf("control did not end on lock: %v", err)
	}
	if _, err := views[2].br.ReadByte(); err != io.EOF {
		t.Fatalf("stalled view after lock: %v, want EOF", err)
	}
}

// The bind reply arrives while a view is ending. Recheck (b) must already
// see the lock, even though the control transport is still live for receipts.
func testLockMidStartAbandoned(t *testing.T) {
	viewEnding := make(chan struct{})
	release := make(chan struct{})
	locked := make(chan error, 1)
	var parent, view ConnID
	parentEnded := make(chan struct{})
	r := newRig(t, func(cfg *Config) {
		cfg.EndConn = func(_ Principal, id ConnID) {
			switch id {
			case parent:
				close(parentEnded)
			case view:
				close(viewEnding)
				<-release
			}
		}
	})
	parent = r.connect(deskP)
	w := r.window(deskP, parent, ref("a", "L1"))
	token, err := r.d.IssueView(deskP, parent, ref("a", "L1"))
	wantErr(t, err, nil)
	view = ConnID{0xfa}
	_, err = r.d.resolveView(deskP, view, token)
	wantErr(t, err, nil)
	req := areq("start-1", w.Epoch, ref("a", "L1"), OpStart)
	adm := r.admitOK(deskP, parent, req)
	wantErr(t, r.d.RecheckStart(adm), nil) // (a), before bind
	go func() { locked <- r.d.LockFromSeat(deskP) }()
	defer func() {
		close(release)
		if err := <-locked; err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-viewEnding:
	case <-time.After(time.Second * 5):
		t.Fatal("the lock did not reach the view")
	}
	if got := reasonOf(t, r.d.RecheckStart(adm)); got != RecheckLocked {
		t.Fatalf("after bind: %q, want desk-locked", got)
	}
	wantErr(t, r.d.StartRebind(adm.Authorization, "L2"), ErrNoWindow)
	again, err := r.d.Admit(deskP, parent, req)
	wantErr(t, err, ErrAlreadyAdmitted)
	if again.Record.AdmissionID != adm.Record.AdmissionID || len(r.log.records()) != 1 {
		t.Fatal("the abandoned start lost its admission")
	}
	select {
	case <-parentEnded:
		t.Fatal("control transport ended before the lock finished closing its view")
	default:
	}
}
