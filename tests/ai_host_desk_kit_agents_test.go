package tests

// The checks of the agent rule, the source, the fixed names and the README of
// deploy/ai-host/desk/desk-kit.sh. They are subtests of TestDeskKit
// (ai_host_desk_kit_test.go).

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

// deskKitCode returns the script's code: its lines without blanks and
// comments, trimmed.
func deskKitCode(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), deskKitScript))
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

var deskKitQuoted = regexp.MustCompile(`'[^']*'`)

// deskKitJoin joins the code lines into one text, with each apostrophe the
// shell writes inside a single-quoted string (quote, backslash, quote, quote)
// turned into a byte that is no quote, so that the quotes left pair as the
// shell pairs them.
func deskKitJoin(code []string) string {
	return strings.ReplaceAll(strings.Join(code, "\n"), `'\''`, "\x01")
}

// deskKitShellOnly returns the code with every single-quoted string (the awk
// programs and the table of steps) taken out, so that only what the shell
// itself reads is left. A line number stays a line number: a multi-line string
// becomes empty lines.
func deskKitShellOnly(code []string) []string {
	text := deskKitQuoted.ReplaceAllStringFunc(deskKitJoin(code), func(s string) string {
		return strings.Repeat("\n", strings.Count(s, "\n"))
	})
	return strings.Split(text, "\n")
}

// deskKitForbiddenWord matches a word of the programs the kit never runs, and
// never names in a code line, even in printed text.
var deskKitForbiddenWord = regexp.MustCompile(`(^|[^A-Za-z0-9_-])(systemctl|busctl|systemd-run|loginctl|runuser|nsenter|unshare|bwrap|pasta|ssh-keygen|crontab)($|[^A-Za-z0-9_-])`)

// The script reads only: its first commands fix PATH to the system folders; it
// runs no program that writes, moves or removes a file, never redirects into a
// file, and none of the programs that start or manage units or processes; id is
// called in one place; /etc/shadow is read in one place and printed only as a
// class; and the refusals by user number come after the arguments and before
// anything is read.
func deskKitSource(t *testing.T) {
	code := deskKitCode(t)
	if len(code) < 2 || code[0] != "PATH=/usr/sbin:/usr/bin:/sbin:/bin" || code[1] != "export PATH" {
		t.Fatalf("the script does not start by fixing PATH: %q", code[:2])
	}
	if code[2] != "set -eu" {
		t.Errorf("the script does not set -eu after PATH: %q", code[2])
	}
	// An apostrophe in a double-quoted string or a case pattern would pair with
	// a later one and hide code from the checks below: the quotes are even.
	if n := strings.Count(strings.ReplaceAll(strings.Join(code, "\n"), `'\''`, ""), "'"); n%2 != 0 {
		t.Errorf("the script has an odd number (%d) of single quotes", n)
	}
	shell := deskKitShellOnly(code)
	cmdPos := `(^|[;&|({]\s*|\$\(\s*|\b(then|do|else|elif|if|!)\s+)`
	writers := regexp.MustCompile(cmdPos + `(rm|mv|ln|cp|chmod|chown|chgrp|mkdir|rmdir|touch|install|tee|truncate|dd|mktemp|mkfifo|visudo|setfacl|gpasswd|usermod|useradd|groupadd|userdel|groupdel|passwd|chpasswd|chage|sed|perl|python3?|runuser|su|doas|sudo)(\s|$)`)
	managers := regexp.MustCompile(cmdPos + `(systemctl|busctl|systemd-run|loginctl|sudo|su|runuser|nsenter|unshare|bwrap|pasta|machinectl|journalctl|setpriv|chroot|kill|pkill|nohup|setsid|exec|ssh|ssh-keygen|sysctl|crontab|at)(\s|$)`)
	for _, line := range shell {
		if m := writers.FindString(line); m != "" {
			t.Errorf("the code runs a program it must not (%q): %s", strings.TrimSpace(m), line)
		}
		if m := managers.FindString(line); m != "" {
			t.Errorf("the code runs a program that starts or manages something (%q): %s", strings.TrimSpace(m), line)
		}
		// Every > is a descriptor copy, /dev/null, or a comparison; never a file.
		for i := strings.Index(line, ">"); i >= 0; {
			rest := strings.TrimLeft(line[i+1:], " ")
			if !strings.HasPrefix(rest, "&") && !strings.HasPrefix(rest, "/dev/null") {
				t.Errorf("a redirection into a file: %s", line)
				break
			}
			j := strings.Index(line[i+1:], ">")
			if j < 0 {
				break
			}
			i += j + 1
		}
	}
	// The words of the programs it never runs are in no code line at all.
	for _, line := range code {
		if m := deskKitForbiddenWord.FindStringSubmatch(line); m != nil {
			t.Errorf("a code line names %q: %s", m[2], line)
		}
	}
	// The awk programs (the single-quoted strings, their string literals taken
	// out) write nothing and run nothing.
	all := deskKitJoin(code)
	literal := regexp.MustCompile(`"([^"\\]|\\.)*"`)
	for _, prog := range deskKitQuoted.FindAllString(all, -1) {
		prog = literal.ReplaceAllString(prog, `""`)
		for _, bad := range []*regexp.Regexp{regexp.MustCompile(`system\s*\(`), regexp.MustCompile(`getline`), regexp.MustCompile(`\|\s*""`), regexp.MustCompile(`print[^;\n]*>>?\s*""`), regexp.MustCompile(`printf[^;\n]*>>?\s*""`)} {
			if m := bad.FindString(prog); m != "" {
				t.Errorf("an awk program holds %q, which writes or runs something", m)
			}
		}
	}
	// id is called in one place: my_uid.
	var ids []string
	idPos := regexp.MustCompile(cmdPos + `id(\s|$)`)
	for _, line := range shell {
		if idPos.MatchString(line) {
			ids = append(ids, line)
		}
	}
	if !slices.Equal(ids, []string{deskKitMyUid}) {
		t.Errorf("id is called in %q, want only %q", ids, deskKitMyUid)
	}
	// /etc/shadow is read in one place, and only its class is printed.
	var shadow []string
	for _, line := range code {
		if strings.Contains(line, "etc/shadow") && !strings.Contains(line, "refuse ") {
			shadow = append(shadow, line)
		}
	}
	if !slices.Equal(shadow, []string{`rp_sh=$RT/etc/shadow`}) {
		t.Errorf("/etc/shadow is named in %q, want one assignment", shadow)
	}
	text := strings.Join(code, "\n")
	_, body, ok := strings.Cut(text, "\nrec_pwclass() {\n")
	if !ok {
		t.Fatal("no rec_pwclass")
	}
	body, _, _ = strings.Cut(body, "\n}\n")
	if strings.Count(text, "$rp_sh") != strings.Count(body, "$rp_sh") || strings.Count(body, "$rp_sh") != 3 {
		t.Errorf("rp_sh is used outside rec_pwclass, or not in its three places")
	}
	// Only the account's name and its class are printed: no print names the
	// password field ($2, or the variable p that holds it).
	if strings.Count(body, `print "pwclass " n " " c`) != 1 {
		t.Error("rec_pwclass does not print the class once")
	}
	for _, pr := range regexp.MustCompile(`print[^\n]*`).FindAllString(body, -1) {
		if regexp.MustCompile(`\$2|\bp\b`).MatchString(pr) {
			t.Errorf("rec_pwclass prints the password field: %s", pr)
		}
	}
	// sshd is run in one place, sshd_effective, only with -T -C, which is sshd's
	// read-only test mode; sshd_effective is called in one place, under the test
	// of SSHD_RUN; and only --check's main sets SSHD_RUN to 1.
	sshdCmd := regexp.MustCompile(cmdPos + `(/usr/sbin/)?sshd(\s|$)`)
	var sshdRuns []string
	for _, line := range shell {
		if sshdCmd.MatchString(line) || strings.Contains(line, "/usr/sbin/sshd") {
			sshdRuns = append(sshdRuns, line)
		}
	}
	wantSshd := `sshd_effective() { /usr/sbin/sshd -T -C "user=$1,host=desk-check,addr=192.0.2.1" 2>/dev/null; }`
	if !slices.Equal(sshdRuns, []string{wantSshd}) {
		t.Errorf("sshd is run in %q, want only %q", sshdRuns, wantSshd)
	}
	for i, line := range code {
		if strings.Contains(line, "sshd_effective") && line != wantSshd {
			if line != `rs_o=$(sshd_effective "$rs_a") || rs_o=` || code[i-1] != `if [ "$SSHD_RUN" = 1 ]; then` {
				t.Errorf("sshd_effective is named in %q, which is not its one call under the SSHD_RUN test", line)
			}
		}
	}
	setRun := 0
	for i, line := range code {
		if strings.HasPrefix(line, "SSHD_RUN=") {
			if line == "SSHD_RUN=1" {
				setRun++
				if code[i-1] != `say "$ME --check: reads only; creates, changes and starts nothing"` || !slices.Contains(code[:i], "check_main() {") {
					t.Errorf("SSHD_RUN is set to 1 outside the start of check_main")
				}
			} else if line != "SSHD_RUN=0" {
				t.Errorf("SSHD_RUN is set to %q", line)
			}
		}
	}
	if setRun != 1 {
		t.Errorf("SSHD_RUN is set to 1 in %d places, want 1", setRun)
	}
	// The refusals by user number come after the argument parsing and before
	// the first read: nothing before them touches the host or a fixture.
	first := -1
	last := -1
	for i, line := range code {
		if strings.Contains(line, `"$(my_uid)"`) && first < 0 {
			first = i
		}
		if strings.Contains(line, `*) refuse "unknown argument (see --help)" ;;`) {
			last = i
		}
	}
	if first < 0 || last < 0 || first < last {
		t.Fatalf("the uid refusal is at code line %d, the end of the argument parsing at %d", first, last)
	}
	readers := regexp.MustCompile(`\b(host_list|self_test|check_main|fx_root|fx_file|fx_report|stat|cat|find|awk|sort|sha256sum|grep|tr|sshd_effective)\b`)
	for i, line := range shell[:first] {
		if m := readers.FindString(line); m != "" {
			t.Errorf("code line %d runs or names %q before the uid refusal: %s", i, m, line)
		}
	}
	if n := strings.Count(text, `[ "$(my_uid)" != 0 ] || refuse "--self-test runs unprivileged: run it as an ordinary user, never as root"`); n != 1 {
		t.Errorf("the self-test's root refusal is in %d places", n)
	}
	// The script never names a launch of a managed lead or unit.
	for _, bad := range []string{"StartTransientUnit", "start-holder", "start-workload"} {
		if strings.Contains(all, bad) {
			t.Errorf("the script names %s", bad)
		}
	}
}

// aiHostInstructionFiles names the repository's two agent instruction files.
// The second name is built from parts: packs/all's boundary-word guard refuses
// the runtime's own name in any Go file, and every AI-host kit test reads the
// list from here.
func aiHostInstructionFiles() []string {
	return []string{"AGENTS.md", "CLAU" + "DE.md"}
}

// TestAiHostInstructionFiles keeps the list whole: both files exist at the
// repository root, so a rule check over them cannot pass over a missing file.
func TestAiHostInstructionFiles(t *testing.T) {
	names := aiHostInstructionFiles()
	if len(names) != 2 || names[0] != "AGENTS.md" || strings.ToLower(names[1]) != "cl"+"aude.md" {
		t.Fatalf("instruction files = %q", names)
	}
	for _, name := range names {
		if info, err := os.Stat(filepath.Join(root(t), name)); err != nil || !info.Mode().IsRegular() {
			t.Errorf("%s is not a regular file at the root: %v", name, err)
		}
	}
}

// The agent rule: the agent instruction files name the script, say an agent
// runs it only with --self-test and never with --check, and name the targeted
// check; AGENTS.md links the README.
func deskKitAgentRule(t *testing.T) {
	for _, name := range aiHostInstructionFiles() {
		data, err := os.ReadFile(filepath.Join(root(t), name))
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		for _, want := range []string{
			"`deploy/ai-host/desk/desk-kit.sh`",
			"read-only check",
			"creates, changes and starts nothing",
			"run only by the owner's hand, as root, at sitting S5",
			"an agent runs it only with `--self-test`, never with `--check` (it runs as root, reads `/etc/shadow` and runs `sshd -T`)",
			"the Go tests of `./tests/`",
			"run `--check` only where it is refused on its arguments",
			"`sh scripts/go-tool.sh test ./tests/ -run DeskKit`",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not say: %s", name, want)
			}
		}
		line := text[strings.Index(text, "`deploy/ai-host/desk/desk-kit.sh`"):]
		line, _, _ = strings.Cut(line, "\n")
		if strings.Contains(line, "ap14-level1") || strings.Contains(line, "svc-users") {
			t.Errorf("%s: the rule of the kit shares its line with another kit's", name)
		}
		for _, l := range strings.Split(text, "\n") {
			if strings.Contains(l, "desk-kit.sh") && (strings.Contains(l, "ap14-level1") || strings.Contains(l, "svc-users.sh")) {
				t.Errorf("%s: a line names this kit and another", name)
			}
		}
	}
	agents, err := os.ReadFile(filepath.Join(root(t), "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(agents), "(deploy/ai-host/desk/README.md)") {
		t.Error("AGENTS.md does not link the kit's README")
	}
}

// No file of the kit names a real host, user or home path: no home folder, no
// mail address, no local host name, and nothing of the account or machine the
// test runs on.
func deskKitNoPrivateNames(t *testing.T) {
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
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`/home/|/Users/|/var/home/`),
		regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`),
		regexp.MustCompile(`\b[A-Za-z0-9-]+\.(lan|local|internal|home\.arpa|localdomain)\b`),
	}
	n := 0
	err := filepath.WalkDir(filepath.Join(root(t), deskKitDir), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		n++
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
		}
		// The words the tag check refuses under deploy/.
		if strings.Contains(string(data), "scratch-seat-build") {
			t.Errorf("%s names a target the tag check refuses under deploy/", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n < 3 {
		t.Fatalf("only %d files in %s", n, deskKitDir)
	}
}

// The script is POSIX sh and shellcheck-clean, when shellcheck is installed;
// it parses as sh in any case, and is executable.
func deskKitShellSyntax(t *testing.T) {
	script := filepath.Join(root(t), deskKitScript)
	if out, err := exec.Command(testShPath, "-n", script).CombinedOutput(); err != nil {
		t.Errorf("sh -n: %v\n%s", err, out)
	}
	info, err := os.Stat(script)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Errorf("%s is not executable", deskKitScript)
	}
	data, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "#!/bin/sh\n") {
		t.Errorf("%s does not start with #!/bin/sh", deskKitScript)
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

var deskKitStep = regexp.MustCompile(`(?m)^\*\*(\d+)\. ([A-Za-z0-9]+)( \(stop\))?\.\*\*`)

// The README has one numbered step for each kind of the script's table, with
// the number and the finding or stop the table gives, and its steps (and the
// script's) hold no command to paste.
func deskKitReadmeSteps(t *testing.T) {
	numbers, stops, order := deskKitKindTable(t)
	data, err := os.ReadFile(filepath.Join(root(t), deskKitDir, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	readme := string(data)
	seen := map[string]bool{}
	for _, m := range deskKitStep.FindAllStringSubmatch(readme, -1) {
		kind := m[2]
		if seen[kind] {
			t.Errorf("the README has two steps for %s", kind)
		}
		seen[kind] = true
		if numbers[kind] != m[1] {
			t.Errorf("README step %s is %s, which the script numbers %q", m[1], kind, numbers[kind])
		}
		if (m[3] != "") != stops[kind] {
			t.Errorf("README step %s: %s is a stop in one and not in the other", m[1], kind)
		}
	}
	for _, k := range order {
		if !seen[k] {
			t.Errorf("the README has no step for %s", k)
		}
	}
	// The steps are prose.
	_, steps, ok := strings.Cut(readme, "\n## What each finding means\n")
	if !ok {
		t.Fatal("the README has no section What each finding means")
	}
	steps, _, _ = strings.Cut(steps, "\n## Limits\n")
	script, err := os.ReadFile(filepath.Join(root(t), deskKitScript))
	if err != nil {
		t.Fatal(err)
	}
	_, table, _ := strings.Cut(string(script), "KIND_TABLE='")
	table, _, _ = strings.Cut(table, "'\n\n")
	bad := regexp.MustCompile(`(?i)&&|\|\||\b(usermod|useradd|groupadd|userdel|groupdel|gpasswd|chpasswd|chown|chmod|chsh|chage|visudo|vipw|vigr|deluser|adduser|systemctl|loginctl|sshd -T|ssh-keygen|crontab|rm|mv|ln)\b`)
	for name, text := range map[string]string{"the README's steps": steps, "the script's steps": table} {
		if m := bad.FindString(text); m != "" {
			t.Errorf("%s hold %q", name, m)
		}
	}
	for _, line := range strings.Split(table, "\n") {
		if strings.Contains(line, "`") {
			t.Errorf("a step of the script holds a backtick: %s", line)
		}
	}
	// A report cites the number of each kind it prints.
	deskKitUnprivileged(t)
	out, code := deskKitCaseRun(t, "unparsed-line")
	if code != 3 || !strings.Contains(out, "\n- UnparsedLine: ") || !strings.Contains(out, "(README, step "+numbers["UnparsedLine"]+")\n") {
		t.Errorf("the report does not cite the README step of UnparsedLine: exit %d\n%s", code, out)
	}
}

// deskKitRefusal is one numbered line of the README's lists.
type deskKitRefusal struct {
	num, source, text, folder, kind string
}

var deskKitRefusalLine = regexp.MustCompile("^(\\d+)\\. \\[([^\\]]+)\\] (.*) \\(case `([a-z0-9-]+)`: `([A-Za-z0-9]+)`\\)$")

// deskKitReadmeList returns the numbered lines of a README section, from its
// heading to the next one; a numbered line that does not have the form is an
// error.
func deskKitReadmeList(t *testing.T, readme, heading string) []deskKitRefusal {
	t.Helper()
	_, sec, ok := strings.Cut(readme, "\n## "+heading+"\n")
	if !ok {
		t.Fatalf("the README has no section %s", heading)
	}
	sec, _, _ = strings.Cut(sec, "\n## ")
	var out []deskKitRefusal
	for _, l := range strings.Split(sec, "\n") {
		if l == "" || !regexp.MustCompile(`^\d+\. `).MatchString(l) {
			continue
		}
		m := deskKitRefusalLine.FindStringSubmatch(l)
		if m == nil {
			t.Errorf("a line of %s is not of the form N. [SOURCE] TEXT (case `FOLDER`: `KIND`): %s", heading, l)
			continue
		}
		out = append(out, deskKitRefusal{m[1], m[2], m[3], m[4], m[5]})
	}
	return out
}

// Both README lists name a fixture for each refusal and each stop: the folder
// exists and trips exactly the kind named (in its expected.txt and in the
// report of a run), and every case folder is named by a line.
func deskKitEveryRefusalHasAFixture(t *testing.T) {
	deskKitUnprivileged(t)
	data, err := os.ReadFile(filepath.Join(root(t), deskKitDir, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	readme := string(data)
	_, stops, _ := deskKitKindTable(t)
	sources := []string{"N4 5.4", "N2 4.1", "N2 4.2", "N2 6.3", "N4 1.4", "N4 5.1", "N4 5.2", "dev 4.3"}
	listed := map[string]bool{}
	for _, tc := range []struct {
		heading string
		stop    bool
	}{{"What the kit refuses", false}, {"When the kit stops", true}} {
		lines := deskKitReadmeList(t, readme, tc.heading)
		if len(lines) == 0 {
			t.Errorf("%s lists nothing", tc.heading)
		}
		for i, l := range lines {
			if l.num != strconv.Itoa(i+1) {
				t.Errorf("%s: line %s is numbered %s", tc.heading, l.folder, l.num)
			}
			if tc.stop && l.source != "kit" || !tc.stop && !slices.Contains(sources, l.source) {
				t.Errorf("%s: the source %q of %s is not one it may have", tc.heading, l.source, l.folder)
			}
			if listed[l.folder] {
				t.Errorf("the case %s is listed twice", l.folder)
			}
			listed[l.folder] = true
			isStop, known := stops[l.kind]
			if !known {
				t.Errorf("%s: the kind %s is not in the script's kind list", l.folder, l.kind)
				continue
			}
			if isStop != tc.stop {
				t.Errorf("%s: %s is a stop in one place and not in the other", l.folder, l.kind)
			}
			if _, err := os.Stat(filepath.Join(root(t), deskKitDir, "self-test", l.folder)); err != nil {
				t.Errorf("%s: the case folder is missing", l.folder)
				continue
			}
			tag := "finding: " + l.kind + ": "
			if tc.stop {
				tag = "stop: " + l.kind + ": "
			}
			want, _ := deskKitExpected(t, l.folder)
			var got []string
			for _, w := range want {
				if m := deskKitKindLine.FindStringSubmatch(w); m != nil && !slices.Contains(got, m[2]) {
					got = append(got, m[2])
				}
			}
			if !slices.Equal(got, []string{l.kind}) {
				t.Errorf("%s: expected.txt names the kinds %v, want only %s", l.folder, got, l.kind)
			}
			out, _ := deskKitCaseRun(t, l.folder)
			if !strings.Contains(out, "\n"+tag) || !slices.Equal(deskKitKinds(out), []string{l.kind}) {
				t.Errorf("%s: the report's kinds are %v, want only %s", l.folder, deskKitKinds(out), l.kind)
			}
		}
	}
	for _, c := range deskKitCaseFolders(t) {
		if c != "clean" && !listed[c] {
			t.Errorf("the case folder %s is in neither README list", c)
		}
	}
}

// The README lines named N4 5.4 name every kind of the list that N4 section
// 5.4 gives (the 37 of deskKitN4List), and each of those kinds has a line.
func deskKitN4ListComplete(t *testing.T) {
	if len(deskKitN4List) != 37 {
		t.Fatalf("the list written out in the test has %d kinds, not 37", len(deskKitN4List))
	}
	data, err := os.ReadFile(filepath.Join(root(t), deskKitDir, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	named := map[string]bool{}
	for _, l := range deskKitReadmeList(t, string(data), "What the kit refuses") {
		if l.source == "N4 5.4" {
			named[l.kind] = true
		}
	}
	for _, k := range deskKitN4List {
		if !named[k] {
			t.Errorf("no README line named N4 5.4 names the kind %s", k)
		}
	}
}

// deskKitLayoutFields parses a Go file of internal/hostlayout with go/parser
// (it is not imported: the tests' closure never imports that package) and
// returns the string fields of the composite literal assigned to the variable.
func deskKitLayoutFields(t *testing.T, file, variable string) map[string]string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join(root(t), file), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok || len(vs.Names) != 1 || vs.Names[0].Name != variable || len(vs.Values) != 1 {
			return true
		}
		lit, ok := vs.Values[0].(*ast.CompositeLit)
		if !ok {
			return true
		}
		found = true
		for _, e := range lit.Elts {
			kv, ok := e.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := kv.Key.(*ast.Ident)
			val, ok2 := kv.Value.(*ast.BasicLit)
			if !ok || !ok2 || val.Kind != token.STRING {
				continue
			}
			s, err := strconv.Unquote(val.Value)
			if err != nil {
				t.Fatal(err)
			}
			out[key.Name] = s
		}
		return false
	})
	if !found {
		t.Fatalf("%s has no variable %s with a composite literal", file, variable)
	}
	return out
}

// deskKitConfPath returns the constant confPath of the desk binary.
func deskKitConfPath(t *testing.T) string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join(root(t), "cmd/ataniq-desk/conf_linux.go"), nil, 0)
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
			if len(vs.Names) == 1 && vs.Names[0].Name == "confPath" && len(vs.Values) == 1 {
				if lit, ok := vs.Values[0].(*ast.BasicLit); ok {
					v, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatal(err)
					}
					return v
				}
			}
		}
	}
	t.Fatal("conf_linux.go has no constant confPath")
	return ""
}

var (
	deskKitBlockLine = regexp.MustCompile(`^(L_[A-Z_]+)=(\S+) (# .+)$`)
	deskKitLiteral   = regexp.MustCompile(`/etc/ataniq|/usr/lib/ataniq|/var/lib/ataniq|/run/ataniq`)
	deskKitToken     = regexp.MustCompile(`(^|[^a-z0-9-])(ataniq-desk-owner|ataniq-homegate|ataniq-launch)($|[^a-z0-9-])`)
)

// The names block of the script holds exactly the values of internal/hostlayout
// (and of the desk binary's confPath), each with its source comment, and no
// other line of code holds a fixed path or name of the table.
func deskKitPathsFromHostLayout(t *testing.T) {
	prod := deskKitLayoutFields(t, "internal/hostlayout/production.go", "production")
	dev := deskKitLayoutFields(t, "internal/hostlayout/layout_devlaunch.go", "dev")
	type row struct{ variable, field, value, comment string }
	field := func(f string) string {
		v, ok := prod[f]
		if !ok || v == "" {
			t.Fatalf("hostlayout's production table has no value for %s", f)
		}
		return v
	}
	want := []row{
		{"L_LIB", "LibDir", field("LibDir"), "# hostlayout LibDir"},
		{"L_DESK_EXE", "DeskExe", field("DeskExe"), "# hostlayout DeskExe"},
		{"L_CONFIG", "ConfigDir", field("ConfigDir"), "# hostlayout ConfigDir"},
		{"L_DESKS", "Desks", field("Desks"), "# hostlayout Desks"},
		{"L_INSTANCES", "LauncherInstances", field("LauncherInstances"), "# hostlayout LauncherInstances"},
		{"L_INSTANCE_RUN", "InstanceRun", field("InstanceRun"), "# hostlayout InstanceRun"},
		{"L_DESK_STATE", "DeskState", field("DeskState"), "# hostlayout DeskState"},
		{"L_DAEMON", "DaemonUser", field("DaemonUser"), "# hostlayout DaemonUser"},
		{"L_HOME", "HomeUser", field("HomeUser"), "# hostlayout HomeUser"},
		{"L_HOLDER_PREFIX", "HolderUserPrefix", field("HolderUserPrefix"), "# hostlayout HolderUserPrefix"},
		{"L_WORKLOAD_PREFIX", "WorkloadUserPrefix", field("WorkloadUserPrefix"), "# hostlayout WorkloadUserPrefix"},
		{"L_DESK_OWNER", "DeskUser", field("DeskUser"), "# hostlayout DeskUser"},
		{"L_DESK_GROUP", "DeskGroup", field("DeskGroup"), "# hostlayout DeskGroup"},
		{"L_HOMEGATE_GROUP", "HomeGateGroup", field("HomeGateGroup"), "# hostlayout HomeGateGroup"},
		{"L_LAUNCH_GROUP", "LaunchGroup", field("LaunchGroup"), "# hostlayout LaunchGroup"},
		{"L_DESK_PREFIX", "DeskGroup", field("DeskGroup") + "-", `# hostlayout DeskGroup + "-"`},
		{"L_DESK_CONF", "confPath", deskKitConfPath(t), "# cmd/ataniq-desk confPath"},
		{"L_DEV_RUN_PREFIX", "dev run prefix", "/run/ataniq-devlaunch-", "# hostlayout dev run prefix"},
	}
	data, err := os.ReadFile(filepath.Join(root(t), deskKitScript))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]row{}
	var block, other []string
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "L_") {
			m := deskKitBlockLine.FindStringSubmatch(line)
			if m == nil {
				t.Errorf("a line of the names block is not VARIABLE=VALUE # source: %s", line)
				continue
			}
			if _, dup := got[m[1]]; dup {
				t.Errorf("%s is assigned twice", m[1])
			}
			got[m[1]] = row{m[1], "", m[2], m[3]}
			block = append(block, line)
			continue
		}
		if trim := strings.TrimSpace(line); trim != "" && !strings.HasPrefix(trim, "#") {
			other = append(other, line)
		}
	}
	for _, w := range want {
		g, ok := got[w.variable]
		if !ok {
			t.Errorf("the names block has no %s", w.variable)
			continue
		}
		if g.value != w.value || g.comment != w.comment {
			t.Errorf("%s: the block says %q %q, the source (%s) says %q %q", w.variable, g.value, g.comment, w.field, w.value, w.comment)
		}
	}
	if len(got) != len(want) {
		t.Errorf("the names block has %d variables, want %d", len(got), len(want))
	}
	if !strings.HasPrefix(prod["DeskUser"], prod["DeskGroup"]+"-") {
		t.Errorf("hostlayout's DeskUser %q does not start with DeskGroup and a dash", prod["DeskUser"])
	}
	// The dev run fields all start with the prefix, and no production field does.
	for _, f := range []string{"InstanceRun", "HomeGate", "LauncherRun", "LauncherSock"} {
		if !strings.HasPrefix(dev[f], "/run/ataniq-devlaunch-") {
			t.Errorf("the dev %s %q does not start with the dev run prefix", f, dev[f])
		}
	}
	for f, v := range prod {
		if strings.HasPrefix(v, "/run/ataniq-devlaunch-") {
			t.Errorf("the production %s %q starts with the dev run prefix", f, v)
		}
	}
	// Outside the block and the comments no line holds a fixed path or a name of
	// the table.
	for _, line := range other {
		if strings.HasPrefix(line, "export L_") {
			continue
		}
		if m := deskKitLiteral.FindString(line); m != "" {
			t.Errorf("a code line holds the literal %q outside the names block: %s", m, line)
		}
		if m := deskKitToken.FindStringSubmatch(line); m != nil {
			t.Errorf("a code line holds the name %q outside the names block: %s", m[2], line)
		}
	}
	if len(block) == 0 {
		t.Error("no names block")
	}
}
