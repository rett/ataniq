package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"slices"

	"ataniq/internal/exchange/gitenv"
	"ataniq/internal/exchange/leadtext"
	"ataniq/internal/intake"
	"ataniq/internal/intake/policy"
)

// digestLen is the length of a review digest: a hex SHA-256.
const digestLen = 64

// cmdIntegrate moves the upstream branch to a reviewed, verified lead tip.
// It has three forms: without a policy; under one, the owner's form; and with
// --ordinary the ordinary form, which takes only a change that the policy's
// verdict calls ordinary.
func (e *env) cmdIntegrate(args []string) int {
	fs := flagSet("integrate")
	var c common
	c.bind(fs)
	var (
		role, branch, target, tip, digest, records, policyPath, verifications string
		acceptChange, ordinary                                                bool
		acceptPaths, acceptDigests, rules                                     listFlag
		verificationsOwner                                                    accountFlag
	)
	fs.StringVar(&role, "role", "", "")
	fs.StringVar(&branch, "branch", "", "")
	fs.StringVar(&target, "target", "", "")
	fs.StringVar(&tip, "tip", "", "")
	fs.StringVar(&digest, "digest", "", "")
	fs.BoolVar(&acceptChange, "accept-change", false, "")
	fs.Var(&acceptPaths, "accept-path", "")
	fs.Var(&acceptDigests, "accept-path-sha256", "")
	fs.Var(&rules, "path-rule", "")
	fs.StringVar(&records, "records", "", "")
	fs.StringVar(&verifications, "verifications", "", "")
	fs.Var(&verificationsOwner, "verifications-owner", "")
	fs.StringVar(&policyPath, "policy", "", "")
	fs.BoolVar(&ordinary, "ordinary", false, "")
	if code, done := e.parse("integrate", fs, args); done {
		return code
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if err := e.check(c); err != nil {
		return e.fail("integrate", err)
	}
	if err := checkRole(role); err != nil {
		return e.fail("integrate", err)
	}
	b, err := branchArg("branch", branch)
	if err != nil {
		return e.fail("integrate", err)
	}
	t, err := branchArg("target", target)
	if err != nil {
		return e.fail("integrate", err)
	}
	underPolicy, err := policyForm(given, policyPath)
	if err != nil {
		return e.fail("integrate", err)
	}
	switch {
	case given["ordinary"] && !underPolicy:
		return e.fail("integrate", usagef("--ordinary needs --policy FILE: the policy says what is ordinary"))
	case underPolicy && given["path-rule"]:
		return e.fail("integrate", usagef("--path-rule does not go with --policy: the rules are the policy's"))
	case ordinary && given["accept-path"]:
		return e.fail("integrate", usagef("--accept-path does not go with --ordinary: an ordinary change has no path to accept"))
	case ordinary && given["accept-path-sha256"]:
		return e.fail("integrate", usagef("--accept-path-sha256 does not go with --ordinary: an ordinary change has no path to accept"))
	case given["verifications"] != verificationsOwner.given:
		return e.fail("integrate", usagef("--verifications DIR and --verifications-owner UID go together: the records folder of the account that checks, and its number"))
	}
	if err := need("tip", tip, "digest", digest, "records", records); err != nil {
		return e.fail("integrate", err)
	}
	if !gitenv.IsObjectID(tip) {
		return e.fail("integrate", usagef("--tip must be the full commit id that review printed"))
	}
	if !isDigest(digest) {
		return e.fail("integrate", usagef("--digest must be the review digest that review printed"))
	}
	var paths []string
	for _, a := range acceptPaths {
		p, err := leadtext.Unescape(a)
		if err != nil {
			// The value is not repeated: it is text that was typed, and the
			// line of a usage error is not one to copy from.
			return e.fail("integrate", usagef("--accept-path: a value is not an escaped path (a backslash must start \\\\, \\n, \\r, \\t, \\xNN or \\u{HEX})"))
		}
		paths = append(paths, p)
	}
	for _, d := range acceptDigests {
		if !isDigest(d) {
			return e.fail("integrate", usagef("--accept-path-sha256: a value is not 64 lower-case hex digits, the digest that review printed"))
		}
	}
	set, err := ruleSet(rules)
	if err != nil {
		return e.fail("integrate", err)
	}
	tipRef, baseRef, err := refs(role, b, t)
	if err != nil {
		return e.fail("integrate", err)
	}
	if err := owned("records", records, c.state); err != nil {
		return e.fail("integrate", err)
	}
	if verificationsOwner.given {
		if err := owned("verifications", verifications, c.state); err != nil {
			return e.fail("integrate", err)
		}
		if err := different("verifications", verifications, "records", records); err != nil {
			return e.fail("integrate", err)
		}
	}
	req := intake.IntegrateRequest{
		Project: c.project,
		Review:  intake.Request{BaseRef: baseRef, TipRef: tipRef, Rules: set},
		SignOff: intake.SignOff{Tip: tip, Digest: digest, Change: acceptChange, Paths: paths},
		Now:     e.deps.Now,
	}
	var pol *policy.Policy
	if underPolicy {
		if pol, err = e.projectPolicy(policyPath, c.project, role); err != nil {
			return e.fail("integrate", err)
		}
		if !pol.TargetAllowed(baseRef) {
			return e.fail("integrate", refusalf("refused: target: the policy does not allow an intake into the upstream branch %s; nothing was moved", quote(t)))
		}
		req.Review = policyRequest(pol, baseRef, tipRef)
		req.Form, req.PolicyDigest, req.PlanDigest = intake.FormOwner, pol.Digest(), pol.PlanDigest()
		if ordinary {
			req.Form = intake.FormOrdinary
		}
	}
	m, err := e.mirrorOf(c)
	if err != nil {
		return e.fail("integrate", err)
	}
	store, err := intake.OpenStore(records)
	if err != nil {
		return e.fail("integrate", err)
	}
	defer store.Close()
	req.Store = store
	gates := gatesHeading
	if verificationsOwner.given {
		checks, err := openRecords(verifications, verificationsOwner)
		if err != nil {
			return e.fail("integrate", fmt.Errorf("--verifications: %w", err))
		}
		defer checks.Close()
		req.Verifications = checks
		gates = fmt.Sprintf(gatesOfHeading, verificationsOwner.uid)
	}

	src := sourceOf(e, m)
	var rec intake.IntakeRecord
	switch {
	case req.Form == intake.FormOrdinary:
		err = e.requireOrdinary(src, req, pol)
	case len(acceptDigests) > 0:
		req.SignOff.Paths, err = e.pathsOfDigests(src, req, acceptDigests)
	}
	if err == nil {
		rec, err = e.deps.integrate(e.ctx, src, req)
	}
	var (
		sg *intake.SignOffError
		re *intake.RecordError
	)
	switch {
	case err == nil:
		e.printIntegrated(rec, role, b, t, m.Path(), gates)
		return exitOK
	case errors.As(err, &re):
		// The branch moved and the record is missing. The owner must know.
		e.printIntegrated(re.Record, role, b, t, m.Path(), gates)
		fmt.Fprintf(e.stderr, "%s integrate: the upstream branch moved, but its intake record was not written. Keep this output: it is the record.\n", program)
		return e.fail("integrate", err)
	case errors.Is(err, intake.ErrCheckFailed):
		// The owner's form: the library refused, and the command says it in
		// its own words, as the ordinary form does.
		var cf *checkFailedError
		if !errors.As(err, &cf) {
			err = e.integrateCheckFailed(src, req)
		}
		return e.fail("integrate", err)
	case errors.Is(err, intake.ErrNotVerified) && req.Verifications != nil:
		// Not the error itself: its hint sends the caller to verify, and a
		// pass in the caller's own records does not count here.
		return e.fail("integrate", refusalf("%v; with --verifications only a pass in the records of the account that --verifications-owner names counts", err))
	case errors.As(err, &sg):
		e.printSignOffError(sg)
		return exitRefused
	case errors.Is(err, intake.ErrNothingToIntegrate):
		fmt.Fprintf(e.stderr, "%s integrate: nothing to integrate: the lead branch %s/%s is at the upstream branch %s already. Nothing was moved.\n",
			program, leadtext.Escape(role), leadtext.Escape(b), leadtext.Escape(t))
		return exitRefused
	case errors.Is(err, intake.ErrOutcomeUnknown):
		fmt.Fprintf(e.stderr, "%s integrate: the update of the upstream branch %s ended unclearly, and the branch could not be read afterwards. It may have moved, and no intake record was written. Look at the upstream branch with '%s branches' before you try again.\n",
			program, leadtext.Escape(t), program)
		fmt.Fprintf(e.stderr, "The error was: %s\n", safeText(err.Error()))
		return exitFailed
	case rec.Tip != "" && (errors.Is(err, intake.ErrRecovered) || errors.Is(err, intake.ErrNotSynced)):
		// The branch moved and the record is written: a success with a
		// warning.
		e.printIntegrated(rec, role, b, t, m.Path(), gates)
		e.warnRecorded(err)
		return exitOK
	}
	return e.fail("integrate", err)
}

// requireOrdinary reviews the change as intake.Integrate will, and returns
// nil only when that review is the one that was signed and the policy's
// verdict on it is ordinary. Integrate then reviews again and holds the same
// tip and digest, so what it moves is what was judged here. A review of
// another tip or digest is intake.ErrMoved and never goes on to Integrate,
// and neither does a lead branch that is at the target already.
func (e *env) requireOrdinary(src intake.Source, req intake.IntegrateRequest, pol *policy.Policy) error {
	rev, err := e.signedReview(src, req)
	switch {
	case err != nil:
		return err
	case rev.Base == rev.Tip:
		return intake.ErrNothingToIntegrate
	}
	// A failed check that is final is refused as that, before the verdict:
	// "needs-owner: no-pass" would send the reader to the owner's form, which
	// refuses it too.
	if _, failed, found, err := e.finalFailure(src, req.Project, req.PolicyDigest, rev.Tip, checkStores(req)...); err != nil {
		return err
	} else if found {
		return checkFailed(failed, "nothing was moved")
	}
	v, err := e.policyVerdict(src, rev, pol, checkStores(req)[0], false)
	if err != nil {
		return err
	}
	if !v.Ordinary {
		return refusalf("refused: %s; nothing was moved", verdictText(v))
	}
	return nil
}

// signedReview makes the review that intake.Integrate will make, and returns
// it only when it is the one that was signed: the tip and the digest are the
// typed ones. A review of another tip or digest is intake.ErrMoved. A lead
// branch that is at the target already is returned as it is, with nothing to
// sign: its caller decides what that means.
func (e *env) signedReview(src intake.Source, req intake.IntegrateRequest) (*intake.Review, error) {
	rev, err := intake.Inspect(e.ctx, src, req.Review)
	var nff *intake.NotFastForwardError
	switch {
	case errors.As(err, &nff):
		return nil, fmt.Errorf("%w: the sign-off is for tip %s: %w; nothing was moved", intake.ErrMoved, req.SignOff.Tip, err)
	case err != nil:
		return nil, err
	case rev.Base == rev.Tip:
		return rev, nil
	case rev.Tip != req.SignOff.Tip:
		return nil, fmt.Errorf("%w: the sign-off is for tip %s and the lead branch is now at %s; nothing was moved", intake.ErrMoved, req.SignOff.Tip, rev.Tip)
	case rev.Digest() != req.SignOff.Digest:
		// The tip is the signed one, so the branch did not move: the review
		// differs because the path rules or the policy are not those of the
		// review that was signed.
		return nil, fmt.Errorf("%w: the sign-off is for review %s and the review of the same tip is now %s: the review differs although the tip is the same, because the upstream branch moved, or the --path-rule list or the --policy is not the one that review was given; nothing was moved",
			intake.ErrMoved, req.SignOff.Digest, rev.Digest())
	}
	return rev, nil
}

// pathsOfDigests returns the paths to sign off: the paths that were typed,
// then the flagged paths of the signed review that the digests name, each
// once. The digests are looked up in the review that was signed, so it is made
// here, from the request that Integrate gets. A digest that is no flagged
// path's is refused, and it is named without a path: there is none to name.
// Integrate reviews again and checks the sign-off itself.
func (e *env) pathsOfDigests(src intake.Source, req intake.IntegrateRequest, digests []string) ([]string, error) {
	rev, err := e.signedReview(src, req)
	if err != nil {
		return nil, err
	}
	if rev.Base == rev.Tip {
		// Integrate says that there is nothing to integrate.
		return req.SignOff.Paths, nil
	}
	byDigest := make(map[string]string, len(rev.Flagged))
	for _, f := range rev.Flagged {
		byDigest[pathDigest(f.Path)] = f.Path
	}
	paths := slices.Clone(req.SignOff.Paths)
	for _, d := range digests {
		p, ok := byDigest[d]
		if !ok {
			return nil, refusalf("refused: no flagged path of this review has the digest %s; nothing was moved", d)
		}
		if !slices.Contains(paths, p) {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// pathDigest is the digest that names a flagged path to integrate: the
// SHA-256 of the raw bytes of the path, as 64 lower-case hex digits. It names
// the path and not the change: --digest binds the sign-off to the change.
func pathDigest(path string) string {
	sum := sha256.Sum256([]byte(path))
	return hex.EncodeToString(sum[:])
}

// warnRecorded says on standard error what is doubtful about a write that
// succeeded: an update that ended unclearly, or a records folder that could
// not be synced. The texts are the command's own.
func (e *env) warnRecorded(err error) {
	if errors.Is(err, intake.ErrRecovered) {
		fmt.Fprintf(e.stderr, "%s integrate: warning: the update of the upstream branch ended unclearly. The branch is at the new tip and the intake is recorded, as printed above. It cannot be told whether this call or another writer moved it.\n", program)
	}
	if errors.Is(err, intake.ErrNotSynced) {
		fmt.Fprintf(e.stderr, "%s: warning: the record was written, but the records folder could not be synced to disk. The record is there, and it may not survive a crash of the machine. Do not repeat the command.\n", program)
	}
}

// isDigest reports whether s is a hex SHA-256 in lower case.
func isDigest(s string) bool {
	if len(s) != digestLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

// printSignOffError says everything that is wrong with a sign-off, with the
// exact arguments to add; a path that was accepted and is not flagged is named
// without one. A path is shown with every blank as \x20, as review shows it.
func (e *env) printSignOffError(sg *intake.SignOffError) {
	w := e.stderr
	fmt.Fprintf(w, "%s integrate: refused: the sign-off is incomplete. Nothing was moved.\n", program)
	if sg.TipMismatch {
		fmt.Fprintf(w, "%s- the tip is not the tip of this review: use the --tip that review printed\n", indent)
	}
	if sg.DigestMismatch {
		fmt.Fprintf(w, "%s- the digest is not the digest of this review: use the --digest that review printed\n", indent)
	}
	if sg.ChangeMissing {
		fmt.Fprintf(w, "%s- the change as a whole is not accepted: add --accept-change\n", indent)
	}
	seen := map[string]bool{}
	for _, f := range sg.Missing {
		if seen[f.Path] {
			continue
		}
		seen[f.Path] = true
		// The path ends its own line, and the argument to paste is on the
		// next, with no lead text on it.
		fmt.Fprintf(w, "%s- a flagged path is not accepted (%s): %s\n", indent, f.Kind, leadtext.EscapeName(f.Path))
		fmt.Fprintf(w, "%s%s%sadd %s\n", indent, indent, indent, acceptArg(f.Path))
	}
	for _, p := range sg.Unknown {
		// Only a path that was typed gets here. It has no argument to copy:
		// take it out of the arguments.
		fmt.Fprintf(w, "%s- a path that was accepted is not flagged in this review: %s\n", indent, leadtext.EscapeName(p))
	}
	fmt.Fprintf(w, "Paths above are %s, shown escaped.\n", leadtext.Label)
}

// printIntegrated prints what an integration did. gates is the heading of the
// gates, which says whose records the pass is in.
func (e *env) printIntegrated(rec intake.IntakeRecord, role, branch, target, mirrorPath, gates string) {
	p := &printer{w: e.stdout}
	p.f("Integrated: the upstream branch moved, fast-forward only.")
	p.f("%s", heading("Branches"))
	p.f("%supstream branch: %s", indent, leadtext.Escape(target))
	p.f("%slead branch: %s/%s", indent, leadtext.Escape(role), leadtext.Escape(branch))
	p.f("Old: %s", rec.Base)
	p.f("New: %s", rec.Tip)
	p.f("Record: intake of %s, %d commits, %d changed paths, %d signed paths", utc(rec.Time), rec.Commits, rec.Paths, len(rec.SignedPaths))
	p.f("Review digest: %s", rec.ReviewDigest)
	if rec.Form != "" {
		p.f("Form: %s", rec.Form)
		p.f("Policy digest: %s", rec.PolicyDigest)
	}
	p.f("Verification: a pass of %s, plan digest %s, output sha256 %s", utc(rec.Verification.Started), rec.Verification.PlanDigest, rec.Verification.OutputSHA256)
	p.f("%s", gates)
	printGates(p, indent, rec.Verification.Gates)
	if len(rec.SignedPaths) > 0 {
		p.f("%s", heading("Signed paths"))
		for _, sp := range rec.SignedPaths {
			p.f("%s%s", indent, leadtext.Escape(sp))
		}
	}
	p.f("Your working checkout was not touched. It gets the commits with its own fetch from the mirror at %s.", safeText(mirrorPath))
}
