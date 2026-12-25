package tests

// The checks of qualification/pull-deploy/qualify.sh, the owner's
// qualification of the authority host's pull on a scratch machine. The tests
// run only its --self-test and --dry, with a recording stub on PATH for every
// program it could call (none may be called), and its --run only where it is
// refused (not as root). They hold the unit the script copies from the pull
// helper to the line the helper's --self-test prints, its netproof and
// ah-fetch commands to the shipped verb and helper, the texts its checks wait
// for to the code that prints them, and the agent rule to AGENTS.md.

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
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
	// pqPreOK is systemd's record of the unit's own check that exited 0, as
	// the helper and qualify.sh both match it (their shell text, in double
	// quotes).
	pqPreOK = `ExecStartPre=\\{ path=$TOOL_DIR/sh ; argv\\[\\]=.* ; ignore_errors=no ; start_time=\\[[^]]*] ; stop_time=\\[[^]]*] ; pid=[1-9][0-9]* ; code=exited ; status=0 \\}`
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
		body := testShebang + "printf '%s\\n' \"" + name + " $*\" >>'" + f.logf + "'\n"
		if name == "nft" {
			// A stubbed nft prints a ruleset, as a machine that has one does,
			// so a test that goes past the preflight's ruleset check is
			// not stopped by it.
			body += "printf '%s\\n' 'table inet filter {'  '}'\n"
		}
		body += "exit 0\n"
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
	cmd := exec.Command(testShPath, append([]string{filepath.Join(root(f.t), pqScript)}, args...)...)
	cmd.Dir = f.cwd
	cmd.Env = []string{"PATH=" + f.stubs, "HOME=" + f.cwd, "LC_ALL=C"}
	cmd.Stdin = strings.NewReader("scratch\nyes\n")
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
			f.t.Fatalf("qualify.sh did not run: %v", err)
		}
		return out.String(), 0
	case <-time.After(kitScriptPatience):
		_ = cmd.Process.Kill()
		<-done // the copying of the output has ended, so the buffer is quiet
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
	cmd := exec.Command(testShPath, filepath.Join(root(t), pqHelper), "--self-test")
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
	// The probe is the unit's one step before the gate: no privileged step
	// (an ExecStartPre= with +) follows it, in the helper or in any variant.
	probe := regexp.MustCompile(` -p 'ExecStartPre=[^ ]+ -c "[^"]*"'`)
	ip := " -p IPAddressDeny=any -p IPAddressAllow=" + pqAllow
	if !probe.MatchString(unit) || !strings.Contains(unit, ip) || strings.Count(unit, "ExecStartPre=") != 1 {
		t.Fatalf("unit helper has no probe, more than one step or no address lines:\n%s", unit)
	}
	if strings.Contains(st, "ExecStartPre=+") || strings.Contains(string(mustRead(t, filepath.Join(root(t), pqScript))), "probe.ok") {
		t.Error("qualify.sh still makes a unit with a privileged step or waits for its marker")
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
		"internal/authorityhost/netproof/proof.go":       {`"netproof %s: flags %s id %d tag %x name %s\n"`, `"IPAddressDeny is %s, not any`, `"IPAccounting is %s, not no:`, `"the parent slice %s sets %s to %s:`, `"RestrictNetworkInterfaces is %s, not unset:`},
		"internal/authorityhost/netproof/query_linux.go": {`"EPERM (the query needs root`},
		pqHelper: {"ah-fetch gate: closed, sftp not started", "RESULT=switched", `printf '%s %s %s %s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$ID" "$DIG" "$_u" "$RESULT"`, "switch to %s now? type yes",
			`2>&1 </dev/null | %s -Eqx 'ssh: connect to host %s port 9: (Operation not permitted|Connection timed out)[[:cntrl:]]{0,1}'`,
			// The gate waits for systemd's record, as qualify.sh does.
			`systemctl show -p ActiveState -p SubState -p ExecStartPre "$UNIT.service" >"$WORK/show"`, "grep -qx ActiveState=active", "grep -qx SubState=running",
			`[ "$(grep -c '^ExecStartPre=' "$WORK/show")" = 1 ]`, `grep -Eqx "` + pqPreOK + `"`},
	} {
		text := string(mustRead(t, filepath.Join(root(t), file)))
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("%s no longer holds %s, which a check of qualify.sh waits for", file, want)
			}
		}
	}
	for _, want := range []string{"has \"$RESULTS/1a-netproof.txt\" '^netproof ingress: flags [^ ]+ id [1-9]'", "'netproof runs only as root'", "'^netproof: REFUSED: .*EPERM'",
		"'IPAddressDeny is '", "'IPAccounting is yes'", "\"the parent slice $SLICE sets IPAddressAllow\"", "'RestrictNetworkInterfaces is '", "'ah-fetch gate: closed, sftp not started'",
		// ssh, sftp and sshd end their lines with "\r\n": the judges strip it.
		`has() { [ "$DRY" = 0 ] && tr -d '\r' 2>/dev/null <"$1" | grep -Eq -- "$2"; }`,
		`last_has() { [ "$DRY" = 0 ] && tail -n 1 "$1" 2>/dev/null | tr -d '\r' | grep -Eq -- "$2"; }`,
		`_cl=$(tr -d '\r' 2>/dev/null <"$RESULTS/sshd.log") || { echo unreadable; return 0; }`, `printf '%s\n' "$_cl" | grep -c 'Connection from' || :`,
		`systemctl show -p ActiveState -p SubState -p ExecStartPre "$UNAME.service" >"$UW/show" 2>/dev/null &&`,
		`_nl=$(nft list ruleset 2>/dev/null) && printf '%s\n' "$_nl" | grep -q .`,
		`2>&1 </dev/null | %s -Eqx 'ssh: connect to host %s port 9: (Operation not permitted|Connection timed out)[[:cntrl:]]{0,1}'`,
		// The units' gates are waited for on systemd's record, as the helper
		// waits for it.
		`systemctl show -p ActiveState -p SubState -p ExecStartPre "$UNAME.service" >"$UW/show"`, `has "$UW/show" '^ActiveState=active$'`, `has "$UW/show" '^SubState=running$'`,
		`[ "$(grep -c '^ExecStartPre=' "$UW/show")" = 1 ]`, `PRE_OK="^` + pqPreOK + `\$"`} {
		if !strings.Contains(string(mustRead(t, filepath.Join(root(t), pqScript))), want) {
			t.Errorf("qualify.sh does not wait for %s", want)
		}
	}
}

// pqFunc returns the body of the shell function name in the script.
func pqFunc(t *testing.T, script, name string) string {
	t.Helper()
	m := regexp.MustCompile(`(?ms)^` + regexp.QuoteMeta(name) + `\(\) \{\n(.*?)^\}\n`).FindStringSubmatch(script)
	if m == nil {
		t.Fatalf("qualify.sh has no function %s", name)
	}
	return m[1]
}

// The tally: the planned checks are the checks the run judges, and the
// run's own tally, on the sample results --self-test runs it on, passes only
// when each planned check reported exactly once and none failed. A check
// whose setup fails before its judge is a FAIL with its reason: a control
// whose unit does not start, a slice that is not made, a step that stops.
func TestPullQualifTally(t *testing.T) {
	st := pqOut(t, "--self-test")
	dry := pqOut(t, "--dry")
	planned := strings.Fields(pqLine(t, st, "planned: "))
	var checks []string
	for _, m := range regexp.MustCompile(`(?m)^    check ([0-9][a-z]):`).FindAllStringSubmatch(dry, -1) {
		checks = append(checks, m[1])
	}
	if strings.Join(planned, " ") != strings.Join(checks, " ") || len(planned) != 16 {
		t.Errorf("the planned checks %v are not the 16 checks --dry prints, in order: %v", planned, checks)
	}
	if got := pqLine(t, dry, "    planned: "); got != strings.Join(planned, " ") {
		t.Errorf("--dry's tally names %q, not the planned checks", got)
	}
	notReported := func(miss, twice, odd string) string {
		return "exit 1: FAIL tally: each of the 16 planned checks must report PASS or FAIL once (not reported: " + miss + "; twice: " + twice + "; not planned: " + odd + ")"
	}
	for c, want := range map[string]string{
		"all-pass":      "exit 0: qualification: 16 of 16 checks passed, 16 planned",
		"one-fail":      "exit 1: qualification: 15 of 16 checks passed, 16 planned",
		"2a-unreported": notReported("2a", "none", "none"),
		"2a-twice":      notReported("none", "2a", "none"),
		"9z-for-2a":     notReported("2a", "none", "9z"),
	} {
		if got := pqLine(t, st, "tally "+c+": "); got != want {
			t.Errorf("tally %s: %s, want %s", c, got, want)
		}
	}
	for prefix, want := range map[string]string{
		"stopped 4 after 4c: unjudged ":   "4d",
		"stopped after 4c: unjudged ":     "4d 5a 5b 5c",
		"stopped 2 without 2a: unjudged ": "2a",
	} {
		if got := pqLine(t, st, prefix); got != want {
			t.Errorf("%s%s, want %s", prefix, got, want)
		}
	}
	script := string(mustRead(t, filepath.Join(root(t), pqScript)))
	// A control whose unit does not start is its FAIL, and the next control
	// still runs; the slice of 2c not made is 2c's FAIL.
	control := pqFunc(t, script, "control")
	if !strings.Contains(control, `start_unit "$2" "$2" || { unjudged "$1" "$3: its unit could not start (see commands.log)"; return 0; }`) || strings.Contains(control, "return 1") {
		t.Errorf("a control whose unit does not start is not its FAIL:\n%s", control)
	}
	step2 := pqFunc(t, script, "step2")
	if !regexp.MustCompile(`(?s)if wfile "\$SLICE_FILE" [^\n]*&& x systemctl daemon-reload; then\n\s+control 2c slice [^\n]*\n\s+else\n\s+unjudged 2c "`).MatchString(step2) {
		t.Errorf("step 2 does not fail 2c when its slice is not made:\n%s", step2)
	}
	if n := strings.Count(step2, "control 2"); n != 4 {
		t.Errorf("step 2 runs %d controls, want 4", n)
	}
	judge := pqFunc(t, script, "judge")
	if !strings.Contains(judge, `REPORTED="$REPORTED $1"`) {
		t.Error("judge does not record the check that reported")
	}
	// Every step that stops fails its checks that did not report; no step
	// reports a check of its own outside the plan; the run ends in the tally.
	for _, want := range []string{
		`step1 || stopped 1 "`, `step2 || stopped 2 "`, `step3 || stopped 3 "`, `step4 || stopped 4 "`, `step5 || stopped 5 "`,
		`stopped 5 "step 5 is not run: steps 1 to 4 pass first"`, `stopped '' "the setup failed (see commands.log)"; verdict; }`,
		"\nverdict\n",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("qualify.sh does not say %q", want)
		}
	}
	if !strings.HasSuffix(script, "\nverdict\n") {
		t.Error("qualify.sh does not end in its verdict")
	}
	if m := regexp.MustCompile(`(?m)\bjudge [0-9] `).FindString(script); m != "" {
		t.Errorf("qualify.sh judges a check outside the plan: %s", m)
	}
	verdict := pqFunc(t, script, "verdict")
	if !strings.Contains(verdict, "_t=$(tally)\n  _tr=$?\n") || !strings.Contains(verdict, `[ "$_tr" = 0 ] || exit 1`) {
		t.Errorf("the verdict is not the tally's:\n%s", verdict)
	}
}

// 5a judges the HIT lines of the baseline checker only after its normal
// exit: 0 (clean) or 1 (findings), the statuses ah-noaicheck documents; any
// other status (an error, a crash, a signal) fails 5a.
func TestPullQualifBaselineVerdict(t *testing.T) {
	st := pqOut(t, "--self-test")
	for prefix, want := range map[string]string{
		"baseline exit 0, no HIT: ":                                         "yes",
		"baseline exit 1, HIT unit, policy, port, nft and incomplete nft: ": "yes",
		"baseline exit 1, HIT of another kind: ":                            "no",
		"baseline exit 2, an error: ":                                       "no",
		"baseline exit 2, HIT unit only: ":                                  "no",
		"baseline exit 139, a crash, no HIT: ":                              "no",
	} {
		if got := pqLine(t, st, prefix); got != want {
			t.Errorf("%s%s, want %s", prefix, got, want)
		}
	}
	noai := string(mustRead(t, filepath.Join(root(t), "internal/authorityhost/noaicheck/classify.go")))
	for _, want := range []string{"ExitClean = 0\n", "ExitAIFinding = 1\n"} {
		if !strings.Contains(noai, want) {
			t.Errorf("ah-noaicheck's statuses changed: %s is gone, which 5a takes as a normal exit", strings.TrimSpace(want))
		}
	}
	script := string(mustRead(t, filepath.Join(root(t), pqScript)))
	if !strings.Contains(pqFunc(t, script, "baseline_ok"), "case $1 in 0 | 1) ;; *) echo no; return 0 ;; esac\n") {
		t.Error("baseline_ok does not refuse every status but 0 and 1 before it reads a line")
	}
	step5 := pqFunc(t, script, "step5")
	if !strings.Contains(step5, "--phase pre --require-policy\n  _nr=$?\n") ||
		!strings.Contains(step5, `[ "$DRY" = 0 ] && [ "$(baseline_ok "$_nr" 2>/dev/null <"$RESULTS/5b-noaicheck-unfilled.txt")" = yes ] && _ok=yes`) {
		t.Errorf("5a does not judge with the checker's own exit status:\n%s", step5)
	}
	if strings.Contains(step5, "grep '^HIT '") {
		t.Error("5a still reads the HIT lines without the checker's status")
	}
}

// pqJudge runs the script's own functions, the judges included, on sample
// evidence: the script up to its self-test, as --self-test reads it (which
// defines everything and runs nothing), then DRY=0, the results folder dir,
// the primitives that start units and send the gate's byte as no-ops, and
// code. The evidence files are written into dir first, with the unit's
// output in dir/unit/unit.out.
func pqJudge(t *testing.T, files map[string]string, code string) string {
	t.Helper()
	script := string(mustRead(t, filepath.Join(root(t), pqScript)))
	head, _, ok := strings.Cut(script, "\nif [ \"$MODE\" = self-test ]; then\n")
	if !ok {
		t.Fatal("qualify.sh has no self-test branch")
	}
	dir := t.TempDir()
	for name, data := range files {
		ahfWrite(t, filepath.Join(dir, name), data, 0o600)
	}
	harness := head + "\nDRY=0 RESULTS='" + dir + "' UW='" + dir + "/unit' UNAME=ah-qualify-NAME\n" +
		"start_unit() { :; }\nwait_gate() { :; }\nwait_end() { :; }\nnetproof() { :; }\nopen_gate() { :; }\nend_unit() { :; }\n" + code + "\n"
	hf := filepath.Join(t.TempDir(), "harness.sh")
	ahfWrite(t, hf, harness, 0o600)
	cmd := exec.Command(testShPath, hf, "--self-test")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the judges did not run: %v\n%s", err, out)
	}
	return string(out)
}

// ssh, sftp and sshd end each line they log with "\r\n": every judge of
// their output strips the carriage returns before it matches, so a refused
// connect on a real host passes 4a to 4c, and a line naming another error,
// with the same ending, still fails.
func TestPullQualifJudgesStripCR(t *testing.T) {
	const marker = "/releases/qualify-marker\n"
	reach := func(v4 string) string {
		return "target 127.0.0.1: ssh: connect to host 127.0.0.1 port 22022: " + v4 + "\r\n" +
			"target [::1]: ssh: connect to host ::1 port 22022: Connection timed out\r\n" +
			"target 192.0.2.20: ssh: connect to host 192.0.2.20 port 22022: Operation not permitted\r\n" + marker
	}
	sshd := "Server listening on 192.0.2.10 port 22022.\r\n" +
		"Connection from 192.0.2.10 port 40022 on 192.0.2.10 port 22022 rdomain \"\"\r\n" +
		"Accepted publickey for ah-releases from 192.0.2.10 port 40022 ssh2: ED25519 SHA256:sample\r\n" +
		"Connection from 192.0.2.10 port 40023 on 192.0.2.10 port 22022 rdomain \"\"\r\n"
	for _, c := range []struct {
		name, v4 string
		want     []string
	}{
		{"refused", "Operation not permitted", []string{"PASS 4a:", "PASS 4b:", "PASS 4c:", "PASS 4d:"}},
		{"timed out", "Connection timed out", []string{"PASS 4a:", "PASS 4b:", "PASS 4c:", "PASS 4d:"}},
		{"another error", "Connection refused", []string{"FAIL 4a:", "PASS 4b:", "PASS 4c:", "PASS 4d:"}},
		{"a longer line", "Operation not permitted here", []string{"FAIL 4a:", "PASS 4b:", "PASS 4c:", "PASS 4d:"}},
	} {
		out := pqJudge(t, map[string]string{"unit/unit.out": reach(c.v4), "unit/unit.rc": "0\n", "sshd.log": sshd}, "step4")
		for _, want := range c.want {
			if !strings.Contains(out, want) {
				t.Errorf("%s: step 4 does not judge %s:\n%s", c.name, want, out)
			}
		}
	}
	// sshd's count of connections, the evidence of 3a and 3b, and the last
	// line of a file read with its carriage return stripped.
	out := pqJudge(t, map[string]string{"sshd.log": sshd, "last.txt": "first\r\nreleases/0001-0123456\r\n"},
		`echo "conns $(conns)"; last_has "$RESULTS/last.txt" '^releases/0001-0123456$' && echo last-ok; has "$RESULTS/sshd.log" 'rdomain ""$' && echo has-ok`)
	for _, want := range []string{"conns 2\n", "last-ok\n", "has-ok\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("the judges do not strip the carriage return: want %q in:\n%s", want, out)
		}
	}
	// The steps judge only through has, last_has and conns.
	script := string(mustRead(t, filepath.Join(root(t), pqScript)))
	for _, step := range []string{"step1", "step3", "step4", "step5"} {
		if body := pqFunc(t, script, step); strings.Contains(body, "grep") {
			t.Errorf("%s matches output with grep of its own, not through has, last_has or conns:\n%s", step, body)
		}
	}
}

// 4a to 4c judge that sshd logged no connection from the address tried, and
// never pass on a log that could not be read: "no such line in it" is true of a
// missing log, or of one that is a folder, so each is a FAIL for all three,
// whose evidence says "sshd.log (could not be read)" on the terminal and in
// summary.txt. A readable log with no connection from the address passes; one
// with a connection from it fails that check only. The script's step4 runs on
// sample evidence of refused connects.
func TestPullQualifReachChecksNeedAReadableLog(t *testing.T) {
	const marker = "/releases/qualify-marker\n"
	const reach = "target 127.0.0.1: ssh: connect to host 127.0.0.1 port 22022: Operation not permitted\r\n" +
		"target [::1]: ssh: connect to host ::1 port 22022: Operation not permitted\r\n" +
		"target 192.0.2.20: ssh: connect to host 192.0.2.20 port 22022: Operation not permitted\r\n" + marker
	const unreadable = "sshd.log (could not be read)"
	const listening = "Server listening on 192.0.2.10 port 22022.\r\n"
	with := func(name, data string) map[string]string {
		return map[string]string{name: data, "unit/unit.out": reach, "unit/unit.rc": "0\n"}
	}
	for _, c := range []struct {
		name  string
		files map[string]string
		want  map[string]string // check -> PASS or FAIL
		bad   bool              // the evidence says the log could not be read
	}{
		{"no log", with("none", ""), map[string]string{"4a": "FAIL", "4b": "FAIL", "4c": "FAIL"}, true},
		{"a folder for a log", with("sshd.log/keep", "x"), map[string]string{"4a": "FAIL", "4b": "FAIL", "4c": "FAIL"}, true},
		{"a log with no connection", with("sshd.log", listening), map[string]string{"4a": "PASS", "4b": "PASS", "4c": "PASS"}, false},
		{"an empty log", with("sshd.log", ""), map[string]string{"4a": "PASS", "4b": "PASS", "4c": "PASS"}, false},
		{"a connection from the loopback", with("sshd.log", listening+"Connection from 127.0.0.1 port 40022 on 127.0.0.1 port 22022 rdomain \"\"\r\n"),
			map[string]string{"4a": "FAIL", "4b": "PASS", "4c": "PASS"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			const mark = "==summary==\n"
			out := pqJudge(t, c.files, "step4\necho "+mark+"cat \"$RESULTS/summary.txt\"")
			terminal, summary, ok := strings.Cut(out, mark)
			if !ok {
				t.Fatalf("no summary.txt follows the run:\n%s", out)
			}
			for where, text := range map[string]string{"the terminal": terminal, "summary.txt": summary} {
				for id, verdict := range c.want {
					var line string
					for _, l := range strings.Split(text, "\n") {
						if strings.HasPrefix(l, "PASS "+id+":") || strings.HasPrefix(l, "FAIL "+id+":") {
							line = l
						}
					}
					if !strings.HasPrefix(line, verdict+" "+id+":") {
						t.Errorf("%s: want %s %s:\n%s", where, verdict, id, text)
					}
					if strings.Contains(line, unreadable) != c.bad {
						t.Errorf("%s: %s: the evidence should say %q: %t:\n%s", where, id, unreadable, c.bad, line)
					}
					if !strings.Contains(line, "sshd.log") {
						t.Errorf("%s: %s does not name sshd.log in its evidence:\n%s", where, id, line)
					}
				}
			}
		})
	}
}

// The units' gates are waited for on systemd's own record, as the helper
// waits for it: wait_gate yes returns 0 only when systemctl show gives
// ActiveState=active, SubState=running and one ExecStartPre record, the
// unit's own check, with code=exited and status=0; wait_gate no needs only
// the first two. The script's own wait_gate runs on sample records, with
// systemctl a function that prints the sample and sleep a no-op.
func TestPullQualifWaitsForSystemdsRecord(t *testing.T) {
	script := string(mustRead(t, filepath.Join(root(t), pqScript)))
	const up = "ActiveState=active\nSubState=running\n"
	rec := func(tail string) string {
		return "ExecStartPre={ path=/usr/bin/sh ; argv[]=/usr/bin/sh -c probe; [ ok ] ; ignore_errors=no ; start_time=[Mon 2026-11-30 10:00:00 UTC] ; stop_time=[Mon 2026-11-30 10:00:01 UTC] ; " + tail + " }\n"
	}
	ok := rec("pid=4242 ; code=exited ; status=0")
	for _, c := range []struct {
		name, show, probe, want string
		rc                      int
	}{
		{"all three", up + ok, "yes", "up", 0},
		// A record that came with a failure of systemctl counts for nothing.
		{"all three, systemctl returns 1", up + ok, "yes", "not yet", 1},
		{"a control, systemctl returns 1", up, "no", "not yet", 1},
		{"all three, in another order", ok + "SubState=running\nActiveState=active\n", "yes", "up", 0},
		{"no probe record", up, "yes", "not yet", 0},
		{"probe exited 1", up + rec("pid=4242 ; code=exited ; status=1"), "yes", "not yet", 0},
		{"probe not run yet", up + rec("pid=0 ; code=(null) ; status=0/0"), "yes", "not yet", 0},
		{"probe killed", up + rec("pid=4242 ; code=killed ; status=15/TERM"), "yes", "not yet", 0},
		{"two steps", up + ok + ok, "yes", "not yet", 0},
		{"sub-state start-pre", "ActiveState=active\nSubState=start-pre\n" + ok, "yes", "not yet", 0},
		{"no sub-state", "ActiveState=active\n" + ok, "yes", "not yet", 0},
		{"activating", "ActiveState=activating\nSubState=running\n" + ok, "yes", "not yet", 0},
		{"nothing", "", "yes", "not yet", 0},
		{"a control, no probe", up, "no", "up", 0},
		{"a control, not running", "ActiveState=active\nSubState=exited\n", "no", "not yet", 0},
	} {
		code := "wait_gate() {\n" + pqFunc(t, script, "wait_gate") + "}\nsystemctl() { cat \"$RESULTS/show.in\"; return " + strconv.Itoa(c.rc) + "; }\nsleep() { :; }\nGATE_WAIT=1\n" +
			"if wait_gate " + c.probe + "; then echo 'gate: up'; else echo 'gate: not yet'; fi; cp \"$UW/show\" \"$RESULTS/show.out\" && echo kept"
		out := pqJudge(t, map[string]string{"show.in": c.show, "unit/unit.out": ""}, code)
		if !strings.Contains(out, "gate: "+c.want+"\nkept\n") {
			t.Errorf("%s: want %s:\n%s", c.name, c.want, out)
		}
	}
}

// 3a and 3b judge on the count of connections sshd logged before and after
// the gate's wait, and never pass on a log that could not be read: a missing
// log, or one that is a folder, is a FAIL for both, whose evidence says
// "sshd.log (could not be read)" on the terminal and in summary.txt. A log
// that is readable and holds no connection, or the same count before and
// after, is valid, and a connection that arrives meanwhile fails 3a. The
// script's step3 runs on sample evidence, with sleep, wait_gone, systemctl and
// procs replaced (procs writes one process, a sh, to its file).
func TestPullQualifGateChecksNeedAReadableLog(t *testing.T) {
	const conn = "Connection from 192.0.2.10 port 40022 on 192.0.2.10 port 22022 rdomain \"\"\r\n"
	const stubs = "sleep() { :; }\nwait_gone() { :; }\nsystemctl() { echo LoadState=not-found; }\nprocs() { printf '123 sh\\n' >\"$1\"; }\n"
	const arrives = "sleep() { printf 'Connection from 192.0.2.10 port 40099 on 192.0.2.10 port 22022 rdomain \"\"\\r\\n' >>\"$RESULTS/sshd.log\"; }\n"
	const unreadable = "sshd.log (could not be read)"
	unit := map[string]string{"unit/unit.out": "ah-fetch gate: closed, sftp not started\n"}
	with := func(name, data string) map[string]string {
		m := map[string]string{name: data}
		for k, v := range unit {
			m[k] = v
		}
		return m
	}
	for _, c := range []struct {
		name  string
		files map[string]string
		extra string
		want  map[string]string // check -> PASS or FAIL
		bad   bool              // the evidence says the log could not be read
	}{
		{"no log", with("none", ""), "", map[string]string{"3a": "FAIL", "3b": "FAIL"}, true},
		{"a folder for a log", with("sshd.log/keep", "x"), "", map[string]string{"3a": "FAIL", "3b": "FAIL"}, true},
		{"a log with no connection", with("sshd.log", "Server listening on 192.0.2.10 port 22022.\r\n"), "", map[string]string{"3a": "PASS", "3b": "PASS"}, false},
		{"an empty log", with("sshd.log", ""), "", map[string]string{"3a": "PASS", "3b": "PASS"}, false},
		{"the same count before and after", with("sshd.log", conn+conn), "", map[string]string{"3a": "PASS", "3b": "PASS"}, false},
		{"a connection arrives", with("sshd.log", conn), arrives, map[string]string{"3a": "FAIL", "3b": "FAIL"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			const mark = "==summary==\n"
			out := pqJudge(t, c.files, stubs+c.extra+"step3\necho "+mark+"cat \"$RESULTS/summary.txt\"")
			terminal, summary, ok := strings.Cut(out, mark)
			if !ok {
				t.Fatalf("no summary.txt follows the run:\n%s", out)
			}
			for where, text := range map[string]string{"the terminal": terminal, "summary.txt": summary} {
				for id, verdict := range c.want {
					var line string
					for _, l := range strings.Split(text, "\n") {
						if strings.HasPrefix(l, "PASS "+id+":") || strings.HasPrefix(l, "FAIL "+id+":") {
							line = l
						}
					}
					if !strings.HasPrefix(line, verdict+" "+id+":") {
						t.Errorf("%s: want %s %s:\n%s", where, verdict, id, text)
					}
					if strings.Contains(line, unreadable) != c.bad {
						t.Errorf("%s: %s: the evidence should say %q: %t:\n%s", where, id, unreadable, c.bad, line)
					}
					if !strings.Contains(line, "sshd.log") && id == "3b" {
						t.Errorf("%s: 3b does not name sshd.log in its evidence:\n%s", where, line)
					}
				}
			}
		})
	}
}

// pqFlat is text with comment marks and line breaks folded into spaces.
func pqFlat(s string) string {
	s = strings.ReplaceAll(s, "\n# ", " ")
	return strings.Join(strings.Fields(s), " ")
}

func TestPullQualifAgentRule(t *testing.T) {
	requireInstructionImport(t, instructionEntry)
	row := instructionRow(t, "qualification/pull-deploy/qualify.sh")
	requireAgentModeDeclaration(t, row, "`--dry` or `--self-test` only")
	requirePhrases(t, row,
		"Dry prints every step and runs nothing",
		"Self-test computes and prints and runs nothing",
		"Only the owner by hand as root on a throwaway scratch machine, never on the authority host",
		"Its `--run` changes the machine (the guide lists how) and switches it to a test release.",
		"`./tests/ -run PullQualif`", "(qualification/pull-deploy/README.md)")
	for file, want := range map[string]string{
		pqScript: "An agent runs this script only with --dry or --self-test, never with --run.",
		pqReadme: "An agent runs `qualify.sh` only with `--dry` or `--self-test`, never with `--run`.",
	} {
		if !strings.Contains(pqFlat(string(mustRead(t, filepath.Join(root(t), file)))), want) {
			t.Errorf("%s does not say: %s", file, want)
		}
	}
	readme := pqFlat(string(mustRead(t, filepath.Join(root(t), pqReadme))))
	for _, want := range []string{"**`--run` is the owner's alone.**", "qualify.sh --dry [--bins DIR] [--src DIR] [--results DIR]", "qualify.sh --self-test", "-run PullQualif",
		// What the row leaves to the guide that it links.
		"It needs root, a terminal and a throwaway machine with systemd 257 or newer, and refuses otherwise.",
		"It makes transient units, a slice, a user, a network link with two addresses, an sshd, folders and, with the authority host's bootstrap, the authority host's layout, and switches that machine to a test release.",
		"On exit the script removes what it made and keeps the results folder (see [Cleanup](#cleanup))."} {
		if !strings.Contains(readme, want) {
			t.Errorf("the README does not say: %s", want)
		}
	}
}

// The preflight refuses a machine whose nftables ruleset is empty, with a
// message that points at the guide's scratch-machine section: an empty one
// stops step 5 at the baseline (input-empty), after the run has made its
// layout. The check is a function of its own, run here on a stubbed nft that
// prints nothing, fails, prints a ruleset and then fails (a listing that
// failed is no ruleset), or prints a ruleset, and the preflight calls it
// before the checks of what the machine holds.
func TestPullQualifPreflightRefusesEmptyRuleset(t *testing.T) {
	script := string(mustRead(t, filepath.Join(root(t), pqScript)))
	head, _, ok := strings.Cut(script, "\nif [ \"$MODE\" = self-test ]; then\n")
	if !ok {
		t.Fatal("qualify.sh has no self-test branch")
	}
	for _, c := range []struct {
		name, nft string
		refused   bool
	}{
		{"prints nothing", "exit 0", true},
		{"fails", "echo 'Error: Operation not permitted' >&2; exit 1", true},
		{"blank lines only", "printf '\\n\\n'", true},
		{"a ruleset, then a failure", "printf '%s\\n' 'table inet filter {' '}'; exit 1", true},
		{"a ruleset", "printf '%s\\n' 'table inet filter {' '}'", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			ahfWrite(t, filepath.Join(dir, "nft"), testShebang+c.nft+"\n", 0o755)
			hf := filepath.Join(dir, "harness.sh")
			ahfWrite(t, hf, head+"\nneed_ruleset\necho passed\n", 0o600)
			cmd := exec.Command(testShPath, hf, "--self-test")
			cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin", "LC_ALL=C"}
			out, err := cmd.CombinedOutput()
			code := 0
			if exit, isExit := err.(*exec.ExitError); isExit {
				code = exit.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if c.refused {
				if code != 2 || strings.Contains(string(out), "passed") || !strings.Contains(string(out), "nft list ruleset prints nothing or fails: ") ||
					!strings.Contains(string(out), `"The scratch machine" in qualification/pull-deploy/README.md`) {
					t.Errorf("an empty ruleset: exit %d, want 2 with the message that points at the guide:\n%s", code, out)
				}
			} else if code != 0 || !strings.Contains(string(out), "passed") {
				t.Errorf("a ruleset: exit %d, want 0:\n%s", code, out)
			}
		})
	}
	pre := pqFunc(t, script, "preflight")
	i, j := strings.Index(pre, "\n  need_ruleset\n"), strings.Index(pre, "  for _p in $LAYOUT")
	if i < 0 || j < 0 || i > j {
		t.Error("the preflight does not call need_ruleset before it checks what the machine holds")
	}
	if !strings.Contains(pre, "an nftables ruleset that is not empty") {
		t.Error("the preflight's --dry text does not name the ruleset check")
	}
	if !strings.Contains(pqFlat(string(mustRead(t, filepath.Join(root(t), pqReadme)))), "an empty ruleset stops step 5 at the baseline") {
		t.Error("the guide does not say that an empty ruleset stops step 5 at the baseline")
	}
}
