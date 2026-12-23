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

	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
)

// The dev agent kit (qualification/devlaunch/agent-kit.sh): it renders root's
// managed inputs file (version 3), its sources and a copy of the stand-in, and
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
var dlakExtras = strings.Fields("date base64 rm head tail grep sort uniq cut tee dirname basename ln mv touch readlink realpath xxd od basenc cmp diff expr")

// dlakFiles are the files of the file table that the kit renders, in its
// order.
func dlakFiles(manifestSHA string) []string {
	return []string{"lead.json", "managed-settings.json", "instructions.md", "lead.skills.json",
		"skills/sets/" + manifestSHA + "/standin/SKILL.md", "git-identity.config", "guard-hook", "ataniq-canary-standin"}
}

func dlakGoldenFiles(t *testing.T) []string {
	t.Helper()
	return dlakFiles(dlakSha(dlakRead(t, dlakSamples+"/golden/lead.skills.json")))
}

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
	insTree := src + "/skills/INSTRUCTION_SHA256"
	sets := insTree + "/sets"
	set := sets + "/MANIFEST_SHA256"
	packs := set + "/packs"
	skill := packs + "/standin/SKILL.md"
	manifest := set + "/lead.skills.json"
	files := strings.Join([]string{d + "/lead.json", src + "/managed-settings.json", set + "/instructions.md", manifest, skill, src + "/git-identity/config", hook, agent}, " ")
	return map[string][]string{
		"after": nil,
		"workspace": {
			"mkdir -m 0700 -- " + v.ws,
			"chown -- " + v.uid + ":" + v.gid + " " + v.ws,
			w + " mkdir state run state/mirrors state/leads state/leads/lead state/mailbox state/mailbox/lead state/pub state/pub/" + v.project,
		},
		"mirror": {
			w + " git clone --mirror --no-hardlinks --template= -- " + v.upstream + " state/mirrors/" + v.project + ".git",
			w + " git -C state/mirrors/" + v.project + ".git remote remove origin",
		},
		"clone": {
			w + " git clone --no-hardlinks --template= --branch " + v.branch + " -- state/mirrors/" + v.project + ".git state/leads/lead/tree",
			w + " git -C state/leads/lead/tree remote set-url origin " + c.mirrorInside + "/" + v.project + ".git",
			w + " mkdir state/leads/lead/tree/.git/info",
			w + " touch state/leads/lead/tree/.git/info/exclude",
		},
		"agent": {
			"install -d -o root -g root -m 0755 " + c.agents + " " + c.agents + "/standin " + c.agents + "/qargi-standin " + c.agents + "/tools",
			"install -o root -g root -m 0555 " + v.out + "/ataniq-canary-standin " + agent,
			"install -o root -g root -m 0555 " + v.out + "/guard-hook " + hook,
			"install -o root -g root -m 0555 " + v.pasta + " " + c.agents + "/tools/pasta",
		},
		"inputs": {
			"install -d -o root -g root -m 0755 " + c.inputs + " " + d + " " + src + " " + src + "/git-identity " + src + "/assignment " + src + "/projection",
			"install -o root -g root -m 0644 " + v.out + "/managed-settings.json " + src + "/managed-settings.json",
			"test ! -L " + src + "/skills && test ! -L " + insTree + " && test ! -L " + sets + " && install -d -o root -g root -m 0555 " + src + "/skills " + insTree + " " + sets,
			"stage=$(mktemp -d -- " + sets + "/.new.XXXXXXXX)",
			`install -d -o root -g root -m 0555 "$stage/packs" "$stage/packs/standin"`,
			"install -T -o root -g root -m 0444 " + v.out + `/skills/sets/MANIFEST_SHA256/standin/SKILL.md "$stage/packs/standin/SKILL.md"`,
			"install -T -o root -g root -m 0444 " + v.out + `/instructions.md "$stage/instructions.md"`,
			"install -T -o root -g root -m 0444 " + v.out + `/lead.skills.json "$stage/lead.skills.json"`,
			`(cd -- "$stage" && printf '%s\n' 'SKILL_SHA256  packs/standin/SKILL.md' 'MANIFEST_SHA256  lead.skills.json' 'INSTRUCTION_SHA256  instructions.md' | sha256sum --check --status)`,
			`chmod 0555 -- "$stage" && mv -nT -- "$stage" ` + set,
			`if test -d "$stage"; then rm -r -- "$stage"; fi`,
			"test ! -L " + set + " && cmp -s -- " + v.out + "/instructions.md " + set + "/instructions.md && cmp -s -- " + v.out + "/lead.skills.json " + manifest + " && diff -qr --no-dereference -- " + v.out + "/skills/sets/MANIFEST_SHA256 " + packs + " >/dev/null 2>&1 || { echo 'skill generation differs' >&2; false; }",
			"install -o root -g root -m 0644 " + v.out + "/git-identity.config " + src + "/git-identity/config",
			"install -o root -g " + v.gid + " -m 0640 /dev/null " + d + "/lead.lock",
			"install -o root -g root -m 0644 " + v.out + "/lead.json " + d + "/lead.json",
		},
		"check": {
			"sha256sum -- " + files,
			"stat -c '%U:%G %a %n' -- " + files + " " + d + "/lead.lock",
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
		{"RequiredStateBindSources", dlakRequiredStateBindSources},
		{"RenderGateDirIsTheDevGateFolder", dlakRenderGateDir},
		{"LiveProviderHostRequired", dlakProviderRequired},
		{"ReservedProviderHostRefusedForALiveFile", dlakReservedHost},
		{"GoldenKeepsAReservedHost", dlakGoldenReservedHost},
		{"AgentNeverUnderLibDir", dlakAgentNotUnderLib},
		{"ProductionMarkerRefused", dlakMarkers},
		{"DeployRootUntouched", dlakDeployRootUntouched},
		{"LockIsRootsWithTheWorkloadGroup", dlakLock},
		{"PrepareStepIsTheGolden", dlakPrepareGolden},
		{"PrepareRunsAsTheWorkloadUser", dlakPrepareUser},
		{"StampWrittenLast", dlakStamp},
		{"AgentsDocNamesTheSafeModes", dlakDocSafeModes},
		{"AgentsDocSaysWhoTypesTheRootSteps", dlakDocWho},
		{"RefusesRoot", dlakRefusesRoot},
		{"NamesFromHostlayout", dlakNamesFromHostlayout},
		{"MissingDevFoldersRefused", dlakMissingFolders},
		{"AlreadyProvisionedRefused", dlakProvisioned},
		{"OutRules", dlakOutRules},
		{"PhysicalOutIsPrintable", dlakPhysicalOutPrintable},
		{"BadCasesRefused", dlakBadCases},
		{"NeverRunsTheAgentOrAManagedExecutable", dlakNeverRuns},
		{"WhoTableAgrees", dlakWhoTable},
		{"FixedValuesAreTheProfiles", dlakFixedValues},
		{"ReadmeSection", dlakReadmeSection},
		{"ShellSyntax", dlakShellSyntax},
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
		"file instructions.md -> " + d + "/lead.d/skills/INSTRUCTION_SHA256/sets/MANIFEST_SHA256/instructions.md root:root 0444",
		"file lead.skills.json -> " + d + "/lead.d/skills/INSTRUCTION_SHA256/sets/MANIFEST_SHA256/lead.skills.json root:root 0444",
		"file skills/sets/MANIFEST_SHA256/standin/SKILL.md -> " + d + "/lead.d/skills/INSTRUCTION_SHA256/sets/MANIFEST_SHA256/packs/standin/SKILL.md root:root 0444",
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
	files := dlakGoldenFiles(t)
	for _, f := range files {
		if !strings.Contains(text, "wrote "+f+" sha256 ") {
			t.Errorf("the sample write does not say it wrote %s", f)
		}
	}
	for _, f := range files[:len(files)-1] {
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
	for _, want := range []string{`"version":3`, `"canary":false`} {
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
	if !slices.Equal(keys, strings.Fields("version project layout_role workspace inputs agent profile_digest card skills")) {
		t.Errorf("the members of lead.json are %v, want the card followed by the skills pins", keys)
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
	for _, f := range files {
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
	for _, f := range append(files, "SHA256SUMS", "STEPS") {
		if info, err := os.Lstat(filepath.Join(out, f)); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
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

// The managed inputs file the kit renders names the render gate folder: its
// sources.render_gate_dir is dev.names' RENDER_RUN, the dev column's
// RenderSocketDir, the folder the holder of a managed start pins it to, and
// the kit reads that name from dev.names, never from a constant of its own.
// The profile digest the kit pins is the one with that row, which
// internal/leadholder/sandboxstart holds to ProfileDigest.
func dlakRenderGateDir(t *testing.T) {
	dlakUnprivileged(t)
	var lead struct {
		Inputs struct {
			Canary  bool              `json:"canary"`
			Sources map[string]string `json:"sources"`
		} `json:"inputs"`
	}
	if err := json.Unmarshal([]byte(dlakGolden(t, "lead.json")), &lead); err != nil {
		t.Fatal(err)
	}
	dev := deskKitLayoutFields(t, "internal/hostlayout/layout_devlaunch.go", "dev")
	got, ok := lead.Inputs.Sources["render_gate_dir"]
	if !ok || got == "" || got != dlakNameMap(t)["RENDER_RUN"] || got != dev["RenderSocketDir"] {
		t.Errorf("the golden's render_gate_dir is %q (present %v), want dev.names RENDER_RUN %q, the dev RenderSocketDir %q", got, ok, dlakNameMap(t)["RENDER_RUN"], dev["RenderSocketDir"])
	}
	if lead.Inputs.Canary {
		t.Errorf("the golden is a canary's file, which may not name the render gate")
	}
	script := string(dlakRead(t, dlakScript))
	if !slices.Contains(strings.Fields(dlakQuoted(t, script, "NAMES_WANT")), "RENDER_RUN") {
		t.Errorf("the kit's NAMES_WANT lacks RENDER_RUN")
	}
	if strings.Contains(script, dev["RenderSocketDir"]) {
		t.Errorf("the kit holds the gate folder %s as a constant of its own", dev["RenderSocketDir"])
	}
	if !strings.Contains(script, `"render_gate_dir":"%s"`) || !strings.Contains(script, `"$N_RENDER_RUN")`) {
		t.Errorf("the kit does not render render_gate_dir from N_RENDER_RUN")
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

func dlakDeployRootUntouched(t *testing.T) {
	c := dlakConstsOf(t)
	kit := string(dlakRead(t, dlakScript))
	for _, f := range []string{"qualification/devlaunch/deploy-root.sh", "qualification/devlaunch/deploy.sh"} {
		text := string(dlakRead(t, f))
		for _, bad := range []string{"agent-kit", "standin", c.agents, c.inputs} {
			if strings.Contains(text, bad) {
				t.Errorf("%s names %q", f, bad)
			}
		}
	}
	if strings.Contains(kit, "ataniq-devlaunch-deploy") {
		t.Errorf("the kit names the deploy helper")
	}
	helper := string(dlakRead(t, "qualification/devlaunch/deploy-root.sh"))
	if b := dlakBlock(kit, "L_MARKERS"); len(b) == 0 || !slices.Equal(b, dlakBlock(helper, "L_MARKERS")) {
		t.Errorf("the kit's L_MARKERS block is not the helper's")
	}
	if f := dlakFunc(kit, "marker_hit"); f == "" || f != dlakFunc(helper, "marker_hit") {
		t.Errorf("the kit's marker_hit is not the helper's")
	}
	if !strings.Contains(kit, "# markers: hostlayout dev CheckHost, in its order\nL_MARKERS='") {
		t.Errorf("the kit's marker list lacks the helper's comment line")
	}
}

// dlakGoldenSteps are the steps of the golden STEPS file.
func dlakGoldenSteps(t *testing.T) []dlakStep { return dlakSteps(dlakGolden(t, "STEPS")) }

// Check the printed commands against the bind table the golden lead needs.
// The mirror comes from git clone and prepare copies the protected git paths.
// Every other required read-only state source must be made by the workload user.
func dlakRequiredStateBindSources(t *testing.T) {
	var lead struct {
		Workspace string
		Inputs    struct {
			Project                        string
			Role                           string `json:"layout_role"`
			StateRoot                      string `json:"state_root"`
			RuntimeRoot                    string `json:"runtime_root"`
			Runtime                        profile.Runtime
			RuntimeVersion                 string `json:"runtime_version"`
			Executables, Sources, Terminal map[string]string
			NeverMounted                   []string `json:"never_mounted"`
		}
	}
	if err := json.Unmarshal([]byte(dlakGolden(t, "lead.json")), &lead); err != nil {
		t.Fatal(err)
	}
	in := lead.Inputs
	src := in.Sources
	bound := filepath.Join(in.RuntimeRoot, "leads", in.Role, "bound")
	p := profile.Inputs{
		StateRoot: in.StateRoot, Role: in.Role, Project: in.Project,
		Runtime: in.Runtime, RuntimeVersion: in.RuntimeVersion, Identity: profile.IdentityRoot,
		AgentInstall: src["agent_install"], ProbeBinary: in.Executables["probe"],
		SpecDir: filepath.Join(bound, "spec"), ResolvConf: filepath.Join(bound, "resolv.conf"),
		ManagedSettings: src["managed_settings"], ManagedSettingsSHA256: src["managed_settings_sha256"],
		LeadSkills: src["lead_skills"], InstructionFile: src["instruction_file"], GitIdentityDir: src["git_identity_dir"],
		QargiInstall: src["qargi_install"], QargiRecordsInside: src["qargi_records_inside"],
		AssignmentDir: src["assignment_dir"], ProjectionDir: src["projection_dir"],
		Term: in.Terminal["term"], NeverMounted: in.NeverMounted,
	}
	p.GitMeta = p.Layout().GitMeta()
	binds, err := p.Binds()
	if err != nil {
		t.Fatal(err)
	}
	made := map[string]bool{}
	for _, rel := range profile.GitReadOnlyRel() {
		made[profile.GitMetaSource(p.GitMeta, rel)] = true
	}
	for _, step := range dlakGoldenSteps(t) {
		if step.id == "prepare" {
			break
		}
		for _, cmd := range step.cmds {
			args, ok := strings.CutPrefix(cmd, dlakW(dlakSampleVals)+" ")
			if !ok {
				continue
			}
			if paths, ok := strings.CutPrefix(args, "mkdir "); ok {
				for _, dir := range strings.Fields(paths) {
					made[filepath.Join(lead.Workspace, dir)] = true
				}
			} else if strings.HasPrefix(args, "git clone --mirror ") {
				fields := strings.Fields(args)
				made[filepath.Join(lead.Workspace, fields[len(fields)-1])] = true
			}
		}
	}
	for _, b := range binds {
		if b.Kind == profile.KindRoBind && !b.Optional && dlakUnder(b.Source, in.StateRoot) && !made[b.Source] {
			t.Errorf("no provisioning step creates the required %s bind source %s", b.SourceRole, b.Source)
		}
	}
}

func dlakLock(t *testing.T) {
	c := dlakConstsOf(t)
	devTable := deskKitLayoutFields(t, "internal/hostlayout/layout_devlaunch.go", "dev")
	steps := dlakGoldenSteps(t)
	lock := devTable["SandboxInputs"] + "/" + dlakSample + "/lead.lock"
	want := "install -o root -g 1201 -m 0640 /dev/null " + lock
	named := 0
	for _, s := range steps {
		for _, cmd := range s.cmds {
			if strings.Contains(cmd, "lead.lock") {
				named++
				if s.id == "check" {
					continue
				}
				if s.id != "inputs" || cmd != want {
					t.Errorf("step %s names the lock in %q, want only %q in inputs", s.id, cmd, want)
				}
			}
		}
	}
	if named == 0 {
		t.Errorf("no step installs the lock")
	}
	if dlakUnder(lock, dlakSampleVals.ws) || dlakUnder(c.inputs, dlakSampleVals.ws) {
		t.Errorf("the lock lies in the workspace")
	}
	if strings.Contains(dlakGolden(t, "lead.json"), "lead.lock") {
		t.Errorf("lead.json names the lock")
	}
}

func dlakStepByID(steps []dlakStep, id string) dlakStep {
	for _, s := range steps {
		if s.id == id {
			return s
		}
	}
	return dlakStep{}
}

func dlakPrepareGolden(t *testing.T) {
	c := dlakConstsOf(t)
	var argv []string
	for _, l := range strings.Split(strings.TrimRight(string(dlakRead(t, "internal/managedprovision/testdata/prepare-argv.golden")), "\n"), "\n") {
		switch l {
		case "@PROBE@":
			l = c.probe
		case "@INPUTS@":
			l = c.inputs + "/" + dlakSample + "/lead.json"
		}
		argv = append(argv, l)
	}
	if len(argv) != 4 {
		t.Fatalf("the golden has %d lines", len(argv))
	}
	p := dlakStepByID(dlakGoldenSteps(t), "prepare")
	if len(p.cmds) != 1 || !strings.HasSuffix(p.cmds[0], " "+strings.Join(argv, " ")) {
		t.Errorf("the prepare step is %q, want it to end with %q", p.cmds, strings.Join(argv, " "))
	}
	if !strings.Contains(p.text, "It must print one line and exit 0") {
		t.Errorf("the prepare step does not say what it must print")
	}
}

func dlakPrepareUser(t *testing.T) {
	steps := dlakGoldenSteps(t)
	p := dlakStepByID(steps, "prepare")
	if len(p.cmds) != 1 || !strings.HasPrefix(p.cmds[0], "runuser -u ataniq-dev-w01 -- env -i ") {
		t.Fatalf("the prepare command is %q", p.cmds)
	}
	cmd := p.cmds[0]
	ws := dlakSampleVals.ws
	if !strings.Contains(cmd, `sh -c 'umask 077 && cd -- "$0" && exec "$@"' `+ws+" ") || strings.Index(cmd, "cd --") > strings.Index(cmd, "--managed-prepare") {
		t.Errorf("the prepare command does not change to the workspace before it runs the probe")
	}
	for _, s := range steps {
		for _, c := range s.cmds {
			for _, bad := range []string{"sudo", "runuser -u root", " -u 0 "} {
				if strings.Contains(c, bad) {
					t.Errorf("step %s holds %q", s.id, bad)
				}
			}
		}
	}
	idx := func(id string) int {
		for i, s := range steps {
			if s.id == id {
				return i
			}
		}
		return -1
	}
	if !(idx("inputs") < idx("check") && idx("check") < idx("prepare") && idx("prepare") < idx("stamp")) {
		t.Errorf("prepare is not after inputs and check and before stamp")
	}
}

func dlakStamp(t *testing.T) {
	steps := dlakGoldenSteps(t)
	last := -1
	for i, s := range steps {
		if len(s.cmds) > 0 {
			last = i
		}
	}
	if last < 0 || steps[last].id != "stamp" || steps[len(steps)-1].id != "start" || last != len(steps)-2 {
		t.Fatalf("the stamp is not the last step with a command, followed only by start")
	}
	for _, s := range steps {
		for _, c := range s.cmds {
			if strings.Contains(c, "lead.provisioned") && s.id != "stamp" {
				t.Errorf("step %s names the stamp", s.id)
			}
		}
	}
	if !strings.Contains(steps[last].text, "only after prepare exited 0") || len(steps[last].cmds) != 1 {
		t.Errorf("the stamp step does not say it follows a successful prepare: %q", steps[last].text)
	}
}

func dlakDocSafeModes(t *testing.T) {
	row := instructionRow(t, "qualification/devlaunch/agent-kit.sh")
	requireAgentModeDeclaration(t, row, "`--dry` or `--self-test` only, never as root")
	requirePhrases(t, row,
		"It writes into a new folder outside the checkout",
		"Lead alone runs `--write` unprivileged on the scratch machine only, never on the authority host or the AI host",
		"The kit refuses a production marker of `internal/hostlayout` or missing dev folders or probe",
		"The kit never runs as root and runs none of the printed steps",
		"It installs no file, writes no unit file, starts no unit and runs no executable of the managed path",
		"It never runs `git`, `runuser` or `install` itself",
		"Every start needs the seat decision", "`./tests/ -run DevLaunchAgentKit`", "(qualification/devlaunch/README.md#the-agent-kit)")
	forbidPhrases(t, row, strings.Fields("deploy.sh deploy-root.sh prepare.sh unitproof.sh install.sh canary-prepare.sh canary-run.sh canary-reset.sh qualify.sh ap14-level1.sh svc-users.sh desk-kit.sh scratch-seat")...)
	requirePhrases(t, string(dlakRead(t, dlakReadme)), "stand-in that `make canary-build` builds")
}

func dlakDocWho(t *testing.T) {
	const who = "on the scratch machine they are the lead's, each logged; on every other host they are the owner's hand, as root"
	const outside = "outside those printed steps no agent runs the prepare mode on a host"
	row := instructionRow(t, "qualification/devlaunch/agent-kit.sh")
	requirePhrases(t, row, "The lead types the printed root steps on scratch, each logged",
		"On every other host only the owner types them by hand as root", "The printed steps run `ataniq-probe --managed-prepare` as the workload user",
		"Outside those printed steps no agent runs the prepare mode on a host")
	forbidPhrases(t, strings.ToLower(row), "never by an agent")
	readme := string(dlakRead(t, dlakReadme))
	i := strings.Index(readme, "\n## The agent kit\n")
	if i < 0 {
		t.Fatal("the README has no section ## The agent kit")
	}
	flat := strings.Join(strings.Fields(readme[i:]), " ")
	for _, want := range []string{who, outside} {
		if !strings.Contains(flat, want) {
			t.Errorf("the README section does not say: %s", want)
		}
	}
}

func dlakRefusesRoot(t *testing.T) {
	dlakUnprivileged(t)
	dir := t.TempDir()
	for _, args := range [][]string{{"--dry"}, {"--self-test"}, {"--self-test", "case", dir}, {"--self-test", "write", dir, filepath.Join(dir, "out")}} {
		p := dlakPath(t, dlakForbidden, true)
		out, code := dlakRun(t, dlakRunOpts{plain: p}, args...)
		if code != 2 || !strings.HasPrefix(out, "refused: root") {
			t.Errorf("%v as root: exit %d, %q", args, code, out)
		}
		p.noStubCalled(t, strings.Join(args, " "))
		p.onlyUsed(t, strings.Join(args, " "), "id")
	}
	// The live write is refused as root before it reads anything.
	dlakWriteRefusedAs(t, true, "refused: root", dlakLiveArgs(t)...)
}

func dlakNamesFromHostlayout(t *testing.T) {
	dlakUnprivileged(t)
	script := string(dlakRead(t, dlakScript))
	l := dlakLLines(t, script)
	dev := deskKitLayoutFields(t, "internal/hostlayout/layout_devlaunch.go", "dev")
	if l["L_SANDBOX_INPUTS"][0] != dev["SandboxInputs"] || l["L_SANDBOX_INPUTS"][1] != "hostlayout dev SandboxInputs" ||
		l["L_AGENTS"][0] != dev["AgentsDir"] || l["L_AGENTS"][1] != "hostlayout dev AgentsDir" {
		t.Errorf("the kit's L_ lines %v are not the dev table's SandboxInputs and AgentsDir", l)
	}
	names := dlakNameMap(t)
	for _, k := range strings.Fields(dlakQuoted(t, script, "NAMES_WANT")) {
		if names[k] == "" {
			t.Errorf("the kit reads %s, which dev.names lacks", k)
		}
	}
	tree := dlakTree(t)
	kit := filepath.Join(tree, dlakScript)
	if out, code := dlakRun(t, dlakRunOpts{script: kit, plain: dlakQuiet(t)}, "--dry"); code != 0 {
		t.Fatalf("the copy of the tree does not run: %d\n%s", code, out)
	}
	namesPath := filepath.Join(tree, dlakNames)
	orig := dlakRead(t, dlakNames)
	text := string(orig)
	for name, mod := range map[string]string{
		"MODE release":    strings.Replace(text, "MODE devlaunch", "MODE release", 1),
		"no PROBE_EXE":    regexp.MustCompile(`(?m)^PROBE_EXE .*\n`).ReplaceAllString(text, ""),
		"LIB_DIR twice":   text + "LIB_DIR /usr/lib/other # kit\n",
		"a blank in it":   strings.Replace(text, "LIB_DIR /usr/lib/ataniq-devlaunch #", "LIB_DIR /usr/lib/ataniq devlaunch #", 1),
		"a name in lower": text + "lib_dir /x # kit\n",
	} {
		if mod == text {
			t.Fatalf("%s: the names file did not change", name)
		}
		if err := os.WriteFile(namesPath, []byte(mod), 0o644); err != nil {
			t.Fatal(err)
		}
		p := dlakQuiet(t)
		out, code := dlakRun(t, dlakRunOpts{script: kit, plain: p}, "--dry")
		if code != 2 || !strings.HasPrefix(out, "refused: names") {
			t.Errorf("%s: exit %d, %q", name, code, out)
		}
		p.noStubCalled(t, name)
	}
	if err := os.WriteFile(namesPath, orig, 0o644); err != nil {
		t.Fatal(err)
	}
	// An agents folder below, equal to or above the executable folder.
	for name, agents := range map[string]string{"below": "/usr/lib/ataniq-devlaunch/agents", "equal": "/usr/lib/ataniq-devlaunch", "above": "/usr/lib"} {
		mod := strings.Replace(script, "L_AGENTS="+l["L_AGENTS"][0]+" #", "L_AGENTS="+agents+" #", 1)
		if mod == script {
			t.Fatal("the L_AGENTS line did not change")
		}
		if err := os.WriteFile(kit, []byte(mod), 0o755); err != nil {
			t.Fatal(err)
		}
		out, code := dlakRun(t, dlakRunOpts{script: kit, plain: dlakQuiet(t)}, "--dry")
		if code != 2 || !strings.HasPrefix(out, "refused: names agents folder") {
			t.Errorf("an agents folder %s the executable folder: exit %d, %q", name, code, out)
		}
	}
}

func dlakMissingFolders(t *testing.T) {
	dlakUnprivileged(t)
	for _, c := range []struct {
		o    dlakRootOpts
		want string
	}{
		{dlakRootOpts{noConfig: true}, "refused: no-dev-config"},
		{dlakRootOpts{noLib: true}, "refused: no-dev-libdir"},
		{dlakRootOpts{noProbe: true}, "refused: no-probe"},
	} {
		r := dlakRoot(t, "", c.o)
		out := filepath.Join(r, "out")
		text, code, p := dlakSampleRun(t, "", r, out)
		if code != 2 || !strings.HasPrefix(text, c.want) {
			t.Errorf("%+v: exit %d, %q, want %s", c.o, code, text, c.want)
		}
		if _, err := os.Lstat(out); err == nil {
			t.Errorf("%+v: OUT was made", c.o)
		}
		p.noStubCalled(t, c.want)
	}
}

func dlakProvisioned(t *testing.T) {
	dlakUnprivileged(t)
	r := dlakRoot(t, "", dlakRootOpts{stamp: true})
	out := filepath.Join(r, "out")
	text, code, p := dlakSampleRun(t, "", r, out)
	if code != 2 || !strings.HasPrefix(text, "refused: provisioned") {
		t.Errorf("a root with the stamp: exit %d, %q", code, text)
	}
	if _, err := os.Lstat(out); err == nil {
		t.Errorf("OUT was made")
	}
	p.noStubCalled(t, "the stamp refusal")
}

func dlakOutRules(t *testing.T) {
	dlakUnprivileged(t)
	r := dlakRoot(t, "", dlakRootOpts{})
	existing := filepath.Join(r, "exists")
	if err := os.Mkdir(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	for _, c := range []struct{ name, out, want string }{
		{"exists", existing, "refused: out"},
		{"relative", "out", "refused: out"},
		{"no parent", filepath.Join(r, "missing", "out"), "refused: out"},
		{"not clean", r + "/./out", "refused: out"},
		{"not below ROOT", filepath.Join(other, "out"), "refused: sample"},
	} {
		text, code, p := dlakSampleRun(t, "", r, c.out)
		if code != 2 || !strings.HasPrefix(text, c.want) {
			t.Errorf("%s: exit %d, %q, want %s", c.name, code, text, c.want)
		}
		if ents, _ := os.ReadDir(existing); len(ents) != 0 {
			t.Errorf("%s: the existing OUT was written", c.name)
		}
		for _, p := range []string{filepath.Join(r, "missing"), filepath.Join(other, "out"), filepath.Join(r, "out")} {
			if _, err := os.Lstat(p); err == nil {
				t.Errorf("%s: %s was made", c.name, p)
			}
		}
		p.noStubCalled(t, c.name)
	}
	// The checkout rule, on a copy of the kit's tree: a ROOT inside it puts OUT
	// in the kit's own checkout.
	tree := dlakTree(t)
	inside := filepath.Join(tree, "sample-root")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	r2 := dlakRoot(t, inside, dlakRootOpts{})
	out := filepath.Join(r2, "out")
	text, code, p := dlakSampleRun(t, filepath.Join(tree, dlakScript), r2, out)
	if code != 2 || !strings.HasPrefix(text, "refused: out") || !strings.Contains(text, "checkout") {
		t.Errorf("an OUT in the checkout: exit %d, %q", code, text)
	}
	if _, err := os.Lstat(out); err == nil {
		t.Errorf("an OUT in the checkout was made")
	}
	p.noStubCalled(t, "the checkout rule")
}

// dlakPhysicalOutPrintable: OUT's text is plain, and its parent is a link below
// ROOT to a folder whose own name is not printable ASCII: the physical path is
// judged before the below-ROOT rule reads it.
func dlakPhysicalOutPrintable(t *testing.T) {
	dlakUnprivileged(t)
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(d, "r"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := dlakRoot(t, filepath.Join(d, "r"), dlakRootOpts{})
	empty := func(dir, what string) {
		t.Helper()
		if ents, err := os.ReadDir(dir); err != nil || len(ents) != 0 {
			t.Errorf("%s: %s is not an empty folder (%d entries, %v)", what, dir, len(ents), err)
		}
	}
	const refusal = "refused: out the physical path of OUT holds a blank or a control byte\n"
	for i, c := range []struct{ name, target string }{
		{"an escape", "d\x1b[31mX"},
		{"a blank", "with blank"},
		{"a tab", "t\tx"},
		{"DEL", "del\x7fx"},
		{"a byte over 127", "p\xc3\xa9x"},
	} {
		target := filepath.Join(r, c.target)
		if err := os.Mkdir(target, 0o755); err != nil {
			t.Fatal(err)
		}
		link := "link" + strconv.Itoa(i)
		if err := os.Symlink(target, filepath.Join(r, link)); err != nil {
			t.Fatal(err)
		}
		text, code, p := dlakSampleRun(t, "", r, r+"/"+link+"/out")
		if code != 2 || text != refusal {
			t.Errorf("%s: exit %d: %q", c.name, code, text)
		}
		p.noStubCalled(t, c.name)
		empty(target, c.name)
	}
	// A sibling of ROOT whose name is ROOT's and a newline: $(...) would drop
	// the newline, and the physical path would read as ROOT's own.
	nl := r + "\n"
	if err := os.Mkdir(nl, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(nl, filepath.Join(r, "nl")); err != nil {
		t.Fatal(err)
	}
	text, code, p := dlakSampleRun(t, "", r, r+"/nl/out")
	if code != 2 || text != refusal {
		t.Errorf("a newline, with ROOT the sibling that lacks it: exit %d: %q", code, text)
	}
	p.noStubCalled(t, "the newline case")
	empty(nl, "the newline case")
	if _, err := os.Lstat(filepath.Join(r, "out")); err == nil {
		t.Errorf("the newline case: %s was made", filepath.Join(r, "out"))
	}
	// A link to a plain folder still writes, through the link.
	if err := os.Mkdir(filepath.Join(r, "plain"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(r, "plain"), filepath.Join(r, "plainlink")); err != nil {
		t.Fatal(err)
	}
	text, code, p = dlakSampleRun(t, "", r, r+"/plainlink/out")
	if code != 0 || !strings.HasSuffix(text, "write: ok\n") {
		t.Fatalf("OUT through a link to a plain folder: exit %d: %s", code, text)
	}
	p.noStubCalled(t, "OUT through a link to a plain folder")
	for _, f := range append(dlakGoldenFiles(t), "SHA256SUMS", "STEPS") {
		if _, err := os.Stat(filepath.Join(r, "plain", "out", f)); err != nil {
			t.Errorf("OUT through a link to a plain folder: %v", err)
		}
	}
}

func dlakBadCases(t *testing.T) {
	dlakUnprivileged(t)
	dirs, err := os.ReadDir(filepath.Join(root(t), dlakSamples, "bad"))
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) < 20 {
		t.Errorf("%d bad cases, want at least 20", len(dirs))
	}
	run := func(dir, name string) {
		t.Helper()
		out, code := dlakRun(t, dlakRunOpts{plain: dlakQuiet(t)}, "--self-test", "case", dir)
		if code != 0 || strings.TrimRight(out, "\n") != "self-test: ok bad "+name {
			t.Errorf("case %s: exit %d, %q", name, code, out)
		}
	}
	for _, d := range dirs {
		dir := filepath.Join(root(t), dlakSamples, "bad", d.Name())
		want := strings.TrimRight(string(dlakRead(t, filepath.Join(dlakSamples, "bad", d.Name(), "expected.txt"))), "\n")
		if !strings.HasPrefix(want, "refused: ") || strings.Contains(want, "\n") {
			t.Errorf("case %s: expected.txt is not one refusal line", d.Name())
		}
		run(dir, d.Name())
	}
	// The cases no fixture may hold: a CR, a tab, no final LF, a workspace under
	// the never-mounted list.
	sampleLine := strings.Split(string(dlakRead(t, dlakSamples+"/sample/projects")), "\n")[0]
	nonPrint := "refused: projects the file holds a byte that is not printable ASCII or LF (a CR or a tab, say)"
	home := "/" + "home" + "/sample"
	for _, c := range []struct{ name, projects, want string }{
		{"carriage-return", sampleLine + "\r\n", nonPrint},
		{"tab", strings.Replace(sampleLine, " holder=", "\tholder=", 1) + "\n", nonPrint},
		{"no-final-lf", sampleLine, "refused: projects the last line has no LF"},
		{"workspace-under-never-mounted", strings.Replace(sampleLine, "/srv/ataniq-dev/sample", home, 1) + "\n", "refused: workspace is a folder of the system or a person (never mounted, or the system's)"},
	} {
		dir := filepath.Join(t.TempDir(), c.name)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for f, b := range map[string][]byte{"projects": []byte(c.projects), "args": dlakRead(t, dlakSamples+"/sample/args"), "expected.txt": []byte(c.want + "\n")} {
			if err := os.WriteFile(filepath.Join(dir, f), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		run(dir, c.name)
	}
}

func dlakNeverRuns(t *testing.T) {
	dlakUnprivileged(t)
	var plains []dlakPlain
	p := dlakQuiet(t)
	plains = append(plains, p)
	dlakRun(t, dlakRunOpts{plain: p}, "--dry")
	p = dlakQuiet(t)
	plains = append(plains, p)
	dlakRun(t, dlakRunOpts{plain: p}, "--self-test")
	r := dlakRoot(t, "", dlakRootOpts{})
	_, code, p := dlakSampleRun(t, "", r, filepath.Join(r, "out"))
	if code != 0 {
		t.Errorf("the sample write exited %d", code)
	}
	plains = append(plains, p)
	for _, p := range plains {
		p.noStubCalled(t, "a mode")
	}
	dlakWriteRefused(t, "refused: provider-host reserved", dlakLiveArgs(t, "--provider-host", "api.provider.invalid")...)
	dlakWriteRefused(t, "refused: usage", dlakLiveArgs(t)...)
}

func dlakWhoTable(t *testing.T) {
	script := string(dlakRead(t, dlakScript))
	var got [][2]string
	for _, l := range dlakBlock(script, "K_WHO") {
		if l == "" {
			continue
		}
		id, who, _ := strings.Cut(l, " ")
		got = append(got, [2]string{id, who})
	}
	if !slices.Equal(got, dlakWho) {
		t.Errorf("K_WHO is %v, want %v", got, dlakWho)
	}
	readme := string(dlakRead(t, dlakReadme))
	i := strings.Index(readme, "\n## The agent kit\n")
	if i < 0 {
		t.Fatal("no README section")
	}
	var table [][2]string
	re := regexp.MustCompile("^\\| `([a-z-]+)` \\| ([a-z, ]+) \\| ")
	for _, l := range strings.Split(readme[i:], "\n") {
		if g := re.FindStringSubmatch(l); g != nil {
			table = append(table, [2]string{g[1], g[2]})
		}
	}
	if !slices.Equal(table, dlakWho) {
		t.Errorf("the README's step table is %v, want %v", table, dlakWho)
	}
	var printed [][2]string
	out, _ := dlakRun(t, dlakRunOpts{plain: dlakQuiet(t)}, "--dry")
	for _, s := range dlakSteps(out) {
		printed = append(printed, [2]string{s.id, s.who})
	}
	if !slices.Equal(printed, dlakWho) {
		t.Errorf("the printed steps are %v, want %v", printed, dlakWho)
	}
}

func dlakFixedValues(t *testing.T) {
	var golden struct {
		Inputs struct {
			Runtime        string `json:"runtime"`
			RuntimeVersion string `json:"runtime_version"`
		} `json:"inputs"`
		Agent struct {
			Argv []string `json:"argv"`
		} `json:"agent"`
		Card struct {
			Sandbox struct {
				Revision       string `json:"revision"`
				Egress         string `json:"egress"`
				EgressRevision string `json:"egress_revision"`
			} `json:"sandbox"`
		} `json:"card"`
	}
	if err := json.Unmarshal([]byte(dlakGolden(t, "lead.json")), &golden); err != nil {
		t.Fatal(err)
	}
	inside := dlakGoConst(t, "internal/leadsandbox/profile/inside.go", "AgentInside")
	if len(golden.Agent.Argv) != 1 || !strings.HasPrefix(golden.Agent.Argv[0], inside+"/") {
		t.Errorf("the golden's agent argv %q does not start with %s", golden.Agent.Argv, inside)
	}
	mirror := dlakGoConst(t, "internal/leadsandbox/profile/inside.go", "MirrorRootInside") + "/" + dlakSample + ".git"
	clone := dlakStepByID(dlakGoldenSteps(t), "clone")
	if len(clone.cmds) != 4 || !strings.HasSuffix(clone.cmds[1], " origin "+mirror) {
		t.Errorf("the clone step's remote is not %s: %q", mirror, clone.cmds)
	}
	if golden.Inputs.Runtime != dlakFirstRuntime(t) {
		t.Errorf("the golden's runtime %q is not the profile's first", golden.Inputs.Runtime)
	}
	if v := dlakGoConst(t, "internal/leadsandbox/profile/digest.go", "Version"); golden.Card.Sandbox.Revision != v {
		t.Errorf("the card's sandbox revision %q is not the profile version %s", golden.Card.Sandbox.Revision, v)
	}
	// The card's words for the network are those of the policy of a managed
	// start, and the README quotes them.
	policy, err := sandboxnet.LookupPolicy(sandboxnet.PolicyDropLocal)
	if err != nil {
		t.Fatal(err)
	}
	if s := golden.Card.Sandbox; s.Egress != policy.CardText() || s.EgressRevision != policy.CardEgressRevision() {
		t.Errorf("the card's egress %q at revision %q is not the network policy's %q at %q", s.Egress, s.EgressRevision, policy.CardText(), policy.CardEgressRevision())
	}
	if flat := strings.Join(strings.Fields(string(dlakRead(t, dlakReadme))), " "); !strings.Contains(flat, "`"+policy.CardText()+"` at the egress revision "+policy.CardEgressRevision()) {
		t.Error("the README does not quote the card's egress text and revision")
	}
	g := regexp.MustCompile(`(?m)^RUNTIME_VERSION=(\S+)$`).FindStringSubmatch(string(dlakRead(t, "qualification/canary/run/canary-prepare.sh")))
	if g == nil || golden.Inputs.RuntimeVersion != g[1] {
		t.Errorf("the golden's runtime version %q is not the canary kit's", golden.Inputs.RuntimeVersion)
	}
}

func dlakReadmeSection(t *testing.T) {
	readme := string(dlakRead(t, dlakReadme))
	i := strings.Index(readme, "\n## The agent kit\n")
	if i < 0 {
		t.Fatal("the README has no section ## The agent kit")
	}
	section := readme[i:]
	if strings.Contains(section[1:], "\n## ") {
		t.Errorf("the agent kit's section is not the last of the README")
	}
	intro := readme[:strings.Index(readme, "\n## ")]
	if !strings.Contains(intro, "agent-kit.sh") || !strings.Contains(intro, "(#the-agent-kit)") {
		t.Error("the introduction does not name agent-kit.sh and link its section")
	}
	for _, mode := range []string{"agent-kit.sh --dry", "agent-kit.sh --self-test", "--self-test case DIR", "--self-test write ROOT OUT",
		"agent-kit.sh --write OUT --projects FILE --project NAME --upstream PATH --provider-host NAME [--branch NAME] [--revision N] [--pasta PATH] [--bwrap PATH] [--standin PATH]"} {
		if !strings.Contains(section, mode) {
			t.Errorf("the section does not name the mode %s", mode)
		}
	}
	for _, code := range dlakCodes {
		if !strings.Contains(section, "`"+code+"`") {
			t.Errorf("the section does not name the refusal code %s", code)
		}
	}
	flat := strings.Join(strings.Fields(section), " ")
	for _, want := range []string{"- 0:", "- 1:", "- 2:", "never on the authority host or the AI host", "only with `--dry` and `--self-test`",
		"owner ruling O-pk4", "root's statement", "stays out of the repository", "make canary-build", "does not touch the deploy kit's root helper"} {
		if !strings.Contains(flat, want) {
			t.Errorf("the section does not say: %s", want)
		}
	}
	c := dlakConstsOf(t)
	for _, p := range []string{c.inputs, c.agents} {
		if !strings.Contains(section, p) {
			t.Errorf("the section does not name %s", p)
		}
	}
	for _, f := range dlakFiles("MANIFEST_SHA256") {
		if !strings.Contains(section, "| `"+f+"` |") {
			t.Errorf("the file table does not list %s", f)
		}
	}
	for _, m := range []string{"0444", "0644", "0555", "0640", "0600", "0700"} {
		if !strings.Contains(section, m) {
			t.Errorf("the section does not name the mode %s", m)
		}
	}
	if strings.Contains(readme, "/home/") {
		t.Errorf("the README holds /home/ text")
	}
	// The sections of the other two kits are still there, whole.
	for _, want := range []string{"\n## The configuration kit\n", "\n## Who runs what\n", "visudo -f /etc/sudoers.d/ataniq-devlaunch-deploy", "never on the authority host or the AI host"} {
		if !strings.Contains(readme, want) {
			t.Errorf("the README lost: %s", want)
		}
	}
}

func dlakShellSyntax(t *testing.T) {
	p := filepath.Join(root(t), dlakScript)
	if out, err := exec.Command(testShPath, "-n", p).CombinedOutput(); err != nil {
		t.Errorf("sh -n: %v\n%s", err, out)
	}
	text := string(dlakRead(t, dlakScript))
	if first, _, _ := strings.Cut(text, "\n"); first != "#!/bin/sh" {
		t.Errorf("the kit starts with %q, want #!/bin/sh", first)
	}
	if info, err := os.Stat(p); err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Errorf("the kit is not executable: %v %v", info, err)
	}
	if strings.Contains(text, "/home/") {
		t.Errorf("the kit holds /home/ text")
	}
	err := filepath.WalkDir(filepath.Join(root(t), dlakSamples), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root(t), p)
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if info, _ := d.Info(); info.Mode().Perm()&0o111 != 0 {
			t.Errorf("%s has an executable bit", rel)
		}
		if bytes.ContainsRune(data, '\r') {
			t.Errorf("%s holds a CR byte", rel)
		}
		if len(data) > 0 && data[len(data)-1] != '\n' {
			t.Errorf("%s does not end in LF", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
