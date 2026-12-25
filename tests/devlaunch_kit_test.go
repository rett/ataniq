package tests

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The dev configuration kit (qualification/devlaunch/prepare.sh): it renders
// the dev launch files no other kit writes from the live identities, and
// prints the bring-up steps. These tests run its modes with failing recording
// stubs first on PATH for every program it may not run, run its write path
// only through --self-test write on sample trees in temporary folders, and run
// --write only where the host refuses it: never a real install, unit manager,
// sudo, ssh or managed executable, and no getent of this machine but where a
// refused --write reaches it.

const (
	devLaunchKitScript  = "qualification/devlaunch/prepare.sh"
	devLaunchKitSamples = "qualification/devlaunch/prepare-self-test"
	devLaunchKitReadme  = "qualification/devlaunch/README.md"
	devLaunchKitNames   = "deploy/ai-host/names/dev.names"
	devLaunchKitInst16  = "0123456789abcdef"
	devLaunchKitClock   = "2026-01-02T03:04:05Z"
)

// devLaunchKitWho is the table of the steps: the ids in order and who types
// each.
var devLaunchKitWho = [][2]string{
	{"one-time", "root, owner"}, {"deploy", "lead"}, {"base", "root, lead"}, {"daemon-init", "root, lead"},
	{"daemon-export", "root, lead"}, {"instance", "root, lead"}, {"project", "root, lead"}, {"write-home", "lead"},
	{"home-config", "root, lead"}, {"home-init", "root, lead"}, {"witness", "owner"},
}

// devLaunchKitForbidden are the programs the kit never runs, in any mode.
var devLaunchKitForbidden = strings.Fields("systemctl busctl systemd-run loginctl sudo su runuser setpriv ssh scp install useradd groupadd usermod chown kill curl wget")

// devLaunchKitTools are the programs a mode may run: no stub for them is
// failing in the modes that may run them.
var devLaunchKitTools = strings.Fields("awk sed tr cat wc sha256sum base64 date getent mkdir stat ls")

// devLaunchKitFiles are the eight files, in the order of the file table, with
// the names a full sample write gives them.
var devLaunchKitFiles = []string{"home-config.json", "projects", devLaunchKitInst16 + ".conf", "managed.json", "seat-pins", "desks", "desk.conf", "waiver.draft.json"}

func devLaunchKitRead(t *testing.T, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root(t), rel))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func devLaunchKitSha(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// devLaunchKitNameMap is the dev names file, name to value.
func devLaunchKitNameMap(t *testing.T) map[string]string {
	t.Helper()
	m := map[string]string{}
	for _, line := range strings.Split(string(devLaunchKitRead(t, devLaunchKitNames)), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && !strings.HasPrefix(f[0], "#") {
			m[f[0]] = f[1]
		}
	}
	return m
}

// devLaunchKitLLines are the kit's own constants, `L_NAME=VALUE # SOURCE`.
func devLaunchKitLLines(t *testing.T, script string) map[string][2]string {
	t.Helper()
	m := map[string][2]string{}
	re := regexp.MustCompile(`^(L_[A-Z_]+)=(\S+) # (.+)$`)
	for _, line := range strings.Split(script, "\n") {
		if g := re.FindStringSubmatch(line); g != nil {
			m[g[1]] = [2]string{g[2], g[3]}
		}
	}
	return m
}

// devLaunchKitBlock is the text between a line `NAME='` and the next line `'`.
func devLaunchKitBlock(script, name string) []string {
	var out []string
	in := false
	for _, line := range strings.Split(script, "\n") {
		switch {
		case !in && line == name+"='":
			in = true
		case in && line == "'":
			return out
		case in:
			out = append(out, line)
		}
	}
	return nil
}

// devLaunchKitFunc is the text of a shell function, from its first line to its
// closing brace at the start of a line.
func devLaunchKitFunc(script, name string) string {
	start := strings.Index(script, "\n"+name+"() {\n")
	if start < 0 {
		return ""
	}
	rest := script[start+1:]
	end := strings.Index(rest, "\n}\n")
	if end < 0 {
		return ""
	}
	return rest[:end+3]
}

// devLaunchKitCode is the kit's code lines: no comment line, nothing of
// steps(), K_WHO, L_MARKERS or the TOOLS line.
func devLaunchKitCode(script string) []string {
	script = strings.Replace(script, devLaunchKitFunc(script, "steps"), "", 1)
	var out []string
	skip := ""
	for _, line := range strings.Split(script, "\n") {
		if skip != "" {
			if line == "'" {
				skip = ""
			}
			continue
		}
		if line == "K_WHO='" || line == "L_MARKERS='" {
			skip = line
			continue
		}
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") || strings.HasPrefix(line, "TOOLS='") {
			continue
		}
		out = append(out, line)
	}
	return out
}

// devLaunchKitStubs writes failing recording stubs for the named programs into
// a folder and returns it with the file the stubs record their calls in.
func devLaunchKitStubs(t *testing.T, names ...string) (dir, called string) {
	t.Helper()
	dir = t.TempDir()
	called = filepath.Join(t.TempDir(), "called")
	for _, n := range names {
		body := testShebang + "echo \"" + n + " $*\" >> '" + called + "'\nexit 97\n"
		if err := os.WriteFile(filepath.Join(dir, n), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir, called
}

// devLaunchKitRunOpts say how a run is made.
type devLaunchKitRunOpts struct {
	script string // the script's path, default the repository's
	cwd    string
	tmp    string
	stubs  string // a folder first on PATH
	path   string // the rest of PATH, default this process's
}

// devLaunchKitRun runs the kit with arguments and returns its combined output
// and exit status.
func devLaunchKitRun(t *testing.T, o devLaunchKitRunOpts, args ...string) (string, int) {
	t.Helper()
	if o.script == "" {
		o.script = filepath.Join(root(t), devLaunchKitScript)
	}
	if o.cwd == "" {
		o.cwd = t.TempDir()
	}
	if o.tmp == "" {
		o.tmp = o.cwd
	}
	if o.path == "" {
		o.path = os.Getenv("PATH")
	}
	p := o.path
	if o.stubs != "" {
		p = o.stubs + ":" + p
	}
	cmd := exec.Command(testShPath, append([]string{o.script}, args...)...)
	cmd.Dir = o.cwd
	cmd.Env = []string{"PATH=" + p, "TMPDIR=" + o.tmp, "HOME=" + o.cwd, "LC_ALL=C"}
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("running the kit: %v", err)
		}
		code = ee.ExitCode()
	}
	return string(out), code
}

// devLaunchKitNoCalls fails when a recording stub was called.
func devLaunchKitNoCalls(t *testing.T, called, what string) {
	t.Helper()
	if b, err := os.ReadFile(called); err == nil {
		t.Errorf("%s ran a stubbed program:\n%s", what, b)
	}
}

// devLaunchKitStepLines are the lines `step ID (WHO): ...` of an output as
// id and who.
func devLaunchKitStepLines(out string) [][2]string {
	re := regexp.MustCompile(`^step ([a-z-]+) \(([a-z, ]+)\): `)
	var steps [][2]string
	for _, line := range strings.Split(out, "\n") {
		if g := re.FindStringSubmatch(line); g != nil {
			steps = append(steps, [2]string{g[1], g[2]})
		}
	}
	return steps
}

// devLaunchKitEmpty fails when a folder holds anything.
func devLaunchKitEmpty(t *testing.T, dir, what string) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 0 {
		t.Errorf("%s left %d entries in %s", what, len(ents), dir)
	}
}

// devLaunchKitSnapshot is every path under a folder with its type, mode and the
// hash of a regular file.
func devLaunchKitSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	m := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		v := info.Mode().String()
		if info.Mode().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			v += " " + devLaunchKitSha(b)
		}
		m[rel] = v
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// devLaunchKitSetFiles maps a sample set to the files a sample ROOT holds.
func devLaunchKitSetFiles(t *testing.T, set string) map[string]string {
	t.Helper()
	names := devLaunchKitNameMap(t)
	l := devLaunchKitLLines(t, string(devLaunchKitRead(t, devLaunchKitScript)))
	d := "full"
	if set == "early" {
		d = "early"
	}
	files := map[string]string{
		"/etc/passwd": d + "/passwd",
		"/etc/group":  d + "/group",
	}
	if set != "early" {
		files["/etc/machine-id"] = "full/machine-id"
		files[names["LAUNCHER_DIGESTS"]] = "full/digests"
		files[l["L_PRODUCTION_PINS"][0]] = "full/production-pins"
	}
	return files
}

// devLaunchKitRoot makes a sample ROOT for a set of the samples (early, full or
// nolog) under a new folder, at its physical path.
func devLaunchKitRoot(t *testing.T, set string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	names := devLaunchKitNameMap(t)
	for _, d := range []string{names["CONFIG_DIR"], names["LIB_DIR"], "/etc"} {
		if err := os.MkdirAll(r+d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(r+"/.devlaunch-kit-sample", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for dst, src := range devLaunchKitSetFiles(t, set) {
		if err := os.MkdirAll(filepath.Dir(r+dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(r+dst, devLaunchKitRead(t, devLaunchKitSamples+"/"+src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// devLaunchKitSampleRun runs the sample write of a set over a ROOT and an OUT,
// with failing stubs for every forbidden program and getent.
func devLaunchKitSampleRun(t *testing.T, root_, out, set string) (string, int, string) {
	t.Helper()
	stubs, called := devLaunchKitStubs(t, append(slices.Clone(devLaunchKitForbidden), "getent")...)
	text, code := devLaunchKitRun(t, devLaunchKitRunOpts{stubs: stubs}, "--self-test", "write", root_, out, set)
	return text, code, called
}

// devLaunchKitTree copies the kit, its samples and the names file into a new
// repository-shaped folder and returns it.
func devLaunchKitTree(t *testing.T) string {
	t.Helper()
	tree, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	copyFile := func(rel string) {
		dst := filepath.Join(tree, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, devLaunchKitRead(t, rel), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	copyFile(devLaunchKitScript)
	copyFile(devLaunchKitNames)
	err = filepath.WalkDir(filepath.Join(root(t), devLaunchKitSamples), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root(t), p)
		copyFile(rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func TestDevLaunchKit(t *testing.T) {
	cases := []struct {
		name string
		f    func(*testing.T)
	}{
		{"ShellSyntax", devLaunchKitShellSyntax},
		{"DryStartsNothing", devLaunchKitDryStartsNothing},
		{"DryPrintsEveryStep", devLaunchKitDryPrintsEveryStep},
		{"SelfTestComputesOnly", devLaunchKitSelfTestComputesOnly},
		{"RefusesRoot", devLaunchKitRefusesRoot},
		{"SelfTestCatchesDrift", devLaunchKitSelfTestCatchesDrift},
		{"InputsRefusals", devLaunchKitInputsRefusals},
		{"WriteRefusedForAgentsOutsideSample", devLaunchKitWriteRefused},
		{"RefusesProductionMarkers", devLaunchKitRefusesMarkers},
		{"NoDevConfigRefused", devLaunchKitNoDevConfig},
		{"MarkerListIsHostlayouts", devLaunchKitMarkerList},
		{"NamesFromHostlayout", devLaunchKitNamesFromHostlayout},
		{"RenderNamesBad", devLaunchKitRenderNamesBad},
		{"SampleWriteIsTheGoldens", devLaunchKitSampleWrite},
		{"SkipsWhatItCannotRender", devLaunchKitSkips},
		{"InstanceFileNeedsTheLogID", devLaunchKitNeedsLogID},
		{"ExportAndPinsMustAgree", devLaunchKitMustAgree},
		{"SlotIsTheDaemons", devLaunchKitSlotIsTheDaemons},
		{"SampleOutMustResolveBelowRoot", devLaunchKitSampleOutBelowRoot},
		{"PhysicalOutIsPrintable", devLaunchKitPhysicalOutPrintable},
		{"PrintedPathsArePrintable", devLaunchKitPrintedPaths},
		{"KeysAndHashesAgreeWithGo", devLaunchKitKeysAndHashes},
		{"WaiverDraftHasTheFixturesMembers", devLaunchKitWaiverMembers},
		{"WaiverDraftRenderPair", devLaunchKitWaiverPair},
		{"WaiverDraftWithoutRenderPair", devLaunchKitWaiverAbsent},
		{"WaiverDraftRefusesHalfAPair", devLaunchKitWaiverRefused},
		{"WaiverRenderPairSelfTest", devLaunchKitWaiverSelfTest},
		{"WaiverRenderPairPassesTheActivationReader", devLaunchKitWaiverReader},
		{"SeatPinsAndDeskFilesFollowTheirRules", devLaunchKitSeatAndDesk},
		{"PrintsRootSteps", devLaunchKitPrintsSteps},
		{"StepsQuoteEveryPath", devLaunchKitStepsQuoteEveryPath},
		{"StopsAtTheDevWitness", devLaunchKitStopsAtTheDevWitness},
		{"ReadmeLaterSteps", devLaunchKitReadmeLaterSteps},
		{"NeverRunsAManagedExecutable", devLaunchKitNeverRuns},
		{"ReadmeSection", devLaunchKitReadmeSection},
		{"ReadmeRestoreAndReboot", devLaunchKitReadmeRestoreAndReboot},
		{"AgentRule", devLaunchKitAgentRule},
		{"NoPrivateNames", devLaunchKitNoPrivateNames},
	}
	for _, c := range cases {
		t.Run(c.name, c.f)
	}
}

func devLaunchKitUnprivileged(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Fatal("run these tests as an unprivileged user: the kit refuses root")
	}
}

func devLaunchKitShellSyntax(t *testing.T) {
	p := filepath.Join(root(t), devLaunchKitScript)
	if out, err := exec.Command(testShPath, "-n", p).CombinedOutput(); err != nil {
		t.Errorf("sh -n: %v\n%s", err, out)
	}
	if line, _, _ := strings.Cut(string(devLaunchKitRead(t, devLaunchKitScript)), "\n"); line != "#!/bin/sh" {
		t.Errorf("the script starts with %q, want #!/bin/sh", line)
	}
	info, err := os.Stat(p)
	if err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Errorf("the script is not executable: %v %v", info, err)
	}
}

func devLaunchKitDryStartsNothing(t *testing.T) {
	devLaunchKitUnprivileged(t)
	stubs, called := devLaunchKitStubs(t, append(slices.Clone(devLaunchKitForbidden), devLaunchKitTools...)...)
	cwd, tmp := t.TempDir(), t.TempDir()
	out, code := devLaunchKitRun(t, devLaunchKitRunOpts{stubs: stubs, cwd: cwd, tmp: tmp}, "--dry")
	if code != 0 {
		t.Fatalf("--dry exited %d:\n%s", code, out)
	}
	devLaunchKitNoCalls(t, called, "--dry")
	devLaunchKitEmpty(t, cwd, "--dry")
	devLaunchKitEmpty(t, tmp, "--dry")
	if out, code := devLaunchKitRun(t, devLaunchKitRunOpts{stubs: stubs}, "--dry", "extra"); code != 2 || !strings.Contains(out, "refused: usage") {
		t.Errorf("--dry with an argument: exit %d: %s", code, out)
	}
}

func devLaunchKitDryPrintsEveryStep(t *testing.T) {
	devLaunchKitUnprivileged(t)
	out, code := devLaunchKitRun(t, devLaunchKitRunOpts{}, "--dry")
	if code != 0 {
		t.Fatalf("--dry exited %d:\n%s", code, out)
	}
	if got := devLaunchKitStepLines(out); !slices.Equal(got, devLaunchKitWho) {
		t.Errorf("the steps of --dry are\n%v\nwant\n%v", got, devLaunchKitWho)
	}
	names := devLaunchKitNameMap(t)
	l := devLaunchKitLLines(t, string(devLaunchKitRead(t, devLaunchKitScript)))
	dest := map[string][2]string{
		"home-config.json":  {names["HOME_CONFIG"], "root:root 0644"},
		"projects":          {names["LAUNCHER_PROJECTS"], "root:root 0644"},
		"INST16.conf":       {names["LAUNCHER_INSTANCES"] + "/INST16.conf", "root:root 0644"},
		"managed.json":      {names["MANAGED_CONFIG"], "root:root 0644"},
		"seat-pins":         {l["L_SEAT_PINS"][0], "root:root 0644"},
		"desks":             {l["L_DESKS"][0], "root:DAEMON_GROUP 0640"},
		"desk.conf":         {l["L_DESK_CONF"][0], "root:root 0644"},
		"waiver.draft.json": {l["L_WAIVER"][0], "root:root 0644"},
	}
	seen := 0
	for _, line := range strings.Split(out, "\n") {
		name, rest, ok := strings.Cut(strings.TrimPrefix(line, "file "), ": ")
		if !strings.HasPrefix(line, "file ") || !ok {
			continue
		}
		want, ok := dest[name]
		if !ok {
			t.Errorf("the file table names %q", name)
			continue
		}
		seen++
		if !strings.HasPrefix(rest, want[0]+" ") && !strings.HasPrefix(rest, want[0]+",") {
			t.Errorf("file %s: %s does not start with its destination %s", name, rest, want[0])
		}
		if !strings.Contains(rest, want[1]) || !strings.Contains(rest, "needs ") {
			t.Errorf("file %s: %s lacks %q or its needs", name, rest, want[1])
		}
	}
	if seen != 8 {
		t.Errorf("the file table has %d files, want 8", seen)
	}
	for _, ph := range []string{"HOST", "INSTALL", "NAMES", "HEX", "NN", "OUT", "NEW_OUT", "INPUTS", "EXPORT", "INST16"} {
		if !regexp.MustCompile(`\b` + ph + `\b`).MatchString(out) {
			t.Errorf("--dry prints no placeholder %s", ph)
		}
	}
}

func devLaunchKitSelfTestComputesOnly(t *testing.T) {
	devLaunchKitUnprivileged(t)
	stubs, called := devLaunchKitStubs(t, append(slices.Clone(devLaunchKitForbidden), "getent", "mkdir", "stat", "ls")...)
	cwd, tmp := t.TempDir(), t.TempDir()
	out, code := devLaunchKitRun(t, devLaunchKitRunOpts{stubs: stubs, cwd: cwd, tmp: tmp}, "--self-test")
	if code != 0 {
		t.Fatalf("--self-test exited %d:\n%s", code, out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	m := regexp.MustCompile(`^prepare\.sh self-test: (\d+) checks passed$`).FindStringSubmatch(lines[len(lines)-1])
	if m == nil {
		t.Fatalf("the last line is %q", lines[len(lines)-1])
	}
	if n, _ := strconv.Atoi(m[1]); n < 38 {
		t.Errorf("the self-test ran %d checks, want at least 38", n)
	}
	if strings.Contains(out, "FAIL") {
		t.Errorf("the self-test printed FAIL:\n%s", out)
	}
	devLaunchKitNoCalls(t, called, "--self-test")
	devLaunchKitEmpty(t, cwd, "--self-test")
	devLaunchKitEmpty(t, tmp, "--self-test")
}

func devLaunchKitRefusesRoot(t *testing.T) {
	stubs, called := devLaunchKitStubs(t, append(slices.Clone(devLaunchKitForbidden), devLaunchKitTools...)...)
	idStub := testShebang + "if [ \"$1\" = -u ]; then echo 0; exit 0; fi\necho \"id $*\" >> '" + called + "'\nexit 97\n"
	if err := os.WriteFile(filepath.Join(stubs, "id"), []byte(idStub), 0o755); err != nil {
		t.Fatal(err)
	}
	// A copy of the kit without a names file: root is refused before it is read.
	tree := t.TempDir()
	script := filepath.Join(tree, "qualification/devlaunch/prepare.sh")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, devLaunchKitRead(t, devLaunchKitScript), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--dry"}, {"--self-test"}, {"--self-test", "write", "/x", "/x/out", "full"},
		{"--write", filepath.Join(tree, "out"), "--inputs", filepath.Join(root(t), devLaunchKitSamples, "early/inputs")},
	} {
		out, code := devLaunchKitRun(t, devLaunchKitRunOpts{stubs: stubs, script: script}, args...)
		if code != 2 || !strings.HasPrefix(out, "refused: root") {
			t.Errorf("%v as root: exit %d: %s", args, code, out)
		}
	}
	devLaunchKitNoCalls(t, called, "a mode run as root")
	if _, err := os.Stat(filepath.Join(tree, "out")); err == nil {
		t.Error("--write as root made OUT")
	}
}

func devLaunchKitSelfTestCatchesDrift(t *testing.T) {
	devLaunchKitUnprivileged(t)
	tree := devLaunchKitTree(t)
	script := filepath.Join(tree, devLaunchKitScript)
	out, code := devLaunchKitRun(t, devLaunchKitRunOpts{script: script}, "--self-test")
	if code != 0 || strings.Contains(out, "FAIL") {
		t.Fatalf("the unchanged copy: exit %d\n%s", code, out)
	}
	golden := filepath.Join(tree, devLaunchKitSamples, "golden/full/managed.json")
	b, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	b[2] ^= 0x01 // one byte of the first member's name
	if err := os.WriteFile(golden, b, 0o644); err != nil {
		t.Fatal(err)
	}
	out, code = devLaunchKitRun(t, devLaunchKitRunOpts{script: script}, "--self-test")
	if code != 1 || !strings.Contains(out, "FAIL full: managed.json differs from its golden") {
		t.Errorf("a changed golden: exit %d, want 1 and a FAIL line:\n%s", code, out)
	}
}

// devLaunchKitBadCases are the folders of the bad cases of the samples.
func devLaunchKitBadCases(t *testing.T) []string {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(root(t), devLaunchKitSamples, "bad"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	if len(out) < 37 {
		t.Fatalf("only %d bad cases, want at least 37", len(out))
	}
	return out
}

func devLaunchKitInputsRefusals(t *testing.T) {
	devLaunchKitUnprivileged(t)
	out, code := devLaunchKitRun(t, devLaunchKitRunOpts{}, "--self-test")
	if code != 0 {
		t.Fatalf("--self-test exited %d:\n%s", code, out)
	}
	for _, c := range devLaunchKitBadCases(t) {
		if !strings.Contains(out, "\nself-test: ok bad "+c+"\n") && !strings.HasPrefix(out, "self-test: ok bad "+c+"\n") {
			t.Errorf("the self-test did not run the bad case %s", c)
		}
		exp := string(devLaunchKitRead(t, devLaunchKitSamples+"/bad/"+c+"/expected.txt"))
		if !strings.HasPrefix(exp, "refused: ") || strings.Count(exp, "\n") != 1 || !strings.HasSuffix(exp, "\n") || strings.Contains(exp, `"`) {
			t.Errorf("%s/expected.txt is %q: want one line starting refused: and no quote", c, exp)
		}
	}
	// A changed expected.txt makes the self-test fail.
	tree := devLaunchKitTree(t)
	cases := devLaunchKitBadCases(t)
	exp := filepath.Join(tree, devLaunchKitSamples, "bad", cases[0], "expected.txt")
	if err := os.WriteFile(exp, []byte("refused: inputs line 1: something else\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code = devLaunchKitRun(t, devLaunchKitRunOpts{script: filepath.Join(tree, devLaunchKitScript)}, "--self-test")
	if code != 1 || !strings.Contains(out, "FAIL bad "+cases[0]) {
		t.Errorf("a changed expected.txt: exit %d, want 1 and FAIL bad %s:\n%s", code, cases[0], out)
	}
	devLaunchKitInputsForms(t)
}

// devLaunchKitInputsForms are the inputs no committed file can hold (a CR, a
// NUL, a file over 8 KiB) and an empty one, refused by --write before the host
// is looked at.
func devLaunchKitInputsForms(t *testing.T) {
	dir := t.TempDir()
	good := string(devLaunchKitRead(t, devLaunchKitSamples+"/early/inputs"))
	forms := map[string]struct{ body, want string }{
		"cr":    {strings.Replace(good, "slot_epoch 2\n", "slot_epoch 2\r\n", 1), "refused: inputs line "},
		"nul":   {strings.Replace(good, "slot_epoch 2\n", "slot_epoch 2\x00\n", 1), "refused: inputs "},
		"big":   {good + "# " + strings.Repeat("x", 9000) + "\n", "refused: inputs file: over 8192 bytes"},
		"empty": {"", "refused: inputs file: no project line"},
	}
	for name, f := range forms {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(f.body), 0o644); err != nil {
			t.Fatal(err)
		}
		o := filepath.Join(dir, "out-"+name)
		out, code := devLaunchKitRun(t, devLaunchKitRunOpts{}, "--write", o, "--inputs", p)
		if code != 2 || !strings.HasPrefix(out, f.want) {
			t.Errorf("the %s inputs: exit %d, want 2 and %q:\n%s", name, code, f.want, out)
		}
		if _, err := os.Stat(o); err == nil {
			t.Errorf("the %s inputs made OUT", name)
		}
	}
}

// devLaunchKitHoldsDevFolders says whether this machine holds the configuration
// or the library folder of the dev layout, as the scratch machine does. A real
// --write is refused by the host checks only on a machine that lacks them, so no
// test makes one where they exist.
func devLaunchKitHoldsDevFolders(t *testing.T) bool {
	t.Helper()
	names := devLaunchKitNameMap(t)
	for _, k := range []string{"CONFIG_DIR", "LIB_DIR"} {
		if _, err := os.Lstat(names[k]); err == nil {
			return true
		}
	}
	return false
}

func devLaunchKitWriteRefused(t *testing.T) {
	devLaunchKitUnprivileged(t)
	root_ := devLaunchKitRoot(t, "full")
	other := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root_, link); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name       string
		root, out_ string
	}{
		{"root is /", "/", root_ + "/out"},
		{"no marker file", other, other + "/out"},
		{"root is a link", link, link + "/out"},
		{"out outside root", root_, other + "/out2"},
		{"out exists", root_, root_ + "/etc"},
		{"out is relative", root_, "out"},
	}
	for _, c := range cases {
		out, code, called := devLaunchKitSampleRun(t, c.root, c.out_, "full")
		if code != 2 || !strings.HasPrefix(out, "refused: ") {
			t.Errorf("%s: exit %d: %s", c.name, code, out)
		}
		devLaunchKitNoCalls(t, called, c.name)
	}
	for _, p := range []string{other + "/out", other + "/out2", root_ + "/out"} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("a refused sample write made %s", p)
		}
	}
	// A sample write whose ROOT and OUT lie in a checkout is refused: out.
	tree := devLaunchKitTree(t)
	inTree := filepath.Join(tree, "sample-root")
	if err := os.MkdirAll(inTree, 0o755); err != nil {
		t.Fatal(err)
	}
	names := devLaunchKitNameMap(t)
	for _, d := range []string{names["CONFIG_DIR"], names["LIB_DIR"]} {
		if err := os.MkdirAll(inTree+d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(inTree+"/.devlaunch-kit-sample", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for dst, src := range devLaunchKitSetFiles(t, "early") {
		if err := os.MkdirAll(filepath.Dir(inTree+dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(inTree+dst, devLaunchKitRead(t, devLaunchKitSamples+"/"+src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, code := devLaunchKitRun(t, devLaunchKitRunOpts{script: filepath.Join(tree, devLaunchKitScript)}, "--self-test", "write", inTree, inTree+"/out", "early")
	if code != 2 || !strings.HasPrefix(out, "refused: out ") {
		t.Errorf("a sample write in a checkout: exit %d: %s", code, out)
	}
	if _, err := os.Stat(inTree + "/out"); err == nil {
		t.Error("a sample write in a checkout made OUT")
	}
	// --write on this machine: refused by the host, and makes no OUT. A machine that
	// holds the dev folders is the scratch machine itself, where the host would accept
	// it: no test makes a real --write there, and the sample roots that lack a dev
	// folder stand in for the host on every machine.
	o := filepath.Join(t.TempDir(), "out")
	if devLaunchKitHoldsDevFolders(t) {
		t.Log("this machine holds the dev folders: no real --write here")
	} else {
		out, code = devLaunchKitRun(t, devLaunchKitRunOpts{}, "--write", o, "--inputs", filepath.Join(root(t), devLaunchKitSamples, "early/inputs"))
		if code != 2 || !regexp.MustCompile(`^refused: (production-host|no-dev-config|no-dev-libdir)`).MatchString(out) {
			t.Errorf("--write on this machine: exit %d: %s", code, out)
		}
		if _, err := os.Stat(o); err == nil {
			t.Error("--write on this machine made OUT")
		}
	}
	if out, code := devLaunchKitRun(t, devLaunchKitRunOpts{}, "--write", o); code != 2 || !strings.HasPrefix(out, "refused: usage") {
		t.Errorf("--write without --inputs: exit %d: %s", code, out)
	}
}

// devLaunchKitMarkerRows are the kit's marker rows, kind and name.
func devLaunchKitMarkerRows(t *testing.T) [][2]string {
	t.Helper()
	var rows [][2]string
	for _, m := range devLaunchKitBlock(string(devLaunchKitRead(t, devLaunchKitScript)), "L_MARKERS") {
		if kind, name, ok := strings.Cut(m, " "); ok {
			rows = append(rows, [2]string{kind, name})
		}
	}
	return rows
}

func devLaunchKitRefusesMarkers(t *testing.T) {
	devLaunchKitUnprivileged(t)
	rows := devLaunchKitMarkerRows(t)
	if len(rows) != 9 {
		t.Fatalf("the kit has %d markers, want 9", len(rows))
	}
	for _, r := range rows {
		root_ := devLaunchKitRoot(t, "full")
		p := filepath.Join(root_, r[1])
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if r[0] == "dir" {
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatal(err)
			}
			// An empty marker folder does not refuse.
			out, code, _ := devLaunchKitSampleRun(t, root_, root_+"/out-empty", "full")
			if code != 0 || !strings.HasSuffix(out, "write: ok\n") {
				t.Errorf("an empty folder %s refused: exit %d\n%s", r[1], code, out)
			}
			if err := os.WriteFile(filepath.Join(p, "entry"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		out, code, called := devLaunchKitSampleRun(t, root_, root_+"/out", "full")
		if code != 2 || !strings.HasPrefix(out, "refused: production-host "+r[1]) {
			t.Errorf("marker %s: exit %d: %s", r[1], code, out)
		}
		devLaunchKitNoCalls(t, called, "marker "+r[1])
		if _, err := os.Stat(root_ + "/out"); err == nil {
			t.Errorf("marker %s: OUT was made", r[1])
		}
	}
}

func devLaunchKitNoDevConfig(t *testing.T) {
	devLaunchKitUnprivileged(t)
	names := devLaunchKitNameMap(t)
	for _, c := range []struct{ drop, code string }{{names["CONFIG_DIR"], "no-dev-config"}, {names["LIB_DIR"], "no-dev-libdir"}} {
		root_ := devLaunchKitRoot(t, "full")
		if err := os.RemoveAll(root_ + c.drop); err != nil {
			t.Fatal(err)
		}
		out, code, _ := devLaunchKitSampleRun(t, root_, root_+"/out", "full")
		if code != 2 || !strings.HasPrefix(out, "refused: "+c.code) {
			t.Errorf("without %s: exit %d: %s", c.drop, code, out)
		}
		if _, err := os.Stat(root_ + "/out"); err == nil {
			t.Errorf("without %s: OUT was made", c.drop)
		}
	}
}

// devLaunchKitHostlayoutFields are the string fields of a table of
// internal/hostlayout, `var NAME = Layout{...}`.
func devLaunchKitHostlayoutFields(t *testing.T, file, name string) map[string]string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root(t), file), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, s := range gd.Specs {
			vs, ok := s.(*ast.ValueSpec)
			if !ok || len(vs.Names) != 1 || vs.Names[0].Name != name || len(vs.Values) != 1 {
				continue
			}
			lit, ok := vs.Values[0].(*ast.CompositeLit)
			if !ok {
				t.Fatalf("%s: %s is not a composite literal", file, name)
			}
			for _, e := range lit.Elts {
				kv, ok := e.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				if bl, ok := kv.Value.(*ast.BasicLit); ok && bl.Kind == token.STRING {
					if s, err := strconv.Unquote(bl.Value); err == nil {
						out[kv.Key.(*ast.Ident).Name] = s
					}
				}
			}
		}
	}
	if len(out) == 0 {
		t.Fatalf("%s has no table %s", file, name)
	}
	return out
}

// devLaunchKitCheckHostRows are the rows of CheckHost's marker list, in its
// order, as `file NAME` and `dir NAME`.
func devLaunchKitCheckHostRows(t *testing.T) []string {
	t.Helper()
	prod := devLaunchKitHostlayoutFields(t, "internal/hostlayout/production.go", "production")
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root(t), "internal/hostlayout/layout_devlaunch.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var rows []string
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != "CheckHost" {
			continue
		}
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			at, ok := lit.Type.(*ast.ArrayType)
			if !ok {
				return true
			}
			if _, ok := at.Elt.(*ast.StructType); !ok {
				return true
			}
			for _, e := range lit.Elts {
				el, ok := e.(*ast.CompositeLit)
				if !ok || len(el.Elts) != 2 {
					t.Fatalf("a marker row is not {name, folder}")
				}
				var name string
				switch v := el.Elts[0].(type) {
				case *ast.BasicLit:
					name, err = strconv.Unquote(v.Value)
					if err != nil {
						t.Fatal(err)
					}
				case *ast.CallExpr:
					sel, ok := v.Args[0].(*ast.SelectorExpr)
					if !ok || len(v.Args) != 1 || prod[sel.Sel.Name] == "" {
						t.Fatalf("a marker name is not rel(production.X)")
					}
					name = strings.TrimPrefix(prod[sel.Sel.Name], "/")
				default:
					t.Fatalf("a marker name of an unknown form")
				}
				kind := map[string]string{"false": "file", "true": "dir"}[devLaunchKitIdent(el.Elts[1])]
				if kind == "" {
					t.Fatalf("a marker's folder flag is not true or false")
				}
				rows = append(rows, kind+" "+name)
			}
			return false
		})
	}
	return rows
}

// devLaunchKitIdent is the text of an identifier expression (true or false).
func devLaunchKitIdent(e ast.Expr) string {
	if id, ok := e.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

func devLaunchKitMarkerList(t *testing.T) {
	rows := devLaunchKitCheckHostRows(t)
	if len(rows) < 9 {
		t.Fatalf("read %d marker rows of CheckHost, want at least 9", len(rows))
	}
	script := string(devLaunchKitRead(t, devLaunchKitScript))
	var got []string
	for _, m := range devLaunchKitBlock(script, "L_MARKERS") {
		if m != "" {
			got = append(got, m)
		}
	}
	if !slices.Equal(got, rows) {
		t.Errorf("the kit's markers are\n%s\nCheckHost's are\n%s", strings.Join(got, "\n"), strings.Join(rows, "\n"))
	}
	helper := string(devLaunchKitRead(t, "qualification/devlaunch/deploy-root.sh"))
	if a, b := strings.Join(devLaunchKitBlock(helper, "L_MARKERS"), "\n"), strings.Join(devLaunchKitBlock(script, "L_MARKERS"), "\n"); a != b || a == "" {
		t.Errorf("L_MARKERS differs from deploy-root.sh's")
	}
	if a, b := devLaunchKitFunc(helper, "marker_hit"), devLaunchKitFunc(script, "marker_hit"); a != b || a == "" {
		t.Errorf("marker_hit differs from deploy-root.sh's")
	}
	if !strings.Contains(script, "# markers: hostlayout dev CheckHost, in its order\nL_MARKERS='\n") {
		t.Error("the marker block has not its source comment")
	}
}

func devLaunchKitRenderNamesBad(t *testing.T) {
	tree := devLaunchKitTree(t)
	names := filepath.Join(tree, devLaunchKitNames)
	original := string(mustRead(t, names))
	type tcase struct{ name, data, reason string }
	cases := []tcase{{"unknown", original + "EXTRA value # kit\n", "unknown name EXTRA"}}
	for _, kv := range [][2]string{
		{"RENDER_WITNESS_USER", "ataniq-render-witness-dev # hostlayout RenderWitnessUser"},
		{"RENDER_GATE_GROUP", "ataniq-render-gate-dev # hostlayout RenderGateGroup"},
	} {
		key := kv[0]
		line := key + " " + kv[1] + "\n"
		if !strings.Contains(original, line) {
			t.Fatalf("%s has no line %q", devLaunchKitNames, line)
		}
		cases = append(cases,
			tcase{key + "/missing", strings.Replace(original, line, "", 1), "the name " + key + " is missing"},
			tcase{key + "/duplicate", original + line, "a name appears twice"},
			tcase{key + "/release-in-dev", strings.Replace(original, line, strings.Replace(line, "-dev ", " ", 1), 1), key + " does not match MODE devlaunch"},
		)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svcInstallWrite(t, names, tc.data)
			out, code := devLaunchKitRun(t, devLaunchKitRunOpts{script: filepath.Join(tree, devLaunchKitScript)}, "--dry")
			if code != 2 || !strings.HasPrefix(out, "refused: names ") || !strings.HasSuffix(out, tc.reason+"\n") {
				t.Errorf("exit %d, output %q, want names refusal for %q", code, out, tc.reason)
			}
		})
	}
}

func devLaunchKitNamesFromHostlayout(t *testing.T) {
	script := string(devLaunchKitRead(t, devLaunchKitScript))
	dev := devLaunchKitHostlayoutFields(t, "internal/hostlayout/layout_devlaunch.go", "dev")
	l := devLaunchKitLLines(t, script)
	want := map[string]string{
		"L_SEAT_PINS": "SeatPins", "L_DESKS": "Desks", "L_WAIVER": "RecordPath", "L_PRODUCTION_PINS": "ProductionPinsPath",
		"L_RECORDINGS": "RecordingsDir",
	}
	for name, field := range want {
		if l[name][0] != dev[field] || l[name][1] != "hostlayout dev "+field {
			t.Errorf("%s = %v, want %s from hostlayout dev %s", name, l[name], dev[field], field)
		}
	}
	// cmd/ataniq-desk's confPath.
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root(t), "cmd/ataniq-desk/conf_linux.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	conf := ""
	for _, d := range f.Decls {
		if gd, ok := d.(*ast.GenDecl); ok && gd.Tok == token.CONST {
			for _, s := range gd.Specs {
				if vs := s.(*ast.ValueSpec); len(vs.Names) == 1 && vs.Names[0].Name == "confPath" {
					conf, _ = strconv.Unquote(vs.Values[0].(*ast.BasicLit).Value)
				}
			}
		}
	}
	if conf == "" || l["L_DESK_CONF"][0] != conf || l["L_DESK_CONF"][1] != "cmd/ataniq-desk confPath" {
		t.Errorf("L_DESK_CONF = %v, want %q from cmd/ataniq-desk confPath", l["L_DESK_CONF"], conf)
	}
	for name := range l {
		if name != "L_MARKERS" && want[name] == "" && name != "L_DESK_CONF" {
			t.Errorf("the kit has a constant %s that is not one of the six", name)
		}
	}
	if !strings.Contains(script, "deploy/ai-host/names/dev.names") || strings.Contains(script, "release.names") {
		t.Error("the kit does not read deploy/ai-host/names/dev.names alone")
	}
	// No other code line holds a fixed host path, and none holds a path of the names file.
	names := devLaunchKitNameMap(t)
	fixed := regexp.MustCompile(`/etc/ataniq|/usr/lib/ataniq|/var/lib/ataniq|/run/ataniq`)
	for _, line := range devLaunchKitCode(script) {
		if strings.HasPrefix(line, "L_") {
			continue
		}
		if m := fixed.FindString(line); m != "" {
			t.Errorf("a code line holds %q: %s", m, line)
		}
		for _, k := range []string{"LIB_DIR", "CONFIG_DIR", "MANAGED_CONFIG", "HOME_CONFIG", "HOME_ROOT", "DAEMON_STATE", "DAEMON_RUN", "INSTANCE_RUN"} {
			if strings.Contains(line, names[k]) {
				t.Errorf("a code line holds the value of %s: %s", k, line)
			}
		}
	}
	// Static rules the kit keeps: the programs it may not run appear only in step texts.
	forbidden := regexp.MustCompile("(^|[\\s;|&(`$])(" + strings.Join(devLaunchKitForbidden, "|") + ")([\\s;|&)`]|$)")
	for _, line := range devLaunchKitCode(script) {
		if forbidden.MatchString(line) {
			t.Errorf("a code line names a forbidden program: %s", line)
		}
	}
	devLaunchKitStepsStatic(t, script)
}

// devLaunchKitStepsStatic holds the kit's source to the shape of its steps: a
// TOOLS constant, a steps() of step calls and the K_WHO table.
func devLaunchKitStepsStatic(t *testing.T, script string) {
	t.Helper()
	if !strings.Contains(script, "\nTOOLS='") || devLaunchKitFunc(script, "steps") == "" {
		t.Error("the kit has no TOOLS constant or no steps()")
	}
	// Every line of steps() is a call of step, or the continuation of a call: the line before
	// it ends in a backslash. The lines of a call hold whole words, so each has an even
	// number of quotes.
	body := devLaunchKitFunc(script, "steps")
	continued := false
	for _, line := range strings.Split(body, "\n")[1:] {
		if line == "}" || line == "" {
			continue
		}
		switch {
		case continued:
		case strings.HasPrefix(line, "step "):
		default:
			t.Errorf("steps() holds a line that is no step call: %s", line)
		}
		if strings.Count(line, `"`)%2 == 1 {
			t.Errorf("steps() holds a line that cuts a word: %s", line)
		}
		continued = strings.HasSuffix(line, `\`)
	}
	if !strings.Contains(script, "\nshq() {\n") {
		t.Error("the kit has no shq()")
	}
	if got := devLaunchKitBlock(script, "K_WHO"); len(got) != len(devLaunchKitWho) {
		t.Errorf("K_WHO has %d lines", len(got))
	}
}

// devLaunchKitWriteSample runs the full sample write and returns ROOT and OUT.
func devLaunchKitWriteSample(t *testing.T, set string) (root_, out, text string) {
	t.Helper()
	devLaunchKitUnprivileged(t)
	root_ = devLaunchKitRoot(t, set)
	out = root_ + "/out"
	text, code, called := devLaunchKitSampleRun(t, root_, out, set)
	if code != 0 || !strings.HasSuffix(text, "write: ok\n") {
		t.Fatalf("the %s sample write exited %d:\n%s", set, code, text)
	}
	devLaunchKitNoCalls(t, called, "the sample write")
	return root_, out, text
}

func devLaunchKitSampleWrite(t *testing.T) {
	root_ := devLaunchKitRoot(t, "full")
	before := devLaunchKitSnapshot(t, root_)
	out := root_ + "/out"
	text, code, called := devLaunchKitSampleRun(t, root_, out, "full")
	if code != 0 || !strings.HasSuffix(text, "write: ok\n") {
		t.Fatalf("the full sample write exited %d:\n%s", code, text)
	}
	devLaunchKitNoCalls(t, called, "the sample write")
	info, err := os.Stat(out)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("OUT is %v %v, want mode 0700", info, err)
	}
	ents, err := os.ReadDir(out)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range ents {
		got = append(got, e.Name())
		fi, _ := e.Info()
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v, want 0600", e.Name(), fi.Mode().Perm())
		}
	}
	want := append(slices.Clone(devLaunchKitFiles), "SHA256SUMS", "STEPS")
	sort.Strings(want)
	if !slices.Equal(got, want) {
		t.Errorf("OUT holds %v, want %v", got, want)
	}
	for _, f := range devLaunchKitFiles {
		golden := devLaunchKitRead(t, devLaunchKitSamples+"/golden/full/"+f)
		b, err := os.ReadFile(filepath.Join(out, f))
		if err != nil || !bytes.Equal(b, golden) {
			t.Errorf("%s differs from its golden (%v)", f, err)
		}
		if !strings.Contains(text, "wrote "+f+" sha256 "+devLaunchKitSha(golden)+"\n") {
			t.Errorf("the output does not say wrote %s with its hash", f)
		}
	}
	c := exec.Command("sha256sum", "-c", "--quiet", "SHA256SUMS")
	c.Dir = out
	if o, err := c.CombinedOutput(); err != nil {
		t.Errorf("sha256sum -c: %v\n%s", err, o)
	}
	sums := string(devLaunchKitReadPath(t, filepath.Join(out, "SHA256SUMS")))
	var order []string
	for _, line := range strings.Split(strings.TrimSpace(sums), "\n") {
		order = append(order, strings.Fields(line)[1])
	}
	if !slices.Equal(order, devLaunchKitFiles) {
		t.Errorf("SHA256SUMS lists %v, want the file table's order %v", order, devLaunchKitFiles)
	}
	steps := string(devLaunchKitReadPath(t, filepath.Join(out, "STEPS")))
	for _, line := range strings.Split(strings.TrimSuffix(steps, "\n"), "\n") {
		if !strings.Contains(text, line+"\n") {
			t.Errorf("STEPS holds a line the write did not print: %s", line)
		}
	}
	// Nothing else under ROOT changed.
	after := devLaunchKitSnapshot(t, root_)
	for p, v := range after {
		if p == "out" || strings.HasPrefix(p, "out/") {
			continue
		}
		if before[p] != v {
			t.Errorf("%s changed: %q -> %q", p, before[p], v)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			t.Errorf("%s was removed", p)
		}
	}
}

func devLaunchKitReadPath(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func devLaunchKitSkips(t *testing.T) {
	_, out, text := devLaunchKitWriteSample(t, "early")
	ents, _ := os.ReadDir(out)
	var got []string
	for _, e := range ents {
		got = append(got, e.Name())
	}
	if want := []string{"SHA256SUMS", "STEPS", "home-config.json", "projects"}; !slices.Equal(got, want) {
		t.Errorf("the early write made %v, want %v", got, want)
	}
	for _, f := range []string{"home-config.json", "projects"} {
		b, err := os.ReadFile(filepath.Join(out, f))
		if err != nil || !bytes.Equal(b, devLaunchKitRead(t, devLaunchKitSamples+"/golden/early/"+f)) {
			t.Errorf("early %s differs from its golden (%v)", f, err)
		}
	}
	skipped := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "skipped ") {
			name, why, ok := strings.Cut(strings.TrimPrefix(line, "skipped "), ": ")
			if !ok || why == "" {
				t.Errorf("a skipped line without a reason: %s", line)
			}
			skipped[name] = true
		}
	}
	for _, n := range []string{"INST16.conf", "managed.json", "seat-pins", "desks", "desk.conf", "waiver.draft.json"} {
		if !skipped[n] {
			t.Errorf("the early write does not skip %s: %v", n, skipped)
		}
	}
	if len(skipped) != 6 {
		t.Errorf("the early write skipped %d files, want 6", len(skipped))
	}
}

func devLaunchKitNeedsLogID(t *testing.T) {
	_, out, text := devLaunchKitWriteSample(t, "nolog")
	if _, err := os.Stat(filepath.Join(out, devLaunchKitInst16+".conf")); err == nil {
		t.Error("the nolog write made the instance file")
	}
	if n := strings.Count(text, "\nskipped "); n != 1 || !strings.Contains(text, "skipped "+devLaunchKitInst16+".conf: log_id absent") {
		t.Errorf("the nolog write skipped %d files:\n%s", n, text)
	}
	for _, f := range devLaunchKitFiles {
		if f == devLaunchKitInst16+".conf" {
			continue
		}
		if _, err := os.Stat(filepath.Join(out, f)); err != nil {
			t.Errorf("the nolog write lacks %s", f)
		}
	}
	got := string(devLaunchKitReadPath(t, filepath.Join(out, "managed.json")))
	if strings.Contains(got, `"log_id"`) {
		t.Error("the nolog managed.json has a log_id member")
	}
	golden := string(devLaunchKitRead(t, devLaunchKitSamples+"/golden/full/managed.json"))
	var kept []string
	for _, l := range strings.Split(golden, "\n") {
		if !strings.Contains(l, `"log_id"`) {
			kept = append(kept, l)
		}
	}
	strip := func(s string) string {
		return strings.ReplaceAll(strings.NewReplacer(" ", "", "\n", "").Replace(s), ",}", "}")
	}
	if strip(strings.Join(kept, "\n")) != strip(got) {
		t.Errorf("the nolog managed.json is not the golden without log_id:\n%s", got)
	}
}

func devLaunchKitMustAgree(t *testing.T) {
	devLaunchKitUnprivileged(t)
	out, code := devLaunchKitRun(t, devLaunchKitRunOpts{}, "--self-test")
	if code != 0 || !strings.Contains(out, "self-test: ok bad mismatch-two-authorities\n") {
		t.Fatalf("the self-test does not run the mismatch case: exit %d\n%s", code, out)
	}
	exp := string(devLaunchKitRead(t, devLaunchKitSamples+"/bad/mismatch-two-authorities/expected.txt"))
	if !strings.HasPrefix(exp, "refused: mismatch ") {
		t.Errorf("the mismatch case expects %q", exp)
	}
	// The same pair through --write is refused before OUT, and before the host is looked at.
	dir := t.TempDir()
	o := filepath.Join(dir, "out")
	bad := filepath.Join(root(t), devLaunchKitSamples, "bad/mismatch-two-authorities/daemon-export")
	text, code := devLaunchKitRun(t, devLaunchKitRunOpts{}, "--write", o, "--inputs", filepath.Join(root(t), devLaunchKitSamples, "full/inputs"),
		"--daemon-export", bad, "--home-pins", filepath.Join(root(t), devLaunchKitSamples, "full/home-pins"))
	if code != 2 || !strings.HasPrefix(text, "refused: mismatch ") {
		t.Errorf("--write with two authorities: exit %d: %s", code, text)
	}
	if _, err := os.Stat(o); err == nil {
		t.Error("--write with two authorities made OUT")
	}
	// A source check: the judgment comes before the folder is made.
	body := devLaunchKitFunc(string(devLaunchKitRead(t, devLaunchKitScript)), "do_write")
	judge, mk := strings.Index(body, "judge_all || refuse_err"), strings.Index(body, `mkdir "$OUTP"`)
	if judge < 0 || mk < 0 || judge > mk {
		t.Errorf("judge_all is at %d, the mkdir of OUTP at %d in do_write", judge, mk)
	}
	if strings.Contains(body, `"$OUT"`) || strings.Contains(body, `"$OUT/`) {
		t.Error("do_write makes or writes a path through OUT: every write goes to the physical OUTP")
	}
}

// devLaunchKitSample is the path of a file of the samples.
func devLaunchKitSample(t *testing.T, rel string) string {
	t.Helper()
	return filepath.Join(root(t), devLaunchKitSamples, rel)
}

func devLaunchKitSlotIsTheDaemons(t *testing.T) {
	devLaunchKitUnprivileged(t)
	out, code := devLaunchKitRun(t, devLaunchKitRunOpts{}, "--self-test")
	if code != 0 {
		t.Fatalf("--self-test exited %d:\n%s", code, out)
	}
	notHex := regexp.MustCompile(`^refused: inputs line [0-9]+: slot_authority: not 64 lower-case hex digits, not all zero \(the daemon's authority\)\n$`)
	want := map[string]*regexp.Regexp{
		"slot-authority-not-hex":  notHex,
		"mismatch-slot-authority": regexp.MustCompile(`^refused: mismatch the slot's authority is not the export's authority\n$`),
		"mismatch-ledger-store":   regexp.MustCompile(`^refused: mismatch the pins' ledger is not the slot's authority and store\n$`),
	}
	for c, re := range want {
		if !strings.Contains(out, "\nself-test: ok bad "+c+"\n") {
			t.Errorf("the self-test did not run the bad case %s", c)
		}
		if exp := string(devLaunchKitRead(t, devLaunchKitSamples+"/bad/"+c+"/expected.txt")); !re.MatchString(exp) {
			t.Errorf("%s/expected.txt is %q", c, exp)
		}
	}
	// Through --write the same refusals come before OUT and before the host is looked at.
	full := func(f string) string { return devLaunchKitSample(t, "full/"+f) }
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"another slot authority", []string{"--inputs", devLaunchKitSample(t, "bad/mismatch-slot-authority/inputs"), "--daemon-export", full("daemon-export"), "--home-pins", full("home-pins")}, "refused: mismatch the slot's authority is not the export's authority\n"},
		{"another ledger store", []string{"--inputs", full("inputs"), "--daemon-export", full("daemon-export"), "--home-pins", devLaunchKitSample(t, "bad/mismatch-ledger-store/home-pins")}, "refused: mismatch the pins' ledger is not the slot's authority and store\n"},
		{"a slot authority that is a word", []string{"--inputs", devLaunchKitSample(t, "bad/slot-authority-not-hex/inputs")}, ""},
	} {
		o := filepath.Join(t.TempDir(), "out")
		text, code := devLaunchKitRun(t, devLaunchKitRunOpts{}, append([]string{"--write", o}, c.args...)...)
		if code != 2 || (c.want != "" && text != c.want) || (c.want == "" && !notHex.MatchString(text)) {
			t.Errorf("%s: exit %d: %q", c.name, code, text)
		}
		if _, err := os.Stat(o); err == nil {
			t.Errorf("%s: --write made OUT", c.name)
		}
	}
	// The samples agree: the slot is the daemon's and the ledger is the slot's.
	var exp struct {
		Authority string `json:"authority"`
	}
	if err := json.Unmarshal(devLaunchKitRead(t, devLaunchKitSamples+"/full/daemon-export"), &exp); err != nil || len(exp.Authority) != 64 {
		t.Fatalf("the sample export: %v %q", err, exp.Authority)
	}
	slot := func(set string) map[string]string {
		m := map[string]string{}
		for _, line := range strings.Split(string(devLaunchKitRead(t, devLaunchKitSamples+"/"+set+"/inputs")), "\n") {
			if k, v, ok := strings.Cut(line, " "); ok && !strings.HasPrefix(k, "#") {
				m[k] = v
			}
		}
		return m
	}
	for _, set := range []string{"early", "full"} {
		if got := slot(set)["slot_authority"]; got != exp.Authority {
			t.Errorf("%s/inputs slot_authority is %q, the export's authority is %q", set, got, exp.Authority)
		}
	}
	store := slot("full")["slot_store"]
	for _, p := range []string{"home-pins", "home-pins-absent"} {
		pins := devLaunchKitPins(t, p)
		if pins["ledger_authority"] != exp.Authority || pins["ledger_store"] != store {
			t.Errorf("%s: ledger %q %q, want the slot's %q %q", p, pins["ledger_authority"], pins["ledger_store"], exp.Authority, store)
		}
	}
	for _, g := range []string{"early/home-config.json", "full/home-config.json", "full/managed.json", "full/waiver.draft.json"} {
		if b := devLaunchKitRead(t, devLaunchKitSamples+"/golden/"+g); !bytes.Contains(b, []byte(`"authority": "`+exp.Authority+`"`)) && !bytes.Contains(b, []byte(`"authority":"`+exp.Authority+`"`)) {
			t.Errorf("golden/%s carries no authority of the export", g)
		}
	}
	var managed struct {
		Witness struct {
			Slot struct{ Authority, Store string }
		}
		Home struct {
			Ledger struct{ Authority, Store string }
		}
	}
	if err := json.Unmarshal(devLaunchKitRead(t, devLaunchKitSamples+"/golden/full/managed.json"), &managed); err != nil {
		t.Fatal(err)
	}
	if managed.Witness.Slot.Authority != exp.Authority || managed.Home.Ledger.Authority != exp.Authority ||
		managed.Witness.Slot.Store != store || managed.Home.Ledger.Store != store {
		t.Errorf("managed.json: slot %v, ledger %v, want %s and %s in both", managed.Witness.Slot, managed.Home.Ledger, exp.Authority, store)
	}
	var cfg struct {
		Slot struct{ Authority, Store string }
	}
	if err := json.Unmarshal(devLaunchKitRead(t, devLaunchKitSamples+"/golden/full/home-config.json"), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Slot.Authority != exp.Authority || cfg.Slot.Store != store {
		t.Errorf("home-config.json: slot %v", cfg.Slot)
	}
}

func devLaunchKitSampleOutBelowRoot(t *testing.T) {
	devLaunchKitUnprivileged(t)
	root_ := devLaunchKitRoot(t, "full")
	other, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(root_, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root_, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root_, "real"), filepath.Join(root_, "inlink")); err != nil {
		t.Fatal(err)
	}
	// A link on the way that leaves ROOT: refused before anything is made.
	text, code, called := devLaunchKitSampleRun(t, root_, root_+"/link/out", "full")
	if code != 2 || !strings.HasPrefix(text, "refused: sample ") {
		t.Errorf("OUT through a link out of ROOT: exit %d: %s", code, text)
	}
	devLaunchKitNoCalls(t, called, "OUT through a link out of ROOT")
	devLaunchKitEmpty(t, other, "a refused sample write")
	// A link that stays below ROOT: written at the physical path, which the steps name.
	text, code, called = devLaunchKitSampleRun(t, root_, root_+"/inlink/out", "full")
	if code != 0 || !strings.HasSuffix(text, "write: ok\n") {
		t.Fatalf("OUT through a link below ROOT: exit %d: %s", code, text)
	}
	devLaunchKitNoCalls(t, called, "OUT through a link below ROOT")
	for _, f := range devLaunchKitFiles {
		if _, err := os.Stat(filepath.Join(root_, "real/out", f)); err != nil {
			t.Errorf("the physical OUT lacks %s: %v", f, err)
		}
	}
	line := ""
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, "    install ") || strings.Contains(l, "step home-config ") {
			line += l + "\n"
		}
	}
	if !strings.Contains(line, root_+"/real/out/home-config.json") || strings.Contains(line, "/inlink/") {
		t.Errorf("the home-config step does not name the physical OUT:\n%s", line)
	}
	if b, err := os.ReadFile(filepath.Join(root_, "real/out/STEPS")); err != nil || strings.Contains(string(b), "/inlink/") {
		t.Errorf("STEPS names the link (%v)", err)
	}
}

func devLaunchKitPhysicalOutPrintable(t *testing.T) {
	devLaunchKitUnprivileged(t)
	root_ := devLaunchKitRoot(t, "full")
	// OUT's text is printable ASCII, and its parent is a link below ROOT to a
	// folder whose own name is not: the physical path is what the kit writes.
	if err := os.Mkdir(filepath.Join(root_, "e"), 0o755); err != nil {
		t.Fatal(err)
	}
	const refusal = "refused: out the physical path of OUT holds a blank or a control byte\n"
	for i, c := range []struct{ name, target string }{
		{"an escape", "d\x1b[31mX"},
		{"a blank", "with blank"},
		{"a tab", "t\tx"},
		{"DEL", "del\x7fx"},
		{"a byte over 127", "p\xc3\xa9x"},
		{"a newline, with a sibling that lacks it", "e\n"},
	} {
		target := filepath.Join(root_, c.target)
		if err := os.Mkdir(target, 0o755); err != nil {
			t.Fatal(err)
		}
		link := "link" + strconv.Itoa(i)
		if err := os.Symlink(target, filepath.Join(root_, link)); err != nil {
			t.Fatal(err)
		}
		text, code, called := devLaunchKitSampleRun(t, root_, root_+"/"+link+"/out", "full")
		if code != 2 || text != refusal {
			t.Errorf("%s: exit %d: %q", c.name, code, text)
		}
		devLaunchKitNoCalls(t, called, c.name)
		devLaunchKitEmpty(t, target, c.name)
	}
	devLaunchKitEmpty(t, filepath.Join(root_, "e"), "the newline case's sibling")
	// A link to a plain folder still writes, at its physical path.
	if err := os.Mkdir(filepath.Join(root_, "plain"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root_, "plain"), filepath.Join(root_, "plainlink")); err != nil {
		t.Fatal(err)
	}
	text, code, called := devLaunchKitSampleRun(t, root_, root_+"/plainlink/out", "full")
	if code != 0 || !strings.HasSuffix(text, "write: ok\n") {
		t.Fatalf("OUT through a link to a plain folder: exit %d: %s", code, text)
	}
	devLaunchKitNoCalls(t, called, "OUT through a link to a plain folder")
	if !strings.Contains(text, root_+"/plain/out/home-config.json") || strings.Contains(text, "/plainlink/") {
		t.Errorf("the steps do not name the physical OUT:\n%s", text)
	}
}

func devLaunchKitPrintedPaths(t *testing.T) {
	devLaunchKitUnprivileged(t)
	dir := t.TempDir()
	goodInputs, goodExport := devLaunchKitSample(t, "full/inputs"), devLaunchKitSample(t, "full/daemon-export")
	const refusal = "refused: %s path: a byte that is not printable ASCII\n"
	for _, c := range []struct {
		name, code string
		args       []string
	}{
		{"a tab in the inputs path", "inputs", []string{"--inputs", dir + "/a\tb"}},
		{"a newline in the inputs path", "inputs", []string{"--inputs", dir + "/a\nb"}},
		{"an escape in the export path", "daemon-export", []string{"--inputs", goodInputs, "--daemon-export", dir + "/e\x1bx"}},
		{"DEL in the export path", "daemon-export", []string{"--inputs", goodInputs, "--daemon-export", dir + "/e\x7fx"}},
		{"a byte over 127 in the pins path", "home-pins", []string{"--inputs", goodInputs, "--daemon-export", goodExport, "--home-pins", dir + "/p\xc3\xa9x"}},
		{"an escape in the pins path", "home-pins", []string{"--inputs", goodInputs, "--daemon-export", goodExport, "--home-pins", dir + "/p\x1bx"}},
	} {
		o := filepath.Join(dir, "out")
		text, code := devLaunchKitRun(t, devLaunchKitRunOpts{}, append([]string{"--write", o}, c.args...)...)
		if code != 2 || text != strings.Replace(refusal, "%s", c.code, 1) {
			t.Errorf("%s: exit %d: %q", c.name, code, text)
		}
		if _, err := os.Stat(o); err == nil {
			t.Errorf("%s: --write made OUT", c.name)
		}
	}
	// A blank is allowed in these paths (the steps print it quoted): it goes on to the host
	// checks, which refuse it where the dev folders are missing. Where they exist this machine
	// is the scratch machine and no real --write is made.
	if devLaunchKitHoldsDevFolders(t) {
		t.Log("this machine holds the dev folders: no real --write here")
		return
	}
	spaced := filepath.Join(dir, "with blank", "inputs")
	if err := os.MkdirAll(filepath.Dir(spaced), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spaced, devLaunchKitRead(t, devLaunchKitSamples+"/full/inputs"), 0o644); err != nil {
		t.Fatal(err)
	}
	o := filepath.Join(dir, "out-blank")
	text, code := devLaunchKitRun(t, devLaunchKitRunOpts{}, "--write", o, "--inputs", spaced)
	if code != 2 || !regexp.MustCompile(`^refused: (production-host|no-dev-config|no-dev-libdir)`).MatchString(text) {
		t.Errorf("an inputs path with a blank: exit %d: %s", code, text)
	}
	if _, err := os.Stat(o); err == nil {
		t.Error("--write made OUT")
	}
}

// devLaunchKitPins reads the eight lines of a home pins sample.
func devLaunchKitPins(t *testing.T, name string) map[string]string {
	t.Helper()
	m := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(devLaunchKitRead(t, devLaunchKitSamples+"/full/"+name))), "\n") {
		k, v, _ := strings.Cut(line, "=")
		m[k] = v
	}
	return m
}

// devLaunchKitBlob is the SSH blob of an Ed25519 key.
func devLaunchKitBlob(t *testing.T, keyHex string) []byte {
	t.Helper()
	key, err := hex.DecodeString(keyHex)
	if err != nil || len(key) != 32 {
		t.Fatalf("key %q: %v", keyHex, err)
	}
	b := binary.BigEndian.AppendUint32(nil, uint32(len("ssh-ed25519")))
	b = append(b, "ssh-ed25519"...)
	b = binary.BigEndian.AppendUint32(b, uint32(len(key)))
	return append(b, key...)
}

func devLaunchKitKeysAndHashes(t *testing.T) {
	pins := devLaunchKitPins(t, "home-pins")
	blob := devLaunchKitBlob(t, pins["home_public_key"])
	instance := string(devLaunchKitRead(t, devLaunchKitSamples+"/golden/full/"+devLaunchKitInst16+".conf"))
	if want := "home-key ssh-ed25519 " + base64.StdEncoding.EncodeToString(blob) + "\n"; !strings.Contains(instance, want) {
		t.Errorf("the instance golden lacks %q", want)
	}
	sum := sha256.Sum256(blob)
	keyID := "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
	if pins["home_key_id"] != keyID {
		t.Errorf("home_key_id is %s, the OpenSSH fingerprint of home_public_key is %s", pins["home_key_id"], keyID)
	}
	var w map[string]any
	if err := json.Unmarshal(devLaunchKitRead(t, devLaunchKitSamples+"/golden/full/waiver.draft.json"), &w); err != nil {
		t.Fatal(err)
	}
	str := func(path ...string) string {
		var v any = w
		for _, p := range path {
			v = v.(map[string]any)[p]
		}
		s, _ := v.(string)
		return s
	}
	if str("home", "key_id") != keyID {
		t.Errorf("the waiver's home.key_id is %s, want %s", str("home", "key_id"), keyID)
	}
	machine := sha256.Sum256([]byte("ataniq.devlaunch.machine\x00" + strings.TrimSpace(string(devLaunchKitRead(t, devLaunchKitSamples+"/full/machine-id")))))
	if str("machine") != hex.EncodeToString(machine[:]) {
		t.Errorf("machine is %s, want %s", str("machine"), hex.EncodeToString(machine[:]))
	}
	if str("production_pins_sha256") != devLaunchKitSha(devLaunchKitRead(t, devLaunchKitSamples+"/full/production-pins")) {
		t.Error("production_pins_sha256 is not the hash of the sample pins file")
	}
	var wkey string
	for _, line := range strings.Split(string(devLaunchKitRead(t, devLaunchKitSamples+"/full/inputs")), "\n") {
		if v, ok := strings.CutPrefix(line, "witness_public_key "); ok {
			wkey = v
		}
	}
	kb, err := hex.DecodeString(wkey)
	if err != nil || len(kb) != 32 {
		t.Fatalf("the sample witness key %q: %v", wkey, err)
	}
	if str("witness", "public_key_sha256") != devLaunchKitSha(kb) {
		t.Error("public_key_sha256 is not the hash of the witness key's 32 bytes")
	}
	builds := map[string]string{
		"ataniqd": "DAEMON_EXE", "ataniq-holder": "HOLDER_EXE", "ataniq-launcher": "LAUNCHER_EXE",
		"ataniq-probe": "PROBE_EXE", "ataniq-hook": "HOOK_EXE", "ataniq-home": "HOME_EXE",
	}
	names := devLaunchKitNameMap(t)
	digests := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(devLaunchKitRead(t, devLaunchKitSamples+"/full/digests"))), "\n") {
		f := strings.Split(line, "  ")
		digests[f[1]] = f[0]
	}
	for rel, k := range builds {
		if got, want := str("builds", rel), digests[names[k]]; got == "" || got != want {
			t.Errorf("builds.%s is %q, the sample digest of %s is %q", rel, got, names[k], want)
		}
	}
	if str("builds", "release") != "0.1.0-test" {
		t.Errorf("builds.release is %q", str("builds", "release"))
	}
}

// devLaunchKitKeys records the path of every member of a JSON value; a member of
// an array of objects is recorded under the path and "[]".
func devLaunchKitKeys(path string, v any, out map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			out[path+"/"+k] = true
			devLaunchKitKeys(path+"/"+k, e, out)
		}
	case []any:
		for _, e := range x {
			devLaunchKitKeys(path+"[]", e, out)
		}
	}
}

func devLaunchKitWaiverMembers(t *testing.T) {
	draft := devLaunchKitRead(t, devLaunchKitSamples+"/golden/full/waiver.draft.json")
	fixture := devLaunchKitRead(t, "internal/activation/testdata/waiver.json")
	if bytes.Count(draft, []byte("\n")) != 1 || !bytes.HasSuffix(draft, []byte("}\n")) {
		t.Fatal("the draft is not one line and one LF")
	}
	decode := func(b []byte) map[string]any {
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	d, f := decode(draft), decode(fixture)
	dk, fk := map[string]bool{}, map[string]bool{}
	devLaunchKitKeys("", d, dk)
	devLaunchKitKeys("", f, fk)
	for k := range fk {
		if !dk[k] {
			t.Errorf("the draft lacks the fixture's member %s", k)
		}
	}
	for k := range dk {
		if !fk[k] {
			t.Errorf("the draft has the member %s, which the fixture has not", k)
		}
	}
	// Canonical: members sorted, no white space.
	canon, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if string(canon) != strings.TrimSuffix(string(draft), "\n") {
		t.Errorf("the draft is not its own canonical form:\n%s\n%s", canon, draft)
	}
	for _, k := range []string{"format", "schema", "phase", "absent_checks"} {
		if a, b := devLaunchKitJSON(d[k]), devLaunchKitJSON(f[k]); a != b {
			t.Errorf("%s is %s, the fixture's is %s", k, a, b)
		}
	}
	for _, k := range []string{"profile_digests", "providers"} {
		if a, ok := d[k].([]any); !ok || len(a) != 0 {
			t.Errorf("%s is %v, want []", k, d[k])
		}
	}
	signed, err1 := time.Parse(time.RFC3339, d["signed_at"].(string))
	after, err2 := time.Parse(time.RFC3339, d["not_after"].(string))
	if err1 != nil || err2 != nil || d["signed_at"] != devLaunchKitClock {
		t.Fatalf("signed_at %v not_after %v: %v %v", d["signed_at"], d["not_after"], err1, err2)
	}
	if got := after.Sub(signed); got != 7*24*time.Hour || got > 7*24*time.Hour {
		t.Errorf("not_after - signed_at = %v, want the sample's waiver_days, 7 days", got)
	}
	if d["activation_epoch"] != "3" || d["scope"] == nil {
		t.Errorf("activation_epoch %v scope %v", d["activation_epoch"], d["scope"])
	}
	scope := d["scope"].([]any)
	if len(scope) != 2 || scope[0].(map[string]any)["project"] != "alpha" || scope[1].(map[string]any)["project"] != "beta" {
		t.Errorf("scope = %v, want alpha and beta in order", scope)
	}
}

func devLaunchKitJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func devLaunchKitSeatAndDesk(t *testing.T) {
	pins := strings.Split(strings.TrimSuffix(string(devLaunchKitRead(t, devLaunchKitSamples+"/golden/full/seat-pins")), "\n"), "\n")
	if len(pins) < 1 || len(pins) > 4 {
		t.Errorf("seat-pins has %d pins, want 1 to 4", len(pins))
	}
	seen := map[string]bool{}
	for _, p := range pins {
		if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(p) || seen[p] {
			t.Errorf("seat pin %q is not 64 lower hex or repeats", p)
		}
		seen[p] = true
	}
	names := devLaunchKitNameMap(t)
	passwd := string(devLaunchKitRead(t, devLaunchKitSamples+"/full/passwd"))
	uid := func(account string) string {
		for _, line := range strings.Split(passwd, "\n") {
			if f := strings.Split(line, ":"); len(f) > 2 && f[0] == account {
				return f[2]
			}
		}
		t.Fatalf("no sample account %s", account)
		return ""
	}
	if got, want := string(devLaunchKitRead(t, devLaunchKitSamples+"/golden/full/desks")), uid(names["DESK_USER"])+" "+names["DESK_USER"]+" desk:owner owner\n"; got != want {
		t.Errorf("desks is %q, want %q", got, want)
	}
	// The third line names the dev layout's recordings folder, the kit's L_ line.
	recordings := devLaunchKitLLines(t, string(devLaunchKitRead(t, devLaunchKitScript)))["L_RECORDINGS"][0]
	if recordings == "" {
		t.Error("the kit has no L_RECORDINGS line")
	}
	want := "socket=" + names["INSTANCE_RUN"] + "/" + devLaunchKitInst16 + "/desk/desk.sock\nuid=" + uid(names["DAEMON_USER"]) + "\nrecordings=" + recordings + "\n"
	if got := string(devLaunchKitRead(t, devLaunchKitSamples+"/golden/full/desk.conf")); got != want {
		t.Errorf("desk.conf is %q, want %q", got, want)
	}
}

func devLaunchKitPrintsSteps(t *testing.T) {
	devLaunchKitUnprivileged(t)
	script := string(devLaunchKitRead(t, devLaunchKitScript))
	var table [][2]string
	for _, l := range devLaunchKitBlock(script, "K_WHO") {
		if id, who, ok := strings.Cut(l, " "); ok {
			table = append(table, [2]string{id, who})
		}
	}
	if !slices.Equal(table, devLaunchKitWho) {
		t.Errorf("K_WHO is\n%v\nwant\n%v", table, devLaunchKitWho)
	}
	dry, code := devLaunchKitRun(t, devLaunchKitRunOpts{}, "--dry")
	if code != 0 {
		t.Fatalf("--dry exited %d", code)
	}
	_, _, sample := devLaunchKitWriteSample(t, "full")
	for what, text := range map[string]string{"--dry": dry, "the sample write": sample} {
		got := devLaunchKitStepLines(text)
		if !slices.Equal(got, devLaunchKitWho) {
			t.Errorf("the steps of %s are\n%v", what, got)
		}
		count := map[string]int{}
		for _, s := range got {
			count[s[1]]++
		}
		// The owner's rulings: the one-time step and the dev witness's keys are the owner's;
		// every other root step of the bring-up is the lead's, typed in its root shell on the
		// scratch machine.
		if count["root, owner"] != 1 || count["owner"] != 1 || count["root, lead"] != 7 || count["lead"] != 2 {
			t.Errorf("%s: %d root, owner, %d owner, %d root, lead and %d lead steps, want 1, 1, 7 and 2", what, count["root, owner"], count["owner"], count["root, lead"], count["lead"])
		}
		if got[0] != [2]string{"one-time", "root, owner"} || got[len(got)-1] != [2]string{"witness", "owner"} {
			t.Errorf("%s: the steps start with %v and end with %v", what, got[0], got[len(got)-1])
		}
	}
	for _, want := range []string{devLaunchKitInst16, "01 02"} {
		if !strings.Contains(sample, want) {
			t.Errorf("the steps of the sample write do not carry %q", want)
		}
	}
	if !strings.Contains(sample, "the workspace, the managed inputs, the agent copy, the prepare mode and the stamp are not steps of this kit") {
		t.Error("the steps do not end with the note on the agent kit")
	}
}

// devLaunchKitCommands are the command lines of a step in an output: the lines of four
// blanks and the command that follow its step line.
func devLaunchKitCommands(out, id string) []string {
	var cmds []string
	in := false
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "step "):
			in = strings.HasPrefix(line, "step "+id+" (")
		case in && strings.HasPrefix(line, "    "):
			cmds = append(cmds, strings.TrimPrefix(line, "    "))
		default:
			in = false
		}
	}
	return cmds
}

// devLaunchKitStubRecording makes a folder of stubs that record their arguments, one per
// line, in NAME.args of a second folder; the folder is the whole PATH of a run.
func devLaunchKitStubRecording(t *testing.T, names ...string) (bin, rec string) {
	t.Helper()
	bin, rec = t.TempDir(), t.TempDir()
	for _, n := range names {
		body := testShebang + "for a in \"$@\"; do printf '%s\\n' \"$a\"; done > '" + filepath.Join(rec, n+".args") + "'\n"
		if err := os.WriteFile(filepath.Join(bin, n), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return bin, rec
}

// devLaunchKitTypeLine types one printed command line into a POSIX shell with only the
// recording stubs on PATH, and returns the argument vector the stub recorded.
func devLaunchKitTypeLine(t *testing.T, bin, rec, prog, line string) []string {
	t.Helper()
	file := filepath.Join(rec, prog+".args")
	os.Remove(file)
	cmd := exec.Command(testShPath, "-c", line)
	cmd.Dir = t.TempDir()
	cmd.Env = []string{"PATH=" + bin, "HOME=" + cmd.Dir, "LC_ALL=C"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("typing %q: %v\n%s", line, err, out)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Errorf("the line did not reach %s: %s", prog, line)
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

func devLaunchKitStepsQuoteEveryPath(t *testing.T) {
	devLaunchKitUnprivileged(t)
	names := devLaunchKitNameMap(t)
	lib := names["LIB_DIR"] + "/"
	for _, name := range []string{"run[1]", "q'x$(id);y*"} {
		root_ := devLaunchKitRoot(t, "full")
		if err := os.Mkdir(filepath.Join(root_, "run1"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root_, "run1/home-config.json"), []byte("decoy\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(root_, name)
		text, code, called := devLaunchKitSampleRun(t, root_, out, "full")
		if code != 0 || !strings.HasSuffix(text, "write: ok\n") {
			t.Fatalf("the sample write with OUT %q exited %d:\n%s", name, code, text)
		}
		devLaunchKitNoCalls(t, called, "the sample write")
		steps := string(devLaunchKitReadPath(t, filepath.Join(out, "STEPS")))
		bin, rec := devLaunchKitStubRecording(t, "install", "runuser")
		type run struct {
			id, prog string
			n        int
			want     []string
		}
		for _, r := range []run{
			{"home-config", "install", 0, []string{"-o", "root", "-g", "root", "-m", "0644", filepath.Join(out, "home-config.json"), names["HOME_CONFIG"]}},
			{"daemon-init", "runuser", 0, []string{"-u", names["DAEMON_USER"], "--", lib + names["DAEMON_EXE"], "init", "--managed", "--state-dir", names["DAEMON_STATE"]}},
			{"daemon-export", "runuser", 0, []string{"-u", names["DAEMON_USER"], "--", lib + names["DAEMON_EXE"], "identity", "export", "--state-dir", names["DAEMON_STATE"]}},
			{"home-init", "runuser", 0, []string{"-u", names["HOME_USER"], "--", lib + names["HOME_EXE"], "identity-init", "--config", names["HOME_CONFIG"]}},
			{"home-init", "runuser", 1, []string{"-u", names["HOME_USER"], "--", lib + names["HOME_EXE"], "pins", "--config", names["HOME_CONFIG"]}},
		} {
			cmds := devLaunchKitCommands(steps, r.id)
			if r.n >= len(cmds) {
				t.Errorf("OUT %q: step %s prints %d commands, want one at %d", name, r.id, len(cmds), r.n)
				continue
			}
			got := devLaunchKitTypeLine(t, bin, rec, r.prog, cmds[r.n])
			if !slices.Equal(got, r.want) {
				t.Errorf("OUT %q: step %s typed as it stands runs %s with\n%q\nwant\n%q", name, r.id, r.prog, got, r.want)
			}
			for _, a := range got {
				if strings.Contains(a, "/run1/") {
					t.Errorf("OUT %q: step %s names the sibling folder: %q", name, r.id, a)
				}
			}
		}
		if b := devLaunchKitReadPath(t, filepath.Join(root_, "run1/home-config.json")); string(b) != "decoy\n" {
			t.Errorf("the sibling changed: %q", b)
		}
	}
	// On the source: nothing steps() prints is a bare value.
	body := devLaunchKitFunc(string(devLaunchKitRead(t, devLaunchKitScript)), "steps")
	if body == "" {
		t.Fatal("no steps()")
	}
	body = regexp.MustCompile(`\$\(shq "[^"]*"\)`).ReplaceAllString(body, "")
	body = strings.NewReplacer("${S_NNS}", "", "$S_NNS", "").Replace(body)
	if m := regexp.MustCompile(`\$\{?(S_|N_|L_)[A-Z0-9_]*|\$\{?OUTP`).FindString(body); m != "" {
		t.Errorf("steps() prints a value that does not go through shq: %s", m)
	}
	// shq gives back each value as one word.
	script := string(devLaunchKitRead(t, devLaunchKitScript))
	fn := devLaunchKitFunc(script, "shq")
	if fn == "" {
		t.Fatal("no shq()")
	}
	bin, _ := devLaunchKitStubRecording(t)
	for _, v := range []string{"a'b", "''", "run[1]", "$(id)", "`id`", "x;y", "~u", "a b"} {
		cmd := exec.Command(testShPath, "-c", "SQ=\"'\"\n"+fn+"shq \"$1\"\n", "sh", v)
		cmd.Env = []string{"PATH=" + bin, "LC_ALL=C"}
		word, err := cmd.Output()
		if err != nil {
			t.Errorf("shq %q: %v", v, err)
			continue
		}
		back := exec.Command(testShPath, "-c", "printf '%s\\n' "+string(word))
		back.Env = []string{"PATH=" + bin, "LC_ALL=C"}
		got, err := back.Output()
		if err != nil || string(got) != v+"\n" {
			t.Errorf("shq %q is the word %s, which the shell reads as %q (%v)", v, word, got, err)
		}
	}
}

func devLaunchKitStopsAtTheDevWitness(t *testing.T) {
	devLaunchKitUnprivileged(t)
	dry, code := devLaunchKitRun(t, devLaunchKitRunOpts{}, "--dry")
	if code != 0 {
		t.Fatalf("--dry exited %d", code)
	}
	_, _, sample := devLaunchKitWriteSample(t, "full")
	names := devLaunchKitNameMap(t)
	forbidden := []string{"run --managed", "request-start", "managed-not-ready", "client enroll", "enroll prepare", "enroll finalize",
		"enroll-submit", "project enroll", "activation", "systemctl enable", names["DESK_SOCKET_UNIT"], names["ADMIN_SOCKET_UNIT"], names["DAEMON_UNIT"]}
	startWord := regexp.MustCompile(`(^|[^A-Za-z-])start(s|ed)?([^A-Za-z-]|$)`)
	for what, text := range map[string]string{"--dry": dry, "the sample write": sample} {
		ids := devLaunchKitStepLines(text)
		if !slices.Equal(ids, devLaunchKitWho) || ids[len(ids)-1][0] != "witness" {
			t.Errorf("%s: the steps are %v, want the eleven of K_WHO with witness last", what, ids)
		}
		lines := strings.Split(text, "\n")
		at := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "step witness (") })
		if at < 0 || at+2 >= len(lines) || !strings.HasPrefix(lines[at+1], "stop: ") || !strings.HasPrefix(lines[at+2], "note: ") {
			t.Errorf("%s: the witness step is not followed by the stop line and the note", what)
			continue
		}
		for _, l := range lines[at+3:] {
			if strings.HasPrefix(l, "step ") || strings.HasPrefix(l, "stop: ") || strings.HasPrefix(l, "note: ") || strings.HasPrefix(l, "    ") {
				t.Errorf("%s: a line after the note: %s", what, l)
			}
		}
		if !strings.Contains(lines[at+1], "owner") || !strings.Contains(lines[at+1], "After the dev witness") || !strings.Contains(lines[at+1], "enrollment") {
			t.Errorf("%s: the stop line does not name the owner's enrollment and the README section: %s", what, lines[at+1])
		}
		ot := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "step one-time (") })
		if ot < 0 {
			t.Errorf("%s: no one-time step", what)
			continue
		}
		for _, w := range []string{"the owner's, once", "sudo rule", "root shell", "on this machine only"} {
			if !strings.Contains(lines[ot], w) {
				t.Errorf("%s: the one-time line does not say %q", what, w)
			}
		}
		for _, w := range []string{"make devlaunch-build builds the dev witness", "the deploy kit installs it", "keys and slot are the owner's"} {
			if !strings.Contains(lines[at], w) {
				t.Errorf("%s: the witness line does not say %q", what, w)
			}
		}
		if cmds := devLaunchKitCommands(text, "witness"); len(cmds) != 0 {
			t.Errorf("%s: the witness step prints commands: %v", what, cmds)
		}
		if cmds := devLaunchKitCommands(text, "one-time"); len(cmds) != 0 {
			t.Errorf("%s: the one-time step prints commands: %v", what, cmds)
		}
		// Of the printed lines, none says start or names a step that comes after the witness.
		for _, l := range lines {
			if !strings.HasPrefix(l, "step ") && !strings.HasPrefix(l, "stop: ") && !strings.HasPrefix(l, "    ") {
				continue
			}
			if startWord.MatchString(l) {
				t.Errorf("%s: a printed line says start: %s", what, l)
			}
			for _, f := range forbidden {
				if strings.Contains(l, f) {
					t.Errorf("%s: a printed line names %q: %s", what, f, l)
				}
			}
			if i := strings.Index(l, "systemctl"); i >= 0 && !strings.HasSuffix(l, "systemctl daemon-reload") {
				t.Errorf("%s: systemctl other than daemon-reload: %s", what, l)
			}
		}
		pos := map[string]int{}
		for i, s := range ids {
			pos[s[0]] = i
		}
		if pos["project"] >= pos["write-home"] {
			t.Errorf("%s: project comes at %d, after write-home at %d: its accounts are what the projects file needs", what, pos["project"], pos["write-home"])
		}
	}
}

// devLaunchKitLaterSteps are the steps after the dev witness, in the order the README
// lists them for the row that prints them, with who types each.
var devLaunchKitLaterSteps = [][2]string{
	{"write-witness", "lead"}, {"home-config-full", "root, lead"}, {"enroll-prepare", "root, lead"}, {"enroll-receipt", "root, owner"},
	{"enroll-finalize", "root, lead"}, {"client-enroll", "root, lead"}, {"production-pins", "root, owner"}, {"project-enroll", "root, lead"},
	{"home-pins", "root, lead"}, {"write-full", "lead"}, {"files", "root, lead"}, {"managed-config", "root, lead"},
	{"seat-desk", "root, lead"}, {"waiver", "root, owner"}, {"check", "root, lead"}, {"enable", "root, lead"},
	{"daemon-units", "root, lead"}, {"pair", "root, lead"},
}

func devLaunchKitReadmeLaterSteps(t *testing.T) {
	readme := string(devLaunchKitRead(t, devLaunchKitReadme))
	if strings.Contains(readme, "managed-not-ready") {
		t.Error("the README still says managed-not-ready")
	}
	const head = "\n## The configuration kit\n"
	i := strings.Index(readme, head)
	if i < 0 {
		t.Fatal("the README has no section ## The configuration kit")
	}
	section := readme[i+len(head):]
	if j := strings.Index(section, "\n## "); j >= 0 {
		section = section[:j]
	}
	k := strings.Index(section, "\n### After the dev witness\n")
	if k < 0 {
		t.Fatal("the section has no ### After the dev witness")
	}
	body := section[k+1:]
	// Only the part on the start after a reboot follows the later steps.
	const reboot = "\n### After a reboot\n"
	if j := strings.Index(body, reboot); j >= 0 {
		if strings.Contains(body[j+len(reboot):], "\n### ") {
			t.Error("a subsection follows ### After a reboot: it is the section's last")
		}
		body = body[:j+1]
	}
	if strings.Contains(body[len("### After the dev witness"):], "\n### ") {
		t.Error("another subsection but ### After a reboot follows ### After the dev witness: the two are the section's last")
	}
	if strings.Contains(body, "--run") || strings.Contains(body, "--dry") {
		t.Error("the later steps hold a command line (--run or --dry): they are prose")
	}
	flat := strings.Join(strings.Fields(body), " ")
	pos := -1
	for n, s := range devLaunchKitLaterSteps {
		item := regexp.MustCompile("(?m)^" + strconv.Itoa(n+1) + `\. ` + "`" + regexp.QuoteMeta(s[0]) + "`")
		loc := item.FindStringIndex(body)
		if loc == nil {
			t.Errorf("the list has no item %d for `%s`", n+1, s[0])
			continue
		}
		if loc[0] <= pos {
			t.Errorf("item %d, `%s`, is out of order", n+1, s[0])
		}
		pos = loc[0]
		end := strings.Index(body[loc[1]:], "\n"+strconv.Itoa(n+2)+". `")
		if end < 0 {
			end = len(body) - loc[1]
		}
		item1 := strings.Join(strings.Fields(body[loc[0]:loc[1]+end]), " ")
		if !strings.Contains(item1, "("+s[1]) {
			t.Errorf("item %d, `%s`, does not say who types it: want (%s…", n+1, s[0], s[1])
		}
	}
	for _, want := range []string{"sha256sum", "the owner's witness enrollment", "starts no lead", "the receipt", "the waiver", "owner",
		"`activation check`", "`activation show`", "no deploy between", "slot-reclaim-ack", "prepared_sha256", "receipt_digest"} {
		if !strings.Contains(flat, want) {
			t.Errorf("the later steps do not say: %s", want)
		}
	}
	if !strings.Contains(flat, "The kit ends its output at `witness`") {
		t.Error("the later steps do not say that none is printed today")
	}
	// "Who runs what" and step 3 of the one-time steps give the lead its root shell.
	for _, h := range []string{"\n## Who runs what\n", "\n## The owner's one-time steps on the scratch machine\n"} {
		j := strings.Index(readme, h)
		if j < 0 {
			t.Fatalf("the README has no %q", strings.TrimSpace(h))
		}
		part := readme[j+len(h):]
		if e := strings.Index(part, "\n## "); e >= 0 {
			part = part[:e]
		}
		if !strings.Contains(strings.Join(strings.Fields(part), " "), "root shell") {
			t.Errorf("%q does not say root shell", strings.TrimSpace(h))
		}
	}
}

// devLaunchKitNeverRunsList is the list of runs of NeverRuns, as argument lists.
// holds says the machine holds the dev folders, where a real --write that names an
// inputs file would not be refused by the host: the list then holds none. The
// sample roots that lack a dev folder are in it on every machine.
func devLaunchKitNeverRunsList(t *testing.T, holds bool, o string) [][]string {
	t.Helper()
	samples := filepath.Join(root(t), devLaunchKitSamples)
	runs := [][]string{{"--dry"}, {"--self-test"}, {"--bogus"}}
	for _, set := range []string{"early", "full", "nolog"} {
		r := devLaunchKitRoot(t, set)
		runs = append(runs, []string{"--self-test", "write", r, r + "/out", set})
	}
	names := devLaunchKitNameMap(t)
	for _, drop := range []string{names["CONFIG_DIR"], names["LIB_DIR"]} {
		r := devLaunchKitRoot(t, "full")
		if err := os.RemoveAll(r + drop); err != nil {
			t.Fatal(err)
		}
		runs = append(runs, []string{"--self-test", "write", r, r + "/out", "full"})
	}
	runs = append(runs, []string{"--write", o})
	if holds {
		return runs
	}
	runs = append(runs, []string{"--write", o, "--inputs", filepath.Join(samples, "early/inputs")})
	for _, c := range devLaunchKitBadCases(t) {
		dir := filepath.Join(samples, "bad", c)
		args := []string{"--write", o, "--inputs", filepath.Join(samples, "full/inputs"),
			"--daemon-export", filepath.Join(samples, "full/daemon-export"), "--home-pins", filepath.Join(samples, "full/home-pins")}
		for file, at := range map[string]int{"inputs": 3, "daemon-export": 5, "home-pins": 7} {
			if _, err := os.Stat(filepath.Join(dir, file)); err == nil {
				args[at] = filepath.Join(dir, file)
			}
		}
		runs = append(runs, args)
	}
	return runs
}

func devLaunchKitNeverRuns(t *testing.T) {
	devLaunchKitUnprivileged(t)
	names := devLaunchKitNameMap(t)
	// The guard: on a machine that holds the dev folders (the scratch machine) the
	// list holds no real --write that names an inputs file; on every other machine
	// it holds them. The sample roots that lack a dev folder are refused, never
	// written, on both.
	t.Run("GuardKeepsRealWritesOffAScratchMachine", func(t *testing.T) {
		o := filepath.Join(t.TempDir(), "out")
		realWrites := func(runs [][]string) (n int) {
			for _, args := range runs {
				if args[0] == "--write" && slices.Contains(args, "--inputs") {
					n++
				}
			}
			return n
		}
		if n := realWrites(devLaunchKitNeverRunsList(t, true, o)); n != 0 {
			t.Errorf("on a machine that holds the dev folders the list has %d real --write runs", n)
		}
		if n := realWrites(devLaunchKitNeverRunsList(t, false, o)); n == 0 {
			t.Error("on a machine without the dev folders the list has no real --write run")
		}
		for _, drop := range []string{names["CONFIG_DIR"], names["LIB_DIR"]} {
			r := devLaunchKitRoot(t, "full")
			if err := os.RemoveAll(r + drop); err != nil {
				t.Fatal(err)
			}
			out, code, called := devLaunchKitSampleRun(t, r, r+"/out", "full")
			if code != 2 || !strings.HasPrefix(out, "refused: no-dev-") {
				t.Errorf("a sample root without %s: exit %d: %s", drop, code, out)
			}
			devLaunchKitNoCalls(t, called, "a sample root without "+drop)
			if _, err := os.Stat(r + "/out"); err == nil {
				t.Errorf("a sample root without %s was written", drop)
			}
		}
	})
	all := slices.Clone(devLaunchKitForbidden)
	for _, k := range []string{"DAEMON_EXE", "HOME_EXE", "LAUNCHER_EXE", "HOLDER_EXE", "PROBE_EXE", "HOOK_EXE", "DESK_EXE"} {
		all = append(all, names[k])
	}
	all = append(all, "ataniq-seat")
	stubs, called := devLaunchKitStubs(t, all...)
	opts := devLaunchKitRunOpts{stubs: stubs}
	o := filepath.Join(t.TempDir(), "out")
	for _, args := range devLaunchKitNeverRunsList(t, devLaunchKitHoldsDevFolders(t), o) {
		devLaunchKitRun(t, opts, args...)
	}
	devLaunchKitNoCalls(t, called, "the kit")
	if _, err := os.Stat(o); err == nil {
		t.Error("a refused --write made OUT")
	}
}

func devLaunchKitReadmeSection(t *testing.T) {
	readme := string(devLaunchKitRead(t, devLaunchKitReadme))
	i := strings.Index(readme, "\n## The configuration kit\n")
	if i < 0 {
		t.Fatal("the README has no section ## The configuration kit")
	}
	section := readme[i:]
	intro := readme[:strings.Index(readme, "\n## ")]
	if !strings.Contains(intro, "prepare.sh") || !strings.Contains(intro, "(#the-configuration-kit)") {
		t.Error("the introduction does not name prepare.sh and link its section")
	}
	for _, mode := range []string{"--dry", "--self-test", "--self-test write ROOT OUT early|full|nolog [--waiver-phase 1|2]", "--write OUT --inputs FILE [--daemon-export FILE] [--home-pins FILE] [--waiver-phase 1|2]"} {
		if !strings.Contains(section, mode) {
			t.Errorf("the section does not name the mode %s", mode)
		}
	}
	for _, code := range strings.Fields("root names usage inputs daemon-export home-pins mismatch production-host no-dev-config no-dev-libdir out sample") {
		if !strings.Contains(section, "`"+code+"`") {
			t.Errorf("the section does not name the refusal code %s", code)
		}
	}
	for _, want := range []string{"- 0:", "- 1:", "- 2:", "never on the authority host or the AI host", "only with `--dry` and `--self-test`",
		"the waiver, the production pins file, seat pairing and teardown", "devlaunch-agent-kit", "never installs", "stays out of the repository",
		// The waiver phase: the draft's two values, the kit's one line (the
		// script's PHASE2_TEXT) and its refusal (take_phase), and what the
		// self-test judges.
		"With `--waiver-phase 2` it says `\"phase\":2`", "`waiver phase 2: with this waiver the desk may send messages to a running lead when a control window lists send, and may interrupt one when a window lists interrupt. A message or an interrupt approves nothing.`",
		"`refused: usage --waiver-phase is given at most once, as 1 or 2`", "The phase alone makes nothing sendable",
		"renders that draft with phase 2 and holds it to the full golden"} {
		if !strings.Contains(strings.Join(strings.Fields(section), " "), want) {
			t.Errorf("the section does not say: %s", want)
		}
	}
	names := devLaunchKitNameMap(t)
	l := devLaunchKitLLines(t, string(devLaunchKitRead(t, devLaunchKitScript)))
	for _, f := range []string{"home-config.json", "projects", "INST16.conf", "managed.json", "seat-pins", "desks", "desk.conf", "waiver.draft.json"} {
		if !strings.Contains(section, "`"+f+"`") {
			t.Errorf("the section does not name the file %s", f)
		}
	}
	for _, p := range []string{names["HOME_CONFIG"], names["LAUNCHER_PROJECTS"], names["LAUNCHER_INSTANCES"], names["MANAGED_CONFIG"],
		l["L_SEAT_PINS"][0], l["L_DESKS"][0], l["L_DESK_CONF"][0], l["L_WAIVER"][0], l["L_PRODUCTION_PINS"][0]} {
		if !strings.Contains(section, p) {
			t.Errorf("the section does not name the destination %s", p)
		}
	}
	for _, m := range []string{"0644", "0640", "0600", "0700"} {
		if !strings.Contains(section, m) {
			t.Errorf("the section does not name the mode %s", m)
		}
	}
	for _, s := range devLaunchKitWho {
		if !strings.Contains(section, "`"+s[0]+"`") || !strings.Contains(section, "| `"+s[0]+"` | "+s[1]+" |") {
			t.Errorf("the section does not list step %s with its who %q", s[0], s[1])
		}
	}
	// The deploy kit's README tests read this file too.
	for _, want := range []string{"visudo -f /etc/sudoers.d/ataniq-devlaunch-deploy", "never on the authority host or the AI host"} {
		if !strings.Contains(readme, want) {
			t.Errorf("the README lost: %s", want)
		}
	}
}

func devLaunchKitAgentRule(t *testing.T) {
	row := instructionRow(t, "qualification/devlaunch/prepare.sh")
	requireAgentModeDeclaration(t, row, "`--dry` or `--self-test` only, never as root")
	requirePhrases(t, row,
		"It writes into a new folder outside the checkout",
		"Lead alone runs `--write` unprivileged on the scratch machine only, never on the authority host or the AI host",
		"The kit refuses a production marker of `internal/hostlayout` or a missing dev config folder",
		"The kit never runs as root and runs none of the printed steps",
		"It installs no file, writes no unit file, never starts, enables or reloads a unit, and runs no `systemctl`, `sudo`, `runuser` or `ssh` and no executable of the managed path",
		"The waiver, production pins file, seat pairing and teardown stay the owner's, as do the dev witness's keys",
		"Every start needs the seat decision", "`./tests/ -run DevLaunchKit`",
		"(qualification/devlaunch/README.md#the-configuration-kit)")
	forbidPhrases(t, row, "deploy.sh", "deploy-root.sh", "unitproof.sh", "agent-kit.sh", "install.sh", "canary-prepare.sh", "scratch-seat/prepare.sh", "writes neither the waiver")
	guide := string(devLaunchKitRead(t, "qualification/devlaunch/README.md"))
	requirePhrases(t, guide, "`ataniqd identity export`", "`ataniq-home pins`", "outside the checkout")
}

// devLaunchKitNoPrivateNames is the folder walk's rules of the deploy kit's test
// over the kit's own files: no home path, address, mail shape, local name or
// name of this machine or its user.
func devLaunchKitNoPrivateNames(t *testing.T) {
	var private []string
	if home, err := os.UserHomeDir(); err == nil && len(home) > 1 {
		private = append(private, home)
	}
	words := map[string]bool{}
	if u, err := user.Current(); err == nil {
		words[u.Username] = true
	}
	if h, err := os.Hostname(); err == nil {
		words[h] = true
		words[strings.SplitN(h, ".", 2)[0]] = true
	}
	for w := range words {
		if len(w) < 3 || w == "root" || w == "agent" || w == "lead" || w == "scratch" || w == "localhost" {
			delete(words, w)
		}
	}
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`/home/|/Users/|/var/home/`),
		regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`),
		regexp.MustCompile(`\b[A-Za-z0-9-]+\.(lan|local|internal|home\.arpa|localdomain)\b`),
	}
	ipv4 := regexp.MustCompile(`\b(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\b`)
	var docNets []*net.IPNet
	for _, c := range []string{"192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24"} {
		_, nw, _ := net.ParseCIDR(c)
		docNets = append(docNets, nw)
	}
	check := func(rel, data string) {
		for _, s := range []string{rel, data} {
			for _, re := range patterns {
				if m := re.FindString(s); m != "" {
					t.Errorf("%s holds %q", rel, m)
				}
			}
			for _, priv := range private {
				if strings.Contains(s, priv) {
					t.Errorf("%s names the home folder of this machine", rel)
				}
			}
			for w := range words {
				if regexp.MustCompile(`\b` + regexp.QuoteMeta(w) + `\b`).MatchString(s) {
					t.Errorf("%s names this machine or its user", rel)
				}
			}
			for _, m := range ipv4.FindAllString(s, -1) {
				if ip := net.ParseIP(m); ip != nil && !slices.ContainsFunc(docNets, func(nw *net.IPNet) bool { return nw.Contains(ip) }) {
					t.Errorf("%s holds the address %s", rel, m)
				}
			}
		}
	}
	files := 0
	err := filepath.WalkDir(filepath.Join(root(t), devLaunchKitSamples), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files++
		rel, _ := filepath.Rel(root(t), p)
		check(rel, string(data))
		if bytes.ContainsRune(data, '\r') {
			t.Errorf("%s holds a CR byte", rel)
		}
		if info, _ := d.Info(); info.Mode().Perm()&0o111 != 0 {
			t.Errorf("%s has an executable bit", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 40 {
		t.Errorf("only %d sample files", files)
	}
	check(devLaunchKitScript, string(devLaunchKitRead(t, devLaunchKitScript)))
	if readme := string(devLaunchKitRead(t, devLaunchKitReadme)); strings.Contains(readme, "## The configuration kit") {
		check(devLaunchKitReadme+" (the configuration kit)", readme[strings.Index(readme, "## The configuration kit"):])
	}
}

// TestDevLaunchKitRecordings: desk.conf names the dev layout's recordings
// folder, and the kit prints the read-only check of the installed desk that
// comes before the file goes in. An older desk refuses the key, and the desk
// account then cannot open the desk.
func TestDevLaunchKitRecordings(t *testing.T) {
	devLaunchKitUnprivileged(t)
	script := string(devLaunchKitRead(t, devLaunchKitScript))
	dev := devLaunchKitHostlayoutFields(t, "internal/hostlayout/layout_devlaunch.go", "dev")
	if dev["RecordingsDir"] == "" {
		t.Fatal("the dev layout has no RecordingsDir")
	}
	line := "L_RECORDINGS=" + dev["RecordingsDir"] + " # hostlayout dev RecordingsDir"
	if strings.Count(script, "\n"+line+"\n") != 1 || devLaunchKitLLines(t, script)["L_RECORDINGS"][0] != dev["RecordingsDir"] {
		t.Errorf("the kit does not hold the line %q once", line)
	}
	golden := strings.Split(strings.TrimSuffix(string(devLaunchKitRead(t, devLaunchKitSamples+"/golden/full/desk.conf")), "\n"), "\n")
	if len(golden) != 3 || golden[2] != "recordings="+dev["RecordingsDir"] {
		t.Errorf("the full golden desk.conf is %q, want a third line recordings=%s", golden, dev["RecordingsDir"])
	}
	if !strings.Contains(devLaunchKitFunc(script, "f_desk_conf"), `\nrecordings=%s' `) || !strings.Contains(devLaunchKitFunc(script, "f_desk_conf"), `"$L_RECORDINGS")`) {
		t.Error("f_desk_conf does not render the recordings line from L_RECORDINGS")
	}

	// The words the check greps for are the error of cmd/ataniq-desk's
	// parseConf for a second recordings line: only a desk that takes the key
	// holds them.
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root(t), "cmd/ataniq-desk/conf_linux.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != "parseConf" {
			continue
		}
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 1 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "New" || devLaunchKitIdent(sel.X) != "errors" {
				return true
			}
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if s, err := strconv.Unquote(lit.Value); err == nil && strings.Contains(s, "recordings") && strings.Contains(s, "twice") {
					texts = append(texts, s)
				}
			}
			return true
		})
	}
	g := regexp.MustCompile(`(?m)^DESK_RECORDINGS_WORDS='([^']*)'$`).FindStringSubmatch(script)
	if len(texts) != 1 || g == nil || g[1] != texts[0] {
		t.Fatalf("the kit's words %v are not parseConf's one error for a second recordings line %q", g, texts)
	}
	if strings.Count(script, "$DESK_RECORDINGS_WORDS") != 1 {
		t.Error("the words are not used once, in the check")
	}
	names := devLaunchKitNameMap(t)
	desk := names["LIB_DIR"] + "/" + names["DESK_EXE"]
	grep := "grep -c -a -F '" + texts[0] + "' -- " + desk
	shell := "getent passwd " + names["DESK_USER"] + " | cut -d: -f7"
	check := "check desk.conf: before desk.conf goes in, " + grep + " must print a number above 0. At 0 the installed desk is older than the recordings line, refuses the file and leaves the desk account without a desk: deploy the new desk first. Beside it, " +
		shell + " should print " + desk + ". If it prints another file, the grep is of that file, and the lead is told."
	// The check names the names file's values through N_ names, never a fixed path.
	body := devLaunchKitFunc(script, "desk_check")
	for _, w := range []string{"$N_LIB_DIR/$N_DESK_EXE", "$N_DESK_USER"} {
		if !strings.Contains(body, w) {
			t.Errorf("desk_check does not name %s", w)
		}
	}
	for _, w := range []string{"LIB_DIR", "DESK_EXE", "DESK_USER"} {
		if !strings.Contains(" "+strings.Join(strings.Fields(regexp.MustCompile(`(?m)^NAMES_WANT='([^']*)'`).FindStringSubmatch(script)[1]), " ")+" ", " "+w+" ") {
			t.Errorf("NAMES_WANT does not read %s", w)
		}
	}
	after := func(what, text, prev string) {
		t.Helper()
		lines := strings.Split(text, "\n")
		i := slices.Index(lines, prev)
		if i < 0 || i+1 >= len(lines) || lines[i+1] != check {
			t.Errorf("%s: the line after %q is not the check %q:\n%s", what, prev, check, text)
		}
		if strings.Count(text, "check desk.conf:") != 1 {
			t.Errorf("%s prints the check %d times", what, strings.Count(text, "check desk.conf:"))
		}
	}
	dry, code := devLaunchKitRun(t, devLaunchKitRunOpts{}, "--dry")
	if code != 0 {
		t.Fatalf("--dry exited %d:\n%s", code, dry)
	}
	after("--dry", dry, "file desk.conf: "+devLaunchKitLLines(t, script)["L_DESK_CONF"][0]+", root:root 0644, needs EXPORT, the daemon account and the desk account")
	_, out, text := devLaunchKitWriteSample(t, "full")
	conf, err := os.ReadFile(filepath.Join(out, "desk.conf"))
	if err != nil {
		t.Fatal(err)
	}
	after("the full sample write", text, "wrote desk.conf sha256 "+devLaunchKitSha(conf))
	if strings.Contains(string(devLaunchKitReadPath(t, filepath.Join(out, "STEPS"))), "check desk.conf") {
		t.Error("STEPS holds the check: it is a line of the write, not a step")
	}
	// No desk.conf is written by the early sample, and no check is printed.
	if _, _, early := devLaunchKitWriteSample(t, "early"); strings.Contains(early, "check desk.conf") {
		t.Error("the early sample write prints the check without a desk.conf")
	}

	// README step 13: the check comes before desk.conf is installed, with how
	// the line gets onto a machine that is set up, and the rule against an older
	// desk.
	readme := string(devLaunchKitRead(t, devLaunchKitReadme))
	i := strings.Index(readme, "\n13. `seat-desk` (root, lead):")
	j := strings.Index(readme, "\n14. `waiver`")
	if i < 0 || j < i {
		t.Fatal("the README has no step 13 seat-desk before step 14 waiver")
	}
	step := strings.Join(strings.Fields(readme[i:j]), " ")
	for _, want := range []string{"`recordings=" + dev["RecordingsDir"] + "`", "before `desk.conf` goes in", "`" + grep + "`", "must print a number above 0; at 0, deploy the new desk first.",
		"`" + shell + "` should print `" + desk + "`", "if it prints another file, the grep is of that file, and the lead is told.",
		"On a machine that is already set up, render the configuration kit again with the same arguments into a new `OUT`, compare its files with the installed ones, and install only `desk.conf`, after the check.",
		"While `desk.conf` holds `recordings=`, no desk older than this key is deployed: a roll back would lock the desk account out."} {
		if !strings.Contains(step, want) {
			t.Errorf("README step 13 does not say: %s", want)
		}
	}
	if strings.Index(step, grep) > strings.Index(step, "install only `desk.conf`, after the check") {
		t.Error("README step 13 names the install of desk.conf before the check")
	}
}
