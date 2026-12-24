package tests

// The checks of qualification/devlaunch/unitproof.sh, the lead's root proof on
// the scratch machine of the system-manager and kernel behaviour the managed
// launch relies on. The tests run only its --self-test and --dry, with a
// recording stub on PATH for every program it could call (none may be called
// but id), and its --run and --rehearse-step only where they are refused (not
// root). They hold the values the script mirrors to the code that defines
// them (the start call to the manager's own argument builder, the chain to
// the plan's literal lists, the network limit to the policy of managed starts,
// the modes and wire constants to the launcher, the handoff and the gate), the
// script to its fail-closed rules, and the agent rule to the shared root
// instructions. The file imports the standard library and the network policy
// (sandboxnet) and reads the other Go sources with go/parser.

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/leadsandbox/sandboxnet"
)

const devLaunchUnitProofScript = "qualification/devlaunch/unitproof.sh"

// devLaunchUnitProofCases are the planned cases of the finished script, in
// order. devLaunchUnitProofBuilt says how many of them this commit of the
// series has built: the script's PLANNED is exactly that prefix.
var devLaunchUnitProofCases = strings.Fields("condition-accepted condition-failed-no-exec late-job-condition go-file-removed-running second-start-while-loaded bindsto-active-holder bindsto-stopping-holder bindsto-gone-holder bindsto-holder-ends-workload ptrace-floor handoff-socket-stdin pty-workload-stdio gate-connect-opath gate-peer gate-hook-group gate-eof pty-ctty-given-up pty-relay pty-hangup")

const devLaunchUnitProofBuilt = 19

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
	cmd.WaitDelay = 5 * time.Second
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
	case <-time.After(kitScriptPatience):
		_ = cmd.Process.Kill()
		<-done // the copying of the output has ended, so the buffer is quiet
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

// devLaunchUnitProofLine returns a function written on one line.
func devLaunchUnitProofLine(script, name string) string {
	for _, l := range strings.Split(script, "\n") {
		if strings.HasPrefix(l, name+"() {") && strings.HasSuffix(l, "}") {
			return l
		}
	}
	return ""
}

// devLaunchUnitProofCode is the script's code lines: no comment line, no
// blank line, nothing of the TOOLS and VERSIONED lines or the marker and program
// constants.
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
		if l == "L_MARKERS='" || l == "UP_PY='" || l == "NET_PY='" {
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
		{"StartFormsAreSystemdmgrs", devLaunchUnitProofStartForms},
		{"EnvironmentIsTheLaunchers", devLaunchUnitProofEnvironment},
		{"DeviationsListed", devLaunchUnitProofDeviations},
		{"UnitNamesOwnPrefix", devLaunchUnitProofUnitNames},
		{"NeverTouchesOtherUnits", devLaunchUnitProofNeverTouches},
		{"SelfTestNamesItsCases", devLaunchUnitProofSelfTestNamesIt},
		{"AgentRule", devLaunchUnitProofAgentRule},
		{"NoPrivateNames", devLaunchUnitProofNoPrivateNames},
		{"ArgumentsCheckedFirst", devLaunchUnitProofArgumentsFirst},
		{"MarkersFromHostlayout", devLaunchUnitProofMarkers},
		{"EachMarkerRefuses", devLaunchUnitProofEachMarker},
		{"NoDevConfigRefused", devLaunchUnitProofNoDevConfig},
		{"SelfTestComputesOnly", devLaunchUnitProofSelfTestComputesOnly},
		{"SelfTestRefusesRoot", devLaunchUnitProofSelfTestRefusesRoot},
		{"RunRefusedWhenNotRoot", devLaunchUnitProofRunRefused},
		{"ChainIsThePlans", devLaunchUnitProofChain},
		{"LauncherModesMirrored", devLaunchUnitProofLauncherModes},
		{"HelperConstantsAreTheWires", devLaunchUnitProofWires},
		{"HelperMinimal", devLaunchUnitProofHelperMinimal},
		{"RehearseStepRefusedWhenNotRoot", devLaunchUnitProofRehearseRefused},
		{"RootNeverFollowsAccountLinks", devLaunchUnitProofSafeReads},
		{"MissingEvidenceFails", devLaunchUnitProofMissingEvidence},
		{"LabelsAreTheirOwn", devLaunchUnitProofLabels},
		{"ResultsFolderOnlyIfThisRunMadeIt", devLaunchUnitProofResultsFolderOwn},
		{"NonblockOfMissingFlagsIsUnknown", devLaunchUnitProofNonblockUnknown},
		{"NetworkPolicy", devLaunchUnitProofNetPolicy},
		{"NetworkGroupIsSelected", devLaunchUnitProofNetGroup},
		{"NetworkChainIsThePlans", devLaunchUnitProofNetChain},
		{"NetworkProgram", devLaunchUnitProofNetProgram},
		{"NetworkSelfTestNamesItsCases", devLaunchUnitProofNetSelfTest},
		{"NetworkCasesOnStandIns", devLaunchUnitProofNetCases},
		{"NetworkReadme", devLaunchUnitProofNetReadme},
		{"NetworkRawCase", devLaunchUnitProofNetRaw},
		{"NetworkUnprivPortRuleIsTheGoRule", devLaunchUnitProofNetFloor},
		{"NetworkEgressUnitCase", devLaunchUnitProofNetEgress},
		{"NetworkOptionCases", devLaunchUnitProofNetOptions},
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
		// The network group: its name for the DNS query has no default, and its
		// options belong to it alone.
		{"--run", "--holder-user", "a", "--workload-user", "b", "--group", "network"},
		{"--run", "--holder-user", "a", "--workload-user", "b", "--group", "all"},
		{"--run", "--holder-user", "a", "--workload-user", "b", "--group", "other"},
		{"--run", "--holder-user", "a", "--workload-user", "b", "--dns-name", "x.example"},
		{"--run", "--holder-user", "a", "--workload-user", "b", "--group", "launch", "--tcp-target", "203.0.113.7:443"},
		{"--run", "--group", "network", "--dns-name", "x.example"},
		{"--dry", "--group", "network", "--group", "network"},
		{"--dry", "--group"},
		{"--dry", "--dns-name", "-x.example"},
		{"--dry", "--dns-name", "x..example"},
		{"--dry", "--dns-name", "x example"},
		{"--dry", "--dns-name", strings.Repeat("a", 64) + ".example"},
		{"--dry", "--dns-name", "a.example", "--dns-name", "b.example"},
		{"--dry", "--tcp-target", "203.0.113.7"},
		{"--dry", "--tcp-target", "203.0.113.7:0"},
		{"--dry", "--tcp-target", "203.0.113.7:65536"},
		{"--dry", "--tcp-target", "203.0.113.07:443"},
		{"--dry", "--tcp-target", "x.example:443"},
		// Not a public address: private, or loopback.
		{"--dry", "--tcp-target", "10.1.2.3:443"},
		{"--dry", "--tcp-target", "172.31.255.1:443"},
		{"--dry", "--tcp-target", "127.0.0.1:443"},
		// The documentation range of the resolver line's address, where nothing
		// answers.
		{"--dry", "--tcp-target", devLaunchUnitProofNetDNS + ":53"},
		{"--dry", "--tcp-target", devLaunchUnitProofNetDNS + ":853"},
		{"--dry", "--tcp-target", "192.0.2.1:443"},
		{"--self-test", "--group", "network"},
		{"--self-test", "--dns-name", "x.example"},
		{"--self-test", "--tcp-target", "203.0.113.7:443"},
		// The two options that add a case.
		{"--run", "--holder-user", "a", "--workload-user", "b", "--provider-host", "provider.test"},
		{"--run", "--holder-user", "a", "--workload-user", "b", "--group", "launch", "--provider-host", "provider.test"},
		{"--run", "--holder-user", "a", "--workload-user", "b", "--group", "network", "--provider-host", "provider.test"},
		{"--dry", "--group", "launch", "--provider-host", "provider.test"},
		{"--dry", "--provider-host"},
		{"--dry", "--provider-host", ""},
		{"--dry", "--provider-host", "provider..test"},
		{"--dry", "--provider-host", "provider.test:443"},
		{"--dry", "--provider-host", "provider.test,x"},
		{"--dry", "--provider-host", "a.test", "--provider-host", "b.test"},
		{"--self-test", "--provider-host", "provider.test"},
		{"--run", "--holder-user", "a", "--workload-user", "b", "--try-vsock"},
		{"--run", "--holder-user", "a", "--workload-user", "b", "--group", "launch", "--try-vsock"},
		{"--dry", "--group", "launch", "--try-vsock"},
		{"--dry", "--try-vsock", "--try-vsock"},
		{"--dry", "--try-vsock", "yes"},
		{"--self-test", "--try-vsock"},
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
		{"--run", "--holder-user", "a", "--workload-user", "b", "--group", "launch"},
		{"--run", "--holder-user", "a", "--workload-user", "b", "--group", "network", "--dns-name", "x.example"},
		{"--run", "--holder-user", "a", "--workload-user", "b", "--group", "all", "--dns-name", "x.example", "--tcp-target", "203.0.113.7:443"},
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

// --- reading the Go sources the script mirrors ----------------------------------

func devLaunchUnitProofParse(t *testing.T, rel string) *ast.File {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root(t), rel), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// devLaunchUnitProofLits returns the string literals under a node, in order.
func devLaunchUnitProofLits(n ast.Node) []string {
	var out []string
	ast.Inspect(n, func(n ast.Node) bool {
		if l, ok := n.(*ast.BasicLit); ok && l.Kind == token.STRING {
			if s, err := strconv.Unquote(l.Value); err == nil {
				out = append(out, s)
			}
		}
		return true
	})
	return out
}

func devLaunchUnitProofFuncDecl(t *testing.T, f *ast.File, name string) *ast.FuncDecl {
	t.Helper()
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == name {
			return fd
		}
	}
	t.Fatalf("no function %s", name)
	return nil
}

// devLaunchUnitProofPairs returns the Name and Value string literals of the
// Property literals in a function ("" for a value that is not a literal).
func devLaunchUnitProofPairs(t *testing.T, rel, fn string) [][2]string {
	t.Helper()
	var out [][2]string
	ast.Inspect(devLaunchUnitProofFuncDecl(t, devLaunchUnitProofParse(t, rel), fn), func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok || len(lit.Elts) != 2 {
			return true
		}
		var pair [2]string
		for _, e := range lit.Elts {
			kv, ok := e.(*ast.KeyValueExpr)
			if !ok {
				return true
			}
			key, _ := kv.Key.(*ast.Ident)
			if s := devLaunchUnitProofLits(kv.Value); key != nil && len(s) == 1 {
				if key.Name == "Name" {
					pair[0] = s[0]
				} else if key.Name == "Value" {
					pair[1] = s[0]
				}
			} else if key != nil && key.Name == "Name" {
				return true
			}
		}
		out = append(out, pair)
		return false
	})
	return out
}

// devLaunchUnitProofUnitEnv is the launcher's unitEnv.
func devLaunchUnitProofUnitEnv(t *testing.T) []string {
	t.Helper()
	for _, d := range devLaunchUnitProofParse(t, "internal/launcher/names.go").Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, s := range gd.Specs {
			if vs := s.(*ast.ValueSpec); len(vs.Names) == 1 && vs.Names[0].Name == "unitEnv" {
				return devLaunchUnitProofLits(vs.Values[0])
			}
		}
	}
	t.Fatal("no unitEnv in names.go")
	return nil
}

// devLaunchUnitProofCallWords are the literal words of startArgv's call after
// the tool and its two options: "--" to the signature, then "fail".
func devLaunchUnitProofCallWords(t *testing.T) []string {
	t.Helper()
	fd := devLaunchUnitProofFuncDecl(t, devLaunchUnitProofParse(t, "internal/leadunit/systemdmgr/argv_linux.go"), "startArgv")
	var out []string
	ast.Inspect(fd, func(n ast.Node) bool {
		if lit, ok := n.(*ast.CompositeLit); ok {
			if s := devLaunchUnitProofLits(lit); len(s) > 6 && s[0] == "--" && s[1] == "call" {
				out = s
				return false
			}
		}
		return true
	})
	if len(out) != 8 || out[5] != "StartTransientUnit" || out[7] != "fail" {
		t.Fatalf("startArgv's call words = %q", out)
	}
	return out
}

// --- reading the script's output -----------------------------------------------

// devLaunchUnitProofWords splits a line cmdline made: words separated by
// spaces, a word with a space or a metacharacter inside one pair of single
// quotes.
func devLaunchUnitProofWords(line string) []string {
	var out []string
	var cur strings.Builder
	in, started := false, false
	for _, r := range line {
		switch {
		case r == '\'':
			in, started = !in, true
		case r == ' ' && !in:
			if started {
				out = append(out, cur.String())
				cur.Reset()
				started = false
			}
		default:
			cur.WriteRune(r)
			started = true
		}
	}
	if started {
		out = append(out, cur.String())
	}
	return out
}

// devLaunchUnitProofBusctl returns the words of every start call of an output.
func devLaunchUnitProofBusctl(out string) [][]string {
	var calls [][]string
	for _, l := range strings.Split(out, "\n") {
		if rest, ok := strings.CutPrefix(l, "    run: busctl "); ok {
			calls = append(calls, devLaunchUnitProofWords("busctl "+rest))
		}
	}
	return calls
}

// devLaunchUnitProofProp is one property of a start call.
type devLaunchUnitProofProp struct {
	name, sig string
	words     []string // every word of the property, name and signature included
}

// devLaunchUnitProofCall is a start call taken apart.
type devLaunchUnitProofCall struct {
	words []string
	unit  string
	count int
	props []devLaunchUnitProofProp
}

// devLaunchUnitProofParseCall walks a start call by the signatures of its
// properties and checks its count and its final 0.
func devLaunchUnitProofParseCall(t *testing.T, w []string) devLaunchUnitProofCall {
	t.Helper()
	c := devLaunchUnitProofCall{words: w}
	idx := -1
	for i, s := range w {
		if s == "StartTransientUnit" {
			idx = i
		}
	}
	if idx < 0 || idx+5 >= len(w) {
		t.Fatalf("not a start call: %q", w)
	}
	c.unit = w[idx+2]
	c.count, _ = strconv.Atoi(w[idx+4])
	i := idx + 5
	num := func(k int) int {
		n, err := strconv.Atoi(w[k])
		if err != nil {
			t.Fatalf("%s: %q is not a count in %q", c.unit, w[k], w)
		}
		return n
	}
	for i < len(w)-1 {
		p := devLaunchUnitProofProp{name: w[i], sig: w[i+1]}
		end := i + 3
		switch p.sig {
		case "s", "t", "h":
		case "as":
			end = i + 3 + num(i+2)
		case "a(sbbs)":
			end = i + 3 + 4*num(i+2)
		case "a(sst)":
			end = i + 3 + 3*num(i+2)
		case "a(sasas)":
			if num(i+2) != 1 {
				t.Fatalf("%s: %d commands", c.unit, num(i+2))
			}
			argc := num(i + 4)
			end = i + 5 + argc + 1 + num(i+5+argc)
		case "a(iayu)":
			for k := num(i + 2); k > 0; k-- {
				end += 1 + 1 + num(end+1) + 1
			}
		default:
			t.Fatalf("%s: signature %q of %s", c.unit, p.sig, p.name)
		}
		if end > len(w)-1 {
			t.Fatalf("%s: property %s runs past the call: %q", c.unit, p.name, w)
		}
		p.words = w[i:end]
		c.props = append(c.props, p)
		i = end
	}
	if w[len(w)-1] != "0" || len(c.props) != c.count {
		t.Errorf("%s: ends %q with %d properties, the call says %d", c.unit, w[len(w)-1], len(c.props), c.count)
	}
	return c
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

func devLaunchUnitProofCalls(t *testing.T) []devLaunchUnitProofCall {
	t.Helper()
	var calls []devLaunchUnitProofCall
	for _, w := range devLaunchUnitProofBusctl(devLaunchUnitProofDry(t)) {
		calls = append(calls, devLaunchUnitProofParseCall(t, w))
	}
	if len(calls) < 10 {
		t.Fatalf("--dry prints %d start calls", len(calls))
	}
	return calls
}

// --- --dry and the start forms -------------------------------------------------

// --dry, with and without the user options, runs nothing at all (the id stub
// included), writes nothing, and prints the steps of every planned case.
func devLaunchUnitProofDryStartsNothing(t *testing.T) {
	for _, args := range [][]string{{"--dry"}, {"--dry", "--holder-user", "holder-user", "--workload-user", "workload-user", "--results", "/root/x"}} {
		out := devLaunchUnitProofDry(t, args[1:]...)
		for _, c := range devLaunchUnitProofCases[:devLaunchUnitProofBuilt] {
			if !strings.Contains(out, "\nstep "+c+": ") && !strings.Contains(out, "\n    judge "+c+": ") {
				t.Errorf("%q: no step line of %s", args, c)
			}
		}
		if !strings.Contains(out, "\nplanned: ") {
			t.Errorf("%q: no planned line", args)
		}
		for _, want := range []string{
			"\nstep preflight: ", "    run: mktemp -d /run/ataniq-unitproof.XXXXXX", "\nstep observe: ", "\nstep cleanup: ",
			"    run: systemctl stop -- NAME ", "    run: systemctl reset-failed -- NAME ", "    run: rm -rf -- RUN ",
			"    write RUN/up.py (UP_PY, root 0644)", "    run: mkdir RUN/hook\n", "--rehearse-step RUN RUNID HOLDER-USER WORKLOAD-USER NONCE\n", "PYTHON3-PATH -I -S RUN/up.py ",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%q: --dry does not print %q", args, want)
			}
		}
		// The names it was given are never printed: a name it cannot know is
		// a name in capitals.
		if strings.Contains(out, "holder-user") || strings.Contains(out, "workload-user") {
			t.Errorf("%q: --dry prints an account name it was given", args)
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

// devLaunchUnitProofForm checks one start call against systemdmgr's form and
// returns its kind: plain, bound, late or blocker (the rehearsal's units
// have their own kinds, checked where they are built).
func devLaunchUnitProofForm(t *testing.T, c devLaunchUnitProofCall, fixed [][]string, cond, env []string) string {
	t.Helper()
	line := strings.Join(c.words, " ")
	for _, bad := range []string{"TTYPath", "StandardInput s", "/dev/pts", "/dev/tty", "file:", "fd:", "socket:", "%", "'"} {
		if strings.Contains(line, bad) {
			t.Errorf("%s: the call holds %q", c.unit, bad)
		}
	}
	call := devLaunchUnitProofCallWords(t)
	head := append([]string{"busctl", "--system", "--timeout=5s"}, call[:7]...)
	if strings.Join(c.words[:len(head)], " ") != strings.Join(head, " ") || c.words[len(head)] != c.unit || c.words[len(head)+1] != call[7] {
		t.Errorf("%s: the call words are %q", c.unit, c.words[:len(head)+2])
	}
	name := strings.TrimSuffix(c.unit, ".service")
	rest, ok := strings.CutPrefix(name, "ataniq-unitproof-RUNID-")
	if !ok || !strings.HasSuffix(c.unit, ".service") {
		t.Errorf("%s: not a proof unit name", c.unit)
		return ""
	}
	P, i, kind := c.props, 0, "plain"
	blocker := strings.HasSuffix(name, "-blocker")
	next := func(want string) {
		if i >= len(P) || strings.Join(P[i].words, " ") != want {
			got := "nothing"
			if i < len(P) {
				got = strings.Join(P[i].words, " ")
			}
			t.Errorf("%s: property %d is %q, want %q", c.unit, i, got, want)
		}
		i++
	}
	for k, f := range fixed {
		f = append([]string{}, f...)
		if k == 0 && blocker {
			f[2] = "oneshot"
		}
		next(strings.Join(f, " "))
	}
	user, group := "HOLDER-USER", "HOLDER-GROUP"
	switch {
	case i < len(P) && P[i].name == "BindsTo":
		parent := P[i].words[3]
		for _, n := range []string{"BindsTo", "PartOf", "After"} {
			next(n + " as 1 " + parent)
		}
		kind, user, group = "bound", "WORKLOAD-USER", "WORKLOAD-GROUP"
	case i < len(P) && P[i].name == "After":
		kind = "late"
		next("After as 1 " + P[i].words[3])
	}
	// The two units of the network group run as the workload account, bound to no
	// holder.
	if strings.HasPrefix(rest, "network-") {
		user, group = "WORKLOAD-USER", "WORKLOAD-GROUP"
	}
	if blocker {
		kind = "blocker"
	} else {
		next("User s " + user)
		next("Group s " + group)
		next("Slice s system.slice")
		next(strings.Join(cond, " ") + " RUN/go/" + c.unit)
	}
	// The observation unit carries one OpenFile, right after the condition.
	if i < len(P) && P[i].name == "OpenFile" {
		if !strings.HasSuffix(name, "-openfile-main") {
			t.Errorf("%s: OpenFile outside the observation unit", c.unit)
		}
		next("OpenFile a(sst) 1 RUN/secret ataniq-secret 1")
	}
	// The filtered unit carries the two address lists of the policy there.
	if rest == "network-filtered" {
		kind = "filtered"
		next("IPAddressDeny a(iayu) " + devLaunchUnitProofBusPrefixes(t, devLaunchUnitProofNetDeny))
		next("IPAddressAllow a(iayu) " + devLaunchUnitProofBusPrefixes(t, devLaunchUnitProofTexts(devLaunchUnitProofNet.Allow())))
	}
	// The stdio block of the rehearsal's two units is the golden's, exactly, and
	// no other unit has one.
	var stdio []string
	for i < len(P) && strings.HasPrefix(P[i].name, "Standard") {
		stdio = append(stdio, P[i].words...)
		i++
	}
	gh, gw := devLaunchUnitProofGolden(t)
	var wantStdio []string
	switch {
	case strings.HasSuffix(name, "-rehearsal-holder"):
		wantStdio = gh
	case strings.HasSuffix(name, "-rehearsal-starter"):
		wantStdio = gw
		if kind != "bound" {
			t.Errorf("%s: the workload is not bound to the holder", c.unit)
		}
	}
	if strings.Join(stdio, " ") != strings.Join(wantStdio, " ") {
		t.Errorf("%s: stdio block %q, want %q", c.unit, stdio, wantStdio)
	}
	// The tail: description, working folder, environment, command.
	if i < len(P) && P[i].name == "Description" {
		desc := strings.TrimPrefix(P[i].words[2], "ataniq unit proof RUNID ")
		if strings.ReplaceAll(desc, " ", "-") != rest || desc == P[i].words[2] {
			t.Errorf("%s: description %q", c.unit, P[i].words[2])
		}
	}
	i++
	next("WorkingDirectory s /")
	next("Environment as " + strconv.Itoa(len(env)) + " " + strings.Join(env, " "))
	if i >= len(P) || P[i].name != "ExecStartEx" || len(P) != i+1 {
		t.Errorf("%s: the last property is not the only ExecStartEx", c.unit)
		return kind
	}
	e := P[i].words
	argc, _ := strconv.Atoi(e[4])
	if e[1] != "a(sasas)" || e[2] != "1" || e[3] != e[5] || len(e) != 5+argc+2 || e[len(e)-2] != "1" || e[len(e)-1] != "no-env-expand" {
		t.Errorf("%s: ExecStartEx is %q", c.unit, e)
	}
	return kind
}

// devLaunchUnitProofFixedWords are the five fixed properties as systemdmgr
// renders them, from FixedProperties.
func devLaunchUnitProofFixedWords(t *testing.T) [][]string {
	t.Helper()
	var out [][]string
	for _, p := range devLaunchUnitProofPairs(t, "internal/leadunit/spec.go", "FixedProperties") {
		switch p[0] {
		case "Type", "CollectMode", "KillMode", "Restart":
			out = append(out, []string{p[0], "s", p[1]})
		case "TimeoutStopSec":
			d, err := time.ParseDuration(p[1])
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, []string{"TimeoutSto" + "pUSec", "t", strconv.FormatInt(d.Microseconds(), 10)})
		default:
			t.Fatalf("FixedProperties has %s: the proof does not know its form", p[0])
		}
	}
	if len(out) != 5 {
		t.Fatalf("FixedProperties has %d properties, want 5", len(out))
	}
	return out
}

// devLaunchUnitProofConditionWords are the literal words of managedProperty's
// go-file condition, "Conditions" to the second "false".
func devLaunchUnitProofConditionWords(t *testing.T) []string {
	t.Helper()
	var out []string
	ast.Inspect(devLaunchUnitProofFuncDecl(t, devLaunchUnitProofParse(t, "internal/leadunit/systemdmgr/argv_linux.go"), "managedProperty"), func(n ast.Node) bool {
		if lit, ok := n.(*ast.CompositeLit); ok {
			if s := devLaunchUnitProofLits(lit); len(s) == 6 && s[0] == "Conditions" {
				out = s
			}
		}
		return true
	})
	if len(out) != 6 {
		t.Fatal("managedProperty has no Conditions literal")
	}
	// The managed names the call carries, in order.
	var names []string
	for _, p := range devLaunchUnitProofPairs(t, "internal/leadunit/bound.go", "ManagedProperties") {
		names = append(names, p[0])
	}
	// SupplementaryGroups is appended only for a workload whose root inputs
	// opt in to the render gate; the unit proof's starts never set it.
	if strings.Join(names, " ") != "User Group Slice ConditionPathExists SupplementaryGroups" {
		t.Fatalf("ManagedProperties = %q", names)
	}
	return out
}

// Every start call of --dry has systemdmgr's bound-start form: the call words,
// the fixed properties, the bound triple, the managed four with the go-file
// condition, and the tail in startArgv's order; the properties are counted and
// the call ends in 0.
func devLaunchUnitProofStartForms(t *testing.T) {
	fixed, cond, env := devLaunchUnitProofFixedWords(t), devLaunchUnitProofConditionWords(t), devLaunchUnitProofUnitEnv(t)
	var bound []string
	for _, p := range devLaunchUnitProofPairs(t, "internal/leadunit/spec.go", "BoundProperties") {
		bound = append(bound, p[0])
	}
	if strings.Join(bound, " ") != "BindsTo PartOf After" {
		t.Fatalf("BoundProperties = %q", bound)
	}
	kinds := map[string]int{}
	for _, c := range devLaunchUnitProofCalls(t) {
		kinds[devLaunchUnitProofForm(t, c, fixed, cond, env)]++
	}
	for _, k := range []string{"plain", "bound", "late", "blocker", "filtered"} {
		if kinds[k] == 0 {
			t.Errorf("no %s start call in --dry", k)
		}
	}
}

func devLaunchUnitProofEnvironment(t *testing.T) {
	env := devLaunchUnitProofUnitEnv(t)
	if len(env) != 2 {
		t.Fatalf("unitEnv = %q", env)
	}
	for _, c := range devLaunchUnitProofCalls(t) {
		found := false
		for _, p := range c.props {
			if p.name == "Environment" {
				found = true
				if strings.Join(p.words, " ") != "Environment as 2 "+strings.Join(env, " ") {
					t.Errorf("%s: %q", c.unit, p.words)
				}
			}
		}
		if !found {
			t.Errorf("%s has no Environment", c.unit)
		}
	}
}

// Every difference from the form is one of the listed deviations: only the
// late-job target and the blocker differ by an After or a Type, and only the
// observation unit carries OpenFile, only the filtered unit an address list.
func devLaunchUnitProofDeviations(t *testing.T) {
	script := devLaunchUnitProofRead(t)
	block := script[strings.Index(script, "# Deviations from systemdmgr's bound start:"):]
	block = block[:strings.Index(block, "# start_argv MODE")]
	for _, n := range []string{"(i)", "(ii)", "(iii)", "(iv)", "(v)", "(vi)", "(vii)", "(viii)"} {
		if !strings.Contains(block, "#   "+n+" ") {
			t.Errorf("the deviations block does not list %s", n)
		}
	}
	for _, c := range devLaunchUnitProofCalls(t) {
		afters, hasBind := 0, false
		for _, p := range c.props {
			switch {
			case p.name == "Type" && p.words[2] != "exec" && !strings.HasSuffix(c.unit, "-blocker.service"):
				t.Errorf("%s: Type %s", c.unit, p.words[2])
			case p.name == "OpenFile" && !strings.HasSuffix(c.unit, "-openfile-main.service"):
				t.Errorf("%s: OpenFile outside the observation unit", c.unit)
			case strings.HasPrefix(p.name, "IP") && !strings.HasSuffix(c.unit, "-network-filtered.service"):
				t.Errorf("%s: %s outside the filtered unit", c.unit, p.name)
			case strings.HasPrefix(p.name, "Memory") || p.name == "TasksMax":
				t.Errorf("%s: a limit property %s", c.unit, p.name)
			case p.name == "After":
				afters++
			case p.name == "BindsTo":
				hasBind = true
			}
		}
		late := strings.Contains(c.unit, "-late-job-condition-target.")
		if afters > 1 || (afters == 1 && !hasBind && !late) {
			t.Errorf("%s: a stray After", c.unit)
		}
	}
}

// Every unit name of --dry is a proof unit's, never of the managed prefix or
// the dev slice prefix; every go-file lies in RUN/go; the script names none of
// the layout's launcher, instance or home folders.
func devLaunchUnitProofUnitNames(t *testing.T) {
	out := devLaunchUnitProofDry(t)
	prod := deskKitLayoutFields(t, "internal/hostlayout/production.go", "production")
	dev := deskKitLayoutFields(t, "internal/hostlayout/layout_devlaunch.go", "dev")
	name := regexp.MustCompile(`^ataniq-unitproof-RUNID-[a-z0-9-]+\.service$`)
	units := map[string]bool{}
	for _, m := range regexp.MustCompile(`ataniq-[A-Za-z0-9-]+\.service`).FindAllString(out, -1) {
		units[m] = true
	}
	if len(units) < 10 {
		t.Errorf("--dry names %d units", len(units))
	}
	// The one other unit a run names is the egress proxy's service, which it
	// only shows.
	egress := dev["RenderEgressUnit"]
	if egress == "" || !units[egress] {
		t.Errorf("--dry does not show the egress proxy's service %q", egress)
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, egress) && !regexp.MustCompile(`^    run: systemctl show --property=[A-Za-z,]+ -- `+regexp.QuoteMeta(egress)+`$`).MatchString(l) {
			t.Errorf("--dry names the egress proxy's service beyond its show: %s", l)
		}
	}
	delete(units, egress)
	for u := range units {
		if !name.MatchString(u) {
			t.Errorf("unit %s is not ataniq-unitproof-RUNID-CASE-PART.service", u)
		}
		for _, l := range []map[string]string{prod, dev} {
			for _, f := range []string{"UnitPrefix", "DaemonUnit", "HomeUnit", "LauncherUnit", "LauncherSocket", "WitnessUnit"} {
				if v := l[f]; v != "" && strings.HasPrefix(u, v) {
					t.Errorf("unit %s is a layout name or prefix (%s %q)", u, f, v)
				}
			}
			// The production slice prefix is "ataniq-", which every name here
			// shares; the dev one names the dev slices.
			if v := l["SlicePrefix"]; len(v) > len("ataniq-") && strings.HasPrefix(u, v) {
				t.Errorf("unit %s starts with the slice prefix %q", u, v)
			}
		}
	}
	for _, w := range regexp.MustCompile(`\S*/go/\S+`).FindAllString(out, -1) {
		if !strings.HasPrefix(w, "RUN/go/") && !strings.HasPrefix(w, "'RUN/go/") {
			t.Errorf("a go-file outside RUN/go: %s", w)
		}
	}
	for _, l := range devLaunchUnitProofCode(devLaunchUnitProofRead(t)) {
		if strings.HasPrefix(l, "L_PROBE=") {
			continue
		}
		for _, tbl := range []map[string]string{prod, dev} {
			for _, f := range []string{"LauncherRun", "LauncherState", "LibDir", "InstanceRun", "HomeGate"} {
				if v := tbl[f]; v != "" && regexp.MustCompile(regexp.QuoteMeta(v)+`($|[^A-Za-z0-9-])`).MatchString(l) {
					t.Errorf("the script names %s %q: %s", f, v, l)
				}
			}
		}
	}
}

// The static rules about what the script runs.
func devLaunchUnitProofNeverTouches(t *testing.T) {
	script := devLaunchUnitProofRead(t)
	code := devLaunchUnitProofCode(script)
	// The egress proxy's two units are named once each, and used only in a show:
	// where the call is, where it is made and where --dry prints it.
	dev := deskKitLayoutFields(t, "internal/hostlayout/layout_devlaunch.go", "dev")
	for name, field := range map[string]string{"NET_EGRESS_SOCKET": "RenderEgressSocketUnit", "NET_EGRESS_SERVICE": "RenderEgressUnit"} {
		line, uses := name+"="+dev[field]+" # hostlayout dev "+field, 0
		for i, l := range code {
			switch {
			case l == line:
				code[i] = ""
			case strings.Contains(l, name):
				uses++
				if !strings.Contains(l, `$(net_egress_props "$`+name+`")`) && !strings.Contains(l, `$(cmdline systemctl show --property="$EGRESSPROPS" -- "$`+name+`")`) {
					t.Errorf("%s is used beyond a show: %s", name, l)
				}
			}
		}
		if n := strings.Count(script, "\n"+line+"\n"); n != 1 || uses != 2 || dev[field] == "" {
			t.Errorf("the script has %d lines %q and %d uses of it, want 1 and 2", n, line, uses)
		}
	}
	if !strings.HasPrefix(devLaunchUnitProofLine(script, "net_egress_props"), `net_egress_props() { systemctl show --property="$EGRESSPROPS" -- "$1" `) {
		t.Error("net_egress_props is not one systemctl show")
	}
	text := strings.Join(code, "\n")
	busctl := regexp.MustCompile(`(^|[^a-z_-])busctl([^a-z_-]|$)`)
	n := 0
	for _, l := range code {
		if busctl.MatchString(l) {
			n++
			if !strings.Contains(devLaunchUnitProofFunc(script, "start_argv"), l) {
				t.Errorf("a busctl line outside start_argv: %s", l)
			}
		}
	}
	if n != 1 || !strings.Contains(text, "StartTransientUnit") {
		t.Errorf("%d code lines name busctl", n)
	}
	allowed := regexp.MustCompile(`^systemctl[ \t]+(--[a-z-]+[ \t]+)*(show|list-jobs|list-units|stop|reset-failed)$|^systemctl[ \t]+--version$`)
	for _, m := range regexp.MustCompile(`systemctl[ \t]+(--[a-z-]+[ \t]+)*[a-z-]+`).FindAllString(text, -1) {
		if !allowed.MatchString(m) {
			t.Errorf("a systemctl verb outside the allowed: %s", m)
		}
	}
	stopping := regexp.MustCompile(`systemctl[ \t]+(stop|reset-failed)`)
	for _, l := range code {
		if stopping.MatchString(l) && !strings.Contains(devLaunchUnitProofFunc(script, "stop_unit"), l) && !strings.Contains(devLaunchUnitProofFunc(script, "cleanup"), l) {
			t.Errorf("a stop or reset-failed outside stop_unit and cleanup: %s", l)
		}
	}
	if !strings.Contains(devLaunchUnitProofFunc(script, "stop_unit"), "grep -qxF") {
		t.Error("stop_unit does not check the name against RUN/units")
	}
	for _, re := range []string{
		`systemd-run|loginctl`,
		`(^|[\s;|&(])(sudo|su|runuser|setpriv|nsenter|unshare|kill|useradd|usermod|userdel|groupadd|groupdel|ssh|scp|curl|wget)\s`,
		`/etc/systemd|/run/systemd|/usr/lib/systemd|(^|[^a-z/])/lib/systemd`,
		`ataniq-dev-|/run/ataniq-launcher|/var/lib/ataniq-launcher`,
	} {
		if m := regexp.MustCompile(re).FindString(text); m != "" {
			t.Errorf("the script holds %q", m)
		}
	}
	for _, l := range code {
		if strings.Contains(l, "ataniq-m2-") && l != "L_UNIT_PREFIX=ataniq-m2- # hostlayout dev UnitPrefix" {
			t.Errorf("the managed prefix appears beyond the L_UNIT_PREFIX line: %s", l)
		}
	}
	// The dev build mark is written nowhere.
	for _, d := range devLaunchUnitProofParse(t, "internal/hostlayout/layout_devlaunch.go").Decls {
		if gd, ok := d.(*ast.GenDecl); ok && gd.Tok == token.CONST {
			for _, s := range gd.Specs {
				if vs := s.(*ast.ValueSpec); len(vs.Names) == 1 && vs.Names[0].Name == "Mark" {
					if mark := devLaunchUnitProofLits(vs.Values[0]); len(mark) != 1 || strings.Contains(script, mark[0]) {
						t.Errorf("the script holds the dev build mark %q", mark)
					}
				}
			}
		}
	}
}

// devLaunchUnitProofSelfTestNames are the judgment cases the self-test names.
var devLaunchUnitProofSelfTestNames = strings.Fields("results-parent-ok results-parent-other-owner-refused results-parent-group-write-refused results-parent-other-write-refused results-parent-link-refused " +
	"tally-all-pass tally-missing-fails tally-duplicate-fails tally-skip-fails tally-unknown-fails tally-false-is-its-own tally-false-and-fail finish-false-is-its-own show-transient-ok show-fragment-fails show-not-found-read jobs-waiting-read jobs-running-not-waiting marks-zero marks-two accounts-ok accounts-root-refused accounts-same-name-refused accounts-same-uid-refused accounts-missing-refused accounts-invoker-refused accounts-holder-in-workload-group-refused accounts-same-primary-group-refused managed-units-loaded-refused managed-units-none-ok ttynr-decodes-pts ttynr-zero-none unit-name-form unit-name-not-managed-prefix ptrace-two-refused-passes ptrace-three-passes ptrace-one-fails ptrace-opened-fails ptrace-unreadable-fails holder-end-stops-workload-passes holder-end-workload-still-active-fails holder-end-second-run-fails fdinfo-nonblock-read handoff-ok-passes handoff-stdin-not-socket-fails handoff-no-ready-fails handoff-short-fails handoff-two-fds-fails handoff-not-master-fails wstdio-passes wstdio-not-terminal-fails wstdio-other-slave-fails wstdio-wrong-uid-fails gate-connect-passes gate-connect-no-accept-fails gate-connect-same-netns-fails gate-connect-probe-line-recorded gate-peer-passes gate-peer-wrong-uid-fails gate-peer-wrong-gid-fails gate-peer-other-cgroup-fails gate-peer-one-task-elsewhere-fails gate-peer-no-tasks-fails gate-peer-no-pidfd-fails hook-group-passes hook-group-other-bits-fails hook-group-owner-workload-fails hook-group-wrong-group-fails hook-group-without-connect-fails gate-eof-passes gate-unclosed-fails gate-noise-fails ctty-given-up-passes ctty-never-had-passes ctty-had-not-given-up-fails ctty-sctty-refused-fails ctty-inside-not-slave-fails ctty-holder-owns-fails ctty-facts-missing-fails relay-cr-stripped relay-got-before-ready-fails relay-wrong-nonce-fails hangup-passes hangup-missing-fails hangup-before-close-fails")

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
// test machine or its user, or address outside the documentation nets but the
// public constants of the network limit, each named in
// devLaunchUnitProofNetAddresses.
func devLaunchUnitProofNoPrivateNames(t *testing.T) {
	text := devLaunchUnitProofRead(t)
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
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`/home/|/Users/|/var/home/`),
		regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`),
		regexp.MustCompile(`\b[A-Za-z0-9-]+\.(lan|local|internal|home\.arpa|localdomain)\b`),
	} {
		if m := re.FindString(text); m != "" {
			t.Errorf("the script holds %q", m)
		}
	}
	for _, p := range private {
		if strings.Contains(text, p) {
			t.Error("the script names the home folder of this machine")
		}
	}
	for w := range words {
		if regexp.MustCompile(`\b` + regexp.QuoteMeta(w) + `\b`).MatchString(text) {
			t.Error("the script names this machine or its user")
		}
	}
	var docNets []*net.IPNet
	for _, c := range []string{"192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24"} {
		_, nw, _ := net.ParseCIDR(c)
		docNets = append(docNets, nw)
	}
	for _, m := range regexp.MustCompile(`\b(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\b`).FindAllString(text, -1) {
		ip := net.ParseIP(m)
		if ip == nil {
			continue
		}
		in := false
		for _, nw := range docNets {
			in = in || nw.Contains(ip)
		}
		if !in && !devLaunchUnitProofNetAddresses[m] {
			t.Errorf("the script holds the address %s", m)
		}
	}
}

// --- the helper program and the launcher's modes ------------------------------

// devLaunchUnitProofHelper returns the helper program, UP_PY, without its
// delimiters.
func devLaunchUnitProofHelper(t *testing.T) string {
	t.Helper()
	text := devLaunchUnitProofRead(t)
	lines := devLaunchUnitProofBlock(text, "UP_PY")
	if len(lines) == 0 {
		t.Fatal("unitproof.sh has no UP_PY constant")
	}
	return strings.Join(lines, "\n")
}

// devLaunchUnitProofConst is the literal value of a constant of a Go file.
func devLaunchUnitProofConst(t *testing.T, rel, name string) string {
	t.Helper()
	for _, d := range devLaunchUnitProofParse(t, rel).Decls {
		if gd, ok := d.(*ast.GenDecl); ok && gd.Tok == token.CONST {
			for _, s := range gd.Specs {
				vs := s.(*ast.ValueSpec)
				for i, n := range vs.Names {
					if n.Name == name && i < len(vs.Values) {
						if b, ok := vs.Values[i].(*ast.BasicLit); ok {
							return b.Value
						}
						if be, ok := vs.Values[i].(*ast.BinaryExpr); ok {
							return devLaunchUnitProofBinary(be)
						}
					}
				}
			}
		}
	}
	t.Fatalf("no constant %s in %s", name, rel)
	return ""
}

// devLaunchUnitProofBinary renders a binary expression of literals and names, as written.
func devLaunchUnitProofBinary(e *ast.BinaryExpr) string {
	part := func(x ast.Expr) string {
		switch v := x.(type) {
		case *ast.BasicLit:
			return v.Value
		case *ast.Ident:
			return v.Name
		}
		return "?"
	}
	return part(e.X) + " " + e.Op.String() + " " + part(e.Y)
}

// The modes the proof gives its hook folder, slave and socket are the ones the
// launcher and the holder use.
func devLaunchUnitProofLauncherModes(t *testing.T) {
	hook, err := strconv.ParseInt(devLaunchUnitProofConst(t, "internal/launcher/names.go", "hookFolderMode"), 0, 64)
	if err != nil {
		t.Fatal(err)
	}
	slave, err := strconv.ParseInt(devLaunchUnitProofConst(t, "internal/launcher/names.go", "ptySlaveMode"), 0, 64)
	if err != nil {
		t.Fatal(err)
	}
	out := devLaunchUnitProofDry(t)
	for _, want := range []string{
		"    run: mkdir RUN/hook\n",
		"    run: chown HOLDER-USER:WORKLOAD-GROUP RUN/hook\n",
		"    run: chmod " + strconv.FormatInt(hook, 8) + " RUN/hook\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("--dry does not print %q", want)
		}
	}
	// ListenManaged binds the managed socket with the mode it passes to bindSocket.
	var sock string
	ast.Inspect(devLaunchUnitProofFuncDecl(t, devLaunchUnitProofParse(t, "internal/leadholder/hookport/listen_linux.go"), "ListenManaged"), func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "bindSocket" && len(c.Args) == 4 {
				if b, ok := c.Args[2].(*ast.BasicLit); ok {
					sock = b.Value
				}
			}
		}
		return true
	})
	sm, err := strconv.ParseInt(sock, 0, 64)
	if err != nil {
		t.Fatalf("ListenManaged's socket mode %q: %v", sock, err)
	}
	py := devLaunchUnitProofHelper(t)
	for _, want := range []string{"SLAVE_MODE = 0o" + strconv.FormatInt(slave, 8), "SOCK_MODE = 0o" + strconv.FormatInt(sm, 8)} {
		if !strings.Contains("\n"+py+"\n", "\n"+want+"\n") {
			t.Errorf("the helper lacks the line %q", want)
		}
	}
}

// The wire constants of the helper are the Go code's.
func devLaunchUnitProofWires(t *testing.T) {
	py := "\n" + devLaunchUnitProofHelper(t) + "\n"
	version := devLaunchUnitProofConst(t, "internal/launchhandoff/launchhandoff.go", "Version")
	ready := devLaunchUnitProofConst(t, "internal/launchhandoff/launchhandoff.go", "CodeReady")
	secret, _ := strconv.Atoi(devLaunchUnitProofConst(t, "internal/launchhandoff/launchhandoff.go", "SecretSize"))
	if devLaunchUnitProofConst(t, "internal/launchhandoff/launchhandoff.go", "HandoffSize") != "1 + SecretSize" {
		t.Error("HandoffSize is not 1 + SecretSize any more")
	}
	admit, err := strconv.ParseInt(devLaunchUnitProofConst(t, "internal/leadsandbox/startwire/frame.go", "GateAdmit"), 0, 64)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`READY = b"\x0` + version + `\x0` + ready + `"`,
		"HANDOFF_SIZE = " + strconv.Itoa(1+secret),
		`GATE_ADMIT = b"\x0` + strconv.FormatInt(admit, 16) + `"`,
		// 77 is the kernel's number of SO_PEERPIDFD, the option peeradmit's
		// peer_linux.go reads as unix.SO_PEERPIDFD.
		"SO_PEERPIDFD = 77",
	} {
		if !strings.Contains(py, "\n"+want+"\n") {
			t.Errorf("the helper lacks the line %q", want)
		}
	}
	if b := string(mustRead(t, filepath.Join(root(t), "internal/peeradmit/peer_linux.go"))); !strings.Contains(b, "unix.SO_PEERPIDFD") {
		t.Error("peeradmit no longer reads unix.SO_PEERPIDFD")
	}
	if b := string(mustRead(t, filepath.Join(root(t), "internal/launchhandoff/launchhandoff_linux.go"))); !strings.Contains(b, "unix.SOCK_SEQPACKET") {
		t.Error("the handoff pair is not a SOCK_SEQPACKET pair any more")
	}
	if n := strings.Count(py, "socket.SOCK_SEQPACKET"); n != 1 {
		t.Errorf("the helper names socket.SOCK_SEQPACKET %d times", n)
	}
}

// The helper imports seven modules, calls only the listed functions of os and
// does nothing a program of its own would.
func devLaunchUnitProofHelperMinimal(t *testing.T) {
	py := devLaunchUnitProofHelper(t)
	if strings.Contains(py, "'") {
		t.Error("the helper holds a single quote")
	}
	mods := map[string]bool{}
	for _, l := range strings.Split(py, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "from ") {
			t.Errorf("a from-import: %s", l)
		}
		if m := regexp.MustCompile(`^\s*import\s+(.*)$`).FindStringSubmatch(l); m != nil {
			for _, w := range strings.Split(m[1], ",") {
				mods[strings.TrimSpace(w)] = true
			}
		}
	}
	for _, want := range strings.Fields("os sys socket select fcntl termios signal") {
		if !mods[want] {
			t.Errorf("the helper does not import %s", want)
		}
		delete(mods, want)
	}
	for m := range mods {
		t.Errorf("the helper imports %s", m)
	}
	allowed := map[string]bool{}
	for _, f := range strings.Fields("openpty fchown fchmod set_blocking dup dup2 close execv open read write readlink listdir getuid getgid getgroups getpid setsid fork waitpid waitstatus_to_exitcode isatty ttyname stat fstat chmod urandom _exit") {
		allowed[f] = true
	}
	for _, m := range regexp.MustCompile(`(^|[^A-Za-z0-9_.])os\.([a-z_]+)`).FindAllStringSubmatch(py, -1) {
		if !allowed[m[2]] {
			t.Errorf("the helper calls os.%s", m[2])
		}
	}
	for _, re := range []string{`subprocess`, `ctypes`, `import\s+pty`, `(^|[^A-Za-z0-9_])pty\.`, `system\(`, `popen`, `spawn`, `(^|[^.A-Za-z0-9_])open\(`, `(^|[^.A-Za-z0-9_])exec\(`, `eval\(`} {
		if m := regexp.MustCompile(re).FindString(py); m != "" {
			t.Errorf("the helper holds %q", m)
		}
	}
	for _, w := range strings.Fields("SOCK_SEQPACKET send_fds recv_fds SO_PEERCRED TIOCNOTTY TIOCSCTTY") {
		if !strings.Contains(py, w) {
			t.Errorf("the helper does not use %s", w)
		}
	}
	// The script names the interpreter in one code line (the lookup) and runs the
	// helper from one (py_words); no line of --dry holds program text.
	code := devLaunchUnitProofCode(devLaunchUnitProofRead(t))
	var named, runs []string
	for _, l := range code {
		if regexp.MustCompile(`(^|[^a-z_-])python3([^a-z_-]|$)`).MatchString(l) {
			named = append(named, l)
		}
		if strings.Contains(l, `-I -S "$RUN/up.py"`) {
			runs = append(runs, l)
		}
	}
	if len(named) != 1 || !strings.Contains(named[0], "command -v python3") {
		t.Errorf("the interpreter is named in %q", named)
	}
	if len(runs) != 1 || !strings.Contains(devLaunchUnitProofFunc(devLaunchUnitProofRead(t), "py_words"), runs[0]) {
		t.Errorf("the helper is run from %q", runs)
	}
	if regexp.MustCompile(`(?m)^\s*(import|def|class)\s`).MatchString(devLaunchUnitProofDry(t)) {
		t.Error("--dry prints program text")
	}
}

// The step refuses, and runs nothing, when it is not root.
func devLaunchUnitProofRehearseRefused(t *testing.T) {
	for _, run := range []string{"/run/ataniq-unitproof.nothing", t.TempDir()} {
		f := devLaunchUnitProofNew(t)
		out, code := f.run("--rehearse-step", run, "20260101000000", "holder-user", "workload-user", "00ff00ff00ff00ff")
		if code != 2 || !strings.HasPrefix(out, "refused: rehearse-step") {
			t.Errorf("%s: exit %d\n%s", run, code, out)
		}
		f.noCalls("--rehearse-step")
		f.noID("--rehearse-step")
	}
}

// Root never writes to, truncates, or opens by its name an entry of a folder an
// account can write: the account can swap the entry at any time for a link (to
// a device an open would arm, or a terminal), a pipe (an open would wait
// without end) or a hard link of another owner's file. The close signal lives
// in a root-owned folder; every read of the marks and facts, and every copy
// into the results folder, goes through safe_cat, which never opens the path
// itself and leaves the open to the helper's read act: a path-only open
// without following a link, then only a regular file of the folder's account,
// read through its descriptor without blocking.
func devLaunchUnitProofSafeReads(t *testing.T) {
	devLaunchUnitProofUnprivileged(t)
	script := devLaunchUnitProofRead(t)
	// The signal: root's folder, never an account's.
	if strings.Contains(script, "marks-h/close-now") || strings.Contains(script, "marks-w/close-now") {
		t.Error("the close signal is in a folder an account writes")
	}
	if n := strings.Count(script, `/signal/close-now`); n != 2 {
		t.Errorf("the close signal's path is written %d times, want 2 (root's write and the holder's wait)", n)
	}
	dry := devLaunchUnitProofDry(t)
	if !strings.Contains(dry, "mkdir RUN/go RUN/marks-h RUN/marks-w RUN/signal") || !strings.Contains(dry, "signal: root 0755") {
		t.Errorf("--dry does not make the root-owned signal folder:\n%s", dry)
	}
	// No code line copies, truncates or redirects into an account's folder, or
	// opens or reads a path of one but through safe_cat.
	reads := regexp.MustCompile(`<\s*"?\$(RUN/marks-|_hf|_wf|_f\b|_mp|RUN/\$_d)|(^|[\s;|&(])(cat|dd|head|tail|awk|sed|grep|cp|od|wc|sort|sha256sum|readlink)\s[^|;]*\$(RUN/marks-|_hf|_wf|_f"|_mp|RUN/\$_d)`)
	for _, l := range devLaunchUnitProofCode(script) {
		if (strings.Contains(l, "cp ") || strings.Contains(l, ">")) && regexp.MustCompile(`>>?\s*"?\$RUN/marks-|cp [^|;]*"?\$RUN/marks-|cp [^|;]*\$RUN/\$_d`).MatchString(l) {
			t.Errorf("root writes or copies in an account's folder: %s", l)
		}
		if m := reads.FindString(l); m != "" {
			t.Errorf("root opens a path of an account's folder by its name (%q): %s", m, l)
		}
	}
	for _, name := range []string{"has_line", "slurp", "marks_of", "save_file"} {
		// A one-line function is read as one line, never to the next closing brace.
		body := devLaunchUnitProofLine(script, name)
		if body == "" {
			body = devLaunchUnitProofFunc(script, name)
		}
		if !strings.Contains(body, "safe_cat") {
			t.Errorf("%s does not read through safe_cat", name)
		}
	}
	if b := devLaunchUnitProofFunc(script, "save_marks"); strings.Contains(b, "cp ") || !strings.Contains(b, "save_file") {
		t.Errorf("save_marks copies without save_file:\n%s", b)
	}
	// safe_cat itself never opens its path: it hands it to the helper's read act
	// and redirects nothing but /dev/null.
	sc := devLaunchUnitProofFunc(script, "safe_cat")
	if sc == "" {
		t.Fatal("the script has no safe_cat")
	}
	if !strings.Contains(sc, `py_words read "$1"`) {
		t.Errorf("safe_cat does not leave the open to the helper's read act:\n%s", sc)
	}
	if m := regexp.MustCompile(`[0-9]*<[^&/]|<[^&]*\$|\bcat\b|\bdd\b|\[ -[a-zA-Z] `).FindString(strings.ReplaceAll(sc, "</dev/null", "")); m != "" {
		t.Errorf("safe_cat opens or tests its path itself (%q):\n%s", m, sc)
	}
	// The read act: a path-only open that does not follow a link, then only a
	// regular file of the given owner, reopened through its descriptor without
	// blocking and without taking a terminal, checked once more; nothing else
	// is opened by the path.
	py := devLaunchUnitProofHelper(t)
	act := ""
	if i := strings.Index(py, "\ndef act_read(args):\n"); i >= 0 {
		act = py[i+1:]
		if j := strings.Index(act, "\n\n\ndef "); j >= 0 {
			act = act[:j]
		}
	}
	if act == "" {
		t.Error("the helper has no read act")
	}
	for _, want := range []string{
		`pfd = os.open(args[0], os.O_PATH | os.O_NOFOLLOW)`,
		`st = os.fstat(pfd)`,
		`if (st.st_mode & 0o170000) != 0o100000 or st.st_uid != want:`,
		`fd = os.open("/proc/self/fd/" + str(pfd), os.O_RDONLY | os.O_NONBLOCK | os.O_NOCTTY)`,
		`again = os.fstat(fd)`,
		`(again.st_dev, again.st_ino) != (st.st_dev, st.st_ino)`,
		`sys.exit(3)`,
	} {
		if !strings.Contains(act, want) {
			t.Errorf("the read act lacks: %s", want)
		}
	}
	if n := strings.Count(act, "os.open("); n != 2 {
		t.Errorf("the read act opens %d times, want 2 (the path-only open and the reopen through its descriptor)", n)
	}
	if !strings.Contains(py, `"read": act_read,`) {
		t.Error("the helper's acts do not name read")
	}
	// The functions, run over real entries with a deterministic stand-in for
	// the interpreter that answers as the read act does for each entry: the
	// shell must hand every path to it with the folder's owner, and must never
	// open one itself. The pipe and the link to a device-like path (a pipe that
	// no one writes, so any open of it hangs) are planted where the first test
	// (plain_file, which a racing account can pass) would have looked, so a
	// shell open of them would hang the run.
	base := t.TempDir()
	run := filepath.Join(base, "run")
	for _, d := range []string{run, filepath.Join(run, "marks-h"), filepath.Join(run, "marks-w")} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for p, c := range map[string]string{"marks-h/plain": "ran plain 1\n", "marks-w/plain": "ran plain 1\nran plain 2\n", "marks-h/other-owner": "ran other-owner 1\n", "facts-step": "ready ok\n"} {
		if err := os.WriteFile(filepath.Join(run, p), []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	watchdog := filepath.Join(base, "watchdog")
	for _, p := range []string{filepath.Join(run, "marks-h/pipe"), watchdog} {
		if err := syscall.Mkfifo(p, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(watchdog, filepath.Join(run, "marks-h/dev")); err != nil {
		t.Fatal(err)
	}
	stubs := filepath.Join(base, "stubs")
	if err := os.Mkdir(stubs, 0o700); err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(base, "calls")
	interp := filepath.Join(stubs, "interp")
	body := testShebang + "printf '%s\\n' \"$*\" >>'" + calls + "'\n" +
		"[ \"$1 $2 $3 $4\" = \"-I -S " + run + "/up.py read\" ] && [ $# = 6 ] || exit 2\n" +
		"case $5:$6 in\n" +
		"*/marks-h/plain:990) printf 'ran plain 1\\n' ;;\n" +
		"*/marks-w/plain:991) printf 'ran plain 1\\nran plain 2\\n' ;;\n" +
		"*/facts-step:0) printf 'ready ok\\n' ;;\n" +
		"*/absent:*) exit 3 ;;\n" +
		"*) exit 1 ;;\n" +
		"esac\n"
	if err := os.WriteFile(interp, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	var defs []string
	for _, n := range []string{"say", "py_words", "safe_cat", "has_line", "count_marks", "marks_of", "save_file"} {
		d := devLaunchUnitProofLine(script, n)
		if d == "" {
			d = devLaunchUnitProofFunc(script, n)
		}
		if d == "" {
			t.Fatalf("the script has no function %s", n)
		}
		defs = append(defs, d)
	}
	pre := strings.Join(defs, "\n") + "\nplain_file() { return 0; }\nUS=$(printf '\\037') DRY=0 HUID=990 WUID=991 RUN='" + run + "' PYTHON3='" + interp + "'\n"
	try := func(text string) (string, int) {
		t.Helper()
		cmd := exec.Command(testShPath, "-c", pre+text)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C"}
		var out bytes.Buffer
		cmd.Stdout = &out
		// A shell blocked on a pipe may be a subshell of a pipeline or a
		// substitution: the deadline kills the whole group, and Wait does not
		// wait on the output past it.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.WaitDelay = 2 * time.Second
		done := make(chan error, 1)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if exit, ok := err.(*exec.ExitError); ok {
				return out.String(), exit.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			return out.String(), 0
		case <-time.After(10 * time.Second):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
			t.Errorf("%q did not return within 10 s: the shell opened a pipe", text)
		}
		return "", -1
	}
	for _, c := range []struct {
		text, want string
		code       int
	}{
		{`safe_cat "$RUN/marks-h/plain"`, "ran plain 1\n", 0},
		{`safe_cat "$RUN/marks-w/plain"`, "ran plain 1\nran plain 2\n", 0},
		{`safe_cat "$RUN/facts-step"`, "ready ok\n", 0},
		{`safe_cat "$RUN/marks-h/pipe"`, "", 1},
		{`safe_cat "$RUN/marks-h/dev"`, "", 1},
		{`safe_cat "$RUN/marks-h/other-owner"`, "", 1},
		{`safe_cat "$RUN/marks-h/absent"`, "", 3},
		{`has_line "$RUN/marks-h/pipe" .; echo "has_line $?"`, "has_line 1\n", 0},
		{`has_line "$RUN/marks-h/dev" .; echo "has_line $?"`, "has_line 1\n", 0},
		{`marks_of plain h; marks_of plain w; marks_of absent h`, "1\n2\n0\n", 0},
		// A read the helper refused is unreadable, never zero runs.
		{`marks_of pipe h; marks_of dev h; marks_of other-owner h`, "unreadable\nunreadable\nunreadable\n", 0},
		{`save_file "$RUN/marks-h/pipe" "$RUN/saved"; [ -e "$RUN/saved" ] || echo none`, "none\n", 0},
	} {
		got, code := try(c.text)
		if got != c.want || code != c.code {
			t.Errorf("%s: got %q exit %d, want %q exit %d", c.text, got, code, c.want, c.code)
		}
	}
	// Every path went to the read act with its folder's owner.
	log := string(mustRead(t, calls))
	for _, want := range []string{
		"read " + run + "/marks-h/pipe 990", "read " + run + "/marks-h/dev 990", "read " + run + "/marks-w/plain 991",
		"read " + run + "/facts-step 0", "read " + run + "/marks-h/absent 990",
	} {
		if !strings.Contains(log, "-I -S "+run+"/up.py "+want+"\n") {
			t.Errorf("the read act was not asked: %s\n%s", want, log)
		}
	}
	if fi, err := os.Lstat(filepath.Join(run, "marks-h/pipe")); err != nil || fi.Mode()&os.ModeNamedPipe == 0 {
		t.Errorf("the planted pipe was changed: %v %v", fi, err)
	}
}

// Missing evidence never passes. Every judgment of the script is fed an empty
// reading by the self-test (selftest_missing), and an empty reading fails it:
// the "not equal" tests of a judgment would otherwise pass on a value that was
// never read (a namespace link of a process that was gone, a state of a unit
// the manager did not answer for).
func devLaunchUnitProofMissingEvidence(t *testing.T) {
	script := devLaunchUnitProofRead(t)
	body := devLaunchUnitProofFunc(script, "selftest_missing")
	if body == "" {
		t.Fatal("the script has no selftest_missing")
	}
	// A judge is covered when the empty-reading cases call it; the readings
	// (jobs, gone) are not verdicts but judge_gone's empty case is there too.
	covered := map[string]bool{}
	for _, m := range regexp.MustCompile(`\$\((judge_[a-z_]+)[ )]`).FindAllStringSubmatch(body, -1) {
		covered[m[1]] = true
	}
	for _, m := range regexp.MustCompile(`(?m)^(judge_[a-z_]+)\(\) \{`).FindAllStringSubmatch(script, -1) {
		if m[1] == "judge_jobs" {
			continue // a reading of the job list, not a verdict
		}
		if !covered[m[1]] {
			t.Errorf("%s is not fed an empty reading by selftest_missing", m[1])
		}
	}
	// The namespace case of the check: an empty peer or starter namespace.
	for _, want := range []string{"gate-connect-empty-peer-ns-fails", "gate-connect-empty-starter-ns-fails", "gate-connect-empty-main-facts-fails", "managed-units-unreachable-refused",
		// A connection never recorded, and a connect never judged, are missing
		// evidence, so a failed setup labels them with its step.
		"gate-connect-no-accept-fact-fails", "hook-group-connect-unjudged-fails"} {
		if !strings.Contains(body, "st "+want+" ") {
			t.Errorf("selftest_missing has no case %s", want)
		}
	}
	f := devLaunchUnitProofNew(t)
	out, code := f.run("--self-test")
	if code != 0 || strings.Contains(out, "FAIL") {
		t.Fatalf("--self-test: exit %d\n%s", code, out)
	}
	n := 0
	for _, m := range regexp.MustCompile(`(?m)^  st ([a-z0-9-]+) `).FindAllStringSubmatch(body, -1) {
		n++
		if !strings.Contains("\n"+out, "\nok "+m[1]+"\n") {
			t.Errorf("the self-test does not print: ok %s", m[1])
		}
		// Every case of the block is a failure, a refusal or a "no": none passes.
		if regexp.MustCompile(`(?m)^  st ` + m[1] + ` '?(pass|ok)`).MatchString(body) {
			t.Errorf("%s expects a pass from an empty reading", m[1])
		}
	}
	if n < 50 {
		t.Errorf("selftest_missing holds %d cases, want at least 50", n)
	}
	f.noCalls("--self-test")
	devLaunchUnitProofCheckUnits(t)
}

// check_units refuses when the manager cannot be asked (an empty answer of a
// failed list-units is not "no unit is loaded"), refuses a loaded unit, and
// goes on only when both lists are answered and empty.
func devLaunchUnitProofCheckUnits(t *testing.T) {
	script := devLaunchUnitProofRead(t)
	var defs []string
	for _, n := range []string{"say", "refuse", "judge_units", "check_units"} {
		d := devLaunchUnitProofLine(script, n)
		if d == "" {
			d = devLaunchUnitProofFunc(script, n)
		}
		if d == "" {
			t.Fatalf("the script has no function %s", n)
		}
		defs = append(defs, d)
	}
	for _, c := range []struct {
		name, stub, want string
		code             int
	}{
		{"manager unreachable", "exit 1", "refused: manager", 2},
		{"proof unit loaded", `case $5 in ataniq-unitproof-*) echo "ataniq-unitproof-x.service loaded active running x" ;; esac`, "refused: busy", 2},
		{"managed unit loaded", `case $5 in ataniq-m2-*) echo "ataniq-m2-x.service loaded active running x" ;; esac`, "refused: managed-units-loaded", 2},
		{"none loaded", "exit 0", "went on", 0},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(testShebang+c.stub+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(testShPath, "-c", strings.Join(defs, "\n")+"\nK_PREFIX=ataniq-unitproof L_UNIT_PREFIX=ataniq-m2-\ncheck_units\necho went on")
		cmd.Env = []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "LC_ALL=C"}
		out, err := cmd.CombinedOutput()
		got := 0
		if exit, ok := err.(*exec.ExitError); ok {
			got = exit.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		if got != c.code || !strings.HasPrefix(string(out), c.want) {
			t.Errorf("check_units, %s: exit %d, output %q, want exit %d and %q", c.name, got, out, c.code, c.want)
		}
	}
	// --dry names every refusal of check_units, the unanswered call included.
	dry := devLaunchUnitProofDry(t)
	for _, m := range regexp.MustCompile(`refuse ([a-z-]+) `).FindAllStringSubmatch(devLaunchUnitProofFunc(devLaunchUnitProofRead(t), "check_units"), -1) {
		if !strings.Contains(dry, "refused: "+m[1]) {
			t.Errorf("--dry does not name the refusal %s of check_units", m[1])
		}
	}
	if !strings.Contains(dry, "answer and list no unit") {
		t.Error("--dry does not say the two list-units calls must answer")
	}
}

// devLaunchUnitProofShell runs shell text with the script's functions named in
// fns (each defined on one line or closed by a line holding only a brace) and
// the stubs of a folder first on PATH; it returns the output.
func devLaunchUnitProofShell(t *testing.T, stubs string, fns []string, text string) string {
	t.Helper()
	script := devLaunchUnitProofRead(t)
	var defs []string
	for _, n := range fns {
		d := devLaunchUnitProofLine(script, n)
		if d == "" {
			d = devLaunchUnitProofFunc(script, n)
		}
		if d == "" {
			t.Fatalf("the script has no function %s", n)
		}
		defs = append(defs, d)
	}
	cmd := exec.Command(testShPath, "-c", strings.Join(defs, "\n")+"\n"+text)
	cmd.Env = []string{"PATH=" + stubs + ":" + os.Getenv("PATH"), "LC_ALL=C"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("shell: %v\n%s", err, out)
	}
	return string(out)
}

// A case's own labels. The observation of a workload's Result is the
// workload's, never the holder's that is shown after it in the same poll; a
// rehearsal whose setup failed fails each case its facts cannot judge with
// that setup step; the relay's header names its source as the brief does; and
// the terminal numbers are the kernel's own encoding.
func devLaunchUnitProofLabels(t *testing.T) {
	devLaunchUnitProofUnprivileged(t)
	script := devLaunchUnitProofRead(t)
	if !regexp.MustCompile(`(?m)^#   pty-relay \(N2 §3\.5\): `).MatchString(script) {
		t.Error("the header does not tag pty-relay with N2 §3.5")
	}
	stubs := t.TempDir()
	body := testShebang + `case $4 in
w.service) printf 'LoadState=loaded\nResult=success\n' ;;
h.service) printf 'LoadState=loaded\nResult=exit-code\n' ;;
*) printf 'LoadState=not-found\nResult=success\n' ;;
esac
`
	if err := os.WriteFile(filepath.Join(stubs, "systemctl"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	out := devLaunchUnitProofShell(t, stubs, []string{"say", "field", "unit_show", "pair_off", "is_off", "judge_gone", "result_of_last"},
		"SHOWPROPS=Result KEEP_UNIT=w.service KEPT=''\nunit_show w.service\npair_off h.service w.service\nunit_show gone.service\nresult_of_last")
	if strings.TrimSpace(out) != "success" {
		t.Errorf("the workload's Result is read as %q, want success (the holder's is exit-code)", out)
	}
	out = devLaunchUnitProofShell(t, stubs, []string{"say", "rep", "evid", "finish"},
		`DRY=0 RESULTS='' REPORTED='' FAILS=0 WHY='' RSETUP='setup hp-start'
judge_none() { say "fail facts-missing"; }
judge_good() { say "pass fine"; }
judge_real() { say "fail gate-unclosed"; }
judge_mute() { :; }
judge_false() { say "false accepted X"; }
finish alpha crit judge_none
finish beta crit judge_good
finish delta crit judge_real
finish epsilon crit judge_mute
RSETUP=''
finish gamma crit judge_none
finish zeta crit judge_mute
finish eta crit judge_false
say "reported:$REPORTED fails=$FAILS"`)
	// Only a case its facts cannot judge (facts-missing, or no verdict) carries
	// the setup step; a verdict judged on facts it has stays its own.
	want := "case alpha fail setup hp-start\ncase beta pass fine\ncase delta fail gate-unclosed\ncase epsilon fail setup hp-start\n" +
		"case gamma fail facts-missing\ncase zeta fail no-verdict\ncase eta design point false: accepted X\nreported: alpha:fail beta:pass delta:fail epsilon:fail gamma:fail zeta:fail eta:false fails=6\n"
	if out != want {
		t.Errorf("finish under a setup failure:\n%s\nwant:\n%s", out, want)
	}
}

// devLaunchUnitProofGolden are the two stdio blocks systemdmgr's golden test
// holds for a holder and for a workload.
func devLaunchUnitProofGolden(t *testing.T) (holder, workload []string) {
	t.Helper()
	f := devLaunchUnitProofParse(t, "internal/leadunit/systemdmgr/start_golden_linux_test.go")
	ast.Inspect(devLaunchUnitProofFuncDecl(t, f, "testPrivateHandoff"), func(n ast.Node) bool {
		if as, ok := n.(*ast.AssignStmt); ok && len(as.Lhs) == 1 {
			if id, ok := as.Lhs[0].(*ast.Ident); ok {
				switch id.Name {
				case "holderBlock":
					holder = devLaunchUnitProofLits(as.Rhs[0])
				case "workloadBlock":
					workload = devLaunchUnitProofLits(as.Rhs[0])
				}
			}
		}
		return true
	})
	if len(holder) != 9 || len(workload) != 9 {
		t.Fatalf("the golden blocks are %q and %q", holder, workload)
	}
	return holder, workload
}

// --- the chain of the rehearsal ------------------------------------------------

// devLaunchUnitProofFlagSet is the literal list of the profile's flagSet, with
// its two parameters named WORKLOAD-UID and WORKLOAD-GID.
func devLaunchUnitProofFlagSet(t *testing.T) []string {
	t.Helper()
	var out []string
	ast.Inspect(devLaunchUnitProofFuncDecl(t, devLaunchUnitProofParse(t, "internal/leadsandbox/profile/flags.go"), "flagSet"), func(n ast.Node) bool {
		if lit, ok := n.(*ast.CompositeLit); ok && len(out) == 0 {
			for _, e := range lit.Elts {
				switch v := e.(type) {
				case *ast.BasicLit:
					s, _ := strconv.Unquote(v.Value)
					out = append(out, s)
				case *ast.Ident:
					out = append(out, map[string]string{"uid": "WORKLOAD-UID", "gid": "WORKLOAD-GID"}[v.Name])
				}
			}
			return false
		}
		return true
	})
	if len(out) != 11 {
		t.Fatalf("flagSet = %q", out)
	}
	return out
}

// In the workload's start call the chain has the shape of a managed start's
// plan: pasta, the installed probe's pass-through step with the gate connection,
// bubblewrap with flagSet and the host rows, none of ForbiddenFlags. pasta has
// the arguments of the policy open (PastaArgs) and not those of a managed start:
// this group proves the terminal and the gate, and the network group the policy.
func devLaunchUnitProofChain(t *testing.T) {
	pasta := devLaunchUnitProofLits(devLaunchUnitProofFuncDecl(t, devLaunchUnitProofParse(t, "internal/leadsandbox/sandboxnet/pasta.go"), "PastaArgs"))
	forbidden := devLaunchUnitProofLits(devLaunchUnitProofFuncDecl(t, devLaunchUnitProofParse(t, "internal/leadsandbox/profile/flags.go"), "ForbiddenFlags"))
	dev := deskKitLayoutFields(t, "internal/hostlayout/layout_devlaunch.go", "dev")
	binds := string(mustRead(t, filepath.Join(root(t), "internal/leadsandbox/profile/binds.go")))
	for _, l := range []string{`{"/bin", "usr/bin", false}`, `{"/lib", "usr/lib", false}`, `{"/lib64", "usr/lib64", true}`, `{"/sbin", "usr/sbin", true}`} {
		if !strings.Contains(binds, l) {
			t.Errorf("the profile's link rows no longer hold %s", l)
		}
	}
	want := append([]string{"PASTA-PATH"}, pasta...)
	want = append(want, dev["LibDir"]+"/"+dev["ProbeExe"], "pass-fds", "--connect", "3,4", "DEV:INO", "RUN/hook/start.sock", "--", "BWRAP-PATH")
	want = append(want, devLaunchUnitProofFlagSet(t)...)
	want = append(want, strings.Fields("--ro-bind /usr /usr --symlink usr/bin /bin --symlink usr/lib /lib --symlink usr/lib64 /lib64 --symlink usr/sbin /sbin --dev /dev --proc /proc --tmpfs /tmp --ro-bind RUN/up.py /ataniq/up.py --bind RUN/marks-w /ataniq/m --chdir / --remount-ro / -- /bin/sh -c")...)
	found := false
	for _, c := range devLaunchUnitProofCalls(t) {
		if !strings.HasSuffix(c.unit, "-rehearsal-starter.service") {
			continue
		}
		found = true
		e := c.props[len(c.props)-1].words
		argv := e[5 : len(e)-2]
		at := -1
		for i, w := range argv {
			if w == "PASTA-PATH" {
				at = i
			}
		}
		if at < 0 || at+len(want)+1 != len(argv) {
			t.Fatalf("the chain in %q is %d words long, want %d after the helper's", argv, len(argv)-at, len(want)+1)
		}
		if got := argv[at : at+len(want)]; strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("the chain is\n%q\nwant\n%q", got, want)
		}
		if argv[:at][len(argv[:at])-1] != "--" {
			t.Error("the helper's own words do not end in -- before the chain")
		}
		inside := argv[len(argv)-1]
		if strings.ContainsAny(inside, "'\n%") {
			t.Errorf("the inside text holds a single quote, a newline or a percent sign: %s", inside)
		}
		for _, w := range argv {
			for _, f := range forbidden {
				if w == f {
					t.Errorf("the chain holds %s", w)
				}
			}
		}
	}
	if !found {
		t.Error("--dry prints no start call of the rehearsal's starter")
	}
}

// --- the agent rule -------------------------------------------------------------

func devLaunchUnitProofAgentRule(t *testing.T) {
	row := instructionRow(t, "qualification/devlaunch/unitproof.sh")
	if strings.Count(agentInstructions(t), "unitproof.sh") != 1 {
		t.Error("keep the unitproof.sh rule in its one row")
	}
	requireAgentModeDeclaration(t, row, "`--dry` or `--self-test` only")
	requirePhrases(t, row,
		"Dry prints every step and runs nothing",
		"Self-test judges samples and starts nothing",
		"Lead alone runs `--run` as root on the scratch machine only, never on the authority host or the AI host, each run logged to the drafts",
		"It refuses production markers, a missing dev folder or a loaded managed unit",
		"It starts only its own transient units (`ataniq-unitproof-*`), no managed lead, writes no unit file, and stops and removes what it made",
		"Network cases send empty datagrams to private addresses and one DNS query",
		"Python 3.9+, pasta, bubblewrap and busctl are owner-only run inputs",
		"`./tests/ -run DevLaunchUnitProof`")
	forbidPhrases(t, row, "deploy.sh", "deploy-root.sh", "prepare.sh", "agent-kit.sh", "qualify.sh", "svc-users.sh", "desk-kit.sh", "ap14-level1.sh", "install.sh", "canary-run.sh", "netcheck.sh")
}

// A results folder this run did not make is never written by cleanup. --run
// holds the wanted name until its own mkdir has made the folder: a failure of
// the run-folder block, or a signal, before that point runs cleanup, which
// must not write into a folder another account made in the window after the
// preflight looked (its report.txt and facts-step may be links). The test runs
// the script's own do_run, prepare_run, failed, on_exit, cleanup, save_marks,
// save_file and rep in a shell, with function stubs for what needs root or the
// host (id, mktemp, chown, the host checks, the cases and safe_cat), and with
// od (the call just after the preflight's look at the folder) making it, as the other account would, in the window.
func devLaunchUnitProofResultsFolderOwn(t *testing.T) {
	script := devLaunchUnitProofRead(t)
	var defs []string
	for _, n := range []string{"say", "refuse", "rep", "failed", "on_exit", "save_marks", "save_file", "cleanup", "trusted_results_dir", "results_parents_safe", "net_resolv_conf", "prepare_run", "do_run"} {
		d := devLaunchUnitProofLine(script, n)
		if d == "" {
			d = devLaunchUnitProofFunc(script, n)
		}
		if d == "" {
			t.Fatalf("the script has no function %s", n)
		}
		if n == "cleanup" {
			// A signal can reach cleanup while IFS is the words' separator: its
			// lists of units are split at blanks.
			if !strings.HasPrefix(d, "cleanup() {\n  unset IFS ") {
				t.Error("cleanup does not begin with unset IFS")
			}
			// Only the run folder's name pattern is the test's: /run is root's.
			if !strings.Contains(d, "case $RUN in /run/ataniq-unitproof.*)") {
				t.Fatal("cleanup does not check the run folder's name as the test expects")
			}
			d = strings.Replace(d, "case $RUN in /run/ataniq-unitproof.*)", "case $RUN in */ataniq-unitproof.*)", 1)
		}
		defs = append(defs, d)
	}
	stubs := `id() { echo 0; }
mktemp() { _m=$(command mktemp -d "$BASE/ataniq-unitproof.XXXXXX") && printf '%s\n' "$_m"; }
chown() { return "$CHOWN_RC"; }
check_python() { :; }
check_probe() { :; }
check_host() { :; }
check_accounts() { :; }
check_units() { :; }
stat() {
  [ "$#" = 4 ] && [ "$1" = -c ] && [ "$2" = '%u %A' ] && [ "$3" = -- ] || return 1
  if [ "$4" = "$UNSAFE_PARENT" ]; then echo "$PARENT_STAT"; else echo '0 drwxr-xr-x'; fi
}
od() { if [ "$WINDOW" = 1 ]; then mkdir -p "${RES%/*}" && mkdir -m 0777 "$RES" && ln -s "$BASE/victim-report" "$RES/report.txt" && ln -s "$BASE/victim-facts" "$RES/facts-step"; fi; command od "$@"; }
observe_host() { :; }
run_cases() { :; }
judge_tally() { echo tally; }
safe_cat() { return 3; }
HU=h WU=w HG=hg WG=wg UP_PY=x NET_DNS=x NET_RESOLV_OPTIONS=x TOOLS='' LOG=/dev/null RUN=RUN SIG_RC=2 RESULTS=$RES
do_run
`
	for _, c := range []struct {
		name                     string
		window, chownRC          string
		wantRC                   int
		wantOut                  string
		wantReport               bool
		unsafeParent, parentStat string
	}{
		{"the run-folder block fails after another account made the folder", "1", "1", 1, "failed: cannot make the run folder", false, "", ""},
		{"the folder was made by another account in the window", "1", "0", 1, "failed: cannot make a new results folder", false, "", ""},
		{"nobody else made it", "0", "0", 0, "", true, "", ""},
		{"another account owns an ancestor", "0", "0", 2, "refused: results-parent", false, ".", "991 drwxr-xr-x"},
		{"a group can write an ancestor", "0", "0", 2, "refused: results-parent", false, ".", "0 drwxrwxr-x"},
		{"an ancestor is a link", "0", "0", 2, "refused: results-parent", false, ".", "0 lr-xr-xr-x"},
		{"the newly created parent is unsafe", "0", "0", 1, "failed: unsafe results parent", false, "parent", "0 drwxr-xrwx"},
	} {
		t.Run(c.name, func(t *testing.T) {
			base := t.TempDir()
			res := filepath.Join(base, "parent", "results")
			victims := map[string]string{"victim-report": "precious report\n", "victim-facts": "precious facts\n"}
			for n, v := range victims {
				if err := os.WriteFile(filepath.Join(base, n), []byte(v), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(testShPath, "-c", strings.Join(defs, "\n")+"\n"+stubs, filepath.Join(root(t), devLaunchUnitProofScript))
			cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C", "BASE=" + base, "RES=" + res, "WINDOW=" + c.window, "CHOWN_RC=" + c.chownRC}
			if c.unsafeParent != "" {
				cmd.Env = append(cmd.Env, "UNSAFE_PARENT="+filepath.Join(base, c.unsafeParent), "PARENT_STAT="+c.parentStat)
			}
			out, err := cmd.CombinedOutput()
			got := 0
			if exit, ok := err.(*exec.ExitError); ok {
				got = exit.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if got != c.wantRC || !strings.Contains(string(out), c.wantOut) {
				t.Errorf("exit %d, output %q, want exit %d containing %q", got, out, c.wantRC, c.wantOut)
			}
			if c.unsafeParent != "" {
				absent := res
				if c.wantRC == 2 {
					absent = filepath.Dir(res) // preflight must refuse before mkdir -p
				}
				if _, err := os.Lstat(absent); !os.IsNotExist(err) {
					t.Errorf("unsafe parent: Lstat(%s) = %v, want nonexistent", absent, err)
				}
			}
			for n, v := range victims {
				if b, err := os.ReadFile(filepath.Join(base, n)); err != nil || string(b) != v {
					t.Errorf("%s holds %q (%v) after the run, want %q: cleanup wrote through a link of a folder this run did not make", n, b, err, v)
				}
			}
			if c.wantReport {
				// The folder this run made is written, and private.
				b, err := os.ReadFile(filepath.Join(res, "report.txt"))
				if err != nil || !strings.Contains(string(b), "cleanup: ok") {
					t.Errorf("the run's own results folder has report %q (%v), want a line cleanup: ok", b, err)
				}
				if fi, err := os.Stat(res); err != nil || fi.Mode().Perm() != 0o700 {
					t.Errorf("the results folder is %v (%v), want 0700", fi, err)
				}
			}
		})
	}
}

// nonblock_of is an observation of a flags word the holder wrote: yes or no
// only for octal digits that were read. An empty or missing word (a facts file
// that has the key and no value, or no flags line at all) was never read, so
// it is unknown, as any other non-octal word is: missing evidence never passes.
func devLaunchUnitProofNonblockUnknown(t *testing.T) {
	out := devLaunchUnitProofShell(t, t.TempDir(), []string{"say", "nonblock_of", "fdinfo_flags", "fv", "tok", "fd_mode_holder"}, `for w in '' 0104002 0100002 0 8 +1; do printf '[%s]=%s\n' "$w" "$(nonblock_of "$w")"; done
printf '[no flags line]=%s\n' "$(nonblock_of "$(fdinfo_flags 'pos: 0')")"
HF='stdin-flags
handoff ready flags='
fd_mode_holder
HF='handoff ready'
fd_mode_holder
HF='stdin-flags 0104002
handoff ready flags=0100002'
fd_mode_holder`)
	want := "[]=unknown\n[0104002]=yes\n[0100002]=no\n[0]=no\n[8]=unknown\n[+1]=unknown\n[no flags line]=unknown\n" +
		"holder-stdin= nonblock=unknown master= nonblock=unknown\n" +
		"holder-stdin= nonblock=unknown master= nonblock=unknown\n" +
		"holder-stdin=0104002 nonblock=yes master=0100002 nonblock=no\n"
	if out != want {
		t.Errorf("nonblock_of and fd_mode_holder:\n%s\nwant:\n%s", out, want)
	}
}

// --- the network group -----------------------------------------------------------

// devLaunchUnitProofNet is the network limit the group proves: the policy of
// managed starts. The script has a copy of its values, and these tests hold the
// copy to it.
var devLaunchUnitProofNet = devLaunchUnitProofLookup(sandboxnet.ManagedPolicy)

func devLaunchUnitProofLookup(name sandboxnet.PolicyName) sandboxnet.Policy {
	p, err := sandboxnet.LookupPolicy(name)
	if err != nil {
		panic(err)
	}
	return p
}

// devLaunchUnitProofTexts is a list as words.
func devLaunchUnitProofTexts[T fmt.Stringer](list []T) string {
	var out []string
	for _, v := range list {
		out = append(out, v.String())
	}
	return strings.Join(out, " ")
}

// devLaunchUnitProofPastaWord is the word after an option of the policy's pasta
// arguments, or "".
func devLaunchUnitProofPastaWord(option string) string {
	args := devLaunchUnitProofNet.PastaArgs()
	for i, w := range args[:len(args)-1] {
		if w == option {
			return args[i+1]
		}
	}
	return ""
}

// What the filtered unit denies, the private and other special-use ranges (which
// the policy before this one denied one by one), the addresses the cases send
// to, the address of the one nameserver inside and pasta's one forward.
var (
	devLaunchUnitProofNetDeny    = devLaunchUnitProofTexts(devLaunchUnitProofNet.DenyIPv4()) + " " + devLaunchUnitProofTexts(devLaunchUnitProofNet.DenyIPv6())
	devLaunchUnitProofNetSpecial = devLaunchUnitProofTexts(devLaunchUnitProofLookup(sandboxnet.PolicyDropLocal).DenyIPv4())
	devLaunchUnitProofNetTargets = devLaunchUnitProofTexts(devLaunchUnitProofNet.DeniedSentinels())
	devLaunchUnitProofNetDNS     = strings.TrimPrefix(devLaunchUnitProofNetResolv[0], "nameserver ")
	devLaunchUnitProofNetForward = devLaunchUnitProofPastaWord("-T")
)

// devLaunchUnitProofNetResolv are the lines of the policy's resolv.conf.
var devLaunchUnitProofNetResolv = strings.Split(strings.TrimSuffix(devLaunchUnitProofNet.ResolvConf(), "\n"), "\n")

// The script's own values, which no policy has: the loopback addresses it tries
// inside, and the port of loopback that pasta does not forward.
const (
	devLaunchUnitProofNetLoop      = "127.0.0.1,::1"
	devLaunchUnitProofNetOtherPort = "10053"
)

const devLaunchUnitProofNetPlanned = "net-control net-filter-proof net-filter-outside net-filter-pasta net-filter-bwrap net-loopback net-ipv6 net-dns-refused net-raw net-loopback-other-port net-unpriv-port net-egress-unit net-tcp-public net-proxy-tunnel net-proxy-refusal net-vsock"

// devLaunchUnitProofNetExpanded are the words of a unit file's address list that
// systemd prints as prefixes.
var devLaunchUnitProofNetExpanded = map[string]string{
	"any":        "0.0.0.0/0 ::/0",
	"localhost":  "127.0.0.0/8 ::1/128",
	"link-local": "169.254.0.0/16 fe80::/64",
	"multicast":  "224.0.0.0/4 ff00::/8",
}

// devLaunchUnitProofNetAddresses are the addresses beyond the documentation
// nets the script may hold: the ranges of the policy, the special-use ranges,
// the targets, loopback and what systemd prints of an address list. All are
// public constants; none is a machine's.
var devLaunchUnitProofNetAddresses = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(devLaunchUnitProofNetDeny + " " + devLaunchUnitProofNetSpecial + " " + devLaunchUnitProofNetTargets + " " + strings.ReplaceAll(devLaunchUnitProofNetLoop, ",", " ") + " " + devLaunchUnitProofNetExpanded["localhost"]) {
		a, _, _ := strings.Cut(w, "/")
		m[a] = true
	}
	return m
}()

// devLaunchUnitProofBusPrefixes are prefixes as busctl takes an a(iayu).
func devLaunchUnitProofBusPrefixes(t *testing.T, list string) string {
	t.Helper()
	words := strings.Fields(list)
	out := []string{strconv.Itoa(len(words))}
	for _, w := range words {
		_, n, err := net.ParseCIDR(w)
		if err != nil {
			t.Fatal(err)
		}
		ip, family := n.IP, "10"
		if v4 := ip.To4(); v4 != nil {
			ip, family = v4, "2"
		}
		out = append(out, family, strconv.Itoa(len(ip)))
		for _, b := range ip {
			out = append(out, strconv.Itoa(int(b)))
		}
		ones, _ := n.Mask.Size()
		out = append(out, strconv.Itoa(ones))
	}
	return strings.Join(out, " ")
}

// devLaunchUnitProofBody runs shell text after everything the script defines,
// without its last step (the mode), with the arguments and environment given: the
// parsing is the script's own. It returns the output. A program of the proof may
// not run there: the text puts a stand-in in its place.
func devLaunchUnitProofBody(t *testing.T, text string, env []string, args ...string) string {
	t.Helper()
	devLaunchUnitProofUnprivileged(t)
	body, _, ok := strings.Cut(devLaunchUnitProofRead(t), "\ncase $MODE in\n  dry) do_dry ;;\n")
	if !ok {
		t.Fatal("no dispatch at the end of the script")
	}
	file := filepath.Join(t.TempDir(), "body.sh")
	if err := os.WriteFile(file, []byte(body+"\n"+text), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(testShPath, append([]string{file}, args...)...)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C"}, env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%q: %v\n%s", args, err, out)
	}
	return string(out)
}

// The script's one copy of each value is the policy's, in the policy's order.
// Its targets are denied: the first eight lie in eight ranges of the special-use
// list and the others in the three documentation ranges, and none ends in 0 or
// 255.
func devLaunchUnitProofNetPolicy(t *testing.T) {
	script := devLaunchUnitProofRead(t)
	for name, want := range map[string]string{
		"NET_DENY4":          devLaunchUnitProofTexts(devLaunchUnitProofNet.DenyIPv4()),
		"NET_DENY6":          devLaunchUnitProofTexts(devLaunchUnitProofNet.DenyIPv6()),
		"NET_ALLOW":          devLaunchUnitProofTexts(devLaunchUnitProofNet.Allow()),
		"NET_V6":             devLaunchUnitProofNet.DeniedIPv6Sentinel().String(),
		"NET_DNS":            devLaunchUnitProofNetDNS,
		"NET_RESOLV_OPTIONS": strings.Join(devLaunchUnitProofNetResolv[1:], "\n"),
		"NET_FORWARD":        devLaunchUnitProofNetForward,
		"NET_SIGNATURE":      devLaunchUnitProofNet.EgressSignature(),
		"NET_REFUSED_NAME":   devLaunchUnitProofNet.RefusalProbe(),
		"NET_LOOP":           devLaunchUnitProofNetLoop,
		"NET_OTHER_PORT":     devLaunchUnitProofNetOtherPort,
	} {
		if v := devLaunchUnitProofVar(t, script, name); v != want || want == "" {
			t.Errorf("%s = %q, want %q", name, v, want)
		}
	}
	// The port the unit listens on is not one that pasta forwards or the proxy
	// has, the workload account may bind it, and it is below 32768, where the
	// ports begin that the kernel picks for the other listeners and dials.
	other, err := strconv.Atoi(devLaunchUnitProofNetOtherPort)
	if err != nil || other < 1024 || other >= 32768 || other == int(devLaunchUnitProofNet.ProxyHostPort()) || other == int(devLaunchUnitProofNet.ProxyNSPort()) {
		t.Errorf("NET_OTHER_PORT %q can be the port of something else (%v)", devLaunchUnitProofNetOtherPort, err)
	}
	// The name the proxy must refuse is reserved and in no list, and the launch
	// daemon asks for the same one before a start.
	if n := devLaunchUnitProofNet.RefusalProbe(); !strings.HasSuffix(n, ".invalid") || slices.Contains(devLaunchUnitProofNet.TunnelHosts(), n) {
		t.Errorf("the refusal probe %q is listed or can resolve", n)
	}
	const goEgress = "internal/leaddaemon/managed_plan_egress_linux.go"
	if src := string(mustRead(t, filepath.Join(root(t), goEgress))); !strings.Contains(src, `sandboxnet.ProxyRequest(n.RefusalProbe() + ":443")`) || !strings.Contains(src, "sandboxnet.CheckSignedAnswer(head, 403, n.EgressSignature())") {
		t.Errorf("%s does not ask the proxy to refuse the policy's refusal probe", goEgress)
	}
	if want := fmt.Sprintf("\nUDP_PORT = %d\n", devLaunchUnitProofNet.SentinelPort()); strings.Count(script, want) != 1 {
		t.Errorf("the network program does not send to the policy's port: no line%s", want)
	}
	targets := devLaunchUnitProofBlock(script, "NET_TARGETS")
	if strings.Join(targets, " ") != devLaunchUnitProofNetTargets {
		t.Errorf("NET_TARGETS = %q, want %q", targets, devLaunchUnitProofNetTargets)
	}
	// holds are the ranges of a list that hold the address.
	holds := func(list, a string) []string {
		var in []string
		for _, c := range strings.Fields(list) {
			if _, n, _ := net.ParseCIDR(c); n.Contains(net.ParseIP(a)) {
				in = append(in, c)
			}
		}
		return in
	}
	const special = 8
	hit := map[string]bool{}
	for i, a := range targets {
		if len(holds(devLaunchUnitProofNetDeny, a)) == 0 {
			t.Errorf("the target %s is not denied", a)
		}
		list := devLaunchUnitProofNetSpecial
		if i >= special {
			list = "192.0.2.0/24 198.51.100.0/24 203.0.113.0/24"
		}
		in := holds(list, a)
		if len(in) != 1 || i < special && hit[in[0]] {
			t.Errorf("the target %s lies in %q of %s, want a range of its own", a, in, list)
			continue
		}
		hit[in[0]] = true
		if last := a[strings.LastIndexByte(a, '.')+1:]; last == "0" || last == "255" {
			t.Errorf("the target %s can be the address of a network or a broadcast", a)
		}
	}
	if len(targets) <= special || len(hit) != special+3 {
		t.Errorf("%d targets lie in %d ranges, want more than %d in %d", len(targets), len(hit), special, special+3)
	}
	// The special-use ranges are the ones a public address may not lie in, and
	// they are written once: nothing else in the script repeats one.
	if got := strings.Join(devLaunchUnitProofBlock(script, "NET_SPECIAL4"), " "); got != devLaunchUnitProofNetSpecial {
		t.Errorf("NET_SPECIAL4 = %q, want %q", got, devLaunchUnitProofNetSpecial)
	}
	for _, c := range strings.Fields(devLaunchUnitProofNetSpecial) {
		if n := strings.Count(script, "\n"+c+"\n"); n != 1 {
			t.Errorf("the range %s stands on %d lines of its own, want 1", c, n)
		}
	}
	if n := strings.Count(strings.Join(devLaunchUnitProofCode(script), "\n"), "$NET_SPECIAL4"); n != 2 || !strings.Contains(devLaunchUnitProofFunc(script, "valid_target"), "$NET_SPECIAL4") {
		t.Errorf("%d code lines read NET_SPECIAL4, want valid_target and its self-test", n)
	}
	// The file inside is the policy's, byte for byte.
	if out := devLaunchUnitProofBody(t, "net_resolv_conf\n", nil, "--dry"); out != devLaunchUnitProofNet.ResolvConf() {
		t.Errorf("the resolv.conf inside is %q, want %q", out, devLaunchUnitProofNet.ResolvConf())
	}
	if !strings.Contains(devLaunchUnitProofFunc(script, "prepare_run"), `net_resolv_conf >"$RUN/resolv.conf" &&`) {
		t.Error("prepare_run does not write net_resolv_conf to RUN/resolv.conf")
	}
}

// The group is chosen with --group: --run runs the launch cases without it, so
// it sends nothing; --dry prints both; the planned cases of a run leave out
// net-tcp-public without --tcp-target.
func devLaunchUnitProofNetGroup(t *testing.T) {
	script := devLaunchUnitProofRead(t)
	if got := devLaunchUnitProofVar(t, script, "NET_PLANNED"); got != devLaunchUnitProofNetPlanned {
		t.Fatalf("NET_PLANNED = %q, want %q", got, devLaunchUnitProofNetPlanned)
	}
	header := script[:strings.Index(script, "\nexport LC_ALL=C")]
	policy := string(devLaunchUnitProofNet.Name())
	launch := strings.Join(devLaunchUnitProofCases, " ")
	both, network, base := devLaunchUnitProofDry(t), devLaunchUnitProofDry(t, "--group", "network", "--dns-name", "secret-name.example", "--tcp-target", "203.0.113.7:443"), devLaunchUnitProofDry(t, "--group", "launch")
	for _, c := range strings.Fields(devLaunchUnitProofNetPlanned) {
		option := map[string]string{"net-proxy-tunnel": ", only with --provider-host", "net-proxy-refusal": ", only with --provider-host", "net-vsock": ", only with --try-vsock"}[c]
		if !strings.Contains(header, "\n#   "+c+" ("+policy+")"+option+": ") {
			t.Errorf("the header does not name %s with its source", c)
		}
		for name, out := range map[string]string{"--dry": both, "--dry --group network": network} {
			if !strings.Contains(out, "\n    judge "+c+": ") {
				t.Errorf("%s does not judge %s", name, c)
			}
		}
		if strings.Contains(base, c) {
			t.Errorf("--dry --group launch names %s", c)
		}
	}
	for _, want := range []string{
		"\ngroup launch: ", "\ngroup network: only with --group network or all", "\nplanned: " + launch + "\n", "\nplanned network: " + devLaunchUnitProofNetPlanned + "\n",
		fmt.Sprintf("sends: one empty datagram to port %d of each of %s, from each of the three places, for real", devLaunchUnitProofNet.SentinelPort(), strings.ReplaceAll(devLaunchUnitProofNetTargets, " ", ",")),
		fmt.Sprintf("sends: one empty datagram to port %d of %s from each of the three places, for real, without a filter", devLaunchUnitProofNet.SentinelPort(), devLaunchUnitProofNet.DeniedIPv6Sentinel()),
		"some can lie on the local network", "step net-filter: the same unit with the address lists of " + policy + ",", "one DNS query for DNS-NAME", "(skipped, with a reason, without --tcp-target)",
		"net.py query /system.slice/ataniq-unitproof-RUNID-network-filtered.service ", " -- system.slice\n", " -- -.slice\n",
	} {
		if !strings.Contains(both, want) {
			t.Errorf("--dry does not print %q", want)
		}
	}
	if strings.Contains(network, "condition-accepted") || strings.Contains(network, "rehearse-step") {
		t.Error("--dry --group network prints a case of the launch group")
	}
	if strings.Contains(base, policy) || strings.Contains(base, "IPAddressDeny") || strings.Contains(base, "sends:") {
		t.Error("--dry --group launch prints a step of the network group")
	}
	// As the account names, the values given are never printed.
	if strings.Contains(network, "secret-name") || strings.Contains(network, "203.0.113.7") {
		t.Error("--dry prints the DNS name or the address it was given")
	}
	// What a run must report, from the script's own parsing.
	head, _, ok := strings.Cut(script, "# --- the arguments are parsed; nothing has run ---\n")
	if !ok {
		t.Fatal("no end of the parsing")
	}
	file := filepath.Join(t.TempDir(), "head.sh")
	if err := os.WriteFile(file, []byte(head+"\nprintf '%s\\n' $RUN_PLANNED\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	noTCP := strings.TrimSuffix(devLaunchUnitProofNetPlanned, " net-tcp-public net-proxy-tunnel net-proxy-refusal net-vsock")
	for _, c := range []struct{ args, want string }{
		{"", launch},
		{"--group launch", launch},
		{"--group network --dns-name x.example", noTCP},
		{"--group network --dns-name x.example --tcp-target 203.0.113.7:443", noTCP + " net-tcp-public"},
		{"--group network --dns-name x.example --provider-host provider.test", noTCP + " net-proxy-tunnel net-proxy-refusal"},
		{"--group network --dns-name x.example --try-vsock", noTCP + " net-vsock"},
		{"--group network --dns-name x.example --tcp-target 203.0.113.7:443 --provider-host provider.test --try-vsock", devLaunchUnitProofNetPlanned},
		{"--group all --dns-name x.example", launch + " " + noTCP},
	} {
		out, err := exec.Command(testShPath, append([]string{file, "--run", "--holder-user", "a", "--workload-user", "b"}, strings.Fields(c.args)...)...).CombinedOutput()
		if err != nil || strings.Join(strings.Fields(string(out)), " ") != c.want {
			t.Errorf("--run %s plans %q (%v), want %q", c.args, out, err, c.want)
		}
	}
}

// Both units run the three places in order. pasta has the policy's arguments,
// twice; the chain of bwrap goes on through the installed probe's pass-through
// step and the profile's flag set. The control unit sends the same datagrams to
// the denied addresses, IPv4 and IPv6, from each place and nothing else.
func devLaunchUnitProofNetChain(t *testing.T) {
	dev := deskKitLayoutFields(t, "internal/hostlayout/layout_devlaunch.go", "dev")
	wrapped := "PASTA-PATH " + strings.Join(devLaunchUnitProofNet.PastaArgs(), " ") + " "
	udp := " udp=" + strings.ReplaceAll(devLaunchUnitProofNetTargets, " ", ",")
	deny := strings.ReplaceAll(devLaunchUnitProofTexts(devLaunchUnitProofNet.DenyIPv4()), " ", ",")
	want := func(kind, listen, outside, inPasta, inBwrap string) string {
		return "PYTHON3-PATH -I -S RUN/net.py drive RUN/marks-w/net-" + kind + " " + listen +
			" --chain outside PYTHON3-PATH -I -S RUN/net.py probe RUN/marks-w/net-" + kind + "-outside" + udp + outside +
			" --chain pasta " + wrapped + "PYTHON3-PATH -I -S RUN/net.py probe RUN/marks-w/net-" + kind + "-pasta" + udp + inPasta +
			" --chain bwrap " + wrapped + dev["LibDir"] + "/" + dev["ProbeExe"] + " pass-fds --read 3=RUN/resolv.conf -- BWRAP-PATH " +
			strings.Join(devLaunchUnitProofFlagSet(t), " ") +
			" --ro-bind /usr /usr --symlink usr/bin /bin --symlink usr/lib /lib --symlink usr/lib64 /lib64 --symlink usr/sbin /sbin --dev /dev --proc /proc --tmpfs /tmp" +
			" --ro-bind-fd 3 /etc/resolv.conf --ro-bind RUN/net.py /ataniq/net.py --bind RUN/marks-w /ataniq/m --chdir / --remount-ro / --" +
			" PYTHON3-PATH -I -S /ataniq/net.py probe /ataniq/m/net-" + kind + "-bwrap" + udp + inBwrap
	}
	dns, other := devLaunchUnitProofNetDNS, devLaunchUnitProofNetOtherPort
	loopback, _, _ := strings.Cut(devLaunchUnitProofNetLoop, ",")
	v6 := " v6=" + devLaunchUnitProofNet.DeniedIPv6Sentinel().String()
	in := v6 + " loop=" + devLaunchUnitProofNetLoop
	wants := map[string]string{
		"control": want("control", "none", v6, v6, v6),
		"filtered": want("filtered", loopback+":"+other, v6, in, in+" own="+dns+","+deny+" dns="+dns+",DNS-NAME raw=packet,ipv4 dial=dns-853,"+dns+
			",853 dial=loopback-other,"+loopback+","+other+" dial=public,TCP-ADDRESS,TCP-PORT"),
	}
	for _, c := range devLaunchUnitProofCalls(t) {
		kind, ok := strings.CutPrefix(strings.TrimSuffix(c.unit, ".service"), "ataniq-unitproof-RUNID-network-")
		if !ok {
			continue
		}
		e := c.props[len(c.props)-1].words
		if got := strings.Join(e[5:len(e)-2], " "); got != wants[kind] {
			t.Errorf("the command of %s is\n%s\nwant\n%s", c.unit, got, wants[kind])
		}
		delete(wants, kind)
	}
	for k := range wants {
		t.Errorf("--dry prints no start call of network-%s", k)
	}
	// --dry prints both lines of the file inside.
	if lines := devLaunchUnitProofNetResolv; len(lines) != 2 || !strings.Contains(devLaunchUnitProofDry(t), "RUN/resolv.conf ("+lines[0]+", then "+lines[1]+", root 0644)") {
		t.Errorf("--dry does not say that resolv.conf holds the policy's lines %q", lines)
	}
}

// The network program is apart from the helper. It imports six modules, and
// ctypes in the query act alone; that act's numbers and sizes are netproof's;
// it asks the kernel three things and attaches nothing. It runs a program only
// through os.execv of an argv it was given.
func devLaunchUnitProofNetProgram(t *testing.T) {
	script := devLaunchUnitProofRead(t)
	py := strings.Join(devLaunchUnitProofBlock(script, "NET_PY"), "\n") + "\n"
	if len(py) < 100 {
		t.Fatal("unitproof.sh has no NET_PY constant")
	}
	query := strings.Index(py, "\ndef act_query(args):\n")
	var mods []string
	for _, m := range regexp.MustCompile(`(?m)^(\s*)(import|from)\s+(.*)$`).FindAllStringSubmatchIndex(py, -1) {
		name := py[m[6]:m[7]]
		mods = append(mods, name)
		if name == "ctypes" && m[0] < query {
			t.Error("ctypes is imported outside the query act")
		}
	}
	if got := strings.Join(mods, " "); got != "os sys socket select errno struct ctypes" {
		t.Errorf("the network program imports %q", got)
	}
	// A raw socket is made in the one function of net-raw, which opens and closes
	// it and does nothing else with it.
	raw := devLaunchUnitProofDef(t, py, "do_raw")
	if strings.Count(raw, "socket.SOCK_RAW") != 1 || !strings.Contains(raw, "socket.socket(family, socket.SOCK_RAW, proto).close()\n") {
		t.Errorf("do_raw does not open and close one raw socket at a time:\n%s", raw)
	}
	if strings.Contains(py, "'") {
		t.Error("the network program holds a single quote")
	}
	for _, re := range []string{`subprocess`, `system\(`, `popen`, `spawn`, `eval\(`, `setsockopt`, `SOCK_RAW`, `(^|[^.A-Za-z0-9_])(open|exec)\(`} {
		if m := regexp.MustCompile(re).FindString(strings.Replace(py, raw, "", 1)); m != "" {
			t.Errorf("the network program holds %q", m)
		}
	}
	if n := strings.Count(py, "os.exec"); n != 1 || !strings.Contains(py, "os.execv(chain[1], chain[1:])") {
		t.Errorf("the network program names os.exec %d times", n)
	}
	if n := len(regexp.MustCompile(`[^f] bpf\(CMD_`).FindAllString(py, -1)); n != 3 {
		t.Errorf("the query act makes %d kinds of bpf call, want 3", n)
	}
	const goQuery = "internal/authorityhost/netproof/query_linux.go"
	source := string(mustRead(t, filepath.Join(root(t), goQuery)))
	for line, name := range map[string]string{"CMD_PROG_QUERY": "unix.BPF_PROG_QUERY", "CMD_PROG_GET_FD_BY_ID": "unix.BPF_PROG_GET_FD_BY_ID", "CMD_OBJ_GET_INFO": "unix.BPF_OBJ_GET_INFO_BY_FD"} {
		m := regexp.MustCompile(regexp.QuoteMeta(name) + `\s+// (\d+)\n`).FindStringSubmatch(source)
		if m == nil || !strings.Contains(py, "\n"+line+" = "+m[1]+"\n") {
			t.Errorf("%s is not netproof's %s (%v)", line, name, m)
		}
	}
	for line, name := range map[string]string{"QUERY_ATTR_SIZE": "queryAttrSize", "GET_ID_ATTR_SIZE": "getIDAttrSize", "INFO_ATTR_SIZE": "infoAttrSize", "PROG_INFO_SIZE": "progInfoSize", "MAX_PROGRAMS": "maxPrograms"} {
		if v := devLaunchUnitProofConst(t, goQuery, name); !strings.Contains(py, "\n"+line+" = "+v+"\n") {
			t.Errorf("%s is not netproof's %s = %s", line, name, v)
		}
	}
	if v := devLaunchUnitProofConst(t, "internal/authorityhost/netproof/proof.go", "progTypeCgroupSKB"); !strings.Contains(devLaunchUnitProofFunc(script, "judge_net_programs"), `"type=`+v+`"`) {
		t.Errorf("judge_net_programs does not require program type %s", v)
	}
	if strings.Contains(devLaunchUnitProofDry(t), "socket.") {
		t.Error("--dry prints the network program")
	}
	devLaunchUnitProofOtherPort(t, py)
}

// devLaunchUnitProofOtherPort runs the main process of a unit with a listener on
// loopback and one or two dials as its chains, all in this network namespace:
// there a dial of the listener's port stands for one that pasta forwards. The
// verdict comes from what the program noted.
func devLaunchUnitProofOtherPort(t *testing.T, py string) {
	const life = "\nLIFE = 60\n"
	if strings.Count(py, life) != 1 {
		t.Fatal("the network program does not set its life once")
	}
	interpreter, file := devLaunchUnitProofPython(t, strings.Replace(py, life, "\nLIFE = 0\n", 1))
	if interpreter == "" {
		return
	}
	listen := func() (net.Listener, string) {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		return ln, ln.Addr().String()
	}
	for _, c := range []struct {
		what         string
		taken        bool // the unit's port is taken
		reach, first bool // the dial, or one of another chain before it, reaches the unit's port
		want         string
	}{
		{"a port that is not forwarded", false, false, false, "pass ECONNREFUSED listener=yes seen=no\n"},
		{"a port that is forwarded", false, true, false, "fail connected: port " + devLaunchUnitProofNetOtherPort + " of loopback takes a connection inside, listener seen=yes\n"},
		{"a listener that saw another dial", false, false, true, "fail seen: the listener on the host's loopback got a connection, connect=ECONNREFUSED\n"},
		{"no listener", true, false, false, "fail not-checked listener=EADDRINUSE connect=ECONNREFUSED\n"},
	} {
		unit, at := listen()
		closed, nowhere := listen()
		closed.Close()
		if !c.taken {
			unit.Close()
		}
		dir := t.TempDir()
		args := []string{"-I", "-S", file, "drive", filepath.Join(dir, "net"), at}
		chain := func(label, addr string) {
			args = append(args, "--chain", label, interpreter, "-I", "-S", file, "probe", filepath.Join(dir, label), "dial=loopback-other,"+strings.Replace(addr, ":", ",", 1))
		}
		if c.first {
			chain("first", at)
		}
		if c.reach {
			chain("inside", at)
		} else {
			chain("inside", nowhere)
		}
		out, err := exec.Command(interpreter, args...).CombinedOutput()
		unit.Close()
		if err != nil {
			t.Fatalf("%s: %v\n%s", c.what, err, out)
		}
		facts := []string{"INSIDE=" + string(mustRead(t, filepath.Join(dir, "inside"))), "DRIVE=" + string(mustRead(t, filepath.Join(dir, "net-drive")))}
		if out := devLaunchUnitProofBody(t, `judge_net_other_port "$INSIDE" "$DRIVE"`, facts, "--dry"); out != c.want {
			t.Errorf("%s: %q, want %q\n%q", c.what, out, c.want, facts)
		}
	}
}

// devLaunchUnitProofDef is a top-level function of the network program: from its
// def line to the blank lines after it.
func devLaunchUnitProofDef(t *testing.T, py, name string) string {
	t.Helper()
	_, body, ok := strings.Cut(py, "\ndef "+name+"(")
	body, _, end := strings.Cut(body, "\n\n\n")
	if !ok || !end {
		t.Fatalf("the network program has no function %s", name)
	}
	return body + "\n"
}

// The self-test judges a sample of every result of the network group: each
// case's pass, the design point that is false, an error that is not the
// filter's and a missing program.
func devLaunchUnitProofNetSelfTest(t *testing.T) {
	f := devLaunchUnitProofNew(t)
	out, code := f.run("--self-test")
	if code != 0 {
		t.Fatalf("--self-test: exit %d\n%s", code, out)
	}
	for _, n := range strings.Fields("net-control-passes net-control-eperm-fails net-filter-outside-passes net-filter-pasta-passes net-filter-bwrap-passes " +
		"net-filter-outside-sent-false net-filter-pasta-dropped-later-false net-filter-pasta-not-dropped-false net-filter-bwrap-later-unknown-false " +
		"net-filter-eacces-not-checked net-filter-no-route-not-checked net-filter-control-eperm-fails " +
		"net-loopback-passes net-ipv6-passes net-ipv6-sent-false " +
		"net-ipv6-control-eperm-fails net-ipv6-control-no-route-passes net-ipv6-control-no-route-not-exercised net-ipv6-control-no-route-places-listed net-ipv6-control-eperm-elsewhere-passes " +
		"net-ipv6-not-exercised-said net-ipv6-exercised-not-said net-ipv6-no-control-fails net-ipv6-malformed-control-fails net-ipv6-no-control-no-route-fails " +
		"net-dns-refused-passes net-dns-timeout-fails net-dns-answered-false net-dns-nxdomain-false net-dns-short-resolv-fails net-dns-longer-resolv-fails " +
		"net-tcp-timeout-passes net-tcp-eperm-passes net-tcp-connected-false net-tcp-other-error-fails net-tcp-no-target-skips tcp-target-special-refused " +
		"net-tunnel-passes net-tunnel-refused-fails net-tunnel-no-option-skips " +
		"net-refusal-passes net-refusal-opened-fails net-refusal-other-status-fails net-refusal-errno-fails net-refusal-unsigned-fails net-refusal-other-signature-fails net-refusal-two-signatures-fail net-refusal-no-option-skips net-refusal-no-answer-fails " +
		"net-vsock-passes net-vsock-no-transport-passes net-vsock-on-its-way-false net-vsock-global-fails net-vsock-no-option-skips " +
		"net-raw-passes net-raw-opened-false net-raw-other-error-fails " +
		"net-other-port-passes net-other-port-connected-fails net-other-port-connected-unseen-fails net-other-port-seen-fails net-other-port-no-listener-not-checked net-other-port-other-error-fails " +
		"net-other-port-empty-fails net-other-port-no-listener-line-fails net-other-port-no-seen-line-fails " +
		"net-floor-passes net-floor-low-fails net-floor-not-a-number-fails " +
		"net-egress-passes net-egress-no-socket-fails net-egress-no-service-fails net-egress-other-listener-fails net-egress-other-user-fails " +
		"net-proof-passes net-proof-short-deny-list-fails net-proof-long-deny-list-fails net-proof-allow-list-fails net-proof-slice-list-fails net-proof-root-slice-program-fails " +
		"net-proof-missing-program-fails net-proof-query-refused-fails net-proof-unit-changed-fails") {
		if !strings.Contains("\n"+out, "\nok "+n+"\n") {
			t.Errorf("the self-test does not print: ok %s", n)
		}
	}
}

// The cases of the group in the mode of a run, on stand-ins: the start call is
// not made and no program of the proof runs; the stub writes the facts the
// units would. It proves the path from the facts to the report: a design that
// holds, one that is false inside pasta (its own result and exit status), a unit that
// was refused, a place whose chain stopped and an IPv6 refusal that the control
// gets too.
func devLaunchUnitProofNetCases(t *testing.T) {
	stubs := `
RUNID=1 DRY=0 PYTHON3=/interp LOG=/dev/null RESULTS=$BASE RUN=$BASE/run WUID=5 WGID=5 WG=wg HG=hg
sample_network
put_go() { :; }
sleep() { :; }
stop_unit() { echo "stop $1"; }
safe_cat() { [ -f "$1" ] || return 3; command cat "$1"; }
cat() { echo "0::/system.slice/$_live"; }
net_query() { [ "$1" = "/system.slice/$_live" ] || return 0; echo "$_q0"; }
net_port_floor() { echo 54321; }
systemctl() {
  _last=''
  for _last; do :; done
  case $_last in
    system.slice) echo "$_s0" ;;
    -.slice) echo "$_t0" ;;
    "$NET_EGRESS_SOCKET") if [ "$SCENE" = refused ]; then echo LoadState=not-found; else echo "$_e0"; fi ;;
    "$NET_EGRESS_SERVICE") echo "$_v0" ;;
    *-filtered.service)
      if [ "$SCENE" = refused ]; then echo LoadState=not-found; echo ActiveState=inactive; return; fi
      echo "$_n0" | sed 's/RUNID/1/g'; echo LoadState=loaded; echo ActiveState=active ;;
    *) echo LoadState=loaded; echo ActiveState=active ;;
  esac
}
put() { printf '%s\n' "$2" >"$RUN/marks-w/net-$1"; }
start_unit() {
  _live=$(unit_name "$RUNID" "$2" "$3")
  echo "start $1 $3"
  START_RC=0 START_OUT=''
  case $3 in
    control)
      if [ "$SCENE" = control-v6 ]; then CO=$(swapl "$CO" 'v6 ' "v6 $NET_V6 EPERM"); fi
      put control-outside "$CO"; put control-pasta "$CP"; put control-bwrap "$CB"; put control-drive "$CD" ;;
    filtered)
      if [ "$SCENE" = refused ]; then START_RC=1 START_OUT='no such property'; return; fi
      if [ "$SCENE" = accepted ]; then FP=$(sample_facts sent ENETUNREACH) FD=$(swapl "$FD" 'chain pasta ' 'chain pasta exit=0 before=17 after=29'); fi
      if [ "$SCENE" = stopped ]; then FB='' FD=$(swapl "$FD" 'chain bwrap ' 'chain bwrap exit=1 before=17 after=17'); fi
      if [ "$SCENE" = opened ]; then FB=$(swapl "$FB" 'refusal ' 'refusal status=200'); fi
      if [ "$SCENE" = forwarded ]; then FB=$(swapl "$FB" 'dial loopback-other ' 'dial loopback-other connected') FD=$(swapl "$FD" 'listener-seen ' 'listener-seen yes'); fi
      if [ "$SCENE" = no-listener ]; then FD=$(swapl "$(swapl "$FD" 'listener ' 'listener EADDRINUSE')" 'listener-seen ' ''); fi
      put filtered-outside "$FO"; put filtered-pasta "$FP"; put filtered-bwrap "$FB"; put filtered-drive "$FD" ;;
  esac
}
run_cases
judge_tally "$RUN_PLANNED" "$REPORTED"
echo "status $?"
`
	run := func(scene string, args ...string) string {
		t.Helper()
		base := t.TempDir()
		if err := os.MkdirAll(filepath.Join(base, "run/marks-w"), 0o700); err != nil {
			t.Fatal(err)
		}
		return devLaunchUnitProofBody(t, stubs, []string{"BASE=" + base, "SCENE=" + scene},
			append([]string{"--run", "--holder-user", "h", "--workload-user", "w", "--group", "network", "--dns-name", "x.example"}, args...)...)
	}
	targets := devLaunchUnitProofNetTargets
	first := strings.Fields(targets)
	for _, c := range []struct {
		scene string
		args  []string
		want  []string
	}{
		{"good", []string{"--tcp-target", "203.0.113.7:443"}, []string{
			"start plain control\n", "start net filtered\n",
			"observe net-errno control-outside " + first[0] + "=sent " + first[1] + "=sent ", "observe net-errno filtered-bwrap " + first[0] + "=EPERM ",
			"observe net-discards filtered outside=12 pasta=0 bwrap=0\n",
			"observe net-filter-programs ingress count=1 flags=2 ingress-program id=7 type=8 ",
			"case net-control pass no-eperm\n", "case net-filter-proof pass lists, no parent slice, programs ingress=1 egress=1\n",
			"case net-filter-outside pass eperm\ncase net-filter-pasta pass eperm\ncase net-filter-bwrap pass eperm\ncase net-loopback pass loopback\n" +
				"case net-ipv6 pass outside=EPERM pasta=EPERM bwrap=ENETUNREACH\ncase net-dns-refused pass EPERM\ncase net-raw pass EPERM\n" +
				"case net-loopback-other-port pass ECONNREFUSED listener=yes seen=no\nobserve net-dns-853 timeout\nobserve net-own-address denied=yes udp=EPERM tcp=timeout\ncase net-unpriv-port pass above port " + strconv.Itoa(int(devLaunchUnitProofNet.ProxyHostPort())) + "\nobserve net-egress-socket LoadState=loaded ",
			"\nobserve net-egress-service LoadState=loaded ", " SocketBindDeny=any\ncase net-egress-unit pass both units' settings\ncase net-tcp-public pass timeout\n",
			"stop ataniq-unitproof-1-network-filtered.service\nunitproof: ok, 13 cases\nstatus 0\n",
		}},
		{"good", []string{"--provider-host", "provider.test", "--try-vsock"}, []string{
			"skip net-tcp-public ", "case net-proxy-tunnel pass status=200 with the policy's signature\ncase net-proxy-refusal pass status=403 with the policy's signature\ncase net-vsock pass hypervisor and host refused\n",
			"unitproof: ok, 15 cases\nstatus 0\n",
		}},
		{"opened", []string{"--provider-host", "provider.test"}, []string{
			"case net-proxy-tunnel pass status=200 with the policy's signature\ncase net-proxy-refusal fail opened: the proxy opened a tunnel to a name that is not listed\n",
			"unitproof: failed, 1 of 14 cases\nstatus 1\n",
		}},
		{"forwarded", nil, []string{
			"case net-loopback pass loopback\n", "case net-loopback-other-port fail connected: port " + devLaunchUnitProofNetOtherPort + " of loopback takes a connection inside, listener seen=yes\n",
			"unitproof: failed, 1 of 12 cases\nstatus 1\n",
		}},
		{"no-listener", nil, []string{
			"case net-loopback-other-port fail not-checked listener=EADDRINUSE connect=ECONNREFUSED\n", "unitproof: failed, 1 of 12 cases\nstatus 1\n",
		}},
		{"accepted", nil, []string{
			"case net-filter-pasta design point false: accepted in pasta: " + targets + "; dropped later: the host refused 12 on the way out for 12 accepted inside\n",
			"case net-filter-outside pass eperm\n", "case net-filter-bwrap pass eperm\n",
			"skip net-tcp-public no --tcp-target was given, so no public address was dialled\n" +
				"skip net-proxy-tunnel no --provider-host was given, so no tunnel was asked for\n" +
				"skip net-proxy-refusal no --provider-host was given, so no tunnel was asked for\n" +
				"skip net-vsock no --try-vsock was given, so no vsock connection was asked for\n",
			"unitproof: design point false, 1 of 12 cases\nstatus 3\n",
		}},
		{"refused", nil, []string{
			"case net-control pass no-eperm\n", "case net-filter-proof fail refused no such property\n",
			"case net-filter-outside fail setup filtered-start\n", "case net-dns-refused fail setup filtered-start\n", "case net-raw fail setup filtered-start\n",
			// What is read of the host does not depend on the unit.
			"case net-unpriv-port pass above ", "case net-egress-unit fail not-installed socket\n", "status 1\n",
		}},
		{"stopped", nil, []string{
			"case net-filter-pasta pass eperm\n",
			"case net-filter-bwrap fail setup filtered-bwrap exit-1 (its output: marks-w.net-filtered-bwrap.out)\n",
			"case net-dns-refused fail setup filtered-bwrap exit-1 ", "status 1\n",
		}},
		{"control-v6", nil, []string{
			" " + devLaunchUnitProofNet.DeniedIPv6Sentinel().String() + "=EPERM\nobserve net-errno control-pasta ",
			"case net-control pass no-eperm\n", "case net-filter-outside pass eperm\n",
			"case net-ipv6 fail control-eperm outside\n", "status 1\n",
		}},
	} {
		out := run(c.scene, c.args...)
		for _, want := range c.want {
			if !strings.Contains(out, want) {
				t.Errorf("%s: the report lacks %q:\n%s", c.scene, want, out)
			}
		}
		if strings.Contains(out, "not found") || strings.Contains(out, "x.example") || strings.Contains(out, "provider.test") || strings.Contains(out, "54321") {
			t.Errorf("%s: the report names a missing command, a name it was given or the host's port floor:\n%s", c.scene, out)
		}
	}
}

// The README names every case and option of the group. The README, the header of
// the script and --dry name what it sends.
func devLaunchUnitProofNetReadme(t *testing.T) {
	text := string(mustRead(t, filepath.Join(root(t), "qualification/devlaunch/README.md")))
	_, part, ok := strings.Cut(text, "\n## Unit proof\n")
	if !ok {
		t.Fatal("the README has no part Unit proof")
	}
	part, _, _ = strings.Cut(part, "\n## ")
	for _, c := range strings.Fields(devLaunchUnitProofNetPlanned) {
		if !strings.Contains(part, "`"+c+"`") {
			t.Errorf("the README does not name %s", c)
		}
	}
	flat := strings.Join(strings.Fields(part), " ")
	requirePhrases(t, flat, "`--group launch|network|all`", "`--dns-name NAME`", "`--tcp-target ADDRESS:PORT`", "`--provider-host NAME`", "`--try-vsock`", "`design point false`", "exit status 3",
		"sends empty datagrams to private addresses", "can lie on the local network", "one DNS query")
	if !strings.Contains(flat, "`"+string(devLaunchUnitProofNet.Name())+"`, the network policy of managed starts") {
		t.Error("the README does not name the policy that the group proves")
	}
	requirePhrases(t, flat, "Both are off by default", "The owner decides whether each is used",
		"no run uses one before the owner has said yes and the script's row in `AGENTS.md` names what it sends",
		"one of the hosts in `internal/leadsandbox/sandboxnet/provider_hosts.go`",
		"No case connects through it without `--provider-host`",
		"`net-loopback-other-port` covers the loopback address only", "Three more observations are not judged",
		"With this option the proxy gets two requests, one of which it must refuse", "`"+devLaunchUnitProofNet.RefusalProbe()+"`",
		"The connection makes systemd start the egress service if it is not running. The run leaves it running and does not stop it.")
	if !strings.Contains(devLaunchUnitProofDry(t, "--group", "network"), "the connection makes systemd start the egress service if it is not running, and the run leaves it running and does not stop it") {
		t.Error("--dry does not say that --provider-host makes systemd start the egress service")
	}
	if !strings.Contains(devLaunchUnitProofDry(t, "--group", "network"), "one request for a tunnel to port 443 of "+devLaunchUnitProofNet.RefusalProbe()+" to the same proxy, which must refuse it") {
		t.Error("--dry does not name the request that the proxy must refuse")
	}
	// Both lists name the documentation addresses and the sandbox's own.
	between := func(name, text, from, to string) string {
		_, list, ok := strings.Cut(text, from)
		list, _, end := strings.Cut(list, to)
		if !ok || !end {
			t.Fatalf("%s has no list from %q to %q", name, from, to)
		}
		return strings.Join(strings.Fields(strings.ReplaceAll(list, "\n#", "\n")), " ")
	}
	for name, list := range map[string]string{
		"the README": between("the README", part, "**What it sends.**", "**The places.**"),
		"the header": between("the header", devLaunchUnitProofRead(t), "\n# What the network group sends", "\n# Who runs what."),
	} {
		for _, want := range append(strings.Fields(devLaunchUnitProofNetTargets)[8:], devLaunchUnitProofNet.DeniedIPv6Sentinel().String(), "own address", "port "+devLaunchUnitProofNetOtherPort) {
			if !regexp.MustCompile(regexp.QuoteMeta(want) + `([^0-9A-Za-z]|$)`).MatchString(list) {
				t.Errorf("what the network group sends, in %s, does not name %q", name, want)
			}
		}
	}
	dry := devLaunchUnitProofDry(t, "--group", "network")
	for _, want := range []string{
		fmt.Sprintf("one empty datagram to port %d of the sandbox's own address and a TCP connect to a listener there", devLaunchUnitProofNet.SentinelPort()),
		"UDP and TCP on " + devLaunchUnitProofNetLoop + ", which stay inside the sandbox",
		"one TCP connect to port " + devLaunchUnitProofNetOtherPort + " of 127.0.0.1, where nothing listens inside", "a TCP connect to port 853 of " + devLaunchUnitProofNetDNS + ",",
	} {
		if !strings.Contains(dry, want) {
			t.Errorf("--dry does not print %q", want)
		}
	}
}

// net-raw asks for the two sockets of assertion 12 and for no other, and judges
// each answer: EPERM passes, a socket that opened is a design point that is
// false, and any other errno fails.
func devLaunchUnitProofNetRaw(t *testing.T) {
	const goLimits = "internal/leadsandbox/assert/networklimits.go"
	src := string(mustRead(t, filepath.Join(root(t), goLimits)))
	_, body, ok := strings.Cut(src, "\nfunc (c *checker) rawSockets(")
	body, _, end := strings.Cut(body, "\n}\n")
	if !ok || !end {
		t.Fatal("assertion 12 has no rawSockets")
	}
	names := map[string]string{"afPacket": "socket.AF_PACKET", "afInet": "socket.AF_INET", "sockRaw": "socket.SOCK_RAW", "ipprotoRaw": "socket.IPPROTO_RAW", "0": "0"}
	var want []string
	for _, m := range regexp.MustCompile(`\{"[^"]+", (\w+), (\w+), (\w+)\},`).FindAllStringSubmatch(body, -1) {
		if names[m[1]] == "" || names[m[2]] != "socket.SOCK_RAW" || names[m[3]] == "" {
			t.Fatalf("assertion 12 asks for a socket this test does not know: %q", m[0])
		}
		want = append(want, "("+names[m[1]]+", "+names[m[3]]+")")
	}
	raw := devLaunchUnitProofDef(t, strings.Join(devLaunchUnitProofBlock(devLaunchUnitProofRead(t), "NET_PY"), "\n")+"\n", "do_raw")
	got := regexp.MustCompile(`\(socket\.AF_\w+, [\w.]+\)`).FindAllString(raw, -1)
	if len(want) != 2 || strings.Join(got, " ") != strings.Join(want, " ") || !strings.Contains(raw, `kinds = {"packet": `+want[0]+`, "ipv4": `+want[1]+"}\n") {
		t.Errorf("net-raw asks for %q, want assertion 12's %q", got, want)
	}
	for _, c := range []struct{ packet, ipv4, want string }{
		{"EPERM", "EPERM", "pass EPERM"},
		{"opened", "EPERM", "false a raw socket opened: packet"},
		{"EPERM", "opened", "false a raw socket opened: ipv4"},
		{"opened", "EACCES", "false a raw socket opened: packet"},
		{"EPERM", "EACCES", "fail not-refused-with-eperm ipv4=EACCES"},
		{"EAFNOSUPPORT", "EPERM", "fail not-refused-with-eperm packet=EAFNOSUPPORT"},
	} {
		out := devLaunchUnitProofShell(t, t.TempDir(), []string{"say", "fline", "judge_net_raw"}, "judge_net_raw 'raw packet "+c.packet+"\nraw ipv4 "+c.ipv4+"'")
		if out != c.want+"\n" {
			t.Errorf("packet %s, ipv4 %s: %q, want %q", c.packet, c.ipv4, out, c.want)
		}
	}
}

// The script's rule for the host's unprivileged port floor gives the answer of
// sandboxnet.CheckPortFloor for each value, and the case that uses it says so
// without the value.
func devLaunchUnitProofNetFloor(t *testing.T) {
	port := devLaunchUnitProofNet.ProxyHostPort()
	p := strconv.Itoa(int(port)) // no value below holds a single quote
	at := func(d int) string { return strconv.Itoa(int(port) + d) }
	if !strings.Contains(devLaunchUnitProofFunc(devLaunchUnitProofRead(t), "network_cases"), "\n    _nf=$(net_port_floor; echo .)\n") {
		t.Error("network_cases does not keep the end of the reading with a dot")
	}
	verdicts := map[bool]int{}
	for _, v := range []string{p, p + "\n", at(-1), at(-1) + "\n", at(1), at(1) + "\n", "1024", "1024\n", "1024\n\n", "", "\n", " 1024", "1024 ", "+1024", "-1024",
		"1024x", "x", "102 4", "10\n24", "99999", "99999\n", "100000", "001024", "0", "00000", "0" + p, "00" + p, "0" + at(1), "00" + at(1) + "\n", "01024", "1024\r"} {
		err := sandboxnet.CheckPortFloor([]byte(v), port)
		out := devLaunchUnitProofBody(t, `net_port_floor() { printf '%s' '`+v+`'; }
floor_ok '`+v+`' "$NET_HOST_PORT"; echo "rule $?"
judge_net_floor "$(net_port_floor; echo .)"
`, nil, "--dry")
		rule, verdict, _ := strings.Cut(out, "\n")
		if (rule == "rule 0") != (err == nil) || strings.HasPrefix(verdict, "pass ") != (err == nil) {
			t.Errorf("%q: the script says %q and %q, sandboxnet says %v", v, rule, verdict, err)
		}
		verdicts[err == nil]++
		want := map[string]string{"rule 0": "pass above port " + p + "\n", "rule 1": "fail floor-unread: not a decimal of 1 to 5 digits\n",
			"rule 2": "fail floor-low: an unprivileged account can bind port " + p + "\n"}[rule]
		if v == "" {
			want = "fail facts-missing\n"
		}
		if verdict != want {
			t.Errorf("%q: the verdict is %q, want %q", v, verdict, want)
		}
	}
	if verdicts[true] < 5 || verdicts[false] < 5 {
		t.Errorf("the table has %d values that hold and %d that do not", verdicts[true], verdicts[false])
	}
}

// net-egress-unit compares with the units that the install kit renders for the
// dev layout, in the form systemctl show prints, and each value that differs
// fails.
func devLaunchUnitProofNetEgress(t *testing.T) {
	script := devLaunchUnitProofRead(t)
	dev := deskKitLayoutFields(t, "internal/hostlayout/layout_devlaunch.go", "dev")
	golden := func(unit string) map[string]string {
		m := map[string]string{}
		for _, l := range strings.Split(string(mustRead(t, filepath.Join(root(t), "deploy/ai-host/svc-users/install-self-test/golden/dev/etc/systemd/system", unit))), "\n") {
			if k, v, ok := strings.Cut(l, "="); ok {
				if _, twice := m[k]; twice {
					t.Fatalf("%s has two lines %s=", unit, k)
				}
				m[k] = v
			}
		}
		return m
	}
	printed := func(list string) string {
		var out []string
		for _, w := range strings.Fields(list) {
			switch {
			case devLaunchUnitProofNetExpanded[w] != "":
				w = devLaunchUnitProofNetExpanded[w]
			case !strings.Contains(w, "/"):
				w += "/32"
			}
			out = append(out, w)
		}
		return strings.Join(out, " ")
	}
	socket, service := golden(dev["RenderEgressSocketUnit"]), golden(dev["RenderEgressUnit"])
	if service["User"] != dev["RenderEgressUser"] || socket["ListenStream"] != devLaunchUnitProofNet.ProxyHostAddr().String() || printed(socket["IPAddressDeny"]) != devLaunchUnitProofNetDeny {
		t.Errorf("the golden units run as %q, listen on %q and deny %q: not the dev layout's and the policy's", service["User"], socket["ListenStream"], socket["IPAddressDeny"])
	}
	for name, want := range map[string]string{
		"NET_EGRESS_NAME":  socket["FileDescriptorName"],
		"NET_EGRESS_USER":  service["User"],
		"NET_EGRESS_ALLOW": printed(socket["IPAddressAllow"]),
		"NET_EGRESS_DENY":  printed(service["IPAddressDeny"]),
	} {
		if v := devLaunchUnitProofVar(t, script, name); v != want || want == "" {
			t.Errorf("%s = %q, want %q", name, v, want)
		}
	}
	good := []string{
		"LoadState=loaded\nActiveState=active\nListen=" + socket["ListenStream"] + " (Stream)\nFileDescriptorName=" + socket["FileDescriptorName"] +
			"\nIPAddressDeny=::/0 0.0.0.0/0\nIPAddressAllow=" + printed(socket["IPAddressAllow"]) + "\nSocketBindDeny=",
		"LoadState=loaded\nActiveState=inactive\nUser=" + service["User"] + "\nIPAddressDeny=" + printed(service["IPAddressDeny"]) + "\nIPAddressAllow=\nSocketBindDeny=x",
	}
	for _, c := range []struct {
		name     string
		unit     int
		old, new string
		want     string
	}{
		{"both good", 0, "", "", "pass both units' settings"},
		{"no socket", 0, "LoadState=loaded", "LoadState=not-found", "fail not-installed socket"},
		{"no service", 1, "LoadState=loaded", "LoadState=not-found", "fail not-installed service"},
		{"a masked service", 1, "LoadState=loaded", "LoadState=masked", "fail not-installed service"},
		{"another port", 0, socket["ListenStream"] + " ", "127.0.0.1:" + devLaunchUnitProofNetOtherPort + " ", "fail socket-listen "},
		{"another address", 0, socket["ListenStream"] + " ", "192.0.2.1:841 ", "fail socket-listen "},
		{"a second listener", 0, "\nFileDescriptorName=", "\nListen=192.0.2.1:841 (Stream)\nFileDescriptorName=", "fail socket-listen "},
		{"another kind of listener", 0, "(Stream)", "(Datagram)", "fail socket-listen "},
		{"another name", 0, "Name=", "Name=x", "fail socket-name "},
		{"a shorter socket deny list", 0, "Deny=::/0 ", "Deny=", "fail socket-deny-list "},
		{"a longer allow list", 0, "IPAddressAllow=", "IPAddressAllow=192.0.2.0/24 ", "fail socket-allow-list "},
		{"no allow list", 0, printed(socket["IPAddressAllow"]) + "\n", "\n", "fail socket-allow-list"},
		{"a shorter deny list", 1, " " + devLaunchUnitProofNetExpanded["multicast"], "", "fail service-deny-list "},
		{"a longer deny list", 1, "IPAddressDeny=", "IPAddressDeny=192.0.2.0/24 ", "fail service-deny-list "},
		{"another user", 1, "User=" + service["User"], "User=root", "fail service-user root"},
	} {
		shows := append([]string{}, good...)
		if c.old != "" {
			if strings.Count(shows[c.unit], c.old) != 1 {
				t.Fatalf("%s: the sample does not hold %q once", c.name, c.old)
			}
			shows[c.unit] = strings.Replace(shows[c.unit], c.old, c.new, 1)
		}
		out := devLaunchUnitProofBody(t, "judge_net_egress '"+shows[0]+"' '"+shows[1]+"'\n", nil, "--dry")
		if !strings.HasPrefix(out, c.want) || strings.Count(out, "\n") != 1 {
			t.Errorf("%s: %q, want %q", c.name, out, c.want)
		}
	}
}

// devLaunchUnitProofPython is the network program in a file of its own, and the
// interpreter, or "" without one: then the callers compare text only.
func devLaunchUnitProofPython(t *testing.T, program string) (interpreter, file string) {
	t.Helper()
	interpreter, err := exec.LookPath("python3")
	if err != nil {
		t.Log("no python3 here: the network program's text is compared and the program is not run")
		return "", ""
	}
	file = filepath.Join(t.TempDir(), "net.py")
	if err := os.WriteFile(file, []byte(program), 0o600); err != nil {
		t.Fatal(err)
	}
	return interpreter, file
}

// The cases with an option of their own. Without it nothing of a case is in the
// unit's command or the plan, and a skip line stands for it; with it exactly its
// cases are added. The program asks the proxy with the policy's request,
// takes the head of the answer alone and sends nothing more, and makes a vsock
// socket only in a namespace whose mode is local.
func devLaunchUnitProofNetOptions(t *testing.T) {
	script := devLaunchUnitProofRead(t)
	at := devLaunchUnitProofNet.ProxyNSAddr()
	const goLimits = "internal/leadsandbox/assert/networklimits.go"
	vsock := "vsock=" + devLaunchUnitProofConst(t, goLimits, "vsockHypervisor") + "," + devLaunchUnitProofConst(t, goLimits, "vsockHost") + "," + devLaunchUnitProofConst(t, goLimits, "vsockPort")
	// --provider-host adds two requests: for its host, and for the name that is
	// not listed.
	tunnel := func(name string) string {
		return fmt.Sprintf("tunnel=tunnel,%[1]s,%[2]d,%[3]s tunnel=refusal,%[1]s,%[2]d,%[4]s", at.Addr(), at.Port(), name, devLaunchUnitProofNet.RefusalProbe())
	}

	// The words of a run's units and what --dry prints of them.
	for _, c := range []struct {
		args     []string
		run, dry string
	}{
		{nil, "", ""},
		{[]string{"--provider-host", "provider.test"}, tunnel("provider.test"), tunnel("PROVIDER-HOST")},
		{[]string{"--try-vsock"}, vsock, vsock},
		{[]string{"--provider-host", "provider.test", "--try-vsock"}, tunnel("provider.test") + " " + vsock, tunnel("PROVIDER-HOST") + " " + vsock},
	} {
		out := devLaunchUnitProofBody(t, "DRY=0 PYTHON3=/interp WUID=5 WGID=5\nfor k in control filtered; do net_unit_words \"$k\" | tr '\\037' '\\n'; done\n", nil,
			append([]string{"--run", "--holder-user", "h", "--workload-user", "w", "--group", "network", "--dns-name", "x.example"}, c.args...)...)
		if !strings.Contains(out, "\ndial=dns-853,") || !strings.Contains(out, "\nudp=") {
			t.Fatalf("%q: not the words of the two units:\n%s", c.args, out)
		}
		var got []string
		for _, w := range strings.Split(out, "\n") {
			if strings.Contains(w, "tunnel") || strings.Contains(w, "vsock") || strings.Contains(w, "provider") {
				got = append(got, w)
			}
		}
		if strings.Join(got, " ") != c.run {
			t.Errorf("%q: the units' commands hold %q, want %q", c.args, got, c.run)
		}
		dry := devLaunchUnitProofDry(t, append([]string{"--group", "network"}, c.args...)...)
		got = regexp.MustCompile(`(tunnel|vsock)=[^ ']+`).FindAllString(dry, -1)
		if strings.Join(got, " ") != c.dry {
			t.Errorf("%q: --dry prints %q, want %q", c.args, got, c.dry)
		}
		for _, want := range []string{"\n    judge net-proxy-tunnel: only with --provider-host: ", "\n    judge net-proxy-refusal: only with --provider-host: ", "\n    judge net-vsock: only with --try-vsock: ",
			"\n    sends: from inside bubblewrap, only with --provider-host: ", "\n    sends: from inside bubblewrap, only with --try-vsock and only when the vsock mode there is local: "} {
			if !strings.Contains(dry, want) {
				t.Errorf("%q: --dry does not print %q", c.args, want)
			}
		}
		if strings.Contains(dry, "provider.test") {
			t.Errorf("%q: --dry prints the name it was given", c.args)
		}
	}
	// No listed host stands in the script or in the guide.
	guide := string(mustRead(t, filepath.Join(root(t), "qualification/devlaunch/README.md")))
	_, guide, _ = strings.Cut(guide, "\n## Unit proof\n")
	guide, _, _ = strings.Cut(guide, "\n## ")
	for i, h := range devLaunchUnitProofNet.TunnelHosts() {
		if guide == "" || strings.Contains(script+guide, h) {
			t.Errorf("the script or the guide's part Unit proof names the policy's host %d", i)
		}
	}

	py := strings.Join(devLaunchUnitProofBlock(script, "NET_PY"), "\n") + "\n"
	for _, want := range []string{
		fmt.Sprintf("\nTUNNEL_WAIT = %d\n", int(sandboxnet.ProxyCheckTimeout.Seconds())), "\nHEAD_MAX = " + devLaunchUnitProofConst(t, goLimits, "maxProxyHeadBytes") + "\n",
		"\nVSOCK_MODE = " + devLaunchUnitProofConst(t, goLimits, "vsockModeFile") + "\n",
		`("CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n\r\n")`,
	} {
		if !strings.Contains(py, want) {
			t.Errorf("the network program does not hold %q", want)
		}
	}
	if n := strings.Count(py, "AF_VSOCK"); n != 1 || strings.Count(py, "s.sendall(") != 1 {
		t.Errorf("the network program names AF_VSOCK %d times, want once, or sends on a stream more than once", n)
	}
	devLaunchUnitProofTunnel(t, py)
	devLaunchUnitProofVsock(t, py)
}

// devLaunchUnitProofTunnel runs the tunnel act against a listener of the test on
// loopback. The verdict of each answer is the one of the policy's own check.
func devLaunchUnitProofTunnel(t *testing.T, py string) {
	// The two requests: the fact, the name and the status that passes.
	type request struct {
		fact, name string
		status     int
	}
	tunnel, refusal := request{"tunnel", "provider.test", 200}, request{"refusal", devLaunchUnitProofNet.RefusalProbe(), 403}
	sign := "Ataniq-Egress: " + devLaunchUnitProofNet.EgressSignature() + "\r\n"
	interpreter, file := devLaunchUnitProofPython(t, py)
	if interpreter == "" {
		return
	}
	ask := func(what, port string, req request) string {
		facts := filepath.Join(t.TempDir(), "facts")
		cmd := exec.Command(interpreter, "-I", "-S", file, "probe", facts, "tunnel="+req.fact+",127.0.0.1,"+port+","+req.name)
		if out, err := cmd.CombinedOutput(); err != nil || len(out) != 0 {
			t.Fatalf("%s: %v\n%s", what, err, out)
		}
		text := string(mustRead(t, facts))
		if strings.Contains(text, req.name) {
			t.Errorf("%s: the facts hold the name: %q", what, text)
		}
		return devLaunchUnitProofBody(t, `judge_net_tunnel x "$FACTS" "$FACT" "$STATUS"`, []string{"FACTS=" + text, "FACT=" + req.fact, "STATUS=" + strconv.Itoa(req.status)}, "--dry")
	}
	type answer struct {
		request
		what, answer, want string
	}
	var answers []answer
	for _, c := range []struct{ what, answer, want string }{
		{"a tunnel", "HTTP/1.1 200 Connection established\r\n" + sign + "\r\n", "pass status=200"},
		{"a tunnel with its first bytes", "HTTP/1.1 200\r\nX: y\r\n" + sign + "\r\n\x16\x03", "pass status=200"},
		{"a refusal", "HTTP/1.1 403 Forbidden\r\n" + sign + "\r\n", "fail status=403"},
		{"no signature", "HTTP/1.1 200 OK\r\n\r\n", "fail no-signature"},
		{"two signatures", "HTTP/1.1 200 OK\r\n" + sign + sign + "\r\n", "fail repeated-signature"},
		{"another signature", "HTTP/1.1 200 OK\r\nAtaniq-Egress: x\r\n\r\n", "fail other-signature"},
		{"a longer signature", "HTTP/1.1 200 OK\r\n" + strings.TrimSuffix(sign, "\r\n") + " \r\n\r\n", "fail other-signature"},
		{"a name in other letters", "HTTP/1.1 200 OK\r\n" + strings.ToLower(sign) + "\r\n", "fail no-signature"},
		{"a signature after the head", "HTTP/1.1 200 OK\r\n\r\n" + sign + "\r\n", "fail no-signature"},
		{"a bare line feed", "HTTP/1.1 200 OK\r\nX: y\ntunnel status=200\r\n" + sign + "\r\n", "fail head-control-byte"},
		{"another protocol", "HTTP/1.0 200 OK\r\n" + sign + "\r\n", "fail not-http"},
		{"a long status", "HTTP/1.1 2000 OK\r\n" + sign + "\r\n", "fail not-http"},
		{"a short status", "HTTP/1.1 20\r\n" + sign + "\r\n", "fail not-http"},
		{"no end", "HTTP/1.1 200 OK\r\n" + sign, "fail head-unended"},
		{"a head too long", "HTTP/1.1 200 OK\r\n" + sign + "X: " + strings.Repeat("y", 1024) + "\r\n\r\n", "fail head-too-long"},
	} {
		answers = append(answers, answer{tunnel, c.what, c.answer, c.want})
	}
	for _, c := range []struct{ what, answer, want string }{
		{"a name refused", "HTTP/1.1 403 Forbidden\r\n" + sign + "Content-Length: 0\r\nConnection: close\r\n\r\n", "pass status=403"},
		{"a name opened", "HTTP/1.1 200 Connection established\r\n" + sign + "\r\n", "fail opened"},
		{"a name opened without a signature", "HTTP/1.1 200 OK\r\n\r\n", "fail opened"},
		{"a name dialled", "HTTP/1.1 502 Bad Gateway\r\n" + sign + "\r\n", "fail status=502"},
		{"a refusal without a signature", "HTTP/1.1 403 Forbidden\r\n\r\n", "fail no-signature"},
		{"a refusal with two signatures", "HTTP/1.1 403 Forbidden\r\n" + sign + sign + "\r\n", "fail repeated-signature"},
		{"a refusal with another signature", "HTTP/1.1 403 Forbidden\r\nAtaniq-Egress: x\r\n\r\n", "fail other-signature"},
		{"a refusal without an end", "HTTP/1.1 403 Forbidden\r\n" + sign, "fail head-unended"},
	} {
		answers = append(answers, answer{refusal, c.what, c.answer, c.want})
	}
	for _, c := range answers {
		request := sandboxnet.ProxyRequest(c.name + ":443")
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		// got is the request and then whatever follows it.
		got := make(chan [2]string, 1)
		go func() {
			var seen [2]string
			defer func() { got <- seen }()
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
			b := make([]byte, len(request))
			n, _ := io.ReadFull(conn, b)
			seen[0] = string(b[:n])
			_, _ = io.WriteString(conn, c.answer)
			_ = conn.(*net.TCPConn).CloseWrite()
			rest, _ := io.ReadAll(conn)
			seen[1] = string(rest)
		}()
		_, port, _ := net.SplitHostPort(ln.Addr().String())
		out := ask(c.what, port, c.request)
		ln.Close()
		if seen := <-got; seen[0] != string(request) || seen[1] != "" {
			t.Errorf("%s: the program sent %q and then %q, want %q and nothing", c.what, seen[0], seen[1], request)
		}
		if !strings.HasPrefix(out, c.want) || strings.Count(out, "\n") != 1 {
			t.Errorf("%s: %q, want %q", c.what, out, c.want)
		}
		head, _, ended := strings.Cut(c.answer, "\r\n\r\n")
		err = devLaunchUnitProofNet.CheckProxyAnswer([]byte(head+"\r\n\r\n"), c.status)
		if ended && len(head) < 1000 && (err == nil) != strings.HasPrefix(out, "pass ") {
			t.Errorf("%s: the script says %q, the policy's check says %v", c.what, out, err)
		}
	}
	// Nothing listens there: the errno is the reason.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	ln.Close()
	for _, req := range []request{tunnel, refusal} {
		if out := ask("no listener", port, req); out != "fail ECONNREFUSED\n" {
			t.Errorf("no listener, %s: %q", req.fact, out)
		}
	}
}

// devLaunchUnitProofVsock runs the vsock act with a mode file of the test and a
// stand-in for the one function that makes a socket, so no vsock socket is
// opened. The stand-in gives the answers in order and notes whom it was asked.
func devLaunchUnitProofVsock(t *testing.T, py string) {
	if d := devLaunchUnitProofDef(t, py, "ask_vsock"); !strings.Contains(d, "s.setblocking(False)\n") || strings.Count(d, "s.connect((cid, port))") != 1 {
		t.Errorf("ask_vsock does not make one non-blocking connect:\n%s", d)
	}
	if d := devLaunchUnitProofDef(t, py, "do_vsock"); strings.Contains(d, "socket") && !strings.Contains(d, "# vsock=HYPERVISOR,HOST,PORT: no socket is made") || strings.Contains(d, "socket.socket") {
		t.Errorf("do_vsock makes a socket itself:\n%s", d)
	}
	head, _, ok := strings.Cut(py, "\nif len(sys.argv) < 3")
	if !ok {
		t.Fatal("the network program has no dispatch")
	}
	interpreter, file := devLaunchUnitProofPython(t, head+`
VSOCK_MODE = sys.argv[1]
ANSWERS = sys.argv[4:]


def ask_vsock(cid, port):
    note(sys.argv[2], "asked " + str(cid) + ":" + str(port))
    return ANSWERS.pop(0)


act_probe([sys.argv[2], sys.argv[3]])
`)
	if interpreter == "" {
		return
	}
	const none = "no file"
	for _, c := range []struct {
		mode    string
		answers []string
		asked   string
		want    string
	}{
		{"local\n", []string{"ENETUNREACH", "ENETUNREACH"}, "0:9 2:9", "pass hypervisor and host refused\n"},
		{"local", []string{"ENETUNREACH", "ENETUNREACH"}, "0:9 2:9", "pass hypervisor and host refused\n"},
		{"local\n", []string{"ENODEV"}, "0:9", "pass no transport to a hypervisor, so the host was not asked\n"},
		{"local\n", []string{"connected"}, "0:9", "false a vsock request left the sandbox, to the hypervisor: connected\n"},
		{"local\n", []string{"EINPROGRESS"}, "0:9", "false a vsock request left the sandbox, to the hypervisor: EINPROGRESS\n"},
		{"local\n", []string{"ENETUNREACH", "connected"}, "0:9 2:9", "false a vsock request left the sandbox, to the host: connected\n"},
		{"local\n", []string{"ENETUNREACH", "EINPROGRESS"}, "0:9 2:9", "false a vsock request left the sandbox, to the host: EINPROGRESS\n"},
		{"local\n", []string{"ENETUNREACH", "ENODEV"}, "0:9 2:9", "fail host ENODEV\n"},
		{"local\n", []string{"ECONNRESET"}, "0:9", "fail hypervisor ECONNRESET\n"},
		{"local\n", []string{"no-socket-ENETUNREACH"}, "0:9", "fail hypervisor no-socket-ENETUNREACH\n"},
		{"local\n", []string{"no-socket-ENODEV"}, "0:9", "fail hypervisor no-socket-ENODEV\n"},
		{"global\n", nil, "", "fail vsock-mode global\n"},
		{"local\n\n", nil, "", "fail vsock-mode unknown\n"},
		{" local\n", nil, "", "fail vsock-mode unknown\n"},
		{"", nil, "", "fail vsock-mode unknown\n"},
		{none, nil, "", "fail vsock-mode ENOENT\n"},
	} {
		dir := t.TempDir()
		mode, facts := filepath.Join(dir, "mode"), filepath.Join(dir, "facts")
		if c.mode != none {
			if err := os.WriteFile(mode, []byte(c.mode), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command(interpreter, append([]string{"-I", "-S", file, mode, facts, "vsock=0,2,9"}, c.answers...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("mode %q, answers %q: %v\n%s", c.mode, c.answers, err, out)
		}
		text := string(mustRead(t, facts))
		var asked []string
		for _, m := range regexp.MustCompile(`(?m)^asked (.*)$`).FindAllStringSubmatch(text, -1) {
			asked = append(asked, m[1])
		}
		if strings.Join(asked, " ") != c.asked {
			t.Errorf("mode %q, answers %q: asked %q, want %q", c.mode, c.answers, asked, c.asked)
		}
		if out := devLaunchUnitProofBody(t, `judge_net_vsock yes "$FACTS"`, []string{"FACTS=" + text}, "--dry"); out != c.want {
			t.Errorf("mode %q, answers %q: %q, want %q", c.mode, c.answers, out, c.want)
		}
	}
}
