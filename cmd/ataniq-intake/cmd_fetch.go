package main

import (
	"bytes"
	"errors"
	"flag"
	"slices"
	"strings"
	"time"

	"ataniq/internal/exchange/exchangewire"
	"ataniq/internal/exchange/leadtext"
	"ataniq/internal/exchange/sandboxplan"
	"ataniq/internal/intake/policy"
	"ataniq/internal/intake/screen"
	"ataniq/internal/mirror"
)

// localPlanner is the planner of a fetch without --remote, of a clone on
// this host. Its Serve refuses a plan that names the request's Tree nowhere:
// not as the repository, and not as an element of the upload-pack argv or of
// the measure argv. Such a template serves a remote source, and a fetch of it
// without --remote would skip the policy and the screen, also when the state
// root holds leads/ROLE/tree from an earlier run. Fetch asks for the plan
// after its walk of the clone and before any command starts, so a refusal
// starts nothing and leaves the mirror unchanged. Verify does not use it.
type localPlanner struct{ sandboxplan.Planner }

func (p localPlanner) Serve(r sandboxplan.ServeRequest) (sandboxplan.ServePlan, error) {
	plan, err := p.Planner.Serve(r)
	if err != nil {
		return plan, err
	}
	if plan.Repository == r.Tree || slices.Contains(plan.UploadPack, r.Tree) || slices.Contains(plan.Measure.Argv, r.Tree) {
		return plan, nil
	}
	return sandboxplan.ServePlan{}, refusalf("refused: template: its serve section names the lead's clone nowhere, so it serves a remote source; fetch it with --remote and --policy")
}

// positiveDuration refuses a time limit that was given and is not positive.
func positiveDuration(name string, d time.Duration, set bool) error {
	if set && d <= 0 {
		return usagef("--%s must be positive", name)
	}
	return nil
}

// cmdFetch fetches a lead's branches into the mirror.
func (e *env) cmdFetch(args []string) int {
	fs := flagSet("fetch")
	var c common
	c.bind(fs)
	var (
		role, sandbox                   string
		timeout                         time.Duration
		maxSource, maxStaged, maxMirror int64
	)
	fs.StringVar(&role, "role", "", "")
	fs.StringVar(&sandbox, "sandbox", "", "")
	fs.DurationVar(&timeout, "timeout", 0, "")
	fs.Int64Var(&maxSource, "max-source", 0, "")
	fs.Int64Var(&maxStaged, "max-staged", 0, "")
	fs.Int64Var(&maxMirror, "max-mirror", 0, "")
	var remote bool
	var policyPath string
	fs.BoolVar(&remote, "remote", false, "")
	fs.StringVar(&policyPath, "policy", "", "")
	if code, done := e.parse("fetch", fs, args); done {
		return code
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if err := e.check(c); err != nil {
		return e.fail("fetch", err)
	}
	if err := checkRole(role); err != nil {
		return e.fail("fetch", err)
	}
	if err := positiveDuration("timeout", timeout, given["timeout"]); err != nil {
		return e.fail("fetch", err)
	}
	for _, s := range []struct {
		name string
		v    int64
	}{{"max-source", maxSource}, {"max-staged", maxStaged}, {"max-mirror", maxMirror}} {
		if given[s.name] && s.v <= 0 {
			return e.fail("fetch", usagef("--%s must be positive", s.name))
		}
	}
	switch {
	case remote && policyPath == "":
		return e.fail("fetch", usagef("--remote needs --policy FILE: a remote fetch takes its limits and its screen from the policy"))
	case !remote && given["policy"]:
		return e.fail("fetch", usagef("--policy is for a remote fetch: give it with --remote"))
	}
	req := mirror.FetchRequest{
		StateRoot: c.state,
		Role:      role,
		Project:   c.project,
		Limits: mirror.FetchLimits{
			Timeout:   timeout,
			MaxSource: maxSource,
			MaxStaged: maxStaged,
			MaxMirror: maxMirror,
		},
	}
	var pol *policy.Policy
	if remote {
		var err error
		if pol, err = e.remoteRequest(policyPath, sandbox, c, &req); err != nil {
			return e.fail("fetch", err)
		}
	} else {
		planner, err := e.planner(sandbox, c.state)
		if err != nil {
			return e.fail("fetch", err)
		}
		req.Planner = localPlanner{planner}
	}
	m, err := e.mirrorOf(c)
	if err != nil {
		return e.fail("fetch", err)
	}
	rep, err := m.Fetch(e.ctx, req)
	// A mirror over its limit after the move comes back with the report:
	// the refs have moved, so the owner sees what moved.
	var le *mirror.LimitError
	moved := err == nil || (errors.As(err, &le) && le.What == "mirror" && rep.MirrorAfter > 0)
	if moved {
		e.printFetch(role, rep)
		if pol != nil {
			p := &printer{w: e.stdout}
			p.f("Policy digest: %s", pol.Digest())
		}
	}
	if err != nil {
		if remote {
			if code, ok := servingRefusal(err); ok {
				return e.fail("fetch", refusalf("refused by the serving side: %s", code))
			}
		}
		return e.fail("fetch", err)
	}
	return exitOK
}

// remoteRequest completes the request of a fetch with --remote from the
// policy at path: the policy must be for the command's project and role, the
// template must be the one it names, the limits are its own (a flag may only
// lower one), and its numbers, login names and markers make the screen.
// Nothing runs before it returns.
func (e *env) remoteRequest(path, sandbox string, c common, req *mirror.FetchRequest) (*policy.Policy, error) {
	pol, err := e.deps.loadPolicy(path)
	if err != nil {
		return nil, refusalf("refused: policy: %s", strings.TrimPrefix(err.Error(), "policy: "))
	}
	if pol.Project() != c.project || pol.Role() != req.Role {
		return nil, refusalf("refused: policy: it is for the project %s and the role %s, not for this fetch",
			quote(pol.Project()), quote(pol.Role()))
	}
	planner, err := e.policyPlanner(sandbox, c.state, pol)
	if err != nil {
		return nil, err
	}
	lim, err := policyLimits(pol.Fetch(), req.Limits)
	if err != nil {
		return nil, err
	}
	ps := pol.Screen()
	cfg := screen.Defaults()
	cfg.MaxCommits = int(ps.MaxCommits)
	cfg.MaxBlobBytes = ps.MaxBlobBytes
	cfg.LoginNames = ps.LoginNames
	cfg.Markers = pol.Markers()
	scr, err := screen.New(cfg)
	if err != nil {
		return nil, refusalf("refused: policy: %v", err)
	}
	req.Planner, req.Limits, req.Remote, req.Screen = planner, lim, true, scr
	return pol, nil
}

// policyLimits returns the limits of a remote fetch: the policy's, each
// lowered by the flag that the owner gave for it. A flag above the policy's
// number is a usage error.
func policyLimits(pf policy.Fetch, flags mirror.FetchLimits) (mirror.FetchLimits, error) {
	out := flags
	for _, l := range []struct {
		name   string
		v      *int64
		policy int64
	}{
		{"max-source", &out.MaxSource, pf.MaxSource},
		{"max-staged", &out.MaxStaged, pf.MaxStaged},
		{"max-mirror", &out.MaxMirror, pf.MaxMirror},
	} {
		n, err := policy.Lower(l.name, *l.v, l.policy)
		if err != nil {
			return mirror.FetchLimits{}, usagef("%s", strings.TrimPrefix(err.Error(), "policy: "))
		}
		*l.v = n
	}
	switch {
	case out.Timeout == 0:
		out.Timeout = pf.Timeout
	case out.Timeout > pf.Timeout:
		return mirror.FetchLimits{}, usagef("--timeout %s is over the policy's %s; a flag may only lower it", out.Timeout, pf.Timeout)
	}
	return out, nil
}

// connectRefused starts the one line that the launcher writes when it, or
// the serving side behind it, refuses.
const connectRefused = "ataniq-intake connect: refused: "

// servingRefusal reports the code of a measure that the serving side
// refused: the measure command ended with status 1 and its error stream is
// exactly the launcher's refused line with a code of the serving side that
// exchangewire accepts in an answer. The words come from the exit error that
// the fetch's error holds, never from its text. Every other failure is left
// as it is.
func servingRefusal(err error) (exchangewire.Code, bool) {
	exit, words, ok := exitWords(err)
	if !ok || exit != 1 {
		return "", false
	}
	rest, ok := strings.CutPrefix(string(bytes.TrimSpace(words)), connectRefused)
	if !ok || !exchangewire.IsServeCode(exchangewire.Code(rest)) {
		return "", false
	}
	return exchangewire.Code(rest), true
}

// printFetch prints the report of a fetch.
func (e *env) printFetch(role string, rep mirror.FetchReport) {
	p := &printer{w: e.stdout}
	p.f("Fetched the branches of the lead %s into the mirror.", quote(role))
	p.f("Lead object store (the lead's own statement): %d bytes", rep.Source)
	p.f("Mirror before: %d bytes", rep.MirrorBefore)
	p.f("Added by this fetch: %d bytes", rep.Staged)
	p.f("Mirror after: %d bytes", rep.MirrorAfter)
	p.f("Duration: %s", rep.Duration.Round(time.Millisecond))
	p.f("%s", heading("Ref updates"))
	for _, u := range rep.Updates {
		ref := leadtext.Escape(u.Ref)
		switch {
		case u.Old == "":
			p.f("%screated %s %s", indent, ref, u.New)
		case u.New == "":
			p.f("%spruned %s (was %s)", indent, ref, u.Old)
		default:
			p.f("%supdated %s %s -> %s", indent, ref, u.Old, u.New)
		}
	}
	if len(rep.Updates) == 0 {
		p.f("%s(none)", indent)
	}
	if len(rep.OutsideChanged) > 0 {
		p.f("Refs outside the lead's namespace that changed meanwhile (another intake or a push, not this fetch):")
		for _, n := range rep.OutsideChanged {
			p.f("%s%s", indent, safeText(n))
		}
	}
}
