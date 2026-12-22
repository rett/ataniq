package tests

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

// The render pair in the waiver draft of the dev configuration kit
// (qualification/devlaunch/prepare.sh): builds holds both executables of the
// pair or neither (the record rule of internal/activation), so the draft pins
// both when the launcher's digests file pins both exactly once, neither when it
// pins neither, and is not made, with its reason, when the file pins one of them
// only, one of them twice or one with a digest that is not 64 lower-case hex
// digits. The samples are prepare-self-test/waiver (the pair and the refusals)
// and prepare-self-test/full (no pair).

const devLaunchKitWaiverSamples = devLaunchKitSamples + "/waiver"

// devLaunchKitRenderNames are the members of builds that name the pair, with the
// names dev.names gives their executables in the digests file.
var devLaunchKitRenderNames = [][2]string{{"ataniq-render", "RENDER_EXE"}, {"ataniq-render-witness", "RENDER_WITNESS_EXE"}}

// devLaunchKitWaiverCases are the folders of the refusals of the samples.
func devLaunchKitWaiverCases(t *testing.T) []string {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(root(t), devLaunchKitWaiverSamples, "bad"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	want := []string{"render-only", "render-short-digest", "render-twice", "witness-only", "witness-twice"}
	if !slices.Equal(out, want) {
		t.Fatalf("the waiver refusal samples are %v, want %v", out, want)
	}
	return out
}

// devLaunchKitWaiverWrite makes the full sample root with the digests file of
// digestsRel (a path below the samples; "" keeps the full sample's) and runs the
// sample write over it. It returns the output folder and the text of the run.
func devLaunchKitWaiverWrite(t *testing.T, digestsRel string) (out, text string) {
	t.Helper()
	devLaunchKitUnprivileged(t)
	r := devLaunchKitRoot(t, "full")
	if digestsRel != "" {
		dst := r + devLaunchKitNameMap(t)["LAUNCHER_DIGESTS"]
		if err := os.WriteFile(dst, devLaunchKitRead(t, devLaunchKitSamples+"/"+digestsRel), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out = r + "/out"
	text, code, called := devLaunchKitSampleRun(t, r, out, "full")
	if code != 0 || !strings.HasSuffix(text, "write: ok\n") {
		t.Fatalf("the sample write of %q exited %d:\n%s", digestsRel, code, text)
	}
	devLaunchKitNoCalls(t, called, "the sample write")
	return out, text
}

// devLaunchKitBuildsOf returns the members of builds of a draft, with the
// order they are written in.
func devLaunchKitBuildsOf(t *testing.T, draft []byte) (names []string, hashes map[string]string) {
	t.Helper()
	var w struct {
		Builds map[string]string `json:"builds"`
	}
	if err := json.Unmarshal(draft, &w); err != nil {
		t.Fatal(err)
	}
	hashes = w.Builds
	// The order of the members in the bytes: the position of each name.
	for n := range w.Builds {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		return bytes.Index(draft, []byte(`"`+names[i]+`":"`)) < bytes.Index(draft, []byte(`"`+names[j]+`":"`))
	})
	return names, hashes
}

// devLaunchKitDigestOf is the digest the digests file of a sample pins for name.
func devLaunchKitDigestOf(t *testing.T, rel, name string) string {
	t.Helper()
	var got []string
	for _, line := range strings.Split(strings.TrimSpace(string(devLaunchKitRead(t, rel))), "\n") {
		if f := strings.Split(line, "  "); len(f) == 2 && f[1] == name {
			got = append(got, f[0])
		}
	}
	if len(got) != 1 {
		t.Fatalf("%s pins %s %d times, want once", rel, name, len(got))
	}
	return got[0]
}

func devLaunchKitWaiverPair(t *testing.T) {
	names := devLaunchKitNameMap(t)
	out, _ := devLaunchKitWaiverWrite(t, "waiver/pair/digests")
	got := devLaunchKitReadPath(t, filepath.Join(out, "waiver.draft.json"))
	if want := devLaunchKitRead(t, devLaunchKitWaiverSamples+"/pair/waiver.draft.json"); !bytes.Equal(got, want) {
		t.Errorf("the draft differs from its golden:\n%s\n%s", got, want)
	}
	if bytes.Count(got, []byte("\n")) != 1 || !bytes.HasSuffix(got, []byte("}\n")) {
		t.Error("the draft is not one line and one LF")
	}
	// Canonical: the members sorted, no white space, as the reader of
	// internal/activation requires.
	var d map[string]any
	if err := json.Unmarshal(got, &d); err != nil {
		t.Fatal(err)
	}
	if canon, err := json.Marshal(d); err != nil || string(canon) != strings.TrimSuffix(string(got), "\n") {
		t.Errorf("the draft is not its own canonical form (%v):\n%s\n%s", err, canon, got)
	}
	members, hashes := devLaunchKitBuildsOf(t, got)
	wantMembers := []string{"ataniq-holder", "ataniq-home", "ataniq-hook", "ataniq-launcher", "ataniq-probe", "ataniq-render", "ataniq-render-witness", "ataniqd", "release"}
	if !slices.Equal(members, wantMembers) || !sort.StringsAreSorted(members) {
		t.Errorf("builds holds %v, want the sorted %v", members, wantMembers)
	}
	for _, rn := range devLaunchKitRenderNames {
		want := devLaunchKitDigestOf(t, devLaunchKitSamples+"/waiver/pair/digests", names[rn[1]])
		if hashes[rn[0]] != want {
			t.Errorf("builds.%s is %q, the digest of %s is %q", rn[0], hashes[rn[0]], names[rn[1]], want)
		}
	}
	// The six others keep their digests of the full sample.
	for member, key := range map[string]string{"ataniqd": "DAEMON_EXE", "ataniq-holder": "HOLDER_EXE", "ataniq-launcher": "LAUNCHER_EXE",
		"ataniq-probe": "PROBE_EXE", "ataniq-hook": "HOOK_EXE", "ataniq-home": "HOME_EXE"} {
		if want := devLaunchKitDigestOf(t, devLaunchKitSamples+"/full/digests", names[key]); hashes[member] != want {
			t.Errorf("builds.%s is %q, want %q", member, hashes[member], want)
		}
	}
	// Apart from the pair the draft is the full sample's golden.
	full := string(devLaunchKitRead(t, devLaunchKitSamples+"/golden/full/waiver.draft.json"))
	pair := string(got)
	for _, rn := range devLaunchKitRenderNames {
		pair = strings.Replace(pair, `"`+rn[0]+`":"`+hashes[rn[0]]+`",`, "", 1)
	}
	if pair != full {
		t.Errorf("without the pair the draft differs from the full golden:\n%s\n%s", pair, full)
	}
}

func devLaunchKitWaiverAbsent(t *testing.T) {
	names := devLaunchKitNameMap(t)
	for _, rn := range devLaunchKitRenderNames {
		if strings.Contains(string(devLaunchKitRead(t, devLaunchKitSamples+"/full/digests")), names[rn[1]]) {
			t.Fatalf("the full sample's digests file pins %s: it is the case with no pair", names[rn[1]])
		}
	}
	out, _ := devLaunchKitWaiverWrite(t, "")
	got := devLaunchKitReadPath(t, filepath.Join(out, "waiver.draft.json"))
	if !bytes.Equal(got, devLaunchKitRead(t, devLaunchKitSamples+"/golden/full/waiver.draft.json")) {
		t.Errorf("the draft with no pair differs from the full golden:\n%s", got)
	}
	for _, rn := range devLaunchKitRenderNames {
		if bytes.Contains(got, []byte(rn[0])) {
			t.Errorf("the draft with no pair names %s", rn[0])
		}
	}
}

func devLaunchKitWaiverRefused(t *testing.T) {
	names := devLaunchKitNameMap(t)
	for _, c := range devLaunchKitWaiverCases(t) {
		out, text := devLaunchKitWaiverWrite(t, "waiver/bad/"+c+"/digests")
		why := string(devLaunchKitRead(t, devLaunchKitWaiverSamples+"/bad/"+c+"/expected.txt"))
		if strings.Count(why, "\n") != 1 || !strings.HasSuffix(why, "\n") || strings.Contains(why, `"`) {
			t.Errorf("%s/expected.txt is %q: want one line and no quote", c, why)
		}
		if !strings.Contains(text, "skipped waiver.draft.json: "+why) {
			t.Errorf("%s: the write does not say skipped waiver.draft.json: %s\n%s", c, why, text)
		}
		if !strings.Contains(why, names["RENDER_EXE"]) && !strings.Contains(why, names["RENDER_WITNESS_EXE"]) {
			t.Errorf("%s: the reason names neither executable of the pair: %s", c, why)
		}
		if strings.HasPrefix(c, "render-only") || strings.HasPrefix(c, "witness-only") {
			if !strings.Contains(why, "both or neither") {
				t.Errorf("%s: the reason does not give the rule: %s", c, why)
			}
		}
		if _, err := os.Stat(filepath.Join(out, "waiver.draft.json")); err == nil {
			t.Errorf("%s: a draft was written", c)
		}
		sums := string(devLaunchKitReadPath(t, filepath.Join(out, "SHA256SUMS")))
		if strings.Contains(sums, "waiver.draft.json") || strings.Count(sums, "\n") != len(devLaunchKitFiles)-1 {
			t.Errorf("%s: SHA256SUMS is\n%s", c, sums)
		}
		for _, f := range devLaunchKitFiles[:len(devLaunchKitFiles)-1] {
			if !bytes.Equal(devLaunchKitReadPath(t, filepath.Join(out, f)), devLaunchKitRead(t, devLaunchKitSamples+"/golden/full/"+f)) {
				t.Errorf("%s: %s differs from its golden", c, f)
			}
		}
	}
}

func devLaunchKitWaiverSelfTest(t *testing.T) {
	devLaunchKitUnprivileged(t)
	out, code := devLaunchKitRun(t, devLaunchKitRunOpts{}, "--self-test")
	if code != 0 {
		t.Fatalf("--self-test exited %d:\n%s", code, out)
	}
	for _, line := range []string{"golden waiver pair/waiver.draft.json"} {
		if !strings.Contains(out, "self-test: ok "+line+"\n") {
			t.Errorf("the self-test did not run %q", line)
		}
	}
	for _, c := range devLaunchKitWaiverCases(t) {
		if !strings.Contains(out, "self-test: ok waiver bad "+c+"\n") {
			t.Errorf("the self-test did not run the waiver refusal %s", c)
		}
	}
	// A changed golden, a changed reason and a refusal that is no longer one each
	// make the self-test fail.
	for _, c := range []struct {
		name, file, from, to, fail string
	}{
		{"golden", "pair/waiver.draft.json", `"ataniq-render":"a`, `"ataniq-render":"b`, "FAIL waiver pair: waiver.draft.json differs from its golden"},
		{"reason", "bad/render-only/expected.txt", "both or neither", "one or none", "FAIL waiver bad render-only"},
		{"digests", "bad/render-twice/digests", "ataniq-render-devlaunch\n", "ataniq-render-devlaunch-x\n", "FAIL waiver bad render-twice"},
	} {
		tree := devLaunchKitTree(t)
		p := filepath.Join(tree, devLaunchKitWaiverSamples, c.file)
		b, err := os.ReadFile(p)
		if err != nil || !bytes.Contains(b, []byte(c.from)) {
			t.Fatalf("%s: %v: no %q in the sample", c.name, err, c.from)
		}
		if err := os.WriteFile(p, bytes.Replace(b, []byte(c.from), []byte(c.to), 1), 0o644); err != nil {
			t.Fatal(err)
		}
		out, code := devLaunchKitRun(t, devLaunchKitRunOpts{script: filepath.Join(tree, devLaunchKitScript)}, "--self-test")
		if code != 1 || !strings.Contains(out, c.fail) {
			t.Errorf("%s changed: exit %d, want 1 and %q:\n%s", c.name, code, c.fail, out)
		}
	}
}

// devLaunchKitActivationProbe is the test the real reader runs: it decodes each
// draft of the list in KIT_DRAFTS (one per line: pair, none or bad, the path
// and, for a pair, the two digests the reader must return).
const devLaunchKitActivationProbe = `
package activation

import (
	"os"
	"strings"
	"testing"
)

func TestKitDrafts(t *testing.T) {
	for _, line := range strings.Split(strings.TrimSpace(os.Getenv("KIT_DRAFTS")), "\n") {
		f := strings.Fields(line)
		b, err := os.ReadFile(f[1])
		if err != nil {
			t.Fatal(err)
		}
		r, err := Decode(b)
		switch f[0] {
		case "bad":
			if err == nil {
				t.Errorf("%s: the reader accepts it", f[1])
			}
		case "none":
			if err != nil || r.Builds.Render != "" || r.Builds.RenderWitness != "" {
				t.Errorf("%s: %v render %q %q", f[1], err, r.Builds.Render, r.Builds.RenderWitness)
			}
		case "pair":
			if err != nil || r.Builds.Render != f[2] || r.Builds.RenderWitness != f[3] {
				t.Errorf("%s: %v render %q %q", f[1], err, r.Builds.Render, r.Builds.RenderWitness)
			}
		}
	}
}
`

// devLaunchKitWaiverReader runs the dev waiver reader of internal/activation, the
// one a dev launch build has, over the drafts: the pair draft, the full sample's
// draft with no pair, and the pair draft with one member of the pair taken out,
// which the reader must refuse. The reader is behind the dev build tag, so the
// run is a test of that package with a probe file added by a Go overlay: nothing
// is written into the repository.
func devLaunchKitWaiverReader(t *testing.T) {
	names := devLaunchKitNameMap(t)
	pairOut, _ := devLaunchKitWaiverWrite(t, "waiver/pair/digests")
	pair := devLaunchKitReadPath(t, filepath.Join(pairOut, "waiver.draft.json"))
	noneOut, _ := devLaunchKitWaiverWrite(t, "")
	none := filepath.Join(noneOut, "waiver.draft.json")
	dir := t.TempDir()
	one := filepath.Join(dir, "one-member.json")
	_, hashes := devLaunchKitBuildsOf(t, pair)
	cut := bytes.Replace(pair, []byte(`"ataniq-render-witness":"`+hashes["ataniq-render-witness"]+`",`), nil, 1)
	if bytes.Equal(cut, pair) {
		t.Fatal("the pair draft has no render witness member")
	}
	if err := os.WriteFile(one, cut, 0o644); err != nil {
		t.Fatal(err)
	}
	pairPath := filepath.Join(dir, "pair.json")
	if err := os.WriteFile(pairPath, pair, 0o644); err != nil {
		t.Fatal(err)
	}
	list := strings.Join([]string{
		"pair " + pairPath + " " + devLaunchKitDigestOf(t, devLaunchKitSamples+"/waiver/pair/digests", names["RENDER_EXE"]) + " " +
			devLaunchKitDigestOf(t, devLaunchKitSamples+"/waiver/pair/digests", names["RENDER_WITNESS_EXE"]),
		"none " + none,
		"bad " + one,
	}, "\n")
	probe := filepath.Join(dir, "probe_test.go")
	source := "//go:build linux && " + devLaunchTag + "\n" + devLaunchKitActivationProbe
	if err := os.WriteFile(probe, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	overlay, err := json.Marshal(map[string]map[string]string{"Replace": {filepath.Join(root(t), "internal/activation/kitdrafts_test.go"): probe}})
	if err != nil {
		t.Fatal(err)
	}
	overlayPath := filepath.Join(dir, "overlay.json")
	if err := os.WriteFile(overlayPath, overlay, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(canaryGoTool(t), "test", "-count=1", "-v", "-tags", devLaunchTag, "-overlay="+overlayPath, "-run", "^TestKitDrafts$", "./internal/activation/")
	cmd.Dir = root(t)
	// PWD names the folder the overlay's key is made from. Without it go takes
	// the physical path, which the key does not match in a checkout reached
	// through a symbolic link.
	cmd.Env = append(canaryGoEnv(), "PWD="+root(t), "KIT_DRAFTS="+list)
	// go test also exits 0 when it finds no test to run, so the probe's own
	// verdict is what counts.
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("--- PASS: TestKitDrafts ")) {
		t.Errorf("the dev waiver reader of internal/activation did not run and pass TestKitDrafts: %v\n%s", err, out)
	}
}
