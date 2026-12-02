package tests

// The checks of the names files of the managed layout (deploy/ai-host/names/)
// and of deploy/ai-host/svc-users/install.sh, the owner's install of that
// layout. The tests read internal/hostlayout with go/parser and never import
// it.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const (
	svcInstallNamesDir = "deploy/ai-host/names"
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

// svcInstallMode returns the constant Mode of a file of internal/hostlayout.
func svcInstallMode(t *testing.T, file string) string {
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
			if len(vs.Names) == 1 && vs.Names[0].Name == "Mode" && len(vs.Values) == 1 {
				if lit, ok := vs.Values[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
					v, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatal(err)
					}
					return v
				}
			}
		}
	}
	t.Fatalf("%s has no constant Mode", file)
	return ""
}

// svcInstallModes are the two names files with the table and the Mode
// constant each one is held to.
var svcInstallModes = []struct {
	names, table, tableVar, modeFile string
}{
	{"release.names", "internal/hostlayout/production.go", "production", "internal/hostlayout/layout_release.go"},
	{"dev.names", "internal/hostlayout/layout_devlaunch.go", "dev", "internal/hostlayout/layout_devlaunch.go"},
}

func TestAiHostSvcInstall(t *testing.T) {
	t.Run("NamesFromHostLayout", svcInstallNamesFromHostLayout)
	t.Run("DevNamesDisjointFromRelease", svcInstallDevNamesDisjoint)
	t.Run("NoPrivateNames", svcInstallNoPrivateNames)
}

// Both names files hold exactly the closed list, each entry from its source:
// a hostlayout entry equals that field of the file's table (or the build's Mode
// constant), and only the seven kit keys are kit values.
func svcInstallNamesFromHostLayout(t *testing.T) {
	for _, m := range svcInstallModes {
		rel := svcInstallNamesDir + "/" + m.names
		entries := svcInstallReadNames(t, rel)
		table := deskKitLayoutFields(t, m.table, m.tableVar)
		mode := svcInstallMode(t, m.modeFile)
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
}

// svcInstallDerived returns the names the kit derives from a names file: the
// top slice, the instance slice of the sample instance, and the names of the
// two tmpfiles files and the sysctl file.
func svcInstallDerived(e map[string]svcInstallEntry) []string {
	prefix := e["SLICE_PREFIX"].value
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
	rel := svcInstallReadNames(t, svcInstallNamesDir+"/release.names")
	dev := svcInstallReadNames(t, svcInstallNamesDir+"/dev.names")
	shared := map[string]bool{"MODE": true, "PROBE_EXE": true, "HOOK_EXE": true, "DESK_EXE": true}
	var relPaths, devPaths, relNames, devNames []string
	for _, k := range svcInstallKeys {
		r, d := rel[k.name].value, dev[k.name].value
		if !shared[k.name] && r == d {
			t.Errorf("%s is %q in both names files", k.name, r)
		}
		switch k.kind {
		case "path":
			relPaths = append(relPaths, r)
			devPaths = append(devPaths, d)
		case "account", "prefix", "sliceprefix", "service", "socket":
			relNames = append(relNames, r)
			devNames = append(devNames, d)
		}
		if k.kind == "path" && strings.HasPrefix(d, "/run/") && !strings.HasPrefix(d, "/run/ataniq-devlaunch-") {
			t.Errorf("the dev %s %s is not under /run/ataniq-devlaunch-", k.name, d)
		}
		if k.kind == "path" && strings.HasPrefix(d, "/var/lib/") && !strings.HasPrefix(d, "/var/lib/ataniq-devlaunch-") {
			t.Errorf("the dev %s %s is not under /var/lib/ataniq-devlaunch-", k.name, d)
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
		for _, r := range relNames {
			if d == r {
				t.Errorf("the dev name %s is a release name", d)
			}
		}
	}
}

// svcInstallPrivatePatterns are the svc-users private-name rules: no home
// folder, no mail address (a systemd template name looks like one), no local
// host name.
var svcInstallPrivatePatterns = []*regexp.Regexp{
	regexp.MustCompile(`/home/|/Users/|/var/home/`),
	regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`),
	regexp.MustCompile(`\b[A-Za-z0-9-]+\.(lan|local|internal|home\.arpa|localdomain)\b`),
}

// svcInstallPrivate fails the test for each file under the paths (files or
// folders) that names a private host, user or home path.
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

// No file of the names folder names a private host, user or home path.
func svcInstallNoPrivateNames(t *testing.T) {
	if n := svcInstallPrivate(t, svcInstallNamesDir); n < 2 {
		t.Fatalf("only %d files were read", n)
	}
}
