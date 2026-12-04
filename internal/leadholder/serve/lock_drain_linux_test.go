package serve

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"

	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
)

func TestN4(t *testing.T) {
	t.Run("DrainReceiptBeforeComplete", testDrainReceiptBeforeComplete)
}

func testDrainReceiptBeforeComplete(t *testing.T) {
	cfg, _ := preStartConfig(t)
	r := &rig{secret: cf01Secret(), binding: cf01Binding(), dnonce: []byte("AB0123456789AB0123456789AB012345")}
	cfg.LaunchAuth = &LaunchAuth{Binding: r.binding, Secret: r.secret}
	s := &Server{cfg: cfg, sess: new(session.Session), enrolled: new(wire.EnrolledPeer), evq: make(chan evItem, 8)}
	m := &mrig{rig: r, t: t}
	for rev := uint64(1); rev <= 2; rev++ {
		// net.Pipe blocks the response write until the daemon reads it.
		// Read only its frame header, then inspect the event queue while
		// the receipt body is still outstanding.
		c, holder := net.Pipe()
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			defer holder.Close()
			s.controlExchange(holder)
		}()
		t.Cleanup(func() { c.Close(); <-finished })
		_ = c.SetDeadline(time.Now().Add(patience))
		d := dconn{t: t, r: r, c: c, rd: wire.NewReader(c, wire.ControlResponses)}
		d.handshake()
		req := m.drainRequest(rev, testDeskConn())
		req.CommandID = "drain-test"
		d.mustSend(encodeRequest(t, req))
		var header [wire.HeaderLen]byte
		if _, err := io.ReadFull(c, header[:]); err != nil {
			t.Fatal(err)
		}
		select {
		case ev := <-s.evq:
			t.Fatalf("event before receipt body: %+v", ev)
		default:
		}
		if rev == 1 {
			body, err := wire.NewReader(io.MultiReader(bytes.NewReader(header[:]), c), wire.ControlResponses).Next()
			if err != nil {
				t.Fatal(err)
			}
			resp, err := wire.DecodeResponse(body.Payload)
			if err != nil {
				t.Fatal(err)
			}
			m.mustReceipt(resp, rev, 0, 0)
			<-finished
			select {
			case ev := <-s.evq:
				if ev.name != eventlog.EventState || ev.f.State != "command" || ev.f.Reason != "drain" || ev.f.Outcome != "ok" || ev.f.CommandID != req.CommandID {
					t.Fatalf("completion: %+v", ev)
				}
			default:
				t.Fatal("missing completion after receipt")
			}
		} else {
			c.Close() // abandon the second receipt mid-write
			<-finished
			select {
			case ev := <-s.evq:
				t.Fatalf("event for an incomplete receipt: %+v", ev)
			default:
			}
			if !s.isFencedLocked(testDeskConn()) {
				t.Fatal("failed receipt lifted the fence")
			}
		}
	}
}
