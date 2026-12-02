package launcher

import (
	"crypto/ed25519"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"testing"

	"ataniq/internal/hostlayout"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadunit"
)

// The cases of this file keep the two modes apart over the fakes: a release
// launcher and a dev launcher differ by their layout's names, by the home key
// of their instance file and by their own consumed record. Nothing here starts
// a unit, a sandbox or a lead, and no case opens a socket.

// devTable is the dev column's members the launcher reads.
type devTable struct{ unitPrefix, slicePrefix, configDir string }

// parseDevTable reads UnitPrefix, SlicePrefix and ConfigDir of the dev column
// from layout_devlaunch.go by go/parser: the dev column is not built without
// its tag, and these cases run untagged.
func parseDevTable(t *testing.T) devTable {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "../hostlayout/layout_devlaunch.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	ast.Inspect(f, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok || len(vs.Names) != 1 || vs.Names[0].Name != "dev" || len(vs.Values) != 1 {
			return true
		}
		lit, ok := vs.Values[0].(*ast.CompositeLit)
		if !ok {
			return true
		}
		for _, e := range lit.Elts {
			kv, ok := e.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := kv.Key.(*ast.Ident)
			val, ok2 := kv.Value.(*ast.BasicLit)
			if !ok || !ok2 || val.Kind != token.STRING {
				continue
			}
			s, err := strconv.Unquote(val.Value)
			if err != nil {
				t.Fatal(err)
			}
			got[key.Name] = s
		}
		return false
	})
	d := devTable{got["UnitPrefix"], got["SlicePrefix"], got["ConfigDir"]}
	if d.unitPrefix == "" || d.slicePrefix == "" || d.configDir == "" {
		t.Fatalf("layout_devlaunch.go: the dev table has no UnitPrefix, SlicePrefix or ConfigDir: %+v", d)
	}
	if d.configDir != hostlayout.DevResidue() {
		t.Fatalf("the dev ConfigDir %q is not the dev residue %q", d.configDir, hostlayout.DevResidue())
	}
	return d
}

// devLauncher makes a rig of the dev launcher: the dev table's prefixes and
// configuration folder, the dev mode and the dev home key. The tree is the
// release rig's, so the paths, the accounts and the executables are the same.
func devLauncher(t *testing.T) (*rig, devTable) {
	t.Helper()
	d := parseDevTable(t)
	rg := newRig(t)
	rg.cfg.Layout.UnitPrefix = d.unitPrefix
	rg.cfg.Layout.SlicePrefix = d.slicePrefix
	rg.cfg.Layout.ConfigDir = d.configDir
	rg.cfg.Mode = modeDevLaunch
	rg.tree.writeInstance(rg.tree.instanceWith("home-key", sshLine(otherTestKey().Public().(ed25519.PublicKey))))
	rg.start()
	return rg, d
}

// handStarted is a launch the launcher never started, as a caller would hold
// it: the line, the record's names and a made-up state.
func handStarted(t *testing.T, o recOpts) started {
	t.Helper()
	line, rec := testRecord(t, o)
	w, err := rec.WorkloadName()
	if err != nil {
		t.Fatal(err)
	}
	return started{line: line, rec: rec, holder: rec.Unit.Name, workload: w, state: &brokerwire.StateBody{
		Unit: rec.Unit.Name, Loaded: true, Active: "active", InvocationID: hexOf('1', 32),
		ControlGroup: "/system.slice/x.service", ControlGroupID: "77", MainPID: 4242, Transient: true,
	}}
}

// refusesEveryOp requires every stop op and both starts to answer the code for
// the launch, and to have done nothing: no signal, no new inspection, no byte
// in the consumed record.
func refusesEveryOp(t *testing.T, rg *rig, l started, code string) {
	t.Helper()
	inspects := len(rg.fake.CallsOf(leadunit.MethodInspect))
	size := len(readFile(t, rg.tree.recordPath()))
	for name, op := range rg.allStops(l, l.state) {
		ok, ref := op()
		if ref == nil || ref.Code != code {
			t.Errorf("%s: %+v %+v, want %s", name, ok, ref, code)
		}
	}
	ok, ref := rg.startHolder(l.line)
	if ref == nil || ref.Code != code {
		t.Errorf("start-holder: %+v %+v, want %s", ok, ref, code)
	}
	ok, ref = rg.startWorkload(l.line)
	if ref == nil || ref.Code != code {
		t.Errorf("start-workload: %+v %+v, want %s", ok, ref, code)
	}
	if rg.signals() != 0 {
		t.Error("a signal was sent")
	}
	if got := len(rg.fake.CallsOf(leadunit.MethodInspect)); got != inspects {
		t.Errorf("%d inspections were made", got-inspects)
	}
	if got := len(readFile(t, rg.tree.recordPath())); got != size {
		t.Errorf("%d bytes were written", got-size)
	}
	if rg.starts() != 0 {
		t.Error("a unit was started")
	}
}

func init() {
	// The names unitid derives are the dev table's: the dev launcher starts.
	addCase("policy", "DevDerivedNameAccepted", func(t *testing.T) {
		releaseProfileOnly(t, "it compares with the release table, which a dev build does not have")
		rg, d := devLauncher(t)
		line, rec := testRecord(t, recOpts{key: otherTestKey()})
		w, err := rec.WorkloadName()
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range []string{rec.Unit.Name, w} {
			if len(n) <= len(d.unitPrefix) || n[:len(d.unitPrefix)] != d.unitPrefix {
				t.Errorf("the derived name %q does not start with the dev unit prefix %q", n, d.unitPrefix)
			}
		}
		if rel := hostlayout.Current().UnitPrefix; d.unitPrefix != rel {
			t.Errorf("the dev unit prefix %q is not the release's %q", d.unitPrefix, rel)
		}
		ok, ref := rg.startHolder(line)
		rg.mustOK(ok, ref)
		if rg.starts() != 1 {
			t.Fatalf("%d starts", rg.starts())
		}
		wantSlice := d.slicePrefix + tInst16 + ".slice"
		relSlice, err := hostlayout.Current().Slice(tInst16)
		if err != nil {
			t.Fatal(err)
		}
		got := rg.fake.StartedSpecs()[0].Slice
		if got != wantSlice {
			t.Errorf("the started slice is %q, want %q", got, wantSlice)
		}
		if got == relSlice {
			t.Errorf("the started slice is the release slice %q", got)
		}
	})

	// A release launcher serves nothing of a dev launch: the home key differs,
	// and the unit it would act on is in the dev slice.
	addCase("policy", "ProductionRefusesDevRecordAtStop", func(t *testing.T) {
		t.Run("a dev-signed record", func(t *testing.T) {
			rg := newRig(t)
			refusesEveryOp(t, rg, handStarted(t, recOpts{key: otherTestKey()}), brokerwire.CodeBadSignature)
		})
		t.Run("a dev-signed record of another log and incarnation", func(t *testing.T) {
			rg := newRig(t)
			l := handStarted(t, recOpts{key: otherTestKey(), logID: hexOf('c', 32), incarn: hexOf('d', 32)})
			refusesEveryOp(t, rg, l, brokerwire.CodeBadSignature)
		})
		t.Run("a record never consumed", func(t *testing.T) {
			rg := newRig(t)
			l := handStarted(t, recOpts{})
			size := len(readFile(t, rg.tree.recordPath()))
			for _, op := range []string{"observe", "fence", "retire"} {
				ok, ref := rg.allStops(l, l.state)[op]()
				rg.mustRefuse(ok, ref, brokerwire.CodeNotConsumed)
			}
			if rg.signals() != 0 {
				t.Error("a signal was sent")
			}
			if got := len(readFile(t, rg.tree.recordPath())); got != size {
				t.Errorf("%d bytes were written", got-size)
			}
		})
		t.Run("a unit in the dev slice", func(t *testing.T) {
			releaseProfileOnly(t, "the dev slice is the layout's own")
			d := parseDevTable(t)
			rg := newRig(t)
			l := rg.startLead(1, 'a')
			size := len(readFile(t, rg.tree.recordPath()))
			rg.units.tweak = func(st *leadunit.State) {
				if st.Loaded {
					st.Slice = d.slicePrefix + tInst16 + ".slice"
				}
			}
			ok, ref := rg.observe(l.line, l.holder)
			rg.mustRefuse(ok, ref, brokerwire.CodeUnbound)
			ok, ref = rg.fence(l.line, l.holder)
			rg.mustRefuse(ok, ref, brokerwire.CodeUnbound)
			ok, ref = rg.signal(l.line, l.holder, "SIGKILL", l.state)
			rg.mustRefuse(ok, ref, brokerwire.CodeUnbound)
			if rg.signals() != 0 {
				t.Error("a signal was sent to a unit in the dev slice")
			}
			if got := len(readFile(t, rg.tree.recordPath())); got != size {
				t.Errorf("%d bytes were written", got-size)
			}
			// The same unit, as the manager shows it, is served.
			rg.units.tweak = nil
			ok, ref = rg.observe(l.line, l.holder)
			rg.mustOK(ok, ref)
			ok, ref = rg.signal(l.line, l.holder, "SIGKILL", l.state)
			rg.mustOK(ok, ref)
		})
	})

	// A dev launcher serves nothing a release home signed.
	addCase("policy", "DevRefusesProductionRecord", func(t *testing.T) {
		rg, _ := devLauncher(t)
		line, rec := testRecord(t, recOpts{})
		before := rg.snap()
		ok, ref := rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeBadSignature)
		rg.nothingHappened(before, rec)
		refusesEveryOp(t, rg, handStarted(t, recOpts{}), brokerwire.CodeBadSignature)
		// The control: the same launch sealed with the dev key is accepted, so
		// the refusals above are the key's and not the rig's.
		line, _ = testRecord(t, recOpts{key: otherTestKey()})
		ok, ref = rg.startHolder(line)
		rg.mustOK(ok, ref)
	})

	// A release launcher still refuses a start on a host with the dev residue,
	// and its stops still work: no dev-residue check runs at a stop.
	addCase("policy", "ProductionRefusesDevResidueAtStart", func(t *testing.T) {
		releaseProfileOnly(t, "the dev layout's own folder is no residue")
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		rg.tree.dir(hostlayout.DevResidue(), 0o755)

		starts := rg.starts()
		ok, ref := rg.startWorkload(l.line)
		rg.mustRefuse(ok, ref, brokerwire.CodeDevResidue)
		if rg.starts() != starts {
			t.Error("the workload was started")
		}

		line2, rec2 := testRecord(t, recOpts{epoch: 2, intent: 'b'})
		before := rg.snap()
		ok, ref = rg.startHolder(line2)
		rg.mustRefuse(ok, ref, brokerwire.CodeDevResidue)
		rg.nothingHappened2(before, rec2)

		ok, ref = rg.inspect(l.line, l.holder)
		if a := rg.mustOK(ok, ref); a.State == nil || !a.State.Loaded {
			t.Fatalf("inspect: %+v", a.State)
		}
		ok, ref = rg.fence(l.line, l.holder)
		rg.mustOK(ok, ref)
	})
}
