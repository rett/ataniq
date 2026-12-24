//go:build linux

package main

import (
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
	if strings.Contains(plain.text, "Policy digest") || strings.Contains(plain.text, "Verdict") {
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
		!strings.Contains(r.text, "  path: src/a.go\n    exec-config: not on the project's ordinary list\n    to accept it, add: --accept-path 'src/a.go'\n") {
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
	s.change(map[string]string{"docs/a.md": "a\n"})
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
	for sub, args := range map[string][]string{
		"review": {"--target", acceptedTopic, "--records", s.records},
		"verify": {"--sandbox", s.template, "--records", s.records, "--work", s.work},
	} {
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
				t.Errorf("%s, %s: exit %d\n%s\n%s", sub, name, code, out, errb)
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
