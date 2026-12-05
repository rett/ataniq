//go:build linux && ataniq_devlaunch

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/hookport"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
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
		testDevWorkloadRefusal(t, testProbeDiagnostic, false)
	})
	t.Run("exited before connection", func(t *testing.T) {
		testDevWorkloadRefusal(t, "ataniq-probe: managed-start: start-peer: nothing listens on the start socket", true)
	})
}

func testDevWorkloadRefusal(t *testing.T, line string, beforeConnection bool) {
	t.Helper()
	r := newSRig(t, newMFix(t))
	// This test exercises the terminal and the handoff. No peer needs to
	// connect to start.sock for the injected start refusal.
	tweak := r.tweak
	r.tweak = func(d *deps) {
		tweak(d)
		d.managed.listen = func(string, string, hookport.Managed) (net.Listener, error) {
			return &net.UnixListener{}, nil
		}
		d.managed.gateStat = func(_ int, _ string, st *unix.Stat_t) error {
			st.Mode = unix.S_IFSOCK
			return nil
		}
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
	reason := "starter-refused: the managed start was refused; nothing was released"
	if beforeConnection {
		r.slave.Close() // the session sees the hangup while awaiting proof
		reason = "stopped: the terminal ended before the start; nothing was started"
	}
	if got := r.ended(); got != exitRefuse {
		t.Fatalf("holder exit %d", got)
	}
	want := "ataniq-holder: refused: start-refused: " + reason + "\n" +
		"ataniq-holder: dev: the workload said: " + line + "\n"
	if got := r.stderr(); got != want {
		t.Fatalf("holder stderr %q, want %q", got, want)
	}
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
			var out bytes.Buffer
			capture.report(holderOut{&out}, tc.reason)
			want := tc.want
			if want != "" {
				want = "ataniq-holder: dev: the workload said: " + want + "\n"
			}
			if out.String() != want {
				t.Errorf("holder stderr %q, want %q", out.String(), want)
			}
		})
	}
}
