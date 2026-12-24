//go:build linux

package intake

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/intake/execconfig"
	"ataniq/internal/intake/verify"
)

// samplePolicyDigest stands for the digest of a project's policy.
var samplePolicyDigest = strings.Repeat("e", 64)

// underPolicy makes a result one of a run under the sample policy.
func underPolicy(r *verify.Result) { r.PolicyDigest = samplePolicyDigest }

// policyRig is a rig whose lead branch holds the paths given, and the review
// of it under a policy: the list docsOnly and the strict review.
func policyRig(t *testing.T, paths ...string) (*rig, *Review) {
	t.Helper()
	s := newScene(t)
	for _, p := range paths {
		s.put(p, "text\n")
	}
	s.commit("work\n")
	s.finish()
	return newRig(t, s), s.inspectWith(docsOnly, samplePolicyDigest, true, execconfig.Set{})
}

// policyReq is the request for the review under the policy, signed with the
// paths given and no others.
func (g *rig) policyReq(r *Review, form string, paths ...string) IntegrateRequest {
	req := g.req(r)
	req.Review = Request{BaseRef: upstreamRef, TipRef: leadRef, Ordinary: docsOnly, OrdinaryID: samplePolicyDigest, Strict: true}
	req.SignOff.Paths = paths
	req.Form, req.PolicyDigest, req.PlanDigest = form, samplePolicyDigest, verify.PlanDigest(testGates)
	return req
}

// TestIntegrateOrdinaryFormHoldsTheReview: the ordinary form refuses a review
// that is not strict, a sign-off that names a path and a review that flags
// one, signed or not, and moves nothing. A path off the list that arrives
// after the sign-off is ErrMoved: the digest is compared first. The owner's
// form moves the same flagged change with the path signed.
func TestIntegrateOrdinaryFormHoldsTheReview(t *testing.T) {
	g, r := policyRig(t, "docs/a.md")
	g.record(underPolicy)
	if len(r.Flagged) != 0 {
		t.Fatalf("an ordinary change has flags %+v", r.Flagged)
	}
	loose := g.policyReq(r, FormOrdinary)
	loose.Review.Strict = false
	loose.SignOff.Digest = g.inspectWith(docsOnly, samplePolicyDigest, false, execconfig.Set{}).Digest()
	if err := g.refuse("a review that is not strict", loose); !errors.Is(err, ErrNotOrdinary) {
		t.Errorf("a review that is not strict: %v, want ErrNotOrdinary", err)
	}
	if err := g.refuse("a signed path", g.policyReq(r, FormOrdinary, "docs/a.md")); !errors.Is(err, ErrNotOrdinary) {
		t.Errorf("a signed path: %v, want ErrNotOrdinary", err)
	}
	signed := g.policyReq(r, FormOrdinary)
	g.checkout(g.tip)
	g.put("src/late.go", "text\n")
	late := g.commit("late\n")
	g.publish(leadRef, late)
	g.recordFor(late, underPolicy)
	if err := g.refuse("a commit after the sign-off", signed); !errors.Is(err, ErrMoved) || errors.Is(err, ErrNotOrdinary) {
		t.Errorf("a commit after the sign-off: %v, want ErrMoved and not ErrNotOrdinary", err)
	}

	g, r = policyRig(t, "docs/a.md", "src/off.go", "src/off2.go")
	g.record(underPolicy)
	if len(r.Flagged) != 2 {
		t.Fatalf("flags %+v, want two", r.Flagged)
	}
	err := g.refuse("flagged paths", g.policyReq(r, FormOrdinary))
	if !errors.Is(err, ErrNotOrdinary) || !strings.Contains(err.Error(), "2 flag(s)") {
		t.Errorf("flagged paths: %v, want ErrNotOrdinary with the count", err)
	}
	if err := g.refuse("flagged and signed paths", g.policyReq(r, FormOrdinary, "src/off.go", "src/off2.go")); !errors.Is(err, ErrNotOrdinary) {
		t.Errorf("flagged and signed paths: %v, want ErrNotOrdinary", err)
	}
	rec, err := Integrate(context.Background(), g.source(), g.policyReq(r, FormOwner, "src/off.go", "src/off2.go"))
	if err != nil {
		t.Fatalf("the owner's form: %v", err)
	}
	if rec.Form != FormOwner || len(rec.SignedPaths) != 2 || g.id(upstreamRef) != g.tip {
		t.Errorf("the owner's form: record %+v, target at %s", rec, g.id(upstreamRef))
	}
}

// TestIntegrateNeedsAPassOfThePolicy: under a policy the newest pass must
// name that policy. A pass with the same gates and no policy, or another
// one's, is not enough, also when an older pass has the right one. Without a
// policy in the request any of them counts, as before.
func TestIntegrateNeedsAPassOfThePolicy(t *testing.T) {
	without := func(*verify.Result) {}
	ofAnother := func(r *verify.Result) { r.PolicyDigest = strings.Repeat("f", 64) }
	type passes = []func(*verify.Result)
	for name, c := range map[string]struct {
		passes passes
		ok     bool
	}{
		"a pass without a policy":                  {passes: passes{without}},
		"a pass of another policy":                 {passes: passes{ofAnother}},
		"a pass without a policy after the right":  {passes: passes{underPolicy, without}},
		"a pass of another policy after the right": {passes: passes{underPolicy, ofAnother}},
		"the right pass":                           {passes: passes{underPolicy}, ok: true},
		"the right pass after another":             {passes: passes{ofAnother, underPolicy}, ok: true},
	} {
		g, r := policyRig(t, "docs/a.md")
		for _, p := range c.passes {
			g.record(p)
		}
		req := g.policyReq(r, FormOrdinary)
		if c.ok {
			rec, err := Integrate(context.Background(), g.source(), req)
			if err != nil || rec.Verification.PolicyDigest != samplePolicyDigest || g.id(upstreamRef) != g.tip {
				t.Errorf("%s: %v, record %+v", name, err, rec)
			}
			continue
		}
		err := g.refuse(name, req)
		if !errors.Is(err, ErrNotVerified) || !strings.Contains(err.Error(), "not made under the policy "+samplePolicyDigest) {
			t.Errorf("%s: %v, want ErrNotVerified that names the policy", name, err)
		}
		if _, err := Integrate(context.Background(), g.source(), g.req(g.inspect())); err != nil {
			t.Errorf("%s, without a policy in the request: %v", name, err)
		}
	}
}

// TestVerificationRecordPolicyDigest: the digest of the policy goes from the
// result into the record and back, is left out of the JSON when empty, so
// that the bytes are those of a record without the field, and is refused at
// write and at read when it is no hash.
func TestVerificationRecordPolicyDigest(t *testing.T) {
	st, dir := newTestStore(t)
	tip := idOf('a')
	res := passResult(tip)
	res.Output = nil
	plain, err := st.PutVerification(testProject, res, testGates)
	if err != nil {
		t.Fatal(err)
	}
	underPolicy(&res)
	rec, err := st.PutVerification(testProject, res, testGates)
	if err != nil {
		t.Fatal(err)
	}
	if plain.PolicyDigest != "" || rec.PolicyDigest != samplePolicyDigest {
		t.Errorf("records %+v and %+v", plain, rec)
	}
	got, err := st.Verifications(tip)
	if err != nil || len(got) != 2 || got[0].PolicyDigest != "" || got[1].PolicyDigest != samplePolicyDigest {
		t.Fatalf("read back: %v, %+v", err, got)
	}

	files, err := filepath.Glob(filepath.Join(dir, "*-verification-*.json"))
	if err != nil || len(files) != 2 {
		t.Fatalf("%v, files %q", err, files)
	}
	var texts [2]string
	for i, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		texts[i] = string(data)
	}
	// The file as it was written before the field existed.
	var gates bytes.Buffer
	var list []gateJSON
	for _, g := range testGates {
		list = append(list, gateJSON(g))
	}
	enc := json.NewEncoder(&gates)
	enc.SetIndent("  ", "  ")
	if err := enc.Encode(list); err != nil {
		t.Fatal(err)
	}
	want := strings.NewReplacer("PROJECT", testProject, "TIP", tip, "PLAN", verify.PlanDigest(testGates),
		"GATES", strings.TrimSpace(gates.String())).Replace(`{
  "version": 1,
  "project": "PROJECT",
  "tip_ref": "refs/leads/role/heads/work",
  "tip": "TIP",
  "plan_digest": "PLAN",
  "gates": GATES,
  "passed": true,
  "exit": 0,
  "stopped": "",
  "output_sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
  "output_bytes": 0,
  "output_cut": false,
  "started": "2026-11-17T09:00:00Z",
  "duration_ms": 1500
}
`)
	if texts[0] != want {
		t.Errorf("a record without a policy is\n%s\nwant\n%s", texts[0], want)
	}
	line := `  "policy_digest": "` + samplePolicyDigest + "\",\n"
	if !strings.Contains(texts[1], line) || strings.Replace(texts[1], line, "", 1) != want {
		t.Errorf("a record with a policy is not the other one and the line %q:\n%s", line, texts[1])
	}

	for name, bad := range map[string]string{
		"short": "abc", "capitals": strings.Repeat("E", 64), "not hex": strings.Repeat("g", 64),
	} {
		res.PolicyDigest = bad
		if _, err := st.PutVerification(testProject, res, testGates); !errors.Is(err, ErrStore) {
			t.Errorf("%s: written: %v", name, err)
		}
		text := strings.Replace(texts[1], samplePolicyDigest, bad, 1)
		if err := json.Unmarshal([]byte(text), &VerificationRecord{}); err == nil || !strings.Contains(err.Error(), "policy digest") {
			t.Errorf("%s: read: %v", name, err)
		}
	}
}

// TestRawEntriesReadsTheReviewsForm: the four statuses of the review's own
// listing are read, sorted by path, and every other form is refused.
func TestRawEntriesReadsTheReviewsForm(t *testing.T) {
	zero, one, two := strings.Repeat("0", 40), strings.Repeat("1", 40), strings.Repeat("2", 40)
	rec := func(oldMode, newMode, oldID, newID, status string, paths ...string) string {
		return ":" + oldMode + " " + newMode + " " + oldID + " " + newID + " " + status + "\x00" + strings.Join(paths, "\x00") + "\x00"
	}
	added := rec("000000", "100755", zero, one, "A", "z/added")
	good := added + rec("100644", "100644", one, two, "M", "m\nodd") +
		rec("100644", "000000", one, zero, "D", "b/deleted") + rec("100644", "120000", one, two, "T", "a/type")
	got, err := RawEntries([]byte(good))
	want := []Entry{
		{Path: "a/type", OldMode: 0o100644, NewMode: 0o120000, Status: 'T'},
		{Path: "b/deleted", OldMode: 0o100644, Status: 'D'},
		{Path: "m\nodd", OldMode: 0o100644, NewMode: 0o100644, Status: 'M'},
		{Path: "z/added", NewMode: 0o100755, Status: 'A'},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("got %+v, %v\nwant %+v", got, err, want)
	}
	for _, none := range [][]byte{nil, {}} {
		if got, err := RawEntries(none); err != nil || len(got) != 0 {
			t.Errorf("no bytes: %+v, %v", got, err)
		}
	}

	for name, raw := range map[string]string{
		"a rename with two paths":    rec("100644", "100644", one, one, "R100", "old", "new"),
		"a copy with two paths":      rec("100644", "100644", one, one, "C075", "old", "new"),
		"a rename with one path":     rec("100644", "100644", one, one, "R", "new"),
		"a short id":                 rec("100644", "100644", one[:7], two[:7], "M", "a"),
		"an added path with a mode":  rec("100644", "100644", one, two, "A", "a"),
		"a deleted path with a mode": rec("100644", "100644", one, two, "D", "a"),
		"a changed path without one": rec("100644", "000000", one, zero, "M", "a"),
		"a path twice":               added + rec("100644", "000000", one, zero, "D", "z/added"),
		"no NUL at the end":          strings.TrimSuffix(added, "\x00"),
		"a record cut short":         added + ":100644 100644 " + one + "\x00",
		"a header of a commit":       one + "\x00" + added,
	} {
		if got, err := RawEntries([]byte(raw)); err == nil {
			t.Errorf("%s: read as %+v", name, got)
		}
	}
	if _, err := RawEntries([]byte(rec("000000", "100644", zero, one, "A", strings.Repeat("p", 5000)))); !errors.Is(err, ErrLimit) {
		t.Errorf("a path of 5000 bytes: %v, want ErrLimit", err)
	}
}
