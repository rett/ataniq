package main

import (
	"flag"
	"fmt"

	"ataniq/internal/exchange/leadtext"
	"ataniq/internal/intake"
	"ataniq/internal/intake/execconfig"
	"ataniq/internal/intake/policy"
)

// maxShownVerifications is the most verification records that review shows
// for a tip, newest first.
const maxShownVerifications = 3

// Bounds for the commit lines of a review. Paths are never cut, so that the
// owner reads each in full before accepting it.
const (
	maxNameBytes    = 80
	maxSubjectBytes = 200
)

// ruleSet builds the execution-config set with the owner's additions.
func ruleSet(patterns []string) (execconfig.Set, error) {
	s, err := execconfig.Default().With(patterns)
	if err != nil {
		return s, usagef("--path-rule: %v", err)
	}
	return s, nil
}

// cmdReview shows what a lead branch changes and what needs a sign-off.
func (e *env) cmdReview(args []string) int {
	fs := flagSet("review")
	var c common
	c.bind(fs)
	c.bindOwner(fs)
	var (
		role, branch, target, records, policyPath string
		rules                                     listFlag
		diff                                      bool
		recordsOwner                              accountFlag
	)
	fs.StringVar(&role, "role", "", "")
	fs.StringVar(&branch, "branch", "", "")
	fs.StringVar(&target, "target", "", "")
	fs.Var(&rules, "path-rule", "")
	fs.BoolVar(&diff, "diff", false, "")
	fs.StringVar(&records, "records", "", "")
	fs.Var(&recordsOwner, "records-owner", "")
	fs.StringVar(&policyPath, "policy", "", "")
	if code, done := e.parse("review", fs, args); done {
		return code
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if err := e.check(c); err != nil {
		return e.fail("review", err)
	}
	if err := checkRole(role); err != nil {
		return e.fail("review", err)
	}
	b, err := branchArg("branch", branch)
	if err != nil {
		return e.fail("review", err)
	}
	t, err := branchArg("target", target)
	if err != nil {
		return e.fail("review", err)
	}
	set, err := ruleSet(rules)
	if err != nil {
		return e.fail("review", err)
	}
	underPolicy, err := policyForm(given, policyPath)
	if err != nil {
		return e.fail("review", err)
	}
	if underPolicy && given["path-rule"] {
		return e.fail("review", usagef("--path-rule does not go with --policy: the rules are the policy's"))
	}
	tipRef, baseRef, err := refs(role, b, t)
	if err != nil {
		return e.fail("review", err)
	}
	// The records folder is optional here: with it, review shows which
	// gates a verification of the tip stands for.
	if recordsOwner.given && records == "" {
		return e.fail("review", usagef("--records-owner needs --records DIR: it names the account that the folder belongs to"))
	}
	if records != "" {
		if err := owned("records", records, c.state); err != nil {
			return e.fail("review", err)
		}
	}
	req := intake.Request{BaseRef: baseRef, TipRef: tipRef, Rules: set}
	var pol *policy.Policy
	if underPolicy {
		if pol, err = e.projectPolicy(policyPath, c.project, role); err != nil {
			return e.fail("review", err)
		}
		req = policyRequest(pol, baseRef, tipRef)
	}
	m, err := e.mirrorOf(c)
	if err != nil {
		return e.fail("review", err)
	}
	var store *intake.Store
	if records != "" {
		if store, err = openRecords(records, recordsOwner); err != nil {
			return e.fail("review", err)
		}
		defer store.Close()
	}
	src := sourceOf(e, m)
	rev, err := intake.Inspect(e.ctx, src, req)
	if err != nil {
		return e.fail("review", err)
	}
	var (
		v      policy.Verdict
		failed intake.VerificationRecord
		found  bool
	)
	if pol != nil {
		// Without the records there is no failure to see, as there is no
		// pass.
		if store != nil {
			if _, failed, found, err = e.finalFailure(src, c.project, pol.Digest(), rev.Tip, store); err != nil {
				return e.fail("review", err)
			}
		}
		if v, err = e.policyVerdict(src, rev, pol, store, found); err != nil {
			return e.fail("review", err)
		}
	}

	// Only the newest few are held, whatever the folder has; versTotal is the
	// number of all the records of the project for the tip.
	var (
		vers      []intake.VerificationRecord
		versTotal int
	)
	if store != nil {
		if vers, versTotal, err = store.LastVerifications(c.project, rev.Tip, maxShownVerifications); err != nil {
			return e.fail("review", err)
		}
	}

	p := &printer{w: e.stdout}
	p.f("Review of a lead branch against an upstream branch")
	p.f("%s", heading("Branches"))
	p.f("%slead branch: %s/%s", indent, leadtext.Escape(role), leadtext.Escape(b))
	p.f("%supstream branch: %s", indent, leadtext.Escape(t))
	p.f("Base: %s", rev.Base)
	p.f("Tip: %s", rev.Tip)
	p.f("Digest: %s", rev.Digest())
	if len(rules) > 0 {
		p.f("Path rules added by you (give the same list to integrate):")
		for _, r := range rules {
			p.f("%s%s", indent, leadtext.Escape(r))
		}
	}
	printCommits(p, rev)
	printChanges(p, rev)
	if store != nil {
		title := verificationsHeading
		if recordsOwner.given {
			title = fmt.Sprintf(verificationsOfHeading, recordsOwner.uid)
		}
		printVerifications(p, title, vers, versTotal, pol)
	}
	printSignOff(p, rev, rules, underPolicy)
	if pol != nil {
		p.f("Policy digest: %s", pol.Digest())
		if found {
			p.f("Failed check: commit %s at %s; final for this tree under this policy", failed.Tip, utc(failed.Started))
		}
		p.f("Verdict: %s", verdictText(v))
	}
	if diff {
		p.f("%s", heading("Patch of the change"))
		p.f("The first line below is the command's own. The rest is the patch.")
	}
	if p.err != nil {
		return exitFailed
	}
	if diff {
		if err := intake.Diff(e.ctx, src, rev, e.stdout, intake.Limits{}); err != nil {
			return e.fail("review", err)
		}
	}
	return exitOK
}

// printCommits prints the commits of the review.
func printCommits(p *printer, rev *intake.Review) {
	p.f("%s", heading("Commits, newest first"))
	for _, c := range rev.Commits {
		p.f("%s%s  %s  %s <%s>  %s", indent, c.ID, utc(c.AuthorTime),
			capLine(c.AuthorName, maxNameBytes), capLine(c.AuthorEmail, maxNameBytes),
			capLine(c.Subject, maxSubjectBytes))
	}
	if len(rev.Commits) == 0 {
		p.f("%s(none)", indent)
	}
}

// printChanges prints the changed paths with their status and modes.
func printChanges(p *printer, rev *intake.Review) {
	p.f("%s", heading("Changed paths: status, old mode, new mode, path"))
	for _, ch := range rev.Changes {
		p.f("%s%c  %06o  %06o  %s", indent, ch.Status, ch.OldMode, ch.NewMode, leadtext.Escape(ch.Path))
	}
	if len(rev.Changes) == 0 {
		p.f("%s(none)", indent)
	}
}

// printVerifications prints the verification records of the tip, newest
// first, with the gates that each stands for. vers are the newest records,
// oldest first, and total the number of all the records of the tip, so the
// others are counted and not held. title is the heading, which says
// whose records they are. The newest record decides
// whether integrate accepts the tip. It is printed before the sign-off, so
// that the owner sees which gates a pass stands for. Under a policy, pol, a
// pass that was not made under it does not count, and its line says so. There
// the newest record decides only when no check failed on the files of the tip,
// which the line of the verdict's section says.
func printVerifications(p *printer, title string, vers []intake.VerificationRecord, total int, pol *policy.Policy) {
	if total == 0 {
		p.f("Verification: no verification recorded for this tip")
		return
	}
	p.f("%s", title)
	shown := 0
	for i := len(vers) - 1; i >= 0 && shown < maxShownVerifications; i-- {
		v := vers[i]
		shown++
		note := ""
		if pol != nil && v.Passed && v.PolicyDigest != pol.Digest() {
			note = ", not made under this policy"
		}
		if i == len(vers)-1 {
			note += ", the newest, which decides"
			if pol != nil {
				note += " only when no check failed"
			}
		}
		p.f("%s%s of %s, plan digest %s%s", indent, verdict(v), utc(v.Started), v.PlanDigest, note)
		printGates(p, indent+indent, v.Gates)
	}
	if n := total - shown; n > 0 {
		p.f("%d earlier records are not shown.", n)
	}
}

// verificationsHeading is the heading of the verification records of a tip.
const verificationsHeading = "Verification of this tip (your records, shown escaped):"

// verificationsOfHeading is verificationsHeading for the records of another
// account.
const verificationsOfHeading = "Verification of this tip (records of the account %d, shown escaped):"

// verdict says how a verification record ended. Only a clean pass allows an
// integration.
func verdict(v intake.VerificationRecord) string {
	switch {
	case v.Passed && v.Exit == 0 && v.Stopped == "" && !v.OutputCut:
		return "pass"
	case v.Passed:
		return "not a clean pass"
	}
	return "fail"
}

// printSignOff prints the section of paths that need their own sign-off, and
// what integrate must be given for this very review.
func printSignOff(p *printer, rev *intake.Review, rules []string, underPolicy bool) {
	paths := signPaths(rev)
	p.f("%s", heading("Needs your sign-off"))
	for _, sp := range paths {
		// Every blank of the path is shown as \x20, so that a path cannot end
		// in blanks that nobody sees, and a row of a long path that the
		// terminal wraps cannot look like a line of the command.
		p.f("%spath: %s", indent, leadtext.EscapeName(sp.path))
		for _, f := range sp.flags {
			p.f("%s%s%s: %s", indent, indent, f.Kind, safeText(f.Reason))
		}
		p.f("%s%sto accept it, add: %s", indent, indent, acceptArg(sp.path))
	}
	if len(paths) == 0 {
		p.f("%s(none)", indent)
	}
	p.f("To sign off the change as a whole, add: --accept-change")
	p.f("To integrate, give integrate this tip and this digest: --tip %s --digest %s", rev.Tip, rev.Digest())
	if len(rules) > 0 {
		p.f("Give integrate the same --path-rule list.")
	}
	if underPolicy {
		p.f("Give integrate the same --policy.")
	}
}

// signPath is one flagged path with all its flags.
type signPath struct {
	path  string
	flags []intake.Flag
}

// signPaths groups the flags of a review by path, in the order of the review.
func signPaths(rev *intake.Review) []signPath {
	var out []signPath
	for _, f := range rev.Flagged {
		if n := len(out); n > 0 && out[n-1].path == f.Path {
			out[n-1].flags = append(out[n-1].flags, f)
			continue
		}
		out = append(out, signPath{path: f.Path, flags: []intake.Flag{f}})
	}
	return out
}

// acceptArg returns the exact argument to paste for a flagged path. It holds
// only bytes that this command made: the flag and the digest of the path. The
// path itself stands on a line of its own above it, for the owner to read, and
// is not in this line on purpose.
func acceptArg(path string) string {
	return "--accept-path-sha256 " + pathDigest(path)
}
