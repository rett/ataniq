package homeclient

import (
	"bytes"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homegate"
	"ataniq/internal/instanceid"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
)

// v3Registry adapts the real version 3 registry (internal/leadregistry) to the
// Registry port, as the managed composition does, so that a catch-up is
// judged by the registry's own rules and not only by the fake's. The registry
// keeps no inhibitions: they stay in memory here.
type v3Registry struct {
	t    *testing.T
	dir  string
	pins leadregistry.HomePins
	hdr  RegistryHeader

	mu    sync.Mutex
	r     *leadregistry.Registry
	lines [][]byte // the launch-begins written, in registry order
	// done is the outcome and reason the registry recorded for a launch
	// intent that is no longer its role's current one.
	done map[string][2]string
	inh  []Inhibition
	ops  []string
}

// useInstance makes a state root with a new instance, and makes the
// fixture's authority and store incarnation that instance's until the test
// ends, so that the records of the fake home are this daemon's. It returns
// the registry folder.
func useInstance(t *testing.T) (string, instanceid.Identity) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "state")
	f, err := instanceid.OpenRoot(root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	id, err := instanceid.InitAt(f, "")
	if err != nil {
		t.Fatal(err)
	}
	authority, incarnation := tAuthority, tIncarnation
	tAuthority, tIncarnation = id.Authority, id.Incarnation
	t.Cleanup(func() { tAuthority, tIncarnation = authority, incarnation })
	return filepath.Join(root, "registry"), id
}

// newV3Rig is a rig whose registry is the real version 3 registry, with a
// fake home attached.
func newV3Rig(t *testing.T) (*rig, *fakeHome, *v3Registry) {
	t.Helper()
	dir, id := useInstance(t)
	reg := &v3Registry{t: t, dir: dir, done: map[string][2]string{},
		pins: leadregistry.HomePins{Key: pubOf(tHomeKey), LedgerID: tLedgerID, LaunchLogID: tLogID, BootID: tBoot},
		hdr: RegistryHeader{Version: 3, Authority: id.Authority, Incarnation: id.Incarnation,
			HomeKeyID: homegate.KeyID(pubOf(tHomeKey)), LedgerID: tLedgerID, LaunchLogID: tLogID}}
	reg.open()
	r := newRig(t)
	r.cfg.Registry = reg
	return r, r.attachHome(), reg
}

func (g *v3Registry) open() {
	g.t.Helper()
	r, err := leadregistry.OpenManaged(g.dir, leadregistry.Options{}, g.pins)
	if err != nil {
		g.t.Fatalf("OpenManaged: %v", err)
	}
	g.mu.Lock()
	g.r = r
	g.mu.Unlock()
	g.t.Cleanup(func() { r.Close() })
}

// reopen closes the registry and replays its journal.
func (g *v3Registry) reopen() {
	g.t.Helper()
	g.mu.Lock()
	g.r.Close()
	g.mu.Unlock()
	g.open()
}

// define defines the lead of project with the home's row of the fixture.
func (g *v3Registry) define(project string) {
	g.t.Helper()
	role, err := leadrole.Parse(leadRole(project))
	if err != nil {
		g.t.Fatal(err)
	}
	a := leadregistry.Assignment{Head: headOf(leadKey(project)), PublicDigest: hex64("1d2c3b4a"),
		Ledger: leadregistry.LedgerRef{Digest: hex64("9a8b7c6d"), LedgerID: tLedgerID, Sequence: 5}}
	profile := leadregistry.Requested{Provider: leadregistry.DefaultCoordinatorProvider, Version: "2.1.0", Model: "model-a",
		Effort: "high", PermissionMode: "default", AccessMode: "workspace"}
	if _, err := g.r.DefineBound(role, leadregistry.ManagerAtaniq, profile, a); err != nil {
		g.t.Fatalf("DefineBound(%s): %v", role, err)
	}
}

func (g *v3Registry) Header() (RegistryHeader, error) { return g.hdr, nil }

func (g *v3Registry) Launches() ([]RecordedLaunch, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []RecordedLaunch
	for _, line := range g.lines {
		rec, err := launchrec.Decode(line)
		if err != nil {
			return nil, err
		}
		role, err := leadrole.Parse(rec.Role)
		if err != nil {
			return nil, err
		}
		e, err := g.r.Get(role)
		if err != nil {
			return nil, err
		}
		l := RecordedLaunch{Line: bytes.Clone(line)}
		if in := e.Intent; in != nil && in.ID == rec.LaunchIntent {
			if in.Outcome != leadregistry.OutcomePending {
				l.Outcome, l.Reason = string(in.Outcome), string(in.OutcomeReason)
			}
		} else if d, ok := g.done[rec.LaunchIntent]; ok {
			l.Outcome, l.Reason = d[0], d[1]
		} else {
			return nil, errors.New("v3 adapter: a launch that is not current has no outcome")
		}
		out = append(out, l)
	}
	return out, nil
}

func (g *v3Registry) BeginLaunchBound(line []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	rec, err := launchrec.Decode(line)
	if err != nil {
		return err
	}
	role, err := leadrole.Parse(rec.Role)
	if err != nil {
		return err
	}
	if _, err := g.r.BeginLaunchBound(role, line); err != nil {
		why := "other"
		if errors.Is(err, leadregistry.ErrLaunchPending) {
			why = "launch-pending"
		}
		g.ops = append(g.ops, "refused:"+itoa(rec.Sequence)+":"+why)
		return err
	}
	g.lines = append(g.lines, bytes.Clone(line))
	g.ops = append(g.ops, "begin:"+itoa(rec.Sequence))
	return nil
}

func (g *v3Registry) RecordOutcome(o Outcome) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	role, err := leadrole.Parse(o.Role)
	if err != nil {
		return err
	}
	reason := leadregistry.OutcomeReason(o.Reason)
	if o.RecoveredFromLog {
		reason = leadregistry.OutcomeReasonRecoveredFromLog
	}
	e, err := g.r.RecordOutcomeWith(role, o.Launch.Intent, o.Launch.Epoch, leadregistry.Outcome(o.Outcome),
		leadregistry.UnitEvidence{}, leadregistry.OutcomeOptions{Reason: reason})
	if err != nil {
		return err
	}
	g.done[o.Launch.Intent] = [2]string{string(e.Intent.Outcome), string(e.Intent.OutcomeReason)}
	g.ops = append(g.ops, "outcome:"+o.Launch.Intent[:8]+":"+o.Outcome+":"+string(reason))
	return nil
}

func (g *v3Registry) Inhibit(in Inhibition) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.inh = append(g.inh, in)
	return nil
}

func (g *v3Registry) Inhibitions() ([]Inhibition, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]Inhibition(nil), g.inh...), nil
}

func (g *v3Registry) opLog() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.ops...)
}

// current is the current launch intent of the lead of project.
func (g *v3Registry) current(project string) leadregistry.Intent {
	g.t.Helper()
	role, err := leadrole.Parse(leadRole(project))
	if err != nil {
		g.t.Fatal(err)
	}
	e, err := g.r.Get(role)
	if err != nil || e.Intent == nil {
		g.t.Fatalf("Get(%s): %v, intent %v", role, err, e.Intent)
	}
	return *e.Intent
}

// head is the registry's launch head.
func (g *v3Registry) head() uint64 {
	g.t.Helper()
	h, err := g.r.LaunchHead()
	if err != nil {
		g.t.Fatal(err)
	}
	return h
}

func init() {
	// The registry holds launch N of alpha pending (it lost the outcome) and
	// the home signed N+1 with N's outcome in supersedes. Registry v3 refuses
	// N+1 while N is pending, so the catch-up writes N's outcome from N+1
	// first, marked recovered-from-log, then N+1 (N1 1.4, C9).
	hc("CatchUpRecoversPendingPredecessorV3", func(t *testing.T) {
		r, h, reg := newV3Rig(t)
		reg.define("alpha")
		first := h.grow("alpha")[0]
		second := h.issue(recSpec{Key: leadKey("alpha"), Supersedes: h.supersedes(leadKey("alpha"), leadRole("alpha"), "failed")})
		h.keepLocked(second)
		if err := reg.BeginLaunchBound(first); err != nil {
			t.Fatal(err)
		}
		c := r.serve()
		if err := c.LaunchCheck(bg); err != nil {
			t.Fatalf("LaunchCheck: %v (ops %v)", err, reg.opLog())
		}
		n := idOf(t, first).Intent[:8]
		ops := reg.opLog()
		if len(ops) < 3 || ops[1] != "outcome:"+n+":failed:recovered-from-log" || ops[2] != "begin:2" {
			t.Fatalf("ops %v", ops)
		}
		wantSecond := func() {
			t.Helper()
			in := reg.current("alpha")
			if reg.head() != 2 || in.Epoch != 2 || !bytes.Equal(in.Binding, second) ||
				in.Outcome != leadregistry.OutcomeAbandoned || in.OutcomeReason != leadregistry.OutcomeReasonNeverSent {
				t.Fatalf("head %d, intent %+v", reg.head(), in)
			}
		}
		wantSecond()
		if d := reg.done[idOf(t, first).Intent]; d != [2]string{"failed", "recovered-from-log"} {
			t.Fatalf("outcome of N: %v", d)
		}
		if n := r.notices.kind(DispositionOutcomeRecovered); len(n) != 1 || n[0].Launch == nil || *n[0].Launch != idOf(t, first) {
			t.Fatalf("notices: %+v", r.notices.all())
		}
		if err := c.StartAllowed(leadKey("alpha")); err != nil {
			t.Fatalf("StartAllowed: %v", err)
		}
		// The journal replays to the same.
		reg.reopen()
		wantSecond()
	})

	// The same, with launch N and N+1 both above the registry's last, in
	// one catch-up page: N's launch-begin, N's outcome from N+1, N+1.
	hc("CatchUpRecoversPredecessorInOnePageV3", func(t *testing.T) {
		r, h, reg := newV3Rig(t)
		reg.define("alpha")
		reg.define("beta")
		lines := h.grow("alpha", "beta")
		third := h.issue(recSpec{Key: leadKey("beta"), Supersedes: h.supersedes(leadKey("beta"), leadRole("beta"), "failed")})
		h.keepLocked(third)
		if err := reg.BeginLaunchBound(lines[0]); err != nil {
			t.Fatal(err)
		}
		if err := reg.RecordOutcome(Outcome{Key: leadKey("alpha"), Role: leadRole("alpha"),
			Launch: idOf(t, lines[0]), Outcome: "launched"}); err != nil {
			t.Fatal(err)
		}
		c := r.serve()
		if err := c.LaunchCheck(bg); err != nil {
			t.Fatalf("LaunchCheck: %v (ops %v)", err, reg.opLog())
		}
		n := idOf(t, lines[1]).Intent[:8]
		ops := reg.opLog()[2:]
		want := []string{"begin:2", "outcome:" + n + ":failed:recovered-from-log", "begin:3"}
		if len(ops) < 3 || ops[0] != want[0] || ops[1] != want[1] || ops[2] != want[2] {
			t.Fatalf("ops %v, want %v first", ops, want)
		}
		wantThird := func() {
			t.Helper()
			in := reg.current("beta")
			if reg.head() != 3 || in.Epoch != 2 || !bytes.Equal(in.Binding, third) ||
				in.Outcome != leadregistry.OutcomeAbandoned || in.OutcomeReason != leadregistry.OutcomeReasonNeverSent {
				t.Fatalf("head %d, intent %+v", reg.head(), in)
			}
		}
		wantThird()
		// A gap of two: beta stays inhibited registry-behind (C9).
		wantReason(t, c.StartAllowed(leadKey("beta")), ErrInhibited)
		if err := c.StartAllowed(leadKey("alpha")); err != nil {
			t.Fatalf("StartAllowed(alpha): %v", err)
		}
		reg.reopen()
		wantThird()
	})
}
