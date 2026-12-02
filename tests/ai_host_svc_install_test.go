package tests

// The checks of the names files of the managed layout (deploy/ai-host/names/)
// and of deploy/ai-host/svc-users/install.sh, the owner's install of that
// layout. No test runs install.sh with --run past its refusals: every run is
// --self-test, --dry, or a --run that is refused before it reads the host. No
// test opens a socket, runs systemd, sudo or root, or reads the host's
// accounts. The tests read internal/hostlayout and the Go constants with
// go/parser and never import them.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	svcInstallNamesDir = "deploy/ai-host/names"
	svcInstallScript   = "deploy/ai-host/svc-users/install.sh"
	svcInstallSelfTest = "deploy/ai-host/svc-users/install-self-test"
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
	{"DAEMON_EXE", "DaemonExe", "exe"},
	{"HOME_EXE", "HomeExe", "exe"},
	{"LAUNCHER_EXE", "LauncherExe", "exe"},
	{"HOLDER_EXE", "HolderExe", "exe"},
	{"PROBE_EXE", "ProbeExe", "exe"},
	{"HOOK_EXE", "HookExe", "exe"},
	{"DESK_EXE", "DeskExe", "exe"},
	{"DAEMON_USER", "DaemonUser", "account"},
	{"HOME_USER", "HomeUser", "account"},
	{"HOLDER_PREFIX", "HolderUserPrefix", "prefix"},
	{"WORKLOAD_PREFIX", "WorkloadUserPrefix", "prefix"},
	{"DESK_USER", "DeskUser", "account"},
	{"HOMEGATE_GROUP", "HomeGateGroup", "account"},
	{"LAUNCH_GROUP", "LaunchGroup", "account"},
	{"DESK_GROUP", "DeskGroup", "account"},
	{"SLICE_PREFIX", "SlicePrefix", "sliceprefix"},
	{"DAEMON_UNIT", "DaemonUnit", "service"},
	{"HOME_UNIT", "HomeUnit", "service"},
	{"LAUNCHER_UNIT", "LauncherUnit", "service"},
	{"LAUNCHER_SOCKET", "LauncherSocket", "socket"},
	{"DESK_SOCKET_UNIT", "", "socket"},
	{"ADMIN_SOCKET_UNIT", "", "socket"},
	{"DAEMON_STATE", "", "path"},
	{"DAEMON_RUN", "", "path"},
	{"HOME_CONFIG", "", "path"},
	{"HOME_ROOT", "", "path"},
	{"HOME_RECORDS", "", "path"},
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
	t.Run("SelfTestPasses", svcInstallSelfTestPasses)
	t.Run("SelfTestRefusesRoot", svcInstallSelfTestRefusesRoot)
	t.Run("SelfTestCatchesDrift", svcInstallSelfTestCatchesDrift)
	t.Run("TmpfilesGolden", svcInstallTmpfilesGolden)
	t.Run("GateFolderSetgidInTmpfiles", svcInstallGateSetgid)
	t.Run("TmpfilesAgreesWithSvcUsers", svcInstallTmpfilesAgree)
	t.Run("DeskSocketPassesSvcUsers", svcInstallDeskSocketPasses)
	t.Run("SourceRunsOnlyAllowedTools", svcInstallSource)
	t.Run("NoPrivateNames", svcInstallNoPrivateNames)
	t.Run("ShellSyntax", svcInstallShellSyntax)
}

// --- the names files ------------------------------------------------------------

// Both names files hold exactly the closed list, each entry from its source:
// a hostlayout entry equals that field of the file's table (or the build's Mode
// constant), and only the seven kit keys are kit values. The script's own list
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
		if kit != 7 {
			t.Errorf("the closed list has %d kit keys, want 7", kit)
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
// two tmpfiles files and the sysctl file.
func svcInstallDerived(v map[string]string) []string {
	prefix := v["SLICE_PREFIX"]
	stem := strings.TrimSuffix(prefix, "-")
	return []string{
		stem + ".slice",
		prefix + svcUsersInst + ".slice",
		stem + ".conf",
		prefix + svcUsersInst + ".conf",
		"60-" + stem + "-yama.conf",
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

// --- the names parser ------------------------------------------------------------------

// svcInstallBadCases are the names-bad cases, and the rule of the grammar each
// one breaks: the list covers every rule.
var svcInstallBadCases = map[string]string{
	"unknown-key":               "a NAME of the closed list",
	"duplicate-key":             "each NAME once",
	"missing-key":               "each NAME present",
	"relative-path":             "a path is absolute",
	"unclean-path":              "a path is clean",
	"root-path":                 "a path is not /",
	"quote-in-value":            "no refused character",
	"blank-in-value":            "no blank in a value, single blanks",
	"bad-account":               "an account name's form",
	"long-account":              "an account name's length",
	"bad-unit-suffix":           "a unit's suffix is its key's",
	"slice-prefix-without-dash": "SLICE_PREFIX ends in -",
	"crlf":                      "no CR",
	"tab":                       "no tab",
	"no-final-lf":               "every line ends in LF",
	"bad-mode":                  "MODE is release or devlaunch",
	"no-source":                 "an entry has # SOURCE",
	"bad-source":                "SOURCE is kit or hostlayout FIELD",
}

// --- the self-test ---------------------------------------------------------------------

// svcInstallGoldenFiles are the golden files of each mode, by mode.
var svcInstallGoldenFiles = map[string][]string{
	"release": {
		"etc/systemd/system/ataniq.slice", "etc/systemd/system/ataniq-0123456789abcdef.slice",
		"etc/systemd/system/ataniq-home.service", "etc/systemd/system/ataniq-launcher.socket",
		"etc/systemd/system/ataniq-launcher.service", "etc/systemd/system/ataniqd-desk.socket",
		"etc/systemd/system/ataniqd-admin.socket", "etc/systemd/system/ataniqd.service",
		"etc/tmpfiles.d/ataniq.conf", "etc/tmpfiles.d/ataniq-0123456789abcdef.conf",
		"etc/sysctl.d/60-ataniq-yama.conf",
	},
	"dev": {
		"etc/systemd/system/ataniq-dev.slice", "etc/systemd/system/ataniq-dev-0123456789abcdef.slice",
		"etc/systemd/system/ataniq-dev-home.service", "etc/systemd/system/ataniq-dev-launcher.socket",
		"etc/systemd/system/ataniq-dev-launcher.service", "etc/systemd/system/ataniq-dev-desk.socket",
		"etc/systemd/system/ataniq-dev-admin.socket", "etc/systemd/system/ataniq-dev-daemon.service",
		"etc/tmpfiles.d/ataniq-dev.conf", "etc/tmpfiles.d/ataniq-dev-0123456789abcdef.conf",
		"etc/sysctl.d/60-ataniq-dev-yama.conf",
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
	if min := len(svcInstallGoldenFiles["release"]) + len(svcInstallGoldenFiles["dev"]) + len(svcInstallBadCases); n < min {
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
// extra golden file and on a changed expected.txt.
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

// svcInstallUnitLines returns the lines of a unit file.
func svcInstallUnitLines(text string) []string {
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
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
// each folder (but the daemon's run folder) has a stat record with the mode,
// owner and group of the line, and each folder of the listing at the gate, the
// broker folder and the instance down to desk, holder and hook has a line.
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
		if svcInstallUnder(p, v["HOME_GATE"]) || svcInstallUnder(p, v["LAUNCHER_SOCK"]) || p == run || filepath.Dir(p) == run {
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
		"umask": true, "export": true, "command": true, "break": true, "continue": true, "printf": true}
	programs := map[string]string{"awk": "", "cat": "", "stat": "", "sha256sum": "", "getent": "", "mktemp": "",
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
	for _, w := range []string{"awk", "cat", "stat", "id", "my_uid", "refuse"} {
		if !seen[w] {
			t.Errorf("the command scan did not see %s: it no longer reads the script", w)
		}
	}
	for _, bad := range []string{"eval", ".", "source", "exec"} {
		if seen[bad] {
			t.Errorf("the script runs %s", bad)
		}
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
	if n := svcInstallPrivate(t, svcInstallNamesDir, svcInstallScript, svcInstallSelfTest); n < 30 {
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
