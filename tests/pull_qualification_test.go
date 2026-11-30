package tests

// The checks of qualification/pull-deploy/qualify.sh, the owner's
// qualification of the authority host's pull on a scratch machine. The tests
// run only its --self-test and --dry, with a recording stub on PATH for every
// program it could call (none may be called), and its --run only where it is
// refused (not as root). They hold the unit the script copies from the pull
// helper to the line the helper's --self-test prints, its netproof and
// ah-fetch commands to the shipped verb and helper, the texts its checks wait
// for to the code that prints them, and the agent rule to AGENTS.md and
// CLAUDE.md.

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const (
	pqScript = "qualification/pull-deploy/qualify.sh"
	pqReadme = "qualification/pull-deploy/README.md"
	pqHelper = "deploy/authority-host/share/ah-fetch"
	// pqAllow is the allowed address of the run (a documentation address).
	pqAllow = "192.0.2.10"
	pqID    = "0001-0123456"
	pqFetch = "/usr/local/sbin/ah-fetch"
	// pqUnit is the unit name --self-test prints for its sample unit.
	pqUnit = "ah-qualify-RUNID-NAME"
)

// pqExtraStubs are programs beyond the script's tool list that a careless
// change could call: shells, the binaries under test, and common tools.
var pqExtraStubs = strings.Fields("sh bash dash env sshd nologin bpftool ah-switch ah-fetch ah-release ah-noaicheck sudo find xargs wc chown ln mv touch python3 perl journalctl")

// pqFix is a folder of recording stubs and an empty working folder.
type pqFix struct {
	t                *testing.T
	stubs, cwd, logf string
}

func newPq(t *testing.T) *pqFix {
	t.Helper()
	base := t.TempDir()
	f := &pqFix{t: t, stubs: filepath.Join(base, "stubs"), cwd: filepath.Join(base, "cwd"), logf: filepath.Join(base, "calls")}
	for _, d := range []string{f.stubs, f.cwd} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	names := append(pqTools(t), pqExtraStubs...)
	for _, name := range names {
		body := "#!/bin/sh\nprintf '%s\\n' \"" + name + " $*\" >>'" + f.logf + "'\nexit 0\n"
		if err := os.WriteFile(filepath.Join(f.stubs, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// pqTools is the script's own list of the tools a run needs.
func pqTools(t *testing.T) []string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^TOOLS='([^']+)'$`).FindStringSubmatch(string(mustRead(t, filepath.Join(root(t), pqScript))))
	if m == nil {
		t.Fatal("qualify.sh has no TOOLS line")
	}
	return strings.Fields(m[1])
}

// run runs the script with only the stubs on PATH and returns its output
// (both streams) and exit status.
func (f *pqFix) run(args ...string) (string, int) {
	f.t.Helper()
	cmd := exec.Command("/bin/sh", append([]string{filepath.Join(root(f.t), pqScript)}, args...)...)
	cmd.Dir = f.cwd
	cmd.Env = []string{"PATH=" + f.stubs, "HOME=" + f.cwd, "LC_ALL=C"}
	cmd.Stdin = strings.NewReader("scratch\nyes\n")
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
			f.t.Fatalf("qualify.sh did not run: %v", err)
		}
		return out.String(), 0
	case <-time.After(60 * time.Second):
		_ = cmd.Process.Kill()
		f.t.Fatalf("qualify.sh did not end:\n%s", out.String())
	}
	return "", -1
}

// nothingRan fails when a stub was called or the working folder changed.
func (f *pqFix) nothingRan(mode string) {
	f.t.Helper()
	if data, err := os.ReadFile(f.logf); err == nil {
		f.t.Errorf("%s ran programs:\n%s", mode, data)
	}
	if entries, err := os.ReadDir(f.cwd); err != nil || len(entries) != 0 {
		f.t.Errorf("%s wrote into its working folder: %v %v", mode, entries, err)
	}
}

// pqOut runs the script in a mode that must succeed and run nothing.
func pqOut(t *testing.T, args ...string) string {
	t.Helper()
	f := newPq(t)
	out, code := f.run(args...)
	if code != 0 {
		t.Fatalf("qualify.sh %v: exit %d\n%s", args, code, out)
	}
	f.nothingRan(strings.Join(args, " "))
	return out
}

// pqHelperSelfTest is the output of the helper's own --self-test.
func pqHelperSelfTest(t *testing.T) string {
	t.Helper()
	cmd := exec.Command("/bin/sh", filepath.Join(root(t), pqHelper), "--self-test")
	cmd.Dir = t.TempDir()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ah-fetch --self-test: %v\n%s", err, out)
	}
	return string(out)
}

// pqLine returns the rest of the one line that starts with prefix.
func pqLine(t *testing.T, out, prefix string) string {
	t.Helper()
	var found []string
	for line := range strings.Lines(out) {
		if rest, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), prefix); ok {
			found = append(found, rest)
		}
	}
	if len(found) != 1 {
		t.Fatalf("want one line starting %q, have %d in:\n%s", prefix, len(found), out)
	}
	return found[0]
}

// --self-test and --dry run nothing: every program the script could call is
// a recording stub, and none is called; nothing is written.
func TestPullQualifSelfTestAndDryRunNothing(t *testing.T) {
	st := pqOut(t, "--self-test")
	if !strings.HasPrefix(st, "qualify.sh --self-test: nothing was run, read or written\n") {
		t.Errorf("--self-test does not say it ran nothing:\n%s", st)
	}
	for _, args := range [][]string{{"--dry"}, {"--dry", "--bins", "/srv/pq/bin", "--src", "/srv/pq/authority-host", "--results", "/srv/pq/results"}} {
		out := pqOut(t, args...)
		if !strings.Contains(out, "nothing was run, read or written") || !strings.Contains(out, "an agent runs only --dry and --self-test") {
			t.Errorf("--dry does not say what it is:\n%s", out)
		}
		// Every step and every check of the run is printed.
		for _, want := range []string{"step 0: preflight", "step 0: setup", "step 1:", "step 2:", "step 3:", "step 4:", "step 5:", "step 6:", "step cleanup:",
			"check 1a:", "check 1b:", "check 1c:", "check 2a:", "check 2b:", "check 2c:", "check 2d:", "check 3a:", "check 3b:",
			"check 4a:", "check 4b:", "check 4c:", "check 4d:", "check 5a:", "check 5b:", "check 5c:"} {
			if !strings.Contains(out, want) {
				t.Errorf("--dry %v does not print %q", args, want)
			}
		}
	}
	out := pqOut(t, "--dry", "--bins", "/srv/pq/bin", "--src", "/srv/pq/authority-host")
	for _, want := range []string{"run: /srv/pq/bin/ah-release build --out ", "run: sh /srv/pq/authority-host/share/ah-fetch --self-test", "/root/pull-qualification/RUNID/1a-netproof.txt"} {
		if !strings.Contains(out, want) {
			t.Errorf("--dry does not use the given folders: %q", want)
		}
	}
}

// --run is refused when not root, before anything is run or read, and so are
// usage errors.
func TestPullQualifRunRefusedWhenNotRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the refusal of --run needs a user that is not root")
	}
	for _, args := range [][]string{{"--run"}, {"--run", "--bins", "/srv/pq/bin", "--src", "/srv/pq/authority-host"}} {
		f := newPq(t)
		out, code := f.run(args...)
		if code != 2 || !strings.Contains(out, "--run is the owner's, as root, on a throwaway machine") || !strings.Contains(out, "an agent runs only --dry or --self-test") {
			t.Errorf("qualify.sh %v: exit %d, want 2 and the refusal:\n%s", args, code, out)
		}
		f.nothingRan("--run as a user")
	}
	for _, args := range [][]string{{}, {"--dry", "--run"}, {"--self-test", "--bins", "/srv/pq/bin"}, {"--dry", "--bins"}, {"--check"}} {
		f := newPq(t)
		out, code := f.run(args...)
		if code != 2 || !strings.Contains(out, "usage: qualify.sh --run --bins DIR --src DIR") {
			t.Errorf("qualify.sh %v: exit %d, want 2 and the usage:\n%s", args, code, out)
		}
		f.nothingRan("a usage error")
	}
}

// The unit the script makes is the helper's own: its line, with the
// helper's placeholders, is the one ah-fetch --self-test prints, and each
// variant differs from it only as the step that uses it says.
func TestPullQualifHelperUnit(t *testing.T) {
	st := pqOut(t, "--self-test")
	helper := pqLine(t, pqHelperSelfTest(t), "fetch: ")
	if got := pqLine(t, st, "helper-unit: "); got != helper {
		t.Errorf("the helper unit of qualify.sh is not the helper's:\n%s\nwant\n%s", got, helper)
	}
	asHelper := strings.NewReplacer(pqUnit, "ah-fetch-SUFFIX", "IPAddressAllow="+pqAllow, "IPAddressAllow=AI-HOST-ADDR",
		"releases@"+pqAllow, "releases@AI-HOST-ADDR", "Port=22022", "Port=AI-PORT", "/var/lib/ah-qualify/units/NAME", "WORK")
	unit := pqLine(t, st, "unit helper: ")
	if got := asHelper.Replace(unit); got != helper {
		t.Errorf("unit helper, with the helper's placeholders, is not the helper's line:\n%s", got)
	}
	probe := regexp.MustCompile(` -p 'ExecStartPre=[^ ]+ -c "[^"]*"' -p 'ExecStartPre=\+[^']*'`)
	ip := " -p IPAddressDeny=any -p IPAddressAllow=" + pqAllow
	if !probe.MatchString(unit) || !strings.Contains(unit, ip) {
		t.Fatalf("unit helper has no probe or no address lines:\n%s", unit)
	}
	tail := " -- /usr/bin/sh -c "
	for _, c := range []struct {
		variant string
		want    func(string) string
	}{
		{"noip", func(u string) string { return strings.Replace(probe.ReplaceAllString(u, ""), ip, "", 1) }},
		{"acct", func(u string) string {
			u = strings.Replace(probe.ReplaceAllString(u, ""), ip, "", 1)
			return strings.Replace(u, tail, " -p IPAccounting=yes"+tail, 1)
		}},
		{"slice", func(u string) string {
			return strings.Replace(probe.ReplaceAllString(u, ""), "--unit="+pqUnit, "--unit="+pqUnit+" --slice=ahqualifyRUNID.slice", 1)
		}},
		{"rni", func(u string) string {
			return strings.Replace(probe.ReplaceAllString(u, ""), tail, " -p RestrictNetworkInterfaces=lo"+tail, 1)
		}},
	} {
		if got, want := pqLine(t, st, "unit "+c.variant+": "), c.want(unit); got != want {
			t.Errorf("unit %s differs from the helper's unit by more than its step says:\n%s\nwant\n%s", c.variant, got, want)
		}
	}
	check := pqLine(t, st, "unit check: ")
	head, _, _ := strings.Cut(unit, tail)
	if !strings.HasPrefix(check, head+tail) || !strings.HasSuffix(check, " ah-qualify-check <GATE-FIFO") {
		t.Errorf("unit check is not the helper's unit with the reach checks in place of the gate:\n%s", check)
	}
	for _, want := range []string{"for t in 127.0.0.1 '[::1]' 192.0.2.20; do", "-P 22022", "echo \"target $t: $m\""} {
		if !strings.Contains(check, want) {
			t.Errorf("unit check does not hold %q", want)
		}
	}
}

// The netproof and ah-fetch commands are exactly as the shipped verb and
// helper take them, and the texts the checks wait for are the code's.
func TestPullQualifCommands(t *testing.T) {
	st := pqOut(t, "--self-test")
	dry := pqOut(t, "--dry", "--bins", "/srv/pq/bin", "--src", "/srv/pq/authority-host")
	hst := pqHelperSelfTest(t)
	gate := regexp.MustCompile(`(?m)^gate: (\S+ netproof ah-fetch-SUFFIX\.service --allow AI-HOST-ADDR), then one byte;`).FindStringSubmatch(hst)
	if gate == nil {
		t.Fatalf("the helper's --self-test names no netproof command:\n%s", hst)
	}
	sw, _, _ := strings.Cut(gate[1], " ")
	if !strings.Contains(hst, "stage: "+sw+" stage ID --from ARCHIVE") {
		t.Errorf("the helper's switch is not %s", sw)
	}
	netproof := strings.NewReplacer("ah-fetch-SUFFIX", pqUnit, "AI-HOST-ADDR", pqAllow).Replace(gate[1])
	if got := pqLine(t, st, "netproof: "); got != netproof {
		t.Errorf("netproof: %s, want the helper's command %s", got, netproof)
	}
	for _, p := range []string{"netproof-nobody: setpriv --reuid=nobody --regid=nobody --clear-groups ", "netproof-nocaps: setpriv --inh-caps=-all --bounding-set=-all "} {
		if got := pqLine(t, st, p); got != netproof {
			t.Errorf("%s%s, want the helper's command %s", p, got, netproof)
		}
	}
	usage := string(mustRead(t, filepath.Join(root(t), "cmd/ah-switch/main.go")))
	if !strings.Contains(usage, "       ah-switch netproof UNIT --allow ADDR\n") {
		t.Error("the switch's usage does not name netproof UNIT --allow ADDR")
	}
	// Every netproof of the dry run is that command, on a unit the dry run
	// started before it.
	np := regexp.MustCompile(`^    run: (setpriv [^/]+ )?` + regexp.QuoteMeta(sw) + ` netproof (ah-qualify-RUNID-[a-z]+)\.service --allow ` + regexp.QuoteMeta(pqAllow) + ` >\S+ 2>&1$`)
	n := 0
	for line := range strings.Lines(dry) {
		line = strings.TrimSuffix(line, "\n")
		if !strings.Contains(line, " netproof ") || !strings.HasPrefix(line, "    run: ") {
			continue
		}
		m := np.FindStringSubmatch(line)
		if m == nil {
			t.Errorf("a netproof of --dry is not the helper's command: %s", line)
			continue
		}
		n++
		if before, _, _ := strings.Cut(dry, line); !strings.Contains(before, "--unit="+m[2]+" ") {
			t.Errorf("--dry runs netproof on %s before it starts that unit", m[2])
		}
	}
	if n != 8 {
		t.Errorf("--dry runs netproof %d times, want 8 (1a, 1b, 1c, 2a to 2d, 4d)", n)
	}
	// ah-fetch: installed where the helper's switch is, run with the one ID,
	// as the helper's header says, and the ID is of the helper's grammar.
	helper := string(mustRead(t, filepath.Join(root(t), pqHelper)))
	if !strings.Contains(helper, "#   sudo ah-fetch [--counter-jump N] [--second-builder-digest HEX] ID\n") {
		t.Error("the helper's header does not name ah-fetch ID")
	}
	// The first pull of the run has no current, so it needs a matching
	// second build: the run builds the same inputs twice and gives the
	// second archive's digest.
	if got := pqLine(t, st, "fetch: "); got != pqFetch+" --second-builder-digest SHA256-OF-THE-SECOND-BUILD "+pqID {
		t.Errorf("fetch: %s, want %s --second-builder-digest SHA256-OF-THE-SECOND-BUILD %s", got, pqFetch, pqID)
	}
	if filepath.Dir(pqFetch) != filepath.Dir(sw) {
		t.Errorf("ah-fetch at %s is not beside the switch %s", pqFetch, sw)
	}
	grammar := regexp.MustCompile(pqLine(t, hst, "id grammar: "))
	if !grammar.MatchString(pqID) {
		t.Errorf("the release ID %s is not of the helper's grammar", pqID)
	}
	for _, want := range []string{"    run at your terminal: " + pqFetch + " --second-builder-digest SHA256-OF-THE-SECOND-BUILD " + pqID + "\n", "    run: install -m 0755 -o root -g root /srv/pq/authority-host/share/ah-fetch " + pqFetch + "\n"} {
		if !strings.Contains(dry, want) {
			t.Errorf("--dry does not print %q", want)
		}
	}
	// The second build that stands in for the second builder is the filled
	// release's build again, with the same arguments but its own folder, and
	// it comes before the pull.
	var builds []string
	for line := range strings.Lines(dry) {
		if strings.Contains(line, "/bin/ah-release build ") && strings.Contains(line, "--src /var/lib/ah-qualify/filled ") {
			builds = append(builds, strings.TrimSpace(line))
		}
	}
	if len(builds) != 2 || strings.Replace(builds[0], "--out /var/lib/ah-qualify/build ", "--out /var/lib/ah-qualify/build-second ", 1) != strings.Replace(builds[1], "5d-build-second.txt", "5d-build.txt", 1) {
		t.Errorf("--dry does not build the filled release twice with the same inputs: %q", builds)
	} else if strings.Index(dry, builds[1]) > strings.Index(dry, "run at your terminal: "+pqFetch) {
		t.Error("--dry runs the second build after the pull")
	}
	// fetch.conf holds only keys the helper reads, with the right values.
	conf := regexp.MustCompile(`(?s)fetch\.conf:\n((?:        [^\n]*\n)+)`).FindStringSubmatch(st)
	if conf == nil {
		t.Fatal("--self-test prints no fetch.conf")
	}
	for _, line := range strings.Fields(conf[1]) {
		key, _, _ := strings.Cut(line, "=")
		if !strings.Contains(helper, "      "+key+"=*)") {
			t.Errorf("fetch.conf key %s is not one the helper reads", key)
		}
	}
	if !strings.Contains(conf[1], "AI_HOST="+pqAllow+"\n") || !strings.Contains(conf[1], "AI_PORT=22022\n") {
		t.Errorf("fetch.conf does not name the test export:\n%s", conf[1])
	}
	// The bootstrap and the release builder are run as their usage says.
	boot := string(mustRead(t, filepath.Join(root(t), "deploy/authority-host/bootstrap/host-bootstrap.sh")))
	if !strings.Contains(boot, "[--dry | --apply] --switch-bin FILE --switch-sha256 HEX") ||
		!strings.Contains(dry, "    run: sh /srv/pq/authority-host/bootstrap/host-bootstrap.sh --apply --switch-bin /srv/pq/bin/ah-switch --switch-sha256 SHA256-OF-ah-switch\n") {
		t.Error("the bootstrap is not run as its usage says")
	}
	rel := string(mustRead(t, filepath.Join(root(t), "cmd/ah-release/main.go")))
	buildUsage := pqLine(t, rel, "const usage = `usage: ah-release build ")
	for _, f := range regexp.MustCompile(`--[a-z-]+`).FindAllString(pqLine(t, st, "build: "), -1) {
		if !strings.Contains(buildUsage, f+" ") && !strings.Contains(buildUsage, "["+f+" ") {
			t.Errorf("ah-release build takes no %s", f)
		}
	}
	for _, want := range []string{"ah-release check [--no-noaicheck] [--root DIR] [--require-policy] DIR/ID", "ah-release baseline --src DIR --units FILE --ports FILE [--packages FILE] --nft FILE [--out DIR] [--stamp TEXT]"} {
		if !strings.Contains(rel, want) {
			t.Errorf("ah-release's usage does not say %q", want)
		}
	}
	// The texts the checks wait for are printed by the code they check.
	for file, wants := range map[string][]string{
		"cmd/ah-switch/main.go":                          {`"netproof runs only as root: the kernel query needs it"`},
		"cmd/ah-switch/netproof_linux.go":                {`"netproof: REFUSED: %s\n"`},
		"internal/authorityhost/netproof/proof.go":       {`"netproof %s: flags %s id %d tag %x name %s\n"`, `"IPAddressDeny is %s, not any`, `"IPAccounting is %s, not no:`, `"the parent slice %s sets %s to %s:`, `"RestrictNetworkInterfaces is %s, not empty:`},
		"internal/authorityhost/netproof/query_linux.go": {`"EPERM (the query needs root`},
		pqHelper: {"ah-fetch gate: closed, sftp not started", "RESULT=switched", `printf '%s %s %s %s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$ID" "$DIG" "$_u" "$RESULT"`, "switch to %s now? type yes"},
	} {
		text := string(mustRead(t, filepath.Join(root(t), file)))
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("%s no longer holds %s, which a check of qualify.sh waits for", file, want)
			}
		}
	}
	for _, want := range []string{"has \"$RESULTS/1a-netproof.txt\" '^netproof ingress: flags [^ ]+ id [1-9]'", "'netproof runs only as root'", "'^netproof: REFUSED: .*EPERM'",
		"'IPAddressDeny is '", "'IPAccounting is yes'", "\"the parent slice $SLICE sets IPAddressAllow\"", "'RestrictNetworkInterfaces is '", "'ah-fetch gate: closed, sftp not started'"} {
		if !strings.Contains(string(mustRead(t, filepath.Join(root(t), pqScript))), want) {
			t.Errorf("qualify.sh does not wait for %s", want)
		}
	}
}

// pqFlat is text with comment marks and line breaks folded into spaces.
func pqFlat(s string) string {
	s = strings.ReplaceAll(s, "\n# ", " ")
	return strings.Join(strings.Fields(s), " ")
}

// The agent rule: AGENTS.md and CLAUDE.md say that the script is the
// owner's, that an agent runs only --dry and --self-test, never --run, and
// name the targeted check; the script's header and the README say the same.
func TestPullQualifAgentRule(t *testing.T) {
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		text := string(mustRead(t, filepath.Join(root(t), name)))
		for _, want := range []string{
			"`qualification/pull-deploy/qualify.sh`",
			"It is run only by the owner's hand, as root, never on the authority host: an agent runs it only with `--dry` or `--self-test`, never with `--run`.",
			"`--dry` prints every step",
			"The targeted check is `sh scripts/go-tool.sh test ./tests/ -run PullQualif` after doctor.",
			"(qualification/pull-deploy/README.md)",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not say: %s", name, want)
			}
		}
	}
	for file, want := range map[string]string{
		pqScript: "An agent runs this script only with --dry or --self-test, never with --run.",
		pqReadme: "An agent runs `qualify.sh` only with `--dry` or `--self-test`, never with `--run`.",
	} {
		if !strings.Contains(pqFlat(string(mustRead(t, filepath.Join(root(t), file)))), want) {
			t.Errorf("%s does not say: %s", file, want)
		}
	}
	readme := pqFlat(string(mustRead(t, filepath.Join(root(t), pqReadme))))
	for _, want := range []string{"**`--run` is the owner's alone.**", "qualify.sh --dry [--bins DIR] [--src DIR] [--results DIR]", "qualify.sh --self-test", "-run PullQualif"} {
		if !strings.Contains(readme, want) {
			t.Errorf("the README does not say: %s", want)
		}
	}
}
