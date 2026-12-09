package rbrecord

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// Read only the code column, deduplicating codes used for multiple answers.
func TestCodeTable(t *testing.T) {
	spec, err := os.ReadFile("../testdata/render-broker/formats.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(spec), "## 10. Codes\n")
	table, _, end := strings.Cut(section, "\n## 11.")
	if !found || !end {
		t.Fatal("missing §10")
	}
	codeName := regexp.MustCompile("`([A-Z_]+)`")
	want := map[Code]bool{}
	for _, row := range strings.Split(table, "\n") {
		cols := strings.Split(row, "|")
		if len(cols) < 4 {
			continue
		}
		for _, m := range codeName.FindAllStringSubmatch(cols[1], -1) {
			c := Code(m[1])
			want[c] = true
			if !c.Listed() {
				t.Errorf("missing code %q", c)
			}
		}
	}
	if len(want) == 0 {
		t.Fatal("empty §10 table")
	}
	for c := range listedCodes {
		if !want[c] {
			t.Errorf("unlisted code %q", c)
		}
	}
}
