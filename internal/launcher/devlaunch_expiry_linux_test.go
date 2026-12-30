//go:build linux && ataniq_devlaunch

package launcher

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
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

// The daemon closes the last sent name while the waiver audit is full.
// Only the consumed chain can carry its expiry membership across restart.
func (rg *rig) checkDaemonExpiryClose(t *testing.T, op string, l started) {
	t.Helper()
	u := rg.srv.uses
	u.max = u.size
	stage := stageFenced
	if op == "fence" {
		rg.mustOK(rg.fence(l.line, l.holder))
	} else {
		stage = stageGone
		rg.mustOK(rg.empty(l.line, l.holder, l.state))
	}
	if got := rg.srv.store.st.names[l.holder].closed; got != stage {
		t.Fatalf("daemon %s closed name as %q, want %q", op, got, stage)
	}
	u = rg.restartAt(fixtureNotAfter)
	u.expire(context.Background(), rg.srv)
	ex, ok := rg.tree.lastUses().(*usesExpired)
	if !ok || len(ex.Launches) != 1 || ex.Launches[0].Intent != l.rec.LaunchIntent || ex.Launches[0].Role != l.rec.Role {
		t.Fatalf("expiry inventory after daemon %s and restart: %+v", op, ex)
	}
}

// closingUnits advances the waiver clock while the manager is answering.
type closingUnits struct {
	Units
	atReply func()
}

func (u closingUnits) Inspect(ctx context.Context, name string) (leadunit.State, error) {
	st, err := u.Units.Inspect(ctx, name)
	u.atReply()
	return st, err
}

func (u closingUnits) Empty(ctx context.Context, st leadunit.State) (bool, error) {
	empty, err := u.Units.Empty(ctx, st)
	u.atReply()
	return empty, err
}

func TestDevExpiryClocks(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		stepAt, wall, elapsed time.Duration
		restart               bool
	}{
		{"back just before expiry", 59 * time.Second, -time.Minute, time.Minute, false},
		{"back after start", time.Second, -time.Hour, time.Minute, false},
		{"back then restart", 59 * time.Second, -time.Hour, time.Minute, true},
		{"suspend", time.Second, time.Hour, time.Hour, false},
		{"forward", time.Second, time.Minute, 2 * time.Second, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rg := newRig(t)
			begin := fixtureNotAfter.Add(-time.Minute)
			base := rg.clock.now
			rg.useClock(begin)
			l := rg.startLead(1, 'a')
			rg.mustOK(rg.startWorkload(l.line))
			check := func(wall, elapsed time.Duration) {
				rg.clock.set(bootA, base+uint64(elapsed))
				rg.useClock(begin.Add(wall))
				rg.srv.uses.expire(context.Background(), rg.srv)
			}
			check(tc.stepAt, tc.stepAt)
			if tc.wall < 0 {
				check(tc.wall, tc.stepAt)
				if tc.restart {
					rg.restartAt(begin.Add(tc.wall))
				}
				check(tc.wall, time.Minute-time.Nanosecond)
			}
			if rg.signals() != 0 {
				t.Fatal("stopped before either deadline")
			}
			check(tc.wall, tc.elapsed)
			if rg.signals() != 2 {
				t.Fatalf("got %d signals, want both units stopped", rg.signals())
			}
			rg.wantExpired(l.rec)
			check(-time.Hour, tc.elapsed)
			if !rg.srv.uses.deadlinePassed(rg.act.state.Verified) {
				t.Fatal("rollback reopened an expired waiver")
			}
		})
	}
}

func TestDevExpiryBootClockLost(t *testing.T) {
	rg := newRig(t)
	l := rg.startLead(1, 'a')
	rg.clock.set(bootA, 0)
	rg.srv.uses.expire(context.Background(), rg.srv)
	rg.wantExpired(l.rec)
	if calls := rg.fake.CallsOf(leadunit.MethodSignal); len(calls) != 1 || calls[0].Signal != syscall.SIGKILL {
		t.Fatalf("no safe grace without boot time, got %+v", calls)
	}
}

func TestDevExpiryBetweenReadings(t *testing.T) {
	for _, offset := range []time.Duration{-time.Minute, time.Minute} {
		t.Run(offset.String(), func(t *testing.T) {
			rg := newRig(t)
			base := rg.clock.now
			// The daemon saw two minutes left. The launcher sees one or three.
			rg.useClock(fixtureNotAfter.Add(-2*time.Minute + offset))
			line, rec := testRecord(t, recOpts{})
			rg.mustOK(rg.call(brokerwire.KindStartHolder, &brokerwire.StartHolderRequest{
				Seq: rg.next(), Line: line, HolderSecret: rigSecret, Definition: rigDefinition(),
				BootLimitNS: frame.Counter(base + uint64(2*time.Minute)),
			}))
			first := min(2*time.Minute, 2*time.Minute-offset)
			rg.clock.set(bootA, base+uint64(first))
			u := rg.restartAt(fixtureNotAfter.Add(-time.Hour))
			u.expire(context.Background(), rg.srv)
			rg.wantExpired(rec)
			if !u.inGrace(rec.ActivationDigest) {
				t.Fatal("no TERM grace at the earlier deadline")
			}
			rg.clock.set(bootA, base+uint64(first+expiryTermWait))
			if u.inGrace(rec.ActivationDigest) {
				t.Fatal("rollback extended TERM grace")
			}
		})
	}
}

func TestDevExpiry(t *testing.T) {
	t.Run("DaemonCloseSpansExpiry", func(t *testing.T) {
		for _, op := range []string{"fence", "empty"} {
			t.Run(op, func(t *testing.T) {
				rg := newRig(t)
				l := rg.startLead(1, 'a')
				rg.mustOK(rg.signal(l.line, l.holder, "SIGTERM", l.state))
				rg.useClock(fixtureNotAfter.Add(-time.Second))
				rg.srv.cfg.Units = closingUnits{rg.units, func() { rg.useClock(fixtureNotAfter) }}
				rg.checkDaemonExpiryClose(t, op, l)
			})
		}
	})
	t.Run("FullScopeInventory", func(t *testing.T) {
		rg := newRig(t)
		seen := seenLine(1)
		rg.appendUses(seen)
		end, err := parseUsesTime(seen.NotAfter)
		if err != nil {
			t.Fatal(err)
		}
		rg.useClock(end)
		// The consumed ledger has a sent, open holder for every project.
		// Without a matching start in the waiver ledger each stays unstoppable.
		var roles []string
		for i := range 64 {
			role := fmt.Sprintf("p%02d/lead", i)
			roles = append(roles, role)
			c := consumedFor(t, role, 1, fmt.Sprintf("%032x", i+1), nil, bootA)
			for _, rec := range []record{c, &sendRec{Name: c.Names[0]}} {
				if err := rg.srv.store.appendRec(rec, false); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := rg.srv.store.writeAnchor(); err != nil {
			t.Fatal(err)
		}
		u := rg.srv.uses
		// Permit one batch, then simulate a full ledger. On restart the
		// durable prefix must survive and the final record must still be due.
		u.sync = func(f *os.File) error {
			if f == u.file {
				st, err := f.Stat()
				if err != nil {
					return err
				}
				u.max = st.Size()
			}
			return f.Sync()
		}
		u.expire(context.Background(), rg.srv)
		if _, pending := u.waiting[seen.WaiverSHA256]; !pending || u.st.expired[seen.WaiverSHA256] || rg.tree.lastUses().kind() != "expiry-inventory" {
			t.Fatalf("partial inventory lost its deadline or durable batch: %v", u.failed)
		}
		u = rg.restartAt(end)
		u.expire(context.Background(), rg.srv)
		lines := rg.tree.usesLines()
		last := lines[len(lines)-1]
		if !strings.Contains(last, `"kind":"expired"`) || u.failed != nil {
			t.Fatalf("expiry incomplete: kind %s, error %v", rg.tree.lastUses().kind(), u.failed)
		}
		for i, l := range lines {
			if len(l) > maxUsesLine {
				t.Fatalf("line %d has %d bytes", i+1, len(l))
			}
		}
		file := strings.Join(lines, "\n") + "\n"
		if strings.Count(file, `"unstoppable":true`) != len(roles) {
			t.Fatal("the inventory lost an unproven stop")
		}
		for _, role := range roles {
			if strings.Count(file, `"role":"`+role+`"`) != 1 {
				t.Fatalf("missing or repeated inventory for %s", role)
			}
		}
		for _, complete := range []bool{false, true} {
			prefix := file
			if !complete {
				prefix = strings.TrimSuffix(file, last+"\n")
			}
			st, _, err := replayUses([]byte(prefix))
			if err != nil || st.expired[seen.WaiverSHA256] != complete {
				t.Fatalf("replay complete=%v: %v", complete, err)
			}
		}
		rg.appendUses(seenLine(2))
	})
	t.Run("ReplayAfterExpiryFence", func(t *testing.T) {
		rg := newRig(t)
		line, rec := testRecord(t, recOpts{})
		rg.fake.LateNextStart(rec.Unit.Name)
		ok, ref := rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeStartLost)
		u := rg.srv.uses
		rg.useClock(fixtureNotAfter)
		// No final expiry line can commit. The stop must still fence the
		// only sent name, leaving replay to finish the original inventory.
		u.max = u.size
		u.expire(context.Background(), rg.srv)
		if n := rg.srv.store.st.names[rec.Unit.Name]; n.closed != stageFenced || u.st.expired[rg.act.state.Verified.Digest] {
			t.Fatalf("expected a fenced name before the final audit write: %+v", n)
		}
		u = rg.restartAt(fixtureNotAfter)
		u.expire(context.Background(), rg.srv)
		ex, okExpiry := rg.tree.lastUses().(*usesExpired)
		if !okExpiry || len(ex.Launches) != 1 || ex.Launches[0].Intent != rec.LaunchIntent || ex.Launches[0].Role != rec.Role {
			t.Fatalf("replayed expiry lost the fenced launch: %+v", ex)
		}
	})
	t.Run("DaemonCloseAfterExpiry", func(t *testing.T) {
		for _, op := range []string{"fence", "empty"} {
			t.Run(op, func(t *testing.T) {
				rg := newRig(t)
				l := rg.startLead(1, 'a')
				rg.mustOK(rg.signal(l.line, l.holder, "SIGTERM", l.state))
				rg.useClock(fixtureNotAfter)
				rg.checkDaemonExpiryClose(t, op, l)
			})
		}
	})
	t.Run("FailedExpiryRemainsPending", func(t *testing.T) {
		clk := leadunit.NewFakeClock(fixtureNotAfter)
		rg := newRig(t, func(r *rig) { r.cfg.Clock = expiryClock{r.clock, clk} })
		seen := seenLine(1)
		seen.NotAfter = fixtureNotAfter.Format(usesTimeLayout)
		rg.appendUses(seen)
		u := rg.srv.uses
		u.max = u.size
		serveExpiry(t, rg, clk)
		if _, pending := u.waiting[seen.WaiverSHA256]; !pending || u.st.expired[seen.WaiverSHA256] {
			t.Fatal("deadline retired without a durable expired line")
		}
	})
	t.Run("DeadlineAtStart", func(t *testing.T) {
		rg := newRig(t) // the activation reader still returns Valid
		rg.useClock(fixtureNotAfter)
		line, rec := testRecord(t, recOpts{})
		rg.refusedHolder(line, rec, brokerwire.CodeActivationInvalid, "waiver-expired")
	})
	t.Run("RecordedExpiryAfterClockRollback", func(t *testing.T) {
		rg := newRig(t)
		before := fixtureNotAfter.Add(-time.Second)
		rg.useClock(before)
		act := rg.act.state.Verified
		// The clock can roll back between observing the deadline and
		// stamping the expired line. After replay the file's highest time
		// then permits this start, but the recorded expiry still forbids it.
		rg.appendUses(
			&usesSeen{WaiverSHA256: act.Digest, Epoch: frame.Counter(act.Record.ActivationEpoch),
				NotAfter: act.Record.Waiver.NotAfter, AbsentChecks: act.Record.Waiver.AbsentChecks},
			&usesExpired{WaiverSHA256: act.Digest, NotAfter: act.Record.Waiver.NotAfter, Launches: []usesOpen{}},
		)
		rg.restartAt(before)
		line, rec := testRecord(t, recOpts{})
		rg.refusedHolder(line, rec, brokerwire.CodeActivationInvalid, "waiver-expired")
	})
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
	t.Run("UntrustedWaiverUses", func(t *testing.T) {
		clk := leadunit.NewFakeClock(fixtureNotAfter.Add(-time.Second))
		rg := newRig(t, func(r *rig) { r.cfg.Clock = expiryClock{r.clock, clk} })
		l := rg.startLead(1, 'a')
		before := readFile(t, rg.tree.usesPath())
		if err := os.Remove(rg.tree.usesAnchorPath()); err != nil {
			t.Fatal(err)
		}
		clk.Advance(time.Second)
		rg.start()
		if !rg.srv.uses.degraded || rg.srv.store.degraded {
			t.Fatal("expected only the waiver-uses record to be untrusted")
		}
		serveExpiry(t, rg, clk)
		st, err := rg.fake.Inspect(context.Background(), l.holder)
		if err != nil || !st.Live() || rg.signals() != 0 || readFile(t, rg.tree.usesPath()) != before {
			t.Fatalf("expiry with an untrusted waiver-uses record: holder %+v, signals %d, error %v", st, rg.signals(), err)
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
	t.Run("LoadedAfterExit", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			active      leadunit.ActiveState
			alreadyOver bool
			replaced    bool
		}{
			{"inactive after signal", leadunit.ActiveInactive, false, false},
			{"failed before signal", leadunit.ActiveFailed, true, false},
			{"replacement with empty old group", leadunit.ActiveInactive, true, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rg := newRig(t)
				l := rg.startLead(1, 'a')
				original, err := rg.fake.Inspect(context.Background(), l.holder)
				if err != nil {
					t.Fatal(err)
				}
				if tc.alreadyOver {
					if err := rg.fake.Signal(context.Background(), original, syscall.SIGTERM); err != nil {
						t.Fatal(err)
					}
				}
				// The fake collects an empty group. Have inspection retain
				// systemd's loaded unit while Empty sees the real group state.
				rg.units.tweak = func(st *leadunit.State) {
					if st.Unit == l.holder && !st.Loaded {
						*st = original
						st.Active, st.MainPID = tc.active, 0
						st.ControlGroup, st.ControlGroupID = "", ""
						if tc.replaced {
							st.InvocationID = strings.Repeat("f", 32)
						}
					}
				}
				signals := rg.signals()
				rg.useClock(fixtureNotAfter)
				rg.mustOK(rg.inspect(l.line, l.holder))
				ex := rg.tree.lastUses().(*usesExpired)
				if len(ex.Launches) != 1 || ex.Launches[0].Unstoppable != tc.replaced {
					t.Fatalf("expiry inventory %+v", ex.Launches)
				}
				calls := rg.fake.CallsOf(leadunit.MethodEmpty)
				if tc.replaced {
					if len(calls) != 0 || rg.signals() != signals {
						t.Fatal("expiry acted on the replacement")
					}
				} else if len(calls) != 1 || !calls[0].Empty || calls[0].Invocation != original.InvocationID {
					t.Fatalf("missing emptiness proof for original invocation: %+v", calls)
				}
			})
		}
	})
	t.Run("DaemonExpirySignalIsAttributed", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		if _, ok := rg.fake.AddProcess(l.holder, leadunit.ProcScript{Behavior: leadunit.ExitOnTermAfter, Delay: 100 * time.Millisecond}); !ok {
			t.Fatal("no holder")
		}
		rg.useClock(fixtureNotAfter)
		req := &brokerwire.SignalRequest{Seq: rg.next(), Line: l.line, Name: l.holder, Signal: brokerwire.SIGTERM,
			InvocationID: l.state.InvocationID, ControlGroup: l.state.ControlGroup, ControlGroupID: l.state.ControlGroupID}
		send := func() (*brokerwire.OK, *brokerwire.Refused) {
			t.Helper()
			b, err := frame.Marshal(req, frame.MaxFrame)
			if err != nil {
				t.Fatal(err)
			}
			ok, ref, err := rg.rawCall(brokerwire.DevExpirySignal, b)
			if err != nil {
				t.Fatal(err)
			}
			return ok, ref
		}
		ok, ref := send()
		rg.mustOK(ok, ref)
		if rg.signals() != 1 || !strings.Contains(strings.Join(rg.tree.usesLines(), "\n"), `"asked_by":"expiry"`) {
			t.Fatalf("expected one attributed expiry TERM, got %d manager signals", rg.signals())
		}
		req.Seq = rg.next()
		rg.mustOK(send())
		if rg.signals() != 1 {
			t.Fatalf("repeat expiry TERM during grace: %d manager signals", rg.signals())
		}
		req.Seq, req.InvocationID = rg.next(), strings.Repeat("f", 32)
		ok, ref = send()
		rg.mustRefuse(ok, ref, brokerwire.CodeInvocationChanged)
	})
	t.Run("DelayedTermExit", func(t *testing.T) {
		clk := leadunit.NewFakeClock(fixtureNotAfter.Add(-time.Second))
		rg := newRig(t, func(r *rig) { r.cfg.Clock = expiryClock{r.clock, clk} })
		l := rg.startLead(1, 'a')
		if _, ok := rg.fake.AddProcess(l.holder, leadunit.ProcScript{Behavior: leadunit.ExitOnTermAfter, Delay: 100 * time.Millisecond}); !ok {
			t.Fatal("no holder")
		}
		clk.Advance(time.Second)
		rg.srv.uses.expire(context.Background(), rg.srv)
		lines := rg.tree.usesLines()
		last := lines[len(lines)-1]
		if !strings.Contains(last, `"kind":"expired"`) || !strings.Contains(last, `"stopping":true`) || strings.Contains(last, `"unstoppable"`) {
			t.Fatalf("expiry snapshot while TERM takes effect: %s", last)
		}
		rg.fclk.Advance(100 * time.Millisecond)
		clk.Advance(time.Second)
		serveExpiry(t, rg, clk)
		calls := rg.fake.CallsOf(leadunit.MethodEmpty)
		if len(calls) != 2 || calls[0].Empty || !calls[1].Empty || calls[1].Invocation != l.state.InvocationID || rg.signals() != 1 {
			t.Fatalf("expected one signal and a later proof of exit: %+v", calls)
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
		clk.Advance(time.Second)
		waitExpiryTick(t, clk)
		if calls := rg.fake.CallsOf(leadunit.MethodSignal); len(calls) != 1 || calls[0].Signal != syscall.SIGTERM {
			t.Fatalf("signals during TERM grace: %+v", calls)
		}
		clk.Advance(time.Second)
		waitExpiryTick(t, clk)
		calls := rg.fake.CallsOf(leadunit.MethodSignal)
		if len(calls) != 2 || calls[0].Signal != syscall.SIGTERM || calls[1].Signal != syscall.SIGKILL || len(rg.fake.Processes(l.holder)) != 0 {
			t.Fatalf("expiry signals %+v", calls)
		}
	})

}

// A refusal whose audit line cannot be written, because the trust root no
// longer names an instance of the caller, leaves one line in the launcher's
// journal with the operation and the code and nothing else. The answer is the
// one a sound trust root gets.
func TestDevRefusalAuditNotWritten(t *testing.T) {
	type outcome struct {
		code, detail string
		lines        []string
		journal      string
	}
	// run starts the holder or the workload of a lead. The start reads the
	// ptrace floor after its checks; the hook there damages the trust root
	// and returns a floor that refuses the start.
	run := func(t *testing.T, purpose string, damage func(*tree)) outcome {
		t.Helper()
		rg := newRig(t)
		line, _ := testRecord(t, recOpts{})
		start := rg.startHolder
		if purpose == "workload" {
			line = rg.startLead(1, 'a').line
			start = rg.startWorkload
		}
		rg.ptrace = func() ([]byte, error) {
			if damage != nil {
				damage(rg.tree)
			}
			return []byte("0\n"), nil
		}
		ok, ref := start(line)
		rg.mustRefuse(ok, ref, brokerwire.CodePtraceScope)
		return outcome{ref.Code, ref.Detail, rg.tree.usesLines(), rg.journal.String()}
	}
	kinds := func(t *testing.T, lines []string) []string {
		t.Helper()
		var out []string
		for _, l := range lines[1:] { // the header has no kind
			var v struct{ Kind string }
			if err := json.Unmarshal([]byte(l), &v); err != nil {
				t.Fatal(err)
			}
			out = append(out, v.Kind)
		}
		return out
	}
	damages := []struct {
		name   string
		damage func(*tree)
	}{
		{"instance file broken", func(tr *tree) { tr.writeInstance(tr.instanceText() + "extra value\n") }},
		{"instance of another daemon", func(tr *tree) { tr.writeInstance(tr.instanceWith("daemon-uid", fmt.Sprint(tDaemonUID+1))) }},
	}
	for _, purpose := range []string{"holder", "workload"} {
		op := map[string]string{"holder": usesOpStartHolder, "workload": usesOpStartWork}[purpose]
		t.Run(purpose, func(t *testing.T) {
			// A sound trust root writes the refused line and no journal line.
			sound := run(t, purpose, nil)
			last := sound.lines[len(sound.lines)-1]
			if !strings.Contains(last, `"kind":"refused"`) || !strings.Contains(last, brokerwire.CodePtraceScope) {
				t.Fatalf("the newest line of a sound run: %s", last)
			}
			if sound.journal != "" {
				t.Fatalf("a sound run wrote to the journal: %q", sound.journal)
			}
			want := fmt.Sprintf("ataniq-launcher: waiver-uses: refused line not written: %s %s\n", op, brokerwire.CodePtraceScope)
			for _, d := range damages {
				t.Run(d.name, func(t *testing.T) {
					got := run(t, purpose, d.damage)
					if got.code != sound.code || got.detail != sound.detail {
						t.Errorf("answer %s %q, a sound run got %s %q", got.code, got.detail, sound.code, sound.detail)
					}
					// Times and hashes differ between runs; the kinds of the
					// lines show that only the refused line is missing.
					soundKinds := kinds(t, sound.lines)
					if want := soundKinds[:len(soundKinds)-1]; !slices.Equal(kinds(t, got.lines), want) {
						t.Errorf("record kinds %q, want %q: those of a sound run without the refused line", kinds(t, got.lines), want)
					}
					if got.journal != want {
						t.Errorf("journal %q, want %q", got.journal, want)
					}
				})
			}
		})
	}
}
