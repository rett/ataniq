package tests

// The checks of deploy/ai-host/desk/desk-kit.sh, the read-only check of the
// desk accounts of an AI host. No test runs it with --check, which reads the
// host as root: every run is --self-test (on the cases beside the script, on a
// case a test writes with --fixtures, or on a tree a test makes with --tree),
// or an argument refusal, which comes before anything is read. The checks of
// the agent rule, the script's source, the names block and the README are in
// ai_host_desk_kit_agents_test.go. Every name in these two files starts with
// deskKit or TestDeskKit.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
)

const (
	deskKitScript = "deploy/ai-host/desk/desk-kit.sh"
	deskKitDir    = "deploy/ai-host/desk"
	deskKitInst   = "0123456789abcdef"
)

// deskKitCase is a subtest that runs the cases of one kind of finding or stop.
type deskKitCase struct {
	name  string   // the subtest
	kind  string   // the one kind its cases trip
	stop  bool     // a stop (exit 3), not a finding (exit 1)
	cases []string // the case folders of self-test/
}

// deskKitCases is every subtest that runs case folders: each folder of
// self-test/ is named here by exactly one of them (EveryKindHasACase checks
// that), and each trips its kind alone.
var deskKitCases = []deskKitCase{
	{"DeskOwnerMissing", "DeskOwnerMissing", false, []string{"desk-owner-missing"}},
	{"DeskShellIsAShell", "DeskShellIsAShell", false, []string{"desk-shell-is-a-shell"}},
	{"LockedWithoutPam", "LockedWithoutPam", false, []string{"locked-without-pam"}},
	{"DeskAccountHasPassword", "DeskAccountHasPassword", false, []string{"desk-account-has-password", "desk-account-has-password-missing"}},
	{"DeskUIDIsServiceUID", "DeskUIDIsServiceUID", false, []string{"desk-uid-is-service-uid", "desk-map-names-daemon-uid"}},
	{"SharedAccount", "SharedAccount", false, []string{"shared-account", "shared-account-group"}},
	{"DeskPrimaryGroup", "DeskPrimaryGroup", false, []string{"desk-primary-group-not-own"}},
	{"DeskNotInDeskGroup", "DeskNotInDeskGroup", false, []string{"desk-not-in-desk-group"}},
	{"DeskInLaunchGroup", "DeskInLaunchGroup", false, []string{"desk-in-launch-group"}},
	{"DeskInHomegateGroup", "DeskInHomegateGroup", false, []string{"desk-in-homegate-group"}},
	{"DeskInServiceGroup", "DeskInServiceGroup", false, []string{"desk-in-holder-group", "desk-in-workload-group", "desk-in-daemon-group", "desk-in-home-group"}},
	{"DeskInSudoGroup", "DeskInSudoGroup", false, []string{"desk-in-sudo-group"}},
	{"DeskInOtherGroup", "DeskInOtherGroup", false, []string{"desk-in-other-group"}},
	{"KeyFileWritable", "KeyFileWritable", false, []string{"key-file-writable", "key-file-link", "key-file-missing", "key-file-folder-writable", "key-file-not-listed"}},
	{"HomeWritable", "HomeWritable", false, []string{"home-writable", "home-folder-writable", "home-not-listed"}},
	{"DotfileWritable", "DotfileWritable", false, []string{"dotfile-writable", "dotfile-link", "dotfile-group-writable", "desk-home-mount"}},
	{"DeskStateFolder", "DeskStateFolder", false, []string{"desk-state-folder", "desk-state-parent-mode"}},
	{"DeskSocketFolderNotRootOwned", "DeskSocketFolderNotRootOwned", false, []string{"desk-socket-folder-not-root-owned", "desk-socket-folder-link"}},
	{"DeskSocketFolderGroup", "DeskSocketFolderGroup", false, []string{"desk-socket-folder-group"}},
	{"DeskSocketFolderMode", "DeskSocketFolderMode", false, []string{"desk-socket-folder-mode"}},
	{"DeskSocketNotFromManager", "DeskSocketNotFromManager", false, []string{"desk-socket-mode", "desk-socket-unit-missing", "desk-socket-unit-options", "desk-socket-unit-twice", "desk-socket-dropin", "desk-socket-shadow-copy", "desk-socket-prefix-dropin", "desk-socket-type-dropin", "desk-socket-unit-service", "desk-socket-unit-accept", "desk-socket-alias", "desk-socket-type-folder-mount", "desk-socket-unit-folder-link", "desk-socket-unit-folder-writable"}},
	{"DesksMapWorldReadable", "DesksMapWorldReadable", false, []string{"desks-map-world-readable", "desks-map-n4-mode"}},
	{"DesksMapMode", "DesksMapMode", false, []string{"desks-map-root-group", "desks-map-link", "desks-map-group-writable"}},
	{"DesksMapGrammar", "DesksMapGrammar", false, []string{"desks-map-grammar", "desks-map-no-entry", "desks-map-no-final-lf"}},
	{"DesksMapAccountMismatch", "DesksMapAccountMismatch", false, []string{"desks-map-uid-mismatch", "desk-not-in-map", "desks-map-owner-name"}},
	{"DeskConfMode", "DeskConfMode", false, []string{"desk-conf-mode", "desk-conf-writable"}},
	{"DeskConfGrammar", "DeskConfGrammar", false, []string{"desk-conf-grammar", "desk-conf-non-ascii"}},
	{"DeskConfDevSocket", "DeskConfDevSocket", false, []string{"desk-conf-dev-socket", "desk-conf-dev-recordings"}},
	{"DeskConfTarget", "DeskConfTarget", false, []string{"desk-conf-wrong-socket", "desk-conf-wrong-uid"}},
	{"SshdMatchMissing", "SshdMatchMissing", false, []string{"sshd-match-missing"}},
	{"SshdForceCommand", "SshdForceCommand", false, []string{"sshd-force-command"}},
	{"SshdAuthenticationMethods", "SshdAuthenticationMethods", false, []string{"sshd-authentication-methods"}},
	{"SshdVerifyRequired", "SshdVerifyRequired", false, []string{"sshd-verify-required"}},
	{"SshdAlgorithms", "SshdAlgorithms", false, []string{"sshd-algorithms"}},
	{"SshdKeysCommand", "SshdKeysCommand", false, []string{"sshd-keys-command"}},
	{"SshdPrincipalsFile", "SshdPrincipalsFile", false, []string{"sshd-principals-file"}},
	{"SshdUserCAKeys", "SshdUserCAKeys", false, []string{"sshd-user-ca-keys"}},
	{"SshdAcceptEnv", "SshdAcceptEnv", false, []string{"sshd-accept-env"}},
	{"SshdUserEnvironment", "SshdUserEnvironment", false, []string{"sshd-user-environment"}},
	{"SshdStrictModes", "SshdStrictModes", false, []string{"sshd-strict-modes"}},
	{"SshdMaxSessions", "SshdMaxSessions", false, []string{"sshd-max-sessions", "sshd-missing-key"}},
	{"SshdForwarding", "SshdForwarding", false, []string{"sshd-forwarding"}},
	{"SshdClientAlive", "SshdClientAlive", false, []string{"sshd-client-alive"}},
	{"SshdKeysFile", "SshdKeysFile", false, []string{"sshd-keys-file"}},
	{"SshdSessionOptions", "SshdSessionOptions", false, []string{"sshd-tunnel", "sshd-user-rc"}},
	{"KeyNoTouchRequired", "KeyNoTouchRequired", false, []string{"key-no-touch-required"}},
	{"KeyType", "KeyType", false, []string{"key-type"}},
	{"KeyOptions", "KeyOptions", false, []string{"key-options"}},
	{"KeyOnTwoAccounts", "KeyOnTwoAccounts", false, []string{"key-on-two-accounts"}},
	{"KillNotCovering", "KillNotCovering", false, []string{"kill-not-covering", "kill-excludes-account", "kill-user-processes-off"}},
	{"RemoveIPCOff", "RemoveIPCOff", false, []string{"remove-ipc-off"}},
	{"LingerOn", "LingerOn", false, []string{"linger-on"}},
	{"UserManagerNotMasked", "UserManagerNotMasked", false, []string{"user-manager-not-masked", "user-manager-masked-elsewhere"}},
	{"CronDenyMissing", "CronDenyMissing", false, []string{"cron-deny-missing", "cron-allow-lists-account"}},
	{"AtDenyMissing", "AtDenyMissing", false, []string{"at-deny-missing", "at-allow-lists-account"}},
	{"YamaBelowTwo", "YamaBelowTwo", false, []string{"yama-below-two", "yama-missing"}},
	{"YamaNotPersistent", "YamaNotPersistent", false, []string{"yama-not-persistent", "yama-sysctl-below-two"}},
	{"InstanceUnknown", "InstanceUnknown", true, []string{"instance-none", "instance-many"}},
	{"UnreadableInput", "UnreadableInput", true, []string{"shadow-unreadable", "desks-map-unreadable", "cron-deny-unreadable"}},
	{"UnparsedLine", "UnparsedLine", true, []string{"unparsed-line", "duplicate-name", "key-line-unparsed", "record-missing", "desk-home-at-sign", "desk-home-plus-sign", "desk-socket-unit-unreadable-line"}},
	{"SshdUnavailable", "SshdUnavailable", true, []string{"sshd-unavailable"}},
}

// deskKitEnv is the environment of every run: a temporary folder of the
// test's own, and nothing of the caller's.
func deskKitEnv(t *testing.T) []string {
	return []string{"PATH=/usr/bin:/bin", "HOME=" + t.TempDir(), "TMPDIR=" + t.TempDir(), "LC_ALL=C"}
}

// deskKitEnvDir returns the TMPDIR of an environment.
func deskKitEnvDir(env []string) string {
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "TMPDIR="); ok {
			return v
		}
	}
	return ""
}

// deskKitUnprivileged skips a test that needs the self-test when it runs as
// root, which the self-test refuses (SelfTestRefusesRoot checks that).
func deskKitUnprivileged(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("the self-test refuses root")
	}
}

// deskKitRun runs the script with sh in a folder of its own and returns its
// output and exit status; it also checks that the run left TMPDIR empty.
func deskKitRun(t *testing.T, args ...string) (string, int) {
	t.Helper()
	env := deskKitEnv(t)
	out, code := ahRun(t, deskKitScript, t.TempDir(), env, args...)
	deskKitEmpty(t, env)
	return out, code
}

// deskKitEmpty fails the test when the run left a file in its TMPDIR.
func deskKitEmpty(t *testing.T, env []string) {
	t.Helper()
	if ents, err := os.ReadDir(deskKitEnvDir(env)); err != nil || len(ents) != 0 {
		t.Errorf("the run left something in TMPDIR: %v %v", ents, err)
	}
}

// deskKitLines returns the lines of s that start with a prefix, in order.
func deskKitLines(s string, prefixes ...string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(l, p) }) {
			out = append(out, l)
		}
	}
	return out
}

var deskKitKindLine = regexp.MustCompile(`^(finding|stop): ([A-Za-z0-9]+): `)

// deskKitKinds returns the kinds of the finding and stop lines of a report.
func deskKitKinds(report string) []string {
	var kinds []string
	for _, l := range deskKitLines(report, "finding: ", "stop: ") {
		if m := deskKitKindLine.FindStringSubmatch(l); m != nil && !slices.Contains(kinds, m[2]) {
			kinds = append(kinds, m[2])
		}
	}
	return kinds
}

// deskKitCaseResult is the report and exit status of a run of a case; the
// cases are files of the repository, so a run's result is kept for the rest of
// the test run.
type deskKitCaseResult struct {
	out  string
	code int
}

var deskKitCaseRuns = map[string]deskKitCaseResult{}

// deskKitCaseRun runs the case folder and returns the report and the exit
// status.
func deskKitCaseRun(t *testing.T, c string) (string, int) {
	t.Helper()
	if r, ok := deskKitCaseRuns[c]; ok {
		return r.out, r.code
	}
	dir := filepath.Join(root(t), deskKitDir, "self-test", c)
	out, code := deskKitRun(t, "--self-test", "--fixtures", dir)
	deskKitCaseRuns[c] = deskKitCaseResult{out, code}
	return out, code
}

// deskKitExpected returns the finding, stop and note lines and the exit line
// of a case's expected.txt.
func deskKitExpected(t *testing.T, c string) (lines []string, exit string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), deskKitDir, "self-test", c, "expected.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		switch {
		case strings.HasPrefix(l, "exit: "):
			exit = strings.TrimPrefix(l, "exit: ")
		case strings.HasPrefix(l, "finding: "), strings.HasPrefix(l, "stop: "), strings.HasPrefix(l, "note: "):
			lines = append(lines, l)
		}
	}
	return lines, exit
}

// deskKitCheckCase runs one case and checks its exit status, its exact finding
// or stop lines, and that no other kind appears.
func deskKitCheckCase(t *testing.T, sc deskKitCase, c string) {
	t.Helper()
	deskKitUnprivileged(t)
	out, code := deskKitCaseRun(t, c)
	want := 1
	if sc.stop {
		want = 3
	}
	if code != want {
		t.Errorf("%s: exit %d, want %d\n%s", c, code, want, out)
	}
	if kinds := deskKitKinds(out); !slices.Equal(kinds, []string{sc.kind}) {
		t.Errorf("%s: kinds %v, want only %s\n%s", c, kinds, sc.kind, out)
	}
	lines, exit := deskKitExpected(t, c)
	if exit != fmt.Sprint(want) || !strings.HasSuffix(out, "\nexit: "+exit+"\n") {
		t.Errorf("%s: expected.txt says exit %q, the report ends %q", c, exit, out[max(0, len(out)-12):])
	}
	// The notes the clean report has too are not the case's.
	clean, err := os.ReadFile(filepath.Join(root(t), deskKitDir, "self-test", "clean", "expected.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range deskKitLines(out, "finding: ", "stop: ", "note: ") {
		if !strings.Contains("\n"+string(clean), "\n"+l+"\n") {
			got = append(got, l)
		}
	}
	if !slices.Equal(got, lines) {
		t.Errorf("%s: the report's finding, stop and note lines differ from expected.txt:\n got  %q\n want %q", c, got, lines)
	}
	tag := "finding: " + sc.kind + ": "
	if sc.stop {
		tag = "stop: " + sc.kind + ": "
	}
	if !strings.Contains(out, "\n"+tag) {
		t.Errorf("%s: no line %q:\n%s", c, tag, out)
	}
}

func TestDeskKit(t *testing.T) {
	t.Run("SelfTestRefusesRoot", deskKitSelfTestRefusesRoot)
	t.Run("CheckRefusesNonRoot", deskKitCheckRefusesNonRoot)
	t.Run("CheckRefusesFixtureArgs", deskKitCheckRefusesFixtureArgs)
	t.Run("CleanFixturePasses", deskKitCleanFixturePasses)
	for _, sc := range deskKitCases {
		t.Run(sc.name, func(t *testing.T) {
			for _, c := range sc.cases {
				deskKitCheckCase(t, sc, c)
			}
		})
	}
	t.Run("DesksMapIs0640RootDaemonGroup", deskKitDesksMapIs0640RootDaemonGroup)
	t.Run("DesksMapWorldReadableRefused", deskKitDesksMapWorldReadableRefused)
	t.Run("DeskConfIs0644", deskKitDeskConfIs0644)
	t.Run("DevSocketRefused", deskKitDevSocketRefused)
	t.Run("DevRecordingsRefused", deskKitDevRecordingsRefused)
	t.Run("AbsentSocketIsANote", deskKitAbsentSocketIsANote)
	t.Run("DeskMapGrammarMatchesDaemon", deskKitDeskMapGrammarMatchesDaemon)
	t.Run("DeskConfGrammarMatchesBroker", deskKitDeskConfGrammarMatchesBroker)
	t.Run("NoKeyLineIsANote", deskKitNoKeyLineIsANote)
	t.Run("LockedPassesWithPam", deskKitLockedPasses)
	t.Run("KeyTypeFollowsSshd", deskKitKeyTypeFollowsSshd)
	t.Run("KeyLinesAreParsedAsSshdDoes", deskKitKeyLinesAreParsedAsSshdDoes)
	t.Run("KeyFileLinkIsNotRead", deskKitKeyFileLinkIsNotRead)
	t.Run("SocketUnitIsReadAsSystemdReadsIt", deskKitSocketUnitIsReadAsSystemdReadsIt)
	t.Run("SocketUnitFolderLinkIsNotRead", deskKitSocketUnitFolderLinkIsNotRead)
	t.Run("SocketUnitOthersCanWriteIsNotRead", deskKitSocketUnitOthersCanWriteIsNotRead)
	t.Run("SocketDropInFolders", deskKitSocketDropInFolders)
	t.Run("SocketTypeFolderOnAnotherFilesystem", deskKitSocketTypeFolderOnAnotherFilesystem)
	t.Run("HomeFolderOnAnotherFilesystem", deskKitHomeFolderOnAnotherFilesystem)
	t.Run("SocketUnitServiceAndAccept", deskKitSocketUnitServiceAndAccept)
	t.Run("DeskHomeWithAtOrPlusIsRefused", deskKitDeskHomeWithAtOrPlusIsRefused)
	t.Run("LogindSemantics", deskKitLogindSemantics)
	t.Run("LogindMainFile", deskKitLogindMainFile)
	t.Run("YamaPersistence", deskKitYamaPersistence)
	t.Run("TreeSessionIsJudged", deskKitTreeSessionIsJudged)
	t.Run("TreeListing", deskKitTreeListing)
	t.Run("TreeNeverPrintsSecrets", deskKitTreeNeverPrintsSecrets)
	t.Run("MapNamedHomeIsNotPrinted", deskKitMapNamedHomeIsNotPrinted)
	t.Run("TreeRefusesFilesystemRoot", deskKitTreeRefusesFilesystemRoot)
	t.Run("SelfTestWritesNothing", deskKitSelfTestWritesNothing)
	t.Run("EveryKindHasACase", deskKitEveryKindHasACase)
	t.Run("PathsFromHostLayout", deskKitPathsFromHostLayout)
	t.Run("Source", deskKitSource)
	t.Run("AgentRule", deskKitAgentRule)
	t.Run("NoPrivateNames", deskKitNoPrivateNames)
	t.Run("ShellSyntax", deskKitShellSyntax)
	t.Run("ReadmeStepsMatchKinds", deskKitReadmeSteps)
	t.Run("EveryRefusalHasAFixture", deskKitEveryRefusalHasAFixture)
	t.Run("N4ListComplete", deskKitN4ListComplete)
}

// deskKitMyUid is the one line of the script that finds the user number.
const deskKitMyUid = "my_uid() { id -u; }"

// deskKitFolderDev is the one line of the script that finds the device number
// of a folder; a test cannot make a mount, so a copy says another number.
const deskKitFolderDev = `folder_dev() { stat -c '%d' -- "$RT$1" 2>/dev/null; }`

// deskKitWithLine writes a copy of the script, in a folder of its own, in
// which the one line old is replaced by the line repl, and returns its path.
// The copy has no self-test folder beside it.
func deskKitWithLine(t *testing.T, old, repl string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), deskKitScript))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), old); n != 1 {
		t.Fatalf("the script has %d lines %q, want 1", n, old)
	}
	mod := strings.Replace(string(data), old, repl, 1)
	path := filepath.Join(t.TempDir(), "desk-kit.sh")
	if err := os.WriteFile(path, []byte(mod), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// deskKitWithUid is a copy of the script whose my_uid prints the given number.
// What it must do before any read is refuse.
func deskKitWithUid(t *testing.T, uid string) string {
	t.Helper()
	return deskKitWithLine(t, deskKitMyUid, "my_uid() { printf '"+uid+"\\n'; }")
}

// deskKitRunCopy runs a script copy with sh, in a folder of its own.
func deskKitRunCopy(t *testing.T, path string, args ...string) (string, int, []string) {
	t.Helper()
	env := deskKitEnv(t)
	cmd := exec.Command(testShPath, append([]string{path}, args...)...)
	cmd.Dir = t.TempDir()
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err == nil {
		return string(out), 0, env
	}
	exit, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatal(err)
	}
	return string(out), exit.ExitCode(), env
}

// The self-test refuses root before it reads anything: a copy whose my_uid
// says 0 refuses each form of it (the missing folders are never reported, so
// it did not look at them), and as root the real script does the same.
func deskKitSelfTestRefusesRoot(t *testing.T) {
	copyPath := deskKitWithUid(t, "0")
	missing := filepath.Join(t.TempDir(), "no-such-folder")
	for _, args := range [][]string{
		{"--self-test"},
		{"--self-test", "--fixtures", missing},
		{"--self-test", "--tree", missing},
	} {
		out, code, env := deskKitRunCopy(t, copyPath, args...)
		if code != 2 || !strings.Contains(out, "--self-test runs unprivileged") || strings.Contains(out, missing) || strings.Contains(out, "self-test: ") {
			t.Errorf("%v: exit %d\n%s", args, code, out)
		}
		deskKitEmpty(t, env)
	}
	if os.Geteuid() == 0 {
		out, code := deskKitRun(t, "--self-test")
		if code != 2 || !strings.Contains(out, "--self-test runs unprivileged") {
			t.Errorf("as root: exit %d\n%s", code, out)
		}
	}
}

// --check refuses a user who is not root before it reads anything.
func deskKitCheckRefusesNonRoot(t *testing.T) {
	copyPath := deskKitWithUid(t, "1000")
	out, code, env := deskKitRunCopy(t, copyPath, "--check")
	if code != 2 || !strings.Contains(out, "--check runs as root: it reads /etc/shadow and the desk map, and runs sshd -T") || strings.Contains(out, "records") || strings.Contains(out, "== ") {
		t.Errorf("exit %d\n%s", code, out)
	}
	deskKitEmpty(t, env)
}

// --check is run only with arguments that are refused: nothing is read for
// them, so the run's TMPDIR stays empty and no folder it names is reported.
func deskKitCheckRefusesFixtureArgs(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-such-folder")
	for _, tc := range []struct {
		args []string
		msg  string
	}{
		{[]string{"--check", "--fixtures", missing}, "--fixtures and --tree go with --self-test only"},
		{[]string{"--check", "--tree", missing}, "--fixtures and --tree go with --self-test only"},
		{[]string{"--check", "--fixtures"}, "--fixtures needs a value"},
		{[]string{"--check", "--self-test"}, "give one of --check and --self-test"},
		{[]string{"--self-test", "--check"}, "give one of --check and --self-test"},
		{[]string{"--check", "--bogus"}, "unknown argument"},
		{[]string{"--check", "--polkit-read", "x"}, "unknown argument"},
		{[]string{"--self-test", "--tree", missing, "--fixtures", missing}, "--tree goes alone with --self-test"},
		{[]string{"--self-test", "--fixtures", missing, "--tree", missing}, "--tree goes alone with --self-test"},
		{[]string{"--fixtures", missing}, "usage:"},
		{nil, "usage:"},
	} {
		out, code := deskKitRun(t, tc.args...)
		if code != 2 || !strings.Contains(out, tc.msg) || strings.Contains(out, missing) {
			t.Errorf("%v: exit %d, want 2 and %q\n%s", tc.args, code, tc.msg, out)
		}
	}
}

// deskKitProc is a run of the script that has started: its folder and its
// environment were made on the test goroutine, and only wait judges it there.
type deskKitProc struct {
	t    *testing.T
	env  []string
	out  bytes.Buffer
	err  error
	done chan struct{}
}

// deskKitStart starts the script by a path relative to dir, with the shell of the
// tests, and returns at once. It makes the environment and starts the command
// on the test goroutine (t.TempDir and t.Fatal are for that goroutine alone);
// a goroutine only waits for the command. The run is waited for on every path,
// also when the test stops before it calls wait.
func deskKitStart(t *testing.T, dir, rel string, args ...string) *deskKitProc {
	t.Helper()
	p := &deskKitProc{t: t, env: deskKitEnv(t), done: make(chan struct{})}
	cmd := exec.Command(testShPath, append([]string{rel}, args...)...)
	cmd.Dir = dir
	cmd.Env = p.env
	cmd.Stdout = &p.out
	cmd.Stderr = &p.out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { <-p.done })
	go func() {
		p.err = cmd.Wait()
		close(p.done)
	}()
	return p
}

// wait waits for the run, checks that it left TMPDIR empty and returns its
// output and exit status. Call it on the test goroutine.
func (p *deskKitProc) wait() (string, int) {
	p.t.Helper()
	<-p.done
	deskKitEmpty(p.t, p.env)
	if p.err == nil {
		return p.out.String(), 0
	}
	exit, ok := p.err.(*exec.ExitError)
	if !ok {
		p.t.Fatal(p.err)
	}
	return p.out.String(), exit.ExitCode()
}

// deskKitRelative runs the script by a path relative to dir, with the shell of
// the tests.
func deskKitRelative(t *testing.T, dir, rel string, args ...string) (string, int) {
	t.Helper()
	return deskKitStart(t, dir, rel, args...).wait()
}

// deskKitCaseFolders lists the case folders beside the script.
func deskKitCaseFolders(t *testing.T) []string {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(root(t), deskKitDir, "self-test"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []string
	for _, e := range ents {
		if e.IsDir() {
			cases = append(cases, e.Name())
		}
	}
	return cases
}

// deskKitFull is the result of one run of the whole self-test, from the
// repository root by a relative path, with the kit's folder before and after.
type deskKitFull struct {
	out           string
	code          int
	before, after []string
}

var deskKitFullRun *deskKitFull

// deskKitFullSelfTest runs the whole self-test once for the test run: it is
// slow (a case is a run of the judges), and its result does not change.
func deskKitFullSelfTest(t *testing.T) *deskKitFull {
	t.Helper()
	deskKitUnprivileged(t)
	if deskKitFullRun == nil {
		dir := filepath.Join(root(t), deskKitDir)
		r := &deskKitFull{before: ahSnapshot(t, dir)}
		r.out, r.code = deskKitRelative(t, root(t), deskKitScript, "--self-test")
		r.after = ahSnapshot(t, dir)
		deskKitFullRun = r
	}
	return deskKitFullRun
}

// The clean case passes with no finding and no stop and prints its saved
// report; the whole self-test passes from the repository root by a relative
// path and from another folder, with one ok line for each case.
func deskKitCleanFixturePasses(t *testing.T) {
	deskKitUnprivileged(t)
	out, code := deskKitCaseRun(t, "clean")
	want, err := os.ReadFile(filepath.Join(root(t), deskKitDir, "self-test", "clean", "expected.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 || out != string(want) || !strings.Contains(out, "\nresult: clean: ") || !strings.Contains(out, "\nfindings: 0; stops: 0\nresult: clean: the desk accounts hold on this host, as far as this check looks (judged: ") {
		t.Errorf("the clean case: exit %d\n%s", code, out)
	}
	if kinds := deskKitKinds(out); len(kinds) != 0 {
		t.Errorf("the clean case has kinds %v", kinds)
	}
	cases := deskKitCaseFolders(t)
	check := func(where, out string, code int) {
		t.Helper()
		last := fmt.Sprintf("self-test: ok, %d checks; it read only the fixtures, in place, ran no collector on the host, and wrote nothing\n", len(cases))
		if code != 0 || !strings.HasSuffix(out, last) {
			t.Errorf("%s: exit %d, want 0 and a last line %q\n%s", where, code, last, out)
		}
		for _, c := range cases {
			if !strings.Contains(out, "self-test: ok "+c+"\n") {
				t.Errorf("%s: no ok line for %s", where, c)
			}
		}
		if strings.Contains(out, "FAIL") {
			t.Errorf("%s: a FAIL line:\n%s", where, out)
		}
	}
	// The second run reads the fixtures in place, as the first does, and
	// changes nothing the first compares: start it, make the first on this
	// goroutine when no earlier case did, so that the two overlap, then judge
	// both. The first run's result is kept for SelfTestWritesNothing.
	other := deskKitStart(t, t.TempDir(), filepath.Join(root(t), deskKitScript), "--self-test")
	full := deskKitFullSelfTest(t)
	check("from the repository root", full.out, full.code)
	out, code = other.wait()
	check("from another folder", out, code)
}

// The self-test, the one case and the tree listing write nothing: the kit's
// folder is unchanged and the run's TMPDIR stays empty.
func deskKitSelfTestWritesNothing(t *testing.T) {
	deskKitUnprivileged(t)
	dir := filepath.Join(root(t), deskKitDir)
	full := deskKitFullSelfTest(t)
	if !slices.Equal(full.before, full.after) {
		t.Error("the whole self-test changed deploy/ai-host/desk")
	}
	before := ahSnapshot(t, dir)
	deskKitRun(t, "--self-test", "--fixtures", filepath.Join(dir, "self-test", "unparsed-line"))
	deskKitRun(t, "--self-test", "--fixtures", filepath.Join(dir, "self-test", "clean"))
	deskKitRun(t, "--self-test", "--tree", t.TempDir())
	if after := ahSnapshot(t, dir); !slices.Equal(before, after) {
		t.Error("the self-test changed deploy/ai-host/desk")
	}
}

// deskKitKindTable returns the kinds of the script's table: number, finding or
// stop, name.
func deskKitKindTable(t *testing.T) (numbers map[string]string, stops map[string]bool, order []string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), deskKitScript))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	_, rest, ok := strings.Cut(text, "KIND_TABLE='")
	if !ok {
		t.Fatal("the script has no KIND_TABLE")
	}
	table, _, ok := strings.Cut(rest, "'\n\n")
	if !ok {
		t.Fatal("the script's KIND_TABLE does not end")
	}
	numbers = map[string]string{}
	stops = map[string]bool{}
	for _, l := range strings.Split(table, "\n") {
		f := strings.SplitN(l, "|", 4)
		if len(f) != 4 || (f[1] != "finding" && f[1] != "stop") || f[2] == "" || f[3] == "" {
			t.Fatalf("a line of KIND_TABLE that is not NUMBER|finding or stop|KIND|text: %q", l)
		}
		if _, dup := numbers[f[2]]; dup {
			t.Errorf("kind %s is twice in KIND_TABLE", f[2])
		}
		numbers[f[2]] = f[0]
		stops[f[2]] = f[1] == "stop"
		order = append(order, f[2])
	}
	return numbers, stops, order
}

// Every kind of the script's table has a case that trips it, and only it; and
// every case folder is named by a subtest.
func deskKitEveryKindHasACase(t *testing.T) {
	deskKitUnprivileged(t)
	_, stops, order := deskKitKindTable(t)
	tripped := map[string]bool{}
	named := map[string]bool{"clean": true}
	for _, sc := range deskKitCases {
		if _, ok := stops[sc.kind]; !ok {
			t.Errorf("subtest %s names the kind %s, which the script does not have", sc.name, sc.kind)
		}
		if stops[sc.kind] != sc.stop {
			t.Errorf("subtest %s: stop is %v, the script says %v", sc.name, sc.stop, stops[sc.kind])
		}
		for _, c := range sc.cases {
			if named[c] {
				t.Errorf("case %s is named by two subtests", c)
			}
			named[c] = true
			out, _ := deskKitCaseRun(t, c)
			if !slices.Contains(deskKitKinds(out), sc.kind) {
				t.Errorf("case %s does not trip %s", c, sc.kind)
			} else {
				tripped[sc.kind] = true
			}
		}
	}
	for _, k := range order {
		if !tripped[k] {
			t.Errorf("no case trips the kind %s", k)
		}
	}
	for _, c := range deskKitCaseFolders(t) {
		if !named[c] {
			t.Errorf("the case folder %s is named by no subtest", c)
		}
		if info, err := os.Lstat(filepath.Join(root(t), deskKitDir, "self-test", c, "expected.txt")); err != nil || !info.Mode().IsRegular() {
			t.Errorf("%s: expected.txt is not a regular file", c)
		}
		if c == "clean" {
			continue
		}
		if info, err := os.Lstat(filepath.Join(root(t), deskKitDir, "self-test", c, "patch.txt")); err != nil || !info.Mode().IsRegular() {
			t.Errorf("%s: patch.txt is not a regular file", c)
		}
	}
}

// --- trees ----------------------------------------------------------------------

// deskKitTree is a temporary tree that stands for / in --tree. Its root is
// short, so that a socket path inside it stays under 108 bytes.
type deskKitTree struct {
	t    *testing.T
	root string
}

func deskKitNewTree(t *testing.T) *deskKitTree {
	t.Helper()
	dir, err := os.MkdirTemp("", "dk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return &deskKitTree{t: t, root: dir}
}

func deskKitPath(tr *deskKitTree, p string) string { return filepath.Join(tr.root, p) }

func deskKitDirAt(tr *deskKitTree, p string, mode os.FileMode) {
	tr.t.Helper()
	if err := os.MkdirAll(deskKitPath(tr, p), 0o755); err != nil {
		tr.t.Fatal(err)
	}
	if err := os.Chmod(deskKitPath(tr, p), mode); err != nil {
		tr.t.Fatal(err)
	}
}

func deskKitFileAt(tr *deskKitTree, p, data string, mode os.FileMode) {
	tr.t.Helper()
	deskKitDirAt(tr, filepath.Dir(p), 0o755)
	if err := os.WriteFile(deskKitPath(tr, p), []byte(data), mode); err != nil {
		tr.t.Fatal(err)
	}
	if err := os.Chmod(deskKitPath(tr, p), mode); err != nil {
		tr.t.Fatal(err)
	}
}

const (
	deskKitBlobOne    = "AAAAC3NzaC1lZDI1NTE5AAAAIfakeblobone"
	deskKitBlobTwo    = "AAAAC3NzaC1lZDI1NTE5AAAAIfakeblobtwo"
	deskKitFakeHash   = "$6$fakesalt$FAKEHASHTEXTOFTHEDESK"
	deskKitLockedHash = "!$6$lockedsalt$FAKELOCKEDHASHTEXT"
)

// deskKitSockAt makes a unix socket in the tree with the given mode; it lives
// until the test ends.
func deskKitSockAt(tr *deskKitTree, p string, mode os.FileMode) {
	tr.t.Helper()
	deskKitDirAt(tr, filepath.Dir(p), 0o755)
	l, err := net.Listen("unix", deskKitPath(tr, p))
	if err != nil {
		tr.t.Fatal(err)
	}
	tr.t.Cleanup(func() { l.Close() })
	if err := os.Chmod(deskKitPath(tr, p), mode); err != nil {
		tr.t.Fatal(err)
	}
}

// deskKitLinkAt makes a link in the tree.
func deskKitLinkAt(tr *deskKitTree, target, p string) {
	tr.t.Helper()
	deskKitDirAt(tr, filepath.Dir(p), 0o755)
	if err := os.Symlink(target, deskKitPath(tr, p)); err != nil {
		tr.t.Fatal(err)
	}
}

// deskKitModeOctal is the mode as stat -c %a writes it: the permission bits
// and the setuid, setgid and sticky bits, in octal.
func deskKitModeOctal(m os.FileMode) string {
	v := uint32(m.Perm())
	if m&os.ModeSetuid != 0 {
		v |= 0o4000
	}
	if m&os.ModeSetgid != 0 {
		v |= 0o2000
	}
	if m&os.ModeSticky != 0 {
		v |= 0o1000
	}
	return fmt.Sprintf("%o", v)
}

const deskKitUnitText = "[Unit]\nDescription=x\n\n[Socket]\nListenStream=/run/ataniq/" + deskKitInst + "/desk/desk.sock\nSocketUser=root\nSocketGroup = ataniq-desk\nSocketMode=\n\n[Install]\nWantedBy=sockets.target\nSocketMode=0600\n"

// deskKitSha is the SHA-256 of a text, in hex.
func deskKitSha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// deskKitFill makes the tree the listing tests read: accounts (with a comment
// and a home folder that must not be printed, but a desk account's), a shadow
// file with fake hashes, groups, the instance file, the desk map and
// desk.conf, the desk folder with a socket, a home with a dotfile, a deep file
// and a link, the state folders, key files, and the socket unit with its
// links, drop-in folder and a copy in a folder systemd reads first.
func deskKitFill(tr *deskKitTree) {
	deskKitFileAt(tr, "etc/passwd", "root:x:0:0:Private Person,,,:/home/someone/root:/bin/bash\n"+
		"agent:x:1000:1000:Private Person,,,:/home/someone:/bin/bash\n"+
		"ataniqd:x:989:989::/var/lib/ataniqd:/usr/bin/nologin\n"+
		"ataniq-desk-owner:x:986:986:Private Person,,,:/var/empty/ataniq-desk:/usr/lib/ataniq/ataniq-desk\n"+
		"ataniq-desk-spare:x:982:982:Private Person,,,:/var/empty/ataniq-desk:/bin/bash\n", 0o644)
	deskKitFileAt(tr, "etc/shadow", "root:"+deskKitFakeHash+"x:19000:0:99999:7:::\n"+
		"agent:"+deskKitFakeHash+":19000::::::\n"+
		"ataniq-desk-owner:*:19000::::::\n"+
		"ataniq-desk-spare:"+deskKitLockedHash+":19000::::::\n", 0o600)
	deskKitFileAt(tr, "etc/group", "root:x:0:\nagent:x:1000:\nataniqd:x:989:\nataniq-desk-owner:x:986:\nataniq-desk:x:983:ataniq-desk-owner,ataniq-desk-spare\n", 0o644)
	deskKitFileAt(tr, "etc/ataniq/launcher/instances/"+deskKitInst+".conf", "authority "+deskKitInst+strings.Repeat("0", 48)+"\n", 0o644)
	deskKitFileAt(tr, "etc/ataniq/desks", "# A private comment\n986 ataniq-desk-owner desk:owner owner\n\n", 0o640)
	deskKitFileAt(tr, "etc/ataniq/desk.conf", "# A private comment\n  socket = /run/ataniq/"+deskKitInst+"/desk/desk.sock  \n\nuid=989\n", 0o644)
	deskKitDirAt(tr, "run/ataniq/"+deskKitInst+"/desk", 0o750)
	deskKitSockAt(tr, "run/ataniq/"+deskKitInst+"/desk/desk.sock", 0o660)
	deskKitDirAt(tr, "var/lib/ataniq-desk/ataniq-desk-owner", 0o700)
	deskKitFileAt(tr, "etc/ssh/authorized_keys/ataniq-desk-owner", "# a comment\n"+
		"verify-required,restrict,pty,command=\"/usr/lib/ataniq/ataniq-desk\" sk-ssh-ed25519@openssh.com "+deskKitBlobOne+" PRIVATE-KEY-COMMENT-1\n"+
		"sk-ssh-ed25519@openssh.com "+deskKitBlobTwo+"\n"+
		"verify-required,command=\"a b\" sk-ssh-ed25519@openssh.com "+deskKitBlobTwo+" desk-key-3\n"+
		"bad line\n", 0o644)
	deskKitFileAt(tr, "etc/ssh/sshd_config", "# top\nPort 22\n  match   user   other\n", 0o644)
	deskKitFileAt(tr, "etc/ssh/sshd_config.d/40-ataniq-desk.conf", "Match\tUser ataniq-desk-owner\n    ForceCommand /x\n", 0o644)
	deskKitFileAt(tr, "etc/ssh/sshd_config.d/notes.txt", "Match User nobody\n", 0o644)
	deskKitFileAt(tr, "sshd-effective/ataniq-desk-owner", "port 22\nhostkey /etc/ssh/ssh_host_ed25519_key\nlistenaddress 0.0.0.0:22\nciphers chacha20-poly1305@openssh.com\n"+
		"forcecommand /usr/lib/ataniq/ataniq-desk\nauthenticationmethods publickey\nacceptenv LANG LC_*\nacceptenv TERM\nusepam yes\npermittunnel false\nmaxsessions\n", 0o644)
	deskKitFileAt(tr, "etc/ssh/authorized_keys/ataniq-desk-spare", "", 0o644)
	deskKitFileAt(tr, "var/empty/ataniq-desk/.bashrc", "x", 0o664)
	deskKitFileAt(tr, "var/empty/ataniq-desk/sub/deep/er/file", "x", 0o644)
	deskKitLinkAt(tr, "/etc/passwd", "var/empty/ataniq-desk/.profile")
	deskKitFileAt(tr, "etc/systemd/system/ataniqd-desk.socket", deskKitUnitText, 0o644)
	deskKitLinkAt(tr, "/etc/systemd/system/ataniqd-desk.socket", "etc/systemd/system/sockets.target.wants/ataniqd-desk.socket")
	deskKitDirAt(tr, "etc/systemd/system/ataniqd-desk.socket.d", 0o755)
	deskKitFileAt(tr, "run/systemd/system.control/ataniqd-desk.socket", "[Socket]\n", 0o644)
	deskKitFileAt(tr, "etc/systemd/system/other.socket", "[Socket]\n", 0o644)
	deskKitFileAt(tr, "etc/systemd/logind.conf", "# c\n[Login]\nKillUserProcesses=no\n[Other]\nKillUserProcesses=yes\n", 0o644)
	deskKitFileAt(tr, "etc/systemd/logind.conf.d/40-ataniq-desk.conf", "[Login]\nKillUserProcesses = yes\nKillOnlyUsers=ataniq-desk-owner someone-else  agent\nRemoveIPC=yes\nOtherKey=x\n", 0o644)
	deskKitFileAt(tr, "run/systemd/logind.conf.d/40-ataniq-desk.conf", "[Login]\nKillExcludeUsers=ataniq-desk-owner\n", 0o644)
	deskKitFileAt(tr, "usr/lib/systemd/logind.conf.d/10-x.conf", "[Login]\nKillExcludeUsers=\nKillOnlyUsers=ataniqd\n", 0o644)
	deskKitFileAt(tr, "var/lib/systemd/linger/ataniq-desk-owner", "", 0o644)
	deskKitFileAt(tr, "var/lib/systemd/linger/agent", "", 0o644)
	deskKitFileAt(tr, "etc/cron.deny", "ataniq-desk-owner\nprivate-user\n", 0o644)
	deskKitFileAt(tr, "etc/at.deny", "  ataniq-desk-spare\n", 0o644)
	deskKitFileAt(tr, "etc/at.allow", "ataniq-desk-owner-x\nprivate-user\n", 0o644)
	deskKitLinkAt(tr, "/dev/null", "etc/systemd/system/user@986.service")
	deskKitFileAt(tr, "etc/systemd/system/user@982.service", "[Unit]\n", 0o644)
	deskKitFileAt(tr, "etc/sysctl.d/40-ataniq-yama.conf", "# x\nkernel.yama.ptrace_scope = 2\n", 0o644)
	deskKitFileAt(tr, "usr/lib/sysctl.d/40-ataniq-yama.conf", "kernel.yama.ptrace_scope=0\n", 0o644)
	deskKitFileAt(tr, "usr/lib/sysctl.d/10-x.conf", "-kernel/yama/ptrace_scope=1\nvm.swappiness=1\n", 0o644)
	deskKitFileAt(tr, "etc/sysctl.conf", "kernel.yama.ptrace_scope = 3\n", 0o644)
	deskKitFileAt(tr, "proc/sys/kernel/yama/ptrace_scope", "2\n", 0o644)
}

// deskKitListing runs --tree on the tree and returns its text and lines.
func deskKitListing(t *testing.T, tr *deskKitTree) (string, []string) {
	t.Helper()
	deskKitUnprivileged(t)
	out, code := deskKitRun(t, "--self-test", "--tree", tr.root)
	if code != 0 {
		t.Fatalf("--tree: exit %d\n%s", code, out)
	}
	return out, strings.Split(strings.TrimSuffix(out, "\n"), "\n")
}

// deskKitWant fails the test for each wanted line the listing lacks.
func deskKitWant(t *testing.T, lines []string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !slices.Contains(lines, w) {
			t.Errorf("the listing lacks the line %q", w)
		}
	}
}

// The tree listing is the listing --check would make if the tree were /: its
// stat records agree with os.Lstat and a link is not followed, every ancestor
// of a listed path is listed, and the other records say what the tree holds,
// leaving out what is private (a comment of the desk map or of desk.conf, the
// comment of an account, a home that is not a desk account's).
func deskKitTreeListing(t *testing.T) {
	tr := deskKitNewTree(t)
	deskKitFill(tr)
	out, lines := deskKitListing(t, tr)
	paths := map[string]bool{}
	for _, l := range lines {
		f := strings.SplitN(l, " ", 6)
		if f[0] != "stat" {
			continue
		}
		path, target, hasTarget := strings.Cut(f[5], " -> ")
		// The listing writes an at sign as a plus sign.
		if strings.HasPrefix(path, "/etc/systemd/system/user+") {
			path = strings.Replace(path, "user+", "user@", 1)
			if strings.Contains(l, "user@") {
				t.Errorf("the listing holds an at sign: %s", l)
			}
		}
		f[5] = path
		paths[f[5]] = true
		if hasTarget != (f[1] == "l" && strings.HasPrefix(f[5], "/etc/systemd/system/user@")) || (hasTarget && target != "/dev/null") {
			t.Errorf("%s: listed with the target %q", f[5], target)
		}
		if f[1] == "missing" {
			if _, err := os.Lstat(deskKitPath(tr, f[5])); err == nil {
				t.Errorf("%s: listed as missing, and it is there", f[5])
			}
			continue
		}
		info, err := os.Lstat(deskKitPath(tr, f[5]))
		if err != nil {
			t.Errorf("%s: %v", f[5], err)
			continue
		}
		sys := info.Sys().(*syscall.Stat_t)
		kind := "o"
		switch m := info.Mode(); {
		case m.IsDir():
			kind = "d"
		case m&os.ModeSymlink != 0:
			kind = "l"
		case m&os.ModeSocket != 0:
			kind = "s"
		case m.IsRegular():
			kind = "f"
		}
		want := fmt.Sprintf("%s %d %d %s", kind, sys.Uid, sys.Gid, deskKitModeOctal(info.Mode()))
		if got := strings.Join(f[1:5], " "); got != want {
			t.Errorf("%s: listed %q, Lstat says %q", f[5], got, want)
		}
	}
	for p := range paths {
		for d := filepath.Dir(p); d != "/"; d = filepath.Dir(d) {
			if !paths[d] {
				t.Errorf("%s is listed, but not its folder %s", p, d)
			}
		}
	}
	for _, p := range []string{
		"/", "/etc/ataniq/desks", "/etc/ataniq/desk.conf", "/etc/systemd/system/ataniqd-desk.socket",
		"/run/ataniq/" + deskKitInst + "/desk", "/run/ataniq/" + deskKitInst + "/desk/desk.sock",
		"/var/lib/ataniq-desk", "/var/lib/ataniq-desk/ataniq-desk-owner", "/var/lib/ataniq-desk/ataniq-desk-spare",
		"/etc/ssh/authorized_keys/ataniq-desk-owner", "/etc/ssh/authorized_keys/ataniq-desk-spare",
		"/var/empty/ataniq-desk", "/var/empty/ataniq-desk/.bashrc", "/var/empty/ataniq-desk/.profile",
		"/var/empty/ataniq-desk/sub/deep/er/file",
	} {
		if !paths[p] {
			t.Errorf("no stat record for %s", p)
		}
	}
	if !strings.Contains(out, "stat l ") || !strings.Contains(out, " /var/empty/ataniq-desk/.profile\n") {
		t.Errorf("the link in the home is not listed as a link")
	}
	deskKitWant(t, lines,
		"instance "+deskKitInst,
		"passwd root:0:0:/bin/bash",
		"passwd ataniq-desk-owner:986:986:/usr/lib/ataniq/ataniq-desk",
		"passwd ataniq-desk-spare:982:982:/bin/bash",
		"deskhome ataniq-desk-owner /var/empty/ataniq-desk",
		"deskhome ataniq-desk-spare /var/empty/ataniq-desk",
		"pwclass ataniq-desk-owner star", "pwclass ataniq-desk-spare hash",
		"group ataniq-desk:983:ataniq-desk-owner,ataniq-desk-spare",
		"deskmapsize 60", "deskmapeof lf", "deskmapbad 0",
		"deskmap 1 #", "deskmap 2 986 ataniq-desk-owner desk:owner owner", "deskmap 3 ",
		"deskconfsize 86", "deskconfbad 0",
		"deskconf 1 #", "deskconf 2   socket = /run/ataniq/"+deskKitInst+"/desk/desk.sock  ", "deskconf 3", "deskconf 4 uid=989",
		"sockunit ListenStream /run/ataniq/"+deskKitInst+"/desk/desk.sock", "sockunit SocketUser root", "sockunit SocketGroup ataniq-desk", "sockunit SocketMode -",
		"unit f /etc/systemd/system/ataniqd-desk.socket",
		"unit d /etc/systemd/system/ataniqd-desk.socket.d",
		"unit l /etc/systemd/system/sockets.target.wants/ataniqd-desk.socket -> /etc/systemd/system/ataniqd-desk.socket",
		"unit f /run/systemd/system.control/ataniqd-desk.socket",
		"sshdmatch /etc/ssh/sshd_config 3 match user other",
		"sshdmatch /etc/ssh/sshd_config.d/40-ataniq-desk.conf 1 Match User ataniq-desk-owner",
		"sshd ataniq-desk-owner forcecommand /usr/lib/ataniq/ataniq-desk", "sshd ataniq-desk-owner authenticationmethods publickey",
		"sshd ataniq-desk-owner acceptenv LANG LC_*", "sshd ataniq-desk-owner acceptenv TERM", "sshd ataniq-desk-owner usepam yes",
		"sshd ataniq-desk-owner permittunnel false", "sshd ataniq-desk-owner maxsessions -", "sshd ataniq-desk-spare unavailable",
		"keyline ataniq-desk-owner 2 verify-required,restrict,pty,command=\"/usr/lib/ataniq/ataniq-desk\" sk-ssh-ed25519+openssh.com "+deskKitSha(deskKitBlobOne),
		"keyline ataniq-desk-owner 3 - sk-ssh-ed25519+openssh.com "+deskKitSha(deskKitBlobTwo),
		"keyline ataniq-desk-owner 4 verify-required,command=\"a?b\" sk-ssh-ed25519+openssh.com "+deskKitSha(deskKitBlobTwo),
		"keybad ataniq-desk-owner 5",
		"logind 1 /etc/systemd/logind.conf KillUserProcesses no",
		"logind 2 /usr/lib/systemd/logind.conf.d/10-x.conf KillExcludeUsers (empty)",
		"logind 3 /usr/lib/systemd/logind.conf.d/10-x.conf KillOnlyUsers ataniqd",
		"logind 4 /etc/systemd/logind.conf.d/40-ataniq-desk.conf KillUserProcesses yes",
		"logind 5 /etc/systemd/logind.conf.d/40-ataniq-desk.conf KillOnlyUsers ataniq-desk-owner - -",
		"logind 6 /etc/systemd/logind.conf.d/40-ataniq-desk.conf RemoveIPC yes",
		"linger ataniq-desk-owner",
		"crondeny ataniq-desk-owner yes", "crondeny ataniq-desk-spare no", "cronallow ataniq-desk-owner nofile",
		"atdeny ataniq-desk-owner no", "atdeny ataniq-desk-spare yes", "atallow ataniq-desk-owner no", "atallow ataniq-desk-spare no",
		"yama 2",
		"sysctl 1 /usr/lib/sysctl.d/10-x.conf 1", "sysctl 2 /etc/sysctl.d/40-ataniq-yama.conf 2", "sysctl 3 /etc/sysctl.conf 3",
	)
	for _, l := range lines {
		if strings.HasPrefix(l, "deskhome ") && !strings.Contains(l, "ataniq-desk-") {
			t.Errorf("a home that is not a desk account's: %s", l)
		}
		if strings.Contains(l, "other.socket") {
			t.Errorf("a unit that is not the desk socket's: %s", l)
		}
	}
	for _, bad := range []string{"A private comment", "sockunit SocketMode 0600", "WantedBy", "Match User nobody", "ForceCommand /x", "hostkey", "listenaddress", "ciphers", "chacha20", "port 22", "PRIVATE-KEY-COMMENT-1", "desk-key-3", deskKitBlobOne, deskKitBlobTwo, "someone-else", "private-user", "OtherKey", "vm.swappiness"} {
		if strings.Contains(out, bad) {
			t.Errorf("the listing holds %q", bad)
		}
	}
}

// The password field of an account, and the comment and the home of an account
// that is not a desk account, never reach the output.
func deskKitTreeNeverPrintsSecrets(t *testing.T) {
	tr := deskKitNewTree(t)
	deskKitFill(tr)
	out, lines := deskKitListing(t, tr)
	for _, bad := range []string{deskKitFakeHash, deskKitLockedHash, "fakesalt", "FAKEHASH", "lockedsalt", "FAKELOCKED", "$6$", "19000", "99999", "Private Person", "/home/someone", "/var/lib/ataniqd", "A private comment", "PRIVATE-KEY-COMMENT-1", "desk-key-3", deskKitBlobOne, deskKitBlobTwo, "hostkey", "ssh_host_ed25519_key", "listenaddress", "chacha20", "Match User nobody", "someone-else", "private-user", "KillUserProcesses=yes", "OtherKey", "vm.swappiness", "ataniq-desk-owner-x"} {
		if strings.Contains(out, bad) {
			t.Errorf("the listing holds %q:\n%s", bad, out)
		}
	}
	// An unreadable shadow file is the class unreadable, never a class guessed.
	if err := os.Remove(deskKitPath(tr, "etc/shadow")); err != nil {
		t.Fatal(err)
	}
	_, lines = deskKitListing(t, tr)
	deskKitWant(t, lines, "pwclass ataniq-desk-owner unreadable", "pwclass ataniq-desk-spare unreadable")
}

// The home of an account that is not a desk account, and what is below it, never
// reach the listing: not when a line of the desk map names the account, not when
// the listing could not write the home (which is no badname either), and not for
// an account whose name is the desk prefix alone, which is listed only when the
// map names it. The wrong map line is still reported.
func deskKitMapNamedHomeIsNotPrinted(t *testing.T) {
	const bare = "ataniq-desk-"
	mismatch := func(line int, account, why string) string {
		return fmt.Sprintf("finding: DesksMapAccountMismatch: line %d of the desk map names the account %s, which %s", line, account, why)
	}
	for _, c := range []struct {
		name, home string
		bareMapped bool
	}{
		{"a home of plain characters", "/home/someone", false},
		{"a home with an at sign", "/home/some@one", false},
		{"the map names the bare prefix too", "/home/someone", true},
	} {
		tr := deskKitNewTree(t)
		deskKitFill(tr)
		passwd, err := os.ReadFile(deskKitPath(tr, "etc/passwd"))
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Replace(string(passwd), ":/home/someone:", ":"+c.home+":", 1) + bare + ":x:981:981::/home/bare:/bin/bash\n"
		if !strings.Contains(text, "\nagent:x:1000:1000:Private Person,,,:"+c.home+":") {
			t.Fatalf("%s: the account agent has no home %s:\n%s", c.name, c.home, text)
		}
		deskKitFileAt(tr, "etc/passwd", text, 0o644)
		desks := "986 ataniq-desk-owner desk:owner owner\n1000 agent desk:agent owner\n"
		if c.bareMapped {
			desks += "981 " + bare + " desk:bare owner\n"
		}
		deskKitFileAt(tr, "etc/ataniq/desks", desks, 0o640)
		deskKitFileAt(tr, c.home[1:]+"/private-file", "x", 0o644)
		deskKitFileAt(tr, "home/bare/private-file", "x", 0o644)
		out, lines := deskKitListing(t, tr)
		for _, bad := range []string{"/home", "private-file", "deskhome agent", "deskhome " + bare + " ", "badname"} {
			if strings.Contains(out, bad) {
				t.Errorf("%s: the listing holds %q:\n%s", c.name, bad, out)
			}
		}
		deskKitWant(t, lines, "pwclass agent hash", "deskhome ataniq-desk-owner /var/empty/ataniq-desk", "deskhome ataniq-desk-spare /var/empty/ataniq-desk")
		if got := slices.Contains(lines, "pwclass "+bare+" missing"); got != c.bareMapped {
			t.Errorf("%s: the bare prefix is listed: %v, want %v", c.name, got, c.bareMapped)
		}
		report, _ := deskKitJudge(t, out)
		findings := deskKitLines(report, "finding: DesksMapAccountMismatch: ")
		if want := mismatch(2, "agent", "does not start with "+bare); !slices.Contains(findings, want) {
			t.Errorf("%s: the report lacks %q: %q", c.name, want, findings)
		}
	}
	// In the clean listing a map line for the bare prefix is a mismatch, and the
	// only one.
	out, code := deskKitJudged(t, nil, []string{"passwd " + bare + ":981:981:/bin/bash", "deskmap 3 981 " + bare + " desk:bare owner"})
	want := []string{mismatch(3, bare, "is the desk prefix with no name after it")}
	if got := deskKitLines(out, "finding: DesksMapAccountMismatch: "); code != 1 || !slices.Equal(got, want) {
		t.Errorf("the bare prefix in the map: exit %d, mismatches %q, want %q\n%s", code, got, want, out)
	}
}

// --tree refuses the filesystem root, by any spelling, and a name that is not
// a folder; it reads nothing of / for them.
func deskKitTreeRefusesFilesystemRoot(t *testing.T) {
	deskKitUnprivileged(t)
	toRoot := filepath.Join(t.TempDir(), "to-root")
	if err := os.Symlink("/", toRoot); err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{"/", "//", "/.", "/tmp/..", toRoot, toRoot + "/"} {
		out, code := deskKitRun(t, "--self-test", "--tree", arg)
		if code != 2 || !strings.Contains(out, "--tree must not be the filesystem root") || strings.Contains(out, "passwd ") {
			t.Errorf("--tree %s: exit %d\n%s", arg, code, out)
		}
	}
	for _, arg := range []string{filepath.Join(t.TempDir(), "missing"), os.Args[0]} {
		out, code := deskKitRun(t, "--self-test", "--tree", arg)
		if code != 2 || !strings.Contains(out, "--tree must name a folder") {
			t.Errorf("--tree %s: exit %d\n%s", arg, code, out)
		}
	}
	out, code := deskKitRun(t, "--self-test", "--fixtures", "/")
	if code != 2 || !strings.Contains(out, "--fixtures must not be the filesystem root") {
		t.Errorf("--fixtures /: exit %d\n%s", code, out)
	}
}

// --- the named checks of the files ------------------------------------------

// deskKitCleanHost returns the clean listing.
func deskKitCleanHost(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), deskKitDir, "self-test", "clean", "host.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// deskKitJudge writes a listing as the host.txt of a case folder of the test's
// own and runs the self-test on it.
func deskKitJudge(t *testing.T, listing string) (string, int) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "host.txt"), []byte(listing), 0o644); err != nil {
		t.Fatal(err)
	}
	return deskKitRun(t, "--self-test", "--fixtures", dir)
}

// deskKitSplice returns the listing without the lines whose first word is one
// of drop, and with the lines add after them.
func deskKitSplice(listing string, drop []string, add []string) string {
	var out []string
	for _, l := range strings.Split(strings.TrimSuffix(listing, "\n"), "\n") {
		if w, _, _ := strings.Cut(l, " "); !slices.Contains(drop, w) {
			out = append(out, l)
		}
	}
	return strings.Join(append(out, add...), "\n") + "\n"
}

// deskKitCaseKinds checks that the cases run with the exit status and trip
// exactly the kind.
func deskKitCaseKinds(t *testing.T, kind string, cases ...string) {
	t.Helper()
	deskKitUnprivileged(t)
	for _, c := range cases {
		out, code := deskKitCaseRun(t, c)
		if code != 1 || !slices.Equal(deskKitKinds(out), []string{kind}) {
			t.Errorf("%s: exit %d, kinds %v, want 1 and only %s\n%s", c, code, deskKitKinds(out), kind, out)
		}
	}
}

// The desk map is root:ataniqd 0640: the clean listing says so and passes, and
// a map of root:root 0640 is refused as a mode, nothing else.
func deskKitDesksMapIs0640RootDaemonGroup(t *testing.T) {
	deskKitUnprivileged(t)
	clean := deskKitCleanHost(t)
	for _, want := range []string{"\nstat f 0 989 640 /etc/ataniq/desks\n", "\ngroup ataniqd:989:\n"} {
		if !strings.Contains(clean, want) {
			t.Errorf("the clean listing lacks %q", want)
		}
	}
	if out, code := deskKitCaseRun(t, "clean"); code != 0 {
		t.Errorf("the clean case: exit %d\n%s", code, out)
	}
	deskKitCaseKinds(t, "DesksMapMode", "desks-map-root-group")
}

// A desk map that others can read is refused as that, whatever else it is: the
// layout's mode, and not N4's older root:root 0644.
func deskKitDesksMapWorldReadableRefused(t *testing.T) {
	deskKitCaseKinds(t, "DesksMapWorldReadable", "desks-map-world-readable", "desks-map-n4-mode")
}

// desk.conf is root:root 0644, which the desk binary, running as the desk
// account, can read: the clean listing says so and passes, and a group-only
// mode or a group-writable one is refused as a mode of that file.
func deskKitDeskConfIs0644(t *testing.T) {
	deskKitUnprivileged(t)
	if !strings.Contains(deskKitCleanHost(t), "\nstat f 0 0 644 /etc/ataniq/desk.conf\n") {
		t.Error("the clean listing does not say desk.conf is root:root 0644")
	}
	if out, code := deskKitCaseRun(t, "clean"); code != 0 {
		t.Errorf("the clean case: exit %d\n%s", code, out)
	}
	deskKitCaseKinds(t, "DeskConfMode", "desk-conf-mode", "desk-conf-writable")
}

// A desk.conf that names a socket under a dev launch run folder is refused as
// dev residue, for the socket of the case and for each dev run folder of the
// layout of the dev build.
func deskKitDevSocketRefused(t *testing.T) {
	deskKitUnprivileged(t)
	deskKitCaseKinds(t, "DeskConfDevSocket", "desk-conf-dev-socket")
	dev := deskKitLayoutFields(t, "internal/hostlayout/layout_devlaunch.go", "dev")
	clean := deskKitCleanHost(t)
	const line = "deskconf 2 socket=/run/ataniq/" + deskKitInst + "/desk/desk.sock"
	if !strings.Contains(clean, "\n"+line+"\n") {
		t.Fatalf("the clean listing lacks %q", line)
	}
	for _, f := range []string{"InstanceRun", "HomeGate", "LauncherRun", "LauncherSock"} {
		if dev[f] == "" {
			t.Fatalf("the dev layout has no %s", f)
		}
		host := strings.Replace(clean, line, "deskconf 2 socket="+dev[f]+"/"+deskKitInst+"/desk/desk.sock", 1)
		out, code := deskKitJudge(t, host)
		if code != 1 || !slices.Equal(deskKitKinds(out), []string{"DeskConfDevSocket"}) {
			t.Errorf("%s: exit %d, kinds %v\n%s", f, code, deskKitKinds(out), out)
		}
	}
}

// A desk.conf whose recordings line names the recordings folder of the dev
// layout, or a folder below it, is refused as dev residue, once, beside a finding
// on the socket, and the finding does not hold the line's value. The folder of
// the release layout passes, and so does a sibling of the dev folder whose name
// only starts the same.
func deskKitDevRecordingsRefused(t *testing.T) {
	deskKitUnprivileged(t)
	deskKitCaseKinds(t, "DeskConfDevSocket", "desk-conf-dev-recordings")
	dev := deskKitLayoutFields(t, "internal/hostlayout/layout_devlaunch.go", "dev")["RecordingsDir"]
	prod := deskKitLayoutFields(t, "internal/hostlayout/production.go", "production")["RecordingsDir"]
	if dev == "" || prod == "" {
		t.Fatalf("a layout has no RecordingsDir: dev %q, production %q", dev, prod)
	}
	sock := "/run/ataniq/" + deskKitInst + "/desk/desk.sock"
	const devSock = "/run/ataniq-devlaunch-instance/x/desk/desk.sock"
	residue := "finding: DeskConfDevSocket: desk.conf names a recordings folder that is " + dev + " or lies below it, which is a dev launch folder: remove what the dev launch left"
	for _, c := range []struct {
		name, sock, recordings string
		want                   []string
	}{
		{"the dev folder", sock, dev, []string{residue}},
		{"a folder below the dev folder", sock, dev + "/below-it", []string{residue}},
		{"the folder of the release layout", sock, prod, nil},
		{"a sibling whose name starts the same", sock, dev + "-old", nil},
		{"with a dev socket", devSock, dev, []string{
			"finding: DeskConfDevSocket: desk.conf names the socket " + devSock + ", under /run/ataniq-devlaunch-, which is a dev launch folder: remove what the dev launch left", residue}},
		{"with the socket of another instance", "/run/ataniq/x/desk/desk.sock", dev, []string{
			"finding: DeskConfTarget: desk.conf names the socket /run/ataniq/x/desk/desk.sock, not " + sock, residue}},
	} {
		drop := []string{"deskconf", "deskconfsize", "deskconfbad"}
		records := deskKitTreeRecords(t, "etc/ataniq/desk.conf", "socket="+c.sock+"\nuid=989\nrecordings="+c.recordings+"\n", drop...)
		out, code := deskKitJudged(t, drop, records)
		wantCode := 0
		if len(c.want) > 0 {
			wantCode = 1
		}
		if got := deskKitLines(out, "finding: ", "stop: "); code != wantCode || !slices.Equal(got, c.want) {
			t.Errorf("%s: exit %d, findings and stops %q, want %d and %q", c.name, code, got, wantCode, c.want)
		}
	}
}

// An absent desk socket is a note, not a finding: it appears when the socket
// unit first listens.
func deskKitAbsentSocketIsANote(t *testing.T) {
	deskKitUnprivileged(t)
	dir := t.TempDir()
	patch := "- stat s 0 983 660 /run/ataniq/" + deskKitInst + "/desk/desk.sock\n+ stat missing - - - /run/ataniq/" + deskKitInst + "/desk/desk.sock\n"
	if err := os.WriteFile(filepath.Join(dir, "patch.txt"), []byte(patch), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code := deskKitRun(t, "--self-test", "--fixtures", dir)
	if code != 0 || !strings.Contains(out, "\nnote: /run/ataniq/"+deskKitInst+"/desk/desk.sock is not there yet: it appears when the socket unit first listens\n") || len(deskKitKinds(out)) != 0 {
		t.Errorf("exit %d\n%s", code, out)
	}
}

// deskKitTreeRecords returns the lines of the tree's listing whose first word
// is one of words, for a tree that holds only the file rel with the data.
func deskKitTreeRecords(t *testing.T, rel, data string, words ...string) []string {
	t.Helper()
	tr := deskKitNewTree(t)
	deskKitFileAt(tr, rel, data, 0o640)
	_, lines := deskKitListing(t, tr)
	var out []string
	for _, l := range lines {
		if w, _, _ := strings.Cut(l, " "); slices.Contains(words, w) {
			out = append(out, l)
		}
	}
	return out
}

// deskKitMapEntries returns n valid, distinct desk map lines.
func deskKitMapEntries(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "%d ataniq-desk-n%d desk:n%d owner\n", 2000+i, i, i)
	}
	return b.String()
}

// The listing of a desk map file is judged as the daemon's ParseDeskMap judges
// the file: the corpus is written from its rules and the cases of its test, and
// each file is made into a listing by the collector (--tree) and then judged;
// the kit says DesksMapGrammar exactly when the daemon would refuse the file.
func deskKitDeskMapGrammarMatchesDaemon(t *testing.T) {
	deskKitUnprivileged(t)
	const ok = "986 ataniq-desk-owner desk:owner owner\n"
	corpus := []struct {
		name   string
		text   string
		refuse bool
	}{
		{"one entry", ok, false},
		{"comments and blank lines", "# a comment\n\n" + ok + "# another\n", false},
		{"account of one byte", "1 a desk:o owner\n", false},
		{"account of 32 bytes", "1 a" + strings.Repeat("b", 31) + " desk:o owner\n", false},
		{"inner dash and digits in the name", "1 a desk:my-desk-2 owner\n", false},
		{"uid 4294967294", "4294967294 a desk:o owner\n", false},
		{"uid 1", "1 a desk:o owner\n", false},
		{"leading-zero uid", "0986 ataniq-desk-owner desk:owner owner\n", true},
		{"uid 0", "0 a desk:o owner\n", true},
		{"uid 4294967295", "4294967295 a desk:o owner\n", true},
		{"uid with a sign", "+986 a desk:o owner\n", true},
		{"account of 33 bytes", "1 a" + strings.Repeat("b", 32) + " desk:o owner\n", true},
		{"upper-case account", "1 Account desk:o owner\n", true},
		{"account that starts with a digit", "1 9a desk:o owner\n", true},
		{"upper-case name", "1 a desk:Owner owner\n", true},
		{"name that ends with a dash", "1 a desk:owner- owner\n", true},
		{"name that starts with a dash", "1 a desk:-owner owner\n", true},
		{"name of 33 bytes", "1 a desk:" + strings.Repeat("b", 33) + " owner\n", true},
		{"no desk: prefix", "1 a owner owner\n", true},
		{"two spaces", "986  ataniq-desk-owner desk:owner owner\n", true},
		{"a tab", "986\tataniq-desk-owner desk:owner owner\n", true},
		{"a leading space", " " + ok, true},
		{"a line of one space", ok + " \n", true},
		{"a fifth field", "986 ataniq-desk-owner desk:owner owner extra\n", true},
		{"three fields", "986 ataniq-desk-owner desk:owner\n", true},
		{"role admin", "986 ataniq-desk-owner desk:owner admin\n", true},
		{"no final line feed", strings.TrimSuffix(ok, "\n"), true},
		{"a carriage return", "986 ataniq-desk-owner desk:owner owner\r\n", true},
		{"byte 0x7f", "# a\x7f\n" + ok, true},
		{"a non-ASCII byte in a comment", "# caf\xc3\xa9\n" + ok, true},
		{"a repeated uid", ok + "986 other desk:other owner\n", true},
		{"a repeated account", ok + "987 ataniq-desk-owner desk:other owner\n", true},
		{"a repeated name", ok + "987 other desk:owner owner\n", true},
		{"64 entries", deskKitMapEntries(64), false},
		{"65 entries", deskKitMapEntries(65), true},
		{"an empty file", "", true},
		{"comments only", "# one\n# two\n\n", true},
		{"over 16 KiB", ok + "# " + strings.Repeat("x", 16384) + "\n", true},
		{"16 KiB exactly", ok + "# " + strings.Repeat("x", 16384-len(ok)-3) + "\n", false},
	}
	clean := deskKitCleanHost(t)
	drop := []string{"deskmap", "deskmapsize", "deskmapeof", "deskmapbad"}
	for _, c := range corpus {
		records := deskKitTreeRecords(t, "etc/ataniq/desks", c.text, drop...)
		out, _ := deskKitJudge(t, deskKitSplice(clean, drop, records))
		got := slices.Contains(deskKitKinds(out), "DesksMapGrammar")
		if got != c.refuse {
			t.Errorf("%s: the kit says refuse=%v, the daemon says %v\n%s", c.name, got, c.refuse, out)
		}
	}
}

// The kit's judgement of the text of desk.conf is equal to that of the desk
// binary's parseConf and readConf, or stricter, never weaker. For a file of
// printable ASCII, tab, CR and LF the kit says DeskConfGrammar exactly when the
// broker would refuse the file. The kit refuses every file with another byte,
// which the listing shows as "?": the desk refuses a NUL in a path, but accepts
// such a byte in a comment and trims blanks the kit does not (a vertical tab).
func deskKitDeskConfGrammarMatchesBroker(t *testing.T) {
	deskKitUnprivileged(t)
	sock := "/run/ataniq/" + deskKitInst + "/desk/desk.sock"
	corpus := []struct {
		name   string
		text   string
		refuse bool
	}{
		{"socket and uid", "socket=" + sock + "\nuid=989\n", false},
		{"spaces around the equals sign", "socket = " + sock + "\nuid\t=\t989\n", false},
		{"comments, blank lines and an indented comment", "# a\n\n   # b\nsocket=" + sock + "\nuid=989\n", false},
		{"carriage returns", "socket=" + sock + "\r\nuid=989\r\n", false},
		{"no final line feed", "socket=" + sock + "\nuid=989", false},
		{"uid with a leading zero", "socket=" + sock + "\nuid=0989\n", false},
		{"uid 4294967295", "socket=" + sock + "\nuid=4294967295\n", false},
		{"a path of 107 bytes", "socket=/" + strings.Repeat("a", 106) + "\nuid=989\n", false},
		{"a path with an equals sign", "socket=/run/a=b\nuid=989\n", false},
		{"an unknown key", "socket=" + sock + "\nuid=989\nowner=1\n", true},
		{"a key twice", "socket=" + sock + "\nsocket=" + sock + "\nuid=989\n", true},
		{"uid twice", "socket=" + sock + "\nuid=989\nuid=989\n", true},
		{"a line with no equals sign", "socket=" + sock + "\nuid=989\nsocket\n", true},
		{"uid 0", "socket=" + sock + "\nuid=0\n", true},
		{"uid of zeros", "socket=" + sock + "\nuid=000\n", true},
		{"uid over 32 bits", "socket=" + sock + "\nuid=4294967296\n", true},
		{"uid with a sign", "socket=" + sock + "\nuid=+989\n", true},
		{"uid that is not a number", "socket=" + sock + "\nuid=abc\n", true},
		{"a relative socket", "socket=run/desk.sock\nuid=989\n", true},
		{"a dot-dot element", "socket=/run/../desk.sock\nuid=989\n", true},
		{"a dot element", "socket=/run/./desk.sock\nuid=989\n", true},
		{"an empty element", "socket=/run//desk.sock\nuid=989\n", true},
		{"a trailing slash", "socket=/run/desk/\nuid=989\n", true},
		{"the root alone", "socket=/\nuid=989\n", true},
		{"an empty socket", "socket=\nuid=989\n", true},
		{"a path of 108 bytes", "socket=/" + strings.Repeat("a", 107) + "\nuid=989\n", true},
		{"no uid", "socket=" + sock + "\n", true},
		{"no socket", "uid=989\n", true},
		{"an empty file", "", true},
		{"over 4 KiB", "# " + strings.Repeat("x", 4096) + "\nsocket=" + sock + "\nuid=989\n", true},
		{"a recordings folder", "socket=" + sock + "\nuid=989\nrecordings=/var/lib/ataniq/recordings\n", false},
		{"recordings first", "recordings=/var/lib/rec\nsocket=" + sock + "\nuid=989\n", false},
		{"recordings with spaces around the equals sign", "socket=" + sock + "\nuid=989\nrecordings \t= /var/lib/rec\t\n", false},
		{"a recordings folder of two bytes", "socket=" + sock + "\nuid=989\nrecordings=/a\n", false},
		{"a recordings folder over 107 bytes", "socket=" + sock + "\nuid=989\nrecordings=/" + strings.Repeat("a", 200) + "\n", false},
		{"recordings twice", "socket=" + sock + "\nuid=989\nrecordings=/var/lib/rec\nrecordings=/var/lib/rec\n", true},
		{"a relative recordings folder", "socket=" + sock + "\nuid=989\nrecordings=var/lib/rec\n", true},
		{"recordings with a trailing slash", "socket=" + sock + "\nuid=989\nrecordings=/var/lib/rec/\n", true},
		{"recordings with an empty element", "socket=" + sock + "\nuid=989\nrecordings=/var//rec\n", true},
		{"recordings with a dot element", "socket=" + sock + "\nuid=989\nrecordings=/var/./rec\n", true},
		{"recordings with a dot-dot element", "socket=" + sock + "\nuid=989\nrecordings=/var/../rec\n", true},
		{"recordings the root alone", "socket=" + sock + "\nuid=989\nrecordings=/\n", true},
		{"an empty recordings", "socket=" + sock + "\nuid=989\nrecordings=\n", true},
		{"playback on with recordings", "socket=" + sock + "\nuid=989\nrecordings=/var/lib/rec\nplayback=on\n", false},
		{"playback on before recordings", "playback=on\nsocket=" + sock + "\nuid=989\nrecordings=/var/lib/rec\n", false},
		{"playback with spaces around the equals sign", "socket=" + sock + "\nuid=989\nrecordings=/var/lib/rec\nplayback \t= on\t\n", false},
		{"playback on without recordings", "socket=" + sock + "\nuid=989\nplayback=on\n", true},
		{"playback twice", "socket=" + sock + "\nuid=989\nrecordings=/var/lib/rec\nplayback=on\nplayback=on\n", true},
		{"playback off", "socket=" + sock + "\nuid=989\nrecordings=/var/lib/rec\nplayback=off\n", true},
		{"an empty playback", "socket=" + sock + "\nuid=989\nrecordings=/var/lib/rec\nplayback=\n", true},
		{"playback in capitals", "socket=" + sock + "\nuid=989\nrecordings=/var/lib/rec\nplayback=ON\n", true},
		{"recordings with no socket", "uid=989\nrecordings=/var/lib/rec\n", true},
		{"a carriage return inside a socket", "socket=/run/a\rb\nuid=989\n", false},
		{"a carriage return inside a recordings folder", "socket=" + sock + "\nuid=989\nrecordings=/var/a\rb\n", false},
		{"a carriage return inside a uid", "socket=" + sock + "\nuid=9\r89\n", true},
		{"a carriage return at the end of one line", "socket=" + sock + "\nuid=989\r\n", false},
		{"a tab inside a socket", "socket=/run/a\tb\nuid=989\n", false},
		{"a tab at both ends of a line", "\tsocket=" + sock + "\t\nuid=989\n", false},
		{"a question mark in a socket", "socket=/run/a?b\nuid=989\n", false},
		{"a NUL in a socket", "socket=" + sock + "\x00\nuid=989\n", true},
		{"a NUL in a recordings folder", "socket=" + sock + "\nuid=989\nrecordings=/var/a\x00b\n", true},
		{"a byte that is not UTF-8 after a uid", "socket=" + sock + "\nuid=989\xa0\n", true},
	}
	clean := deskKitCleanHost(t)
	drop := []string{"deskconf", "deskconfsize", "deskconfbad"}
	for _, c := range corpus {
		records := deskKitTreeRecords(t, "etc/ataniq/desk.conf", c.text, drop...)
		out, _ := deskKitJudge(t, deskKitSplice(clean, drop, records))
		got := slices.Contains(deskKitKinds(out), "DeskConfGrammar")
		if got != c.refuse {
			t.Errorf("%s: the kit says refuse=%v, the broker says %v\n%s", c.name, got, c.refuse, out)
		}
	}
	// Files that the desk accepts and only the kit refuses. The finding says why
	// and does not hold the byte.
	for _, c := range []struct{ name, text, char string }{
		{"a no-break space after a uid", "socket=" + sock + "\nuid=989\u00a0\n", "\u00a0"},
		{"a vertical tab before a key", "socket=" + sock + "\n\vuid=989\n", "\v"},
		{"a byte that is not ASCII in a comment", "# caf\u00e9\nsocket=" + sock + "\nuid=989\n", "\u00e9"},
		{"a NUL in a comment", "# a\x00\nsocket=" + sock + "\nuid=989\n", "\x00"},
	} {
		records := deskKitTreeRecords(t, "etc/ataniq/desk.conf", c.text, drop...)
		out, code := deskKitJudge(t, deskKitSplice(clean, drop, records))
		want := "finding: DeskConfGrammar: desk.conf is not acceptable: the file holds a byte that is not printable ASCII, a tab, a carriage return or a line feed"
		if got := deskKitLines(out, "finding: ", "stop: "); code != 1 || !slices.Equal(got, []string{want}) {
			t.Errorf("%s: exit %d, findings and stops %q, want only %q", c.name, code, got, want)
		}
		if listing := strings.Join(records, "\n"); strings.Contains(listing+out, c.char) {
			t.Errorf("%s: the listing or the report holds the byte", c.name)
		}
	}
	// The finding names the reason of a refused recordings or playback line.
	for _, c := range []struct{ name, text, reason string }{
		{"recordings twice", "socket=" + sock + "\nuid=989\nrecordings=/var/lib/rec\nrecordings=/var/lib/rec\n", "recordings is given twice"},
		{"recordings with a dot-dot element", "socket=" + sock + "\nuid=989\nrecordings=/var/../rec\n", "recordings is not a clean absolute path"},
		{"playback twice", "socket=" + sock + "\nuid=989\nrecordings=/var/lib/rec\nplayback=on\nplayback=on\n", "playback is given twice"},
		{"playback off", "socket=" + sock + "\nuid=989\nrecordings=/var/lib/rec\nplayback=off\n", "playback has a value that is not allowed"},
		{"playback on without recordings", "playback=on\nsocket=" + sock + "\nuid=989\n", "playback is given without recordings"},
	} {
		records := deskKitTreeRecords(t, "etc/ataniq/desk.conf", c.text, drop...)
		out, _ := deskKitJudge(t, deskKitSplice(clean, drop, records))
		if want := "\nfinding: DeskConfGrammar: desk.conf is not acceptable: " + c.reason + "\n"; !strings.Contains("\n"+out, want) {
			t.Errorf("%s: the report has no line %q\n%s", c.name, strings.TrimSpace(want), out)
		}
	}
}

// --- sshd and the key lines ---------------------------------------------------

// A desk account with a key file and no key line is a note, not a finding:
// the hardware keys may not have arrived at the first sitting.
func deskKitNoKeyLineIsANote(t *testing.T) {
	deskKitUnprivileged(t)
	clean := deskKitCleanHost(t)
	host := deskKitSplice(clean, []string{"keyline"}, nil)
	out, code := deskKitJudge(t, host)
	if code != 0 || len(deskKitKinds(out)) != 0 || !strings.Contains(out, "\nnote: NoKeyLine: ataniq-desk-owner has a key file and no key line yet") {
		t.Errorf("exit %d\n%s", code, out)
	}
}

// A locked password passes when sshd's effective settings use PAM, and is
// refused when they do not.
func deskKitLockedPasses(t *testing.T) {
	deskKitUnprivileged(t)
	clean := deskKitCleanHost(t)
	host := strings.Replace(clean, "pwclass ataniq-desk-owner star\n", "pwclass ataniq-desk-owner bang\n", 1)
	if out, code := deskKitJudge(t, host); code != 0 || len(deskKitKinds(out)) != 0 {
		t.Errorf("a locked password with usepam yes: exit %d\n%s", code, out)
	}
	for _, usepam := range []string{"no", "-"} {
		host := strings.Replace(host, "sshd ataniq-desk-owner usepam yes\n", "sshd ataniq-desk-owner usepam "+usepam+"\n", 1)
		if out, code := deskKitJudge(t, host); code != 1 || !slices.Equal(deskKitKinds(out), []string{"LockedWithoutPam"}) {
			t.Errorf("a locked password with usepam %s: exit %d\n%s", usepam, code, out)
		}
	}
}

// The security-key type that sshd accepts is the one the key lines must have:
// ecdsa-sk when sshd says so, and ed25519-sk when sshd's settings are wrong.
func deskKitKeyTypeFollowsSshd(t *testing.T) {
	deskKitUnprivileged(t)
	clean := deskKitCleanHost(t)
	ecdsa := strings.NewReplacer(
		"pubkeyacceptedalgorithms sk-ssh-ed25519+openssh.com", "pubkeyacceptedalgorithms sk-ecdsa-sha2-nistp256+openssh.com",
		"sk-ssh-ed25519+openssh.com a", "sk-ecdsa-sha2-nistp256+openssh.com a", "sk-ssh-ed25519+openssh.com b", "sk-ecdsa-sha2-nistp256+openssh.com b",
	).Replace(clean)
	if out, code := deskKitJudge(t, ecdsa); code != 0 || len(deskKitKinds(out)) != 0 {
		t.Errorf("ecdsa-sk in both places: exit %d\n%s", code, out)
	}
	mixed := strings.Replace(ecdsa, "keyline ataniq-desk-owner 2 verify-required,restrict,pty,command=\"/usr/lib/ataniq/ataniq-desk\" sk-ecdsa-sha2-nistp256+openssh.com", "keyline ataniq-desk-owner 2 verify-required,restrict,pty,command=\"/usr/lib/ataniq/ataniq-desk\" sk-ssh-ed25519+openssh.com", 1)
	if out, code := deskKitJudge(t, mixed); code != 1 || !slices.Equal(deskKitKinds(out), []string{"KeyType"}) {
		t.Errorf("ed25519-sk key under ecdsa-sk sshd: exit %d\n%s", code, out)
	}
}

// The key lines are options, a type and a key, as sshd reads them: the
// collector (--tree) lists the options as written, a blank inside a quoted
// value shown as ?, and never the comment or the key; and a line it cannot
// split is keybad, and a stop.
func deskKitKeyLinesAreParsedAsSshdDoes(t *testing.T) {
	deskKitUnprivileged(t)
	const cmd = `command="/usr/lib/ataniq/ataniq-desk"`
	for _, tc := range []struct {
		name, line string
		want       string // the keyline record minus the account and the line number, or "bad"
	}{
		{"options, type, key, comment", "verify-required,restrict,pty," + cmd + " sk-ssh-ed25519@openssh.com " + deskKitBlobOne + " c o m", "verify-required,restrict,pty," + cmd + " sk-ssh-ed25519@openssh.com " + deskKitSha(deskKitBlobOne)},
		{"no options", "sk-ssh-ed25519@openssh.com " + deskKitBlobOne, "- sk-ssh-ed25519@openssh.com " + deskKitSha(deskKitBlobOne)},
		{"an indented line", "   sk-ssh-ed25519@openssh.com " + deskKitBlobOne, "- sk-ssh-ed25519@openssh.com " + deskKitSha(deskKitBlobOne)},
		{"tabs between the fields", "pty\tsk-ssh-ed25519@openssh.com\t" + deskKitBlobOne, "pty sk-ssh-ed25519@openssh.com " + deskKitSha(deskKitBlobOne)},
		{"a comma and a blank in a quoted value", `from="a, b",pty ssh-ed25519 ` + deskKitBlobOne, `from="a,?b",pty ssh-ed25519 ` + deskKitSha(deskKitBlobOne)},
		{"an escaped quote in a quoted value", `command="a \" b" ssh-ed25519 ` + deskKitBlobOne, `command="a?\"?b" ssh-ed25519 ` + deskKitSha(deskKitBlobOne)},
		{"an at sign in the options", `from="u@x",pty ssh-ed25519 ` + deskKitBlobOne, `from="u+x",pty ssh-ed25519 ` + deskKitSha(deskKitBlobOne)},
		{"an unterminated quote", `command="a ssh-ed25519 ` + deskKitBlobOne, "bad"},
		{"no key", "sk-ssh-ed25519@openssh.com", "bad"},
		{"a key that is not base64", "ssh-ed25519 not*base64", "bad"},
		{"options and nothing else", "pty", "bad"},
	} {
		tr := deskKitNewTree(t)
		deskKitFill(tr)
		deskKitFileAt(tr, "etc/ssh/authorized_keys/ataniq-desk-owner", "# c\n"+tc.line+"\n", 0o644)
		out, lines := deskKitListing(t, tr)
		var got []string
		for _, l := range lines {
			if strings.HasPrefix(l, "keyline ataniq-desk-owner ") || strings.HasPrefix(l, "keybad ataniq-desk-owner ") {
				got = append(got, l)
			}
		}
		want := "keyline ataniq-desk-owner 2 " + strings.ReplaceAll(tc.want, "@", "+")
		if tc.want == "bad" {
			want = "keybad ataniq-desk-owner 2"
		}
		if !slices.Equal(got, []string{want}) {
			t.Errorf("%s: the listing says %q, want %q\n%s", tc.name, got, want, out)
		}
		if strings.Contains(out, deskKitBlobOne) || strings.Contains(out, " c o m") {
			t.Errorf("%s: the listing holds a key or a comment", tc.name)
		}
	}
}

// A key file that is a link is not read: its stat record says so, and no key
// line is listed from it.
func deskKitKeyFileLinkIsNotRead(t *testing.T) {
	tr := deskKitNewTree(t)
	deskKitFill(tr)
	if err := os.Remove(deskKitPath(tr, "etc/ssh/authorized_keys/ataniq-desk-owner")); err != nil {
		t.Fatal(err)
	}
	deskKitFileAt(tr, "elsewhere", "sk-ssh-ed25519@openssh.com "+deskKitBlobOne+"\n", 0o644)
	deskKitLinkAt(tr, deskKitPath(tr, "elsewhere"), "etc/ssh/authorized_keys/ataniq-desk-owner")
	out, _ := deskKitListing(t, tr)
	if strings.Contains(out, "keyline ataniq-desk-owner") || !strings.Contains(out, "stat l ") {
		t.Errorf("a linked key file was read:\n%s", out)
	}
}

// --- the session end and the kernel -------------------------------------------

// deskKitJudged judges the clean listing with its lines that start with a word
// of drop taken out, and the lines add put at the end.
func deskKitJudged(t *testing.T, drop, add []string) (string, int) {
	t.Helper()
	deskKitUnprivileged(t)
	return deskKitJudge(t, deskKitSplice(deskKitCleanHost(t), drop, add))
}

// The login manager's settings are applied as it applies them: a boolean's last
// assignment wins, a list is the union of its assignments after its last empty
// one, and an empty KillOnlyUsers puts the account in KillUserProcesses's care.
func deskKitLogindSemantics(t *testing.T) {
	const f = "/etc/systemd/logind.conf.d/40-ataniq-desk.conf"
	const g = "/etc/systemd/logind.conf.d/50-later.conf"
	for _, tc := range []struct {
		name   string
		lines  []string
		covers bool
	}{
		{"the clean drop-in", []string{"logind 1 " + f + " KillUserProcesses yes", "logind 2 " + f + " KillOnlyUsers ataniq-desk-owner", "logind 3 " + f + " RemoveIPC yes"}, true},
		{"a list of two assignments is their union", []string{"logind 1 " + f + " KillOnlyUsers ataniqd", "logind 2 " + g + " KillOnlyUsers ataniq-desk-owner", "logind 3 " + g + " RemoveIPC yes"}, true},
		{"an empty assignment empties the list, KillUserProcesses yes covers", []string{"logind 1 " + f + " KillOnlyUsers -", "logind 2 " + g + " KillOnlyUsers (empty)", "logind 3 " + g + " KillUserProcesses yes"}, true},
		{"an empty assignment empties the list, KillUserProcesses no does not", []string{"logind 1 " + f + " KillOnlyUsers ataniq-desk-owner", "logind 2 " + g + " KillOnlyUsers (empty)", "logind 3 " + g + " KillUserProcesses no"}, false},
		{"the last boolean wins", []string{"logind 1 " + f + " KillUserProcesses yes", "logind 2 " + g + " KillUserProcesses no"}, false},
		{"true is yes", []string{"logind 1 " + f + " KillUserProcesses true"}, true},
		{"a list that names only others covers nobody", []string{"logind 1 " + f + " KillOnlyUsers -", "logind 2 " + g + " KillUserProcesses yes"}, false},
		{"the exclude list wins", []string{"logind 1 " + f + " KillUserProcesses yes", "logind 2 " + g + " KillExcludeUsers ataniq-desk-owner"}, false},
		{"the exclude list is emptied by an empty assignment", []string{"logind 1 " + f + " KillUserProcesses yes", "logind 2 " + f + " KillExcludeUsers ataniq-desk-owner", "logind 3 " + g + " KillExcludeUsers (empty)"}, true},
		{"nothing set", nil, false},
	} {
		out, code := deskKitJudged(t, []string{"logind"}, tc.lines)
		got := slices.Contains(deskKitKinds(out), "KillNotCovering")
		if got == tc.covers {
			t.Errorf("%s: KillNotCovering is %v, want %v\n%s", tc.name, got, !tc.covers, out)
		}
		if tc.covers && code != 0 && !strings.Contains(out, "RemoveIPCOff") {
			t.Errorf("%s: exit %d\n%s", tc.name, code, out)
		}
	}
	// RemoveIPC absent is the default, which is yes; the last assignment wins.
	if out, code := deskKitJudged(t, []string{"logind"}, []string{"logind 1 " + f + " KillUserProcesses yes"}); code != 0 {
		t.Errorf("RemoveIPC absent: exit %d\n%s", code, out)
	}
	if out, _ := deskKitJudged(t, []string{"logind"}, []string{"logind 1 " + f + " KillUserProcesses yes", "logind 2 " + f + " RemoveIPC no", "logind 3 " + g + " RemoveIPC yes"}); slices.Contains(deskKitKinds(out), "RemoveIPCOff") {
		t.Errorf("RemoveIPC set back to yes is still refused\n%s", out)
	}
}

// The login manager's main file is the first logind.conf of /etc/systemd,
// /run/systemd, /usr/local/lib/systemd and /usr/lib/systemd, and no other is
// read: an entry of any type counts, so an empty file or a link to the null
// device in /etc hides the vendor's. The drop-ins come after it, whatever its
// folder.
func deskKitLogindMainFile(t *testing.T) {
	deskKitUnprivileged(t)
	const etc, run, local, lib = "/etc/systemd", "/run/systemd", "/usr/local/lib/systemd", "/usr/lib/systemd"
	file := func(dirs ...string) func(tr *deskKitTree) {
		return func(tr *deskKitTree) {
			for _, dir := range dirs {
				deskKitFileAt(tr, dir[1:]+"/logind.conf", "[Login]\nKillUserProcesses=yes\n", 0o644)
			}
		}
	}
	record := func(dir string) []string { return []string{"logind 1 " + dir + "/logind.conf KillUserProcesses yes"} }
	for _, tc := range []struct {
		name string
		fill func(tr *deskKitTree)
		want []string // the logind records; none is KillNotCovering
	}{
		{"no main file", func(*deskKitTree) {}, nil},
		{"only the vendor file", file(lib), record(lib)},
		{"/etc and the vendor file", file(etc, lib), record(etc)},
		{"all four", file(etc, run, local, lib), record(etc)},
		{"/run, /usr/local/lib and /usr/lib", file(run, local, lib), record(run)},
		{"/usr/local/lib and /usr/lib", file(local, lib), record(local)},
		{"an empty file in /etc", func(tr *deskKitTree) {
			file(lib)(tr)
			deskKitFileAt(tr, "etc/systemd/logind.conf", "", 0o644)
		}, nil},
		{"a null link in /etc", func(tr *deskKitTree) {
			file(run, lib)(tr)
			deskKitLinkAt(tr, "/dev/null", "etc/systemd/logind.conf")
		}, nil},
		{"a link in /etc whose target is missing", func(tr *deskKitTree) {
			file(lib)(tr)
			deskKitLinkAt(tr, "/nowhere/logind.conf", "etc/systemd/logind.conf")
		}, nil},
		{"a drop-in after the vendor file", func(tr *deskKitTree) {
			file(lib)(tr)
			deskKitFileAt(tr, "etc/systemd/logind.conf.d/10-x.conf", "[Login]\nRemoveIPC=yes\n", 0o644)
		}, append(record(lib), "logind 2 /etc/systemd/logind.conf.d/10-x.conf RemoveIPC yes")},
	} {
		tr := deskKitNewTree(t)
		tc.fill(tr)
		out, _ := deskKitListing(t, tr)
		got := deskKitLines(out, "logind ", "badline logind ")
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: the logind records are %q, want %q", tc.name, got, tc.want)
		}
		report, _ := deskKitJudged(t, []string{"logind"}, got)
		var kinds []string
		if tc.want == nil {
			kinds = []string{"KillNotCovering"}
		}
		if k := deskKitKinds(report); !slices.Equal(k, kinds) {
			t.Errorf("%s: the kinds are %v, want %v\n%s", tc.name, k, kinds, report)
		}
	}
}

// The last setting of Yama's scope wins, across the sysctl.d files and then
// sysctl.conf, as the listing orders them.
func deskKitYamaPersistence(t *testing.T) {
	const a = "/etc/sysctl.d/40-a.conf"
	for _, tc := range []struct {
		name    string
		lines   []string
		refused bool
	}{
		{"one setting of 2", []string{"sysctl 1 " + a + " 2"}, false},
		{"one setting of 3", []string{"sysctl 1 " + a + " 3"}, false},
		{"the last of two is 2", []string{"sysctl 1 " + a + " 1", "sysctl 2 /etc/sysctl.conf 2"}, false},
		{"the last of two is 1", []string{"sysctl 1 " + a + " 2", "sysctl 2 /etc/sysctl.conf 1"}, true},
		{"a value that is not a number", []string{"sysctl 1 " + a + " two"}, true},
		{"no setting", nil, true},
	} {
		out, _ := deskKitJudged(t, []string{"sysctl"}, tc.lines)
		if got := slices.Contains(deskKitKinds(out), "YamaNotPersistent"); got != tc.refused {
			t.Errorf("%s: YamaNotPersistent is %v, want %v\n%s", tc.name, got, tc.refused, out)
		}
	}
}

// The listing of the session end and the kernel is what the files say: the
// collector (--tree) is judged in the same way, and a tree that is right passes
// those judges.
func deskKitTreeSessionIsJudged(t *testing.T) {
	deskKitUnprivileged(t)
	tr := deskKitNewTree(t)
	deskKitFill(tr)
	out, _ := deskKitListing(t, tr)
	report, _ := deskKitJudge(t, out)
	for _, bad := range []string{"UnparsedLine", "UnreadableInput"} {
		for _, l := range deskKitLines(report, "stop: "+bad+": ") {
			if strings.Contains(l, "logind") || strings.Contains(l, "sysctl") || strings.Contains(l, "yama") || strings.Contains(l, "cron") {
				t.Errorf("the judges stop on the collector's session or kernel records: %s", l)
			}
		}
	}
	kinds := deskKitKinds(report)
	for _, want := range []string{"LingerOn", "KillNotCovering", "UserManagerNotMasked", "CronDenyMissing", "AtDenyMissing", "UnparsedLine"} {
		if !slices.Contains(kinds, want) {
			t.Errorf("the judgement of the tree lacks %s:\n%s", want, report)
		}
	}
	for _, bad := range []string{"YamaBelowTwo", "YamaNotPersistent", "RemoveIPCOff"} {
		if slices.Contains(kinds, bad) {
			t.Errorf("the judgement of the tree holds %s:\n%s", bad, report)
		}
	}
}

// The thirty-seven kinds N4 section 5.4 lists, which the lines of the README
// named N4 5.4 must name together.
var deskKitN4List = []string{
	// sshd (14)
	"SshdMatchMissing", "SshdForceCommand", "SshdAuthenticationMethods", "SshdVerifyRequired", "SshdAlgorithms", "SshdKeysCommand", "SshdPrincipalsFile",
	"SshdUserCAKeys", "SshdAcceptEnv", "SshdUserEnvironment", "SshdStrictModes", "SshdMaxSessions", "SshdForwarding", "SshdClientAlive",
	// key lines (3)
	"KeyNoTouchRequired", "KeyType", "KeyOnTwoAccounts",
	// files (8)
	"KeyFileWritable", "HomeWritable", "DotfileWritable", "DeskSocketFolderNotRootOwned", "DeskSocketFolderGroup", "DeskSocketFolderMode", "DesksMapMode", "DeskConfMode",
	// account (6)
	"DeskShellIsAShell", "LockedWithoutPam", "DeskInServiceGroup", "DeskInSudoGroup", "DeskInOtherGroup", "SharedAccount",
	// session end (5)
	"KillNotCovering", "LingerOn", "UserManagerNotMasked", "CronDenyMissing", "AtDenyMissing",
	// kernel (1)
	"YamaBelowTwo",
}

// The [Socket] section of the socket unit is read as systemd reads it: leading
// blanks and tabs are stripped, so an indented ListenStream or a tab-indented
// SocketMode is listed, and judged; blank and comment lines are skipped; and a
// line of the section that cannot be read as KEY=VALUE, or that continues on the
// next line, is a badline, a stop.
func deskKitSocketUnitIsReadAsSystemdReadsIt(t *testing.T) {
	deskKitUnprivileged(t)
	const sock = "/run/ataniq/" + deskKitInst + "/desk/desk.sock"
	tr := deskKitNewTree(t)
	deskKitFill(tr)
	deskKitFileAt(tr, "etc/systemd/system/ataniqd-desk.socket", "[Unit]\nDescription=x\n\n[Socket]\nListenStream="+sock+"\n  ListenStream=/tmp/open.sock\n"+
		"SocketUser=root\nSocketGroup=ataniq-desk\n\tSocketMode=0666\nSocketMode=0660\nFileDescriptorName=ataniq-desk\nBindIPv6Only=both\n; a comment\n  # another\n\n", 0o644)
	out, lines := deskKitListing(t, tr)
	deskKitWant(t, lines, "sockunit ListenStream "+sock, "sockunit ListenStream /tmp/open.sock", "sockunit SocketMode 0666", "sockunit SocketMode 0660", "sockunit BindIPv6Only both")
	if strings.Contains(out, "badline sockunit") {
		t.Errorf("a readable unit has a badline:\n%s", out)
	}
	// The tree's files are the test user's, so judge its sockunit records in the
	// clean listing, whose unit file is root's.
	var unit []string
	for _, l := range lines {
		if strings.HasPrefix(l, "sockunit ") {
			unit = append(unit, l)
		}
	}
	report, _ := deskKitJudged(t, []string{"sockunit"}, unit)
	for _, want := range []string{
		"finding: DeskSocketNotFromManager: the unit ataniqd-desk.socket sets ListenStream 2 times, not once",
		"finding: DeskSocketNotFromManager: the unit ataniqd-desk.socket sets SocketMode=0666, not SocketMode=0660",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("the judgement lacks %q:\n%s", want, report)
		}
	}
	for _, tc := range []struct{ name, text string }{
		{"a line with no equals sign", "ListenStream=" + sock + "\n  junk\n"},
		{"a line that continues", "ListenStream=" + sock + "\nSocketMode=0660 \\\n"},
		{"a key that is not a key", "ListenStream=" + sock + "\n=0660\n"},
	} {
		tr := deskKitNewTree(t)
		deskKitFill(tr)
		deskKitFileAt(tr, "etc/systemd/system/ataniqd-desk.socket", "[Socket]\n"+tc.text, 0o644)
		out, lines := deskKitListing(t, tr)
		var bad []string
		for _, l := range lines {
			if strings.HasPrefix(l, "badline sockunit ") {
				bad = append(bad, l)
			}
		}
		if len(bad) != 1 {
			t.Errorf("%s: the listing has %d sockunit badlines, want one\n%s", tc.name, len(bad), out)
		}
		report, code := deskKitJudge(t, out)
		if code != 3 || !strings.Contains(report, "\nstop: UnparsedLine: the check could not read or parse sockunit (line ") {
			t.Errorf("%s: exit %d, want a stop\n%s", tc.name, code, report)
		}
	}
}

// The collector opens the socket unit as root and lists its lines, so it never
// does that through a link at /etc/systemd or /etc/systemd/system: it has no
// sockunit record then, and no badline for the unit, and a value the unit holds
// is nowhere in its output. The unit's own stat and unit records stay, and the
// folder's stat record says it is a link. The judge refuses a unit below a
// folder that is a link, is not root's or that others can write, with one
// finding that names the folder, and does not judge the lines of such a unit.
func deskKitSocketUnitFolderLinkIsNotRead(t *testing.T) {
	deskKitUnprivileged(t)
	const unit = "/etc/systemd/system/ataniqd-desk.socket"
	const planted = "/planted/open-by-the-test.sock"
	for _, folder := range []string{"/etc/systemd/system", "/etc/systemd"} {
		rel := strings.TrimPrefix(folder, "/")
		tr := deskKitNewTree(t)
		deskKitFill(tr)
		deskKitFileAt(tr, "etc/systemd/system/ataniqd-desk.socket", "[Socket]\nListenStream="+planted+"\nthis is not a key line\n", 0o644)
		if err := os.Rename(deskKitPath(tr, rel), deskKitPath(tr, "elsewhere")); err != nil {
			t.Fatal(err)
		}
		deskKitLinkAt(tr, deskKitPath(tr, "elsewhere"), rel)
		out, lines := deskKitListing(t, tr)
		if !slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, "stat l ") && strings.HasSuffix(l, " "+folder) }) {
			t.Errorf("%s as a link: the listing has no stat record of the link\n%s", folder, out)
		}
		if !slices.Contains(lines, "unit f "+unit) {
			t.Errorf("%s as a link: the listing lacks the unit's own record", folder)
		}
		if got := deskKitLines(out, "sockunit ", "badline sockunit"); len(got) != 0 {
			t.Errorf("%s as a link: the unit was read: %q", folder, got)
		}
		if strings.Contains(out, planted) {
			t.Errorf("%s as a link: a value of the unit is in the output", folder)
		}
	}
	// Judged in the clean listing (the tree's folders are the test user's) with
	// the folder's record replaced and the unit's lines taken out, as the
	// collector lists none: one finding that names the folder.
	clean := deskKitCleanHost(t)
	for _, folder := range []string{"/etc/systemd/system", "/etc/systemd"} {
		was := "stat d 0 0 755 " + folder + "\n"
		if strings.Count(clean, was) != 1 {
			t.Fatalf("the clean listing lacks the record %q once", was)
		}
		for _, tc := range []struct{ name, rec, reason string }{
			{"a link", "stat l 0 0 777 " + folder, folder + " is a link, not a folder"},
			{"a folder of uid 986", "stat d 986 986 755 " + folder, folder + " is owned by uid 986, not by root"},
			{"a folder with mode 777", "stat d 0 0 777 " + folder, folder + " is writable by its group or by others (mode 777)"},
		} {
			listing := deskKitSplice(strings.Replace(clean, was, tc.rec+"\n", 1), []string{"sockunit"}, nil)
			report, code := deskKitJudge(t, listing)
			findings := deskKitLines(report, "finding: ", "stop: ")
			want := "finding: DeskSocketNotFromManager: " + unit + ": " + tc.reason
			if code != 1 || !slices.Equal(findings, []string{want}) {
				t.Errorf("%s as %s: exit %d, findings %q, want one, %q", folder, tc.name, code, findings, want)
			}
		}
	}
}

// Nor does the collector read the unit when it, /etc/systemd or
// /etc/systemd/system can be written by its group or by others (a tree's files
// are the test user's, so the owner is tested on a real host alone). The judge
// refuses a unit that is not root's or that others can write with one finding,
// also when the listing has no line of it; the folders are judged above.
func deskKitSocketUnitOthersCanWriteIsNotRead(t *testing.T) {
	deskKitUnprivileged(t)
	const unit = "etc/systemd/system/ataniqd-desk.socket"
	const planted = "planted-value"
	for _, tc := range []struct {
		name, path string
		mode       os.FileMode
	}{
		{"nothing changed", "", 0},
		{"/etc/systemd writable by its group", "etc/systemd", 0o775},
		{"/etc/systemd writable by others", "etc/systemd", 0o757},
		{"/etc/systemd/system writable by its group", "etc/systemd/system", 0o775},
		{"/etc/systemd/system writable by others", "etc/systemd/system", 0o757},
		{"the unit writable by its group", unit, 0o664},
		{"the unit writable by others", unit, 0o646},
	} {
		tr := deskKitNewTree(t)
		deskKitFill(tr)
		deskKitFileAt(tr, unit, "[Socket]\nListenStream=/run/"+planted+"\n"+planted+" and no equals sign\n", 0o644)
		if tc.path != "" {
			if err := os.Chmod(deskKitPath(tr, tc.path), tc.mode); err != nil {
				t.Fatal(err)
			}
		}
		out, _ := deskKitListing(t, tr)
		want := []string{"sockunit ListenStream /run/" + planted, "badline sockunit 3"}
		if tc.path != "" {
			want = nil
		}
		if got := deskKitLines(out, "sockunit ", "badline sockunit"); !slices.Equal(got, want) {
			t.Errorf("%s: the unit's records are %q, want %q", tc.name, got, want)
		}
		if tc.path != "" && strings.Contains(out, planted) {
			t.Errorf("%s: the listing holds text of the unit:\n%s", tc.name, out)
		}
	}
	clean := deskKitCleanHost(t)
	was := "stat f 0 0 644 /" + unit + "\n"
	if strings.Count(clean, was) != 1 {
		t.Fatalf("the clean listing lacks the record %q once", was)
	}
	for _, tc := range []struct{ rec, reason string }{
		{"stat f 986 986 644 /" + unit, "(uid 986, mode 644)"},
		{"stat f 0 0 664 /" + unit, "(uid 0, mode 664)"},
		{"stat f 0 0 646 /" + unit, "(uid 0, mode 646)"},
	} {
		report, code := deskKitJudge(t, deskKitSplice(strings.Replace(clean, was, tc.rec+"\n", 1), []string{"sockunit"}, nil))
		findings := deskKitLines(report, "finding: ", "stop: ")
		want := "finding: DeskSocketNotFromManager: /" + unit + " is not root-owned, or can be written by its group or by others " + tc.reason
		if code != 1 || !slices.Equal(findings, []string{want}) {
			t.Errorf("%s: exit %d, findings %q, want one, %q", tc.rec, code, findings, want)
		}
	}
}

// deskKitUnitPaths are the system unit search paths systemd and the collector
// read.
var deskKitUnitPaths = []string{
	"/etc/systemd/system", "/etc/systemd/system.control", "/etc/systemd/system.attached",
	"/run/systemd/system.control", "/run/systemd/system.attached", "/run/systemd/system",
	"/run/systemd/generator", "/run/systemd/generator.early", "/run/systemd/generator.late",
	"/usr/local/lib/systemd/system", "/usr/lib/systemd/system", "/lib/systemd/system", "/run/systemd/transient",
}

// systemd reads drop-ins of the desk socket unit from the prefix folder
// ataniqd-.socket.d and from the type folder socket.d too, in every unit path.
// The prefix folder is a finding, empty or not. A .conf of socket.d is one
// unless it is a link to the null device, and a socket.d that is a link is one,
// as its files cannot be seen. A socket.d with no .conf, or one that is not
// directly in a unit path, gives no record and no finding. A link directly in a
// unit path whose name ends in .socket and whose target has ataniqd-desk.socket
// as one of its parts is a second name of the unit (systemd reads the drop-ins
// of that name for it too): a record and a finding, the target never followed
// and never looked for. A link of another name or type, one lower down, or one
// whose target only ends like the unit's name gives no finding, and the first
// three no record either. A target with a byte that cannot be printed is a
// badname of the unit path and is never printed.
func deskKitSocketDropInFolders(t *testing.T) {
	deskKitUnprivileged(t)
	const own = "unit f /etc/systemd/system/ataniqd-desk.socket"
	type dropIn struct {
		name    string
		fill    func(tr *deskKitTree)
		records []string // the unit records beside the unit's own (TREE is the tree)
		found   string   // how the text of the one finding starts, or "" for none
	}
	cases := []dropIn{
		{"no drop-in folder", func(*deskKitTree) {}, nil, ""},
		{"a socket.d one level deeper", func(tr *deskKitTree) {
			deskKitFileAt(tr, "etc/systemd/system/sub/socket.d/10-x.conf", "[Socket]\n", 0o644)
			deskKitLinkAt(tr, "/nowhere", "etc/systemd/system/other/socket.d")
		}, nil, ""},
		{"the drop-ins of other units", func(tr *deskKitTree) {
			deskKitFileAt(tr, "etc/systemd/system/service.d/10-x.conf", "[Service]\n", 0o644)
			deskKitFileAt(tr, "etc/systemd/system/other-.socket.d/10-x.conf", "[Socket]\n", 0o644)
		}, nil, ""},
	}
	for _, dir := range deskKitUnitPaths {
		rel := strings.TrimPrefix(dir, "/")
		prefix, conf := dir+"/ataniqd-.socket.d", dir+"/socket.d/10-x.conf"
		alias := dir + "/other.socket"
		cases = append(cases,
			dropIn{"an alias of the unit in " + dir, func(tr *deskKitTree) {
				deskKitLinkAt(tr, "/nowhere/ataniqd-desk.socket", rel+"/other.socket")
			}, []string{"unit l " + alias + " -> /nowhere/ataniqd-desk.socket"}, alias + " is a second name (an alias) of ataniqd-desk.socket"},
			dropIn{"an empty prefix folder in " + dir, func(tr *deskKitTree) {
				deskKitDirAt(tr, rel+"/ataniqd-.socket.d", 0o755)
			}, []string{"unit d " + prefix}, prefix + " is a drop-in folder"},
			dropIn{"a .conf of socket.d in " + dir, func(tr *deskKitTree) {
				deskKitFileAt(tr, rel+"/socket.d/10-x.conf", "[Socket]\n", 0o644)
			}, []string{"unit f " + conf}, conf + " is a drop-in of every socket unit"},
		)
	}
	for _, dir := range []string{"/etc/systemd/system", "/usr/lib/systemd/system"} {
		rel := strings.TrimPrefix(dir, "/")
		prefix, conf := dir+"/ataniqd-.socket.d", dir+"/socket.d/10-x.conf"
		cases = append(cases,
			dropIn{"a prefix folder with a .conf in " + dir, func(tr *deskKitTree) {
				deskKitFileAt(tr, rel+"/ataniqd-.socket.d/10-x.conf", "[Socket]\n", 0o644)
			}, []string{"unit d " + prefix}, prefix + " is a drop-in folder"},
			dropIn{"a socket.d with no .conf in " + dir, func(tr *deskKitTree) {
				deskKitFileAt(tr, rel+"/socket.d/README", "x", 0o644)
			}, nil, ""},
			dropIn{"a .conf of socket.d that is a null link in " + dir, func(tr *deskKitTree) {
				deskKitLinkAt(tr, "/dev/null", rel+"/socket.d/10-x.conf")
			}, []string{"unit l " + conf + " -> /dev/null"}, ""},
			dropIn{"a .conf of socket.d that is another link in " + dir, func(tr *deskKitTree) {
				deskKitLinkAt(tr, "/nowhere/x.conf", rel+"/socket.d/10-x.conf")
			}, []string{"unit l " + conf + " -> /nowhere/x.conf"}, conf + " is a drop-in of every socket unit"},
			dropIn{"a socket.d that is a link in " + dir, func(tr *deskKitTree) {
				deskKitFileAt(tr, "elsewhere/10-x.conf", "[Socket]\n", 0o644)
				deskKitLinkAt(tr, deskKitPath(tr, "elsewhere"), rel+"/socket.d")
			}, []string{"unit l " + dir + "/socket.d -> TREE/elsewhere"}, dir + "/socket.d is a link"},
			dropIn{"a prefix folder that is a link in " + dir, func(tr *deskKitTree) {
				deskKitFileAt(tr, "elsewhere/10-x.conf", "[Socket]\n", 0o644)
				deskKitLinkAt(tr, deskKitPath(tr, "elsewhere"), rel+"/ataniqd-.socket.d")
			}, []string{"unit l " + prefix + " -> TREE/elsewhere"}, prefix + " is a drop-in folder"},
		)
	}
	// A unit path that is itself a link is searched through the link, and a
	// folder that two unit paths name is read once, under the first of them.
	const local, vendor = "/usr/local/lib/systemd/system", "/usr/lib/systemd/system"
	cases = append(cases,
		dropIn{local + " is a link to " + vendor, func(tr *deskKitTree) {
			deskKitFileAt(tr, vendor[1:]+"/socket.d/10-x.conf", "[Socket]\n", 0o644)
			deskKitLinkAt(tr, deskKitPath(tr, vendor), local[1:])
		}, []string{"unit f " + local + "/socket.d/10-x.conf"}, local + "/socket.d/10-x.conf is a drop-in of every socket unit"},
		dropIn{"/etc/systemd/system is a link to another folder", func(tr *deskKitTree) {
			if err := os.Rename(deskKitPath(tr, "etc/systemd/system"), deskKitPath(tr, "elsewhere")); err != nil {
				t.Fatal(err)
			}
			deskKitDirAt(tr, "elsewhere/ataniqd-.socket.d", 0o755)
			deskKitLinkAt(tr, deskKitPath(tr, "elsewhere"), "etc/systemd/system")
		}, []string{"unit d /etc/systemd/system/ataniqd-.socket.d"}, "/etc/systemd/system/ataniqd-.socket.d is a drop-in folder"},
	)
	// The ways a link can name the unit: systemd tidies the target, and the
	// last link of a chain names the unit itself.
	const etc = "/etc/systemd/system"
	const alias = etc + "/other.socket"
	const second = etc + "/second.socket"
	const aliasFound = alias + " is a second name (an alias) of ataniqd-desk.socket"
	for _, target := range []string{
		"ataniqd-desk.socket",
		etc + "/ataniqd-desk.socket/",
		etc + "/ataniqd-desk.socket/.",
		etc + "/ataniqd-desk.socket/x/..",
		etc + "/a b/ataniqd-desk.socket",
	} {
		cases = append(cases, dropIn{"an alias with the target " + target, func(tr *deskKitTree) {
			deskKitLinkAt(tr, target, "etc/systemd/system/other.socket")
		}, []string{"unit l " + alias + " -> " + target}, aliasFound})
	}
	cases = append(cases,
		dropIn{"a chain that ends at the unit", func(tr *deskKitTree) {
			deskKitLinkAt(tr, "second.socket", "etc/systemd/system/first.socket")
			deskKitLinkAt(tr, etc+"/ataniqd-desk.socket", "etc/systemd/system/second.socket")
		}, []string{"unit l " + second + " -> " + etc + "/ataniqd-desk.socket"}, second + " is a second name (an alias) of ataniqd-desk.socket"},
		dropIn{"an alias that has a drop-in folder of its own", func(tr *deskKitTree) {
			deskKitFileAt(tr, "etc/systemd/system/other.socket.d/10-x.conf", "[Socket]\n", 0o644)
			deskKitLinkAt(tr, etc+"/ataniqd-desk.socket", "etc/systemd/system/other.socket")
		}, []string{"unit l " + alias + " -> " + etc + "/ataniqd-desk.socket"}, aliasFound},
		dropIn{"a link to the unit in a wants folder", func(tr *deskKitTree) {
			deskKitLinkAt(tr, "../ataniqd-desk.socket", "etc/systemd/system/sub.wants/other.socket")
		}, nil, ""},
		dropIn{"a link to the unit that is not a socket", func(tr *deskKitTree) {
			deskKitLinkAt(tr, "ataniqd-desk.socket", "etc/systemd/system/other.service")
		}, nil, ""},
		dropIn{"a socket that links to another socket", func(tr *deskKitTree) {
			deskKitLinkAt(tr, "third.socket", "etc/systemd/system/other.socket")
		}, nil, ""},
		dropIn{"a link to a name that only ends like the unit's", func(tr *deskKitTree) {
			deskKitLinkAt(tr, "/nowhere/xataniqd-desk.socket", "etc/systemd/system/other.socket")
		}, []string{"unit l " + alias + " -> /nowhere/xataniqd-desk.socket"}, ""},
	)
	for _, tc := range cases {
		tr := deskKitNewTree(t)
		deskKitFileAt(tr, "etc/systemd/system/ataniqd-desk.socket", deskKitUnitText, 0o644)
		tc.fill(tr)
		out, _ := deskKitListing(t, tr)
		units := deskKitLines(out, "unit ", "badname ")
		var got []string
		for _, l := range units {
			if l != own {
				got = append(got, strings.Replace(l, tr.root, "TREE", 1))
			}
		}
		if len(units) != len(got)+1 || !slices.Equal(got, tc.records) {
			t.Errorf("%s: the unit records are %q, want the unit's own and %q", tc.name, units, tc.records)
		}
		// The tree's files are the test user's, so judge its unit records in the
		// clean listing.
		report, code := deskKitJudged(t, []string{"unit"}, units)
		findings := deskKitLines(report, "finding: ", "stop: ")
		if tc.found == "" {
			if code != 0 || len(findings) != 0 {
				t.Errorf("%s: exit %d, findings %q, want none", tc.name, code, findings)
			}
			continue
		}
		if code != 1 || len(findings) != 1 || !strings.HasPrefix(findings[0], "finding: DeskSocketNotFromManager: "+tc.found) {
			t.Errorf("%s: exit %d, findings %q, want one that starts %q", tc.name, code, findings, tc.found)
		}
	}
	// A name that cannot be listed safely is a badname of the unit path as it is
	// written above, a link or not.
	tr := deskKitNewTree(t)
	deskKitFileAt(tr, "elsewhere/a b.conf", "x", 0o644)
	deskKitLinkAt(tr, deskKitPath(tr, "elsewhere"), "etc/systemd/system")
	out, _ := deskKitListing(t, tr)
	if got := deskKitLines(out, "unit ", "badname "); !slices.Equal(got, []string{"badname /etc/systemd/system"}) {
		t.Errorf("a name with a blank in a unit path: the records are %q", got)
	}
	// So is a link target with a byte that cannot be printed, and the byte stays
	// out of the output.
	tr = deskKitNewTree(t)
	deskKitFileAt(tr, "etc/systemd/system/ataniqd-desk.socket", deskKitUnitText, 0o644)
	deskKitLinkAt(tr, "/x\x1b[31m/ataniqd-desk.socket", "etc/systemd/system/other.socket")
	out, _ = deskKitListing(t, tr)
	if got := deskKitLines(out, "unit ", "badname "); !slices.Equal(got, []string{"badname /etc/systemd/system"}) || strings.Contains(out, "\x1b") {
		t.Errorf("a link target with an escape byte: the records are %q", got)
	}
}

// find does not go into a mount point, so a socket.d that is a folder on
// another filesystem than its unit path leaves no trace in what it lists. The
// collector compares the folder's device number with its unit path's and
// prints "unit d" for it, which is a finding; a number it cannot get is a stop.
// A test cannot mount, so a copy of the script says what folder_dev prints. A
// socket.d that is a link has its own record, whatever the number says.
func deskKitSocketTypeFolderOnAnotherFilesystem(t *testing.T) {
	deskKitUnprivileged(t)
	const own = "unit f /etc/systemd/system/ataniqd-desk.socket"
	const folder = "/usr/lib/systemd/system/socket.d"
	other := deskKitWithLine(t, deskKitFolderDev, "folder_dev() { printf 'x\\n'; }")
	fails := deskKitWithLine(t, deskKitFolderDev, "folder_dev() { return 1; }")
	tree := func(link bool) *deskKitTree {
		tr := deskKitNewTree(t)
		deskKitFileAt(tr, "etc/systemd/system/ataniqd-desk.socket", deskKitUnitText, 0o644)
		if link {
			deskKitDirAt(tr, "elsewhere", 0o755)
			deskKitLinkAt(tr, deskKitPath(tr, "elsewhere"), "usr/lib/systemd/system/socket.d")
		} else {
			deskKitDirAt(tr, "usr/lib/systemd/system/socket.d", 0o755)
		}
		return tr
	}
	// records are the unit and find-badline records of a copy's listing of the tree.
	records := func(tr *deskKitTree, script string) []string {
		out, code, _ := deskKitRunCopy(t, script, "--self-test", "--tree", tr.root)
		if code != 0 {
			t.Fatalf("--tree: exit %d\n%s", code, out)
		}
		var got []string
		for _, l := range deskKitLines(out, "unit ", "badline find ", "badname ") {
			got = append(got, strings.Replace(l, tr.root, "TREE", 1))
		}
		return got
	}
	// The script as it is: a folder on its unit path's filesystem has no record.
	tr := tree(false)
	if out, _ := deskKitListing(t, tr); slices.Contains(deskKitLines(out, "unit "), "unit d "+folder) || len(deskKitLines(out, "badline find ")) != 0 {
		t.Errorf("the script as it is: a record for a folder on the same filesystem\n%s", out)
	}
	if got := records(tr, deskKitWithLine(t, deskKitFolderDev, deskKitFolderDev)); !slices.Equal(got, []string{own}) {
		t.Errorf("a copy of the script as it is: the records are %q, want the unit's own only", got)
	}
	// Another number: one more record, one finding.
	got := records(tr, other)
	if !slices.Equal(got, []string{own, "unit d " + folder}) && !slices.Equal(got, []string{"unit d " + folder, own}) {
		t.Errorf("another number: the records are %q", got)
	}
	report, code := deskKitJudged(t, []string{"unit"}, got)
	findings := deskKitLines(report, "finding: ", "stop: ")
	if code != 1 || len(findings) != 1 || !strings.HasPrefix(findings[0], "finding: DeskSocketNotFromManager: "+folder+" is on another filesystem than its unit path") {
		t.Errorf("another number: exit %d, findings %q, want one", code, findings)
	}
	// No number: a stop.
	got = records(tr, fails)
	if !slices.Contains(got, "badline find "+folder) || slices.Contains(got, "unit d "+folder) {
		t.Errorf("no number: the records are %q, want the badline and no unit d", got)
	}
	report, code = deskKitJudged(t, []string{"unit"}, got)
	if findings = deskKitLines(report, "finding: ", "stop: "); code != 3 || len(findings) != 1 || !strings.HasPrefix(findings[0], "stop: UnparsedLine: ") {
		t.Errorf("no number: exit %d, findings %q, want one stop", code, findings)
	}
	// A link is not asked for a number.
	tr = tree(true)
	got = records(tr, other)
	want := "unit l " + folder + " -> TREE/elsewhere"
	if len(got) != 2 || !slices.Contains(got, own) || !slices.Contains(got, want) {
		t.Errorf("a link: the records are %q, want the unit's own and %q", got, want)
	}
	if got = records(tr, fails); slices.ContainsFunc(got, func(l string) bool { return strings.HasPrefix(l, "badline find ") }) {
		t.Errorf("a link: the records are %q, want no badline", got)
	}
}

// find lists a folder that is a mount point (a btrfs subvolume has a device
// number of its own too) with the device number of what is mounted, and does
// not go into it, so what lies below such a folder in a desk home is in no
// record. The collector compares the number of each folder with its home's and
// prints "homemount PATH" after the stat record of each that differs; a home
// whose number it cannot get is a "badline find HOME", a stop. A test cannot
// mount, so a copy of the script says what folder_dev prints. The listing of
// a home on one filesystem has neither record, a home that is missing is not
// asked for a number, and a home that is a link is not searched, so it has no
// record of a folder below it either.
func deskKitHomeFolderOnAnotherFilesystem(t *testing.T) {
	deskKitUnprivileged(t)
	const home = "/var/empty/ataniq-desk"
	const rel = "var/empty/ataniq-desk"
	other := deskKitWithLine(t, deskKitFolderDev, "folder_dev() { printf 'x\\n'; }")
	fails := deskKitWithLine(t, deskKitFolderDev, "folder_dev() { return 1; }")
	same := deskKitWithLine(t, deskKitFolderDev, deskKitFolderDev)
	// tree is the tree of deskKitFill, whose home belongs to two accounts and
	// holds sub, sub/deep and sub/deep/er, with one more folder, a@b.
	tree := func() *deskKitTree {
		tr := deskKitNewTree(t)
		deskKitFill(tr)
		deskKitDirAt(tr, rel+"/a@b", 0o755)
		return tr
	}
	// records are the homemount and find-badline records of a copy's listing.
	records := func(tr *deskKitTree, script string) []string {
		out, code, _ := deskKitRunCopy(t, script, "--self-test", "--tree", tr.root)
		if code != 0 {
			t.Fatalf("--tree: exit %d\n%s", code, out)
		}
		got := deskKitLines(out, "homemount ", "badline find ")
		slices.Sort(got)
		return got
	}
	// The script as it is, and a copy of it as it is: the folders of one
	// filesystem have no record, which also shows that find and stat write the
	// device number alike.
	tr := tree()
	if out, _ := deskKitListing(t, tr); len(deskKitLines(out, "homemount ", "badline find ")) != 0 {
		t.Errorf("the script as it is: a record for a home on one filesystem\n%s", out)
	}
	if got := records(tr, same); len(got) != 0 {
		t.Errorf("a copy of the script as it is: the records are %q, want none", got)
	}
	// Another number: one record for each folder below the home (an at sign
	// written as a plus sign), once though two accounts have the home, and none
	// for a file or a link.
	wantMounts := []string{"homemount " + home + "/a+b", "homemount " + home + "/sub", "homemount " + home + "/sub/deep", "homemount " + home + "/sub/deep/er"}
	got := records(tr, other)
	if !slices.Equal(got, wantMounts) {
		t.Errorf("another number: the records are %q, want %q", got, wantMounts)
	}
	// One of them, with the stat record of a folder of root's, is one finding.
	report, code := deskKitJudged(t, nil, []string{"stat d 0 0 755 " + home + "/a+b", "homemount " + home + "/a+b"})
	findings := deskKitLines(report, "finding: ", "stop: ")
	wantFinding := "finding: DotfileWritable: " + home + "/a+b is on another filesystem than the home " + home + ", and the check does not look into it: what is below it cannot be judged"
	if code != 1 || !slices.Equal(findings, []string{wantFinding}) {
		t.Errorf("another number: exit %d, findings %q, want one, %q", code, findings, wantFinding)
	}
	// No number: one stop, whatever the number of accounts, and no homemount.
	got = records(tr, fails)
	if !slices.Equal(got, []string{"badline find " + home}) {
		t.Errorf("no number: the records are %q, want one badline", got)
	}
	report, code = deskKitJudged(t, nil, got)
	if findings = deskKitLines(report, "finding: ", "stop: "); code != 3 || len(findings) != 1 || !strings.HasPrefix(findings[0], "stop: UnparsedLine: ") {
		t.Errorf("no number: exit %d, findings %q, want one stop", code, findings)
	}
	// A home that is missing is not asked for a number.
	tr = tree()
	if err := os.RemoveAll(deskKitPath(tr, rel)); err != nil {
		t.Fatal(err)
	}
	for name, script := range map[string]string{"the script": "", "the other number": other, "no number": fails} {
		var got []string
		if script == "" {
			out, _ := deskKitListing(t, tr)
			got = deskKitLines(out, "homemount ", "badline find ")
		} else {
			got = records(tr, script)
		}
		if len(got) != 0 {
			t.Errorf("a missing home, %s: the records are %q, want none", name, got)
		}
	}
	// A home that is a link is not searched, as find does not go through it:
	// the folder below its target has no record, and the home's own record is
	// the link, which HomeWritable refuses.
	tr = tree()
	if err := os.RemoveAll(deskKitPath(tr, rel)); err != nil {
		t.Fatal(err)
	}
	deskKitDirAt(tr, "elsewhere/inner", 0o755)
	deskKitLinkAt(tr, deskKitPath(tr, "elsewhere"), rel)
	if got := records(tr, other); len(got) != 0 {
		t.Errorf("a home that is a link: the records are %q, want none", got)
	}
	_, lines := deskKitListing(t, tr)
	if !slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, "stat l ") && strings.HasSuffix(l, " "+home) }) {
		t.Errorf("a home that is a link: the listing has no stat record of the link")
	}
	clean := deskKitCleanHost(t)
	was := "stat d 0 0 755 " + home + "\n"
	if strings.Count(clean, was) != 1 {
		t.Fatalf("the clean listing lacks the record %q once", was)
	}
	report, code = deskKitJudge(t, strings.Replace(clean, was, "stat l 0 0 777 "+home+"\n", 1))
	if findings = deskKitLines(report, "finding: ", "stop: "); code != 1 || len(findings) != 1 || !strings.HasPrefix(findings[0], "finding: HomeWritable: "+home+" is a link") {
		t.Errorf("a home that is a link: exit %d, findings %q, want one HomeWritable", code, findings)
	}
}

// The socket unit the install kit writes, which names the daemon's service and
// Accept=no, passes; a unit that names another service or none, or that accepts
// connections one by one, is refused, whatever else it says of the key; and a
// unit that leaves both keys out passes, as the clean listing does.
func deskKitSocketUnitServiceAndAccept(t *testing.T) {
	deskKitUnprivileged(t)
	data, err := os.ReadFile(filepath.Join(root(t), "deploy/ai-host/svc-users/install-self-test/golden/release/etc/systemd/system/ataniqd-desk.socket"))
	if err != nil {
		t.Fatal(err)
	}
	golden := string(data)
	const service, accept = "Service=ataniqd.service\n", "Accept=no\n"
	for _, line := range []string{service, accept} {
		if strings.Count(golden, line) != 1 {
			t.Fatalf("the release golden has %d lines %q, want 1", strings.Count(golden, line), line)
		}
	}
	const unit = "finding: DeskSocketNotFromManager: the unit ataniqd-desk.socket sets "
	const notDaemon, notNo = ", not Service=ataniqd.service", ", not Accept=no"
	for _, tc := range []struct{ name, line, with, found string }{
		{"the release golden", "", "", ""},
		{"no Service=", service, "", ""},
		{"no Accept=", accept, "", ""},
		{"Service= of another unit", service, "Service=other.service\n", unit + "Service=other.service" + notDaemon},
		{"an empty Service=", service, "Service=\n", unit + "Service=-" + notDaemon},
		{"a second Service= that differs", service, service + "Service=other.service\n", unit + "Service=other.service" + notDaemon},
		{"a first Service= that differs", service, "Service=other.service\n" + service, unit + "Service=other.service" + notDaemon},
		{"Accept=yes", accept, "Accept=yes\n", unit + "Accept=yes" + notNo},
		{"an empty Accept=", accept, "Accept=\n", unit + "Accept=-" + notNo},
		{"a second Accept= that differs", accept, accept + "Accept=yes\n", unit + "Accept=yes" + notNo},
	} {
		text := golden
		if tc.line != "" {
			text = strings.Replace(golden, tc.line, tc.with, 1)
		}
		tr := deskKitNewTree(t)
		deskKitFileAt(tr, "etc/systemd/system/ataniqd-desk.socket", text, 0o644)
		out, _ := deskKitListing(t, tr)
		// The tree's files are the test user's, so judge its sockunit records in
		// the clean listing.
		report, code := deskKitJudged(t, []string{"sockunit"}, deskKitLines(out, "sockunit ", "badline sockunit "))
		var want []string
		if tc.found != "" {
			want = []string{tc.found}
		}
		if got := deskKitLines(report, "finding: ", "stop: "); !slices.Equal(got, want) || code != len(want) {
			t.Errorf("%s: exit %d, findings %q, want %q", tc.name, code, got, want)
		}
	}
}

// A desk home with an at sign or a plus sign in it cannot be told from its
// stat records, which write an at sign as a plus sign: the collector lists no
// home for it, a badname, and the judge stops. A hand-made listing whose home
// line holds either sign is a stop too (the cases desk-home-at-sign and
// desk-home-plus-sign).
func deskKitDeskHomeWithAtOrPlusIsRefused(t *testing.T) {
	deskKitUnprivileged(t)
	for _, home := range []string{"/var/empty/ataniq@desk", "/var/empty/ataniq+desk"} {
		tr := deskKitNewTree(t)
		deskKitFill(tr)
		deskKitFileAt(tr, "etc/passwd", "root:x:0:0::/root:/bin/bash\n"+
			"ataniqd:x:989:989::/var/lib/ataniqd:/usr/bin/nologin\n"+
			"ataniq-desk-owner:x:986:986::"+home+":/usr/lib/ataniq/ataniq-desk\n", 0o644)
		deskKitDirAt(tr, strings.TrimPrefix(home, "/"), 0o777)
		out, lines := deskKitListing(t, tr)
		if slices.Contains(lines, "deskhome ataniq-desk-owner "+home) || strings.Contains(out, "deskhome ataniq-desk-owner") {
			t.Errorf("%s: the listing holds the home\n%s", home, out)
		}
		deskKitWant(t, lines, "badname account/ataniq-desk-owner")
		report, code := deskKitJudge(t, out)
		if code != 3 || !strings.Contains(report, "\nstop: UnparsedLine: an entry whose name cannot be listed safely: account/ataniq-desk-owner") {
			t.Errorf("%s: exit %d, want a stop\n%s", home, code, report)
		}
	}
}
