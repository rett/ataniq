//go:build linux && ataniq_devlaunch

package launcher

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/homegate/frame"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadunit"
)

type expiryClock struct {
	Clock
	*leadunit.FakeClock
}

// An idle listener supplies no connection before shutdown.
type idleListener struct{ done chan struct{} }

func (l idleListener) Accept() (net.Conn, error) { <-l.done; return nil, net.ErrClosed }
func (l idleListener) Close() error              { close(l.done); return nil }
func (l idleListener) Addr() net.Addr            { return nil }

func serveExpiry(t *testing.T, rg *rig, clock *leadunit.FakeClock) {
	t.Helper()
	ln := idleListener{make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- rg.srv.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	waitExpiryTick(t, clock)
}

func waitExpiryTick(t *testing.T, clock *leadunit.FakeClock) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := clock.BlockUntil(ctx, 1); err != nil {
		t.Fatal("launcher did not check the expiry clock")
	}
}

func TestDevExpiry(t *testing.T) {
	t.Run("DeadlineAtDispatch", func(t *testing.T) {
		for _, purpose := range []string{"holder", "workload"} {
			t.Run(purpose, func(t *testing.T) {
				clk := leadunit.NewFakeClock(fixtureNotAfter.Add(-time.Second))
				rg := newRig(t, func(r *rig) { r.cfg.Clock = expiryClock{r.clock, clk} })
				line, rec := testRecord(t, recOpts{})
				name, start := rec.Unit.Name, rg.startHolder
				if purpose == "workload" {
					lead := rg.startLead(1, 'a')
					name, start = lead.workload, rg.startWorkload
				}
				before := rg.starts()
				// Policy reads the ptrace floor after accepting the activation.
				rg.ptrace = func() ([]byte, error) {
					clk.Advance(time.Second)
					return []byte("2\n"), nil
				}
				ok, ref := start(line)
				rg.refusedAt(ok, ref, brokerwire.CodeActivationInvalid, "waiver-expired")
				if rg.starts() != before {
					t.Fatal("manager received a start at the deadline")
				}
				n := rg.srv.store.st.names[name]
				if n == nil || !n.sent || n.closed != stageRefused {
					t.Fatalf("missing consumed refusal for %s: %+v", name, n)
				}
				if present, err := rg.srv.cfg.GoFiles.Present(name); err != nil || present {
					t.Fatalf("go-file after refusal: present %v, error %v", present, err)
				}
			})
		}
	})
	t.Run("LauncherStopsWhenDaemonDown", func(t *testing.T) {
		clk := leadunit.NewFakeClock(fixtureNotAfter.Add(-time.Second))
		rg := newRig(t, func(r *rig) { r.cfg.Clock = expiryClock{r.clock, clk} })
		l := rg.startLead(1, 'a')
		rg.mustOK(rg.startWorkload(l.line))
		starts := len(rg.fake.CallsOf(leadunit.MethodStart))
		rg.start() // lose all process-local launch information
		serveExpiry(t, rg, clk)
		if rg.signals() != 0 {
			t.Fatal("signal before expiry")
		}
		clk.Advance(time.Second)
		waitExpiryTick(t, clk)
		for _, name := range []string{l.workload, l.holder} {
			if st, err := rg.fake.Inspect(context.Background(), name); err != nil || st.Loaded {
				t.Fatalf("after expiry %s: %+v, %v", name, st, err)
			}
		}
		if rg.signals() == 0 || len(rg.fake.CallsOf(leadunit.MethodStart)) != starts {
			t.Fatal("expected only stop operations")
		}
		lines := strings.Join(rg.tree.usesLines(), "\n")
		if !strings.Contains(lines, `"asked_by":"expiry"`) {
			t.Fatalf("missing expiry stop: %s", lines)
		}
	})
	t.Run("ExpiredRecordWritten", func(t *testing.T) {
		clk := leadunit.NewFakeClock(fixtureNotAfter.Add(-time.Second))
		rg := newRig(t, func(r *rig) { r.cfg.Clock = expiryClock{r.clock, clk} })
		l := rg.startLead(1, 'a')
		stem, err := folderStem(l.holder)
		if err != nil {
			t.Fatal(err)
		}
		copyPath := filepath.Join(launchFolder(rg.cfg.Root, rg.cfg.Layout, tAuthority[:16], stem), recordFileName)
		if err := os.Remove(copyPath); err != nil {
			t.Fatal(err)
		}
		clk.Advance(time.Second)
		rg.start()
		serveExpiry(t, rg, clk)
		lines := rg.tree.usesLines()
		last := lines[len(lines)-1]
		for _, field := range []string{`"kind":"expired"`, `"unstoppable":true`, l.rec.LaunchIntent,
			fixtureNotAfter.Format(usesTimeLayout), rg.act.state.Verified.Digest} {
			if !strings.Contains(last, field) {
				t.Fatalf("missing %s in %s", field, last)
			}
		}
		clk.Advance(time.Hour)
		waitExpiryTick(t, clk)
		if rg.signals() != 0 || len(rg.tree.usesLines()) != len(lines) {
			t.Fatal("missing signed line allowed a signal or repeated expiry")
		}
	})
	t.Run("ChangedInvocationIsUnstoppable", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		rg.units.tweak = func(st *leadunit.State) { st.InvocationID = strings.Repeat("f", 32) }
		rg.useClock(fixtureNotAfter)
		rg.mustOK(rg.inspect(l.line, l.holder))
		if rg.signals() != 0 || !strings.Contains(strings.Join(rg.tree.usesLines(), "\n"), `"unstoppable":true`) {
			t.Fatal("expiry did not refuse the changed invocation")
		}
	})
	t.Run("DaemonExpirySignalIsAttributed", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		rg.useClock(fixtureNotAfter)
		req := &brokerwire.SignalRequest{Seq: rg.next(), Line: l.line, Name: l.holder, Signal: brokerwire.SIGTERM,
			InvocationID: l.state.InvocationID, ControlGroup: l.state.ControlGroup, ControlGroupID: l.state.ControlGroupID}
		b, err := frame.Marshal(req, frame.MaxFrame)
		if err != nil {
			t.Fatal(err)
		}
		ok, ref, err := rg.rawCall(0x40, b)
		if err != nil {
			t.Fatal(err)
		}
		rg.mustOK(ok, ref)
		if rg.signals() != 1 || !strings.Contains(strings.Join(rg.tree.usesLines(), "\n"), `"asked_by":"expiry"`) {
			t.Fatal("missing daemon expiry stop")
		}
	})
	t.Run("TermSurvivorGetsKill", func(t *testing.T) {
		clk := leadunit.NewFakeClock(fixtureNotAfter.Add(-time.Second))
		rg := newRig(t, func(r *rig) { r.cfg.Clock = expiryClock{r.clock, clk} })
		l := rg.startLead(1, 'a')
		if _, ok := rg.fake.AddProcess(l.holder, leadunit.ProcScript{Behavior: leadunit.IgnoreTerm}); !ok {
			t.Fatal("no holder")
		}
		serveExpiry(t, rg, clk)
		clk.Advance(time.Second)
		waitExpiryTick(t, clk)
		clk.Advance(2 * time.Second)
		waitExpiryTick(t, clk)
		calls := rg.fake.CallsOf(leadunit.MethodSignal)
		if len(calls) != 2 || calls[0].Signal != syscall.SIGTERM || calls[1].Signal != syscall.SIGKILL || len(rg.fake.Processes(l.holder)) != 0 {
			t.Fatalf("expiry signals %+v", calls)
		}
	})

}
