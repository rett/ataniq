//go:build linux

package clientapi

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// endDesk is a server with the gate and resolver fakes of TestN4, for the
// tests of ManagedServer.End.
type endDesk struct {
	gate *fakeGate
	logs *closeLog
	m    *ManagedServer
	view chan *ViewStream
}

func newEndDesk(t *testing.T, p Principal) *endDesk {
	t.Helper()
	return newEndDeskHook(t, p, nil)
}

// hookGate is the fake gate with a hook around its OpenControl: the hook is
// given the embedded call and decides when to make it.
type hookGate struct {
	*fakeGate
	hook func(id ConnID, open func() error) error
}

func (g hookGate) OpenControl(ctx context.Context, p Principal, id ConnID) error {
	open := func() error { return g.fakeGate.OpenControl(ctx, p, id) }
	if g.hook == nil {
		return open()
	}
	return g.hook(id, open)
}

// newEndDeskHook is newEndDesk with hook around the gate's OpenControl.
func newEndDeskHook(t *testing.T, p Principal, hook func(id ConnID, open func() error) error) *endDesk {
	t.Helper()
	h := &n4Handler{}
	h.setOps(p, "a", "conversation.read")
	d := &endDesk{gate: &fakeGate{}, logs: &closeLog{}, view: make(chan *ViewStream, 8)}
	d.m = NewManagedServer(h, ManagedOptions{
		ResolvePrincipal: resolveByConn, Gate: hookGate{d.gate, hook}, LivenessInterval: time.Hour,
		OnClose: func(p Principal, id ConnID, kind string, r CloseReason) {
			d.gate.closed(p, id)
			d.logs.add(p, id, kind, r)
		},
		ServeView: func(ctx context.Context, v *ViewStream) {
			d.view <- v
			<-ctx.Done()
		},
	})
	return d
}

// open serves a stream of p and sends its open frame; it fails the test unless
// the stream opened.
func (d *endDesk) open(t *testing.T, p Principal, line string) *deskPeer {
	t.Helper()
	peer := serveDeskAs(t, context.Background(), d.m, p)
	r := peer.ask(line)
	var got OpenResult
	if !r.OK || json.Unmarshal(r.Result, &got) != nil {
		t.Fatalf("open %s = %+v", line, r)
	}
	return peer
}

// control opens a control stream of p and returns it with its ID.
func (d *endDesk) control(t *testing.T, p Principal) (*deskPeer, ConnID) {
	t.Helper()
	peer := d.open(t, p, openControl)
	opened := d.gate.opened()
	return peer, opened[len(opened)-1].id
}

// viewOf opens a view stream of p under the control stream parent and returns
// it with its ID.
func (d *endDesk) viewOf(t *testing.T, p Principal, parent ConnID, token string) (*deskPeer, ConnID) {
	t.Helper()
	d.gate.grant(token, ViewGrant{Parent: parent, Target: "a", Launch: "L1"})
	peer := d.open(t, p, openView(token))
	select {
	case v := <-d.view:
		return peer, v.ID()
	case <-time.After(10 * time.Second):
		t.Fatal("the view stream was not served")
		return nil, ConnID{}
	}
}

func wantEnded(t *testing.T, peers ...*deskPeer) {
	t.Helper()
	for i, p := range peers {
		if !p.waitClosed(10*time.Second) || !p.waitEnded(10*time.Second) {
			t.Fatalf("stream %d did not end", i)
		}
	}
}

func TestBoundDeskViewGrant(t *testing.T) {
	p := Principal{Issuer: "home", ClientID: "desk:owner"}
	d := newEndDesk(t, p)
	_, parent := d.control(t, p)
	grant := ViewGrant{Parent: parent, Target: "lead"}
	d.gate.grant("empty", grant)
	peer := serveDeskAs(t, t.Context(), d.m, p)
	if r := peer.ask(openView("empty")); r.OK || r.Error == nil || r.Error.Code != CodeForbidden {
		t.Fatal("accepted a grant without a launch")
	}
	wantEnded(t, peer)
	grant.Launch = "7/0123456789abcdef0123456789abcdef"
	d.gate.grant("bound", grant)
	d.open(t, p, openView("bound"))
	select {
	case stream := <-d.view:
		if stream.Parent() != parent || stream.Target() != grant.Target || stream.Launch() != grant.Launch {
			t.Fatal("stream lost the grant binding")
		}
		if strings.Contains(fmt.Sprintf("%v %#v %v %#v", grant, grant, stream, stream), grant.Launch[2:]) {
			t.Fatal("formatted grant or stream exposed the launch intent")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stream not served")
	}
}

func TestManagedEnd(t *testing.T) {
	alice := Principal{Issuer: "home", ClientID: "alice"}

	t.Run("EndsAControlAndItsViews", func(t *testing.T) {
		d := newEndDesk(t, alice)
		control, id := d.control(t, alice)
		view, viewID := d.viewOf(t, alice, id, "one")
		if !d.m.End(id) {
			t.Fatal("End of a live control connection returned false")
		}
		wantEnded(t, control, view)
		recs := d.logs.all()
		reasons := map[ConnID]CloseReason{}
		for _, rec := range recs {
			reasons[rec.id] = rec.reason
		}
		if len(recs) != 2 || reasons[id] != CloseEndedByDaemon || reasons[viewID] != CloseParent {
			t.Fatalf("OnClose calls = %+v", recs)
		}
	})

	t.Run("UnknownOrEndedIsFalse", func(t *testing.T) {
		d := newEndDesk(t, alice)
		control, id := d.control(t, alice)
		for _, other := range []ConnID{{}, {1}, {0xff, 2}} {
			if d.m.End(other) {
				t.Fatalf("End(%v) of an ID the server does not hold returned true", other)
			}
		}
		// The live connection was not touched: it still answers.
		if r := control.ask(n4Read("conversation.read")); !r.OK {
			t.Fatalf("read after the unknown ends = %+v", r)
		}
		if len(d.logs.all()) != 0 {
			t.Fatal("an unknown ID ended a connection")
		}
		if !d.m.End(id) {
			t.Fatal("End of the live control connection returned false")
		}
		if d.m.End(id) {
			t.Fatal("End of a connection already ending returned true")
		}
		wantEnded(t, control)
		if d.m.End(id) {
			t.Fatal("End of a connection that ended returned true")
		}
		if recs := d.logs.all(); len(recs) != 1 {
			t.Fatalf("OnClose calls = %+v", recs)
		}
	})

	t.Run("OnCloseOnceWithItsReason", func(t *testing.T) {
		d := newEndDesk(t, alice)
		control, id := d.control(t, alice)
		view, viewID := d.viewOf(t, alice, id, "one")
		// A view stream ended alone ends with the daemon's reason, and its
		// parent stays.
		if !d.m.End(viewID) || d.m.End(viewID) {
			t.Fatal("End of the view stream: want true once, then false")
		}
		wantEnded(t, view)
		if r := control.ask(n4Read("conversation.read")); !r.OK {
			t.Fatalf("the parent after its view ended = %+v", r)
		}
		if !d.m.End(id) || d.m.End(id) {
			t.Fatal("End of the control connection: want true once, then false")
		}
		wantEnded(t, control)
		recs := d.logs.all()
		if len(recs) != 2 {
			t.Fatalf("OnClose calls = %+v", recs)
		}
		for _, rec := range recs {
			want := KindControl
			if rec.id == viewID {
				want = KindViewStream
			}
			if rec.p != alice || rec.kind != want || rec.reason != CloseEndedByDaemon {
				t.Fatalf("OnClose call %+v, want kind %s with %s", rec, want, CloseEndedByDaemon)
			}
		}
	})

	t.Run("EndDuringTheGateEndsTheStream", func(t *testing.T) {
		// The desk's lock lands while the gate admits the stream: its EndConn
		// calls End before OpenControl returned.
		var d *endDesk
		var once sync.Once
		ended := make(chan bool, 1)
		d = newEndDeskHook(t, alice, func(id ConnID, open func() error) error {
			err := open()
			once.Do(func() { ended <- d.m.End(id) })
			return err
		})
		peer := serveDeskAs(t, context.Background(), d.m, alice)
		peer.send(openControl)
		for {
			line, ok := peer.next(10 * time.Second)
			if !ok {
				break
			}
			var r Response
			if json.Unmarshal(line, &r) == nil && r.OK {
				t.Fatalf("a stream ended during the gate was answered %s", line)
			}
		}
		if !<-ended {
			t.Fatal("End during the gate returned false")
		}
		if !peer.waitEnded(10 * time.Second) {
			t.Fatal("the stream ended during the gate is still served")
		}
		opened := d.gate.opened()
		if len(opened) != 1 {
			t.Fatalf("gate opens = %+v", opened)
		}
		id := opened[0].id
		recs := d.logs.all()
		if len(recs) != 1 || recs[0] != (closeRecord{alice, id, KindControl, CloseEndedByDaemon}) {
			t.Fatalf("OnClose calls = %+v, want one for %v with %s", recs, id, CloseEndedByDaemon)
		}
		// OnClose released the gate's record: a new control stream opens.
		control, next := d.control(t, alice)
		if next == id {
			t.Fatal("the new control stream has the ended one's ID")
		}
		if r := control.ask(n4Read("conversation.read")); !r.OK {
			t.Fatalf("read on the new control stream = %+v", r)
		}
	})

	t.Run("GateRefusalLeavesNoRecord", func(t *testing.T) {
		d := newEndDesk(t, alice)
		control, id := d.control(t, alice)
		second := serveDeskAs(t, context.Background(), d.m, alice)
		if r := second.ask(openControl); r.OK || r.Error == nil || r.Error.Code != CodeForbidden {
			t.Fatalf("a second control stream = %+v, want forbidden", r)
		}
		opened := d.gate.opened()
		refused := opened[len(opened)-1].id
		if refused == id {
			t.Fatal("the refused stream has the first one's ID")
		}
		if d.m.End(refused) {
			t.Fatal("End of a stream the gate refused returned true")
		}
		wantEnded(t, second)
		for _, rec := range d.logs.all() {
			if rec.id == refused {
				t.Fatalf("OnClose named the refused stream: %+v", rec)
			}
		}
		if r := control.ask(n4Read("conversation.read")); !r.OK {
			t.Fatalf("read on the first control stream = %+v", r)
		}
		if !d.m.End(id) || d.m.End(id) {
			t.Fatal("End of the first control stream: want true once, then false")
		}
		wantEnded(t, control)
	})

	t.Run("ViewOfAControlTheGateHoldsRefused", func(t *testing.T) {
		held, release := make(chan ConnID, 1), make(chan struct{})
		d := newEndDeskHook(t, alice, func(id ConnID, open func() error) error {
			held <- id
			<-release
			return open()
		})
		control := serveDeskAs(t, context.Background(), d.m, alice)
		control.send(openControl)
		var id ConnID
		select {
		case id = <-held:
		case <-time.After(10 * time.Second):
			close(release)
			t.Fatal("the gate was not asked")
		}
		d.gate.grant("one", ViewGrant{Parent: id, Target: "a", Launch: "L1"})
		view := serveDeskAs(t, context.Background(), d.m, alice)
		if r := view.ask(openView("one")); r.OK || r.Error == nil || r.Error.Code != CodeForbidden {
			close(release)
			t.Fatalf("a view of a control stream the gate holds = %+v, want forbidden", r)
		}
		wantEnded(t, view)
		close(release)
		if r, line := control.response(); !r.OK {
			t.Fatalf("the control stream after the gate admitted it = %s", line)
		}
		if r := control.ask(n4Read("conversation.read")); !r.OK {
			t.Fatalf("read on the control stream = %+v", r)
		}
		if recs := d.logs.all(); len(recs) != 0 {
			t.Fatalf("OnClose calls = %+v, want none", recs)
		}
		if !d.m.End(id) {
			t.Fatal("End of the control stream returned false")
		}
		wantEnded(t, control)
	})
}
