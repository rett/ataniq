package evidencelink

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const privateChild = "ATANIQ_TEST_PRIVATE_CHILD"

func TestFinalProbeConfirmation(t *testing.T) {
	// Model pidfd poll readiness with a pipe. The checked binding has
	// already authenticated a process pidfd before reaching confirm.
	for _, mode := range []string{"live", "exit before", "exit during", "cancel", "closed", "refused"} {
		t.Run(mode, func(t *testing.T) {
			pin, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer pin.Close()
			defer writer.Close()
			if mode == "exit before" {
				writer.Close()
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			r := recipient{pin: pin, pid: 7, uid: 8, gid: 9, check: func(context.Context) bool {
				calls++
				switch mode {
				case "exit during":
					writer.Close()
				case "cancel":
					cancel()
				case "closed":
					pin.Close()
				}
				return mode != "refused"
			}}
			if !r.credentials(7, 8, 9) || r.credentials(7, 8, 10) || r.credentials(7, 9, 9) || r.credentials(8, 8, 9) {
				t.Fatal("wrong credential check")
			}
			if r.confirm(ctx) != (mode == "live") || (calls == 0) != (mode == "exit before") {
				t.Fatal("observation not bracketed by liveness checks")
			}
		})
	}
}

func signalPrivate(t *testing.T, sync *os.File) {
	t.Helper()
	if _, err := sync.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
}

func awaitPrivate(t *testing.T, sync *os.File) {
	t.Helper()
	var b [1]byte
	if _, err := io.ReadFull(sync, b[:]); err != nil || b[0] != 1 {
		t.Fatal("missing synchronization byte", err)
	}
}

func testReturn(t *testing.T, dest, right *os.File, mode string) {
	t.Helper()
	data := []byte{returnMarkerV2}
	fd := int(right.Fd())
	rights := unix.UnixRights(fd)
	switch mode {
	case "v1":
		data[0] = receiptV1
	case "extra":
		data = append(data, returnMarkerV2)
	case "two":
		rights = unix.UnixRights(fd, fd)
	case "truncated":
		rights = unix.UnixRights(fd, fd, fd, fd, fd, fd, fd, fd, fd, fd)
	case "blocking":
		if err := unix.SetNonblock(fd, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := unix.Sendmsg(int(dest.Fd()), data, rights, nil, unix.MSG_DONTWAIT); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateReturnChild(t *testing.T) {
	mode := os.Getenv(privateChild)
	if mode == "" {
		return
	}
	gate := os.NewFile(3, "test-gate")
	sync := os.NewFile(4, "test-sync")
	defer gate.Close()
	defer sync.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	for _, f := range []*os.File{gate, sync} {
		if err := f.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := gate.Write(gateLine()); err != nil {
		t.Fatal(err)
	}
	awaitPrivate(t, sync) // parent has peeked the gate
	switch mode {
	case "success", "alias", "dead", "uid", "frame-close", "frame-cancel":
		r := NewStrictGateReceiverV2(gate)
		copyR := *r
		peer, err := r.Receive(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer peer.Close()
		checkCloexec(t, peer)
		if err := peer.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		if again, err := copyR.Receive(ctx); again != nil || err != ErrLink {
			t.Fatal("receiver replay")
		}
		signalPrivate(t, sync)
		if mode == "dead" {
			return
		}
		if mode == "uid" {
			expectEOF(t, peer)
			return
		}
		err = Serve(ctx, peer, func(ctx context.Context, bootstrap, request []byte) (Response, error) {
			if string(bootstrap) != "measurement" || string(request) != "request" {
				return Response{}, ErrLink
			}
			if mode == "frame-close" || mode == "frame-cancel" {
				signalPrivate(t, sync)
				expectEOF(t, sync)
				return Response{}, ErrLink
			}
			return Response{[]byte("reply"), gateLine()}, nil
		})
		if (mode == "success" || mode == "alias") && err != nil {
			t.Fatal(err)
		}
		return
	}

	// Bypass the automatic return for malformed or missing messages.
	rendezvous, again := receivePeer(gate.Fd(), strictMarkerV2)
	if rendezvous == nil || again {
		t.Fatal("missing rendezvous")
	}
	defer rendezvous.Close()
	switch mode {
	case "silent", "cancel", "close":
		signalPrivate(t, sync)
		expectEOF(t, sync)
	case "creator":
		// Right sender, but the parent created this pair. Stay alive so
		// the sender proof is valid when the holder checks the creator.
		testReturn(t, rendezvous, sync, mode)
		signalPrivate(t, sync)
		expectEOF(t, sync)
	default:
		local, peer := gatePair(t)
		dest := rendezvous
		if mode == "sender" {
			// Right creator. Have the parent send the return on its alias.
			dest = sync
		}
		if mode == "queued" {
			signalPrivate(t, peer)
		}
		testReturn(t, dest, local, mode)
		local.Close()
		rendezvous.Close()
		signalPrivate(t, sync)
		expectEOF(t, peer) // also catches leaked extra rights
	}
}

func startPrivateChild(t *testing.T, mode string) (*receiptProcess, *os.File, *os.File) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	gate, alias := gatePair(t)
	sync, control := gatePair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestPrivateReturnChild$")
	cmd.Env = []string{privateChild + "=" + mode}
	cmd.ExtraFiles = []*os.File{alias, control}
	cmd.Stderr = os.Stderr
	cmd.Stdout = os.Stderr
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	control.Close()
	t.Cleanup(func() {
		cancel()
		if cmd.ProcessState == nil {
			cmd.Wait()
		}
	})
	fd, err := unix.PidfdOpen(cmd.Process.Pid, 0)
	if err != nil {
		t.Fatal(err)
	}
	pin := os.NewFile(uintptr(fd), "test-pin")
	t.Cleanup(func() { pin.Close() })
	return &receiptProcess{cmd: cmd, gate: gate, pin: pin}, alias, sync
}

// A process sharing the probe's gate can obtain a copy of the rendezvous
// without consuming the handoff. Keep this alias through the whole exchange.
func peekRendezvous(t *testing.T, gate *os.File) *os.File {
	t.Helper()
	var data [2]byte
	control := make([]byte, unix.CmsgSpace(4))
	n, size, flags, _, err := unix.Recvmsg(int(gate.Fd()), data[:], control,
		unix.MSG_PEEK|unix.MSG_DONTWAIT|unix.MSG_CMSG_CLOEXEC)
	fd := takeRight(control[:size])
	if fd < 0 {
		t.Fatal("missing right")
	}
	alias := os.NewFile(uintptr(fd), "test-alias")
	t.Cleanup(func() { alias.Close() })
	if err != nil || n != 1 || data[0] != strictMarkerV2 || flags&unix.MSG_CTRUNC != 0 {
		t.Fatal("wrong handoff")
	}
	if err := alias.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return alias
}

func TestPrivateReturnExchange(t *testing.T) {
	for _, mode := range []string{
		"success", "alias", "sender", "creator", "uid", "dead", "v1", "extra", "blocking", "queued",
		"two", "truncated", "silent", "cancel", "close", "frame-close", "frame-cancel",
	} {
		t.Run(mode, func(t *testing.T) {
			r, err := ReserveStrictGateV2()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			child, gateAlias, sync := startPrivateChild(t, mode)
			pid, uid := child.cmd.Process.Pid, uint32(os.Getuid())
			if mode == "uid" {
				uid ^= 1
			}
			copyR := *r
			h, err := r.BindRecipient(pid, child.pin, uid)
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			if other, err := copyR.BindRecipient(pid, child.pin, uid); other != nil || err != ErrLink {
				other.Close()
				t.Fatal("reservation replay")
			}
			child.pin.Close()
			copyH := *h
			line := make([]byte, len(gateLine()))
			if _, err := io.ReadFull(child.gate, line); err != nil {
				t.Fatal(err)
			}
			if err := h.SendPeer(t.Context(), child.gate, gateProfile, line); err != nil {
				t.Fatal(err)
			}
			if err := copyH.SendPeer(t.Context(), child.gate, gateProfile, line); err != ErrLink {
				t.Fatal("handoff replay")
			}
			alias := peekRendezvous(t, gateAlias)
			if mode == "success" {
				alias.Close() // also cover the normal EOF on the rendezvous
			}
			signalPrivate(t, sync)
			if mode == "sender" {
				forwardPrivate(t, sync, alias)
			}
			awaitPrivate(t, sync)
			if mode == "dead" {
				child.wait(t) // Reap before starting the exchange deadline.
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			want := ErrLink
			switch mode {
			case "success", "alias":
				want = nil
			case "silent":
				short, stop := context.WithTimeout(ctx, 50*time.Millisecond)
				defer stop()
				ctx, want = short, context.DeadlineExceeded
			case "cancel":
				time.AfterFunc(20*time.Millisecond, cancel)
				want = context.Canceled
			case "close":
				time.AfterFunc(20*time.Millisecond, h.Close)
			}
			var got Response
			done := make(chan struct{})
			go func() {
				defer close(done)
				got, err = copyH.Exchange(ctx, []byte("measurement"), []byte("request"))
			}()
			if mode == "frame-close" || mode == "frame-cancel" {
				awaitPrivate(t, sync)
				if mode == "frame-close" {
					h.Close()
				} else {
					cancel()
					want = context.Canceled
				}
			}
			<-done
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
			checkClosed(t, h.peer, h.local, h.recipient.pin)
			if _, err := h.Exchange(t.Context(), nil, nil); err != ErrLink {
				t.Fatal("exchange replay")
			}
			if mode == "dead" {
				// The failed liveness check leaves the return and its right
				// unread. Linux may report one reset before EOF on the alias.
				var b [1]byte
				if n, err := alias.Read(b[:]); n != 0 || (err != io.EOF && !errors.Is(err, unix.ECONNRESET)) {
					t.Fatalf("expected empty alias after probe exit, got %d, %v", n, err)
				}
			}
			if mode != "success" {
				expectEOF(t, alias) // no frame header, bootstrap or request
			}
			sync.Close()
			if mode != "dead" {
				child.wait(t)
			}
		})
	}
}

func forwardPrivate(t *testing.T, sync, alias *os.File) {
	t.Helper()
	raw, err := sync.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var right *os.File
	err = raw.Read(func(fd uintptr) bool {
		var again bool
		right, again = receivePeer(fd, returnMarkerV2)
		return !again
	})
	if err != nil || right == nil {
		t.Fatal("missing substitute sender fixture")
	}
	defer right.Close()
	testReturn(t, alias, right, "sender")
}

func TestPrivateReturnVersions(t *testing.T) {
	child := startReceiptProcess(t, "idle")
	for _, v2 := range []bool{false, true} {
		sender, gate := gatePair(t)
		reserve, receiver := ReserveStrictGateV1, NewStrictGateReceiverV2
		if v2 {
			reserve, receiver = ReserveStrictGateV2, NewStrictGateReceiverV1
		}
		r, err := reserve()
		if err != nil {
			t.Fatal(err)
		}
		h, err := r.BindRecipient(child.cmd.Process.Pid, child.pin, uint32(os.Getuid()))
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		if err := h.SendPeer(ctx, sender, gateProfile, gateLine()); err != nil {
			t.Fatal(err)
		}
		if peer, err := receiver(gate).Receive(ctx); peer != nil || err != ErrLink {
			t.Fatal("accepted mismatched version")
		}
		if _, err := h.Exchange(ctx, []byte("measurement"), []byte("request")); err != ErrLink {
			t.Fatal("discarded transfer did not terminate exchange")
		}
		checkClosed(t, h.local, h.peer, h.recipient.pin)
	}
	child.wait(t)
}

// Hold the numeric credentials fixed while varying the real pidfd in a
// synthetic control buffer. The disposable right never goes over a socket.
func TestPrivateReturnPin(t *testing.T) {
	child := startReceiptProcess(t, "idle")
	r := &recipient{pin: child.pin, pid: child.cmd.Process.Pid, uid: uint32(os.Getuid())}
	for _, pid := range []int{r.pid, os.Getpid()} {
		fd, err := unix.PidfdOpen(pid, 0)
		if err != nil {
			t.Fatal(err)
		}
		right, err := unix.FcntlInt(child.gate.Fd(), unix.F_DUPFD_CLOEXEC, 0)
		if err != nil {
			unix.Close(fd)
			t.Fatal(err)
		}
		control := unix.UnixCredentials(&unix.Ucred{Pid: int32(r.pid), Uid: r.uid})
		control = append(control, unix.UnixRights(right)...)
		process := unix.UnixRights(fd)
		(*unix.Cmsghdr)(unsafe.Pointer(&process[0])).Type = unix.SCM_PIDFD
		got := r.takeReturn(append(control, process...))
		if got != -1 {
			unix.Close(got)
		}
		if (pid == r.pid && got != right) || (pid != r.pid && got != -1) {
			t.Error("wrong sender proof verdict")
		}
		for _, f := range []int{fd, right} {
			if _, err := unix.FcntlInt(uintptr(f), unix.F_GETFD, 0); err != unix.EBADF {
				unix.Close(f)
				t.Error("leaked right or pidfd")
			}
		}
	}
	child.wait(t)
}

// Exercise control cleanup without sockets. The kernel supplies distinct
// descriptors even when two rights refer to the same file description.
func TestPrivateReturnControl(t *testing.T) {
	for _, mode := range []string{"missing", "extra", "unexpected", "short"} {
		t.Run(mode, func(t *testing.T) {
			var fds [2]int
			if err := unix.Pipe2(fds[:], unix.O_CLOEXEC); err != nil {
				t.Fatal(err)
			}
			control := unix.UnixRights(fds[0])
			second := unix.UnixRights(fds[1])
			if mode != "extra" {
				(*unix.Cmsghdr)(unsafe.Pointer(&second[0])).Type = unix.SCM_PIDFD
			}
			switch mode {
			case "unexpected":
				unknown := unix.UnixCredentials(&unix.Ucred{})
				(*unix.Cmsghdr)(unsafe.Pointer(&unknown[0])).Type = -1
				control = append(control, unknown...)
			case "short":
				second = append(second, 1)
			}
			r := &recipient{}
			if r.takeReturn(append(control, second...)) != -1 {
				t.Error("accepted invalid proof")
			}
			for _, fd := range fds {
				if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err != unix.EBADF {
					unix.Close(fd)
					t.Error("leaked right or pidfd")
				}
			}
		})
	}
}
