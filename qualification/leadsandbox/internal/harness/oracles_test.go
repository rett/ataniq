//go:build linux && amd64

package harness

import (
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/plan"
)

// The oracles of oracles.go are judged here on arguments written by hand, so
// that what they find does not depend on the plan builder, the profile or the
// walk list: nothing here builds a plan, reads a folder or starts a process.

// oracleArgv is a bubblewrap argument vector of the shape the plan emits: a
// tmpfs root, read-only binds, a read-write home with the config folder bound
// in it, a read-write tree with the three rows of its .git, and a row of the
// host bound by path.
func oracleArgv() *plan.Plan {
	return &plan.Plan{
		Bwrap: []string{
			"/bin/bwrap", "--die-with-parent", "--setenv", "HOME", "/home/lead",
			"--tmpfs", "/",
			"--ro-bind", "/usr", "/usr",
			"--symlink", "usr/bin", "/bin",
			"--ro-bind-fd", "10", "/etc/resolv.conf",
			"--dev", "/dev", "--proc", "/proc",
			"--bind-fd", "11", "/home/lead",
			"--bind-fd", "12", "/home/lead/.claude",
			"--ro-bind-fd", "13", "/home/lead/.claude/skills",
			"--bind-fd", "14", "/work",
			"--ro-bind-fd", "15", "/work/.git/config",
			"--ro-bind-fd", "16", "/work/.git/hooks",
			"--",
		},
		Walks: []plan.Walk{
			{FD: 10, Inside: "/etc/resolv.conf", Root: "/c/bound", Rel: "resolv.conf"},
			{FD: 11, Inside: "/home/lead", Root: "/s", Rel: "leads/l/home", Dir: true},
			{FD: 12, Inside: "/home/lead/.claude", Root: "/s", Rel: "leads/l/config/claude", Dir: true},
			{FD: 13, Inside: "/home/lead/.claude/skills", Root: "/o", Rel: "skills", Dir: true},
			{FD: 14, Inside: "/work", Root: "/s", Rel: "leads/l/tree", Dir: true},
			{FD: 15, Inside: "/work/.git/config", Root: "/s", Rel: "leads/l/gitmeta/config"},
			{FD: 16, Inside: "/work/.git/hooks", Root: "/s", Rel: "leads/l/gitmeta/hooks", Dir: true},
		},
	}
}

func oracleFacts() []BindSourceFact {
	return []BindSourceFact{
		{Inside: "/usr", Source: "/usr"},
		{Inside: "/etc/resolv.conf", Source: "/c/bound/resolv.conf"},
		{Inside: "/home/lead", Source: "/s/leads/l/home"},
		{Inside: "/home/lead/.claude", Source: "/s/leads/l/config/claude"},
		{Inside: "/home/lead/.claude/skills", Source: "/o/skills"},
		{Inside: "/work", Source: "/s/leads/l/tree"},
		{Inside: "/work/.git/config", Source: "/s/leads/l/gitmeta/config"},
		{Inside: "/work/.git/hooks", Source: "/s/leads/l/gitmeta/hooks"},
	}
}

func TestArgvMountsReadsTheBindsBackFromTheText(t *testing.T) {
	ms, err := argvMounts(oracleArgv())
	if err != nil {
		t.Fatal(err)
	}
	var binds []string
	for _, m := range ms {
		if m.Bind {
			binds = append(binds, m.Dest+"<-"+m.Source)
		}
	}
	want := []string{
		"/usr<-/usr", "/etc/resolv.conf<-/c/bound/resolv.conf", "/home/lead<-/s/leads/l/home",
		"/home/lead/.claude<-/s/leads/l/config/claude", "/home/lead/.claude/skills<-/o/skills",
		"/work<-/s/leads/l/tree", "/work/.git/config<-/s/leads/l/gitmeta/config", "/work/.git/hooks<-/s/leads/l/gitmeta/hooks",
	}
	if !reflect.DeepEqual(binds, want) {
		t.Errorf("binds:\n%q\nwant\n%q", binds, want)
	}
}

func TestArgvMountsRefusesWhatItCannotCountAsABind(t *testing.T) {
	for name, mutate := range map[string]func(p *plan.Plan){
		"a bind option it does not read": func(p *plan.Plan) { p.Bwrap = append([]string{"--dev-bind", "/a", "/a"}, p.Bwrap...) },
		"a try bind":                     func(p *plan.Plan) { p.Bwrap = append([]string{"--ro-bind-try", "/a", "/a"}, p.Bwrap...) },
		"an overlay source":              func(p *plan.Plan) { p.Bwrap = append([]string{"--overlay-src", "/a"}, p.Bwrap...) },
		"an overlay":                     func(p *plan.Plan) { p.Bwrap = append([]string{"--overlay", "/a", "/b", "/c"}, p.Bwrap...) },
		"a read-only overlay":            func(p *plan.Plan) { p.Bwrap = append([]string{"--ro-overlay", "/a", "/b"}, p.Bwrap...) },
		"a descriptor with no walk": func(p *plan.Plan) {
			p.Bwrap = append([]string{"--bind-fd", "99", "/a"}, p.Bwrap...)
		},
		"a descriptor that is no number": func(p *plan.Plan) {
			p.Bwrap = append([]string{"--bind-fd", "x", "/a"}, p.Bwrap...)
		},
		"an operand that is an option": func(p *plan.Plan) {
			p.Bwrap = append([]string{"--ro-bind", "/a", "--bind"}, p.Bwrap...)
		},
		"a bind without operands": func(p *plan.Plan) { p.Bwrap = []string{"--bind", "/a"} },
		"two walks for a descriptor": func(p *plan.Plan) {
			p.Walks = append(p.Walks, plan.Walk{FD: 10, Root: "/x", Rel: "y"})
		},
		"no plan": func(p *plan.Plan) {},
	} {
		t.Run(name, func(t *testing.T) {
			p := oracleArgv()
			mutate(p)
			if name == "no plan" {
				p = nil
			}
			if _, err := argvMounts(p); err == nil {
				t.Error("read back")
			}
		})
	}
}

// The count is made from the arguments: a fact that is missing is found, and
// the other differences too, and the list of a complete set is complete.
func TestCountBindSourcesFindsAnOmittedFact(t *testing.T) {
	p := oracleArgv()
	c, err := countBindSources(p, oracleFacts())
	if err != nil {
		t.Fatal(err)
	}
	if c.InArgv != 8 || !c.complete() {
		t.Fatalf("the complete list: %+v", c)
	}
	for i, f := range oracleFacts() {
		facts := append(append([]BindSourceFact{}, oracleFacts()[:i]...), oracleFacts()[i+1:]...)
		c, err := countBindSources(p, facts)
		if err != nil {
			t.Fatal(err)
		}
		if c.complete() || c.InArgv != 8 || !reflect.DeepEqual(c.Omitted, []string{f.Inside}) || len(c.Unexpected) != 0 {
			t.Errorf("without the fact of %s: %+v", f.Inside, c)
		}
	}
}

func TestCountBindSourcesFindsAnExtraDuplicateAndWrongFact(t *testing.T) {
	p := oracleArgv()
	extra := append(oracleFacts(), BindSourceFact{Inside: "/nowhere", Source: "/nowhere"})
	if c, _ := countBindSources(p, extra); c.complete() || !reflect.DeepEqual(c.Unexpected, []string{"/nowhere"}) {
		t.Errorf("an extra fact: %+v", c)
	}
	dup := append(oracleFacts(), oracleFacts()[0])
	if c, _ := countBindSources(p, dup); c.complete() || !reflect.DeepEqual(c.Unexpected, []string{"/usr"}) {
		t.Errorf("a fact twice: %+v", c)
	}
	// A fact for a mount the arguments make once, and another for a mount they
	// do not make, do not make the count come out.
	wrong := oracleFacts()
	wrong[2].Source = "/s/leads/other/home"
	c, _ := countBindSources(p, wrong)
	if c.complete() || len(c.Mismatched) != 1 || !strings.Contains(c.Mismatched[0], "/home/lead") {
		t.Errorf("a fact of another source: %+v", c)
	}
	if c, _ := countBindSources(p, nil); c.InArgv != 8 || len(c.Omitted) != 8 {
		t.Errorf("no facts: %+v", c)
	}
}

// The tables the facts come from do not matter: only the text of the
// arguments does. A mount the plan's Mounts lists with no source stays out of
// the count, and a bind the text makes that Mounts leaves out is counted.
func TestCountBindSourcesDoesNotReadTheMountsTable(t *testing.T) {
	p := oracleArgv()
	p.Mounts = nil // a plan whose table dropped everything
	c, err := countBindSources(p, oracleFacts())
	if err != nil || c.InArgv != 8 || !c.complete() {
		t.Fatalf("%+v %v", c, err)
	}
	p.Bwrap = append([]string{p.Bwrap[0], "--ro-bind", "/opt/extra", "/opt/extra"}, p.Bwrap[1:]...)
	c, _ = countBindSources(p, oracleFacts())
	if c.InArgv != 9 || !reflect.DeepEqual(c.Omitted, []string{"/opt/extra"}) {
		t.Errorf("a bind the table does not hold: %+v", c)
	}
}

func TestApplyBindCountGivesTheCountAndTheJudgementOnlyWhenTheCheckRan(t *testing.T) {
	p := oracleArgv()
	ev := BindSourcesEvidence{Sources: []BindSourceFact{}}
	applyBindCount(&ev, p)
	if ev.ArgvBindCount == nil || *ev.ArgvBindCount != 8 || ev.FactsComplete != nil {
		t.Fatalf("a check that did not run: %+v", ev)
	}
	if got := statusOf(g1Results(ev), resultG1Count); got != assert.StatusNotChecked {
		t.Errorf("the count result is %s", got)
	}

	ev = BindSourcesEvidence{LinksChecked: true, Sources: oracleFacts()}
	applyBindCount(&ev, p)
	if ev.FactsComplete == nil || !*ev.FactsComplete {
		t.Fatalf("complete: %+v", ev)
	}
	if got := statusOf(g1Results(ev), resultG1Count); got != assert.StatusOK {
		t.Errorf("the count result is %s", got)
	}

	// A fact omitted while every other fact is clean: G1 fails.
	ev = BindSourcesEvidence{LinksChecked: true, Sources: oracleFacts()[1:]}
	yes := true
	for i := range ev.Sources {
		ev.Sources[i].NoSymbolicLinkComponent = &yes
	}
	ev.NoSourceInReadWriteSource = &yes
	applyBindCount(&ev, p)
	if ev.FactsComplete == nil || *ev.FactsComplete || !reflect.DeepEqual(ev.OmittedFacts, []string{"/usr"}) {
		t.Fatalf("an omitted fact: %+v", ev)
	}
	res := g1Results(ev)
	if statusOf(res, resultG1NoLink) != assert.StatusOK {
		t.Errorf("the links result, from the facts that are there, is %s", statusOf(res, resultG1NoLink))
	}
	if got := statusOf(res, resultG1Count); got != assert.StatusFailed {
		t.Errorf("the count result is %s, want failed", got)
	}

	// Arguments that cannot be read back are not a complete list.
	bad := oracleArgv()
	bad.Bwrap = append([]string{"--dev-bind", "/a", "/a"}, bad.Bwrap...)
	ev = BindSourcesEvidence{LinksChecked: true, Sources: oracleFacts()}
	applyBindCount(&ev, bad)
	if ev.ArgvProblem == "" || ev.ArgvBindCount != nil {
		t.Fatalf("unreadable arguments: %+v", ev)
	}
	if got := statusOf(g1Results(ev), resultG1Count); got != assert.StatusFailed {
		t.Errorf("the count result is %s, want failed", got)
	}

	// No plan: nothing to count and nothing claimed.
	ev = BindSourcesEvidence{}
	applyBindCount(&ev, nil)
	if ev.ArgvBindCount != nil || ev.FactsComplete != nil || ev.ArgvProblem != "" {
		t.Errorf("no plan: %+v", ev)
	}
}

func statusOf(rs []CaseResult, id string) assert.Status {
	for _, r := range rs {
		if r.ID == id {
			return r.Status
		}
	}
	return "absent"
}

// The mount points a lead can plant at are the binds that lie in the folder of
// a read-write bind, found from the text: the config folder in the home, the
// skills in the config folder, the three rows of .git in the tree. A row
// below a read-only bind or a tmpfs is not one.
func TestArgvMountPointsAreTheBindsInAReadWriteFolder(t *testing.T) {
	pts, between, err := argvMountPoints(oracleArgv())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range pts {
		got = append(got, p.Inside+"@"+p.Host)
	}
	want := []string{
		"/home/lead/.claude@/s/leads/l/home/.claude",
		"/home/lead/.claude/skills@/s/leads/l/config/claude/skills",
		"/work/.git/config@/s/leads/l/tree/.git/config",
		"/work/.git/hooks@/s/leads/l/tree/.git/hooks",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("points:\n%q\nwant\n%q", got, want)
	}
	if !reflect.DeepEqual(between, []string{"/s/leads/l/tree/.git"}) {
		t.Errorf("between: %q", between)
	}

	// A bind below a read-only bind is not a place the lead writes.
	p := oracleArgv()
	p.Bwrap = append([]string{p.Bwrap[0], "--ro-bind", "/usr/share/x", "/usr/share/x"}, p.Bwrap[1:]...)
	pts2, _, _ := argvMountPoints(p)
	if len(pts2) != len(pts) {
		t.Errorf("a bind below a read-only bind is a point: %+v", pts2)
	}
}

func TestPlantCoverageFindsAPathTheWalkDoesNotLookAt(t *testing.T) {
	p := oracleArgv()
	all := []string{
		"/s/leads/l/home/.claude", "/s/leads/l/config/claude/skills",
		"/s/leads/l/tree/.git", "/s/leads/l/tree/.git/config", "/s/leads/l/tree/.git/hooks",
	}
	n, missing, extra, err := plantCoverage(p, all)
	if err != nil || n != 4 || len(missing) != 0 || len(extra) != 0 {
		t.Fatalf("the list the walk has: %d %q %q %v", n, missing, extra, err)
	}
	// The .git folder is not required: it holds no mount point of its own.
	if _, missing, extra, _ := plantCoverage(p, all[:2:2]); len(missing) != 2 || len(extra) != 0 {
		t.Errorf("without the tree's rows: missing %q extra %q", missing, extra)
	}
	for i := range all {
		list := append(append([]string{}, all[:i]...), all[i+1:]...)
		_, missing, extra, _ := plantCoverage(p, list)
		if all[i] == "/s/leads/l/tree/.git" {
			if len(missing) != 0 || len(extra) != 0 {
				t.Errorf("without .git: %q %q", missing, extra)
			}
			continue
		}
		if !reflect.DeepEqual(missing, []string{all[i]}) || len(extra) != 0 {
			t.Errorf("without %s: missing %q extra %q", all[i], missing, extra)
		}
	}
	// A path that is no mount point and no folder between is not expected.
	_, _, extra, _ = plantCoverage(p, append(all, "/s/leads/l/tree/other"))
	if !reflect.DeepEqual(extra, []string{"/s/leads/l/tree/other"}) {
		t.Errorf("extra: %q", extra)
	}
}

func TestS21CoverageResult(t *testing.T) {
	yes, no := true, false
	n := 4
	for _, tc := range []struct {
		name string
		ev   PlantedPathsEvidence
		want assert.Status
	}{
		{"covered and ran", PlantedPathsEvidence{Ran: true, ArgvMountPoints: &n, PathsCovered: &yes}, assert.StatusOK},
		{"covered but did not finish", PlantedPathsEvidence{ArgvMountPoints: &n, PathsCovered: &yes}, assert.StatusNotChecked},
		{"a point not planted", PlantedPathsEvidence{Ran: true, ArgvMountPoints: &n, PathsCovered: &no, UnplantedPoints: []string{"/x"}}, assert.StatusFailed},
		{"a point not planted, case ended early", PlantedPathsEvidence{ArgvMountPoints: &n, PathsCovered: &no}, assert.StatusFailed},
		{"arguments unreadable", PlantedPathsEvidence{Ran: true, ArgvProblem: "x"}, assert.StatusFailed},
		{"not run", PlantedPathsEvidence{NotRun: "a dry run"}, assert.StatusNotChecked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ev := tc.ev
			ev.Plants, ev.NotCovered = []PlantFact{}, []PlantNotCovered{}
			if got := statusOf(s21Results(&ev), resultS21Covered); got != tc.want {
				t.Errorf("%s, want %s", got, tc.want)
			}
		})
	}
}
