package tests

// The checks of the names files of the managed layout (deploy/ai-host/names/)
// and of deploy/ai-host/svc-users/install.sh, the owner's install of that
// layout. No test runs install.sh with --run past its refusals: every run is
// --self-test, --dry, or a --run that is refused before it reads the host. No
// test opens a socket, runs systemd, sudo or root, or reads the host's
// accounts. The tests read internal/hostlayout and the Go constants with
// go/parser and never import them, but for one: the egress proxy's port,
// sandboxnet.EgressHostPort, which is no string constant.

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/netip"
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

	"ataniq/internal/leadsandbox/sandboxnet"
)

const (
	svcInstallNamesDir = "deploy/ai-host/names"
	svcInstallScript   = "deploy/ai-host/svc-users/install.sh"
	svcInstallSelfTest = "deploy/ai-host/svc-users/install-self-test"
	svcInstallGuide    = "deploy/ai-host/svc-users/INSTALL.md"
	svcInstallMyUid    = "my_uid() { id -u; }"
)

// svcInstallKey is one entry of the closed list of the names files: its NAME,
// the hostlayout field it comes from ("" for a kit value, "Mode" for the
// build's Mode constant) and the kind of its value.
type svcInstallKey struct {
	name, field, kind string
}

// svcInstallKeys is the closed list, in the order of the names files.
var svcInstallKeys = []svcInstallKey{
	{"MODE", "Mode", "mode"},
	{"LIB_DIR", "LibDir", "path"},
	{"CONFIG_DIR", "ConfigDir", "path"},
	{"MANAGED_CONFIG", "ManagedConfig", "path"},
	{"LAUNCHER_DIGESTS", "LauncherDigests", "path"},
	{"LAUNCHER_INSTANCES", "LauncherInstances", "path"},
	{"LAUNCHER_PROJECTS", "LauncherProjects", "path"},
	{"LAUNCHER_SOCK", "LauncherSock", "path"},
	{"HOME_GATE", "HomeGate", "path"},
	{"INSTANCE_RUN", "InstanceRun", "path"},
	{"RENDER_STATE", "RenderStateDir", "path"},
	{"RENDER_RUN", "RenderSocketDir", "path"},
	{"RENDER_OPERATOR_RUN", "RenderOperatorSocketDir", "path"},
	{"RENDER_WITNESS_STATE", "RenderWitnessStateDir", "path"},
	{"RENDER_WITNESS_RUN", "RenderWitnessSocketDir", "path"},
	{"RENDER_SIGNERS", "RenderSignersPath", "path"},
	{"RENDER_PACKS", "RenderPacksDir", "path"},
	{"RENDER_GATE_PEERS", "RenderGatePeersPath", "path"},
	{"DAEMON_EXE", "DaemonExe", "exe"},
	{"HOME_EXE", "HomeExe", "exe"},
	{"LAUNCHER_EXE", "LauncherExe", "exe"},
	{"HOLDER_EXE", "HolderExe", "exe"},
	{"RENDER_EXE", "RenderExe", "exe"},
	{"RENDER_WITNESS_EXE", "RenderWitnessExe", "exe"},
	{"PROBE_EXE", "ProbeExe", "exe"},
	{"HOOK_EXE", "HookExe", "exe"},
	{"DESK_EXE", "DeskExe", "exe"},
	{"DAEMON_USER", "DaemonUser", "account"},
	{"HOME_USER", "HomeUser", "account"},
	{"RENDER_USER", "RenderUser", "account"},
	{"RENDER_WITNESS_USER", "RenderWitnessUser", "account"},
	{"HOLDER_PREFIX", "HolderUserPrefix", "prefix"},
	{"WORKLOAD_PREFIX", "WorkloadUserPrefix", "prefix"},
	{"DESK_USER", "DeskUser", "account"},
	{"HOMEGATE_GROUP", "HomeGateGroup", "account"},
	{"LAUNCH_GROUP", "LaunchGroup", "account"},
	{"DESK_GROUP", "DeskGroup", "account"},
	{"RENDER_GATE_GROUP", "RenderGateGroup", "account"},
	{"SLICE_PREFIX", "SlicePrefix", "sliceprefix"},
	{"DAEMON_UNIT", "DaemonUnit", "service"},
	{"HOME_UNIT", "HomeUnit", "service"},
	{"LAUNCHER_UNIT", "LauncherUnit", "service"},
	{"LAUNCHER_SOCKET", "LauncherSocket", "socket"},
	{"RENDER_UNIT", "RenderUnit", "service"},
	{"RENDER_SOCKET_UNIT", "RenderSocketUnit", "socket"},
	{"RENDER_OPERATOR_SOCKET_UNIT", "RenderOperatorSocketUnit", "socket"},
	{"RENDER_WITNESS_UNIT", "RenderWitnessUnit", "service"},
	{"RENDER_WITNESS_SOCKET_UNIT", "RenderWitnessSocketUnit", "socket"},
	{"DESK_SOCKET_UNIT", "", "socket"},
	{"ADMIN_SOCKET_UNIT", "", "socket"},
	{"DAEMON_STATE", "", "path"},
	{"DAEMON_RUN", "", "path"},
	{"HOME_CONFIG", "", "path"},
	{"HOME_ROOT", "", "path"},
	{"HOME_RECORDS", "", "path"},
	{"RENDER_ANCHOR_RELAY_RUN", "RenderAnchorRelaySocketDir", "path"},
	{"RENDER_ANCHOR_PINS", "RenderAnchorPinsPath", "path"},
	{"RENDER_ANCHOR_RELAY_USER", "RenderAnchorRelayUser", "account"},
	{"RENDER_ANCHOR_RELAY_UNIT", "RenderAnchorRelayUnit", "service"},
	{"AUTHORITY_IP", "", "ip"},
	{"ANCHOR_LISTEN_PORT", "", "port"},
	{"RENDER_EGRESS_USER", "RenderEgressUser", "account"},
	{"RENDER_EGRESS_UNIT", "RenderEgressUnit", "service"},
	{"RENDER_EGRESS_SOCKET_UNIT", "RenderEgressSocketUnit", "socket"},
}

// svcInstallEntry is one entry of a names file as the test reads it.
type svcInstallEntry struct {
	line                int
	name, value, source string
}

var (
	svcInstallEntryLine = regexp.MustCompile(`^([A-Z][A-Z0-9_]*) ([!-~]+) # (hostlayout [A-Za-z]+|kit)$`)
	svcInstallName      = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	svcInstallService   = regexp.MustCompile(`^[a-z][a-z0-9-]*\.service$`)
	svcInstallSocket    = regexp.MustCompile(`^[a-z][a-z0-9-]*\.socket$`)
)

// svcInstallRefused are the bytes no value may hold (beside a blank).
const svcInstallRefused = "#'\"\\$`;&|<>*?[](){}~="

// svcInstallValueOK reports whether v is a value of the kind, by the test's
// own reading of the grammar.
func svcInstallValueOK(kind, v string) bool {
	if len(v) < 1 || len(v) > 255 || strings.ContainsAny(v, svcInstallRefused) {
		return false
	}
	for _, c := range []byte(v) {
		if c <= ' ' || c > '~' {
			return false
		}
	}
	switch kind {
	case "ip":
		a, err := netip.ParseAddr(v)
		return v == "SET_AUTHORITY_IP" || err == nil && a.Zone() == "" && a.IsGlobalUnicast()
	case "port":
		n, err := strconv.ParseUint(v, 10, 16)
		return err == nil && n > 0 && strconv.FormatUint(n, 10) == v
	case "mode":
		return v == "release" || v == "devlaunch"
	case "path":
		return strings.HasPrefix(v, "/") && v != "/" && filepath.Clean(v) == v && !strings.Contains(v, "//")
	case "account":
		return svcInstallName.MatchString(v) && len(v) <= 32
	case "prefix":
		return svcInstallName.MatchString(v) && len(v) <= 30
	case "sliceprefix":
		return svcInstallName.MatchString(v) && len(v) <= 30 && strings.HasSuffix(v, "-")
	case "service":
		return svcInstallService.MatchString(v)
	case "socket":
		return svcInstallSocket.MatchString(v)
	case "exe":
		return svcInstallName.MatchString(v)
	}
	return false
}

// svcInstallReadNames reads a names file by the test's own reading of the
// grammar and returns its entries by name; any break of the grammar fails the
// test.
func svcInstallReadNames(t *testing.T, rel string) map[string]svcInstallEntry {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), rel))
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > 8192 {
		t.Errorf("%s is larger than 8 KiB", rel)
	}
	if len(data) == 0 || data[len(data)-1] != '\n' {
		t.Fatalf("%s is empty or does not end in LF", rel)
	}
	for i, c := range data {
		if c != '\n' && (c < ' ' || c > '~') {
			t.Fatalf("%s: byte %d (%#x) is not printable ASCII", rel, i, c)
		}
	}
	kinds := map[string]string{}
	for _, k := range svcInstallKeys {
		kinds[k.name] = k.kind
	}
	out := map[string]svcInstallEntry{}
	for i, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		m := svcInstallEntryLine.FindStringSubmatch(line)
		if m == nil {
			t.Errorf("%s:%d is not NAME VALUE # SOURCE: %q", rel, i+1, line)
			continue
		}
		kind, ok := kinds[m[1]]
		if !ok {
			t.Errorf("%s:%d: unknown key %s", rel, i+1, m[1])
			continue
		}
		if _, dup := out[m[1]]; dup {
			t.Errorf("%s:%d: key %s twice", rel, i+1, m[1])
		}
		if !svcInstallValueOK(kind, m[2]) {
			t.Errorf("%s:%d: %s is not a value of kind %s", rel, i+1, m[2], kind)
		}
		out[m[1]] = svcInstallEntry{i + 1, m[1], m[2], m[3]}
	}
	return out
}

// svcInstallValues returns the values of a names file by name.
func svcInstallValues(t *testing.T, names string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for k, e := range svcInstallReadNames(t, svcInstallNamesDir+"/"+names) {
		out[k] = e.value
	}
	if names == "release.names" {
		out["AUTHORITY_IP"] = svcInstallSampleIP
	}
	return out
}

// svcInstallGoConst returns the string constant name of a Go file.
func svcInstallGoConst(t *testing.T, file, name string) string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root(t), file), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, s := range gd.Specs {
			vs := s.(*ast.ValueSpec)
			for i, n := range vs.Names {
				if n.Name != name || i >= len(vs.Values) {
					continue
				}
				if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
					v, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatal(err)
					}
					return v
				}
			}
		}
	}
	t.Fatalf("%s has no string constant %s", file, name)
	return ""
}

// svcInstallModes are the two names files with the table and the Mode
// constant each one is held to, and the golden folder of each.
var svcInstallModes = []struct {
	names, table, tableVar, modeFile, golden string
}{
	{"release.names", "internal/hostlayout/production.go", "production", "internal/hostlayout/layout_release.go", "release"},
	{"dev.names", "internal/hostlayout/layout_devlaunch.go", "dev", "internal/hostlayout/layout_devlaunch.go", "dev"},
}

func TestAiHostSvcInstall(t *testing.T) {
	t.Run("NamesFromHostLayout", svcInstallNamesFromHostLayout)
	t.Run("DevNamesDisjointFromRelease", svcInstallDevNamesDisjoint)
	t.Run("SocketNamesAgreeWithCode", svcInstallSocketNames)
	t.Run("EgressPortIsThePolicys", svcInstallEgressPort)
	t.Run("HostRulesFromHostLayout", svcInstallHostRules)
	t.Run("NamesFileRefusals", svcInstallNamesFileRefusals)
	t.Run("RenderNamesBad", svcInstallRenderNamesBad)
	t.Run("AnchorPeerAndPort", svcInstallAnchorPeerAndPort)
	t.Run("SelfTestPasses", svcInstallSelfTestPasses)
	t.Run("SelfTestRefusesRoot", svcInstallSelfTestRefusesRoot)
	t.Run("SelfTestCatchesDrift", svcInstallSelfTestCatchesDrift)
	t.Run("AccountCasesPass", svcInstallAccountCases)
	t.Run("AccountsReadOnce", svcInstallAccountsReadOnce)
	t.Run("NssCasesPass", svcInstallNssCases)
	t.Run("NssJudgedBeforeGetent", svcInstallNssBeforeGetent)
	t.Run("ChainCasesPass", svcInstallChainCases)
	t.Run("WritingPhasesCheckChains", svcInstallWritingPhasesCheckChains)
	t.Run("UnitGoldens", svcInstallUnitGoldens)
	t.Run("EgressUnitsSplitTheLists", svcInstallEgressLists)
	t.Run("DevGoldensAreReleaseWithDevNames", svcInstallDevGoldens)
	t.Run("VsockFilesAreForTheNextBoot", svcInstallVsockFiles)
	t.Run("TmpfilesGolden", svcInstallTmpfilesGolden)
	t.Run("GateFolderSetgidInTmpfiles", svcInstallGateSetgid)
	t.Run("TmpfilesAgreesWithSvcUsers", svcInstallTmpfilesAgree)
	t.Run("RenderSocketFoldersFromTmpfiles", svcInstallRenderSocketFolders)
	t.Run("RenderPacksFolderRootOwned", svcInstallRenderPacksFolder)
	t.Run("RenderOperatorSocketIsRoots", svcInstallRenderOperatorSocket)
	t.Run("RenderFamiliesAreTheTransports", svcInstallRenderFamilies)
	t.Run("RenderGatePeersFileIsTheOwners", svcInstallRenderGatePeers)
	t.Run("DeskSocketPassesSvcUsers", svcInstallDeskSocketPasses)
	t.Run("DryPrintsEveryStep", svcInstallDryPrintsEveryStep)
	t.Run("NoStartInDry", svcInstallNoStartInDry)
	t.Run("DryRefusesBadArguments", svcInstallDryRefusesBadArguments)
	t.Run("DevTrustPhaseRefused", svcInstallDevTrustRefused)
	t.Run("InstanceFileChecks", svcInstallInstanceFileChecks)
	t.Run("HomeKeyGrammar", svcInstallHomeKeyGrammar)
	t.Run("RejectedValueNeverPrinted", svcInstallRejectedValueNeverPrinted)
	t.Run("PrepareGoldenInputsPass", svcInstallPrepareGoldenInputsPass)
	t.Run("ProjectsFileChecks", svcInstallProjectsFileChecks)
	t.Run("TrustPhaseChecksManifest", svcInstallTrustManifest)
	t.Run("RunRefusedUnlessRoot", svcInstallRunRefusedUnlessRoot)
	t.Run("RunRefusesUntrusted", svcInstallRunRefusesUntrusted)
	t.Run("SourceRunsOnlyAllowedTools", svcInstallSource)
	t.Run("AgentRule", svcInstallAgentRule)
	t.Run("LeadRuleOnTheScratchMachine", svcInstallLeadRule)
	t.Run("GuidesNameTheKit", svcInstallGuides)
	t.Run("GuidesAgreeOnKeyEntry", svcInstallKeyEntryGuides)
	t.Run("NoPrivateNames", svcInstallNoPrivateNames)
	t.Run("ShellSyntax", svcInstallShellSyntax)
}

// --- the names files ------------------------------------------------------------

// Both names files hold exactly the closed list, each entry from its source:
// a hostlayout entry equals that field of the file's table (or the build's Mode
// constant), and only the nine kit keys are kit values. The script's own list
// of keys is the same list.
func svcInstallNamesFromHostLayout(t *testing.T) {
	for _, m := range svcInstallModes {
		rel := svcInstallNamesDir + "/" + m.names
		entries := svcInstallReadNames(t, rel)
		table := deskKitLayoutFields(t, m.table, m.tableVar)
		mode := svcInstallGoConst(t, m.modeFile, "Mode")
		if len(entries) != len(svcInstallKeys) {
			t.Errorf("%s has %d entries, want %d", rel, len(entries), len(svcInstallKeys))
		}
		kit := 0
		for _, k := range svcInstallKeys {
			e, ok := entries[k.name]
			if !ok {
				t.Errorf("%s has no entry %s", rel, k.name)
				continue
			}
			switch {
			case k.field == "":
				kit++
				if e.source != "kit" {
					t.Errorf("%s:%d: %s is a kit value, not %q", rel, e.line, k.name, e.source)
				}
			case e.source != "hostlayout "+k.field:
				t.Errorf("%s:%d: %s's source is %q, want hostlayout %s", rel, e.line, k.name, e.source, k.field)
			case k.field == "Mode":
				if e.value != mode {
					t.Errorf("%s:%d: MODE is %q, the build's Mode is %q", rel, e.line, e.value, mode)
				}
			default:
				v, ok := table[k.field]
				if !ok {
					t.Errorf("%s:%d: the table %s has no field %s", rel, e.line, m.tableVar, k.field)
				} else if v != e.value {
					t.Errorf("%s:%d: %s is %q, hostlayout %s.%s is %q", rel, e.line, k.name, e.value, m.tableVar, k.field, v)
				}
			}
		}
		if kit != 9 {
			t.Errorf("the closed list has %d kit keys, want 9", kit)
		}
	}
	// The script's list of keys: "key NAME:FIELD:KIND" lines, in order.
	var keys []string
	for _, l := range svcInstallCodeLines(t) {
		if k, ok := strings.CutPrefix(l, "key "); ok {
			keys = append(keys, k)
		}
	}
	var want []string
	for _, k := range svcInstallKeys {
		f := k.field
		if f == "" {
			f = "-"
		}
		want = append(want, k.name+":"+f+":"+k.kind)
	}
	if !slices.Equal(keys, want) {
		t.Errorf("the script's keys are\n%q\nwant\n%q", keys, want)
	}
}

// svcInstallDerived returns the names the kit derives from a names file: the
// top slice, the instance slice of the sample instance, and the names of the
// two tmpfiles files, the sysctl file and the two vsock files.
func svcInstallDerived(v map[string]string) []string {
	prefix := v["SLICE_PREFIX"]
	stem := strings.TrimSuffix(prefix, "-")
	return []string{
		stem + ".slice",
		prefix + svcUsersInst + ".slice",
		stem + ".conf",
		prefix + svcUsersInst + ".conf",
		"60-" + stem + "-yama.conf",
		"modules-load.d/60-" + stem + "-vsock.conf",
		"sysctl.d/60-" + stem + "-vsock.conf",
	}
}

// svcInstallUnder reports whether p is dir or lies below it, by component.
func svcInstallUnder(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir+"/")
}

// The dev names share nothing with the release names but the three shared
// executables: no value is equal, no dev path equals or lies under a release
// path or the reverse, no account, group, prefix, unit or derived name is
// equal across the two, and the dev run and state folders carry the dev mark.
func svcInstallDevNamesDisjoint(t *testing.T) {
	rel := svcInstallValues(t, "release.names")
	dev := svcInstallValues(t, "dev.names")
	shared := map[string]bool{"MODE": true, "PROBE_EXE": true, "HOOK_EXE": true, "DESK_EXE": true}
	var relPaths, devPaths, relNames, devNames []string
	for _, k := range svcInstallKeys {
		r, d := rel[k.name], dev[k.name]
		if !shared[k.name] && r == d {
			t.Errorf("%s is %q in both names files", k.name, r)
		}
		switch k.kind {
		case "path":
			relPaths = append(relPaths, r)
			devPaths = append(devPaths, d)
			if strings.HasPrefix(d, "/run/") && !strings.HasPrefix(d, "/run/ataniq-devlaunch-") {
				t.Errorf("the dev %s %s is not under /run/ataniq-devlaunch-", k.name, d)
			}
			if strings.HasPrefix(d, "/var/lib/") && !strings.HasPrefix(d, "/var/lib/ataniq-devlaunch-") {
				t.Errorf("the dev %s %s is not under /var/lib/ataniq-devlaunch-", k.name, d)
			}
		case "account", "prefix", "sliceprefix", "service", "socket":
			relNames = append(relNames, r)
			devNames = append(devNames, d)
		}
	}
	for _, d := range devPaths {
		for _, r := range relPaths {
			if svcInstallUnder(d, r) || svcInstallUnder(r, d) {
				t.Errorf("the dev path %s and the release path %s overlap", d, r)
			}
		}
	}
	relNames = append(relNames, svcInstallDerived(rel)...)
	devNames = append(devNames, svcInstallDerived(dev)...)
	for _, d := range devNames {
		if slices.Contains(relNames, d) {
			t.Errorf("the dev name %s is a release name", d)
		}
	}
}

// --- running the kit ----------------------------------------------------------------

// svcInstallRunIn runs a script with the test shell in a folder of its own,
// with a private HOME and TMPDIR that must be empty afterwards.
func svcInstallRunIn(t *testing.T, script string, args ...string) (string, int) {
	t.Helper()
	env := svcUsersEnv(t)
	cmd := exec.Command(testShPath, append([]string{script}, args...)...)
	cmd.Dir = t.TempDir()
	cmd.Env = env
	cmd.Stdin = strings.NewReader("")
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		exit, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("%s did not run: %v", script, err)
		}
		code = exit.ExitCode()
	}
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		if k != "HOME" && k != "TMPDIR" {
			continue
		}
		if ents, err := os.ReadDir(v); err != nil || len(ents) != 0 {
			t.Errorf("the run left something in %s: %v %v", k, ents, err)
		}
	}
	return string(out), code
}

// svcInstallRun runs the kit of the checkout.
func svcInstallRun(t *testing.T, args ...string) (string, int) {
	t.Helper()
	return svcInstallRunIn(t, filepath.Join(root(t), svcInstallScript), args...)
}

// The release golden uses an IPv6 benchmarking address in place of the shipped
// placeholder. Exercise the same owner edit for every successful release plan.
const svcInstallSampleIP = "2001:2::1"

func svcInstallNames(t *testing.T, names string) string {
	path := filepath.Join(root(t), svcInstallNamesDir, names)
	if names == "release.names" {
		data := string(mustRead(t, path))
		path = filepath.Join(t.TempDir(), names)
		svcInstallWrite(t, path, strings.Replace(data, "AUTHORITY_IP SET_AUTHORITY_IP ", "AUTHORITY_IP "+svcInstallSampleIP+" ", 1))
	}
	return path
}

// svcInstallDry runs --dry with a names file and fails the test unless it
// exits 0.
func svcInstallDry(t *testing.T, names string, args ...string) string {
	t.Helper()
	out, code := svcInstallRun(t, append([]string{"--dry", "--names", names}, args...)...)
	if code != 0 {
		t.Fatalf("--dry %v: exit %d\n%s", args, code, out)
	}
	return out
}

// svcInstallWithUid writes a copy of the kit, in a folder of its own, whose
// my_uid prints the given number, and returns its path.
func svcInstallWithUid(t *testing.T, uid string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), svcInstallScript))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), svcInstallMyUid); n != 1 {
		t.Fatalf("the script has %d lines %q, want 1", n, svcInstallMyUid)
	}
	mod := strings.Replace(string(data), svcInstallMyUid, "my_uid() { printf '"+uid+"\\n'; }", 1)
	path := filepath.Join(t.TempDir(), "install.sh")
	if err := os.WriteFile(path, []byte(mod), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// svcInstallStep is one step of a printed plan.
type svcInstallStep struct {
	id, target string
	lines      []string
}

// svcInstallPlan is a printed plan: its steps, its digest line, whether the
// digest is the SHA-256 of the plan's bytes, and the lines after it.
type svcInstallPlan struct {
	steps    []svcInstallStep
	digest   string
	digestOK bool
	after    []string
}

// svcInstallParse reads the plan of a --dry output.
func svcInstallParse(t *testing.T, out string) svcInstallPlan {
	t.Helper()
	var p svcInstallPlan
	start := strings.Index(out, "\nstep ")
	end := strings.Index(out, "\nplan sha256 ")
	if start < 0 || end < start {
		t.Fatalf("no plan in the output:\n%s", out)
	}
	body := out[start+1 : end+1]
	sum := sha256.Sum256([]byte(body))
	rest := out[end+1:]
	digestLine, after, _ := strings.Cut(rest, "\n")
	p.digest = strings.TrimPrefix(digestLine, "plan sha256 ")
	p.digestOK = p.digest == hex.EncodeToString(sum[:])
	p.after = strings.Split(strings.TrimSuffix(after, "\n"), "\n")
	for _, l := range strings.Split(strings.TrimSuffix(body, "\n"), "\n") {
		if s, ok := strings.CutPrefix(l, "step "); ok {
			id, target, _ := strings.Cut(s, " ")
			p.steps = append(p.steps, svcInstallStep{id: id, target: target})
			continue
		}
		if len(p.steps) == 0 || !strings.HasPrefix(l, "  ") {
			t.Fatalf("a plan line outside a step: %q", l)
		}
		p.steps[len(p.steps)-1].lines = append(p.steps[len(p.steps)-1].lines, l)
	}
	return p
}

// ids returns the step IDs of a plan in order.
func (p svcInstallPlan) ids() []string {
	var out []string
	for _, s := range p.steps {
		out = append(out, s.id)
	}
	return out
}

// files returns the file blocks of a plan: path to text.
func (p svcInstallPlan) files() map[string]string {
	out := map[string]string{}
	for _, s := range p.steps {
		path := ""
		var text strings.Builder
		for _, l := range s.lines {
			if f, ok := strings.CutPrefix(l, "  file: "); ok {
				path = strings.Fields(f)[0]
			} else if v, ok := strings.CutPrefix(l, "  | "); ok && path != "" {
				text.WriteString(v + "\n")
			}
		}
		if path != "" {
			out[path] = text.String()
		}
	}
	return out
}

// runs returns the run: lines of a plan.
func (p svcInstallPlan) runs() []string {
	var out []string
	for _, s := range p.steps {
		for _, l := range s.lines {
			if r, ok := strings.CutPrefix(l, "  run: "); ok {
				out = append(out, r)
			}
		}
	}
	return out
}

// --- the code the kit is held to -------------------------------------------------------

// Its descriptor names and broker socket name are the Go constants, and the
// release desk socket unit is the name both read-only kits check.
func svcInstallSocketNames(t *testing.T) {
	code := svcInstallCodeLines(t)
	for _, c := range []struct{ variable, file, constant string }{
		{"FD_BROKER", "cmd/ataniq-launcher/main.go", "brokerName"},
		{"FD_DESK", "internal/clientapi/desk_listen_linux.go", "deskFDName"},
		{"FD_ADMIN", "internal/clientapi/admin_socket_linux.go", "adminFDName"},
		{"BROKER_SOCK", "internal/launcher/names.go", "brokerSocketName"},
		{"FD_RENDER", "internal/renderbroker/ipc/socket_linux.go", "GateFDName"},
		{"FD_RENDER_OPERATOR", "internal/renderbroker/ipc/socket_linux.go", "OperatorFDName"},
		{"RENDER_SOCK", "cmd/ataniq-render/main_linux.go", "gateSocketName"},
		{"RENDER_OPERATOR_SOCK", "cmd/ataniq-render/main_linux.go", "operatorSocketName"},
		{"FD_EGRESS", "cmd/ataniq-render/egress_linux.go", "egressFDName"},
	} {
		want := c.variable + "=" + svcInstallGoConst(t, c.file, c.constant)
		if !slices.Contains(code, want) {
			t.Errorf("the script has no line %q (%s of %s)", want, c.constant, c.file)
		}
	}
	unit := svcInstallValues(t, "release.names")["DESK_SOCKET_UNIT"]
	for _, kit := range []string{svcUsersScript, "deploy/ai-host/desk/desk-kit.sh"} {
		data, err := os.ReadFile(filepath.Join(root(t), kit))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), unit) {
			t.Errorf("%s does not check the unit %s", kit, unit)
		}
	}
	if unit != "ataniqd-desk.socket" {
		t.Errorf("the release desk socket unit is %s", unit)
	}
}

// svcInstallAssigned returns the values the script's code lines assign to a
// variable at the start of a line.
func svcInstallAssigned(t *testing.T, variable string) []string {
	t.Helper()
	var out []string
	for _, l := range svcInstallCodeLines(t) {
		if v, ok := strings.CutPrefix(l, variable+"="); ok {
			out = append(out, v)
		}
	}
	return out
}

// svcInstallEgressListen is the address and port the egress proxy's socket
// unit listens on.
func svcInstallEgressListen() string {
	return "127.0.0.1:" + strconv.FormatUint(uint64(sandboxnet.EgressHostPort), 10)
}

// The script's port of the egress proxy is the network policy's constant.
func svcInstallEgressPort(t *testing.T) {
	want := []string{strconv.FormatUint(uint64(sandboxnet.EgressHostPort), 10)}
	if have := svcInstallAssigned(t, "EGRESS_HOST_PORT"); !slices.Equal(have, want) {
		t.Errorf("the script sets EGRESS_HOST_PORT to %q, sandboxnet.EgressHostPort is %q", have, want)
	}
}

// svcInstallMarkersBlock returns the L_MARKERS block of a script, from its
// comment line to the closing quote.
func svcInstallMarkersBlock(t *testing.T, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), rel))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	i := strings.Index(text, "# markers: hostlayout dev CheckHost, in its order\nL_MARKERS='\n")
	if i < 0 {
		t.Fatalf("%s has no L_MARKERS block", rel)
	}
	j := strings.Index(text[i:], "\n'\n")
	if j < 0 {
		t.Fatalf("%s: the L_MARKERS block is not closed", rel)
	}
	return text[i : i+j+3]
}

// svcInstallCheckHostMarkers returns the markers of hostlayout.CheckHost, in
// its order, as "file PATH" or "dir PATH" with the production values.
func svcInstallCheckHostMarkers(t *testing.T) []string {
	t.Helper()
	prod := deskKitLayoutFields(t, "internal/hostlayout/production.go", "production")
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root(t), "internal/hostlayout/layout_devlaunch.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != "CheckHost" {
			continue
		}
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			rs, ok := n.(*ast.RangeStmt)
			if !ok {
				return true
			}
			lit, ok := rs.X.(*ast.CompositeLit)
			if !ok {
				return true
			}
			for _, e := range lit.Elts {
				el, ok := e.(*ast.CompositeLit)
				if !ok || len(el.Elts) != 2 {
					t.Fatalf("a marker of CheckHost is not {name, folder}")
				}
				var name string
				switch v := el.Elts[0].(type) {
				case *ast.BasicLit:
					name, _ = strconv.Unquote(v.Value)
				case *ast.CallExpr:
					sel, ok := v.Args[0].(*ast.SelectorExpr)
					if !ok {
						t.Fatalf("a marker of CheckHost is not rel(production.FIELD)")
					}
					name = strings.TrimPrefix(prod[sel.Sel.Name], "/")
				}
				kind := "file"
				if id, ok := el.Elts[1].(*ast.Ident); ok && id.Name == "true" {
					kind = "dir"
				}
				out = append(out, kind+" "+name)
			}
			return false
		})
	}
	if len(out) != 9 {
		t.Fatalf("CheckHost has %d markers, want 9: %q", len(out), out)
	}
	return out
}

// The two host rules of --run are data held to their sources: L_MARKERS is
// the dev deploy kit's block byte for byte and names CheckHost's markers in
// order, L_DEV_RESIDUE is DevResidue, and no other code line names a fixed
// layout path.
func svcInstallHostRules(t *testing.T) {
	mine := svcInstallMarkersBlock(t, svcInstallScript)
	theirs := svcInstallMarkersBlock(t, "qualification/devlaunch/deploy-root.sh")
	if mine != theirs {
		t.Errorf("the L_MARKERS block differs from the deploy kit's:\n%s\nwant\n%s", mine, theirs)
	}
	var lines []string
	for _, l := range strings.Split(mine, "\n")[2:] {
		if l != "" && l != "'" {
			lines = append(lines, l)
		}
	}
	if want := svcInstallCheckHostMarkers(t); !slices.Equal(lines, want) {
		t.Errorf("the markers are\n%q\nCheckHost's are\n%q", lines, want)
	}
	residue := svcInstallGoFuncString(t, "internal/hostlayout/residue.go", "DevResidue")
	want := "L_DEV_RESIDUE=" + strings.TrimPrefix(residue, "/") + " # hostlayout DevResidue"
	code := svcInstallCodeLines(t)
	if !slices.Contains(code, want) {
		t.Errorf("the script has no line %q", want)
	}
	literal := regexp.MustCompile(`/etc/ataniq|/usr/lib/ataniq|/var/lib/ataniq|/run/ataniq|/authority-host`)
	inBlock := false
	for _, l := range code {
		if strings.HasPrefix(l, "L_MARKERS='") {
			inBlock = true
		}
		if !inBlock && l != want {
			if m := literal.FindString(l); m != "" {
				t.Errorf("a code line names the fixed path %s: %s", m, l)
			}
		}
		if inBlock && l == "'" {
			inBlock = false
		}
	}
}

// svcInstallGoFuncString returns the string a one-line Go function returns.
func svcInstallGoFuncString(t *testing.T, file, name string) string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root(t), file), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != name || len(fd.Body.List) != 1 {
			continue
		}
		if ret, ok := fd.Body.List[0].(*ast.ReturnStmt); ok && len(ret.Results) == 1 {
			if lit, ok := ret.Results[0].(*ast.BasicLit); ok {
				v, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				return v
			}
		}
	}
	t.Fatalf("%s has no function %s that returns a literal", file, name)
	return ""
}

// --- the names parser ------------------------------------------------------------------

// svcInstallBadCases are the names-bad cases, and the rule of the grammar each
// one breaks: the list covers every rule.
var svcInstallBadCases = map[string]string{
	"anchor-bad-port":              "ANCHOR_LISTEN_PORT requires a TCP port from 1 to 65535",
	"anchor-placeholder":           "AUTHORITY_IP requires a unicast IP literal",
	"anchor-unspecified":           "AUTHORITY_IP requires a unicast IP literal",
	"anchor-host-name":             "AUTHORITY_IP requires a unicast IP literal",
	"unknown-key":                  "a NAME of the closed list",
	"duplicate-key":                "each NAME once",
	"missing-key":                  "each NAME present",
	"relative-path":                "a path is absolute",
	"unclean-path":                 "a path is clean",
	"root-path":                    "a path is not /",
	"quote-in-value":               "no refused character",
	"blank-in-value":               "no blank in a value, single blanks",
	"bad-account":                  "an account name's form",
	"long-account":                 "an account name's length",
	"bad-unit-suffix":              "a unit's suffix is its key's",
	"slice-prefix-without-dash":    "SLICE_PREFIX ends in -",
	"crlf":                         "no CR",
	"tab":                          "no tab",
	"no-final-lf":                  "every line ends in LF",
	"bad-mode":                     "MODE is release or devlaunch",
	"no-source":                    "an entry has # SOURCE",
	"bad-source":                   "SOURCE is kit or hostlayout FIELD",
	"render-state-outside-var-lib": "a render state folder is a folder directly in /var/lib",
}

// Each names-bad case is refused by --dry with exactly its expected line, and
// no plan; the cases are exactly the list above.
func svcInstallNamesFileRefusals(t *testing.T) {
	dir := filepath.Join(root(t), svcInstallSelfTest, "names-bad")
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var have []string
	for _, e := range ents {
		have = append(have, e.Name())
	}
	var want []string
	for c := range svcInstallBadCases {
		want = append(want, c)
	}
	sort.Strings(want)
	if !slices.Equal(have, want) {
		t.Errorf("the names-bad cases are %q, want %q", have, want)
	}
	for _, c := range have {
		expected, err := os.ReadFile(filepath.Join(dir, c, "expected.txt"))
		if err != nil {
			t.Fatal(err)
		}
		out, code := svcInstallRun(t, "--dry", "--names", filepath.Join(dir, c, "names"), "--phase", "base")
		if code != 2 || out != string(expected) || strings.Contains(out, "\nstep ") || strings.HasPrefix(out, "step ") {
			t.Errorf("%s: exit %d, output\n%s\nwant exit 2 and\n%s", c, code, out, expected)
		}
	}
}

// Mutate complete names files so each case fails on the render key alone.
func svcInstallRenderNamesBad(t *testing.T) {
	release := string(mustRead(t, svcInstallNames(t, "release.names")))
	dev := string(mustRead(t, svcInstallNames(t, "dev.names")))
	relValues := svcInstallValues(t, "release.names")
	devValues := svcInstallValues(t, "dev.names")
	for _, k := range svcInstallKeys {
		if !strings.HasPrefix(k.name, "RENDER_") {
			continue
		}
		line := func(v string) string { return k.name + " " + v + " # hostlayout " + k.field + "\n" }
		r, d := line(relValues[k.name]), line(devValues[k.name])
		for _, tc := range []struct{ name, data, reason string }{
			{"missing", strings.Replace(release, r, "", 1), "no entry for key " + k.name},
			{"duplicate", dev + d, fmt.Sprintf("line %d: key %s appears twice", strings.Count(dev, "\n")+1, k.name)},
			{"release-in-dev", strings.Replace(dev, d, r, 1), k.name + " does not match MODE devlaunch"},
			{"dev-in-release", strings.Replace(release, r, d, 1), k.name + " does not match MODE release"},
		} {
			t.Run(k.name+"/"+tc.name, func(t *testing.T) {
				names := filepath.Join(t.TempDir(), "names")
				svcInstallWrite(t, names, tc.data)
				out, code := svcInstallRun(t, "--dry", "--names", names, "--phase", "base")
				want := "install.sh: refused: names file: " + tc.reason + "\n"
				if code != 2 || out != want {
					t.Errorf("exit %d, output %q, want exit 2 and %q", code, out, want)
				}
			})
		}
	}
}

func svcInstallAnchorPeerAndPort(t *testing.T) {
	raw := filepath.Join(root(t), svcInstallNamesDir, "release.names")
	if out, code := svcInstallRun(t, "--dry", "--names", raw, "--phase", "base"); code != 2 || !strings.Contains(out, "AUTHORITY_IP requires a unicast IP literal") {
		t.Fatalf("shipped release template: exit %d, %s", code, out)
	}
	for _, m := range svcInstallModes {
		data := string(mustRead(t, svcInstallNames(t, m.names)))
		values := svcInstallValues(t, m.names)
		check := func(key, value, change string, ok bool) {
			t.Helper()
			line := key + " " + values[key] + " # kit\n"
			edited := strings.Replace(data, line, change, 1)
			path := filepath.Join(t.TempDir(), "names")
			svcInstallWrite(t, path, edited)
			out, code := svcInstallRun(t, "--dry", "--names", path, "--phase", "base")
			if ok {
				if code != 0 || !strings.Contains(out, "IPAddressAllow="+value+"\n") {
					t.Errorf("%s %s: exit %d: %s", m.names, value, code, out)
				}
			} else if code != 2 || !strings.Contains(out, key) || strings.Contains(out, "\nstep ") {
				t.Errorf("%s %s %q: exit %d: %s", m.names, key, value, code, out)
			}
		}
		for _, key := range []string{"AUTHORITY_IP", "ANCHOR_LISTEN_PORT"} {
			line := key + " " + values[key] + " # kit\n"
			check(key, "missing", "", false)
			check(key, "duplicate", line+line, false)
		}
		for _, addr := range []string{"0.0.0.0", "::", "0:0:0:0:0:0:0:0", "192.0.2.256", "192.0.2.1/32", "ff02::1", "fe80::1%eth0", "2001:::1", "2001:2::1::2", "::ffff:c000:201", "::ffff:192.0.2.1", "2001:2:0:0:0:0:0:0:1"} {
			check("AUTHORITY_IP", addr, "AUTHORITY_IP "+addr+" # kit\n", false)
		}
		for _, addr := range []string{"192.0.2.9", "198.51.100.8", "203.0.113.7", "2001:0DB8:0:0:0:0:0:7", "2001:db8::192.0.2.1"} {
			check("AUTHORITY_IP", addr, "AUTHORITY_IP "+addr+" # kit\n", m.golden == "dev")
		}
		for _, addr := range []string{"198.18.0.1", "2001:2::8", "2001:2::192.0.2.1"} {
			check("AUTHORITY_IP", addr, "AUTHORITY_IP "+addr+" # kit\n", true)
		}
		for _, port := range []string{"0", "65536", "09443", "-1", "https"} {
			check("ANCHOR_LISTEN_PORT", port, "ANCHOR_LISTEN_PORT "+port+" # kit\n", false)
		}
	}
}

// --- the self-test ---------------------------------------------------------------------

// svcInstallGoldenFiles are the golden files of each mode, by mode.
var svcInstallGoldenFiles = map[string][]string{
	"release": {
		"etc/systemd/system/ataniq.slice", "etc/systemd/system/ataniq-0123456789abcdef.slice",
		"etc/systemd/system/ataniq-home.service", "etc/systemd/system/ataniq-launcher.socket",
		"etc/systemd/system/ataniq-launcher.service", "etc/systemd/system/ataniqd-desk.socket",
		"etc/systemd/system/ataniqd-admin.socket", "etc/systemd/system/ataniqd.service",
		"etc/systemd/system/ataniq-render.socket", "etc/systemd/system/ataniq-render-operator.socket", "etc/systemd/system/ataniq-render.service",
		"etc/systemd/system/ataniq-render-witness.socket", "etc/systemd/system/ataniq-render-witness.service",
		"etc/systemd/system/ataniq-render-anchor-relay.service",
		"etc/systemd/system/ataniq-render-egress.socket", "etc/systemd/system/ataniq-render-egress.service",
		"etc/tmpfiles.d/ataniq.conf", "etc/tmpfiles.d/ataniq-0123456789abcdef.conf",
		"etc/sysctl.d/60-ataniq-yama.conf",
		"etc/modules-load.d/60-ataniq-vsock.conf", "etc/sysctl.d/60-ataniq-vsock.conf",
	},
	"dev": {
		"etc/systemd/system/ataniq-dev.slice", "etc/systemd/system/ataniq-dev-0123456789abcdef.slice",
		"etc/systemd/system/ataniq-dev-home.service", "etc/systemd/system/ataniq-dev-launcher.socket",
		"etc/systemd/system/ataniq-dev-launcher.service", "etc/systemd/system/ataniq-dev-desk.socket",
		"etc/systemd/system/ataniq-dev-admin.socket", "etc/systemd/system/ataniq-dev-daemon.service",
		"etc/systemd/system/ataniq-dev-render.socket", "etc/systemd/system/ataniq-dev-render-operator.socket", "etc/systemd/system/ataniq-dev-render.service",
		"etc/systemd/system/ataniq-dev-render-witness.socket", "etc/systemd/system/ataniq-dev-render-witness.service",
		"etc/systemd/system/ataniq-dev-render-anchor-relay.service",
		"etc/systemd/system/ataniq-dev-render-egress.socket", "etc/systemd/system/ataniq-dev-render-egress.service",
		"etc/tmpfiles.d/ataniq-dev.conf", "etc/tmpfiles.d/ataniq-dev-0123456789abcdef.conf",
		"etc/sysctl.d/60-ataniq-dev-yama.conf",
		"etc/modules-load.d/60-ataniq-dev-vsock.conf", "etc/sysctl.d/60-ataniq-dev-vsock.conf",
	},
}

var svcInstallSelfTestOK = regexp.MustCompile(`^self-test: ok, (\d+) checks; it read only the kit's own files, in place, ran nothing on the host and wrote nothing$`)

// The self-test passes on the checkout, unprivileged, names both modes and
// counts at least the golden files and the names-bad cases.
func svcInstallSelfTestPasses(t *testing.T) {
	svcUsersUnprivileged(t)
	out, code := svcInstallRun(t, "--self-test")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	m := svcInstallSelfTestOK.FindStringSubmatch(lines[len(lines)-1])
	if code != 0 || m == nil {
		t.Fatalf("--self-test: exit %d\n%s", code, out)
	}
	n, _ := strconv.Atoi(m[1])
	if min := len(svcInstallGoldenFiles["release"]) + len(svcInstallGoldenFiles["dev"]) + len(svcInstallBadCases) + len(svcInstallAccountPass) + len(svcInstallAccountRefused) + len(svcInstallChainPass) + len(svcInstallChainRefused); n < min {
		t.Errorf("the self-test made %d checks, want at least %d", n, min)
	}
	for _, w := range []string{"self-test: ok names release (MODE release)", "self-test: ok names dev (MODE devlaunch)"} {
		if !slices.Contains(lines, w) {
			t.Errorf("the self-test does not say %q", w)
		}
	}
	if strings.Contains(out, "FAIL") {
		t.Errorf("a FAIL line:\n%s", out)
	}
}

// The self-test refuses root before it reads anything: a copy whose my_uid
// says 0, with no kit beside it, refuses; and the real script as root.
func svcInstallSelfTestRefusesRoot(t *testing.T) {
	out, code := svcInstallRunIn(t, svcInstallWithUid(t, "0"), "--self-test")
	if code != 2 || !strings.Contains(out, "--self-test runs unprivileged") || strings.Contains(out, "self-test: ") || strings.Contains(out, "FAIL") {
		t.Errorf("as uid 0: exit %d\n%s", code, out)
	}
	if os.Geteuid() == 0 {
		out, code := svcInstallRun(t, "--self-test")
		if code != 2 || !strings.Contains(out, "--self-test runs unprivileged") {
			t.Errorf("as root: exit %d\n%s", code, out)
		}
	}
}

// svcInstallAccountPass are the account cases that pass, with their outcome;
// svcInstallAccountRefused the ones the judges refuse, with the words their
// text must hold. Together they are exactly the folders of
// install-self-test/accounts/.
var svcInstallAccountPass = map[string]string{
	"absent":             "state do",
	"clean":              "state already",
	"clean-daemon":       "state already",
	"group-absent":       "state do",
	"group-clean":        "state already",
	"desk-group-members": "state already",
}

var svcInstallAccountRefused = map[string]string{
	"group-without-account": "without its account",
	"shared-uid":            "user number 990",
	"uid-zero":              "user number 0",
	"dynamic-uid":           "61184 to 65519",
	"shared-gid":            "group number",
	"other-primary":         "primary group",
	"own-group-member":      "lists sample-login",
	"twice":                 "more than once",
	"login-shell":           "login shell",
	"wrong-groups":          "in the groups",
	"group-extra-member":    "lists sample-login",
	"group-shared-gid":      "group number",
	"group-gid-zero":        "group number 0",
}

// The self-test judges the nineteen account cases of install-self-test/
// accounts/, each by name, and the folder holds those and no other: the
// finding that an account sharing its user number with another was accepted
// as already there.
func svcInstallAccountCases(t *testing.T) {
	svcUsersUnprivileged(t)
	dir := filepath.Join(root(t), svcInstallSelfTest, "accounts")
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var have []string
	for _, e := range ents {
		have = append(have, e.Name())
	}
	var want []string
	for c := range svcInstallAccountPass {
		want = append(want, c)
	}
	for c := range svcInstallAccountRefused {
		want = append(want, c)
	}
	sort.Strings(want)
	if !slices.Equal(have, want) || len(want) != 19 {
		t.Fatalf("the account cases are %q, want the nineteen %q", have, want)
	}
	out, code := svcInstallRun(t, "--self-test")
	if code != 0 || strings.Contains(out, "FAIL") {
		t.Fatalf("--self-test: exit %d\n%s", code, out)
	}
	lines := strings.Split(out, "\n")
	n := 0
	for _, l := range lines {
		if strings.HasPrefix(l, "self-test: ok account ") {
			n++
		}
	}
	if n != 19 {
		t.Errorf("%d account lines, want 19", n)
	}
	for _, c := range want {
		if !slices.Contains(lines, "self-test: ok account "+c) {
			t.Errorf("the self-test does not say it judged the account case %s", c)
		}
		data, err := os.ReadFile(filepath.Join(dir, c, "expected.txt"))
		if err != nil {
			t.Fatal(err)
		}
		text := strings.TrimSuffix(string(data), "\n")
		if outcome, ok := svcInstallAccountPass[c]; ok {
			if text != outcome {
				t.Errorf("%s: expected.txt is %q, want %q", c, text, outcome)
			}
		} else if !strings.HasPrefix(text, "refused: ") || strings.Contains(text, "\n") || !strings.Contains(text, svcInstallAccountRefused[c]) {
			t.Errorf("%s: expected.txt is %q, want a refusal that holds %q", c, text, svcInstallAccountRefused[c])
		}
	}
}

// getent runs in one place, host_db, which --run's plan calls once and --dry
// and --self-test never; the judges and the functions that call them read the
// two databases and nothing of the host.
func svcInstallAccountsReadOnce(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(root(t), svcInstallScript))
	if err != nil {
		t.Fatal(err)
	}
	lexed, _ := svcInstallLex(string(data))
	ran := false
	for _, c := range svcInstallCommands(lexed) {
		if c[1] == "getent" {
			ran = true
			if c[0] != "host_db" {
				t.Errorf("getent runs in %s, not in host_db", c[0])
			}
		}
	}
	if !ran {
		t.Error("the command scan did not see getent")
	}
	for _, f := range []string{"host_db"} {
		body := svcInstallFunc(t, f)
		if !strings.Contains(body, "getent passwd") || !strings.Contains(body, "getent group") {
			t.Errorf("%s does not read both databases:\n%s", f, body)
		}
	}
	// host_db is called from build_plan only, once, on the line that tests RUN.
	calls := 0
	for _, c := range svcInstallCommands(lexed) {
		if c[1] == "host_db" {
			calls++
			if c[0] != "build_plan" {
				t.Errorf("%s calls host_db", c[0])
			}
		}
	}
	if calls != 1 {
		t.Errorf("host_db is called %d times, want once", calls)
	}
	if !strings.Contains(svcInstallFunc(t, "build_plan"), "\n  "+`[ "$RUN" = 0 ] || host_db`+"\n") {
		t.Error(`build_plan does not call host_db on the line [ "$RUN" = 0 ] || host_db`)
	}
	for _, f := range []string{"judge_account", "judge_group", "state_account", "state_group", "need_accounts", "need_ids", "pw_ids", "judge_answer", "prog_account", "prog_group", "prog_db"} {
		body := svcInstallFunc(t, f)
		for _, l := range strings.Split(body, "\n") {
			if strings.HasPrefix(strings.TrimSpace(l), "#") {
				continue
			}
			for _, bad := range []string{"getent", "stat "} {
				if strings.Contains(l, bad) {
					t.Errorf("%s, which reads the databases only, names %s: %s", f, bad, l)
				}
			}
		}
	}
	for _, f := range []string{"dry_main", "self_test", "st_accounts"} {
		if strings.Contains(svcInstallFunc(t, f), "host_db") {
			t.Errorf("%s calls host_db", f)
		}
	}
}

// svcInstallNssPass and svcInstallNssRefused are the nss cases of
// install-self-test/nss/: the six that pass (expected.txt is ok) and the nine
// the host rule refuses, each with the fragment its one refusal line must hold.
// Together they are exactly the folders there.
var svcInstallNssPass = []string{"comments-and-blanks", "files-only", "files-systemd", "group-merge-action", "initgroups-files", "other-databases-ignored"}

var svcInstallNssRefused = map[string]string{
	"sss-first":       "the source sss for passwd",
	"ldap-group":      "the source ldap for group",
	"compat":          "the source compat for passwd",
	"initgroups-sss":  "the source sss for initgroups",
	"no-group-line":   "no group line",
	"no-source":       "no source for passwd",
	"unclosed-action": "for group that is not a source word",
	"not-a-word":      "for passwd that is not a source word",
	"empty":           "no passwd line",
}

// The self-test judges the fifteen nsswitch.conf cases, each by name: the kit
// judges accounts and groups from what getent lists, so a host whose passwd,
// group or initgroups line names a source other than files and systemd is
// refused, and the refusal names only a word that passed the word rule.
func svcInstallNssCases(t *testing.T) {
	svcUsersUnprivileged(t)
	dir := filepath.Join(root(t), svcInstallSelfTest, "nss")
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var have []string
	for _, e := range ents {
		have = append(have, e.Name())
	}
	want := slices.Clone(svcInstallNssPass)
	for c := range svcInstallNssRefused {
		want = append(want, c)
	}
	sort.Strings(want)
	if !slices.Equal(have, want) || len(want) != 15 {
		t.Fatalf("the nss cases are %q, want the fifteen %q", have, want)
	}
	out, code := svcInstallRun(t, "--self-test")
	if code != 0 || strings.Contains(out, "FAIL") {
		t.Fatalf("--self-test: exit %d\n%s", code, out)
	}
	lines := strings.Split(out, "\n")
	for _, c := range want {
		if !slices.Contains(lines, "self-test: ok nss "+c) {
			t.Errorf("the self-test does not say it judged the nss case %s", c)
		}
		for _, f := range []string{"nsswitch.conf", "expected.txt"} {
			data, err := os.ReadFile(filepath.Join(dir, c, f))
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(data, []byte("\r")) {
				t.Errorf("%s/%s holds a CR byte", c, f)
			}
			if f == "nsswitch.conf" && len(data) > 0 && data[len(data)-1] != '\n' {
				t.Errorf("%s/%s does not end with an LF", c, f)
			}
		}
		data, err := os.ReadFile(filepath.Join(dir, c, "expected.txt"))
		if err != nil {
			t.Fatal(err)
		}
		text := strings.TrimSuffix(string(data), "\n")
		if frag, ok := svcInstallNssRefused[c]; ok {
			if !strings.HasPrefix(text, "refused: host: nsswitch.conf ") || strings.Contains(text, "\n") || !strings.Contains(text, frag) || !strings.HasSuffix(text, "; nothing changed") {
				t.Errorf("%s: expected.txt is %q, want a nsswitch refusal that holds %q", c, text, frag)
			}
			if c == "not-a-word" && strings.Contains(text, "files,systemd") {
				t.Errorf("%s: the refusal prints the word it refused: %q", c, text)
			}
		} else if text != "ok" {
			t.Errorf("%s: expected.txt is %q, want ok", c, text)
		}
	}
}

// The name service file is read and judged in host_db, before the first
// getent, once, and judge_nss reads its argument only.
func svcInstallNssBeforeGetent(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(root(t), svcInstallScript))
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	if n := strings.Count(src, "\nNSSWITCH=/etc/nsswitch.conf\n"); n != 1 {
		t.Errorf("the script has %d lines NSSWITCH=/etc/nsswitch.conf, want 1", n)
	}
	lexed, _ := svcInstallLex(src)
	reads := 0
	for _, c := range svcInstallCommands(lexed) {
		switch c[1] {
		case "judge_nss":
			if c[0] != "host_db" && c[0] != "st_nss" {
				t.Errorf("%s calls judge_nss: only host_db and the self-test's st_nss may", c[0])
			}
		case "rd":
			if c[0] == "host_db" {
				reads++
			}
		}
	}
	if reads == 0 {
		t.Error(`host_db does not run rd "$NSSWITCH"`)
	}
	if n := strings.Count(src, `rd "$NSSWITCH"`); n != 1 {
		t.Errorf(`the script has %d uses of rd "$NSSWITCH", want 1 (in host_db)`, n)
	}
	body := svcInstallFunc(t, "host_db")
	rdAt, judgeAt, getentAt := strings.Index(body, `rd "$NSSWITCH"`), strings.Index(body, "judge_nss"), strings.Index(body, "getent passwd")
	if rdAt < 0 || judgeAt < 0 || getentAt < 0 || !(rdAt < judgeAt && judgeAt < getentAt) {
		t.Errorf("host_db does not read nsswitch.conf, judge it, then run getent (at %d, %d, %d):\n%s", rdAt, judgeAt, getentAt, body)
	}
	if !strings.Contains(body, "cannot be read: nothing changed") {
		t.Error("host_db has no refusal for an nsswitch.conf that cannot be read")
	}
	for _, l := range strings.Split(svcInstallFunc(t, "judge_nss"), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		for _, bad := range []*regexp.Regexp{regexp.MustCompile(`(^|[^A-Za-z_])(rd|cat|getent|stat)([^A-Za-z_]|$)`), regexp.MustCompile(`\$NSSWITCH|\$\{NSSWITCH`)} {
			if bad.MatchString(l) {
				t.Errorf("judge_nss, which reads its argument only, has: %s", l)
			}
		}
	}
	if strings.Contains(svcInstallFunc(t, "st_nss"), "host_db") {
		t.Error("st_nss calls host_db")
	}
}

// svcInstallChainPass are the chain cases that pass; svcInstallChainRefused
// the ones the judge refuses, with the words their text must hold. Together
// they are exactly the folders of install-self-test/chains/.
var svcInstallChainPass = []string{"source-clean", "dest-clean", "dest-planned-parent", "dest-missing-planned"}

var svcInstallChainRefused = map[string]string{
	"source-writable-ancestor": "/srv",
	"source-user-ancestor":     "/srv",
	"source-link-ancestor":     "/srv is a link",
	"source-sticky-tmp":        "/tmp",
	"source-folder-writable":   "/srv/kit",
	"source-missing":           "/srv/kit is missing",
	"dest-writable-lib":        "/usr/lib/ataniq",
	"dest-writable-ancestor":   "/usr",
	"dest-link-ancestor":       "/etc/systemd is a link",
	"dest-file-ancestor":       "/etc/ataniq is not a folder",
	"dest-user-parent":         "/var/lib/ataniq-home",
	"dest-missing-unplanned":   "run phase base first",
	"facts-off-path":           "do not follow the path",
}

// The self-test judges the seventeen folder-chain cases of install-self-test/
// chains/, each by name, and the folder holds those and no other: a writable
// folder above an input or a destination, a link, a user's folder and the
// sticky /tmp are refused, a folder an earlier step plans passes.
func svcInstallChainCases(t *testing.T) {
	svcUsersUnprivileged(t)
	dir := filepath.Join(root(t), svcInstallSelfTest, "chains")
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var have []string
	for _, e := range ents {
		have = append(have, e.Name())
	}
	want := slices.Clone(svcInstallChainPass)
	for c := range svcInstallChainRefused {
		want = append(want, c)
	}
	sort.Strings(want)
	if !slices.Equal(have, want) || len(want) != 17 {
		t.Fatalf("the chain cases are %q, want the seventeen %q", have, want)
	}
	out, code := svcInstallRun(t, "--self-test")
	if code != 0 || strings.Contains(out, "FAIL") {
		t.Fatalf("--self-test: exit %d\n%s", code, out)
	}
	lines := strings.Split(out, "\n")
	n := 0
	for _, l := range lines {
		if strings.HasPrefix(l, "self-test: ok chain ") {
			n++
		}
	}
	if n != 17 {
		t.Errorf("%d chain lines, want 17", n)
	}
	for _, c := range want {
		if !slices.Contains(lines, "self-test: ok chain "+c) {
			t.Errorf("the self-test does not say it judged the chain case %s", c)
		}
		data, err := os.ReadFile(filepath.Join(dir, c, "expected.txt"))
		if err != nil {
			t.Fatal(err)
		}
		text := strings.TrimSuffix(string(data), "\n")
		if slices.Contains(svcInstallChainPass, c) {
			if text != "ok" {
				t.Errorf("%s: expected.txt is %q, want ok", c, text)
			}
		} else if !strings.HasPrefix(text, "refused: ") || strings.Contains(text, "\n") || !strings.Contains(text, svcInstallChainRefused[c]) {
			t.Errorf("%s: expected.txt is %q, want a refusal that holds %q", c, text, svcInstallChainRefused[c])
		}
	}
}

// svcInstallCommandsIn returns the command words of the script's function, in
// order.
func svcInstallCommandsIn(t *testing.T, fn string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), svcInstallScript))
	if err != nil {
		t.Fatal(err)
	}
	lexed, _ := svcInstallLex(string(data))
	var out []string
	for _, c := range svcInstallCommands(lexed) {
		if c[0] == fn {
			out = append(out, c[1])
		}
	}
	return out
}

// Every writing step checks the whole chain of folders above its destination,
// phase trust checks the trust root's chain again before its first
// executable, an input of --run is checked through its whole chain after the
// file itself, and chain_facts is the one new place that reads a path's owner
// and mode.
func svcInstallWritingPhasesCheckChains(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(root(t), svcInstallScript))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "parent_ok") {
		t.Error("the script still names parent_ok, which checked the parent folder only")
	}
	for _, f := range []string{"state_folder", "state_file", "state_exe", "state_tmpfiles"} {
		if !slices.Contains(svcInstallCommandsIn(t, f), "dest_chain") {
			t.Errorf("%s does not call dest_chain", f)
		}
	}
	for _, f := range []string{"trust_dir", "dest_chain"} {
		cmds := svcInstallCommandsIn(t, f)
		if !slices.Contains(cmds, "chain_facts") || !slices.Contains(cmds, "judge_chain") {
			t.Errorf("%s does not walk the chain: %q", f, cmds)
		}
	}
	in := svcInstallCommandsIn(t, "trust_input")
	if tf, ab := slices.Index(in, "trust_file"), slices.Index(in, "abs_of"); tf < 0 || ab < 0 || tf > ab || !slices.Contains(in, "trust_dir") {
		t.Errorf("trust_input does not call trust_file, then abs_of, then trust_dir: %q", in)
	}
	plan := svcInstallFunc(t, "plan_trust")
	trav := strings.Index(plan, `traverse 'the launcher and the holder walk it' "$N_LIB_DIR" 1`)
	if exe := strings.Index(plan, "state_exe"); trav < 0 || exe < 0 || trav > exe {
		t.Errorf("plan_trust does not traverse the trust root before its first state_exe:\n%s", plan)
	}
	// The functions that call stat: the ones that did before the chains, and
	// chain_facts for the chain of a folder; trust_dir no longer does.
	before := []string{"read_text", "trust_file", "mode_of", "host_rules", "traverse", "folder_is", "state_file", "state_exe", "st_cmp"}
	data2, _ := svcInstallLex(string(data))
	seen := map[string]bool{}
	for _, c := range svcInstallCommands(data2) {
		if c[1] != "stat" {
			continue
		}
		seen[c[0]] = true
		if c[0] != "chain_facts" && !slices.Contains(before, c[0]) {
			t.Errorf("%s calls stat; only chain_facts is new", c[0])
		}
	}
	if !seen["chain_facts"] || seen["trust_dir"] {
		t.Errorf("stat is called in %v: chain_facts must call it and trust_dir not", seen)
	}
	// --dry of the trust phase prints the traverse step between the manifest
	// and the executables, and the digests file last.
	names := svcInstallNames(t, "release.names")
	_, _, release := svcInstallInputs(t, svcInstallValues(t, "release.names"))
	out := svcInstallDry(t, names, "--phase", "trust", "--release", release)
	want := []string{"trust.manifest", "trust.traverse"}
	for _, n := range svcInstallExes {
		want = append(want, "trust.exe."+n)
	}
	want = append(want, "trust.file.digests")
	p := svcInstallParse(t, out)
	if !slices.Equal(p.ids(), want) {
		t.Errorf("the trust plan's steps are %q, want %q", p.ids(), want)
	}
	if p.steps[1].target != "folders" || !strings.Contains(strings.Join(p.steps[1].lines, "\n"), "/usr/lib/ataniq") {
		t.Errorf("trust.traverse is %+v", p.steps[1])
	}
}

// svcInstallHomeKeyOK is the grammar of the home key as the launcher applies it,
// built from Go's own decoder: "ssh-ed25519 " and the text, with no comment,
// which strict standard base64 decodes to the 51 bytes of an ssh-ed25519 public
// key blob (the 19-byte header and 32 key bytes).
func svcInstallHomeKeyOK(v string) bool {
	text, ok := strings.CutPrefix(v, "ssh-ed25519 ")
	if !ok {
		return false
	}
	blob, err := base64.StdEncoding.Strict().DecodeString(text)
	return err == nil && len(blob) == 51 && bytes.HasPrefix(blob, svcInstallKeyHeader(0x20))
}

// svcInstallKeyHeader is the blob header of an ssh-ed25519 key: the string
// "ssh-ed25519" and the length of the key bytes, here n.
func svcInstallKeyHeader(n byte) []byte {
	h := binary.BigEndian.AppendUint32(nil, 11)
	h = append(h, "ssh-ed25519"...)
	return binary.BigEndian.AppendUint32(h, uint32(n))
}

// The home key of the instance file is checked in the form the launcher takes:
// each value below is accepted by --dry exactly when Go's strict base64 reads
// it as the 51-byte blob of an ssh-ed25519 key and no comment follows.
func svcInstallHomeKeyGrammar(t *testing.T) {
	sample := make([]byte, 32)
	for i := range sample {
		sample[i] = byte(i)
	}
	ff := bytes.Repeat([]byte{0xff}, 32)
	enc := func(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
	blob := func(key []byte) []byte { return append(svcInstallKeyHeader(0x20), key...) }
	valid := enc(blob(sample))
	validFF := enc(blob(ff))
	golden, err := os.ReadFile(filepath.Join(root(t), "qualification/devlaunch/prepare-self-test/golden/full/0123456789abcdef.conf"))
	if err != nil {
		t.Fatal(err)
	}
	goldenKey := ""
	for _, l := range strings.Split(string(golden), "\n") {
		if v, ok := strings.CutPrefix(l, "home-key ssh-ed25519 "); ok {
			goldenKey = v
		}
	}
	if goldenKey == "" {
		t.Fatal("the prepare golden has no home-key line")
	}
	blob0x21 := append(svcInstallKeyHeader(0x21), sample...)
	cases := []struct{ name, value string }{
		{"sample bytes 0x00 to 0x1f", "ssh-ed25519 " + valid},
		{"all 0xff", "ssh-ed25519 " + validFF},
		{"the prepare golden's", "ssh-ed25519 " + goldenKey},
		{"with a comment", "ssh-ed25519 " + valid + " sample@example"},
		{"with a trailing blank and comment", "ssh-ed25519 " + valid + " "},
		{"padded (50 bytes)", "ssh-ed25519 " + enc(blob(sample)[:50])},
		{"one character short", "ssh-ed25519 " + valid[:67]},
		{"one character long", "ssh-ed25519 " + valid + "A"},
		{"ssh-rsa", "ssh-rsa " + valid},
		{"header length byte 0x21", "ssh-ed25519 " + enc(blob0x21)},
		{"base64url characters", "ssh-ed25519 " + strings.NewReplacer("+", "-", "/", "_").Replace(validFF)},
		{"two blanks", "ssh-ed25519  " + valid},
		{"a PEM header", "-----BEGIN PUBLIC KEY-----"},
		{"another type, same blob", "ssh-ed25519-cert " + valid},
	}
	if !svcInstallHomeKeyOK(cases[0].value) || !svcInstallHomeKeyOK(cases[1].value) || !svcInstallHomeKeyOK(cases[2].value) {
		t.Fatal("the test's own grammar rejects a valid key")
	}
	dir := t.TempDir()
	for i, c := range cases {
		p := filepath.Join(dir, fmt.Sprintf("i%d.conf", i))
		text := strings.Replace(svcInstallGoodInstance, "home-key ssh-ed25519 "+svcInstallPublicBlob, "home-key "+c.value, 1)
		svcInstallWrite(t, p, text)
		out, code := svcInstallFilesDry(t, "--instance-file", p)
		want := svcInstallHomeKeyOK(c.value)
		if want && (code != 0 || svcInstallParse(t, out).files()["/etc/ataniq/launcher/instances/"+svcUsersInst+".conf"] != text) {
			t.Errorf("%s: a valid key was refused: exit %d\n%s", c.name, code, out)
		}
		if !want && (code != 2 || strings.Contains(out, "step ") || !strings.Contains(out, "the instance file: line 4: ") || !strings.Contains(out, "home-key")) {
			t.Errorf("%s: an invalid key was accepted or refused in other words: exit %d\n%s", c.name, code, out)
		}
	}
}

// A refusal of the instance file or the projects file names a line, a key of
// the closed list or a rule, and never a byte of the file: a marker put in
// every place a value or a key can be is not in any output, and no plan is
// printed.
func svcInstallRejectedValueNeverPrinted(t *testing.T) {
	const marker = "QXSENTINEL"
	replace := func(old, new string) string { return strings.Replace(svcInstallGoodInstance, old, new, 1) }
	dir := t.TempDir()
	instances := map[string]string{
		"home-key":           replace(svcInstallPublicBlob, marker+"-sample"),
		"home-key comment":   replace(svcInstallPublicBlob+"\n", svcInstallPublicBlob+" "+marker+"\n"),
		"incarnation":        replace("incarnation 00112233445566778899aabbccddeeff", "incarnation "+marker),
		"log-id":             replace("log-id "+svcInstallLogID, "log-id "+marker),
		"daemon-uid":         replace("daemon-uid 989", "daemon-uid "+marker),
		"daemon-gid":         replace("daemon-gid 989", "daemon-gid "+marker),
		"daemon-cgroup":      replace("/system.slice/ataniqd.service", "/system.slice/"+marker+".service"),
		"authority":          replace("authority 0123456789abcdef0011", "authority 0123456789abcdef"+marker),
		"a key":              svcInstallGoodInstance + marker + "KEY 1\n",
		"a line without one": svcInstallGoodInstance + marker + "\n",
		"a trailing blank":   replace("log-id "+svcInstallLogID, "log-id "+marker+" "),
		"a leading blank":    replace("log-id "+svcInstallLogID, "log-id  "+marker),
		"a doubled key":      svcInstallGoodInstance + "log-id " + marker + "\n",
		"a byte 0x80":        replace("log-id "+svcInstallLogID, "log-id "+marker+"\x80"),
	}
	n := 0
	for name, data := range instances {
		n++
		p := filepath.Join(dir, fmt.Sprintf("i%d.conf", n))
		svcInstallWrite(t, p, data)
		out, code := svcInstallFilesDry(t, "--instance-file", p)
		if code != 2 || strings.Contains(out, "step ") || strings.Contains(out, marker) || !strings.Contains(out, "the instance file: ") {
			t.Errorf("instance file, %s: exit %d\n%s", name, code, out)
		}
	}
	line := strings.Split(svcInstallGoodProjects, "\n")[1]
	projects := map[string]string{
		"holder":                strings.Replace(line, "holder=ataniq-h01:988:988", "holder="+marker, 1),
		"holder name":           strings.Replace(line, "holder=ataniq-h01", "holder="+marker, 1),
		"holder ids":            strings.Replace(line, "ataniq-h01:988:988", "ataniq-h01:"+marker+":988", 1),
		"workload":              strings.Replace(line, "workload=ataniq-w01:987:987", "workload="+marker, 1),
		"workload name":         strings.Replace(line, "workload=ataniq-w01", "workload="+marker, 1),
		"workload ids":          strings.Replace(line, "ataniq-w01:987:987", "ataniq-w01:987:"+marker, 1),
		"a member in a project": strings.Replace(line, "workspace=/srv/sample", marker+"=/srv/sample", 1),
		"the number":            strings.Replace(strings.Replace(line, "h01", "h"+marker, 1), "w01", "w"+marker, 1),
	}
	for name, l := range projects {
		n++
		p := filepath.Join(dir, fmt.Sprintf("p%d", n))
		svcInstallWrite(t, p, "# projects\n"+l+"\n")
		out, code := svcInstallFilesDry(t, "--projects-file", p)
		if code != 2 || strings.Contains(out, "step ") || strings.Contains(out, marker) || !strings.Contains(out, "the projects file: ") {
			t.Errorf("projects file, %s: exit %d\n%s", name, code, out)
		}
	}
}

// The dev configuration kit's rendered instance and projects files pass the
// kit's checks with the dev names, and the plan's two file blocks are their
// bytes.
func svcInstallPrepareGoldenInputsPass(t *testing.T) {
	const inst = "0123456789abcdef"
	golden := filepath.Join(root(t), "qualification/devlaunch/prepare-self-test/golden/full")
	conf, err := os.ReadFile(filepath.Join(golden, inst+".conf"))
	if err != nil {
		t.Fatal(err)
	}
	projects, err := os.ReadFile(filepath.Join(golden, "projects"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	confPath, projectsPath := filepath.Join(dir, inst+".conf"), filepath.Join(dir, "projects")
	svcInstallWrite(t, confPath, string(conf))
	svcInstallWrite(t, projectsPath, string(projects))
	v := svcInstallValues(t, "dev.names")
	out := svcInstallDry(t, svcInstallNames(t, "dev.names"), "--phase", "files", "--instance", inst, "--instance-file", confPath, "--projects-file", projectsPath)
	files := svcInstallParse(t, out).files()
	if files[v["LAUNCHER_INSTANCES"]+"/"+inst+".conf"] != string(conf) || files[v["LAUNCHER_PROJECTS"]] != string(projects) {
		t.Errorf("the plan's file blocks are not the golden files:\n%s", out)
	}
}

// svcInstallCopyKit copies the kit (the script, its self-test folder and the
// names files) into a temporary tree and returns the copy's script path.
func svcInstallCopyKit(t *testing.T) string {
	t.Helper()
	dst := t.TempDir()
	for _, rel := range []string{svcInstallScript, svcInstallSelfTest, svcInstallNamesDir} {
		src := filepath.Join(root(t), rel)
		err := filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			r, _ := filepath.Rel(filepath.Join(root(t), "deploy/ai-host"), p)
			to := filepath.Join(dst, r)
			if d.IsDir() {
				return os.MkdirAll(to, 0o755)
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
				return err
			}
			return os.WriteFile(to, data, 0o644)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dst, "svc-users", "install.sh")
}

// The self-test fails, naming the file, on one changed golden byte, on an
// extra golden file, on a changed expected.txt and on a changed render plan
// step.
func svcInstallSelfTestCatchesDrift(t *testing.T) {
	svcUsersUnprivileged(t)
	for _, c := range []struct {
		name, file string
		change     func(path string) error
	}{
		{"golden byte", "golden/release/etc/systemd/system/ataniq-home.service", func(p string) error {
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			data[10] ^= 0x20
			return os.WriteFile(p, data, 0o644)
		}},
		{"extra golden file", "golden/dev/etc/systemd/system/ataniq-dev-extra.service", func(p string) error {
			return os.WriteFile(p, []byte("[Unit]\n"), 0o644)
		}},
		{"expected.txt", "names-bad/crlf/expected.txt", func(p string) error {
			return os.WriteFile(p, []byte("install.sh: refused: names file: something else\n"), 0o644)
		}},
		{"account expected.txt", "accounts/shared-uid/expected.txt", func(p string) error {
			return os.WriteFile(p, []byte("state already\n"), 0o644)
		}},
		{"chain expected.txt", "chains/dest-writable-lib/expected.txt", func(p string) error {
			return os.WriteFile(p, []byte("ok\n"), 0o644)
		}},
		{"render plan", "render-plan/dev.txt", func(p string) error {
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			return os.WriteFile(p, bytes.Replace(data, []byte("-m 0700"), []byte("-m 0750"), 1), 0o644)
		}},
	} {
		script := svcInstallCopyKit(t)
		if err := c.change(filepath.Join(filepath.Dir(script), "install-self-test", c.file)); err != nil {
			t.Fatal(err)
		}
		out, code := svcInstallRunIn(t, script, "--self-test")
		failed := false
		for _, l := range strings.Split(out, "\n") {
			if strings.HasPrefix(l, "FAIL ") && strings.Contains(l, c.file) {
				failed = true
			}
		}
		if code != 1 || !failed {
			t.Errorf("%s: exit %d, want 1 and a FAIL line naming %s\n%s", c.name, code, c.file, out)
		}
	}
}

// --- the rendered files ----------------------------------------------------------------

// svcInstallGolden reads the golden tree of a mode: relative path to text.
func svcInstallGolden(t *testing.T, mode string) map[string]string {
	t.Helper()
	dir := filepath.Join(root(t), svcInstallSelfTest, "golden", mode)
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() {
			t.Errorf("%s is not a regular file", p)
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		r, _ := filepath.Rel(dir, p)
		out[r] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// svcInstallRendered returns the file blocks of the --dry plans of phases base
// and instance (sample instance) with a names file, by path without its
// leading slash.
func svcInstallRendered(t *testing.T, names string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, args := range [][]string{{"--phase", "base"}, {"--phase", "instance", "--instance", svcUsersInst}} {
		for p, text := range svcInstallParse(t, svcInstallDry(t, names, args...)).files() {
			out[strings.TrimPrefix(p, "/")] = text
		}
	}
	return out
}

// svcInstallUnitLines returns the lines of a unit file.
func svcInstallUnitLines(text string) []string {
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

// The golden trees hold exactly the listed files; --dry prints each with the
// golden's bytes; and each unit has the key lines of its kind.
func svcInstallUnitGoldens(t *testing.T) {
	prodPrefix := deskKitLayoutFields(t, "internal/hostlayout/production.go", "production")["UnitPrefix"]
	if prodPrefix != "ataniq-m2-" {
		t.Fatalf("the production UnitPrefix is %q", prodPrefix)
	}
	for _, m := range svcInstallModes {
		golden := svcInstallGolden(t, m.golden)
		var have []string
		for p := range golden {
			have = append(have, p)
		}
		sort.Strings(have)
		want := slices.Clone(svcInstallGoldenFiles[m.golden])
		sort.Strings(want)
		if !slices.Equal(have, want) {
			t.Errorf("golden/%s holds %q, want %q", m.golden, have, want)
		}
		rendered := svcInstallRendered(t, svcInstallNames(t, m.names))
		for p, text := range golden {
			if r, ok := rendered[p]; !ok || r != text {
				t.Errorf("--dry with %s prints %s as\n%s\nthe golden is\n%s", m.names, p, r, text)
			}
		}
		if len(rendered) != len(golden) {
			t.Errorf("--dry with %s prints %d files, the golden tree holds %d", m.names, len(rendered), len(golden))
		}
		v := svcInstallValues(t, m.names)
		units := map[string][]string{
			v["HOME_UNIT"]: {"User=" + v["HOME_USER"], "Group=" + v["HOME_USER"],
				"ExecStart=" + v["LIB_DIR"] + "/" + v["HOME_EXE"] + " serve --managed --config " + v["HOME_CONFIG"],
				"TimeoutStopSec=30", "Restart=no", "Wants=network-online.target", "WantedBy=multi-user.target"},
			v["LAUNCHER_UNIT"]: {"ExecStart=" + v["LIB_DIR"] + "/" + v["LAUNCHER_EXE"] + " serve", "Restart=no",
				"Requires=" + v["LAUNCHER_SOCKET"]},
			v["DAEMON_UNIT"]: {"User=" + v["DAEMON_USER"], "Group=" + v["DAEMON_USER"],
				"ExecStart=" + v["LIB_DIR"] + "/" + v["DAEMON_EXE"] + " run --managed " + v["MANAGED_CONFIG"],
				"Sockets=" + v["DESK_SOCKET_UNIT"] + " " + v["ADMIN_SOCKET_UNIT"], "Restart=no",
				"Wants=network-online.target", "WantedBy=multi-user.target"},
			v["LAUNCHER_SOCKET"]: {"ListenStream=" + v["LAUNCHER_SOCK"] + "/broker.sock", "SocketUser=root",
				"SocketGroup=" + v["LAUNCH_GROUP"], "SocketMode=0660", "FileDescriptorName=ataniq-broker",
				"Service=" + v["LAUNCHER_UNIT"], "WantedBy=sockets.target"},
			v["DESK_SOCKET_UNIT"]: {"ListenStream=" + v["INSTANCE_RUN"] + "/" + svcUsersInst + "/desk/desk.sock",
				"SocketUser=root", "SocketGroup=" + v["DESK_GROUP"], "SocketMode=0660",
				"FileDescriptorName=ataniq-desk", "Service=" + v["DAEMON_UNIT"], "WantedBy=sockets.target"},
			v["ADMIN_SOCKET_UNIT"]: {"ListenStream=" + v["INSTANCE_RUN"] + "/" + svcUsersInst + "/admin.sock",
				"SocketUser=root", "SocketGroup=root", "SocketMode=0600", "FileDescriptorName=ataniq-admin",
				"Service=" + v["DAEMON_UNIT"], "WantedBy=sockets.target"},
			v["RENDER_SOCKET_UNIT"]: {"ListenStream=" + v["RENDER_RUN"] + "/render.sock", "SocketUser=root",
				"SocketGroup=" + v["RENDER_GATE_GROUP"], "SocketMode=0660", "Accept=no",
				"FileDescriptorName=ataniq-render", "Service=" + v["RENDER_UNIT"], "WantedBy=sockets.target"},
			v["RENDER_OPERATOR_SOCKET_UNIT"]: {"ListenStream=" + v["RENDER_OPERATOR_RUN"] + "/operator.sock", "SocketUser=root",
				"SocketGroup=root", "SocketMode=0600", "Accept=no",
				"FileDescriptorName=ataniq-render-operator", "Service=" + v["RENDER_UNIT"], "WantedBy=sockets.target"},
			v["RENDER_UNIT"]: {"Type=exec", "User=" + v["RENDER_USER"], "Group=" + v["RENDER_USER"],
				"ExecStart=" + v["LIB_DIR"] + "/" + v["RENDER_EXE"] + " serve",
				"Requires=" + v["RENDER_SOCKET_UNIT"] + " " + v["RENDER_OPERATOR_SOCKET_UNIT"] + " " + v["RENDER_WITNESS_SOCKET_UNIT"],
				"After=" + v["RENDER_SOCKET_UNIT"] + " " + v["RENDER_OPERATOR_SOCKET_UNIT"] + " " + v["RENDER_WITNESS_SOCKET_UNIT"],
				"Sockets=" + v["RENDER_SOCKET_UNIT"] + " " + v["RENDER_OPERATOR_SOCKET_UNIT"],
				"NoNewPrivileges=yes", "Restart=no", "ProtectSystem=strict", "ProtectHome=yes", "PrivateTmp=yes",
				"StateDirectory=" + filepath.Base(v["RENDER_STATE"]), "StateDirectoryMode=0700",
				"RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK",
				"IPAddressDeny=localhost link-local multicast 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16 100.64.0.0/10 fc00::/7"},
			v["RENDER_WITNESS_SOCKET_UNIT"]: {"ListenStream=" + v["RENDER_WITNESS_RUN"] + "/witness.sock",
				"SocketUser=" + v["RENDER_WITNESS_USER"], "SocketGroup=" + v["RENDER_USER"], "SocketMode=0660",
				"Accept=no", "Service=" + v["RENDER_WITNESS_UNIT"], "WantedBy=sockets.target"},
			v["RENDER_ANCHOR_RELAY_UNIT"]: {"Type=exec", "User=" + v["RENDER_ANCHOR_RELAY_USER"], "Group=" + v["RENDER_ANCHOR_RELAY_USER"],
				"ExecStart=" + v["LIB_DIR"] + "/" + v["RENDER_EXE"] + " anchor-relay", "NoNewPrivileges=yes", "Restart=no", "ProtectSystem=strict", "ProtectHome=yes", "PrivateTmp=yes",
				"RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6", "IPAddressDeny=any", "IPAddressAllow=" + v["AUTHORITY_IP"],
				"RuntimeDirectory=" + filepath.Base(v["RENDER_ANCHOR_RELAY_RUN"]), "RuntimeDirectoryMode=2750",
				"StateDirectory=" + filepath.Base(v["RENDER_ANCHOR_RELAY_RUN"]), "StateDirectoryMode=0700",
				"SocketBindAllow=ipv4:tcp:" + v["ANCHOR_LISTEN_PORT"], "SocketBindAllow=ipv6:tcp:" + v["ANCHOR_LISTEN_PORT"], "SocketBindDeny=any"},
			v["RENDER_EGRESS_SOCKET_UNIT"]: {"Description=Ataniq egress proxy socket", "ListenStream=" + svcInstallEgressListen(),
				"FileDescriptorName=ataniq-render-egress", "Accept=no", "Service=" + v["RENDER_EGRESS_UNIT"],
				"IPAddressDeny=any", "IPAddressAllow=127.0.0.1", "[Install]", "WantedBy=sockets.target"},
			v["RENDER_EGRESS_UNIT"]: {"Description=Ataniq egress proxy", "Requires=" + v["RENDER_EGRESS_SOCKET_UNIT"], "After=" + v["RENDER_EGRESS_SOCKET_UNIT"],
				"Type=exec", "User=" + v["RENDER_EGRESS_USER"], "Group=" + v["RENDER_EGRESS_USER"], "Sockets=" + v["RENDER_EGRESS_SOCKET_UNIT"],
				"ExecStart=" + v["LIB_DIR"] + "/" + v["RENDER_EXE"] + " egress",
				"NoNewPrivileges=yes", "Restart=no", "ProtectSystem=strict", "ProtectHome=yes", "PrivateTmp=yes", "PrivateDevices=yes",
				"CapabilityBoundingSet=", "AmbientCapabilities=",
				"RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK",
				"IPAddressDeny=localhost link-local multicast 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16 100.64.0.0/10 fc00::/7", "SocketBindDeny=any"},
			v["RENDER_WITNESS_UNIT"]: {"Type=exec", "User=" + v["RENDER_WITNESS_USER"], "Group=" + v["RENDER_WITNESS_USER"],
				"ExecStart=" + v["LIB_DIR"] + "/" + v["RENDER_WITNESS_EXE"] + " serve",
				"Requires=" + v["RENDER_WITNESS_SOCKET_UNIT"], "After=" + v["RENDER_WITNESS_SOCKET_UNIT"],
				"NoNewPrivileges=yes", "Restart=no", "ProtectSystem=strict", "ProtectHome=yes", "PrivateTmp=yes",
				"PrivateNetwork=yes", "RestrictAddressFamilies=AF_UNIX",
				"StateDirectory=" + filepath.Base(v["RENDER_WITNESS_STATE"]), "StateDirectoryMode=0700"},
		}
		brokerLines := svcInstallUnitLines(golden["etc/systemd/system/"+v["RENDER_UNIT"]])
		for _, prefix := range []string{"Wants=", "After="} {
			if slices.Contains(brokerLines, prefix+v["RENDER_ANCHOR_RELAY_UNIT"]) != (m.golden == "release") {
				t.Errorf("%s broker has unexpected relay dependency for %s", m.golden, prefix)
			}
		}
		for unit, keys := range units {
			lines := svcInstallUnitLines(golden["etc/systemd/system/"+unit])
			for _, k := range keys {
				if !slices.Contains(lines, k) {
					t.Errorf("%s/%s lacks the line %s", m.golden, unit, k)
				}
			}
		}
		for p, text := range golden {
			lines := svcInstallUnitLines(text)
			base := filepath.Base(p)
			if strings.HasPrefix(base, prodPrefix) || strings.Contains(text, prodPrefix) {
				t.Errorf("%s/%s names the one-use unit prefix %s", m.golden, p, prodPrefix)
			}
			if !strings.HasPrefix(p, "etc/systemd/system/") {
				continue
			}
			counts := map[string]int{}
			for _, l := range lines {
				k, val, ok := strings.Cut(l, "=")
				if !ok {
					continue
				}
				counts[k]++
				if k == "Wants" && val != "network-online.target" && !(m.golden == "release" && base == v["RENDER_UNIT"] && val == v["RENDER_ANCHOR_RELAY_UNIT"]) {
					t.Errorf("%s/%s wants %s", m.golden, p, val)
				}
				if k == "TimeoutStopSec" && base != v["HOME_UNIT"] {
					t.Errorf("%s/%s has TimeoutStopSec", m.golden, p)
				}
				if k == "Slice" {
					t.Errorf("%s/%s names a slice", m.golden, p)
				}
			}
			switch {
			case strings.HasSuffix(base, ".service"):
				if counts["Restart"] != 1 || !slices.Contains(lines, "Restart=no") {
					t.Errorf("%s/%s does not have Restart=no once", m.golden, p)
				}
				if (base == v["LAUNCHER_UNIT"] || base == v["RENDER_UNIT"] || base == v["RENDER_WITNESS_UNIT"] || base == v["RENDER_ANCHOR_RELAY_UNIT"] || base == v["RENDER_EGRESS_UNIT"]) && slices.Contains(lines, "[Install]") {
					t.Errorf("%s/%s has an [Install] section: the socket starts it", m.golden, p)
				}
			case strings.HasSuffix(base, ".socket"):
				// The egress proxy's is a TCP socket: an owner, a group and a
				// mode are for socket files.
				file := 1
				if base == v["RENDER_EGRESS_SOCKET_UNIT"] {
					file = 0
				}
				for _, c := range []struct {
					key  string
					want int
				}{{"ListenStream", 1}, {"SocketUser", file}, {"SocketGroup", file}, {"SocketMode", file}, {"FileDescriptorName", 1}, {"Service", 1}} {
					if counts[c.key] != c.want {
						t.Errorf("%s/%s has %d lines %s, want %d", m.golden, p, counts[c.key], c.key, c.want)
					}
				}
				// The base or instance tmpfiles.d file makes every socket's
				// folder; systemd's own folder would be root:root.
				if counts["DirectoryMode"] != 0 {
					t.Errorf("%s/%s sets DirectoryMode: its folder is a tmpfiles line", m.golden, p)
				}
			}
		}
	}
}

// The egress proxy's IP lists are split between its two units: a socket
// passed in by socket activation has the socket unit's list, never the
// service's, and the service's own dials have the service's. So the socket
// admits 127.0.0.1 alone, and the service denies the local and private
// addresses, allows none back and binds nothing. The next steps of phase base
// leave both units disabled and stopped.
func svcInstallEgressLists(t *testing.T) {
	deny := svcInstallAssigned(t, "RENDER_DENY")
	if len(deny) != 1 || len(strings.Trim(deny[0], "'")) == 0 {
		t.Fatalf("the script sets RENDER_DENY to %q", deny)
	}
	for _, m := range svcInstallModes {
		v := svcInstallValues(t, m.names)
		golden := svcInstallGolden(t, m.golden)
		socket, service := v["RENDER_EGRESS_SOCKET_UNIT"], v["RENDER_EGRESS_UNIT"]
		for _, c := range []struct {
			unit, key string
			want      []string
		}{
			{socket, "IPAddressDeny", []string{"any"}},
			{socket, "IPAddressAllow", []string{"127.0.0.1"}},
			{service, "IPAddressDeny", []string{strings.Trim(deny[0], "'")}},
			{service, "IPAddressAllow", nil},
			{service, "SocketBindDeny", []string{"any"}},
			{service, "SocketBindAllow", nil},
		} {
			var have []string
			for _, l := range svcInstallUnitLines(golden["etc/systemd/system/"+c.unit]) {
				if k, val, ok := strings.Cut(l, "="); ok && k == c.key {
					have = append(have, val)
				}
			}
			if !slices.Equal(have, c.want) {
				t.Errorf("%s/%s has %s %q, want %q", m.golden, c.unit, c.key, have, c.want)
			}
		}
		left := 0
		for _, l := range svcInstallParse(t, svcInstallDry(t, svcInstallNames(t, m.names), "--phase", "base")).after {
			if strings.Contains(l, "Leave the egress proxy's units disabled and stopped ("+socket+", "+service+")") {
				left++
			} else if strings.Contains(l, socket) || strings.Contains(l, service) {
				t.Errorf("%s: another next step names an egress unit: %q", m.names, l)
			}
		}
		if left != 1 {
			t.Errorf("%s: %d next steps leave the egress proxy's units disabled and stopped, want 1", m.names, left)
		}
	}
}

// svcInstallProbeValue is the probe value of a key: made from its name, so
// that each value says which key it came from.
func svcInstallProbeValue(k svcInstallKey, mode string) string {
	stem := strings.ToLower(strings.ReplaceAll(k.name, "_", "-"))
	if mode == "devlaunch" && strings.HasPrefix(k.name, "RENDER_") {
		stem += "-dev"
	}
	switch k.kind {
	case "ip":
		return "2001:2::2"
	case "port":
		return "28443"
	case "mode":
		return mode
	case "path":
		if k.name == "RENDER_ANCHOR_RELAY_RUN" {
			return "/run/p-" + stem
		}
		if k.name == "RENDER_STATE" || k.name == "RENDER_WITNESS_STATE" {
			// StateDirectory= takes the folder's name, so the kit wants it in /var/lib.
			return "/var/lib/p-" + stem
		}
		return "/p/" + stem
	case "sliceprefix":
		return "p-slice-"
	case "service":
		return "p-" + stem + ".service"
	case "socket":
		return "p-" + stem + ".socket"
	}
	return "p-" + stem
}

// Both golden trees come from one template: a probe names file, whose every
// value says its key, renders files that turn into each mode's golden tree, path
// for path and byte for byte, by replacing each probe value by the mode's value.
func svcInstallDevGoldens(t *testing.T) {
	for _, m := range svcInstallModes {
		v := svcInstallValues(t, m.names)
		var lines []string
		probe := map[string]string{}
		for _, k := range svcInstallKeys {
			value := svcInstallProbeValue(k, v["MODE"])
			probe[k.name] = value
			src := "kit"
			if k.field != "" {
				src = "hostlayout " + k.field
			}
			lines = append(lines, k.name+" "+value+" # "+src)
		}
		for a, va := range probe {
			for b, vb := range probe {
				if a != b && a != "MODE" && b != "MODE" && vb != "p-slice-" && strings.Contains(va, vb) {
					t.Fatalf("the probe value %s of %s holds %s of %s", va, a, vb, b)
				}
			}
		}
		dir := t.TempDir()
		names := filepath.Join(dir, "probe.names")
		if err := os.WriteFile(names, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		rendered := svcInstallRendered(t, names)
		type pair struct{ from, to string }
		var pairs []pair
		for _, k := range svcInstallKeys {
			if k.name != "MODE" {
				pairs = append(pairs, pair{probe[k.name], v[k.name]})
			}
		}
		pairs = append(pairs, pair{"p-slice", strings.TrimSuffix(v["SLICE_PREFIX"], "-")})
		for _, n := range []string{"RENDER_STATE", "RENDER_WITNESS_STATE", "RENDER_ANCHOR_RELAY_RUN"} {
			pairs = append(pairs, pair{filepath.Base(probe[n]), filepath.Base(v[n])})
		}
		sort.SliceStable(pairs, func(i, j int) bool { return len(pairs[i].from) > len(pairs[j].from) })
		var args []string
		for _, p := range pairs {
			args = append(args, p.from, p.to)
		}
		r := strings.NewReplacer(args...)
		got := map[string]string{}
		for p, text := range rendered {
			got[r.Replace(p)] = r.Replace(text)
		}
		golden := svcInstallGolden(t, m.golden)
		for p, text := range golden {
			if got[p] != text {
				t.Errorf("%s: the probe rendering of %s is\n%s\nthe golden is\n%s", m.golden, p, got[p], text)
			}
		}
		for p := range got {
			if _, ok := golden[p]; !ok {
				t.Errorf("%s: the probe renders %s, which is no golden file", m.golden, p)
			}
		}
	}
}

// svcInstallTmpfilesWant returns the lines of the two tmpfiles files of a mode.
func svcInstallTmpfilesWant(v map[string]string) (base, inst []string) {
	run := v["INSTANCE_RUN"] + "/" + svcUsersInst
	base = []string{
		"# Ataniq managed layout: run folders (install.sh, phase base)",
		"d " + v["HOME_GATE"] + " 2750 " + v["HOME_USER"] + " " + v["HOMEGATE_GROUP"] + " -",
		"d " + v["LAUNCHER_SOCK"] + " 0750 root " + v["LAUNCH_GROUP"] + " -",
		"d " + v["INSTANCE_RUN"] + " 0755 root root -",
		"d " + v["DAEMON_RUN"] + " 0700 " + v["DAEMON_USER"] + " " + v["DAEMON_USER"] + " -",
		"d " + v["RENDER_RUN"] + " 0750 root " + v["RENDER_GATE_GROUP"] + " -",
		"d " + v["RENDER_OPERATOR_RUN"] + " 0711 root root -",
		"d " + v["RENDER_WITNESS_RUN"] + " 0750 root " + v["RENDER_USER"] + " -",
	}
	inst = []string{
		"# Ataniq managed layout: run folders of instance " + svcUsersInst + " (install.sh, phase instance)",
		"d " + run + " 0755 root root -",
		"d " + run + "/holder 0755 root root -",
		"d " + run + "/hook 0755 root root -",
		"d " + run + "/desk 0750 root " + v["DESK_GROUP"] + " -",
	}
	return base, inst
}

var svcInstallTmpfilesLine = regexp.MustCompile(`^d (/\S+) ([0-7]{4}) (\S+) (\S+) -$`)

// svcInstallTmpfiles returns the two tmpfiles goldens of a mode.
func svcInstallTmpfiles(t *testing.T, m string, v map[string]string) (base, inst []string) {
	t.Helper()
	g := svcInstallGolden(t, m)
	stem := strings.TrimSuffix(v["SLICE_PREFIX"], "-")
	return svcInstallUnitLines(g["etc/tmpfiles.d/"+stem+".conf"]), svcInstallUnitLines(g["etc/tmpfiles.d/"+v["SLICE_PREFIX"]+svcUsersInst+".conf"])
}

// The tmpfiles goldens are exactly the lines of the layout, each "d PATH MODE
// USER GROUP -" after the comment.
func svcInstallTmpfilesGolden(t *testing.T) {
	for _, m := range svcInstallModes {
		v := svcInstallValues(t, m.names)
		base, inst := svcInstallTmpfiles(t, m.golden, v)
		wantBase, wantInst := svcInstallTmpfilesWant(v)
		if !slices.Equal(base, wantBase) {
			t.Errorf("%s base tmpfiles:\n%q\nwant\n%q", m.golden, base, wantBase)
		}
		if !slices.Equal(inst, wantInst) {
			t.Errorf("%s instance tmpfiles:\n%q\nwant\n%q", m.golden, inst, wantInst)
		}
		for _, l := range append(base[1:], inst[1:]...) {
			if !svcInstallTmpfilesLine.MatchString(l) {
				t.Errorf("%s: %q is not d PATH MODE USER GROUP -", m.golden, l)
			}
		}
	}
}

// In each mode the folder of each render socket unit's ListenStream is made by
// a line of the base tmpfiles file, root's with mode 0750 and the group that
// may reach the socket: the render gate group for the broker's socket, the
// broker account's own group for the witness's. The operator socket's folder
// is root:root 0711: the broker searches it to check the socket by its path,
// and only root connects. The socket unit sets no DirectoryMode, so nothing
// else makes the folder; systemd's would be root:root 0755 for the operator
// socket and shut out both the gate clients and the broker for the others.
func svcInstallRenderSocketFolders(t *testing.T) {
	for _, m := range svcInstallModes {
		v := svcInstallValues(t, m.names)
		golden := svcInstallGolden(t, m.golden)
		base, _ := svcInstallTmpfiles(t, m.golden, v)
		lines := map[string][]string{}
		for _, l := range base {
			if sm := svcInstallTmpfilesLine.FindStringSubmatch(l); sm != nil {
				if _, dup := lines[sm[1]]; dup {
					t.Errorf("%s: the base tmpfiles name %s twice", m.golden, sm[1])
				}
				lines[sm[1]] = sm[2:]
			}
		}
		for _, c := range []struct{ unit, sock, mode, group string }{
			{v["RENDER_SOCKET_UNIT"], "render.sock", "0750", v["RENDER_GATE_GROUP"]},
			{v["RENDER_OPERATOR_SOCKET_UNIT"], "operator.sock", "0711", "root"},
			{v["RENDER_WITNESS_SOCKET_UNIT"], "witness.sock", "0750", v["RENDER_USER"]},
		} {
			text, ok := golden["etc/systemd/system/"+c.unit]
			if !ok {
				t.Errorf("%s: no golden unit %s", m.golden, c.unit)
				continue
			}
			var listen []string
			for _, l := range svcInstallUnitLines(text) {
				if k, val, ok := strings.Cut(l, "="); ok && k == "ListenStream" {
					listen = append(listen, val)
				}
				if strings.HasPrefix(l, "DirectoryMode=") {
					t.Errorf("%s/%s sets %s", m.golden, c.unit, l)
				}
			}
			if len(listen) != 1 || filepath.Base(listen[0]) != c.sock || !filepath.IsAbs(listen[0]) {
				t.Errorf("%s/%s listens on %q, want one absolute path ending in %s", m.golden, c.unit, listen, c.sock)
				continue
			}
			dir := filepath.Dir(listen[0])
			got, ok := lines[dir]
			want := []string{c.mode, "root", c.group}
			if !ok {
				t.Errorf("%s: the base tmpfiles make no folder %s for %s", m.golden, dir, c.unit)
			} else if !slices.Equal(got, want) {
				t.Errorf("%s: the base tmpfiles make %s as %q, want %q", m.golden, dir, got, want)
			}
		}
	}
}

// The render packs folder (RENDER_PACKS, hostlayout RenderPacksDir) is root's
// configuration in both modes: phase base makes it root:root 0755 with one
// install -d after the config folder that holds it, and it lies in CONFIG_DIR,
// outside every folder an account of the kit owns. No step of any phase writes
// in it: the packs are the owner's to install. No run folder and no unit names
// it, so the broker's account never gets it writable.
func svcInstallRenderPacksFolder(t *testing.T) {
	for _, m := range svcInstallModes {
		v := svcInstallValues(t, m.names)
		packs := v["RENDER_PACKS"]
		if table := deskKitLayoutFields(t, m.table, m.tableVar); packs == "" || table["RenderPacksDir"] != packs {
			t.Errorf("%s: RENDER_PACKS %q, hostlayout %s.RenderPacksDir %q", m.names, packs, m.tableVar, table["RenderPacksDir"])
			continue
		}
		if packs == v["CONFIG_DIR"] || !svcInstallUnder(packs, v["CONFIG_DIR"]) {
			t.Errorf("%s: RENDER_PACKS %s is not below CONFIG_DIR %s", m.names, packs, v["CONFIG_DIR"])
		}
		for _, k := range []string{"RENDER_STATE", "RENDER_WITNESS_STATE", "RENDER_RUN", "RENDER_WITNESS_RUN", "DAEMON_STATE", "DAEMON_RUN", "HOME_ROOT", "HOME_RECORDS"} {
			if svcInstallUnder(packs, v[k]) || svcInstallUnder(v[k], packs) {
				t.Errorf("%s: RENDER_PACKS %s and %s %s are equal or one is below the other", m.names, packs, k, v[k])
			}
		}

		inst, projects, release := svcInstallInputs(t, v)
		phases := []string{"base", "project", "instance", "files", "trust"}
		if m.golden == "dev" {
			phases = phases[:4]
		}
		for _, phase := range phases {
			p := svcInstallParse(t, svcInstallDry(t, svcInstallNames(t, m.names), svcInstallPhaseArgs(phase, inst, projects, release)...))
			config, folder := -1, -1
			for i, s := range p.steps {
				if s.id == "base.folder.config" {
					config = i
				}
				if s.id == "base.folder.render-packs" {
					if folder >= 0 {
						t.Errorf("%s %s: base.folder.render-packs twice", m.names, phase)
					}
					folder = i
					want := []string{"  run: install -d -o root -g root -m 0755 " + packs}
					if s.target != packs || !slices.Equal(s.lines, want) {
						t.Errorf("%s %s: step %s %s %q, want target %s and %q", m.names, phase, s.id, s.target, s.lines, packs, want)
					}
					continue
				}
				if svcInstallUnder(s.target, packs) {
					t.Errorf("%s %s: step %s writes %s in the packs folder", m.names, phase, s.id, s.target)
				}
				for _, l := range s.lines {
					if (strings.HasPrefix(l, "  run: ") || strings.HasPrefix(l, "  file: ")) && strings.Contains(l, packs) {
						t.Errorf("%s %s: step %s names the packs folder: %q", m.names, phase, s.id, l)
					}
				}
			}
			switch {
			case phase == "base" && (folder < 0 || config < 0 || folder < config):
				t.Errorf("%s base: base.folder.render-packs at %d, base.folder.config at %d: want the folder after its config folder", m.names, folder, config)
			case phase != "base" && folder >= 0:
				t.Errorf("%s %s: phase %s makes the packs folder", m.names, phase, phase)
			}
		}
		for name, text := range svcInstallGolden(t, m.golden) {
			if strings.Contains(text, packs) {
				t.Errorf("%s: the golden %s names the packs folder %s", m.golden, name, packs)
			}
		}
	}
}

// The render broker's unit and the egress proxy's, which dials through the same
// transport, allow exactly the address families that transport
// opens (AddressFamilies in internal/renderbroker/transport, read with
// go/parser): the resolver's socket, the provider connections and the
// netlink read of the host's own addresses, without which the dial-time
// check refuses every address. The witness keeps AF_UNIX alone.
func svcInstallRenderFamilies(t *testing.T) {
	want := strings.Fields(svcInstallGoConst(t, "internal/renderbroker/transport/address.go", "AddressFamilies"))
	sort.Strings(want)
	for _, fam := range []string{"AF_UNIX", "AF_INET", "AF_INET6", "AF_NETLINK"} {
		if !slices.Contains(want, fam) {
			t.Errorf("the transport's AddressFamilies %q lack %s", want, fam)
		}
	}
	families := func(text string) [][]string {
		var out [][]string
		for _, l := range svcInstallUnitLines(text) {
			if k, val, ok := strings.Cut(l, "="); ok && k == "RestrictAddressFamilies" {
				f := strings.Fields(val)
				sort.Strings(f)
				out = append(out, f)
			}
		}
		return out
	}
	for _, m := range svcInstallModes {
		v := svcInstallValues(t, m.names)
		golden := svcInstallGolden(t, m.golden)
		for _, unit := range []string{v["RENDER_UNIT"], v["RENDER_EGRESS_UNIT"]} {
			if have := families(golden["etc/systemd/system/"+unit]); len(have) != 1 || !slices.Equal(have[0], want) {
				t.Errorf("%s/%s restricts address families to %q, the transport opens %q", m.golden, unit, have, want)
			}
		}
		witness := v["RENDER_WITNESS_UNIT"]
		if have := families(golden["etc/systemd/system/"+witness]); len(have) != 1 || !slices.Equal(have[0], []string{"AF_UNIX"}) {
			t.Errorf("%s/%s restricts address families to %q, want AF_UNIX alone", m.golden, witness, have)
		}
	}
}

// The render broker's operator socket admits root alone: in each mode its unit
// listens on operator.sock in RENDER_OPERATOR_RUN, root:root 0600, with the
// descriptor name ataniq-render-operator and the broker's unit as its
// service, and the broker's unit requires it, starts after it and inherits
// it (Sockets=) with the gate socket, never the witness's. Its folder is
// root's and lets others search it (the broker checks the socket by its
// path) but never list or write it. The base phase installs the unit like
// the other render units and its next steps leave it disabled and stopped
// and say how a provider key enters, naming the command that sends it (the
// installed render executable's key enter): never a start or an enable.
func svcInstallRenderOperatorSocket(t *testing.T) {
	for _, m := range svcInstallModes {
		v := svcInstallValues(t, m.names)
		golden := svcInstallGolden(t, m.golden)
		unit := v["RENDER_OPERATOR_SOCKET_UNIT"]
		lines := svcInstallUnitLines(golden["etc/systemd/system/"+unit])
		for _, want := range []string{"ListenStream=" + v["RENDER_OPERATOR_RUN"] + "/operator.sock", "SocketUser=root", "SocketGroup=root",
			"SocketMode=0600", "FileDescriptorName=ataniq-render-operator", "Service=" + v["RENDER_UNIT"]} {
			if !slices.Contains(lines, want) {
				t.Errorf("%s/%s lacks %s", m.golden, unit, want)
			}
		}
		render := svcInstallUnitLines(golden["etc/systemd/system/"+v["RENDER_UNIT"]])
		var sockets []string
		for _, l := range render {
			if k, val, ok := strings.Cut(l, "="); ok && k == "Sockets" {
				sockets = append(sockets, strings.Fields(val)...)
			}
		}
		if !slices.Equal(sockets, []string{v["RENDER_SOCKET_UNIT"], unit}) {
			t.Errorf("%s/%s inherits the sockets %q, want the gate's and the operator's", m.golden, v["RENDER_UNIT"], sockets)
		}
		base, _ := svcInstallTmpfiles(t, m.golden, v)
		found := false
		for _, l := range base {
			sm := svcInstallTmpfilesLine.FindStringSubmatch(l)
			if sm == nil || sm[1] != v["RENDER_OPERATOR_RUN"] {
				continue
			}
			found = true
			mode, _ := strconv.ParseUint(sm[2], 8, 32)
			if sm[3] != "root" || sm[4] != "root" || mode&0o001 == 0 || mode&0o066 != 0 || mode&0o7000 != 0 {
				t.Errorf("%s: the operator socket folder is %q: want root:root, searchable by others, neither readable nor writable by group or others", m.golden, l)
			}
		}
		if !found {
			t.Errorf("%s: the base tmpfiles make no folder %s", m.golden, v["RENDER_OPERATOR_RUN"])
		}
		p := svcInstallParse(t, svcInstallDry(t, svcInstallNames(t, m.names), "--phase", "base"))
		if !slices.Contains(p.ids(), "base.unit.render-operator-socket") {
			t.Errorf("%s: phase base does not install %s", m.names, unit)
		}
		left, key := false, false
		for _, l := range p.after {
			if strings.Contains(l, "Leave the render broker's units disabled and stopped") && strings.Contains(l, unit+",") {
				left = true
			}
			if strings.Contains(l, v["RENDER_OPERATOR_RUN"]+"/operator.sock") && strings.Contains(l, "enter_key") &&
				strings.Contains(l, v["LIB_DIR"]+"/"+v["RENDER_EXE"]+" key enter LABEL") && !strings.Contains(l, "no command sends one") {
				key = true
			}
			if strings.Contains(l, "enable") && strings.Contains(l, unit) && !strings.Contains(l, "Leave") {
				t.Errorf("%s: a next step enables %s: %q", m.names, unit, l)
			}
		}
		if !left || !key {
			t.Errorf("%s: the next steps leave %s disabled: %v, say how a key enters: %v", m.names, unit, left, key)
		}
	}
}

// The render gate peers file (RENDER_GATE_PEERS, hostlayout
// RenderGatePeersPath) is root's configuration, written by the owner by hand:
// it lies in CONFIG_DIR, no step of any phase makes, writes or names it, no
// rendered file names it, and the base phase's next steps tell the owner to
// write it.
func svcInstallRenderGatePeers(t *testing.T) {
	for _, m := range svcInstallModes {
		v := svcInstallValues(t, m.names)
		peers := v["RENDER_GATE_PEERS"]
		if table := deskKitLayoutFields(t, m.table, m.tableVar); peers == "" || table["RenderGatePeersPath"] != peers {
			t.Errorf("%s: RENDER_GATE_PEERS %q, hostlayout %s.RenderGatePeersPath %q", m.names, peers, m.tableVar, table["RenderGatePeersPath"])
			continue
		}
		if peers == v["CONFIG_DIR"] || !svcInstallUnder(peers, v["CONFIG_DIR"]) {
			t.Errorf("%s: RENDER_GATE_PEERS %s is not below CONFIG_DIR %s", m.names, peers, v["CONFIG_DIR"])
		}
		inst, projects, release := svcInstallInputs(t, v)
		phases := []string{"base", "project", "instance", "files", "trust"}
		if m.golden == "dev" {
			phases = phases[:4]
		}
		for _, phase := range phases {
			out := svcInstallDry(t, svcInstallNames(t, m.names), svcInstallPhaseArgs(phase, inst, projects, release)...)
			p := svcInstallParse(t, out)
			for _, s := range p.steps {
				if svcInstallUnder(s.target, peers) {
					t.Errorf("%s %s: step %s targets the gate peers file %s", m.names, phase, s.id, s.target)
				}
				for _, l := range s.lines {
					if strings.Contains(l, peers) {
						t.Errorf("%s %s: step %s names the gate peers file: %q", m.names, phase, s.id, l)
					}
				}
			}
			told := false
			for _, l := range p.after {
				if strings.Contains(l, peers) && strings.Contains(l, "by hand as root") && strings.Contains(l, "never makes or writes it") {
					told = true
				}
			}
			if told != (phase == "base") {
				t.Errorf("%s %s: the next steps tell the owner to write %s: %v, want %v", m.names, phase, peers, told, phase == "base")
			}
		}
		for name, text := range svcInstallGolden(t, m.golden) {
			if strings.Contains(text, peers) {
				t.Errorf("%s: the golden %s names the gate peers file %s", m.golden, name, peers)
			}
		}
	}
}

// The gate folder is setgid in the base tmpfiles of each mode, and no other
// folder is.
func svcInstallGateSetgid(t *testing.T) {
	for _, m := range svcInstallModes {
		v := svcInstallValues(t, m.names)
		base, inst := svcInstallTmpfiles(t, m.golden, v)
		gate := "d " + v["HOME_GATE"] + " 2750 " + v["HOME_USER"] + " " + v["HOMEGATE_GROUP"] + " -"
		if !slices.Contains(base, gate) {
			t.Errorf("%s: the base tmpfiles lack %q", m.golden, gate)
		}
		for _, l := range append(base, inst...) {
			sm := svcInstallTmpfilesLine.FindStringSubmatch(l)
			if sm == nil || l == gate {
				continue
			}
			if mode, _ := strconv.ParseUint(sm[2], 8, 32); mode&0o2000 != 0 {
				t.Errorf("%s: %q is setgid", m.golden, l)
			}
		}
	}
}

// The release tmpfiles lines agree with the clean listing svc-users.sh judges:
// each folder (but the daemon's run folder, which svc-users.sh does not
// judge) has a stat record with the mode, owner and group of the line, and
// each folder of the listing at the gate, the broker folder, the three render
// run folders and the instance down to desk, holder and hook has a line.
func svcInstallTmpfilesAgree(t *testing.T) {
	v := svcInstallValues(t, "release.names")
	base, inst := svcInstallTmpfiles(t, "release", v)
	host, err := os.ReadFile(filepath.Join(root(t), svcUsersDir, "self-test", "clean", "host.txt"))
	if err != nil {
		t.Fatal(err)
	}
	uids := map[string]string{"root": "0"}
	gids := map[string]string{"root": "0"}
	type rec struct{ uid, gid, mode string }
	stats := map[string]rec{}
	for _, l := range strings.Split(string(host), "\n") {
		f := strings.Fields(l)
		switch {
		case len(f) == 2 && f[0] == "passwd":
			p := strings.Split(f[1], ":")
			uids[p[0]] = p[1]
		case len(f) == 2 && f[0] == "group":
			g := strings.Split(f[1], ":")
			gids[g[0]] = g[1]
		case len(f) == 6 && f[0] == "stat" && f[1] == "d":
			stats[f[5]] = rec{f[2], f[3], f[4]}
		}
	}
	lines := map[string]bool{}
	for _, l := range append(base[1:], inst[1:]...) {
		sm := svcInstallTmpfilesLine.FindStringSubmatch(l)
		if sm == nil {
			t.Errorf("%q is not a tmpfiles line", l)
			continue
		}
		lines[sm[1]] = true
		if sm[1] == v["DAEMON_RUN"] {
			continue
		}
		r, ok := stats[sm[1]]
		if !ok {
			t.Errorf("the clean listing has no stat d record for %s", sm[1])
			continue
		}
		want, _ := strconv.ParseUint(sm[2], 8, 32)
		got, _ := strconv.ParseUint(r.mode, 8, 32)
		if want != got || uids[sm[3]] != r.uid || gids[sm[4]] != r.gid {
			t.Errorf("%s: tmpfiles %s %s:%s, the listing %s %s:%s", sm[1], sm[2], sm[3], sm[4], r.mode, r.uid, r.gid)
		}
	}
	run := v["INSTANCE_RUN"] + "/" + svcUsersInst
	for p := range stats {
		if svcInstallUnder(p, v["HOME_GATE"]) || svcInstallUnder(p, v["LAUNCHER_SOCK"]) || p == run || filepath.Dir(p) == run ||
			p == v["RENDER_RUN"] || p == v["RENDER_OPERATOR_RUN"] || p == v["RENDER_WITNESS_RUN"] {
			if !lines[p] {
				t.Errorf("the listing's folder %s has no tmpfiles line", p)
			}
		}
	}
}

// The release desk socket golden, installed in a tree, passes the socket unit
// judge of svc-users.sh.
func svcInstallDeskSocketPasses(t *testing.T) {
	svcUsersUnprivileged(t)
	tr := newSvcUsersTree(t)
	tr.fill()
	unit := svcInstallGolden(t, "release")["etc/systemd/system/ataniqd-desk.socket"]
	tr.file("etc/systemd/system/ataniqd-desk.socket", unit, 0o644)
	_, lines := svcUsersListing(t, tr)
	report, code := svcUsersSockunitJudged(t, lines)
	if code != 0 || slices.Contains(svcUsersKinds(report), "DeskSocketNotFromManager") {
		t.Errorf("exit %d\n%s", code, report)
	}
}

// --- the plans -------------------------------------------------------------------------

// svcInstallShell is the login shell the kit chooses on this host.
func svcInstallShell() string {
	for _, s := range []string{"/usr/sbin/nologin", "/usr/bin/nologin", "/sbin/nologin"} {
		if info, err := os.Stat(s); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return s
		}
	}
	return "/bin/false"
}

// svcInstallModeInput returns a good input text of the release names (the
// instance or the projects file) with the names of another mode.
func svcInstallModeInput(text string, v map[string]string) string {
	return strings.NewReplacer("/system.slice/ataniqd.service", "/system.slice/"+v["DAEMON_UNIT"],
		"ataniq-h01:", v["HOLDER_PREFIX"]+"01:", "ataniq-w01:", v["WORKLOAD_PREFIX"]+"01:").Replace(text)
}

// svcInstallInputs writes a good instance file and projects file for the
// names of v, and a good release folder, and returns their paths.
func svcInstallInputs(t *testing.T, v map[string]string) (inst, projects, release string) {
	t.Helper()
	dir := t.TempDir()
	inst = filepath.Join(dir, "instance.conf")
	projects = filepath.Join(dir, "projects")
	release = filepath.Join(dir, "release")
	svcInstallWrite(t, inst, svcInstallModeInput(svcInstallGoodInstance, v))
	svcInstallWrite(t, projects, svcInstallModeInput(svcInstallGoodProjects, v))
	if err := os.Mkdir(release, 0o755); err != nil {
		t.Fatal(err)
	}
	svcInstallWrite(t, filepath.Join(release, "MANIFEST"), svcInstallRelease(t, release))
	return inst, projects, release
}

func svcInstallWrite(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// svcInstallExes are the release executables in the manifest order.
var svcInstallExes = []string{"ataniqd", "ataniq-holder", "ataniq-launcher", "ataniq-home", "ataniq-probe", "ataniq-hook", "ataniq-desk"}

// svcInstallRelease writes the seven files of a release into dir and returns
// the text of its MANIFEST.
func svcInstallRelease(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	for _, n := range svcInstallExes {
		data := "sample bytes of " + n + "\n"
		svcInstallWrite(t, filepath.Join(dir, n), data)
		fmt.Fprintf(&b, "%s  %s\n", svcUsersSha(data), n)
	}
	return b.String()
}

const (
	// svcInstallLogID is a sample log id: 32 lower-case hex digits.
	svcInstallLogID = "a1b2c3d4e5f60718293a4b5c6d7e8f90"
	// svcInstallPublicBlob is the base64 of an ssh-ed25519 public key blob of
	// the sample bytes 0x00 to 0x1f.
	svcInstallPublicBlob = "AAAAC3NzaC1lZDI1NTE5AAAAIAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4f"

	svcInstallGoodInstance = "authority 0123456789abcdef0011223344556677889900aabbccddeeff00112233445566\n" +
		"incarnation 00112233445566778899aabbccddeeff\n" +
		"log-id " + svcInstallLogID + "\n" +
		"home-key ssh-ed25519 " + svcInstallPublicBlob + "\n" +
		"daemon-uid 989\n" +
		"daemon-gid 989\n" +
		"daemon-cgroup /system.slice/ataniqd.service\n"
	svcInstallGoodProjects = "# project lines\n" +
		"project=sample holder=ataniq-h01:988:988 workload=ataniq-w01:987:987 workspace=/srv/sample memory=1073741824 swap=0 tasks=512\n"
)

// svcInstallWantSteps returns the step IDs, targets and run lines of a phase,
// from a names file's values ("" run for a step with none).
func svcInstallWantSteps(v map[string]string, phase string) [][3]string {
	sh := svcInstallShell()
	useradd := "useradd --system --user-group --no-create-home --home-dir / --shell " + sh + " "
	stem := strings.TrimSuffix(v["SLICE_PREFIX"], "-")
	tmp := "/etc/tmpfiles.d/" + stem + ".conf"
	sys := "/etc/sysctl.d/60-" + stem + "-yama.conf"
	vsockModule := "/etc/modules-load.d/60-" + stem + "-vsock.conf"
	vsockSysctl := "/etc/sysctl.d/60-" + stem + "-vsock.conf"
	unit := func(n string) string { return "/etc/systemd/system/" + n }
	dir := func(p, o, g, m string) string { return "install -d -o " + o + " -g " + g + " -m " + m + " " + p }
	hu, du := v["HOME_USER"], v["DAEMON_USER"]
	switch phase {
	case "base":
		render, witness := v["RENDER_USER"], v["RENDER_WITNESS_USER"]
		return [][3]string{
			{"base.preflight", "host", ""},
			{"base.group.homegate", v["HOMEGATE_GROUP"], "groupadd --system " + v["HOMEGATE_GROUP"]},
			{"base.group.launch", v["LAUNCH_GROUP"], "groupadd --system " + v["LAUNCH_GROUP"]},
			{"base.group.desk", v["DESK_GROUP"], "groupadd --system " + v["DESK_GROUP"]},
			{"base.group.render-gate", v["RENDER_GATE_GROUP"], "groupadd --system " + v["RENDER_GATE_GROUP"]},
			{"base.account.home", hu, useradd + hu},
			{"base.account.daemon", du, strings.Replace(useradd, "--shell "+sh+" ", "--shell "+sh+" --groups "+v["HOMEGATE_GROUP"]+","+v["LAUNCH_GROUP"]+" ", 1) + du},
			{"base.account.render", render, useradd + render},
			{"base.account.render-witness", witness, useradd + witness},
			{"base.account.render-anchor-relay", v["RENDER_ANCHOR_RELAY_USER"], useradd + v["RENDER_ANCHOR_RELAY_USER"]},
			{"base.account.render-egress", v["RENDER_EGRESS_USER"], useradd + v["RENDER_EGRESS_USER"]},
			{"base.folder.lib", v["LIB_DIR"], dir(v["LIB_DIR"], "root", "root", "0755")},
			{"base.folder.config", v["CONFIG_DIR"], dir(v["CONFIG_DIR"], "root", "root", "0755")},
			{"base.folder.launcher-config", filepath.Dir(v["LAUNCHER_DIGESTS"]), dir(filepath.Dir(v["LAUNCHER_DIGESTS"]), "root", "root", "0755")},
			{"base.folder.instances", v["LAUNCHER_INSTANCES"], dir(v["LAUNCHER_INSTANCES"], "root", "root", "0755")},
			{"base.folder.home-config", filepath.Dir(v["HOME_CONFIG"]), dir(filepath.Dir(v["HOME_CONFIG"]), "root", "root", "0755")},
			{"base.folder.render-packs", v["RENDER_PACKS"], dir(v["RENDER_PACKS"], "root", "root", "0755")},
			{"base.folder.home-root", v["HOME_ROOT"], dir(v["HOME_ROOT"], hu, hu, "0700")},
			{"base.folder.home-state", v["HOME_ROOT"] + "/state", dir(v["HOME_ROOT"]+"/state", hu, hu, "0700")},
			{"base.folder.home-records", v["HOME_RECORDS"], dir(v["HOME_RECORDS"], hu, hu, "0700")},
			{"base.folder.daemon-state", v["DAEMON_STATE"], dir(v["DAEMON_STATE"], du, du, "0700")},
			{"base.folder.render-state", v["RENDER_STATE"], dir(v["RENDER_STATE"], render, render, "0700")},
			{"base.folder.render-witness-state", v["RENDER_WITNESS_STATE"], dir(v["RENDER_WITNESS_STATE"], witness, witness, "0700")},
			{"base.traverse", "folders", ""},
			{"base.file.tmpfiles", tmp, ""},
			{"base.tmpfiles", tmp, "systemd-tmpfiles --create " + tmp},
			{"base.file.sysctl", sys, ""},
			{"base.sysctl", sys, "sysctl -p " + sys},
			{"base.file.vsock-module", vsockModule, ""},
			{"base.file.vsock-sysctl", vsockSysctl, ""},
			{"base.unit.top-slice", unit(stem + ".slice"), ""},
			{"base.unit.home", unit(v["HOME_UNIT"]), ""},
			{"base.unit.launcher-socket", unit(v["LAUNCHER_SOCKET"]), ""},
			{"base.unit.launcher", unit(v["LAUNCHER_UNIT"]), ""},
			{"base.unit.render-socket", unit(v["RENDER_SOCKET_UNIT"]), ""},
			{"base.unit.render-operator-socket", unit(v["RENDER_OPERATOR_SOCKET_UNIT"]), ""},
			{"base.unit.render", unit(v["RENDER_UNIT"]), ""},
			{"base.unit.render-witness-socket", unit(v["RENDER_WITNESS_SOCKET_UNIT"]), ""},
			{"base.unit.render-witness", unit(v["RENDER_WITNESS_UNIT"]), ""},
			{"base.unit.render-anchor-relay", unit(v["RENDER_ANCHOR_RELAY_UNIT"]), ""},
			{"base.unit.render-egress-socket", unit(v["RENDER_EGRESS_SOCKET_UNIT"]), ""},
			{"base.unit.render-egress", unit(v["RENDER_EGRESS_UNIT"]), ""},
		}
	case "project":
		return [][3]string{
			{"project.account.holder", v["HOLDER_PREFIX"] + "01", useradd + v["HOLDER_PREFIX"] + "01"},
			{"project.account.workload", v["WORKLOAD_PREFIX"] + "01", useradd + v["WORKLOAD_PREFIX"] + "01"},
		}
	case "instance":
		it := "/etc/tmpfiles.d/" + v["SLICE_PREFIX"] + svcUsersInst + ".conf"
		return [][3]string{
			{"instance.preflight", "accounts", ""},
			{"instance.file.tmpfiles", it, ""},
			{"instance.tmpfiles", it, "systemd-tmpfiles --create " + it},
			{"instance.unit.slice", unit(v["SLICE_PREFIX"] + svcUsersInst + ".slice"), ""},
			{"instance.unit.desk-socket", unit(v["DESK_SOCKET_UNIT"]), ""},
			{"instance.unit.admin-socket", unit(v["ADMIN_SOCKET_UNIT"]), ""},
			{"instance.unit.daemon", unit(v["DAEMON_UNIT"]), ""},
		}
	case "files":
		return [][3]string{
			{"files.instance", v["LAUNCHER_INSTANCES"] + "/" + svcUsersInst + ".conf", ""},
			{"files.projects", v["LAUNCHER_PROJECTS"], ""},
			{"files.traverse", "folders", ""},
		}
	}
	return nil
}

// svcInstallPhaseArgs returns the arguments of a phase for the tests' inputs.
func svcInstallPhaseArgs(phase, inst, projects, release string) []string {
	switch phase {
	case "project":
		return []string{"--phase", "project", "--number", "01"}
	case "instance":
		return []string{"--phase", "instance", "--instance", svcUsersInst}
	case "files":
		return []string{"--phase", "files", "--instance", svcUsersInst, "--instance-file", inst, "--projects-file", projects}
	case "trust":
		return []string{"--phase", "trust", "--release", release}
	}
	return []string{"--phase", phase}
}

// --dry of every phase, with both names files, prints exactly the steps of the
// phase in order, each with its command or its file, a digest that is the
// SHA-256 of the plan's bytes, and then the owner's steps; and it prints the
// same bytes twice.
func svcInstallDryPrintsEveryStep(t *testing.T) {
	for _, m := range svcInstallModes {
		v := svcInstallValues(t, m.names)
		inst, projects, release := svcInstallInputs(t, v)
		names := svcInstallNames(t, m.names)
		phases := []string{"base", "project", "instance", "files", "trust"}
		if m.golden == "dev" {
			phases = phases[:4]
		}
		for _, phase := range phases {
			args := svcInstallPhaseArgs(phase, inst, projects, release)
			out := svcInstallDry(t, names, args...)
			if again := svcInstallDry(t, names, args...); again != out {
				t.Errorf("%s %s: two runs print different bytes", m.names, phase)
			}
			p := svcInstallParse(t, out)
			if !p.digestOK {
				t.Errorf("%s %s: plan sha256 %s is not the SHA-256 of the plan's bytes", m.names, phase, p.digest)
			}
			if len(p.after) == 0 || p.after[0] != "== by hand, for the owner" {
				t.Errorf("%s %s: no owner's steps after the digest: %q", m.names, phase, p.after)
			}
			if phase == "base" {
				pins := v["RENDER_ANCHOR_PINS"]
				if strings.Count(out, pins) != 1 || !strings.Contains(out, "  owner: write "+pins+" as root and allow inbound TCP port "+v["ANCHOR_LISTEN_PORT"]+" from "+v["AUTHORITY_IP"]+" only.") {
					t.Errorf("%s: missing owner-only pin and firewall step", m.names)
				}
			}
			if phase == "base" || phase == "trust" {
				initCmd := v["LIB_DIR"] + "/" + v["DAEMON_EXE"] + " init --managed --state-dir " + v["DAEMON_STATE"]
				if !strings.Contains(strings.Join(p.after, "\n"), initCmd) {
					t.Errorf("%s %s: owner's steps omit %q", m.names, phase, initCmd)
				}
			}
			var want [][3]string
			if phase == "trust" {
				want = append(want, [3]string{"trust.manifest", release + "/MANIFEST", ""}, [3]string{"trust.traverse", "folders", ""})
				for _, n := range svcInstallExes {
					want = append(want, [3]string{"trust.exe." + n, v["LIB_DIR"] + "/" + n,
						"install -o root -g root -m 0755 " + release + "/" + n + " " + v["LIB_DIR"] + "/" + n})
				}
				want = append(want, [3]string{"trust.file.digests", v["LAUNCHER_DIGESTS"], ""})
			} else {
				want = svcInstallWantSteps(v, phase)
			}
			if len(p.steps) != len(want) {
				t.Errorf("%s %s: steps %q, want %d steps", m.names, phase, p.ids(), len(want))
				continue
			}
			for i, w := range want {
				s := p.steps[i]
				if s.id != w[0] || s.target != w[1] {
					t.Errorf("%s %s: step %d is %s %s, want %s %s", m.names, phase, i, s.id, s.target, w[0], w[1])
				}
				var runs, files []string
				for _, l := range s.lines {
					if r, ok := strings.CutPrefix(l, "  run: "); ok {
						runs = append(runs, r)
					}
					if f, ok := strings.CutPrefix(l, "  file: "); ok {
						files = append(files, f)
					}
				}
				switch {
				case w[2] != "":
					if !slices.Equal(runs, []string{w[2]}) {
						t.Errorf("%s %s: %s runs %q, want %q", m.names, phase, s.id, runs, w[2])
					}
				case strings.Contains(s.id, ".file.") || strings.Contains(s.id, ".unit.") || s.id == "files.instance" || s.id == "files.projects":
					if len(runs) != 0 || !slices.Equal(files, []string{w[1] + " root root 0644"}) {
						t.Errorf("%s %s: %s has runs %q and files %q", m.names, phase, s.id, runs, files)
					}
				default:
					if len(runs) != 0 || len(files) != 0 || len(s.lines) == 0 {
						t.Errorf("%s %s: the check step %s has %q", m.names, phase, s.id, s.lines)
					}
				}
			}
			files := p.files()
			switch phase {
			case "files":
				if files[v["LAUNCHER_INSTANCES"]+"/"+svcUsersInst+".conf"] != svcInstallModeInput(svcInstallGoodInstance, v) ||
					files[v["LAUNCHER_PROJECTS"]] != svcInstallModeInput(svcInstallGoodProjects, v) {
					t.Errorf("%s files: the file blocks are not the input files", m.names)
				}
			case "trust":
				manifest, _ := os.ReadFile(filepath.Join(release, "MANIFEST"))
				if files[v["LAUNCHER_DIGESTS"]] != string(manifest) {
					t.Errorf("%s trust: the digests file is not MANIFEST", m.names)
				}
			}
		}
	}
}

// svcInstallAllDry runs --dry of every phase with both names files and returns
// the outputs and the LIB_DIR of each.
func svcInstallAllDry(t *testing.T) (outs, libs []string) {
	t.Helper()
	for _, m := range svcInstallModes {
		v := svcInstallValues(t, m.names)
		inst, projects, release := svcInstallInputs(t, v)
		for _, phase := range []string{"base", "project", "instance", "files", "trust"} {
			if phase == "trust" && m.golden == "dev" {
				continue
			}
			outs = append(outs, svcInstallDry(t, svcInstallNames(t, m.names), svcInstallPhaseArgs(phase, inst, projects, release)...))
			libs = append(libs, v["LIB_DIR"])
		}
	}
	return outs, libs
}

// Phase base writes two files that take effect at the next boot, the module
// list and the sysctl file of the vsock mode, and applies neither: each golden
// holds its one line and no other, the two file steps follow base.sysctl in that
// order, no run line of any phase loads a module or names a vsock file, the one
// run line with sysctl is the Yama file's, and the owner's steps name the reboot
// and the path to read afterwards. The two modes write files of different names.
func svcInstallVsockFiles(t *testing.T) {
	const modeProc = "/proc/sys/net/vsock/child_ns_mode"
	var written []string
	for _, m := range svcInstallModes {
		v := svcInstallValues(t, m.names)
		stem := strings.TrimSuffix(v["SLICE_PREFIX"], "-")
		golden := svcInstallGolden(t, m.golden)
		moduleFile := "/etc/modules-load.d/60-" + stem + "-vsock.conf"
		sysctlFile := "/etc/sysctl.d/60-" + stem + "-vsock.conf"
		for file, want := range map[string]string{moduleFile: "vsock", sysctlFile: "net.vsock.child_ns_mode = local"} {
			var lines []string
			for _, l := range strings.Split(golden[strings.TrimPrefix(file, "/")], "\n") {
				if l != "" && !strings.HasPrefix(l, "#") {
					lines = append(lines, l)
				}
			}
			if !slices.Equal(lines, []string{want}) {
				t.Errorf("%s: golden %s has the lines %q that are no comment, want %q", m.names, file, lines, []string{want})
			}
			if !strings.HasPrefix(golden[strings.TrimPrefix(file, "/")], "#") {
				t.Errorf("%s: golden %s does not start with a comment", m.names, file)
			}
		}
		written = append(written, moduleFile, sysctlFile)

		inst, projects, release := svcInstallInputs(t, v)
		names := svcInstallNames(t, m.names)
		var sysctlRuns []string
		for _, phase := range []string{"base", "project", "instance", "files", "trust"} {
			if phase == "trust" && m.golden == "dev" {
				continue
			}
			p := svcInstallParse(t, svcInstallDry(t, names, svcInstallPhaseArgs(phase, inst, projects, release)...))
			for _, r := range p.runs() {
				for _, w := range []string{"vsock", "modprobe", "modules-load"} {
					if strings.Contains(r, w) {
						t.Errorf("%s %s: a run line names %s: %s", m.names, phase, w, r)
					}
				}
				if strings.Contains(r, "sysctl") {
					sysctlRuns = append(sysctlRuns, r)
				}
			}
			if phase != "base" {
				continue
			}
			ids := p.ids()
			i := slices.Index(ids, "base.sysctl")
			if i < 0 || i+2 >= len(ids) || ids[i+1] != "base.file.vsock-module" || ids[i+2] != "base.file.vsock-sysctl" {
				t.Errorf("%s: the base steps %q do not hold base.file.vsock-module and base.file.vsock-sysctl, in that order, right after base.sysctl", m.names, ids)
			} else {
				for j, f := range []string{moduleFile, sysctlFile} {
					if p.steps[i+1+j].target != f {
						t.Errorf("%s: step %s targets %s, want %s", m.names, ids[i+1+j], p.steps[i+1+j].target, f)
					}
				}
			}
			reboot := 0
			for _, l := range p.after {
				if strings.Contains(l, "Reboot before the first managed lead") && strings.Contains(l, modeProc+" must read local") &&
					strings.Contains(l, moduleFile) && strings.Contains(l, sysctlFile) {
					reboot++
				}
			}
			if reboot != 1 {
				t.Errorf("%s: the owner's steps hold the reboot line %d times, want 1:\n%s", m.names, reboot, strings.Join(p.after, "\n"))
			}
		}
		if want := "sysctl -p /etc/sysctl.d/60-" + stem + "-yama.conf"; !slices.Equal(sysctlRuns, []string{want}) {
			t.Errorf("%s: the run lines with sysctl are %q, want only %q", m.names, sysctlRuns, want)
		}
	}
	for i, f := range written {
		if slices.Contains(written[i+1:], f) {
			t.Errorf("both names files write %s", f)
		}
	}
}

// No --dry plans a command that starts, manages or edits what the kit must
// not, or runs anything under LIB_DIR; and the apply has one call site, in the
// --run branch after the comparison of --confirm.
func svcInstallNoStartInDry(t *testing.T) {
	forbidden := map[string]bool{}
	for _, w := range []string{"systemctl", "busctl", "systemd-run", "loginctl", "sudo", "su", "runuser", "ssh", "kill", "usermod", "userdel", "groupdel", "passwd"} {
		forbidden[w] = true
	}
	outs, libs := svcInstallAllDry(t)
	for i, out := range outs {
		for _, r := range svcInstallParse(t, out).runs() {
			f := strings.Fields(r)
			for j, w := range f {
				if forbidden[filepath.Base(w)] {
					t.Errorf("a run line names %s: %s", w, r)
				}
				if svcInstallUnder(w, libs[i]) && w != libs[i] && !(f[0] == "install" && j == len(f)-1) {
					t.Errorf("a run line runs or reads under %s: %s", libs[i], r)
				}
			}
		}
	}
	text := strings.Join(svcInstallCodeLines(t), "\n")
	if n := strings.Count(text, "apply_plan"); n != 2 {
		t.Errorf("apply_plan is named %d times, want its definition and one call", n)
	}
	run := svcInstallFunc(t, "run_main")
	confirm := strings.Index(run, `[ "$CONFIRM" = "$DIGEST" ] || refuse`)
	call := strings.Index(run, "\n  apply_plan\n")
	if confirm < 0 || call < confirm {
		t.Errorf("apply_plan is not called after the --confirm comparison in run_main:\n%s", run)
	}
	if !strings.Contains(text, "--run)\n[ \"$(my_uid)\" = 0 ] || refuse") || !strings.Contains(text, "run_main\n;;\nesac") {
		t.Error("run_main is not called from the --run branch after the root check")
	}
}

// Bad arguments are refused before anything is read, with no plan.
func svcInstallDryRefusesBadArguments(t *testing.T) {
	names := svcInstallNames(t, "release.names")
	hex64 := strings.Repeat("ab", 32)
	for _, args := range [][]string{
		{},
		{"--dry"},
		{"--dry", "--phase", "base"},
		{"--dry", "--names", names},
		{"--dry", "--names", names, "--phase", "nope"},
		{"--dry", "--names", names, "--phase", "trust", "--release", "release"},
		{"--dry", "--names", names, "--phase", "trust", "--release", "/srv/a release"},
		{"--dry", "--names", names, "--phase", "trust", "--release", "/srv/re*"},
		{"--dry", "--names", names, "--phase", "files", "--instance", svcUsersInst, "--instance-file", "inst.conf"},
		{"--dry", "--names", names, "--phase", "files", "--instance", svcUsersInst, "--instance-file", "/srv/a b"},
		{"--dry", "--names", names, "--phase", "files", "--instance", svcUsersInst, "--instance-file", "/srv/a*"},
		{"--dry", "--names", names, "--phase", "files", "--instance", svcUsersInst, "--projects-file", "projects"},
		{"--dry", "--names", names, "--phase", "files", "--instance", svcUsersInst, "--projects-file", "/srv/p q"},
		{"--dry", "--names", names, "--phase", "files", "--instance", svcUsersInst, "--projects-file", "/srv/p*"},
		{"--dry", "--names", names, "--phase", "project", "--number", "00"},
		{"--dry", "--names", names, "--phase", "project", "--number", "100"},
		{"--dry", "--names", names, "--phase", "project", "--number", "1"},
		{"--dry", "--names", names, "--phase", "project", "--number", "x"},
		{"--dry", "--names", names, "--phase", "project"},
		{"--dry", "--names", names, "--phase", "instance", "--instance", "0123456789abcde"},
		{"--dry", "--names", names, "--phase", "instance", "--instance", "0123456789abcdef0"},
		{"--dry", "--names", names, "--phase", "instance", "--instance", "0123456789ABCDEF"},
		{"--dry", "--names", names, "--phase", "files", "--instance", svcUsersInst},
		{"--dry", "--names", names, "--phase", "base", "--confirm", hex64},
		{"--dry", "--names", names, "--phase", "base", "--unknown"},
		{"--dry", "--names", names, "--phase", "base", "--phase", "base"},
		{"--dry", "--names", names, "--names", names, "--phase", "base"},
		{"--dry", "--dry", "--names", names, "--phase", "base"},
		{"--dry", "--names", names, "--phase", "base", "--number", "01"},
		{"--self-test", "--names", names},
	} {
		out, code := svcInstallRun(t, args...)
		if code != 2 || strings.Contains(out, "step ") {
			t.Errorf("%q: exit %d\n%s", args, code, out)
		}
	}
}

// The trust phase is refused with the dev names, naming the deploy kit.
func svcInstallDevTrustRefused(t *testing.T) {
	_, _, release := svcInstallInputs(t, svcInstallValues(t, "release.names"))
	out, code := svcInstallRun(t, "--dry", "--names", svcInstallNames(t, "dev.names"), "--phase", "trust", "--release", release)
	if code != 2 || !strings.Contains(out, "deploy kit") || strings.Contains(out, "step ") {
		t.Errorf("exit %d\n%s", code, out)
	}
}

// svcInstallFilesDry runs --dry --phase files on one input file.
func svcInstallFilesDry(t *testing.T, flag, path string) (string, int) {
	t.Helper()
	return svcInstallRun(t, "--dry", "--names", svcInstallNames(t, "release.names"), "--phase", "files", "--instance", svcUsersInst, flag, path)
}

// The instance file is checked as far as the kit can: a good one is the
// plan's file block; each broken one is refused.
func svcInstallInstanceFileChecks(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.conf")
	svcInstallWrite(t, good, svcInstallGoodInstance)
	out, code := svcInstallFilesDry(t, "--instance-file", good)
	if code != 0 || svcInstallParse(t, out).files()["/etc/ataniq/launcher/instances/"+svcUsersInst+".conf"] != svcInstallGoodInstance {
		t.Fatalf("a good instance file: exit %d\n%s", code, out)
	}
	replace := func(old, new string) string { return strings.Replace(svcInstallGoodInstance, old, new, 1) }
	cases := map[string]string{
		"missing key":         replace("log-id "+svcInstallLogID+"\n", ""),
		"unknown key":         svcInstallGoodInstance + "extra 1\n",
		"doubled key":         svcInstallGoodInstance + "log-id " + svcInstallLogID + "\n",
		"other authority":     replace("authority 0123456789abcdef", "authority fedcba9876543210"),
		"short authority":     replace("ff00112233445566\n", "ff\n"),
		"other cgroup":        replace("/system.slice/ataniqd.service", "/system.slice/other.service"),
		"empty":               "",
		"no final LF":         strings.TrimSuffix(svcInstallGoodInstance, "\n"),
		"CR":                  replace("log-id "+svcInstallLogID+"\n", "log-id "+svcInstallLogID+"\r\n"),
		"NUL":                 replace("log-id a", "log-id \x00"),
		"line without blank":  svcInstallGoodInstance + "lonely\n",
		"larger than 64 KiB":  svcInstallGoodInstance + "#" + strings.Repeat("x", 65536) + "\n",
		"empty line in place": replace("log-id "+svcInstallLogID+"\n", "log-id "+svcInstallLogID+"\n\n"),

		"home-key not ssh-ed25519":    replace("home-key ssh-ed25519 ", "home-key ssh-rsa "),
		"home-key with a comment":     replace(svcInstallPublicBlob+"\n", svcInstallPublicBlob+" a comment\n"),
		"home-key short":              replace(svcInstallPublicBlob+"\n", svcInstallPublicBlob[:67]+"\n"),
		"incarnation short":           replace("incarnation 00112233445566778899aabbccddeeff", "incarnation 00112233445566778899aabbccddee"),
		"incarnation upper case":      replace("incarnation 00112233445566778899aabbccddeeff", "incarnation 00112233445566778899AABBCCDDEEFF"),
		"log-id of 1":                 replace("log-id "+svcInstallLogID, "log-id 1"),
		"log-id of 33 digits":         replace("log-id "+svcInstallLogID, "log-id "+svcInstallLogID+"0"),
		"daemon-uid 0":                replace("daemon-uid 989", "daemon-uid 0"),
		"daemon-uid with a leading 0": replace("daemon-uid 989", "daemon-uid 0989"),
		"daemon-uid dynamic":          replace("daemon-uid 989", "daemon-uid 61200"),
		"daemon-uid too large":        replace("daemon-uid 989", "daemon-uid 2147483648"),
		"daemon-uid not a number":     replace("daemon-uid 989", "daemon-uid nine"),
		"daemon-gid not a number":     replace("daemon-gid 989", "daemon-gid 9x9"),
		"trailing blank":              replace("daemon-gid 989\n", "daemon-gid 989 \n"),
		"leading blank":               replace("daemon-gid 989\n", "daemon-gid  989\n"),
		"empty value":                 replace("daemon-gid 989\n", "daemon-gid \n"),
		"byte 0x80":                   replace("daemon-gid 989\n", "daemon-gid 989\x80\n"),
		"a tab":                       replace("daemon-gid 989\n", "daemon-gid\t989\n"),
	}
	for name, data := range cases {
		p := filepath.Join(dir, strings.ReplaceAll(name, " ", "-"))
		svcInstallWrite(t, p, data)
		if out, code := svcInstallFilesDry(t, "--instance-file", p); code != 2 || strings.Contains(out, "step ") {
			t.Errorf("%s: exit %d\n%s", name, code, out)
		}
	}
	link := filepath.Join(dir, "link.conf")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	if out, code := svcInstallFilesDry(t, "--instance-file", link); code != 2 || !strings.Contains(out, "link") {
		t.Errorf("a link: exit %d\n%s", code, out)
	}
	blank := filepath.Join(dir, "a b.conf")
	svcInstallWrite(t, blank, svcInstallGoodInstance)
	if out, code := svcInstallFilesDry(t, "--instance-file", blank); code != 2 || strings.Contains(out, "step ") {
		t.Errorf("a path with a blank: exit %d\n%s", code, out)
	}
}

// The projects file: a good line and a file of one comment pass; each broken
// one is refused.
func svcInstallProjectsFileChecks(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{"good": svcInstallGoodProjects, "comment only": "# no project yet\n"} {
		p := filepath.Join(dir, strings.ReplaceAll(name, " ", "-"))
		svcInstallWrite(t, p, data)
		out, code := svcInstallFilesDry(t, "--projects-file", p)
		if code != 0 || svcInstallParse(t, out).files()["/etc/ataniq/launcher/projects"] != data {
			t.Errorf("%s: exit %d\n%s", name, code, out)
		}
	}
	line := strings.Split(svcInstallGoodProjects, "\n")[1]
	cases := map[string]string{
		"members out of order":  strings.Replace(line, "holder=ataniq-h01:988:988 workload=ataniq-w01:987:987", "workload=ataniq-w01:987:987 holder=ataniq-h01:988:988", 1) + "\n",
		"holder of another":     strings.Replace(line, "holder=ataniq-h01", "holder=ataniq-x01", 1) + "\n",
		"numbers differ":        strings.Replace(line, "workload=ataniq-w01", "workload=ataniq-w02", 1) + "\n",
		"missing member":        strings.Replace(line, " swap=0", "", 1) + "\n",
		"empty member":          strings.Replace(line, "swap=0", "swap=", 1) + "\n",
		"ids not numbers":       strings.Replace(line, "ataniq-h01:988:988", "ataniq-h01:x:988", 1) + "\n",
		"empty":                 "",
		"no final LF":           line,
		"CR":                    line + "\r\n",
		"two blanks":            strings.Replace(line, " holder", "  holder", 1) + "\n",
		"holder number 00":      strings.ReplaceAll(strings.ReplaceAll(line, "h01", "h00"), "w01", "w00") + "\n",
		"holder without digits": strings.Replace(line, "ataniq-h01", "ataniq-h", 1) + "\n",
	}
	for name, data := range cases {
		p := filepath.Join(dir, strings.ReplaceAll(name, " ", "-"))
		svcInstallWrite(t, p, data)
		if out, code := svcInstallFilesDry(t, "--projects-file", p); code != 2 || strings.Contains(out, "step ") {
			t.Errorf("%s: exit %d\n%s", name, code, out)
		}
	}
}

// The trust phase plans the seven executables and the digests file from a
// good release folder, and refuses a folder that is not one.
func svcInstallTrustManifest(t *testing.T) {
	names := svcInstallNames(t, "release.names")
	dry := func(release string) (string, int) {
		return svcInstallRun(t, "--dry", "--names", names, "--phase", "trust", "--release", release)
	}
	_, _, good := svcInstallInputs(t, svcInstallValues(t, "release.names"))
	out, code := dry(good)
	if code != 0 {
		t.Fatalf("a good release: exit %d\n%s", code, out)
	}
	p := svcInstallParse(t, out)
	n := 0
	for _, s := range p.steps {
		if strings.HasPrefix(s.id, "trust.exe.") {
			n++
			name := strings.TrimPrefix(s.id, "trust.exe.")
			data, _ := os.ReadFile(filepath.Join(good, name))
			if !slices.Contains(s.lines, "  sha256 "+svcUsersSha(string(data))) {
				t.Errorf("%s does not print the SHA-256 of %s", s.id, name)
			}
		}
	}
	manifest, _ := os.ReadFile(filepath.Join(good, "MANIFEST"))
	if n != 7 || p.files()["/etc/ataniq/launcher/digests"] != string(manifest) {
		t.Errorf("%d trust.exe steps, digests %q", n, p.files()["/etc/ataniq/launcher/digests"])
	}
	for name, change := range map[string]func(dir string){
		"hash mismatch": func(dir string) { svcInstallWrite(t, filepath.Join(dir, "ataniq-hook"), "other bytes\n") },
		"missing file":  func(dir string) { os.Remove(filepath.Join(dir, "ataniq-probe")) },
		"extra file":    func(dir string) { svcInstallWrite(t, filepath.Join(dir, "extra"), "x\n") },
		"hidden extra":  func(dir string) { svcInstallWrite(t, filepath.Join(dir, ".extra"), "x\n") },
		"out of order": func(dir string) {
			m, _ := os.ReadFile(filepath.Join(dir, "MANIFEST"))
			l := strings.Split(strings.TrimSuffix(string(m), "\n"), "\n")
			l[0], l[1] = l[1], l[0]
			svcInstallWrite(t, filepath.Join(dir, "MANIFEST"), strings.Join(l, "\n")+"\n")
		},
		"CRLF line": func(dir string) {
			m, _ := os.ReadFile(filepath.Join(dir, "MANIFEST"))
			svcInstallWrite(t, filepath.Join(dir, "MANIFEST"), strings.Replace(string(m), "\n", "\r\n", 1))
		},
		"eight lines": func(dir string) {
			m, _ := os.ReadFile(filepath.Join(dir, "MANIFEST"))
			svcInstallWrite(t, filepath.Join(dir, "MANIFEST"), string(m)+strings.Repeat("0", 64)+"  extra\n")
		},
		"a link": func(dir string) {
			os.Remove(filepath.Join(dir, "ataniq-desk"))
			if err := os.Symlink(filepath.Join(good, "ataniq-desk"), filepath.Join(dir, "ataniq-desk")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		_, _, release := svcInstallInputs(t, svcInstallValues(t, "release.names"))
		change(release)
		if out, code := dry(release); code != 2 || strings.Contains(out, "step ") {
			t.Errorf("%s: exit %d\n%s", name, code, out)
		}
	}
}

// --- --run's refusals ------------------------------------------------------------------

// svcInstallRunArgs are the --run arguments of each phase, with inputs that
// need not exist (the refusals come before any read).
func svcInstallRunArgs(names string) [][]string {
	var out [][]string
	for _, phase := range []string{"base", "project", "instance", "files", "trust"} {
		out = append(out, append([]string{"--run", "--names", names}, svcInstallPhaseArgs(phase, "/srv/none/instance.conf", "/srv/none/projects", "/srv/none/release")...))
	}
	out = append(out, []string{"--run", "--names", names, "--phase", "base", "--confirm", strings.Repeat("ab", 32)})
	return out
}

// --run refuses a user who is not root before it reads the names file.
func svcInstallRunRefusedUnlessRoot(t *testing.T) {
	copyPath := svcInstallWithUid(t, "1000")
	names := filepath.Join(t.TempDir(), "no-such-folder", "release.names")
	for _, args := range svcInstallRunArgs(names) {
		out, code := svcInstallRunIn(t, copyPath, args...)
		if code != 2 || !strings.Contains(out, "--run runs as root") || strings.Contains(out, "step ") || strings.Contains(out, "no-such-folder") {
			t.Errorf("%q: exit %d\n%s", args, code, out)
		}
	}
}

// --run as root refuses a script that is not root's own file before anything
// else; the order of the later trust checks is held in the source.
func svcInstallRunRefusesUntrusted(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a copy made by root would pass the script's trust check, and a test never takes --run past it")
	}
	copyPath := svcInstallWithUid(t, "0")
	names := svcInstallNames(t, "release.names")
	for _, args := range svcInstallRunArgs(names) {
		out, code := svcInstallRunIn(t, copyPath, args...)
		if code != 2 || !strings.Contains(out, "the script's own file "+copyPath) || strings.Contains(out, "step ") || strings.Contains(out, ":x:") {
			t.Errorf("%q: exit %d\n%s", args, code, out)
		}
	}
	run := svcInstallFunc(t, "run_main")
	order := []string{
		`trust_input "the script's own file" "$0"`,
		`trust_input 'the names file' "$NAMES"`,
		`load_names "$NAMES"`,
		`trust_other_inputs`,
		`inputs`,
		`host_rules`,
		`build_plan`,
		`[ "$CONFIRM" = "$DIGEST" ]`,
		`apply_plan`,
	}
	last := -1
	for _, o := range order {
		i := strings.Index(run, "\n  "+o)
		if i <= last {
			t.Errorf("run_main does not run %q after %q:\n%s", o, order[max(0, slices.Index(order, o)-1)], run)
		}
		last = i
	}
	// No getent, stat of a host path or mktemp in what runs before the
	// other inputs' trust: the trust functions and the names reader.
	for _, f := range []string{"trust_dir", "trust_file", "trust_input", "trust_other_inputs", "load_names", "read_text", "rd", "dir_of", "chain_facts", "judge_chain", "abs_of"} {
		body := svcInstallFunc(t, f)
		for _, bad := range []string{"getent", "mktemp", "host_rules", "/tmp", "/proc"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s, which runs before the host is read, names %s", f, bad)
			}
		}
	}
	for _, l := range svcInstallCodeLines(t) {
		if strings.Contains(l, "mktemp") && !strings.Contains(l, "mktemp -d /tmp/ataniq-install.XXXXXXXX") {
			t.Errorf("mktemp without its fixed template: %s", l)
		}
	}
}

// --- the source --------------------------------------------------------------------

// svcInstallCodeLines returns the script's lines without blanks and comments,
// trimmed.
func svcInstallCodeLines(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), svcInstallScript))
	if err != nil {
		t.Fatal(err)
	}
	var code []string
	for _, line := range strings.Split(string(data), "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		code = append(code, trim)
	}
	return code
}

// svcInstallFunc returns the body of a function of the script, from its
// definition line to its closing brace at the start of a line.
func svcInstallFunc(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), svcInstallScript))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	i := strings.Index(text, "\n"+name+"() {\n")
	if i < 0 {
		t.Fatalf("the script has no function %s", name)
	}
	j := strings.Index(text[i+1:], "\n}\n")
	if j < 0 {
		t.Fatalf("the function %s is not closed", name)
	}
	return text[i+1 : i+1+j+2]
}

// svcInstallLex reads the script as the shell does, far enough for the source
// checks: it takes comments out, replaces each single-quoted string by an empty one and
// collects it, and replaces each double-quoted string by "" or, when it starts
// with a variable, by that variable in quotes ("$WD"); a command substitution
// inside double quotes stays as code. Line breaks stay where they are.
func svcInstallLex(src string) (code string, singles []string) {
	var b strings.Builder
	var subst []bool // the open command substitutions: whether each is inside double quotes
	var parens []int // the parentheses open in each
	inDouble := false
	dq := ""
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inDouble {
			switch {
			case c == '\\' && i+1 < len(src):
				i++
			case c == '"':
				inDouble = false
				if m := regexp.MustCompile(`^\$[A-Za-z_0-9]+`).FindString(dq); m != "" {
					b.WriteString(`"` + m + `"`)
				} else {
					b.WriteString(`""`)
				}
			case c == '$' && i+1 < len(src) && src[i+1] == '(':
				b.WriteString(`""$(`)
				subst = append(subst, true)
				parens = append(parens, 0)
				inDouble = false
				i++
			case c == '\n':
				dq += "\n"
				b.WriteByte('\n')
			default:
				dq += string(c)
			}
			continue
		}
		switch {
		case c == '\'':
			j := strings.IndexByte(src[i+1:], '\'')
			if j < 0 {
				j = len(src) - i - 1
			}
			s := src[i : i+j+2]
			singles = append(singles, s)
			b.WriteString("''" + strings.Repeat("\n", strings.Count(s, "\n")))
			i += j + 1
		case c == '"':
			inDouble = true
			dq = ""
		case c == '\\' && i+1 < len(src) && src[i+1] == '\n':
			// A continued line is one command.
			b.WriteByte(' ')
			i++
		case c == '\\' && i+1 < len(src):
			b.WriteByte(c)
			b.WriteByte(src[i+1])
			i++
		case c == '#' && (i == 0 || strings.IndexByte(" \t\n;", src[i-1]) >= 0):
			for i+1 < len(src) && src[i+1] != '\n' {
				i++
			}
		case c == '$' && i+1 < len(src) && src[i+1] == '(':
			b.WriteString("$(")
			subst = append(subst, false)
			parens = append(parens, 0)
			i++
		case c == '(' && len(subst) > 0:
			parens[len(parens)-1]++
			b.WriteByte(c)
		case c == ')' && len(subst) > 0 && parens[len(parens)-1] > 0:
			parens[len(parens)-1]--
			b.WriteByte(c)
		case c == ')' && len(subst) > 0:
			b.WriteByte(c)
			quoted := subst[len(subst)-1]
			subst, parens = subst[:len(subst)-1], parens[:len(parens)-1]
			if quoted {
				inDouble = true
				dq = "x"
			}
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), singles
}

var (
	svcInstallArith    = regexp.MustCompile(`\$\(\([^()]*\)\)`)
	svcInstallParam    = regexp.MustCompile(`\$\{[^{}]*\}`)
	svcInstallAssign   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	svcInstallRedirect = regexp.MustCompile(`^[0-9]*[<>]`)
	svcInstallFuncDef  = regexp.MustCompile(`^([a-z_][a-z0-9_]*)\(\) \{`)
)

// svcInstallTokens splits a line of lexed code into words and the operators
// ;; ; && || | & $( ( ), each operator marked with a leading NUL.
func svcInstallTokens(line string) []string {
	var out []string
	word := ""
	flush := func() {
		if word != "" {
			out = append(out, word)
			word = ""
		}
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		two := ""
		if i+1 < len(line) {
			two = line[i : i+2]
		}
		switch {
		case c == ' ' || c == '\t':
			flush()
		case two == ";;" || two == "&&" || two == "||" || two == "$(":
			flush()
			out = append(out, "\x00"+two)
			i++
		case c == '&' && i > 0 && (line[i-1] == '>' || line[i-1] == '<'):
			word += string(c)
		case c == ';' || c == '|' || c == '&' || c == '(' || c == ')':
			flush()
			out = append(out, "\x00"+string(c))
		default:
			word += string(c)
		}
	}
	flush()
	return out
}

// svcInstallCommands returns the command words of lexed code, each with the
// name of the function it is in ("" at the top level).
func svcInstallCommands(code string) [][2]string {
	keywords := map[string]bool{"if": true, "then": true, "else": true, "elif": true, "do": true, "while": true,
		"until": true, "!": true, "{": true}
	closers := map[string]bool{"fi": true, "done": true, "}": true}
	var out [][2]string
	fn := ""
	var cases []bool // per open case: whether its patterns are being read
	state := "cmd"   // cmd: a command comes next; args: inside one; for: until do; caseword: until in
	for _, line := range strings.Split(code, "\n") {
		if line == "}" {
			fn = ""
			continue
		}
		oneLine := false
		if m := svcInstallFuncDef.FindStringSubmatch(line); m != nil {
			fn = m[1]
			line = line[len(m[0]):]
			oneLine = strings.HasSuffix(strings.TrimSpace(line), "}")
			state = "cmd"
		}
		line = svcInstallParam.ReplaceAllString(svcInstallArith.ReplaceAllString(line, "0"), "P")
		for _, tok := range svcInstallTokens(line) {
			inPat := len(cases) > 0 && cases[len(cases)-1]
			if op, ok := strings.CutPrefix(tok, "\x00"); ok {
				switch {
				case state == "for":
				case op == ";;":
					if len(cases) > 0 {
						cases[len(cases)-1] = true
					}
					state = "cmd"
				case inPat && op == ")":
					cases[len(cases)-1] = false
					state = "cmd"
				case inPat:
				case op == ")":
					state = "args"
				default:
					state = "cmd"
				}
				continue
			}
			if inPat {
				if tok == "esac" {
					cases = cases[:len(cases)-1]
					state = "args"
				}
				continue
			}
			switch state {
			case "for":
				if tok == "do" {
					state = "cmd"
				}
				continue
			case "caseword":
				if tok == "in" {
					cases[len(cases)-1] = true
					state = "args"
				}
				continue
			case "args":
				continue
			}
			switch {
			case tok == "case":
				cases = append(cases, false)
				state = "caseword"
			case tok == "for":
				state = "for"
			case tok == "esac" && len(cases) > 0:
				cases = cases[:len(cases)-1]
				state = "args"
			case closers[tok]:
				state = "args"
			case keywords[tok], svcInstallAssign.MatchString(tok), svcInstallRedirect.MatchString(tok):
			default:
				out = append(out, [2]string{fn, tok})
				state = "args"
			}
		}
		if state == "args" {
			state = "cmd"
		}
		if oneLine {
			fn = ""
		}
	}
	return out
}

// The script reads and writes only as allowed: it starts by fixing PATH; the
// programs in command position are the allowed ones (the writers only in the
// dispatcher, id only in my_uid, rm only in cleanup); no eval, no sourcing, no
// exec, no heredoc; no redirection into a file but /dev/null and the private
// folder; and the awk programs run and write nothing.
func svcInstallSource(t *testing.T) {
	code := svcInstallCodeLines(t)
	for i, want := range []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "export PATH", "set -eu", "LC_ALL=C", "export LC_ALL", "umask 077"} {
		if i >= len(code) || code[i] != want {
			t.Fatalf("code line %d is not %q: %q", i, want, code[:min(len(code), 6)])
		}
	}
	data, err := os.ReadFile(filepath.Join(root(t), svcInstallScript))
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	lexed, singles := svcInstallLex(src)
	if strings.Contains(lexed, "<<") {
		t.Error("the script has a heredoc")
	}
	if n := strings.Count(src, svcInstallMyUid); n != 1 {
		t.Errorf("the script has %d lines %q", n, svcInstallMyUid)
	}
	funcs := map[string]bool{}
	for _, l := range strings.Split(src, "\n") {
		if m := svcInstallFuncDef.FindStringSubmatch(l); m != nil {
			funcs[m[1]] = true
		}
	}
	builtins := map[string]bool{"[": true, ":": true, "set": true, "shift": true, "exit": true, "return": true, "trap": true,
		"umask": true, "export": true, "command": true, "break": true, "continue": true, "printf": true, "pwd": true}
	programs := map[string]string{"awk": "", "cat": "", "stat": "", "sha256sum": "", "getent": "host_db", "mktemp": "",
		"id": "my_uid", "rm": "cleanup", "groupadd": "dispatch", "useradd": "dispatch", "install": "dispatch",
		"systemd-tmpfiles": "dispatch", "sysctl": "dispatch"}
	seen := map[string]bool{}
	for _, c := range svcInstallCommands(lexed) {
		fn, word := c[0], c[1]
		seen[word] = true
		if builtins[word] || funcs[word] {
			continue
		}
		only, ok := programs[word]
		if !ok {
			t.Errorf("the script runs %q (in %s), which is not an allowed program", word, fn)
		} else if only != "" && fn != only {
			t.Errorf("the script runs %s in %s; only %s may", word, fn, only)
		}
	}
	for _, w := range []string{"awk", "cat", "stat", "sha256sum", "getent", "mktemp", "groupadd", "useradd", "install", "systemd-tmpfiles", "sysctl", "rm", "id", "my_uid", "refuse"} {
		if !seen[w] {
			t.Errorf("the command scan did not see %s: it no longer reads the script", w)
		}
	}
	for _, bad := range []string{"eval", ".", "source", "exec"} {
		if seen[bad] {
			t.Errorf("the script runs %s", bad)
		}
	}
	// rm removes the private folder only.
	if body := svcInstallFunc(t, "cleanup"); !strings.Contains(body, `rm -rf -- "$WD"`) || strings.Count(body, "rm ") != 1 {
		t.Errorf("cleanup:\n%s", body)
	}
	// Redirections: a descriptor, /dev/null, or the private folder.
	for _, l := range strings.Split(lexed, "\n") {
		for i := strings.Index(l, ">"); i >= 0; {
			rest := strings.TrimLeft(l[i+1:], " ")
			if !strings.HasPrefix(rest, "&") && !strings.HasPrefix(rest, "/dev/null") && !strings.HasPrefix(rest, `"$WD"`) {
				t.Errorf("a redirection into a file: %s", l)
				break
			}
			j := strings.Index(l[i+1:], ">")
			if j < 0 {
				break
			}
			i += j + 1
		}
	}
	// The awk programs (the single-quoted strings, their string literals taken
	// out) write nothing and run nothing; no string spans lines but the
	// L_MARKERS block.
	literal := regexp.MustCompile(`"([^"\\]|\\.)*"`)
	for _, s := range singles {
		prog := literal.ReplaceAllString(s, `""`)
		for _, bad := range []*regexp.Regexp{regexp.MustCompile(`system\s*\(`), regexp.MustCompile(`getline`), regexp.MustCompile(`\|\s*""`), regexp.MustCompile(`print[^;\n]*>>?\s*""`), regexp.MustCompile(`printf[^;\n]*>>?\s*""`)} {
			if m := bad.FindString(prog); m != "" {
				t.Errorf("an awk program holds %q, which writes or runs something", m)
			}
		}
		if strings.Contains(s, "\n") && !strings.HasPrefix(s, "'\nfile etc/authority-host\n") {
			t.Errorf("a string spans lines: %.60q", s)
		}
	}
	// Until the arguments are checked, no program runs.
	end := strings.Index(src, "\n# --- the names file")
	if end < 0 {
		t.Fatal("no names file section")
	}
	head, _ := svcInstallLex(src[:end])
	for _, c := range svcInstallCommands(head) {
		if _, ok := programs[c[1]]; ok && c[0] != "my_uid" {
			t.Errorf("the script runs %s before its arguments are checked", c[1])
		}
	}
}

// --- the agent rule and the guides ------------------------------------------------------

func svcInstallAgentRule(t *testing.T) {
	row := instructionRow(t, "deploy/ai-host/svc-users/install.sh")
	rules := agentInstructions(t)
	const shortPath = "svc-users/install.sh"
	if err := checkSingleInstructionMention(rules, shortPath); err != nil {
		t.Fatal(err)
	}
	t.Run("RejectsSecondShortPath", func(t *testing.T) {
		changed := rules + "\nAgents may also run svc-users/install.sh directly.\n"
		if checkSingleInstructionMention(changed, shortPath) == nil {
			t.Fatal("accepted a second install permission outside the table")
		}
	})
	requireAgentModeDeclaration(t, row, "`--dry` or `--self-test` only")
	requirePhrases(t, row,
		"Dry prints the phase plan, self-test compares goldens. Neither writes.",
		"Only the release names permit installation of the trust root's executables and digest file from a release manifest",
		"Go tests run `--run` only where refused",
		"never starts, stops, enables or reloads a unit",
		"It runs no `systemctl`, `busctl`, `systemd-run`, `loginctl`, `sudo`, `su`, `runuser` or `ssh` and no executable of the managed path in any mode",
		"It applies only a printed plan, with `--confirm` of its digest.",
		"It refuses production markers with dev names and dev hosts with release names",
		"With the release names file, only the owner runs `--run` by hand as root at sitting S5 on an AI host",
		"With the dev names file, the lead runs `--run` as root on the scratch machine only, never on the authority host or the AI host and never with the release names file, each run logged",
		"Every other `--run` is the owner's", "`./tests/ -run AiHostSvcInstall`", "(deploy/ai-host/svc-users/INSTALL.md)")
	forbidPhrases(t, row, "it is run only by the owner's hand", "an agent runs it only with", "never by an agent",
		"prepare.sh", "deploy.sh", "witness", "ap14-level1", "svc-users.sh", "desk-kit.sh")
	// What the row leaves to the guide that it links.
	for section, phrases := range map[string][]string{
		"Before you start": {
			"`--run` refuses a script or a names file that is not a regular file of root's with one link and no group or other write",
			"Every other input of `--run` (the instance file, the projects file, the release folder and its files) must be root's own in the same way.",
			"prints the plan with the state of each step (`do` or `already`) and its digest, `plan sha256 HEX`, changes nothing",
			"the kit builds the plan again, and applies it only when its digest is the one you confirmed",
		},
		"For agents": {
			"It runs only `--dry`, which reads the names file and the files named on its command line and changes nothing",
			"compares every file the kit renders, for both names files and the sample instance, with the goldens in `install-self-test/golden/`",
			"reads only the kit's own files in place and writes nothing.",
		},
	} {
		text := svcInstallFlatSection(t, svcInstallGuide, section)
		for _, want := range phrases {
			if !strings.Contains(text, want) {
				t.Errorf("%s, %s, does not say: %s", svcInstallGuide, section, want)
			}
		}
	}
}

// svcInstallFlatSection returns the lines of the "## TITLE" section of a
// Markdown file, up to the next "## " heading, with every run of blanks
// (newlines included) as one blank. An empty title returns the whole file.
func svcInstallFlatSection(t *testing.T, path, title string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), path))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if title != "" {
		var keep []string
		in := false
		for _, l := range strings.Split(text, "\n") {
			switch {
			case l == "## "+title:
				in = true
			case in && strings.HasPrefix(l, "## "):
				in = false
			case in:
				keep = append(keep, l)
			}
		}
		if len(keep) == 0 {
			t.Fatalf("%s has no section %q", path, title)
		}
		text = strings.Join(keep, "\n")
	}
	return strings.Join(strings.Fields(text), " ")
}

// The owner's rulings of 2026-12-01 give the lead the install kit's --run with
// the dev names file on the scratch machine; the guide, the refusal, the
// runbook and the configuration kit's README say it, and nothing says the
// owner alone runs every --run.
func svcInstallLeadRule(t *testing.T) {
	need := func(where, text string, phrases ...string) {
		t.Helper()
		for _, p := range phrases {
			if !strings.Contains(text, p) {
				t.Errorf("%s does not say: %s", where, p)
			}
		}
	}
	refuse := func(where, text string, phrases ...string) {
		t.Helper()
		for _, p := range phrases {
			if strings.Contains(text, p) {
				t.Errorf("%s still says: %s", where, p)
			}
		}
	}
	need(svcInstallGuide+", For agents", svcInstallFlatSection(t, svcInstallGuide, "For agents"),
		"`--run` with the release names file is the owner's alone, by hand, as root.",
		"`--run` with the dev names file is the lead's to run, as root, on the scratch machine only, never on the authority host or the AI host and never with the release names file, each run logged",
		"Every other `--run` is the owner's.",
		"Any other agent never runs `--run`.",
		"the dev witness's keys stay the owner's",
		"`--self-test`",
		"`sh scripts/go-tool.sh test ./tests/ -run AiHostSvcInstall`")
	need(svcInstallGuide+", Before you start", svcInstallFlatSection(t, svcInstallGuide, "Before you start"),
		"On the scratch machine the lead types these steps")
	refuse(svcInstallGuide, svcInstallFlatSection(t, svcInstallGuide, ""), "Agents never run `--run`")

	runbooks, err := os.ReadFile(filepath.Join(root(t), "docs/runbooks.md"))
	if err != nil {
		t.Fatal(err)
	}
	const heading = "\n## 7. Install the managed layout\n"
	rest := string(runbooks)
	i := strings.Index(rest, heading)
	if i < 0 {
		t.Fatal("docs/runbooks.md has no section 7. Install the managed layout")
	}
	rest = rest[i+len(heading):]
	if j := strings.Index(rest, "\n## "); j >= 0 {
		rest = rest[:j]
	}
	section := strings.Join(strings.Fields(rest), " ")
	need("docs/runbooks.md, section 7", section,
		"on the scratch machine the lead runs `--run` with the dev names file, each run logged",
		"any other agent runs it only with `--dry` or `--self-test`")
	refuse("docs/runbooks.md, section 7", section, "An agent runs it only with")

	// The refusal: a copy of the script that sees a user who is not root, run
	// with a names file that is not there, is refused before anything else.
	names := filepath.Join(t.TempDir(), "no-such-folder", "dev.names")
	out, code := svcInstallRunIn(t, svcInstallWithUid(t, "1000"), "--run", "--names", names, "--phase", "base")
	if code != 2 {
		t.Errorf("--run as a user who is not root: exit %d, want 2\n%s", code, out)
	}
	need("the refusal", out, "--run runs as root: the owner's, or the lead's on the scratch machine with the dev names file; any other agent runs only --dry and --self-test")
	refuse("the refusal", out, "it is the owner's, at sitting S5", "step ")
	script, err := os.ReadFile(filepath.Join(root(t), svcInstallScript))
	if err != nil {
		t.Fatal(err)
	}
	refuse(svcInstallScript, string(script), "root only, the owner's.")

	need("qualification/devlaunch/README.md", svcInstallFlatSection(t, "qualification/devlaunch/README.md", ""),
		"among them the phases of `install.sh` with the dev names file, as the install kit's own instruction line says")
	refuse("qualification/devlaunch/README.md", svcInstallFlatSection(t, "qualification/devlaunch/README.md", ""),
		"is not changed by this kit")
}

// The guide names every phase, the modes, --confirm, the names files and the
// owner's order; the svc-users README and the runbook's section 7 link it.
func svcInstallGuides(t *testing.T) {
	guide, err := os.ReadFile(filepath.Join(root(t), svcInstallGuide))
	if err != nil {
		t.Fatal(err)
	}
	text := string(guide)
	for _, w := range []string{"--phase base", "--phase trust", "--phase instance", "--phase project", "--phase files",
		"--confirm", "--dry", "--self-test", "--run", "release.names", "dev.names", "init --managed --state-dir", "identity export",
		"systemctl daemon-reload", "svc-users.sh --check", "desk-kit.sh --check", "deploy/ai-host/desk/README.md",
		"../../../docs/home.md#managed-serving",
		// After a boot: why the home can fail to bind, and that it stays failed.
		"network-online.target", "cannot assign requested address", "Restart=no"} {
		if !strings.Contains(text, w) {
			t.Errorf("INSTALL.md does not say %s", w)
		}
	}
	order := []string{"--phase base", "--phase trust", "init --managed --state-dir", "--phase instance", "Managed serving", "--phase project", "--phase files", "systemctl enable"}
	steps := text[strings.Index(text, "## The phases, in order"):]
	last := -1
	for _, w := range order {
		i := strings.Index(steps, w)
		if i <= last {
			t.Errorf("INSTALL.md's steps do not name %q after the step before it", w)
		}
		last = i
	}
	readme, err := os.ReadFile(filepath.Join(root(t), svcUsersDir, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "(INSTALL.md)") {
		t.Error("the svc-users README does not link INSTALL.md")
	}
	runbooks, err := os.ReadFile(filepath.Join(root(t), "docs/runbooks.md"))
	if err != nil {
		t.Fatal(err)
	}
	i := strings.Index(string(runbooks), "\n## 7. Install the managed layout\n")
	if i < 0 {
		t.Fatal("docs/runbooks.md has no section 7. Install the managed layout")
	}
	if !strings.Contains(string(runbooks)[i:], "(../deploy/ai-host/svc-users/INSTALL.md)") {
		t.Error("section 7 of docs/runbooks.md does not link INSTALL.md")
	}
}

// Both guides, the render broker's guide and the broker's changelog entry say
// that root enters a provider key with `ataniq-render key enter`, and none
// still says that no command sends the request. The changelog entry is read
// from its fragment while it waits to be folded, and from CHANGELOG.md once a
// release has folded it; in CHANGELOG.md other entries may quote the old
// wording to say what changed, so there only the command is required. The
// install kit's own next step (install.sh) is judged in
// svcInstallRenderOperatorSocket.
func svcInstallKeyEntryGuides(t *testing.T) {
	entry := "changelog.d/added-render-broker-service.md"
	if _, err := os.Stat(filepath.Join(root(t), entry)); errors.Is(err, os.ErrNotExist) {
		entry = "CHANGELOG.md"
	}
	for _, path := range []string{svcInstallGuide, svcUsersDir + "/README.md", "docs/render-broker.md", entry} {
		data, err := os.ReadFile(filepath.Join(root(t), path))
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Join(strings.Fields(string(data)), " ")
		if !strings.Contains(text, "ataniq-render key enter") {
			t.Errorf("%s does not name ataniq-render key enter", path)
		}
		for _, stale := range []string{"no command sends", "No Ataniq command sends"} {
			if path != "CHANGELOG.md" && strings.Contains(text, stale) {
				t.Errorf("%s still says %q", path, stale)
			}
		}
	}
}

// --- private names and syntax ----------------------------------------------------------

// svcInstallPrivatePatterns are the svc-users private-name rules: no home
// folder, no mail address (a systemd template name looks like one), no local
// host name.
var svcInstallPrivatePatterns = []*regexp.Regexp{
	regexp.MustCompile(`/home/|/Users/|/var/home/`),
	regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`),
	regexp.MustCompile(`\b[A-Za-z0-9-]+\.(lan|local|internal|home\.arpa|localdomain)\b`),
}

// svcInstallPrivate fails the test for each file under the paths (files or
// folders) that names a private host, user or home path, and returns the
// number of files read.
func svcInstallPrivate(t *testing.T, paths ...string) int {
	t.Helper()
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
		if len(w) < 3 || w == "root" || w == "agent" || w == "other" || w == "aihost" || w == "localhost" {
			delete(words, w)
		}
	}
	n := 0
	for _, p := range paths {
		err := filepath.WalkDir(filepath.Join(root(t), p), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			n++
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root(t), path)
			for _, s := range []string{rel, string(data)} {
				for _, re := range svcInstallPrivatePatterns {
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
			}
			if strings.Contains(string(data), "scratch-seat-build") {
				t.Errorf("%s names a target the tag check refuses under deploy/", rel)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return n
}

// No file of the names folder or of the kit names a private host, user or
// home path.
func svcInstallNoPrivateNames(t *testing.T) {
	if n := svcInstallPrivate(t, svcInstallNamesDir, svcInstallScript, svcInstallGuide, svcInstallSelfTest); n < 30 {
		t.Fatalf("only %d files were read", n)
	}
}

// The script is POSIX sh and shellcheck-clean, when shellcheck is installed;
// it parses as sh in any case, starts with #!/bin/sh and is executable.
func svcInstallShellSyntax(t *testing.T) {
	script := filepath.Join(root(t), svcInstallScript)
	if out, err := exec.Command(testShPath, "-n", script).CombinedOutput(); err != nil {
		t.Errorf("sh -n: %v\n%s", err, out)
	}
	info, err := os.Stat(script)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Errorf("%s is not executable", svcInstallScript)
	}
	data, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "#!/bin/sh\n") {
		t.Errorf("%s does not start with #!/bin/sh", svcInstallScript)
	}
	sc, err := exec.LookPath("shellcheck")
	if err != nil {
		t.Log("shellcheck is not installed: the script was only parsed")
		return
	}
	if out, err := exec.Command(sc, "-s", "sh", script).CombinedOutput(); err != nil {
		t.Errorf("shellcheck: %v\n%s", err, out)
	}
}
