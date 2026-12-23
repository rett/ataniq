//go:build linux

package clientapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"testing"
	"time"
)

// The limits of the writes to a desk. In each case the limit that must not count
// is far too long for the test to wait for, so a wrong limit is a timeout and no
// matter of a few milliseconds.
const (
	shortWrite    = 200 * time.Millisecond
	farWrite      = time.Hour
	writePatience = 10 * time.Second // for what must happen soon
)

var viewWriter = Principal{Issuer: "home", ClientID: "desk:owner"}

// viewDesk is a server with one view stream whose peer reads only when the test
// does.
type viewDesk struct {
	t       *testing.T
	m       *ManagedServer
	h       *n4Handler
	logs    *closeLog
	control *deskPeer
	parent  ConnID
	stop    context.CancelFunc // of the view stream's ServeConn
	peer    net.Conn
	br      *bufio.Reader
	ended   chan struct{} // ServeConn of the view stream returned
	stream  *ViewStream
	ctx     context.Context // of the producer
}

func newViewDesk(t *testing.T, general, view time.Duration, graceful bool) *viewDesk {
	t.Helper()
	type served struct {
		ctx context.Context
		v   *ViewStream
	}
	streams := make(chan served, 1)
	h, gate := &n4Handler{}, &fakeGate{}
	h.setOps(viewWriter, "a", "conversation.read")
	d := &viewDesk{t: t, h: h, logs: &closeLog{}, ended: make(chan struct{})}
	d.m = NewManagedServer(h, ManagedOptions{
		ResolvePrincipal: resolveByConn, Gate: gate, LivenessInterval: time.Hour,
		WriteTimeout: general, ViewWriteTimeout: view,
		OnClose: func(p Principal, id ConnID, kind string, r CloseReason) {
			gate.closed(p, id)
			d.logs.add(p, id, kind, r)
		},
		ServeView: func(ctx context.Context, v *ViewStream) {
			streams <- served{ctx, v}
			<-ctx.Done()
		},
	})
	d.control = serveDeskAs(t, t.Context(), d.m, viewWriter)
	if r := d.control.ask(openControl); !r.OK {
		t.Fatalf("open the control stream: %+v", r)
	}
	d.parent = gate.opened()[0].id
	gate.grant("one", ViewGrant{Parent: d.parent, Target: "a", Launch: "L1", GracefulEnd: graceful})

	ctx, stop := context.WithCancel(context.Background())
	server, peer := net.Pipe()
	d.stop, d.peer, d.br = stop, peer, bufio.NewReader(peer)
	go func() {
		defer close(d.ended)
		d.m.ServeConn(ctx, principalConn{server, viewWriter})
	}()
	t.Cleanup(func() { stop(); peer.Close(); <-d.ended })
	peer.SetDeadline(time.Now().Add(writePatience))
	if _, err := io.WriteString(peer, openView("one")+"\n"); err != nil {
		t.Fatal(err)
	}
	var r Response
	if line := d.line(); json.Unmarshal([]byte(line), &r) != nil || !r.OK {
		t.Fatalf("open the view: %s", line)
	}
	peer.SetDeadline(time.Time{})
	select {
	case s := <-streams:
		d.stream, d.ctx = s.v, s.ctx
	case <-time.After(writePatience):
		t.Fatal("the view was not served")
	}
	return d
}

func (d *viewDesk) line() string {
	d.t.Helper()
	line, err := d.br.ReadString('\n')
	if err != nil {
		d.t.Fatalf("the desk read %q, %v", line, err)
	}
	return line
}

// blocked starts a Send and returns when a part of it was read and the rest
// waits for the peer. The error of the Send comes on the channel.
func (d *viewDesk) blocked() <-chan error {
	d.t.Helper()
	result := make(chan error, 1)
	go func() { result <- d.stream.Send([]byte("a frame")) }()
	d.peer.SetReadDeadline(time.Now().Add(writePatience))
	if _, err := io.ReadFull(d.peer, make([]byte, 1)); err != nil {
		d.t.Fatal(err)
	}
	return result
}

// over waits for the end of the Send and of the stream.
func (d *viewDesk) over(result <-chan error) error {
	d.t.Helper()
	limit := time.After(writePatience)
	var err error
	select {
	case err = <-result:
	case <-limit:
		d.t.Fatal("the Send did not end")
	}
	select {
	case <-d.ended:
	case <-limit:
		d.t.Fatal("the stream did not end")
	}
	if err == nil {
		d.t.Fatal("a frame that was not read was sent")
	}
	return err
}

func (d *viewDesk) reason() CloseReason {
	d.t.Helper()
	for _, r := range d.logs.all() {
		if r.id == d.stream.ID() {
			return r.reason
		}
	}
	d.t.Fatal("the end of the view was not reported")
	return ""
}

// A desk that reads nothing for several general limits, as while its renderer
// starts, keeps the view and gets every frame.
func TestViewWriteOutlivesTheGeneralLimit(t *testing.T) {
	d := newViewDesk(t, shortWrite, farWrite, true)
	const frames = 3
	result := make(chan error, 1)
	go func() {
		for i := range frames {
			if err := d.stream.Send(fmt.Appendf(nil, "frame %d", i)); err != nil {
				result <- err
				return
			}
		}
		result <- nil
	}()
	time.Sleep(3 * shortWrite)
	d.peer.SetReadDeadline(time.Now().Add(writePatience))
	for i := range frames {
		if got, want := d.line(), fmt.Sprintf("frame %d\n", i); got != want {
			t.Fatalf("the desk read %q, want %q", got, want)
		}
	}
	if err := <-result; err != nil || d.ctx.Err() != nil {
		t.Fatalf("Send: %v, the view's context: %v", err, d.ctx.Err())
	}
}

// Beyond the view limit the desk loses the view. Without one the general limit
// counts.
func TestViewWriteLimit(t *testing.T) {
	for _, tc := range []struct {
		name          string
		general, view time.Duration
	}{{"view limit", farWrite, shortWrite}, {"no view limit", shortWrite, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			d := newViewDesk(t, tc.general, tc.view, true)
			began := time.Now()
			if err := d.over(d.blocked()); !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("a frame nobody reads: %v", err)
			}
			if took := time.Since(began); took < shortWrite {
				t.Fatalf("ended after %v, the limit is %v", took, shortWrite)
			}
			if err := d.stream.Send([]byte("more")); err == nil {
				t.Fatal("a Send after the end was taken")
			}
		})
	}
}

// The last frame has the general limit, and is otherwise sent as every other.
func TestViewSendEnd(t *testing.T) {
	t.Run("not read", func(t *testing.T) {
		d := newViewDesk(t, shortWrite, farWrite, true)
		result := make(chan error, 1)
		go func() { result <- d.stream.SendEnd([]byte("the end")) }()
		if err := d.over(result); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("a last frame nobody reads: %v", err)
		}
	})
	t.Run("read", func(t *testing.T) {
		d := newViewDesk(t, shortWrite, farWrite, true)
		if err := d.stream.SendEnd([]byte("two\nlines")); !errors.Is(err, ErrBadFrame) {
			t.Fatalf("a frame of two lines: %v", err)
		}
		result := make(chan error, 1)
		go func() { result <- d.stream.SendEnd([]byte("the end")) }()
		d.peer.SetReadDeadline(time.Now().Add(writePatience))
		if got := d.line(); got != "the end\n" {
			t.Fatalf("the desk read %q", got)
		}
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	})
}

// Nothing that ends the view waits for a frame that is being written.
func TestViewEndsDuringBlockedWrite(t *testing.T) {
	end := func(id func(*viewDesk) ConnID) func(*viewDesk) {
		return func(d *viewDesk) {
			returned := make(chan bool, 1)
			go func() { returned <- d.m.End(id(d)) }()
			select {
			case ok := <-returned:
				if !ok {
					d.t.Fatal("End did not find the stream")
				}
			case <-time.After(writePatience):
				d.t.Fatal("End waits for the frame")
			}
		}
	}
	view := func(d *viewDesk) ConnID { return d.stream.ID() }
	parent := func(d *viewDesk) ConnID { return d.parent }
	for _, tc := range []struct {
		name     string
		graceful bool
		end      func(*viewDesk)
		reasons  []CloseReason
	}{
		{"graceful end", true, end(view), []CloseReason{CloseEndedByDaemon}},
		{"end", false, end(view), []CloseReason{CloseEndedByDaemon}},
		{"end of the control stream", true, end(parent), []CloseReason{CloseParent}},
		// The Send that the cancellation fails gives its own reason, if it is
		// ahead of the end of the stream.
		{"cancelled context", true, func(d *viewDesk) { d.stop() }, []CloseReason{CloseShutdown, CloseEnded}},
		{"line of the desk", true, func(d *viewDesk) {
			d.peer.SetWriteDeadline(time.Now().Add(writePatience))
			if _, err := io.WriteString(d.peer, "text\n"); err != nil {
				d.t.Fatal(err)
			}
		}, []CloseReason{CloseEnded}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newViewDesk(t, shortWrite, farWrite, tc.graceful)
			result := d.blocked()
			tc.end(d)
			d.over(result)
			if r := d.reason(); !slices.Contains(tc.reasons, r) {
				t.Fatalf("the view ended with %q, want one of %q", r, tc.reasons)
			}
		})
	}
}

// The view limit is for frames of a view only: a control stream whose peer does
// not read its reply ends after the general limit.
func TestControlReplyKeepsTheGeneralLimit(t *testing.T) {
	d := newViewDesk(t, shortWrite, farWrite, true)
	other := Principal{Issuer: "home", ClientID: "desk:other"}
	d.h.setOps(other, "a", "conversation.read")
	server, peer := net.Pipe()
	defer peer.Close()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		d.m.ServeConn(t.Context(), principalConn{server, other})
	}()
	peer.SetDeadline(time.Now().Add(writePatience))
	br := bufio.NewReader(peer)
	if _, err := io.WriteString(peer, openControl+"\n"); err != nil {
		t.Fatal(err)
	}
	var r Response
	if line, err := br.ReadBytes('\n'); err != nil || json.Unmarshal(line, &r) != nil || !r.OK {
		t.Fatalf("open: %s, %v", line, err)
	}
	if _, err := io.WriteString(peer, n4Read("conversation.read")+"\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(writePatience):
		t.Fatal("a reply that nobody reads has more than the general limit")
	}
}
