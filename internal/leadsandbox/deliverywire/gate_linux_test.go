package deliverywire

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/evidencelink"

	"golang.org/x/sys/unix"
)

func TestStrictGatePreconditions(t *testing.T) {
	s := fixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	gate, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Close()
	defer writer.Close()
	if err := ServeStrictGateV2(ctx, gate, sum("other"), s.line); err != ErrRefused {
		t.Fatal("wrong report reached receive", err)
	}
	cancel()
	if err := ServeStrictGateV2(ctx, gate, s.c.SandboxProfileSHA256, s.line); err != context.Canceled {
		t.Fatal("lost cancellation", err)
	}
	expired, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	if err := ServeStrictGateV2(expired, gate, s.c.SandboxProfileSHA256, s.line); err != context.DeadlineExceeded {
		t.Fatal("lost caller deadline", err)
	}
	if _, err := gate.Stat(); err != nil {
		t.Fatal("closed borrowed gate", err)
	}
}

func TestStrictGateRefusesOrdinaryMarker(t *testing.T) {
	s := fixture(t)
	link, err := evidencelink.NewGateV1()
	if err != nil {
		t.Fatal(err)
	}
	defer link.Close()
	gate, probe := testGate(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := link.SendPeer(ctx, gate, s.c.SandboxProfileSHA256, s.line); err != nil {
		t.Fatal(err)
	}
	if err := ServeStrictGateV2(ctx, probe, s.c.SandboxProfileSHA256, s.line); err != evidencelink.ErrLink {
		t.Fatal("ordinary marker did not fail immediately", err)
	}
}

func testGate(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	gate := os.NewFile(uintptr(fds[0]), "holder-gate")
	child := os.NewFile(uintptr(fds[1]), "probe-gate")
	t.Cleanup(func() {
		gate.Close()
		child.Close()
	})
	return gate, child
}

func (s sample) releaseFrame(t *testing.T) []byte {
	t.Helper()
	id := s.e.Identity
	frame, err := assert.BoundReleaseFrame(assert.ReleaseBinding{
		RoleEpoch: id.Epoch, Intent: id.IntentID, Digest: s.c.SandboxProfileSHA256,
	}, s.line)
	if err != nil {
		t.Fatal(err)
	}
	return frame
}

// Only the test gate is inherited. The real V2 receiver returns a private
// endpoint, authenticates the request and replies with synthetic measurements.
func TestStrictGateChild(t *testing.T) {
	mode := os.Getenv(childMode)
	if mode != "strict" && mode != "old holder" {
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	gate := os.NewFile(3, "probe-gate")
	defer gate.Close()
	s := fixture(t)
	if _, err := gate.Write(s.line); err != nil {
		t.Fatal(err)
	}
	err := serveStrictGateV2(ctx, gate, s.c.SandboxProfileSHA256, s.line, success)
	if mode == "old holder" {
		if err != evidencelink.ErrLink {
			t.Fatal("accepted strict V1 marker", err)
		}
		if got, err := io.ReadAll(gate); err != nil || len(got) != 0 {
			t.Fatal("unexpected gate traffic after refusal", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(gate); err != nil || !bytes.Equal(got, s.releaseFrame(t)) {
		t.Fatal("release changed or consumed", err)
	}
}

func TestStrictGateDelivery(t *testing.T) {
	testStrictGate(t, "strict", evidencelink.ReserveStrictGateV2)
}

func TestStrictGateRefusesV1Marker(t *testing.T) {
	testStrictGate(t, "old holder", evidencelink.ReserveStrictGateV1)
}

func testStrictGate(t *testing.T, mode string, reserve func() (*evidencelink.StrictGateReservation, error)) {
	t.Helper()
	s := fixture(t)
	h, request, key := s.issue(t)
	bootstrap, err := MarshalBootstrap(s.c, key)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(bootstrap)
	r, err := reserve()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	gate, child := testGate(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestStrictGateChild$")
	cmd.Env = []string{childMode + "=" + mode}
	cmd.ExtraFiles = []*os.File{child}
	cmd.Stderr = os.Stderr
	var fd int
	cmd.SysProcAttr = &syscall.SysProcAttr{PidFD: &fd}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	child.Close()
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			cmd.Wait()
		}
	}()
	pin := os.NewFile(uintptr(fd), "probe-pin")
	defer pin.Close()
	link, err := r.BindRecipient(cmd.Process.Pid, pin, uint32(os.Getuid()))
	if err != nil {
		t.Fatal(err)
	}
	defer link.Close()
	line := make([]byte, len(s.line))
	if _, err := io.ReadFull(gate, line); err != nil || !bytes.Equal(line, s.line) {
		t.Fatal("missing independent report", err)
	}
	if err := link.SendPeer(ctx, gate, s.c.SandboxProfileSHA256, line); err != nil {
		t.Fatal(err)
	}
	response, err := link.Exchange(ctx, bootstrap, request)
	if mode == "old holder" {
		if err != evidencelink.ErrLink || response.Reply != nil || response.ProbeLine != nil {
			t.Fatal("mismatched gate did not fail closed", err)
		}
	} else {
		if err != nil || !bytes.Equal(response.ProbeLine, line) {
			t.Fatal("missing exact response line", err)
		}
		if got, err := h.Verify(response.Reply, line); err != nil || got != counts() {
			t.Fatal("wrong authenticated evidence", err)
		}
		if _, err := h.Verify(response.Reply, line); err != ErrRefused {
			t.Fatal("accepted replay", err)
		}
		if _, err := gate.Write(s.releaseFrame(t)); err != nil {
			t.Fatal(err)
		}
	}
	gate.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}
