package launchcommit

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/delivery"
	"ataniq/internal/leadsandbox/deliverywire"
	"ataniq/internal/leadsandbox/evidencelink"

	"golang.org/x/sys/unix"
)

func (x trial) agreement() sandboxstart.LaunchEvidence {
	g := sandboxstart.NewLaunchGate(x.f.Binding, sandboxstart.LaunchIntent{Want: x.derived.Want})
	g.Agreed(x.f.Binding, x.derived.Want, string(x.derived.Payload))
	return g.Evidence()
}

func TestStrictDeliveryACK(t *testing.T) {
	x := newTrial(t)
	s := prepared(t, x)
	match := func(ack sandboxstart.LaunchEvidence) bool {
		return s.matchesACK(ack, x.f.Binding, x.c.Payload)
	}
	if !match(x.agreement()) {
		t.Fatal("lost exact agreement")
	}
	waiver := sandboxstart.NewLaunchGate(x.f.Binding, sandboxstart.LaunchIntent{})
	waiver.WaivedProof()
	if match(sandboxstart.LaunchEvidence{}) || match(waiver.Evidence()) {
		t.Fatal("missing or proof-only ACK accepted")
	}
	for _, mode := range []string{"binding", "requirements", "payload"} {
		other := x
		switch mode {
		case "binding":
			other.f.Binding.Holder.Store = "another-store"
		case "requirements":
			other.derived.Want.Session = !other.derived.Want.Session
		case "payload":
			other.derived.Payload = append(bytes.Clone(x.c.Payload), ' ')
			other.derived.Want.SpecDigest = sum(other.derived.Payload)
		}
		if ack := other.agreement(); ack == (sandboxstart.LaunchEvidence{}) || match(ack) {
			t.Fatal("expected a distinct valid agreement", mode)
		}
	}
	for _, empty := range []*StrictGateReservation{nil, {}} {
		empty.Close()
		if h, err := empty.Bind(t.Context(), x.agreement(), x.c, x.f, x.secret, nil, nil); h != nil || err != deliverywire.ErrRefused {
			t.Fatal("empty reservation bound")
		}
	}
}

func reserveGate(t *testing.T) *StrictGateReservation {
	t.Helper()
	r, err := ReserveStrictGateV2()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

func TestStrictDeliveryBindRefusal(t *testing.T) {
	x := newTrial(t)
	child := startGateProbe(t, "idle")
	for _, mode := range []string{"closed", "ack", "candidate", "facts", "gate", "pidfd", "missing", "spent", "observer", "identity", "stale"} {
		t.Run(mode, func(t *testing.T) {
			r := reserveGate(t)
			alias := *r
			ack, c, f := x.agreement(), x.c, x.f
			var gate syscall.Conn = child.gate
			launcher := syntheticLauncher(t, x.f, child.pid())
			source := child.pin
			var want error = deliverywire.ErrRefused
			switch mode {
			case "closed":
				alias.Close()
			case "ack":
				ack = sandboxstart.LaunchEvidence{}
			case "candidate":
				c.Payload = nil
				want = ErrInvalid
			case "facts":
				f.ActualHelloSHA256 = sum(nil)
				want = ErrInvalid
			case "gate":
				gate = nil
			case "pidfd":
				source = child.gate
				want = evidencelink.ErrLink
			case "identity":
				launcher.got.child.execGeneration++
				want = evidencelink.ErrLink
			case "stale":
				launcher.want.launch.holderNonce = sum(nil)
				launcher.got.child = launcher.want
			}
			pin, owned := launcher.issue(t, source)
			copyPin := *pin
			switch mode {
			case "missing":
				pin.Close()
				pin = nil
			case "spent":
				copyPin.Close()
			case "observer":
				pin.pending.Load().observe = nil
			}
			if h, err := r.Bind(t.Context(), ack, c, f, x.secret, gate, pin); h != nil || err != want {
				h.Close()
				t.Fatal("wrong bind refusal", err)
			}
			requireClosed(t, owned)
			if copyPin.take() != nil {
				t.Fatal("refusal did not spend pin")
			}
			fresh, duplicate := launcher.issue(t, child.pin)
			if h, err := alias.Bind(t.Context(), x.agreement(), x.c, x.f, x.secret, child.gate, fresh); h != nil || err != deliverywire.ErrRefused {
				h.Close()
				t.Fatal("retried failed bind", err)
			}
			requireClosed(t, duplicate)
		})
	}
	child.wait(t)
}

func gateRelease(t *testing.T, line []byte) []byte {
	t.Helper()
	f := newTrial(t).f
	frame, err := assert.BoundReleaseFrame(assert.ReleaseBinding{
		RoleEpoch: f.Binding.Epoch, Intent: f.Binding.Intent, Digest: f.SandboxProfileDigest,
	}, line)
	if err != nil {
		t.Fatal(err)
	}
	return frame
}

func expectGateEOF(t *testing.T, file *os.File) {
	t.Helper()
	var b [1]byte
	if n, err := file.Read(b[:]); n != 0 || err != io.EOF {
		t.Fatal("expected EOF without a single byte", n, err)
	}
}

// Model another reader peeking the right without consuming the handoff.
func peekRendezvous(t *testing.T, gate *os.File) *os.File {
	t.Helper()
	raw, err := gate.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var marker [1]byte
	control := make([]byte, unix.CmsgSpace(4))
	var n, size, flags int
	var recvErr error
	err = raw.Read(func(fd uintptr) bool {
		n, size, flags, _, recvErr = unix.Recvmsg(int(fd), marker[:], control,
			unix.MSG_PEEK|unix.MSG_DONTWAIT|unix.MSG_CMSG_CLOEXEC)
		return recvErr != unix.EAGAIN
	})
	if err != nil || recvErr != nil || n != 1 || flags&unix.MSG_CTRUNC != 0 {
		t.Fatal("missing rendezvous", err, recvErr)
	}
	msgs, err := unix.ParseSocketControlMessage(control[:size])
	if err != nil || len(msgs) != 1 {
		t.Fatal("missing control message", err)
	}
	rights, err := unix.ParseUnixRights(&msgs[0])
	if err != nil || len(rights) != 1 {
		t.Fatal("expected one rendezvous", err)
	}
	return os.NewFile(uintptr(rights[0]), "rendezvous-alias")
}

// The child inherits only the private gate. Even a substitute process
// running this same binary as the same user must see no bootstrap bytes.
func TestStrictDeliveryChild(t *testing.T) {
	mode := os.Getenv(probeMode)
	if mode == "" {
		return
	}
	gate := os.NewFile(3, "probe-gate")
	defer gate.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if mode == "idle" {
		expectGateEOF(t, gate)
		return
	}
	line := processReport(mode)
	if _, err := gate.Write(line); err != nil {
		t.Fatal(err)
	}
	switch mode {
	case "profile", "failed", "space", "cancelled", "closed", "send failure":
		expectGateEOF(t, gate)
		return
	case "old receiver":
		if peer, err := evidencelink.NewStrictGateReceiverV1(gate).Receive(ctx); peer != nil || err != evidencelink.ErrLink {
			t.Fatal("V1 receiver accepted handoff", err)
		}
		expectGateEOF(t, gate)
		return
	}
	var alias *os.File
	if mode == "alias" {
		alias = peekRendezvous(t, gate)
		defer alias.Close()
	}
	peer, err := evidencelink.NewStrictGateReceiverV2(gate).Receive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	switch mode {
	case "substitute", "uid", "gid", "recheck":
		expectGateEOF(t, peer)
	case "cancel", "close", "deadline":
		// Wait for the complete request and hold the response until the
		// holder abandons the in-flight exchange.
		if n, err := io.Copy(io.Discard, peer); err != nil || n == 0 {
			t.Fatal("missing request", err)
		}
		if _, err := os.Stdout.Write([]byte{1}); err != nil {
			t.Fatal(err)
		}
	case "success", "alias", "changed", "replay", "admitted":
		err := evidencelink.Serve(ctx, peer, func(_ context.Context, bootstrap, request []byte) (evidencelink.Response, error) {
			if mode == "changed" {
				line = probeReport("different")
			}
			if mode == "replay" {
				stale := prepared(t, newTrial(t))
				bootstrap, request = stale.bootstrap, stale.request
			}
			return evidencelink.Response{Reply: syntheticReply(bootstrap, request, line), ProbeLine: line}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		requireClosed(t, peer)
		if alias != nil {
			expectGateEOF(t, alias)
		}
		if mode == "success" || mode == "alias" {
			if got, err := io.ReadAll(gate); err != nil || !bytes.Equal(got, gateRelease(t, line)) {
				t.Fatal("lost or altered release", err)
			}
			return
		}
	default:
		t.Fatal("unknown strict gate scenario")
	}
	expectGateEOF(t, gate)
}

type gateProbe struct {
	cmd       *exec.Cmd
	gate, pin *os.File
	ready     io.Reader
}

func startGateProbe(t *testing.T, mode string) *gateProbe {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	gate := os.NewFile(uintptr(fds[0]), "holder-gate")
	t.Cleanup(func() { gate.Close() })
	child := os.NewFile(uintptr(fds[1]), "probe-gate")
	defer child.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestStrictDeliveryChild$")
	cmd.Env = []string{probeMode + "=" + mode}
	cmd.ExtraFiles = []*os.File{child}
	cmd.Stderr = os.Stderr
	var fd int
	cmd.SysProcAttr = &syscall.SysProcAttr{PidFD: &fd}
	ready, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pin := os.NewFile(uintptr(fd), "test-pin")
	t.Cleanup(func() {
		pin.Close()
		if cmd.ProcessState == nil {
			cancel()
			cmd.Wait()
		}
	})
	return &gateProbe{cmd, gate, pin, ready}
}

func (p *gateProbe) pid() int { return p.cmd.Process.Pid }

func (p *gateProbe) wait(t *testing.T) {
	t.Helper()
	p.gate.Close()
	if err := p.cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestStrictDeliveryProcess(t *testing.T) {
	if !unprivilegedPeer(t) {
		return
	}
	for _, mode := range []string{"success", "alias", "changed", "replay", "old receiver", "substitute", "uid", "gid",
		"profile", "failed", "space", "cancelled", "closed", "send failure", "cancel", "close", "deadline"} {
		t.Run(mode, func(t *testing.T) {
			success := mode == "success" || mode == "alias"
			r := reserveGate(t)
			x := newTrial(t)
			m := x.matchInputs(t)
			probe := startGateProbe(t, mode)
			expected := probe
			if mode == "substitute" {
				expected = startGateProbe(t, "idle")
			}
			launcher := peerLauncher(t, x.f, expected.pid())
			if mode == "uid" {
				launcher.want.uid++
				launcher.got.child.uid++
			}
			if mode == "gid" {
				launcher.want.gid++
				launcher.got.child.gid++
			}
			pin, owned := launcher.issue(t, expected.pin)
			copyPin := *pin
			alias := *r
			h, err := r.Bind(t.Context(), x.agreement(), x.c, x.f, x.secret, probe.gate, pin)
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			requireClosed(t, owned)
			if retry, err := alias.Bind(t.Context(), x.agreement(), x.c, x.f, x.secret, probe.gate, &copyPin); retry != nil || err != deliverywire.ErrRefused {
				retry.Close()
				t.Fatal("bound one reservation twice", err)
			}
			alias.Close()
			expected.pin.Close()
			clear(x.secret)
			clear(x.c.Payload)
			if !m.matches(h) {
				t.Fatal("lost negotiated requirements")
			}
			line := make([]byte, len(processReport(mode)))
			if _, err := io.ReadFull(probe.gate, line); err != nil || !bytes.Equal(line, processReport(mode)) {
				t.Fatal("missing independent report", err)
			}
			timeout := 5 * time.Second
			if mode == "deadline" {
				timeout = time.Second
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			copyH := *h
			switch mode {
			case "closed":
				copyH.Close()
			case "cancelled":
				cancel()
			case "send failure":
				if err := unix.Shutdown(int(probe.gate.Fd()), unix.SHUT_WR); err != nil {
					t.Fatal(err)
				}
			}
			done := make(chan error, 1)
			go func() {
				got, err := h.Exchange(ctx, line)
				want := delivery.Evidence{}
				if success {
					want = delivery.Evidence{Files: 6, Folders: 1, Stores: 1, Bytes: 17}
				}
				if got != want {
					t.Error("wrong evidence", err)
				}
				done <- err
			}()
			if mode == "cancel" || mode == "close" || mode == "deadline" {
				var b [1]byte
				if _, err := io.ReadFull(probe.ready, b[:]); err != nil || b[0] != 1 {
					t.Fatal("child did not receive request", err)
				}
				if mode == "cancel" {
					cancel()
				} else if mode == "close" {
					copyH.Close()
				}
			}
			err = <-done
			if (err == nil) != success || (err == context.DeadlineExceeded) != (mode == "deadline") {
				t.Fatal("unexpected exchange result", err)
			}
			if (mode == "cancel" || mode == "cancelled") && err != context.Canceled {
				t.Fatal("lost cancellation", err)
			}
			if (mode == "send failure" || mode == "uid" || mode == "gid" || mode == "substitute" || mode == "old receiver") && err != evidencelink.ErrLink {
				t.Fatal("expected transport refusal", err)
			}
			if success && launcher.calls != 2 || (mode == "uid" || mode == "gid" || mode == "substitute") && launcher.calls != 1 {
				t.Fatal("observation outside authenticated handoff", launcher.calls)
			}
			if (mode == "changed" || mode == "replay") && err != deliverywire.ErrRefused {
				t.Fatal("expected verification refusal", err)
			}
			if _, err := copyH.Exchange(ctx, line); err != deliverywire.ErrRefused || m.matches(h) {
				t.Fatal("reused strict exchange")
			}
			if !bytes.Equal(h.state.bootstrap, make([]byte, len(h.state.bootstrap))) ||
				!bytes.Equal(h.state.request, make([]byte, len(h.state.request))) {
				t.Fatal("retained private buffers")
			}
			h.Close()
			if _, err := probe.gate.Stat(); err != nil {
				t.Fatal("closed borrowed gate", err)
			}
			if success {
				if _, err := probe.gate.Write(gateRelease(t, line)); err != nil {
					t.Fatal(err)
				}
			}
			probe.wait(t)
			if expected != probe {
				expected.wait(t)
			}
		})
	}
}
