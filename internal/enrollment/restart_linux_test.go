package enrollment

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	cp "ataniq/internal/checkpoint"
)

// crashed is a home whose first process has gone: its session is still the
// witness's and nothing releases it. The witness runs on a clock the test
// moves, and the restarting process waits on that same clock.
type crashed struct {
	*fixture
	t          *testing.T
	now        time.Time
	sleeps     []time.Duration
	afterSleep func()
	head       cp.LaunchHead
	rec        *recorder
	old        cp.SessionClient // the first process's handle, which can still renew
}

func newCrashed(t *testing.T) *crashed {
	t.Helper()
	f := setup(t)
	c := &crashed{fixture: f, t: t, now: time.Unix(1_800_000_000, 0), head: cp.LaunchHead{LogID: "launch-log", Sequence: 5, ChainHash: strings.Repeat("a", 64)}}
	f.w.SetClock(func() time.Time { return c.now })
	f.w.SetNoticeReady(true)
	check(t, f.enroll(nil))
	c.next()
	return c
}

// next gives the fixture a new process: a new session key and a recorded client.
func (c *crashed) next() {
	c.t.Helper()
	if c.rec != nil {
		c.old = c.rec.SessionClient
	}
	c.session = key(c.t)
	c.connect(c.t)
	sc, ok := c.client.(cp.SessionClient)
	if !ok {
		c.t.Fatalf("%T is not a session client", c.client)
	}
	c.rec = &recorder{SessionClient: sc, c: c}
	c.client = c.rec
}

func (c *crashed) restart() Restart {
	return Restart{
		BootID: "boot-1", Process: cp.Process{InvocationID: "invocation-1", PID: 4242, Start: 1_800_000_000}, Launch: c.head,
		Sleep: func(ctx context.Context, d time.Duration) error {
			c.sleeps = append(c.sleeps, d)
			c.now = c.now.Add(d)
			if c.afterSleep != nil {
				c.afterSleep()
			}
			return ctx.Err()
		},
	}
}

func (c *crashed) startRestart(fault Fault) (*Store, error) {
	return StartRestart(c.ctx, c.root, c.b, c.client, c.session, fault, c.restart())
}

func (c *crashed) open(fault Fault) *Store {
	c.t.Helper()
	s, err := c.startRestart(fault)
	check(c.t, err)
	c.t.Cleanup(func() { check(c.t, s.Close()) })
	return s
}

// crash ends the process the store belongs to, leaving its session at the witness.
func (c *crashed) crash(s *Store) {
	c.t.Helper()
	check(c.t, s.Close())
}

// interrupt leaves a staged, appended advance that the witness never saw.
func (c *crashed) interrupt(project string) cp.ID {
	c.t.Helper()
	s := c.open(cut("append.dir-synced"))
	want(c.t, appendOnly(c.ctx, s, c.seed(c.t, s, project)), Interrupted)
	c.crash(s)
	var disk staged
	check(c.t, json.Unmarshal(contents(c.t, c.stagePath()), &disk))
	intent, err := cp.ParseIntent("advance", "", disk.Intent)
	check(c.t, err)
	return intent.(cp.Advance).ID
}

func (c *crashed) status() cp.SlotInfo {
	c.t.Helper()
	q := cp.ReadRequest{Slot: c.slot, Challenge: id()}
	v, err := c.w.Administration().(cp.SlotAdministration).SlotStatus(c.ctx, q)
	check(c.t, err)
	info, err := cp.VerifySlotView(pub(c.witness), cp.OpSlotStatus, q, v)
	check(c.t, err)
	return info
}

func (c *crashed) policy(on bool) {
	c.t.Helper()
	_, err := c.w.Administration().(cp.SlotAdministration).SetPolicy(c.ctx, cp.PolicySet{
		ControlMutation: cp.ControlMutation{ID: id(), Expected: c.status().Position(c.slot)}, AutoReclaim: on})
	check(c.t, err)
}

func (c *crashed) acknowledge() {
	c.t.Helper()
	info := c.status()
	_, err := c.w.Administration().(cp.SlotAdministration).AckReclaim(c.ctx, cp.ReclaimAck{
		ControlMutation: cp.ControlMutation{ID: id(), Expected: info.Position(c.slot)}, Seen: info.Seen()})
	check(c.t, err)
}

// lapse lets the witness's lease on the current session run out.
func (c *crashed) lapse() { c.now = c.now.Add(cp.SessionLease) }

func (c *crashed) sessionIs(k []byte) bool {
	c.t.Helper()
	want, err := cp.KeyID(k)
	check(c.t, err)
	return c.state(c.t).SessionKeyID == want
}

// recorder records the witness calls of a process, and offers the stored
// proof submission that the link client offers.
type recorder struct {
	cp.SessionClient
	c             *crashed
	calls         []string
	reclaims      []cp.Reclaim
	reclaimTimes  []time.Time
	beforeReclaim func()
	// failAdvance makes the next Advance calls fail before the witness sees
	// them; inAdvance runs in an Advance the witness is about to see; onYield
	// runs before a Yield is sent.
	failAdvance int
	// holdAdvance makes the next Advance calls fail as the witness does under
	// the hold, before it commits anything.
	holdAdvance int
	inAdvance   func()
	onYield     func()
}

func (r *recorder) count(call string) int {
	n := 0
	for _, c := range r.calls {
		if c == call {
			n++
		}
	}
	return n
}

func (r *recorder) index(call string) int {
	for i, c := range r.calls {
		if c == call {
			return i
		}
	}
	return -1
}

func (r *recorder) Claim(ctx context.Context, q cp.Claim) (cp.Receipt, error) {
	r.calls = append(r.calls, "claim")
	return r.SessionClient.Claim(ctx, q)
}

func (r *recorder) Advance(ctx context.Context, q cp.Advance) (cp.Receipt, error) {
	r.calls = append(r.calls, "advance")
	if r.failAdvance > 0 {
		r.failAdvance--
		return cp.Receipt{}, cp.ErrUnavailable
	}
	if r.holdAdvance > 0 {
		r.holdAdvance--
		return cp.Receipt{}, &cp.Reason{Kind: cp.HoldUnacknowledged}
	}
	if r.inAdvance != nil {
		r.inAdvance()
	}
	return r.SessionClient.Advance(ctx, q)
}

func (r *recorder) Yield(ctx context.Context, q cp.Yield) (cp.Receipt, error) {
	r.calls = append(r.calls, "yield")
	if r.onYield != nil {
		r.onYield()
	}
	return r.SessionClient.Yield(ctx, q)
}

func (r *recorder) Reclaim(ctx context.Context, q cp.Reclaim) (cp.Receipt, error) {
	r.calls = append(r.calls, "reclaim")
	r.reclaims = append(r.reclaims, q)
	r.reclaimTimes = append(r.reclaimTimes, r.c.now)
	if r.beforeReclaim != nil {
		r.beforeReclaim()
	}
	return r.SessionClient.Reclaim(ctx, q)
}

func (r *recorder) SessionRead(ctx context.Context, q cp.ReadRequest) (cp.View, error) {
	r.calls = append(r.calls, "session-read")
	return r.SessionClient.SessionRead(ctx, q)
}

// SubmitAdvance is what the link client does: it signs the home half afresh
// and forwards the proof of the session that staged the advance.
func (r *recorder) SubmitAdvance(ctx context.Context, q cp.Advance, proof []byte) (cp.Receipt, error) {
	r.calls = append(r.calls, "advance-stored-proof")
	b, err := cp.AdvanceBody(q)
	if err != nil {
		return cp.Receipt{}, err
	}
	hs, err := cp.Sign(cp.HomeNamespace, r.c.home, b)
	if err != nil {
		return cp.Receipt{}, err
	}
	return r.c.w.RawSubmit(ctx, r.c.slot, pub(r.c.home), "advance", b, hs, proof)
}

func (c *crashed) renewOld() {
	c.t.Helper()
	_, err := c.old.SessionRead(c.ctx, cp.ReadRequest{Slot: c.slot, Challenge: id()})
	check(c.t, err)
}

func total(ds []time.Duration) (sum, longest time.Duration) {
	for _, d := range ds {
		sum += d
		longest = max(longest, d)
	}
	return
}

func TestStartAfterCrash(t *testing.T) {
	// The old process staged an advance and died before the witness saw it.
	// Its session is still the witness's. The new process submits the staged
	// advance with the proof the old one signed, waits out the lease, then
	// takes the session over.
	t.Run("ResumeStagedThenReclaim", func(t *testing.T) {
		c := newCrashed(t)
		c.policy(true)
		staged := c.interrupt("project")
		before := c.state(t)
		c.next()
		s := c.open(nil)

		r := c.rec
		if r.index("advance-stored-proof") < 0 || r.index("advance-stored-proof") > r.index("reclaim") || r.count("claim") != 0 ||
			r.count("advance-stored-proof") != 1 || r.count("reclaim") != 1 || r.count("advance") != 0 {
			t.Fatalf("calls %v: want the stored proof, then one reclaim", r.calls)
		}
		q := r.reclaims[0]
		if q.Local.Stage != cp.StageResumed || q.Class != cp.ClassRestart || q.Counter != 1 || q.Local.RootDigest != rootDigest(c.b.Identity) ||
			q.Local.Launch != c.head || q.BootID != "boot-1" || q.Process.PID != 4242 {
			t.Fatalf("reclaim statement %+v", q)
		}
		// The advance touched the old session's lease, so the whole lease is waited out, a minute at a time.
		if sum, longest := total(c.sleeps); sum != cp.SessionLease || longest > time.Minute {
			t.Fatalf("waited %v in steps up to %v", sum, longest)
		}
		after := c.state(t)
		if after.Head.Sequence != 1 || after.Fence != before.Fence+1 || !c.sessionIs(pub(c.session)) {
			t.Fatalf("witness %+v, before %+v", after, before)
		}
		l, err := s.Ledger()
		check(t, err)
		if l.Checkpoint() != after.Head {
			t.Fatal("ledger does not hold the resumed advance")
		}
		got := s.Restarted()
		if got.Resumed == nil || got.Resumed.ID != staged || got.Reclaim == nil {
			t.Fatalf("restart report %+v", got)
		}
		if last, err := s.LastReceipt(); err != nil || last == nil || last.ID != staged {
			t.Fatal("the resumed advance is not the retained receipt", err)
		}
		if _, err := os.Stat(c.stagePath()); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("stage after admission", err)
		}
		if info := c.status(); !info.Hold || info.Reclaims != 1 || info.LastClass != cp.ClassRestart || info.BootID != "boot-1" {
			t.Fatalf("slot status %+v", info)
		}
	})

	t.Run("LeaseLiveWaits", func(t *testing.T) {
		t.Run("ReclaimAfterTheRemainder", func(t *testing.T) {
			c := newCrashed(t)
			c.policy(true)
			c.crash(c.open(nil))
			c.now = c.now.Add(3 * time.Minute)
			c.next()
			c.open(nil)
			if sum, longest := total(c.sleeps); sum != cp.SessionLease-3*time.Minute || longest > time.Minute || len(c.sleeps) != 4 {
				t.Fatalf("waits %v", c.sleeps)
			}
			if c.rec.count("reclaim") != 1 || c.rec.reclaims[0].Local.Stage != cp.StageNone || !c.sessionIs(pub(c.session)) {
				t.Fatalf("calls %v", c.rec.calls)
			}
		})
		// The witness would refuse, but the home does not ask before the lease has run out.
		t.Run("NoReclaimWhileLive", func(t *testing.T) {
			c := newCrashed(t)
			c.policy(true)
			touched := c.now
			c.crash(c.open(nil))
			c.next()
			c.rec.beforeReclaim = func() {
				if c.now.Before(touched.Add(cp.SessionLease)) {
					t.Error("sent a reclaim before the lease lapsed")
				}
			}
			c.open(nil)
			if c.rec.count("reclaim") != 1 {
				t.Fatalf("sent %d reclaims over a live lease", c.rec.count("reclaim"))
			}
		})
		// The old process renews between the home's read and its reclaim: the
		// witness refuses with lease-live, and the next reclaim is a minute away at least.
		t.Run("RenewedBeforeTheReclaim", func(t *testing.T) {
			c := newCrashed(t)
			c.policy(true)
			c.crash(c.open(nil))
			c.lapse()
			c.next()
			renewed := false
			c.rec.beforeReclaim = func() {
				if !renewed {
					renewed = true
					c.renewOld()
				}
			}
			c.open(nil)
			r := c.rec
			if r.count("reclaim") != 2 || r.reclaimTimes[1].Sub(r.reclaimTimes[0]) < time.Minute || !c.sessionIs(pub(c.session)) {
				t.Fatalf("calls %v at %v", r.calls, r.reclaimTimes)
			}
		})
		// Another process that keeps renewing is not a crashed one: the owner decides.
		t.Run("StillRenewingAfterFifteenMinutes", func(t *testing.T) {
			c := newCrashed(t)
			c.policy(true)
			c.crash(c.open(nil))
			c.next()
			c.afterSleep = c.renewOld
			before := c.state(t)
			s, err := c.startRestart(nil)
			if s != nil {
				s.Close()
				t.Fatal("started against a session that keeps renewing")
			}
			want(t, err, LeaseLive)
			if Action(err) == "" || c.rec.count("reclaim") != 0 || c.rec.count("claim") != 0 || c.state(t) != before {
				t.Fatalf("calls %v: %v", c.rec.calls, err)
			}
			if sum, _ := total(c.sleeps); sum > 16*time.Minute {
				t.Fatalf("waited %v", sum)
			}
		})
	})

	t.Run("PolicyOffOwnerAction", func(t *testing.T) {
		for _, staged := range []bool{false, true} {
			c := newCrashed(t)
			if staged {
				c.interrupt("project")
			} else {
				c.crash(c.open(nil))
			}
			c.lapse()
			c.next()
			before := c.state(t)
			var stage []byte
			if staged {
				stage = contents(t, c.stagePath())
			}
			s, err := c.startRestart(nil)
			if s != nil {
				s.Close()
				t.Fatal("reclaimed with the policy off")
			}
			want(t, err, PolicyOff)
			if !strings.Contains(Action(err), "slot-policy") {
				t.Fatalf("action %q", Action(err))
			}
			// Nothing was sent: not even the stage, which would only extend the old lease.
			if c.rec.count("reclaim")+c.rec.count("claim")+c.rec.count("advance-stored-proof") != 0 || len(c.sleeps) != 0 || c.state(t) != before {
				t.Fatalf("staged %v: calls %v", staged, c.rec.calls)
			}
			if staged && string(contents(t, c.stagePath())) != string(stage) {
				t.Fatal("changed the stage")
			}
		}
	})

	t.Run("StageOtherSessionOwnerAction", func(t *testing.T) {
		c := newCrashed(t)
		c.policy(true)
		c.interrupt("project")
		// The owner released the stage's session and another process took the slot.
		_, err := c.w.Administration().Release(c.ctx, cp.Mutation{ID: id(), Expected: c.state(t)})
		check(t, err)
		c.next()
		_, err = c.client.Claim(c.ctx, cp.Claim{Mutation: cp.Mutation{ID: id(), Expected: c.state(t)}, NewSessionPublicKey: pub(c.session)})
		check(t, err)
		c.next()
		before, stage := c.state(t), contents(t, c.stagePath())
		s, err := c.startRestart(nil)
		if s != nil {
			s.Close()
			t.Fatal("admitted a store over a stage of another session")
		}
		want(t, err, StageOtherSession)
		if Action(err) == "" || c.rec.count("advance-stored-proof")+c.rec.count("reclaim")+c.rec.count("claim") != 0 || c.state(t) != before {
			t.Fatalf("calls %v: %v", c.rec.calls, err)
		}
		if string(contents(t, c.stagePath())) != string(stage) {
			t.Fatal("changed the stage")
		}
	})

	t.Run("LaunchHeadBehindOwnerAction", func(t *testing.T) {
		c := newCrashed(t)
		c.policy(true)
		c.crash(c.open(nil)) // the claim records launch head 5
		if info := c.status(); info.LastLaunch == nil || *info.LastLaunch != c.head || info.BootID != "boot-1" {
			t.Fatalf("the claim recorded %+v", info)
		}
		c.lapse()
		c.next()
		c.head.Sequence = 3 // a backup of the launch log was restored
		before := c.state(t)
		s, err := c.startRestart(nil)
		if s != nil {
			s.Close()
			t.Fatal("reclaimed with a launch log behind the witness's")
		}
		want(t, err, LaunchHeadBehind)
		if Action(err) == "" || c.rec.count("reclaim") != 1 || c.state(t) != before || len(c.sleeps) != 0 {
			t.Fatalf("calls %v: %v", c.rec.calls, err)
		}
	})

	t.Run("LeaseTooShortRefused", func(t *testing.T) {
		c := newCrashed(t)
		c.policy(true)
		before := c.state(t)
		r := c.restart()
		r.Freshness = 6 * time.Minute
		s, err := StartRestart(c.ctx, c.root, c.b, c.client, c.session, nil, r)
		if s != nil {
			s.Close()
			t.Fatal("started with a lease that does not cover F")
		}
		want(t, err, LeaseTooShort)
		if Action(err) == "" || c.rec.count("claim") != 0 || c.state(t) != before {
			t.Fatalf("calls %v: %v", c.rec.calls, err)
		}
		// The bound is (F + 60 s) x 1.01 / 0.99 + 30 s: 398 s at the default F.
		for _, tc := range []struct {
			f    time.Duration
			ok   bool
			name string
		}{{5 * time.Minute, true, "default"}, {302 * time.Second, true, "just inside"}, {330 * time.Second, false, "just outside"}, {time.Hour, false, "hour"}} {
			if leaseCovers(cp.SessionLease, tc.f) != tc.ok {
				t.Errorf("%s: F %v covered by %v: want %v", tc.name, tc.f, cp.SessionLease, tc.ok)
			}
		}
		if !leaseCovers(398*time.Second, 5*time.Minute) || leaseCovers(397*time.Second, 5*time.Minute) {
			t.Error("the bound at F of five minutes is 398 s")
		}
	})

	// A reclaim's identifiers are printable ASCII without a space, 1 to 128
	// bytes. Nothing else is sent, and nothing is locked or changed first.
	t.Run("IdentifierGrammar", func(t *testing.T) {
		c := newCrashed(t)
		before := c.state(t)
		for name, change := range map[string]func(*Restart){
			"boot with a space":      func(r *Restart) { r.BootID = "boot 1" },
			"boot with a newline":    func(r *Restart) { r.BootID = "boot\n1" },
			"boot empty":             func(r *Restart) { r.BootID = "" },
			"boot not ASCII":         func(r *Restart) { r.BootID = "bööt" },
			"boot too long":          func(r *Restart) { r.BootID = strings.Repeat("b", 129) },
			"invocation with escape": func(r *Restart) { r.Process.InvocationID = "inv\x1b[2J" },
			"launch log with a tab":  func(r *Restart) { r.Launch.LogID = "log\tid" },
			"chain hash uppercase":   func(r *Restart) { r.Launch.ChainHash = strings.Repeat("A", 64) },
			"chain hash short":       func(r *Restart) { r.Launch.ChainHash = "abc" },
			"no process ID":          func(r *Restart) { r.Process.PID = 0 },
			"negative freshness":     func(r *Restart) { r.Freshness = -1 },
		} {
			r := c.restart()
			change(&r)
			s, err := StartRestart(c.ctx, c.root, c.b, c.client, c.session, nil, r)
			if s != nil {
				s.Close()
			}
			var e *Error
			if !errors.As(err, &e) || e.Reason != InvalidRestart {
				t.Errorf("%s: %v", name, err)
			}
		}
		longest := c.restart()
		longest.BootID = strings.Repeat("~", 128)
		check(t, longest.validate())
		if len(c.rec.calls) != 0 || c.state(t) != before {
			t.Fatalf("a refused statement reached the witness: %v", c.rec.calls)
		}
	})

	// The new process dies after it submitted the old one's advance. The next
	// finds the witness at the advance, takes its receipt and reclaims.
	t.Run("ResumedThenCut", func(t *testing.T) {
		c := newCrashed(t)
		c.policy(true)
		staged := c.interrupt("project")
		c.next()
		s, err := c.startRestart(cut("start.resumed"))
		if s != nil {
			s.Close()
		}
		want(t, err, Interrupted)
		if c.state(t).Head.Sequence != 1 || c.rec.count("reclaim") != 0 {
			t.Fatalf("calls %v", c.rec.calls)
		}
		c.next()
		got := c.open(nil)
		if c.rec.count("advance-stored-proof") != 0 || c.rec.count("reclaim") != 1 || c.rec.reclaims[0].Local.Stage != cp.StageNone || !c.sessionIs(pub(c.session)) {
			t.Fatalf("calls %v", c.rec.calls)
		}
		if last, err := got.LastReceipt(); err != nil || last == nil || last.ID != staged {
			t.Fatal("the receipt of the resumed advance was not retained", err)
		}
		if _, err := os.Stat(c.stagePath()); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("stage after admission", err)
		}
	})

	// After a reclaim the slot is under the hold. The store reads the slot before
	// it stages anything, so an advance is refused with nothing left behind and
	// the store keeps issuing; the owner's acknowledgement lets the next one commit.
	t.Run("AdvanceUnderHold", func(t *testing.T) {
		c := newCrashed(t)
		c.policy(true)
		c.crash(c.open(nil))
		c.lapse()
		c.next()
		s := c.open(nil)
		ledger := contents(t, c.ledgerPath())
		for range 2 {
			err := appendOnly(c.ctx, s, c.seed(t, s, "project"))
			want(t, err, HoldUnacknowledged)
			if Action(err) == "" || c.state(t).Head.Sequence != 0 {
				t.Fatalf("hold: %v", err)
			}
			if _, err := os.Stat(c.stagePath()); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("a refused advance left a stage", err)
			}
			if string(contents(t, c.ledgerPath())) != string(ledger) || c.rec.count("advance") != 0 {
				t.Fatalf("a refused advance left a record or reached the witness: %v", c.rec.calls)
			}
			if _, err := s.Ledger(); err != nil {
				t.Fatal("the store stopped issuing", err)
			}
			_, err = s.RetryAdvance(c.ctx)
			want(t, err, Unknown)
		}
		c.acknowledge()
		check(t, appendOnly(c.ctx, s, c.seed(t, s, "project")))
		if c.state(t).Head.Sequence != 1 {
			t.Fatal("the advance after the acknowledgement did not commit")
		}
		check(t, appendOnly(c.ctx, s, c.seed(t, s, "second")))
	})

	// A restart after a refused advance has nothing to resume, before and after
	// the owner's acknowledgement: the refused command is never committed.
	t.Run("ResumeUnderHoldOwnerAction", func(t *testing.T) {
		c := newCrashed(t)
		c.policy(true)
		c.crash(c.open(nil))
		c.lapse()
		c.next()
		held := c.open(nil)
		ledger := contents(t, c.ledgerPath())
		err := appendOnly(c.ctx, held, c.seed(t, held, "refused"))
		want(t, err, HoldUnacknowledged)
		if Action(err) == "" {
			t.Fatal("no action for the owner")
		}
		check(t, held.Close())
		c.acknowledge()
		c.lapse()
		c.next()
		got := c.open(nil)
		if got.Restarted().Resumed != nil || c.rec.count("advance-stored-proof") != 0 || c.rec.count("advance") != 0 ||
			c.state(t).Head.Sequence != 0 || string(contents(t, c.ledgerPath())) != string(ledger) {
			t.Fatalf("the restart committed or kept the refused advance: %v", c.rec.calls)
		}
		c.acknowledge()
		check(t, appendOnly(c.ctx, got, c.seed(t, got, "later")))
		if l, err := got.Ledger(); err != nil || l.Checkpoint() != c.state(t).Head || c.state(t).Head.Sequence != 1 {
			t.Fatal("the next advance is not the only one", err)
		}
	})

	// The hold can arrive between the store's read and its advance. The witness
	// commits nothing then, and the store takes the record back, drops the stage
	// and the pending request, and keeps issuing; a restart commits nothing old.
	t.Run("HoldArrivesAfterTheRead", func(t *testing.T) {
		c := newCrashed(t)
		c.policy(true)
		s := c.open(nil)
		ledger := contents(t, c.ledgerPath())
		c.rec.holdAdvance = 1
		want(t, appendOnly(c.ctx, s, c.seed(t, s, "refused")), HoldUnacknowledged)
		if _, err := os.Stat(c.stagePath()); !errors.Is(err, os.ErrNotExist) || string(contents(t, c.ledgerPath())) != string(ledger) {
			t.Fatal("the refused advance left a stage or a record")
		}
		if _, err := s.Ledger(); err != nil {
			t.Fatal("the store stopped issuing", err)
		}
		_, err := s.RetryAdvance(c.ctx)
		want(t, err, Unknown)
		check(t, s.Close())

		c.lapse()
		c.next()
		got := c.open(nil)
		if got.Restarted().Resumed != nil || c.rec.count("advance-stored-proof") != 0 || c.state(t).Head.Sequence != 0 {
			t.Fatalf("a restart committed the refused advance: %v", c.rec.calls)
		}
		c.acknowledge()
		c.rec.holdAdvance = 0
		check(t, appendOnly(c.ctx, got, c.seed(t, got, "later")))
		if c.state(t).Head.Sequence != 1 {
			t.Fatal("the store did not issue after the refusal")
		}
	})

	// A crash between taking the record back and removing the stage leaves a
	// stage whose record is not appended: the next process submits nothing.
	t.Run("HoldRefusalInterruptedInTheUndo", func(t *testing.T) {
		c := newCrashed(t)
		c.policy(true)
		s := c.open(&once{point: "discard.truncated"})
		ledger := contents(t, c.ledgerPath())
		c.rec.holdAdvance = 1
		want(t, appendOnly(c.ctx, s, c.seed(t, s, "refused")), Interrupted)
		_, err := s.Ledger()
		want(t, err, Closed)
		check(t, s.Close())
		if _, err := os.Stat(c.stagePath()); err != nil || string(contents(t, c.ledgerPath())) != string(ledger) {
			t.Fatal("expected the stage to remain over an unchanged ledger", err)
		}
		c.lapse()
		c.next()
		c.rec.holdAdvance = 0
		got := c.open(nil)
		if got.Restarted().Resumed != nil || c.rec.count("advance-stored-proof") != 0 || c.state(t).Head.Sequence != 0 {
			t.Fatalf("a restart committed the refused advance: %v", c.rec.calls)
		}
		c.acknowledge()
		check(t, appendOnly(c.ctx, got, c.seed(t, got, "later")))
		if c.state(t).Head.Sequence != 1 {
			t.Fatal("the store did not issue after the restart")
		}
	})

	// A free session is claimed, not reclaimed, and the claim records the boot.
	t.Run("FreeSessionClaims", func(t *testing.T) {
		c := newCrashed(t)
		c.open(nil)
		if c.rec.count("claim") != 1 || c.rec.count("reclaim") != 0 || len(c.sleeps) != 0 {
			t.Fatalf("calls %v", c.rec.calls)
		}
		if info := c.status(); info.BootID != "boot-1" || info.LastLaunch == nil || *info.LastLaunch != c.head || info.Hold {
			t.Fatalf("slot status %+v", info)
		}
	})

	// A plain Start never takes an occupied session over, with or without the policy.
	t.Run("PlainStartStaysOccupied", func(t *testing.T) {
		c := newCrashed(t)
		c.policy(true)
		c.crash(c.open(nil))
		c.lapse()
		c.next()
		c.refused(t, Occupied)
		if c.rec.count("reclaim") != 0 {
			t.Fatal("a plain start reclaimed")
		}
	})
}
