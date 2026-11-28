//go:build linux && amd64

package harness

import (
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"

	"ataniq/internal/leadsandbox/plan"
)

// The two oracles of this file judge the harness's facts against the text of
// the bubblewrap arguments, which is what the sandbox is started with, and not
// against the tables the facts are made from:
//
//   - the independent bind count (rule G1): the facts of bind_sources are made
//     from plan.Mounts, one per mount that has a source; the count here is made
//     from the arguments (--ro-bind, --bind, --ro-bind-fd, --bind-fd), so a
//     source the plan binds and no fact speaks to is found, whichever table
//     dropped it;
//   - the independent walk of the planted bind paths (case S21): the paths the
//     case plants are those of mountpoints.List, which is also what the start
//     walk looks at; the paths computed here are the mount points the
//     arguments make inside a folder that is bound read-write, so a path the
//     walk does not look at, and the case therefore does not plant, is found.
//
// Neither reads mountpoints, profile.Inputs.Binds, plan.Mounts or the
// verifier. They read plan.Bwrap (the text) and plan.Walks (the folder and
// path a descriptor stands for, which the arguments name only by number), and
// nothing else of the plan.

// argvMount is one mount of the bubblewrap arguments, read back from the text.
type argvMount struct {
	// Word is the option, e.g. "--ro-bind-fd".
	Word string
	// Dest is the path inside.
	Dest string
	// Source is the host path of a bind: the operand of --ro-bind and --bind,
	// the path of the walk a descriptor stands for for --ro-bind-fd and
	// --bind-fd. Empty for the options that have no source.
	Source string
	// Bind says the option has a source (one of the four bind options).
	Bind bool
	// RW says the option binds read-write (--bind, --bind-fd).
	RW bool
}

// mountOptions are the options that make a mount, with the number of their
// operands and the index of the destination among them. The list is this
// oracle's own: an option that makes a mount and is not here is not counted,
// which is why argvMounts refuses an argument vector that names a bind option
// it does not know (see unknownBindWord).
var mountOptions = map[string]struct {
	operands, dest int
	bind, rw       bool
	fd             bool
}{
	"--ro-bind":    {2, 1, true, false, false},
	"--bind":       {2, 1, true, true, false},
	"--ro-bind-fd": {2, 1, true, false, true},
	"--bind-fd":    {2, 1, true, true, true},
	"--tmpfs":      {1, 0, false, false, false},
	"--dev":        {1, 0, false, false, false},
	"--proc":       {1, 0, false, false, false},
	"--symlink":    {2, 1, false, false, false},
}

// unknownBindWord says an option word is another way to bind a source that
// the oracle does not read: any other word that ends in "bind", "bind-fd",
// "bind-try" or "bind-data" (--dev-bind, --ro-bind-try, --bind-data, ...), and
// any word that starts with "--overlay" or "--ro-overlay" (--overlay-src,
// --overlay, --ro-overlay, --tmp-overlay, ...), which expose host paths as
// layers of a mount and are named by no suffix. The plan never emits one; if
// it does, the count must not silently miss it.
func unknownBindWord(w string) bool {
	if _, known := mountOptions[w]; known || !strings.HasPrefix(w, "--") {
		return false
	}
	for _, prefix := range []string{"--overlay", "--ro-overlay"} {
		if strings.HasPrefix(w, prefix) {
			return true
		}
	}
	for _, suffix := range []string{"bind", "bind-fd", "bind-try", "bind-data", "bind-fd-try"} {
		if strings.HasSuffix(w, suffix) {
			return true
		}
	}
	return false
}

// argvMounts reads the mounts back from the arguments of bubblewrap, up to the
// "--" that ends them, in the order of the text. The plan refuses an operand
// that starts with "--", so a word that is an option is never an operand of
// another; here an operand that does is refused too. A descriptor is turned
// into the path of its walk with plan.Walks.
func argvMounts(p *plan.Plan) ([]argvMount, error) {
	if p == nil {
		return nil, fmt.Errorf("there is no plan")
	}
	walks := map[int]plan.Walk{}
	for _, w := range p.Walks {
		if _, dup := walks[w.FD]; dup {
			return nil, fmt.Errorf("the descriptor %d has two walks", w.FD)
		}
		walks[w.FD] = w
	}
	args := p.Bwrap
	var out []argvMount
	for i := 0; i < len(args); i++ {
		w := args[i]
		if w == "--" {
			break
		}
		if unknownBindWord(w) {
			return nil, fmt.Errorf("the arguments hold %s, a way to bind a source that this count does not read", w)
		}
		o, ok := mountOptions[w]
		if !ok {
			continue
		}
		if i+o.operands >= len(args) {
			return nil, fmt.Errorf("%s at argument %d has no operands", w, i)
		}
		ops := args[i+1 : i+1+o.operands]
		for _, s := range ops {
			if strings.HasPrefix(s, "--") {
				return nil, fmt.Errorf("an operand of %s starts with --: %q", w, s)
			}
		}
		m := argvMount{Word: w, Dest: ops[o.dest], Bind: o.bind, RW: o.rw}
		switch {
		case o.bind && o.fd:
			n, err := strconv.Atoi(ops[0])
			if err != nil || n <= 0 {
				return nil, fmt.Errorf("%s %s %s: the descriptor is no number", w, ops[0], m.Dest)
			}
			wk, ok := walks[n]
			if !ok {
				return nil, fmt.Errorf("%s %s %s: no walk of the plan stands for the descriptor", w, ops[0], m.Dest)
			}
			m.Source = wk.Path()
		case o.bind:
			m.Source = ops[0]
		}
		out = append(out, m)
		i += o.operands
	}
	return out, nil
}

// BindCount is what the independent count found: the number of mounts with a
// source in the arguments, and how the facts differ from them.
type bindCount struct {
	// InArgv is the number of source-bearing mounts in the arguments.
	InArgv int
	// Omitted are the insides the arguments bind from a source that no fact
	// speaks to; Unexpected are the insides a fact speaks to that the
	// arguments do not bind (or bind fewer times); Mismatched are the insides
	// whose fact names another source than the arguments bind.
	Omitted, Unexpected, Mismatched []string
}

// complete says every source-bearing mount of the arguments has exactly one
// fact, and the other way round, from the same source.
func (c bindCount) complete() bool {
	return len(c.Omitted) == 0 && len(c.Unexpected) == 0 && len(c.Mismatched) == 0
}

// countBindSources counts the source-bearing mounts of the arguments and sets
// them against the facts of bind_sources. It is the oracle of rule G1 for the
// completeness of the facts: the facts cannot vouch for their own list.
func countBindSources(p *plan.Plan, facts []BindSourceFact) (bindCount, error) {
	ms, err := argvMounts(p)
	if err != nil {
		return bindCount{}, err
	}
	var c bindCount
	byInside := map[string][]BindSourceFact{}
	for _, f := range facts {
		byInside[f.Inside] = append(byInside[f.Inside], f)
	}
	for _, m := range ms {
		if !m.Bind {
			continue
		}
		c.InArgv++
		fs := byInside[m.Dest]
		switch {
		case len(fs) == 0:
			c.Omitted = append(c.Omitted, m.Dest)
		case fs[0].Source != m.Source:
			c.Mismatched = append(c.Mismatched, fmt.Sprintf("%s: the arguments bind %s, the fact names %s", m.Dest, m.Source, fs[0].Source))
			byInside[m.Dest] = fs[1:]
		default:
			byInside[m.Dest] = fs[1:]
		}
	}
	for inside, fs := range byInside {
		for range fs {
			c.Unexpected = append(c.Unexpected, inside)
		}
	}
	sort.Strings(c.Unexpected)
	return c, nil
}

// applyBindCount puts the independent count into the evidence. The count of
// the arguments is given whenever a plan was built; whether the facts are
// complete only when the check that makes them ran.
func applyBindCount(ev *BindSourcesEvidence, p *plan.Plan) {
	if p == nil {
		return
	}
	c, err := countBindSources(p, ev.Sources)
	if err != nil {
		ev.ArgvProblem = err.Error()
		return
	}
	n := c.InArgv
	ev.ArgvBindCount = &n
	if !ev.LinksChecked {
		return
	}
	ok := c.complete()
	ev.FactsComplete = &ok
	ev.OmittedFacts, ev.UnexpectedFacts, ev.MismatchedFacts = c.Omitted, c.Unexpected, c.Mismatched
}

// argvPoint is a path the arguments make a mount point at, inside a folder
// that is bound read-write: a place a lead can plant at.
type argvPoint struct {
	// Inside is the destination; Host the host path of the mount point, which
	// is the source of the read-write bind it lies in and the rest of the path.
	Inside, Host string
	// Root is the source of that read-write bind.
	Root string
}

// argvMountPoints lists the mount points of the arguments that lie in a folder
// bound read-write, in the order of the text, and the folders between a root
// and a mount point that no mount of the arguments makes (the .git folder of
// the tree, which holds the three rows of its metadata and no row of its own).
// A mount lies in the folder of the nearest earlier mount whose destination
// contains it; it is a point only when that mount binds read-write. A mount
// below a read-only bind, a tmpfs or a symbolic link is not a place the lead
// writes.
func argvMountPoints(p *plan.Plan) (points []argvPoint, between []string, err error) {
	ms, err := argvMounts(p)
	if err != nil {
		return nil, nil, err
	}
	seenBetween := map[string]bool{}
	for i, m := range ms {
		if !m.Bind {
			continue
		}
		parent := -1
		for j := 0; j < i; j++ {
			if ms[j].Dest != m.Dest && strings.HasPrefix(m.Dest, strings.TrimSuffix(ms[j].Dest, "/")+"/") {
				if parent < 0 || len(ms[j].Dest) >= len(ms[parent].Dest) {
					parent = j
				}
			}
		}
		if parent < 0 || !ms[parent].Bind || !ms[parent].RW {
			continue
		}
		pm := ms[parent]
		rel := strings.TrimPrefix(m.Dest, strings.TrimSuffix(pm.Dest, "/")+"/")
		host := strings.TrimSuffix(pm.Source, "/") + "/" + rel
		points = append(points, argvPoint{Inside: m.Dest, Host: host, Root: pm.Source})
		// The folders between the root and the point.
		root := strings.TrimSuffix(pm.Source, "/")
		for d := path.Dir(host); len(d) > len(root) && !seenBetween[d]; d = path.Dir(d) {
			seenBetween[d] = true
			between = append(between, d)
		}
	}
	return points, between, nil
}

// plantCoverage sets the paths the case plants for the configured runtime
// against the mount points of the arguments: every point must be planted, and
// a path that is planted must be a point or a folder between a root and a
// point. missing are the points not planted; extra the planted paths that are
// neither.
func plantCoverage(p *plan.Plan, planted []string) (points int, missing, extra []string, err error) {
	pts, between, err := argvMountPoints(p)
	if err != nil {
		return 0, nil, nil, err
	}
	have := map[string]bool{}
	for _, h := range planted {
		have[h] = true
	}
	known := map[string]bool{}
	for _, pt := range pts {
		known[pt.Host] = true
		if !have[pt.Host] {
			missing = append(missing, pt.Host)
		}
	}
	for _, b := range between {
		known[b] = true
	}
	for _, h := range planted {
		if !known[h] {
			extra = append(extra, h)
		}
	}
	return len(pts), missing, extra, nil
}
