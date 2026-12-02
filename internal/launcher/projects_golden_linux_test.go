//go:build linux

package launcher

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/hostlayout"
)

// TestProjectsGolden keeps the launcher's parser of its projects file in step
// with the managed holder's reader (cmd/ataniq-holder, managed_projects_linux.go),
// which may not import the launcher: both read testdata/projects.golden. Its
// account prefixes are the layout's, put in for @HOLDER@ and @WORKLOAD@; each
// "#= " line is an entry the parser must give, and each "#! " line a project
// line it must refuse alone.
func TestProjectsGolden(t *testing.T) {
	t.Run("LauncherParserAgrees", func(t *testing.T) {
		lay := hostlayout.Current()
		b, err := os.ReadFile(filepath.Join("testdata", "projects.golden"))
		if err != nil {
			t.Fatal(err)
		}
		file := strings.NewReplacer("@HOLDER@", lay.HolderUserPrefix, "@WORKLOAD@", lay.WorkloadUserPrefix).Replace(string(b))
		var expect [][]string
		var refused []string
		for _, l := range strings.Split(file, "\n") {
			switch {
			case strings.HasPrefix(l, "#= "):
				f := strings.Fields(strings.TrimPrefix(l, "#= "))
				if len(f) != 8 {
					t.Fatalf("an expected entry of the golden has %d fields, want 8: %q", len(f), l)
				}
				expect = append(expect, f)
			case strings.HasPrefix(l, "#! "):
				refused = append(refused, strings.TrimPrefix(l, "#! "))
			}
		}
		if len(expect) < 2 || len(refused) < 10 {
			t.Fatalf("the golden has %d expected entries and %d refused lines, want at least 2 and 10", len(expect), len(refused))
		}
		got, err := parseProjects([]byte(file), lay)
		if err != nil {
			t.Fatalf("the golden is refused: %v", err)
		}
		if len(got) != len(expect) {
			t.Errorf("%d projects read, the golden expects %d", len(got), len(expect))
		}
		id := func(n uint32) string { return strconv.FormatUint(uint64(n), 10) }
		for _, e := range expect {
			p, ok := got[e[0]]
			if !ok {
				t.Errorf("project %s is not read", e[0])
				continue
			}
			have := []string{p.Name, p.HolderUser, id(p.HolderUID), id(p.HolderGID), p.WorkloadUser, id(p.WorkloadUID), id(p.WorkloadGID), p.Workspace}
			if strings.Join(have, " ") != strings.Join(e, " ") {
				t.Errorf("project %s reads as %v, the golden expects %v", e[0], have, e)
			}
		}
		for _, l := range refused {
			if p, err := parseProjects([]byte(l+"\n"), lay); err == nil {
				t.Errorf("the line is taken (%v): %q", p, l)
			}
		}
	})

	// A project is one whose NAME/lead is a lead's role, as the holder's
	// reader requires: the rule is the role's kind, not a word.
	t.Run("LeadProjectsOnly", func(t *testing.T) {
		lay := hostlayout.Current()
		b, err := os.ReadFile(filepath.Join("testdata", "projects.golden"))
		if err != nil {
			t.Fatal(err)
		}
		file := strings.NewReplacer("@HOLDER@", lay.HolderUserPrefix, "@WORKLOAD@", lay.WorkloadUserPrefix).Replace(string(b))
		coord, demo := 0, ""
		for _, l := range strings.Split(file, "\n") {
			if strings.HasPrefix(l, "#! project=a/coord ") {
				coord++
			}
			if strings.HasPrefix(l, "project=demo ") {
				demo = l
			}
		}
		if coord != 1 || demo == "" {
			t.Fatalf("the golden has %d refused lines of a/coord, want 1, and demo line %q", coord, demo)
		}
		as := func(name string) string { return strings.Replace(demo, "project=demo ", "project="+name+" ", 1) }
		for _, name := range []string{"a/coord", "x/coord", "demo/coord"} {
			if p, err := parseProjects([]byte(as(name)+"\n"), lay); err == nil {
				t.Errorf("project %s is taken: %v", name, p)
			}
		}
		for _, name := range []string{"coord", "coordinator"} {
			if got, err := parseProjects([]byte(as(name)+"\n"), lay); err != nil || got[name] == nil {
				t.Errorf("project %s is not taken: %v, %v", name, got, err)
			}
		}
	})
}
