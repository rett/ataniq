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
		if h, err := empty.Bind(x.agreement(), x.c, x.f, x.secret, nil, 0, nil, 0); h != nil || err != deliverywire.ErrRefused {
			t.Fatal("empty reservation bound")
		}
	}
}

func reserveGate(t *testing.T) *StrictGateReservation {
	t.Helper()
	r, err := ReserveStrictGateV1()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

func TestStrictDeliveryBindRefusal(t *testing.T) {
	x := newTrial(t)
	child := startGateProbe(t, "idle")
	for _, mode := range []string{"closed", "ack", "candidate", "facts", "gate", "pidfd"} {
		t.Run(mode, func(t *testing.T) {
			r := reserveGate(t)
			alias := *r
			ack, c, f := x.agreement(), x.c, x.f
			var gate syscall.Conn = child.gate
			pin := child.pin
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
				pin = child.gate
				want = evidencelink.ErrLink
			}
			if h, err := r.Bind(ack, c, f, x.secret, gate, child.pid(), pin, uint32(os.Getuid())); h != nil || err != want {
				h.Close()
				t.Fatal("wrong bind refusal", err)
			}
			if h, err := alias.Bind(x.agreement(), x.c, x.f, x.secret, child.gate, child.pid(), child.pin, uint32(os.Getuid())); h != nil || err != deliverywire.ErrRefused {
				h.Close()
				t.Fatal("retried failed bind", err)
			}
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
	}
	peer, err := evidencelink.NewStrictGateReceiverV1(gate).Receive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	switch mode {
	case "substitute", "uid":
		expectGateEOF(t, peer)
	case "cancel", "close":
		// Wait for the complete request and hold the response until the
		// holder abandons the in-flight exchange.
		if n, err := io.Copy(io.Discard, peer); err != nil || n == 0 {
			t.Fatal("missing request", err)
		}
		if _, err := os.Stdout.Write([]byte{1}); err != nil {
			t.Fatal(err)
		}
	case "success", "changed":
		err := evidencelink.Serve(ctx, peer, func(_ context.Context, bootstrap, request []byte) (evidencelink.Response, error) {
			if mode == "changed" {
				line = probeReport("different")
			}
			return evidencelink.Response{Reply: syntheticReply(bootstrap, request, line), ProbeLine: line}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if mode == "success" {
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
	for _, mode := range []string{"success", "changed", "substitute", "uid", "profile", "failed", "space",
		"cancelled", "closed", "send failure", "cancel", "close"} {
		t.Run(mode, func(t *testing.T) {
			r := reserveGate(t)
			x := newTrial(t)
			m := x.matchInputs(t)
			probe := startGateProbe(t, mode)
			expected := probe
			if mode == "substitute" {
				expected = startGateProbe(t, "idle")
			}
			uid := uint32(os.Getuid())
			if mode == "uid" {
				uid ^= 1
			}
			alias := *r
			h, err := r.Bind(x.agreement(), x.c, x.f, x.secret, probe.gate, expected.pid(), expected.pin, uid)
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			if retry, err := alias.Bind(x.agreement(), x.c, x.f, x.secret, probe.gate, expected.pid(), expected.pin, uid); retry != nil || err != deliverywire.ErrRefused {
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
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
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
				if mode == "success" {
					want = delivery.Evidence{Files: 6, Folders: 1, Stores: 1, Bytes: 17}
				}
				if got != want {
					t.Error("wrong evidence", err)
				}
				done <- err
			}()
			if mode == "cancel" || mode == "close" {
				var b [1]byte
				if _, err := io.ReadFull(probe.ready, b[:]); err != nil || b[0] != 1 {
					t.Fatal("child did not receive request", err)
				}
				if mode == "cancel" {
					cancel()
				} else {
					copyH.Close()
				}
			}
			err = <-done
			if (err == nil) != (mode == "success") || err == context.DeadlineExceeded {
				t.Fatal("unexpected exchange result", err)
			}
			if (mode == "cancel" || mode == "cancelled") && err != context.Canceled {
				t.Fatal("lost cancellation", err)
			}
			if (mode == "send failure" || mode == "uid" || mode == "substitute") && err != evidencelink.ErrLink {
				t.Fatal("expected transport refusal", err)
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
			if mode == "success" {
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
