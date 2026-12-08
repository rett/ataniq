package launcher

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	awire "ataniq/internal/assignment/wire"
	"ataniq/internal/buildtags/buildtagstest"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/hostlayout"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launchhandoff/definition"
	holderwire "ataniq/internal/leadholder/wire"
)

func init() {
	addCase("policy", "RefusedTupleStartsZeroUnits", func(t *testing.T) {
		type tc struct {
			name  string
			code  string
			setup func(rg *rig)
			rec   recOpts
			line  func(rg *rig) string
		}
		cases := []tc{
			{name: "malformed", code: brokerwire.CodeMalformed, line: func(rg *rig) string { return `{"x":1}` }},
			{name: "bad signature", code: brokerwire.CodeBadSignature, rec: recOpts{key: otherTestKey()}},
			{name: "foreign log", code: brokerwire.CodeForeignLog, rec: recOpts{logID: hexOf('c', 32)}},
			{name: "foreign instance", code: brokerwire.CodeForeignInstance, rec: recOpts{incarn: hexOf('c', 32)}},
			{name: "other boot", code: brokerwire.CodeOtherBoot, rec: recOpts{boot: bootB}},
			{name: "expired", code: brokerwire.CodeExpired, setup: func(rg *rig) { rg.clock.set(bootA, 2_000_000_000_000) }},
			{name: "decision missing", code: brokerwire.CodeDecisionMissing, rec: recOpts{noDecide: true}},
			{name: "activation off", code: brokerwire.CodeActivationOff, setup: func(rg *rig) {
				rg.cfg.Activation = nil
				rg.start()
			}},
			{name: "an activation record that is not installed", code: brokerwire.CodeActivationOff, setup: func(rg *rig) {
				rg.act.set(activation.State{Status: activation.Off, Reason: &activation.Error{Reason: activation.ReasonAbsent}})
			}},
			{name: "unknown project", code: brokerwire.CodeUnknownProject, setup: func(rg *rig) {
				rg.tree.writeProjects(strings.Replace(rg.tree.projectsText(), "project=p ", "project=q ", 1))
			}},
			{name: "digest mismatch", code: brokerwire.CodeDigestMismatch, setup: func(rg *rig) {
				rg.tree.write(rg.tree.holderPath(), "changed", 0o755)
			}},
			{name: "tagged peer", code: brokerwire.CodeTaggedExecutable, setup: func(rg *rig) {
				b, err := os.ReadFile(buildtagstest.Fixtures(t)[buildtagstest.Canary])
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(rg.peerExe, b, 0o755); err != nil {
					t.Fatal(err)
				}
			}},
			{name: "dev residue", code: brokerwire.CodeDevResidue, setup: func(rg *rig) {
				releaseProfileOnly(rg.t, "the dev layout's own folder is no residue")
				rg.tree.dir(hostlayout.DevResidue(), 0o755)
			}},
			{name: "parent not live", code: brokerwire.CodeParentNotLive, rec: recOpts{role: "p/coord/f", parent: leadParent(), noDecide: true}},
			{name: "go-file present", code: brokerwire.CodeGoFilePresent, setup: func(rg *rig) {
				_, r := testRecord(t, recOpts{})
				if err := os.WriteFile(rg.tree.goFile(r.Unit.Name), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}},
			{name: "folder exists", code: brokerwire.CodeFolderExists, setup: func(rg *rig) {
				_, r := testRecord(t, recOpts{})
				l, _ := rg.folders(r)
				if err := os.Mkdir(l, 0o755); err != nil {
					t.Fatal(err)
				}
			}},
			{name: "missing parent folder", code: brokerwire.CodeTrustRoot, setup: func(rg *rig) {
				if err := os.Remove(rg.tree.abs(rg.tree.instRun(tInst16, "hook"))); err != nil {
					t.Fatal(err)
				}
			}},
			{name: "record rollback", code: brokerwire.CodeRecordRollback, setup: func(rg *rig) {
				rg.seedLead()
				rg.srv.Close()
				os.Remove(rg.tree.anchorPath())
				rg.start()
			}},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				rg := newRig(t)
				if c.setup != nil {
					c.setup(rg)
				}
				line, rec := testRecord(t, c.rec)
				if c.line != nil {
					line = c.line(rg)
				}
				before := rg.snap()
				ok, ref := rg.startHolder(line)
				rg.mustRefuse(ok, ref, c.code)
				if c.name == "go-file present" || c.name == "folder exists" || c.name == "record rollback" {
					if got := rg.snap(); got != before {
						t.Errorf("%+v, was %+v", got, before)
					}
					return
				}
				rg.nothingHappened(before, rec)
			})
		}

		t.Run("name used and open predecessor", func(t *testing.T) {
			rg := newRig(t)
			l := rg.startLead(1, 'a')
			before := rg.snap()
			ok, ref := rg.startHolder(l.line)
			rg.mustRefuse(ok, ref, brokerwire.CodeNameUsed)
			second, _ := testRecord(t, recOpts{epoch: 2, intent: 'b'})
			ok, ref = rg.startHolder(second)
			rg.mustRefuse(ok, ref, brokerwire.CodeOpenPredecessor)
			if got := rg.snap(); got != before {
				t.Errorf("%+v, was %+v", got, before)
			}
		})

		t.Run("trust root changed between two requests", func(t *testing.T) {
			rg := newRig(t)
			s := rg.session()
			line, _ := testRecord(t, recOpts{})
			if _, _, err := s.call(brokerwire.KindConsumed, &brokerwire.ConsumedRequest{Seq: 1, Name: "x"}); err != nil {
				t.Fatal(err)
			}
			os.Chmod(rg.tree.abs(rg.tree.lay.LauncherProjects), 0o666)
			_, ref, err := s.call(brokerwire.KindStartHolder, &brokerwire.StartHolderRequest{Seq: 2, Line: line, HolderSecret: rigSecret, Definition: rigDefinition()})
			if err != nil || ref == nil || ref.Code != brokerwire.CodeTrustRoot {
				t.Fatalf("%+v %v", ref, err)
			}
			if rg.starts() != 0 || rg.records() != 0 {
				t.Error("the trust root failed and something happened")
			}
		})
	})

	addCase("policy", "UnknownProjectRefused", func(t *testing.T) {
		rg := newRig(t)
		rg.tree.writeProjects(strings.Replace(rg.tree.projectsText(), "project=p ", "project=q ", 1))
		line, rec := testRecord(t, recOpts{})
		before := rg.snap()
		ok, ref := rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeUnknownProject)
		rg.nothingHappened(before, rec)
		// A coordinator of the unknown project too.
		cl, crec := testRecord(t, recOpts{role: "p/coord/f", parent: leadParent(), noDecide: true})
		ok, ref = rg.startHolder(cl)
		rg.mustRefuse(ok, ref, brokerwire.CodeUnknownProject)
		rg.nothingHappened(before, crec)
	})

	addCase("policy", "RequestExecutableIgnored", func(t *testing.T) {
		rg := newRig(t)
		line, rec := testRecord(t, recOpts{})
		extras := map[string]any{
			"argv": []string{"/bin/sh"}, "executable": "/bin/sh", "user": "root", "slice": "x.slice",
			"env": []string{"A=B"}, "home_key": "ssh-ed25519 AAAA", "incarnation": hexOf('c', 32),
		}
		for name, v := range extras {
			body, err := frame.Marshal(map[string]any{"seq": "1", "line": line, "holder_secret": rigSecret, name: v}, frame.MaxFrame)
			if err != nil {
				t.Fatal(err)
			}
			before := rg.snap()
			ok, ref, err := rg.rawCall(brokerwire.KindStartHolder, body)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			rg.mustRefuse(ok, ref, brokerwire.CodeMalformed)
			rg.nothingHappened(before, rec)
		}
		// A valid body starts the policy's executable.
		ok, ref := rg.startHolder(line)
		rg.mustOK(ok, ref)
		argv := rg.fake.StartedSpecs()[0].Argv
		if argv[0] != rg.tree.abs(rg.tree.holderPath()) {
			t.Errorf("argv %q", argv)
		}
	})

	addCase("policy", "DigestMismatchRefused", func(t *testing.T) {
		for _, c := range []struct {
			name   string
			change func(rg *rig)
			codes  []string
		}{
			{"holder bytes", func(rg *rig) { rg.tree.write(rg.tree.holderPath(), "changed", 0o755) }, []string{brokerwire.CodeDigestMismatch}},
			{"starter bytes", func(rg *rig) { rg.tree.write(rg.tree.probePath(), "changed", 0o755) }, []string{brokerwire.CodeDigestMismatch}},
			{"no digest line", func(rg *rig) {
				p := rg.tree.pins()
				delete(p, rg.tree.lay.HolderExe)
				rg.tree.writePins(p)
			}, []string{brokerwire.CodeTrustRoot}},
			{"a digest line for another name only", func(rg *rig) {
				rg.tree.writePins(map[string]string{"other": strings.Repeat("a", 64)})
			}, []string{brokerwire.CodeTrustRoot}},
		} {
			t.Run(c.name, func(t *testing.T) {
				rg := newRig(t)
				s := rg.session() // a connection made while the trust root was whole
				if _, _, err := s.call(brokerwire.KindConsumed, &brokerwire.ConsumedRequest{Seq: 1, Name: "x"}); err != nil {
					t.Fatal(err)
				}
				c.change(rg)
				line, rec := testRecord(t, recOpts{})
				before := rg.snap()
				_, ref, err := s.call(brokerwire.KindStartHolder, &brokerwire.StartHolderRequest{Seq: 2, Line: line, HolderSecret: rigSecret, Definition: rigDefinition()})
				if err != nil || ref == nil || ref.Code != c.codes[0] {
					t.Fatalf("%+v %v", ref, err)
				}
				rg.nothingHappened(before, rec)
			})
		}
	})

	addCase("policy", "CoordinatorNeedsLiveParent", func(t *testing.T) {
		coord := func(parent *launchrec.Parent) (string, launchrec.Record) {
			return testRecord(t, recOpts{role: "p/coord/f", intent: 'c', parent: parent, noDecide: true})
		}
		// There is no lead launch at all.
		rg := newRig(t)
		line, rec := coord(leadParent())
		before := rg.snap()
		ok, ref := rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeParentNotLive)
		rg.nothingHappened(before, rec)

		// The parent is not the newest lead launch.
		lead := rg.startLead(1, 'a')
		line, rec = coord(&launchrec.Parent{LaunchIntent: hexOf('9', 32), RoleEpoch: 1})
		before = rg.snap()
		ok, ref = rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeParentNotLive)
		rg.nothingHappened2(before, rec)

		// The lead's holder is not loaded.
		rg.fake.Crash(lead.holder)
		line, rec = coord(leadParent())
		before = rg.snap()
		ok, ref = rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeParentNotLive)
		rg.nothingHappened2(before, rec)

		// The lead's holder was never observed (a lost reply).
		rg2 := newRig(t)
		_, lrec := testRecord(t, recOpts{})
		rg2.fake.LoseNextStartReply(lrec.Unit.Name)
		lline, _ := testRecord(t, recOpts{})
		ok, ref = rg2.startHolder(lline)
		rg2.mustRefuse(ok, ref, brokerwire.CodeStartLost)
		line, rec = coord(leadParent())
		before = rg2.snap()
		ok, ref = rg2.startHolder(line)
		rg2.mustRefuse(ok, ref, brokerwire.CodeParentNotLive)
		rg2.nothingHappened2(before, rec)

		// A live parent: the coordinator starts and is bound to the lead's holder.
		rg3 := newRig(t)
		lead3 := rg3.startLead(1, 'a')
		line, rec = coord(leadParent())
		ok, ref = rg3.startHolder(line)
		rg3.mustOK(ok, ref)
		specs := rg3.fake.StartedSpecs()
		if len(specs) != 2 || specs[1].Unit != rec.Unit.Name || specs[1].Parent != lead3.holder {
			t.Fatalf("%+v", specs)
		}
		ls := rg3.recordKinds()
		if !strings.HasPrefix(ls[5], "consumed") {
			t.Errorf("records %q", ls)
		}
		cons, _ := decodeRecord([]byte(rg3.tree.recordLines()[6]))
		if c := cons.(*consumedRec); c.Parent == nil || c.Parent.Intent != hexOf('a', 32) || c.Parent.RoleEpoch != 1 || c.Role != "p/coord/f" {
			t.Errorf("coordinator's consumed record %+v", c)
		}
	})

	addCase("policy", "NameCollisionRefused", func(t *testing.T) {
		rg := newRig(t)
		line, rec := testRecord(t, recOpts{})
		rg.seed(func(c *consumedStore) {
			r := consumedFor(t, "p/lead", 1, hexOf('a', 32), nil, bootA)
			r.TupleDigest = hexOf('d', 64)
			// The seeded record names the holder under another tuple digest.
			r.Names = []string{rec.Unit.Name, mustWorkload(t, rec)}
			if err := c.appendRec(r, true); err != nil {
				t.Fatal(err)
			}
		})
		before := rg.snap()
		ok, ref := rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeNameCollision)
		if got := rg.snap(); got != before {
			t.Errorf("%+v, was %+v", got, before)
		}
		if rg.starts() != 0 {
			t.Error("a start was sent")
		}
	})

	addCase("policy", "IncarnationFromInstanceFile", func(t *testing.T) {
		rg := newRig(t)
		other := hexOf('c', 32)
		line, rec := testRecord(t, recOpts{incarn: other, act: actFor(1, other)})
		before := rg.snap()
		ok, ref := rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeForeignInstance)
		rg.nothingHappened(before, rec)
		// Root changes the instance file, and the owner signs the activation
		// record of that incarnation; the same line is now this daemon's.
		rg.tree.writeInstance(rg.tree.instanceWith("incarnation", other))
		rg.useActivation(actFor(1, other))
		ok, ref = rg.startHolder(line)
		rg.mustOK(ok, ref)
		// A record of the old incarnation is now foreign.
		old, _ := testRecord(t, recOpts{epoch: 2, intent: 'b'})
		ok, ref = rg.startHolder(old)
		rg.mustRefuse(ok, ref, brokerwire.CodeForeignInstance)
		// The request has no member that sets the incarnation, the authority,
		// the log or the key.
		for _, m := range []string{"incarnation", "authority", "log_id", "home_key"} {
			body, _ := frame.Marshal(map[string]any{"seq": "9", "line": old, "holder_secret": rigSecret, m: other}, frame.MaxFrame)
			_, ref, err := rg.rawCall(brokerwire.KindStartHolder, body)
			if err != nil || ref == nil || ref.Code != brokerwire.CodeMalformed {
				t.Errorf("%s: %+v %v", m, ref, err)
			}
		}
	})

	addCase("policy", "SupervisorRefused", func(t *testing.T) {
		rg := newRig(t)
		// The pure policy check.
		rc := &reqCtx{s: rg.srv, cfg: &rg.srv.cfg, tr: &trustRoot{projects: map[string]*projectConf{"p": {}}}}
		if _, ref := rc.project("supervisor"); ref == nil || ref.Code != brokerwire.CodeSupervisorRefused {
			t.Errorf("supervisor: %v", ref)
		}
		for _, role := range []string{"p/lead", "p/coord/f"} {
			if _, ref := rc.project(role); ref != nil {
				t.Errorf("%s: %v", role, ref)
			}
		}
		// A supervisor line signed by the home's key.
		good, _ := testRecord(t, recOpts{})
		var m map[string]any
		if err := json.Unmarshal([]byte(good), &m); err != nil {
			t.Fatal(err)
		}
		m["role"] = "supervisor"
		delete(m, "signature")
		raw, _ := json.Marshal(m)
		canon, err := awire.CanonicalizeLimit(raw, 64<<10)
		if err != nil {
			t.Fatal(err)
		}
		sig, err := awire.SignNamespace(testKey(), launchrec.Namespace, append([]byte(launchrec.Namespace+"\x00"), canon...))
		if err != nil {
			t.Fatal(err)
		}
		m["signature"] = sig
		raw, _ = json.Marshal(m)
		canon, err = awire.CanonicalizeLimit(raw, 64<<10)
		if err != nil {
			t.Fatal(err)
		}
		before := rg.snap()
		ok, ref := rg.startHolder(string(canon))
		if ref == nil {
			t.Fatalf("a supervisor line started: %+v", ok)
		}
		if got := rg.snap(); got != before || rg.starts() != 0 {
			t.Errorf("%+v", got)
		}
	})

	addCase("policy", "TaggedExecutableRefused", func(t *testing.T) {
		fx := buildtagstest.Fixtures(t)
		read := func(name string) []byte {
			b, err := os.ReadFile(fx[name])
			if err != nil {
				t.Fatal(err)
			}
			return b
		}
		word := map[string]string{
			buildtagstest.Canary: "ataniq_canary", buildtagstest.Owner: "ataniq_ownerchannel", buildtagstest.DevLaunch: "ataniq_devlaunch",
			buildtagstest.MarkOnly: "mark", buildtagstest.Unreadable: "unreadable",
		}
		for _, where := range []string{"holder", "starter", "peer"} {
			for variant, w := range word {
				t.Run(where+" "+variant, func(t *testing.T) {
					rg := newRig(t)
					b, spec := read(variant), actSpec{}
					switch where {
					case "holder":
						rg.tree.install(rg.tree.lay.HolderExe, b)
						spec.holder = b
					case "starter":
						rg.tree.install(rg.tree.lay.ProbeExe, b)
					case "peer":
						if err := os.WriteFile(rg.peerExe, b, 0o755); err != nil {
							t.Fatal(err)
						}
						spec.daemon = b
					}
					if acceptsOwnTag(w) {
						// A dev launcher's own tag and mark are accepted, once the
						// record names the build.
						rg.useActivation(spec)
						rg.startLead(1, 'a')
						return
					}
					line, rec := testRecord(t, recOpts{})
					before := rg.snap()
					ok, ref := rg.startHolder(line)
					rg.mustRefuse(ok, ref, brokerwire.CodeTaggedExecutable)
					if !strings.Contains(ref.Detail, w) {
						t.Errorf("detail %q does not name %q", ref.Detail, w)
					}
					rg.nothingHappened(before, rec)
				})
			}
		}
		// An untagged build, pinned, passes in all three places.
		rg := newRig(t)
		untagged := read(buildtagstest.Untagged)
		for _, name := range []string{rg.tree.lay.HolderExe, rg.tree.lay.ProbeExe} {
			rg.tree.install(name, untagged)
		}
		if err := os.WriteFile(rg.peerExe, untagged, 0o755); err != nil {
			t.Fatal(err)
		}
		rg.useActivation(actSpec{holder: untagged, starter: untagged, daemon: untagged})
		rg.startLead(1, 'a')
	})

	addCase("policy", "DevResidueRefusesStart", func(t *testing.T) {
		residue := hostlayout.DevResidue()
		for name, make := range map[string]func(rg *rig){
			"a folder": func(rg *rig) { rg.tree.dir(residue, 0o755) },
			"a file":   func(rg *rig) { rg.tree.write(residue, "x", 0o644) },
			"a dangling link": func(rg *rig) {
				if err := os.Symlink("/nonexistent", rg.tree.abs(residue)); err != nil {
					t.Fatal(err)
				}
			},
		} {
			t.Run(name, func(t *testing.T) {
				releaseProfileOnly(t, "the dev layout's own folder is no residue")
				rg := newRig(t)
				make(rg)
				line, rec := testRecord(t, recOpts{})
				before := rg.snap()
				ok, ref := rg.startHolder(line)
				rg.mustRefuse(ok, ref, brokerwire.CodeDevResidue)
				rg.nothingHappened(before, rec)
			})
		}
		t.Run("absent", func(t *testing.T) {
			rg := newRig(t)
			rg.startLead(1, 'a')
		})
		t.Run("the dev layout's own folder", func(t *testing.T) {
			rg := newRig(t)
			rg.tree.dir(residue, 0o755)
			rg.cfg.Layout.ConfigDir = residue
			rg.start()
			rg.startLead(1, 'a')
		})
	})

	addCase("policy", "LayoutPrefixMismatchRefused", func(t *testing.T) {
		rg := newRig(t)
		rg.cfg.Layout.UnitPrefix = "ataniq-dev-"
		rg.start()
		line, rec := testRecord(t, recOpts{})
		before := rg.snap()
		ok, ref := rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeLayoutMismatch)
		rg.nothingHappened(before, rec)
	})

	addCase("policy", "RuntimeFoldersAndPeerFile", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		launch, hook := rg.folders(l.rec)
		mode := func(p string) os.FileMode {
			st, err := os.Lstat(p)
			if err != nil {
				t.Fatal(err)
			}
			return st.Mode()
		}
		if m := mode(launch); !m.IsDir() || m.Perm() != 0o755 {
			t.Errorf("launch folder %v", m)
		}
		if m := mode(filepath.Join(launch, "ctl")); !m.IsDir() || m.Perm() != 0o750 || m&os.ModeSetgid == 0 {
			t.Errorf("ctl folder %v", m)
		}
		if m := mode(hook); !m.IsDir() || m.Perm() != 0o750 || m&os.ModeSetgid == 0 {
			t.Errorf("hook folder %v", m)
		}
		rec := readFile(t, filepath.Join(launch, "launch.record"))
		if rec != l.line+"\n" {
			t.Error("launch.record is not the signed line")
		}
		if m := mode(filepath.Join(launch, "launch.record")); !m.IsRegular() || m.Perm() != 0o440 {
			t.Errorf("launch.record %v", m)
		}
		if got := readFile(t, filepath.Join(launch, definition.FileName)); got != string(rigDefinition()) {
			t.Error("holder launch folder did not receive the exact request envelope")
		}
		peerBytes, err := os.ReadFile(filepath.Join(launch, "peer"))
		if err != nil {
			t.Fatal(err)
		}
		p, err := holderwire.DecodeEnrolledPeer(peerBytes)
		if err != nil || p != (holderwire.EnrolledPeer{Version: 1, UID: tDaemonUID, GID: tDaemonGID, Cgroup: tDaemonCgroup}) {
			t.Errorf("peer file %+v %v", p, err)
		}
		if m := mode(filepath.Join(launch, "peer")); !m.IsRegular() || m.Perm() != 0o440 {
			t.Errorf("peer file %v", m)
		}
		var calls [][2]int
		for _, c := range rg.chowns {
			calls = append(calls, [2]int{c.uid, c.gid})
		}
		want := [][2]int{
			{os.Geteuid(), -1}, {os.Geteuid(), tHolderUID}, {os.Geteuid(), tHolderUID}, {os.Geteuid(), tHolderUID},
			{tHolderUID, tDaemonGID}, {tHolderUID, tHolderUID}, {tHolderUID, tWorkloadUID}, {tWorkloadUID, tWorkloadUID},
		}
		if !reflect.DeepEqual(calls, want) {
			t.Errorf("chown calls %v, want %v", calls, want)
		}
		// The slave got the workload's mode.
		var st unix.Stat_t
		if len(rg.ptys) != 1 {
			t.Fatalf("%d pseudo-terminals", len(rg.ptys))
		}
		if err := unix.Fstat(int(rg.ptys[0][1].Fd()), &st); err != nil || st.Mode&0o7777 != 0o620 {
			t.Errorf("slave mode %o %v", st.Mode, err)
		}

		// A retire before the names are closed is refused; after, it removes both
		// folders, and drops the slave.
		ok, ref := rg.retire(l.line)
		rg.mustRefuse(ok, ref, brokerwire.CodeStillOpen)
		if len(rg.srv.slaves) != 1 {
			t.Error("the slave was given up too early")
		}
		for _, n := range []string{l.holder, l.workload} {
			ok, ref = rg.fence(l.line, n)
			if n == l.holder {
				rg.fake.Crash(l.holder)
				ok, ref = rg.fence(l.line, n)
			}
			rg.mustOK(ok, ref)
		}
		ok, ref = rg.retire(l.line)
		rg.mustOK(ok, ref)
		for _, p := range []string{launch, hook} {
			if _, err := os.Lstat(p); !os.IsNotExist(err) {
				t.Errorf("%s: %v", p, err)
			}
		}
		if len(rg.srv.slaves) != 0 {
			t.Error("the slave was not given up")
		}
		// And a second retire is no error.
		ok, ref = rg.retire(l.line)
		rg.mustOK(ok, ref)
	})
}

func mustWorkload(t testing.TB, r launchrec.Record) string {
	t.Helper()
	w, err := r.WorkloadName()
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// nothingHappened2 asserts that a refused start changed nothing, ignoring the
// folders of the launches that did start.
func (rg *rig) nothingHappened2(before snapshot, r launchrec.Record) {
	rg.t.Helper()
	if got := rg.snap(); got != before {
		rg.t.Errorf("starts and records %+v, were %+v", got, before)
	}
	if rg.launchFolderExists(r) {
		rg.t.Error("a launch folder exists")
	}
}

// seedLead puts a consumed lead launch in the record, while no server holds it,
// and starts the server again.
func (rg *rig) seedLead() {
	rg.t.Helper()
	rg.seed(func(c *consumedStore) {
		r := consumedFor(rg.t, "p/lead", 9, hexOf('9', 32), nil, bootA)
		if err := c.appendRec(r, true); err != nil {
			rg.t.Fatal(err)
		}
	})
}

// startLeadAfter starts the next lead launch once the first is over: the test
// closes the first launch's names in the record, as a fence would.
func (rg *rig) startLeadAfter(prev started, epoch uint64, intent byte) started {
	rg.t.Helper()
	rg.seed(func(c *consumedStore) {
		for _, n := range []string{prev.holder, prev.workload} {
			if err := c.appendRec(&fencedRec{Name: n}, true); err != nil {
				rg.t.Fatal(err)
			}
		}
	})
	return rg.startLead(epoch, intent)
}
