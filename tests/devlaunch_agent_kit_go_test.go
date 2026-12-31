package tests

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"fmt"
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

// The step exchange-go of the dev agent kit: it makes the two folders of root
// that the verify view of qualification/exchange/ataniq-intake.json binds. These
// tests read the printed step and run its commands on temporary folders, with a
// shell script in the place of the copied Go, a runuser and a setsid that only
// start their words, and the test's own user in the place of root. Nothing is
// downloaded: command 3, the bootstrap, runs only over a script that stands in for
// scripts/go-tool.sh.

const (
	dlakXGoGolden = dlakSamples + "/golden-exchange-go"
	dlakXGoID     = "exchange-go"
	dlakXGoRoot   = "/usr/lib/ataniq-devlaunch-go"
	dlakXGoAbove  = "/var/lib/ataniq-devlaunch-exchange"
	dlakXGoCache  = dlakXGoAbove + "/modcache"
	dlakXGoAs     = "runuser -u " + dlakXCollector + " -- setsid --wait env -i PATH=/usr/bin:/bin"
	dlakXGoOwn    = `test "$(id -un)" = ` + dlakXCollector + " && "
	dlakXGoPin    = "1.99.1" // the kit's sample version
	dlakXGoVer    = "go version go" + dlakXGoPin + " linux/amd64"
	dlakXGoPlain  = "the two folders hold only files and folders of root"
	dlakXGoThere  = "every module of go.sum is there"
	dlakXGoSums   = "all modules verified"
	dlakXGoMade   = "the two copies are made"
	dlakXGoPlaced = "the two folders are in place"
	dlakXGoGood   = dlakXGoPlain + "\n" + dlakXGoVer + "\n" + dlakXGoThere + "\n" + dlakXGoSums + "\n"
)

// dlakXGoWho is dlakXWho with exchange-go in its place, as the kit's table and
// the README's list have it.
var dlakXGoWho = slices.Insert(slices.Clone(dlakXWho), 1, [2]string{dlakXGoID, "root, lead"})

func TestDevLaunchAgentKitExchangeGo(t *testing.T) {
	for _, c := range []struct {
		name string
		f    func(*testing.T)
	}{
		{"OnlyWithTheGoTemplate", dlakXGoPlaces},
		{"TemplatesThatBindIt", dlakXGoBinds},
		{"FoldersOfTheTemplate", dlakXGoTemplate},
		{"PinnedVersion", dlakXGoVersion},
		{"RootRunsNothingOfTheLead", dlakXGoRootCommands},
		{"EveryCommandHasItsAnswer", dlakXGoAnswers},
		{"SpaceAndDownloadFolder", dlakXGoPrepare},
		{"OnlyTheCollectingAccount", dlakXGoOwnAccount},
		{"GoRootOfTheDownload", dlakXGoTake},
		{"Copy", dlakXGoCopy},
		{"HostileStream", dlakXGoHostile},
		{"Check", dlakXGoCheck},
		{"Place", dlakXGoPlace},
		{"Guide", dlakXGoGuide},
	} {
		t.Run(c.name, c.f)
	}
}

// dlakXGoStep is the step of the golden.
func dlakXGoStep(t *testing.T) dlakStep {
	t.Helper()
	s := dlakStepByID(dlakSteps(string(dlakRead(t, dlakXGoGolden+"/STEPS"))), dlakXGoID)
	if len(s.cmds) != 12 {
		t.Fatalf("the step has %d commands, want 12", len(s.cmds))
	}
	return s
}

// dlakXGoCut returns a STEPS text without the step exchange-go, and that step.
func dlakXGoCut(text string) (rest, step string) {
	before, after, ok := strings.Cut(text, "\nstep "+dlakXGoID+" ")
	if !ok {
		return text, ""
	}
	step, after, _ = strings.Cut(after, "\nstep ")
	return before + "\nstep " + after, step
}

// dlakXGoPlaces: with the template that binds the Go folder the step prints in
// both modes, after exchange-units and before exchange-policy, and nothing else
// changes but the template's SHA-256. With the plain one it does not print.
func dlakXGoPlaces(t *testing.T) {
	dlakUnprivileged(t)
	plain, bound := dlakSha(dlakRead(t, dlakSamples+"/sample-exchange/template.json")), dlakSha(dlakRead(t, dlakSamples+"/sample-exchange-go/template.json"))
	var texts []string
	for _, x := range []struct {
		run  dlakXRun
		base string
	}{
		{dlakXRun{name: "exchange-go", words: []string{"exchange-go"}}, dlakXGolden},
		{dlakXRun{name: "update exchange-go", update: true, words: []string{"fresh", "exchange-go"}}, dlakXUpdate},
	} {
		out, _ := x.run.run(t, "")
		steps := dlakXOut(t, out, "STEPS")
		var got [][2]string
		for _, s := range dlakXSteps(t, steps) {
			got = append(got, [2]string{s.id, s.who})
		}
		if !slices.Equal(got, dlakXGoWho) {
			t.Errorf("%s: the exchange steps are %v, want %v", x.run.name, got, dlakXGoWho)
		}
		rest, step := dlakXGoCut(steps)
		if want := strings.ReplaceAll(string(dlakRead(t, x.base+"/STEPS")), plain, bound); rest != want {
			t.Errorf("%s: without the step STEPS is not that of the plain template", x.run.name)
		}
		if !x.run.update && steps != string(dlakRead(t, dlakXGoGolden+"/STEPS")) {
			t.Errorf("%s: STEPS is not the golden", x.run.name)
		}
		texts = append(texts, step)
		for _, f := range append([]string{"SHA256SUMS"}, dlakXOnly...) {
			if dlakXOut(t, out, f) != string(dlakRead(t, x.base+"/"+f)) {
				t.Errorf("%s: OUT/%s is not that of the plain template", x.run.name, f)
			}
		}
	}
	if texts[0] == "" || texts[0] != texts[1] {
		t.Error("the step is not the same in both modes")
	}
	for _, dir := range []string{dlakXGolden, dlakXUpdate} {
		if steps := string(dlakRead(t, dir+"/STEPS")); strings.Contains(steps, dlakXGoID) || strings.Contains(steps, dlakXGoRoot) || strings.Contains(steps, dlakXGoCache) {
			t.Errorf("%s names the step or its folders", dir)
		}
	}
	// The self-test compares the golden, and sees a stray file.
	tree := dlakTree(t)
	dlakWrite(t, filepath.Join(tree, dlakXGoGolden, "stray"), "x\n")
	for script, want := range map[string][]string{
		"":                              {"self-test: ok golden-exchange-go STEPS", "self-test: ok golden-exchange-go holds STEPS only"},
		filepath.Join(tree, dlakScript): {"FAIL golden-exchange-go holds another file than STEPS"},
	} {
		out, _ := dlakRun(t, dlakRunOpts{script: script, plain: dlakQuiet(t)}, "--self-test")
		for _, w := range want {
			if !strings.Contains(out, "\n"+w+"\n") {
				t.Errorf("the self-test of %q does not say %q", script, w)
			}
		}
	}
}

// dlakXGoBinds: the read-only bind of the Go folder at its own path decides, in
// any spacing, and nothing else that names the folder.
func dlakXGoBinds(t *testing.T) {
	dlakUnprivileged(t)
	const bind = `"--ro-bind", "` + dlakXGoRoot + `", "` + dlakXGoRoot + `"`
	real := string(dlakRead(t, "qualification/exchange/ataniq-intake.json"))
	if strings.Count(real, bind) != 1 {
		t.Fatalf("ataniq-intake.json does not hold %s once", bind)
	}
	for what, c := range map[string]struct {
		template string
		want     bool
	}{
		"ataniq-intake.json":   {real, true},
		"other spacing":        {strings.Replace(real, bind, "\"--ro-bind\"\t,\r\n\""+dlakXGoRoot+"\"\n,\n\""+dlakXGoRoot+`"`, 1), true},
		"exchange-intake.json": {string(dlakRead(t, "qualification/exchange/exchange-intake.json")), false},
		"without the bind":     {strings.Replace(real, bind+",", "", 1), false}, // PATH still names it
		"a writable bind":      {strings.Replace(real, bind, strings.Replace(bind, "--ro-bind", "--bind", 1), 1), false},
		"another place":        {strings.Replace(real, bind, `"--ro-bind", "`+dlakXGoRoot+`", "/opt/go"`, 1), false},
	} {
		tree := dlakTree(t)
		dlakWrite(t, filepath.Join(tree, dlakSamples, "sample-exchange/template.json"), c.template)
		out, _ := dlakXRuns()[0].run(t, tree)
		_, step := dlakXGoCut(dlakXOut(t, out, "STEPS"))
		if (step != "") != c.want {
			t.Errorf("%s: the step is printed: %v, want %v", what, step != "", c.want)
		}
	}
}

// dlakXGoTemplate: the kit's two folders are the two that the template of this
// repository binds and uses.
func dlakXGoTemplate(t *testing.T) {
	script := string(dlakRead(t, dlakScript))
	for name, want := range map[string]string{"K_GO_ROOT": dlakXGoRoot, "K_GO_MODCACHE": dlakXGoCache, "K_GO_SAMPLE_VERSION": dlakXGoPin} {
		if g := regexp.MustCompile(`(?m)^` + name + `=(\S+) # `).FindStringSubmatch(script); g == nil || g[1] != want {
			t.Errorf("the kit's %s is %q, want %s", name, g, want)
		}
	}
	var template struct {
		Verify struct {
			Prefix []string `json:"prefix"`
		} `json:"verify"`
	}
	if err := json.Unmarshal(dlakRead(t, "qualification/exchange/ataniq-intake.json"), &template); err != nil {
		t.Fatal(err)
	}
	words := " " + strings.Join(template.Verify.Prefix, " ") + " "
	for _, want := range []string{"--ro-bind " + dlakXGoRoot + " " + dlakXGoRoot, "--ro-bind " + dlakXGoCache + " " + dlakXGoCache,
		"--setenv PATH " + dlakXGoRoot + "/bin:/usr/bin:/bin", "--setenv GOMODCACHE " + dlakXGoCache} {
		if strings.Count(words, " "+want+" ") != 1 {
			t.Errorf("the verify view of ataniq-intake.json does not hold %s", want)
		}
	}
}

// dlakXGoVersion: a live run takes the version of the checkout's .go-version and
// refuses, before it reads the host, one that is no released version. Without the
// bind it does not look at the file.
func dlakXGoVersion(t *testing.T) {
	dlakUnprivileged(t)
	tree := dlakTree(t)
	kit := filepath.Join(tree, dlakScript)
	dir := filepath.Join(tree, "qualification/exchange")
	dlakMkdir(t, dir)
	pin := filepath.Join(tree, ".go-version")
	for _, f := range []string{"ataniq.policy.json", "ataniq-intake.json", "exchange-intake.json"} {
		dlakWrite(t, filepath.Join(dir, f), string(dlakRead(t, "qualification/exchange/"+f)))
	}
	// With this pack a run that passes the exchange's rules ends at the pack's.
	dlakWrite(t, filepath.Join(tree, dlakPack+"guard-hook"), "#!/bin/sh\nexit 0\n")
	live := func(want, template string) {
		t.Helper()
		dlakWriteRefusedBy(t, kit, false, want, dlakLiveArgs(t, append(dlakXClient(t), "--provider-host", "host.sample", "--collector", dlakXCollector,
			"--exchange-policy", filepath.Join(dir, "ataniq.policy.json"), "--exchange-template", filepath.Join(dir, template))...)...)
	}
	const (
		passed = "refused: pack guard-hook "
		file   = "refused: exchange the template binds the Go folder, and the checkout's .go-version is not a readable regular file\n"
		form   = "refused: exchange the template binds the Go folder, and the checkout's .go-version is not one released version 1.N.P\n"
	)
	live(passed, "exchange-intake.json")
	live(file, "ataniq-intake.json")
	dlakLink(t, filepath.Join(root(t), ".go-version"), pin)
	live(file, "ataniq-intake.json")
	dlakRemove(t, pin)
	for _, bad := range []string{"", "\n", "1.27\n", "go1.27.2\n", "1.27.2 \n", "1.27.2\n1.27.3\n", "1.27rc1\n", "1.27.2;id\n", "$(id)\n", "1.27.02\n"} {
		dlakWrite(t, pin, bad)
		live(form, "ataniq-intake.json")
	}
	for _, good := range []string{string(dlakRead(t, ".go-version")), "1.30.0\n"} {
		dlakWrite(t, pin, good)
		live(passed, "ataniq-intake.json")
	}
	judge := dlakFunc(string(dlakRead(t, dlakScript)), "judge_exchange")
	if strings.Count(judge, "X_GO=1 S_REPO=$REPO\n  judge_go_version\n") != 1 {
		t.Error("a live run does not take the checkout's path and version")
	}
}

// dlakXGoQuoted is a word in single quotes, such as the script of an sh -c.
var dlakXGoQuoted = regexp.MustCompile(`'[^']*'`)

// dlakXGoFaults reads the commands of the step: what root does with a path of the
// collecting account's, or with the copied Go, other than in the closed forms.
func dlakXGoFaults(cmds []string) (faults []string) {
	if len(cmds) != 12 {
		return []string{dlakXGoID + ": has not twelve commands"}
	}
	for i, cmd := range cmds {
		bad := func(what string) { faults = append(faults, dlakXGoID+": command "+strconv.Itoa(i+1)+" "+what+": "+cmd) }
		if i < 4 || i == 11 {
			// The collecting account's own: it refuses any other account before it does
			// anything, with nothing after it that the refusal does not stop, and
			// nothing in it is for root.
			rest, ok := strings.CutPrefix(cmd, dlakXGoOwn)
			bare := strings.ReplaceAll(dlakXGoQuoted.ReplaceAllString(rest, ""), " && ", " ")
			if !ok || strings.ContainsAny(bare, ";&'\n") || strings.Contains(bare, "||") {
				bad("does something for another account")
			}
			if strings.Contains(cmd, "runuser") || strings.Contains(cmd, "-o root") || strings.Contains(cmd, dlakXGoRoot) || strings.Contains(cmd, dlakXGoCache) {
				bad("names root's part")
			}
			continue
		}
		script, args := "", " "+cmd
		if rest, ok := strings.CutPrefix(cmd, "sh -c '"); ok {
			script, args, _ = strings.Cut(rest, "'")
		}
		switch i {
		case 6:
			if args != " OUT/exchange-go "+dlakXGoRoot+" "+dlakXGoCache+" "+dlakXGoAs {
				bad("does not take the download folder, the two places and the collecting account")
			}
			if strings.Count(script, "$f") != 1 || strings.Count(script, "$0") != 1 || !strings.Contains(script, " f=$0; ") ||
				!strings.Contains(script, `{ "$@" tar -c -f - -C "$f/$n" . < /dev/null 2> /dev/null 3>&-; `) || strings.Count(script, `"$@"`) != 1 {
				bad("opens the download folder other than by the account's own tar")
			}
		case 7, 9:
			at := ""
			if i == 7 {
				at = ".new/tree"
			}
			if args != " "+dlakXGoRoot+at+" "+dlakXGoCache+at+" "+dlakXGoPin+" CHECKOUT "+dlakXGoAs+
				" GOENV=off GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off GOMODCACHE="+dlakXGoCache+at {
				bad("does not take the two places, the version, the checkout and an offline Go of the collecting account")
			}
			const run = `"$@" "$g/bin/go" -C "$r" `
			if n := strings.Count(script, run); n != 3 || strings.Count(script, "/bin/go") != n || strings.Count(script, `"$r"`) != n || strings.Count(script, "$r") != n || strings.Count(script, `"$@"`) != n {
				bad("runs the copied Go, or opens the checkout, other than as the collecting account")
			}
		default:
			if strings.Contains(cmd, "OUT") || strings.Contains(cmd, "CHECKOUT") {
				bad("names a path of the collecting account's")
			}
		}
	}
	return faults
}

// dlakXGoRootCommands: the printed commands have no such fault, and the reading
// finds small breaks of them.
func dlakXGoRootCommands(t *testing.T) {
	cmds := dlakXGoStep(t).cmds
	for _, f := range dlakXGoFaults(cmds) {
		t.Error(f)
	}
	for _, b := range []struct {
		what     string
		n        int
		old, new string
	}{
		{"root's own copy", 7, `"$@" tar -c`, `tar -c`},
		{"a cp of the download", 7, "chmod -R ", `cp -R "$f" /x; chmod -R `},
		{"root runs the copied Go", 8, `$("$@" "$g/bin/go"`, `$("$g/bin/go"`},
		{"root runs the copied Go at its place", 10, `$({ "$@" "$g/bin/go"`, `$({ "$g/bin/go"`},
		{"a script of the checkout", 9, "sh -c '", "sh CHECKOUT/scripts/go-tool.sh; sh -c '"},
		{"a file of the download", 6, "install ", "OUT/exchange-go/go/bin/go version; install "},
		{"another account", 7, "runuser -u " + dlakXCollector, "runuser -u root"},
		{"root's terminal", 8, "setsid --wait ", ""},
		{"the network", 8, "GOPROXY=off", "GOPROXY=direct"},
		{"the account's part for root", 3, "env ", "runuser -u root -- env "},
		{"the free space for any account", 1, dlakXGoOwn, ""},
		{"the download folder of any account", 2, dlakXGoOwn, ""},
		{"the bootstrap of any account", 3, dlakXGoOwn, ""},
		{"the Go root of any account", 4, dlakXGoOwn, ""},
		{"the removal by any account", 12, dlakXGoOwn, ""},
		{"a check of the account that stops nothing", 3, " && env ", "; env "},
		{"a second part that the check does not stop", 12, " && rm ", "; rm "},
	} {
		changed := slices.Clone(cmds)
		changed[b.n-1] = strings.Replace(changed[b.n-1], b.old, b.new, 1)
		if changed[b.n-1] == cmds[b.n-1] {
			t.Fatalf("%s: command %d does not hold %q", b.what, b.n, b.old)
		}
		if len(dlakXGoFaults(changed)) == 0 {
			t.Errorf("%s is not found", b.what)
		}
	}
	// Two commands take a folder away by force, and only root's own beside the
	// final places.
	for i, cmd := range cmds[4:11] {
		if strings.Contains(cmd, "rm -r") && cmd != "rm -r -f -- "+dlakXGoRoot+".new "+dlakXGoCache+".new" && cmd != "rm -r -f -- "+dlakXGoRoot+".old "+dlakXGoCache+".old" {
			t.Errorf("command %d removes another folder: %s", i+5, cmd)
		}
	}
}

// dlakXGoAnswers: the text says beside each command what it must print, the words
// are those of the command, and anything else is a stop.
func dlakXGoAnswers(t *testing.T) {
	s := dlakXGoStep(t)
	at := 0
	for _, want := range []string{
		"first type the tenth command alone: when it prints its four lines they are right, and nothing else of this step is typed.",
		"A stop of the tenth command typed alone, as this first look, has removed and renamed nothing: there is no way back to take, and the whole step comes next.",
		"The step asks for 2 GiB of free space. It uses about 1.2 GiB while it runs and leaves about 600 MiB.",
		"Commands one to four and the twelfth are typed by the collecting account " + dlakXCollector + " in its own shell, never by root.",
		"They refuse any other account: each then prints nothing, changes nothing and ends with a status that is not 0.",
		dlakXCollector + " must be the account that ran this kit, because OUT has mode 0700, and it must be able to read the checkout CHECKOUT.",
		"The first must print space: enough,",
		"The second makes", "It must print the download folder is ready.",
		"The third is the checkout's own bootstrap", "Its last line must be " + dlakXGoVer + ".",
		"The fourth must print the Go root is ready.",
		"Commands five to eleven are root's.",
		"The fifth removes", "the sixth makes", "Both must print nothing.",
		"The seventh makes", "It must print " + dlakXGoMade + ".",
		"The eighth checks the copies.", dlakXCollector + ", never root, runs the copied Go, offline,",
		"It must print these four lines: " + dlakXGoPlain + "; " + dlakXGoVer + "; " + dlakXGoThere + "; " + dlakXGoSums + ".",
		"The ninth gives", "It must print " + dlakXGoPlaced + ".",
		"The tenth is the check of the eighth at the final places and must print the same four lines.",
		"Type the eleventh, which removes the .old folders, only after these four lines. It must print nothing.",
		"The twelfth removes the download folder and must print nothing.",
		"When a command prints anything else, such as a line that starts with stop:, stop: type no further command, start no verify and report.",
		"The way back holds only when the ninth was typed in the same try: after a stop of the ninth or the tenth, but not when the line of the ninth says that nothing was renamed, root goes back before any verify",
		"rm -r -f -- FOLDER && mv -T -- FOLDER.old FOLDER when its .old is there, and rm -r -f -- FOLDER when there was none before the step.",
		"This step runs no gate of the policy.",
	} {
		i := strings.Index(s.text[at:], want)
		if i < 0 {
			t.Errorf("the step does not say, in its place: %s", want)
			continue
		}
		at += i
	}
	for n, words := range map[int]string{2: "the download folder is ready", 4: "the Go root is ready", 7: dlakXGoMade, 8: dlakXGoPlain, 9: dlakXGoPlaced, 10: dlakXGoPlain} {
		if !strings.Contains(s.cmds[n-1], "echo "+words) {
			t.Errorf("command %d does not print %q", n, words)
		}
	}
	if !strings.Contains(s.cmds[0], `"space: enough"`) || !strings.HasSuffix(s.cmds[2], " sh OUT/exchange-go/repo/scripts/go-tool.sh bootstrap") {
		t.Errorf("commands 1 and 3 are not the free space and the bootstrap: %q", s.cmds[:3])
	}
	if !strings.Contains(string(dlakRead(t, "scripts/go-tool.sh")), "\n    printf '%s\\n' \"$actual\"\n    \"$candidate\" mod download\n") {
		t.Error("bootstrap does not end its output with the version it chose")
	}
}

// dlakXGoHost is a folder with the places of the step: out, lib and var.
type dlakXGoHost struct {
	dir     string
	stubs   map[string]string
	replace []string // pairs, applied to the command first
}

func dlakXGoNew(t *testing.T) dlakXGoHost {
	t.Helper()
	dlakUnprivileged(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := dlakXGoHost{dir: dir, stubs: map[string]string{
		// Root's environment names itself. env -i takes that away.
		"runuser": `[ "$1 $2 $3" = "-u ` + dlakXCollector + ` --" ] || exit 97; shift 3; exec "$@"`,
		"setsid":  `[ "$1" = --wait ] || exit 97; shift; exec "$@"`,
		"id":      `[ "$*" = -un ] && echo ` + dlakXCollector,
	}}
	for _, d := range []string{"out", "lib", "var", "var/ataniq-devlaunch-exchange", "checkout"} {
		dlakMkdir(t, h.path(d))
	}
	return h
}

func (h dlakXGoHost) path(rel string) string { return filepath.Join(h.dir, rel) }
func (h dlakXGoHost) goDir() string          { return h.path("lib/ataniq-devlaunch-go") }
func (h dlakXGoHost) modDir() string         { return h.path("var/ataniq-devlaunch-exchange/modcache") }

// run types command n of the step over the folder, with the test's user as root.
func (h dlakXGoHost) run(t *testing.T, n int) (string, string, int) {
	t.Helper()
	cmd := strings.NewReplacer(h.replace...).Replace(dlakXGoStep(t).cmds[n-1])
	cmd = strings.NewReplacer("CHECKOUT", h.path("checkout"), "OUT", h.path("out"), "/usr/lib", h.path("lib"), "/var/lib", h.path("var"),
		"-user 0 ", "-user "+strconv.Itoa(os.Getuid())+" ", "-group 0 ", "-group "+strconv.Itoa(os.Getgid())+" ").Replace(cmd)
	bin := testShDir(t)
	for _, tool := range strings.Fields("id mkdir cp sed chmod mv rm rmdir find tar head tr env df awk") {
		if _, ok := h.stubs[tool]; ok {
			continue
		}
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Fatal(err)
		}
		dlakLink(t, p, filepath.Join(bin, tool))
	}
	for name, body := range h.stubs {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(testShebang+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c := exec.Command(testShPath, "-c", "umask 077\n"+cmd)
	c.Dir = h.dir
	c.Env = []string{"PATH=" + bin, "LC_ALL=C", "TYPED_BY=root"}
	var out, errOut strings.Builder
	c.Stdout, c.Stderr = &out, &errOut
	err := c.Run()
	if _, ok := err.(*exec.ExitError); err != nil && !ok {
		t.Fatal(err)
	}
	return out.String(), errOut.String(), c.ProcessState.ExitCode()
}

// good runs command n, which must print want and nothing else.
func (h dlakXGoHost) good(t *testing.T, what string, n int, want string) {
	t.Helper()
	if out, errOut, code := h.run(t, n); out != want || errOut != "" || code != 0 {
		t.Fatalf("%s: command %d: exit %d, %q, %q, want %q", what, n, code, out, errOut, want)
	}
}

// stops runs command n, which must fail with one stop line that holds want and
// must not print the last words of a good run.
func (h dlakXGoHost) stops(t *testing.T, what string, n int, want string) {
	t.Helper()
	out, errOut, code := h.run(t, n)
	last := errOut[strings.LastIndex(strings.TrimSuffix(errOut, "\n"), "\n")+1:]
	if code == 0 || !strings.HasPrefix(last, "stop: ") || !strings.Contains(last, want) || strings.Count(errOut, "stop: ") != 1 {
		t.Errorf("%s: command %d: exit %d, %q, %q, want a stop with %q", what, n, code, out, errOut, want)
	}
	for _, words := range []string{dlakXGoMade, dlakXGoSums, dlakXGoPlaced, "the Go root is ready"} {
		if strings.Contains(out, words) {
			t.Errorf("%s: command %d stopped and prints %q", what, n, words)
		}
	}
}

// fakeGo is a stand-in for the copied Go: a script that answers the three
// questions and refuses to run in root's environment, online or elsewhere.
func (h dlakXGoHost) fakeGo(modcache, version, download, verify string) string {
	return testShebang + `[ -z "${TYPED_BY-}" ] || { echo "root runs the copied Go"; exit 1; }
[ "$GOENV $GOWORK $GOTOOLCHAIN $GOPROXY $GOSUMDB $GOMODCACHE" = "off off local off off ` + modcache + `" ] || { echo "not offline"; exit 1; }
[ "$1 $2" = "-C ` + h.path("checkout") + `" ] || { echo "another folder"; exit 1; }
shift 2
case $* in
version) ` + version + ` ;;
"mod download") ` + download + ` ;;
"mod verify") ` + verify + ` ;;
*) echo "another question"; exit 1 ;;
esac
`
}

const (
	dlakXGoSaysVersion = "echo '" + dlakXGoVer + "'"
	dlakXGoSaysAll     = "echo '" + dlakXGoSums + "'"
)

// download fills OUT/exchange-go as commands 2 to 4 leave it: with modes that the
// copies must not have.
func (h dlakXGoHost) download(t *testing.T) string {
	t.Helper()
	from := h.path("out/exchange-go")
	for _, d := range []string{"", "/go", "/go/bin", "/go/src", "/modcache", "/modcache/cache"} {
		dlakMkdir(t, from+d)
	}
	dlakWrite(t, from+"/go/bin/go", h.fakeGo(h.modDir()+".new/tree", dlakXGoSaysVersion, ":", dlakXGoSaysAll))
	dlakChmod(t, from+"/go/bin/go", 0o777)
	dlakWrite(t, from+"/go/src/a b.go", "package a\n")
	dlakWrite(t, from+"/modcache/cache/set-id", "x\n")
	dlakChmod(t, from+"/modcache/cache/set-id", 0o755|fs.ModeSetuid|fs.ModeSetgid)
	dlakWrite(t, from+"/modcache/cache/closed", "y\n")
	dlakChmod(t, from+"/modcache/cache/closed", 0o400)
	dlakChmod(t, from+"/modcache/cache", 0o777|fs.ModeSticky)
	return from
}

func dlakXGoPrepare(t *testing.T) {
	h := dlakXGoNew(t)
	for df, want := range map[string]string{
		"Avail\\n2147483648\\n2147483648\\n9999999999999\\n": "space: enough\n",
		"Avail\\n2147483648\\n2147483647\\n9999999999999\\n": "space: too little\n",
		"Avail\\n2147483648\\n9999999999999\\n":              "space: too little\n", // a folder df did not answer for
		"":                                                   "space: too little\n",
	} {
		h.stubs["df"] = "printf '" + df + "'"
		if out, _, _ := h.run(t, 1); out != want {
			t.Errorf("df says %q: %q, want %q", df, out, want)
		}
	}
	delete(h.stubs, "df")
	if out, _, _ := h.run(t, 1); out != "space: enough\n" && out != "space: too little\n" {
		t.Errorf("the real df: %q", out)
	}
	files := []string{".go-version", "go.mod", "go.sum", "scripts/go-tool.sh", "third_party/patched/x/go.mod"}
	for _, f := range files {
		p := h.path("checkout/" + f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		dlakWrite(t, p, f+"\n")
	}
	h.good(t, "the collecting account", 2, "the download folder is ready\n")
	for _, f := range files {
		if b, err := os.ReadFile(h.path("out/exchange-go/repo/" + f)); err != nil || string(b) != f+"\n" {
			t.Errorf("the download folder has no copy of %s: %q %v", f, b, err)
		}
	}
	if info, err := os.Stat(h.path("out/exchange-go")); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("the download folder: %v %v", info, err)
	}
	if out, _, code := h.run(t, 2); out != "" || code == 0 {
		t.Errorf("a download folder that exists: exit %d, %q", code, out)
	}
}

// dlakXGoOwnAccount: typed by another account, each command of the collecting
// account's prints nothing, changes nothing and fails. Typed by its own, the five
// work one after the other.
func dlakXGoOwnAccount(t *testing.T) {
	h := dlakXGoNew(t)
	h.stubs["df"] = `printf 'Avail\n2147483648\n2147483648\n2147483648\n'`
	for _, d := range []string{"scripts", "third_party"} {
		dlakMkdir(t, h.path("checkout/"+d))
	}
	for _, f := range []string{".go-version", "go.mod", "go.sum"} {
		dlakWrite(t, h.path("checkout/"+f), f+"\n")
	}
	// The stand-in for the bootstrap leaves a toolchain and its record, as the real
	// one does after a download.
	from := h.path("out/exchange-go")
	dlakWrite(t, h.path("checkout/scripts/go-tool.sh"), `[ "$* $GOPATH $GOMODCACHE" = "bootstrap `+from+`/gopath `+from+`/modcache" ] || exit 1
mkdir "$GOMODCACHE" "$GOMODCACHE/t" "$GOMODCACHE/t/bin" "$GOMODCACHE/cache" "$GOMODCACHE/cache/download" "$GOMODCACHE/cache/download/golang.org" "$GOMODCACHE/cache/download/golang.org/toolchain" '`+from+`/repo/build' || exit 1
echo go > "$GOMODCACHE/t/bin/go"
printf '%s\n' `+dlakXGoPin+` "$GOMODCACHE/t/bin/go" > '`+from+`/repo/build/go-toolchain'
echo '`+dlakXGoVer+`'
`)
	own := h.stubs["id"]
	for _, c := range []struct {
		n    int
		want string
	}{{1, "space: enough\n"}, {2, "the download folder is ready\n"}, {3, dlakXGoVer + "\n"}, {4, "the Go root is ready\n"}, {12, ""}} {
		before := dlakSnapshot(t, h.dir)
		for _, id := range []string{"echo root", "echo " + dlakXCollector + "2", "exit 1"} {
			h.stubs["id"] = id
			if out, errOut, code := h.run(t, c.n); out != "" || errOut != "" || code == 0 {
				t.Errorf("command %d with the id %q: exit %d, %q, %q", c.n, id, code, out, errOut)
			}
			if !maps.Equal(dlakSnapshot(t, h.dir), before) {
				t.Fatalf("command %d with the id %q changed a file", c.n, id)
			}
		}
		h.stubs["id"] = own
		h.good(t, "the collecting account", c.n, c.want)
	}
	if _, err := os.Lstat(from); err == nil {
		t.Error("the download folder is there after the twelfth command")
	}
}

// dlakXGoTake: the Go root is taken out of the module cache of the download, or
// copied from the host's own Go, with files for its links.
func dlakXGoTake(t *testing.T) {
	h := dlakXGoNew(t)
	from := h.path("out/exchange-go")
	write := func(p, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		dlakWrite(t, p, content)
	}
	dlakMkdir(t, from)
	h.stops(t, "no record", 4, "there is no new download here")
	const toolchain = "/modcache/golang.org/toolchain@v0.0.1-go" + dlakXGoPin + ".linux-amd64"
	write(from+"/repo/build/go-toolchain", dlakXGoPin+"\n"+from+toolchain+"/bin/go\n")
	write(from+toolchain+"/bin/go", "downloaded\n")
	write(from+"/modcache/cache/download/golang.org/toolchain/@v/x.zip", "zip\n")
	write(from+"/modcache/cache/download/golang.org/x/sys/@v/x.zip", "zip\n")
	dlakChmod(t, from+toolchain, 0o555)
	h.good(t, "a downloaded toolchain", 4, "the Go root is ready\n")
	if b, err := os.ReadFile(from + "/go/bin/go"); err != nil || string(b) != "downloaded\n" {
		t.Errorf("the Go root is %q %v", b, err)
	}
	for p, want := range map[string]bool{toolchain: false, "/modcache/cache/download/golang.org/toolchain": false, "/modcache/cache/download/golang.org/x/sys/@v/x.zip": true} {
		if _, err := os.Lstat(from + p); (err == nil) != want {
			t.Errorf("%s is there: %v, want %v", p, err == nil, want)
		}
	}
	h.stops(t, "a Go root that is there", 4, "there is no new download here")
	if err := os.RemoveAll(from + "/go"); err != nil {
		t.Fatal(err)
	}
	host := h.path("host-go")
	write(host+"/bin/go", "the host's\n")
	write(h.path("share/doc"), "doc\n")
	dlakLink(t, h.path("share/doc"), host+"/doc")
	write(from+"/repo/build/go-toolchain", dlakXGoPin+"\n"+host+"/bin/go\n")
	h.good(t, "the host's own Go", 4, "the Go root is ready\n")
	if info, err := os.Lstat(from + "/go/doc"); err != nil || !info.Mode().IsRegular() {
		t.Errorf("a link of the host's Go root is no file in the copy: %v %v", info, err)
	}
	if _, err := os.Lstat(host + "/bin/go"); err != nil {
		t.Errorf("the host's Go root was changed: %v", err)
	}
	dlakRemove(t, host+"/doc")
	if err := os.RemoveAll(from + "/go"); err != nil {
		t.Fatal(err)
	}
	write(from+"/repo/build/go-toolchain", dlakXGoPin+"\n"+h.path("no go")+"/bin/go\n")
	h.stops(t, "a record of a Go that is not there", 4, "the Go root was not taken")
}

// dlakXGoCopy: a good copy has the bytes of the download and root's plain modes,
// and root reads the download only through the collecting account: here nobody
// can enter it but while runuser runs.
func dlakXGoCopy(t *testing.T) {
	h := dlakXGoNew(t)
	h.download(t)
	lead := h.path("out")
	chmod, err := exec.LookPath("chmod")
	if err != nil {
		t.Fatal(err)
	}
	h.stubs["runuser"] = "shift 3; " + dlakReal(chmod) + " 0700 '" + lead + "'; \"$@\"; s=$?; " + dlakReal(chmod) + " 0 '" + lead + "'; exit $s"
	dlakChmod(t, lead, 0)
	t.Cleanup(func() { os.Chmod(lead, 0o700) })
	h.good(t, "a good download", 7, dlakXGoMade+"\n")
	want := map[string]string{
		"lib/ataniq-devlaunch-go.new": "drwxr-xr-x", "lib/ataniq-devlaunch-go.new/tree": "drwxr-xr-x", "lib/ataniq-devlaunch-go.new/tree/bin": "drwxr-xr-x",
		"lib/ataniq-devlaunch-go.new/tree/bin/go": "-rwxr-xr-x", "lib/ataniq-devlaunch-go.new/tree/src": "drwxr-xr-x", "lib/ataniq-devlaunch-go.new/tree/src/a b.go": "-rw-r--r--",
		"var/ataniq-devlaunch-exchange/modcache.new": "drwxr-xr-x", "var/ataniq-devlaunch-exchange/modcache.new/tree": "drwxr-xr-x", "var/ataniq-devlaunch-exchange/modcache.new/tree/cache": "drwxr-xr-x",
		"var/ataniq-devlaunch-exchange/modcache.new/tree/cache/set-id": "-rwxr-xr-x", "var/ataniq-devlaunch-exchange/modcache.new/tree/cache/closed": "-rw-r--r--",
	}
	got := map[string]string{}
	for _, d := range []string{"lib", "var"} {
		for rel, v := range dlakSnapshot(t, h.path(d)) {
			if mode, _, _ := strings.Cut(v, " "); strings.Contains(rel, ".new") {
				got[d+"/"+rel] = mode
			}
		}
	}
	if !maps.Equal(got, want) {
		t.Errorf("the copies are\n%v\nwant\n%v", got, want)
	}
	if b, err := os.ReadFile(h.goDir() + ".new/tree/src/a b.go"); err != nil || string(b) != "package a\n" {
		t.Errorf("a copied file is %q %v", b, err)
	}
	h.good(t, "the check of the copies", 8, dlakXGoGood)
	h.stops(t, "a second copy over the first", 7, "is not a new folder")
	h.good(t, "what an earlier try left", 5, "")
	h.good(t, "a copy after that", 7, dlakXGoMade+"\n")

	// What is not a file or a folder, a copy that was cut and a download that the
	// account cannot read: the copies stay closed.
	for what, c := range map[string]struct {
		change func(h *dlakXGoHost, from string)
		want   string
	}{
		"a link to a file":       {func(h *dlakXGoHost, from string) { dlakLink(t, h.path("secret"), from+"/go/link") }, "the copy of go holds more than"},
		"a link inside the tree": {func(h *dlakXGoHost, from string) { dlakLink(t, "bin/go", from+"/go/link") }, "the copy of go holds more than"},
		"a FIFO in the modules": {func(h *dlakXGoHost, from string) {
			if err := exec.Command("mkfifo", from+"/modcache/cache/fifo").Run(); err != nil {
				t.Fatal(err)
			}
		}, "the copy of modcache holds more than"},
		"a tree that is too big": {func(h *dlakXGoHost, from string) {
			dlakWrite(t, from+"/go/big", strings.Repeat("x", 1<<20))
			h.replace = []string{"head -c 1073741824", "head -c 65536"}
		}, "the copy of go failed"},
		"no modules":             {func(h *dlakXGoHost, from string) { os.RemoveAll(from + "/modcache") }, "the copy of modcache failed"},
		"a file nobody may read": {func(h *dlakXGoHost, from string) { dlakChmod(t, from+"/go/src/a b.go", 0) }, "the copy of go failed"},
	} {
		h := dlakXGoNew(t)
		dlakWrite(t, h.path("secret"), "secret\n")
		c.change(&h, h.download(t))
		h.stops(t, what, 7, c.want)
		h.closed(t, what)
	}
}

// closed: after a stopped copy nobody but root can enter what is there.
func (h dlakXGoHost) closed(t *testing.T, what string) {
	t.Helper()
	for _, d := range []string{h.goDir(), h.modDir()} {
		if info, err := os.Lstat(d + ".new"); err == nil && info.Mode() != fs.ModeDir|0o700 {
			t.Errorf("%s: %s.new has the mode %v after a stop", what, filepath.Base(d), info.Mode())
		}
		if _, err := os.Lstat(d); err == nil {
			t.Errorf("%s: %s is in place after a stop", what, filepath.Base(d))
		}
	}
}

// dlakXGoMore is the stop for a copy of Go that holds a link or another thing that
// is no file and no folder, and dlakXGoMoreMod the same for the modules, which are
// copied after it.
const (
	dlakXGoMore    = "stop: the copy of go holds more than files and folders of root\n"
	dlakXGoMoreMod = "stop: the copy of modcache holds more than files and folders of root\n"
)

// dlakXGoEnd says what is wrong with the end of the copy of a stream, or nothing.
// The copy must stop or must not, as stop says. With either it may do both, and
// then a stop must print dlakXGoMore or dlakXGoMoreMod and nothing else.
func dlakXGoEnd(stop, either bool, out, errOut string, code int) string {
	if either {
		stop = code != 0
	}
	if (code != 0) != stop || (out == dlakXGoMade+"\n") == stop || either && stop && (out != "" || errOut != dlakXGoMore && errOut != dlakXGoMoreMod) {
		return fmt.Sprintf("exit %d, %q, %q, want a stop: %v, either end: %v", code, out, errOut, stop, either)
	}
	return ""
}

// dlakXGoHostile: the collecting account could change the stream itself. Whatever
// comes, root's tar writes nothing outside the new folder, and what is opened is
// plain.
func dlakXGoHostile(t *testing.T) {
	body := strings.Repeat("from the stream\n", 32) // one block of the stream
	file := func(name string) tar.Header { return tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))} }
	overLink := func(o string) []tar.Header {
		return []tar.Header{{Name: "l", Typeflag: tar.TypeSymlink, Linkname: o + "/kept"}, file("l")}
	}
	tools := map[string]string{}
	for _, tool := range []string{"cat", "tar", "rm", "ln"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Fatal(err)
		}
		tools[tool] = p
	}
	for what, c := range map[string]struct {
		members func(outside string) []tar.Header
		cut     int // bytes taken off the end, so that it ends inside the text of a file
		stop    bool
		either  bool   // it may stop or not
		tar     string // a stand-in for root's tar
	}{
		"a name with ..":      {members: func(string) []tar.Header { return []tar.Header{file("../../x"), file("a/../../../x")} }, stop: true},
		"an absolute name":    {members: func(o string) []tar.Header { return []tar.Header{file(o + "/x")} }},
		"a write over a file": {members: func(o string) []tar.Header { return []tar.Header{file(o + "/kept")} }},
		"a write through a link": {members: func(o string) []tar.Header {
			return []tar.Header{{Name: "l", Typeflag: tar.TypeSymlink, Linkname: o}, file("l/x")}
		}, stop: true},
		"a write through a link with ..": {members: func(string) []tar.Header {
			return []tar.Header{{Name: "l", Typeflag: tar.TypeSymlink, Linkname: "../../../outside"}, file("l/x")}
		}, stop: true},
		// The end of this one depends on the file system. GNU tar first makes an
		// empty file in the place of a link that leads outside, and makes the link
		// after the last member if that file is still there. It knows the file by its
		// number. ext4 can give the number of the removed file to the next one, the
		// "l" of the stream: tar takes it for its own and puts the link there, and the
		// kit stops. tmpfs and btrfs give a new number, and the file stays. Both ends
		// are safe. The kit makes two copies, and each can end in its own way, so the
		// three cases after this one bring about each end on every machine.
		"a write over a linked file": {members: overLink, either: true},
		// With -P tar makes the link at once, and the file then takes its place.
		"a write over a linked file, and the file stays": {members: overLink, tar: dlakExecReal(tools["tar"]) + ` -P "$@"`},
		"a write over a linked file, and the link comes back": {members: overLink, stop: true, tar: dlakReal(tools["tar"]) + ` "$@" || exit 1
for d; do case $d in */tree) ` + dlakReal(tools["rm"]) + ` -- "$d/l" && ` + dlakReal(tools["ln"]) + ` -s ../../../outside/kept "$d/l" || exit 1 ;; esac; done`},
		"a write over a linked file, and the link comes back in the second copy": {members: overLink, stop: true, tar: dlakReal(tools["tar"]) + ` -P "$@" || exit 1
for d; do case $d in */modcache.new/tree) ` + dlakReal(tools["rm"]) + ` -- "$d/l" && ` + dlakReal(tools["ln"]) + ` -s ../../../outside/kept "$d/l" || exit 1 ;; esac; done`},
		"a hard link to a file outside": {members: func(o string) []tar.Header {
			return []tar.Header{{Name: "h", Typeflag: tar.TypeLink, Linkname: o + "/kept"}}
		}, stop: true},
		"an open folder and a FIFO": {members: func(string) []tar.Header {
			return []tar.Header{{Name: "./", Typeflag: tar.TypeDir, Mode: 0o777}, {Name: "../", Typeflag: tar.TypeDir, Mode: 0o777}, {Name: "f", Typeflag: tar.TypeFifo, Mode: 0o666}}
		}, stop: true},
		"set-id bits": {members: func(string) []tar.Header {
			f := file("s")
			f.Mode, f.Uid, f.Gid = 0o6777, 4242, 4242
			return []tar.Header{f}
		}},
		"a stream that was cut": {members: func(string) []tar.Header { return []tar.Header{file("a"), file("b")} }, cut: 1024 + 256, stop: true},
	} {
		h := dlakXGoNew(t)
		outside := h.path("outside")
		dlakMkdir(t, outside)
		dlakWrite(t, outside+"/kept", "kept\n")
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		for _, m := range c.members(outside) {
			if err := w.WriteHeader(&m); err != nil {
				t.Fatalf("%s: %v", what, err)
			}
			if m.Size > 0 {
				w.Write([]byte(body))
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		stream := h.path("stream")
		dlakWrite(t, stream, b.String()[:b.Len()-c.cut])
		h.stubs["runuser"] = dlakExecReal(tools["cat"]) + " '" + stream + "'"
		if c.tar != "" {
			h.stubs["tar"] = c.tar
		}
		before := dlakSnapshot(t, outside)
		out, errOut, code := h.run(t, 7)
		if !maps.Equal(dlakSnapshot(t, outside), before) {
			t.Errorf("%s: root's tar wrote outside: %v", what, dlakSnapshot(t, outside))
		}
		for rel, v := range dlakSnapshot(t, h.dir) {
			tree := strings.HasPrefix(rel, "lib/ataniq-devlaunch-go.new/tree/") || strings.HasPrefix(rel, "var/ataniq-devlaunch-exchange/modcache.new/tree/")
			if !tree && strings.HasSuffix(v, " "+dlakSha([]byte(body))) {
				t.Errorf("%s: a file of the stream is at %s", what, rel)
			}
			if tree && code == 0 && !slices.Contains([]string{"drwxr-xr-x", "-rw-r--r--", "-rwxr-xr-x"}, v[:10]) {
				t.Errorf("%s: an open copy holds %s of mode %s", what, rel, v[:10])
			}
		}
		if fault := dlakXGoEnd(c.stop, c.either, out, errOut, code); fault != "" {
			t.Errorf("%s: %s", what, fault)
		}
		if c.tar != "" { // the case that may have either end takes this one too
			if fault := dlakXGoEnd(false, true, out, errOut, code); fault != "" {
				t.Errorf("%s: %s", what, fault)
			}
		}
		if code != 0 {
			h.closed(t, what)
		}
	}
	// Which ends the case with two ends takes, and that a case with one takes only
	// that one.
	for _, c := range []struct {
		out, errOut        string
		code               int
		open, stop, either bool
	}{
		{out: dlakXGoMade + "\n", open: true, either: true},
		{errOut: dlakXGoMore, code: 1, stop: true, either: true},
		{errOut: dlakXGoMoreMod, code: 1, stop: true, either: true},
		{errOut: "stop: the copy of go failed\n", code: 1, stop: true},
		{errOut: "another word\n" + dlakXGoMore, code: 1, stop: true},
		{out: "another word\n", errOut: dlakXGoMore, code: 1, stop: true},
		{out: dlakXGoMade + "\n", errOut: dlakXGoMore, code: 1},
		{errOut: dlakXGoMore},
	} {
		for _, j := range []struct{ stop, either, takes bool }{{false, false, c.open}, {true, false, c.stop}, {false, true, c.either}} {
			if fault := dlakXGoEnd(j.stop, j.either, c.out, c.errOut, c.code); (fault == "") != j.takes {
				t.Errorf("exit %d, %q, %q, judged for a stop: %v, either end: %v: %q, want it taken: %v", c.code, c.out, c.errOut, j.stop, j.either, fault, j.takes)
			}
		}
	}
}

// dlakXGoCheck: the check of the final places: the four lines for the right
// folders, and a stop for each thing that is not right.
func dlakXGoCheck(t *testing.T) {
	place := func(t *testing.T, version, download, verify string) dlakXGoHost {
		h := dlakXGoNew(t)
		for _, d := range []string{h.goDir(), h.goDir() + "/bin", h.modDir()} {
			dlakMkdir(t, d)
			dlakChmod(t, d, 0o755)
		}
		dlakWrite(t, h.goDir()+"/bin/go", h.fakeGo(h.modDir(), version, download, verify))
		dlakChmod(t, h.goDir()+"/bin/go", 0o755)
		dlakWrite(t, h.modDir()+"/m", "m\n")
		dlakChmod(t, h.modDir()+"/m", 0o644)
		return h
	}
	good := func(t *testing.T) dlakXGoHost { return place(t, dlakXGoSaysVersion, ":", dlakXGoSaysAll) }
	good(t).good(t, "the right folders", 10, dlakXGoGood)
	for what, c := range map[string]struct{ version, download, verify, want string }{
		"another version":     {"echo 'go version go1.99.2 linux/amd64'", ":", dlakXGoSaysAll, "stop: another Go: go version go1.99.2 linux/amd64\n"},
		"another platform":    {"echo 'go version go1.99.1 linux/arm64'", ":", dlakXGoSaysAll, "stop: another Go: "},
		"a longer version":    {"echo '" + dlakXGoVer + "0'", ":", dlakXGoSaysAll, "stop: another Go: "},
		"a module missing":    {dlakXGoSaysVersion, "echo 'go: module lookup disabled by GOPROXY=off' >&2; exit 1", dlakXGoSaysAll, "stop: a module is missing or another: go: module lookup disabled"},
		"a quiet failure":     {dlakXGoSaysVersion, "exit 1", dlakXGoSaysAll, "stop: a module is missing or another: \n"},
		"a changed module":    {dlakXGoSaysVersion, ":", "echo 'x v1.0.0: dir has been modified'; exit 1", "stop: a module was changed: x v1.0.0: dir has been modified\n"},
		"bytes for terminals": {`printf '\033]0;x\007\n'`, ":", dlakXGoSaysAll, "stop: another Go: ?]0;x?\n"},
		"very many bytes":     {"while echo xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx; do :; done 2> /dev/null", ":", dlakXGoSaysAll, "stop: another Go: xxxx"},
	} {
		h := place(t, c.version, c.download, c.verify)
		h.stops(t, what, 10, strings.TrimSuffix(c.want, "\n"))
		_, errOut, _ := h.run(t, 10)
		if !strings.HasPrefix(errOut, strings.TrimSuffix(c.want, "\n")) || strings.HasSuffix(c.want, "\n") && errOut != c.want || len(errOut) > 2100 {
			t.Errorf("%s: %q, want %q", what, errOut, c.want)
		}
	}
	const not = "is missing or holds more than files and folders of root"
	for what, change := range map[string]func(h *dlakXGoHost){
		"no Go folder":     func(h *dlakXGoHost) { os.RemoveAll(h.goDir()) },
		"no module folder": func(h *dlakXGoHost) { os.RemoveAll(h.modDir()) },
		"a link for the Go folder": func(h *dlakXGoHost) {
			if err := os.Rename(h.goDir(), h.path("elsewhere")); err != nil {
				t.Fatal(err)
			}
			dlakLink(t, h.path("elsewhere"), h.goDir())
		},
		"a link in the modules":      func(h *dlakXGoHost) { dlakLink(t, "m", h.modDir()+"/l") },
		"a file others may write":    func(h *dlakXGoHost) { dlakChmod(t, h.modDir()+"/m", 0o646) },
		"a folder a group may write": func(h *dlakXGoHost) { dlakChmod(t, h.goDir()+"/bin", 0o775) },
		"a set-id file":              func(h *dlakXGoHost) { dlakChmod(t, h.modDir()+"/m", 0o755|fs.ModeSetuid) },
		"another owner":              func(h *dlakXGoHost) { h.replace = []string{"-user 0 ", "-user 4242 "} },
		"another group":              func(h *dlakXGoHost) { h.replace = []string{"-group 0 ", "-group 4242 "} },
		"a folder it cannot read":    func(h *dlakXGoHost) { h.stubs["find"] = "exit 1" },
	} {
		h := good(t)
		change(&h)
		h.stops(t, what, 10, not)
	}
}

// dlakXGoPlace: the renames keep an older folder, and stop before the first one
// when something is in the way.
func dlakXGoPlace(t *testing.T) {
	h := dlakXGoNew(t)
	dirs := []string{h.goDir(), h.modDir()}
	stage := func(mark string) {
		t.Helper()
		for _, d := range dirs {
			dlakMkdir(t, d+".new")
			dlakMkdir(t, d+".new/tree")
			dlakWrite(t, d+".new/tree/mark", mark)
		}
	}
	holds := func(what, suffix, mark string) {
		t.Helper()
		for _, d := range dirs {
			b, err := os.ReadFile(d + suffix + "/mark")
			if mark == "" && err == nil || mark != "" && string(b) != mark {
				t.Errorf("%s: %s%s holds %q %v, want %q", what, filepath.Base(d), suffix, b, err, mark)
			}
		}
	}
	h.stops(t, "no copies", 9, "nothing was renamed")
	stage("one")
	h.good(t, "the first folders", 9, dlakXGoPlaced+"\n")
	holds("the first folders", "", "one")
	holds("the first folders", ".old", "")
	stage("two")
	h.good(t, "a replacement", 9, dlakXGoPlaced+"\n")
	holds("a replacement", "", "two")
	holds("a replacement", ".old", "one")
	stage("three")
	h.stops(t, "an older folder that was not removed", 9, "is still there, nothing was renamed")
	holds("an older folder that was not removed", "", "two")
	holds("an older folder that was not removed", ".old", "one")
	h.good(t, "the older folders", 11, "")
	holds("the older folders", ".old", "")
	holds("the older folders", "", "two")
	if err := os.RemoveAll(h.modDir() + ".new"); err != nil {
		t.Fatal(err)
	}
	h.stops(t, "one copy of two", 9, "nothing was renamed")
	holds("one copy of two", "", "two")
	// The way back that the step names, for each folder.
	h.good(t, "what is left", 5, "")
	stage("four")
	h.good(t, "a bad replacement", 9, dlakXGoPlaced+"\n")
	for _, d := range dirs {
		back := strings.ReplaceAll("rm -r -f -- FOLDER && mv -T -- FOLDER.old FOLDER", "FOLDER", d)
		if out, err := exec.Command(testShPath, "-c", back).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	holds("the way back", "", "two")
	holds("the way back", ".old", "")
}

func dlakXGoGuide(t *testing.T) {
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	readme := string(dlakRead(t, dlakReadme))
	_, section, ok := strings.Cut(readme, "\n### The Go folders of the machine\n")
	if !ok {
		t.Fatal("the README has no part ### The Go folders of the machine")
	}
	section, _, _ = strings.Cut(section, "\n### ")
	// The table names each of the twelve commands, who types it and its answer.
	var rows [][3]string
	for _, g := range regexp.MustCompile("(?m)^\\| ([0-9]+) \\| ([a-z ]+) \\| .* \\| (.*) \\|$").FindAllStringSubmatch(section, -1) {
		rows = append(rows, [3]string{g[1], g[2], g[3]})
	}
	const lead = "the collecting account"
	want := [][3]string{
		{"1", lead, "`space: enough`"}, {"2", lead, "`the download folder is ready`"}, {"3", lead, "last line `go version goVERSION linux/amd64`"},
		{"4", lead, "`the Go root is ready`"}, {"5", "root", "nothing"}, {"6", "root", "nothing"}, {"7", "root", "`" + dlakXGoMade + "`"},
		{"8", "root", "the four lines below"}, {"9", "root", "`" + dlakXGoPlaced + "`"}, {"10", "root", "the four lines below"},
		{"11", "root", "nothing"}, {"12", lead, "nothing"},
	}
	if !slices.Equal(rows, want) {
		t.Errorf("the README's commands are %v, want %v", rows, want)
	}
	if lines := "\n```\n" + strings.Replace(dlakXGoGood, dlakXGoPin, "VERSION", 1) + "```\n"; !strings.Contains(section, lines) {
		t.Errorf("the README does not show the four lines %q", lines)
	}
	for _, w := range []string{"`" + dlakXGoRoot + "`", "`" + dlakXGoCache + "`", "For any other template the output is what it was.",
		"So root opens no path in that folder", "never as root", "What the check does not show:", "type command 10 alone",
		"The two folders belong to the machine and not to one project", "`rm -r -- " + dlakXGoRoot + " " + dlakXGoCache + "`",
		"Commands 1 to 4 and 12 refuse any other account, root too:",
		"The collecting account must be the account that ran the kit, because `OUT` has mode 0700, and it must be able to read the checkout.",
		"That way back holds only when command 9 was typed in the same try.",
		"Typed alone, as this first look, it has then removed and renamed nothing, and there is no way back to take: do the whole step",
		"The folders serve every project of this machine. So every account that verifies with them must be one that the owner trusts as much as the account that brought the Go.",
		"the kit prints no step that does", "stop: type no further command, start no verify and report"} {
		if !strings.Contains(flat(section), w) {
			t.Errorf("the README's part does not say: %s", w)
		}
	}
	_, behind, _ := strings.Cut(readme, "\n### What stays behind\n")
	behind, _, _ = strings.Cut(behind, "\n## ")
	if !strings.Contains(flat(behind), "The two Go folders that `exchange-go` made.") {
		t.Error("the part on what stays behind does not name the two Go folders")
	}
	exchange := flat(string(dlakRead(t, "qualification/exchange/README.md")))
	if strings.Contains(exchange, "not built yet") {
		t.Error("the exchange guide still says that the step is not built")
	}
	for _, w := range []string{"with the step `exchange-go` of the agent kit", "## The first verify on a machine", "so the agent kit prints no such step",
		"The first verify of a lead's branch is also the first run of the gates on that machine."} {
		if !strings.Contains(exchange, w) {
			t.Errorf("the exchange guide does not say: %s", w)
		}
	}
	// Why there is no such step: verify takes a lead's branch only.
	if verify := string(dlakRead(t, "cmd/ataniq-intake/cmd_verify.go")); !strings.Contains(verify, "tipRef, err := mirror.LeadRef(role, b)\n") || strings.Contains(verify, "UpstreamRef") {
		t.Error("verify takes another branch than a lead's: the guides say that it does not")
	}
	if frag := flat(string(dlakRead(t, "changelog.d/added-exchange-go-step.md"))); !strings.Contains(frag, "`exchange-go`") || !strings.Contains(frag, "`--exchange-template`") {
		t.Error("the changelog fragment does not name the step and the option")
	}
}
