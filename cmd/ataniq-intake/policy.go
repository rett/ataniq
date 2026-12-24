package main

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"ataniq/internal/intake"
	"ataniq/internal/intake/policy"
)

// projectPolicy loads the policy at path and checks that it is for the
// project and the role of the command. Every subcommand that works under the
// policy of a project loads it here.
func (e *env) projectPolicy(path, project, role string) (*policy.Policy, error) {
	pol, err := e.deps.loadPolicy(path)
	if err != nil {
		return nil, refusalf("refused: policy: %s", strings.TrimPrefix(err.Error(), "policy: "))
	}
	if pol.Project() != project || pol.Role() != role {
		return nil, refusalf("refused: policy: it is for the project %s and the role %s, not for this command",
			quote(pol.Project()), quote(pol.Role()))
	}
	return pol, nil
}

// policyForm reports whether --policy was given, which selects the form of
// review, verify and integrate under a policy. The flag selects it by being
// given, never by its value: an empty path is a usage error, so that a script
// whose variable is empty does not run the form without a policy.
func policyForm(given map[string]bool, path string) (bool, error) {
	if given["policy"] && path == "" {
		return false, usagef("--policy: the path of the policy is empty")
	}
	return given["policy"], nil
}

// policyRequest is the review request under a policy: the policy's rules and
// ordinary list, named by its digest, and the strict review.
func policyRequest(pol *policy.Policy, baseRef, tipRef string) intake.Request {
	return intake.Request{BaseRef: baseRef, TipRef: tipRef, Rules: pol.OwnerFirst(),
		Ordinary: pol.Ordinary(), OrdinaryID: pol.Digest(), Strict: true}
}

// policyVerdict is the policy's verdict on a review made under it. store may
// be nil: there is then no pass to see. A pass counts only when it is the
// newest one of the tip and was made under this policy, as intake.Integrate
// wants it.
func (e *env) policyVerdict(src intake.Source, rev *intake.Review, pol *policy.Policy, store *intake.Store) (policy.Verdict, error) {
	in := policy.VerdictInput{
		Flags: map[intake.FlagKind]int{}, Commits: len(rev.Commits), Paths: len(rev.Changes), TargetRef: rev.BaseRef,
	}
	for _, f := range rev.Flagged {
		in.Flags[f.Kind]++
	}
	sum, sumErr := intake.Summarize(e.ctx, src, rev, intake.Limits{})
	diffErr := intake.Diff(e.ctx, src, rev, io.Discard, intake.Limits{MaxDiffBytes: pol.Small().MaxPatchBytes})
	if err := changeSizes(&in, sum, sumErr, diffErr); err != nil {
		return policy.Verdict{}, err
	}
	if store != nil {
		rec, err := intake.NewestVerification(store, pol.Project(), rev)
		if err != nil && !errors.Is(err, intake.ErrNotVerified) {
			return policy.Verdict{}, err
		}
		if err == nil && rec.PolicyDigest == pol.Digest() {
			in.Passed, in.PassGates = true, rec.Gates
		}
	}
	return pol.Verdict(in), nil
}

// changeSizes sets the sizes of a verdict's input from what intake.Summarize
// returned and from the error of an intake.Diff whose limit was the policy's
// bound of the patch. A limit that was reached means that the change is too
// large to measure or over that bound: the size is -1, which the verdict
// reads as over its bound. Any other error is returned.
func changeSizes(in *policy.VerdictInput, sum *intake.Summary, sumErr, diffErr error) error {
	switch {
	case sumErr == nil:
		in.Binary = len(sum.Binary)
		for _, p := range sum.Paths {
			in.LargestNewFile = max(in.LargestNewFile, p.NewSize)
		}
	case errors.Is(sumErr, intake.ErrLimit):
		in.LargestNewFile = -1
	default:
		return sumErr
	}
	switch {
	case diffErr == nil:
	case errors.Is(diffErr, intake.ErrLimit):
		in.PatchBytes = -1
	default:
		return diffErr
	}
	return nil
}

// verdictText is a verdict as the command prints it: "ordinary", or
// "needs-owner: " and each reason with its count, in the verdict's order.
func verdictText(v policy.Verdict) string {
	if v.Ordinary {
		return "ordinary"
	}
	var reasons []string
	for _, f := range v.Reasons {
		reasons = append(reasons, fmt.Sprintf("%s %d", f.Reason, f.Count))
	}
	return "needs-owner: " + joinWords(reasons)
}
