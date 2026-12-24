//go:build linux

package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"ataniq/internal/exchange/boundedexec"
	"ataniq/internal/intake"
	"ataniq/internal/intake/verify"
	"ataniq/internal/mirror"
)

// failedRun is what the fake runner returns for a run whose gate "build"
// began and failed: the marker line of the gate, and the exit status 1.
func failedRun() (boundedexec.Result, error) {
	return boundedexec.Result{Exit: 1, Stdout: []byte(verify.MarkerPrefix + "build\nbroken\n")}, &boundedexec.ExitError{Exit: 1}
}

// fails makes the fake runner fail as a gate of the policy does.
func (s *policyScene) fails() {
	s.runs.res, s.runs.err = failedRun()
}

// passes makes the fake runner pass again.
func (s *policyScene) passes() {
	s.runs.res, s.runs.err = boundedexec.Result{Stdout: []byte("fine\n")}, nil
}

// listed returns the names in a folder, one on each line.
func listed(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return strings.Join(names, "\n")
}

// amend commits the lead's work again with another message, so that the
// commit has another id and the same tree, and fetches it.
func (s *policyScene) amend() string {
	s.t.Helper()
	fixtureGit(s.t, s.git, s.tree(testRole), gitEnv(), "commit", "--quiet", "--no-gpg-sign", "--amend", "-m", "the same files, said again")
	tip := fixtureGit(s.t, s.git, s.tree(testRole), gitEnv(), "rev-parse", "HEAD")
	s.fetch(testRole)
	return tip
}

// refusedFinal checks that a verify under the policy was refused as a failed
// check that is final, and started nothing and wrote nothing.
func (s *policyScene) refusedFinal(name string, extra ...string) {
	s.t.Helper()
	calls, records := s.runs.calls, listed(s.t, s.records)
	code, out, errb := s.verifyPolicy(extra...)
	if code != exitRefused || out != "" || !strings.Contains(errb, "ataniq-intake verify: refused: check-failed-final: a check of the policy failed on commit ") ||
		!strings.Contains(errb, ", and that is final for this tree under this policy; nothing was run\n") {
		s.t.Errorf("%s: exit %d\n%s\n%s", name, code, out, errb)
	}
	if strings.Contains(errb, "Run 'ataniq-intake verify'") {
		s.t.Errorf("%s: the refusal sends the reader to verify:\n%s", name, errb)
	}
	noControl(s.t, name, errb)
	if s.runs.calls != calls {
		s.t.Errorf("%s: the runner was called %d times, want %d", name, s.runs.calls, calls)
	}
	if got := listed(s.t, s.records); got != records {
		s.t.Errorf("%s: the records folder changed:\n%s\nwas:\n%s", name, got, records)
	}
	if got := listed(s.t, s.work); got != "" {
		s.t.Errorf("%s: the work folder holds %q", name, got)
	}
}

// TestVerifyRefusesARepeatOfAFailure: under a policy a gate that failed is
// final for the tree. A second verify of the commit, and one of an amended
// commit with the same tree, are refused and start nothing; a commit with
// another tree is checked.
func TestVerifyRefusesARepeatOfAFailure(t *testing.T) {
	s := newPolicyScene(t)
	tip := s.change(map[string]string{"docs/a.md": "a\n"})
	s.fails()

	code, out, errb := s.verifyPolicy()
	if code != exitRefused || s.runs.calls != 1 {
		t.Fatalf("the first run: exit %d, %d runs\n%s\n%s", code, s.runs.calls, out, errb)
	}
	checkOwnLines(t, "verify --policy, a failure", out)
	const final = "\nOutcome: fail\nFinal: this failure is final for this tree under this policy; it is not repeated\nExit status: 1\n"
	if !strings.Contains(out, final) {
		t.Errorf("the output lacks %q:\n%s", final, out)
	}
	recs, err := s.store().Verifications(tip)
	if err != nil || len(recs) != 1 || recs[0].Tree == "" || !recs[0].FinalFailure() {
		t.Fatalf("records: %+v %v", recs, err)
	}
	s.refusedFinal("the same commit")
	_, _, errb = s.verifyPolicy()
	if want := "on commit " + tip + " (run started at " + utc(recs[0].Started) + ")"; !strings.Contains(errb, want) {
		t.Errorf("the refusal does not name the run, %q:\n%s", want, errb)
	}

	amended := s.amend()
	if amended == tip {
		t.Fatal("the amended commit is the same commit")
	}
	s.refusedFinal("an amended commit with the same tree")
	if recs, err := s.store().Verifications(amended); err != nil || len(recs) != 0 {
		t.Errorf("the amended commit has records: %+v %v", recs, err)
	}

	// Another tree is another check, and a pass is no failure.
	s.passes()
	s.change(map[string]string{"docs/b.md": "b\n"})
	out = s.mustOK(s.verifyPolicy())
	if s.runs.calls != 2 || strings.Contains(out, "Final: ") {
		t.Errorf("another tree: %d runs\n%s", s.runs.calls, out)
	}
}

// TestVerifyRepeatsAStoppedRun: a run that gave no verdict is no final
// failure: a stopped run, a run that ended before its first gate, and a pass
// whose output was cut are each run again, and a pass then integrates.
func TestVerifyRepeatsAStoppedRun(t *testing.T) {
	big := make([]byte, 5<<20)
	for name, c := range map[string]struct {
		res  boundedexec.Result
		err  error
		want string
	}{
		"a timeout":         {boundedexec.Result{Stdout: []byte(verify.MarkerPrefix + "build\n")}, boundedexec.ErrTimeout, "Stopped: timeout"},
		"an output limit":   {boundedexec.Result{Stdout: []byte(verify.MarkerPrefix + "build\n")}, boundedexec.ErrOutputLimit, "Output: cut"},
		"no gate line":      {boundedexec.Result{Exit: 1, Stdout: []byte("the launcher failed\n")}, &boundedexec.ExitError{Exit: 1}, "Exit status: 1"},
		"a pass, cut":       {boundedexec.Result{Stdout: big}, nil, "Output: cut"},
		"a failed launcher": {boundedexec.Result{Exit: -1}, errors.New("the runner failed"), "Stopped: error"},
	} {
		t.Run(strings.ReplaceAll(name, " ", "-"), func(t *testing.T) {
			s := newPolicyScene(t)
			tip := s.change(map[string]string{"docs/a.md": "a\n"})
			s.runs.res, s.runs.err = c.res, c.err
			for i := 1; i <= 2; i++ {
				code, out, errb := s.verifyPolicy()
				if code != exitRefused || !strings.Contains(out, c.want) || strings.Contains(out, "Final: ") || s.runs.calls != i {
					t.Fatalf("%s, run %d: exit %d, %d runs\n%s\n%s", name, i, code, s.runs.calls, out, errb)
				}
			}
			if recs, err := s.store().Verifications(tip); err != nil || len(recs) != 2 || recs[0].FinalFailure() || recs[1].FinalFailure() {
				t.Fatalf("records: %+v %v", recs, err)
			}
			s.passes()
			s.mustOK(s.verifyPolicy())
			r := s.reviewPolicy("--records", s.records)
			s.mustOK(s.sub("integrate", s.signedArgs(r)...))
			if got := s.target(); got != tip {
				t.Errorf("the target is at %s, want %s", got, tip)
			}
		})
	}
}

// TestVerifyExpectedCommit: --tip names the commit to check. The branch at
// it runs; the branch at another commit is "tip-moved", and nothing runs. A
// short id, an empty one and one in capitals are usage errors. The same with
// and without a policy.
func TestVerifyExpectedCommit(t *testing.T) {
	s := newPolicyScene(t)
	first := s.change(map[string]string{"docs/a.md": "a\n"})
	second := s.change(map[string]string{"docs/b.md": "b\n"})
	forms := map[string]func(extra ...string) (int, string, string){
		"under a policy": s.verifyPolicy,
		"with gates": func(extra ...string) (int, string, string) {
			return s.sub("verify", append(s.verifyArgs(testRole, "feature", "make test"), extra...)...)
		},
	}
	for form, verifyNow := range forms {
		before := listed(t, s.records)
		calls := s.runs.calls
		code, out, errb := verifyNow("--tip", first)
		want := "ataniq-intake verify: refused: tip-moved: the branch is at " + second + ", not at the commit asked for with --tip; nothing was run\n"
		if code != exitRefused || out != "" || errb != want {
			t.Errorf("%s, another commit: exit %d\n%s\n%s", form, code, out, errb)
		}
		for _, bad := range []string{first[:12], "", strings.ToUpper(second), "main"} {
			code, out, errb := verifyNow("--tip", bad)
			if code != exitUsage || out != "" || !strings.Contains(errb, "--tip must be the full commit id") {
				t.Errorf("%s, --tip %q: exit %d\n%s\n%s", form, bad, code, out, errb)
			}
		}
		if s.runs.calls != calls || listed(t, s.records) != before || listed(t, s.work) != "" {
			t.Errorf("%s: a refusal started or wrote something", form)
		}
		if code, out, errb := verifyNow("--tip", second); code != exitOK || s.runs.calls != calls+1 || !strings.Contains(out, "\nTip: "+second+"\n") {
			t.Errorf("%s, the right commit: exit %d, %d runs\n%s\n%s", form, code, s.runs.calls, out, errb)
		}
	}
}

// TestVerifyWithoutPolicyRepeatsAFailure: without --policy a failure is
// repeated as it was, and the record holds neither the policy's digest nor the
// tree nor whether a gate ran.
func TestVerifyWithoutPolicyRepeatsAFailure(t *testing.T) {
	s := newPolicyScene(t)
	tip := s.change(map[string]string{"docs/a.md": "a\n"})
	s.fails()
	for i := 1; i <= 2; i++ {
		code, out, errb := s.sub("verify", s.verifyArgs(testRole, "feature", "make test")...)
		if code != exitRefused || s.runs.calls != i || !strings.Contains(out, "\nOutcome: fail\n") || strings.Contains(out, "Final: ") {
			t.Fatalf("run %d: exit %d, %d runs\n%s\n%s", i, code, s.runs.calls, out, errb)
		}
	}
	recs, err := s.store().Verifications(tip)
	if err != nil || len(recs) != 2 {
		t.Fatalf("records: %+v %v", recs, err)
	}
	for _, r := range recs {
		if r.Tree != "" || r.PolicyDigest != "" || r.NoGateRan || r.FinalFailure() {
			t.Errorf("the record holds a key of a policy: %+v", r)
		}
	}
	files, err := os.ReadDir(s.records)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(s.records + "/" + f.Name())
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{`"tree"`, `"no_gate_ran"`, `"policy_digest"`} {
			if strings.Contains(string(data), key) {
				t.Errorf("%s holds %s:\n%s", f.Name(), key, data)
			}
		}
	}
}

// mustFail checks that a verify ended as a failed run, status 1.
func (s *policyScene) mustFail(code int, out, errb string) {
	s.t.Helper()
	if code != exitRefused || !strings.Contains(out, "\nOutcome: fail\n") {
		s.t.Fatalf("exit %d\n%s\n%s", code, out, errb)
	}
}

// putPass writes, by hand, a pass under the policy for the tip, as a run made
// after the failure would have, which verify --policy no longer makes.
func (s *policyScene) putPass(tip string) {
	s.t.Helper()
	gates := []verify.Gate{
		{Name: "build", Argv: []string{"/bin/sh", "-c", "make build"}},
		{Name: "test", Argv: []string{"/bin/sh", "-c", "make test"}},
	}
	tree, err := intake.TreeOf(context.Background(), intake.Source{Git: s.git, GitDir: s.mirrorPath()}, tip)
	if err != nil {
		s.t.Fatal(err)
	}
	tipRef, err := mirror.LeadRef(testRole, "feature")
	if err != nil {
		s.t.Fatal(err)
	}
	res := verify.Result{
		Tip: tip, TipRef: tipRef, PlanDigest: verify.PlanDigest(gates), PolicyDigest: s.digest, Tree: tree,
		Passed: true, Started: time.Now(), Duration: time.Second,
	}
	if _, err := s.store().PutVerification(testProject, res, gates); err != nil {
		s.t.Fatal(err)
	}
}

// TestReviewShowsAFinalFailure: with the records and a policy, a failed check
// that is final for the tree is a line of the review and the verdict has no
// pass, whatever the newest record says, also for a commit with the same tree.
// Without a policy there is no such line. Another tree is judged on its own.
func TestReviewShowsAFinalFailure(t *testing.T) {
	s := newPolicyScene(t)
	tip := s.change(map[string]string{"docs/a.md": "a\n"})
	s.fails()
	s.mustFail(s.verifyPolicy())
	failed, err := s.store().Verifications(tip)
	if err != nil || len(failed) != 1 {
		t.Fatalf("records: %+v %v", failed, err)
	}
	s.putPass(tip)

	line := func(commit string) string {
		return "Failed check: commit " + commit + " at " + utc(failed[0].Started) + "; final for this tree under this policy\n"
	}
	r := s.reviewPolicy("--records", s.records)
	checkOwnLines(t, "review --policy, a failed check", r.text)
	if want := "\nPolicy digest: " + s.digest + "\n" + line(tip) + "Verdict: needs-owner: no-pass 1\n"; !strings.HasSuffix(r.text, want) {
		t.Errorf("the review does not end with %q:\n%s", want, r.text)
	}
	if !strings.Contains(r.text, ", the newest, which decides only when no check failed\n") || !strings.Contains(r.text, "  pass of ") {
		t.Errorf("the newest record is not said to decide only when no check failed:\n%s", r.text)
	}
	if got := strings.Count(r.text, "Failed check: "); got != 1 {
		t.Errorf("%d lines of a failed check", got)
	}

	// An amended commit with the same tree names the commit that failed.
	amended := s.amend()
	r = s.reviewPolicy("--records", s.records)
	if !strings.Contains(r.text, "\n"+line(tip)) || !strings.HasSuffix(r.text, "Verdict: needs-owner: no-pass 1\n") || r.tip != amended {
		t.Errorf("the amended commit:\n%s", r.text)
	}

	// Without a policy, and without the records, there is nothing to say.
	plain := s.review(testRole, "feature", acceptedTopic, "--records", s.records).text
	if strings.Contains(plain, "Failed check") || strings.Contains(plain, "Verdict") || strings.Contains(plain, "only when no check failed") {
		t.Errorf("a review without a policy:\n%s", plain)
	}
	if text := s.reviewPolicy().text; strings.Contains(text, "Failed check") {
		t.Errorf("a review without records:\n%s", text)
	}

	// Another tree is another check: a pass counts.
	s.passes()
	s.change(map[string]string{"docs/b.md": "b\n"})
	s.mustOK(s.verifyPolicy())
	r = s.reviewPolicy("--records", s.records)
	if strings.Contains(r.text, "Failed check") || !strings.HasSuffix(r.text, s.verdictLines("ordinary")) {
		t.Errorf("another tree:\n%s", r.text)
	}
}

// TestIntegrateRefusesAFinalFailure: both forms refuse a tip whose tree failed
// a check under the policy, though the newest record is a pass: status 1, the
// same words, check-failed-final, and no word that sends the reader to verify.
// The target is not moved, and the ordinary form refuses before the library.
func TestIntegrateRefusesAFinalFailure(t *testing.T) {
	s := newPolicyScene(t)
	calls := s.countIntegrate()
	tip := s.change(map[string]string{"docs/a.md": "a\n"})
	s.fails()
	s.mustFail(s.verifyPolicy())
	failed, err := s.store().Verifications(tip)
	if err != nil || len(failed) != 1 {
		t.Fatalf("records: %+v %v", failed, err)
	}
	s.putPass(tip)
	r := s.reviewPolicy("--records", s.records)

	want := "ataniq-intake integrate: refused: check-failed-final: a check of the policy failed on commit " + tip + " (run started at " +
		utc(failed[0].Started) + "), and that is final for this tree under this policy; nothing was moved\n"
	for form, extra := range map[string][]string{"the owner's form": nil, "the ordinary form": {"--ordinary"}} {
		before := *calls
		code, out, errb := s.sub("integrate", s.signedArgs(r, extra...)...)
		if code != exitRefused || out != "" || !strings.HasPrefix(errb, want) {
			t.Errorf("%s: exit %d\n%s\n%s", form, code, out, errb)
		}
		if hint := strings.TrimPrefix(errb, want); !strings.Contains(hint, "has to commit a change") || strings.Contains(hint, "verify") || strings.Contains(errb, "needs-owner") {
			t.Errorf("%s: the advice is\n%s", form, errb)
		}
		noControl(t, form, errb)
		if got, wantCalls := *calls-before, map[string]int{"the owner's form": 1, "the ordinary form": 0}[form]; got != wantCalls {
			t.Errorf("%s: the integration was called %d times, want %d", form, got, wantCalls)
		}
		s.unmoved(form)
	}

	// A commit with the same tree is refused too, with the failed commit named.
	s.amend()
	r = s.reviewPolicy("--records", s.records)
	code, out, errb := s.sub("integrate", s.signedArgs(r)...)
	if code != exitRefused || out != "" || !strings.HasPrefix(errb, want) {
		t.Errorf("an amended commit: exit %d\n%s\n%s", code, out, errb)
	}
	s.unmoved("an amended commit")
}
