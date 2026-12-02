package leadregistry

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/leadrole"
	"ataniq/internal/unitid"
)

func init() {
	v3("BindingMismatchRefused", func(t *testing.T) {
		g := newV3Rig(t)
		a, b := lead(t, "alpha"), lead(t, "beta")
		g.define(a)
		g.define(b)
		base := bindSpec{role: a, seq: 1, epoch: 1}
		with := func(mod func(*launchrec.Record)) []byte {
			s := base
			s.mod = mod
			return g.seal(g.record(s))
		}
		good := g.seal(g.record(base))
		flipped := flipRequestID(good) // still a record, no longer the signed one
		workload := func() launchrec.Record {
			r := g.record(base)
			name, err := r.WorkloadName()
			if err != nil {
				t.Fatal(err)
			}
			r.Unit.Name = name
			return r
		}
		for _, c := range []struct {
			name string
			role leadrole.Role
			line []byte
			want error
		}{
			{"another key's signature", a, g.sealWith(v3OtherKey(), g.record(base)), launchrec.ErrBadSignature},
			{"a flipped byte", a, flipped, launchrec.ErrBadSignature},
			{"a unit that does not derive", a, g.signAsIs(workload()), launchrec.ErrNameMismatch},
			{"another launch log", a, with(func(r *launchrec.Record) { r.LogID = strings.Repeat("ab", 16) }), nil},
			{"another incarnation", a, with(func(r *launchrec.Record) { r.Holder.Incarnation = strings.Repeat("ab", 16) }), nil},
			{"another authority", a, with(func(r *launchrec.Record) { r.Holder.Authority = strings.Repeat("cd", 32) }), nil},
			{"key.home that is not the authority", a, with(func(r *launchrec.Record) {
				r.Key.Home = strings.Repeat("ef", 32)
				r.Head.Key = r.Key
			}), nil},
			{"a key other than the define's", a, with(func(r *launchrec.Record) {
				r.Key.Role = "other"
				r.Head.Key = r.Key
			}), nil},
			{"a role argument other than the binding's", b, good, nil},
		} {
			g.refusedBoth(c.name, c.role, c.line, c.want)
			if head, _ := g.r.LaunchHead(); head != 0 {
				t.Fatalf("%s: the launch head is %d", c.name, head)
			}
		}
		// An undefined role is no binding's role.
		if _, err := g.r.BeginLaunchBound(lead(t, "ghost"), good); !errors.Is(err, ErrBindingRefused) {
			t.Fatalf("a role that is not the binding's: %v", err)
		}
		g.refusedBoth("an undefined role", lead(t, "ghost"), g.seal(g.record(bindSpec{role: lead(t, "ghost"), seq: 1, epoch: 1})), ErrNoRole)
		if _, err := g.r.BeginLaunchBound(a, good); err != nil {
			t.Fatalf("the good binding: %v", err)
		}

		// A launch-begin found in a journal must be its binding's own, member
		// by member, and a binding that does not verify is damage.
		g2 := newV3Rig(t)
		g2.define(a)
		rec := g2.record(base)
		line := g2.seal(rec)
		n := len(journalLines(g2.journal()))
		other := strings.Repeat("0", 31) + "1"
		for name, mut := range map[string]func(*beginPayload){
			"intent":         func(p *beginPayload) { p.IntentID = other },
			"epoch":          func(p *beginPayload) { p.Epoch++ },
			"unit":           func(p *beginPayload) { p.UnitName = workload().Unit.Name },
			"profile_digest": func(p *beginPayload) { p.ProfileDigest = hex64("ab") },
			"parent_epoch":   func(p *beginPayload) { p.ParentEpoch = 4 },
			"boot_id":        func(p *beginPayload) { p.BootID = v3BootB },
		} {
			p := newBoundBegin(a, rec, line)
			mut(p)
			err := g2.tryOpen(g2.journalPlus(g2.craft(kindLaunchBegin, a, p)))
			wantCorrupt(t, err, n+1, name)
			if !strings.Contains(err.Error(), "binding") {
				t.Errorf("%s: %v does not say what differs", name, err)
			}
		}
		nokey := g2.sealWith(v3OtherKey(), rec)
		err := g2.tryOpen(g2.journalPlus(g2.craftBegin(a, nokey)))
		wantCorrupt(t, err, n+1, "a binding of another key")
		wantCorrupt(t, g2.tryOpen(g2.journalPlus(g2.craftBegin(a, flipRequestID(line)))), n+1, "a tampered binding")
		// The binding is standard padded base64 of a record, nothing else.
		p := newBoundBegin(a, rec, line)
		p.Binding = strings.TrimRight(p.Binding, "=")
		wantCorrupt(t, g2.tryOpen(g2.journalPlus(g2.craft(kindLaunchBegin, a, p))), n+1, "unpadded base64")
		p.Binding = "AAAA"
		wantCorrupt(t, g2.tryOpen(g2.journalPlus(g2.craft(kindLaunchBegin, a, p))), n+1, "not a record")
		// The unmodified line is the one the registry itself writes.
		if err := g2.tryOpen(g2.journalPlus(g2.craftBegin(a, line))); err != nil {
			t.Fatalf("an honest launch-begin: %v", err)
		}
	})

	v3("EpochFromBinding", func(t *testing.T) {
		g := newV3Rig(t)
		a := lead(t, "alpha")
		g.define(a)
		r3 := g.record(bindSpec{role: a, seq: 1, epoch: 3})
		in, err := g.r.BeginLaunchBound(a, g.seal(r3))
		if err != nil || in.Epoch != 3 || in.ID != r3.LaunchIntent || in.Outcome != OutcomePending {
			t.Fatalf("first binding: %+v %v", in, err)
		}
		if e, _ := g.r.Get(a); e.Epoch != 3 || e.Intent.ID != r3.LaunchIntent || e.Shown.State != StateStarting {
			t.Fatalf("entry %+v", e)
		}
		g.outcome(a, in, OutcomeLaunched, "")
		sup := &launchrec.Supersedes{RoleEpoch: 3, LaunchIntent: in.ID, Outcome: "launched"}
		r5 := g.record(bindSpec{role: a, seq: 2, epoch: 5, supersedes: sup})
		in5, err := g.r.BeginLaunchBound(a, g.seal(r5))
		if err != nil || in5.Epoch != 5 || in5.ID != r5.LaunchIntent {
			t.Fatalf("second binding: %+v %v", in5, err)
		}
		// Neither the same epoch nor a lower one: the home allocates them
		// and they only rise.
		g.outcome(a, in5, OutcomeFailed, "")
		sup5 := &launchrec.Supersedes{RoleEpoch: 5, LaunchIntent: in5.ID, Outcome: "failed"}
		for _, epoch := range []uint64{5, 4} {
			line := g.seal(g.record(bindSpec{role: a, seq: 3, epoch: epoch, supersedes: sup5}))
			g.refusedBoth("epoch", a, line, ErrStaleEpoch)
		}
		line := g.seal(g.record(bindSpec{role: a, seq: 3, epoch: 6, supersedes: sup5}))
		if _, err := g.r.BeginLaunchBound(a, line); err != nil {
			t.Fatal(err)
		}

		// A coordinator's parent epoch and identity come from its binding's
		// parent.
		c := coord(t, "alpha", "feat")
		g.define(c)
		parent := &launchrec.Parent{RoleEpoch: 6, LaunchIntent: intentOf(a, 6)}
		rc := g.record(bindSpec{role: c, seq: 4, epoch: 2, parent: parent})
		inc, err := g.r.BeginLaunchBound(c, g.seal(rc))
		if err != nil {
			t.Fatal(err)
		}
		if inc.Epoch != 2 || inc.ParentEpoch != 6 || inc.ParentIntent != parent.LaunchIntent || inc.Identity != c.Identity(6, 2) {
			t.Fatalf("coordinator intent %+v", inc)
		}
		// The registry read no randomness (noRand fails the test) and a replay
		// gives the same entries.
		want := snapshot(t, g.r)
		g.reopen()
		if !sameEntries(snapshot(t, g.r), want) {
			t.Fatal("replay differs")
		}
	})

	v3("UnitNameFromBinding", func(t *testing.T) {
		g := newV3Rig(t)
		a := lead(t, "alpha")
		g.define(a)
		rec := g.record(bindSpec{role: a, seq: 1, epoch: 1})
		in, err := g.r.BeginLaunchBound(a, g.seal(rec))
		if err != nil {
			t.Fatal(err)
		}
		workload, err := rec.WorkloadName()
		if err != nil {
			t.Fatal(err)
		}
		if in.UnitName != rec.Unit.Name || in.WorkloadUnit != workload || in.TupleDigest != rec.Unit.TupleDigest {
			t.Fatalf("intent %+v", in)
		}
		hs, hp, herr := unitid.ParseName(in.UnitName)
		ws, wp, werr := unitid.ParseName(in.WorkloadUnit)
		if herr != nil || werr != nil || hs != ws || hp != unitid.Holder || wp != unitid.Workload {
			t.Fatalf("names %q %q: %v %v", in.UnitName, in.WorkloadUnit, herr, werr)
		}
		// The role's legacy name is nowhere: not in the journal, not in the
		// entry.
		e, _ := g.r.Get(a)
		if legacy := a.UnitName(); bytes.Contains(g.journal(), []byte(legacy)) || strings.Contains(fmt.Sprintf("%+v", e), legacy) {
			t.Fatalf("the legacy unit name %q is recorded", legacy)
		}
		// A name that is not the holder's of this launch is refused: the
		// workload's, or another launch's.
		other := g.record(bindSpec{role: a, seq: 1, epoch: 2})
		for name, name2 := range map[string]string{"the workload name": workload, "another launch's name": other.Unit.Name} {
			g2 := newV3Rig(t)
			g2.define(a)
			bad := g2.record(bindSpec{role: a, seq: 1, epoch: 1})
			bad.Unit.Name = name2
			_, err := g2.r.BeginLaunchBound(a, g2.signAsIs(bad))
			if !errors.Is(err, ErrBindingRefused) || !errors.Is(err, launchrec.ErrNameMismatch) {
				t.Errorf("%s: %v", name, err)
			}
		}
	})

	v3("BeginLaunchWithRefusesV3", func(t *testing.T) {
		g := newV3Rig(t)
		a := lead(t, "alpha")
		g.define(a)
		before := g.journal()
		v := ProjectVersion{HomeGeneration: 1, Revision: 1}
		for name, call := range map[string]func() error{
			"BeginLaunch":                   func() error { _, err := g.r.BeginLaunch(a); return err },
			"BeginLaunchWith":               func() error { _, err := g.r.BeginLaunchWith(a, LaunchOptions{}); return err },
			"BeginLaunchWith and a boot":    func() error { _, err := g.r.BeginLaunchWith(a, LaunchOptions{BootIdentity: v3BootA}); return err },
			"BeginLaunchWith and a version": func() error { _, err := g.r.BeginLaunchWith(a, LaunchOptions{Project: &v}); return err },
			"Define":                        func() error { _, err := g.r.Define(a, ManagerAtaniq, goodProfile()); return err },
			"DefineAt":                      func() error { _, err := g.r.DefineAt(a, ManagerAtaniq, goodProfile(), v); return err },
		} {
			if err := call(); !errors.Is(err, ErrCrossMode) {
				t.Errorf("%s: %v", name, err)
			}
		}
		if !bytes.Equal(g.journal(), before) {
			t.Fatal("a refused call wrote")
		}
		if e, _ := g.r.Get(a); e.Epoch != 0 || e.Intent != nil {
			t.Fatalf("a refused launch took an epoch: %+v", e)
		}

		// And the other way: a registry of version 2 refuses what is managed.
		dir, self := instanceRegistry(t)
		r := openReg(t, dir)
		if err := r.SetProjectAssignment("sample", self, ProjectVersion{}, true); err != nil {
			t.Fatal(err)
		}
		role := lead(t, "sample")
		size := journalSize(t, dir)
		if _, err := r.BeginLaunchBound(role, []byte("not a binding\n")); !errors.Is(err, ErrCrossMode) {
			t.Fatalf("BeginLaunchBound on version 2: %v", err)
		}
		if _, err := r.DefineBound(role, ManagerAtaniq, goodProfile(), g.assignment("sample", 5, 1)); !errors.Is(err, ErrCrossMode) {
			t.Fatalf("DefineBound on version 2: %v", err)
		}
		if journalSize(t, dir) != size {
			t.Fatal("a refused call wrote")
		}
		if r.Managed() {
			t.Fatal("a registry of version 2 is managed")
		}
		if _, err := r.LaunchHead(); err != nil {
			t.Fatal(err)
		}
	})
}

// flipRequestID returns the line with its first request_id digit changed to
// another hex digit.
func flipRequestID(line []byte) []byte {
	out := bytes.Clone(line)
	i := bytes.Index(out, []byte(`"request_id":"`)) + len(`"request_id":"`)
	if out[i] == '0' {
		out[i] = '1'
	} else {
		out[i] = '0'
	}
	return out
}
