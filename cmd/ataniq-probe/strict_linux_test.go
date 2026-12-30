//go:build linux

package main

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/deliverywire"
	"ataniq/internal/leadsandbox/plan"
)

func TestStrictProbeArgs(t *testing.T) {
	const strict = plan.ProbeStrictDeliveryV2
	base := []string{"--spec", "/spec", "--report-fd", "3"}
	binding := "7:" + gateIntent + ":" + strings.Repeat("ab", 32)
	bound := []string{"--release-fd", "4", "--release-expect", binding}
	end := []string{"--", "/agent"}
	for name, opts := range map[string][]string{
		"no release":          {strict},
		"no binding":          {"--release-fd", "4", strict},
		"no descriptor":       {"--release-expect", binding, strict},
		"same descriptor":     {"--release-fd", "3", "--release-expect", binding, strict},
		"bad binding":         {"--release-fd", "4", "--release-expect", "bad", strict},
		"duplicate binding":   slices.Concat(bound, []string{strict, "--release-expect", binding}),
		"duplicate selection": slices.Concat(bound, []string{strict, strict}),
	} {
		if _, err := parseInside(slices.Concat(base, opts, end)); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	a, err := parseInside(slices.Concat(base, bound, []string{strict}, end))
	if err != nil || !a.StrictDeliveryV2 || a.Expect == nil {
		t.Fatalf("strict gate: %+v, %v", a, err)
	}
	a, err = parseInside(slices.Concat(base, bound, end, []string{strict}))
	if err != nil || a.StrictDeliveryV2 || !slices.Equal(a.Agent, []string{"/agent", strict}) {
		t.Fatalf("agent argument affected the probe: %+v, %v", a, err)
	}
}

// Use the actual inside entry and delivery receiver unless a test substitutes
// the receiver. The system and launch are always doubles.
func (g *relRig) strictDeps() insideDeps {
	d := hostInsideDeps()
	d.system = func(assert.Spec) assert.System { return g.h.system }
	d.launch = func(_, _ []string, fd int, _ io.Writer) int {
		g.h.launchN++
		g.closedByProbe()
		if fd != -1 {
			g.t.Errorf("launch got report descriptor %d", fd)
		}
		return 0
	}
	return d
}

func TestStrictProbeRejectsPipes(t *testing.T) {
	g := newRelRig(t)
	defer unix.Close(g.rep)
	defer unix.Close(g.rel)
	b := assert.ReleaseBinding{RoleEpoch: gateEpoch, Intent: gateIntent, Digest: g.h.spec.Digest}
	arg, err := b.Arg()
	must(t, err)
	args := []string{"--spec", g.spec, "--report-fd", strconv.Itoa(g.rep),
		"--release-fd", strconv.Itoa(g.rel), "--release-expect", arg,
		optStrictDeliveryV2, "--", testExe(t)}
	var stderr bytes.Buffer
	if code := runInside(args, &stderr, g.strictDeps()); code != exitSetup || !strings.Contains(stderr.String(), "not a socket") {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if !isOpen(g.rep) || !isOpen(g.rel) || len(readAvailable(t, g.repR)) != 0 || g.h.launchN != 0 {
		t.Fatal("took ownership, reported or launched on an invalid gate")
	}
}

// Exercise the post-report decision independently of socket setup. Separate
// pipes make it possible to check exactly which bytes remain on each side.
// A pipe would never be accepted as a bound gate by runInside.
func TestStrictProbePostReport(t *testing.T) {
	for _, name := range []string{"optional unchecked", "expired", "wrong release", "released"} {
		t.Run(name, func(t *testing.T) {
			g := newRelRig(t)
			d := g.strictDeps()
			b := assert.ReleaseBinding{RoleEpoch: gateEpoch, Intent: gateIntent, Digest: g.h.spec.Digest}
			a := insideArgs{ReportFD: g.rep, ReleaseFD: g.rel, Expect: &b, StrictDeliveryV2: true}
			spec := g.h.spec
			spec.Optional = []int{assert.OptionalAssertion}
			report := assert.RunInside(spec, g.h.system)
			if name == "optional unchecked" {
				// The ordinary report decision permits this line. The real
				// strict receiver refuses it before any transport operation.
				for i, r := range report.Results {
					if r.Number == assert.OptionalAssertion {
						report.Results[i].Status = assert.StatusNotChecked
					}
				}
			}
			if assert.Failed(report, spec) {
				t.Fatal("fixture must pass the ordinary report decision")
			}
			line := assert.EncodeLine(report)
			frame, err := assert.BoundReleaseFrame(b, line)
			must(t, err)
			if name == "wrong release" {
				frame[0] = 'x'
			}
			g.write(frame)
			g.closeW()
			serve := d.serveStrict
			calls := 0
			d.serveStrict = func(ctx context.Context, gate syscall.Conn, digest string, got []byte) error {
				calls++
				if !bytes.Equal(got, line) || digest != b.Digest || g.h.launchN != 0 || !isOpen(g.rel) {
					t.Fatal("incorrect delivery inputs or order")
				}
				raw, err := gate.SyscallConn()
				must(t, err)
				must(t, raw.Control(func(fd uintptr) {
					if int(fd) != g.rep {
						t.Error("delivery used a descriptor other than the report")
					}
				}))
				switch name {
				case "optional unchecked":
					err := serve(ctx, gate, digest, got)
					if err != deliverywire.ErrRefused {
						t.Fatalf("expected strict report refusal, got %v", err)
					}
					return err
				case "expired":
					return context.DeadlineExceeded
				}
				return nil
			}
			want, launches, unread := exitSetup, 0, frame
			switch name {
			case "released":
				want, launches, unread = 0, 1, nil
			case "wrong release":
				want, unread = exitNotReleased, frame[1:]
			}
			code := releaseThenLaunch(a, spec, line, io.Discard, d)
			g.closedByProbe()
			if code != want || calls != 1 || g.h.launchN != launches || !bytes.Equal(readAvailable(t, g.relR), unread) {
				t.Fatalf("exit %d, delivery calls %d, launches %d or unexpected release read", code, calls, g.h.launchN)
			}
		})
	}
}

func (g *gateRig) runDelivery(d insideDeps, strict bool, want int) {
	g.t.Helper()
	args := []string{"--spec", g.spec, "--report-fd", strconv.Itoa(g.rep),
		"--release-fd", strconv.Itoa(g.rel), "--release-expect", g.arg()}
	if strict {
		args = append(args, optStrictDeliveryV2)
	}
	var stderr bytes.Buffer
	code := runInside(append(args, "--", testExe(g.t)), &stderr, d)
	if code != want || (code == 0) != (stderr.Len() == 0) {
		g.t.Fatalf("exit %d, want %d, stderr %q", code, want, stderr.String())
	}
	if (want == 0 && g.h.launchN != 1) || (want != 0 && g.h.launchN != 0) {
		g.t.Errorf("exit %d, launched %d times", code, g.h.launchN)
	}
}

func TestStrictProbeRealRefusal(t *testing.T) {
	g := newGateRig(t, true)
	line := assert.EncodeLine(assert.RunInside(g.h.spec, g.h.system))
	frame := g.bound(g.bind, line)
	// A malformed handoff followed by a matching release. The receiver
	// takes the bad bytes, then the attempt must stop before the wait.
	g.send(append([]byte("xx"), frame...))
	must(t, unix.Shutdown(g.hold, unix.SHUT_WR))
	g.runDelivery(g.strictDeps(), true, exitSetup)
	g.closedByProbe()
	if !bytes.Equal(takeNow(t, g.hold), line) || !bytes.Equal(peek(t, g.keep), frame) {
		t.Fatal("missing report, handoff not read, or release consumed")
	}
}

func TestStrictProbeBeforeDelivery(t *testing.T) {
	for _, name := range []string{"different socket", "digest mismatch", "checks failed", "write failed"} {
		t.Run(name, func(t *testing.T) {
			g := newGateRig(t, true)
			d := g.strictDeps()
			d.serveStrict = func(context.Context, syscall.Conn, string, []byte) error {
				t.Fatal("entered delivery")
				return nil
			}
			want := exitSetup
			g.send([]byte("pending"))
			switch name {
			case "different socket":
				other := newGateRig(t, false)
				g.rel, other.rel = other.rel, g.rel
				defer func() { g.rel, other.rel = other.rel, g.rel }()
			case "digest mismatch":
				g.bind.Digest = strings.Repeat("cd", 32)
			case "checks failed":
				g.h.system.env = nil
				want = exitFailed
			case "write failed":
				must(t, unix.Shutdown(g.hold, unix.SHUT_RD))
			}
			g.runDelivery(d, true, want)
			if name == "different socket" {
				if !isOpen(g.rep) || !isOpen(g.rel) {
					t.Error("closed an unaccepted descriptor")
				}
			} else {
				g.closedByProbe()
			}
			if string(peek(t, g.keep)) != "pending" {
				t.Error("read before a successful report")
			}
			line := takeNow(t, g.hold)
			if want == exitFailed {
				if r, err := assert.ParseProbeLine(line); err != nil || !assert.Failed(r, g.h.spec) {
					t.Errorf("missing failed report: %v", err)
				}
			} else if len(line) != 0 {
				t.Error("unexpected report")
			}
		})
	}
}

func TestStrictProbeDeliveryThenRelease(t *testing.T) {
	for _, tc := range []struct {
		name string
		want int
	}{
		{"matching", 0}, {"wrong binding", exitNotReleased}, {"EOF", exitNotReleased},
		{"expired", exitSetup},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newGateRig(t, true)
			must(t, unix.SetNonblock(g.rel, true))
			d := g.strictDeps()
			calls := 0
			d.serveStrict = func(_ context.Context, gate syscall.Conn, digest string, line []byte) error {
				calls++
				if digest != g.bind.Digest || !bytes.Equal(takeNow(t, g.hold), line) || !bytes.HasSuffix(line, []byte("\n")) {
					t.Fatal("delivery did not receive the binding digest and exact report")
				}
				raw, err := gate.SyscallConn()
				must(t, err)
				must(t, raw.Control(func(fd uintptr) {
					if int(fd) != g.rep || !isOpen(g.rel) || g.h.launchN != 0 {
						t.Error("wrong delivery descriptor or order")
					}
				}))
				b := g.bind
				if tc.name == "wrong binding" {
					b.RoleEpoch++
				}
				if tc.name != "EOF" {
					g.send(append(g.bound(b, line), 'x'))
				}
				must(t, unix.Shutdown(g.hold, unix.SHUT_WR))
				if tc.name == "expired" {
					return context.DeadlineExceeded
				}
				return nil
			}
			g.runDelivery(d, true, tc.want)
			g.closedByProbe()
			flags, err := unix.FcntlInt(uintptr(g.keep), unix.F_GETFL, 0)
			must(t, err)
			if calls != 1 || flags&unix.O_NONBLOCK == 0 {
				t.Errorf("delivery calls %d, flags %d", calls, flags)
			}
			if tc.want == 0 && string(peek(t, g.keep)) != "x" {
				t.Fatal("wait failed to consume exactly one release")
			}
		})
	}
}

func TestStrictProbeLegacyIsolation(t *testing.T) {
	for _, valid := range []bool{true, false} {
		g := newGateRig(t, false)
		d := g.strictDeps()
		d.serveStrict = func(context.Context, syscall.Conn, string, []byte) error {
			t.Fatal("legacy gate entered delivery")
			return nil
		}
		want := 0
		if valid {
			g.send(g.bound(g.bind, assert.EncodeLine(assert.RunInside(g.h.spec, g.h.system))))
		} else {
			g.send([]byte("x"))
			want = exitNotReleased
		}
		must(t, unix.Shutdown(g.hold, unix.SHUT_WR))
		g.runDelivery(d, false, want)
		g.closedByProbe()
	}
}
