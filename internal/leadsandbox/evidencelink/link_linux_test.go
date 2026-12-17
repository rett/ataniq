package evidencelink

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/leadsandbox/assert"
)

func checkClosed(t *testing.T, files ...*os.File) {
	t.Helper()
	for _, f := range files {
		if _, err := f.Stat(); !errors.Is(err, os.ErrClosed) {
			t.Error("descriptor still open")
		}
	}
}

func checkCloexec(t *testing.T, f *os.File) {
	t.Helper()
	flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), syscall.F_GETFD, 0)
	if errno != 0 || flags&syscall.FD_CLOEXEC == 0 {
		t.Fatal("descriptor lacks close-on-exec")
	}
}

func sampleResponse() Response {
	return Response{
		Reply: []byte{0, '\n', 255},
		ProbeLine: assert.EncodeLine(assert.Report{
			Version: assert.ReportVersion,
			Digest:  strings.Repeat("a", 64),
		}),
	}
}

func sampleRequest() []byte {
	return bytes.Repeat([]byte{255, 0, 1, '\n'}, MaxRequestBytes/4)
}

const helperMode = "ATANIQ_TEST_EVIDENCE_CHILD"

// TestMeasurementChild runs only in a copy of this test process. The sole
// ExtraFiles entry is fd 3. No bootstrap or evidence travels via the env,
// command line or standard streams.
func TestMeasurementChild(t *testing.T) {
	mode := os.Getenv(helperMode)
	if mode == "" {
		return
	}
	f := os.NewFile(3, "inherited")
	defer f.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	response := sampleResponse()
	switch mode {
	case "success", "refuse":
		calls := 0
		measure := func(_ context.Context, bootstrap, request []byte) (Response, error) {
			calls++
			checkCloexec(t, f)
			if string(bootstrap) != "measurement fixture" || !bytes.Equal(request, sampleRequest()) {
				t.Fatal("wrong measurement inputs")
			}
			if mode == "refuse" {
				return response, errors.New("private diagnostic")
			}
			return response, nil
		}
		err := Serve(ctx, f, measure)
		if mode == "success" && err != nil || mode == "refuse" && err != ErrLink {
			t.Fatal("unexpected Serve result")
		}
		checkClosed(t, f)
		if Serve(ctx, f, measure) != ErrLink || calls != 1 {
			t.Fatal("child endpoint reused")
		}
	case "oversize", "extra", "hang":
		if err := f.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := toChild.read(f); err != nil {
			t.Fatal(err)
		}
		wire := encoded(response.Reply, response.ProbeLine)
		switch mode {
		case "oversize":
			wire = binary.BigEndian.AppendUint32(nil, MaxReplyBytes+1)
		case "extra":
			wire = append(wire, []byte("private trailer")...)
		}
		if _, err := f.Write(wire); err != nil {
			t.Fatal(err)
		}
		if mode == "hang" {
			// Signal only that the end marker was sent. Withhold EOF.
			if _, err := os.Stdout.Write([]byte{1}); err != nil {
				t.Fatal(err)
			}
			time.Sleep(15 * time.Second)
			t.Fatal("holder failed to cancel")
		}
	default:
		t.Fatal("unknown helper mode")
	}
}

func newPair(t *testing.T) (*Holder, *os.File) {
	t.Helper()
	h, peer, err := New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	checkCloexec(t, h.local)
	checkCloexec(t, peer)
	return h, peer
}

func TestInheritedExchange(t *testing.T) {
	for _, mode := range []string{"success", "refuse", "oversize", "extra", "hang"} {
		t.Run(mode, func(t *testing.T) {
			h, peer := newPair(t)
			copyOfHolder := *h
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			guard, stop := context.WithTimeout(t.Context(), 12*time.Second)
			defer stop()
			cmd := exec.CommandContext(guard, exe, "-test.run=^TestMeasurementChild$")
			cmd.ExtraFiles = []*os.File{peer}
			cmd.Env = []string{helperMode + "=" + mode}
			cmd.Stderr = os.Stderr
			ctx, cancel := context.WithCancelCause(guard)
			defer cancel(nil)
			var ready io.ReadCloser
			if mode == "hang" {
				ready, err = cmd.StdoutPipe()
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			if ready != nil {
				go func() {
					var one [1]byte
					if _, err := io.ReadFull(ready, one[:]); err == nil && one[0] == 1 {
						cancel(errors.New("private cancellation cause"))
					}
				}()
			}
			got, err := h.Exchange(ctx, []byte("measurement fixture"), sampleRequest())
			checkClosed(t, peer, h.local)
			if mode == "hang" {
				cmd.Process.Kill()
			}
			wait := cmd.Wait()
			if mode != "hang" && wait != nil {
				t.Fatal(wait)
			}
			if _, again := copyOfHolder.Exchange(ctx, []byte("a"), []byte("b")); again != ErrLink {
				t.Fatal("second exchange accepted")
			}
			if mode == "success" {
				want := sampleResponse()
				if err != nil || !bytes.Equal(got.Reply, want.Reply) || !bytes.Equal(got.ProbeLine, want.ProbeLine) {
					t.Fatal("round trip failed")
				}
				return
			}
			wantErr := ErrLink
			if mode == "hang" {
				wantErr = context.Canceled
			}
			if err != wantErr || got.Reply != nil || got.ProbeLine != nil {
				t.Fatal("failure exposed data or wrong error")
			}
		})
	}
}

func TestChildRefusesBeforeMeasurement(t *testing.T) {
	wire := encoded([]byte("private"), []byte("request"))
	for _, tc := range []struct {
		name  string
		input []byte
		want  error
	}{
		{"oversize", binary.BigEndian.AppendUint32(nil, MaxBootstrapBytes+1), ErrLink},
		{"trailing", append(bytes.Clone(wire), 1), ErrLink},
		{"no EOF", wire, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, peer := newPair(t)
			if _, err := h.local.Write(tc.input); err != nil {
				t.Fatal(err)
			}
			if tc.want != context.DeadlineExceeded && !finishWrite(h.local) {
				t.Fatal("half-close failed")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
			defer cancel()
			err := Serve(ctx, peer, func(context.Context, []byte, []byte) (Response, error) {
				t.Fatal("measured incomplete or invalid request")
				return Response{}, nil
			})
			if err != tc.want {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			checkClosed(t, peer)
		})
	}
}

func TestHolderCleanup(t *testing.T) {
	h, peer := newPair(t)
	h.Close() // No child started.
	h.Close()
	checkClosed(t, h.local, peer)

	h, peer = newPair(t)
	if _, err := h.Exchange(t.Context(), nil, []byte("request")); err != ErrLink {
		t.Fatal("accepted missing bootstrap")
	}
	checkClosed(t, h.local, peer)

	h, peer = newPair(t)
	// Keep a silent peer open to force a blocked write.
	fd, _, errno := syscall.Syscall(syscall.SYS_FCNTL, peer.Fd(), syscall.F_DUPFD_CLOEXEC, 3)
	if errno != 0 {
		t.Fatal(errno)
	}
	defer syscall.Close(int(fd))
	if err := syscall.SetsockoptInt(int(h.local.Fd()), syscall.SOL_SOCKET, syscall.SO_SNDBUF, 4096); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, err := h.Exchange(ctx, []byte("private"), sampleRequest()); err != context.DeadlineExceeded {
		t.Fatal("silent peer did not time out")
	}
	checkClosed(t, h.local, peer)
}
