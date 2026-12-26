package versions

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLookup(t *testing.T) {
	for _, g := range [][3]string{{"claude", "2.1.325", "claude-code"}, {"claude", "2.1.351", "claude-code"}, {"codex", "0.169", "codex"}, {"codex", "0.169.0", "codex"}} {
		e, ok := Lookup(g[0], g[1])
		if !ok || e.Runtime != g[0] || e.App != g[2] {
			t.Errorf("Lookup(%q, %q) = %+v, %v; want the %s entry with app %s", g[0], g[1], e, ok, g[0], g[2])
		}
	}
}

func TestLookupRefusesUntested(t *testing.T) {
	for _, b := range [][2]string{
		{"", ""}, {"claude", ""}, {"", "2.1.325"}, {"claude", "2.1.326"}, {"claude", "2.1.330"}, {"claude", "2.1"},
		{"claude", "2.1.325 "}, {"claude", "0.169"}, {"codex", "2.1.325"}, {"codex", "0.169.1"},
		{"codex", "0.170"}, {"codex", "0.16"}, {"codex", "0.169.00"}, {"gemini", "1"},
		{"Claude", "2.1.325"}, {"claude-code", "2.1.325"}, {"codex", "v0.169"}, {"codex", "0.169."},
		{"claude", "2.1.350"}, {"claude", "2.1.352"}, {"claude", "2.1.351 "},
	} {
		if e, ok := Lookup(b[0], b[1]); ok {
			t.Errorf("Lookup(%q, %q) found %+v, want it refused", b[0], b[1], e)
		}
	}
}

func TestTested(t *testing.T) {
	got := Tested()
	want := []Entry{
		{Runtime: "claude", Version: "2.1.325", App: "claude-code", Fixtures: "claude-2.1.325", Recordings: recordings, IdleWithoutReport: true},
		{Runtime: "codex", Version: "0.169", Aliases: []string{"0.169.0"}, App: "codex", Fixtures: "codex-0.169", Recordings: recordings},
		{Runtime: "claude", Version: "2.1.351", App: "claude-code", Fixtures: "claude-2.1.351", Recordings: recordings},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Tested() = %+v, want %+v", got, want)
	}
	// Tested and Lookup describe one table: every spelling is found, and
	// finds its own entry.
	for _, e := range got {
		for _, v := range e.Spellings() {
			f, ok := Lookup(e.Runtime, v)
			if !ok || !reflect.DeepEqual(f, e) {
				t.Errorf("Lookup(%q, %q) = %+v, %v; want %+v", e.Runtime, v, f, ok, e)
			}
		}
	}
}

func TestResultsAreCopies(t *testing.T) {
	got := Tested()
	got[1].Aliases[0] = "changed"
	got[0].Version = "changed"
	got[0].Recordings[0] = "changed"
	if again := Tested(); !reflect.DeepEqual(again[1].Aliases, []string{"0.169.0"}) || again[0].Version != "2.1.325" || again[0].Recordings[0] == "changed" {
		t.Fatalf("Tested() shares memory with the table: %+v", again)
	}
	e, _ := Lookup("codex", "0.169")
	e.Aliases[0] = "changed"
	if _, ok := Lookup("codex", "0.169.0"); !ok {
		t.Fatal("Lookup shares memory with the table")
	}
}

// TestTableIsWellFormed checks what the lookups rely on: a runtime and a
// version are never empty, and no spelling belongs to two entries of a runtime.
func TestTableIsWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for _, e := range Tested() {
		if e.Runtime == "" || e.Version == "" || e.App == "" || e.Fixtures == "" {
			t.Errorf("entry %+v has an empty field", e)
		}
		for _, v := range e.Spellings() {
			if v == "" || strings.TrimSpace(v) != v {
				t.Errorf("%s: spelling %q is empty or padded", e.Runtime, v)
			}
			k := e.Runtime + " " + v
			if seen[k] {
				t.Errorf("%s %s is listed twice", e.Runtime, v)
			}
			seen[k] = true
		}
	}
}

// TestFixturesExist checks that every entry's fixture folder and recordings
// are in the repository: a version is listed only with the fixtures it was
// recorded as.
func TestFixturesExist(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	for _, e := range Tested() {
		dir := filepath.Join(root, "internal", "inject", "screen", "testdata", e.Fixtures)
		ents, err := os.ReadDir(dir)
		if err != nil {
			t.Errorf("%s %s: fixture folder: %v", e.Runtime, e.Version, err)
			continue
		}
		if len(ents) == 0 {
			t.Errorf("%s %s: fixture folder %s is empty", e.Runtime, e.Version, dir)
		}
		if want := e.Runtime + "-" + e.Version; e.Fixtures != want {
			t.Errorf("%s %s: fixture set %q, want the folder name %q the replay tests expect", e.Runtime, e.Version, e.Fixtures, want)
		}
		if len(e.Recordings) == 0 {
			t.Errorf("%s %s: no recordings listed", e.Runtime, e.Version)
		}
		for _, r := range e.Recordings {
			if fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(r))); err != nil || fi.IsDir() || fi.Size() == 0 {
				t.Errorf("%s %s: recording %s is not a non-empty file (%v)", e.Runtime, e.Version, r, err)
			}
		}
	}
}

// TestEveryFixtureFolderIsListed checks the other way: a folder of recorded
// screens that no entry names is a recording nothing reads.
func TestEveryFixtureFolderIsListed(t *testing.T) {
	root := filepath.Join("..", "screen", "testdata")
	ents, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, e := range Tested() {
		listed[e.Fixtures] = true
	}
	for _, d := range ents {
		if d.IsDir() && !listed[d.Name()] {
			t.Errorf("screen/testdata/%s is a fixture folder no table entry names", d.Name())
		}
	}
}

// noKeyClaims are the places where docs/lead-injection.md says that no version has a
// removal key, with each line break as a blank.
var noKeyClaims = []string{
	"That is switched off for every version",
	"the removal key of the version, which is empty for every version",
	"(`ClearKey`, empty for every version;",
	"a version with a removal key, and none has one yet",
	"and that key is empty for every version",
	"**How a version gets a key.** No version has one yet.",
	"No version has a removal key, so none is written today.",
}

// clearKeyDrift returns the claims of noKeyClaims that do not fit the entries: each
// that the guide still makes when an entry has a ClearKey, and each that it no longer
// makes in these words when none has.
func clearKeyDrift(entries []Entry, guide string) []string {
	guide = strings.Join(strings.Fields(guide), " ")
	set := false
	for _, e := range entries {
		set = set || e.ClearKey != ""
	}
	var drift []string
	for _, claim := range noKeyClaims {
		if strings.Contains(guide, claim) == set {
			drift = append(drift, claim)
		}
	}
	return drift
}

// TestClearKeyMatchesGuide: no entry has a ClearKey while the guide says that no
// version has one. TestClearKeyEmpty is changed when a key is set. This one is not: it
// then asks for the guide to be changed too.
func TestClearKeyMatchesGuide(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "lead-injection.md"))
	if err != nil {
		t.Fatal(err)
	}
	guide := string(raw)
	for _, claim := range clearKeyDrift(Tested(), guide) {
		t.Errorf("docs/lead-injection.md and the ClearKey of the table do not agree on %q: change the guide with the key, or noKeyClaims with the words of the guide", claim)
	}
	// It would see a key in any one entry, and a claim that was left.
	keyed := append(Tested(), Entry{Runtime: "claude", Version: "1", ClearKey: ctrlU})
	if got := clearKeyDrift(keyed, guide); !reflect.DeepEqual(got, noKeyClaims) {
		t.Errorf("with a key in the table the test finds %q, want every claim", got)
	}
	if got := clearKeyDrift(keyed, "one\nNo version has a removal\n  key, so none is written today."); len(got) != 1 {
		t.Errorf("with a key and one claim left the test finds %q", got)
	}
	if got := clearKeyDrift(keyed, "a guide without a claim"); got != nil {
		t.Errorf("with a key and no claim left the test finds %q", got)
	}
}

// TestClearKeyEmpty holds that no version has a key that removes text, and what
// the table's check lets one be. To set a key is a deliberate change of this
// test, made together with the recorded screens of the removal.
func TestClearKeyEmpty(t *testing.T) {
	for _, e := range Tested() {
		if e.ClearKey != "" {
			t.Errorf("%s %s has the clear key %q, want none", e.Runtime, e.Version, e.ClearKey)
		}
	}
	for _, c := range []struct {
		runtime, key string
		ok           bool
	}{
		{"claude", "", true},
		{"claude", "\x15", true},
		{"claude", "\x15\x15", false},
		{"claude", "\x15\r", false},
		{"claude", " \x15", false},
		{"claude", "\r", false},
		{"claude", "\x03", false},
		{"claude", "\x17", false},
		{"claude", "\x1b", false},
		{"claude", "\x7f", false},
		{"claude", "u", false},
		{"claude", "^U", false},
		{"claude", " ", false},
		{"codex", "", true},
		{"codex", "\x15", false},
		{"", "\x15", false},
	} {
		if got := (Entry{Runtime: c.runtime, ClearKey: c.key}).clearKeyOK(); got != c.ok {
			t.Errorf("runtime %q, clear key %q: the check says %v, want %v", c.runtime, c.key, got, c.ok)
		}
	}

	// Lookup asks the check, for every spelling of an entry.
	saved := table
	t.Cleanup(func() { table = saved })
	table = []Entry{
		{Runtime: "claude", Version: "1", Aliases: []string{"1.0"}, ClearKey: "\x15\r"},
		{Runtime: "claude", Version: "2", ClearKey: "\x15"},
		{Runtime: "codex", Version: "3", ClearKey: "\x15"},
	}
	for _, c := range []struct {
		runtime, version string
		ok               bool
	}{{"claude", "1", false}, {"claude", "1.0", false}, {"claude", "2", true}, {"codex", "3", false}} {
		if e, ok := Lookup(c.runtime, c.version); ok != c.ok {
			t.Errorf("Lookup(%q, %q) = %+v, %v; want found=%v", c.runtime, c.version, e, ok, c.ok)
		}
	}
}
