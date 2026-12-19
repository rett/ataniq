package evidencelink

import (
	"bytes"
	"context"
	"io"
	"math"
	"os"
	"os/exec"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func TestProbeLiveness(t *testing.T) {
	invalid := []int{-1}
	if math.MaxInt > math.MaxInt32 {
		invalid = append(invalid, math.MaxInt)
	}
	for _, fd := range invalid {
		if aliveWith(fd, func([]unix.PollFd, int) (int, error) {
			t.Fatalf("polled invalid fd %d", fd)
			return 0, nil
		}) {
			t.Fatalf("accepted invalid fd %d", fd)
		}
	}

	type result struct {
		n       int
		revents int16
		err     error
	}
	intr := result{n: -1, err: unix.EINTR}
	exit := result{n: 1, revents: unix.POLLIN}
	for _, tc := range []struct {
		name  string
		polls []result
		want  bool
	}{
		{"live", []result{{}}, true},
		{"live after interruption", []result{intr, {}}, true},
		{"live on last attempt", []result{intr, intr, intr, {}}, true},
		{"exhausted", []result{intr, intr, intr, intr}, false},
		{"exit", []result{exit}, false},
		{"exit after interruption", []result{intr, exit}, false},
		{"hangup", []result{{revents: unix.POLLHUP}}, false},
		{"poll error", []result{{revents: unix.POLLERR}}, false},
		{"invalid", []result{{revents: unix.POLLNVAL}}, false},
		{"unexpected event", []result{{revents: unix.POLLOUT}}, false},
		{"interrupted with event", []result{{n: -1, revents: unix.POLLIN, err: unix.EINTR}}, false},
		{"count without event", []result{{n: 1}}, false},
		{"negative count", []result{{n: -1}}, false},
		{"bad descriptor", []result{{n: -1, err: unix.EBADF}}, false},
		{"other error after interruption", []result{intr, {err: unix.EAGAIN}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const fd = 17
			calls := 0
			got := aliveWith(fd, func(fds []unix.PollFd, timeout int) (int, error) {
				if calls >= len(tc.polls) {
					t.Fatal("unexpected extra poll")
				}
				want := unix.PollFd{Fd: fd, Events: unix.POLLIN}
				if timeout != 0 || len(fds) != 1 || fds[0] != want {
					t.Fatalf("poll %d got %+v, timeout %d, want [%+v], timeout 0", calls+1, fds, timeout, want)
				}
				r := tc.polls[calls]
				calls++
				// Clobber the inputs so a retry must rebuild the poll data.
				fds[0] = unix.PollFd{Revents: r.revents}
				return r.n, r.err
			})
			if got != tc.want || calls != len(tc.polls) {
				t.Fatalf("got %v after %d polls, want %v after %d", got, calls, tc.want, len(tc.polls))
			}
		})
	}
}

func TestUnnamedAddress(t *testing.T) {
	a := unix.RawSockaddrUnix{Family: unix.AF_UNIX}
	if !unnamedAddress(a, 2) || unnamedAddress(a, 3) || unnamedAddress(a, 1) {
		t.Fatal("only the family alone is unnamed, even with a zero sun_path")
	}
	a.Family = unix.AF_INET
	if unnamedAddress(a, 2) {
		t.Fatal("accepted wrong family")
	}
}

const receiptChild = "ATANIQ_TEST_RECEIPT_CHILD"

// The probe and substitute run the same test binary with the same UID.
// Only the inherited gate can deliver the private endpoint. Stdout tells
// the parent when to start Exchange so even queued receipts are exercised.
func TestReceiptChild(t *testing.T) {
	mode := os.Getenv(receiptChild)
	if mode == "" {
		return
	}
	gate := os.NewFile(3, "test-gate")
	defer gate.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if err := gate.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if mode == "idle" {
		expectEOF(t, gate)
		return
	}
	if _, err := gate.Write(gateLine()); err != nil {
		t.Fatal(err)
	}
	var peer *os.File
	switch mode {
	case "silent", "close", "cancel", "bad", "extra", "rights":
		// Receive the strict marker without the automatic receipt to
		// exercise malformed or missing proof from the intended PID.
		raw, err := gate.SyscallConn()
		if err != nil {
			t.Fatal(err)
		}
		err = raw.Read(func(fd uintptr) bool {
			var again bool
			peer, again = receivePeer(fd, strictMarkerV1)
			return !again
		})
		if err != nil || peer == nil {
			t.Fatal("missing endpoint")
		}
		if mode == "bad" || mode == "extra" || mode == "rights" {
			malformedReceipt(t, peer, mode, deadline)
		}
	default:
		r := NewStrictGateReceiverV1(gate)
		copyR := *r
		var err error
		peer, err = r.Receive(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if p, err := copyR.Receive(ctx); p != nil || err != ErrLink {
			t.Fatal("receiver replay")
		}
	}
	defer peer.Close()
	checkCloexec(t, peer)
	if err := peer.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stdout.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	switch mode {
	case "dead":
		return
	case "intended":
		err := Serve(ctx, peer, func(_ context.Context, bootstrap, request []byte) (Response, error) {
			if string(bootstrap) != "measurement" || string(request) != "request" {
				return Response{}, ErrLink
			}
			return Response{[]byte("reply"), gateLine()}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	default:
		// Even a single byte of a frame header is a failure.
		expectEOF(t, peer)
	}
}

func malformedReceipt(t *testing.T, peer *os.File, mode string, deadline time.Time) {
	data := []byte{receiptV1}
	var control []byte
	switch mode {
	case "bad":
		data[0]++
	case "extra":
		data = append(data, receiptV1)
	case "rights":
		reader, writer, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer writer.Close()
		t.Cleanup(func() {
			defer reader.Close()
			expectEOF(t, reader)
		})
		if err := reader.SetReadDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		// The holder must close installed rights even on MSG_CTRUNC.
		// Cleanup checks for EOF after Exchange and our own writer close.
		fd := int(writer.Fd())
		control = unix.UnixRights(fd, fd, fd, fd)
	}
	if err := unix.Sendmsg(int(peer.Fd()), data, control, nil, unix.MSG_DONTWAIT); err != nil {
		t.Fatal(err)
	}
}

type receiptProcess struct {
	cmd   *exec.Cmd
	gate  *os.File
	ready io.Reader
	pin   *os.File
}

func startReceiptProcess(t *testing.T, mode string) *receiptProcess {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	t.Cleanup(cancel)
	gate, child := gatePair(t)
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestReceiptChild$")
	cmd.Env = []string{receiptChild + "=" + mode}
	cmd.ExtraFiles = []*os.File{child}
	cmd.Stderr = os.Stderr
	ready, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	child.Close()
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			cancel()
			cmd.Wait()
		}
	})
	fd, err := unix.PidfdOpen(cmd.Process.Pid, 0)
	if err != nil {
		t.Fatal(err)
	}
	pin := os.NewFile(uintptr(fd), "test-pin")
	t.Cleanup(func() { pin.Close() })
	return &receiptProcess{cmd, gate, ready, pin}
}

func (p *receiptProcess) wait(t *testing.T) {
	t.Helper()
	p.gate.Close()
	if err := p.cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

func reserveStrict(t *testing.T) *StrictGateReservation {
	t.Helper()
	r, err := ReserveStrictGateV1()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

func checkReceiptOptions(t *testing.T, local *os.File) {
	t.Helper()
	for _, opt := range []int{unix.SO_PASSCRED, unix.SO_PASSPIDFD} {
		if got, err := unix.GetsockoptInt(int(local.Fd()), unix.SOL_SOCKET, opt); err != nil || got != 1 {
			t.Fatal("missing receipt option before transfer")
		}
	}
}

func TestStrictGate(t *testing.T) {
	for _, mode := range []string{
		"intended", "substitute", "uid", "dead", "silent", "cancel", "close", "bad", "extra", "rights",
	} {
		t.Run(mode, func(t *testing.T) {
			r := reserveStrict(t)
			pair := r.pending.Load()
			checkCloexec(t, pair.local)
			checkCloexec(t, pair.peer)
			checkReceiptOptions(t, pair.local)
			child := startReceiptProcess(t, mode)
			expected := child
			if mode == "substitute" {
				expected = startReceiptProcess(t, "idle")
			}
			uid := uint32(os.Getuid())
			if mode == "uid" {
				uid ^= 1
			}
			copyR := *r
			h, err := r.BindRecipient(expected.cmd.Process.Pid, expected.pin, uid)
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			if h.local != pair.local || h.peer != pair.peer || h.recipient == nil {
				t.Fatal("binding replaced the reserved pair or omitted proof")
			}
			if other, err := copyR.BindRecipient(expected.cmd.Process.Pid, expected.pin, uid); other != nil || err != ErrLink {
				other.Close()
				t.Fatal("rebound reservation")
			}
			copyR.Close() // must not close the bound holder
			copyH := *h
			expected.pin.Close() // the attempt must retain its own live pin
			checkReceiptOptions(t, h.local)
			if _, err := h.Exchange(t.Context(), []byte("measurement"), []byte("request")); err != ErrLink {
				t.Fatal("premature exchange")
			}
			line := make([]byte, len(gateLine()))
			if _, err := io.ReadFull(child.gate, line); err != nil {
				t.Fatal(err)
			}
			if err := h.SendPeer(t.Context(), child.gate, gateProfile, line); err != nil {
				t.Fatal(err)
			}
			checkClosed(t, h.peer)
			var ready [1]byte
			if _, err := io.ReadFull(child.ready, ready[:]); err != nil || ready[0] != 1 {
				t.Fatal("child did not receive endpoint")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			want := ErrLink
			switch mode {
			case "intended":
				want = nil
			case "dead":
				child.wait(t)
			case "silent":
				short, stop := context.WithTimeout(ctx, 50*time.Millisecond)
				defer stop()
				ctx, want = short, context.DeadlineExceeded
			case "close":
				time.AfterFunc(20*time.Millisecond, h.Close)
			case "cancel":
				time.AfterFunc(20*time.Millisecond, cancel)
				want = context.Canceled
			}
			got, err := copyH.Exchange(ctx, []byte("measurement"), []byte("request"))
			if err != want {
				t.Fatalf("got %v, want %v", err, want)
			}
			if want == nil {
				if string(got.Reply) != "reply" || !bytes.Equal(got.ProbeLine, line) {
					t.Fatal("wrong response")
				}
			} else if got.Reply != nil || got.ProbeLine != nil {
				t.Fatal("response on failure")
			}
			checkClosed(t, h.local, h.recipient.pin)
			if _, err := h.Exchange(t.Context(), []byte("measurement"), []byte("request")); err != ErrLink {
				t.Fatal("replayed exchange")
			}
			if mode != "dead" {
				child.wait(t)
			}
			if child != expected {
				expected.wait(t)
			}
		})
	}
}

func TestStrictReservationRefusal(t *testing.T) {
	child := startReceiptProcess(t, "idle")
	pid, uid := child.cmd.Process.Pid, uint32(os.Getuid())
	refuse := func(t *testing.T, r *StrictGateReservation, pid int, pin *os.File, uid uint32) {
		t.Helper()
		if h, err := r.BindRecipient(pid, pin, uid); h != nil || err != ErrLink {
			h.Close()
			t.Fatal("accepted invalid or spent reservation")
		}
	}
	for _, r := range []*StrictGateReservation{nil, {}} {
		r.Close()
		refuse(t, r, pid, child.pin, uid)
	}
	for _, mode := range []string{"close", "pid", "uid", "pin"} {
		t.Run(mode, func(t *testing.T) {
			r := reserveStrict(t)
			copyR := *r
			pair := r.pending.Load()
			switch mode {
			case "close":
				r.Close()
				r.Close()
			case "pid":
				refuse(t, r, 0, child.pin, uid)
			case "uid":
				refuse(t, r, pid, child.pin, ^uint32(0))
			case "pin":
				refuse(t, r, pid, child.gate, uid)
			}
			checkClosed(t, pair.local, pair.peer)
			refuse(t, &copyR, pid, child.pin, uid)
		})
	}
	child.wait(t)
}

func TestStrictGateNoDowngrade(t *testing.T) {
	child := startReceiptProcess(t, "idle")
	r := reserveStrict(t)
	h, err := r.BindRecipient(child.cmd.Process.Pid, child.pin, uint32(os.Getuid()))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	sender, probe := gatePair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := h.SendPeer(ctx, sender, gateProfile, gateLine()); err != nil {
		t.Fatal(err)
	}
	if peer, err := NewGateReceiverV1(probe).Receive(ctx); peer != nil || err != ErrLink {
		t.Fatal("legacy receiver accepted strict transfer")
	}
	if _, err := h.Exchange(ctx, []byte("measurement"), []byte("request")); err != ErrLink {
		t.Fatal("expected refusal after discarded handoff")
	}
	checkClosed(t, h.local, h.peer, h.recipient.pin)
	child.wait(t)
}

func TestStrictReservationRace(t *testing.T) {
	child := startReceiptProcess(t, "idle")
	for _, mode := range []string{"bind", "close"} {
		t.Run(mode, func(t *testing.T) {
			r := reserveStrict(t)
			pair := r.pending.Load()
			start := make(chan struct{})
			results := make(chan *Holder, 2)
			for i := range 2 {
				copyR := *r
				go func() {
					<-start
					if mode == "close" && i == 0 {
						copyR.Close()
						results <- nil
						return
					}
					h, err := copyR.BindRecipient(child.cmd.Process.Pid, child.pin, uint32(os.Getuid()))
					if (h == nil && err != ErrLink) || (h != nil && err != nil) {
						t.Errorf("inconsistent bind result: %v", err)
					}
					results <- h
				}()
			}
			close(start)
			a, b := <-results, <-results
			defer a.Close()
			defer b.Close()
			if a != nil && b != nil || mode == "bind" && a == nil && b == nil {
				t.Fatal("wrong number of owners")
			}
			for _, h := range []*Holder{a, b} {
				if h != nil {
					if h.local != pair.local || h.peer != pair.peer || h.recipient == nil ||
						!h.recipient.live() || h.state.Load() != awaitingSend {
						t.Fatal("incomplete binding")
					}
					h.Close()
					checkClosed(t, h.recipient.pin)
				}
			}
			checkClosed(t, pair.local, pair.peer)
		})
	}
	child.wait(t)
}

func TestStrictPin(t *testing.T) {
	first := startReceiptProcess(t, "idle")
	second := startReceiptProcess(t, "idle")
	pid, uid := first.cmd.Process.Pid, uint32(os.Getuid())
	for _, bad := range []*os.File{nil, first.gate, second.pin} {
		if h, err := NewStrictGateV1(pid, bad, uid); h != nil || err != ErrLink {
			h.Close()
			t.Fatal("accepted absent, non-pidfd or mismatched pin")
		}
	}
	h, err := NewStrictGateV1(pid, first.pin, uid)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	// Isolate the pidfd comparison from the numeric credential checks.
	// Model kernel control buffers with the expected PID and UID but
	// different real pidfds. Never send these synthetic buffers.
	for _, process := range []*receiptProcess{first, second} {
		fd, err := unix.PidfdOpen(process.cmd.Process.Pid, 0)
		if err != nil {
			t.Fatal(err)
		}
		control := unix.UnixCredentials(&unix.Ucred{Pid: int32(pid), Uid: uid})
		message := unix.UnixRights(fd)
		(*unix.Cmsghdr)(unsafe.Pointer(&message[0])).Type = unix.SCM_PIDFD
		ok := h.recipient.checkControl(append(control, message...))
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err != unix.EBADF {
			unix.Close(fd)
			t.Fatal("received pidfd leaked")
		}
		if ok != (process == first) {
			t.Fatal("pidfd identity mismatch")
		}
	}
	first.wait(t)
	if stale, err := NewStrictGateV1(pid, first.pin, uid); stale != nil || err != ErrLink {
		stale.Close()
		t.Fatal("accepted dead pin")
	}
	if err := h.SendPeer(t.Context(), second.gate, gateProfile, gateLine()); err != ErrLink {
		t.Fatal("sent after probe death")
	}
	checkClosed(t, h.local, h.peer, h.recipient.pin)
	second.wait(t)
}
