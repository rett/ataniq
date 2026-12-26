package tests

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"math/big"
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
)

// The dev launch deploy kit (qualification/devlaunch): deploy.sh, which the
// lead runs on the dev host, and deploy-root.sh, the root helper the owner
// installs on the scratch machine. These tests run deploy.sh's --run only
// with stub ssh, scp, git and make first on a PATH that holds nothing else
// but links to plain tools, and the helper only in its --self-test modes over
// sample trees in temporary folders: never the real ssh, scp, sudo, setpriv,
// unit manager, journal, git, make or go, and never a real daemon.

const (
	devLaunchDeployDir    = "qualification/devlaunch"
	devLaunchDeployKit    = "qualification/devlaunch/deploy.sh"
	devLaunchDeployHelper = "qualification/devlaunch/deploy-root.sh"
	devLaunchDeployCommit = "0123456789abcdef0123456789abcdef01234567"
	devLaunchDeployHelp   = "ataniq-devlaunch-deploy"
	devLaunchDeployStage  = ".cache/ataniq-devlaunch/stage"
	// The two kit names of the seat (hostlayout has no row for it).
	devLaunchDeploySeatExe  = "ataniq-seat"
	devLaunchDeploySeatUnit = "ataniq-dev-seat.service"
	// The kit name of the release intake (hostlayout has no row for it).
	devLaunchDeployIntakeExe = "ataniq-intake"
)

// devLaunchDeployPlainTools are the plain tools the scripts use, linked into
// every test's PATH folder.
var devLaunchDeployPlainTools = strings.Fields("sh cat grep sed awk tr sort cut head tail wc mktemp rm mkdir cp mv chmod ln ls stat tar sha256sum flock getent date sleep dirname basename id env timeout od find")

// devLaunchDeployNames are the values of internal/hostlayout's dev column the
// kit uses, read with go/parser.
type devLaunchDeployNames struct {
	lib, config, waiver, digests, pins, managed, instances string
	exes                                                   []string
	homeUnit, launcherUnit, daemonUnit                     string
	renderUnit, renderWitnessUnit, renderEgressUnit        string
	startWords                                             string
	fields                                                 map[string]string
}

func devLaunchDeployLayout(t *testing.T) devLaunchDeployNames {
	t.Helper()
	d := deskKitLayoutFields(t, "internal/hostlayout/layout_devlaunch.go", "dev")
	for _, f := range []string{"LibDir", "ConfigDir", "RecordPath", "LauncherDigests", "ProductionPinsPath", "ManagedConfig", "LauncherInstances",
		"DaemonExe", "HolderExe", "LauncherExe", "HomeExe", "ProbeExe", "HookExe", "DeskExe", "WitnessExe", "RenderExe", "RenderWitnessExe",
		"DaemonUnit", "HomeUnit", "LauncherUnit", "RenderUnit", "RenderWitnessUnit", "RenderEgressUnit"} {
		if d[f] == "" {
			t.Fatalf("hostlayout's dev column has no value for %s", f)
		}
	}
	return devLaunchDeployNames{
		lib: d["LibDir"], config: d["ConfigDir"], waiver: d["RecordPath"], digests: d["LauncherDigests"],
		pins: d["ProductionPinsPath"], managed: d["ManagedConfig"], instances: d["LauncherInstances"],
		exes: []string{d["DaemonExe"], d["HolderExe"], d["LauncherExe"], d["HomeExe"], d["ProbeExe"], d["HookExe"], d["DeskExe"], d["WitnessExe"],
			d["RenderExe"], d["RenderWitnessExe"], devLaunchDeploySeatExe, devLaunchDeployIntakeExe},
		homeUnit: d["HomeUnit"], launcherUnit: d["LauncherUnit"], daemonUnit: d["DaemonUnit"],
		renderUnit: d["RenderUnit"], renderWitnessUnit: d["RenderWitnessUnit"], renderEgressUnit: d["RenderEgressUnit"],
		startWords: devLaunchDeployStartWords(t),
		fields:     d,
	}
}

// The places of the kit's executables in its order: the four dev ones, the
// three every build shares, the dev witness, the render broker, the render
// witness, then the release seat and the release intake.
const (
	devLaunchDeployWitnessAt       = 7
	devLaunchDeployRenderAt        = 8
	devLaunchDeployRenderWitnessAt = 9
	devLaunchDeploySeatAt          = 10
	devLaunchDeployIntakeAt        = 11
)

// devLaunchDeployIsDev reports whether the executable is one of the seven dev
// ones (the first four of the order, the dev witness, the render broker and
// the render witness); the last two are the release seat and the release
// intake.
func devLaunchDeployIsDev(n devLaunchDeployNames, name string) bool {
	i := slices.Index(n.exes, name)
	return i >= 0 && (i < 4 || (i >= devLaunchDeployWitnessAt && i <= devLaunchDeployRenderWitnessAt))
}

// devLaunchDeployUnits are the kit's units in the order of the restarts.
func devLaunchDeployUnits(n devLaunchDeployNames) []string {
	return []string{n.homeUnit, n.launcherUnit, n.daemonUnit, devLaunchDeploySeatUnit, n.renderWitnessUnit, n.renderUnit, n.renderEgressUnit}
}

// devLaunchDeployStartWords is the first string literal of the dev StartLine,
// without its trailing space.
func devLaunchDeployStartWords(t *testing.T) string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root(t), "internal/hostlayout/layout_devlaunch.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != "StartLine" || fd.Body == nil {
			continue
		}
		var first string
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING && first == "" {
				s, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				first = s
			}
			return first == ""
		})
		if !strings.HasSuffix(first, " ") || strings.TrimSpace(first) == "" {
			t.Fatalf("the first literal of StartLine is %q, want words and a space", first)
		}
		return strings.TrimSuffix(first, " ")
	}
	t.Fatal("layout_devlaunch.go has no func StartLine")
	return ""
}

// devLaunchDeploySha is the hex SHA-256 of bytes.
func devLaunchDeploySha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func devLaunchDeployRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// devLaunchDeployWrite writes a file, which a script may execute later. The
// cases run beside each other: a child that another case forks while this file
// is open for writing holds a copy of the descriptor until its exec, and
// running the file in that time fails ("text file busy"). So the file is open
// only under the read side of syscall.ForkLock, which os/exec takes
// exclusively while it forks. The release is deferred: t.Fatal leaves the
// function, and a lock left held would stop every later fork. Nothing here may
// start a process, which would wait for this same lock for ever.
func devLaunchDeployWrite(t *testing.T, p string, b []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	if err := os.WriteFile(p, b, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

// --- the fixture --------------------------------------------------------------

// devLaunchDeployFix is a PATH folder of tools and stubs, a control folder the
// stubs read and write, an empty working folder and an empty TMPDIR.
type devLaunchDeployFix struct {
	t                           *testing.T
	n                           devLaunchDeployNames
	tools, ctl, cwd, tmp, logf  string
	helper                      string // a copy of the helper, which the helper runs lock
	exeBody                     map[string][]byte
	rootDir, stageDir           string
	unitsFile, journalFile, out string
}

func devLaunchDeployNewFix(t *testing.T) *devLaunchDeployFix {
	t.Helper()
	base := t.TempDir()
	f := &devLaunchDeployFix{t: t, n: devLaunchDeployLayout(t),
		tools: filepath.Join(base, "tools"), ctl: filepath.Join(base, "ctl"), cwd: filepath.Join(base, "cwd"),
		tmp: filepath.Join(base, "tmp"), logf: filepath.Join(base, "calls")}
	for _, d := range []string{f.tools, f.ctl, f.cwd, f.tmp, filepath.Join(f.ctl, "exe")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range devLaunchDeployPlainTools {
		p, err := shLookPath(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := os.Symlink(p, filepath.Join(f.tools, name)); err != nil {
			t.Fatal(err)
		}
	}
	devLaunchDeployKitStubs(f)

	// The executables: good ones, each different.
	f.exeBody = map[string][]byte{}
	for _, name := range f.n.exes {
		if name == devLaunchDeploySeatExe {
			// A real Go executable, built once for the test process: it
			// records itself in $HOME if anything ever executes it.
			devLaunchDeploySetExe(f, name, devLaunchDeploySeatFixture(t, "seat"))
			continue
		}
		devLaunchDeploySetExe(f, name, devLaunchDeployGoodBody(f.n, name, ""))
	}
	// The helper's copy.
	f.helper = filepath.Join(base, "helper", "deploy-root.sh")
	devLaunchDeployWrite(t, f.helper, devLaunchDeployRead(t, filepath.Join(root(t), devLaunchDeployHelper)), 0o755)
	return f
}

// devLaunchDeployKitStubs writes the stubs deploy.sh's --run meets: ssh and
// scp, which record their arguments and answer from the control folder (ssh
// answers the lead guard's listing with its end line alone, no unit, when the
// folder holds no leads.out), git,
// which resolves every revision to one commit and archives a sample tree,
// and make, which writes the Makefile's outputs from the control folder.
func devLaunchDeployKitStubs(f *devLaunchDeployFix) {
	t := f.t
	t.Helper()
	devLaunchDeployStub(f, "ssh", `printf 'ssh %s\n' "$*" >> 'LOG'
for a in "$@"; do last=$a; done
n=$(cat 'CTL/ssh.n' 2>/dev/null || echo 0)
n=$((n + 1))
printf '%s' "$n" > 'CTL/ssh.n'
printf '%s\n' "$@" > "CTL/ssh.argv.$n"
cat > "CTL/ssh.stdin.$n"
case $last in check) k=preflight ;; install) k=install ;; *list-units*) k=leads ;; *) k=stage ;; esac
[ "$k" != leads ] || [ -f 'CTL/leads.out' ] || printf '%s\n' '`+devLaunchDeployLeadsEnd+`'
[ ! -f "CTL/$k.out" ] || cat "CTL/$k.out"
rc=0
[ ! -f "CTL/$k.rc" ] || rc=$(cat "CTL/$k.rc")
exit "$rc"
`)
	devLaunchDeployStub(f, "scp", `printf 'scp %s\n' "$*" >> 'LOG'
mkdir -p 'CTL/staged'
for a in "$@"; do case $a in -*) ;; *:*) ;; *) cp -- "$a" 'CTL/staged/' ;; esac; done
`)
	devLaunchDeployStub(f, "git", `printf 'git %s\n' "$*" >> 'LOG'
case " $* " in
  *" rev-parse "*) printf '%s\n' '`+devLaunchDeployCommit+`' ;;
  *" archive "*) cat 'CTL/archive.tar' ;;
  *) exit 1 ;;
esac
`)
	var mk strings.Builder
	mk.WriteString(`printf 'make %s\n' "$*" >> 'LOG'
[ "$1" = -C ] || exit 2
d=$2
mkdir -p "$d/build/devlaunch" "$d/build/desk" || exit 1
`)
	for i, name := range f.n.exes {
		var dst string
		switch {
		case devLaunchDeployIsDev(f.n, name):
			dst = "build/devlaunch/" + name
		case i == 4:
			dst = "build/" + name
		case i == 5 || i == devLaunchDeploySeatAt || i == devLaunchDeployIntakeAt:
			continue // the hook, the seat and the intake are go-tool.sh's
		default:
			dst = "build/desk/" + name
		}
		fmt.Fprintf(&mk, "cp -- 'CTL/exe/%s' \"$d/%s\" && chmod 755 \"$d/%s\" || exit 1\n", name, dst, dst)
	}
	devLaunchDeployStub(f, "make", mk.String())

	// The sample tree git archive gives: a fake scripts/go-tool.sh that writes
	// its -o file from the control folder (by the file's base name) and
	// records, one line per call, the CGO_ENABLED it was run with.
	gotool := strings.NewReplacer("CTL", f.ctl, "LOG", f.logf).Replace(`#!/bin/sh
printf 'go-tool %s\n' "$*" >> 'LOG'
printf '%s\n' "${CGO_ENABLED-unset}" >> 'CTL/go-tool.env'
o=
while [ $# -gt 0 ]; do [ "$1" != -o ] || o=$2; shift; done
cp -- 'CTL/exe/'"${o##*/}" "$o" && chmod 755 "$o"
`)
	var tb bytes.Buffer
	tw := tar.NewWriter(&tb)
	for _, e := range []struct {
		name string
		body string
		mode int64
	}{{"Makefile", "# sample\n", 0o644}, {"scripts/go-tool.sh", gotool, 0o755}} {
		if err := tw.WriteHeader(&tar.Header{Name: e.name, Mode: e.mode, Size: int64(len(e.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	devLaunchDeployWrite(t, filepath.Join(f.ctl, "archive.tar"), tb.Bytes(), 0o644)
}

// devLaunchDeployGoodBody is an executable's sample bytes: a dev one carries
// the dev tag line, a shared one none. The build lines come after an exit. The
// seat is no sample: it is a real Go executable (devLaunchDeploySeatFixture).
func devLaunchDeployGoodBody(n devLaunchDeployNames, name, script string) []byte {
	if script == "" {
		script = "#!/bin/sh\nexit 0\n"
	}
	tags := "build\t-trimpath=true\n"
	if devLaunchDeployIsDev(n, name) {
		tags = "build\t-tags=" + devLaunchTag + "\n"
	}
	return []byte(script + "# " + name + "\n" + "build\t-trimpath=true\n" + tags)
}

// stub writes a recording stub named name into the tools folder.
func devLaunchDeployStub(f *devLaunchDeployFix, name, body string) {
	f.t.Helper()
	body = strings.NewReplacer("CTL", f.ctl, "LOG", f.logf).Replace(body)
	devLaunchDeployWrite(f.t, filepath.Join(f.tools, name), []byte(testShebang+body), 0o755)
}

func devLaunchDeploySetExe(f *devLaunchDeployFix, name string, body []byte) {
	f.exeBody[name] = body
	devLaunchDeployWrite(f.t, filepath.Join(f.ctl, "exe", name), body, 0o755)
}

func devLaunchDeployCtlFile(f *devLaunchDeployFix, name, content string) {
	devLaunchDeployWrite(f.t, filepath.Join(f.ctl, name), []byte(content), 0o644)
}

// hashes are the sha256 of the twelve executables, in order.
func devLaunchDeployHashes(f *devLaunchDeployFix) []string {
	var out []string
	for _, name := range f.n.exes {
		out = append(out, devLaunchDeploySha(f.exeBody[name]))
	}
	return out
}

func devLaunchDeployHelperSha(f *devLaunchDeployFix) string {
	return devLaunchDeploySha(devLaunchDeployRead(f.t, filepath.Join(root(f.t), devLaunchDeployHelper)))
}

// kitScriptPatience is how long a case waits for a kit script it has started
// to end: a bound for a script that hangs, not a time a case measures. A
// loaded machine needs over two minutes for the longest self-test.
const kitScriptPatience = 10 * time.Minute

// run runs a script with the fixture's PATH alone and returns its output and
// exit status.
func devLaunchDeployRunScript(f *devLaunchDeployFix, script string, args ...string) (string, int) {
	f.t.Helper()
	cmd := exec.Command(testShPath, append([]string{script}, args...)...)
	cmd.Dir = f.cwd
	cmd.Env = []string{"PATH=" + f.tools, "HOME=" + f.cwd, "LC_ALL=C", "TMPDIR=" + f.tmp}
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
		if ee, ok := err.(*exec.ExitError); ok {
			return out.String(), ee.ExitCode()
		} else if err != nil {
			f.t.Fatalf("%s did not run: %v", script, err)
		}
		return out.String(), 0
	case <-time.After(kitScriptPatience):
		_ = cmd.Process.Kill()
		<-done // the copying of the output has ended, so the buffer is quiet
		f.t.Fatalf("%s did not end:\n%s", script, out.String())
	}
	return "", -1
}

func devLaunchDeployRunKit(f *devLaunchDeployFix, args ...string) (string, int) {
	return devLaunchDeployRunScript(f, filepath.Join(root(f.t), devLaunchDeployKit), args...)
}

// calls are the stub calls, one line each.
func devLaunchDeployCalls(f *devLaunchDeployFix) []string {
	data, err := os.ReadFile(f.logf)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(data), "\n"), "\n")
}

// ran reports whether a stub of the name ran.
func devLaunchDeployRan(f *devLaunchDeployFix, name string) bool {
	for _, c := range devLaunchDeployCalls(f) {
		if strings.HasPrefix(c, name+" ") || c == name {
			return true
		}
	}
	return false
}

// nothingRan fails when a stub ran or a file appeared in the working folder
// or in TMPDIR.
func devLaunchDeployNothingRan(f *devLaunchDeployFix, what string) {
	f.t.Helper()
	if c := devLaunchDeployCalls(f); len(c) > 0 {
		f.t.Errorf("%s ran stubs: %q", what, c)
	}
	devLaunchDeployEmptyFolders(f, what)
}

func devLaunchDeployEmptyFolders(f *devLaunchDeployFix, what string) {
	f.t.Helper()
	for _, d := range []string{f.cwd, f.tmp} {
		if e, err := os.ReadDir(d); err != nil || len(e) != 0 {
			f.t.Errorf("%s left files in %s: %v %v", what, d, e, err)
		}
	}
}

// preflightOK and installReply set the stub replies of the helper.
func devLaunchDeployPreflightOK(f *devLaunchDeployFix) {
	devLaunchDeployCtlFile(f, "preflight.out", "helper-sha256 "+devLaunchDeployHelperSha(f)+"\ncheck: ok\nleads before 0\n")
	devLaunchDeployCtlFile(f, "preflight.rc", "0")
}

// installReply is a good install reply with this waiver line.
func devLaunchDeployInstallReply(f *devLaunchDeployFix, waiverLine string) string {
	var b strings.Builder
	b.WriteString("helper-sha256 " + devLaunchDeployHelperSha(f) + "\ncheck: ok\nleads before 0\nleads plan none\nleads holder-build same\nleads closing 0\n")
	for i, h := range devLaunchDeployHashes(f) {
		b.WriteString("installed " + f.n.exes[i] + " " + h + "\n")
	}
	b.WriteString("pin digests written\n" + waiverLine + "\n")
	b.WriteString("unit " + f.n.homeUnit + " inactive inactive not-active\n")
	b.WriteString("unit " + f.n.launcherUnit + " active active restarted\n")
	b.WriteString("unit " + f.n.daemonUnit + " active active restarted\n")
	b.WriteString("unit " + devLaunchDeploySeatUnit + " active active restarted\n")
	b.WriteString("unit " + f.n.renderWitnessUnit + " active active restarted\n")
	b.WriteString("unit " + f.n.renderUnit + " inactive inactive not-active\n")
	b.WriteString("unit " + f.n.renderEgressUnit + " active active restarted\n")
	b.WriteString("startline " + f.n.launcherUnit + " ok\ncontrols " + f.n.daemonUnit + " ready\nleads after reattached 0 closed 0\ninstall: ok\n")
	return b.String()
}

// --- the helper's sample tree ---------------------------------------------------

// devLaunchDeployDaemon is the staged daemon of a helper case: it records its
// arguments and its standard input, prints CTL/out and exits with CTL/rc. To
// lead-handover it answers with the file CTL/handover, and without that file it
// does not know the command. Its tags line comes after its exit.
func devLaunchDeployDaemonScript(f *devLaunchDeployFix) string {
	return strings.NewReplacer("CTL", f.ctl).Replace(shStub(`#!/bin/sh
if [ "$1" = --help ]; then
  : > 'CTL/help-ran'
  echo "ataniqd check-legacy-rollback --managed CONFIG"
  exit 0
fi
if [ "$1" = lead-handover ]; then
  [ "$#" = 1 ] && [ -f 'CTL/handover' ] || exit 2
  cat 'CTL/handover'
  exit 0
fi
printf '%s\n' "$@" > 'CTL/argv'
cat > 'CTL/stdin'
cat 'CTL/out'
exit "$(cat 'CTL/rc')"
`))
}

// mkdirs makes the folders of p under the tree's root, each 0755, so that a
// umask of the test run cannot make one writable by group.
func devLaunchDeployMkdirs(f *devLaunchDeployFix, p string) {
	f.t.Helper()
	full := f.rootDir
	for _, c := range strings.Split(strings.Trim(p, "/"), "/") {
		full = filepath.Join(full, c)
		if err := os.Mkdir(full, 0o755); err != nil && !os.IsExist(err) {
			f.t.Fatal(err)
		}
		if err := os.Chmod(full, 0o755); err != nil {
			f.t.Fatal(err)
		}
	}
}

// inRoot is a layout path inside the sample tree.
func devLaunchDeployInRoot(f *devLaunchDeployFix, p string) string {
	return filepath.Join(f.rootDir, p)
}

const devControlStart = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb 123 ataniqd: managed-controls journal=ready desk=ready admin=ready seat_gate=ready\n"

// Give the metadata fixture the same byte counts as managedJournal.value
// and cleanValue. Neither file is opened by the deploy helper.
func devLaunchDeployPin(f *devLaunchDeployFix, sealed bool) {
	f.t.Helper()
	state := devLaunchDeployInRoot(f, svcInstallValues(f.t, "dev.names")["DAEMON_STATE"])
	info, err := os.Stat(filepath.Join(state, "control", "control.v1.jsonl"))
	if err != nil {
		f.t.Fatal(err)
	}
	pin := fmt.Sprintf("v2 %064x %032x %d %032x %064x\n", 1, 2, info.Sys().(*syscall.Stat_t).Ino, 3, 4)
	if sealed {
		pin += `{"Boot":"","Tick":123456789,"Bands":[{"Through":2,"At":123456789}],"Start":null}` + "\n" + strings.Repeat("a", 64) + "\n"
	}
	devLaunchDeployWrite(f.t, filepath.Join(state, "control.pin"), []byte(pin), 0600)
}

// tree makes the sample tree: the dev folders, a stage with the twelve
// executables (the daemon the recording script) and their manifest, the units
// and journal files, and CTL/out and CTL/rc for the daemon.
func devLaunchDeployMakeTree(f *devLaunchDeployFix) {
	f.t.Helper()
	t := f.t
	base := filepath.Join(f.ctl, "tree")
	f.rootDir, f.stageDir = filepath.Join(base, "root"), filepath.Join(base, "stage")
	for _, d := range []string{base, f.rootDir, f.stageDir} {
		if err := os.Mkdir(d, 0o700); err != nil {
			f.t.Fatal(err)
		}
	}
	devLaunchDeployMkdirs(f, f.n.lib)
	devLaunchDeployMkdirs(f, filepath.Dir(f.n.digests))
	state := devLaunchDeployInRoot(f, svcInstallValues(t, "dev.names")["DAEMON_STATE"])
	for _, name := range []string{"control", "gate"} {
		if err := os.MkdirAll(filepath.Join(state, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	devLaunchDeployWrite(t, filepath.Join(state, "control", "control.v1.jsonl"), []byte("sample\n"), 0600)
	devLaunchDeployPin(f, false)
	devLaunchDeploySetExe(f, f.n.exes[0], devLaunchDeployGoodBody(f.n, f.n.exes[0], devLaunchDeployDaemonScript(f)))
	devLaunchDeployStageAll(f)
	f.unitsFile, f.journalFile = filepath.Join(f.ctl, "units"), filepath.Join(f.ctl, "journal")
	devLaunchDeployCtlFile(f, "units", f.n.homeUnit+" loaded inactive\n"+f.n.launcherUnit+" not-found inactive\n"+f.n.daemonUnit+" loaded active\n"+devLaunchDeploySeatUnit+" loaded inactive\n"+
		f.n.renderWitnessUnit+" loaded inactive\n")
	devLaunchDeployCtlFile(f, "journal", f.n.startWords+" sample\n"+devControlStart)
	devLaunchDeployCtlFile(f, "rc", "0")
	devLaunchDeployCtlFile(f, "out", "")
}

// stageAll writes the executables and the manifest into the stage.
func devLaunchDeployStageAll(f *devLaunchDeployFix) {
	f.t.Helper()
	var man strings.Builder
	for _, name := range f.n.exes {
		devLaunchDeployWrite(f.t, filepath.Join(f.stageDir, name), f.exeBody[name], 0o755)
		man.WriteString(devLaunchDeploySha(f.exeBody[name]) + "  " + name + "\n")
	}
	devLaunchDeployWrite(f.t, filepath.Join(f.stageDir, "MANIFEST"), []byte(man.String()), 0o644)
}

func devLaunchDeployHelperRun(f *devLaunchDeployFix, mode string) (string, int) {
	return devLaunchDeployRunScript(f, f.helper, "--self-test", "--root", f.rootDir, "--stage", f.stageDir, "--units", f.unitsFile, "--journal", f.journalFile, mode)
}

// snapshot is every entry under a folder: its type, mode and content hash.
func devLaunchDeploySnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		v := info.Mode().String()
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, _ := os.Readlink(p)
			v += " -> " + target
		case info.Mode().IsRegular():
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			v += " " + devLaunchDeploySha(data)
		}
		out[rel] = v
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// diffKeys are the entries that differ between two snapshots.
func devLaunchDeployDiff(a, b map[string]string) []string {
	var out []string
	for k, v := range a {
		if b[k] != v {
			out = append(out, k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// waiverKeys are the keys of the waiver's builds member, in canonical order,
// with the executable whose hash each one pins: the render pair after the
// probe's.
func devLaunchDeployWaiverKeys(n devLaunchDeployNames) [][2]string {
	return [][2]string{{"ataniq-holder", n.exes[1]}, {"ataniq-home", n.exes[3]}, {"ataniq-hook", n.exes[5]},
		{"ataniq-launcher", n.exes[2]}, {"ataniq-probe", n.exes[4]}, {"ataniq-render", n.exes[devLaunchDeployRenderAt]},
		{"ataniq-render-witness", n.exes[devLaunchDeployRenderWitnessAt]}, {"ataniqd", n.exes[0]}}
}

// devLaunchDeployRewrite is the waiver the helper must write: old with the
// epoch raised by one and the eight hash spans of builds replaced, in the key
// order, by the staged hashes; when old has no render pair, the pair is put in
// after the probe's member. delta is added to the epoch instead of one, for
// the refused cases.
func devLaunchDeployRewrite(f *devLaunchDeployFix, old []byte, delta int64) []byte {
	f.t.Helper()
	s := string(old)
	const ek = `"activation_epoch":"`
	i := strings.Index(s, ek)
	if i < 0 {
		f.t.Fatal("the waiver has no activation_epoch")
	}
	i += len(ek)
	j := i
	for j < len(s) && s[j] >= '0' && s[j] <= '9' {
		j++
	}
	e, ok := new(big.Int).SetString(s[i:j], 10)
	if !ok {
		f.t.Fatalf("epoch %q", s[i:j])
	}
	e.Add(e, big.NewInt(delta))
	s = s[:i] + e.String() + s[j:]
	const bk = `"builds":{`
	p := strings.Index(s, bk)
	if p < 0 {
		f.t.Fatal("the waiver has no builds")
	}
	p += len(bk)
	pair := strings.Contains(s, `"ataniq-render":"`)
	for _, k := range devLaunchDeployWaiverKeys(f.n) {
		pre := `"` + k[0] + `":"`
		if !pair && strings.HasPrefix(k[0], "ataniq-render") {
			s = s[:p] + pre + devLaunchDeploySha(f.exeBody[k[1]]) + `",` + s[p:]
			p += len(pre) + 64 + len(`",`)
			continue
		}
		if !strings.HasPrefix(s[p:], pre) {
			f.t.Fatalf("builds does not hold %s next", k[0])
		}
		p += len(pre)
		s = s[:p] + devLaunchDeploySha(f.exeBody[k[1]]) + s[p+64:]
		p += 64 + len(`",`)
	}
	return []byte(s)
}

// devLaunchDeployWithPair is a waiver with the render pair put in, with
// made-up hashes, where the key order places it: before the daemon's member.
func devLaunchDeployWithPair(t *testing.T, w []byte) []byte {
	t.Helper()
	const at = `","ataniqd":"`
	if bytes.Count(w, []byte(at)) != 1 || bytes.Contains(w, []byte("ataniq-render")) {
		t.Fatal("the waiver has not one daemon member after the probe's, or has a render member")
	}
	pair := `","ataniq-render":"` + strings.Repeat("7", 64) + `","ataniq-render-witness":"` + strings.Repeat("8", 64) + at
	return bytes.Replace(w, []byte(at), []byte(pair), 1)
}

// fixtureWaiver is the waiver sample of internal/activation, with its epoch
// set (empty: as it is).
func devLaunchDeployFixtureWaiver(t *testing.T, epoch string) []byte {
	t.Helper()
	b := devLaunchDeployRead(t, filepath.Join(root(t), "internal/activation/testdata/waiver.json"))
	if !bytes.Contains(b, []byte(`"activation_epoch":"3"`)) || !bytes.Contains(b, []byte(`"builds":{"ataniq-holder":"`)) {
		t.Fatal("the waiver fixture has not the epoch 3 and the builds member")
	}
	if epoch != "" {
		b = bytes.Replace(b, []byte(`"activation_epoch":"3"`), []byte(`"activation_epoch":"`+epoch+`"`), 1)
	}
	return b
}

func devLaunchDeployHas(out, line string) bool {
	return slices.Contains(strings.Split(out, "\n"), line)
}

// --- the test ---------------------------------------------------------------------

// devLaunchDeployAtOnce is how many cases run at the same time.
const devLaunchDeployAtOnce = 4

// The cases, but for one, run beside each other, devLaunchDeployAtOnce at a
// time (fewer when go test's -parallel is lower). Each has its own fixtures:
// its own tools, folders and copy of the helper, whose file is the lock of an
// install. What the cases share they only read, but for the seat's
// executables, which are built under a mutex. So a case must not set an
// environment variable, the working folder or the umask, nor write in the
// repository. The test itself is not parallel: no other test of the package
// runs beside its cases. The time go test -v prints for a case includes its
// wait for a slot, and the time it prints for the whole test leaves the
// parallel cases out.
func TestDevLaunchDeploy(t *testing.T) {
	slots := make(chan struct{}, devLaunchDeployAtOnce)
	for _, c := range []struct {
		name string
		f    func(*testing.T)
	}{
		{"DryStartsNothing", devLaunchDeployDryStartsNothing},
		{"SelfTestComputesOnly", devLaunchDeploySelfTestComputesOnly},
		{"RefusesRoot", devLaunchDeployRefusesRoot},
		{"HostIsArgumentNoDefault", devLaunchDeployHostIsArgumentNoDefault},
		{"HostNameRefusesMetacharacters", devLaunchDeployHostNameRefusesMetacharacters},
		{"NamesFromHostlayout", devLaunchDeployNamesFromHostlayout},
		{"MarkerListIsHostlayouts", devLaunchDeployMarkerListIsHostlayouts},
		{"EachMarkerRefuses", devLaunchDeployEachMarkerRefuses},
		{"NoDevConfigRefused", devLaunchDeployNoDevConfigRefused},
		{"NoHelperRefused", devLaunchDeployNoHelperRefused},
		{"HelperMismatchRefused", devLaunchDeployHelperMismatchRefused},
		{"RefusesBeforeCopying", devLaunchDeployRefusesBeforeCopying},
		{"UntaggedDevNameRefused", devLaunchDeployUntaggedDevNameRefused},
		{"SharedExeTaggedRefused", devLaunchDeploySharedExeTaggedRefused},
		{"StageRefusals", devLaunchDeployStageRefusals},
		{"DestinationsOnlyDevLayout", devLaunchDeployDestinationsOnlyDevLayout},
		{"WritesOnlyDigestsAndBuilds", devLaunchDeployWritesOnlyDigestsAndBuilds},
		{"WaiverRewriteChecked", devLaunchDeployWaiverRewriteChecked},
		{"RenderWaiverPreflight", devLaunchDeployRenderWaiverPreflight},
		{"RenderWaiverInputs", devLaunchDeployRenderWaiverInputs},
		{"RenderWaiverExpiresDuringInstall", devLaunchDeployRenderWaiverExpiresDuringInstall},
		{"SetBuildsNeverAsRoot", devLaunchDeploySetBuildsNeverAsRoot},
		{"RestartsOnlyInstalledUnits", devLaunchDeployRestartsOnlyInstalledUnits},
		{"OneDeployAtATime", devLaunchDeployOneDeployAtATime},
		{"SmokeChecks", devLaunchDeploySmokeChecks},
		{"ControlStore", devLaunchDeployControlStore},
		{"ControlEvidence", devLaunchDeployControlEvidence},
		{"InterruptedBeforeInstall", devLaunchDeployInterruptedBeforeInstall},
		{"ReadmeSudoRule", devLaunchDeployReadmeSudoRule},
		{"AgentRule", devLaunchDeployAgentRule},
		{"NoPrivateNames", devLaunchDeployNoPrivateNames},
		{"ShellSyntax", devLaunchDeployShellSyntax},
		{"WitnessInstalledNoUnit", devLaunchDeployWitnessInstalledNoUnit},
		{"SeatNamesAreKits", devLaunchDeploySeatNamesAreKits},
		{"SeatBuiltAsRelease", devLaunchDeploySeatBuiltAsRelease},
		{"SeatBuildInfoRefused", devLaunchDeploySeatBuildInfoRefused},
		{"SeatInstalledAndPinned", devLaunchDeploySeatInstalledAndPinned},
		{"SeatUnitRestartOnlyIfActive", devLaunchDeploySeatUnitRestartOnlyIfActive},
		{"OlderStageRefused", devLaunchDeployOlderStageRefused},
		{"SeatNeverRun", devLaunchDeploySeatNeverRun},
		{"UnitStateQueryFailedRefused", devLaunchDeployUnitStateQueryFailedRefused},
		{"UnitStateIncompleteRefused", devLaunchDeployUnitStateIncompleteRefused},
		{"UnitStateChangingRefused", devLaunchDeployUnitStateChangingRefused},
		{"UnitStateMissingIsNotInstalled", devLaunchDeployUnitStateMissingIsNotInstalled},
		{"UnitStateAfterRenameFailed", devLaunchDeployUnitStateAfterRenameFailed},
		{"UnitActionFollowsState", devLaunchDeployUnitActionFollowsState},
		{"UnitStartedDuringInstallFails", devLaunchDeployUnitStartedDuringInstallFails},
		{"EgressUnitInOrder", devLaunchDeployEgressUnitInOrder},
		{"EgressUnitStoppedStaysStopped", devLaunchDeployEgressUnitStoppedStaysStopped},
		{"EgressUnitNeedsLiveWaiver", devLaunchDeployEgressUnitNeedsLiveWaiver},
		{"SeatRealExecutableAccepted", devLaunchDeploySeatRealExecutableAccepted},
		{"SeatTextBuildLinesRefused", devLaunchDeploySeatTextBuildLinesRefused},
		{"SeatOtherCommandRefused", devLaunchDeploySeatOtherCommandRefused},
		{"SeatWrongPlatformRefused", devLaunchDeploySeatWrongPlatformRefused},
		{"SeatBuildSettingsRefused", devLaunchDeploySeatBuildSettingsRefused},
		{"SeatStructureRefused", devLaunchDeploySeatStructureRefused},
		{"SeatJudgedAlikeInBoth", devLaunchDeploySeatJudgedAlikeInBoth},
	} {
		if c.name == "SelfTestComputesOnly" {
			// This case runs alone, before the others: the helper's whole
			// self-test is by far the longest script, and other cases beside
			// it would bring it nearer to the time limit of a script (see
			// devLaunchDeployRunScript) on a busy machine.
			t.Run(c.name, c.f)
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			slots <- struct{}{}
			defer func() { <-slots }()
			c.f(t)
		})
	}
}

// devLaunchDeployUnprivileged skips nothing: the self-test modes refuse root,
// so the cases that run them need an unprivileged user, which every
// development host and CI has.
func devLaunchDeployUnprivileged(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Fatal("the kit's self-test modes refuse root; run the tests as an unprivileged user")
	}
}

// --- deploy.sh: the agent-safe modes ----------------------------------------------

// The exact lines --dry prints, for HOST and REV, in order.
func devLaunchDeployDryLines(t *testing.T, n devLaunchDeployNames, host string) []string {
	t.Helper()
	rootDir, err := filepath.EvalSymlinks(root(t))
	if err != nil {
		t.Fatal(err)
	}
	helper := n.lib + "/" + devLaunchDeployHelp
	var files []string
	for i, name := range n.exes {
		switch {
		case devLaunchDeployIsDev(n, name):
			files = append(files, "TMPTREE/build/devlaunch/"+name)
		case i == 4:
			files = append(files, "TMPTREE/build/"+name)
		case i == 5:
			files = append(files, "TMPTREE/build/hook/"+name)
		case i == devLaunchDeploySeatAt:
			files = append(files, "TMPTREE/build/seat/"+name)
		case i == devLaunchDeployIntakeAt:
			files = append(files, "TMPTREE/build/intake/"+name)
		default:
			files = append(files, "TMPTREE/build/desk/"+name)
		}
	}
	return []string{
		"ssh -T -o BatchMode=yes " + host + " sudo -n " + helper + " check",
		"git -C " + rootDir + " archive --format=tar COMMIT | tar -x -f - -C TMPTREE",
		"make -C TMPTREE devlaunch-build desk-build qualification-leadsandbox-build",
		"mkdir -p TMPTREE/build/hook TMPTREE/build/seat TMPTREE/build/intake",
		devLaunchDeployHookLine(t),
		"cd TMPTREE && " + devLaunchDeploySeatBuild(t),
		"cd TMPTREE && " + devLaunchDeployIntakeLine(t),
		"ssh -T -o BatchMode=yes " + host + " '" + devLaunchDeployLeadsCmd(n) + "'",
		"ssh -T -o BatchMode=yes " + host + " 'umask 077 && mkdir -p " + devLaunchDeployStage + " && cd " + devLaunchDeployStage + " && rm -f ./*'",
		"scp -q -B -- " + strings.Join(files, " ") + " TMPTREE/MANIFEST " + host + ":" + devLaunchDeployStage + "/",
		"ssh -T -o BatchMode=yes " + host + " sudo -n " + helper + " install",
		"ssh -T -o BatchMode=yes " + host + " 'umask 077 && cd " + devLaunchDeployStage + " && rm -f ./*'",
	}
}

// devLaunchDeploySeatLine is DEPLOY.md's release build line of the seat,
// without its leading blanks. The file holds it more than once (the seat's
// section and the notifier's), which must be the same text; it fails when
// there is none or when two differ.
func devLaunchDeploySeatLine(t *testing.T) string {
	t.Helper()
	suffix := "-o build/authority-host/" + devLaunchDeploySeatExe + " ./cmd/" + devLaunchDeploySeatExe
	var found []string
	for _, l := range strings.Split(string(devLaunchDeployRead(t, filepath.Join(root(t), "deploy/authority-host/DEPLOY.md"))), "\n") {
		if l = strings.TrimSpace(l); strings.HasSuffix(l, suffix) {
			found = append(found, l)
		}
	}
	if len(found) == 0 {
		t.Fatalf("DEPLOY.md has no line ending in %q", suffix)
	}
	for _, l := range found[1:] {
		if l != found[0] {
			t.Fatalf("DEPLOY.md holds two different seat build lines:\n%s\n%s", found[0], l)
		}
	}
	return found[0]
}

// devLaunchDeploySeatBuild is that line with its output under build/seat/, the
// line --dry prints after "cd TMPTREE && ".
func devLaunchDeploySeatBuild(t *testing.T) string {
	t.Helper()
	return strings.Replace(devLaunchDeploySeatLine(t), "build/authority-host/", "build/seat/", 1)
}

// devLaunchDeployHookLine is the Makefile's canary-build hook line without its
// tag, with its output under build/hook/ and without its @.
func devLaunchDeployHookLine(t *testing.T) string {
	t.Helper()
	for _, l := range strings.Split(string(devLaunchDeployRead(t, filepath.Join(root(t), "Makefile"))), "\n") {
		l = strings.TrimSpace(l)
		if strings.Contains(l, "-o build/canary/ataniq-hook ./cmd/ataniq-hook") {
			l = strings.TrimPrefix(l, "@")
			if !strings.Contains(l, " -tags ataniq_canary") {
				t.Fatalf("the Makefile's hook line has no canary tag: %s", l)
			}
			l = strings.Replace(l, " -tags ataniq_canary", "", 1)
			return strings.Replace(l, "build/canary/ataniq-hook", "build/hook/ataniq-hook", 1)
		}
	}
	t.Fatal("the Makefile has no canary-build hook line")
	return ""
}

// devLaunchDeployIntakeLine is the hook's build line for the intake, with its
// output under build/intake/.
func devLaunchDeployIntakeLine(t *testing.T) string {
	t.Helper()
	return strings.NewReplacer("build/hook/", "build/intake/", "ataniq-hook", devLaunchDeployIntakeExe).Replace(devLaunchDeployHookLine(t))
}

func devLaunchDeployDryStartsNothing(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	for _, c := range []struct {
		args []string
		host string
		rev  string
	}{
		{[]string{"--dry"}, "HOST", "HEAD"},
		{[]string{"--dry", "scratch"}, "scratch", "HEAD"},
		{[]string{"--dry", "lead@scratch-vm", "--rev", "v0.0.1"}, "lead@scratch-vm", "v0.0.1"},
		{[]string{"--rev", "feature/x", "--dry"}, "HOST", "feature/x"},
	} {
		f := devLaunchDeployNewFix(t)
		out, rc := devLaunchDeployRunKit(f, c.args...)
		if rc != 0 {
			t.Fatalf("%q: exit %d\n%s", c.args, rc, out)
		}
		devLaunchDeployNothingRan(f, fmt.Sprintf("--dry %q", c.args))
		pos := 0
		for _, want := range devLaunchDeployDryLines(t, f.n, c.host) {
			i := strings.Index(out[pos:], want)
			if i < 0 {
				t.Fatalf("%q: the output does not hold, after the previous step, the line\n  %s\noutput:\n%s", c.args, want, out)
			}
			pos += i + len(want)
		}
		if !strings.Contains(out, "rev-parse --verify --quiet "+c.rev+"^{commit}") {
			t.Errorf("%q: the output does not resolve %s", c.args, c.rev)
		}
		if strings.Contains(out, "-tags ataniq_canary") || strings.Contains(out, "build/canary/") {
			t.Errorf("%q: --dry builds with the canary tag or into its folder", c.args)
		}
	}
}

func devLaunchDeploySelfTestComputesOnly(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	last := regexp.MustCompile(`^self-test: ok, (\d+) cases$`)
	for _, c := range []struct {
		script string
		min    int
	}{{devLaunchDeployKit, 95}, {devLaunchDeployHelper, 86}} {
		f := devLaunchDeployNewFix(t)
		script := filepath.Join(root(t), c.script)
		if c.script == devLaunchDeployHelper {
			script = f.helper
		}
		out, rc := devLaunchDeployRunScript(f, script, "--self-test")
		if rc != 0 {
			t.Fatalf("%s --self-test: exit %d\n%s", c.script, rc, out)
		}
		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		m := last.FindStringSubmatch(lines[len(lines)-1])
		if m == nil {
			t.Fatalf("%s --self-test's last line is %q", c.script, lines[len(lines)-1])
		}
		if n, _ := strconv.Atoi(m[1]); n < c.min {
			t.Errorf("%s --self-test ran %d cases, want at least %d", c.script, n, c.min)
		}
		if c.script == devLaunchDeployHelper && !strings.Contains(out, "ok: an expired waiver with a running render service refuses before install\n") {
			t.Error("the helper self-test did not exercise waiver-stale")
		}
		if c.script == devLaunchDeployHelper {
			for _, side := range []string{"control", "seat"} {
				for _, trial := range []string{"old", "aware", "pristine", "unreadable", "folder-link", "marker-dir", "help-error"} {
					if !strings.Contains(out, "ok: key-add rollback: "+side+"-"+trial+"\n") {
						t.Errorf("missing key-add rollback case for %s, %s", side, trial)
					}
				}
			}
		}
		// The mark of a seat that ran (see SeatNeverRun): NothingRan requires
		// the working folder to be empty, so only the control folder is left.
		if _, err := os.Stat(filepath.Join(f.ctl, "seat-ran")); err == nil {
			t.Errorf("%s --self-test: the seat was executed (a mark in %s)", c.script, f.ctl)
		}
		devLaunchDeployNothingRan(f, c.script+" --self-test")
	}
	f := devLaunchDeployNewFix(t)
	out, rc := devLaunchDeployRunKit(f, "--self-test", "x")
	if rc != 2 || !strings.Contains(out, "usage:") {
		t.Errorf("--self-test x: exit %d, want 2 and usage\n%s", rc, out)
	}
	out, rc = devLaunchDeployRunScript(f, f.helper, "--self-test", "x")
	if rc != 2 || !strings.Contains(out, "refused: usage") {
		t.Errorf("the helper's --self-test x: exit %d, want 2 and refused: usage\n%s", rc, out)
	}
	devLaunchDeployNothingRan(f, "--self-test x")
}

func devLaunchDeployRefusesRoot(t *testing.T) {
	f := devLaunchDeployNewFix(t)
	if err := os.Remove(filepath.Join(f.tools, "id")); err != nil {
		t.Fatal(err)
	}
	devLaunchDeployStub(f, "id", "printf 'id %s\\n' \"$*\" >> 'LOG'\necho 0\n")
	devLaunchDeployMakeTree(f)
	for _, c := range []struct {
		script string
		args   []string
	}{
		{filepath.Join(root(t), devLaunchDeployKit), []string{"--run", "scratch"}},
		{filepath.Join(root(t), devLaunchDeployKit), []string{"--dry"}},
		{filepath.Join(root(t), devLaunchDeployKit), []string{"--dry", "scratch", "--rev", "HEAD"}},
		{filepath.Join(root(t), devLaunchDeployKit), []string{"--self-test"}},
		{f.helper, []string{"--self-test"}},
		{f.helper, []string{"--self-test", "--root", f.rootDir, "--stage", f.stageDir, "check"}},
		{f.helper, []string{"--self-test", "--root", f.rootDir, "--stage", f.stageDir, "install"}},
	} {
		out, rc := devLaunchDeployRunScript(f, c.script, c.args...)
		if rc != 2 {
			t.Errorf("%s %q as root: exit %d, want 2\n%s", filepath.Base(c.script), c.args, rc, out)
		}
		if !strings.Contains(out, "refused: root") && !strings.Contains(out, "refused: self-test-as-root") {
			t.Errorf("%s %q as root: no root refusal\n%s", filepath.Base(c.script), c.args, out)
		}
		if c.script == f.helper && len(c.args) == 1 && !strings.Contains(out, "skip: key-add rollback: unreadable (root") {
			t.Errorf("missing reason to skip unreadable as root: %s", out)
		}
	}
	for _, c := range devLaunchDeployCalls(f) {
		if !strings.HasPrefix(c, "id ") {
			t.Errorf("a stub other than id ran: %s", c)
		}
	}
	if snap := devLaunchDeploySnapshot(t, devLaunchDeployInRoot(f, f.n.lib)); len(snap) != 1 {
		t.Errorf("the dev folder changed: %v", snap)
	}
}

func devLaunchDeployHostIsArgumentNoDefault(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	f := devLaunchDeployNewFix(t)
	for _, args := range [][]string{{"--run"}, {"--run", "--rev", "HEAD"}, {"scratch", "--run"}, {"--run", "a", "b"}, {"--run", "a", "--dry"}} {
		out, rc := devLaunchDeployRunKit(f, args...)
		if rc != 2 || !strings.Contains(out, "usage:") {
			t.Errorf("%q: exit %d, want 2 and usage\n%s", args, rc, out)
		}
	}
	devLaunchDeployNothingRan(f, "--run without HOST")
	assign := regexp.MustCompile(`(^|[\s;&|])(HOST|TARGET|MACHINE|SSH_HOST|DEST)=(\S*)`)
	for _, s := range []string{devLaunchDeployKit, devLaunchDeployHelper} {
		for i, line := range strings.Split(string(devLaunchDeployRead(t, filepath.Join(root(t), s))), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				continue
			}
			for _, m := range assign.FindAllStringSubmatch(line, -1) {
				if m[3] != "''" && m[3] != "$1" {
					t.Errorf("%s:%d assigns a value to %s: %s", s, i+1, m[2], line)
				}
			}
		}
	}
	readme := string(devLaunchDeployRead(t, filepath.Join(root(t), devLaunchDeployDir, "README.md")))
	for _, m := range regexp.MustCompile(`--(run|dry) (\S+)`).FindAllStringSubmatch(readme, -1) {
		if w := strings.Trim(m[2], "`[]"); w != "HOST" {
			t.Errorf("the README names a machine %q after --%s, want HOST", m[2], m[1])
		}
	}
}

func devLaunchDeployHostNameRefusesMetacharacters(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	for _, host := range []string{"-oProxyCommand=x", "a;b", "a b", "$(x)", "`x`", "a/b", "a|b", "a..b", "-", "@h", "u@", "a\nb", strings.Repeat("a", 254), ""} {
		f := devLaunchDeployNewFix(t)
		out, rc := devLaunchDeployRunKit(f, "--run", host)
		if rc != 2 {
			t.Errorf("--run %q: exit %d, want 2\n%s", host, rc, out)
		}
		devLaunchDeployNothingRan(f, fmt.Sprintf("--run %q", host))
		out, rc = devLaunchDeployRunKit(f, "--dry", host)
		if rc != 2 {
			t.Errorf("--dry %q: exit %d, want 2\n%s", host, rc, out)
		}
	}
	for _, host := range []string{"scratch", "lead@scratch-vm", "vm1.example.test"} {
		f := devLaunchDeployNewFix(t)
		devLaunchDeployCtlFile(f, "preflight.rc", "1")
		out, rc := devLaunchDeployRunKit(f, "--run", host)
		if rc != 2 || !strings.Contains(out, "refused: not-prepared") {
			t.Errorf("--run %q with a failing preflight: exit %d\n%s", host, rc, out)
		}
		argv := strings.Split(strings.TrimRight(string(devLaunchDeployRead(t, filepath.Join(f.ctl, "ssh.argv.1"))), "\n"), "\n")
		want := []string{"-T", "-o", "BatchMode=yes", host, "sudo", "-n", f.n.lib + "/" + devLaunchDeployHelp, "check"}
		if !slices.Equal(argv, want) {
			t.Errorf("--run %q: ssh got %q, want %q", host, argv, want)
		}
	}
}

// --- the names -------------------------------------------------------------------

var devLaunchDeployBlockLine = regexp.MustCompile(`^([LK]_[A-Z_]+)=('[^']*'|[^\s'"]+) (# .+)$`)

// devLaunchDeployWantBlock is the names block both scripts hold, line for line.
func devLaunchDeployWantBlock(t *testing.T, n devLaunchDeployNames) []string {
	t.Helper()
	// The seat's command is the module of go.mod, /cmd/ and the seat's name.
	module, _ := devLaunchDeployModule(t)
	row := func(v, field string) string {
		val := n.fields[field]
		if val == "" {
			t.Fatalf("no dev %s", field)
		}
		return v + "=" + val + " # hostlayout dev " + field
	}
	return []string{
		row("L_LIB", "LibDir"),
		row("L_CONFIG", "ConfigDir"),
		row("L_WAIVER", "RecordPath"),
		row("L_DIGESTS", "LauncherDigests"),
		row("L_DAEMON_EXE", "DaemonExe"),
		row("L_HOLDER_EXE", "HolderExe"),
		row("L_LAUNCHER_EXE", "LauncherExe"),
		row("L_HOME_EXE", "HomeExe"),
		row("L_PROBE_EXE", "ProbeExe"),
		row("L_HOOK_EXE", "HookExe"),
		row("L_DESK_EXE", "DeskExe"),
		row("L_WITNESS_EXE", "WitnessExe"),
		row("L_RENDER_EXE", "RenderExe"),
		row("L_RENDER_WITNESS_EXE", "RenderWitnessExe"),
		row("L_DAEMON_UNIT", "DaemonUnit"),
		row("L_DAEMON_USER", "DaemonUser"),
		"K_DAEMON_STATE=" + svcInstallValues(t, "dev.names")["DAEMON_STATE"] + " # kit",
		row("L_HOME_UNIT", "HomeUnit"),
		row("L_LAUNCHER_UNIT", "LauncherUnit"),
		row("L_RENDER_UNIT", "RenderUnit"),
		row("L_RENDER_WITNESS_UNIT", "RenderWitnessUnit"),
		row("L_RENDER_EGRESS_UNIT", "RenderEgressUnit"),
		"L_START_WORDS='" + n.startWords + "' # hostlayout dev StartLine",
		"K_DEV_TAG=" + devLaunchTag + " # kit",
		"K_HELPER=" + devLaunchDeployHelp + " # kit",
		"K_STAGE=" + devLaunchDeployStage + " # kit",
		"K_SEAT_EXE=" + devLaunchDeploySeatExe + " # kit",
		"K_SEAT_UNIT=" + devLaunchDeploySeatUnit + " # kit",
		"K_SEAT_PATH=" + module + "/cmd/" + devLaunchDeploySeatExe + " # kit",
		"K_SEAT_PLATFORM=linux/amd64 # kit",
		"K_INTAKE_EXE=" + devLaunchDeployIntakeExe + " # kit",
		row("L_UNIT_PREFIX", "UnitPrefix"),
		"K_END_LEADS=" + devLaunchDeployEndLeads + " # kit",
		"K_END_LEADS_TEXT='" + devLaunchDeployEndLeadsText + "' # kit",
	}
}

// devLaunchDeploySplit returns a script's names block lines, its marker block
// lines (between L_MARKERS=' and the closing quote) and its other lines with
// their numbers.
func devLaunchDeploySplit(t *testing.T, script string) (block, markers []string, other map[int]string) {
	t.Helper()
	other = map[int]string{}
	inMarkers := false
	for i, line := range strings.Split(string(devLaunchDeployRead(t, filepath.Join(root(t), script))), "\n") {
		switch {
		case inMarkers:
			if line == "'" {
				inMarkers = false
				continue
			}
			markers = append(markers, line)
		case line == "L_MARKERS='":
			inMarkers = true
		case strings.HasPrefix(line, "L_") || strings.HasPrefix(line, "K_"):
			block = append(block, line)
		default:
			other[i+1] = line
		}
	}
	return block, markers, other
}

// devLaunchDeployCode is a line that is not a comment.
func devLaunchDeployCode(line string) bool {
	trim := strings.TrimSpace(line)
	return trim != "" && !strings.HasPrefix(trim, "#")
}

func devLaunchDeployNamesFromHostlayout(t *testing.T) {
	n := devLaunchDeployLayout(t)
	if n.fields["DaemonUser"] != svcInstallValues(t, "dev.names")["DAEMON_USER"] {
		t.Fatal("daemon account differs between the dev layout and the install kit")
	}
	common := devLaunchDeployWantBlock(t, n)
	if n.startWords != "DEV LAUNCH MODE" {
		t.Errorf("the dev StartLine starts with %q", n.startWords)
	}
	names := regexp.MustCompile(`/usr/lib/|/etc/ataniq|/run/ataniq|/var/lib/ataniq|ataniq-dev-`)
	var exeWords []*regexp.Regexp
	for _, e := range n.exes {
		exeWords = append(exeWords, regexp.MustCompile(`(^|[^A-Za-z0-9_.-])`+regexp.QuoteMeta(e)+`($|[^A-Za-z0-9_-])`))
	}
	for _, s := range []string{devLaunchDeployKit, devLaunchDeployHelper} {
		block, markers, other := devLaunchDeploySplit(t, s)
		want := slices.Clone(common)
		if s == devLaunchDeployHelper {
			seat, _, _ := devLaunchDeploySplit(t, devSeatScript)
			for _, line := range []string{"K_STATE=/var/lib/ataniq-devlaunch-seat # kit", "K_JOURNAL=$K_STATE/journal # kit"} {
				if !slices.Contains(seat, line) {
					t.Errorf("seat kit lacks %q", line)
				}
				want = append(want, line)
			}
		}
		if !slices.Equal(block, want) {
			t.Errorf("%s's names block is\n%s\nwant\n%s", s, strings.Join(block, "\n"), strings.Join(want, "\n"))
		}
		for _, l := range block {
			if !devLaunchDeployBlockLine.MatchString(l) {
				t.Errorf("%s: a line of the names block is not NAME=VALUE # SOURCE: %s", s, l)
			}
		}
		if s == devLaunchDeployKit && len(markers) != 0 {
			t.Errorf("deploy.sh holds a marker block")
		}
		for i, line := range other {
			if !devLaunchDeployCode(line) {
				continue
			}
			trim := strings.TrimSpace(line)
			if trim == "PATH=/usr/sbin:/usr/bin:/sbin:/bin" || strings.HasPrefix(trim, "cd / && env -i PATH=/usr/bin:/bin ") {
				continue
			}
			if m := names.FindString(line); m != "" {
				t.Errorf("%s:%d holds %q outside the names block: %s", s, i, m, line)
			}
			for j, re := range exeWords {
				if re.MatchString(line) {
					t.Errorf("%s:%d holds the executable name %s outside the names block: %s", s, i, n.exes[j], line)
				}
			}
		}
		data := string(devLaunchDeployRead(t, filepath.Join(root(t), s)))
		if strings.Contains(data, n.pins) || strings.Contains(data, filepath.Base(n.pins)) {
			t.Errorf("%s holds the production pins file or its base name", s)
		}
	}
}

func devLaunchDeployMarkerListIsHostlayouts(t *testing.T) {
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
					fn, ok := v.Fun.(*ast.Ident)
					sel, ok2 := v.Args[0].(*ast.SelectorExpr)
					if !ok || !ok2 || fn.Name != "rel" || len(v.Args) != 1 {
						t.Fatalf("a marker name is not rel(production.X)")
					}
					if x, ok := sel.X.(*ast.Ident); !ok || x.Name != "production" || prod[sel.Sel.Name] == "" {
						t.Fatalf("a marker name is not a production field")
					}
					name = strings.TrimPrefix(prod[sel.Sel.Name], "/")
				default:
					t.Fatalf("a marker name of an unknown form")
				}
				kind := map[string]string{"false": "file", "true": "dir"}[fmt.Sprint(el.Elts[1])]
				if kind == "" {
					t.Fatalf("a marker's folder flag is not true or false")
				}
				rows = append(rows, kind+" "+name)
			}
			return false
		})
	}
	if len(rows) < 9 {
		t.Fatalf("read %d marker rows of CheckHost, want at least 9", len(rows))
	}
	_, markers, _ := devLaunchDeploySplit(t, devLaunchDeployHelper)
	var got []string
	for _, m := range markers {
		if m != "" {
			got = append(got, m)
		}
	}
	if !slices.Equal(got, rows) {
		t.Errorf("the helper's markers are\n%s\nCheckHost's are\n%s", strings.Join(got, "\n"), strings.Join(rows, "\n"))
	}
	text := string(devLaunchDeployRead(t, filepath.Join(root(t), devLaunchDeployHelper)))
	if !strings.Contains(text, "# markers: hostlayout dev CheckHost, in its order\nL_MARKERS='\n") {
		t.Error("the helper's marker block has not its source comment")
	}
}

// devLaunchDeployMarkers are the helper's markers, kind and name.
func devLaunchDeployMarkers(t *testing.T) [][2]string {
	t.Helper()
	_, markers, _ := devLaunchDeploySplit(t, devLaunchDeployHelper)
	var out [][2]string
	for _, m := range markers {
		if kind, name, ok := strings.Cut(m, " "); ok {
			out = append(out, [2]string{kind, name})
		}
	}
	return out
}

// --- the helper's check -------------------------------------------------------

// GNU ls versions differ in how they display control characters in a pipe.
// Exercise the literal listing that a marker check can receive.
func markerLiteralListing(t *testing.T, dir string) {
	t.Helper()
	ls, err := shLookPath("ls")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(ls, filepath.Join(dir, "fixture-ls")); err != nil {
		t.Fatal(err)
	}
	devLaunchDeployWrite(t, filepath.Join(dir, "ls"), []byte(testShebang+"exec fixture-ls --show-control-chars \"$@\"\n"), 0755)
}

func devLaunchDeployEachMarkerRefuses(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	f := devLaunchDeployNewFix(t)
	if err := os.Remove(filepath.Join(f.tools, "ls")); err != nil {
		t.Fatal(err)
	}
	markerLiteralListing(t, f.tools)
	devLaunchDeployMakeTree(f)
	if out, rc := devLaunchDeployHelperRun(f, "check"); rc != 0 || !devLaunchDeployHas(out, "check: ok") {
		t.Fatalf("a clean tree: exit %d\n%s", rc, out)
	}
	markers := devLaunchDeployMarkers(t)
	if len(markers) < 9 {
		t.Fatalf("%d markers", len(markers))
	}
	for _, m := range markers {
		kinds := []string{"folder-with-entry"}
		if m[0] == "file" {
			kinds = []string{"file", "folder-with-entry", "dangling"}
		} else {
			// An empty marker folder is not a hit.
			devLaunchDeployMkdirs(f, m[1])
			if out, rc := devLaunchDeployHelperRun(f, "check"); rc != 0 {
				t.Errorf("an empty %s: exit %d\n%s", m[1], rc, out)
			}
			if err := os.Remove(devLaunchDeployInRoot(f, m[1])); err != nil {
				t.Fatal(err)
			}
		}
		for _, k := range kinds {
			p := devLaunchDeployInRoot(f, m[1])
			devLaunchDeployMkdirs(f, filepath.Dir(m[1]))
			switch k {
			case "file":
				devLaunchDeployWrite(t, p, []byte("x"), 0o644)
			case "folder-with-entry":
				// Command substitution strips trailing newlines from a literal listing.
				devLaunchDeployWrite(t, filepath.Join(p, "\n"), []byte("x"), 0o644)
			case "dangling":
				if err := os.Symlink(filepath.Join(f.ctl, "nowhere"), p); err != nil {
					t.Fatal(err)
				}
			}
			before := devLaunchDeploySnapshot(t, devLaunchDeployInRoot(f, f.n.lib))
			for _, mode := range []string{"check", "install"} {
				out, rc := devLaunchDeployHelperRun(f, mode)
				if rc != 2 || !devLaunchDeployHas(out, "refused: production-host "+m[1]) {
					t.Errorf("%s as a %s, %s: exit %d\n%s", m[1], k, mode, rc, out)
				}
			}
			if d := devLaunchDeployDiff(before, devLaunchDeploySnapshot(t, devLaunchDeployInRoot(f, f.n.lib))); len(d) != 0 {
				t.Errorf("%s: the dev folder changed: %v", m[1], d)
			}
			if err := os.RemoveAll(p); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func devLaunchDeployNoDevConfigRefused(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	digDir := filepath.Dir(devLaunchDeployLayout(t).digests)
	for _, c := range []struct {
		name  string
		setup func(f *devLaunchDeployFix)
		want  string
	}{
		{"no dev config folder", func(f *devLaunchDeployFix) {
			if err := os.RemoveAll(devLaunchDeployInRoot(f, f.n.config)); err != nil {
				t.Fatal(err)
			}
		}, "refused: no-dev-config " + devLaunchDeployLayout(t).config},
		{"no digests' folder", func(f *devLaunchDeployFix) {
			if err := os.Remove(devLaunchDeployInRoot(f, digDir)); err != nil {
				t.Fatal(err)
			}
		}, "refused: no-dev-config " + digDir},
		{"no dev executable folder", func(f *devLaunchDeployFix) {
			if err := os.Remove(devLaunchDeployInRoot(f, f.n.lib)); err != nil {
				t.Fatal(err)
			}
		}, "refused: no-dev-libdir " + devLaunchDeployLayout(t).lib},
		{"the config folder a symbolic link", func(f *devLaunchDeployFix) {
			p := devLaunchDeployInRoot(f, f.n.config)
			if err := os.Rename(p, p+".real"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(p+".real", p); err != nil {
				t.Fatal(err)
			}
		}, "refused: unsafe-dir " + devLaunchDeployLayout(t).config},
		{"the executable folder writable by group", func(f *devLaunchDeployFix) {
			if err := os.Chmod(devLaunchDeployInRoot(f, f.n.lib), 0o775); err != nil {
				t.Fatal(err)
			}
		}, "refused: unsafe-dir " + devLaunchDeployLayout(t).lib},
		{"an ancestor writable by others", func(f *devLaunchDeployFix) {
			if err := os.Chmod(devLaunchDeployInRoot(f, "etc"), 0o757); err != nil {
				t.Fatal(err)
			}
		}, "refused: unsafe-dir /etc"},
	} {
		f := devLaunchDeployNewFix(t)
		devLaunchDeployMakeTree(f)
		c.setup(f)
		for _, mode := range []string{"check", "install"} {
			out, rc := devLaunchDeployHelperRun(f, mode)
			if rc != 2 || !devLaunchDeployHas(out, c.want) {
				t.Errorf("%s, %s: exit %d, want 2 and %q\n%s", c.name, mode, rc, c.want, out)
			}
		}
	}
}

// --- deploy.sh: the preflight --------------------------------------------------------

func devLaunchDeployNoHelperRefused(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	for _, c := range []struct{ name, out, rc string }{
		{"sudo's error", "", "1"},
		{"ssh failing", "", "255"},
		{"a reply of another program", "hello\n", "0"},
	} {
		f := devLaunchDeployNewFix(t)
		devLaunchDeployCtlFile(f, "preflight.out", c.out)
		devLaunchDeployCtlFile(f, "preflight.rc", c.rc)
		out, rc := devLaunchDeployRunKit(f, "--run", "scratch")
		if rc != 2 || !strings.Contains(out, "refused: not-prepared scratch did not run the dev deploy helper: it is not a prepared scratch machine") {
			t.Errorf("%s: exit %d\n%s", c.name, rc, out)
		}
		for _, s := range []string{"git", "make", "scp"} {
			if devLaunchDeployRan(f, s) {
				t.Errorf("%s: %s ran", c.name, s)
			}
		}
		devLaunchDeployEmptyFolders(f, c.name)
	}
}

func devLaunchDeployHelperMismatchRefused(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	f := devLaunchDeployNewFix(t)
	devLaunchDeployCtlFile(f, "preflight.out", "helper-sha256 "+strings.Repeat("0", 64)+"\ncheck: ok\n")
	devLaunchDeployCtlFile(f, "preflight.rc", "0")
	out, rc := devLaunchDeployRunKit(f, "--run", "scratch")
	if rc != 2 || !devLaunchDeployHas(out, "refused: helper-mismatch the deploy helper on scratch is not this checkout's qualification/devlaunch/deploy-root.sh: it must be reinstalled from this checkout's file, also with --rev (qualification/devlaunch/README.md, the one-time steps, step 2)") {
		t.Errorf("exit %d\n%s", rc, out)
	}
	for _, s := range []string{"git", "make", "scp"} {
		if devLaunchDeployRan(f, s) {
			t.Errorf("%s ran", s)
		}
	}
	devLaunchDeployEmptyFolders(f, "a helper mismatch")
}

func devLaunchDeployRefusesBeforeCopying(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	f := devLaunchDeployNewFix(t)
	devLaunchDeployCtlFile(f, "preflight.out", "helper-sha256 "+devLaunchDeployHelperSha(f)+"\nrefused: production-host etc/authority-host\n")
	devLaunchDeployCtlFile(f, "preflight.rc", "2")
	out, rc := devLaunchDeployRunKit(f, "--run", "scratch")
	if rc != 2 || !devLaunchDeployHas(out, "refused: production-host etc/authority-host") {
		t.Errorf("exit %d\n%s", rc, out)
	}
	for _, s := range []string{"git", "make", "scp"} {
		if devLaunchDeployRan(f, s) {
			t.Errorf("%s ran", s)
		}
	}
	devLaunchDeployEmptyFolders(f, "a production host")
}

// --- build information -----------------------------------------------------------

// devLaunchDeployBadBuild checks one executable with bad build information on
// both sides: deploy.sh refuses it before any scp, and the helper's self-test
// install refuses it with nothing renamed.
func devLaunchDeployBadBuild(t *testing.T, name, tagsLine string) {
	t.Helper()
	f := devLaunchDeployNewFix(t)
	body := []byte("#!/bin/sh\nexit 0\n# " + name + "\n" + tagsLine)
	devLaunchDeploySetExe(f, name, body)
	devLaunchDeployPreflightOK(f)
	out, rc := devLaunchDeployRunKit(f, "--run", "scratch")
	if rc != 2 || !devLaunchDeployHas(out, "refused: build-info "+name) {
		t.Errorf("deploy.sh, %s with %q: exit %d\n%s", name, tagsLine, rc, out)
	}
	if devLaunchDeployRan(f, "scp") {
		t.Errorf("deploy.sh, %s with %q: scp ran", name, tagsLine)
	}
	devLaunchDeployEmptyFolders(f, "a bad build")

	h := devLaunchDeployNewFix(t)
	devLaunchDeployMakeTree(h)
	if name == h.n.exes[0] {
		devLaunchDeploySetExe(h, name, []byte(devLaunchDeployDaemonScript(h)+"# "+name+"\n"+tagsLine))
	} else {
		devLaunchDeploySetExe(h, name, body)
	}
	devLaunchDeployStageAll(h)
	devLaunchDeployWrite(t, devLaunchDeployInRoot(h, h.n.waiver), devLaunchDeployFixtureWaiver(t, ""), 0o640)
	before := devLaunchDeploySnapshot(t, h.rootDir)
	out, rc = devLaunchDeployHelperRun(h, "install")
	if rc != 2 || !devLaunchDeployHas(out, "refused: build-info "+name) {
		t.Errorf("the helper, %s with %q: exit %d\n%s", name, tagsLine, rc, out)
	}
	if d := devLaunchDeployDiff(before, devLaunchDeploySnapshot(t, h.rootDir)); len(d) != 0 {
		t.Errorf("the helper, %s with %q: the tree changed: %v", name, tagsLine, d)
	}
}

func devLaunchDeployUntaggedDevNameRefused(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	n := devLaunchDeployLayout(t)
	for _, tags := range []string{"build\t-trimpath=true\n", "build\t-tags=" + devLaunchTag + ",ataniq_canary\n", "build\t-tags=ataniq_canary\n",
		"build\t-tags=" + devLaunchTag + "\nbuild\t-tags=ataniq_canary\n"} {
		devLaunchDeployBadBuild(t, n.exes[1], tags)
	}
	devLaunchDeployBadBuild(t, n.exes[0], "build\t-trimpath=true\n")
	// The dev witness is a dev build: untagged, or paired with another tag,
	// it is refused by both scripts like the holder.
	for _, tags := range []string{"build\t-trimpath=true\n", "build\t-tags=" + devLaunchTag + ",ataniq_canary\n", "build\t-tags=ataniq_canary\n"} {
		devLaunchDeployBadBuild(t, n.exes[devLaunchDeployWitnessAt], tags)
	}
	// So are the render broker and the render witness.
	for _, i := range []int{devLaunchDeployRenderAt, devLaunchDeployRenderWitnessAt} {
		for _, tags := range []string{"build\t-trimpath=true\n", "build\t-tags=" + devLaunchTag + ",ataniq_ownerchannel\n"} {
			devLaunchDeployBadBuild(t, n.exes[i], tags)
		}
	}
}

func devLaunchDeploySharedExeTaggedRefused(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	n := devLaunchDeployLayout(t)
	for _, name := range n.exes[4:7] {
		devLaunchDeployBadBuild(t, name, "build\t-tags="+devLaunchTag+"\n")
	}
	// The seat is a release build: the dev tag refuses it too.
	devLaunchDeployBadBuild(t, n.exes[devLaunchDeploySeatAt], "build\t-tags="+devLaunchTag+"\n")
	devLaunchDeployBadBuild(t, n.exes[4], "build\t-tags=ataniq_canary\n")
}

// --- the stage ---------------------------------------------------------------------

func devLaunchDeployStageRefusals(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	n := devLaunchDeployLayout(t)
	manifestWith := func(f *devLaunchDeployFix, edit func(lines []string) []string) {
		var lines []string
		for _, name := range f.n.exes {
			lines = append(lines, devLaunchDeploySha(f.exeBody[name])+"  "+name)
		}
		lines = edit(lines)
		devLaunchDeployWrite(t, filepath.Join(f.stageDir, "MANIFEST"), []byte(strings.Join(lines, "\n")+"\n"), 0o644)
	}
	for _, c := range []struct {
		name  string
		setup func(f *devLaunchDeployFix)
		want  string
	}{
		{"the stage a symbolic link", func(f *devLaunchDeployFix) {
			if err := os.Rename(f.stageDir, f.stageDir+".real"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(f.stageDir+".real", f.stageDir); err != nil {
				t.Fatal(err)
			}
		}, "refused: stage"},
		{"the stage writable by others", func(f *devLaunchDeployFix) {
			if err := os.Chmod(f.stageDir, 0o707); err != nil {
				t.Fatal(err)
			}
		}, "refused: stage"},
		{"a staged symbolic link", func(f *devLaunchDeployFix) {
			p := filepath.Join(f.stageDir, n.exes[5])
			if err := os.Rename(p, filepath.Join(f.ctl, "hook")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(f.ctl, "hook"), p); err != nil {
				t.Fatal(err)
			}
		}, "refused: stage"},
		{"a hard-linked file", func(f *devLaunchDeployFix) {
			if err := os.Link(filepath.Join(f.stageDir, n.exes[6]), filepath.Join(f.ctl, "desk-link")); err != nil {
				t.Fatal(err)
			}
		}, "refused: stage"},
		{"a file over the cap", func(f *devLaunchDeployFix) {
			if err := os.Truncate(filepath.Join(f.stageDir, n.exes[4]), 257<<20); err != nil {
				t.Fatal(err)
			}
		}, "refused: stage"},
		{"a missing file", func(f *devLaunchDeployFix) {
			if err := os.Remove(filepath.Join(f.stageDir, n.exes[3])); err != nil {
				t.Fatal(err)
			}
		}, "refused: stage"},
		{"an extra file", func(f *devLaunchDeployFix) {
			devLaunchDeployWrite(t, filepath.Join(f.stageDir, "extra"), []byte("x"), 0o644)
		}, "refused: stage"},
		{"a manifest with a wrong hash", func(f *devLaunchDeployFix) {
			manifestWith(f, func(l []string) []string { l[2] = strings.Repeat("0", 64) + "  " + n.exes[2]; return l })
		}, "refused: stage"},
		{"a manifest with an unknown name", func(f *devLaunchDeployFix) {
			manifestWith(f, func(l []string) []string { l[2] = l[2][:66] + "other"; return l })
		}, "refused: manifest"},
		{"a manifest with ../x", func(f *devLaunchDeployFix) {
			manifestWith(f, func(l []string) []string { l[2] = l[2][:66] + "../x"; return l })
		}, "refused: manifest"},
		{"a manifest with /x", func(f *devLaunchDeployFix) {
			manifestWith(f, func(l []string) []string { l[2] = l[2][:66] + "/x"; return l })
		}, "refused: manifest"},
		{"a manifest with the helper's name", func(f *devLaunchDeployFix) {
			manifestWith(f, func(l []string) []string { l[2] = l[2][:66] + devLaunchDeployHelp; return l })
		}, "refused: manifest"},
		{"a manifest with a ninth line", func(f *devLaunchDeployFix) {
			manifestWith(f, func(l []string) []string { return append(l, l[0]) })
		}, "refused: manifest"},
	} {
		f := devLaunchDeployNewFix(t)
		devLaunchDeployMakeTree(f)
		devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), devLaunchDeployFixtureWaiver(t, ""), 0o640)
		c.setup(f)
		before := devLaunchDeploySnapshot(t, f.rootDir)
		out, rc := devLaunchDeployHelperRun(f, "install")
		if rc != 2 || !strings.Contains(out, "\n"+c.want) {
			t.Errorf("%s: exit %d, want 2 and %q\n%s", c.name, rc, c.want, out)
		}
		if d := devLaunchDeployDiff(before, devLaunchDeploySnapshot(t, f.rootDir)); len(d) != 0 {
			t.Errorf("%s: the tree changed: %v", c.name, d)
		}
		if _, err := os.Stat(filepath.Join(f.ctl, "argv")); err == nil {
			t.Errorf("%s: the daemon ran", c.name)
		}
	}
}

// --- what an install writes ----------------------------------------------------------

func devLaunchDeployDestinationsOnlyDevLayout(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	f := devLaunchDeployNewFix(t)
	devLaunchDeployMakeTree(f)
	old := devLaunchDeployFixtureWaiver(t, "")
	devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), old, 0o640)
	devLaunchDeployCtlFile(f, "out", string(devLaunchDeployRewrite(f, old, 1)))
	devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.digests), []byte(strings.Repeat("1", 64)+"  other\n"), 0o644)
	before := devLaunchDeploySnapshot(t, f.rootDir)
	stage := devLaunchDeploySnapshot(t, f.stageDir)
	helper := devLaunchDeployRead(t, f.helper)
	out, rc := devLaunchDeployHelperRun(f, "install")
	if rc != 0 || !devLaunchDeployHas(out, "install: ok") {
		t.Fatalf("install: exit %d\n%s", rc, out)
	}
	var want []string
	for _, name := range f.n.exes {
		want = append(want, strings.TrimPrefix(filepath.Join(f.n.lib, name), "/"))
	}
	want = append(want, strings.TrimPrefix(f.n.digests, "/"), strings.TrimPrefix(f.n.waiver, "/"))
	slices.Sort(want)
	after := devLaunchDeploySnapshot(t, f.rootDir)
	if d := devLaunchDeployDiff(before, after); !slices.Equal(d, want) {
		t.Errorf("the install changed\n%s\nwant exactly\n%s", strings.Join(d, "\n"), strings.Join(want, "\n"))
	}
	for i, name := range f.n.exes {
		p := devLaunchDeployInRoot(f, filepath.Join(f.n.lib, name))
		info, err := os.Lstat(p)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o755 {
			t.Errorf("%s: %v %v, want a regular file of mode 0755", name, info, err)
			continue
		}
		if got := devLaunchDeploySha(devLaunchDeployRead(t, p)); got != devLaunchDeployHashes(f)[i] {
			t.Errorf("%s has the hash %s, want %s", name, got, devLaunchDeployHashes(f)[i])
		}
		if !devLaunchDeployHas(out, "installed "+name+" "+devLaunchDeployHashes(f)[i]) {
			t.Errorf("no line installed %s", name)
		}
	}
	for k := range after {
		if k != "." && strings.HasPrefix(filepath.Base(k), ".") {
			t.Errorf("a temporary file is left: %s", k)
		}
	}
	if d := devLaunchDeployDiff(stage, devLaunchDeploySnapshot(t, f.stageDir)); len(d) != 0 {
		t.Errorf("the stage changed: %v", d)
	}
	if !bytes.Equal(helper, devLaunchDeployRead(t, f.helper)) {
		t.Error("the helper's file changed")
	}
	devLaunchDeployEmptyFolders(f, "an install")
}

func devLaunchDeployWritesOnlyDigestsAndBuilds(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	f := devLaunchDeployNewFix(t)
	devLaunchDeployMakeTree(f)
	old := devLaunchDeployFixtureWaiver(t, "")
	devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), old, 0o640)
	devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.digests), []byte(strings.Repeat("1", 64)+"  other\n"), 0o644)
	others := map[string][]byte{
		f.n.pins:                                 []byte("SHA256:" + strings.Repeat("A", 43) + "\n"),
		f.n.managed:                              []byte("{}\n"),
		f.n.instances + "/0123456789abcdef.conf": []byte("instance\n"),
	}
	for p, b := range others {
		devLaunchDeployMkdirs(f, filepath.Dir(p))
		devLaunchDeployWrite(t, devLaunchDeployInRoot(f, p), b, 0o644)
	}
	devLaunchDeployCtlFile(f, "out", string(devLaunchDeployRewrite(f, old, 1)))
	cfgBefore := devLaunchDeploySnapshot(t, devLaunchDeployInRoot(f, f.n.config))
	out, rc := devLaunchDeployHelperRun(f, "install")
	if rc != 0 || !devLaunchDeployHas(out, "pin digests written") || !devLaunchDeployHas(out, "pin waiver written") {
		t.Fatalf("install: exit %d\n%s", rc, out)
	}
	if got, want := devLaunchDeployRead(t, devLaunchDeployInRoot(f, f.n.digests)), devLaunchDeployRead(t, filepath.Join(f.stageDir, "MANIFEST")); !bytes.Equal(got, want) {
		t.Errorf("the digests are\n%s\nwant the manifest\n%s", got, want)
	}
	if got, want := devLaunchDeployRead(t, devLaunchDeployInRoot(f, f.n.waiver)), devLaunchDeployRewrite(f, old, 1); !bytes.Equal(got, want) {
		t.Errorf("the waiver is\n%s\nwant\n%s", got, want)
	}
	for p, mode := range map[string]os.FileMode{f.n.digests: 0o644, f.n.waiver: 0o640} {
		if info, err := os.Stat(devLaunchDeployInRoot(f, p)); err != nil || info.Mode().Perm() != mode {
			t.Errorf("%s: %v %v, want mode %o", p, info, err, mode)
		}
	}
	d := devLaunchDeployDiff(cfgBefore, devLaunchDeploySnapshot(t, devLaunchDeployInRoot(f, f.n.config)))
	wantD := []string{strings.TrimPrefix(f.n.digests, f.n.config+"/"), strings.TrimPrefix(f.n.waiver, f.n.config+"/")}
	slices.Sort(wantD)
	if !slices.Equal(d, wantD) {
		t.Errorf("under the dev config folder the install changed %v, want only %v", d, wantD)
	}
	for p, b := range others {
		if !bytes.Equal(devLaunchDeployRead(t, devLaunchDeployInRoot(f, p)), b) {
			t.Errorf("%s changed", p)
		}
	}

	// With no digests file, the new one has mode 0644.
	g := devLaunchDeployNewFix(t)
	devLaunchDeployMakeTree(g)
	out, rc = devLaunchDeployHelperRun(g, "install")
	if rc != 0 {
		t.Fatalf("install with no pins: exit %d\n%s", rc, out)
	}
	if info, err := os.Stat(devLaunchDeployInRoot(g, g.n.digests)); err != nil || info.Mode().Perm() != 0o644 {
		t.Errorf("a new digests file: %v %v, want mode 0644", info, err)
	}

	// Statically: the helper writes the waiver and the digests only by its two
	// renames, and deploy.sh writes neither.
	devLaunchDeployStaticWrites(t)
}

var (
	devLaunchDeployPinRef   = regexp.MustCompile(`\$\{?L_(WAIVER|DIGESTS)\b`)
	devLaunchDeployWriteCmd = regexp.MustCompile(`(^|[\s;&|(])(cp|mv|install|tee|ln|rm|chown|chmod|mkdir)\s[^#]*\$\{?L_(CONFIG|WAIVER|DIGESTS)\b|>>?\s*"?\$\{?L_(CONFIG|WAIVER|DIGESTS)\b`)
	devLaunchDeployRebase   = regexp.MustCompile(`^\s*(L_[A-Z_]+=\$ROOT\$L_[A-Z_]+\s*)+$`)
)

// devLaunchDeployStaticWrites holds the helper's writes of the two pins to its
// two renames, and deploy.sh to none. Outside the names block and the
// self-test's section (which writes under its own temporary folder only), a
// line of the helper that names L_WAIVER or L_DIGESTS is a read (a <
// redirection, stat, [ or test, or safe_dir, which stats), a mktemp in its
// folder, the self-test's rebase of the paths under its sample root, or one
// of exactly the two renames.
func devLaunchDeployStaticWrites(t *testing.T) {
	_, _, other := devLaunchDeploySplit(t, devLaunchDeployHelper)
	inSelfTest := false
	renames := map[string]int{}
	lines := make([]int, 0, len(other))
	for i := range other {
		lines = append(lines, i)
	}
	slices.Sort(lines)
	for _, i := range lines {
		line := other[i]
		switch {
		case strings.HasPrefix(line, "# --- the built-in self-test"):
			inSelfTest = true
		case strings.HasPrefix(line, "# --- "):
			inSelfTest = false
		}
		if !devLaunchDeployCode(line) {
			continue
		}
		if devLaunchDeployWriteCmd.MatchString(line) {
			if m := regexp.MustCompile(`^\s*mv -f -- "\$[A-Z_]+" "\$(L_DIGESTS|L_WAIVER)"( \|\| failed .*)?$`).FindStringSubmatch(line); m != nil {
				renames[m[1]]++
				continue
			}
			t.Errorf("deploy-root.sh:%d writes the dev config, the waiver or the digests: %s", i, line)
			continue
		}
		if inSelfTest {
			if strings.Contains(line, ">") && devLaunchDeployPinRef.MatchString(line) && !regexp.MustCompile(`>\s*"\$STDIR/`).MatchString(line) {
				t.Errorf("deploy-root.sh:%d: the self-test writes outside its folder: %s", i, line)
			}
			continue
		}
		if !devLaunchDeployPinRef.MatchString(line) {
			continue
		}
		read := strings.Contains(line, "<") || strings.Contains(line, "stat ") || strings.Contains(line, "[ ") ||
			strings.Contains(line, "test ") || strings.Contains(line, "safe_dir ")
		mk := regexp.MustCompile(`mktemp "\$\{L_(DIGESTS|WAIVER)%/\*\}/\.`).MatchString(line)
		if !read && !mk && !devLaunchDeployRebase.MatchString(line) {
			t.Errorf("deploy-root.sh:%d names the waiver or the digests and is no read, mktemp or rename: %s", i, line)
		}
	}
	if renames["L_DIGESTS"] != 1 || renames["L_WAIVER"] != 1 {
		t.Errorf("the helper renames onto the digests %d times and onto the waiver %d times, want once each", renames["L_DIGESTS"], renames["L_WAIVER"])
	}
	for i, line := range strings.Split(string(devLaunchDeployRead(t, filepath.Join(root(t), devLaunchDeployKit))), "\n") {
		if devLaunchDeployCode(line) && devLaunchDeployWriteCmd.MatchString(line) {
			t.Errorf("deploy.sh:%d writes the dev config, the waiver or the digests: %s", i+1, line)
		}
	}
}

// --- the waiver ---------------------------------------------------------------------

// Use the same canonical UTC timestamps as the activation loader, with a
// recording clock so both sides of an inclusive boundary are reproducible.
func devLaunchDeployClock(f *devLaunchDeployFix, now string) {
	devLaunchDeployClockStub(f, "printf '%s\\n' '"+now+"'\n")
}

func devLaunchDeployClockStub(f *devLaunchDeployFix, body string) {
	f.t.Helper()
	if err := os.Remove(filepath.Join(f.tools, "date")); err != nil {
		f.t.Fatal(err)
	}
	devLaunchDeployStub(f, "date", `printf 'date %s\n' "$*" >> 'LOG'
[ "$*" = "-u +%Y-%m-%dT%H:%M:%SZ" ] || exit 1
`+body)
}

// Read the compiled sunset even though the hostlayout file is dev-tagged.
func devLaunchDeploySunset(t *testing.T) time.Time {
	t.Helper()
	src := devLaunchDeployRead(t, filepath.Join(root(t), "internal/hostlayout/layout_devlaunch.go"))
	m := regexp.MustCompile(`(?m)^var Sunset = time\.Date\(([0-9, ]+), 0, time\.UTC\)$`).FindSubmatch(src)
	if m == nil {
		t.Fatal("cannot read the UTC Sunset from hostlayout")
	}
	sunset, err := time.Parse("2006, 1, 2, 15, 4, 5", string(m[1]))
	if err != nil {
		t.Fatal(err)
	}
	script := string(devLaunchDeployRead(t, filepath.Join(root(t), devLaunchDeployHelper)))
	if !devLaunchDeployHas(script, "DEV_SUNSET="+sunset.Format(time.RFC3339)) {
		t.Fatalf("DEV_SUNSET differs from hostlayout's Sunset %s", sunset)
	}
	return sunset
}

func devLaunchDeployRenderWaiverPreflight(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	const expiry = "2026-01-09T03:04:05Z" // fixture waiver
	sunset := devLaunchDeploySunset(t)
	src := devLaunchDeployRead(t, filepath.Join(root(t), "internal/activation/profile_devlaunch.go"))
	m := regexp.MustCompile(`(?m)^\s*clockSkew = (\d+) \* time\.Minute$`).FindSubmatch(src)
	if m == nil {
		t.Fatal("cannot read clockSkew from the Go waiver loader")
	}
	skew, err := time.ParseDuration(string(m[1]) + "m")
	if err != nil {
		t.Fatal(err)
	}
	script := string(devLaunchDeployRead(t, filepath.Join(root(t), devLaunchDeployHelper)))
	if !devLaunchDeployHas(script, fmt.Sprintf("DEV_CLOCK_SKEW=%d", skew/time.Second)) {
		t.Fatalf("DEV_CLOCK_SKEW differs from activation's clockSkew %s", skew)
	}
	// Cross midnight and leap day when applying the signing allowance.
	signed := time.Date(2024, 3, 1, 0, 1, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, now, reason string
	}{
		{"absent", expiry, "waiver absent"},
		{"expired", expiry, "not_after reached"},
		{"sunset", sunset.Format(time.RFC3339), "dev sunset reached"},
		{"before sunset", sunset.Add(-time.Second).Format(time.RFC3339), ""},
		{"fresh", "2026-01-09T03:04:04Z", ""},
		{"at signing window", signed.Add(-skew).Format(time.RFC3339), ""},
		{"before signing window", signed.Add(-skew - time.Second).Format(time.RFC3339), "waiver not yet valid"},
	} {
		for _, active := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/active=%t", tc.name, active), func(t *testing.T) {
				f := devLaunchDeployNewFix(t)
				devLaunchDeployMakeTree(f)
				devLaunchDeployClock(f, tc.now)
				if tc.name != "absent" {
					old := devLaunchDeployFixtureWaiver(t, "")
					if tc.name == "sunset" || tc.name == "before sunset" {
						old = bytes.Replace(old, []byte("2026-01-02T03:04:05Z"), []byte(sunset.Add(-time.Hour).Format(time.RFC3339)), 1)
						old = bytes.Replace(old, []byte(expiry), []byte(sunset.Add(time.Hour).Format(time.RFC3339)), 1)
					}
					if strings.HasSuffix(tc.name, "signing window") {
						old = bytes.Replace(old, []byte("2026-01-02T03:04:05Z"), []byte(signed.Format(time.RFC3339)), 1)
						old = bytes.Replace(old, []byte(expiry), []byte(signed.Add(time.Hour).Format(time.RFC3339)), 1)
					}
					devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), old, 0o640)
					devLaunchDeployCtlFile(f, "out", string(devLaunchDeployRewrite(f, old, 1)))
				}
				if active {
					unit := f.n.renderUnit
					if tc.name == "expired" {
						unit = f.n.renderWitnessUnit
					}
					devLaunchDeployCtlFile(f, "units", unit+" loaded active\n")
					devLaunchDeployPin(f, true)
				}
				refusal := active && tc.reason != ""
				if refusal {
					if err := os.Remove(filepath.Join(f.tools, "cp")); err != nil {
						t.Fatal(err)
					}
					devLaunchDeployStub(f, "cp", "echo cp >> 'LOG'\nexit 1\n")
				}
				for _, mode := range []string{"check", "install"} {
					if refusal {
						devLaunchDeployExpectRefusal(f, mode, "refused: waiver-stale "+tc.reason)
						if devLaunchDeployRan(f, "cp") {
							t.Fatalf("%s copied a file before refusing", mode)
						}
					} else if out, rc := devLaunchDeployHelperRun(f, mode); rc != 0 || !devLaunchDeployHas(out, mode+": ok") {
						t.Fatalf("%s: exit %d\n%s", mode, rc, out)
					}
				}
				calls := strings.Count(strings.Join(devLaunchDeployCalls(f), "\n"), "date ")
				want := 0
				if active && tc.name != "absent" {
					want = 2 // once per helper invocation
					if !refusal {
						want++ // install rechecks before renaming
					}
				}
				if calls != want {
					t.Errorf("clock reads = %d, want %d", calls, want)
				}
			})
		}
	}
}

func devLaunchDeployRenderWaiverInputs(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	old := string(devLaunchDeployFixtureWaiver(t, ""))
	const end = `"not_after":"2026-01-09T03:04:05Z"`
	const signed = `"signed_at":"2026-01-02T03:04:05Z"`
	const clock = "echo 2026-01-08T00:00:00Z\n"
	for _, tc := range []struct{ name, waiver, date, detail string }{
		{"duplicate end", strings.Replace(old, end, end+","+end, 1), clock, "cannot read not_after"},
		{"malformed end", strings.Replace(old, end, `"not_after":"2026-02-30T03:04:05Z"`, 1), clock, "cannot read not_after"},
		{"missing end", strings.Replace(old, end+",", "", 1), clock, "cannot read not_after"},
		{"duplicate signing", strings.Replace(old, signed, signed+","+signed, 1), clock, "cannot read signed_at"},
		{"malformed signing", strings.Replace(old, signed, `"signed_at":"yesterday"`, 1), clock, "cannot read signed_at"},
		{"missing signing", strings.Replace(old, signed+",", "", 1), clock, "cannot read signed_at"},
		{"empty", "", clock, "expected a single waiver line"},
		{"multiple lines", old + "{}\n", clock, "expected a single waiver line"},
		{"failed clock", old, clock + "exit 1\n", "cannot read the clock"},
		{"malformed clock", old, "echo 2026-01-04\n", "cannot read the clock"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := devLaunchDeployNewFix(t)
			devLaunchDeployMakeTree(f)
			devLaunchDeployClockStub(f, tc.date)
			devLaunchDeployCtlFile(f, "units", f.n.renderUnit+" loaded active\n")
			devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), []byte(tc.waiver), 0o640)
			for _, mode := range []string{"check", "install"} {
				devLaunchDeployExpectRefusal(f, mode, "refused: waiver "+tc.detail)
			}
		})
	}
	t.Run("unsettled render unit at check", func(t *testing.T) {
		f := devLaunchDeployNewFix(t)
		devLaunchDeployMakeTree(f)
		devLaunchDeployCtlFile(f, "units", f.n.renderWitnessUnit+" loaded activating\n")
		devLaunchDeployExpectRefusal(f, "check", "refused: unit-state "+f.n.renderWitnessUnit+" is loaded activating; deploy again when it has settled")
	})
}

func devLaunchDeployExpectRefusal(f *devLaunchDeployFix, mode, want string) {
	f.t.Helper()
	before := devLaunchDeploySnapshot(f.t, f.rootDir)
	stage := devLaunchDeploySnapshot(f.t, f.stageDir)
	out, rc := devLaunchDeployHelperRun(f, mode)
	devLaunchDeployUnitRefused(f.t, mode, devLaunchDeployUnitResult{f, out, rc,
		devLaunchDeployDiff(before, devLaunchDeploySnapshot(f.t, f.rootDir)),
		devLaunchDeployDiff(stage, devLaunchDeploySnapshot(f.t, f.stageDir))}, want)
}

func devLaunchDeployRenderWaiverExpiresDuringInstall(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	r := devLaunchDeployUnitInstall(t, func(f *devLaunchDeployFix) string {
		devLaunchDeployPin(f, true)
		// The clock advances only once the candidate has reached its help probe.
		devLaunchDeployClockStub(f, `if [ -f 'CTL/help-ran' ]; then
  echo 2026-01-09T03:04:05Z
else
  echo 2026-01-09T03:04:04Z
fi
`)
		return f.n.renderWitnessUnit + " loaded active\n"
	})
	devLaunchDeployUnitRefused(t, "install", r, "refused: waiver-stale not_after reached")
}

func devLaunchDeployWaiverRewriteChecked(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	n := devLaunchDeployLayout(t)
	waiverPath := n.waiver

	// A correct output is written, for three epochs, and for a waiver from
	// before the render pair (the fixture) and one with it.
	for _, c := range []struct {
		old, new string
		pair     bool
	}{{"", "4", false}, {"9", "10", false}, {"9007199254740993", "9007199254740994", false}, {"", "4", true}, {"9", "10", true}} {
		f := devLaunchDeployNewFix(t)
		devLaunchDeployMakeTree(f)
		old := devLaunchDeployFixtureWaiver(t, c.old)
		if c.pair {
			old = devLaunchDeployWithPair(t, old)
		}
		devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), old, 0o640)
		want := devLaunchDeployRewrite(f, old, 1)
		if !bytes.Contains(want, []byte(`"activation_epoch":"`+c.new+`"`)) {
			t.Fatalf("the expected waiver has not the epoch %s", c.new)
		}
		devLaunchDeployCtlFile(f, "out", string(want))
		out, rc := devLaunchDeployHelperRun(f, "install")
		if rc != 0 || !devLaunchDeployHas(out, "pin waiver written") {
			t.Errorf("epoch %q: exit %d\n%s", c.old, rc, out)
			continue
		}
		if got := devLaunchDeployRead(t, devLaunchDeployInRoot(f, f.n.waiver)); !bytes.Equal(got, want) {
			t.Errorf("epoch %q: the waiver written is\n%s\nwant\n%s", c.old, got, want)
		}
		h := devLaunchDeployHashes(f)
		wantArgv := []string{"activation", "set-builds", "--ataniqd", h[0], "--ataniq-holder", h[1], "--ataniq-launcher", h[2],
			"--ataniq-probe", h[4], "--ataniq-hook", h[5], "--ataniq-home", h[3],
			"--ataniq-render", h[devLaunchDeployRenderAt], "--ataniq-render-witness", h[devLaunchDeployRenderWitnessAt]}
		if argv := strings.Split(strings.TrimRight(string(devLaunchDeployRead(t, filepath.Join(f.ctl, "argv"))), "\n"), "\n"); !slices.Equal(argv, wantArgv) {
			t.Errorf("epoch %q: set-builds got %q, want %q", c.old, argv, wantArgv)
		}
		if stdin := devLaunchDeployRead(t, filepath.Join(f.ctl, "stdin")); !bytes.Equal(stdin, old) {
			t.Errorf("epoch %q: set-builds' standard input was not the waiver", c.old)
		}
	}

	// A daemon that prints the right output and leaves a process behind, which
	// holds the output file and writes it once the waiver is in place: the
	// waiver in place stays the bytes the helper checked.
	{
		f := devLaunchDeployNewFix(t)
		devLaunchDeployMakeTree(f)
		live := devLaunchDeployInRoot(f, f.n.waiver)
		devLaunchDeploySetExe(f, n.exes[0], devLaunchDeployGoodBody(n, n.exes[0], strings.NewReplacer("CTL", f.ctl, "LIVE", live).Replace(shStub(`#!/bin/sh
if [ "$1" = --help ]; then echo "ataniqd check-legacy-rollback --managed CONFIG"; exit 0; fi
cat 'CTL/out'
( i=0
  while [ "$i" -lt 20 ] && [ "$(cat 'LIVE')" != "$(cat 'CTL/out')" ]; do sleep 1; i=$((i + 1)); done
  printf 'TAMPERED BY LEAD CODE\n'
  : > 'CTL/lingered' ) &
exit 0
`))))
		devLaunchDeployStageAll(f)
		old := devLaunchDeployFixtureWaiver(t, "")
		devLaunchDeployWrite(t, live, old, 0o640)
		want := devLaunchDeployRewrite(f, old, 1)
		devLaunchDeployCtlFile(f, "out", string(want))
		out, rc := devLaunchDeployHelperRun(f, "install")
		if rc != 0 || !devLaunchDeployHas(out, "pin waiver written") {
			t.Errorf("a daemon that leaves a process behind: exit %d\n%s", rc, out)
		}
		for i := 0; i < 300; i++ {
			if _, err := os.Stat(filepath.Join(f.ctl, "lingered")); err == nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if _, err := os.Stat(filepath.Join(f.ctl, "lingered")); err != nil {
			t.Errorf("a daemon that leaves a process behind: the process did not write: %v", err)
		}
		if got := devLaunchDeployRead(t, live); !bytes.Equal(got, want) {
			t.Errorf("a daemon that leaves a process behind changed the waiver after the check:\n%s\nwant\n%s", got, want)
		}
		if e, err := os.ReadDir(filepath.Dir(live)); err != nil || slices.ContainsFunc(e, func(d os.DirEntry) bool { return strings.HasPrefix(d.Name(), ".") }) {
			t.Errorf("a daemon that leaves a process behind: a temporary file is left beside the waiver: %v %v", e, err)
		}
	}

	// Refused outputs: nothing renamed, every temporary file removed.
	refused := func(name string, old []byte, out string, rcText string, want string, ran bool) {
		t.Helper()
		f := devLaunchDeployNewFix(t)
		devLaunchDeployMakeTree(f)
		devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), old, 0o640)
		devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.digests), []byte(strings.Repeat("1", 64)+"  other\n"), 0o644)
		devLaunchDeployCtlFile(f, "out", out)
		devLaunchDeployCtlFile(f, "rc", rcText)
		before := devLaunchDeploySnapshot(t, f.rootDir)
		got, rc := devLaunchDeployHelperRun(f, "install")
		if rc != 2 || !strings.Contains(got, "\nrefused: "+want) {
			t.Errorf("%s: exit %d, want 2 and refused: %s\n%s", name, rc, want, got)
		}
		if d := devLaunchDeployDiff(before, devLaunchDeploySnapshot(t, f.rootDir)); len(d) != 0 {
			t.Errorf("%s: the tree changed: %v", name, d)
		}
		if _, err := os.Stat(filepath.Join(f.ctl, "argv")); (err == nil) != ran {
			t.Errorf("%s: the daemon ran is %v, want %v", name, err == nil, ran)
		}
	}
	f := devLaunchDeployNewFix(t)
	devLaunchDeployMakeTree(f)
	old := devLaunchDeployFixtureWaiver(t, "")
	good := string(devLaunchDeployRewrite(f, old, 1))
	edit := func(from, to string) string {
		if !strings.Contains(good, from) {
			t.Fatalf("the expected waiver does not hold %q", from)
		}
		return strings.Replace(good, from, to, 1)
	}
	holder := devLaunchDeploySha(f.exeBody[n.exes[1]])
	renderHash := devLaunchDeploySha(f.exeBody[n.exes[devLaunchDeployRenderAt]])
	renderWitnessHash := devLaunchDeploySha(f.exeBody[n.exes[devLaunchDeployRenderWitnessAt]])
	for _, c := range []struct{ name, out, rc, want string }{
		{"one byte of reason changed", edit(`"reason":"trial`, `"reason":"Trial`), "0", "waiver changed"},
		{"builds.release changed", edit(`"release":"0.1.0-test"`, `"release":"0.1.0-tesT"`), "0", "waiver changed"},
		{"the epoch not raised", edit(`"activation_epoch":"4"`, `"activation_epoch":"3"`), "0", "waiver changed"},
		{"the epoch raised by two", edit(`"activation_epoch":"4"`, `"activation_epoch":"5"`), "0", "waiver changed"},
		{"the epoch with a leading zero", edit(`"activation_epoch":"4"`, `"activation_epoch":"04"`), "0", "waiver changed"},
		{"a hash not the installed one", edit(holder, strings.Repeat("0", 64)), "0", "waiver changed"},
		{"a trailing space", strings.TrimSuffix(good, "\n") + " \n", "0", "waiver changed"},
		{"a second line", good + "{}\n", "0", "waiver changed"},
		{"the render pair left out", edit(`"ataniq-render":"`+renderHash+`","ataniq-render-witness":"`+renderWitnessHash+`",`, ""), "0", "waiver changed"},
		{"the render witness left out", edit(`"ataniq-render-witness":"`+renderWitnessHash+`",`, ""), "0", "waiver changed"},
		{"a render hash not the installed one", edit(renderHash, strings.Repeat("0", 64)), "0", "waiver changed"},
		{"the render hashes swapped", edit(renderHash+`","ataniq-render-witness":"`+renderWitnessHash, renderWitnessHash+`","ataniq-render-witness":"`+renderHash), "0", "waiver changed"},
		{"an empty output", "", "0", "waiver set-builds"},
		{"set-builds exits 1", good, "1", "waiver set-builds"},
	} {
		refused(c.name, old, c.out, c.rc, c.want, true)
	}
	twice := bytes.Replace(old, []byte(`"reason":"trial`), []byte(`"reason":"trial "builds":{"ataniq-holder":"`), 1)
	refused("builds twice in the waiver", twice, string(twice), "0", "waiver changed", true)
	refused("the largest epoch", devLaunchDeployFixtureWaiver(t, "18446744073709551615"), good, "0", "waiver epoch-max", false)

	// A waiver that breaks the reader's rule: the daemon never runs.
	for _, c := range []struct {
		name  string
		setup func(f *devLaunchDeployFix)
	}{
		{"a symbolic link", func(f *devLaunchDeployFix) {
			devLaunchDeployWrite(t, filepath.Join(f.ctl, "real-waiver"), old, 0o640)
			if err := os.Symlink(filepath.Join(f.ctl, "real-waiver"), devLaunchDeployInRoot(f, f.n.waiver)); err != nil {
				t.Fatal(err)
			}
		}},
		{"hard-linked", func(f *devLaunchDeployFix) {
			devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), old, 0o640)
			if err := os.Link(devLaunchDeployInRoot(f, f.n.waiver), filepath.Join(f.ctl, "waiver-link")); err != nil {
				t.Fatal(err)
			}
		}},
		{"mode 0664", func(f *devLaunchDeployFix) {
			devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), old, 0o664)
		}},
	} {
		g := devLaunchDeployNewFix(t)
		devLaunchDeployMakeTree(g)
		c.setup(g)
		devLaunchDeployCtlFile(g, "out", good)
		before := devLaunchDeploySnapshot(t, g.rootDir)
		got, rc := devLaunchDeployHelperRun(g, "install")
		if rc != 2 || !devLaunchDeployHas(got, "refused: unsafe-file "+waiverPath) {
			t.Errorf("a waiver that is %s: exit %d\n%s", c.name, rc, got)
		}
		if _, err := os.Stat(filepath.Join(g.ctl, "argv")); err == nil {
			t.Errorf("a waiver that is %s: the daemon ran", c.name)
		}
		if d := devLaunchDeployDiff(before, devLaunchDeploySnapshot(t, g.rootDir)); len(d) != 0 {
			t.Errorf("a waiver that is %s: the tree changed: %v", c.name, d)
		}
	}

	// No waiver: none is made, and the daemon never runs.
	g := devLaunchDeployNewFix(t)
	devLaunchDeployMakeTree(g)
	out, rc := devLaunchDeployHelperRun(g, "install")
	if rc != 0 || !devLaunchDeployHas(out, "pin waiver absent") || !devLaunchDeployHas(out, "pin digests written") {
		t.Errorf("no waiver: exit %d\n%s", rc, out)
	}
	if _, err := os.Lstat(devLaunchDeployInRoot(g, g.n.waiver)); err == nil {
		t.Error("no waiver: one appeared")
	}
	if _, err := os.Stat(filepath.Join(g.ctl, "argv")); err == nil {
		t.Error("no waiver: the daemon ran")
	}
}

func devLaunchDeploySetBuildsNeverAsRoot(t *testing.T) {
	_, _, other := devLaunchDeploySplit(t, devLaunchDeployHelper)
	const rootPrefix = `cd / && env -i PATH=/usr/bin:/bin LC_ALL=C timeout 30 setpriv --reuid="$SUDO_UID" --regid="$SUDO_GID" --clear-groups --no-new-privs --`
	var rootLines, selfLines int
	for i, line := range other {
		if !devLaunchDeployCode(line) {
			continue
		}
		trim := strings.TrimSpace(line)
		if regexp.MustCompile(`activation\s+set-builds`).MatchString(line) {
			switch {
			case strings.HasPrefix(trim, rootPrefix):
				rootLines++
			case !regexp.MustCompile(`(^|\s)(setpriv|sudo|su|runuser)(\s|$)`).MatchString(trim):
				selfLines++
			default:
				t.Errorf("deploy-root.sh:%d runs set-builds otherwise: %s", i, line)
			}
			continue
		}
		// No other line runs a file by a variable: no command word is an
		// expansion.
		if devLaunchDeployRunsExpansion(line) && !strings.HasSuffix(strings.TrimSpace(other[i-1]), "\\") {
			t.Errorf("deploy-root.sh:%d runs a file by a variable: %s", i, line)
		}
	}
	if rootLines != 1 || selfLines != 1 {
		t.Errorf("set-builds runs on %d root-mode lines and %d self-test lines, want one each", rootLines, selfLines)
	}
	text := string(devLaunchDeployRead(t, filepath.Join(root(t), devLaunchDeployHelper)))
	for _, v := range []string{"SUDO_UID", "SUDO_GID"} {
		if !strings.Contains(text, "case ${"+v+"-} in '' | 0* | *[!0-9]*) _ok=0 ;; esac") {
			t.Errorf("not-sudo does not refuse a missing, zero or non-decimal %s", v)
		}
	}
	// install as an unprivileged user is not-sudo, before anything.
	devLaunchDeployUnprivileged(t)
	f := devLaunchDeployNewFix(t)
	for _, mode := range []string{"install", "check"} {
		out, rc := devLaunchDeployRunScript(f, f.helper, mode)
		if rc != 2 || !strings.Contains(out, "refused: not-sudo") {
			t.Errorf("the helper's %s as a plain user: exit %d\n%s", mode, rc, out)
		}
	}
}

var (
	devLaunchDeploySegment = regexp.MustCompile(`\$\(|;|&&|\|\||\||\(|\)|\bthen\b|\bdo\b|\belse\b`)
	devLaunchDeployAssign  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=("[^"]*"|'[^']*'|\S*)\s*`)
)

// devLaunchDeployRunsExpansion reports whether a command of the line has an
// expansion as its command word, after any leading assignments. $0 is left
// out: it is an awk field in the helper's awk programs, and as a command it
// would be the helper itself, no file of the dev folder or the stage.
func devLaunchDeployRunsExpansion(line string) bool {
	for _, seg := range devLaunchDeploySegment.Split(line, -1) {
		seg = strings.TrimSpace(seg)
		for {
			m := devLaunchDeployAssign.FindString(seg)
			if m == "" {
				break
			}
			seg = seg[len(m):]
		}
		seg = strings.TrimPrefix(seg, `"`)
		if strings.HasPrefix(seg, "$") && !strings.HasPrefix(seg, "$0") {
			return true
		}
	}
	return false
}

// --- units, the lock -----------------------------------------------------------------

func devLaunchDeployRestartsOnlyInstalledUnits(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	f := devLaunchDeployNewFix(t)
	devLaunchDeployMakeTree(f)
	out, rc := devLaunchDeployHelperRun(f, "install")
	if rc != 0 {
		t.Fatalf("install: exit %d\n%s", rc, out)
	}
	for _, want := range []string{
		"unit " + f.n.homeUnit + " inactive inactive not-active",
		"unit " + f.n.launcherUnit + " inactive inactive not-installed",
		"unit " + f.n.daemonUnit + " active active would-restart",
		"unit " + f.n.renderWitnessUnit + " inactive inactive not-active",
		"unit " + f.n.renderUnit + " inactive inactive not-installed",
		"unit " + f.n.renderEgressUnit + " inactive inactive not-installed",
		"startline " + f.n.launcherUnit + " not-restarted",
	} {
		if !devLaunchDeployHas(out, want) {
			t.Errorf("no line %q\n%s", want, out)
		}
	}
	if c := strings.Count(out, "would-restart"); c != 1 {
		t.Errorf("%d would-restart, want 1", c)
	}
	// The order of the unit lines: home, launcher, daemon, seat, render
	// witness, render broker, egress proxy.
	var order []string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "unit ") {
			order = append(order, strings.Fields(l)[1])
		}
	}
	if !slices.Equal(order, devLaunchDeployUnits(f.n)) {
		t.Errorf("the unit lines are %q, want %q\n%s", order, devLaunchDeployUnits(f.n), out)
	}
	// The socket units of the render services and the egress proxy are never
	// named.
	for _, s := range []string{devLaunchDeployHelper, devLaunchDeployKit} {
		for _, sock := range []string{f.n.fields["RenderSocketUnit"], f.n.fields["RenderWitnessSocketUnit"], f.n.fields["RenderEgressSocketUnit"]} {
			if sock == "" || strings.Contains(string(devLaunchDeployRead(t, filepath.Join(root(t), s))), sock) {
				t.Errorf("%s names the socket unit %q", s, sock)
			}
		}
	}
	// A running launcher is restarted and its start line looked for.
	devLaunchDeployPin(f, true)
	devLaunchDeployCtlFile(f, "units", f.n.launcherUnit+" loaded active\n")
	out, _ = devLaunchDeployHelperRun(f, "install")
	if !devLaunchDeployHas(out, "startline "+f.n.launcherUnit+" ok") {
		t.Errorf("a running launcher with a start line\n%s", out)
	}
	devLaunchDeployCtlFile(f, "journal", "another line\n")
	out, _ = devLaunchDeployHelperRun(f, "install")
	if !devLaunchDeployHas(out, "startline "+f.n.launcherUnit+" missing") {
		t.Errorf("a running launcher without a start line\n%s", out)
	}
	// With a live waiver the running render services and the running egress
	// proxy service are restarted.
	old := devLaunchDeployFixtureWaiver(t, "")
	devLaunchDeployClock(f, "2026-01-08T00:00:00Z")
	devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), old, 0o640)
	devLaunchDeployCtlFile(f, "out", string(devLaunchDeployRewrite(f, old, 1)))
	devLaunchDeployCtlFile(f, "units", f.n.renderWitnessUnit+" loaded active\n"+f.n.renderUnit+" loaded active\n"+f.n.renderEgressUnit+" loaded active\n")
	out, _ = devLaunchDeployHelperRun(f, "install")
	for _, u := range []string{f.n.renderWitnessUnit, f.n.renderUnit, f.n.renderEgressUnit} {
		if !devLaunchDeployHas(out, "unit "+u+" active active would-restart") {
			t.Errorf("a running %s is not restarted\n%s", u, out)
		}
	}
	for _, s := range []string{devLaunchDeployHelper, devLaunchDeployKit} {
		for i, line := range strings.Split(string(devLaunchDeployRead(t, filepath.Join(root(t), s))), "\n") {
			if !devLaunchDeployCode(line) {
				continue
			}
			for _, m := range regexp.MustCompile(`systemctl(\s+\S+)?`).FindAllStringSubmatch(line, -1) {
				// Each script has one listing, which LeadGuard holds to its text.
				if strings.TrimSpace(m[1]) == "list-units" {
					continue
				}
				if w := strings.TrimSpace(m[1]); w != "show" && w != "try-restart" {
					t.Errorf("%s:%d runs systemctl %s: %s", s, i+1, w, line)
				}
			}
			if strings.Contains(line, "/etc/systemd") || strings.Contains(line, "/run/systemd") {
				t.Errorf("%s:%d names a folder of unit files: %s", s, i+1, line)
			}
		}
	}
}

func devLaunchDeployOneDeployAtATime(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	f := devLaunchDeployNewFix(t)
	devLaunchDeployMakeTree(f)
	h, err := os.Open(f.helper)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err := syscall.Flock(int(h.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	before := devLaunchDeploySnapshot(t, f.rootDir)
	out, rc := devLaunchDeployHelperRun(f, "install")
	if rc != 2 || !strings.Contains(out, "\nrefused: busy") {
		t.Errorf("install while the lock is held: exit %d\n%s", rc, out)
	}
	if d := devLaunchDeployDiff(before, devLaunchDeploySnapshot(t, f.rootDir)); len(d) != 0 {
		t.Errorf("the tree changed: %v", d)
	}
	if err := syscall.Flock(int(h.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if out, rc := devLaunchDeployHelperRun(f, "install"); rc != 0 {
		t.Errorf("install after the lock was let go: exit %d\n%s", rc, out)
	}
}

// --- deploy.sh: --run through the stubs ------------------------------------------------

func devLaunchDeploySmokeChecks(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	n := devLaunchDeployLayout(t)
	notice := map[string]string{
		"pin waiver written": "the launcher's digests (" + n.digests + ") and the dev waiver's builds (" + n.waiver + ") now pin these hashes; no other member of the waiver and not the production pins changed; every start still needs the seat decision",
		"pin waiver absent":  "the launcher's digests (" + n.digests + ") now pin these hashes; there is no dev waiver (" + n.waiver + "): installing it is the owner's act, and its builds are these hashes; every start still needs the seat decision",
	}
	cleanCmd := "umask 077 && cd " + devLaunchDeployStage + " && rm -f ./*"
	for line, text := range notice {
		f := devLaunchDeployNewFix(t)
		devLaunchDeployPreflightOK(f)
		devLaunchDeployCtlFile(f, "install.out", devLaunchDeployInstallReply(f, line))
		out, rc := devLaunchDeployRunKit(f, "--run", "lead@scratch-vm")
		if rc != 0 {
			t.Fatalf("%s: exit %d\n%s", line, rc, out)
		}
		if !devLaunchDeployHas(out, text) {
			t.Errorf("%s: the summary has not the notice\n  %s\n%s", line, text, out)
		}
		for other, ot := range notice {
			if other != line && strings.Contains(out, ot) {
				t.Errorf("%s: the summary has the other notice too", line)
			}
		}
		if !devLaunchDeployHas(out, "commit "+devLaunchDeployCommit) || !devLaunchDeployHas(out, "host lead@scratch-vm") {
			t.Errorf("%s: the summary has not the commit and the host\n%s", line, out)
		}
		for i, h := range devLaunchDeployHashes(f) {
			if !devLaunchDeployHas(out, "  "+h+"  "+f.n.exes[i]) {
				t.Errorf("%s: the summary has not the hash of %s", line, f.n.exes[i])
			}
		}
		// The stage's clean-up ran, last, and the stage got exactly the
		// twelve executables and the manifest.
		cnt := strings.TrimSpace(string(devLaunchDeployRead(t, filepath.Join(f.ctl, "ssh.n"))))
		argv := strings.Split(strings.TrimRight(string(devLaunchDeployRead(t, filepath.Join(f.ctl, "ssh.argv."+cnt))), "\n"), "\n")
		if argv[len(argv)-1] != cleanCmd {
			t.Errorf("%s: the last ssh was %q, want the clean-up", line, argv)
		}
		entries, err := os.ReadDir(filepath.Join(f.ctl, "staged"))
		if err != nil || len(entries) != len(f.n.exes)+1 || len(f.n.exes) != 12 {
			t.Errorf("%s: the stage got %v %v", line, entries, err)
		}
		if got := devLaunchDeployRead(t, filepath.Join(f.ctl, "staged", "MANIFEST")); !strings.HasPrefix(string(got), devLaunchDeployHashes(f)[0]+"  "+f.n.exes[0]+"\n") {
			t.Errorf("%s: the manifest is\n%s", line, got)
		}
		// The hook, the seat and the intake were built untagged, under
		// build/hook/, build/seat/ and build/intake/, each by its own go-tool
		// call, in that order.
		var goTool []string
		for _, c := range devLaunchDeployCalls(f) {
			if strings.HasPrefix(c, "go-tool ") {
				goTool = append(goTool, c)
			}
		}
		wantTool := []string{
			"go-tool build -trimpath -o build/hook/" + f.n.exes[5] + " ./cmd/" + f.n.exes[5],
			"go-tool build -trimpath -o build/seat/" + f.n.exes[devLaunchDeploySeatAt] + " ./cmd/" + f.n.exes[devLaunchDeploySeatAt],
			"go-tool build -trimpath -o build/intake/" + f.n.exes[devLaunchDeployIntakeAt] + " ./cmd/" + f.n.exes[devLaunchDeployIntakeAt],
		}
		if !slices.Equal(goTool, wantTool) {
			t.Errorf("%s: go-tool was called with %q, want %q", line, goTool, wantTool)
		}
		devLaunchDeployEmptyFolders(f, line)
	}
	for _, c := range []struct {
		name  string
		reply func(f *devLaunchDeployFix) string
		rc    string
	}{
		{"a reply with one differing hash", func(f *devLaunchDeployFix) string {
			return strings.Replace(devLaunchDeployInstallReply(f, "pin waiver written"), devLaunchDeployHashes(f)[5], strings.Repeat("0", 64), 1)
		}, "0"},
		{"no pin digests written", func(f *devLaunchDeployFix) string {
			return strings.Replace(devLaunchDeployInstallReply(f, "pin waiver written"), "pin digests written\n", "", 1)
		}, "0"},
		{"neither waiver line", func(f *devLaunchDeployFix) string {
			return strings.Replace(devLaunchDeployInstallReply(f, "pin waiver written"), "pin waiver written\n", "", 1)
		}, "0"},
		{"an active unit left inactive", func(f *devLaunchDeployFix) string {
			return strings.Replace(devLaunchDeployInstallReply(f, "pin waiver written"), " active active restarted", " active inactive restarted", 1)
		}, "0"},
		{"a missing start line", func(f *devLaunchDeployFix) string {
			return strings.Replace(devLaunchDeployInstallReply(f, "pin waiver written"), f.n.launcherUnit+" ok\n", f.n.launcherUnit+" missing\n", 1)
		}, "0"},
		{"no install: ok", func(f *devLaunchDeployFix) string {
			return strings.Replace(devLaunchDeployInstallReply(f, "pin waiver written"), "install: ok\n", "", 1)
		}, "0"},
		{"a failure after a rename", func(f *devLaunchDeployFix) string {
			return strings.Replace(devLaunchDeployInstallReply(f, "pin waiver written"), "install: ok\n", "failed: restart\n", 1)
		}, "1"},
	} {
		f := devLaunchDeployNewFix(t)
		devLaunchDeployPreflightOK(f)
		devLaunchDeployCtlFile(f, "install.out", c.reply(f))
		devLaunchDeployCtlFile(f, "install.rc", c.rc)
		out, rc := devLaunchDeployRunKit(f, "--run", "scratch")
		if rc != 1 || !strings.Contains(out, "\nsmoke: ") {
			t.Errorf("%s: exit %d, want 1 and smoke:\n%s", c.name, rc, out)
		}
	}
	// A refusal of the helper's install, before its first rename, is exit 2.
	f := devLaunchDeployNewFix(t)
	devLaunchDeployPreflightOK(f)
	devLaunchDeployCtlFile(f, "install.out", "helper-sha256 "+devLaunchDeployHelperSha(f)+"\ncheck: ok\nrefused: waiver epoch-max: the owner installs a new waiver\n")
	devLaunchDeployCtlFile(f, "install.rc", "2")
	out, rc := devLaunchDeployRunKit(f, "--run", "scratch")
	if rc != 2 || !devLaunchDeployHas(out, "refused: waiver epoch-max: the owner installs a new waiver") {
		t.Errorf("a refused install: exit %d\n%s", rc, out)
	}
}

// Deliver TERM at the first rename, before mv has changed the destination.
// Feed the actual helper reply and status through the caller's install step.
func devLaunchDeployInterruptedBeforeInstall(t *testing.T) {
	f := devLaunchDeployNewFix(t)
	devLaunchDeployMakeTree(f)
	before := devLaunchDeploySnapshot(t, f.rootDir)
	if err := os.Remove(filepath.Join(f.tools, "mv")); err != nil {
		t.Fatal(err)
	}
	devLaunchDeployStub(f, "mv", "kill -TERM \"$PPID\"\nexit 1\n")
	reply, rc := devLaunchDeployHelperRun(f, "install")
	const refusal = "refused: interrupted before installation"
	if rc != 2 || !devLaunchDeployHas(reply, refusal) || !maps.Equal(before, devLaunchDeploySnapshot(t, f.rootDir)) {
		t.Fatalf("interrupted install: exit %d, want 2, refusal and untouched tree\n%s", rc, reply)
	}

	caller := devLaunchDeployNewFix(t)
	devLaunchDeployPreflightOK(caller)
	devLaunchDeployCtlFile(caller, "install.out", reply)
	devLaunchDeployCtlFile(caller, "install.rc", strconv.Itoa(rc))
	out, rc := devLaunchDeployRunKit(caller, "--run", "scratch")
	if rc != 2 || !devLaunchDeployHas(out, refusal) || strings.Contains(out, "step 9") {
		t.Errorf("caller: exit %d, want 2, refusal and no summary\n%s", rc, out)
	}
}

func devLaunchDeployControlStore(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	for _, trial := range []string{
		"fresh", "empty", "active missing", "live pin", "active sealed", "active wrong length",
		"stopped sealed", "stopped unsealed", "short seal", "wrong common owner", "wrong stopped owner",
		"identity only", "lost pin", "pin link", "pin alias", "short pin", "partial seal", "lost journal", "control link",
	} {
		t.Run(trial, func(t *testing.T) {
			f := devLaunchDeployNewFix(t)
			devLaunchDeployMakeTree(f)
			state := devLaunchDeployInRoot(f, svcInstallValues(t, "dev.names")["DAEMON_STATE"])
			pin := filepath.Join(state, "control.pin")
			control := filepath.Join(state, "control")
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			active := false
			switch trial {
			case "active missing", "live pin", "active sealed", "active wrong length", "lost pin", "wrong common owner":
				active = true
			default:
				devLaunchDeployCtlFile(f, "units", "")
				devLaunchDeployPin(f, true)
			}
			switch trial {
			case "fresh", "empty", "active missing", "identity only":
				must(os.RemoveAll(state))
				if trial == "empty" || trial == "identity only" {
					must(os.Mkdir(state, 0700))
				}
				if trial == "identity only" {
					devLaunchDeployWrite(t, filepath.Join(state, "instance.key"), []byte("sample"), 0600)
				}
			case "active sealed":
				devLaunchDeployPin(f, true)
			case "active wrong length":
				must(os.Truncate(pin, int64(len(devLaunchDeployRead(t, pin))+1)))
			case "stopped unsealed":
				devLaunchDeployPin(f, false)
			case "short seal":
				must(os.Truncate(pin, 221))
			case "wrong common owner", "wrong stopped owner":
				// All five objects agree on a UID other than the simulated
				// daemon's. Change only the metadata reported by find.
				must(os.Rename(filepath.Join(f.tools, "find"), filepath.Join(f.tools, "fixture-find")))
				devLaunchDeployStub(f, "find", fmt.Sprintf(`fixture-find "$@" | sed 's/^\(\.[^ ]* [df] \)[0-9][0-9]* /\1%d /'
`, os.Geteuid()+1))
			case "lost pin":
				must(os.Remove(pin))
			case "pin link":
				must(os.Rename(pin, pin+".old"))
				must(os.Symlink(pin+".old", pin))
			case "pin alias":
				must(os.Link(pin, pin+".other"))
			case "short pin":
				must(os.Truncate(pin, 0))
			case "partial seal":
				devLaunchDeployWrite(t, pin+".tmp", nil, 0600)
			case "lost journal":
				must(os.Remove(filepath.Join(control, "control.v1.jsonl")))
			case "control link":
				must(os.Rename(control, control+".old"))
				must(os.Symlink(control+".old", control))
			}
			before := devLaunchDeploySnapshot(t, f.rootDir)
			for _, mode := range []string{"check", "install"} {
				out, rc := devLaunchDeployHelperRun(f, mode)
				switch trial {
				case "fresh", "empty", "live pin", "stopped sealed":
					status := "not-restarted"
					if active {
						status = "ready"
					}
					if rc != 0 || !devLaunchDeployHas(out, mode+": ok") || mode == "install" && !devLaunchDeployHas(out, "controls "+f.n.daemonUnit+" "+status) {
						t.Fatal(out)
					}
				default:
					code := "control-store"
					if trial == "control link" && mode == "install" {
						code = "legacy-rollback"
					}
					if rc != 2 || !strings.Contains(out, "refused: "+code+" ") || strings.Contains(out, "installed ") || !maps.Equal(before, devLaunchDeploySnapshot(t, f.rootDir)) {
						t.Fatalf("%s exit %d, want untouched refusal\n%s", mode, rc, out)
					}
				}
			}
		})
	}
}

func devLaunchDeployControlEvidence(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	t.Run("failed daemon", func(t *testing.T) {
		f := devLaunchDeployNewFix(t)
		devLaunchDeployMakeTree(f)
		devLaunchDeployPin(f, true)
		devLaunchDeployCtlFile(f, "units", f.n.daemonUnit+" loaded failed\n")
		for _, mode := range []string{"check", "install"} {
			devLaunchDeployExpectRefusal(f, mode, "refused: unit-state "+f.n.daemonUnit+" has failed")
		}
		// Install must still give the more specific legacy gate refusal.
		state := devLaunchDeployInRoot(f, svcInstallValues(t, "dev.names")["DAEMON_STATE"])
		devLaunchDeployWrite(t, filepath.Join(state, "gate", "keys.log"), nil, 0600)
		devLaunchDeploySetExe(f, f.n.exes[0], devLaunchDeployGoodBody(f.n, f.n.exes[0], ""))
		devLaunchDeployStageAll(f)
		devLaunchDeployExpectRefusal(f, "install", "refused: legacy-rollback the seat gate holds keys.log")
	})
	t.Run("inactive daemon fails during staging", func(t *testing.T) {
		f := devLaunchDeployNewFix(t)
		devLaunchDeployMakeTree(f)
		devLaunchDeployPin(f, true)
		devLaunchDeployCtlFile(f, "units", f.n.daemonUnit+" loaded inactive\n")
		// Change only the sample unit state during the existing help probe.
		body := strings.Replace(devLaunchDeployDaemonScript(f), "exit 0",
			fmt.Sprintf("echo '%s loaded failed' > '%s'\n  exit 0", f.n.daemonUnit, f.unitsFile), 1)
		devLaunchDeploySetExe(f, f.n.exes[0], devLaunchDeployGoodBody(f.n, f.n.exes[0], body))
		devLaunchDeployStageAll(f)
		devLaunchDeployExpectRefusal(f, "install", "refused: unit-state "+f.n.daemonUnit+" cannot confirm inactive daemon")
	})
	t.Run("seat without daemon", func(t *testing.T) {
		f := devLaunchDeployNewFix(t)
		devLaunchDeployMakeTree(f)
		devLaunchDeployCtlFile(f, "units", devLaunchDeploySeatUnit+" loaded active\n")
		for _, mode := range []string{"check", "install"} {
			devLaunchDeployExpectRefusal(f, mode, "refused: unit-state a running seat requires a running daemon")
		}
	})
	for name, evidence := range map[string]string{
		"absent":         "ataniqd: listening on sample\n",
		"old invocation": strings.ReplaceAll(devControlStart, strings.Repeat("b", 32), strings.Repeat("a", 32)),
		"other pid":      strings.Replace(devControlStart, "123", "124", 1),
		"duplicate":      devControlStart + devControlStart,
		"conflicting":    strings.Replace(devControlStart, "journal=ready", "journal=degraded", 1) + devControlStart,
		"stale ready":    strings.ReplaceAll(devControlStart, strings.Repeat("b", 32), strings.Repeat("a", 32)) + strings.Replace(devControlStart, "desk=ready", "desk=unknown", 1),
		"stopped":        devControlStart + strings.Split(devControlStart, "journal=")[0] + "stopped=desk\n",
		"disabled":       strings.Replace(devControlStart, "seat_gate=ready", "seat_gate=disabled", 1),
		"degraded":       strings.Replace(devControlStart, "desk=ready", "desk=degraded", 1),
		"unknown":        strings.Replace(devControlStart, "admin=ready", "admin=unknown", 1),
		"truncated":      strings.Split(devControlStart, "seat_gate")[0],
	} {
		t.Run(name, func(t *testing.T) {
			f := devLaunchDeployNewFix(t)
			devLaunchDeployMakeTree(f)
			devLaunchDeployCtlFile(f, "journal", evidence)
			out, rc := devLaunchDeployHelperRun(f, "install")
			if rc != 1 || !strings.Contains(out, "failed: controls ") || strings.Contains(out, "install: ok") || strings.Count(out, "\ninstalled ") != 12 {
				t.Fatalf("exit %d\n%s", rc, out)
			}
			devLaunchDeployPreflightOK(f)
			devLaunchDeployCtlFile(f, "install.out", out)
			devLaunchDeployCtlFile(f, "install.rc", strconv.Itoa(rc))
			out, rc = devLaunchDeployRunKit(f, "--run", "scratch")
			if rc != 1 || !strings.Contains(out, "\nsmoke: ") || strings.Contains(out, "step 9") {
				t.Fatalf("caller exit %d\n%s", rc, out)
			}
		})
	}
	for _, value := range []string{"missing", "duplicate", "unknown", "not-restarted", "inactive", "false ready", "seat without daemon", "failed", "failed after"} {
		t.Run("reply "+value, func(t *testing.T) {
			f := devLaunchDeployNewFix(t)
			devLaunchDeployPreflightOK(f)
			reply := devLaunchDeployInstallReply(f, "pin waiver written")
			line := "controls " + f.n.daemonUnit + " ready\n"
			replacement := "controls " + f.n.daemonUnit + " " + value + "\n"
			switch value {
			case "missing":
				replacement = ""
			case "duplicate":
				replacement = line + line
			case "inactive", "false ready", "seat without daemon", "failed", "failed after":
				reply = strings.Replace(reply, f.n.daemonUnit+" active active restarted", f.n.daemonUnit+" inactive inactive not-active", 1)
				if value == "failed" || value == "failed after" {
					before := "failed"
					if value == "failed after" {
						before = "inactive"
					}
					reply = strings.Replace(reply, f.n.daemonUnit+" inactive inactive", f.n.daemonUnit+" "+before+" failed", 1)
				}
				if value != "seat without daemon" {
					reply = strings.Replace(reply, devLaunchDeploySeatUnit+" active active restarted", devLaunchDeploySeatUnit+" inactive inactive not-active", 1)
				}
				replacement = "controls " + f.n.daemonUnit + " not-restarted\n"
				if value == "false ready" {
					replacement = line
				} else {
					reply = strings.Replace(reply, "leads after reattached 0 closed 0\n", "leads after not-restarted\n", 1)
				}
			}
			devLaunchDeployCtlFile(f, "install.out", strings.Replace(reply, line, replacement, 1))
			devLaunchDeployCtlFile(f, "install.rc", "0")
			out, rc := devLaunchDeployRunKit(f, "--run", "scratch")
			if value == "inactive" {
				if rc != 0 || !strings.Contains(out, "step 9") {
					t.Fatal(out)
				}
			} else if rc != 1 || !strings.Contains(out, "\nsmoke: ") || strings.Contains(out, "step 9") {
				t.Fatalf("exit %d\n%s", rc, out)
			}
		})
	}
}

// --- the documents -------------------------------------------------------------------

func devLaunchDeployReadmeSudoRule(t *testing.T) {
	n := devLaunchDeployLayout(t)
	readme := string(devLaunchDeployRead(t, filepath.Join(root(t), devLaunchDeployDir, "README.md")))
	helper := n.lib + "/" + devLaunchDeployHelp
	for _, want := range []string{
		"LEAD ALL=(root) NOPASSWD: " + helper + " check, " + helper + " install",
		"visudo -f /etc/sudoers.d/" + devLaunchDeployHelp,
		"install -d -o root -g root -m 0755 " + n.lib + " " + n.config + " " + filepath.Dir(n.digests),
		"install -o root -g root -m 0755 " + devLaunchDeployHelper + " " + helper,
		"never on the authority host or the AI host",
		"every start still needs the seat decision",
		n.digests,
		n.waiver,
		"rm /etc/sudoers.d/" + devLaunchDeployHelp,
		"- 0: deployed",
		"- 1: something was installed",
		"- 2: refused before any install",
		"epoch-max",
		"refused: legacy-rollback",
		"creates, enables and starts no unit",
		"deploy.sh --run HOST [--rev REV] [--end-leads]",
		"deploy.sh --dry [HOST] [--rev REV] [--end-leads]",
		"a daemon restart outside a deploy is not guarded",
		devLaunchDeploySeatUnit,
		"the release `" + devLaunchDeploySeatExe + "`",
		"the release `" + devLaunchDeployIntakeExe + "`",
		"twelve",
		"--ataniq-render HEX",
		"--ataniq-render-witness HEX",
		"`sources.render_gate_dir`",
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("the README does not say: %s", want)
		}
	}
	for _, code := range strings.Fields("production-host no-dev-config no-dev-libdir unsafe-dir unsafe-file not-sudo stage manifest build-info waiver waiver-stale unit-state busy usage self-test-as-root leads-unknown leads-would-end") {
		if !strings.Contains(readme, "`"+code+"`") {
			t.Errorf("the README does not name the refusal code %s", code)
		}
	}
	flat := strings.Join(strings.Fields(readme), " ")
	if regexp.MustCompile(`(?i)after each deploy[^.]*the owner updates`).MatchString(flat) {
		t.Error("the README gives the owner a step after each deploy")
	}
}

func devLaunchDeployAgentRule(t *testing.T) {
	row := instructionRow(t, "qualification/devlaunch/deploy.sh")
	requireAgentModeDeclaration(t, row, "`--dry` or `--self-test` only")
	requirePhrases(t, row,
		"Lead alone runs `--run HOST` on the scratch machine only, never on the authority host or the AI host",
		"It copies the twelve executables and manifest into the lead's stage folder on HOST",
		"It refuses while a managed lead would end or cannot be listed, unless `--end-leads` is given, and stops no lead itself",
		"HOST is always an argument", "Every start needs the seat decision",
		"(qualification/devlaunch/README.md)", "`./tests/ -run DevLaunchDeploy`")
	forbidPhrases(t, row, "qualify.sh", "canary-run.sh", "canary-prepare.sh", "canary-reset.sh", "prepare.sh --", "ap14-level1.sh", "svc-users.sh", "desk-kit.sh")
	helper := instructionRow(t, "qualification/devlaunch/deploy-root.sh")
	requireAgentModeDeclaration(t, helper, "`--self-test` only")
	requirePhrases(t, helper, "Go tests run only that mode, on sample trees. Standalone it makes its own.",
		"Other modes run only through the lead's `deploy.sh --run`, which invokes the owner-installed copy `/usr/lib/ataniq-devlaunch/ataniq-devlaunch-deploy` as root through the owner's sudo rule on the scratch machine only, never on the authority host or the AI host",
		"It refuses production markers or missing dev folders",
		"It lists the managed units and refuses when leads would end.",
		"It installs the twelve executables beside itself. ",
		"It never queries, restarts, enables or starts a witness unit",
		"It rewrites only the launcher's digests and the dev waiver's `builds` and epoch (+1), never production pins",
		"It restarts only running dev service units and creates, enables or starts none",
		"It refuses a candidate without a rollback check once a key record the guide lists exists, always if it cannot check for one.")
	// What the row leaves to the guide that it links.
	guide := strings.Join(strings.Fields(string(devLaunchDeployRead(t, filepath.Join(root(t), devLaunchDeployDir, "README.md")))), " ")
	for _, want := range []string{
		"is one of the twelve executables the kit installs, with the same mode and owner as the others, and its hash is in the launcher's digests and the summary.",
		"after it installs the binaries and before any restart, the helper rewrites: - the launcher's digests, `/etc/ataniq-devlaunch/launcher/digests`, with the twelve installed hashes",
		"with exactly the epoch value and the eight hash values changed, the epoch the old one plus one and each hash the installed one.",
		"Each file below requires the corresponding usage line.",
		"| `keys.log` or `keys.enrolled` in the daemon's gate folder | `ataniqd check-legacy-rollback --managed CONFIG` |",
		"| `key-add.used` in the daemon's control folder | `ataniqd check-key-add-rollback --managed CONFIG` |",
		"| `key-add.used` in the seat journal folder | `ataniq-seat check-journal-rollback --seat-journal DIR` |",
		"The helper refuses with `refused: legacy-rollback` if a required probe fails or lacks its line, or if it cannot check either journal folder.",
	} {
		if !strings.Contains(guide, want) {
			t.Errorf("the README does not say: %s", want)
		}
	}
	rules := agentInstructions(t)
	requirePhrases(t, rules, "`ataniqd activation set-builds` only as the lead's user, never as root",
		"Keep private names (hosts, users, home paths) and secrets out of files and commit messages.")
	forbidPhrases(t, rules, "writes neither the waiver")
}

// No file of the kit names a real host, user, home path or address.
func devLaunchDeployNoPrivateNames(t *testing.T) {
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
	docNets := []*net.IPNet{}
	for _, c := range []string{"192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24"} {
		_, nw, _ := net.ParseCIDR(c)
		docNets = append(docNets, nw)
	}
	files := 0
	err := filepath.WalkDir(filepath.Join(root(t), devLaunchDeployDir), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		files++
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root(t), p)
		for _, s := range []string{rel, string(data)} {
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
				// The unit proof holds the public ranges of the network limit it proves.
				if rel == devLaunchUnitProofScript && devLaunchUnitProofNetAddresses[m] {
					continue
				}
				// The dev seat connects to its daemon on this exact loopback address.
				if m == "127.0.0.1" && (rel == devSeatScript || strings.HasPrefix(rel, devSeatFixtures+"/")) {
					continue
				}
				ip := net.ParseIP(m)
				if ip == nil {
					continue
				}
				if !slices.ContainsFunc(docNets, func(nw *net.IPNet) bool { return nw.Contains(ip) }) {
					t.Errorf("%s holds the address %s", rel, m)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The two scripts and the README at least.
	if files < 3 {
		t.Fatalf("only %d files in %s", files, devLaunchDeployDir)
	}
}

func devLaunchDeployShellSyntax(t *testing.T) {
	for _, s := range []string{devLaunchDeployKit, devLaunchDeployHelper} {
		p := filepath.Join(root(t), s)
		if out, err := exec.Command(testShPath, "-n", p).CombinedOutput(); err != nil {
			t.Errorf("%s: sh -n: %v\n%s", s, err, out)
		}
		if line, _, _ := strings.Cut(string(devLaunchDeployRead(t, p)), "\n"); line != "#!/bin/sh" {
			t.Errorf("%s starts with %q, want #!/bin/sh", s, line)
		}
		info, err := os.Stat(p)
		if err != nil || info.Mode().Perm()&0o111 == 0 {
			t.Errorf("%s is not executable: %v %v", s, info, err)
		}
	}
}

// --- the release seat ---------------------------------------------------------------

// devLaunchDeployFuncText is the text of a shell function, from its first line
// to its closing brace at the start of a line.
func devLaunchDeployFuncText(t *testing.T, script, name string) string {
	t.Helper()
	var out []string
	in := false
	for _, l := range strings.Split(string(devLaunchDeployRead(t, filepath.Join(root(t), script))), "\n") {
		if l == name+"() {" {
			in = true
		}
		if in {
			out = append(out, l)
			if l == "}" {
				return strings.Join(out, "\n")
			}
		}
	}
	t.Fatalf("%s has no function %s", script, name)
	return ""
}

// devLaunchDeployWitnessInstalledNoUnit holds the dev witness to the install
// rules of the other dev executables (its dev name, the mode 0755, the hash of
// the manifest, a line of the digests, a line of the install reply) and to the
// one rule of its own: it has no unit yet, so no unit line names it and no
// unit is queried, restarted or started for it, even when the host has one.
func devLaunchDeployWitnessInstalledNoUnit(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	f := devLaunchDeployNewFix(t)
	witness := f.n.exes[devLaunchDeployWitnessAt]
	if witness != f.n.fields["WitnessExe"] || !devLaunchDeployIsDev(f.n, witness) {
		t.Fatalf("the kit's eighth executable is %q, want the dev witness %q", witness, f.n.fields["WitnessExe"])
	}
	devLaunchDeployMakeTree(f)
	// A host that has a dev witness unit, running: the install must not
	// touch it, and must not say a word about it.
	unit := f.n.fields["WitnessUnit"]
	if unit == "" {
		t.Fatal("hostlayout's dev column has no WitnessUnit")
	}
	devLaunchDeployCtlFile(f, "units", f.n.homeUnit+" loaded active\n"+f.n.launcherUnit+" loaded active\n"+f.n.daemonUnit+" loaded active\n"+
		devLaunchDeploySeatUnit+" loaded active\n"+unit+" loaded active\n")
	// The staged copy has the wrong mode: the installed one is 0755 anyway.
	if err := os.Chmod(filepath.Join(f.stageDir, witness), 0o700); err != nil {
		t.Fatal(err)
	}
	old := devLaunchDeployFixtureWaiver(t, "")
	devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), old, 0o640)
	devLaunchDeployCtlFile(f, "out", string(devLaunchDeployRewrite(f, old, 1)))
	out, rc := devLaunchDeployHelperRun(f, "install")
	if rc != 0 || !devLaunchDeployHas(out, "install: ok") {
		t.Fatalf("install: exit %d\n%s", rc, out)
	}
	p := devLaunchDeployInRoot(f, filepath.Join(f.n.lib, witness))
	if info, err := os.Lstat(p); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o755 {
		t.Errorf("the witness: %v %v, want a regular file of mode 0755", info, err)
	}
	hash := devLaunchDeployHashes(f)[devLaunchDeployWitnessAt]
	if got := devLaunchDeploySha(devLaunchDeployRead(t, p)); got != hash {
		t.Errorf("the witness has the hash %s, want %s", got, hash)
	}
	if !devLaunchDeployHas(out, "installed "+witness+" "+hash) {
		t.Errorf("no line installed %s\n%s", witness, out)
	}
	if !bytes.Contains(devLaunchDeployRead(t, devLaunchDeployInRoot(f, f.n.digests)), []byte(hash+"  "+witness+"\n")) {
		t.Error("the digests have no line of the witness")
	}
	if bytes.Contains(devLaunchDeployRead(t, devLaunchDeployInRoot(f, f.n.waiver)), []byte(hash)) {
		t.Error("the witness's hash is in the waiver")
	}
	units := 0
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "unit ") {
			units++
		}
		// The render witness is another program, with its own unit: a unit
		// line may name it, and no other witness.
		if strings.Contains(l, unit) || (strings.HasPrefix(l, "unit ") && strings.Contains(l, "witness") && !strings.HasPrefix(l, "unit "+f.n.renderWitnessUnit+" ")) {
			t.Errorf("a line names the witness's unit: %s", l)
		}
	}
	if units != len(devLaunchDeployUnits(f.n)) || slices.Contains(devLaunchDeployUnits(f.n), unit) {
		t.Errorf("%d unit lines, want the seven of the home, the launcher, the daemon, the seat, the render witness, the render broker and the egress proxy\n%s", units, out)
	}
	// Neither script names the witness's unit.
	for _, s := range []string{devLaunchDeployKit, devLaunchDeployHelper} {
		if strings.Contains(string(devLaunchDeployRead(t, filepath.Join(root(t), s))), unit) {
			t.Errorf("%s names the witness's unit %s", s, unit)
		}
	}

	// A stage without the witness, or with it where it does not belong,
	// installs nothing.
	g := devLaunchDeployNewFix(t)
	devLaunchDeployMakeTree(g)
	if err := os.Remove(filepath.Join(g.stageDir, witness)); err != nil {
		t.Fatal(err)
	}
	before := devLaunchDeploySnapshot(t, g.rootDir)
	out, rc = devLaunchDeployHelperRun(g, "install")
	if rc != 2 || !devLaunchDeployHas(out, "refused: stage the stage holds other entries than the manifest and the twelve executables") {
		t.Errorf("a stage without the witness: exit %d\n%s", rc, out)
	}
	if d := devLaunchDeployDiff(before, devLaunchDeploySnapshot(t, g.rootDir)); len(d) != 0 {
		t.Errorf("a stage without the witness: the tree changed: %v", d)
	}
}

func devLaunchDeploySeatNamesAreKits(t *testing.T) {
	n := devLaunchDeployLayout(t)
	if len(n.exes) != 12 || n.exes[devLaunchDeploySeatAt] != devLaunchDeploySeatExe {
		t.Fatalf("the kit's executables are %q, want twelve with %s the eleventh", n.exes, devLaunchDeploySeatExe)
	}
	for _, s := range []string{devLaunchDeployKit, devLaunchDeployHelper} {
		block, _, other := devLaunchDeploySplit(t, s)
		for _, want := range []string{"K_SEAT_EXE=" + devLaunchDeploySeatExe + " # kit", "K_SEAT_UNIT=" + devLaunchDeploySeatUnit + " # kit"} {
			if !slices.Contains(block, want) {
				t.Errorf("%s's names block does not hold %q", s, want)
			}
		}
		for i, line := range other {
			if devLaunchDeployCode(line) && (strings.Contains(line, devLaunchDeploySeatExe) || strings.Contains(line, "ataniq-dev-seat")) {
				t.Errorf("%s:%d names the seat outside the names block: %s", s, i, line)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(root(t), "cmd", devLaunchDeploySeatExe, "main.go")); err != nil {
		t.Errorf("the repository has no cmd/%s: %v", devLaunchDeploySeatExe, err)
	}
	// DEPLOY.md's release recipe of the seat: at least one line, all the same.
	line := devLaunchDeploySeatLine(t)
	if !strings.HasPrefix(line, "CGO_ENABLED=0 sh scripts/go-tool.sh build -trimpath -o ") {
		t.Errorf("DEPLOY.md's seat build line is not a static, trimmed release build: %s", line)
	}
	// The unit: the dev prefix, a service, none of hostlayout's, not the
	// authority host's.
	prefix := n.daemonUnit
	units := []string{n.daemonUnit, n.homeUnit, n.launcherUnit}
	for _, u := range units {
		for !strings.HasPrefix(u, prefix) {
			prefix = prefix[:len(prefix)-1]
		}
	}
	if prefix == "" || prefix == n.daemonUnit {
		t.Fatalf("the dev units have the common prefix %q", prefix)
	}
	witness := n.fields["WitnessUnit"]
	if witness == "" {
		t.Fatal("hostlayout's dev column has no WitnessUnit")
	}
	if !strings.HasPrefix(devLaunchDeploySeatUnit, prefix) || !strings.HasSuffix(devLaunchDeploySeatUnit, ".service") {
		t.Errorf("%s is not %s...service", devLaunchDeploySeatUnit, prefix)
	}
	for _, u := range append(units, witness, n.renderUnit, n.renderWitnessUnit, n.renderEgressUnit, "ataniq-seat.service") {
		if devLaunchDeploySeatUnit == u {
			t.Errorf("the seat's unit is %s, which is another unit's", u)
		}
	}
}

func devLaunchDeploySeatBuiltAsRelease(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	f := devLaunchDeployNewFix(t)
	out, rc := devLaunchDeployRunKit(f, "--dry", "scratch")
	if rc != 0 {
		t.Fatalf("--dry: exit %d\n%s", rc, out)
	}
	lines := strings.Split(out, "\n")
	hookAt, seatAt := -1, -1
	want := "  cd TMPTREE && " + devLaunchDeploySeatBuild(t)
	for i, l := range lines {
		switch {
		case strings.HasSuffix(l, devLaunchDeployHookLine(t)):
			hookAt = i
		case l == want:
			seatAt = i
		}
	}
	if hookAt < 0 || seatAt < 0 || seatAt < hookAt {
		t.Fatalf("--dry prints the hook's line at %d and, after it, the line\n%s\nat %d:\n%s", hookAt, want, seatAt, out)
	}
	if !devLaunchDeployHas(out, "  mkdir -p TMPTREE/build/hook TMPTREE/build/seat TMPTREE/build/intake") {
		t.Errorf("--dry's folder line does not name the three folders\n%s", out)
	}
	files := strings.Fields(lines[slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "  scp ") })])
	if len(files) < 12 || files[len(files)-4] != "TMPTREE/build/seat/"+devLaunchDeploySeatExe ||
		files[len(files)-3] != "TMPTREE/build/intake/"+devLaunchDeployIntakeExe || files[len(files)-2] != "TMPTREE/MANIFEST" {
		t.Errorf("the scp line does not end with the seat, the intake and the manifest: %q", files)
	}
	devLaunchDeployNothingRan(f, "--dry")

	// Through the stubs: go-tool.sh is called once for the seat, with the
	// release recipe's arguments, CGO_ENABLED=0 and no tag.
	g := devLaunchDeployNewFix(t)
	devLaunchDeployPreflightOK(g)
	devLaunchDeployCtlFile(g, "install.out", devLaunchDeployInstallReply(g, "pin waiver written"))
	if out, rc := devLaunchDeployRunKit(g, "--run", "scratch"); rc != 0 {
		t.Fatalf("--run: exit %d\n%s", rc, out)
	}
	var tool []string
	for _, c := range devLaunchDeployCalls(g) {
		if strings.HasPrefix(c, "go-tool ") {
			tool = append(tool, c)
		}
	}
	env := strings.Split(strings.TrimRight(string(devLaunchDeployRead(t, filepath.Join(g.ctl, "go-tool.env"))), "\n"), "\n")
	if len(env) != len(tool) {
		t.Fatalf("go-tool ran %d times and recorded %d environments", len(tool), len(env))
	}
	seen := 0
	for i, c := range tool {
		if !strings.Contains(c, "./cmd/"+devLaunchDeploySeatExe) {
			continue
		}
		seen++
		if c != "go-tool build -trimpath -o build/seat/"+devLaunchDeploySeatExe+" ./cmd/"+devLaunchDeploySeatExe {
			t.Errorf("the seat was built with %q", c)
		}
		if env[i] != "0" {
			t.Errorf("the seat was built with CGO_ENABLED=%s, want 0", env[i])
		}
		if strings.Contains(c, "-tags") {
			t.Errorf("the seat was built with a tag: %s", c)
		}
	}
	if seen != 1 {
		t.Errorf("go-tool built the seat %d times, want once: %q", seen, tool)
	}
}

func devLaunchDeploySeatBuildInfoRefused(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	for _, tags := range []string{
		"build\t-tags=" + devLaunchTag + "\nbuild\tCGO_ENABLED=0\nbuild\t-trimpath=true\n",
		"build\t-trimpath=true\n",
		"build\tCGO_ENABLED=1\nbuild\t-trimpath=true\n",
		"build\tCGO_ENABLED=0\nbuild\tCGO_ENABLED=1\nbuild\t-trimpath=true\n",
		"build\tCGO_ENABLED=0\n",
	} {
		devLaunchDeployBadBuild(t, devLaunchDeploySeatExe, tags)
	}
	if a, b := devLaunchDeployFuncText(t, devLaunchDeployKit, "judge_build"), devLaunchDeployFuncText(t, devLaunchDeployHelper, "judge_build"); a != b {
		t.Errorf("judge_build differs between deploy.sh and deploy-root.sh:\n%s\n%s", a, b)
	}
}

func devLaunchDeploySeatInstalledAndPinned(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	f := devLaunchDeployNewFix(t)
	devLaunchDeployMakeTree(f)
	old := devLaunchDeployFixtureWaiver(t, "")
	devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), old, 0o640)
	devLaunchDeployCtlFile(f, "out", string(devLaunchDeployRewrite(f, old, 1)))
	out, rc := devLaunchDeployHelperRun(f, "install")
	if rc != 0 || !devLaunchDeployHas(out, "install: ok") {
		t.Fatalf("install: exit %d\n%s", rc, out)
	}
	hashes := devLaunchDeployHashes(f)
	seat := hashes[devLaunchDeploySeatAt]
	p := devLaunchDeployInRoot(f, filepath.Join(f.n.lib, devLaunchDeploySeatExe))
	if info, err := os.Lstat(p); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o755 {
		t.Errorf("the seat: %v %v, want a regular file of mode 0755", info, err)
	}
	if got := devLaunchDeploySha(devLaunchDeployRead(t, p)); got != seat {
		t.Errorf("the seat has the hash %s, want the staged %s", got, seat)
	}
	var installed []string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "installed ") {
			installed = append(installed, l)
		}
	}
	intake := hashes[devLaunchDeployIntakeAt]
	if len(installed) != 12 || installed[devLaunchDeploySeatAt] != "installed "+devLaunchDeploySeatExe+" "+seat ||
		installed[devLaunchDeployIntakeAt] != "installed "+devLaunchDeployIntakeExe+" "+intake {
		t.Errorf("the installed lines are %q, want twelve with the seat's the eleventh and the intake's last", installed)
	}
	// The digests are the twelve-line manifest, the seat's line the eleventh
	// and the intake's last.
	digests := devLaunchDeployRead(t, devLaunchDeployInRoot(f, f.n.digests))
	if !bytes.Equal(digests, devLaunchDeployRead(t, filepath.Join(f.stageDir, "MANIFEST"))) {
		t.Errorf("the digests are not the manifest:\n%s", digests)
	}
	dl := strings.Split(strings.TrimRight(string(digests), "\n"), "\n")
	if len(dl) != 12 || dl[devLaunchDeploySeatAt] != seat+"  "+devLaunchDeploySeatExe || dl[devLaunchDeployIntakeAt] != intake+"  "+devLaunchDeployIntakeExe {
		t.Errorf("the digests are %q, want twelve lines with the seat's the eleventh and the intake's last", dl)
	}
	// The waiver is the old one with the epoch and the eight hashes (the
	// render pair put in), no seat.
	waiver := devLaunchDeployRead(t, devLaunchDeployInRoot(f, f.n.waiver))
	if !bytes.Equal(waiver, devLaunchDeployRewrite(f, old, 1)) {
		t.Errorf("the waiver is not the old one with only the epoch and the eight hashes changed:\n%s", waiver)
	}
	if bytes.Contains(waiver, []byte(seat)) {
		t.Error("the seat's hash is in the waiver")
	}
	argv := strings.Split(strings.TrimRight(string(devLaunchDeployRead(t, filepath.Join(f.ctl, "argv"))), "\n"), "\n")
	if len(argv) != 18 || slices.Contains(argv, seat) {
		t.Errorf("set-builds got %q, want the eight hashes and not the seat's", argv)
	}
	// Statically: no set-builds line of the helper names the seat.
	_, _, other := devLaunchDeploySplit(t, devLaunchDeployHelper)
	for i, line := range other {
		if regexp.MustCompile(`activation\s+set-builds`).MatchString(line) && strings.Contains(line, "SEAT") {
			t.Errorf("deploy-root.sh:%d runs set-builds with the seat: %s", i, line)
		}
	}
	for _, c := range devLaunchDeployCodeLines(t, devLaunchDeployHelper) {
		if strings.Contains(c, "BUILD_KEYS=") && strings.Contains(c, "SEAT") {
			t.Errorf("the waiver's builds keys name the seat: %s", c)
		}
	}
}

// devLaunchDeployCodeLines is the code lines of a script.
func devLaunchDeployCodeLines(t *testing.T, script string) []string {
	t.Helper()
	var out []string
	for _, l := range strings.Split(string(devLaunchDeployRead(t, filepath.Join(root(t), script))), "\n") {
		if devLaunchDeployCode(l) {
			out = append(out, l)
		}
	}
	return out
}

func devLaunchDeploySeatUnitRestartOnlyIfActive(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	f := devLaunchDeployNewFix(t)
	devLaunchDeployMakeTree(f)
	for _, launcher := range []struct{ state, startline string }{
		{f.n.launcherUnit + " not-found inactive\n", "startline " + f.n.launcherUnit + " not-restarted"},
		{f.n.launcherUnit + " loaded active\n", "startline " + f.n.launcherUnit + " ok"},
	} {
		for _, c := range []struct{ name, units, want string }{
			{"loaded active", devLaunchDeploySeatUnit + " loaded active\n", "unit " + devLaunchDeploySeatUnit + " active active would-restart"},
			{"loaded inactive", devLaunchDeploySeatUnit + " loaded inactive\n", "unit " + devLaunchDeploySeatUnit + " inactive inactive not-active"},
			{"absent", "", "unit " + devLaunchDeploySeatUnit + " inactive inactive not-installed"},
		} {
			devLaunchDeployCtlFile(f, "units", f.n.homeUnit+" loaded inactive\n"+launcher.state+f.n.daemonUnit+" loaded active\n"+c.units)
			out, rc := devLaunchDeployHelperRun(f, "install")
			if rc != 0 || !devLaunchDeployHas(out, c.want) {
				t.Errorf("the seat's unit %s: exit %d, want the line %q\n%s", c.name, rc, c.want, out)
				continue
			}
			var unitLines, startLines []string
			for _, l := range strings.Split(out, "\n") {
				switch {
				case strings.HasPrefix(l, "unit "):
					unitLines = append(unitLines, strings.Fields(l)[1])
				case strings.HasPrefix(l, "startline "):
					startLines = append(startLines, l)
				}
			}
			if !slices.Equal(unitLines, devLaunchDeployUnits(f.n)) {
				t.Errorf("the seat's unit %s: the unit lines are %q, want home, launcher, daemon, seat, render witness, render broker, egress proxy", c.name, unitLines)
			}
			if !slices.Equal(startLines, []string{launcher.startline}) {
				t.Errorf("the seat's unit %s: the start lines are %q, want only %q", c.name, startLines, launcher.startline)
			}
		}
	}
}

func devLaunchDeployOlderStageRefused(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	manifest := func(f *devLaunchDeployFix, names []string) {
		var man strings.Builder
		for _, name := range names {
			man.WriteString(devLaunchDeploySha(f.exeBody[name]) + "  " + name + "\n")
		}
		devLaunchDeployWrite(t, filepath.Join(f.stageDir, "MANIFEST"), []byte(man.String()), 0o644)
	}
	for _, c := range []struct {
		name  string
		setup func(f *devLaunchDeployFix)
		want  string
	}{
		{"seven executables and a seven-line manifest", func(f *devLaunchDeployFix) {
			for _, name := range f.n.exes[7:] {
				if err := os.Remove(filepath.Join(f.stageDir, name)); err != nil {
					t.Fatal(err)
				}
			}
			manifest(f, f.n.exes[:7])
		}, "refused: stage"},
		{"the eleven of the stage before the intake and an eleven-line manifest", func(f *devLaunchDeployFix) {
			if err := os.Remove(filepath.Join(f.stageDir, devLaunchDeployIntakeExe)); err != nil {
				t.Fatal(err)
			}
			manifest(f, f.n.exes[:devLaunchDeployIntakeAt])
		}, "refused: stage"},
		{"eleven executables without the witness and an eleven-line manifest", func(f *devLaunchDeployFix) {
			if err := os.Remove(filepath.Join(f.stageDir, f.n.exes[devLaunchDeployWitnessAt])); err != nil {
				t.Fatal(err)
			}
			manifest(f, slices.Concat(f.n.exes[:devLaunchDeployWitnessAt], f.n.exes[devLaunchDeployWitnessAt+1:]))
		}, "refused: stage"},
		{"ten executables without the render pair and a ten-line manifest", func(f *devLaunchDeployFix) {
			for _, i := range []int{devLaunchDeployRenderAt, devLaunchDeployRenderWitnessAt} {
				if err := os.Remove(filepath.Join(f.stageDir, f.n.exes[i])); err != nil {
					t.Fatal(err)
				}
			}
			manifest(f, slices.Concat(f.n.exes[:devLaunchDeployRenderAt], f.n.exes[devLaunchDeploySeatAt:]))
		}, "refused: stage"},
		{"twelve executables and an eleven-line manifest without the intake", func(f *devLaunchDeployFix) {
			manifest(f, f.n.exes[:devLaunchDeployIntakeAt])
		}, "refused: manifest"},
		{"twelve executables and an eleven-line manifest without the witness", func(f *devLaunchDeployFix) {
			manifest(f, slices.Concat(f.n.exes[:devLaunchDeployWitnessAt], f.n.exes[devLaunchDeployWitnessAt+1:]))
		}, "refused: manifest"},
		{"twelve executables and a ten-line manifest without the render pair", func(f *devLaunchDeployFix) {
			manifest(f, slices.Concat(f.n.exes[:devLaunchDeployRenderAt], f.n.exes[devLaunchDeploySeatAt:]))
		}, "refused: manifest"},
		{"twelve executables and a seven-line manifest", func(f *devLaunchDeployFix) {
			manifest(f, f.n.exes[:7])
		}, "refused: manifest"},
	} {
		f := devLaunchDeployNewFix(t)
		devLaunchDeployMakeTree(f)
		old := devLaunchDeployFixtureWaiver(t, "")
		devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), old, 0o640)
		devLaunchDeployCtlFile(f, "out", string(devLaunchDeployRewrite(f, old, 1)))
		c.setup(f)
		before := devLaunchDeploySnapshot(t, f.rootDir)
		out, rc := devLaunchDeployHelperRun(f, "install")
		if rc != 2 || !strings.Contains(out, "\n"+c.want) {
			t.Errorf("%s: exit %d, want 2 and %q\n%s", c.name, rc, c.want, out)
		}
		if d := devLaunchDeployDiff(before, devLaunchDeploySnapshot(t, f.rootDir)); len(d) != 0 {
			t.Errorf("%s: the tree changed: %v", c.name, d)
		}
		if _, err := os.Stat(filepath.Join(f.ctl, "argv")); err == nil {
			t.Errorf("%s: the daemon ran", c.name)
		}
	}

	// A new deploy.sh meets an old helper: refused before any build.
	f := devLaunchDeployNewFix(t)
	devLaunchDeployCtlFile(f, "preflight.out", "helper-sha256 "+strings.Repeat("1", 64)+"\ncheck: ok\n")
	devLaunchDeployCtlFile(f, "preflight.rc", "0")
	out, rc := devLaunchDeployRunKit(f, "--run", "scratch")
	if rc != 2 || !strings.Contains(out, "refused: helper-mismatch") {
		t.Errorf("an old helper: exit %d\n%s", rc, out)
	}
	for _, s := range []string{"git", "make", "scp"} {
		if devLaunchDeployRan(f, s) {
			t.Errorf("an old helper: %s ran", s)
		}
	}

	// An install reply of an older helper is a smoke failure, exit 1.
	for _, c := range []struct {
		name   string
		remove func(f *devLaunchDeployFix) []string
	}{
		{"eleven installed lines and six unit lines", func(f *devLaunchDeployFix) []string {
			return []string{"installed " + devLaunchDeploySeatExe + " " + devLaunchDeployHashes(f)[devLaunchDeploySeatAt] + "\n", "unit " + devLaunchDeploySeatUnit + " active active restarted\n"}
		}},
		{"eleven installed lines, as before the intake", func(f *devLaunchDeployFix) []string {
			return []string{"installed " + devLaunchDeployIntakeExe + " " + devLaunchDeployHashes(f)[devLaunchDeployIntakeAt] + "\n"}
		}},
		{"eleven installed lines, the seat's missing", func(f *devLaunchDeployFix) []string {
			return []string{"installed " + devLaunchDeploySeatExe + " " + devLaunchDeployHashes(f)[devLaunchDeploySeatAt] + "\n"}
		}},
		{"eleven installed lines, the witness's missing", func(f *devLaunchDeployFix) []string {
			at := devLaunchDeployWitnessAt
			return []string{"installed " + f.n.exes[at] + " " + devLaunchDeployHashes(f)[at] + "\n"}
		}},
		{"ten installed lines and four unit lines, without the render pair", func(f *devLaunchDeployFix) []string {
			h := devLaunchDeployHashes(f)
			return []string{"installed " + f.n.exes[devLaunchDeployRenderAt] + " " + h[devLaunchDeployRenderAt] + "\n",
				"installed " + f.n.exes[devLaunchDeployRenderWitnessAt] + " " + h[devLaunchDeployRenderWitnessAt] + "\n",
				"unit " + f.n.renderWitnessUnit + " active active restarted\n", "unit " + f.n.renderUnit + " inactive inactive not-active\n",
				"unit " + f.n.renderEgressUnit + " active active restarted\n"}
		}},
		{"twelve installed lines and six unit lines, without the egress service", func(f *devLaunchDeployFix) []string {
			return []string{"unit " + f.n.renderEgressUnit + " active active restarted\n"}
		}},
		{"no unit line of the seat", func(f *devLaunchDeployFix) []string {
			return []string{"unit " + devLaunchDeploySeatUnit + " active active restarted\n"}
		}},
	} {
		g := devLaunchDeployNewFix(t)
		devLaunchDeployPreflightOK(g)
		reply := devLaunchDeployInstallReply(g, "pin waiver written")
		for _, l := range c.remove(g) {
			if !strings.Contains(reply, l) {
				t.Fatalf("the reply has no line %q", l)
			}
			reply = strings.Replace(reply, l, "", 1)
		}
		devLaunchDeployCtlFile(g, "install.out", reply)
		out, rc := devLaunchDeployRunKit(g, "--run", "scratch")
		if rc != 1 || !strings.Contains(out, "\nsmoke: ") {
			t.Errorf("%s: exit %d, want 1 and smoke:\n%s", c.name, rc, out)
		}
	}
}

// Without a key-add marker even the help probe must leave the seat alone.
func devLaunchDeploySeatNeverRun(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	f := devLaunchDeployNewFix(t)
	devLaunchDeployMakeTree(f)
	devLaunchDeployPreflightOK(f)
	devLaunchDeployCtlFile(f, "install.out", devLaunchDeployInstallReply(f, "pin waiver written"))
	if out, rc := devLaunchDeployRunKit(f, "--run", "scratch"); rc != 0 {
		t.Fatalf("--run: exit %d\n%s", rc, out)
	}
	old := devLaunchDeployFixtureWaiver(t, "")
	devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), old, 0o640)
	devLaunchDeployCtlFile(f, "out", string(devLaunchDeployRewrite(f, old, 1)))
	if out, rc := devLaunchDeployHelperRun(f, "install"); rc != 0 {
		t.Fatalf("install: exit %d\n%s", rc, out)
	}
	// The fixture seat leaves a mark in its $HOME, the scripts' working folder,
	// if anything ever runs it; the control folder is where a stub would.
	// SelfTestComputesOnly looks for the mark after the helper's --self-test,
	// which makes its own trees and seats and reads nothing prepared here.
	for _, dir := range []string{f.cwd, f.ctl} {
		if _, err := os.Stat(filepath.Join(dir, "seat-ran")); err == nil {
			t.Errorf("the seat was executed (a mark in %s)", dir)
		}
	}
	if p := devLaunchDeployInRoot(f, filepath.Join(f.n.lib, devLaunchDeploySeatExe)); devLaunchDeploySha(devLaunchDeployRead(t, p)) != devLaunchDeployHashes(f)[devLaunchDeploySeatAt] {
		t.Error("the installed seat is not the staged sample")
	}

	// Statically: no command word of a line that names the seat's executable
	// is an expansion. The marked seat's probe takes the verified copy by
	// position, never the staged or built file by name.
	caseArm := regexp.MustCompile(`^\s*"?\$\{?[A-Z_]+\}?"?\)\s*`)
	seen := 0
	for _, s := range []string{devLaunchDeployKit, devLaunchDeployHelper} {
		for i, line := range strings.Split(string(devLaunchDeployRead(t, filepath.Join(root(t), s))), "\n") {
			if !devLaunchDeployCode(line) || !strings.Contains(line, "K_SEAT_EXE") || strings.HasPrefix(line, "K_SEAT_EXE=") {
				continue
			}
			seen++
			if devLaunchDeployRunsExpansion(caseArm.ReplaceAllString(line, "")) {
				t.Errorf("%s:%d may run the seat: %s", s, i+1, line)
			}
		}
	}
	if seen < 3 {
		t.Errorf("only %d code lines name K_SEAT_EXE; the check reads nothing", seen)
	}
	build := regexp.MustCompile(`\(cd "\$TMPTREE" && CGO_ENABLED=0 sh scripts/go-tool\.sh build -trimpath -o "\$\(place "\$K_SEAT_EXE"\)" "\./cmd/\$K_SEAT_EXE"\) >&2 \|\| refuse build 'the seat did not build'`)
	if !build.MatchString(string(devLaunchDeployRead(t, filepath.Join(root(t), devLaunchDeployKit)))) {
		t.Error("deploy.sh's seat build line is not the release recipe's, run by sh")
	}
	// The kit configures nothing of the seat, and starts no unit.
	for _, s := range []string{devLaunchDeployKit, devLaunchDeployHelper} {
		for _, l := range devLaunchDeployCodeLines(t, s) {
			if regexp.MustCompile(`--decision-guard|--origin|--gate|seat-pins|useradd|groupadd|systemctl\s+(start|enable|restart|daemon-reload)`).MatchString(l) {
				t.Errorf("%s configures or starts something of the seat: %s", s, l)
			}
		}
	}
}

// --- the units' states -----------------------------------------------------------------

// devLaunchDeployUnitList are the four units in the order of the restarts.
func devLaunchDeployUnitList(f *devLaunchDeployFix) []string {
	return []string{f.n.homeUnit, f.n.launcherUnit, f.n.daemonUnit, devLaunchDeploySeatUnit}
}

// devLaunchDeployUnitsWith is a units file for the four units: the line the
// helper's self-test reads for unit (none when state is empty), and loaded
// active for the others.
func devLaunchDeployUnitsWith(f *devLaunchDeployFix, unit, state string) string {
	var b strings.Builder
	for _, u := range devLaunchDeployUnitList(f) {
		switch {
		case u != unit:
			b.WriteString(u + " loaded active\n")
		case state != "":
			b.WriteString(u + " " + state + "\n")
		}
	}
	return b.String()
}

// devLaunchDeployUnitResult is one install of the helper over a sample tree.
type devLaunchDeployUnitResult struct {
	f         *devLaunchDeployFix
	out       string
	rc        int
	rootDiff  []string
	stageDiff []string
}

// devLaunchDeployUnitInstall runs the helper's install over a sample tree with
// an old waiver and set-builds' output ready, and the units file the callback
// gives, and reports what changed in the tree and in the stage.
func devLaunchDeployUnitInstall(t *testing.T, units func(f *devLaunchDeployFix) string) devLaunchDeployUnitResult {
	t.Helper()
	f := devLaunchDeployNewFix(t)
	devLaunchDeployMakeTree(f)
	old := devLaunchDeployFixtureWaiver(t, "")
	devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), old, 0o640)
	want := devLaunchDeployRewrite(f, old, 1)
	devLaunchDeployCtlFile(f, "out", string(want))
	devLaunchDeployCtlFile(f, "units", units(f))
	rootBefore, stageBefore := devLaunchDeploySnapshot(t, f.rootDir), devLaunchDeploySnapshot(t, f.stageDir)
	out, rc := devLaunchDeployHelperRun(f, "install")
	return devLaunchDeployUnitResult{f: f, out: out, rc: rc,
		rootDiff:  devLaunchDeployDiff(rootBefore, devLaunchDeploySnapshot(t, f.rootDir)),
		stageDiff: devLaunchDeployDiff(stageBefore, devLaunchDeploySnapshot(t, f.stageDir))}
}

// devLaunchDeployUnitRefused checks a refusal before any rename: exit 2, the
// line, no installed or unit line, the tree and the stage as they were.
func devLaunchDeployUnitRefused(t *testing.T, name string, r devLaunchDeployUnitResult, want string) {
	t.Helper()
	if r.rc != 2 || !devLaunchDeployHas(r.out, want) {
		t.Errorf("%s: exit %d, want 2 and the line %q\n%s", name, r.rc, want, r.out)
	}
	for _, l := range strings.Split(r.out, "\n") {
		if strings.HasPrefix(l, "installed ") || strings.HasPrefix(l, "unit ") || l == "install: ok" {
			t.Errorf("%s: the output holds %q after a refusal", name, l)
		}
	}
	if len(r.rootDiff) != 0 {
		t.Errorf("%s: the sample root changed: %v", name, r.rootDiff)
	}
	if len(r.stageDiff) != 0 {
		t.Errorf("%s: the stage changed: %v", name, r.stageDiff)
	}
}

func devLaunchDeployUnitStateQueryFailedRefused(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	for i := 0; i < 4; i++ {
		var unit string
		r := devLaunchDeployUnitInstall(t, func(f *devLaunchDeployFix) string {
			unit = devLaunchDeployUnitList(f)[i]
			return devLaunchDeployUnitsWith(f, unit, "query-failed")
		})
		devLaunchDeployUnitRefused(t, unit+" query-failed", r, "refused: unit-state "+unit+" the state query failed")
	}
	// A units file that cannot be read is a failed query for every unit: the
	// first of the order refuses.
	f := devLaunchDeployNewFix(t)
	devLaunchDeployMakeTree(f)
	old := devLaunchDeployFixtureWaiver(t, "")
	devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), old, 0o640)
	devLaunchDeployCtlFile(f, "out", string(devLaunchDeployRewrite(f, old, 1)))
	f.unitsFile = filepath.Join(f.ctl, "no-such-units")
	before := devLaunchDeploySnapshot(t, f.rootDir)
	out, rc := devLaunchDeployHelperRun(f, "install")
	r := devLaunchDeployUnitResult{f: f, out: out, rc: rc, rootDiff: devLaunchDeployDiff(before, devLaunchDeploySnapshot(t, f.rootDir))}
	devLaunchDeployUnitRefused(t, "a units file that does not exist", r, "refused: unit-state "+f.n.homeUnit+" the state query failed")

	// Statically: the one query line has no fallback, and the real query and
	// the simulated one reach the same unit_parse.
	var shows []string
	for _, l := range devLaunchDeployCodeLines(t, devLaunchDeployHelper) {
		if strings.Contains(l, "systemctl show") {
			shows = append(shows, l)
		}
		if strings.Contains(l, "|| _o=") {
			t.Errorf("the helper still has a fallback state: %s", l)
		}
	}
	if len(shows) != 1 || strings.Contains(shows[0], "||") || !strings.Contains(shows[0], "systemctl show -p LoadState -p ActiveState") {
		t.Errorf("the helper's systemctl show code lines are %q, want exactly one, with no ||", shows)
	}
	state := devLaunchDeployFuncText(t, devLaunchDeployHelper, "unit_state")
	show, sim, parse := strings.Index(state, "systemctl show"), strings.Index(state, "unit_sim"), strings.Index(state, `unit_parse "`)
	if show < 0 || sim < 0 || parse < 0 || parse < show || parse < sim {
		t.Errorf("unit_state does not hand the output of both the real query and the simulated one to unit_parse:\n%s", state)
	}
	for _, l := range strings.Split(state, "\n") {
		if devLaunchDeployCode(l) && strings.Contains(l, "||") {
			t.Errorf("unit_state has a fallback: %s", l)
		}
	}
}

func devLaunchDeployUnitStateIncompleteRefused(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	for _, state := range []string{"query-partial", "query-twice", "loaded running", "Loaded active", "bogus active", "loaded active extra"} {
		r := devLaunchDeployUnitInstall(t, func(f *devLaunchDeployFix) string {
			return devLaunchDeployUnitsWith(f, devLaunchDeploySeatUnit, state)
		})
		want := "refused: unit-state " + devLaunchDeploySeatUnit + " the state query was incomplete"
		if state == "loaded active extra" {
			// Four fields: no state line at all, so the query failed.
			want = "refused: unit-state " + devLaunchDeploySeatUnit + " the state query failed"
		}
		devLaunchDeployUnitRefused(t, "the seat "+state, r, want)
	}
}

func devLaunchDeployUnitStateChangingRefused(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	for _, c := range []struct{ unit, state string }{
		{devLaunchDeploySeatUnit, "loaded activating"}, {devLaunchDeploySeatUnit, "loaded deactivating"},
		{devLaunchDeploySeatUnit, "loaded reloading"}, {devLaunchDeploySeatUnit, "loaded refreshing"},
		{devLaunchDeploySeatUnit, "loaded maintenance"}, {devLaunchDeploySeatUnit, "masked active"},
		{devLaunchDeploySeatUnit, "not-found active"}, {"daemon", "loaded activating"}, {"home", "loaded deactivating"},
	} {
		var unit string
		r := devLaunchDeployUnitInstall(t, func(f *devLaunchDeployFix) string {
			unit = map[string]string{"daemon": f.n.daemonUnit, "home": f.n.homeUnit}[c.unit]
			if unit == "" {
				unit = c.unit
			}
			return devLaunchDeployUnitsWith(f, unit, c.state)
		})
		devLaunchDeployUnitRefused(t, unit+" "+c.state, r, "refused: unit-state "+unit+" is "+c.state+"; deploy again when it has settled")
	}
}

func devLaunchDeployUnitStateMissingIsNotInstalled(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	seat := devLaunchDeploySeatUnit
	for _, c := range []struct{ state, want string }{
		{"", "unit " + seat + " inactive inactive not-installed"},
		{"not-found inactive", "unit " + seat + " inactive inactive not-installed"},
		{"not-found failed", "unit " + seat + " failed failed not-installed"},
		{"loaded failed", "unit " + seat + " failed failed not-active"},
		{"masked inactive", "unit " + seat + " inactive inactive not-active"},
	} {
		r := devLaunchDeployUnitInstall(t, func(f *devLaunchDeployFix) string {
			return devLaunchDeployUnitsWith(f, seat, c.state)
		})
		if r.rc != 0 || !devLaunchDeployHas(r.out, c.want) || !devLaunchDeployHas(r.out, "install: ok") {
			t.Errorf("the seat %q: exit %d, want 0, %q and install: ok\n%s", c.state, r.rc, c.want, r.out)
		}
	}
}

func devLaunchDeployUnitStateAfterRenameFailed(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	seat := devLaunchDeploySeatUnit
	r := devLaunchDeployUnitInstall(t, func(f *devLaunchDeployFix) string {
		return devLaunchDeployUnitsWith(f, seat, "query-failed-after")
	})
	f := r.f
	want := "failed: unit-state " + seat + " the state query failed after the restarts"
	lines := strings.Split(strings.TrimRight(r.out, "\n"), "\n")
	if r.rc != 1 || lines[len(lines)-1] != want || devLaunchDeployHas(r.out, "install: ok") {
		t.Errorf("exit %d, want 1 and the last line %q, no install: ok\n%s", r.rc, want, r.out)
	}
	installed := 0
	for _, l := range lines {
		if strings.HasPrefix(l, "installed ") {
			installed++
		}
	}
	if installed != len(f.n.exes) {
		t.Errorf("%d installed lines, want %d\n%s", installed, len(f.n.exes), r.out)
	}
	for i, name := range f.n.exes {
		got := devLaunchDeployRead(t, devLaunchDeployInRoot(f, filepath.Join(f.n.lib, name)))
		if devLaunchDeploySha(got) != devLaunchDeployHashes(f)[i] {
			t.Errorf("%s is not in place", name)
		}
	}
	// deploy.sh meets that reply with the helper's exit 1: a smoke failure.
	devLaunchDeployPreflightOK(f)
	devLaunchDeployCtlFile(f, "install.out", r.out)
	devLaunchDeployCtlFile(f, "install.rc", "1")
	out, rc := devLaunchDeployRunKit(f, "--run", "scratch")
	if rc != 1 || !strings.Contains(out, "\nsmoke: ") {
		t.Errorf("deploy.sh with that reply: exit %d, want 1 and smoke:\n%s", rc, out)
	}
}

// devLaunchDeployUnitStartedDuringInstallFails: a unit that was not running
// before the install and is running, starting, reloading or stopping after
// it may run the old executable (the helper read its state before the
// renames): a smoke failure. One that is inactive or failed after is judged
// as before.
func devLaunchDeployUnitStartedDuringInstallFails(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	seatLine := "unit " + devLaunchDeploySeatUnit + " active active restarted"
	run := func(line string) (string, int) {
		f := devLaunchDeployNewFix(t)
		devLaunchDeployPreflightOK(f)
		reply := devLaunchDeployInstallReply(f, "pin waiver written")
		if !strings.Contains(reply, seatLine+"\n") {
			t.Fatalf("the good reply has no line %q", seatLine)
		}
		devLaunchDeployCtlFile(f, "install.out", strings.Replace(reply, seatLine, "unit "+devLaunchDeploySeatUnit+" "+line, 1))
		return devLaunchDeployRunKit(f, "--run", "scratch")
	}
	for _, line := range []string{
		"inactive active not-active",
		"failed active not-active",
		"inactive activating not-installed",
		"inactive reloading not-active",
		"failed deactivating not-active",
	} {
		out, rc := run(line)
		if rc != 1 || !strings.Contains(out, "\nsmoke: ") || !strings.Contains(out, "may run the old executable") {
			t.Errorf("%q: exit %d, want 1 and smoke: it may run the old executable\n%s", line, rc, out)
		}
	}
	for _, line := range []string{
		"inactive failed not-active",
		"failed inactive not-active",
		"inactive inactive not-installed",
	} {
		if out, rc := run(line); rc != 0 {
			t.Errorf("%q: exit %d, want 0\n%s", line, rc, out)
		}
	}
	// The kit's own self-test names the case.
	f := devLaunchDeployNewFix(t)
	out, rc := devLaunchDeployRunKit(f, "--self-test")
	if rc != 0 || !strings.Contains(out, "ok: a unit that started during the install\n") {
		t.Errorf("deploy.sh --self-test: exit %d, without the case of a unit that started during the install\n%s", rc, out)
	}
}

// devLaunchDeployEgressUnitInOrder: the egress proxy's service is the last
// unit of both scripts, its socket unit is in neither, and an install would
// restart it when it runs.
func devLaunchDeployEgressUnitInOrder(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	f := devLaunchDeployNewFix(t)
	d := f.n.fields
	want := []string{d["HomeUnit"], d["LauncherUnit"], d["DaemonUnit"], devLaunchDeploySeatUnit, d["RenderWitnessUnit"], d["RenderUnit"], d["RenderEgressUnit"]}
	socket := d["RenderEgressSocketUnit"]
	if socket == "" {
		t.Fatal("hostlayout's dev column has no RenderEgressSocketUnit")
	}
	order := regexp.MustCompile(`(?m)^UNITS_ORDER="([^"\n]*)"$`)
	for _, s := range []string{devLaunchDeployKit, devLaunchDeployHelper} {
		block, _, _ := devLaunchDeploySplit(t, s)
		values := map[string]string{}
		for _, l := range block {
			if m := devLaunchDeployBlockLine.FindStringSubmatch(l); m != nil {
				values[m[1]] = m[2]
			}
		}
		src := string(devLaunchDeployRead(t, filepath.Join(root(t), s)))
		m := order.FindAllStringSubmatch(src, -1)
		if len(m) != 1 {
			t.Fatalf("%s has %d UNITS_ORDER lines, want 1", s, len(m))
		}
		got := strings.Fields(os.Expand(m[0][1], func(v string) string { return values[v] }))
		if !slices.Equal(got, want) {
			t.Errorf("%s: UNITS_ORDER is %q, want %q", s, got, want)
		}
		if strings.Contains(src, socket) {
			t.Errorf("%s names the egress proxy's socket unit %s", s, socket)
		}
	}

	// Only the egress proxy runs, under a live waiver.
	devLaunchDeployMakeTree(f)
	devLaunchDeployPin(f, true)
	old := devLaunchDeployFixtureWaiver(t, "")
	devLaunchDeployClock(f, "2026-01-08T00:00:00Z")
	devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), old, 0o640)
	devLaunchDeployCtlFile(f, "out", string(devLaunchDeployRewrite(f, old, 1)))
	devLaunchDeployCtlFile(f, "units", f.n.renderEgressUnit+" loaded active\n")
	out, rc := devLaunchDeployHelperRun(f, "install")
	last := ""
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "unit ") {
			last = l
		}
	}
	if line := "unit " + f.n.renderEgressUnit + " active active would-restart"; rc != 0 || last != line {
		t.Errorf("a running egress proxy: exit %d, the last unit line is %q, want %q\n%s", rc, last, line, out)
	}
}

// devLaunchDeployEgressUnitStoppedStaysStopped: the helper restarts no stopped
// egress proxy service, and deploy.sh judges its line like any other unit's.
func devLaunchDeployEgressUnitStoppedStaysStopped(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	h := devLaunchDeployNewFix(t)
	devLaunchDeployMakeTree(h)
	unit := "unit " + h.n.renderEgressUnit + " "
	devLaunchDeployCtlFile(h, "units", h.n.daemonUnit+" loaded active\n"+h.n.renderEgressUnit+" loaded inactive\n")
	out, rc := devLaunchDeployHelperRun(h, "install")
	if rc != 0 || !devLaunchDeployHas(out, unit+"inactive inactive not-active") || !devLaunchDeployHas(out, "install: ok") {
		t.Errorf("a stopped egress proxy: exit %d\n%s", rc, out)
	}

	good := unit + "active active restarted\n"
	for _, c := range []struct {
		line  string
		rc    int
		smoke string
	}{
		{"inactive inactive not-active", 0, ""},
		{"failed failed not-active", 0, ""},
		{"inactive active not-active", 1, "may run the old executable"},
		// A rollback to a build that has no egress proxy, over a running one.
		{"active failed restarted", 1, "was active and is failed"},
	} {
		f := devLaunchDeployNewFix(t)
		devLaunchDeployPreflightOK(f)
		reply := devLaunchDeployInstallReply(f, "pin waiver written")
		if strings.Count(reply, good) != 1 {
			t.Fatalf("the good reply has not one line %q", good)
		}
		devLaunchDeployCtlFile(f, "install.out", strings.Replace(reply, good, unit+c.line+"\n", 1))
		out, rc := devLaunchDeployRunKit(f, "--run", "scratch")
		if rc != c.rc || strings.Contains(out, "\nsmoke: ") != (c.rc == 1) || !strings.Contains(out, c.smoke) {
			t.Errorf("%q: exit %d, want %d and %q\n%s", c.line, rc, c.rc, c.smoke, out)
		}
	}
}

// devLaunchDeployEgressUnitNeedsLiveWaiver: a running egress proxy service
// needs a live waiver in check and in install, like a render service, and one
// that has not settled refuses at check.
func devLaunchDeployEgressUnitNeedsLiveWaiver(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	f := devLaunchDeployNewFix(t)
	devLaunchDeployMakeTree(f)
	devLaunchDeployClock(f, "2026-01-09T03:04:05Z") // the fixture waiver's not_after
	devLaunchDeployCtlFile(f, "units", f.n.renderEgressUnit+" loaded active\n")
	for _, mode := range []string{"check", "install"} {
		devLaunchDeployExpectRefusal(f, mode, "refused: waiver-stale waiver absent")
	}
	devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), devLaunchDeployFixtureWaiver(t, ""), 0o640)
	for _, mode := range []string{"check", "install"} {
		devLaunchDeployExpectRefusal(f, mode, "refused: waiver-stale not_after reached")
	}
	devLaunchDeployCtlFile(f, "units", f.n.renderEgressUnit+" loaded activating\n")
	devLaunchDeployExpectRefusal(f, "check", "refused: unit-state "+f.n.renderEgressUnit+" is loaded activating; deploy again when it has settled")
}

func devLaunchDeployUnitActionFollowsState(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	seatLine := "unit " + devLaunchDeploySeatUnit + " active active restarted"
	for _, line := range []string{
		"unit " + devLaunchDeploySeatUnit + " inactive inactive restarted",
		"unit " + devLaunchDeploySeatUnit + " active active not-active",
		"unit " + devLaunchDeploySeatUnit + " active active not-installed",
		"unit " + devLaunchDeploySeatUnit + " active active would-restart",
		"unit " + devLaunchDeploySeatUnit + " activating active restarted",
		"unit " + devLaunchDeploySeatUnit + " failed failed restarted",
		"unit " + devLaunchDeploySeatUnit + " inactive inactive would-restart",
	} {
		f := devLaunchDeployNewFix(t)
		devLaunchDeployPreflightOK(f)
		reply := devLaunchDeployInstallReply(f, "pin waiver written")
		if !strings.Contains(reply, seatLine+"\n") {
			t.Fatalf("the good reply has no line %q", seatLine)
		}
		devLaunchDeployCtlFile(f, "install.out", strings.Replace(reply, seatLine, line, 1))
		out, rc := devLaunchDeployRunKit(f, "--run", "scratch")
		if rc != 1 || !strings.Contains(out, "\nsmoke: ") || !strings.Contains(out, "does not follow from its state") {
			t.Errorf("%q: exit %d, want 1 and smoke: the action of the unit does not follow from its state\n%s", line, rc, out)
		}
	}
	// A refusal of the helper about a unit's state is printed as it is, exit 2.
	f := devLaunchDeployNewFix(t)
	devLaunchDeployPreflightOK(f)
	refusal := "refused: unit-state " + devLaunchDeploySeatUnit + " the state query failed"
	devLaunchDeployCtlFile(f, "install.out", "helper-sha256 "+devLaunchDeployHelperSha(f)+"\ncheck: ok\n"+refusal+"\n")
	devLaunchDeployCtlFile(f, "install.rc", "2")
	out, rc := devLaunchDeployRunKit(f, "--run", "scratch")
	if rc != 2 || !devLaunchDeployHas(out, refusal) || strings.Contains(out, "step 9") {
		t.Errorf("a unit-state refusal: exit %d, want 2, the line and no step 9\n%s", rc, out)
	}
	// And the good reply passes.
	g := devLaunchDeployNewFix(t)
	devLaunchDeployPreflightOK(g)
	devLaunchDeployCtlFile(g, "install.out", devLaunchDeployInstallReply(g, "pin waiver written"))
	if out, rc := devLaunchDeployRunKit(g, "--run", "scratch"); rc != 0 {
		t.Errorf("the good reply: exit %d\n%s", rc, out)
	}
}

// --- the lead guard ----------------------------------------------------------------

// devLaunchDeployLeadsEnd is the line the lead guard's listing ends with, and
// that only a listing that succeeded prints.
const devLaunchDeployLeadsEnd = "leads: listed"

// devLaunchDeployLeadsCmd is the lead guard's remote command: one read-only
// listing of every loaded unit of the dev unit prefix, then the end line.
func devLaunchDeployLeadsCmd(n devLaunchDeployNames) string {
	return `systemctl list-units --all --plain --no-legend "` + n.fields["UnitPrefix"] + `*" && echo ` + devLaunchDeployLeadsEnd
}

// devLaunchDeployLeadUnits are two managed unit names of one launch, as the
// launcher derives them.
func devLaunchDeployLeadUnits(n devLaunchDeployNames) (holder, workload string) {
	const digest = "0123456789abcdef0123456789abcdef"
	return n.fields["UnitPrefix"] + digest + "-holder.service", n.fields["UnitPrefix"] + digest + "-workload.service"
}

// devLaunchDeploySSHCmds are the remote commands of the ssh calls, in order:
// the arguments after -T -o BatchMode=yes HOST, joined by spaces.
func devLaunchDeploySSHCmds(f *devLaunchDeployFix) []string {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.ctl, "ssh.n"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	cnt, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		f.t.Fatal(err)
	}
	var out []string
	for i := 1; i <= cnt; i++ {
		argv := strings.Split(strings.TrimRight(string(devLaunchDeployRead(f.t, filepath.Join(f.ctl, "ssh.argv."+strconv.Itoa(i)))), "\n"), "\n")
		if len(argv) < 5 || !slices.Equal(argv[:3], []string{"-T", "-o", "BatchMode=yes"}) {
			f.t.Fatalf("ssh call %d has the arguments %q", i, argv)
		}
		out = append(out, strings.Join(argv[4:], " "))
	}
	return out
}

// devLaunchDeployLeadsReply sets the stub's reply to the listing.
func devLaunchDeployLeadsReply(f *devLaunchDeployFix, out, rc string) {
	devLaunchDeployCtlFile(f, "leads.out", out)
	devLaunchDeployCtlFile(f, "leads.rc", rc)
}

// The lead guard of deploy.sh: before anything is copied, one listing of the
// loaded managed units on HOST, over the ssh the script uses and without sudo.
// It prints what is loaded, and an answer that cannot be read refuses before any
// copy. Whether leads would end is the helper's judgment. --end-leads takes both
// refusals away: the script's by itself, the helper's by the stage file.
func TestDevLaunchDeployLeadGuard(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	n := devLaunchDeployLayout(t)
	holder, workload := devLaunchDeployLeadUnits(n)
	leadsCmd := devLaunchDeployLeadsCmd(n)
	stageCmd := "umask 077 && mkdir -p " + devLaunchDeployStage + " && cd " + devLaunchDeployStage + " && rm -f ./*"
	cleanCmd := "umask 077 && cd " + devLaunchDeployStage + " && rm -f ./*"
	helper := n.lib + "/" + devLaunchDeployHelp
	loaded := holder + " loaded active running holder\n" + workload + " loaded active running workload\n" + devLaunchDeployLeadsEnd + "\n"
	unreadable := []struct{ name, out, rc string }{
		{"ssh failing", "", "255"},
		{"no systemctl", "", "127"},
		{"systemctl failing", "", "1"},
		{"an empty reply", "", "0"},
		{"a listing without the end line", holder + " loaded active running holder\n", "0"},
		{"the end line and a failed status", devLaunchDeployLeadsEnd + "\n", "1"},
		{"text after the end line", devLaunchDeployLeadsEnd + "\nmore\n", "0"},
		{"the end line twice", devLaunchDeployLeadsEnd + "\n" + devLaunchDeployLeadsEnd + "\n", "0"},
		{"another end line", devLaunchDeployLeadsEnd + ".\n", "0"},
		{"an end line with a carriage return", devLaunchDeployLeadsEnd + "\r\n", "0"},
		{"an end line with a trailing space", devLaunchDeployLeadsEnd + " \n", "0"},
	}

	unread := func(rc string) string {
		return "the managed units on scratch could not be listed (ssh exited " + rc + ", or the reply has not the end line), so a lead may be running"
	}
	// staged reports the END-LEADS file that scp got, empty without one.
	staged := func(t *testing.T, f *devLaunchDeployFix) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(f.ctl, "staged", devLaunchDeployEndLeads))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return string(b)
	}

	t.Run("NoUnitDeploys", func(t *testing.T) {
		t.Parallel()
		f := devLaunchDeployNewFix(t)
		devLaunchDeployPreflightOK(f)
		devLaunchDeployCtlFile(f, "install.out", devLaunchDeployInstallReply(f, "pin waiver written"))
		out, rc := devLaunchDeployRunKit(f, "--run", "scratch")
		if rc != 0 || !devLaunchDeployHas(out, "  no managed unit is loaded on scratch") || !strings.Contains(out, "\nstep 9") {
			t.Fatalf("exit %d, want 0, the guard's line and the summary\n%s", rc, out)
		}
		// One listing, the second ssh, exactly the command, with nothing on
		// its standard input and no sudo.
		argv := strings.Split(strings.TrimRight(string(devLaunchDeployRead(t, filepath.Join(f.ctl, "ssh.argv.2"))), "\n"), "\n")
		if want := []string{"-T", "-o", "BatchMode=yes", "scratch", leadsCmd}; !slices.Equal(argv, want) {
			t.Errorf("the listing's ssh got %q, want %q", argv, want)
		}
		if b := devLaunchDeployRead(t, filepath.Join(f.ctl, "ssh.stdin.2")); len(b) != 0 {
			t.Errorf("the listing's ssh read %q on its standard input", b)
		}
		want := []string{"sudo -n " + helper + " check", leadsCmd, stageCmd, "sudo -n " + helper + " install", cleanCmd}
		if got := devLaunchDeploySSHCmds(f); !slices.Equal(got, want) {
			t.Errorf("the ssh commands are %q, want %q", got, want)
		}
		// After the build, before anything is copied.
		calls := devLaunchDeployCalls(f)
		listing, lastBuild, firstScp := -1, -1, -1
		for i, c := range calls {
			switch {
			case strings.HasPrefix(c, "ssh ") && strings.Contains(c, "list-units"):
				listing = i
			case strings.HasPrefix(c, "make ") || strings.HasPrefix(c, "go-tool "):
				lastBuild = i
			case strings.HasPrefix(c, "scp ") && firstScp < 0:
				firstScp = i
			}
		}
		if listing < 0 || lastBuild < 0 || firstScp < 0 || !(lastBuild < listing && listing < firstScp) {
			t.Errorf("the listing is call %d, the build's last %d and the first scp %d: want the listing after the build and before any copy\n%q", listing, lastBuild, firstScp, calls)
		}
	})

	t.Run("LoadedIsPrintedAndLeftToTheHelper", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct{ name, out, names string }{
			{"a holder and a workload", loaded, holder + " " + workload},
			{"a failed unit", holder + " loaded failed failed holder\n" + devLaunchDeployLeadsEnd + "\n", holder},
			{"a name with a control character", n.fields["UnitPrefix"] + "\x1b]0;x\x07 loaded active running\n" + devLaunchDeployLeadsEnd + "\n", "?"},
		} {
			f := devLaunchDeployNewFix(t)
			devLaunchDeployPreflightOK(f)
			devLaunchDeployCtlFile(f, "install.out", devLaunchDeployLeadsInstallReply(f, "1", "keep", "reattached 1 closed 0"))
			devLaunchDeployLeadsReply(f, c.out, "0")
			out, rc := devLaunchDeployRunKit(f, "--run", "scratch")
			line := "  on scratch, " + strconv.Itoa(len(strings.Fields(c.names))) + " loaded managed unit(s): " + c.names + "; the helper refuses when the daemon's restart would end a running lead"
			if rc != 0 || !devLaunchDeployHas(out, line) || !strings.Contains(out, "\nstep 9") {
				t.Errorf("%s: exit %d, want 0, the line %q and the summary\n%s", c.name, rc, line, out)
			}
			if strings.ContainsAny(out, "\x1b\x07") {
				t.Errorf("%s: the output holds a control character of the reply\n%q", c.name, out)
			}
			if got := staged(t, f); got != "" {
				t.Errorf("%s: without --end-leads the stage got END-LEADS %q", c.name, got)
			}
		}
	})

	t.Run("HelperRefusalIsPassedOn", func(t *testing.T) {
		t.Parallel()
		f := devLaunchDeployNewFix(t)
		devLaunchDeployPreflightOK(f)
		devLaunchDeployLeadsReply(f, loaded, "0")
		const refusal = "refused: leads-would-end the daemon's restart would end the running leads: sample"
		devLaunchDeployCtlFile(f, "install.out", "helper-sha256 "+devLaunchDeployHelperSha(f)+"\ncheck: ok\nleads before 1\nleads plan end\nleads holder-build same\nleads closing 0\n"+refusal+"\n")
		devLaunchDeployCtlFile(f, "install.rc", "2")
		out, rc := devLaunchDeployRunKit(f, "--run", "scratch")
		if rc != 2 || !devLaunchDeployHas(out, refusal) || strings.Contains(out, "smoke: ") || strings.Contains(out, "\nstep 9") {
			t.Errorf("exit %d, want 2 and the helper's refusal\n%s", rc, out)
		}
	})

	t.Run("UnreadableRefuses", func(t *testing.T) {
		t.Parallel()
		for _, c := range unreadable {
			f := devLaunchDeployNewFix(t)
			devLaunchDeployPreflightOK(f)
			devLaunchDeployLeadsReply(f, c.out, c.rc)
			out, rc := devLaunchDeployRunKit(f, "--run", "scratch")
			if want := "refused: leads-unknown " + unread(c.rc) + "; give --end-leads to deploy anyway"; rc != 2 || !devLaunchDeployHas(out, want) {
				t.Errorf("%s: exit %d, want 2 and the line %q\n%s", c.name, rc, want, out)
			}
			// No ssh after the listing: no stage, scp, install or clean-up.
			if got, want := devLaunchDeploySSHCmds(f), []string{"sudo -n " + helper + " check", leadsCmd}; !slices.Equal(got, want) {
				t.Errorf("%s: the ssh commands are %q, want %q", c.name, got, want)
			}
			if devLaunchDeployRan(f, "scp") {
				t.Errorf("%s: scp ran", c.name)
			}
			if strings.Contains(out, "step 7") || strings.Contains(out, "step 9") {
				t.Errorf("%s: the deploy went on after the refusal\n%s", c.name, out)
			}
			devLaunchDeployEmptyFolders(f, c.name)
		}
	})

	t.Run("EndLeadsTakesTheRefusalsAway", func(t *testing.T) {
		t.Parallel()
		type sample struct {
			name, out, rc, line string
			args                []string
		}
		cases := []sample{
			{"loaded units", loaded, "0", "  --end-leads: on scratch, 2 loaded managed unit(s): " + holder + " " + workload + "; the helper installs also when the daemon's restart ends the running leads; deploy.sh stops no lead", []string{"--run", "scratch", "--end-leads"}},
			{"no unit", devLaunchDeployLeadsEnd + "\n", "0", "  no managed unit is loaded on scratch", []string{"--end-leads", "--run", "scratch"}},
		}
		for _, c := range unreadable {
			cases = append(cases, sample{c.name, c.out, c.rc, "  --end-leads: " + unread(c.rc) + "; deploy.sh stops no lead", []string{"--run", "scratch", "--end-leads"}})
		}
		for _, c := range cases {
			f := devLaunchDeployNewFix(t)
			devLaunchDeployPreflightOK(f)
			devLaunchDeployCtlFile(f, "install.out", devLaunchDeployLeadsInstallReply(f, "1", "end", "no-line"))
			devLaunchDeployLeadsReply(f, c.out, c.rc)
			out, rc := devLaunchDeployRunKit(f, c.args...)
			if rc != 0 || !devLaunchDeployHas(out, c.line) || strings.Contains(out, "refused: ") || !strings.Contains(out, "\nstep 9") {
				t.Errorf("%s: exit %d, want 0, the line %q and the summary\n%s", c.name, rc, c.line, out)
			}
			// The script asks once and runs nothing more on HOST: no stop of a
			// unit, no second listing. The sudo commands have no argument more.
			want := []string{"sudo -n " + helper + " check", leadsCmd, stageCmd, "sudo -n " + helper + " install", cleanCmd}
			if got := devLaunchDeploySSHCmds(f); !slices.Equal(got, want) {
				t.Errorf("%s: the ssh commands are %q, want %q", c.name, got, want)
			}
			if got := staged(t, f); got != devLaunchDeployEndLeadsText+"\n" {
				t.Errorf("%s: the stage got END-LEADS %q", c.name, got)
			}
			devLaunchDeployEmptyFolders(f, c.name)
		}
	})

	t.Run("Usage", func(t *testing.T) {
		t.Parallel()
		f := devLaunchDeployNewFix(t)
		for _, args := range [][]string{{"--end-leads"}, {"--self-test", "--end-leads"}, {"--end-leads", "--self-test"},
			{"--run", "scratch", "--end-leads", "--end-leads"}, {"--dry", "--end-leads", "--end-leads"}, {"--end-leads", "scratch"}} {
			out, rc := devLaunchDeployRunKit(f, args...)
			if rc != 2 || !strings.Contains(out, "usage:") || !strings.Contains(out, "[--end-leads]") {
				t.Errorf("%q: exit %d, want 2 and the usage with [--end-leads]\n%s", args, rc, out)
			}
		}
		devLaunchDeployNothingRan(f, "--end-leads misused")
	})

	t.Run("Dry", func(t *testing.T) {
		t.Parallel()
		const given = "  --end-leads is given: an answer that cannot be read is printed and does not refuse, and the stage gets END-LEADS, so that the helper does not refuse when leads would end"
		const write = "  printf '%s\\n' '" + devLaunchDeployEndLeadsText + "' > TMPTREE/" + devLaunchDeployEndLeads
		for _, c := range []struct {
			args  []string
			host  string
			given bool
		}{
			{[]string{"--dry", "scratch"}, "scratch", false},
			{[]string{"--dry", "scratch", "--end-leads"}, "scratch", true},
			{[]string{"--end-leads", "--dry"}, "HOST", true},
		} {
			f := devLaunchDeployNewFix(t)
			out, rc := devLaunchDeployRunKit(f, c.args...)
			if rc != 0 {
				t.Fatalf("%q: exit %d\n%s", c.args, rc, out)
			}
			devLaunchDeployNothingRan(f, fmt.Sprintf("%q", c.args))
			pos := 0
			for _, want := range devLaunchDeployDryLines(t, n, c.host) {
				if c.given {
					// The order of the run: the file goes before the manifest.
					want = strings.Replace(want, " TMPTREE/MANIFEST ", " TMPTREE/"+devLaunchDeployEndLeads+" TMPTREE/MANIFEST ", 1)
				}
				i := strings.Index(out[pos:], want)
				if i < 0 {
					t.Fatalf("%q: the output does not hold, after the previous step, the line\n  %s\noutput:\n%s", c.args, want, out)
				}
				pos += i + len(want)
			}
			for _, line := range []string{given, write} {
				if devLaunchDeployHas(out, line) != c.given {
					t.Errorf("%q: the line %q is printed %v, want %v\n%s", c.args, line, !c.given, c.given, out)
				}
			}
			for _, w := range []string{"leads-would-end", "leads-unknown", "deploy.sh stops no lead"} {
				if !strings.Contains(out, w) {
					t.Errorf("%q: the step of the lead guard does not say %q\n%s", c.args, w, out)
				}
			}
		}
	})

	t.Run("OneReadOnlyListing", func(t *testing.T) {
		t.Parallel()
		// deploy.sh's only systemctl is the listing, which sudo does not run;
		// one code line runs it, over the ssh of the other calls.
		var sys, runs []string
		for _, l := range devLaunchDeployCodeLines(t, devLaunchDeployKit) {
			if strings.Contains(l, "systemctl") {
				sys = append(sys, l)
			}
			if strings.Contains(l, `"$LEADS_CMD"`) && !strings.Contains(l, "cmdline ") {
				runs = append(runs, strings.TrimSpace(l))
			}
		}
		want := `LEADS_CMD="systemctl list-units --all --plain --no-legend \"$L_UNIT_PREFIX*\" && echo $LEADS_END"`
		if len(sys) != 1 || sys[0] != want {
			t.Errorf("deploy.sh's code lines that name systemctl are %q, want only\n%s", sys, want)
		}
		if len(runs) != 1 || runs[0] != `_reply=$(ssh -T -o BatchMode=yes "$HOST" "$LEADS_CMD" < /dev/null 2>/dev/null)` {
			t.Errorf("deploy.sh runs the listing on the lines %q, want one plain ssh", runs)
		}
		// The helper's only listing is the one of leads_query, with a time limit.
		var lists []string
		for _, l := range devLaunchDeployCodeLines(t, devLaunchDeployHelper) {
			if strings.Contains(l, "list-units") {
				lists = append(lists, strings.TrimSpace(l))
			}
		}
		if want := `timeout --kill-after=1 5 systemctl list-units --all --full --plain --no-legend --no-pager "$L_UNIT_PREFIX*" 2>/dev/null &&`; !slices.Equal(lists, []string{want}) {
			t.Errorf("deploy-root.sh lists units on the lines %q, want only\n%s", lists, want)
		}
		// The header describes the flag and the guard.
		header, _, _ := strings.Cut(string(devLaunchDeployRead(t, filepath.Join(root(t), devLaunchDeployKit))), "\nexport ")
		for _, w := range []string{"deploy.sh --run HOST [--rev REV] [--end-leads]", "deploy.sh --dry [HOST] [--rev REV] [--end-leads]",
			"# The lead guard.", "refused: leads-would-end", "refused: leads-unknown", "is not in its plan", "deploy.sh itself stops no"} {
			if !strings.Contains(header, w) {
				t.Errorf("deploy.sh's header does not say %q", w)
			}
		}
	})

	t.Run("SelfTestJudgesTheGuard", func(t *testing.T) {
		t.Parallel()
		f := devLaunchDeployNewFix(t)
		out, rc := devLaunchDeployRunKit(f, "--self-test")
		if rc != 0 {
			t.Fatalf("--self-test: exit %d\n%s", rc, out)
		}
		if got := len(regexp.MustCompile(`(?m)^case \d+ ok: the lead guard: `).FindAllString(out, -1)); got != 6+10 {
			t.Errorf("--self-test judged %d lead guard samples, want 16\n%s", got, out)
		}
		devLaunchDeployNothingRan(f, "--self-test")
	})
}

// --- the leads over a deploy ---------------------------------------------------------

// devLaunchDeployEndLeads and its text are the stage file that --end-leads adds.
const (
	devLaunchDeployEndLeads     = "END-LEADS"
	devLaunchDeployEndLeadsText = "end the running leads"
)

// The lines about the leads as the daemon writes them, and the invocations of a
// helper case: the old daemon's and the new one's, with the same process number.
const (
	devLeadsHandover = "managed-handover format=1 auth=3-3"
	devLeadsCommand  = "lead-handover format=1 auth=3-3\n"
	devLeadsAllBack  = "managed-leads handed=1 reattached=1 closed=0"
)

func devLeadsOld(line string) string {
	return strings.Repeat("a", 32) + " 123 ataniqd: " + line + "\n"
}

func devLeadsNew(line string) string {
	return strings.Repeat("b", 32) + " 123 ataniqd: " + line + "\n"
}

// devLaunchDeployLeadsInstallReply is a good install reply with these leads.
func devLaunchDeployLeadsInstallReply(f *devLaunchDeployFix, before, plan, after string) string {
	return strings.NewReplacer("leads before 0\nleads plan none\n", "leads before "+before+"\nleads plan "+plan+"\n",
		"leads after reattached 0 closed 0\n", "leads after "+after+"\n").Replace(devLaunchDeployInstallReply(f, "pin waiver written"))
}

// devLeadsCase is one install of the helper over a sample tree with an installed
// waiver, a running daemon and one lead. The zero value is a lead that is kept.
type devLeadsCase struct {
	name     string
	units    string // lines of the units file instead of the lead's two
	noUnit   bool
	journal  string // the log's lines about the leads, instead of the good two
	handover string // the candidate's answer; "-" for a candidate without the command
	noWaiver bool
	inactive bool // the daemon does not run
	stage    func(t *testing.T, f *devLaunchDeployFix)
	tools    func(t *testing.T, f *devLaunchDeployFix) // changes the scripts' PATH
}

// devLeadsTree makes the sample tree of a case.
func devLeadsTree(t *testing.T, c devLeadsCase) *devLaunchDeployFix {
	t.Helper()
	f := devLaunchDeployNewFix(t)
	devLaunchDeployMakeTree(f)
	if !c.noWaiver {
		old := devLaunchDeployFixtureWaiver(t, "")
		devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), old, 0o640)
		devLaunchDeployCtlFile(f, "out", string(devLaunchDeployRewrite(f, old, 1)))
	}
	holder, workload := devLaunchDeployLeadUnits(f.n)
	units := c.units
	if units == "" && !c.noUnit {
		units = holder + " loaded active\n" + workload + " loaded active\n"
	}
	state := "active"
	if c.inactive {
		state = "inactive"
		devLaunchDeployPin(f, true)
	}
	devLaunchDeployCtlFile(f, "units", f.n.daemonUnit+" loaded "+state+"\n"+units)
	journal := c.journal
	if journal == "" {
		journal = devLeadsOld(devLeadsHandover) + devLeadsNew(devLeadsAllBack)
	}
	devLaunchDeployCtlFile(f, "journal", journal+devControlStart)
	switch c.handover {
	case "":
		devLaunchDeployCtlFile(f, "handover", devLeadsCommand)
	case "-":
	default:
		devLaunchDeployCtlFile(f, "handover", c.handover)
	}
	if c.stage != nil {
		c.stage(t, f)
	}
	if c.tools != nil {
		c.tools(t, f)
	}
	return f
}

// devLeadsEndFile puts the valid END-LEADS file into the stage.
func devLeadsEndFile(t *testing.T, f *devLaunchDeployFix) {
	t.Helper()
	devLaunchDeployWrite(t, filepath.Join(f.stageDir, devLaunchDeployEndLeads), []byte(devLaunchDeployEndLeadsText+"\n"), 0o644)
}

// devLeadsStat puts a stat into the helper's PATH that runs body for the helper's
// check of one staged file. body finds the real stat in $real, which every other
// call runs.
func devLeadsStat(t *testing.T, f *devLaunchDeployFix, file, body string) {
	t.Helper()
	devLeadsWrap(t, f, "stat", "*'%u %h %s -- ./"+file+"'", body)
}

// devLeadsWrap puts a program into the scripts' PATH in place of the tool name.
// It runs body for the calls whose arguments fit the shell pattern, and the real
// tool, which body finds in $real, for every other.
func devLeadsWrap(t *testing.T, f *devLaunchDeployFix, name, pattern, body string) {
	t.Helper()
	real, err := shLookPath(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.tools, name)); err != nil {
		t.Fatal(err)
	}
	devLaunchDeployStub(f, name, "real='"+real+"'\ncase \"$*\" in\n"+pattern+")\n"+body+"\n;;\nesac\nexec \"$real\" \"$@\"\n")
}

// devLeadsWouldEnd is the helper's refusal for a reason.
func devLeadsWouldEnd(why string) string {
	return "refused: leads-would-end the daemon's restart would end the running leads: " + why + "; stop the leads at the desk first, or give deploy.sh --end-leads"
}

const devLeadsUnknown = "refused: leads-unknown the managed units cannot be listed, or the answer is not understood; so a lead may be running"

// The reasons of the plan end.
const (
	devLeadsWhyDaemon    = "the daemon does not run"
	devLeadsWhyWaiver    = "no dev waiver is installed, so the restart is not a planned one"
	devLeadsWhyRunning   = "the running daemon has no managed-handover line that can be used"
	devLeadsWhyCandidate = "the candidate prints no lead-handover line that can be used"
	devLeadsWhyRange     = "the candidate cannot take back every lead of the running daemon"
)

// The plan of the helper for the leads that run: none, keep, or end with the
// one reason, which refuses before the first rename.
func TestDevLaunchDeployLeadPlan(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	n := devLaunchDeployLayout(t)
	holder, workload := devLaunchDeployLeadUnits(n)
	second := n.fields["UnitPrefix"] + strings.Repeat("f", 32) + "-holder.service"
	back := devLeadsNew(devLeadsAllBack)
	running := func(lines ...string) string {
		s := back
		for _, l := range lines {
			s += devLeadsOld(l)
		}
		return s
	}
	for _, c := range []struct {
		devLeadsCase
		before string
		plan   string
		why    string
	}{
		{devLeadsCase{name: "no unit", noUnit: true, journal: back, handover: "-"}, "0", "none", ""},
		{devLeadsCase{name: "a name that systemd only remembers", units: holder + " not-found inactive\n", journal: back, handover: "-"}, "0", "none", ""},
		{devLeadsCase{name: "keep"}, "1", "keep", ""},
		{devLeadsCase{name: "keep, the line repeated", journal: running(devLeadsHandover, devLeadsHandover)}, "1", "keep", ""},
		{devLeadsCase{name: "keep, a wider range", journal: running("managed-handover format=1 auth=3-4"), handover: "lead-handover format=1 auth=2-12\n"}, "1", "keep", ""},
		{devLeadsCase{name: "keep, two leads and one that closes", units: holder + " loaded active\n" + second + " loaded active\n" + strings.Replace(second, "ffff", "eeee", 1) + " loaded deactivating\n",
			journal: devLeadsOld(devLeadsHandover) + devLeadsNew("managed-leads handed=2 reattached=2 closed=0")}, "2", "keep", ""},
		{devLeadsCase{name: "a workload without a holder", units: workload + " loaded active\n", handover: "-"}, "0", "end", devLeadsWhyCandidate},
		{devLeadsCase{name: "a daemon that does not run", inactive: true}, "1", "end", devLeadsWhyDaemon},
		{devLeadsCase{name: "no waiver", noWaiver: true}, "1", "end", devLeadsWhyWaiver},
		{devLeadsCase{name: "no line of the running daemon", journal: back}, "1", "end", devLeadsWhyRunning},
		{devLeadsCase{name: "a line of another invocation", journal: back + devLeadsNew(devLeadsHandover)}, "1", "end", devLeadsWhyRunning},
		{devLeadsCase{name: "a line of another process", journal: back + strings.Replace(devLeadsOld(devLeadsHandover), " 123 ", " 124 ", 1)}, "1", "end", devLeadsWhyRunning},
		{devLeadsCase{name: "two different lines", journal: running(devLeadsHandover, "managed-handover format=1 auth=3-4")}, "1", "end", devLeadsWhyRunning},
		{devLeadsCase{name: "digits beyond the bound", journal: running("managed-handover format=1 auth=3-1000"), handover: "lead-handover format=1 auth=3-1000\n"}, "1", "end", devLeadsWhyRunning},
		{devLeadsCase{name: "a format beyond the bound", journal: running("managed-handover format=1000 auth=3-3"), handover: "lead-handover format=1000 auth=3-3\n"}, "1", "end", devLeadsWhyRunning},
		{devLeadsCase{name: "a leading zero", journal: running("managed-handover format=1 auth=03-3")}, "1", "end", devLeadsWhyRunning},
		{devLeadsCase{name: "a range backwards", journal: running("managed-handover format=1 auth=4-3")}, "1", "end", devLeadsWhyRunning},
		{devLeadsCase{name: "more words", journal: running(devLeadsHandover + " x")}, "1", "end", devLeadsWhyRunning},
		{devLeadsCase{name: "a candidate without the command", handover: "-"}, "1", "end", devLeadsWhyCandidate},
		{devLeadsCase{name: "a candidate that says nothing", handover: "\n"}, "1", "end", devLeadsWhyCandidate},
		{devLeadsCase{name: "a candidate with the daemon's words", handover: devLeadsHandover + "\n"}, "1", "end", devLeadsWhyCandidate},
		{devLeadsCase{name: "a candidate with two lines", handover: devLeadsCommand + devLeadsCommand}, "1", "end", devLeadsWhyCandidate},
		{devLeadsCase{name: "a candidate without the line's end", handover: strings.TrimSpace(devLeadsCommand)}, "1", "end", devLeadsWhyCandidate},
		{devLeadsCase{name: "a candidate with a zero byte", handover: "lead-handover format=1 auth=3-3\x00\n"}, "1", "end", devLeadsWhyCandidate},
		{devLeadsCase{name: "a candidate with much text", handover: devLeadsCommand + strings.Repeat("x", 4096)}, "1", "end", devLeadsWhyCandidate},
		{devLeadsCase{name: "a candidate beyond the bound", handover: "lead-handover format=1 auth=3-1000\n"}, "1", "end", devLeadsWhyCandidate},
		{devLeadsCase{name: "another format", handover: "lead-handover format=2 auth=3-3\n"}, "1", "end", devLeadsWhyRange},
		{devLeadsCase{name: "a narrower range above", journal: running("managed-handover format=1 auth=3-4")}, "1", "end", devLeadsWhyRange},
		{devLeadsCase{name: "a narrower range below", journal: running("managed-handover format=1 auth=2-3")}, "1", "end", devLeadsWhyRange},
		{devLeadsCase{name: "numbers are not compared as text", journal: running("managed-handover format=1 auth=3-10"), handover: "lead-handover format=1 auth=3-9\n"}, "1", "end", devLeadsWhyRange},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := devLeadsTree(t, c.devLeadsCase)
			closing := strings.Count(c.units, "-holder.service loaded deactivating\n")
			head := "check: ok\nleads before " + c.before + "\nleads plan " + c.plan + "\nleads holder-build differs\nleads closing " + strconv.Itoa(closing) + "\n"
			if c.why != "" {
				devLaunchDeployExpectRefusal(f, "install", devLeadsWouldEnd(c.why))
				out, _ := devLaunchDeployHelperRun(f, "install")
				if !strings.Contains(out, head) {
					t.Errorf("no lines\n%s\n%s", head, out)
				}
				return
			}
			out, rc := devLaunchDeployHelperRun(f, "install")
			if rc != 0 || !strings.Contains(out, head+"installed ") || !devLaunchDeployHas(out, "install: ok") {
				t.Errorf("exit %d, want 0 and the lines\n%s\n%s", rc, head, out)
			}
		})
	}

	t.Run("holder-build", func(t *testing.T) {
		t.Parallel()
		// The second install finds the first one's holder, probe and hook.
		f := devLeadsTree(t, devLeadsCase{noWaiver: true, noUnit: true, handover: "-"})
		for _, want := range []string{"differs", "same"} {
			if out, rc := devLaunchDeployHelperRun(f, "install"); rc != 0 || !devLaunchDeployHas(out, "leads holder-build "+want) {
				t.Fatalf("exit %d, want 0 and holder-build %s\n%s", rc, want, out)
			}
		}
		for _, i := range []int{1, 4, 5} {
			p := devLaunchDeployInRoot(f, f.n.lib+"/"+f.n.exes[i])
			good := devLaunchDeployRead(t, p)
			devLaunchDeployWrite(t, p, append(slices.Clone(good), 'x'), 0o755)
			if out, rc := devLaunchDeployHelperRun(f, "install"); rc != 0 || !devLaunchDeployHas(out, "leads holder-build differs") {
				t.Errorf("another %s: exit %d, want 0 and holder-build differs\n%s", f.n.exes[i], rc, out)
			}
		}
	})

	t.Run("check counts", func(t *testing.T) {
		t.Parallel()
		f := devLeadsTree(t, devLeadsCase{handover: "-"})
		before := devLaunchDeploySnapshot(t, f.rootDir)
		out, rc := devLaunchDeployHelperRun(f, "check")
		if rc != 0 || !strings.HasSuffix(out, "\ncheck: ok\nleads before 1\n") || strings.Contains(out, "leads plan") || !maps.Equal(before, devLaunchDeploySnapshot(t, f.rootDir)) {
			t.Errorf("check: exit %d, want 0, the count last and an untouched tree\n%s", rc, out)
		}
	})

	t.Run("listing not understood", func(t *testing.T) {
		t.Parallel()
		for _, units := range []string{
			"leads query-failed\n", "leads query-partial\n",
			"leads raw some text\n", "leads raw " + devLaunchDeployLeadsEnd + "\n",
			"leads raw " + holder + " loaded active\n",
			"leads raw " + holder + " odd active running\n",
			"leads raw " + holder + " loaded odd running\n",
			"leads raw " + strings.TrimSuffix(holder, "-holder.service") + "-other.service loaded active running\n",
			"leads raw " + strings.Replace(holder, "0123", "012", 1) + " loaded active running\n",
			"leads raw " + strings.Replace(holder, "0123", "012G", 1) + " loaded active running\n",
			holder + " loaded active\n" + holder + " loaded active\n",
		} {
			// END-LEADS does not take this refusal away.
			f := devLeadsTree(t, devLeadsCase{units: units, stage: devLeadsEndFile})
			for _, mode := range []string{"check", "install"} {
				devLaunchDeployExpectRefusal(f, mode, devLeadsUnknown)
			}
		}
	})

	t.Run("the daemon's own words", func(t *testing.T) { devLeadsDaemonWords(t) })
	t.Run("the real queries", func(t *testing.T) {
		t.Parallel()
		devLeadsRealQueries(t)
	})
}

// devLeadsConst is the value of a constant line NAME=VALUE of the helper.
func devLeadsConst(t *testing.T, name string) string {
	t.Helper()
	for _, l := range devLaunchDeployCodeLines(t, devLaunchDeployHelper) {
		if v, ok := strings.CutPrefix(l, name+"="); ok {
			return strings.Trim(v, "'")
		}
	}
	t.Fatalf("the helper has no constant %s", name)
	return ""
}

// devLeadsDaemonWords holds the helper's forms and its wait to the source of the
// daemon, whose words and time it copies.
func devLeadsDaemonWords(t *testing.T) {
	source := func(name string) string {
		return string(devLaunchDeployRead(t, filepath.Join(root(t), "internal/leaddaemon", name)))
	}
	start, line := source("devlaunch_reattach_linux.go"), source("devlaunch_handover_linux.go")
	m := regexp.MustCompile(`(?m)^\s*reattachAllBound\s*=\s*(\d+) \* time\.Second$`).FindStringSubmatch(start)
	if m == nil || m[1] != devLeadsConst(t, "LEADS_BACK_SECONDS") {
		t.Errorf("the daemon's reattachAllBound is %q seconds and the helper's LEADS_BACK_SECONDS %s", m, devLeadsConst(t, "LEADS_BACK_SECONDS"))
	}
	if ready := devLaunchDeployFuncText(t, devLaunchDeployHelper, "controls_ready"); !strings.Contains(ready, `while [ "$attempt" -lt $((10 + LEADS_BACK_SECONDS)) ]; do`) {
		t.Error("the wait for the controls line does not grow by LEADS_BACK_SECONDS")
	}
	const leads, handover = "managed-leads handed=%d reattached=%d closed=%d", "%s format=%s auth=%d-%d"
	if strings.Count(start, `m.logf("`+leads+`"`) != 1 || strings.Count(line, `fmt.Sprintf("`+handover+`"`) != 1 ||
		!strings.Contains(line, `handoverLine("lead-handover")`) || !strings.Contains(line, `handoverLine("managed-handover")`) {
		t.Error("the daemon writes its lines about the leads in other words")
	}
	for _, c := range []struct{ form, text string }{
		{devLeadsConst(t, "LEADS_FORM"), strings.TrimPrefix(fmt.Sprintf(leads, 999, 10, 0), "managed-leads ")},
		{devLeadsConst(t, "HANDOVER_FORM"), strings.TrimPrefix(fmt.Sprintf(handover, "w", "1", 3, 12), "w ")},
	} {
		if !regexp.MustCompile(c.form).MatchString(c.text) || regexp.MustCompile(c.form).MatchString(c.text+"000") {
			t.Errorf("the form %s does not fit %q alone", c.form, c.text)
		}
	}
}

// devLeadsRealQueries runs the helper's two queries as an install makes them,
// taken out of the script, against stub programs that record their arguments.
func devLeadsRealQueries(t *testing.T) {
	f := devLaunchDeployNewFix(t)
	holder, workload := devLaunchDeployLeadUnits(f.n)
	for _, p := range []string{"systemctl", "journalctl"} {
		_ = os.Remove(filepath.Join(f.tools, p))
		devLaunchDeployStub(f, p, `printf '%s\n' "$@" > 'CTL/`+p+`.argv'
cat 'CTL/`+p+`.out'
exit "$(cat 'CTL/`+p+`.rc')"
`)
	}
	_ = os.Remove(filepath.Join(f.tools, "timeout"))
	devLaunchDeployStub(f, "timeout", `printf '%s\n' "$1 $2 $3" >> 'CTL/timeout.argv'
shift 2
exec "$@"
`)
	run := func(call string) (string, int) {
		t.Helper()
		var b strings.Builder
		b.WriteString("set -fu\nSELFTEST=0\nL_UNIT_PREFIX=" + f.n.fields["UnitPrefix"] + "\nL_DAEMON_UNIT=" + f.n.daemonUnit + "\nsay() { printf '%s\\n' \"$@\"; }\n")
		for _, c := range []string{"LEADS_END", "LOAD_STATES", "ACTIVE_STATES"} {
			b.WriteString(c + "='" + devLeadsConst(t, c) + "'\n")
		}
		for _, fn := range []string{"daemon_lines", "leads_query", "leads_parse"} {
			b.WriteString(devLaunchDeployFuncText(t, devLaunchDeployHelper, fn) + "\n")
		}
		b.WriteString(call + "\n")
		p := filepath.Join(f.ctl, "queries.sh")
		devLaunchDeployWrite(t, p, []byte(b.String()), 0o644)
		return devLaunchDeployRunScript(f, p)
	}
	argv := func(name string) []string {
		return strings.Split(strings.TrimRight(string(devLaunchDeployRead(t, filepath.Join(f.ctl, name+".argv"))), "\n"), "\n")
	}

	const list = `_l=$(leads_query) || exit 1; printf '%s\n' "$_l" | leads_parse`
	devLaunchDeployCtlFile(f, "systemctl.out", holder+" loaded active running The holder of a lead\n"+workload+" loaded active running The workload\n")
	devLaunchDeployCtlFile(f, "systemctl.rc", "0")
	if out, rc := run(list); rc != 0 || out != "2 1 0 "+holder+"\n" {
		t.Errorf("the listing: exit %d and %q", rc, out)
	}
	for _, state := range []string{"deactivating stop-sigterm", "inactive dead", "failed failed"} {
		devLaunchDeployCtlFile(f, "systemctl.out", holder+" loaded "+state+" The holder of a lead\n"+workload+" loaded "+state+" The workload\n")
		if out, rc := run(list); rc != 0 || out != "2 0 1\n" {
			t.Errorf("the listing of a lead that is %s: exit %d and %q", state, rc, out)
		}
	}
	if got, want := argv("systemctl"), []string{"list-units", "--all", "--full", "--plain", "--no-legend", "--no-pager", f.n.fields["UnitPrefix"] + "*"}; !slices.Equal(got, want) {
		t.Errorf("systemctl got %q, want %q", got, want)
	}
	devLaunchDeployCtlFile(f, "systemctl.rc", "1")
	if out, rc := run(list); rc == 0 {
		t.Errorf("a listing that failed is accepted: %q", out)
	}
	devLaunchDeployCtlFile(f, "systemctl.rc", "0")
	devLaunchDeployCtlFile(f, "systemctl.out", "")
	if out, rc := run(list); rc != 0 || out != "0 0 0\n" {
		t.Errorf("an empty listing: exit %d and %q", rc, out)
	}

	devLaunchDeployCtlFile(f, "journalctl.out", "ataniqd: "+devLeadsHandover+"\n")
	devLaunchDeployCtlFile(f, "journalctl.rc", "0")
	if out, rc := run("daemon_lines " + strings.Repeat("a", 32) + " 123 managed-handover"); rc != 0 || out != "ataniqd: "+devLeadsHandover+"\n" {
		t.Errorf("the log: exit %d and %q", rc, out)
	}
	if got, want := argv("journalctl"), []string{"-q", "-b", "--no-pager", "-o", "cat", "-n", "2", "_SYSTEMD_UNIT=" + f.n.daemonUnit,
		"_SYSTEMD_INVOCATION_ID=" + strings.Repeat("a", 32), "_PID=123", "_TRANSPORT=stdout", "--grep=^ataniqd: managed-handover"}; !slices.Equal(got, want) {
		t.Errorf("journalctl got %q, want %q", got, want)
	}
	if got, want := argv("timeout"), append(slices.Repeat([]string{"--kill-after=1 5 systemctl"}, 6), "--kill-after=1 3 journalctl"); !slices.Equal(got, want) {
		t.Errorf("the time limits are %q, want %q", got, want)
	}
}

// A restart that would end leads refuses with nothing renamed, and END-LEADS in
// the stage allows it.
func TestDevLaunchDeployLeadsWouldEnd(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	end := devLeadsCase{journal: devLeadsNew(devLeadsAllBack)}

	t.Run("refused with nothing renamed", func(t *testing.T) {
		t.Parallel()
		f := devLeadsTree(t, end)
		devLaunchDeployExpectRefusal(f, "install", devLeadsWouldEnd(devLeadsWhyRunning))
		if entries, err := os.ReadDir(devLaunchDeployInRoot(f, f.n.lib)); err != nil || len(entries) != 0 {
			t.Errorf("the executable folder holds %v after the refusal: %v", entries, err)
		}
	})
	t.Run("allowed with END-LEADS", func(t *testing.T) {
		t.Parallel()
		c := end
		c.stage = devLeadsEndFile
		f := devLeadsTree(t, c)
		out, rc := devLaunchDeployHelperRun(f, "install")
		if rc != 0 || !strings.Contains(out, "\nleads before 1\nleads plan end\n") || !devLaunchDeployHas(out, "install: ok") || strings.Count(out, "\ninstalled ") != 12 {
			t.Errorf("exit %d, want 0 and an install\n%s", rc, out)
		}
		// The stage file is no program: it is not installed.
		if _, err := os.Lstat(devLaunchDeployInRoot(f, f.n.lib+"/"+devLaunchDeployEndLeads)); !os.IsNotExist(err) {
			t.Errorf("END-LEADS was installed: %v", err)
		}
	})
	t.Run("END-LEADS ends no lead that can be kept", func(t *testing.T) {
		t.Parallel()
		f := devLeadsTree(t, devLeadsCase{stage: devLeadsEndFile})
		if out, rc := devLaunchDeployHelperRun(f, "install"); rc != 0 || !devLaunchDeployHas(out, "leads plan keep") {
			t.Errorf("exit %d, want 0 and the plan keep\n%s", rc, out)
		}
	})
	t.Run("a false END-LEADS", func(t *testing.T) {
		t.Parallel()
		content := "refused: stage END-LEADS does not hold its one fixed content"
		irregular := "refused: stage END-LEADS is not a regular file"
		foreign := "refused: stage END-LEADS is not the lead's, has another link or is too large"
		for _, c := range []struct {
			name, want string
			put        func(t *testing.T, p string)
		}{
			{"empty", content, func(t *testing.T, p string) { devLaunchDeployWrite(t, p, nil, 0o644) }},
			{"other words", content, func(t *testing.T, p string) { devLaunchDeployWrite(t, p, []byte("yes\n"), 0o644) }},
			{"no line end", content, func(t *testing.T, p string) {
				devLaunchDeployWrite(t, p, []byte(devLaunchDeployEndLeadsText), 0o644)
			}},
			{"a second line", content, func(t *testing.T, p string) {
				devLaunchDeployWrite(t, p, []byte(devLaunchDeployEndLeadsText+"\n\n"), 0o644)
			}},
			{"a zero byte", content, func(t *testing.T, p string) {
				devLaunchDeployWrite(t, p, []byte(devLaunchDeployEndLeadsText+"\x00\n"), 0o644)
			}},
			{"a link", irregular, func(t *testing.T, p string) {
				target := filepath.Join(t.TempDir(), "target")
				devLaunchDeployWrite(t, target, []byte(devLaunchDeployEndLeadsText+"\n"), 0o644)
				if err := os.Symlink(target, p); err != nil {
					t.Fatal(err)
				}
			}},
			{"a link to nothing", irregular, func(t *testing.T, p string) {
				if err := os.Symlink("nothing", p); err != nil {
					t.Fatal(err)
				}
			}},
			{"a folder", irregular, func(t *testing.T, p string) {
				if err := os.Mkdir(p, 0o755); err != nil {
					t.Fatal(err)
				}
			}},
			{"a FIFO", irregular, func(t *testing.T, p string) {
				if err := syscall.Mkfifo(p, 0o644); err != nil {
					t.Fatal(err)
				}
			}},
			{"a second hard link", foreign, func(t *testing.T, p string) {
				devLaunchDeployWrite(t, p, []byte(devLaunchDeployEndLeadsText+"\n"), 0o644)
				if err := os.Link(p, filepath.Join(filepath.Dir(filepath.Dir(p)), "second-link")); err != nil {
					t.Fatal(err)
				}
			}},
			{"over the size cap", foreign, func(t *testing.T, p string) {
				devLaunchDeployWrite(t, p, []byte(devLaunchDeployEndLeadsText+"\n"+strings.Repeat("x", 4096)), 0o644)
			}},
		} {
			tree := end
			tree.stage = func(t *testing.T, f *devLaunchDeployFix) {
				c.put(t, filepath.Join(f.stageDir, devLaunchDeployEndLeads))
			}
			t.Log(c.name)
			devLaunchDeployExpectRefusal(devLeadsTree(t, tree), "install", c.want)
		}
	})
	// An unprivileged test cannot make a file of another account. So stat answers
	// here with another owner for END-LEADS alone.
	t.Run("END-LEADS of another owner", func(t *testing.T) {
		t.Parallel()
		tree := end
		tree.stage = func(t *testing.T, f *devLaunchDeployFix) {
			devLeadsEndFile(t, f)
			devLeadsStat(t, f, devLaunchDeployEndLeads, fmt.Sprintf("echo '%d 1 %d'; exit 0", os.Getuid()+1, len(devLaunchDeployEndLeadsText)+1))
		}
		devLaunchDeployExpectRefusal(devLeadsTree(t, tree), "install", "refused: stage END-LEADS is not the lead's, has another link or is too large")
	})
	// The lead can put another file in place between the check and the read. The
	// read must end, and what it gives must refuse.
	t.Run("a file exchanged after its check", func(t *testing.T) {
		t.Parallel()
		const words = "refused: stage END-LEADS does not hold its one fixed content"
		for _, c := range []struct{ name, file, put, want string }{
			{"END-LEADS, a FIFO", devLaunchDeployEndLeads, "mkfifo", words},
			{"END-LEADS, without an end", devLaunchDeployEndLeads, "ln -s /dev/zero", words},
			{"MANIFEST, a FIFO", "MANIFEST", "mkfifo", "refused: manifest cannot read it"},
			{"MANIFEST, without an end", "MANIFEST", "ln -s /dev/zero", "refused: manifest not the twelve lines HEX  NAME of the executables, in order"},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				tree := end
				tree.stage = func(t *testing.T, f *devLaunchDeployFix) {
					devLeadsEndFile(t, f)
					mkfifo, err := shLookPath("mkfifo")
					if err != nil {
						t.Fatal(err)
					}
					devLeadsStat(t, f, c.file, `"$real" "$@" || exit 1
rm -f -- './`+c.file+`' && `+strings.Replace(c.put, "mkfifo", mkfifo, 1)+` './`+c.file+`'
exit
`)
				}
				f := devLeadsTree(t, tree)
				before := devLaunchDeploySnapshot(t, f.rootDir)
				out, rc := devLaunchDeployHelperRun(f, "install")
				if rc != 2 || !devLaunchDeployHas(out, c.want) {
					t.Errorf("exit %d, want 2 and the line %q\n%s", rc, c.want, out)
				}
				if d := devLaunchDeployDiff(before, devLaunchDeploySnapshot(t, f.rootDir)); len(d) != 0 {
					t.Errorf("the tree changed: %v", d)
				}
				if info, err := os.Lstat(filepath.Join(f.stageDir, c.file)); err != nil || info.Mode().IsRegular() {
					t.Errorf("the file was not exchanged: %v %v", info, err)
				}
			})
		}
	})
	t.Run("another optional name", func(t *testing.T) {
		t.Parallel()
		tree := end
		tree.stage = func(t *testing.T, f *devLaunchDeployFix) {
			devLaunchDeployWrite(t, filepath.Join(f.stageDir, "end-leads"), []byte(devLaunchDeployEndLeadsText+"\n"), 0o644)
		}
		devLaunchDeployExpectRefusal(devLeadsTree(t, tree), "install", "refused: stage the stage holds other entries than the manifest and the twelve executables")
	})
}

// After the restart the leads are counted twice, by the daemon's own line and by
// a second listing, and a deploy that was to keep them fails if either disagrees.
func TestDevLaunchDeployLeadsAfter(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	n := devLaunchDeployLayout(t)
	holder, workload := devLaunchDeployLeadUnits(n)
	// One lead that runs, and one whose stop was admitted and not proven before the
	// deploy. The new daemon takes the first back and closes the second, which no
	// handover names: the line of TestDevLaunchReattachStopWins in
	// internal/leaddaemon. The restarted daemon's close ends its holder.
	other := n.fields["UnitPrefix"] + strings.Repeat("e", 32) + "-holder.service"
	closing := holder + " loaded active\n" + workload + " loaded active\n" + other + " loaded deactivating gone\n"
	old := devLeadsOld(devLeadsHandover)
	const pre = "failed: leads ended, or are not shown to run on: "
	const post = "; the programs stay installed"
	const started = "a lead that starts after the look"
	const notice = "notice: a lead started during the deploy and ended with the daemon's restart, or the daemon closed one that had ended before"
	for _, c := range []struct {
		devLeadsCase
		after, failed string // the leads after line, and why the install fails
	}{
		{devLeadsCase{name: "all back"}, "reattached 1 closed 0", ""},
		{devLeadsCase{name: "one closed", journal: old + devLeadsNew("managed-leads handed=2 reattached=1 closed=1")}, "reattached 1 closed 1", "the daemon closed 1"},
		{devLeadsCase{name: "one that was closing before", units: closing, journal: old + devLeadsNew("managed-leads handed=1 reattached=1 closed=1")}, "reattached 1 closed 1", ""},
		{devLeadsCase{name: "one more closed than was closing before", units: closing, journal: old + devLeadsNew("managed-leads handed=1 reattached=1 closed=2")}, "reattached 1 closed 2", "the daemon closed 2"},
		{devLeadsCase{name: "one closed in place of the one that was closing", units: closing, journal: old + devLeadsNew("managed-leads handed=1 reattached=0 closed=1")}, "reattached 0 closed 1", "the daemon took back 0 of 1"},
		{devLeadsCase{name: "fewer back", journal: old + devLeadsNew("managed-leads handed=0 reattached=0 closed=0")}, "reattached 0 closed 0", "the daemon took back 0 of 1"},
		{devLeadsCase{name: "a unit gone although the line says all back", units: holder + " loaded active gone\n" + workload + " loaded active\n"}, "reattached 1 closed 0", "1 holder unit(s) are gone or closing"},
		{devLeadsCase{name: "a unit that closes", units: holder + " loaded active deactivating\n"}, "reattached 1 closed 0", "1 holder unit(s) are gone or closing"},
		{devLeadsCase{name: "a second listing that fails", units: holder + " loaded active\nleads query-failed-after\n"}, "reattached 1 closed 0", "the managed units cannot be listed after the restart"},
		{devLeadsCase{name: "a daemon that changes during the count", tools: func(t *testing.T, f *devLaunchDeployFix) {
			// The second listing succeeds, and then the daemon runs no more.
			devLeadsWrap(t, f, "awk", "*'ph=after -v endl='*", `"$real" "$@" || exit 1
printf '%s\n' '`+f.n.daemonUnit+` loaded inactive' > '`+f.unitsFile+`'
exit`)
		}}, "reattached 1 closed 0", "the daemon changed while the leads were counted"},
		{devLeadsCase{name: "a log that cannot be read", tools: func(t *testing.T, f *devLaunchDeployFix) {
			devLeadsWrap(t, f, "awk", "*'word=ataniqd: managed-leads'*", "exit 2")
		}}, "", "the daemon's log cannot be read"},
		{devLeadsCase{name: "no line", journal: old}, "", "the daemon wrote no managed-leads line"},
		{devLeadsCase{name: "a line of the old daemon only", journal: old + devLeadsOld(devLeadsAllBack)}, "", "the daemon wrote no managed-leads line"},
		{devLeadsCase{name: "two lines", journal: old + devLeadsNew(devLeadsAllBack) + devLeadsNew(devLeadsAllBack)}, "", "the daemon's managed-leads line is not understood"},
		{devLeadsCase{name: "more back than handed", journal: old + devLeadsNew("managed-leads handed=0 reattached=1 closed=0")}, "", "the daemon's managed-leads line is not understood"},
		{devLeadsCase{name: "digits beyond the bound", journal: old + devLeadsNew("managed-leads handed=1000 reattached=1000 closed=0")}, "", "the daemon's managed-leads line is not understood"},
		{devLeadsCase{name: "leads that end by leave", journal: devLeadsNew("managed-leads handed=0 reattached=0 closed=0"), units: holder + " loaded active gone\n", stage: devLeadsEndFile}, "reattached 0 closed 0", ""},
		{devLeadsCase{name: started, noUnit: true, handover: "-", journal: devLeadsNew("managed-leads handed=0 reattached=0 closed=1")}, "reattached 0 closed 1", ""},
		{devLeadsCase{name: "no lead", noUnit: true, handover: "-", journal: devLeadsNew("managed-leads handed=0 reattached=0 closed=0")}, "reattached 0 closed 0", ""},
		{devLeadsCase{name: "a daemon before the line", journal: devLeadsOld("sample"), stage: devLeadsEndFile}, "no-line", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := devLeadsTree(t, c.devLeadsCase)
			out, rc := devLaunchDeployHelperRun(f, "install")
			controls := "controls " + f.n.daemonUnit + " ready\n"
			if c.after != "" {
				controls += "leads after " + c.after + "\n"
			}
			end, want := "install: ok\n", 0
			if c.failed != "" {
				end, want = pre+c.failed+post+"\n", 1
			}
			if rc != want || !strings.HasSuffix(out, controls+end) || strings.Count(out, "\ninstalled ") != 12 {
				t.Errorf("exit %d, want %d and the end\n%s\n%s", rc, want, controls+end, out)
			}
			if line := "leads closing " + strconv.Itoa(strings.Count(c.units, " loaded deactivating")); !devLaunchDeployHas(out, line) {
				t.Errorf("no line %q\n%s", line, out)
			}
			// The caller judges the helper's real reply the same way.
			devLaunchDeployPreflightOK(f)
			reply := strings.ReplaceAll(out, "would-restart", "restarted")
			devLaunchDeployCtlFile(f, "install.out", reply)
			devLaunchDeployCtlFile(f, "install.rc", strconv.Itoa(rc))
			args := []string{"--run", "scratch"}
			if c.stage != nil {
				args = append(args, "--end-leads")
			}
			said, code := devLaunchDeployRunKit(f, args...)
			if code != want || strings.Contains(said, "\nstep 9") != (want == 0) || (c.failed != "" && !strings.Contains(said, "\nsmoke: "+pre+c.failed+post)) {
				t.Errorf("the caller: exit %d, want %d\n%s", code, want, said)
			}
			if got := devLaunchDeployHas(said, notice); got != (c.name == started) || strings.Contains(said, "notice:") != got {
				t.Errorf("the caller's notice of a lead that started and ended: %v, want %v\n%s", got, c.name == started, said)
			}
		})
	}

	t.Run("daemon not up", func(t *testing.T) {
		t.Parallel()
		f := devLeadsTree(t, devLeadsCase{})
		devLaunchDeployCtlFile(f, "journal", devLeadsOld(devLeadsHandover))
		out, rc := devLaunchDeployHelperRun(f, "install")
		const more = "leads may run without a daemon, see \"Ending a lead without the daemon\" in the guide\n"
		if rc != 1 || !strings.HasSuffix(out, "\nfailed: controls managed control startup missing, degraded or uncertain\n"+more) || strings.Contains(out, "leads after") {
			t.Errorf("exit %d, want 1, the failed controls and the line about the leads\n%s", rc, out)
		}
		readme := string(devLaunchDeployRead(t, filepath.Join(root(t), devLaunchDeployDir, "README.md")))
		if !strings.Contains(readme, "\n### Ending a lead without the daemon\n") {
			t.Error("the guide has no part of that name")
		}
	})
	t.Run("daemon that did not run", func(t *testing.T) {
		t.Parallel()
		f := devLeadsTree(t, devLeadsCase{noUnit: true, inactive: true, handover: "-"})
		out, rc := devLaunchDeployHelperRun(f, "install")
		if want := "\ncontrols " + f.n.daemonUnit + " not-restarted\nleads after not-restarted\ninstall: ok\n"; rc != 0 || !strings.HasSuffix(out, want) {
			t.Errorf("exit %d, want 0 and the end%s\n%s", rc, want, out)
		}
	})
}

// END-LEADS as deploy.sh writes it is the file the helper takes, and both hold
// the same name and text; without --end-leads none is copied.
func TestDevLaunchDeployEndLeadsFile(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	for _, given := range []bool{true, false} {
		t.Run(strconv.FormatBool(given), func(t *testing.T) {
			t.Parallel()
			f := devLeadsTree(t, devLeadsCase{journal: devLeadsNew(devLeadsAllBack)})
			devLaunchDeployPreflightOK(f)
			devLaunchDeployCtlFile(f, "install.out", devLaunchDeployLeadsInstallReply(f, "1", "end", "reattached 0 closed 0"))
			args := []string{"--run", "scratch"}
			if given {
				args = append(args, "--end-leads")
			}
			out, rc := devLaunchDeployRunKit(f, args...)
			if want := map[bool]int{true: 0, false: 1}[given]; rc != want {
				t.Fatalf("deploy.sh: exit %d, want %d\n%s", rc, want, out)
			}
			names := append([]string{"MANIFEST"}, f.n.exes...)
			if given {
				names = append(names, devLaunchDeployEndLeads)
			}
			slices.Sort(names)
			staged := filepath.Join(f.ctl, "staged")
			entries, err := os.ReadDir(staged)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, e := range entries {
				got = append(got, e.Name())
			}
			if !slices.Equal(got, names) {
				t.Fatalf("scp got %q, want %q", got, names)
			}
			// The helper over exactly the files that scp got.
			if err := os.Chmod(staged, 0o700); err != nil {
				t.Fatal(err)
			}
			f.stageDir = staged
			if !given {
				devLaunchDeployExpectRefusal(f, "install", devLeadsWouldEnd(devLeadsWhyRunning))
				return
			}
			if out, rc := devLaunchDeployHelperRun(f, "install"); rc != 0 || !devLaunchDeployHas(out, "leads plan end") {
				t.Errorf("the helper: exit %d, want 0 and the plan end\n%s", rc, out)
			}
		})
	}
}

// deploy.sh's judgment of the leads lines of an install reply.
func TestDevLaunchDeployJudgesLeads(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	const once, places = "not exactly one of each leads line", "the leads lines are not in their places"
	swap := func(a, b string) func(string) string {
		return func(s string) string { return strings.NewReplacer(a, b, b, a).Replace(s) }
	}
	change := func(a, b string) func(string) string {
		return func(s string) string { return strings.Replace(s, a, b, 1) }
	}
	for _, c := range []struct {
		name   string
		change func(string) string
		smoke  string // empty: the deploy is good
	}{
		{"kept", func(s string) string { return s }, ""},
		{"none", change("before 2\nleads plan keep\n", "before 0\nleads plan none\n"), ""},
		{"no before", change("leads before 2\n", ""), once},
		{"no plan", change("leads plan keep\n", ""), once},
		{"no holder-build", change("leads holder-build same\n", ""), once},
		{"no closing", change("leads closing 0\n", ""), once},
		{"no after", change("leads after reattached 2 closed 0\n", ""), once},
		{"before twice", change("leads before 2\n", "leads before 2\nleads before 2\n"), once},
		{"after twice", change("install: ok\n", "leads after reattached 2 closed 0\ninstall: ok\n"), once},
		{"plan before before", swap("leads before 2\n", "leads plan keep\n"), places},
		{"holder-build before plan", swap("leads plan keep\n", "leads holder-build same\n"), places},
		{"closing before holder-build", swap("leads holder-build same\n", "leads closing 0\n"), places},
		{"before the check", swap("check: ok\n", "leads before 2\n"), places},
		{"after before the controls", func(s string) string {
			const after = "leads after reattached 2 closed 0\n"
			return strings.Replace(strings.Replace(s, after, "", 1), "startline ", after+"startline ", 1)
		}, places},
		{"fewer back", change("reattached 2", "reattached 1"), "the daemon took back 1 of 2 lead(s)"},
		{"closed 1", change("closed 0", "closed 1"), "leads were to be kept and 1 ended"},
		{"closed 1 that was closing", func(s string) string {
			return strings.NewReplacer("leads closing 0\n", "leads closing 1\n", "closed 0", "closed 1").Replace(s)
		}, ""},
		{"closed 2 and 1 was closing", func(s string) string {
			return strings.NewReplacer("leads closing 0\n", "leads closing 1\n", "closed 0", "closed 2").Replace(s)
		}, "leads were to be kept and 2 ended"},
		{"kept and no-line", change("reattached 2 closed 0", "no-line"), "leads were to be kept and are not counted"},
		{"kept and not-restarted", change("reattached 2 closed 0", "not-restarted"), "the leads after the install do not fit the daemon"},
		{"none with leads", change("plan keep", "plan none"), "the plan none does not fit 2 lead(s)"},
		{"end without --end-leads", change("plan keep", "plan end"), "the helper let leads end without --end-leads"},
		{"another plan", change("plan keep", "plan maybe"), "an unexpected line: leads plan maybe"},
		{"a count beyond the bound", change("before 2", "before 1000"), "an unexpected line: leads before 1000"},
		{"a count that is no number", change("closed 0", "closed x"), "an unexpected line: leads after reattached 2 closed x"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := devLaunchDeployNewFix(t)
			devLaunchDeployPreflightOK(f)
			good := devLaunchDeployLeadsInstallReply(f, "2", "keep", "reattached 2 closed 0")
			reply := c.change(good)
			if c.smoke != "" && reply == good {
				t.Fatal("the case changes nothing")
			}
			devLaunchDeployCtlFile(f, "install.out", reply)
			out, rc := devLaunchDeployRunKit(f, "--run", "scratch")
			if c.smoke == "" {
				if rc != 0 || !strings.Contains(out, "\nstep 9") {
					t.Errorf("exit %d, want 0 and the summary\n%s", rc, out)
				}
				return
			}
			_, smoke, _ := strings.Cut(out, "\nsmoke: ")
			if rc != 1 || !strings.Contains(smoke, c.smoke) || strings.Contains(out, "\nstep 9") {
				t.Errorf("exit %d, want 1 and a smoke line with %q\n%s", rc, c.smoke, out)
			}
		})
	}

	t.Run("a preflight without the count", func(t *testing.T) {
		t.Parallel()
		f := devLaunchDeployNewFix(t)
		devLaunchDeployCtlFile(f, "preflight.out", "helper-sha256 "+devLaunchDeployHelperSha(f)+"\ncheck: ok\n")
		if out, rc := devLaunchDeployRunKit(f, "--run", "scratch"); rc != 2 || devLaunchDeployRan(f, "git") || devLaunchDeployRan(f, "scp") {
			t.Errorf("exit %d, want 2 before any build\n%s", rc, out)
		}
	})
}

// --- the release intake -------------------------------------------------------------

// The helper addresses the executables by position, so the intake is the last
// name of both lists and the eleven before it keep their places.
func TestDevLaunchDeployIntakeIsLast(t *testing.T) {
	eleven := "$L_DAEMON_EXE $L_HOLDER_EXE $L_LAUNCHER_EXE $L_HOME_EXE $L_PROBE_EXE $L_HOOK_EXE $L_DESK_EXE $L_WITNESS_EXE $L_RENDER_EXE $L_RENDER_WITNESS_EXE $K_SEAT_EXE"
	for _, s := range []string{devLaunchDeployKit, devLaunchDeployHelper} {
		lists := map[string]string{}
		for _, l := range devLaunchDeployCodeLines(t, s) {
			if name, value, ok := strings.Cut(l, "="); ok && slices.Contains([]string{"EXES", "DEV_EXES", "BUILD_KEYS", "BUILD_PAIR"}, name) {
				if _, twice := lists[name]; twice {
					t.Errorf("%s sets %s twice", s, name)
				}
				lists[name] = strings.Trim(value, `"`)
			}
		}
		if want := eleven + " $K_INTAKE_EXE"; lists["EXES"] != want {
			t.Errorf("%s: EXES is\n%s\nwant\n%s", s, lists["EXES"], want)
		}
		others := []string{"DEV_EXES"}
		if s == devLaunchDeployHelper {
			others = append(others, "BUILD_KEYS", "BUILD_PAIR")
		}
		for _, name := range others {
			if lists[name] == "" || strings.Contains(lists[name], "INTAKE") || strings.Contains(lists[name], devLaunchDeployIntakeExe) {
				t.Errorf("%s: %s is %q, want a list without the intake", s, name, lists[name])
			}
		}
	}
	if n := devLaunchDeployLayout(t); len(n.exes) != devLaunchDeployIntakeAt+1 || n.exes[devLaunchDeployIntakeAt] != devLaunchDeployIntakeExe || devLaunchDeployIsDev(n, devLaunchDeployIntakeExe) {
		t.Errorf("the kit's executables are %q, want the untagged %s last", n.exes, devLaunchDeployIntakeExe)
	}
}

func TestDevLaunchDeployIntakeBuiltUntagged(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	// The one line that builds it: from the temporary tree, with the offline
	// wrapper and no tag.
	var built []string
	for _, l := range devLaunchDeployCodeLines(t, devLaunchDeployKit) {
		if l = strings.TrimSpace(l); strings.Contains(l, `"./cmd/$K_INTAKE_EXE"`) && !strings.HasPrefix(l, "say ") {
			built = append(built, l)
		}
	}
	want := `(cd "$TMPTREE" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o "$(place "$K_INTAKE_EXE")" "./cmd/$K_INTAKE_EXE") >&2 || refuse build 'the intake did not build'`
	if !slices.Equal(built, []string{want}) {
		t.Errorf("deploy.sh builds the intake with %q, want once\n%s", built, want)
	}
	if _, err := os.Stat(filepath.Join(root(t), "cmd", devLaunchDeployIntakeExe, "main.go")); err != nil {
		t.Errorf("the repository has no cmd/%s: %v", devLaunchDeployIntakeExe, err)
	}

	// Through the stubs: the only go-tool.sh is the temporary tree's.
	f := devLaunchDeployNewFix(t)
	devLaunchDeployPreflightOK(f)
	devLaunchDeployCtlFile(f, "install.out", devLaunchDeployInstallReply(f, "pin waiver written"))
	if out, rc := devLaunchDeployRunKit(f, "--run", "scratch"); rc != 0 {
		t.Fatalf("--run: exit %d\n%s", rc, out)
	}
	call := "go-tool build -trimpath -o build/intake/" + devLaunchDeployIntakeExe + " ./cmd/" + devLaunchDeployIntakeExe
	var tool []string
	for _, c := range devLaunchDeployCalls(f) {
		if strings.HasPrefix(c, "go-tool ") {
			tool = append(tool, c)
		}
	}
	env := strings.Fields(string(devLaunchDeployRead(t, filepath.Join(f.ctl, "go-tool.env"))))
	if i := slices.Index(tool, call); i < 0 || len(env) != len(tool) || env[i] != "0" {
		t.Errorf("go-tool was called with %q and CGO_ENABLED %q, want %q with 0", tool, env, call)
	}

	// A build that fails has its own refusal, before anything is copied.
	g := devLaunchDeployNewFix(t)
	devLaunchDeployPreflightOK(g)
	if err := os.Remove(filepath.Join(g.ctl, "exe", devLaunchDeployIntakeExe)); err != nil {
		t.Fatal(err)
	}
	if out, rc := devLaunchDeployRunKit(g, "--run", "scratch"); rc != 2 || !devLaunchDeployHas(out, "refused: build the intake did not build") || devLaunchDeployRan(g, "scp") {
		t.Errorf("a failing build of the intake: exit %d\n%s", rc, out)
	}

	// A build that reports any tag is refused by both scripts.
	for _, tag := range []string{devLaunchTag, "ataniq_canary", "ataniq_ownerchannel"} {
		devLaunchDeployBadBuild(t, devLaunchDeployIntakeExe, "build\t-trimpath=true\nbuild\t-tags="+tag+"\n")
	}
}

// The helper before the intake is this one with the eleven names before it:
// the two run over the same samples and the same waiver, and may differ only
// in the intake's file, digests line and installed line.
func TestDevLaunchDeployRootKeepsPositions(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	f := devLaunchDeployNewFix(t)
	twelve := f.n.exes
	old := devLaunchDeployFixtureWaiver(t, "")
	script := string(devLaunchDeployRead(t, f.helper))
	if strings.Count(script, ` $K_INTAKE_EXE"`+"\nDEV_EXES=") != 1 {
		t.Fatal("the helper's EXES does not end with the intake")
	}
	before := filepath.Join(filepath.Dir(f.helper), "before.sh")
	devLaunchDeployWrite(t, before, []byte(strings.Replace(script, ` $K_INTAKE_EXE"`+"\nDEV_EXES=", "\"\nDEV_EXES=", 1)), 0o755)

	type result struct {
		installed             []string
		digests, waiver, argv string
	}
	install := func(helper string, exes []string) result {
		t.Helper()
		if err := os.RemoveAll(filepath.Join(f.ctl, "tree")); err != nil {
			t.Fatal(err)
		}
		f.helper, f.n.exes = helper, exes
		devLaunchDeployMakeTree(f)
		devLaunchDeployWrite(t, devLaunchDeployInRoot(f, f.n.waiver), old, 0o640)
		devLaunchDeployCtlFile(f, "out", string(devLaunchDeployRewrite(f, old, 1)))
		out, rc := devLaunchDeployHelperRun(f, "install")
		if rc != 0 || !devLaunchDeployHas(out, "install: ok") {
			t.Fatalf("install of %d executables: exit %d\n%s", len(exes), rc, out)
		}
		r := result{digests: string(devLaunchDeployRead(t, devLaunchDeployInRoot(f, f.n.digests))),
			waiver: string(devLaunchDeployRead(t, devLaunchDeployInRoot(f, f.n.waiver))),
			argv:   string(devLaunchDeployRead(t, filepath.Join(f.ctl, "argv")))}
		for _, l := range strings.Split(out, "\n") {
			if strings.HasPrefix(l, "installed ") {
				r.installed = append(r.installed, l)
			}
		}
		return r
	}
	now := f.helper
	was := install(before, twelve[:devLaunchDeployIntakeAt])
	got := install(now, twelve)
	hash := devLaunchDeployHashes(f)[devLaunchDeployIntakeAt]
	if got.waiver != was.waiver || got.argv != was.argv {
		t.Errorf("the waiver or the arguments of set-builds changed:\n%s%s\nbefore the intake:\n%s%s", got.waiver, got.argv, was.waiver, was.argv)
	}
	if strings.Contains(got.waiver+got.argv, hash) {
		t.Error("the intake's hash is in the waiver or an argument of set-builds")
	}
	if strings.Count(was.digests, "\n") != 11 || got.digests != was.digests+hash+"  "+devLaunchDeployIntakeExe+"\n" {
		t.Errorf("the digests are\n%swant the eleven lines\n%sand the intake's", got.digests, was.digests)
	}
	if len(was.installed) != 11 || !slices.Equal(got.installed, append(slices.Clone(was.installed), "installed "+devLaunchDeployIntakeExe+" "+hash)) {
		t.Errorf("the installed lines are\n%s\nwant the eleven\n%s\nand the intake's", strings.Join(got.installed, "\n"), strings.Join(was.installed, "\n"))
	}
	if info, err := os.Lstat(devLaunchDeployInRoot(f, filepath.Join(f.n.lib, devLaunchDeployIntakeExe))); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o755 {
		t.Errorf("the intake: %v %v, want a regular file of mode 0755", info, err)
	}
}
