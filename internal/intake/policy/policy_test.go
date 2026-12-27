package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"ataniq/internal/intake"
	"ataniq/internal/intake/verify"
)

// sample is a valid policy. Its marker and login name are neutral words.
func sample() fileJSON {
	return fileJSON{
		Version: 1, Project: "ataniq", Role: "build", TemplateSHA256: strings.Repeat("ab", 32),
		Fetch: fetchJSON{MaxSource: 1 << 30, MaxStaged: 1 << 29, MaxMirror: 8 << 30, TimeoutSeconds: 600},
		Screen: screenJSON{MaxCommits: 5000, MaxBlobBytes: 1 << 20,
			LoginNames: []string{"sample-login"},
			MarkersHex: []string{hex.EncodeToString([]byte("exchange-sample-marker"))}},
		Ordinary:   []string{"/docs/*.md", "/changelog.d/*.md"},
		OwnerFirst: []string{"/tools/owner-only/"},
		Targets:    []string{"feature/*", "accepted/*"},
		Small:      smallJSON{MaxCommits: 50, MaxPaths: 40, MaxPatchBytes: 1 << 20, MaxFileBytes: 1 << 20},
		Gates:      []gateJSON{{Name: "test", Command: "make test"}},
	}
}

func render(t testing.TB, f fileJSON) []byte {
	t.Helper()
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(data, '\n')
}

func mustParse(t *testing.T, data []byte) *Policy {
	t.Helper()
	p, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v\n%s", err, data)
	}
	return p
}

// edit replaces one occurrence of old in data, and fails when there is none.
func edit(t *testing.T, data []byte, old, new string) []byte {
	t.Helper()
	s := string(data)
	if !strings.Contains(s, old) {
		t.Fatalf("%q is not in the sample", old)
	}
	return []byte(strings.Replace(s, old, new, 1))
}

// TestPolicyStrictKeys: the file is read strictly: an unknown key, one that
// differs only in letter case, a key twice, a missing key, a null and bytes
// after the value are errors, at the top and inside.
func TestPolicyStrictKeys(t *testing.T) {
	good := render(t, sample())
	p := mustParse(t, good)
	if p.Project() != "ataniq" || p.Role() != "build" {
		t.Fatalf("sample: %+v", p)
	}
	mustParse(t, append(append([]byte(nil), good...), " \n\t\n"...)) // white space after the value
	refused := map[string][]byte{
		"unknown key":                   edit(t, good, `"version": 1,`, `"version": 1, "comment": "x",`),
		"unknown key inside":            edit(t, good, `"max_source":`, `"max_sources": 1, "max_source":`),
		"unknown key in a gate":         edit(t, good, `"name": "test"`, `"name": "test", "env": "x"`),
		"key twice":                     edit(t, good, `"version": 1,`, `"version": 1, "version": 1,`),
		"key twice inside":              edit(t, good, `"max_paths": 40,`, `"max_paths": 40, "max_paths": 4000,`),
		"key twice in a gate":           edit(t, good, `"name": "test"`, `"name": "test", "name": "other"`),
		"key in another case":           edit(t, good, `"version": 1,`, `"Version": 1,`),
		"key in another case beside it": edit(t, good, `"version": 1,`, `"version": 1, "Ordinary": ["/*"],`),
		"key in another case inside":    edit(t, good, `"max_source":`, `"MAX_SOURCE":`),
		"key with an escape for a case": edit(t, good, `"version": 1,`, `"versio\u004e": 1,`),
		"missing key":                   edit(t, good, `"role": "build",`, ``),
		"missing key inside":            edit(t, good, ",\n    \"timeout_seconds\": 600", ""),
		"null":                          edit(t, good, `"role": "build"`, `"role": null`),
		"null list":                     edit(t, good, "\"login_names\": [\n      \"sample-login\"\n    ]", `"login_names": null`),
		"an object in a list":           edit(t, good, `"/tools/owner-only/"`, `{"pattern": "/tools/owner-only/"}`),
		"a list in a list":              edit(t, good, `"/tools/owner-only/"`, `["/tools/owner-only/"]`),
		"an object for a number":        edit(t, good, `"max_paths": 40`, `"max_paths": {"n": 40}`),
		"trailing bytes":                append(append([]byte(nil), good...), 'x'),
		"a second value":                append(append([]byte(nil), good...), "{}"...),
		"not an object":                 []byte(`[` + string(good) + `]`),
		"empty":                         nil,
		"a string for a number":         edit(t, good, `"max_paths": 40`, `"max_paths": "40"`),
		"a fraction":                    edit(t, good, `"max_paths": 40`, `"max_paths": 40.5`),
		"an exponent":                   edit(t, good, `"max_paths": 40`, `"max_paths": 4e1`),
		"bytes that are not UTF-8":      edit(t, good, `"build"`, "\"bu\xffild\""),
		"a file over 64 KiB":            append(append([]byte(nil), good...), strings.Repeat(" ", MaxFileBytes-len(good)+1)...),
	}
	for name, data := range refused {
		if _, err := Parse(data); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Exactly 64 KiB is still a policy.
	mustParse(t, append(append([]byte(nil), good...), strings.Repeat(" ", MaxFileBytes-len(good))...))
}

// TestPolicyValidation: each rule of the format, refused one at a time, and
// each bound at its edge accepted.
func TestPolicyValidation(t *testing.T) {
	many := func(n int, f func(int) string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = f(i)
		}
		return out
	}
	markerHex := func(n int) string { return strings.Repeat("6d", n) }
	refused := map[string]func(*fileJSON){
		"version 2":                   func(f *fileJSON) { f.Version = 2 },
		"version 0":                   func(f *fileJSON) { f.Version = 0 },
		"empty project":               func(f *fileJSON) { f.Project = "" },
		"project in upper case":       func(f *fileJSON) { f.Project = "Ataniq" },
		"role with a slash":           func(f *fileJSON) { f.Role = "a/b" },
		"short template digest":       func(f *fileJSON) { f.TemplateSHA256 = "ab" },
		"template digest in capitals": func(f *fileJSON) { f.TemplateSHA256 = strings.Repeat("AB", 32) },
		"template digest not hex":     func(f *fileJSON) { f.TemplateSHA256 = strings.Repeat("g", 64) },
		"empty login name":            func(f *fileJSON) { f.Screen.LoginNames = []string{""} },
		"login name with a slash":     func(f *fileJSON) { f.Screen.LoginNames = []string{"a/b"} },
		"login name with a NUL":       func(f *fileJSON) { f.Screen.LoginNames = []string{"a\x00b"} },
		"login name too long":         func(f *fileJSON) { f.Screen.LoginNames = []string{strings.Repeat("n", MaxLoginNameBytes+1)} },
		"too many login names": func(f *fileJSON) {
			f.Screen.LoginNames = many(MaxLoginNames+1, func(i int) string { return fmt.Sprint("n", i) })
		},
		"marker not hex":              func(f *fileJSON) { f.Screen.MarkersHex = []string{"zz" + markerHex(8)} },
		"marker of an odd length":     func(f *fileJSON) { f.Screen.MarkersHex = []string{markerHex(8) + "6"} },
		"marker too short":            func(f *fileJSON) { f.Screen.MarkersHex = []string{markerHex(MinMarkerBytes - 1)} },
		"marker too long":             func(f *fileJSON) { f.Screen.MarkersHex = []string{markerHex(MaxMarkerBytes + 1)} },
		"too many markers":            func(f *fileJSON) { f.Screen.MarkersHex = many(MaxMarkers+1, func(int) string { return markerHex(8) }) },
		"ordinary with a bracket":     func(f *fileJSON) { f.Ordinary = []string{"/docs/[a].md"} },
		"ordinary with a backslash":   func(f *fileJSON) { f.Ordinary = []string{`/docs\a.md`} },
		"ordinary with a dot element": func(f *fileJSON) { f.Ordinary = []string{"/docs/../a.md"} },
		"ordinary with an empty one":  func(f *fileJSON) { f.Ordinary = []string{"/docs//a.md"} },
		"ordinary empty":              func(f *fileJSON) { f.Ordinary = []string{""} },
		"ordinary only a slash":       func(f *fileJSON) { f.Ordinary = []string{"/"} },
		"ordinary folder rule":        func(f *fileJSON) { f.Ordinary = []string{"/docs/"} },
		"ordinary not anchored":       func(f *fileJSON) { f.Ordinary = []string{"*.md"} },
		"ordinary ending in a dot":    func(f *fileJSON) { f.Ordinary = []string{"/docs/a."} },
		"too many ordinary patterns": func(f *fileJSON) {
			f.Ordinary = many(MaxPatterns+1, func(i int) string { return fmt.Sprintf("/d/f%d.md", i) })
		},
		"owner_first with a bracket": func(f *fileJSON) { f.OwnerFirst = []string{"[x]"} },
		"owner_first empty pattern":  func(f *fileJSON) { f.OwnerFirst = []string{""} },
		"too many owner_first": func(f *fileJSON) {
			f.OwnerFirst = many(MaxPatterns+1, func(i int) string { return fmt.Sprintf("/d%d/", i) })
		},
		"no target": func(f *fileJSON) { f.Targets = []string{} },
		"too many targets": func(f *fileJSON) {
			f.Targets = many(MaxTargets+1, func(i int) string { return fmt.Sprintf("t%d/*", i) })
		},
		"target in capitals":           func(f *fileJSON) { f.Targets = []string{"Feature/*"} },
		"target with an empty element": func(f *fileJSON) { f.Targets = []string{"a//b"} },
		"target only a star":           func(f *fileJSON) { f.Targets = []string{"*"} },
		"target star inside":           func(f *fileJSON) { f.Targets = []string{"a/*/b"} },
		"target with a dot":            func(f *fileJSON) { f.Targets = []string{"a.b"} },
		"target a full ref":            func(f *fileJSON) { f.Targets = []string{"refs/heads/a"} },
		"target develop":               func(f *fileJSON) { f.Targets = []string{"feature/*", "develop"} },
		"target below release":         func(f *fileJSON) { f.Targets = []string{"release/*"} },
		"no gate":                      func(f *fileJSON) { f.Gates = []gateJSON{} },
		"too many gates":               func(f *fileJSON) { f.Gates = make([]gateJSON, MaxGates+1); fillGates(f.Gates) },
		"gate name in capitals":        func(f *fileJSON) { f.Gates = []gateJSON{{Name: "Test", Command: "make test"}} },
		"gate with no command":         func(f *fileJSON) { f.Gates = []gateJSON{{Name: "test", Command: ""}} },
		"gate command with a newline":  func(f *fileJSON) { f.Gates = []gateJSON{{Name: "test", Command: "make\ntest"}} },
		"gate name twice":              func(f *fileJSON) { f.Gates = []gateJSON{{Name: "test", Command: "a"}, {Name: "test", Command: "b"}} },
	}
	numbers := map[string]struct {
		field *int64
		ceil  int64
	}{}
	f := sample()
	for name, n := range map[string]struct {
		get  func(*fileJSON) *int64
		ceil int64
	}{
		"fetch.max_source":      {func(f *fileJSON) *int64 { return &f.Fetch.MaxSource }, MaxFetchSource},
		"fetch.max_staged":      {func(f *fileJSON) *int64 { return &f.Fetch.MaxStaged }, MaxFetchStaged},
		"fetch.max_mirror":      {func(f *fileJSON) *int64 { return &f.Fetch.MaxMirror }, MaxFetchMirror},
		"fetch.timeout_seconds": {func(f *fileJSON) *int64 { return &f.Fetch.TimeoutSeconds }, MaxFetchTimeoutSeconds},
		"screen.max_commits":    {func(f *fileJSON) *int64 { return &f.Screen.MaxCommits }, MaxScreenCommits},
		"screen.max_blob_bytes": {func(f *fileJSON) *int64 { return &f.Screen.MaxBlobBytes }, MaxScreenBlobBytes},
		"small.max_commits":     {func(f *fileJSON) *int64 { return &f.Small.MaxCommits }, MaxSmallCommits},
		"small.max_paths":       {func(f *fileJSON) *int64 { return &f.Small.MaxPaths }, MaxSmallPaths},
		"small.max_patch_bytes": {func(f *fileJSON) *int64 { return &f.Small.MaxPatchBytes }, MaxSmallPatchBytes},
		"small.max_file_bytes":  {func(f *fileJSON) *int64 { return &f.Small.MaxFileBytes }, MaxSmallFileBytes},
	} {
		numbers[name] = struct {
			field *int64
			ceil  int64
		}{n.get(&f), n.ceil}
		for _, v := range []int64{0, -1, n.ceil + 1} {
			get, v := n.get, v
			refused[fmt.Sprintf("%s %d", name, v)] = func(f *fileJSON) { *get(f) = v }
		}
	}
	for name, mod := range refused {
		f := sample()
		mod(&f)
		if _, err := Parse(render(t, f)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	// Every bound at its edge.
	for _, n := range numbers {
		*n.field = n.ceil
	}
	f.Screen.LoginNames = many(MaxLoginNames, func(i int) string { return fmt.Sprintf("%0*d", MaxLoginNameBytes/4, i) })
	f.Screen.MarkersHex = many(MaxMarkers, func(int) string { return markerHex(MaxMarkerBytes / 4) })
	f.Screen.MarkersHex[0] = markerHex(MinMarkerBytes)
	f.Ordinary = many(MaxPatterns, func(i int) string { return fmt.Sprintf("/d/f%d.md", i) })
	f.OwnerFirst = many(MaxPatterns, func(i int) string { return fmt.Sprintf("/d%d/", i) })
	f.Targets = many(MaxTargets, func(i int) string { return fmt.Sprintf("t%d/*", i) })
	f.Gates = make([]gateJSON, MaxGates)
	fillGates(f.Gates)
	f.Screen.LoginNames[0] = strings.Repeat("n", MaxLoginNameBytes)
	f.Screen.MarkersHex[1] = markerHex(MaxMarkerBytes)
	p := mustParse(t, render(t, f))
	if got := p.Fetch(); got.MaxSource != MaxFetchSource || got.Timeout != time.Duration(MaxFetchTimeoutSeconds)*time.Second {
		t.Errorf("fetch: %+v", got)
	}
	if got := p.Small(); got != (Small{MaxSmallCommits, MaxSmallPaths, MaxSmallPatchBytes, MaxSmallFileBytes}) {
		t.Errorf("small: %+v", got)
	}
	if got := p.Screen(); got.MaxCommits != MaxScreenCommits || got.MaxBlobBytes != MaxScreenBlobBytes || len(got.LoginNames) != MaxLoginNames {
		t.Errorf("screen: %+v", got)
	}
	if m := p.Markers(); len(m) != MaxMarkers || len(m[0]) != MinMarkerBytes || len(m[1]) != MaxMarkerBytes {
		t.Errorf("markers: %d", len(m))
	}

	// The accessors give copies.
	q := mustParse(t, render(t, sample()))
	q.Screen().LoginNames[0] = "changed"
	q.Markers()[0][0] = 'X'
	q.Gates()[0].Argv[2] = "changed"
	if q.Screen().LoginNames[0] != "sample-login" || string(q.Markers()[0]) != "exchange-sample-marker" || q.Gates()[0].Argv[2] != "make test" {
		t.Error("an accessor gave the policy's own slice")
	}
	if m, ok := q.OwnerFirst().Match("tools/owner-only/x.txt"); !ok || m.Pattern != "/tools/owner-only/" {
		t.Errorf("owner_first is not in the owner-first rules: %+v %v", m, ok)
	}
	if _, ok := q.OwnerFirst().Match("Makefile"); !ok {
		t.Error("the built-in rules are not in the owner-first rules")
	}
}

func fillGates(g []gateJSON) {
	for i := range g {
		g[i] = gateJSON{Name: fmt.Sprintf("gate-%d", i), Command: "true"}
	}
}

// TestPolicyDigest: the digest is the SHA-256 of the bytes read, and one
// blank more changes it.
// TestParseMarkers: a list in a file of its own has the policy's rules.
func TestParseMarkers(t *testing.T) {
	sample := hex.EncodeToString([]byte("exchange-sample-marker"))
	got, err := ParseMarkers([]byte(`{"markers_hex": ["` + sample + `", "` + strings.Repeat("6d", MaxMarkerBytes) + `"]}`))
	if err != nil || len(got) != 2 || string(got[0]) != "exchange-sample-marker" || len(got[1]) != MaxMarkerBytes {
		t.Errorf("%q, %v", got, err)
	}
	for name, text := range map[string]string{
		"nothing":            "",
		"no marker":          `{"markers_hex": []}`,
		"null":               `{"markers_hex": null}`,
		"no key":             `{}`,
		"a key more":         `{"markers_hex": ["` + sample + `"], "x": 1}`,
		"the key twice":      `{"markers_hex": ["` + sample + `"], "markers_hex": ["` + sample + `"]}`,
		"a list alone":       `["` + sample + `"]`,
		"not hex":            `{"markers_hex": ["` + sample + `", "exchange-sample-marker"]}`,
		"a short marker":     `{"markers_hex": ["` + sample[:2*MinMarkerBytes-2] + `"]}`,
		"a long marker":      `{"markers_hex": ["` + strings.Repeat("6d", MaxMarkerBytes+1) + `"]}`,
		"too many":           `{"markers_hex": ["` + strings.Repeat(sample+`","`, MaxMarkers) + sample + `"]}`,
		"a file that is big": `{"markers_hex": ["` + sample + `"]}` + strings.Repeat(" ", MaxFileBytes),
	} {
		if got, err := ParseMarkers([]byte(text)); err == nil || got != nil || strings.Contains(err.Error(), "sample") {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}

func TestPolicyDigest(t *testing.T) {
	data := render(t, sample())
	p := mustParse(t, data)
	sum := sha256.Sum256(data)
	if p.Digest() != hex.EncodeToString(sum[:]) {
		t.Errorf("digest %s", p.Digest())
	}
	blank := mustParse(t, edit(t, data, `"version": 1,`, `"version": 1 ,`))
	if blank.Digest() == p.Digest() {
		t.Error("one blank more does not change the digest")
	}
	if !reflect.DeepEqual(blank.Gates(), p.Gates()) || blank.Project() != p.Project() {
		t.Error("the blank changed the policy")
	}
	if strings.ToLower(p.Digest()) != p.Digest() || len(p.Digest()) != 64 {
		t.Errorf("digest %q is not lower-case hex", p.Digest())
	}
}

// TestPolicyVerdict: one reason at a time, several together, and the clean
// case.
func TestPolicyVerdict(t *testing.T) {
	p := mustParse(t, render(t, sample()))
	clean := func() VerdictInput {
		return VerdictInput{
			Flags: map[intake.FlagKind]int{}, Commits: 3, Paths: 2, PatchBytes: 100, LargestNewFile: 10,
			TargetRef: "refs/heads/feature/one", Passed: true, PassGates: p.Gates(),
		}
	}
	type f = Finding
	cases := []struct {
		name string
		mod  func(*VerdictInput)
		want []Finding
	}{
		{"clean", func(*VerdictInput) {}, nil},
		{"no flags map", func(in *VerdictInput) { in.Flags = nil }, nil},
		{"at every bound", func(in *VerdictInput) {
			in.Commits, in.Paths, in.PatchBytes, in.LargestNewFile = 50, 40, 1<<20, 1<<20
		}, nil},
		{"flagged", func(in *VerdictInput) {
			in.Flags = map[intake.FlagKind]int{intake.FlagExecConfig: 2, intake.FlagSymlink: 1, intake.FlagHistory: 0}
		}, []Finding{f{ReasonFlagged, 3}}},
		{"a negative count of flags", func(in *VerdictInput) { in.Flags = map[intake.FlagKind]int{intake.FlagOddPath: -4} },
			[]Finding{f{ReasonFlagged, 1}}},
		{"binary", func(in *VerdictInput) { in.Binary = 2 }, []Finding{f{ReasonBinary, 2}}},
		{"too many commits", func(in *VerdictInput) { in.Commits = 51 }, []Finding{f{ReasonTooLarge, 1}}},
		{"too many paths", func(in *VerdictInput) { in.Paths = 41 }, []Finding{f{ReasonTooLarge, 1}}},
		{"too much patch", func(in *VerdictInput) { in.PatchBytes = 1<<20 + 1 }, []Finding{f{ReasonTooLarge, 1}}},
		{"too large a file", func(in *VerdictInput) { in.LargestNewFile = 1<<20 + 1 }, []Finding{f{ReasonTooLarge, 1}}},
		{"a negative size", func(in *VerdictInput) { in.PatchBytes = -1 }, []Finding{f{ReasonTooLarge, 1}}},
		{"over every bound", func(in *VerdictInput) {
			in.Commits, in.Paths, in.PatchBytes, in.LargestNewFile = 51, 41, 1<<20+1, 1<<20+1
		}, []Finding{f{ReasonTooLarge, 4}}},
		{"target develop", func(in *VerdictInput) { in.TargetRef = "refs/heads/develop" }, []Finding{f{ReasonTarget, 1}}},
		{"target not on the list", func(in *VerdictInput) { in.TargetRef = "refs/heads/other/one" }, []Finding{f{ReasonTarget, 1}}},
		{"target a short name", func(in *VerdictInput) { in.TargetRef = "feature/one" }, []Finding{f{ReasonTarget, 1}}},
		{"other argv", func(in *VerdictInput) {
			in.PassGates = []verify.Gate{{Name: "test", Argv: []string{"/bin/sh", "-c", "make check"}}}
		}, []Finding{f{ReasonGates, 1}}},
		{"other name", func(in *VerdictInput) {
			in.PassGates = []verify.Gate{{Name: "check", Argv: []string{"/bin/sh", "-c", "make test"}}}
		}, []Finding{f{ReasonGates, 1}}},
		{"one gate more", func(in *VerdictInput) {
			in.PassGates = append(p.Gates(), verify.Gate{Name: "more", Argv: []string{"true"}})
		}, []Finding{f{ReasonGates, 1}}},
		{"no gates", func(in *VerdictInput) { in.PassGates = nil }, []Finding{f{ReasonGates, 1}}},
		{"no pass", func(in *VerdictInput) { in.Passed = false }, []Finding{f{ReasonNoPass, 1}}},
		{"no pass and other gates", func(in *VerdictInput) { in.Passed, in.PassGates = false, nil }, []Finding{f{ReasonNoPass, 1}}},
		{"everything but no-pass, in order", func(in *VerdictInput) {
			in.Flags = map[intake.FlagKind]int{intake.FlagSubmodule: 1}
			in.Binary, in.Commits, in.TargetRef, in.PassGates = 1, 99, "refs/heads/master", nil
		}, []Finding{f{ReasonFlagged, 1}, f{ReasonBinary, 1}, f{ReasonTooLarge, 1}, f{ReasonTarget, 1}, f{ReasonGates, 1}}},
		{"flagged and no pass", func(in *VerdictInput) {
			in.Flags = map[intake.FlagKind]int{intake.FlagAliased: 1}
			in.Passed = false
		}, []Finding{f{ReasonFlagged, 1}, f{ReasonNoPass, 1}}},
	}
	for _, c := range cases {
		in := clean()
		c.mod(&in)
		v := p.Verdict(in)
		if !reflect.DeepEqual(v.Reasons, c.want) {
			t.Errorf("%s: reasons %+v, want %+v", c.name, v.Reasons, c.want)
		}
		if v.Ordinary != (len(c.want) == 0) {
			t.Errorf("%s: ordinary %v with reasons %+v", c.name, v.Ordinary, v.Reasons)
		}
	}
}

// TestPolicyLongBranchesAreNeverTargets: develop, master, main and the
// branches below release/ and hotfix/ are refused as a target pattern and as
// what a pattern could match, and TargetAllowed takes the full ref only, with
// NAME/* matching exactly one more element.
func TestPolicyLongBranchesAreNeverTargets(t *testing.T) {
	for _, pat := range []string{"develop", "master", "main", "release/1", "hotfix/1",
		"release/*", "hotfix/*", "release/1/*", "hotfix/a/*", "develop/*", "master/*", "main/*"} {
		f := sample()
		f.Targets = []string{"feature/*", pat}
		if _, err := Parse(render(t, f)); err == nil {
			t.Errorf("target pattern %q accepted", pat)
		}
	}
	f := sample()
	f.Targets = []string{"feature/*", "accepted/*", "one", "rel/*", "releases/*", "hotfixes"}
	p := mustParse(t, render(t, f))
	for _, ref := range []string{"develop", "master", "main", "release/1", "hotfix/1"} {
		for _, r := range []string{"refs/heads/" + ref, ref} {
			if p.TargetAllowed(r) {
				t.Errorf("%q is allowed", r)
			}
		}
	}
	for ref, want := range map[string]bool{
		"refs/heads/feature/one":    true,
		"refs/heads/accepted/one":   true,
		"refs/heads/one":            true,
		"refs/heads/rel/1":          true,
		"refs/heads/releases/1":     true,
		"refs/heads/hotfixes":       true,
		"accepted/one":              false, // a short name
		"refs/heads/accepted/a/b":   false, // NAME/* is one element more
		"refs/heads/accepted":       false,
		"refs/heads/accepted/":      false,
		"refs/heads/develop/x":      false,
		"refs/heads/feature/One":    false,
		"refs/heads/feature/a.b":    false,
		"refs/heads/feature/a_b":    false,
		"refs/heads/feature/a b":    false,
		"refs/heads/feature/a-b-1":  true,
		"refs/heads/feature/é":      false,
		"refs/heads/feature/*":      false,
		"refs/heads/other/one":      false,
		"refs/heads/one/two":        false,
		"refs/leads/feature/one":    false,
		"refs/tags/feature/one":     false,
		"refs/heads/feature//one":   false,
		"refs/heads/":               false,
		"":                          false,
		"refs/heads/hotfixes/one":   false,
		"refs/heads/feature/one\n":  false,
		"refs/heads/feature/one/":   false,
		"refs/heads/feature/../one": false,
	} {
		if got := p.TargetAllowed(ref); got != want {
			t.Errorf("TargetAllowed(%q) = %v, want %v", ref, got, want)
		}
	}
}

// TestPolicyLimitsOnlyLower: a flag may lower a number of the policy, never
// raise it; no flag means the policy's number.
func TestPolicyLimitsOnlyLower(t *testing.T) {
	for _, c := range []struct {
		flag, policy, want int64
		ok                 bool
	}{
		{0, 50, 50, true},
		{1, 50, 1, true},
		{49, 50, 49, true},
		{50, 50, 50, true},
		{51, 50, 0, false},
		{-1, 50, 0, false},
		{1 << 62, 50, 0, false},
	} {
		got, err := Lower("max-commits", c.flag, c.policy)
		if (err == nil) != c.ok || (c.ok && got != c.want) {
			t.Errorf("Lower(%d, %d) = %d, %v", c.flag, c.policy, got, err)
		}
		if err != nil && !strings.Contains(err.Error(), "--max-commits") {
			t.Errorf("the error does not name the flag: %v", err)
		}
	}
}

// TestPolicyGateValue: the gates are what verify.ShellGate gives for each
// name and command, in order, and the plan digest is theirs.
func TestPolicyGateValue(t *testing.T) {
	f := sample()
	f.Gates = []gateJSON{{Name: "doctor", Command: "make doctor"}, {Name: "test", Command: "sh scripts/go-tool.sh test ./... -run 'A|B'"}}
	p := mustParse(t, render(t, f))
	var want []verify.Gate
	for _, g := range f.Gates {
		sg, err := verify.ShellGate(g.Name, g.Command)
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, sg)
	}
	if got := p.Gates(); !reflect.DeepEqual(got, want) {
		t.Errorf("gates %+v, want %+v", got, want)
	}
	if p.PlanDigest() != verify.PlanDigest(want) {
		t.Error("the plan digest is not the gates'")
	}
}

// TestPolicyOrdinaryMatchesWholePathsOnly: an ordinary pattern matches a
// whole path, element for element, byte for byte; an unanchored pattern and a
// folder rule are refused for the list; an odd path is never ordinary.
func TestPolicyOrdinaryMatchesWholePathsOnly(t *testing.T) {
	list := func(patterns ...string) func(string) bool {
		t.Helper()
		f := sample()
		f.Ordinary = append([]string{}, patterns...)
		return mustParse(t, render(t, f)).Ordinary()
	}
	cases := []struct {
		patterns []string
		path     string
		want     bool
	}{
		{[]string{"/docs/*.md"}, "docs/a.md", true},
		{[]string{"/changelog.d/*.md"}, "changelog.d/a.md", true},
		{[]string{"/x/*.md"}, "x/y.md", true},
		{[]string{"/*.md"}, "a.md", true},
		{[]string{"/docs/?.md"}, "docs/a.md", true},
		{[]string{"/docs/*.md"}, "docs/a.md/b_test.go", false},
		{[]string{"/changelog.d/*.md"}, "changelog.d/a.md/x.go", false},
		{[]string{"/*.md"}, "a.md/run", false},
		{[]string{"/*.md"}, "x/y.md", false},
		{[]string{"/docs/*.md"}, "docs/sub/a.md", false},
		{[]string{"/docs/*.md"}, "DOCS/a.md", false},
		{[]string{"/docs/*.md"}, "docs/a.MD", false},
		{[]string{"/docs/*.md"}, "x/docs/a.md", false},
		{[]string{"/docs/*.md"}, "docs/a.md.", false},
		{[]string{"/docs/*.md"}, "docs/a.md ", false},
		{[]string{"/docs/*.md"}, "docs/a:b.md", false},
		{[]string{"/docs/*.md"}, "docs/a\u200b.md", false},
		{[]string{"/docs/*.md"}, "docs/a\xff.md", false},
		{[]string{"/docs/*.md"}, "docs/a~1.md", false},
		{[]string{"/docs/*.md"}, "/docs/a.md", false},
		{[]string{"/docs/*.md"}, "docs//a.md", false},
		{[]string{"/docs/*.md"}, "docs/./a.md", false},
		{[]string{"/docs/*.md"}, "docs/../a.md", false},
		{[]string{"/docs/*.md"}, "docs/a.md/", false},
		{[]string{"/docs/*.md"}, "", false},
		{[]string{"/docs/*.md"}, "docs", false},
		{[]string{"/docs/*.md", "/changelog.d/*.md"}, "changelog.d/b.md", true},
		{nil, "docs/a.md", false},
	}
	for _, c := range cases {
		if got := list(c.patterns...)(c.path); got != c.want {
			t.Errorf("under %q, %q ordinary = %v, want %v", c.patterns, c.path, got, c.want)
		}
	}
	for _, bad := range []string{"*.md", "docs/*.md", "/docs/", "/docs/*/", "*"} {
		f := sample()
		f.Ordinary = []string{bad}
		if _, err := Parse(render(t, f)); err == nil {
			t.Errorf("ordinary pattern %q accepted", bad)
		}
	}
}
