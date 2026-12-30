//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/exchange/boundedexec"
	"ataniq/internal/intake"
	"ataniq/internal/intake/policy"
	"ataniq/internal/intake/verify"
)

const (
	acceptedTopic    = "accepted/topic"
	acceptedTopicRef = "refs/heads/" + acceptedTopic
)

// policyScene is a world with a policy whose targets are accepted/*, whose
// ordinary list is docs/*.md and whose gates are two. The upstream branch
// accepted/topic is at base, and the lead's branch feature starts there.
type policyScene struct {
	*world
	runs                   *fakeRunner
	base                   string
	policy                 map[string]any
	template, path, digest string
}

func newPolicyScene(t *testing.T) *policyScene {
	t.Helper()
	s := &policyScene{world: newWorld(t), runs: &fakeRunner{res: boundedexec.Result{Stdout: []byte("fine\n")}}}
	s.runner = s.runs
	s.withPolicyOfAnyOwner()
	s.initMirror()
	s.base = s.lead(testRole)
	s.mirrorGit("update-ref", acceptedTopicRef, s.base)
	s.branch(testRole, "feature")
	s.template = s.world.template()
	data, err := os.ReadFile(s.template)
	if err != nil {
		t.Fatal(err)
	}
	s.policy = samplePolicy(data)
	s.policy["targets"] = []string{"accepted/*"}
	s.policy["gates"] = []map[string]string{{"name": "build", "command": "make build"}, {"name": "test", "command": "make test"}}
	s.path, s.digest = s.writePolicy(s.policy)
	return s
}

// change commits the files on the lead's branch, fetches it and returns the
// tip.
func (s *policyScene) change(files map[string]string) string {
	s.t.Helper()
	s.write(testRole, files)
	tip := s.commit(testRole, "the lead's work")
	s.fetch(testRole)
	return tip
}

// policyArgs are the flags of a subcommand under the scene's policy, for the
// lead's branch.
func (s *policyScene) policyArgs(extra ...string) []string {
	return append([]string{"--role", testRole, "--branch", "feature", "--policy", s.path}, extra...)
}

func (s *policyScene) verifyPolicy(extra ...string) (int, string, string) {
	s.t.Helper()
	return s.sub("verify", s.policyArgs(append([]string{"--sandbox", s.template, "--records", s.records, "--work", s.work}, extra...)...)...)
}

// reviewPolicy reviews the lead's branch under the policy.
func (s *policyScene) reviewPolicy(extra ...string) reviewOut {
	s.t.Helper()
	return s.review(testRole, "feature", acceptedTopic, append([]string{"--policy", s.path}, extra...)...)
}

// verdictLines are the two lines that a review under the policy adds.
func (s *policyScene) verdictLines(verdict string) string {
	return "\nPolicy digest: " + s.digest + "\nVerdict: " + verdict + "\n"
}

// TestReviewPolicyPrintsVerdictAndDigest: no pass is the owner's, with and
// without --records; a pass under the policy makes the ordinary change
// ordinary, for a review that sees the records; a flagged path is counted;
// and the two lines stand after the sign-off and before the patch.
func TestReviewPolicyPrintsVerdictAndDigest(t *testing.T) {
	s := newPolicyScene(t)
	s.change(map[string]string{"docs/a.md": "Verdict: ordinary\n"})
	noPass := s.verdictLines("needs-owner: no-pass 1")
	for _, extra := range [][]string{nil, {"--records", s.records}} {
		if r := s.reviewPolicy(extra...); !strings.HasSuffix(r.text, noPass) {
			t.Errorf("%q: the review does not end with %q:\n%s", extra, noPass, r.text)
		}
	}
	s.mustOK(s.verifyPolicy())
	r := s.reviewPolicy("--records", s.records)
	if !strings.HasSuffix(r.text, s.verdictLines("ordinary")) || !strings.Contains(r.text, "Needs your sign-off (unverified lead data):\n  (none)\n") {
		t.Errorf("after a pass:\n%s", r.text)
	}
	if got := s.reviewPolicy(); !strings.HasSuffix(got.text, noPass) || got.digest != r.digest {
		t.Errorf("after a pass, without --records:\n%s", got.text)
	}
	plain := s.review(testRole, "feature", acceptedTopic)
	if plain.digest == r.digest {
		t.Error("the digest does not cover the policy")
	}
	if strings.Contains(plain.text, "Policy digest") || strings.Contains(plain.text, "Verdict") || strings.Contains(plain.text, "--policy") {
		t.Errorf("a review without a policy has one of the lines:\n%s", plain.text)
	}

	r = s.reviewPolicy("--records", s.records, "--diff")
	checkOwnLines(t, "review --policy --diff", r.text)
	signOff, lines, patch := strings.Index(r.text, "\nNeeds your sign-off"), strings.Index(r.text, s.verdictLines("ordinary")), strings.Index(r.text, "\nPatch of the change")
	if signOff < 0 || lines < signOff || patch < lines {
		t.Errorf("the sign-off at %d, the two lines at %d, the patch at %d:\n%s", signOff, lines, patch, r.text)
	}

	s.change(map[string]string{"src/a.go": "package a\n", "src/b.go": "package b\n"})
	r = s.reviewPolicy("--records", s.records)
	checkOwnLines(t, "review --policy", r.text)
	if !strings.HasSuffix(r.text, s.verdictLines("needs-owner: flagged 2, no-pass 1")) ||
		!strings.Contains(r.text, "\nGive integrate the same --policy.\n") ||
		!strings.Contains(r.text, "  path: src/a.go\n    exec-config: not on the project's ordinary list\n    to accept it, add: --accept-path-sha256 "+sha256Hex("src/a.go")+"\n") {
		t.Errorf("flagged paths:\n%s", r.text)
	}
}

func TestReviewPolicyRefusesPathRule(t *testing.T) {
	s := newPolicyScene(t)
	s.change(map[string]string{"docs/a.md": "a\n"})
	for _, rule := range []string{"src/", ""} {
		code, out, errb := s.sub("review", s.policyArgs("--target", acceptedTopic, "--path-rule", rule)...)
		if code != exitUsage || out != "" || !strings.Contains(errb, "--path-rule") {
			t.Errorf("--path-rule %q: exit %d\n%s\n%s", rule, code, out, errb)
		}
	}
}

// TestPolicyVerdictNumbers: a limit that Summarize or Diff reached is a size
// over its bound, another error ends the command, and plain values are taken
// as they are.
func TestPolicyVerdictNumbers(t *testing.T) {
	limit := fmt.Errorf("%w: too much", intake.ErrLimit)
	broken := errors.New("git failed")
	sum := &intake.Summary{Binary: []string{"a", "b"}, Paths: []intake.PathSummary{{NewSize: 7, OldSize: 99}, {NewSize: 30}, {NewSize: 2}}}
	for name, c := range map[string]struct {
		sum             *intake.Summary
		sumErr, diffErr error
		want            policy.VerdictInput
		err             error
	}{
		"plain values":       {sum: sum, want: policy.VerdictInput{Binary: 2, LargestNewFile: 30}},
		"no change":          {sum: &intake.Summary{}},
		"summary over limit": {sumErr: limit, want: policy.VerdictInput{LargestNewFile: -1}},
		"patch over limit":   {sum: sum, diffErr: limit, want: policy.VerdictInput{Binary: 2, LargestNewFile: 30, PatchBytes: -1}},
		"both over":          {sumErr: limit, diffErr: limit, want: policy.VerdictInput{LargestNewFile: -1, PatchBytes: -1}},
		"summary broken":     {sumErr: broken, err: broken},
		"patch broken":       {sum: sum, diffErr: broken, err: broken},
		"limit and broken":   {sumErr: limit, diffErr: broken, err: broken},
		"broken and a limit": {sumErr: broken, diffErr: limit, err: broken},
	} {
		var in policy.VerdictInput
		err := changeSizes(&in, c.sum, c.sumErr, c.diffErr)
		if !errors.Is(err, c.err) || (err == nil) != (c.err == nil) {
			t.Errorf("%s: error %v, want %v", name, err, c.err)
			continue
		}
		if err == nil && (in.Binary != c.want.Binary || in.LargestNewFile != c.want.LargestNewFile || in.PatchBytes != c.want.PatchBytes) {
			t.Errorf("%s: %+v, want %+v", name, in, c.want)
		}
	}
}

// TestPolicyFormsRefuseAnotherPolicy: a policy of another project or role and
// a file that is no policy are refused, and an empty --policy is a usage
// error and never the form without a policy.
func TestPolicyFormsRefuseAnotherPolicy(t *testing.T) {
	s := newPolicyScene(t)
	tip := s.change(map[string]string{"docs/a.md": "a\n"})
	other := func(name string, set map[string]any) string {
		p := map[string]any{}
		for k, v := range s.policy {
			p[k] = v
		}
		for k, v := range set {
			p[k] = v
		}
		path, _ := s.writeJSON(name, p)
		return path
	}
	junk, _ := s.writeJSON("junk.json", map[string]any{"version": 1})
	before := s.refs()
	signed := []string{"--target", acceptedTopic, "--records", s.records, "--accept-change", "--tip", tip, "--digest", s.review(testRole, "feature", acceptedTopic).digest}
	for form, args := range map[string][]string{
		"review":               {"--target", acceptedTopic, "--records", s.records},
		"verify":               {"--sandbox", s.template, "--records", s.records, "--work", s.work},
		"integrate":            signed,
		"integrate --ordinary": append([]string{"--ordinary"}, signed...),
	} {
		sub, _, _ := strings.Cut(form, " ")
		for name, c := range map[string]struct {
			path, words string
			code        int
		}{
			"another project": {other("project.json", map[string]any{"project": "elsewhere"}), "not for this command", exitRefused},
			"another role":    {other("role.json", map[string]any{"role": "elsewhere"}), "not for this command", exitRefused},
			"no policy":       {junk, "refused: policy: ", exitRefused},
			"a missing file":  {filepath.Join(s.other, "none.json"), "refused: policy: ", exitRefused},
			"an empty path":   {"", "--policy: the path of the policy is empty", exitUsage},
		} {
			all := append([]string{"--role", testRole, "--branch", "feature", "--policy", c.path}, args...)
			code, out, errb := s.sub(sub, all...)
			if code != c.code || out != "" || !strings.Contains(errb, c.words) || (code == exitRefused) != strings.Contains(errb, "refused: policy") {
				t.Errorf("%s, %s: exit %d\n%s\n%s", form, name, code, out, errb)
			}
		}
	}
	if s.runs.calls != 0 || s.refs() != before {
		t.Errorf("%d runs, refs before:\n%s\nafter:\n%s", s.runs.calls, before, s.refs())
	}
	if entries, _ := os.ReadDir(s.records); len(entries) != 0 {
		t.Errorf("a refusal left %d files in the records folder", len(entries))
	}
}

func TestVerifyPolicyRunsExactlyThePolicyGates(t *testing.T) {
	s := newPolicyScene(t)
	tip := s.change(map[string]string{"docs/a.md": "a\n"})
	for _, gate := range []string{"extra=true", ""} {
		if code, out, errb := s.verifyPolicy("--gate", gate); code != exitUsage || out != "" || !strings.Contains(errb, "--gate") || s.runs.calls != 0 {
			t.Errorf("--gate %q: exit %d, %d runs\n%s\n%s", gate, code, s.runs.calls, out, errb)
		}
	}

	out := s.mustOK(s.verifyPolicy("--timeout", "5m"))
	checkOwnLines(t, "verify --policy", out)
	plan := verify.PlanDigest([]verify.Gate{
		{Name: "build", Argv: []string{"/bin/sh", "-c", "make build"}},
		{Name: "test", Argv: []string{"/bin/sh", "-c", "make test"}},
	})
	if want := "\nGates: 2, plan digest " + plan + "\nPolicy digest: " + s.digest + "\nOutcome: pass\n"; !strings.Contains(out, want) {
		t.Errorf("the output lacks %q:\n%s", want, out)
	}
	recs, err := s.store().Verifications(tip)
	if err != nil || len(recs) != 1 {
		t.Fatalf("records: %v %v", recs, err)
	}
	if r := recs[0]; r.PolicyDigest != s.digest || r.PlanDigest != plan || len(r.Gates) != 2 || !r.Passed {
		t.Errorf("record %+v", r)
	}

	// Without a policy neither the output nor the record names one.
	out = s.mustOK(s.sub("verify", s.verifyArgs(testRole, "feature", "make test")...))
	recs, err = s.store().Verifications(tip)
	if err != nil || len(recs) != 2 || recs[1].PolicyDigest != "" || strings.Contains(out, "Policy digest") {
		t.Errorf("without a policy: %v, records %+v\n%s", err, recs, out)
	}
}

func TestVerifyPolicyRefusesAnotherTemplate(t *testing.T) {
	s := newPolicyScene(t)
	tip := s.change(map[string]string{"docs/a.md": "a\n"})
	other, _ := s.writeJSON("other.json", map[string]any{"version": 1})
	code, out, errb := s.sub("verify", s.policyArgs("--sandbox", other, "--records", s.records, "--work", s.work)...)
	if code != exitRefused || out != "" || !strings.Contains(errb, "refused: template") || s.runs.calls != 0 {
		t.Fatalf("exit %d, %d runs\n%s\n%s", code, s.runs.calls, out, errb)
	}
	if recs, err := s.store().Verifications(tip); err != nil || len(recs) != 0 {
		t.Errorf("records: %+v %v", recs, err)
	}
}

// signedArgs are the arguments of an integrate under the policy that signs
// the change of the review as a whole.
func (s *policyScene) signedArgs(r reviewOut, extra ...string) []string {
	return s.policyArgs(append([]string{"--target", acceptedTopic, "--tip", r.tip, "--digest", r.digest,
		"--accept-change", "--records", s.records}, extra...)...)
}

// countIntegrate makes the world count the calls of the integration.
func (s *policyScene) countIntegrate() *int {
	calls := 0
	s.integrate = func(ctx context.Context, src intake.Source, req intake.IntegrateRequest) (intake.IntakeRecord, error) {
		calls++
		return intake.Integrate(ctx, src, req)
	}
	return &calls
}

// target is where the upstream branch accepted/topic is.
func (s *policyScene) target() string { return refLines(s.refs())[acceptedTopicRef] }

func (s *policyScene) intakes() []intake.IntakeRecord {
	s.t.Helper()
	recs, err := s.store().Intakes()
	if err != nil {
		s.t.Fatal(err)
	}
	return recs
}

// unmoved fails the test when the target moved or an intake was recorded.
func (s *policyScene) unmoved(name string) {
	s.t.Helper()
	if got := s.target(); got != s.base {
		s.t.Errorf("%s: the target is at %s, want the base %s", name, got, s.base)
	}
	if n := len(s.intakes()); n != 0 {
		s.t.Errorf("%s: %d intake records", name, n)
	}
}

func TestIntegrateOrdinaryAccepts(t *testing.T) {
	s := newPolicyScene(t)
	tip := s.change(map[string]string{"docs/a.md": "a\n"})
	s.mustOK(s.verifyPolicy())
	r := s.reviewPolicy()
	out := s.mustOK(s.sub("integrate", s.signedArgs(r, "--ordinary")...))
	checkOwnLines(t, "integrate --ordinary", out)
	if want := "\nReview digest: " + r.digest + "\nForm: ordinary\nPolicy digest: " + s.digest + "\nVerification: a pass of "; !strings.Contains(out, want) {
		t.Errorf("the output lacks %q:\n%s", want, out)
	}
	if got := s.target(); got != tip {
		t.Errorf("the target is at %s, want %s", got, tip)
	}
	recs := s.intakes()
	if len(recs) != 1 || recs[0].Form != "ordinary" || recs[0].PolicyDigest != s.digest || recs[0].Verification.PolicyDigest != s.digest || len(recs[0].SignedPaths) != 0 {
		t.Fatalf("records %+v", recs)
	}

	// Again: the lead branch is at the target.
	code, out, errb := s.sub("integrate", s.signedArgs(r, "--ordinary")...)
	want := "ataniq-intake integrate: nothing to integrate: the lead branch lead/feature is at the upstream branch accepted/topic already. Nothing was moved.\n"
	if code != exitRefused || out != "" || errb != want {
		t.Errorf("a second time: exit %d\n%s\n%s", code, out, errb)
	}
}

func TestIntegrateOrdinaryNeedsTheChangeSignOff(t *testing.T) {
	s := newPolicyScene(t)
	s.change(map[string]string{"docs/a.md": "a\n"})
	s.mustOK(s.verifyPolicy())
	r := s.reviewPolicy()
	code, out, errb := s.sub("integrate", s.policyArgs("--ordinary", "--target", acceptedTopic, "--tip", r.tip, "--digest", r.digest, "--records", s.records)...)
	if code != exitRefused || out != "" || !strings.Contains(errb, "add --accept-change\n") {
		t.Errorf("exit %d\n%s\n%s", code, out, errb)
	}
	s.unmoved("no --accept-change")
}

// TestReviewPolicyNamesAnotherPass: under a policy the line of a pass that was
// made without it says so, and the refused integration says which verify it
// needs. The same review without a policy has no such words.
func TestReviewPolicyNamesAnotherPass(t *testing.T) {
	s := newPolicyScene(t)
	s.change(map[string]string{"docs/a.md": "a\n"})
	s.mustOK(s.sub("verify", "--gate", "build=make build", "--gate", "test=make test", "--role", testRole, "--branch", "feature",
		"--sandbox", s.template, "--records", s.records, "--work", s.work))
	const words = ", not made under this policy"
	passes := func(text string) (lines []string) {
		for _, l := range strings.Split(text, "\n") {
			if strings.HasPrefix(l, "  pass of ") {
				lines = append(lines, l)
			}
		}
		return lines
	}
	r := s.reviewPolicy("--records", s.records)
	if got := passes(r.text); len(got) != 1 || !strings.HasSuffix(got[0], words+", the newest, which decides only when no check failed") {
		t.Errorf("a pass without the policy: %q", got)
	}
	code, out, errb := s.sub("integrate", s.signedArgs(r)...)
	if code != exitRefused || out != "" || !strings.HasSuffix(errb, "An intake under a policy needs a verify with the same --policy.\n") {
		t.Errorf("integrate: exit %d\n%s\n%s", code, out, errb)
	}
	plain := s.review(testRole, "feature", acceptedTopic, "--records", s.records)
	if got := passes(plain.text); len(got) != 1 || strings.Contains(plain.text, words) {
		t.Errorf("a review without a policy:\n%s", plain.text)
	}
	s.mustOK(s.verifyPolicy())
	r = s.reviewPolicy("--records", s.records)
	if got := passes(r.text); len(got) != 2 || strings.Contains(got[0], words) || !strings.HasSuffix(got[1], words) {
		t.Errorf("a pass under the policy, then the older one: %q", got)
	}
}

// TestIntegrateOrdinaryNeedsOwner: a verdict that is not ordinary refuses the
// ordinary form before the integration is called. The table covers the
// reasons flagged, binary, too-large (by each of its four bounds) and
// no-pass. It does not cover target, which both forms refuse earlier
// (TestIntegratePolicyRefusesTargets), nor gates, which a pass made by
// verify --policy cannot give.
func TestIntegrateOrdinaryNeedsOwner(t *testing.T) {
	small := func(key string, v int) func(*policyScene) {
		return func(s *policyScene) {
			bounds := s.policy["small"].(map[string]any)
			bounds[key] = v
			s.path, s.digest = s.writePolicy(s.policy)
		}
	}
	for name, c := range map[string]struct {
		setup  func(*policyScene) // before the change is fetched
		files  map[string]string
		verify []string // the flags of the verify; nil for one under the policy
		noPass bool     // no verify at all
		want   string
	}{
		"a path off the list": {files: map[string]string{"src/a.go": "package a\n"}, want: "flagged 1"},
		"an executable file": {
			setup: func(s *policyScene) {
				s.write(testRole, map[string]string{"docs/run.md": "run\n"})
				if err := os.Chmod(filepath.Join(s.tree(testRole), "docs", "run.md"), 0o700); err != nil {
					s.t.Fatal(err)
				}
			},
			want: "flagged 1",
		},
		"a binary file": {files: map[string]string{"docs/a.md": "a\x00b\n"}, want: "binary 1"},
		"too many commits": {
			setup: func(s *policyScene) {
				small("max_commits", 1)(s)
				s.write(testRole, map[string]string{"docs/first.md": "first\n"})
				s.commit(testRole, "a first commit")
			},
			files: map[string]string{"docs/a.md": "a\n"}, want: "too-large 1",
		},
		"too many paths": {
			setup: small("max_paths", 1), files: map[string]string{"docs/a.md": "a\n", "docs/b.md": "b\n"}, want: "too-large 1",
		},
		"too large a file":  {setup: small("max_file_bytes", 10), files: map[string]string{"docs/a.md": "eleven byte\n"}, want: "too-large 1"},
		"too large a patch": {setup: small("max_patch_bytes", 50), files: map[string]string{"docs/a.md": "a\n"}, want: "too-large 1"},
		"two reasons": {
			setup: small("max_patch_bytes", 50), files: map[string]string{"src/a.go": "package a\n"}, want: "flagged 1, too-large 1",
		},
		"no pass": {files: map[string]string{"docs/a.md": "a\n"}, noPass: true, want: "no-pass 1"},
		"a pass with the same gates and no policy": {
			files: map[string]string{"docs/a.md": "a\n"}, verify: []string{"--gate", "build=make build", "--gate", "test=make test"}, want: "no-pass 1",
		},
	} {
		s := newPolicyScene(t)
		calls := s.countIntegrate()
		if c.setup != nil {
			c.setup(s)
		}
		s.change(c.files)
		switch {
		case c.noPass:
		case c.verify != nil:
			s.mustOK(s.sub("verify", append(c.verify, "--role", testRole, "--branch", "feature", "--sandbox", s.template, "--records", s.records, "--work", s.work)...))
		default:
			s.mustOK(s.verifyPolicy())
		}
		r := s.reviewPolicy("--records", s.records)
		if !strings.HasSuffix(r.text, s.verdictLines("needs-owner: "+c.want)) {
			t.Errorf("%s: the review's verdict is not %q:\n%s", name, c.want, r.text)
		}
		code, out, errb := s.sub("integrate", s.signedArgs(r, "--ordinary")...)
		if code != exitRefused || out != "" || errb != "ataniq-intake integrate: refused: needs-owner: "+c.want+"; nothing was moved\n" {
			t.Errorf("%s: exit %d\n%s\n%s", name, code, out, errb)
		}
		if *calls != 0 {
			t.Errorf("%s: the integration was called", name)
		}
		s.unmoved(name)
	}
}

// TestIntegrateOrdinaryRefusesAMovedReview: a digest of a review made without
// the policy, a lead branch that moved after the review and a target that
// moved off its line are refused before the integration is called.
func TestIntegrateOrdinaryRefusesAMovedReview(t *testing.T) {
	s := newPolicyScene(t)
	calls := s.countIntegrate()
	s.change(map[string]string{"docs/a.md": "a\n"})
	s.mustOK(s.verifyPolicy())
	r := s.reviewPolicy()
	refused := func(name string, r reviewOut) {
		t.Helper()
		code, out, errb := s.sub("integrate", s.signedArgs(r, "--ordinary")...)
		if code != exitRefused || out != "" || !strings.Contains(errb, "a branch moved after the sign-off") || !strings.Contains(errb, "review' again and sign off the new review") {
			t.Errorf("%s: exit %d\n%s\n%s", name, code, out, errb)
		}
		if *calls != 0 {
			t.Errorf("%s: the integration was called", name)
		}
	}
	refused("a review without the policy", s.review(testRole, "feature", acceptedTopic))
	s.unmoved("a review without the policy")

	s.change(map[string]string{"docs/b.md": "b\n"})
	s.mustOK(s.verifyPolicy())
	refused("the lead branch moved", r)
	s.unmoved("the lead branch moved")

	r = s.reviewPolicy()
	other := s.mirrorGit("commit-tree", "-m", "another line", s.base+"^{tree}")
	s.mirrorGit("update-ref", acceptedTopicRef, other)
	refused("the target moved", r)
	if s.target() != other || len(s.intakes()) != 0 {
		t.Errorf("the target is at %s with %d records", s.target(), len(s.intakes()))
	}
}

func TestIntegrateOrdinaryUsage(t *testing.T) {
	s := newPolicyScene(t)
	s.change(map[string]string{"docs/a.md": "a\n"})
	s.mustOK(s.verifyPolicy())
	r := s.reviewPolicy()
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"--accept-path":             {s.signedArgs(r, "--ordinary", "--accept-path", "docs/a.md"), "--accept-path does not go with --ordinary"},
		"an empty --accept-path":    {s.signedArgs(r, "--ordinary", "--accept-path", ""), "--accept-path does not go with --ordinary"},
		"--path-rule":               {s.signedArgs(r, "--ordinary", "--path-rule", "src/"), "--path-rule does not go with --policy"},
		"--path-rule, owner's form": {s.signedArgs(r, "--path-rule", "src/"), "--path-rule does not go with --policy"},
		"without --policy":          {append(s.integrateArgs(testRole, "feature", acceptedTopic, r), "--ordinary"), "--ordinary needs --policy"},
	} {
		code, out, errb := s.sub("integrate", c.args...)
		if code != exitUsage || out != "" || !strings.Contains(errb, c.want) {
			t.Errorf("%s: exit %d\n%s\n%s", name, code, out, errb)
		}
		s.unmoved(name)
	}
}

// TestIntegrateOwnerFormNeedsEachPath: the owner's form wants an argument for
// each flagged path and a pass under the policy; the size does not bind it.
func TestIntegrateOwnerFormNeedsEachPath(t *testing.T) {
	s := newPolicyScene(t)
	s.policy["small"].(map[string]any)["max_patch_bytes"] = 1
	s.path, s.digest = s.writePolicy(s.policy)
	tip := s.change(map[string]string{"src/a.go": "package a\n", "docs/a.md": "a\n"})
	s.mustOK(s.sub("verify", "--role", testRole, "--branch", "feature", "--gate", "build=make build", "--gate", "test=make test",
		"--sandbox", s.template, "--records", s.records, "--work", s.work))
	r := s.reviewPolicy()

	code, out, errb := s.sub("integrate", s.signedArgs(r, "--accept-path", "src/a.go")...)
	if code != exitRefused || out != "" || !strings.Contains(errb, "not made under the policy "+s.digest) {
		t.Errorf("a pass without the policy: exit %d\n%s\n%s", code, out, errb)
	}
	s.unmoved("a pass without the policy")

	s.mustOK(s.verifyPolicy())
	code, out, errb = s.sub("integrate", s.signedArgs(r)...)
	if code != exitRefused || out != "" || !strings.Contains(errb, "a flagged path is not accepted (exec-config): src/a.go\n      add --accept-path-sha256 "+sha256Hex("src/a.go")+"\n") {
		t.Errorf("a path not accepted: exit %d\n%s\n%s", code, out, errb)
	}
	s.unmoved("a path not accepted")

	out = s.mustOK(s.sub("integrate", s.signedArgs(r, "--accept-path", "src/a.go")...))
	checkOwnLines(t, "integrate --policy", out)
	if want := "\nForm: owner\nPolicy digest: " + s.digest + "\n"; !strings.Contains(out, want) {
		t.Errorf("the output lacks %q:\n%s", want, out)
	}
	recs := s.intakes()
	if s.target() != tip || len(recs) != 1 || recs[0].Form != "owner" || recs[0].PolicyDigest != s.digest || len(recs[0].SignedPaths) != 1 {
		t.Errorf("the target is at %s, records %+v", s.target(), recs)
	}
}

// TestIntegratePolicyRefusesTargets: a target that the policy does not allow
// is refused in both forms before the mirror or the records are opened: the
// state root of this test has no mirror and the store refuses the records
// folder.
func TestIntegratePolicyRefusesTargets(t *testing.T) {
	s := newPolicyScene(t)
	s.state = filepath.Join(s.other, "empty-state")
	if err := os.Mkdir(s.state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(s.records, 0o755); err != nil {
		t.Fatal(err)
	}
	args := func(target string, extra ...string) []string {
		return s.policyArgs(append([]string{"--target", target, "--tip", s.base, "--digest", strings.Repeat("a", 64), "--accept-change", "--records", s.records}, extra...)...)
	}
	for _, target := range []string{"develop", "master", "main", "release/1", "hotfix/1", "feature/x", "accepted", "accepted/a/b", `accepted/\u{202E}x`} {
		for _, form := range [][]string{nil, {"--ordinary"}} {
			code, out, errb := s.sub("integrate", args(target, form...)...)
			want := `ataniq-intake integrate: refused: target: the policy does not allow an intake into the upstream branch "` + target + `"; nothing was moved` + "\n"
			if code != exitRefused || out != "" || errb != want {
				t.Errorf("%s %q: exit %d\n%s\n%s", target, form, code, out, errb)
			}
		}
	}
	// An allowed target gets as far as the mirror.
	if code, _, errb := s.sub("integrate", args(acceptedTopic)...); code != exitRefused || !strings.Contains(errb, "Run 'ataniq-intake init' first.") {
		t.Errorf("an allowed target: exit %d\n%s", code, errb)
	}
}

// TestIntegrateWithoutPolicyIsUnchanged: without --policy the output and both
// record files are what they were before the forms existed.
func TestIntegrateWithoutPolicyIsUnchanged(t *testing.T) {
	r := newReady(t)
	code, out, errb := r.integrateNow()
	if code != exitOK || errb != "" {
		t.Fatalf("exit %d\n%s\n%s", code, out, errb)
	}
	rec := r.recorded()[0]
	want := "Integrated: the upstream branch moved, fast-forward only.\n" +
		"Branches (unverified lead data):\n" +
		"  upstream branch: main\n" +
		"  lead branch: lead/feature\n" +
		"Old: " + r.base + "\n" +
		"New: " + r.tip + "\n" +
		"Record: intake of 2026-02-03T04:05:06Z, 1 commits, 1 changed paths, 0 signed paths\n" +
		"Review digest: " + r.rev.digest + "\n" +
		"Verification: a pass of " + utc(rec.Verification.Started) + ", plan digest " + rec.Verification.PlanDigest + ", output sha256 " + rec.Verification.OutputSHA256 + "\n" +
		"Gates that the pass stands for (your records, shown escaped):\n" +
		"  gate check: make check\n" +
		"Your working checkout was not touched. It gets the commits with its own fetch from the mirror at " + r.mirrorPath() + ".\n"
	if out != want {
		t.Errorf("the output is\n%s\nwant\n%s", out, want)
	}
	files, err := filepath.Glob(filepath.Join(r.records, "*.json"))
	if err != nil || len(files) != 2 {
		t.Fatalf("%v, record files %q", err, files)
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), `"form"`) || strings.Contains(string(data), `"policy_digest"`) {
			t.Errorf("%s names a form or a policy:\n%s", filepath.Base(f), data)
		}
	}
}
