package evidencelink

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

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

func TestStrictGate(t *testing.T) {
	for _, mode := range []string{
		"intended", "substitute", "uid", "dead", "silent", "cancel", "close", "bad", "extra", "rights",
	} {
		t.Run(mode, func(t *testing.T) {
			child := startReceiptProcess(t, mode)
			expected := child
			if mode == "substitute" {
				expected = startReceiptProcess(t, "idle")
			}
			uid := uint32(os.Getuid())
			if mode == "uid" {
				uid ^= 1
			}
			h, err := NewStrictGateV1(expected.cmd.Process.Pid, expected.pin, uid)
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			copyH := *h
			expected.pin.Close() // the attempt must retain its own live pin
			for _, opt := range []int{unix.SO_PASSCRED, unix.SO_PASSPIDFD} {
				if got, err := unix.GetsockoptInt(int(h.local.Fd()), unix.SOL_SOCKET, opt); err != nil || got != 1 {
					t.Fatal("missing receipt option before transfer")
				}
			}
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
