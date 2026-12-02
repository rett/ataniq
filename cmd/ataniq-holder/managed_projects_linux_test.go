//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/hostlayout"
)

// projectsGolden is the launcher's sample projects file that both parsers read
// (internal/launcher/projects_golden_linux_test.go reads it too).
var projectsGolden = filepath.Join("..", "..", "internal", "launcher", "testdata", "projects.golden")

// readProjectsGolden reads the golden with the layout's account prefixes put
// in, and returns it with its expected entries ("#= ") and its refused lines
// ("#! "). An emptied golden fails.
func readProjectsGolden(t *testing.T, lay hostlayout.Layout) (file []byte, expect [][]string, refused []string) {
	t.Helper()
	b, err := os.ReadFile(projectsGolden)
	if err != nil {
		t.Fatal(err)
	}
	s := strings.NewReplacer("@HOLDER@", lay.HolderUserPrefix, "@WORKLOAD@", lay.WorkloadUserPrefix).Replace(string(b))
	for _, l := range strings.Split(s, "\n") {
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
	return []byte(s), expect, refused
}

// TestProjectsGolden keeps the holder's reader of the launcher's projects file
// in step with the launcher's parser: both read the shared golden.
func TestProjectsGolden(t *testing.T) {
	t.Run("HolderReaderAgrees", func(t *testing.T) {
		lay := hostlayout.Current()
		file, expect, refused := readProjectsGolden(t, lay)
		got, err := parseProjectsFile(file, lay)
		if err != nil {
			t.Fatalf("the golden is refused: %v", err)
		}
		if len(got) != len(expect) {
			t.Errorf("%d projects read, the golden expects %d", len(got), len(expect))
		}
		for _, e := range expect {
			p, ok := got[e[0]]
			if !ok {
				t.Errorf("project %s is not read", e[0])
				continue
			}
			have := []string{p.project, p.holderUser, strconv.FormatUint(uint64(p.holderUID), 10), strconv.FormatUint(uint64(p.holderGID), 10),
				p.workloadUser, strconv.FormatUint(uint64(p.workloadUID), 10), strconv.FormatUint(uint64(p.workloadGID), 10), p.workspace}
			if strings.Join(have, " ") != strings.Join(e, " ") {
				t.Errorf("project %s reads as %v, the golden expects %v", e[0], have, e)
			}
		}
		for _, l := range refused {
			p, err := parseProjectsFile([]byte(l+"\n"), lay)
			if err == nil {
				t.Errorf("the line is taken (%v): %q", p, l)
				continue
			}
			// The error names the rule and the line, never a value.
			for _, v := range []string{"bad", "/srv", "4103", "4203", lay.HolderUserPrefix, lay.WorkloadUserPrefix} {
				if strings.Contains(err.Error(), v) {
					t.Errorf("the refusal of %q names %q: %v", l, v, err)
				}
			}
		}
	})

	// The file's own form: a fault anywhere refuses the whole file, as the
	// launcher refuses it.
	t.Run("FileForm", func(t *testing.T) {
		lay := hostlayout.Current()
		file, _, _ := readProjectsGolden(t, lay)
		good := string(file)
		first := good[strings.Index(good, "project="):]
		first = first[:strings.Index(first, "\n")+1]
		for name, b := range map[string]string{
			"empty":            "",
			"no final LF":      strings.TrimSuffix(good, "\n"),
			"a CR":             strings.Replace(good, "tasks=512\n", "tasks=512\r\n", 1),
			"a NUL":            strings.Replace(good, "# a comment", "# a\x00comment", 1),
			"a project twice":  good + first,
			"a malformed line": good + "project=x\n",
		} {
			if _, err := parseProjectsFile([]byte(b), lay); err == nil {
				t.Errorf("%s: the file is taken", name)
			}
		}
		if got, err := parseProjectsFile([]byte("# only comments\n\n"), lay); err != nil || len(got) != 0 {
			t.Errorf("a file of comments: %v %v", got, err)
		}
		for in, ok := range map[string]bool{"0": true, "18446744073709551615": true, "18446744073709551616": false, "123456789012345678901": false, "01": false, "+1": false, "": false} {
			if canonicalCount(in) != ok {
				t.Errorf("canonicalCount(%q) is %v", in, !ok)
			}
		}
	})
}
