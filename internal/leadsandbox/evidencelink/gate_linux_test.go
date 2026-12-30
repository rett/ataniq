package evidencelink

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/leadsandbox/assert"

	"golang.org/x/sys/unix"
)

var gateProfile = strings.Repeat("a", 64)

func gateLine() []byte {
	r := assert.Report{Version: assert.ReportVersion, Digest: gateProfile}
	for _, a := range assert.Assertions() {
		if a.HasInside() {
			r.Results = append(r.Results, assert.Result{Number: a.Number, ID: a.ID, Status: assert.StatusOK})
		}
	}
	return assert.EncodeLine(r)
}

func TestGateReport(t *testing.T) {
	line := gateLine()
	if !allOK(gateProfile, line) || allOK(strings.Repeat("b", 64), line) {
		t.Fatal("expected exactly the independently pinned profile")
	}
	for _, bad := range [][]byte{
		nil, sampleResponse().ProbeLine, line[:len(line)-1], append(bytes.Clone(line), '\n'),
		bytes.Replace(line, []byte("{"), []byte("{ "), 1),
		bytes.Replace(line, []byte(`"ok"`), []byte(`"failed"`), 1),
		bytes.Replace(line, []byte(`"ok"`), []byte(`"not-checked"`), 1),
	} {
		if allOK(gateProfile, bad) {
			t.Error("accepted incomplete, noncanonical or unsuccessful report")
		}
	}
}

// Exercise parser errors that Linux normally prevents at sendmsg time.
// Give the parser real disposable descriptors so leaks are observable.
func TestGateControl(t *testing.T) {
	for _, tc := range []struct {
		name string
		make func(int, int) []byte
	}{
		{"both in one", func(a, b int) []byte { return unix.UnixRights(a, b) }},
		{"two messages", func(a, b int) []byte { return append(unix.UnixRights(a), unix.UnixRights(b)...) }},
		{"short tail", func(a, b int) []byte { return append(unix.UnixRights(a, b), 1) }},
		{"bad header", func(a, b int) []byte { return append(unix.UnixRights(a, b), make([]byte, unix.SizeofCmsghdr)...) }},
		{"credentials", func(a, b int) []byte {
			return append(unix.UnixCredentials(&unix.Ucred{}), unix.UnixRights(a, b)...)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var fds [2]int
			if err := unix.Pipe2(fds[:], unix.O_CLOEXEC); err != nil {
				t.Fatal(err)
			}
			if takeRight(tc.make(fds[0], fds[1])) != -1 {
				t.Error("accepted invalid control")
			}
			for _, fd := range fds {
				if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err != unix.EBADF {
					unix.Close(fd)
					t.Error("right leaked")
				}
			}
		})
	}
}

func TestGateNonSocket(t *testing.T) {
	// A borrowed pipe must survive rejection. Neither end can be used
	// to pass an endpoint, even if the report and context are valid.
	gate, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Close()
	defer writer.Close()
	fd := int(gate.Fd())
	if got := takeRight(unix.UnixRights(fd)); got != fd {
		t.Fatalf("single right decoded as %d", got)
	}
	local, peer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	h := &Holder{local: local, peer: peer, state: new(atomic.Uint32)}
	defer h.Close()
	copyH := *h
	if err := h.SendPeer(t.Context(), writer, gateProfile, gateLine()); err != ErrLink {
		t.Fatal("accepted pipe gate")
	}
	checkClosed(t, local, peer)
	if copyH.state.Load() != spent {
		t.Fatal("failed send did not consume attempt")
	}
	r := NewGateReceiverV1(gate)
	copyR := *r
	if peer, err := r.Receive(t.Context()); peer != nil || err != ErrLink || !copyR.used.Load() {
		t.Fatal("expected terminal receive refusal")
	}
	if _, err := writer.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	var b [1]byte
	if _, err := io.ReadFull(gate, b[:]); err != nil || b[0] != 1 {
		t.Fatal("borrowed pipe disturbed")
	}
}

func gatePair(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	pair, peer := newPair(t)
	for _, f := range []*os.File{pair.local, peer} {
		if err := f.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	return pair.local, peer
}

func gateHolder(t *testing.T) *Holder {
	t.Helper()
	h, err := NewGateV1()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	return h
}

func expectEOF(t *testing.T, f *os.File) {
	t.Helper()
	var b [1]byte
	if n, err := f.Read(b[:]); n != 0 || err != io.EOF {
		t.Fatalf("expected EOF (leaked descriptor or extra data), got %d, %v", n, err)
	}
}

func TestGateTransfer(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	sender, probe := gatePair(t)
	h := gateHolder(t)
	copyH := *h
	r := NewGateReceiverV1(probe)
	copyR := *r
	line := gateLine()
	if _, err := h.Exchange(ctx, nil, nil); err != ErrLink {
		t.Fatal("exchange before send")
	}
	// Model the independent gate-noise watcher. Only it may read here.
	watched := make(chan error, 1)
	go func() {
		var b [1]byte
		_, err := sender.Read(b[:])
		watched <- err
	}()
	if err := h.SendPeer(ctx, sender, gateProfile, line); err != nil {
		t.Fatal(err)
	}
	checkClosed(t, h.peer)
	if copyH.SendPeer(ctx, sender, gateProfile, line) != ErrLink {
		t.Fatal("replayed send")
	}
	peer, err := r.Receive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	checkCloexec(t, peer)
	if flags, err := unix.FcntlInt(peer.Fd(), unix.F_GETFL, 0); err != nil || flags&unix.O_NONBLOCK == 0 {
		t.Fatal("blocking peer")
	}
	served := make(chan error, 1)
	go func() {
		served <- Serve(ctx, peer, func(_ context.Context, boot, req []byte) (Response, error) {
			if string(boot) != "bootstrap" || string(req) != "request" {
				return Response{}, ErrLink
			}
			return Response{[]byte("reply"), line}, nil
		})
	}()
	got, err := copyH.Exchange(ctx, []byte("bootstrap"), []byte("request"))
	if serveErr := <-served; serveErr != nil || err != nil || string(got.Reply) != "reply" || !bytes.Equal(got.ProbeLine, line) {
		t.Fatalf("exchange: %v, serve: %v", err, serveErr)
	}
	if _, err := h.Exchange(ctx, nil, nil); err != ErrLink {
		t.Fatal("replayed exchange")
	}
	checkClosed(t, peer, h.local)
	writeRelease(t, sender, probe, &copyR)
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-watched; err != io.EOF {
		t.Fatalf("gate watcher got %v", err)
	}
}

func release(t *testing.T) []byte {
	t.Helper()
	b := assert.ReleaseBinding{RoleEpoch: 1, Intent: strings.Repeat("b", 32), Digest: gateProfile}
	frame, err := assert.BoundReleaseFrame(b, gateLine())
	if err != nil {
		t.Fatal(err)
	}
	return frame
}

func writeRelease(t *testing.T, sender, probe *os.File, replay *GateReceiver) {
	t.Helper()
	if _, err := sender.Write(release(t)); err != nil || !finishWrite(sender) {
		t.Fatal("release failed")
	}
	checkRelease(t, probe, replay)
}

func checkRelease(t *testing.T, probe *os.File, replay *GateReceiver) {
	t.Helper()
	if peer, err := replay.Receive(t.Context()); peer != nil || err != ErrLink {
		t.Fatal("replayed receive")
	}
	if got, err := io.ReadAll(probe); err != nil || !bytes.Equal(got, release(t)) {
		t.Fatal("gate release changed or consumed")
	}
}

func TestGateQueuedRelease(t *testing.T) {
	sender, probe := gatePair(t)
	h := gateHolder(t)
	if err := h.SendPeer(t.Context(), sender, gateProfile, gateLine()); err != nil {
		t.Fatal(err)
	}
	if _, err := sender.Write(release(t)); err != nil || !finishWrite(sender) {
		t.Fatal("release failed")
	}
	r := NewGateReceiverV1(probe)
	peer, err := r.Receive(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	peer.Close()
	checkRelease(t, probe, r)
}

// Return from Control late or with an error after the actual syscall.
type afterControl struct {
	syscall.RawConn
	after func() error
}

func (c afterControl) SyscallConn() (syscall.RawConn, error) { return c, nil }

func (c afterControl) Control(f func(uintptr)) error {
	if err := c.RawConn.Control(f); err != nil {
		return err
	}
	return c.after()
}

func TestGateSendRace(t *testing.T) {
	for _, mode := range []string{"success", "ambiguous", "close", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			sender, probe := gatePair(t)
			raw, err := sender.SyscallConn()
			if err != nil {
				t.Fatal(err)
			}
			h := gateHolder(t)
			copyH := *h
			sent, resume := make(chan struct{}), make(chan struct{})
			gate := afterControl{raw, func() error {
				close(sent)
				// Not ctx: cancel closes its Done before it cancels the
				// context that SendPeer made from it, and a return in
				// that gap is a failed send, not a cancelled one.
				select {
				case <-resume:
				case <-t.Context().Done():
					return t.Context().Err()
				}
				if mode == "ambiguous" {
					return errors.New("private diagnostic")
				}
				return nil
			}}
			done := make(chan error, 1)
			go func() { done <- h.SendPeer(ctx, gate, gateProfile, gateLine()) }()
			select {
			case <-sent:
			case <-ctx.Done():
				t.Fatal("send did not reach gate")
			}
			checkClosed(t, h.peer)
			if _, err := copyH.Exchange(ctx, nil, nil); err != ErrLink || copyH.SendPeer(ctx, sender, gateProfile, gateLine()) != ErrLink {
				t.Fatal("concurrent attempt accepted")
			}
			peer, err := NewGateReceiverV1(probe).Receive(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()
			want := ErrLink
			switch mode {
			case "close":
				copyH.Close()
			case "cancel":
				cancel()
				want = context.Canceled
			case "success":
				want = nil
			}
			close(resume)
			if err := <-done; err != want {
				t.Fatalf("got %v, want %v", err, want)
			}
			if want == nil {
				if copyH.state.Load() != ready {
					t.Fatal("race consumed the successful handoff")
				}
			} else {
				checkClosed(t, h.local)
				if _, err := h.Exchange(t.Context(), nil, nil); err != ErrLink || h.SendPeer(t.Context(), sender, gateProfile, gateLine()) != ErrLink {
					t.Fatal("failed transfer reused")
				}
			}
		})
	}
}

func TestGateSendRefusal(t *testing.T) {
	for _, mode := range []string{"report", "cancel", "closed", "blocking", "inheritable"} {
		t.Run(mode, func(t *testing.T) {
			h := gateHolder(t)
			copyH := *h
			sender, probe := gatePair(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			line, want := gateLine(), ErrLink
			switch mode {
			case "report":
				line = line[:len(line)-1]
			case "cancel":
				cancel()
				want = context.Canceled
			case "closed":
				probe.Close()
			case "blocking":
				if err := unix.SetNonblock(int(h.peer.Fd()), false); err != nil {
					t.Fatal(err)
				}
			case "inheritable":
				if _, err := unix.FcntlInt(h.peer.Fd(), unix.F_SETFD, 0); err != nil {
					t.Fatal(err)
				}
			}
			if err := h.SendPeer(ctx, sender, gateProfile, line); err != want {
				t.Fatalf("got %v, want %v", err, want)
			}
			checkClosed(t, h.local, h.peer)
			if copyH.SendPeer(t.Context(), sender, gateProfile, gateLine()) != ErrLink {
				t.Fatal("retried send")
			}
			sender.Close()
			if mode != "closed" {
				expectEOF(t, probe)
			}
		})
	}
	h, peer := newPair(t)
	sender, _ := gatePair(t)
	if h.SendPeer(t.Context(), sender, gateProfile, gateLine()) != ErrLink {
		t.Fatal("direct child holder used gate")
	}
	if _, err := peer.Stat(); err != nil {
		t.Fatal("direct child peer lost")
	}
}

func TestGateReceiveCancellation(t *testing.T) {
	for _, mode := range []string{"deadline", "cancel", "after receive", "control error"} {
		t.Run(mode, func(t *testing.T) {
			sender, probe := gatePair(t)
			raw, err := probe.SyscallConn()
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			want := context.Canceled
			var local *os.File
			switch mode {
			case "deadline":
				short, stop := context.WithTimeout(ctx, 20*time.Millisecond)
				defer stop()
				ctx = short
				want = context.DeadlineExceeded
			case "cancel":
				// Interrupt the wait for data.
				time.AfterFunc(10*time.Millisecond, cancel)
			default:
				h := gateHolder(t)
				local = h.local
				if err := local.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
					t.Fatal(err)
				}
				if err := h.SendPeer(ctx, sender, gateProfile, gateLine()); err != nil {
					t.Fatal(err)
				}
				if mode == "control error" {
					want = ErrLink
				}
			}
			r := NewGateReceiverV1(afterControl{raw, func() error {
				if mode == "after receive" {
					cancel()
				}
				if mode == "control error" {
					return errors.New("private diagnostic")
				}
				return nil
			}})
			if peer, err := r.Receive(ctx); peer != nil || err != want {
				t.Fatalf("unexpected peer or error %v, want %v", err, want)
			}
			if local != nil {
				expectEOF(t, local)
			}
			writeRelease(t, sender, probe, r)
		})
	}
}

func TestGateReceiveRefusal(t *testing.T) {
	for _, mode := range []string{
		"wrong marker", "extra byte", "missing", "two", "truncated", "credentials",
		"gate alias", "blocking", "datagram", "unconnected", "pipe",
	} {
		t.Run(mode, func(t *testing.T) {
			sender, probe := gatePair(t)
			local, right := gatePair(t)
			data := []byte{peerMarkerV1}
			fd := int(right.Fd())
			control := unix.UnixRights(fd)
			switch mode {
			case "wrong marker":
				data[0] = 0x06
			case "extra byte":
				data = append(data, peerMarkerV1)
			case "missing":
				control = nil
			case "two":
				control = unix.UnixRights(fd, fd)
			case "truncated":
				control = unix.UnixRights(fd, fd, fd, fd)
			case "credentials":
				if err := unix.SetsockoptInt(int(probe.Fd()), unix.SOL_SOCKET, unix.SO_PASSCRED, 1); err != nil {
					t.Fatal(err)
				}
			case "gate alias":
				control = unix.UnixRights(int(probe.Fd()))
			case "blocking":
				if err := unix.SetNonblock(fd, false); err != nil {
					t.Fatal(err)
				}
			case "datagram", "unconnected":
				kind := unix.SOCK_STREAM
				if mode == "datagram" {
					kind = unix.SOCK_DGRAM
				}
				bad, err := unix.Socket(unix.AF_UNIX, kind|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer unix.Close(bad)
				control = unix.UnixRights(bad)
			case "pipe":
				reader, writer, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				defer reader.Close()
				defer writer.Close()
				control = unix.UnixRights(int(writer.Fd()))
			}
			if err := unix.Sendmsg(int(sender.Fd()), data, control, nil, unix.MSG_DONTWAIT); err != nil {
				t.Fatal(err)
			}
			right.Close()
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if peer, err := NewGateReceiverV1(probe).Receive(ctx); peer != nil || err != ErrLink {
				t.Fatalf("invalid transfer returned peer or unexpected error %v", err)
			}
			expectEOF(t, local)
			probe.Close()
			expectEOF(t, sender)
		})
	}
}
