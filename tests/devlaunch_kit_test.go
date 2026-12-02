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
	{"one-time", "root, owner"}, {"deploy", "lead"}, {"base", "root, owner"}, {"daemon-init", "root, owner"},
	{"daemon-export", "root, owner"}, {"instance", "root, owner"}, {"write-home", "lead"}, {"home-config", "root, owner"},
	{"home-init", "root, owner"}, {"witness", "owner"}, {"write-witness", "lead"}, {"home-config-full", "root, owner"},
	{"client-enroll", "root, owner"}, {"project", "root, owner"}, {"project-enroll", "root, owner"}, {"home-pins", "root, owner"},
	{"production-pins", "root, owner"}, {"write-full", "lead"}, {"files", "root, owner"}, {"managed-config", "root, lead"},
	{"seat-desk", "root, owner"}, {"waiver", "root, owner"}, {"enable", "root, owner"}, {"check", "root, owner"},
	{"not-yet", "rule"}, {"pair", "root, owner"},
}

// devLaunchKitForbidden are the programs the kit never runs, in any mode.
var devLaunchKitForbidden = strings.Fields("systemctl busctl systemd-run loginctl sudo su runuser setpriv ssh scp install useradd groupadd usermod chown kill curl wget")

// devLaunchKitTools are the programs a mode may run: no stub for them is
// failing in the modes that may run them.
var devLaunchKitTools = strings.Fields("awk sed tr cat wc sha256sum base64 date getent mkdir stat ls")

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
		{"NamesFromHostlayout", devLaunchKitNamesFromHostlayout},
		{"KeysAndHashesAgreeWithGo", devLaunchKitKeysAndHashes},
		{"WaiverDraftHasTheFixturesMembers", devLaunchKitWaiverMembers},
		{"SeatPinsAndDeskFilesFollowTheirRules", devLaunchKitSeatAndDesk},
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
	for _, ph := range []string{"HOST", "INST16", "NN", "NAME", "OUT", "INPUTS", "EXPORT", "PINS", "HEX", "DAEMON_UID", "DAEMON_GROUP"} {
		if !strings.Contains(out, ph) {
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
	if n, _ := strconv.Atoi(m[1]); n < 34 {
		t.Errorf("the self-test ran %d checks, want at least 34", n)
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
	for _, args := range [][]string{{"--self-test"}} {
		out, code := devLaunchKitRun(t, devLaunchKitRunOpts{stubs: stubs, script: script}, args...)
		if code != 2 || !strings.HasPrefix(out, "refused: root") {
			t.Errorf("%v as root: exit %d: %s", args, code, out)
		}
	}
	devLaunchKitNoCalls(t, called, "a mode run as root")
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
	if len(out) < 24 {
		t.Fatalf("only %d bad cases, want at least 24", len(out))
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

func devLaunchKitNamesFromHostlayout(t *testing.T) {
	script := string(devLaunchKitRead(t, devLaunchKitScript))
	dev := devLaunchKitHostlayoutFields(t, "internal/hostlayout/layout_devlaunch.go", "dev")
	l := devLaunchKitLLines(t, script)
	want := map[string]string{
		"L_SEAT_PINS": "SeatPins", "L_DESKS": "Desks", "L_WAIVER": "RecordPath", "L_PRODUCTION_PINS": "ProductionPinsPath",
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
			t.Errorf("the kit has a constant %s that is not one of the five", name)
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
	// Every line of steps() is a call of step or a continuation of one.
	body := devLaunchKitFunc(script, "steps")
	inText := false
	for _, line := range strings.Split(body, "\n")[1:] {
		if line == "}" || line == "" {
			continue
		}
		switch {
		case inText:
			if strings.Count(line, `"`)%2 == 1 {
				inText = false
			}
		case strings.HasPrefix(line, "step "):
			if strings.Count(line, `"`)%2 == 1 {
				inText = true
			}
		default:
			t.Errorf("steps() holds a line that is no step call: %s", line)
		}
	}
	if got := devLaunchKitBlock(script, "K_WHO"); len(got) != len(devLaunchKitWho) {
		t.Errorf("K_WHO has %d lines", len(got))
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
	want := "socket=" + names["INSTANCE_RUN"] + "/" + devLaunchKitInst16 + "/desk/desk.sock\nuid=" + uid(names["DAEMON_USER"]) + "\n"
	if got := string(devLaunchKitRead(t, devLaunchKitSamples+"/golden/full/desk.conf")); got != want {
		t.Errorf("desk.conf is %q, want %q", got, want)
	}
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
