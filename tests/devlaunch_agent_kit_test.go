package tests

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The dev agent kit (qualification/devlaunch/agent-kit.sh): it renders root's
// managed inputs file (version 2), its sources and a copy of the stand-in, and
// prints the root steps that provision a managed lead. These tests run its
// modes with a PATH that holds nothing but failing recording stubs of every
// program the kit must not run and recording wrappers of the plain tools, run
// its write code only through --self-test write on sample trees in temporary
// folders, and run --write in exactly one helper, where the kit refuses it at
// its first step: never a real git, runuser, install or sudo, and never a
// managed executable.

const (
	dlakScript  = "qualification/devlaunch/agent-kit.sh"
	dlakSamples = "qualification/devlaunch/agent-kit-self-test"
	dlakReadme  = "qualification/devlaunch/README.md"
	dlakNames   = "deploy/ai-host/names/dev.names"
	dlakMarker  = ".devlaunch-agent-kit-sample"
	dlakSample  = "sample"
)

// dlakForbidden are the programs the kit never runs, in any mode, and the two
// names of the managed path's executables a stub guards.
var dlakForbidden = strings.Fields("git runuser install chown chgrp systemctl systemd-run busctl loginctl sudo su setpriv ssh scp getent useradd groupadd usermod kill curl wget pasta passt bwrap ataniq-probe ataniq-canary-standin ataniqd-devlaunch ataniq-holder-devlaunch ataniq-launcher-devlaunch")

// dlakExtras are plain tools the kit does not use: a wrapper records a call of
// each, so that a call outside TOOLS shows.
var dlakExtras = strings.Fields("date base64 rm head tail grep sort uniq cut tee dirname basename ln mv touch find readlink realpath xxd od basenc cmp diff expr")

// dlakFiles are the files of the file table that the kit renders, in its
// order.
var dlakFiles = []string{"lead.json", "managed-settings.json", "instructions.md", "git-identity.config", "guard-hook", "ataniq-canary-standin"}

// dlakWho is the table of the steps of the brief: the ids in order and who
// types each.
var dlakWho = [][2]string{
	{"after", "rule"}, {"workspace", "root, lead"}, {"mirror", "root, lead"}, {"clone", "root, lead"},
	{"agent", "root, lead"}, {"inputs", "root, lead"}, {"check", "lead"}, {"prepare", "root, lead"},
	{"stamp", "root, lead"}, {"start", "rule"},
}

// dlakCodes are the refusal codes the README lists.
var dlakCodes = strings.Fields("root names usage projects project workspace upstream branch provider-host revision tool standin out production-host no-dev-config no-dev-libdir no-probe provisioned sample")

func dlakRead(t *testing.T, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root(t), rel))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func dlakSha(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// dlakNameMap is the dev names file, name to value.
func dlakNameMap(t *testing.T) map[string]string {
	t.Helper()
	m := map[string]string{}
	for _, line := range strings.Split(string(dlakRead(t, dlakNames)), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && !strings.HasPrefix(f[0], "#") {
			m[f[0]] = f[1]
		}
	}
	return m
}

// dlakLLines are the kit's own constants, `L_NAME=VALUE # SOURCE`.
func dlakLLines(t *testing.T, script string) map[string][2]string {
	t.Helper()
	m := map[string][2]string{}
	re := regexp.MustCompile(`(?m)^(L_[A-Z_]+)=(\S+) # (.+)$`)
	for _, g := range re.FindAllStringSubmatch(script, -1) {
		m[g[1]] = [2]string{g[2], g[3]}
	}
	return m
}

// dlakBlock is the text between a line `NAME='` and the next line `'`.
func dlakBlock(script, name string) []string {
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

// dlakFunc is the text of a shell function, from its first line to its closing
// brace at the start of a line.
func dlakFunc(script, name string) string {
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

// dlakQuoted is the value of a line `NAME='VALUE'` of the kit.
func dlakQuoted(t *testing.T, script, name string) string {
	t.Helper()
	g := regexp.MustCompile(`(?m)^` + name + `='([^']*)'`).FindStringSubmatch(script)
	if g == nil {
		t.Fatalf("the kit has no line %s='...'", name)
	}
	return g[1]
}

// dlakPlain is a folder of recording wrappers and failing stubs, to be the
// whole of a PATH. called holds the names of the failing stubs that ran; used
// the names of the wrappers that ran.
type dlakPlain struct{ dir, called, used string }

// dlakPath makes the PATH folder: a failing recording stub for each name of
// failing, a recording wrapper of the real program for every other name of
// wrap (the kit's TOOLS and the extras). A name of idZero makes id print 0.
func dlakPath(t *testing.T, failing []string, idZero bool) dlakPlain {
	t.Helper()
	p := dlakPlain{dir: t.TempDir(), called: filepath.Join(t.TempDir(), "called"), used: filepath.Join(t.TempDir(), "used")}
	for _, n := range failing {
		body := testShebang + "echo \"" + n + "\" >> '" + p.called + "'\nexit 97\n"
		if err := os.WriteFile(filepath.Join(p.dir, n), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tools := strings.Fields(dlakQuoted(t, string(dlakRead(t, dlakScript)), "TOOLS"))
	for _, n := range append(slices.Clone(tools), dlakExtras...) {
		if slices.Contains(failing, n) {
			continue
		}
		bin, err := exec.LookPath(n)
		if err != nil {
			continue
		}
		body := testShebang + "echo \"" + n + "\" >> '" + p.used + "'\nexec '" + bin + "' \"$@\"\n"
		if n == "id" && idZero {
			body = testShebang + "echo id >> '" + p.used + "'\necho 0\n"
		}
		if err := os.WriteFile(filepath.Join(p.dir, n), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// names reads a record file: the names it holds, one per line.
func (p dlakPlain) names(file string) []string {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	return strings.Fields(string(b))
}

// noStubCalled fails when a failing stub ran.
func (p dlakPlain) noStubCalled(t *testing.T, what string) {
	t.Helper()
	if n := p.names(p.called); len(n) != 0 {
		t.Errorf("%s ran a program it must not run: %v", what, n)
	}
}

// onlyUsed fails when a wrapper outside allowed ran.
func (p dlakPlain) onlyUsed(t *testing.T, what string, allowed ...string) {
	t.Helper()
	for _, n := range p.names(p.used) {
		if !slices.Contains(allowed, n) {
			t.Errorf("%s ran %s, which is not one of %v", what, n, allowed)
		}
	}
}

// dlakRunOpts say how a run is made.
type dlakRunOpts struct {
	script string // the script's path, default the repository's
	cwd    string
	plain  dlakPlain
}

// dlakRun runs the kit with arguments and returns its combined output and exit
// status.
func dlakRun(t *testing.T, o dlakRunOpts, args ...string) (string, int) {
	t.Helper()
	if o.script == "" {
		o.script = filepath.Join(root(t), dlakScript)
	}
	if o.cwd == "" {
		o.cwd = t.TempDir()
	}
	cmd := exec.Command(testShPath, append([]string{o.script}, args...)...)
	cmd.Dir = o.cwd
	cmd.Env = []string{"PATH=" + o.plain.dir, "TMPDIR=" + o.cwd, "HOME=" + o.cwd, "LC_ALL=C"}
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

// dlakQuiet is a PATH for a run that may use only the plain tools: every
// program the kit must not run is a failing stub.
func dlakQuiet(t *testing.T) dlakPlain {
	t.Helper()
	return dlakPath(t, dlakForbidden, false)
}

// dlakStep is one printed step: its id, who, text and the commands after it.
type dlakStep struct {
	id, who, text string
	cmds          []string
}

func dlakSteps(out string) []dlakStep {
	re := regexp.MustCompile(`^step ([a-z-]+) \(([a-z, ]+)\): (.*)$`)
	var steps []dlakStep
	for _, line := range strings.Split(out, "\n") {
		if g := re.FindStringSubmatch(line); g != nil {
			steps = append(steps, dlakStep{id: g[1], who: g[2], text: g[3]})
		} else if c, ok := strings.CutPrefix(line, "    $ "); ok && len(steps) > 0 {
			steps[len(steps)-1].cmds = append(steps[len(steps)-1].cmds, c)
		}
	}
	return steps
}

// dlakVals are the values the printed commands hold.
type dlakVals struct{ project, ws, wu, uid, gid, upstream, branch, pasta, out string }

var dlakDryVals = dlakVals{"PROJECT", "WORKSPACE", "WORKLOAD", "WORKLOAD_UID", "WORKLOAD_GID", "UPSTREAM", "BRANCH", "PASTA", "OUT"}

var dlakSampleVals = dlakVals{dlakSample, "/srv/ataniq-dev/sample", "ataniq-dev-w01", "1201", "1201", "/srv/ataniq-dev/upstream/sample.git", "develop", "/usr/bin/pasta", "OUT"}

// dlakConsts are the kit's fixed host paths and the profile's inside paths.
type dlakConsts struct{ inputs, agents, lib, probe, mirrorInside string }

func dlakConstsOf(t *testing.T) dlakConsts {
	t.Helper()
	l := dlakLLines(t, string(dlakRead(t, dlakScript)))
	n := dlakNameMap(t)
	return dlakConsts{l["L_SANDBOX_INPUTS"][0], l["L_AGENTS"][0], n["LIB_DIR"], n["LIB_DIR"] + "/" + n["PROBE_EXE"],
		dlakGoConst(t, "internal/leadsandbox/profile/inside.go", "MirrorRootInside")}
}

// dlakW is the prefix that runs a command as the workload user.
func dlakW(v dlakVals) string {
	return "runuser -u " + v.wu + " -- env -i PATH=/usr/bin:/bin HOME=/nonexistent GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null sh -c 'umask 077 && cd -- \"$0\" && exec \"$@\"' " + v.ws
}

// dlakWant is the commands of each step, as the brief's table gives them.
func dlakWant(t *testing.T, v dlakVals) map[string][]string {
	t.Helper()
	c := dlakConstsOf(t)
	w := dlakW(v)
	d := c.inputs + "/" + v.project
	src := d + "/lead.d"
	hook := c.agents + "/qargi-standin/guard-hook"
	agent := c.agents + "/standin/ataniq-canary-standin"
	six := strings.Join([]string{d + "/lead.json", src + "/managed-settings.json", src + "/instructions.md", src + "/git-identity/config", hook, agent}, " ")
	return map[string][]string{
		"after": nil,
		"workspace": {
			"mkdir -m 0700 -- " + v.ws,
			"chown -- " + v.uid + ":" + v.gid + " " + v.ws,
			w + " mkdir state run state/mirrors state/leads state/leads/lead",
		},
		"mirror": {
			w + " git clone --mirror --no-hardlinks --template= -- " + v.upstream + " state/mirrors/" + v.project + ".git",
			w + " git -C state/mirrors/" + v.project + ".git remote remove origin",
		},
		"clone": {
			w + " git clone --no-hardlinks --template= --branch " + v.branch + " -- state/mirrors/" + v.project + ".git state/leads/lead/tree",
			w + " git -C state/leads/lead/tree remote set-url origin " + c.mirrorInside + "/" + v.project + ".git",
		},
		"agent": {
			"install -d -o root -g root -m 0755 " + c.agents + " " + c.agents + "/standin " + c.agents + "/qargi-standin " + c.agents + "/tools",
			"install -o root -g root -m 0555 " + v.out + "/ataniq-canary-standin " + agent,
			"install -o root -g root -m 0555 " + v.out + "/guard-hook " + hook,
			"install -o root -g root -m 0555 " + v.pasta + " " + c.agents + "/tools/pasta",
		},
		"inputs": {
			"install -d -o root -g root -m 0755 " + c.inputs + " " + d + " " + src + " " + src + "/git-identity " + src + "/skills " + src + "/assignment " + src + "/projection",
			"install -o root -g root -m 0644 " + v.out + "/managed-settings.json " + src + "/managed-settings.json",
			"install -o root -g root -m 0644 " + v.out + "/instructions.md " + src + "/instructions.md",
			"install -o root -g root -m 0644 " + v.out + "/git-identity.config " + src + "/git-identity/config",
			"install -o root -g " + v.gid + " -m 0640 /dev/null " + d + "/lead.lock",
			"install -o root -g root -m 0644 " + v.out + "/lead.json " + d + "/lead.json",
		},
		"check": {
			"sha256sum -- " + six,
			"stat -c '%U:%G %a %n' -- " + six + " " + d + "/lead.lock",
		},
		"prepare": {w + " " + c.probe + " --managed-prepare --inputs " + d + "/lead.json"},
		"stamp":   {"install -o root -g root -m 0644 /dev/null " + d + "/lead.provisioned"},
		"start":   nil,
	}
}

// dlakCheckSteps compares printed steps with the table of the brief.
func dlakCheckSteps(t *testing.T, what string, got []dlakStep, v dlakVals) {
	t.Helper()
	want := dlakWant(t, v)
	if len(got) != len(dlakWho) {
		t.Fatalf("%s prints %d steps, want %d", what, len(got), len(dlakWho))
	}
	for i, w := range dlakWho {
		g := got[i]
		if g.id != w[0] || g.who != w[1] {
			t.Errorf("%s: step %d is %s (%s), want %s (%s)", what, i+1, g.id, g.who, w[0], w[1])
			continue
		}
		if !slices.Equal(g.cmds, want[g.id]) {
			t.Errorf("%s: the commands of %s are\n%s\nwant\n%s", what, g.id, strings.Join(g.cmds, "\n"), strings.Join(want[g.id], "\n"))
		}
	}
}

func dlakUnprivileged(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Fatal("run these tests as an unprivileged user: the kit refuses root")
	}
}

// dlakRootOpts say what a sample root lacks or holds beyond the sample.
type dlakRootOpts struct {
	noConfig, noLib, noProbe, stamp bool
	marker                          string // "file REL" or "dir REL"
}

// dlakRoot makes a sample ROOT at a physical path: the marker file, the dev
// folders, the probe, pasta and bubblewrap as empty regular files, and the
// upstream folder.
func dlakRoot(t *testing.T, at string, o dlakRootOpts) string {
	t.Helper()
	if at == "" {
		at = t.TempDir()
	}
	r, err := filepath.EvalSymlinks(at)
	if err != nil {
		t.Fatal(err)
	}
	n := dlakNameMap(t)
	mk := func(p string) {
		if err := os.MkdirAll(r+p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	touch := func(p string) {
		mk(filepath.Dir(p))
		if err := os.WriteFile(r+p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	touch("/" + dlakMarker)
	if !o.noConfig {
		mk(n["CONFIG_DIR"])
	}
	if !o.noLib {
		mk(n["LIB_DIR"])
		if !o.noProbe {
			touch(n["LIB_DIR"] + "/" + n["PROBE_EXE"])
		}
	}
	touch("/usr/bin/pasta")
	touch("/usr/bin/bwrap")
	mk(dlakSampleVals.upstream)
	if o.stamp {
		c := dlakConstsOf(t)
		touch(c.inputs + "/" + dlakSample + "/lead.provisioned")
	}
	if kind, rel, ok := strings.Cut(o.marker, " "); ok {
		if kind == "file" {
			touch("/" + rel)
		} else {
			mk("/" + rel)
			touch("/" + rel + "/entry")
		}
	}
	return r
}

// dlakSampleRun runs the sample write over a ROOT and an OUT.
func dlakSampleRun(t *testing.T, script, root_, out string) (string, int, dlakPlain) {
	t.Helper()
	p := dlakQuiet(t)
	text, code := dlakRun(t, dlakRunOpts{script: script, plain: p}, "--self-test", "write", root_, out)
	return text, code, p
}

// dlakWriteRefused runs the one live write of this file: it must be refused at
// step 1 of the kit, before anything of the host is read. The PATH has failing
// stubs of stat, ls, mkdir and cp besides the forbidden programs, so that a
// read of the host or a write shows, and OUT must not exist afterwards.
func dlakWriteRefused(t *testing.T, want string, args ...string) {
	t.Helper()
	dlakWriteRefusedAs(t, false, want, args...)
}

// dlakWriteRefusedAs is dlakWriteRefused with an id that prints 0 when asked.
func dlakWriteRefusedAs(t *testing.T, idZero bool, want string, args ...string) {
	t.Helper()
	p := dlakPath(t, append(slices.Clone(dlakForbidden), "stat", "ls", "mkdir", "cp"), idZero)
	out := filepath.Join(t.TempDir(), "out")
	text, code := dlakRun(t, dlakRunOpts{plain: p}, append([]string{"--write", out}, args...)...)
	if code != 2 || !strings.HasPrefix(text, want) {
		t.Errorf("the write with %q exited %d with %q, want exit 2 and %q", args, code, text, want)
	}
	if _, err := os.Lstat(out); err == nil {
		t.Errorf("a refused write made OUT")
	}
	p.noStubCalled(t, "the refused write")
}

// dlakLiveArgs are the arguments of a live write that the kit judges fine
// until the one under test.
func dlakLiveArgs(t *testing.T, extra ...string) []string {
	t.Helper()
	return append([]string{"--projects", filepath.Join(root(t), dlakSamples, "sample/projects"), "--project", dlakSample,
		"--upstream", dlakSampleVals.upstream}, extra...)
}

// dlakSnapshot is every path under a folder with its mode and the hash of a
// regular file.
func dlakSnapshot(t *testing.T, dir string) map[string]string {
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
			v += " " + dlakSha(b)
		}
		m[rel] = v
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// dlakTree copies the kit, its samples and the names file into a new
// repository-shaped folder and returns it.
func dlakTree(t *testing.T) string {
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
		if err := os.WriteFile(dst, dlakRead(t, rel), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	copyFile(dlakScript)
	copyFile(dlakNames)
	err = filepath.WalkDir(filepath.Join(root(t), dlakSamples), func(p string, d fs.DirEntry, err error) error {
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

// dlakGoConst is the value of a constant of a Go file, by go/parser (the
// tests do not import the package).
func dlakGoConst(t *testing.T, file, name string) string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root(t), file), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var val string
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		for i, id := range vs.Names {
			if id.Name != name || i >= len(vs.Values) {
				continue
			}
			lit, ok := vs.Values[i].(*ast.BasicLit)
			if !ok {
				t.Fatalf("%s: %s is not a literal", file, name)
			}
			val = lit.Value
			if lit.Kind == token.STRING {
				if val, err = strconv.Unquote(lit.Value); err != nil {
					t.Fatal(err)
				}
			}
			found = true
		}
		return true
	})
	if !found {
		t.Fatalf("%s has no constant %s", file, name)
	}
	return val
}

// dlakFirstRuntime is the value of the first runtime the profile lists (the
// function Runtimes returns them in order), without naming one.
func dlakFirstRuntime(t *testing.T) string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root(t), "internal/leadsandbox/profile/runtime.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var first string
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != "Runtimes" {
			continue
		}
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			if lit, ok := n.(*ast.CompositeLit); ok && len(lit.Elts) > 0 && first == "" {
				if id, ok := lit.Elts[0].(*ast.Ident); ok {
					first = id.Name
				}
			}
			return true
		})
	}
	if first == "" {
		t.Fatal("profile.Runtimes has no first element")
	}
	return dlakGoConst(t, "internal/leadsandbox/profile/runtime.go", first)
}

// dlakGolden is a file of the golden folder.
func dlakGolden(t *testing.T, name string) string {
	t.Helper()
	return string(dlakRead(t, dlakSamples+"/golden/"+name))
}

func TestDevLaunchAgentKit(t *testing.T) {
	for _, c := range []struct {
		name string
		f    func(*testing.T)
	}{
		{"DryPrintsEveryStepAndRunsNothing", dlakDry},
		{"SelfTestComputesOnly", dlakSelfTest},
		{"InputsFileIsTheDraftGolden", dlakInputsGolden},
		{"LiveProviderHostRequired", dlakProviderRequired},
		{"ReservedProviderHostRefusedForALiveFile", dlakReservedHost},
		{"GoldenKeepsAReservedHost", dlakGoldenReservedHost},
		{"AgentNeverUnderLibDir", dlakAgentNotUnderLib},
		{"ProductionMarkerRefused", dlakMarkers},
	} {
		t.Run(c.name, c.f)
	}
}

func dlakDry(t *testing.T) {
	dlakUnprivileged(t)
	p := dlakQuiet(t)
	out, code := dlakRun(t, dlakRunOpts{plain: p}, "--dry")
	if code != 0 {
		t.Fatalf("--dry exited %d:\n%s", code, out)
	}
	dlakCheckSteps(t, "--dry", dlakSteps(out), dlakDryVals)
	c := dlakConstsOf(t)
	d := c.inputs + "/PROJECT"
	lines := strings.Split(out, "\n")
	pos := -1
	for _, want := range []string{
		"file lead.json -> " + d + "/lead.json root:root 0644",
		"file managed-settings.json -> " + d + "/lead.d/managed-settings.json root:root 0644",
		"file instructions.md -> " + d + "/lead.d/instructions.md root:root 0644",
		"file git-identity.config -> " + d + "/lead.d/git-identity/config root:root 0644",
		"file guard-hook -> " + c.agents + "/qargi-standin/guard-hook root:root 0555",
		"file ataniq-canary-standin -> " + c.agents + "/standin/ataniq-canary-standin root:root 0555",
		"made lead.lock -> " + d + "/lead.lock root:WORKLOAD_GID 0640",
		"made lead.provisioned -> " + d + "/lead.provisioned root:root 0644",
	} {
		i := slices.Index(lines, want)
		if i < 0 || i < pos {
			t.Errorf("the file table lacks %q or has it out of order", want)
		}
		pos = i
	}
	if n := p.names(p.used); !slices.Equal(n, []string{"id"}) {
		t.Errorf("--dry ran %v, want only id", n)
	}
	p.noStubCalled(t, "--dry")
}

func dlakSelfTest(t *testing.T) {
	dlakUnprivileged(t)
	script := string(dlakRead(t, dlakScript))
	tools := strings.Fields(dlakQuoted(t, script, "TOOLS"))
	p := dlakQuiet(t)
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	kitDir := filepath.Join(root(t), "qualification/devlaunch")
	before, beforeTmp := dlakSnapshot(t, kitDir), dlakSnapshot(t, cwd)
	out, code := dlakRun(t, dlakRunOpts{plain: p, cwd: cwd}, "--self-test")
	if code != 0 {
		t.Fatalf("--self-test exited %d:\n%s", code, out)
	}
	last := out[strings.LastIndex(strings.TrimRight(out, "\n"), "\n")+1:]
	g := regexp.MustCompile(`^agent-kit\.sh self-test: (\d+) checks passed\n?$`).FindStringSubmatch(last)
	if g == nil {
		t.Fatalf("the last line is %q", last)
	}
	n, _ := strconv.Atoi(g[1])
	goldens, _ := os.ReadDir(filepath.Join(root(t), dlakSamples, "golden"))
	bads, _ := os.ReadDir(filepath.Join(root(t), dlakSamples, "bad"))
	if n < len(goldens)+len(bads) || len(bads) < 20 {
		t.Errorf("%d checks for %d goldens and %d bad cases", n, len(goldens), len(bads))
	}
	p.onlyUsed(t, "--self-test", tools...)
	p.noStubCalled(t, "--self-test")
	if !maps.Equal(dlakSnapshot(t, kitDir), before) {
		t.Errorf("--self-test changed the kit's folder")
	}
	if !maps.Equal(dlakSnapshot(t, cwd), beforeTmp) {
		t.Errorf("--self-test changed the folder it ran in")
	}
}

func dlakInputsGolden(t *testing.T) {
	dlakUnprivileged(t)
	r := dlakRoot(t, "", dlakRootOpts{})
	out := filepath.Join(r, "out")
	text, code, p := dlakSampleRun(t, "", r, out)
	if code != 0 {
		t.Fatalf("the sample write exited %d:\n%s", code, text)
	}
	if !strings.HasSuffix(text, "write: ok\n") {
		t.Errorf("the sample write does not end with write: ok")
	}
	for _, f := range dlakFiles {
		if !strings.Contains(text, "wrote "+f+" sha256 ") {
			t.Errorf("the sample write does not say it wrote %s", f)
		}
	}
	for _, f := range dlakFiles[:5] {
		got, err := os.ReadFile(filepath.Join(out, f))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != dlakGolden(t, f) {
			t.Errorf("OUT/%s differs from its golden", f)
		}
	}
	lead, err := os.ReadFile(filepath.Join(out, "lead.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(lead, []byte("\n")) != 1 || !bytes.HasSuffix(lead, []byte("}\n")) {
		t.Errorf("lead.json is not one line with one final LF")
	}
	for _, want := range []string{`"version":2`, `"canary":false`} {
		if !bytes.Contains(lead, []byte(want)) {
			t.Errorf("lead.json lacks %s", want)
		}
	}
	dec := json.NewDecoder(bytes.NewReader(lead))
	var keys []string
	if _, err := dec.Token(); err != nil {
		t.Fatal(err)
	}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k.(string))
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(keys, strings.Fields("version project layout_role workspace inputs agent profile_digest card")) {
		t.Errorf("the members of lead.json are %v, with the card last", keys)
	}
	digest := regexp.MustCompile(`(?m)^K_PROFILE_DIGEST=([0-9a-f]{64})$`).FindStringSubmatch(string(dlakRead(t, dlakScript)))
	if digest == nil || !bytes.Contains(lead, []byte(`"profile_digest":"`+digest[1]+`","card":`)) {
		t.Errorf("lead.json's profile_digest is not the kit's K_PROFILE_DIGEST")
	}
	standin, err := os.ReadFile(filepath.Join(out, "ataniq-canary-standin"))
	if err != nil || !bytes.Equal(standin, dlakRead(t, dlakSamples+"/sample/standin")) {
		t.Errorf("OUT/ataniq-canary-standin is not the sample's stand-in: %v", err)
	}
	var sums strings.Builder
	for _, f := range dlakFiles {
		b, err := os.ReadFile(filepath.Join(out, f))
		if err != nil {
			t.Fatal(err)
		}
		sums.WriteString(dlakSha(b) + "  " + f + "\n")
	}
	if got, _ := os.ReadFile(filepath.Join(out, "SHA256SUMS")); string(got) != sums.String() || sums.String() != dlakGolden(t, "SHA256SUMS") {
		t.Errorf("SHA256SUMS is not the hashes of the files in the table's order, as the golden holds them")
	}
	steps, _ := os.ReadFile(filepath.Join(out, "STEPS"))
	if strings.ReplaceAll(string(steps), out, "OUT") != dlakGolden(t, "STEPS") {
		t.Errorf("STEPS differs from its golden")
	}
	for _, f := range append(slices.Clone(dlakFiles), "SHA256SUMS", "STEPS") {
		if info, err := os.Stat(filepath.Join(out, f)); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("OUT/%s is not mode 0600: %v %v", f, info, err)
		}
	}
	if info, err := os.Stat(out); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("OUT is not mode 0700: %v %v", info, err)
	}
	p.noStubCalled(t, "the sample write")
}

func dlakProviderRequired(t *testing.T) {
	dlakUnprivileged(t)
	dlakWriteRefused(t, "refused: usage", dlakLiveArgs(t)...)
	dlakWriteRefused(t, "refused: usage", dlakLiveArgs(t, "--provider-host", "")...)
}

func dlakReservedHost(t *testing.T) {
	dlakUnprivileged(t)
	for _, h := range []string{"api.provider.invalid", "a.b.test", "api.example", "x.localhost", "invalid", "localhost"} {
		dlakWriteRefused(t, "refused: provider-host reserved", dlakLiveArgs(t, "--provider-host", h)...)
	}
}

func dlakGoldenReservedHost(t *testing.T) {
	dlakUnprivileged(t)
	var lead struct {
		Inputs struct {
			ProviderHost string `json:"provider_host"`
		} `json:"inputs"`
	}
	if err := json.Unmarshal([]byte(dlakGolden(t, "lead.json")), &lead); err != nil || !strings.HasSuffix(lead.Inputs.ProviderHost, ".invalid") {
		t.Errorf("the golden's provider_host is %q: %v", lead.Inputs.ProviderHost, err)
	}
	args := strings.Split(strings.TrimRight(string(dlakRead(t, dlakSamples+"/sample/args")), "\n"), "\n")
	i := slices.Index(args, "--provider-host")
	if i < 0 || i+1 >= len(args) || !strings.HasSuffix(args[i+1], ".invalid") {
		t.Errorf("the sample's provider host does not end in .invalid")
	}
	r := dlakRoot(t, "", dlakRootOpts{})
	if text, code, _ := dlakSampleRun(t, "", r, filepath.Join(r, "out")); code != 0 {
		t.Errorf("the sample write does not take it: exit %d:\n%s", code, text)
	}
}

// dlakUnder reports whether p is dir or lies below it.
func dlakUnder(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

func dlakAgentNotUnderLib(t *testing.T) {
	dlakUnprivileged(t)
	c := dlakConstsOf(t)
	devTable := deskKitLayoutFields(t, "internal/hostlayout/layout_devlaunch.go", "dev")
	prodTable := deskKitLayoutFields(t, "internal/hostlayout/production.go", "production")
	if c.agents != devTable["AgentsDir"] || c.inputs != devTable["SandboxInputs"] {
		t.Errorf("the kit's paths %q %q are not the dev table's %q %q", c.agents, c.inputs, devTable["AgentsDir"], devTable["SandboxInputs"])
	}
	for _, lib := range []string{devTable["LibDir"], prodTable["LibDir"], c.lib} {
		if lib == "" || dlakUnder(c.agents, lib) || dlakUnder(lib, c.agents) {
			t.Errorf("the agents folder %s is equal to, below or above the executable folder %q", c.agents, lib)
		}
	}
	out, _ := dlakRun(t, dlakRunOpts{plain: dlakQuiet(t)}, "--dry")
	var dests []string
	for _, s := range dlakSteps(out) {
		for _, cmd := range s.cmds {
			f := strings.Fields(cmd)
			if len(f) == 0 || f[0] == "runuser" {
				continue
			}
			var rest []string
			dirs := false
			for i := 1; i < len(f); i++ {
				switch f[i] {
				case "-d":
					dirs = true
				case "-o", "-g", "-m", "-c":
					i++
				case "--":
				default:
					rest = append(rest, f[i])
				}
			}
			switch {
			case f[0] == "install" && dirs, f[0] == "mkdir", f[0] == "chown":
				if f[0] == "chown" {
					rest = rest[1:]
				}
				dests = append(dests, rest...)
				if s.id == "agent" && f[0] == "install" {
					for _, d := range rest {
						if !dlakUnder(d, c.agents) {
							t.Errorf("the agent step makes %s outside the agents folder", d)
						}
					}
				}
			case f[0] == "install" && len(rest) > 0:
				d := rest[len(rest)-1]
				dests = append(dests, d)
				if s.id == "agent" && !dlakUnder(d, c.agents) {
					t.Errorf("the agent step installs %s outside the agents folder", d)
				}
			}
		}
	}
	for _, d := range dests {
		for _, lib := range []string{devTable["LibDir"], prodTable["LibDir"]} {
			if dlakUnder(d, lib) {
				t.Errorf("a printed destination %s lies at or below %s", d, lib)
			}
		}
	}
	var golden struct {
		Inputs struct {
			Sources struct {
				AgentInstall string `json:"agent_install"`
			} `json:"sources"`
		} `json:"inputs"`
		Agent struct {
			HostPath string `json:"host_path"`
		} `json:"agent"`
	}
	if err := json.Unmarshal([]byte(dlakGolden(t, "lead.json")), &golden); err != nil {
		t.Fatal(err)
	}
	if !dlakUnder(golden.Agent.HostPath, c.agents) || !dlakUnder(golden.Inputs.Sources.AgentInstall, c.agents) {
		t.Errorf("the golden's agent %q and install %q do not lie below %s", golden.Agent.HostPath, golden.Inputs.Sources.AgentInstall, c.agents)
	}
}

// dlakMarkerRows are the rows of the kit's marker list: "file REL" or "dir REL".
func dlakMarkerRows(t *testing.T) []string {
	t.Helper()
	var rows []string
	for _, l := range dlakBlock(string(dlakRead(t, dlakScript)), "L_MARKERS") {
		if strings.TrimSpace(l) != "" {
			rows = append(rows, l)
		}
	}
	if len(rows) < 9 {
		t.Fatalf("the kit's marker list has %d rows", len(rows))
	}
	return rows
}

func dlakMarkers(t *testing.T) {
	dlakUnprivileged(t)
	for _, row := range dlakMarkerRows(t) {
		r := dlakRoot(t, "", dlakRootOpts{marker: row})
		out := filepath.Join(r, "out")
		text, code, p := dlakSampleRun(t, "", r, out)
		rel := strings.Fields(row)[1]
		if code != 2 || !strings.HasPrefix(text, "refused: production-host "+rel) {
			t.Errorf("a root holding %q: exit %d, %q", row, code, text)
		}
		if _, err := os.Lstat(out); err == nil {
			t.Errorf("a root holding %q: OUT was made", row)
		}
		p.noStubCalled(t, "the marker refusal")
	}
}
