//go:build linux && ataniq_devlaunch

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/hookport"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
)

const testProbeDiagnostic = "ataniq-probe: managed-start: inputs-refused (step workspace-lock)"

func TestDevRefusingWorkload(t *testing.T) {
	if line := os.Getenv("ATANIQ_TEST_REFUSING_WORKLOAD"); line != "" {
		fmt.Fprintln(os.Stderr, line)
		fmt.Fprintln(os.Stderr, "private second line")
		os.Exit(98)
	}
}

func TestDevHolderReportsWorkloadRefusal(t *testing.T) {
	t.Run("starter refused", func(t *testing.T) {
		testDevWorkloadRefusal(t, testProbeDiagnostic, false, false)
	})
	t.Run("exited before connection", func(t *testing.T) {
		testDevWorkloadRefusal(t, "ataniq-probe: managed-start: start-peer: nothing listens on the start socket", true, false)
	})
	t.Run("full journal", func(t *testing.T) {
		testDevWorkloadRefusal(t, testProbeDiagnostic, false, true)
	})
}

func devDiagnosticRig(t *testing.T, journal *os.File) *srig {
	t.Helper()
	r := newSRig(t, newMFix(t))
	// This test exercises the terminal and the handoff. No peer needs to
	// connect to start.sock for the injected start sequence.
	tweak := r.tweak
	r.tweak = func(d *deps) {
		tweak(d)
		d.stderr = journal
		d.managed.listen = func(string, string, hookport.Managed) (net.Listener, error) {
			return &net.UnixListener{}, nil
		}
		d.managed.gateStat = func(_ int, _ string, st *unix.Stat_t) error {
			st.Mode = unix.S_IFSOCK
			return nil
		}
	}
	return r
}

func testDevWorkloadRefusal(t *testing.T, line string, beforeConnection, fullJournal bool) {
	t.Helper()
	journal, reader := journalPair(t)
	r := devDiagnosticRig(t, journal)
	reason := "starter-refused: the managed start was refused; nothing was released"
	if beforeConnection {
		reason = "stopped: the terminal ended before the start; nothing was started"
	}
	ordinary := "ataniq-holder: refused: start-refused: " + reason + "\n"
	var padding string
	if fullJournal {
		// Fill with individual sends the size of the ordinary refusal. Free
		// exactly one send for that refusal. Leave the peer idle until exit.
		packet := bytes.Repeat([]byte{'x'}, len(ordinary))
		var sent int
		for {
			err := unix.Sendmsg(int(journal.Fd()), packet, nil, nil, unix.MSG_DONTWAIT|unix.MSG_NOSIGNAL)
			if errors.Is(err, unix.EAGAIN) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			sent++
		}
		if sent == 0 {
			t.Fatal("journal had no room for the ordinary refusal")
		}
		if _, err := io.ReadFull(reader, packet); err != nil {
			t.Fatal(err)
		}
		padding = strings.Repeat(string(packet), sent-1)
	}
	exited := make(chan struct{})
	r.start = func(_ *srig, _ context.Context, cfg sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error) {
		<-exited
		return refuseStart(cfg, wire.StartStarterRefused)
	}
	r.serving()
	if !beforeConnection {
		r.open(serve.ProvenAgreement)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestDevRefusingWorkload$")
	cmd.Env = append(os.Environ(), "ATANIQ_TEST_REFUSING_WORKLOAD="+line)
	cmd.Stderr = r.slave
	var exit *exec.ExitError
	err := cmd.Run()
	close(exited)
	if !errors.As(err, &exit) || exit.ExitCode() != 98 {
		t.Fatalf("workload exit: %v", err)
	}
	if beforeConnection {
		r.slave.Close() // the session sees the hangup while awaiting proof
	}
	if got := r.ended(); got != exitRefuse {
		t.Fatalf("holder exit %d", got)
	}
	want := ordinary
	if !fullJournal {
		// The ordinary line first; then the failing step and error of the
		// managed error (the fake start's own), then the workload's line.
		if !beforeConnection { // a stop before the start has no managed error
			want += "ataniq-holder: dev: refused at test: refused by the test\n"
		}
		want += "ataniq-holder: dev: the workload said: " + line + "\n"
	}
	if got := strings.TrimPrefix(readJournal(t, journal, reader), padding); got != want {
		t.Fatalf("holder stderr %q, want %q", got, want)
	}
}

// Keep RunHolder in progress after its release decision, as it can be
// while awaiting the gate's EOF. The application can already write then.
func TestDevRefusalCaptureStopsAtRelease(t *testing.T) {
	for _, pre := range []string{"", "partial probe line"} {
		t.Run(fmt.Sprintf("prefix-%d", len(pre)), func(t *testing.T) {
			w, reader := journalPair(t)
			r := devDiagnosticRig(t, w)
			setOwnExe(t, devHolderExe(), nil)
			managedRelease = devManagedRelease
			released := make(chan error, 1)
			finish := make(chan struct{})

			r.start = func(_ *srig, ctx context.Context, cfg sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error) {
				r.config().StatusServed(wire.StartJudged)
				err := cfg.Release.Release(ctx, devRequest(assert.StatusOK, ""))
				released <- err
				select {
				case <-finish:
				case <-t.Context().Done():
				}
				return sandboxstart.HolderStarted{}, err
			}
			r.serving()
			chunks := make(chan string, 64)
			unsub, err := r.config().Session.Subscribe(func(_ uint64, b []byte) { chunks <- string(b) })
			if err != nil {
				t.Fatal(err)
			}
			defer unsub()
			relay := func(payload string) {
				t.Helper()
				if _, err := io.WriteString(r.slave, payload); err != nil {
					t.Fatal(err)
				}
				var got string
				timeout := time.After(5 * time.Second)
				for len(got) < len(payload) {
					select {
					case b := <-chunks:
						got += b
					case <-timeout:
						t.Fatalf("relay delivered %q, want %q", got, payload)
					}
				}
				if got != payload {
					t.Fatalf("relay delivered %q, want %q", got, payload)
				}
			}
			if pre != "" {
				relay(pre)
			}
			r.open(serve.ProvenAgreement)
			select {
			case err := <-released:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("release decision did not return")
			}
			relay("first application bytes without a newline")
			// Inspect the very capture installed on the handed PTY while the
			// session is still running, before teardown can clear anything.
			c := r.ranWith().Release.(*devRelease).capture
			c.mu.Lock()
			empty := c.stopped && c.n == 0 && c.line == "" && !c.beforeDial && c.buf == [240]byte{}
			c.mu.Unlock()
			if !empty {
				t.Error("capture still active or holding terminal bytes after release")
			}
			close(finish)
			r.signal(unix.SIGTERM)
			if code := r.ended(); code != exitOK {
				t.Errorf("holder exit %d, want %d", code, exitOK)
			}
			// A released start writes the record, the inject and the interrupt
			// part's journal lines and nothing else: the refusal capture must
			// stay silent after the release.
			got := readJournal(t, w, reader)
			for line := range strings.Lines(got) {
				if !strings.HasPrefix(line, "ataniq-holder: "+partStatePrefix+"record: ") &&
					!strings.HasPrefix(line, "ataniq-holder: "+partStatePrefix+"interrupt: ") &&
					!strings.HasPrefix(line, "ataniq-holder: "+partStatePrefix+"inject: ") {
					t.Errorf("successful holder wrote %q", got)
					break
				}
			}
		})
	}
}

func journalPair(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	w := os.NewFile(uintptr(fds[0]), "holder stderr")
	r := os.NewFile(uintptr(fds[1]), "journal reader")
	t.Cleanup(func() { r.Close(); w.Close() })
	return w, r
}

func readJournal(t *testing.T, w, r *os.File) string {
	t.Helper()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDevRefusalFirstLine(t *testing.T) {
	const prefix = "ataniq-probe: managed-start: "
	const errnoReason = "cannot use the connection: permission denied"
	for _, tc := range []struct {
		name, input, want string
		reason            wire.StartReason
	}{
		{"before connection", prefix + "start-peer: " + errnoReason, prefix + "start-peer: " + errnoReason, wire.StartWorkloadSilent},
		{"early holder check", prefix + "start-peer: nothing listens on the start socket", prefix + "start-peer: nothing listens on the start socket", wire.StartNotQualified},
		{"later holder check", testProbeDiagnostic, "", wire.StartGateNoise},
		{"hex", prefix + "start-peer: cannot use the connection: " + strings.Repeat("c0ffee", 40), prefix + "start-peer: cannot use the connection", wire.StartStarterRefused},
		{"base64", prefix + "start-peer: " + strings.Repeat("Aa9+/xY=", 40), prefix + "start-peer", wire.StartStarterRefused},
		{"path", prefix + `start-peer: the hook folder "/private" does not exist`, prefix + "start-peer: the hook folder does not exist", wire.StartWorkloadSilent},
		{"unavailable syscall", prefix + `start-peer: the hook folder "/private" cannot be opened by handle: openat2 is not available here (private)`, prefix + "start-peer: the hook folder cannot be opened by handle: openat2 is not available here", wire.StartWorkloadSilent},
		{"unknown step", prefix + "check-failed (step short-secret)", prefix + "check-failed", wire.StartStarterRefused},
		{"controls", prefix + "check-failed: private\x1b[1m\xff", prefix + "check-failed", wire.StartStarterRefused},
		{"nonprintable bytes", prefix + "start-peer: cannot use \x00\xffthe connection: permission denied", prefix + "start-peer: " + errnoReason, wire.StartWorkloadSilent},
		{"second line", "private\r\n" + testProbeDiagnostic, "", wire.StartStarterRefused},
		{"frame", `{"code":"inputs-refused","step":"workspace-lock"}`, "", wire.StartStarterRefused},
		{"past byte 240", strings.Repeat("\x00", 240) + testProbeDiagnostic, "", wire.StartStarterRefused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cfg session.Config
			var capture startRefusal
			capture.install(&cfg)
			// Deliver one byte per read, including CRLF as a PTY writes it.
			for _, b := range []byte(tc.input + "\r\nprivate second line") {
				if !cfg.ObserveOutputPrefix([]byte{b}) {
					break
				}
			}
			w, r := journalPair(t)
			capture.report(holderOut{w}, tc.reason)
			want := tc.want
			if want != "" {
				want = "ataniq-holder: dev: the workload said: " + want + "\n"
			}
			if got := readJournal(t, w, r); got != want {
				t.Errorf("holder stderr %q, want %q", got, want)
			}
		})
	}
}
