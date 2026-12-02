package tests

// The checks of qualification/devlaunch/unitproof.sh, the lead's root proof on
// the scratch machine of the system-manager and kernel behaviour the managed
// launch relies on. The tests run only its --self-test and --dry, with a
// recording stub on PATH for every program it could call (none may be called
// but id), and its --run and --rehearse-step only where they are refused (not
// root). They hold the values the script mirrors to the code that defines
// them (the start call to the manager's own argument builder, the chain to
// the plan's literal lists, the modes and wire constants to the launcher, the
// handoff and the gate), the script to its fail-closed rules, and the agent
// rule to the two instruction files. The file imports only the standard
// library and reads the Go sources with go/parser.

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

const devLaunchUnitProofScript = "qualification/devlaunch/unitproof.sh"

// devLaunchUnitProofCases are the planned cases of the finished script, in
// order. devLaunchUnitProofBuilt says how many of them this commit of the
// series has built: the script's PLANNED is exactly that prefix.
var devLaunchUnitProofCases = strings.Fields("condition-accepted condition-failed-no-exec late-job-condition go-file-removed-running second-start-while-loaded bindsto-active-holder bindsto-stopping-holder bindsto-gone-holder bindsto-holder-ends-workload ptrace-floor handoff-socket-stdin pty-workload-stdio gate-connect-opath gate-peer gate-hook-group gate-eof pty-ctty-given-up pty-relay pty-hangup")

const devLaunchUnitProofBuilt = 10

// devLaunchUnitProofPlain are the plain text tools the agent modes may run:
// they are links to the real tools in the fixture's folder, never stubs.
var devLaunchUnitProofPlain = strings.Fields("awk sed grep tr cut sort head tail wc cat")

// devLaunchUnitProofExtraStubs are programs beyond the script's tool list that
// a careless change could call.
var devLaunchUnitProofExtraStubs = strings.Fields("bash dash env sudo su runuser setpriv systemd-run loginctl nsenter unshare python perl ssh scp ataniq-probe setsid")

// devLaunchUnitProofFix is a folder of recording stubs and an empty working
// folder.
type devLaunchUnitProofFix struct {
	t                               *testing.T
	stubs, cwd, called, idLog, base string
	uid                             string
}

// devLaunchUnitProofNew makes the fixture: a stub for every tool of the
// script's TOOLS line and every extra name, links to the plain text tools and
// to the real tools named in real, the test shell as sh, and an id stub that
// prints the user id of the fixture (1000) and logs its calls apart.
func devLaunchUnitProofNew(t *testing.T, real ...string) *devLaunchUnitProofFix {
	t.Helper()
	devLaunchUnitProofUnprivileged(t)
	base := t.TempDir()
	f := &devLaunchUnitProofFix{t: t, base: base, stubs: filepath.Join(base, "stubs"), cwd: filepath.Join(base, "cwd"),
		called: filepath.Join(base, "called"), idLog: filepath.Join(base, "id-called"), uid: "1000"}
	for _, d := range []string{f.stubs, f.cwd} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	realSet := map[string]bool{}
	for _, n := range append(append([]string{}, devLaunchUnitProofPlain...), real...) {
		realSet[n] = true
	}
	for _, name := range append(devLaunchUnitProofTools(t), devLaunchUnitProofExtraStubs...) {
		if name == "id" || realSet[name] {
			continue
		}
		body := testShebang + "printf '%s\\n' \"" + name + " $*\" >>'" + f.called + "'\nexit 97\n"
		if err := os.WriteFile(filepath.Join(f.stubs, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for n := range realSet {
		p, err := exec.LookPath(n)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(p, filepath.Join(f.stubs, n)); err != nil {
			t.Fatal(err)
		}
	}
	linkTestSh(t, f.stubs)
	f.writeID()
	return f
}

func (f *devLaunchUnitProofFix) writeID() {
	f.t.Helper()
	body := testShebang + "printf '%s\\n' \"id $*\" >>'" + f.idLog + "'\n" +
		"if [ \"$1\" = -u ]; then echo " + f.uid + "; exit 0; fi\nexit 97\n"
	if err := os.WriteFile(filepath.Join(f.stubs, "id"), []byte(body), 0o755); err != nil {
		f.t.Fatal(err)
	}
}

// asUID makes the id stub print another user id.
func (f *devLaunchUnitProofFix) asUID(uid string) {
	f.uid = uid
	f.writeID()
}

// run runs the script with only the stubs on PATH and returns its output
// (both streams) and exit status.
func (f *devLaunchUnitProofFix) run(args ...string) (string, int) {
	f.t.Helper()
	cmd := exec.Command(testShPath, append([]string{filepath.Join(root(f.t), devLaunchUnitProofScript)}, args...)...)
	cmd.Dir = f.cwd
	cmd.Env = []string{"PATH=" + f.stubs, "HOME=" + f.cwd, "LC_ALL=C", "TMPDIR=" + f.cwd}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		f.t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if exit, ok := err.(*exec.ExitError); ok {
			return out.String(), exit.ExitCode()
		} else if err != nil {
			f.t.Fatalf("unitproof.sh did not run: %v", err)
		}
		return out.String(), 0
	case <-time.After(120 * time.Second):
		_ = cmd.Process.Kill()
		f.t.Fatalf("unitproof.sh did not end:\n%s", out.String())
	}
	return "", -1
}

// noCalls fails when a recording stub (id apart) was called or the working
// folder changed.
func (f *devLaunchUnitProofFix) noCalls(what string) {
	f.t.Helper()
	if b, err := os.ReadFile(f.called); err == nil {
		f.t.Errorf("%s ran a stubbed program:\n%s", what, b)
	}
	if entries, err := os.ReadDir(f.cwd); err != nil || len(entries) != 0 {
		f.t.Errorf("%s wrote into its working folder: %v %v", what, entries, err)
	}
}

// noID fails when the id stub was called.
func (f *devLaunchUnitProofFix) noID(what string) {
	f.t.Helper()
	if b, err := os.ReadFile(f.idLog); err == nil {
		f.t.Errorf("%s ran id:\n%s", what, b)
	}
}

// devLaunchUnitProofUnprivileged fails (never skips) when the test runs as
// root: --run and --rehearse-step fix their own PATH, so a root test would
// reach the real programs.
func devLaunchUnitProofUnprivileged(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Fatal("the unit proof's tests run as an ordinary user: --run and --rehearse-step fix their own PATH")
	}
}

func devLaunchUnitProofRead(t *testing.T) string {
	t.Helper()
	return string(mustRead(t, filepath.Join(root(t), devLaunchUnitProofScript)))
}

// devLaunchUnitProofTools is the script's own TOOLS line.
func devLaunchUnitProofTools(t *testing.T) []string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^TOOLS='([^']+)'$`).FindStringSubmatch(devLaunchUnitProofRead(t))
	if m == nil {
		t.Fatal("unitproof.sh has no TOOLS line")
	}
	return strings.Fields(m[1])
}

// devLaunchUnitProofVar is the value of a one-line variable of the script:
// NAME='v', NAME="v" or NAME=v, with a trailing comment removed.
func devLaunchUnitProofVar(t *testing.T, script, name string) string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^` + name + `=('([^']*)'|"([^"]*)"|(\S+))( #.*)?$`).FindStringSubmatch(script)
	if m == nil {
		t.Fatalf("unitproof.sh has no line %s=", name)
	}
	return m[2] + m[3] + m[4]
}

// devLaunchUnitProofBlock returns the lines of a variable that opens with
// NAME=' and closes with a line holding only a quote, without both.
func devLaunchUnitProofBlock(script, name string) []string {
	var out []string
	in := false
	for _, l := range strings.Split(script, "\n") {
		switch {
		case !in && l == name+"='":
			in = true
		case in && l == "'":
			return out
		case in:
			out = append(out, l)
		}
	}
	return out
}

// devLaunchUnitProofFunc returns the text of a function: from its line
// NAME() { to the line holding only a closing brace.
func devLaunchUnitProofFunc(script, name string) string {
	lines := strings.Split(script, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, name+"() {") {
			for j := i; j < len(lines); j++ {
				if lines[j] == "}" {
					return strings.Join(lines[i:j+1], "\n")
				}
			}
		}
	}
	return ""
}

// devLaunchUnitProofCode is the script's code lines: no comment line, no
// blank line, nothing of the TOOLS and VERSIONED lines or the block constants.
func devLaunchUnitProofCode(script string) []string {
	var out []string
	skip := false
	for _, l := range strings.Split(script, "\n") {
		if skip {
			if l == "'" {
				skip = false
			}
			continue
		}
		if l == "L_MARKERS='" || l == "UP_PY='" {
			skip = true
			continue
		}
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(l, "TOOLS='") || strings.HasPrefix(l, "VERSIONED='") {
			continue
		}
		out = append(out, l)
	}
	return out
}

// --- the subtests --------------------------------------------------------------

func TestDevLaunchUnitProof(t *testing.T) {
	for _, c := range []struct {
		name string
		f    func(*testing.T)
	}{
		{"ShellSyntax", devLaunchUnitProofShellSyntax},
		{"DryStartsNothing", devLaunchUnitProofDryStartsNothing},
		{"DryPrintsEveryCase", devLaunchUnitProofDryPrintsEveryCase},
		{"SelfTestNamesItsCases", devLaunchUnitProofSelfTestNamesIt},
		{"ArgumentsCheckedFirst", devLaunchUnitProofArgumentsFirst},
		{"MarkersFromHostlayout", devLaunchUnitProofMarkers},
		{"EachMarkerRefuses", devLaunchUnitProofEachMarker},
		{"NoDevConfigRefused", devLaunchUnitProofNoDevConfig},
		{"SelfTestComputesOnly", devLaunchUnitProofSelfTestComputesOnly},
		{"SelfTestRefusesRoot", devLaunchUnitProofSelfTestRefusesRoot},
		{"RunRefusedWhenNotRoot", devLaunchUnitProofRunRefused},
	} {
		t.Run(c.name, c.f)
	}
}

func devLaunchUnitProofShellSyntax(t *testing.T) {
	path := filepath.Join(root(t), devLaunchUnitProofScript)
	data := mustRead(t, path)
	if !bytes.HasPrefix(data, []byte("#!/bin/sh\n")) {
		t.Error("the first line is not #!/bin/sh")
	}
	if bytes.IndexByte(data, '\r') >= 0 {
		t.Error("the script holds a carriage return")
	}
	if info, err := os.Stat(path); err != nil || info.Mode()&0o111 == 0 {
		t.Errorf("the script is not executable: %v", err)
	}
	if out, err := exec.Command(testShPath, "-n", path).CombinedOutput(); err != nil {
		t.Errorf("sh -n: %v\n%s", err, out)
	}
}

// Every refusal of the arguments comes before any program runs (the id stub
// included), and the first code line that runs id comes after the parsing.
func devLaunchUnitProofArgumentsFirst(t *testing.T) {
	cases := [][]string{
		{},
		{"--dry", "--run"},
		{"--run", "--dry"},
		{"--dry", "--bogus"},
		{"--dry", "extra"},
		{"--run", "--holder-user"},
		{"--run", "--holder-user", "a", "--workload-user"},
		{"--run"},
		{"--run", "--holder-user", "a"},
		{"--run", "--workload-user", "b"},
		{"--run", "--holder-user", "a", "--workload-user", "a"},
		{"--run", "--holder-user", "A", "--workload-user", "b"},
		{"--run", "--holder-user", "1a", "--workload-user", "b"},
		{"--run", "--holder-user", "a b", "--workload-user", "b"},
		{"--run", "--holder-user", strings.Repeat("a", 33), "--workload-user", "b"},
		{"--run", "--holder-user", "a", "--holder-user", "c", "--workload-user", "b"},
		{"--run", "--holder-user", "", "--workload-user", "b"},
		{"--run", "--holder-user", "a", "--workload-user", "b", "--results", "relative/dir"},
		{"--run", "--holder-user", "a", "--workload-user", "b", "--results", "/tmp/../x"},
		{"--run", "--holder-user", "a", "--workload-user", "b", "--results", "/tmp/x/"},
		{"--run", "--holder-user", "a", "--workload-user", "b", "--results", "/"},
		{"--run", "--holder-user", "a", "--workload-user", "b", "--results", "/tmp/a", "--results", "/tmp/b"},
		{"--run", "--holder-user", "a", "--workload-user", "b", "--tree", "/tmp"},
		{"--dry", "--tree", "/tmp"},
		{"--self-test", "--holder-user", "a"},
		{"--self-test", "--workload-user", "a"},
		{"--self-test", "--results", "/tmp/x"},
		{"--self-test", "--tree"},
		{"--self-test", "--tree", "/a", "--tree", "/b"},
		{"--rehearse-step"},
		{"--rehearse-step", "/run/ataniq-unitproof.x", "RUNID", "a", "b"},
		{"--rehearse-step", "/run/ataniq-unitproof.x", "RUNID", "a", "b", "00", "extra"},
		{"--rehearse-step", "--run", "RUNID", "a", "b", "00"},
		{"--rehearse-step", "/run/ataniq-unitproof.x", "RUNID", "a", "b", "-n"},
		{"--run", "--rehearse-step", "/run/x", "RUNID", "a", "b", "00"},
	}
	for _, args := range cases {
		f := devLaunchUnitProofNew(t)
		out, code := f.run(args...)
		if code != 2 || !strings.Contains(out, "usage:") {
			t.Errorf("%q: exit %d, want 2 and a usage line:\n%s", args, code, out)
		}
		f.noCalls(strings.Join(args, " "))
		f.noID(strings.Join(args, " "))
	}
	// Statically: the parsing ends at its marker line, and the first code
	// line that runs id is after it.
	lines := strings.Split(devLaunchUnitProofRead(t), "\n")
	marker, first := -1, -1
	idRun := regexp.MustCompile(`(^|[^A-Za-z0-9_-])id -`)
	for i, l := range lines {
		if l == "# --- the arguments are parsed; nothing has run ---" {
			marker = i
		}
		trim := strings.TrimSpace(l)
		if first < 0 && !strings.HasPrefix(trim, "#") && idRun.MatchString(l) {
			first = i
		}
	}
	if marker < 0 || first < 0 || first < marker {
		t.Errorf("the parsing's end is at line %d and the first id at line %d", marker+1, first+1)
	}
}

// devLaunchUnitProofHostMarkers is hostlayout.CheckHost's list as "file NAME"
// and "dir NAME" lines, read with go/parser.
func devLaunchUnitProofHostMarkers(t *testing.T) []string {
	t.Helper()
	prod := deskKitLayoutFields(t, "internal/hostlayout/production.go", "production")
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
		ast.Inspect(fd, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok || len(rows) > 0 {
				return len(rows) == 0
			}
			if _, isArray := lit.Type.(*ast.ArrayType); !isArray {
				return true
			}
			for _, e := range lit.Elts {
				el, ok := e.(*ast.CompositeLit)
				if !ok || len(el.Elts) != 2 {
					continue
				}
				var name string
				switch v := el.Elts[0].(type) {
				case *ast.BasicLit:
					name, _ = strconv.Unquote(v.Value)
				case *ast.CallExpr:
					sel, ok := v.Args[0].(*ast.SelectorExpr)
					if !ok {
						t.Fatal("a marker of CheckHost is not rel(production.FIELD)")
					}
					name = strings.TrimPrefix(prod[sel.Sel.Name], "/")
				}
				kind := "file"
				if id, ok := el.Elts[1].(*ast.Ident); ok && id.Name == "true" {
					kind = "dir"
				}
				rows = append(rows, kind+" "+name)
			}
			return false
		})
	}
	if len(rows) != 9 {
		t.Fatalf("CheckHost lists %d markers, want 9", len(rows))
	}
	return rows
}

// The names the script mirrors, and the marker list and judge as the deploy
// helper has them.
func devLaunchUnitProofMarkers(t *testing.T) {
	script := devLaunchUnitProofRead(t)
	helper := string(mustRead(t, filepath.Join(root(t), "qualification/devlaunch/deploy-root.sh")))
	got := devLaunchUnitProofBlock(script, "L_MARKERS")
	if want := devLaunchUnitProofHostMarkers(t); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("L_MARKERS = %q, want CheckHost's list %q", got, want)
	}
	if h := devLaunchUnitProofBlock(helper, "L_MARKERS"); strings.Join(h, "\n") != strings.Join(got, "\n") {
		t.Errorf("L_MARKERS differs from deploy-root.sh's:\n%q\n%q", got, h)
	}
	if a, b := devLaunchUnitProofFunc(script, "marker_hit"), devLaunchUnitProofFunc(helper, "marker_hit"); a == "" || a != b {
		t.Errorf("marker_hit differs from deploy-root.sh's:\n%s\n%s", a, b)
	}
	dev := deskKitLayoutFields(t, "internal/hostlayout/layout_devlaunch.go", "dev")
	residue := string(mustRead(t, filepath.Join(root(t), "internal/hostlayout/residue.go")))
	if m := regexp.MustCompile(`func DevResidue\(\) string \{ return "([^"]+)" \}`).FindStringSubmatch(residue); m == nil || m[1] != devLaunchUnitProofVar(t, script, "L_CONFIG") {
		t.Errorf("L_CONFIG is not DevResidue()'s value: %v", m)
	}
	if want := dev["LibDir"] + "/" + dev["ProbeExe"]; devLaunchUnitProofVar(t, script, "L_PROBE") != want {
		t.Errorf("L_PROBE = %q, want %q", devLaunchUnitProofVar(t, script, "L_PROBE"), want)
	}
	if devLaunchUnitProofVar(t, script, "L_UNIT_PREFIX") != dev["UnitPrefix"] {
		t.Errorf("L_UNIT_PREFIX is not the dev UnitPrefix %q", dev["UnitPrefix"])
	}
	if !strings.Contains(script, "\nL_UNIT_PREFIX=ataniq-m2- # hostlayout dev UnitPrefix\n") {
		t.Error("the L_UNIT_PREFIX line has no source comment")
	}
}

// devLaunchUnitProofTree makes a sample root with the dev configuration
// folder.
func devLaunchUnitProofTree(t *testing.T, withConfig bool) string {
	t.Helper()
	dir := t.TempDir()
	if withConfig {
		if err := os.MkdirAll(filepath.Join(dir, "etc/ataniq-devlaunch"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// Each production marker refuses --tree, as a file, as a dangling link and
// (for a folder marker) with one entry; an empty folder marker is no hit.
func devLaunchUnitProofEachMarker(t *testing.T) {
	for _, m := range devLaunchUnitProofHostMarkers(t) {
		kind, name, _ := strings.Cut(m, " ")
		put := []func(string){}
		if kind == "dir" {
			put = append(put, func(p string) {
				if err := os.MkdirAll(p, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(p, "entry"), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			})
			// An empty folder is not a hit.
			dir := devLaunchUnitProofTree(t, true)
			if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
				t.Fatal(err)
			}
			f := devLaunchUnitProofNew(t, "stat", "ls")
			if out, code := f.run("--self-test", "--tree", dir); code != 0 || out != "tree: ok\n" {
				t.Errorf("an empty folder %s refused: exit %d\n%s", name, code, out)
			}
			f.noCalls("empty marker " + name)
		} else {
			put = append(put,
				func(p string) {
					if err := os.WriteFile(p, nil, 0o644); err != nil {
						t.Fatal(err)
					}
				},
				func(p string) {
					if err := os.Symlink("/nonexistent/target", p); err != nil {
						t.Fatal(err)
					}
				})
		}
		for i, mk := range put {
			dir := devLaunchUnitProofTree(t, true)
			p := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			mk(p)
			f := devLaunchUnitProofNew(t, "stat", "ls")
			out, code := f.run("--self-test", "--tree", dir)
			if code != 2 || out != "refused: production-host "+name+"\n" {
				t.Errorf("marker %s (form %d): exit %d\n%s", name, i, code, out)
			}
			f.noCalls("marker " + name)
		}
	}
}

func devLaunchUnitProofNoDevConfig(t *testing.T) {
	f := devLaunchUnitProofNew(t, "stat", "ls")
	out, code := f.run("--self-test", "--tree", devLaunchUnitProofTree(t, false))
	if code != 2 || !strings.HasPrefix(out, "refused: no-dev-config") {
		t.Errorf("without the dev configuration folder: exit %d\n%s", code, out)
	}
	f.noCalls("a tree without the dev configuration folder")
	out, code = f.run("--self-test", "--tree", devLaunchUnitProofTree(t, true))
	if code != 0 || out != "tree: ok\n" {
		t.Errorf("a clean tree: exit %d\n%s", code, out)
	}
	f.noCalls("a clean tree")
}

func devLaunchUnitProofSelfTestComputesOnly(t *testing.T) {
	f := devLaunchUnitProofNew(t)
	out, code := f.run("--self-test")
	if code != 0 {
		t.Fatalf("--self-test: exit %d\n%s", code, out)
	}
	if strings.Contains(out, "FAIL") {
		t.Errorf("--self-test printed a FAIL line:\n%s", out)
	}
	if !regexp.MustCompile(`(?m)^self-test: ok, \d+ cases$`).MatchString(out) {
		t.Errorf("--self-test does not end with its tally:\n%s", out)
	}
	if want := "planned: " + strings.Join(devLaunchUnitProofCases[:devLaunchUnitProofBuilt], " "); !strings.Contains(out, want+"\n") {
		t.Errorf("--self-test does not print %q", want)
	}
	f.noCalls("--self-test")
	b, err := os.ReadFile(f.idLog)
	if err != nil || strings.TrimSpace(string(b)) != "id -u" {
		t.Errorf("--self-test ran %q, want id -u only (%v)", b, err)
	}
}

func devLaunchUnitProofSelfTestRefusesRoot(t *testing.T) {
	for _, args := range [][]string{{"--self-test"}, {"--self-test", "--tree", devLaunchUnitProofTree(t, true)}} {
		f := devLaunchUnitProofNew(t, "stat", "ls")
		f.asUID("0")
		out, code := f.run(args...)
		if code != 2 || !strings.HasPrefix(out, "refused: self-test-as-root") {
			t.Errorf("%q as root: exit %d\n%s", args, code, out)
		}
		f.noCalls(strings.Join(args, " "))
	}
}

// --run and --rehearse-step refuse a user that is not root before anything
// else: the script fixes its own PATH, so no stub is reached and the real id
// answers.
func devLaunchUnitProofRunRefused(t *testing.T) {
	for _, args := range [][]string{
		{"--run", "--holder-user", "a", "--workload-user", "b"},
		{"--run", "--holder-user", "a", "--workload-user", "b", "--results", "/tmp/x"},
	} {
		f := devLaunchUnitProofNew(t)
		out, code := f.run(args...)
		if code != 2 || !strings.HasPrefix(out, "refused: not-root") {
			t.Errorf("%q: exit %d\n%s", args, code, out)
		}
		for _, want := range []string{"lead's", "as root", "scratch machine only", "--dry or --self-test"} {
			if !strings.Contains(out, want) {
				t.Errorf("%q: the refusal does not say %q:\n%s", args, want, out)
			}
		}
		f.noCalls(strings.Join(args, " "))
		f.noID(strings.Join(args, " "))
	}
}

// devLaunchUnitProofDry runs --dry with no option and returns its output.
func devLaunchUnitProofDry(t *testing.T, args ...string) string {
	t.Helper()
	f := devLaunchUnitProofNew(t)
	out, code := f.run(append([]string{"--dry"}, args...)...)
	if code != 0 {
		t.Fatalf("--dry: exit %d\n%s", code, out)
	}
	f.noCalls("--dry")
	f.noID("--dry")
	return out
}

// --- --dry and the start forms -------------------------------------------------

// --dry, with and without the user options, runs nothing at all (the id stub
// included), writes nothing, and prints the steps of every planned case.
func devLaunchUnitProofDryStartsNothing(t *testing.T) {
	for _, args := range [][]string{{"--dry"}, {"--dry", "--holder-user", "holder-user", "--workload-user", "workload-user", "--results", "/root/x"}} {
		out := devLaunchUnitProofDry(t, args[1:]...)
		for _, c := range devLaunchUnitProofCases[:devLaunchUnitProofBuilt] {
			if !strings.Contains(out, "\nstep "+c+": ") {
				t.Errorf("%q: no step line of %s", args, c)
			}
		}
		if !strings.Contains(out, "\nplanned: ") {
			t.Errorf("%q: no planned line", args)
		}
	}
}

// The planned lines of --dry and --self-test are the script's PLANNED, which
// is the built prefix of the finished plan; the header names each case.
func devLaunchUnitProofDryPrintsEveryCase(t *testing.T) {
	script := devLaunchUnitProofRead(t)
	want := strings.Join(devLaunchUnitProofCases[:devLaunchUnitProofBuilt], " ")
	if got := devLaunchUnitProofVar(t, script, "PLANNED"); got != want {
		t.Fatalf("PLANNED = %q, want %q", got, want)
	}
	f := devLaunchUnitProofNew(t)
	st, code := f.run("--self-test")
	if code != 0 {
		t.Fatalf("--self-test: exit %d\n%s", code, st)
	}
	for name, out := range map[string]string{"--dry": devLaunchUnitProofDry(t), "--self-test": st} {
		if !strings.Contains("\n"+out, "\nplanned: "+want+"\n") {
			t.Errorf("%s does not print the planned line", name)
		}
	}
	header := script[:strings.Index(script, "\nexport LC_ALL=C")]
	for _, c := range devLaunchUnitProofCases[:devLaunchUnitProofBuilt] {
		ok := false
		for _, l := range strings.Split(header, "\n") {
			ok = ok || (strings.HasPrefix(l, "#   "+c+" (") && (strings.Contains(l, "(N2 ") || strings.Contains(l, "(N7 ")))
		}
		if !ok {
			t.Errorf("the header does not name %s with its source", c)
		}
	}
}

// devLaunchUnitProofSelfTestNames are the judgment cases the self-test names.
var devLaunchUnitProofSelfTestNames = strings.Fields("tally-all-pass tally-missing-fails tally-duplicate-fails tally-skip-fails tally-unknown-fails show-transient-ok show-fragment-fails show-not-found-read jobs-waiting-read jobs-running-not-waiting marks-zero marks-two accounts-ok accounts-root-refused accounts-same-name-refused accounts-same-uid-refused accounts-missing-refused accounts-invoker-refused accounts-holder-in-workload-group-refused accounts-same-primary-group-refused managed-units-loaded-refused managed-units-none-ok ttynr-decodes-pts ttynr-zero-none unit-name-form unit-name-not-managed-prefix ptrace-two-refused-passes ptrace-three-passes ptrace-one-fails ptrace-opened-fails ptrace-unreadable-fails holder-end-stops-workload-passes holder-end-workload-still-active-fails holder-end-second-run-fails")

func devLaunchUnitProofSelfTestNamesIt(t *testing.T) {
	f := devLaunchUnitProofNew(t)
	out, code := f.run("--self-test")
	if code != 0 || strings.Contains(out, "FAIL") {
		t.Fatalf("--self-test: exit %d\n%s", code, out)
	}
	for _, n := range devLaunchUnitProofSelfTestNames {
		if !strings.Contains("\n"+out, "\nok "+n+"\n") {
			t.Errorf("the self-test does not print: ok %s", n)
		}
	}
	m := regexp.MustCompile(`(?m)^self-test: ok, (\d+) cases$`).FindStringSubmatch(out)
	if m == nil {
		t.Fatal("no self-test tally")
	}
	if n, _ := strconv.Atoi(m[1]); n < len(devLaunchUnitProofSelfTestNames) {
		t.Errorf("the self-test runs %d cases, want at least %d", n, len(devLaunchUnitProofSelfTestNames))
	}
}

// No private name, home path, mail-shaped word, local host name, name of the
// test machine or its user, or address outside the documentation nets.
