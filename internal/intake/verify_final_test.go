//go:build linux

package intake

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/intake/execconfig"
	"ataniq/internal/intake/verify"
)

// checked is the result of a check of the files of tree under the sample
// policy: a pass, or with a status other than 0 a failure, changed by mods.
func checked(tree string, exit int, mods ...func(*verify.Result)) func(*verify.Result) {
	return func(r *verify.Result) {
		underPolicy(r)
		r.Tree, r.Exit, r.Passed = tree, exit, exit == 0
		for _, m := range mods {
			m(r)
		}
	}
}

// stopped makes a result one of a run that was stopped for the reason.
func stopped(why string) func(*verify.Result) {
	return func(r *verify.Result) {
		r.Passed, r.Exit, r.Stopped, r.OutputCut = false, -1, why, why == verify.StoppedOutputLimit
	}
}

// TestIntegrateRefusesAfterFailure: under a policy a failed check of the same
// files is final, whatever pass comes before or after it, in both forms.
func TestIntegrateRefusesAfterFailure(t *testing.T) {
	noTree := func(r *verify.Result) { r.Tree = "" }
	for name, c := range map[string]struct {
		form    string // empty means FormOrdinary
		noPass  bool   // no pass is stored after records
		records func(g *rig, tree string)
	}{
		// Without a pass the newest record would be ErrNotVerified, so this
		// holds that the failure is looked up first.
		"and no pass": {noPass: true, records: func(g *rig, tree string) {
			g.record(checked(tree, 2))
		}},
		"then a pass": {records: func(g *rig, tree string) {
			g.record(checked(tree, 2))
		}},
		"between two passes": {records: func(g *rig, tree string) {
			g.record(checked(tree, 0))
			g.record(checked(tree, 2))
		}},
		"in the owner's form": {form: FormOwner, records: func(g *rig, tree string) {
			g.record(checked(tree, 2))
		}},
		"on another commit with the same files": {records: func(g *rig, tree string) {
			g.record(checked(tree, 2))
			g.commit("other words\n", g.base)
			g.finish()
		}},
		"in the other mode of the review": {records: func(g *rig, tree string) {
			g.record(checked(tree, 2, func(r *verify.Result) {
				r.Merge, r.TipRef, r.Base = true, PendingPrefix+"sample", g.base
			}))
		}},
		"in a record without a tree": {records: func(g *rig, tree string) {
			g.record(checked(tree, 2, noTree))
		}},
		"with cut output": {records: func(g *rig, tree string) {
			g.record(checked(tree, 2, func(r *verify.Result) { r.OutputCut = true }))
		}},
		"of a gate that was killed": {records: func(g *rig, tree string) {
			g.record(checked(tree, 137))
		}},
		"with a status of the script and no word that no gate ran": {records: func(g *rig, tree string) {
			g.record(checked(tree, verify.ExitFetchFailed))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			g, _ := policyRig(t, "docs/a.md")
			tree, failed := g.id(g.tip+"^{tree}"), g.tip
			c.records(g, tree)
			if got := g.id(g.tip + "^{tree}"); got != tree {
				t.Fatalf("the tip has the tree %s, want %s", got, tree)
			}
			if !c.noPass {
				g.record(checked(tree, 0))
			}
			form := c.form
			if form == "" {
				form = FormOrdinary
			}
			err := g.refuse(name, g.policyReq(g.inspectWith(docsOnly, samplePolicyDigest, true, execconfig.Set{}), form))
			if !errors.Is(err, ErrCheckFailed) || errors.Is(err, ErrNotVerified) {
				t.Fatalf("%v, want ErrCheckFailed and not ErrNotVerified", err)
			}
			for _, word := range []string{failed, "2026-11-17T09:00:00Z"} {
				if !strings.Contains(err.Error(), word) {
					t.Errorf("the error does not name %s: %v", word, err)
				}
			}
		})
	}
}

// TestIntegrateMergeRefusesAfterLeadModeFailure: in merge mode a failed check
// of a lead branch with the files of the merge is final too, also when the
// merge passed later. The other way round is a row of
// TestIntegrateRefusesAfterFailure.
func TestIntegrateMergeRefusesAfterLeadModeFailure(t *testing.T) {
	g, m := newMergeRig(t, featureChange)
	tree, failed := g.id(m.merge+"^{tree}"), idOf('a')
	g.recordFor(failed, checked(tree, 2))
	g.recordMerge(m, checked(tree, 0))
	review := m.mergeRequest()
	review.Ordinary, review.OrdinaryID, review.Strict = docsOnly, samplePolicyDigest, true
	r, err := Inspect(context.Background(), m.source(), review)
	if err != nil {
		t.Fatal(err)
	}
	req := g.mergeReq(m, r)
	req.Review = review
	req.Form, req.PolicyDigest, req.PlanDigest = FormOwner, samplePolicyDigest, verify.PlanDigest(testGates)
	err = g.refuse("a failure in lead mode", req)
	if !errors.Is(err, ErrCheckFailed) || errors.Is(err, ErrNotVerified) || !strings.Contains(err.Error(), failed) {
		t.Errorf("%v, want ErrCheckFailed that names %s, and not ErrNotVerified", err, failed)
	}
}

// TestIntegrateAfterNoVerdict: a run that gave no verdict, and a failure that
// is not one of this policy, project and tree, leave the way open for a later
// pass.
func TestIntegrateAfterNoVerdict(t *testing.T) {
	for name, c := range map[string]struct {
		project string // empty means testProject
		tip     string // empty means the lead's tip
		mod     func(*verify.Result)
	}{
		"a timeout":       {mod: stopped(verify.StoppedTimeout)},
		"an output limit": {mod: stopped(verify.StoppedOutputLimit)},
		"an error":        {mod: stopped(verify.StoppedError)},
		"no gate ran": {mod: func(r *verify.Result) {
			r.Exit, r.NoGateRan = verify.ExitFetchFailed, true
		}},
		"status 0 with cut output":                    {mod: func(r *verify.Result) { r.Exit, r.OutputCut = 0, true }},
		"a failure under another policy":              {mod: func(r *verify.Result) { r.PolicyDigest = strings.Repeat("f", 64) }},
		"a failure without a policy":                  {mod: func(r *verify.Result) { r.PolicyDigest = "" }},
		"a failure of another project":                {project: "other", mod: func(*verify.Result) {}},
		"a failure of another tree":                   {tip: idOf('a'), mod: func(r *verify.Result) { r.Tree = idOf('b') }},
		"a failure of another commit, without a tree": {tip: idOf('a'), mod: func(r *verify.Result) { r.Tree = "" }},
	} {
		t.Run(name, func(t *testing.T) {
			g, r := policyRig(t, "docs/a.md")
			tree := g.id(g.tip + "^{tree}")
			res := failResult(or(c.tip, g.tip))
			checked(tree, 2, c.mod)(&res)
			if _, err := g.store.PutVerification(or(c.project, testProject), res, testGates); err != nil {
				t.Fatal(err)
			}
			if err := g.refuse("before the pass", g.policyReq(r, FormOrdinary)); !errors.Is(err, ErrNotVerified) || errors.Is(err, ErrCheckFailed) {
				t.Errorf("before the pass: %v, want ErrNotVerified and not ErrCheckFailed", err)
			}
			g.record(checked(tree, 0))
			if _, err := Integrate(context.Background(), g.source(), g.policyReq(r, FormOrdinary)); err != nil {
				t.Fatalf("after the pass: %v", err)
			}
			if got := g.id(upstreamRef); got != g.tip {
				t.Errorf("the target is at %s, want %s", got, g.tip)
			}
		})
	}
}

// TestIntegrateWithoutPolicyNewestDecides: without a policy in the request a
// later pass takes a failure back, as before, also one made under a policy.
func TestIntegrateWithoutPolicyNewestDecides(t *testing.T) {
	g, _ := policyRig(t, "docs/a.md")
	r := g.inspect()
	g.record(func(res *verify.Result) { res.Passed, res.Exit = false, 2 })
	g.record(checked(g.id(g.tip+"^{tree}"), 2))
	if err := g.refuse("the failures", g.req(r)); !errors.Is(err, ErrNotVerified) || errors.Is(err, ErrCheckFailed) {
		t.Errorf("the failures: %v, want ErrNotVerified and not ErrCheckFailed", err)
	}
	g.record(nil)
	if _, err := Integrate(context.Background(), g.source(), g.req(r)); err != nil || g.id(upstreamRef) != g.tip {
		t.Errorf("after the pass: %v, target at %s", err, g.id(upstreamRef))
	}
}

// TestFailedCheckLookup: the oldest final failure of the tree or of the tip is
// found, a record without a tree only by its tip, and a record file that does
// not decode is an error, also one of another commit.
func TestFailedCheckLookup(t *testing.T) {
	st, dir := newTestStore(t)
	tipA, tipB, tipC, treeA, treeB := idOf('a'), idOf('b'), idOf('c'), idOf('1'), idOf('2')
	for _, p := range []struct {
		tip string
		mod func(*verify.Result)
	}{
		{tipA, checked(treeA, 0)},
		{tipA, checked(treeA, 3)},
		{tipB, checked(treeA, 4)},
		{tipC, checked("", 5)},
	} {
		res := passResult(p.tip)
		p.mod(&res)
		if _, err := st.PutVerification(testProject, res, testGates); err != nil {
			t.Fatal(err)
		}
	}
	none := idOf('9')
	for name, c := range map[string]struct {
		project, policy, tip, tree string
		exit                       int // 0 means none is found
	}{
		"by tree, the oldest":       {testProject, samplePolicyDigest, none, treeA, 3},
		"by tip":                    {testProject, samplePolicyDigest, tipB, treeB, 4},
		"by tip, without a tree":    {testProject, samplePolicyDigest, tipC, treeB, 5},
		"no tree matches no record": {testProject, samplePolicyDigest, none, "", 0},
		"another tree and tip":      {testProject, samplePolicyDigest, none, treeB, 0},
		"another project":           {"other", samplePolicyDigest, tipA, treeA, 0},
		"another policy":            {testProject, strings.Repeat("f", 64), tipA, treeA, 0},
		"no policy":                 {testProject, "", tipA, treeA, 0},
	} {
		rec, found, err := st.FailedCheck(c.project, c.policy, c.tip, c.tree)
		if err != nil || found != (c.exit != 0) || rec.Exit != c.exit || found != rec.FinalFailure() {
			t.Errorf("%s: %v, %v, record %+v; want exit %d", name, found, err, rec, c.exit)
		}
	}
	file := writeRecord(t, dir, "20300101T000000.000000000Z", "verification", "{}")
	if _, found, err := st.FailedCheck(testProject, samplePolicyDigest, tipA, treeA); !errors.Is(err, ErrStore) || found || !strings.Contains(err.Error(), file) {
		t.Errorf("a malformed record: %v, %v", found, err)
	}
}

// TestTreeOf: the tree of a commit, by its full id only.
func TestTreeOf(t *testing.T) {
	s := newScene(t)
	s.put("docs/a.md", "text\n")
	s.commit("work\n")
	s.finish()
	want := s.b("rev-parse", "--verify", s.tip+"^{tree}")
	if got, err := TreeOf(context.Background(), s.source(), s.tip); err != nil || got != want {
		t.Errorf("TreeOf = %q, %v, want %s", got, err, want)
	}
	for name, bad := range map[string]string{
		"a ref name": leadRef, "a short id": s.tip[:12], "nothing": "",
		"a blob": s.b("rev-parse", "--verify", s.tip+":docs/a.md"), "no object": idOf('9'),
	} {
		if got, err := TreeOf(context.Background(), s.source(), bad); err == nil || got != "" {
			t.Errorf("%s: TreeOf = %q, %v", name, got, err)
		}
	}
}

// TestVerificationRecordTreeAndNoGate: the tree and the word that no gate ran
// go from a result under a policy into the record and back. Without a policy,
// and when empty, both are left out, so the bytes are those of a record
// without them. What check refuses is refused at write and at read.
func TestVerificationRecordTreeAndNoGate(t *testing.T) {
	tip, tree := idOf('a'), idOf('b')
	// write stores one result alone in a folder and returns the record, as
	// it was returned and as it is read back, and the text of its file.
	write := func(mod ...func(*verify.Result)) (VerificationRecord, string) {
		t.Helper()
		st, dir := newTestStore(t)
		res := failResult(tip)
		for _, m := range mod {
			m(&res)
		}
		rec, err := st.PutVerification(testProject, res, testGates)
		if err != nil {
			t.Fatal(err)
		}
		got, err := st.Verifications(tip)
		if err != nil || len(got) != 1 || got[0].Tree != rec.Tree || got[0].NoGateRan != rec.NoGateRan {
			t.Fatalf("read back: %v, %+v, want %+v", err, got, rec)
		}
		data, err := os.ReadFile(only(t, dir, ".json"))
		if err != nil {
			t.Fatal(err)
		}
		return rec, string(data)
	}
	both := func(r *verify.Result) { r.Tree, r.NoGateRan = tree, true }

	rec, full := write(underPolicy, both)
	if rec.Tree != tree || !rec.NoGateRan {
		t.Errorf("record %+v", rec)
	}
	treeLine, noneLine := `  "tree": "`+tree+"\",\n", "  \"no_gate_ran\": true,\n"
	_, empty := write(underPolicy)
	if strings.Replace(strings.Replace(full, treeLine, "", 1), noneLine, "", 1) != empty ||
		strings.Contains(empty, "tree") || strings.Contains(empty, "no_gate_ran") {
		t.Errorf("a record with both is\n%s\nand one without\n%s", full, empty)
	}
	// TestVerificationRecordPolicyDigest holds the bytes of plain.
	_, plain := write()
	rec, dropped := write(both)
	if rec.Tree != "" || rec.NoGateRan || dropped != plain {
		t.Errorf("without a policy: record %+v, file\n%s\nwant\n%s", rec, dropped, plain)
	}

	for name, c := range map[string]struct {
		mod  func(*VerificationRecord)
		word string
	}{
		"a short tree":                 {func(v *VerificationRecord) { v.Tree = "abc" }, "record tree"},
		"a tree in capitals":           {func(v *VerificationRecord) { v.Tree = idOf('B') }, "record tree"},
		"a tree of the other format":   {func(v *VerificationRecord) { v.Tree = strings.Repeat("b", 64) }, "record tree"},
		"a tree without a policy":      {func(v *VerificationRecord) { v.PolicyDigest, v.NoGateRan = "", false }, "without a policy"},
		"no gate without a policy":     {func(v *VerificationRecord) { v.PolicyDigest, v.Tree = "", "" }, "without a policy"},
		"no gate together with passed": {func(v *VerificationRecord) { v.Passed, v.Exit = true, 0 }, "of a pass"},
	} {
		var bad VerificationRecord
		if err := json.Unmarshal([]byte(full), &bad); err != nil {
			t.Fatal(err)
		}
		c.mod(&bad)

		// At write. PutVerification drops both members without a policy,
		// so those two cases reach a write inside an intake record only.
		st, dir := newTestStore(t)
		err := st.putIntake(IntakeRecord{Version: recordVersion, Time: testNow, Project: testProject,
			TargetRef: upstreamRef, TipRef: leadRef, Base: idOf('c'), Tip: tip,
			ReviewDigest: strings.Repeat("d", 64), Verification: bad})
		if !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), c.word) {
			t.Errorf("%s: written in an intake record: %v", name, err)
		}
		if bad.PolicyDigest != "" {
			res := failResult(tip)
			res.Passed, res.Exit = bad.Passed, bad.Exit
			res.PolicyDigest, res.Tree, res.NoGateRan = bad.PolicyDigest, bad.Tree, bad.NoGateRan
			if _, err := st.PutVerification(testProject, res, testGates); !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), c.word) {
				t.Errorf("%s: written: %v", name, err)
			}
		}
		if files, err := filepath.Glob(filepath.Join(dir, "*")); err != nil || len(files) != 0 {
			t.Errorf("%s: %v, files %q", name, err, files)
		}

		// At read.
		text, err := json.Marshal(bad)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(text, &VerificationRecord{}); err == nil || !strings.Contains(err.Error(), c.word) {
			t.Errorf("%s: read: %v", name, err)
		}
	}
}
