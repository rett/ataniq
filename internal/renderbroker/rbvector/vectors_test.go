package rbvector

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const vectors = "../testdata/render-broker/vectors"

func read(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func catalog(t *testing.T) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, dir := range []string{"flux-3-1", "qargi"} {
		matches, err := filepath.Glob(filepath.Join(vectors, dir, "*.json"))
		if err != nil || len(matches) == 0 {
			t.Fatalf("vector files in %s: %v", dir, err)
		}
		for _, path := range matches {
			name := strings.TrimSuffix(filepath.Base(path), ".json")
			if files[name] != "" {
				t.Fatalf("duplicate case %s", name)
			}
			files[name] = path
		}
	}
	return files
}

func loadCase(t *testing.T, name, path string) *Case {
	t.Helper()
	c, err := Parse(read(t, path))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if c.Name != name || (filepath.Base(filepath.Dir(path)) == "flux-3-1") != (c.Side == "broker") {
		t.Fatalf("%s: unexpected case %s, side %s", path, c.Name, c.Side)
	}
	return c
}

func TestVectorParse(t *testing.T) {
	index := read(t, filepath.Join(vectors, "flux-3-1/cases.md"))
	files := catalog(t)
	rows := regexp.MustCompile("(?m)^\\| `([^`]+)\\.json` \\|").FindAllSubmatch(index, -1)
	count := map[string]int{}
	seen := map[string]bool{}
	var events, checks int
	for _, row := range rows {
		name := string(row[1])
		path, ok := files[name]
		if !ok || seen[name] {
			t.Fatalf("missing or duplicate cases.md entry %s", name)
		}
		seen[name] = true
		c := loadCase(t, name, path)
		count[filepath.Base(filepath.Dir(path))]++
		events += len(c.Events)
		checks += len(c.Qargi)
		if c.Side == "qargi-verifier-set" {
			line := regexp.MustCompile("(?m)^\\| `" + regexp.QuoteMeta(name) + "\\.json` \\| ([0-9]+) correctly signed malformed receipts").FindSubmatch(index)
			if len(line) != 2 || string(line[1]) != strconv.Itoa(len(c.Qargi)) {
				t.Fatalf("%s count %d differs from cases.md", name, len(c.Qargi))
			}
		}
	}
	for name := range files {
		if !seen[name] {
			t.Errorf("case missing from cases.md: %s", name)
		}
	}
	t.Logf("cases.md: %d broker cases (%d events), %d qargi cases (%d checks), %d files", count["flux-3-1"], events, count["qargi"], checks, len(rows))
}

// The inventories use full case names. Several historic numeric IDs repeat.
func inventory(t *testing.T, path string, columns int, files map[string]string) map[string]string {
	t.Helper()
	list := map[string]string{}
	prev := ""
	for line, s := range strings.Split(string(read(t, path)), "\n") {
		s = strings.TrimSpace(s)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		f := strings.Fields(s)
		if len(f) != columns {
			t.Fatalf("%s:%d: expected %d columns", path, line+1, columns)
		}
		name := f[0]
		if _, ok := files[name]; !ok {
			t.Fatalf("%s:%d: unknown case %q", path, line+1, name)
		}
		if _, ok := list[name]; ok {
			t.Fatalf("%s:%d: duplicate case %q", path, line+1, name)
		}
		if columns == 2 && name <= prev {
			t.Fatalf("%s:%d: out of order: %s", path, line+1, name)
		}
		list[name] = f[len(f)-1]
		prev = name
	}
	return list
}

func TestCaseOwners(t *testing.T) {
	files := catalog(t)
	owners := inventory(t, "case_owners.txt", 2, files)
	rows := strings.Fields("A7 A8 A9 A10 A11a A11b A11c A12 A13 A14a A14b A14c A15a A15b A15c A16 A17a A17b")
	for name, path := range files {
		row := owners[name]
		if !slices.Contains(rows, row) {
			t.Errorf("%s: missing or unknown row %q", name, row)
		}
		if (filepath.Base(filepath.Dir(path)) == "qargi") != (row == "A16") {
			t.Errorf("%s: invalid qargi ownership %q", name, row)
		}
	}
	if len(inventory(t, "divergence.txt", 1, files)) != 0 {
		t.Fatal("revision 16 has no approved divergences")
	}
}

func TestVectors(t *testing.T) {
	files := catalog(t)
	fail := inventory(t, "expected_fail.txt", 1, files)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		t.Run(name, func(t *testing.T) {
			c := loadCase(t, name, files[name])
			var err error
			if c.Side == "broker" {
				err = RunBroker(c, newStateBroker)
				// The answers matched byte for byte, so these are the
				// receipts the broker returned, history reads included:
				// each must pass qargi's verifier (formats.md section 12).
				if err == nil {
					_, err = qargiCompose(c.Events, c.Answers, qvBrokerKey(t))
				}
			} else {
				err = RunQargi(c, qargiCheck)
			}
			_, listed := fail[name]
			switch {
			case errors.Is(err, ErrHarness):
				t.Fatal(err)
			case err == nil && listed:
				t.Fatal("case now passes: remove it from expected_fail.txt")
			case err != nil && !listed:
				t.Fatal(err)
			case err != nil:
				t.Logf("expected failure: %v", err)
			}
		})
	}
}

func TestVectorParseClosed(t *testing.T) {
	wire := read(t, filepath.Join(vectors, "flux-3-1/01-valid-request.json"))
	for _, edit := range [][2]string{
		{`"vector":`, `"extra": 1, "vector":`},
		{`"kind": "launch"`, `"kind": "lAunch"`},
		{`"kind": "qualify"`, `"kind": "qualify", "defer": true`},
		{`"decision_burst":`, `"unknown_limit":`},
		{`"op": "submit",` + "\n" + `            "response"`, `"op": "crash", "at": "elsewhere", "response"`},
		{`"auth_header":`, `"authorization":`},
		{`"answer": "qualified"`, `"answer": "almost-qualified"`},
	} {
		bad := bytes.Replace(wire, []byte(edit[0]), []byte(edit[1]), 1)
		if bytes.Equal(wire, bad) {
			t.Fatalf("missing mutation target %s", edit[0])
		}
		if _, err := Parse(bad); err == nil {
			t.Errorf("accepted %s", edit[1])
		}
	}
}

func TestVectorParseComparison(t *testing.T) {
	c := loadCase(t, "01-valid-request", filepath.Join(vectors, "flux-3-1/01-valid-request.json"))
	for _, answer := range c.Answers {
		w, _ := json.MarshalIndent(answer, "", " ")
		if err := compareObjects(answer, json.RawMessage(w)); err != nil {
			t.Fatal(err)
		}
		for k := range answer {
			changed := maps.Clone(answer)
			delete(changed, k)
			if err := compareObjects(answer, changed); err == nil {
				t.Errorf("ignored missing %s", k)
			}
		}
		out := answer["outbound"].([]any)
		if len(out) == 0 {
			continue
		}
		for k := range out[0].(Object) {
			first := maps.Clone(out[0].(Object))
			first[k] = fmt.Sprint(first[k], "-changed")
			changed := maps.Clone(answer)
			changed["outbound"] = append([]any{first}, out[1:]...)
			if err := compareObjects(answer, changed); err == nil {
				t.Errorf("ignored outbound.%s", k)
			}
		}
	}
}
