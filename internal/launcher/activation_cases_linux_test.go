package launcher

import (
	"os"
	"strings"
	"testing"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/buildtags/buildtagstest"
	"ataniq/internal/hostlayout"
	"ataniq/internal/launcher/brokerwire"
)

func init() {
	addCase("activation", "AbsentZeroUnits", func(t *testing.T) {
		// A host with no record starts nothing.
		rg := newRig(t)
		rg.act.set(offState())
		line, rec := testRecord(t, recOpts{})
		rg.refusedHolder(line, rec, brokerwire.CodeActivationOff, "absent")
		rg.refusedHolder(line, rec, brokerwire.CodeActivationOff, "absent")
		before := rg.snap()
		ok, ref := rg.startWorkload(line)
		rg.refusedAt(ok, ref, brokerwire.CodeActivationOff, "absent")
		rg.unchanged(before)

		// A launch that was started earlier is still served.
		rg2 := newRig(t)
		l := rg2.startLead(1, 'a')
		rg2.act.set(offState())
		ok, ref = rg2.inspect(l.line, l.holder)
		if a := rg2.mustOK(ok, ref); a.State == nil || !a.State.Loaded {
			t.Errorf("inspect: %+v", a.State)
		}
		ok, ref = rg2.consumed(l.holder)
		if a := rg2.mustOK(ok, ref); a.Consumed == nil || !a.Consumed.Consumed {
			t.Errorf("consumed: %+v", a.Consumed)
		}
		ok, ref = rg2.fence(l.line, l.holder)
		if a := rg2.mustOK(ok, ref); a.State == nil {
			t.Errorf("fence: %+v", a)
		}
		// And its workload is not started.
		rg2.refusedWorkload(l, brokerwire.CodeActivationOff, "absent")
	})

	addCase("activation", "BadSignatureZeroUnits", func(t *testing.T) {
		for name, spec := range map[string]actSpec{
			"another signer":       {signer: otherActivationKey()},
			"a flipped byte":       {flip: true},
			"another namespace":    {namespace: "ataniq-witness-activation"},
			"a pin of another key": {pinKey: otherActivationKey()},
		} {
			t.Run(name, func(t *testing.T) {
				if !spec.flip {
					releaseProfileOnly(t, "the record is signed")
				}
				rg := newRig(t)
				l := rg.startLead(1, 'a')
				a := makeActivation(t, spec)
				rg.act.set(a.state())
				if st := rg.act.state; st.Status != activation.Invalid || st.Reason == nil {
					t.Fatalf("the fixture is not invalid: %+v", st)
				}
				// The line binds the digest of the record that was signed.
				rg.closeLead(l)
				next, rec := testRecord(t, recOpts{epoch: 2, intent: 'b', act: spec})
				rg.refusedHolder(next, rec, brokerwire.CodeActivationInvalid, "invalid: ")
				rg.refusedWorkload(started{line: next}, brokerwire.CodeActivationInvalid, "invalid: ")
			})
		}
	})

	addCase("activation", "DigestNotBindingsZeroUnits", func(t *testing.T) {
		rg := newRig(t)
		other := func(r *launchrec.Record) { r.ActivationDigest = digestN('4') }
		line, rec := testRecord(t, recOpts{mutate: other})
		rg.refusedHolder(line, rec, brokerwire.CodeActivationMismatch, "activation_digest: differs from the installed record")
		// The workload of a launch that runs, with a line of the same launch
		// that binds another digest.
		l := rg.startLead(1, 'a')
		same, _ := testRecord(t, recOpts{mutate: other})
		if same == l.line {
			t.Fatal("the lines are the same")
		}
		rg.refusedWorkload(started{line: same}, brokerwire.CodeActivationMismatch, "activation_digest: differs from the installed record")
		// The launch's own line still starts it.
		ok, ref := rg.startWorkload(l.line)
		rg.mustOK(ok, ref)
	})

	addCase("activation", "EpochRollbackZeroUnits", func(t *testing.T) {
		rg := newRig(t)
		rg.useActivation(actSpec{epoch: 5})
		l := rg.startLead(1, 'a')
		if got := strings.Join(rg.activationLines(), "|"); got != "activation 5" {
			t.Fatalf("activation records %q", got)
		}
		rg.closeLead(l)
		rg.useActivation(actSpec{epoch: 4})
		line, rec := testRecord(t, recOpts{epoch: 2, intent: 'b', act: actSpec{epoch: 4}})
		rg.refusedHolder(line, rec, brokerwire.CodeActivationInvalid, "rollback")
		rg.useActivation(actSpec{epoch: 6})
		next := rg.startLead(2, 'b')
		if got := strings.Join(rg.activationLines(), "|"); got != "activation 5|activation 6" {
			t.Errorf("activation records %q", got)
		}
		_ = next
	})

	addCase("activation", "DaemonHashMismatchZeroUnits", func(t *testing.T) {
		var n atomicCount
		rg := newRig(t, countPeerExe(&n.n))
		if err := os.WriteFile(rg.peerExe, untaggedBuild(t), 0o755); err != nil {
			t.Fatal(err)
		}
		line, rec := testRecord(t, recOpts{})
		rg.refusedHolder(line, rec, brokerwire.CodeBuildMismatch, "builds.ataniqd: differs from the record")
		if n.get() != 1 {
			t.Errorf("PeerExe was called %d times by one start", n.get())
		}
		// At the workload's start too.
		rg2 := newRig(t, countPeerExe(&n.n))
		l := rg2.startLead(1, 'a')
		n.set(0)
		if err := os.WriteFile(rg2.peerExe, untaggedBuild(t), 0o755); err != nil {
			t.Fatal(err)
		}
		rg2.refusedWorkload(l, brokerwire.CodeBuildMismatch, "builds.ataniqd: differs from the record")
		if n.get() != 1 {
			t.Errorf("PeerExe was called %d times by one start", n.get())
		}
		// The tag check of the peer still comes first.
		b, err := os.ReadFile(buildtagstest.Fixtures(t)[buildtagstest.Canary])
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rg2.peerExe, b, 0o755); err != nil {
			t.Fatal(err)
		}
		rg2.refusedWorkload(l, brokerwire.CodeTaggedExecutable, "peer executable")
	})

	addCase("activation", "HolderHashMismatchZeroUnits", func(t *testing.T) {
		rg := newRig(t)
		// The digest file pins the new holder, so the trust root accepts it; the
		// record does not name it.
		rg.tree.install(rg.tree.lay.HolderExe, []byte("another holder"))
		line, rec := testRecord(t, recOpts{})
		rg.refusedHolder(line, rec, brokerwire.CodeBuildMismatch, "builds.ataniq-holder: differs from the record")
	})

	addCase("activation", "OwnHashMismatchZeroUnits", func(t *testing.T) {
		for name, own := range map[string]string{"another hash": sum([]byte("another launcher")), "empty": "", "malformed": "XYZ"} {
			t.Run(name, func(t *testing.T) {
				rg := newRig(t)
				l := rg.startLead(1, 'a')
				rg.cfg.SelfSHA256 = own
				rg.start() // New succeeds: the stops must work
				detail := "builds.ataniq-launcher: differs from the record"
				if !isLowerHex(own, 64) {
					detail = "builds.ataniq-launcher: own executable not hashed"
				}
				rg.closeLead(l)
				line, rec := testRecord(t, recOpts{epoch: 2, intent: 'b'})
				rg.refusedHolder(line, rec, brokerwire.CodeBuildMismatch, detail)
				rg.refusedWorkload(started{line: line}, brokerwire.CodeBuildMismatch, detail)
				ok, ref := rg.consumed(l.holder)
				if a := rg.mustOK(ok, ref); a.Consumed == nil || !a.Consumed.Consumed {
					t.Errorf("consumed: %+v", a.Consumed)
				}
			})
		}
	})

	addCase("activation", "StopNeedsNoRecord", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		calls := rg.act.count()
		invalid := makeActivation(t, actSpec{flip: true}).state()
		readOnly := func(label string) {
			ok, ref := rg.inspect(l.line, l.holder)
			if a := rg.mustOK(ok, ref); a.State == nil || !a.State.Loaded {
				t.Errorf("%s: inspect %+v", label, a.State)
			}
			ok, ref = rg.observe(l.line, l.holder)
			rg.mustOK(ok, ref)
			ok, ref = rg.empty(l.line, l.holder, l.state)
			if a := rg.mustOK(ok, ref); a.Empty == nil || *a.Empty {
				t.Errorf("%s: empty %+v", label, a.Empty)
			}
			ok, ref = rg.consumed(l.holder)
			if a := rg.mustOK(ok, ref); a.Consumed == nil || !a.Consumed.Consumed {
				t.Errorf("%s: consumed %+v", label, a.Consumed)
			}
		}
		rg.act.set(offState())
		readOnly("off")
		rg.act.set(invalid)
		readOnly("invalid")
		rg.act.set(activation.State{})
		rg.act.forbid = func() { t.Error("a stop read the activation record") }
		readOnly("forbidden")
		ok, ref := rg.signal(l.line, l.holder, "SIGTERM", l.state)
		rg.mustOK(ok, ref)
		ok, ref = rg.empty(l.line, l.holder, l.state)
		if a := rg.mustOK(ok, ref); a.Empty == nil || !*a.Empty {
			t.Errorf("empty after SIGTERM: %+v", a.Empty)
		}
		for _, n := range []string{l.holder, l.workload} {
			ok, ref = rg.fence(l.line, n)
			rg.mustOK(ok, ref)
		}
		ok, ref = rg.retire(l.line)
		rg.mustOK(ok, ref)
		if got := rg.act.count(); got != calls {
			t.Errorf("the stops called the reader %d times", got-calls)
		}
		if got := strings.Join(rg.activationLines(), "|"); got != "activation 1" {
			t.Errorf("activation records %q", got)
		}
	})

	addCase("activation", "EpochReuseZeroUnits", func(t *testing.T) {
		rg := newRig(t)
		rg.useActivation(actSpec{epoch: 5})
		l := rg.startLead(1, 'a')
		rg.closeLead(l)
		again := actSpec{epoch: 5, mutate: func(r *activation.Record) { r.Home.Store = "store-other" }}
		if a, b := makeActivation(t, again), makeActivation(t, actSpec{epoch: 5}); a.digest == b.digest {
			t.Fatal("the second record has the digest of the first")
		}
		rg.useActivation(again)
		line, rec := testRecord(t, recOpts{epoch: 2, intent: 'b', act: again})
		rg.refusedHolder(line, rec, brokerwire.CodeActivationInvalid, "rollback: ")
		ok, ref := rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeActivationInvalid)
		if !strings.Contains(ref.Detail, "epoch reused") {
			t.Errorf("detail %q", ref.Detail)
		}
	})

	addCase("activation", "EpochKeptAcrossRestart", func(t *testing.T) {
		rg := newRig(t)
		rg.useActivation(actSpec{epoch: 5})
		l := rg.startLead(1, 'a')
		rg.closeLead(l)
		rg.start() // a new Server over the same state
		rg.useActivation(actSpec{epoch: 4})
		line, rec := testRecord(t, recOpts{epoch: 2, intent: 'b', act: actSpec{epoch: 4}})
		rg.refusedHolder(line, rec, brokerwire.CodeActivationInvalid, "rollback")
		rg.useActivation(actSpec{epoch: 5})
		rg.startLead(2, 'b')
		if got := strings.Join(rg.activationLines(), "|"); got != "activation 5" {
			t.Errorf("activation records %q", got)
		}
	})

	addCase("activation", "StarterHashMismatchZeroUnits", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		rg.tree.install(rg.tree.lay.ProbeExe, []byte("another starter"))
		rg.refusedWorkload(l, brokerwire.CodeBuildMismatch, "builds.ataniq-probe: differs from the record")
		if rg.starts() != 1 {
			t.Errorf("starts %d", rg.starts())
		}
		// The holder's start does not compare the starter: the starter's own
		// check is the holder's (N6 3.3), and the launcher compares it where it
		// names it in the workload unit.
		rg2 := newRig(t)
		rg2.tree.install(rg2.tree.lay.ProbeExe, []byte("another starter"))
		rg2.startLead(1, 'a')
	})

	addCase("activation", "RereadAtEveryStart", func(t *testing.T) {
		rg := newRig(t)
		if rg.act.count() != 0 {
			t.Fatal("the reader was called before a start")
		}
		l := rg.startLead(1, 'a')
		if rg.act.count() != 1 {
			t.Errorf("start-holder read the record %d times", rg.act.count())
		}
		// The record is removed between the holder's start and the workload's.
		rg.act.set(offState())
		rg.refusedWorkload(l, brokerwire.CodeActivationOff, "absent")
		if rg.act.count() != 2 {
			t.Errorf("after a refused workload the reader was called %d times", rg.act.count())
		}
		// It is renewed to epoch 2 instead: the old launch's binding is no longer
		// the installed record's, and the refusal raised no epoch.
		rg.useActivation(actSpec{epoch: 2})
		rg.refusedWorkload(l, brokerwire.CodeActivationMismatch, "activation_digest")
		if got := strings.Join(rg.activationLines(), "|"); got != "activation 1" {
			t.Errorf("activation records %q", got)
		}
		// A new launch sealed with the new digest starts, and raises the epoch.
		rg.closeLead(l)
		n := rg.act.count()
		next := rg.startLead(2, 'b')
		if rg.act.count() != n+1 {
			t.Errorf("the second start read the record %d times", rg.act.count()-n)
		}
		if got := strings.Join(rg.activationLines(), "|"); got != "activation 1|activation 2" {
			t.Errorf("activation records %q", got)
		}
		ok, ref := rg.startWorkload(next.line)
		rg.mustOK(ok, ref)
		if rg.act.count() != n+2 {
			t.Errorf("the workload read the record %d times", rg.act.count()-n-1)
		}
		if got := strings.Join(rg.activationLines(), "|"); got != "activation 1|activation 2" {
			t.Errorf("a workload changed the activation records: %q", got)
		}
	})

	addCase("activation", "InstanceMismatchZeroUnits", func(t *testing.T) {
		for name, mutate := range map[string]func(*activation.Record){
			"authority":   func(r *activation.Record) { r.Instance.Authority = hexOf('9', 64) },
			"incarnation": func(r *activation.Record) { r.Instance.Incarnation = hexOf('9', 32) },
		} {
			t.Run(name, func(t *testing.T) {
				spec := actSpec{mutate: mutate}
				rg := newRig(t)
				rg.useActivation(spec)
				line, rec := testRecord(t, recOpts{act: spec})
				rg.refusedHolder(line, rec, brokerwire.CodeActivationMismatch, "mismatch: instance."+name)
			})
		}
	})

	addCase("activation", "OutOfScopeZeroUnits", func(t *testing.T) {
		for name, scope := range map[string][]activation.Scope{
			"another home":    {{Home: hexOf('9', 64), Project: tProject}},
			"another project": {{Home: tAuthority, Project: "q"}},
		} {
			t.Run(name, func(t *testing.T) {
				spec := actSpec{mutate: func(r *activation.Record) { r.Scope = scope }}
				rg := newRig(t)
				rg.useActivation(spec)
				line, rec := testRecord(t, recOpts{act: spec})
				rg.refusedHolder(line, rec, brokerwire.CodeActivationMismatch, "out-of-scope")
			})
		}
	})

	addCase("activation", "LayoutRecordPathsAgree", func(t *testing.T) {
		releaseProfileOnly(t, "the layout of a dev launch build names another record")
		l := hostlayout.Current()
		if l.RecordPath != activation.RecordPath || l.RecordSigPath != activation.SignaturePath || l.RecordSignersPath != activation.SignersPath {
			t.Fatalf("the release layout's record %q %q %q is not the activation record", l.RecordPath, l.RecordSigPath, l.RecordSignersPath)
		}
		for name, change := range map[string]func(*hostlayout.Layout){
			"record":    func(l *hostlayout.Layout) { l.RecordPath += "x" },
			"signature": func(l *hostlayout.Layout) { l.RecordSigPath = "" },
			"signers":   func(l *hostlayout.Layout) { l.RecordSignersPath += "x" },
		} {
			t.Run(name, func(t *testing.T) {
				rg := newRig(t)
				change(&rg.cfg.Layout)
				rg.start()
				line, rec := testRecord(t, recOpts{})
				rg.refusedHolder(line, rec, brokerwire.CodeActivationOff, "the layout's record is not the activation record")
				before := rg.snap()
				ok, ref := rg.startWorkload(line)
				rg.refusedAt(ok, ref, brokerwire.CodeActivationOff, "the layout's record is not the activation record")
				rg.unchanged(before)
				if rg.act.count() != 0 {
					t.Errorf("the reader was called %d times", rg.act.count())
				}
			})
		}
	})

	addCase("activation", "ChecksOrdered", func(t *testing.T) {
		canary, err := os.ReadFile(buildtagstest.Fixtures(t)[buildtagstest.Canary])
		if err != nil {
			t.Fatal(err)
		}
		other := func(r *launchrec.Record) { r.ActivationDigest = digestN('4') }
		type tc struct {
			name   string
			code   string
			detail string
			setup  func(rg *rig)
			mutate func(*launchrec.Record)
			act    actSpec
		}
		for _, c := range []tc{
			{name: "absent before a bad peer hash", code: brokerwire.CodeActivationOff, detail: "absent", setup: func(rg *rig) {
				rg.act.set(offState())
				writePeerExe(rg, untaggedBuild(t))
			}},
			{name: "a bad binding before a bad own hash", code: brokerwire.CodeActivationMismatch, detail: "activation_digest", mutate: other, setup: func(rg *rig) {
				rg.cfg.SelfSHA256 = sum([]byte("another launcher"))
				rg.start()
			}},
			{name: "a tagged holder before a holder hash not in builds", code: brokerwire.CodeTaggedExecutable, setup: func(rg *rig) {
				rg.tree.install(rg.tree.lay.HolderExe, canary)
			}},
			{name: "a tagged peer before a peer hash not in builds", code: brokerwire.CodeTaggedExecutable, setup: func(rg *rig) {
				writePeerExe(rg, canary)
			}},
			{name: "a digest mismatch before a holder hash not in builds", code: brokerwire.CodeDigestMismatch, setup: func(rg *rig) {
				rg.tree.write(rg.tree.holderPath(), "changed", 0o755)
			}},
			{name: "a peer hash before a holder hash", code: brokerwire.CodeBuildMismatch, detail: "builds.ataniqd", setup: func(rg *rig) {
				writePeerExe(rg, untaggedBuild(t))
				rg.tree.install(rg.tree.lay.HolderExe, []byte("another holder"))
			}},
			{name: "the layout before an absent record", code: brokerwire.CodeActivationOff, setup: func(rg *rig) {
				rg.act.set(offState())
				rg.cfg.Layout.RecordPath += "x"
				rg.start()
			}},
			{name: "a bad record before a bad binding", code: brokerwire.CodeActivationInvalid, detail: flippedDetail, mutate: other, setup: func(rg *rig) {
				rg.act.set(makeActivation(t, actSpec{flip: true}).state())
			}},
			{name: "a rollback before another instance", code: brokerwire.CodeActivationInvalid, detail: "rollback", act: actSpec{epoch: 4, mutate: func(r *activation.Record) { r.Instance.Incarnation = hexOf('9', 32) }}, setup: func(rg *rig) {
				rg.useActivation(actSpec{epoch: 5})
				l := rg.startLead(1, 'a')
				rg.closeLead(l)
				rg.act.set(makeActivation(t, actSpec{epoch: 4, mutate: func(r *activation.Record) { r.Instance.Incarnation = hexOf('9', 32) }}).state())
			}},
			{name: "another instance before another scope", code: brokerwire.CodeActivationMismatch, detail: "mismatch: instance.authority", act: actSpec{mutate: func(r *activation.Record) {
				r.Instance.Authority = hexOf('9', 64)
				r.Scope = []activation.Scope{{Home: tAuthority, Project: "q"}}
			}}, setup: func(rg *rig) {
				rg.useActivation(actSpec{mutate: func(r *activation.Record) {
					r.Instance.Authority = hexOf('9', 64)
					r.Scope = []activation.Scope{{Home: tAuthority, Project: "q"}}
				}})
			}},
		} {
			t.Run(c.name, func(t *testing.T) {
				rg := newRig(t)
				if c.setup != nil {
					c.setup(rg)
				}
				epoch := uint64(1)
				if c.act.epoch != 0 {
					epoch = 2
				}
				line, rec := testRecord(t, recOpts{epoch: epoch, intent: 'b', mutate: c.mutate, act: c.act})
				rg.refusedHolder(line, rec, c.code, c.detail)
			})
		}
	})
}

// writePeerExe writes the executable the rig's PeerExe opens; a failed write
// fails the test, so that no case passes for the wrong reason.
func writePeerExe(rg *rig, b []byte) {
	rg.t.Helper()
	if err := os.WriteFile(rg.peerExe, b, 0o755); err != nil {
		rg.t.Fatal(err)
	}
}
