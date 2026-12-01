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
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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
)

// devLaunchDeployPlainTools are the plain tools the scripts use, linked into
// every test's PATH folder.
var devLaunchDeployPlainTools = strings.Fields("sh cat grep sed awk tr sort cut head tail wc mktemp rm mkdir cp mv chmod ln ls stat tar sha256sum flock getent date sleep dirname basename id env timeout")

// devLaunchDeployNames are the values of internal/hostlayout's dev column the
// kit uses, read with go/parser.
type devLaunchDeployNames struct {
	lib, config, waiver, digests, pins, managed, instances string
	exes                                                   []string
	homeUnit, launcherUnit, daemonUnit                     string
	startWords                                             string
	fields                                                 map[string]string
}

func devLaunchDeployLayout(t *testing.T) devLaunchDeployNames {
	t.Helper()
	d := deskKitLayoutFields(t, "internal/hostlayout/layout_devlaunch.go", "dev")
	for _, f := range []string{"LibDir", "ConfigDir", "RecordPath", "LauncherDigests", "ProductionPinsPath", "ManagedConfig", "LauncherInstances",
		"DaemonExe", "HolderExe", "LauncherExe", "HomeExe", "ProbeExe", "HookExe", "DeskExe", "DaemonUnit", "HomeUnit", "LauncherUnit"} {
		if d[f] == "" {
			t.Fatalf("hostlayout's dev column has no value for %s", f)
		}
	}
	return devLaunchDeployNames{
		lib: d["LibDir"], config: d["ConfigDir"], waiver: d["RecordPath"], digests: d["LauncherDigests"],
		pins: d["ProductionPinsPath"], managed: d["ManagedConfig"], instances: d["LauncherInstances"],
		exes:     []string{d["DaemonExe"], d["HolderExe"], d["LauncherExe"], d["HomeExe"], d["ProbeExe"], d["HookExe"], d["DeskExe"]},
		homeUnit: d["HomeUnit"], launcherUnit: d["LauncherUnit"], daemonUnit: d["DaemonUnit"],
		startWords: devLaunchDeployStartWords(t),
		fields:     d,
	}
}

// devLaunchDeployIsDev reports whether the executable is one of the four dev
// ones (the first four of the order).
func devLaunchDeployIsDev(n devLaunchDeployNames, name string) bool {
	return slices.Index(n.exes, name) >= 0 && slices.Index(n.exes, name) < 4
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

func devLaunchDeployWrite(t *testing.T, p string, b []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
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
		devLaunchDeploySetExe(f, name, devLaunchDeployGoodBody(f.n, name, ""))
	}
	// The helper's copy.
	f.helper = filepath.Join(base, "helper", "deploy-root.sh")
	devLaunchDeployWrite(t, f.helper, devLaunchDeployRead(t, filepath.Join(root(t), devLaunchDeployHelper)), 0o755)
	return f
}

// devLaunchDeployKitStubs writes the stubs deploy.sh's --run meets: ssh and
// scp, which record their arguments and answer from the control folder, git,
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
case $last in check) k=preflight ;; install) k=install ;; *) k=stage ;; esac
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
		case i < 4:
			dst = "build/devlaunch/" + name
		case i == 4:
			dst = "build/" + name
		case i == 5:
			continue // the hook is go-tool.sh's
		default:
			dst = "build/desk/" + name
		}
		fmt.Fprintf(&mk, "cp -- 'CTL/exe/%s' \"$d/%s\" && chmod 755 \"$d/%s\" || exit 1\n", name, dst, dst)
	}
	devLaunchDeployStub(f, "make", mk.String())

	// The sample tree git archive gives: a fake scripts/go-tool.sh that writes
	// its -o file from the control folder.
	gotool := strings.NewReplacer("CTL", f.ctl, "LOG", f.logf, "HOOK", f.n.exes[5]).Replace(`#!/bin/sh
printf 'go-tool %s\n' "$*" >> 'LOG'
o=
while [ $# -gt 0 ]; do [ "$1" != -o ] || o=$2; shift; done
cp -- 'CTL/exe/HOOK' "$o" && chmod 755 "$o"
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
// the dev tag line, a shared one none. The tags line comes after an exit.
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

// hashes are the sha256 of the seven executables, in order.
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

// run runs a script with the fixture's PATH alone and returns its output and
// exit status.
func devLaunchDeployRunScript(f *devLaunchDeployFix, script string, args ...string) (string, int) {
	f.t.Helper()
	cmd := exec.Command(testShPath, append([]string{script}, args...)...)
	cmd.Dir = f.cwd
	cmd.Env = []string{"PATH=" + f.tools, "HOME=" + f.cwd, "LC_ALL=C", "TMPDIR=" + f.tmp}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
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
	case <-time.After(120 * time.Second):
		_ = cmd.Process.Kill()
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
	devLaunchDeployCtlFile(f, "preflight.out", "helper-sha256 "+devLaunchDeployHelperSha(f)+"\ncheck: ok\n")
	devLaunchDeployCtlFile(f, "preflight.rc", "0")
}

// installReply is a good install reply with this waiver line.
func devLaunchDeployInstallReply(f *devLaunchDeployFix, waiverLine string) string {
	var b strings.Builder
	b.WriteString("helper-sha256 " + devLaunchDeployHelperSha(f) + "\ncheck: ok\n")
	for i, h := range devLaunchDeployHashes(f) {
		b.WriteString("installed " + f.n.exes[i] + " " + h + "\n")
	}
	b.WriteString("pin digests written\n" + waiverLine + "\n")
	b.WriteString("unit " + f.n.homeUnit + " inactive inactive not-active\n")
	b.WriteString("unit " + f.n.launcherUnit + " active active restarted\n")
	b.WriteString("unit " + f.n.daemonUnit + " active active restarted\n")
	b.WriteString("startline " + f.n.launcherUnit + " ok\ninstall: ok\n")
	return b.String()
}

// --- the helper's sample tree ---------------------------------------------------

// devLaunchDeployDaemon is the staged daemon of a helper case: it records its
// arguments and its standard input, prints CTL/out and exits with CTL/rc. Its
// tags line comes after its exit.
func devLaunchDeployDaemonScript(f *devLaunchDeployFix) string {
	return strings.NewReplacer("CTL", f.ctl).Replace(shStub(`#!/bin/sh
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

// tree makes the sample tree: the dev folders, a stage with the seven
// executables (the daemon the recording script) and their manifest, the units
// and journal files, and CTL/out and CTL/rc for the daemon.
func devLaunchDeployMakeTree(f *devLaunchDeployFix) {
	f.t.Helper()
	base := filepath.Join(f.ctl, "tree")
	f.rootDir, f.stageDir = filepath.Join(base, "root"), filepath.Join(base, "stage")
	for _, d := range []string{base, f.rootDir, f.stageDir} {
		if err := os.Mkdir(d, 0o700); err != nil {
			f.t.Fatal(err)
		}
	}
	devLaunchDeployMkdirs(f, f.n.lib)
	devLaunchDeployMkdirs(f, filepath.Dir(f.n.digests))
	devLaunchDeploySetExe(f, f.n.exes[0], devLaunchDeployGoodBody(f.n, f.n.exes[0], devLaunchDeployDaemonScript(f)))
	devLaunchDeployStageAll(f)
	f.unitsFile, f.journalFile = filepath.Join(f.ctl, "units"), filepath.Join(f.ctl, "journal")
	devLaunchDeployCtlFile(f, "units", f.n.homeUnit+" loaded inactive\n"+f.n.launcherUnit+" not-found inactive\n"+f.n.daemonUnit+" loaded active\n")
	devLaunchDeployCtlFile(f, "journal", f.n.startWords+" sample\n")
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
// with the executable whose hash each one pins.
func devLaunchDeployWaiverKeys(n devLaunchDeployNames) [][2]string {
	return [][2]string{{"ataniq-holder", n.exes[1]}, {"ataniq-home", n.exes[3]}, {"ataniq-hook", n.exes[5]},
		{"ataniq-launcher", n.exes[2]}, {"ataniq-probe", n.exes[4]}, {"ataniqd", n.exes[0]}}
}

// devLaunchDeployRewrite is the waiver the helper must write: old with the
// epoch raised by one and the six hash spans of builds replaced, in the key
// order, by the staged hashes. delta is added to the epoch instead of one,
// for the refused cases.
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
	for _, k := range devLaunchDeployWaiverKeys(f.n) {
		pre := `"` + k[0] + `":"`
		if !strings.HasPrefix(s[p:], pre) {
			f.t.Fatalf("builds does not hold %s next", k[0])
		}
		p += len(pre)
		s = s[:p] + devLaunchDeploySha(f.exeBody[k[1]]) + s[p+64:]
		p += 64 + len(`",`)
	}
	return []byte(s)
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

func TestDevLaunchDeploy(t *testing.T) {
	for _, c := range []struct {
		name string
		f    func(*testing.T)
	}{
		{"MarkerListIsHostlayouts", devLaunchDeployMarkerListIsHostlayouts},
		{"EachMarkerRefuses", devLaunchDeployEachMarkerRefuses},
		{"NoDevConfigRefused", devLaunchDeployNoDevConfigRefused},
		{"StageRefusals", devLaunchDeployStageRefusals},
		{"DestinationsOnlyDevLayout", devLaunchDeployDestinationsOnlyDevLayout},
	} {
		t.Run(c.name, c.f)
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

// --- the names -------------------------------------------------------------------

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

func devLaunchDeployEachMarkerRefuses(t *testing.T) {
	devLaunchDeployUnprivileged(t)
	f := devLaunchDeployNewFix(t)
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
				devLaunchDeployWrite(t, filepath.Join(p, "entry"), []byte("x"), 0o644)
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
		{"a manifest with an eighth line", func(f *devLaunchDeployFix) {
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
