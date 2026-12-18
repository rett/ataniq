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

	"ataniq/internal/leadsandbox/delivery"
	"ataniq/internal/leadsandbox/deliverywire"
	"ataniq/internal/leadsandbox/evidencelink"
)

const probeMode = "ATANIQ_TEST_DELIVERY_PROBE"

func processReport(mode string) []byte {
	line := probeReport("original")
	switch mode {
	case "empty":
		return nil
	case "profile":
		return reportForProfile("other sandbox plan", "original")
	case "failed", "unchecked":
		status := "failed"
		if mode == "unchecked" {
			status = "not-checked"
		}
		return bytes.Replace(line, []byte(`"ok"`), []byte(`"`+status+`"`), 1)
	case "CRLF":
		return bytes.Replace(line, []byte("\n"), []byte("\r\n"), 1)
	case "space":
		return bytes.Replace(line, []byte("{"), []byte("{ "), 1)
	case "missing LF":
		return line[:len(line)-1]
	}
	return line
}

func requireClosed(t *testing.T, file *os.File) {
	t.Helper()
	if _, err := file.Stat(); err == nil {
		t.Fatal("descriptor still open")
	}
}

// Only a copy of this test process runs as the trusted probe. The env names
// a scenario. The independent report goes to a pipe, the exchange to fd 3.
func TestDeliveryChild(t *testing.T) {
	mode := os.Getenv(probeMode)
	if mode == "" {
		return
	}
	peer := os.NewFile(3, "measurement")
	defer peer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	line := processReport(mode)
	if _, err := os.Stdout.Write(line); err != nil {
		t.Fatal(err)
	}
	switch mode {
	case "negative":
		// A valid independent report lets the request through. The real
		// responder must still reject a different local profile before measuring.
		if err := deliverywire.ServeDelivery(ctx, peer, processReport("profile")); err != evidencelink.ErrLink {
			t.Fatal("expected profile refusal", err)
		}
	case "profile", "failed", "unchecked", "CRLF", "space", "missing LF", "closed", "negotiation", "cancelled":
		var b [1]byte
		if n, err := peer.Read(b[:]); n != 0 || err != io.EOF {
			t.Fatal("expected EOF without even the first bootstrap byte", n, err)
		}
		if err := deliverywire.ServeDelivery(ctx, peer, line); err != evidencelink.ErrLink {
			t.Fatal("expected abandoned link", err)
		}
	case "success", "substitute", "replay", "late cancellation":
		err := evidencelink.Serve(ctx, peer, func(_ context.Context, bootstrap, request []byte) (evidencelink.Response, error) {
			if mode == "late cancellation" {
				// Hold a real request until the parent cancels the exchange.
				if _, err := os.Stdout.Write([]byte{1}); err != nil {
					t.Fatal(err)
				}
				var b [1]byte
				if n, err := os.Stdin.Read(b[:]); n != 0 || err != io.EOF {
					t.Fatal("missing cancellation signal", err)
				}
			}
			if mode == "substitute" {
				line = probeReport("different")
			}
			if mode == "replay" {
				stale := prepared(t, newTrial(t))
				bootstrap, request = stale.bootstrap, stale.request
			}
			return evidencelink.Response{Reply: syntheticReply(bootstrap, request, line), ProbeLine: line}, nil
		})
		if err != nil && !(mode == "late cancellation" && err == evidencelink.ErrLink) {
			t.Fatal(err)
		}
	default:
		t.Fatal("unknown scenario")
	}
	requireClosed(t, peer)
	if deliverywire.ServeDelivery(ctx, peer, line) == nil {
		t.Fatal("reused inherited peer")
	}
}

func newExchange(t *testing.T) (*DeliveryExchange, *os.File, matchInputs) {
	t.Helper()
	x := newTrial(t)
	m := x.matchInputs(t)
	h, peer, err := NewDeliveryExchange(x.c, x.f, x.secret)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	clear(x.secret)
	clear(x.c.Wrapper)
	clear(x.c.Manifest)
	clear(x.c.Payload)
	return h, peer, m
}

func checkSpent(t *testing.T, h *DeliveryExchange, peer *os.File) {
	t.Helper()
	requireClosed(t, peer)
	if got, err := h.Exchange(t.Context(), probeReport("original")); err == nil || got != (delivery.Evidence{}) {
		t.Fatal("spent attempt returned evidence")
	}
	if !bytes.Equal(h.state.bootstrap, make([]byte, len(h.state.bootstrap))) {
		t.Fatal("retained measurement key")
	}
	h.Close()
	h.Close()
}

func TestDeliveryProcess(t *testing.T) {
	for _, mode := range []string{"success", "negative", "profile", "failed", "unchecked", "CRLF", "space", "missing LF",
		"closed", "negotiation", "cancelled", "late cancellation", "substitute", "replay"} {
		t.Run(mode, func(t *testing.T) {
			h, peer, m := newExchange(t)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDeliveryChild$")
			cmd.Env = []string{probeMode + "=" + mode}
			cmd.ExtraFiles = []*os.File{peer}
			cmd.Stderr = os.Stderr
			signal, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			report, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err = cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := cmd.Wait(); err != nil {
					t.Error(err)
				}
			}()
			want := processReport(mode)
			line := make([]byte, len(want))
			if _, err = io.ReadFull(report, line); err != nil || !bytes.Equal(line, want) {
				cancel()
				t.Fatal("missing independent report", err)
			}

			if !m.matches(h) {
				h.Close()
				t.Fatal("fresh attempt did not match")
			}
			if mode == "negotiation" || mode == "closed" {
				alias := *h
				if mode == "negotiation" {
					other := m
					other.want.Session = false
					if other.matches(&alias) {
						t.Error("mismatched negotiation accepted")
					}
				}
				alias.Close()
			}
			// Even racing value copies can consume the request only once.
			attempt, abandon := context.WithCancel(ctx)
			defer abandon()
			if mode == "cancelled" {
				abandon()
			}
			matched := make(chan struct{})
			go func(alias DeliveryExchange) {
				defer close(matched)
				for range 16 {
					m.matches(&alias)
				}
			}(*h)
			type result struct {
				got delivery.Evidence
				err error
			}
			results := make(chan result, 8)
			for range cap(results) {
				copyOfHolder := *h
				go func() {
					got, err := copyOfHolder.Exchange(attempt, line)
					results <- result{got, err}
				}()
			}
			if mode == "late cancellation" {
				var b [1]byte
				if _, err := io.ReadFull(report, b[:]); err != nil || b[0] != 1 || m.matches(h) {
					cancel()
					t.Fatal("expected a consumed, in-flight request", err)
				}
				abandon()
				signal.Close()
			}
			successes := 0
			cancelled := 0
			for range cap(results) {
				r := <-results
				if r.err == context.Canceled {
					cancelled++
				}
				if r.err == nil {
					successes++
					if r.got != (delivery.Evidence{Files: 6, Folders: 1, Stores: 1, Bytes: 17}) {
						t.Error("wrong counts")
					}
				} else if r.got != (delivery.Evidence{}) {
					t.Error("evidence on error")
				}
			}
			<-matched
			if m.matches(h) || (mode == "late cancellation" || mode == "cancelled") && cancelled != 1 {
				t.Fatal("attempt still available or missing cancellation", cancelled)
			}
			if mode == "success" && successes != 1 || mode != "success" && successes != 0 {
				t.Fatal("unexpected successes", successes)
			}
			checkSpent(t, h, peer)
		})
	}
}

func TestDeliveryPairCleanup(t *testing.T) {
	h, peer, _ := newExchange(t)
	h.Close() // child start failed
	checkSpent(t, h, peer)

	for _, mode := range []string{"cancel", "close", "deadline"} {
		t.Run(mode, func(t *testing.T) {
			h, peer, _ := newExchange(t)
			// Model inheritance for a stalled child without spawning it.
			fd, _, errno := syscall.Syscall(syscall.SYS_FCNTL, peer.Fd(), syscall.F_DUPFD_CLOEXEC, 3)
			if errno != 0 {
				t.Fatal(errno)
			}
			child := os.NewFile(fd, "stalled")
			defer child.Close()
			guard, stop := context.WithTimeout(t.Context(), 5*time.Second)
			defer stop()
			timeout := 4 * time.Second
			if mode == "deadline" {
				timeout = 250 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(guard, timeout)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				got, err := h.Exchange(ctx, probeReport("original"))
				if got != (delivery.Evidence{}) {
					t.Error("late evidence")
				}
				done <- err
			}()
			var called bool
			err := evidencelink.Serve(guard, child, func(_ context.Context, bootstrap, request []byte) (evidencelink.Response, error) {
				called = true
				switch mode {
				case "cancel":
					cancel()
				case "close":
					h.Close()
				case "deadline":
					<-ctx.Done()
				}
				line := probeReport("original")
				return evidencelink.Response{Reply: syntheticReply(bootstrap, request, line), ProbeLine: line}, nil
			})
			if !called || err != nil && err != evidencelink.ErrLink {
				t.Error("stalled probe failed", err)
			}
			failure := <-done
			if failure == nil || mode == "cancel" && failure != context.Canceled || mode == "deadline" && failure != context.DeadlineExceeded {
				t.Fatal("wrong terminal result", failure)
			}
			requireClosed(t, child)
			checkSpent(t, h, peer)
		})
	}
}
