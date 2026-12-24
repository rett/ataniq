package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"

	"ataniq/internal/exchange/gitenv"
	"ataniq/internal/exchange/leadtext"
	"ataniq/internal/exchange/sandboxplan"
	"ataniq/internal/intake"
	"ataniq/internal/intake/verify"
	"ataniq/internal/mirror"
)

// The tail of the output of a run that verify prints.
const (
	tailLines     = 40
	tailLineBytes = 400
)

// parseGate reads one --gate argument, NAME=COMMAND. The command runs as
// /bin/sh -c COMMAND inside the verification sandbox. verify.ShellGate holds
// the rule for the two parts, as it does for the gates of a policy.
func parseGate(v string) (verify.Gate, error) {
	name, command, ok := strings.Cut(v, "=")
	if !ok {
		return verify.Gate{}, usagef("--gate: write NAME=COMMAND, where NAME is a lower-case letter or digit followed by letters, digits or dashes")
	}
	g, err := verify.ShellGate(name, command)
	if err != nil {
		return verify.Gate{}, usagef("--gate: %s", strings.TrimPrefix(err.Error(), "verify: "))
	}
	return g, nil
}

// cmdVerify runs the gates on a lead branch in the verification sandbox and
// stores the result.
func (e *env) cmdVerify(args []string) int {
	fs := flagSet("verify")
	var c common
	c.bind(fs)
	c.bindOwner(fs)
	var (
		role, branch, sandbox, records, work, policyPath, tip string
		gates                                                 listFlag
		timeout                                               time.Duration
		recordsReaders                                        bool
	)
	fs.StringVar(&role, "role", "", "")
	fs.StringVar(&branch, "branch", "", "")
	fs.Var(&gates, "gate", "")
	fs.StringVar(&sandbox, "sandbox", "", "")
	fs.StringVar(&records, "records", "", "")
	fs.BoolVar(&recordsReaders, "records-readers", false, "")
	fs.StringVar(&work, "work", "", "")
	fs.DurationVar(&timeout, "timeout", 0, "")
	fs.StringVar(&policyPath, "policy", "", "")
	fs.StringVar(&tip, "tip", "", "")
	if code, done := e.parse("verify", fs, args); done {
		return code
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if err := e.check(c); err != nil {
		return e.fail("verify", err)
	}
	if err := checkRole(role); err != nil {
		return e.fail("verify", err)
	}
	b, err := branchArg("branch", branch)
	if err != nil {
		return e.fail("verify", err)
	}
	if given["tip"] && !gitenv.IsObjectID(tip) {
		return e.fail("verify", usagef("--tip must be the full commit id of the commit to check"))
	}
	underPolicy, err := policyForm(given, policyPath)
	if err != nil {
		return e.fail("verify", err)
	}
	if underPolicy && given["gate"] {
		return e.fail("verify", usagef("--gate does not go with --policy: the gates are the policy's"))
	}
	if !underPolicy && len(gates) == 0 {
		return e.fail("verify", usagef("at least one --gate NAME=COMMAND is required"))
	}
	var plan []verify.Gate
	for _, g := range gates {
		gate, err := parseGate(g)
		if err != nil {
			return e.fail("verify", err)
		}
		plan = append(plan, gate)
	}
	if err := need("records", records, "work", work); err != nil {
		return e.fail("verify", err)
	}
	if err := positiveDuration("timeout", timeout, given["timeout"]); err != nil {
		return e.fail("verify", err)
	}
	if err := owned("records", records, c.state); err != nil {
		return e.fail("verify", err)
	}
	if err := owned("work", work, c.state); err != nil {
		return e.fail("verify", err)
	}
	if err := separate("records", records, "work", work); err != nil {
		return e.fail("verify", err)
	}
	var (
		planner      sandboxplan.Planner
		policyDigest string
	)
	if underPolicy {
		pol, err := e.projectPolicy(policyPath, c.project, role)
		if err != nil {
			return e.fail("verify", err)
		}
		if planner, err = e.policyPlanner(sandbox, c.state, pol); err != nil {
			return e.fail("verify", err)
		}
		plan, policyDigest = pol.Gates(), pol.Digest()
	} else if planner, err = e.planner(sandbox, c.state); err != nil {
		return e.fail("verify", err)
	}
	tipRef, err := mirror.LeadRef(role, b)
	if err != nil {
		return e.fail("verify", usagef("--branch: not a valid branch name"))
	}
	m, err := e.mirrorOf(c)
	if err != nil {
		return e.fail("verify", err)
	}
	ref, err := m.Resolve(e.ctx, tipRef)
	if err != nil {
		return e.fail("verify", err)
	}
	if ref.Type != "commit" {
		return e.fail("verify", refusalf("the lead branch does not point at a commit"))
	}
	if given["tip"] && ref.ID != tip {
		return e.fail("verify", refusalf("refused: tip-moved: the branch is at %s, not at the commit asked for with --tip; nothing was run", ref.ID))
	}
	// A folder that a group may read is opened only when the caller says so,
	// so that nobody shares their records by a slip.
	openStore := intake.OpenStore
	if recordsReaders {
		openStore = intake.OpenStoreForReaders
	}
	store, err := openStore(records)
	if err != nil {
		return e.fail("verify", err)
	}
	defer store.Close()
	// Under a policy a failed check of these files is final: a run is not
	// started, as it could not count, and nothing is written.
	var tree string
	if underPolicy {
		var (
			failed intake.VerificationRecord
			found  bool
		)
		if tree, failed, found, err = e.finalFailure(sourceOf(e, m), store, c.project, policyDigest, ref.ID); err != nil {
			return e.fail("verify", err)
		}
		if found {
			return e.fail("verify", checkFailed(failed, "nothing was run"))
		}
	}

	res, runErr := verify.Run(e.ctx, verify.Request{
		Project:  c.project,
		Mirror:   m.Path(),
		TipRef:   tipRef,
		Tip:      ref.ID,
		Gates:    plan,
		Planner:  planner,
		Runner:   e.deps.Runner,
		WorkRoot: work,
		Limits:   verify.Limits{Timeout: timeout},

		PolicyDigest: policyDigest,
		Tree:         tree,
	})
	// A run that started has a result, also when its folders could not be
	// removed afterwards. The result is stored whatever it says: a failure
	// withdraws an earlier pass.
	if res.Started.IsZero() {
		if runErr == nil {
			runErr = errors.New("the run did not start")
		}
		return e.fail("verify", runErr)
	}
	rec, putErr := e.deps.putVerification(store, c.project, res, plan)
	// A record that is written but whose folder could not be synced is
	// there: a warning, not a failure.
	notSynced := errors.Is(putErr, intake.ErrNotSynced)
	if notSynced {
		putErr = nil
	}

	p := &printer{w: e.stdout}
	p.f("Verification of a lead branch")
	p.f("%s", heading("Branch"))
	p.f("%s%s/%s", indent, leadtext.Escape(role), leadtext.Escape(b))
	p.f("Tip: %s", res.Tip)
	p.f("Gates: %d, plan digest %s", len(plan), res.PlanDigest)
	if policyDigest != "" {
		p.f("Policy digest: %s", policyDigest)
	}
	if res.Passed {
		p.f("Outcome: pass")
	} else {
		p.f("Outcome: fail")
	}
	if putErr == nil && rec.FinalFailure() {
		p.f("Final: this failure is final for this tree under this policy; it is not repeated")
	}
	p.f("Exit status: %d", res.Exit)
	if res.Stopped != "" {
		p.f("Stopped: %s", safeText(res.Stopped))
	}
	if res.OutputCut {
		p.f("Output: cut")
	}
	p.f("Duration: %s", res.Duration.Round(time.Millisecond))
	if putErr == nil {
		p.f("Stored: a verification record for the tip, output %d bytes, sha256 %s", rec.OutputBytes, rec.OutputSHA256)
	}
	printTail(p, res.Output)
	if p.err != nil {
		return exitFailed
	}
	if putErr != nil {
		return e.fail("verify", putErr)
	}
	if notSynced {
		fmt.Fprintf(e.stderr, "%s verify: warning: the record was written, but the records folder could not be synced to disk. The record is there, and it may not survive a crash of the machine. Do not repeat the command.\n", program)
	}
	if runErr != nil {
		return e.fail("verify", runErr)
	}
	if !res.Passed {
		return exitRefused
	}
	return exitOK
}

// printTail prints the last lines of the output of a run. The output is text
// that a lead influenced. Each line is escaped, cut, and starts with a bar
// after the indent, so that no line of it can be taken for the command's own.
func printTail(p *printer, out []byte) {
	lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(out) == 0 {
		lines = nil
	}
	skipped := 0
	if len(lines) > tailLines {
		skipped = len(lines) - tailLines
		lines = lines[skipped:]
	}
	p.f("%s", heading("Output tail"))
	for _, l := range lines {
		s, cut := leadtext.Line(l, tailLineBytes)
		if cut {
			s += " [cut]"
		}
		p.f("%s| %s", indent, s)
	}
	if len(lines) == 0 {
		p.f("%s(no output)", indent)
	}
	if skipped > 0 {
		p.f("%d earlier lines are not shown. The whole output is stored beside the record.", skipped)
	}
}
