package tests

// The checks of the agent rule, the source and the README of
// deploy/ai-host/svc-users/svc-users.sh. They are subtests of
// TestAiHostSvcUsers (ai_host_svc_users_test.go).

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// svcUsersCode returns the script's code: its lines without blanks and
// comments, trimmed.
func svcUsersCode(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), svcUsersScript))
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

var svcUsersQuoted = regexp.MustCompile(`'[^']*'`)

// svcUsersShellOnly returns the code with every single-quoted string (the awk
// programs and the table of steps) taken out, so that only what the shell
// itself reads is left. A line number stays a line number: a multi-line string
// becomes empty lines.
func svcUsersShellOnly(code []string) []string {
	text := svcUsersQuoted.ReplaceAllStringFunc(strings.Join(code, "\n"), func(s string) string {
		return strings.Repeat("\n", strings.Count(s, "\n"))
	})
	return strings.Split(text, "\n")
}

// The script reads only: its first commands fix PATH to the system folders; it
// runs no program that writes, moves or removes a file, never redirects into a
// file, and none of the programs that start or manage units or processes; id is
// called in one place; /etc/shadow is read in one place and printed only as a
// class; and the refusals by user number come after the arguments and before
// anything is read.
func svcUsersSource(t *testing.T) {
	code := svcUsersCode(t)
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
	shell := svcUsersShellOnly(code)
	cmdPos := `(^|[;&|({]\s*|\$\(\s*|\b(then|do|else|elif|if|!)\s+)`
	writers := regexp.MustCompile(cmdPos + `(rm|mv|ln|cp|chmod|chown|chgrp|mkdir|rmdir|touch|install|tee|truncate|dd|mktemp|mkfifo|visudo|setfacl|gpasswd|usermod|useradd|groupadd|userdel|groupdel|passwd|chpasswd|chage|sed|perl|python3?|runuser|su|doas|sudo)(\s|$)`)
	managers := regexp.MustCompile(cmdPos + `(systemctl|busctl|systemd-run|loginctl|sudo|su|runuser|nsenter|unshare|bwrap|pasta|machinectl|journalctl|setpriv|chroot|kill|pkill|nohup|setsid|exec)(\s|$)`)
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
	// The awk programs (the single-quoted strings, their string literals taken
	// out) write nothing and run nothing.
	all := strings.Join(code, "\n")
	literal := regexp.MustCompile(`"([^"\\]|\\.)*"`)
	for _, prog := range svcUsersQuoted.FindAllString(all, -1) {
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
	if !slices.Equal(ids, []string{svcUsersMyUid}) {
		t.Errorf("id is called in %q, want only %q", ids, svcUsersMyUid)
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
	if strings.Count(text, "$rp_sh") != strings.Count(body, "$rp_sh") || strings.Count(body, "$rp_sh") != 2 {
		t.Errorf("rp_sh is used outside rec_pwclass, or not in its two places")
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
	readers := regexp.MustCompile(`\b(host_list|self_test|check_main|fx_root|fx_file|fx_report|stat|cat|find|awk|sort|sha256sum|grep|tr)\b`)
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

// The agent rule: AGENTS.md and CLAUDE.md name the script, say an agent runs it
// only with --self-test and never with --check, and name the targeted check;
// AGENTS.md links the README.
func svcUsersAgentRule(t *testing.T) {
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		data, err := os.ReadFile(filepath.Join(root(t), name))
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		for _, want := range []string{
			"`deploy/ai-host/svc-users/svc-users.sh`",
			"read-only check",
			"creates, changes and starts nothing",
			"run only by the owner's hand, as root, at sitting S5",
			"an agent runs it only with `--self-test`, never with `--check` (it reads `/etc/shadow` as root)",
			"the Go tests of `./tests/`",
			"run `--check` only where it is refused on its arguments",
			"`sh scripts/go-tool.sh test ./tests/ -run AiHostSvcUsers`",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not say: %s", name, want)
			}
		}
		line := text[strings.Index(text, "`deploy/ai-host/svc-users/svc-users.sh`"):]
		line, _, _ = strings.Cut(line, "\n")
		if strings.Contains(line, "ap14-level1") {
			t.Errorf("%s: the rule of the kit shares its line with another kit's", name)
		}
	}
	agents, err := os.ReadFile(filepath.Join(root(t), "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(agents), "(deploy/ai-host/svc-users/README.md)") {
		t.Error("AGENTS.md does not link the kit's README")
	}
	// The AP14 bullet keeps its own line, which TestAiHostAP14AgentRule scans.
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		data, _ := os.ReadFile(filepath.Join(root(t), name))
		for _, l := range strings.Split(string(data), "\n") {
			if strings.Contains(l, "svc-users") && strings.Contains(l, "ap14-level1") {
				t.Errorf("%s: a line names both kits", name)
			}
		}
	}
}

// No file of the kit names a real host, user or home path: no home folder, no
// mail address, no local host name, and nothing of the account or machine the
// test runs on.
func svcUsersNoPrivateNames(t *testing.T) {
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
	err := filepath.WalkDir(filepath.Join(root(t), svcUsersDir), func(p string, d os.DirEntry, err error) error {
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
		t.Fatalf("only %d files in %s", n, svcUsersDir)
	}
}

// The script is POSIX sh and shellcheck-clean, when shellcheck is installed;
// it parses as sh in any case, and is executable.
func svcUsersShellSyntax(t *testing.T) {
	script := filepath.Join(root(t), svcUsersScript)
	if out, err := exec.Command(testShPath, "-n", script).CombinedOutput(); err != nil {
		t.Errorf("sh -n: %v\n%s", err, out)
	}
	info, err := os.Stat(script)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Errorf("%s is not executable", svcUsersScript)
	}
	data, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "#!/bin/sh\n") {
		t.Errorf("%s does not start with #!/bin/sh", svcUsersScript)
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

var svcUsersStep = regexp.MustCompile(`(?m)^\*\*(\d+)\. ([A-Za-z0-9]+)( \(stop\))?\.\*\*`)

// The README has one numbered step for each kind of the script's table, with
// the number and the finding or stop the table gives, and its steps (and the
// script's) hold no command to paste.
func svcUsersReadmeSteps(t *testing.T) {
	numbers, stops, order := svcUsersKindTable(t)
	data, err := os.ReadFile(filepath.Join(root(t), svcUsersDir, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	readme := string(data)
	seen := map[string]bool{}
	for _, m := range svcUsersStep.FindAllStringSubmatch(readme, -1) {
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
	steps, _, _ = strings.Cut(steps, "\n## Exit status\n")
	script, err := os.ReadFile(filepath.Join(root(t), svcUsersScript))
	if err != nil {
		t.Fatal(err)
	}
	_, table, _ := strings.Cut(string(script), "KIND_TABLE='")
	table, _, _ = strings.Cut(table, "'\n\n")
	bad := regexp.MustCompile(`(?i)&&|\|\||\b(usermod|useradd|groupadd|userdel|groupdel|gpasswd|chpasswd|chown|chmod|chsh|chage|visudo|vipw|vigr|deluser|adduser|systemctl|loginctl|rm|mv|ln)\b`)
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
	svcUsersUnprivileged(t)
	out, code := svcUsersCaseRun(t, "unparsed-line")
	if code != 3 || !strings.Contains(out, "\n- ListingLineUnparsed: ") || !strings.Contains(out, "(README, step "+numbers["ListingLineUnparsed"]+")\n") {
		t.Errorf("the report does not cite the README step of ListingLineUnparsed: exit %d\n%s", code, out)
	}
}
