//go:build linux

package clientapi

import (
	"context"
	"encoding/json"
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
	h := &n4Handler{}
	h.setOps(p, "a", "conversation.read")
	d := &endDesk{gate: &fakeGate{}, logs: &closeLog{}, view: make(chan *ViewStream, 8)}
	d.m = NewManagedServer(h, ManagedOptions{
		ResolvePrincipal: resolveByConn, Gate: d.gate, LivenessInterval: time.Hour,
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
	d.gate.grant(token, ViewGrant{Parent: parent, Target: "a"})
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
}
