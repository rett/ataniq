package tests

// The checks of deploy/ai-host/svc-users/svc-users.sh, the read-only check of
// the service-user layout of an AI host. No test runs it with --check, which
// reads the host as root: every run is --self-test (on the cases beside the
// script, on a case a test writes with --fixtures, or on a tree a test makes
// with --tree), or an argument refusal, which comes before anything is read.
// The checks of the agent rule, the script's source and the README are in
// ai_host_svc_users_agents_test.go.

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
	svcUsersScript = "deploy/ai-host/svc-users/svc-users.sh"
	svcUsersDir    = "deploy/ai-host/svc-users"
	svcUsersInst   = "0123456789abcdef"
	svcUsersStem   = "ataniq-m2-00112233445566778899aabbccddeeff"
)

// svcUsersCase is a subtest that runs the cases of one kind of finding or stop.
type svcUsersCase struct {
	name  string   // the subtest
	kind  string   // the one kind its cases trip
	stop  bool     // a stop (exit 3), not a finding (exit 1)
	cases []string // the case folders of self-test/
}

// svcUsersCases is every subtest that runs case folders: each folder of
// self-test/ is named here by exactly one of them (TestAiHostSvcUsers/
// EveryKindHasACase checks that), and each trips its kind alone.
var svcUsersCases = []svcUsersCase{
	{"DuplicateUID", "DuplicateUID", false, []string{"duplicate-uid", "duplicate-uid-with-user"}},
	{"DuplicateGID", "DuplicateGID", false, []string{"duplicate-gid"}},
	{"UIDInDynamicRange", "UIDInDynamicRange", false, []string{"uid-in-dynamic-range"}},
	{"UIDOutsideSystemRange", "UIDOutsideSystemRange", false, []string{"uid-outside-system-range"}},
	{"SubuidOverlap", "SubuidOverlap", false, []string{"subuid-overlap", "subgid-overlap"}},
	{"ServiceAccountHasShell", "ServiceAccountHasShell", false, []string{"service-account-has-shell", "render-witness-has-shell", "relay-has-shell", "egress-has-shell"}},
	{"ServiceAccountHasPassword", "ServiceAccountHasPassword", false, []string{"service-account-has-password", "service-account-has-password-missing", "render-has-password", "relay-has-password", "egress-has-password"}},
	{"LingerOn", "LingerOn", false, []string{"linger-on"}},
	{"ServiceAccountMissing", "ServiceAccountMissing", false, []string{"service-account-missing", "render-accounts-missing"}},
	{"HolderWithoutWorkload", "HolderWithoutWorkload", false, []string{"holder-without-workload"}},
	{"UnknownServiceAccount", "UnknownServiceAccount", false, []string{"unknown-service-account"}},
	{"PrimaryGroupNotOwn", "PrimaryGroupNotOwn", false, []string{"primary-group-not-own"}},
	{"DaemonGroupMissing", "DaemonGroupMissing", false, []string{"daemon-group-missing"}},
	{"DeskGroupMissing", "DeskGroupMissing", false, []string{"desk-group-missing"}},
	{"DaemonInDeskGroup", "DaemonInDeskGroup", false, []string{"daemon-in-desk-group", "daemon-in-desk-own-group"}},
	{"DaemonInHolderGroup", "DaemonInHolderGroup", false, []string{"daemon-in-holder-group"}},
	{"HolderInWorkloadGroup", "HolderInWorkloadGroup", false, []string{"holder-in-workload-group"}},
	{"HomegateExtraMember", "HomegateExtraMember", false, []string{"homegate-extra-member"}},
	{"LaunchGroupExtraMember", "LaunchGroupExtraMember", false, []string{"launch-group-extra-member", "render-in-launch-group"}},
	{"ServiceAccountInSudoGroup", "ServiceAccountInSudoGroup", false, []string{"service-account-in-sudo-group"}},
	{"ServiceGroupExtraMember", "ServiceGroupExtraMember", false, []string{"service-group-extra-member", "desk-own-group-extra-member", "render-in-witness-group"}},
	{"ServiceAccountExtraGroups", "ServiceAccountExtraGroups", false, []string{"service-account-extra-groups", "render-witness-extra-group"}},
	{"WritableTrustRoot", "WritableTrustRoot", false, []string{"writable-trust-root", "trust-root-not-root-owned", "trust-root-setuid", "etc-launcher-file-writable"}},
	{"SymlinkedTrustRoot", "SymlinkedTrustRoot", false, []string{"symlinked-trust-root"}},
	{"AncestorWritable", "AncestorWritable", false, []string{"ancestor-writable"}},
	{"DigestMismatch", "DigestMismatch", false, []string{"digest-mismatch", "digest-pin-missing", "digest-file-without-pin", "digest-pin-without-file", "digest-bad-pin-line"}},
	{"InstanceFileWithoutIncarnation", "InstanceFileWithoutIncarnation", false, []string{"instance-without-incarnation", "instance-bad-authority", "instance-wrong-name", "instance-two-incarnations", "instance-none"}},
	{"DaemonOnlyFileWorldReadable", "DaemonOnlyFileWorldReadable", false, []string{"daemon-only-file-world-readable", "daemon-only-file-wrong-group", "daemon-only-file-link"}},
	{"AnchorNotRoot", "AnchorNotRoot", false, []string{"anchor-not-root"}},
	{"LauncherStateNotPrivate", "LauncherStateNotPrivate", false, []string{"launcher-state-not-private"}},
	{"RuntimeParentWritable", "RuntimeParentWritable", false, []string{"runtime-parent-writable", "runtime-parent-link"}},
	{"GateFolderNotSetgid", "GateFolderNotSetgid", false, []string{"gate-folder-not-setgid"}},
	{"BrokerFolderMode", "BrokerFolderMode", false, []string{"broker-folder-mode", "render-passwd-home", "render-state-not-private", "render-state-missing"}},
	{"DeskFolderMode", "DeskFolderMode", false, []string{"desk-folder-mode"}},
	{"GateSocketMode", "GateSocketMode", false, []string{"gate-socket-mode"}},
	{"BrokerSocketMode", "BrokerSocketMode", false, []string{"broker-socket-mode"}},
	{"AdminSocketMode", "AdminSocketMode", false, []string{"admin-socket-mode"}},
	{"DeskSocketNotFromManager", "DeskSocketNotFromManager", false, []string{"desk-socket-not-from-manager", "desk-socket-unit-missing", "desk-socket-unit-link", "desk-socket-unit-wrong-mode", "desk-socket-unit-indented-listen", "desk-socket-unit-tab-indented-mode", "desk-socket-unit-listen-elsewhere", "desk-socket-unit-no-descriptor-name", "desk-socket-dropin", "desk-socket-shadow-copy", "desk-socket-prefix-dropin", "launcher-socket-prefix-dropin", "socket-type-dropin", "desk-socket-alias", "launcher-socket-alias", "desk-socket-unit-folder-link", "desk-socket-unit-folder-writable", "desk-socket-unit-writable", "desk-socket-unit-not-root"}},
	{"LaunchFolderNotRootOwned", "LaunchFolderNotRootOwned", false, []string{"launch-folder-not-root-owned", "launch-record-wrong-mode", "launch-definition-wrong-mode", "launch-record-not-holder-group", "launch-ctl-not-setgid", "launch-ctl-not-holder-owned", "launch-state-wrong-mode", "launch-hook-wrong-group"}},
	{"UnexpectedLaunchEntry", "UnexpectedLaunchEntry", false, []string{"unexpected-launch-entry", "unexpected-hook-entry", "unexpected-launch-file"}},
	{"SecondInstanceStops", "SecondInstanceStops", true, []string{"second-instance"}},
	{"AbsentSocketRequired", "AbsentSocketIsNoteUnlessRequired", true, []string{"absent-socket-required"}},
	{"M2UnitFileOnDisk", "M2UnitFileOnDisk", false, []string{"m2-unit-file-on-disk", "m2-unit-dropin-folder", "m2-transient-not-ours"}},
	{"M2PrefixDropIn", "M2PrefixDropIn", false, []string{"m2-prefix-dropin", "m2-prefix-dropin-short"}},
	{"M2Alias", "M2Alias", false, []string{"m2-alias", "m2-alias-wants"}},
	{"PolkitManageUnitsGrant", "PolkitManageUnitsGrant", false, []string{"polkit-manage-units-grant", "polkit-ataniq-account-any-action", "polkit-pkla-ataniq-group"}},
	{"YamaBelowTwo", "YamaBelowTwo", false, []string{"yama-below-two", "yama-missing"}},
	{"PolkitUnjudgedRuleStops", "PolkitUnjudgedRuleStops", true, []string{"polkit-unjudged-rule", "polkit-read-other-digest"}},
	{"ListingLineUnparsed", "ListingLineUnparsed", true, []string{"unparsed-line"}},
	{"ListingRecordMissing", "ListingRecordMissing", true, []string{"record-missing", "render-state-record-missing", "render-run-record-missing"}},
	{"DuplicateName", "DuplicateName", true, []string{"duplicate-name"}},
	{"UnreadableInput", "UnreadableInput", true, []string{"unreadable-input", "desk-socket-unit-unreadable-line"}},
	{"BadEntryName", "BadEntryName", true, []string{"bad-entry-name"}},
	{"RenderGateGroupMissing", "RenderGateGroupMissing", false, []string{"render-gate-group-missing"}},
	{"RenderGateExtraMember", "RenderGateExtraMember", false, []string{"render-gate-extra-member", "render-gate-other-member"}},
	{"RenderRunFolderMode", "RenderRunFolderMode", false, []string{"render-run-folder-mode", "render-operator-folder-mode", "render-witness-run-missing"}},
}

// svcUsersEnv is the environment of every run: a temporary folder of the
// test's own, and nothing of the caller's.
func svcUsersEnv(t *testing.T) []string {
	return []string{"PATH=/usr/bin:/bin", "HOME=" + t.TempDir(), "TMPDIR=" + t.TempDir(), "LC_ALL=C"}
}

// svcUsersEnvDir returns the TMPDIR of an environment.
func svcUsersEnvDir(env []string) string {
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "TMPDIR="); ok {
			return v
		}
	}
	return ""
}

// svcUsersUnprivileged skips a test that needs the self-test when it runs as
// root, which the self-test refuses (SelfTestRefusesRoot checks that).
func svcUsersUnprivileged(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("the self-test refuses root")
	}
}

// svcUsersRun runs the script with sh in a folder of its own and returns its
// output and exit status; it also checks that the run left TMPDIR empty.
func svcUsersRun(t *testing.T, args ...string) (string, int) {
	t.Helper()
	env := svcUsersEnv(t)
	out, code := ahRun(t, svcUsersScript, t.TempDir(), env, args...)
	svcUsersEmpty(t, env)
	return out, code
}

// svcUsersEmpty fails the test when the run left a file in its TMPDIR.
func svcUsersEmpty(t *testing.T, env []string) {
	t.Helper()
	if ents, err := os.ReadDir(svcUsersEnvDir(env)); err != nil || len(ents) != 0 {
		t.Errorf("the run left something in TMPDIR: %v %v", ents, err)
	}
}

// svcUsersFlat returns the lines of s that start with a prefix, in order.
func svcUsersLines(s string, prefixes ...string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(l, p) }) {
			out = append(out, l)
		}
	}
	return out
}

var svcUsersKindLine = regexp.MustCompile(`^(finding|stop): ([A-Za-z0-9]+): `)

// svcUsersKinds returns the kinds of the finding and stop lines of a report.
func svcUsersKinds(report string) []string {
	var kinds []string
	for _, l := range svcUsersLines(report, "finding: ", "stop: ") {
		if m := svcUsersKindLine.FindStringSubmatch(l); m != nil && !slices.Contains(kinds, m[2]) {
			kinds = append(kinds, m[2])
		}
	}
	return kinds
}

// svcUsersCaseRun runs the case folder with the arguments of its args.txt and
// returns the report and the exit status.
func svcUsersCaseRun(t *testing.T, c string) (string, int) {
	t.Helper()
	if r, ok := svcUsersCaseRuns[c]; ok {
		return r.out, r.code
	}
	dir := filepath.Join(root(t), svcUsersDir, "self-test", c)
	args := []string{"--self-test", "--fixtures", dir}
	if data, err := os.ReadFile(filepath.Join(dir, "args.txt")); err == nil {
		args = append(args, strings.Fields(string(data))...)
	}
	out, code := svcUsersRun(t, args...)
	svcUsersCaseRuns[c] = svcUsersCaseResult{out, code}
	return out, code
}

// svcUsersCaseResult is the report and exit status of a run of a case; the
// cases are files of the repository, so a run's result is kept for the rest of
// the test run.
type svcUsersCaseResult struct {
	out  string
	code int
}

var svcUsersCaseRuns = map[string]svcUsersCaseResult{}

// svcUsersExpected returns the finding, stop and note lines and the exit line
// of a case's expected.txt.
func svcUsersExpected(t *testing.T, c string) (lines []string, exit string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), svcUsersDir, "self-test", c, "expected.txt"))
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

// svcUsersCheckCase runs one case and checks its exit status, its exact
// finding or stop lines, and that no other kind appears.
func svcUsersCheckCase(t *testing.T, sc svcUsersCase, c string) {
	t.Helper()
	svcUsersUnprivileged(t)
	out, code := svcUsersCaseRun(t, c)
	want := 1
	if sc.stop {
		want = 3
	}
	if code != want {
		t.Errorf("%s: exit %d, want %d\n%s", c, code, want, out)
	}
	if kinds := svcUsersKinds(out); !slices.Equal(kinds, []string{sc.kind}) {
		t.Errorf("%s: kinds %v, want only %s\n%s", c, kinds, sc.kind, out)
	}
	lines, exit := svcUsersExpected(t, c)
	if exit != fmt.Sprint(want) || !strings.HasSuffix(out, "\nexit: "+exit+"\n") {
		t.Errorf("%s: expected.txt says exit %q, the report ends %q", c, exit, out[max(0, len(out)-12):])
	}
	// The notes the clean report has too are not the case's.
	clean, err := os.ReadFile(filepath.Join(root(t), svcUsersDir, "self-test", "clean", "expected.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range svcUsersLines(out, "finding: ", "stop: ", "note: ") {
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

func TestAiHostSvcUsers(t *testing.T) {
	t.Run("SelfTestRefusesRoot", svcUsersSelfTestRefusesRoot)
	t.Run("CheckRefusesNonRoot", svcUsersCheckRefusesNonRoot)
	t.Run("CheckRefusesFixtureArgs", svcUsersCheckRefusesFixtureArgs)
	t.Run("CleanFixturePasses", svcUsersCleanFixturePasses)
	for _, sc := range svcUsersCases {
		t.Run(sc.name, func(t *testing.T) {
			for _, c := range sc.cases {
				svcUsersCheckCase(t, sc, c)
			}
		})
	}
	t.Run("NoPairIsANote", svcUsersNoPairIsANote)
	t.Run("AbsentFilesAreNotes", svcUsersAbsentFilesAreNotes)
	t.Run("AbsentSocketIsNoteUnlessRequired", svcUsersAbsentSocket)
	t.Run("PolkitReadAnswerMatchesDigest", svcUsersPolkitReadAnswer)
	t.Run("GlobalDropinIsANote", svcUsersGlobalDropinIsANote)
	t.Run("FixturesRefusals", svcUsersFixturesRefusals)
	t.Run("SelfTestCatchesBadCases", svcUsersSelfTestCatchesBadCases)
	t.Run("TreeListing", svcUsersTreeListing)
	t.Run("TreeListingIsJudged", svcUsersTreeListingIsJudged)
	t.Run("TreeNeverPrintsPasswordField", svcUsersTreeNeverPrintsPasswordField)
	t.Run("SocketUnitIsReadAsSystemdReadsIt", svcUsersSocketUnitIsReadAsSystemdReadsIt)
	t.Run("SocketUnitLinkIsNotRead", svcUsersSocketUnitLinkIsNotRead)
	t.Run("SocketDropInFolders", svcUsersSocketDropInFolders)
	t.Run("SocketAliases", svcUsersSocketAliases)
	t.Run("SocketUnitFolderLinkIsNotRead", svcUsersSocketUnitFolderLinkIsNotRead)
	t.Run("LinkedUnitPathIsSearched", svcUsersLinkedUnitPathIsSearched)
	t.Run("TreeRefusesFilesystemRoot", svcUsersTreeRefusesFilesystemRoot)
	t.Run("SelfTestWritesNothing", svcUsersSelfTestWritesNothing)
	t.Run("EveryKindHasACase", svcUsersEveryKindHasACase)
	t.Run("Source", svcUsersSource)
	t.Run("AgentRule", svcUsersAgentRule)
	t.Run("NoPrivateNames", svcUsersNoPrivateNames)
	t.Run("ShellSyntax", svcUsersShellSyntax)
	t.Run("ReadmeStepsMatchKinds", svcUsersReadmeSteps)
}

// svcUsersMyUid is the one line of the script that finds the user number.
const svcUsersMyUid = "my_uid() { id -u; }"

// svcUsersWithUid writes a copy of the script, in a folder of its own, whose my_uid
// prints the given number, and returns its path. The copy has no self-test
// folder beside it: what it must do before any read is refuse.
func svcUsersWithUid(t *testing.T, uid string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), svcUsersScript))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), svcUsersMyUid); n != 1 {
		t.Fatalf("the script has %d lines %q, want 1", n, svcUsersMyUid)
	}
	mod := strings.Replace(string(data), svcUsersMyUid, "my_uid() { printf '"+uid+"\\n'; }", 1)
	path := filepath.Join(t.TempDir(), "svc-users.sh")
	if err := os.WriteFile(path, []byte(mod), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// svcUsersRunCopy runs a script copy with sh, in a folder of its own.
func svcUsersRunCopy(t *testing.T, path string, args ...string) (string, int, []string) {
	t.Helper()
	env := svcUsersEnv(t)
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
func svcUsersSelfTestRefusesRoot(t *testing.T) {
	copyPath := svcUsersWithUid(t, "0")
	missing := filepath.Join(t.TempDir(), "no-such-folder")
	for _, args := range [][]string{
		{"--self-test"},
		{"--self-test", "--fixtures", missing},
		{"--self-test", "--tree", missing},
		{"--self-test", "--fixtures", missing, "--require-sockets"},
	} {
		out, code, env := svcUsersRunCopy(t, copyPath, args...)
		if code != 2 || !strings.Contains(out, "--self-test runs unprivileged") || strings.Contains(out, missing) || strings.Contains(out, "self-test: ") {
			t.Errorf("%v: exit %d\n%s", args, code, out)
		}
		svcUsersEmpty(t, env)
	}
	if os.Geteuid() == 0 {
		out, code := svcUsersRun(t, "--self-test")
		if code != 2 || !strings.Contains(out, "--self-test runs unprivileged") {
			t.Errorf("as root: exit %d\n%s", code, out)
		}
	}
}

// --check refuses a user who is not root before it reads anything.
func svcUsersCheckRefusesNonRoot(t *testing.T) {
	copyPath := svcUsersWithUid(t, "1000")
	for _, args := range [][]string{{"--check"}, {"--check", "--require-sockets"}, {"--check", "--polkit-read", strings.Repeat("ab", 32)}} {
		out, code, env := svcUsersRunCopy(t, copyPath, args...)
		if code != 2 || !strings.Contains(out, "--check runs as root: it reads /etc/shadow") || strings.Contains(out, "records") || strings.Contains(out, "== ") {
			t.Errorf("%v: exit %d\n%s", args, code, out)
		}
		svcUsersEmpty(t, env)
	}
}

// --check is run only with arguments that are refused: nothing is read for
// them, so the run's TMPDIR stays empty and no folder it names is reported.
func svcUsersCheckRefusesFixtureArgs(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-such-folder")
	hex63 := strings.Repeat("a", 63)
	for _, tc := range []struct {
		args []string
		msg  string
	}{
		{[]string{"--check", "--fixtures", missing}, "--fixtures and --tree go with --self-test only"},
		{[]string{"--check", "--tree", missing}, "--fixtures and --tree go with --self-test only"},
		{[]string{"--check", "--polkit-read", "xyz"}, "--polkit-read needs the SHA-256 of a rule file"},
		{[]string{"--check", "--polkit-read", hex63}, "--polkit-read needs the SHA-256 of a rule file"},
		{[]string{"--check", "--polkit-read", strings.ToUpper(strings.Repeat("ab", 32))}, "--polkit-read needs the SHA-256 of a rule file"},
		{[]string{"--check", "--polkit-read"}, "--polkit-read needs a value"},
		{[]string{"--check", "--self-test"}, "give one of --check and --self-test"},
		{[]string{"--self-test", "--check"}, "give one of --check and --self-test"},
		{[]string{"--check", "--bogus"}, "unknown argument"},
		{[]string{"--self-test", "--tree", missing, "--fixtures", missing}, "--tree goes alone with --self-test"},
		{[]string{"--self-test", "--tree", missing, "--require-sockets"}, "--tree goes alone with --self-test"},
		{[]string{"--self-test", "--require-sockets"}, "--require-sockets goes with --check, or with --fixtures in a self-test"},
		{[]string{"--self-test", "--polkit-read", strings.Repeat("ab", 32)}, "--polkit-read goes with --check, or with --fixtures in a self-test"},
		{[]string{"--fixtures", missing}, "usage:"},
		{nil, "usage:"},
	} {
		out, code := svcUsersRun(t, tc.args...)
		if code != 2 || !strings.Contains(out, tc.msg) || strings.Contains(out, missing) {
			t.Errorf("%v: exit %d, want 2 and %q\n%s", tc.args, code, tc.msg, out)
		}
	}
}

// svcUsersProc is a run of the script that has started: its folder and its
// environment were made on the test goroutine, and only wait judges it there.
type svcUsersProc struct {
	t    *testing.T
	env  []string
	out  bytes.Buffer
	err  error
	done chan struct{}
}

// svcUsersStart starts the script by a path relative to dir, with the shell of the
// tests, and returns at once. It makes the environment and starts the command
// on the test goroutine (t.TempDir and t.Fatal are for that goroutine alone);
// a goroutine only waits for the command. The run is waited for on every path,
// also when the test stops before it calls wait.
func svcUsersStart(t *testing.T, dir, rel string, args ...string) *svcUsersProc {
	t.Helper()
	p := &svcUsersProc{t: t, env: svcUsersEnv(t), done: make(chan struct{})}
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
func (p *svcUsersProc) wait() (string, int) {
	p.t.Helper()
	<-p.done
	svcUsersEmpty(p.t, p.env)
	if p.err == nil {
		return p.out.String(), 0
	}
	exit, ok := p.err.(*exec.ExitError)
	if !ok {
		p.t.Fatal(p.err)
	}
	return p.out.String(), exit.ExitCode()
}

// svcUsersRelative runs the script by a path relative to dir, with the shell of
// the tests.
func svcUsersRelative(t *testing.T, dir, rel string, args ...string) (string, int) {
	t.Helper()
	return svcUsersStart(t, dir, rel, args...).wait()
}

// svcUsersCaseFolders lists the case folders beside the script.
func svcUsersCaseFolders(t *testing.T) []string {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(root(t), svcUsersDir, "self-test"))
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

// svcUsersFull is the result of one run of the whole self-test, from the
// repository root by a relative path, with the kit's folder before and after.
type svcUsersFull struct {
	out           string
	code          int
	before, after []string
}

var svcUsersFullRun *svcUsersFull

// svcUsersFullSelfTest runs the whole self-test once for the test run: it is
// slow (a case is a run of the judges), and its result does not change.
func svcUsersFullSelfTest(t *testing.T) *svcUsersFull {
	t.Helper()
	svcUsersUnprivileged(t)
	if svcUsersFullRun == nil {
		dir := filepath.Join(root(t), svcUsersDir)
		r := &svcUsersFull{before: ahSnapshot(t, dir)}
		r.out, r.code = svcUsersRelative(t, root(t), svcUsersScript, "--self-test")
		r.after = ahSnapshot(t, dir)
		svcUsersFullRun = r
	}
	return svcUsersFullRun
}

// The clean case passes with no finding and no stop and prints its saved
// report; the whole self-test passes from the repository root by a relative
// path and from another folder, with one ok line for each case.
func svcUsersCleanFixturePasses(t *testing.T) {
	svcUsersUnprivileged(t)
	out, code := svcUsersCaseRun(t, "clean")
	want, err := os.ReadFile(filepath.Join(root(t), svcUsersDir, "self-test", "clean", "expected.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 || out != string(want) || !strings.Contains(out, "\nresult: clean: ") || !strings.HasSuffix(out, "findings: 0; stops: 0\nresult: clean: the service-user layout holds on this host, as far as this check looks\nexit: 0\n") {
		t.Errorf("the clean case: exit %d\n%s", code, out)
	}
	if kinds := svcUsersKinds(out); len(kinds) != 0 {
		t.Errorf("the clean case has kinds %v", kinds)
	}
	cases := svcUsersCaseFolders(t)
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
	other := svcUsersStart(t, t.TempDir(), filepath.Join(root(t), svcUsersScript), "--self-test")
	full := svcUsersFullSelfTest(t)
	check("from the repository root", full.out, full.code)
	out, code = other.wait()
	check("from another folder", out, code)
}

// A host with no project yet has no pair of accounts: that is a note, and the
// run is clean.
func svcUsersNoPairIsANote(t *testing.T) {
	svcUsersUnprivileged(t)
	out, code := svcUsersCaseRun(t, "no-pair")
	if code != 0 || !strings.Contains(out, "\nnote: no project pair (an ataniq-hNN and an ataniq-wNN) yet: root adds one when a project is added\n") || len(svcUsersKinds(out)) != 0 {
		t.Errorf("exit %d\n%s", code, out)
	}
}

// svcUsersNote runs a case whose only result is a note: the run is clean.
func svcUsersNote(t *testing.T, c, note string, args ...string) {
	t.Helper()
	svcUsersUnprivileged(t)
	dir := filepath.Join(root(t), svcUsersDir, "self-test", c)
	out, code := svcUsersRun(t, append([]string{"--self-test", "--fixtures", dir}, args...)...)
	if code != 0 || !strings.Contains(out, "\nnote: "+note+"\n") || len(svcUsersKinds(out)) != 0 || !strings.Contains(out, "\nresult: clean: ") {
		t.Errorf("%s: exit %d, want 0 and the note %q\n%s", c, code, note, out)
	}
}

// A daemon-only file that is not there yet (the anchor appears at the roster
// join, after S5) and the launcher's folders (it makes them) are notes.
func svcUsersAbsentFilesAreNotes(t *testing.T) {
	svcUsersNote(t, "daemon-only-file-absent", "/etc/ataniq/roster-anchor is absent: the anchor appears at the roster join, after S5")
	svcUsersNote(t, "launcher-state-absent", "/var/lib/ataniq-launcher is absent: the launcher makes it when it first starts")
}

// A socket that is not there yet is a note, and a stop with --require-sockets,
// which is all that differs between the two runs.
func svcUsersAbsentSocket(t *testing.T) {
	svcUsersUnprivileged(t)
	svcUsersNote(t, "absent-socket", "/run/ataniq-home/gate.sock is not there yet: it appears when its server first starts")
	dir := filepath.Join(root(t), svcUsersDir, "self-test", "absent-socket")
	out, code := svcUsersRun(t, "--self-test", "--fixtures", dir, "--require-sockets")
	if code != 3 || !strings.Contains(out, "\nstop: AbsentSocketIsNoteUnlessRequired: /run/ataniq-home/gate.sock is absent") || !strings.Contains(out, "\nresult: STOPPED: ") {
		t.Errorf("with --require-sockets: exit %d\n%s", code, out)
	}
	// With every socket there, the flag changes nothing.
	out, code = svcUsersRun(t, "--self-test", "--fixtures", filepath.Join(root(t), svcUsersDir, "self-test", "clean"), "--require-sockets")
	if code != 0 || strings.Contains(out, "stop: ") {
		t.Errorf("the clean case with --require-sockets: exit %d\n%s", code, out)
	}
}

var svcUsersPolkitSha = regexp.MustCompile(`--polkit-read ([0-9a-f]{64})`)

// --polkit-read answers for one exact digest: it turns that stop into a note;
// an answer for another digest leaves the stop; and it never makes the check
// accept a rule file that mentions an Ataniq account.
func svcUsersPolkitReadAnswer(t *testing.T) {
	svcUsersUnprivileged(t)
	dir := filepath.Join(root(t), svcUsersDir, "self-test", "polkit-unjudged-rule")
	out, code := svcUsersRun(t, "--self-test", "--fixtures", dir)
	m := svcUsersPolkitSha.FindStringSubmatch(out)
	if code != 3 || m == nil || !strings.Contains(out, "stop: PolkitUnjudgedRuleStops: ") {
		t.Fatalf("without an answer: exit %d\n%s", code, out)
	}
	sha := m[1]
	out, code = svcUsersRun(t, "--self-test", "--fixtures", dir, "--polkit-read", sha)
	if code != 0 || strings.Contains(out, "stop: ") || !strings.Contains(out, "\nnote: /etc/polkit-1/rules.d/60-other.rules (SHA-256 "+sha+") mentions org.freedesktop.systemd1, names no Ataniq account, and you read it") {
		t.Errorf("with the answer: exit %d\n%s", code, out)
	}
	// The answer is for that digest alone: one digit off, or twice (the
	// second for nothing), or another file's.
	other := sha[:63] + "0"
	if sha[63] == '0' {
		other = sha[:63] + "1"
	}
	out, code = svcUsersRun(t, "--self-test", "--fixtures", dir, "--polkit-read", other)
	if code != 3 || !strings.Contains(out, "stop: PolkitUnjudgedRuleStops: ") || !strings.Contains(out, "\nnote: --polkit-read "+other+" matches no polkit rule file that needs an answer\n") {
		t.Errorf("with another digest: exit %d\n%s", code, out)
	}
	out, code = svcUsersRun(t, "--self-test", "--fixtures", dir, "--polkit-read", other, "--polkit-read", sha)
	if code != 0 || strings.Contains(out, "stop: ") {
		t.Errorf("with two answers: exit %d\n%s", code, out)
	}
	grant := filepath.Join(root(t), svcUsersDir, "self-test", "polkit-manage-units-grant")
	out, code = svcUsersRun(t, "--self-test", "--fixtures", grant, "--polkit-read", strings.Repeat("c1", 32))
	if code != 1 || !strings.Contains(out, "finding: PolkitManageUnitsGrant: ") {
		t.Errorf("an answer for a rule that names an Ataniq account: exit %d\n%s", code, out)
	}
	// The answered case of the folder is the same run, from its args.txt.
	svcUsersNote(t, "polkit-read-answered", "/etc/polkit-1/rules.d/60-other.rules (SHA-256 "+strings.Repeat("d2", 32)+") mentions org.freedesktop.systemd1, names no Ataniq account, and you read it with --polkit-read", "--polkit-read", strings.Repeat("d2", 32))
}

// A global drop-in is a note: the launcher's allow-list is the launcher's own
// check.
func svcUsersGlobalDropinIsANote(t *testing.T) {
	svcUsersNote(t, "global-dropin-note", "a global drop-in applies to every service: /etc/systemd/system/service.d/20-extra.conf (the launcher's allow-list of drop-ins, N2 section 3.3, is for the launcher's own check)")
}

// The self-test, the one case and the tree listing write nothing: the kit's
// folder is unchanged and the run's TMPDIR stays empty.
func svcUsersSelfTestWritesNothing(t *testing.T) {
	svcUsersUnprivileged(t)
	dir := filepath.Join(root(t), svcUsersDir)
	full := svcUsersFullSelfTest(t)
	if !slices.Equal(full.before, full.after) {
		t.Error("the whole self-test changed deploy/ai-host/svc-users")
	}
	before := ahSnapshot(t, dir)
	svcUsersRun(t, "--self-test", "--fixtures", filepath.Join(dir, "self-test", "unparsed-line"))
	svcUsersRun(t, "--self-test", "--fixtures", filepath.Join(dir, "self-test", "clean"), "--require-sockets")
	svcUsersRun(t, "--self-test", "--tree", t.TempDir())
	if after := ahSnapshot(t, dir); !slices.Equal(before, after) {
		t.Error("the self-test changed deploy/ai-host/svc-users")
	}
}

// svcUsersKindTable returns the kinds of the script's table: number, finding or
// stop, name.
func svcUsersKindTable(t *testing.T) (numbers map[string]string, stops map[string]bool, order []string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), svcUsersScript))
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
func svcUsersEveryKindHasACase(t *testing.T) {
	svcUsersUnprivileged(t)
	_, stops, order := svcUsersKindTable(t)
	tripped := map[string]bool{}
	named := map[string]bool{"clean": true, "no-pair": true, "absent-socket": true, "daemon-only-file-absent": true, "launcher-state-absent": true, "polkit-read-answered": true, "global-dropin-note": true}
	for _, sc := range svcUsersCases {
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
			out, _ := svcUsersCaseRun(t, c)
			if !slices.Contains(svcUsersKinds(out), sc.kind) {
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
	for _, c := range svcUsersCaseFolders(t) {
		if !named[c] {
			t.Errorf("the case folder %s is named by no subtest", c)
		}
		for _, f := range []string{"expected.txt"} {
			if info, err := os.Lstat(filepath.Join(root(t), svcUsersDir, "self-test", c, f)); err != nil || !info.Mode().IsRegular() {
				t.Errorf("%s: %s is not a regular file", c, f)
			}
		}
		if c == "clean" {
			continue
		}
		if info, err := os.Lstat(filepath.Join(root(t), svcUsersDir, "self-test", c, "patch.txt")); err != nil || !info.Mode().IsRegular() {
			t.Errorf("%s: patch.txt is not a regular file", c)
		}
	}
}

// --- trees ----------------------------------------------------------------------

// svcUsersTree is a temporary tree that stands for / in --tree. Its root is
// short, so that a socket path inside it stays under 108 bytes.
type svcUsersTree struct {
	t    *testing.T
	root string
}

func newSvcUsersTree(t *testing.T) *svcUsersTree {
	t.Helper()
	dir, err := os.MkdirTemp("", "su")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return &svcUsersTree{t: t, root: dir}
}

func (tr *svcUsersTree) path(p string) string { return filepath.Join(tr.root, p) }

func (tr *svcUsersTree) dir(p string, mode os.FileMode) {
	tr.t.Helper()
	if err := os.MkdirAll(tr.path(p), 0o755); err != nil {
		tr.t.Fatal(err)
	}
	if err := os.Chmod(tr.path(p), mode); err != nil {
		tr.t.Fatal(err)
	}
}

func (tr *svcUsersTree) file(p, data string, mode os.FileMode) {
	tr.t.Helper()
	tr.dir(filepath.Dir(p), 0o755)
	if err := os.WriteFile(tr.path(p), []byte(data), mode); err != nil {
		tr.t.Fatal(err)
	}
	if err := os.Chmod(tr.path(p), mode); err != nil {
		tr.t.Fatal(err)
	}
}

func (tr *svcUsersTree) link(target, p string) {
	tr.t.Helper()
	tr.dir(filepath.Dir(p), 0o755)
	if err := os.Symlink(target, tr.path(p)); err != nil {
		tr.t.Fatal(err)
	}
}

func (tr *svcUsersTree) socket(p string, mode os.FileMode) {
	tr.t.Helper()
	tr.dir(filepath.Dir(p), 0o755)
	l, err := net.Listen("unix", tr.path(p))
	if err != nil {
		tr.t.Fatal(err)
	}
	tr.t.Cleanup(func() { l.Close() })
	if err := os.Chmod(tr.path(p), mode); err != nil {
		tr.t.Fatal(err)
	}
}

// svcUsersModeOctal is the mode as stat -c %a writes it: the permission bits
// and the setuid, setgid and sticky bits, in octal.
func svcUsersModeOctal(m os.FileMode) string {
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

const (
	svcUsersFakeHash   = "$6$fakesalt$FAKEHASHTEXTOFTHEHOLDER"
	svcUsersLockedHash = "!$6$lockedsalt$FAKELOCKEDHASHTEXT"
)

// svcUsersFill makes the tree the listing tests read: accounts (with a comment
// and a home folder that must not be printed), a shadow file with fake
// hashes, groups, subuid ranges, lingering, trust-root files and a link, a
// setgid folder, sockets, a unit folder, polkit rules and Yama.
func (tr *svcUsersTree) fill() {
	tr.file("etc/passwd", "root:x:0:0:Private Person,,,:/home/someone/root:/bin/bash\n"+
		"agent:x:1000:1000:Private Person,,,:/home/someone:/bin/bash\n"+
		"ataniq-home:x:990:990:the home:/var/lib/ataniq-home:/usr/bin/nologin\n"+
		"ataniqd:x:989:989::/var/lib/ataniqd:/usr/bin/nologin\n"+
		"ataniq-render-anchor-relay:x:978:978::/:/usr/bin/nologin\n"+
		"ataniq-render-egress:x:977:977::/:/usr/bin/nologin\n"+
		"ataniq-render:x:982:982::/:/usr/bin/nologin\n"+
		"ataniq-render-witness:x:981:981::/home/someone:/usr/bin/nologin\n"+
		"ataniq-h01:x:988:988::/nonexistent:/usr/bin/nologin\n"+
		"ataniq-w01:x:987:987::/nonexistent:/usr/bin/nologin\n", 0o644)
	tr.file("etc/shadow", "root:"+svcUsersFakeHash+"x:19000:0:99999:7:::\n"+
		"ataniq-home:"+svcUsersLockedHash+":19000::::::\n"+
		"ataniqd:*:19000::::::\n"+
		"ataniq-h01:"+svcUsersFakeHash+":19000::::::\n"+
		"ataniq-w01:!:19000::::::\n", 0o600)
	tr.file("etc/group", "root:x:0:\nagent:x:1000:\nataniqd:x:989:\nataniq-homegate:x:985:ataniqd\nataniq-launch:x:984:ataniqd,ataniq-h01\n", 0o644)
	tr.file("etc/subuid", "# a comment\nagent:100000:65536\n", 0o644)
	tr.file("etc/subgid", "agent:100000:65536\n", 0o644)
	tr.file("etc/login.defs", "# a comment\nSYS_UID_MIN\t\t  101\nSYS_UID_MAX   999\nSYS_UID_MAX 500\n", 0o644)
	tr.file("var/lib/systemd/linger/agent", "", 0o644)
	tr.file("var/lib/systemd/linger/ataniq-w01", "", 0o644)
	tr.file("usr/lib/ataniq/ataniqd", "daemon bytes", 0o755)
	tr.file("usr/lib/ataniq/ataniq-home", "home bytes", 0o4755)
	tr.file("usr/lib/ataniq/sub/extra", "extra bytes", 0o664)
	tr.link("ataniqd", "usr/lib/ataniq/evil")
	tr.file("etc/ataniq/launcher/instances/"+svcUsersInst+".conf", "authority "+svcUsersInst+strings.Repeat("0", 48)+"\nincarnation 00112233445566778899aabbccddeeff\nincarnation  bad\nauthority\n", 0o644)
	tr.file("etc/ataniq/launcher/digests", strings.Repeat("11", 32)+"  ataniqd\nnot a digest line\n"+strings.Repeat("22", 32)+"  ataniq-home\n", 0o644)
	tr.file("etc/ataniq/launcher/projects", "", 0o644)
	tr.file("etc/ataniq/desks", "", 0o640)
	tr.dir("run/ataniq-home", os.ModeSetgid|0o750)
	tr.socket("run/ataniq-home/gate.sock", 0o660)
	tr.dir("run/ataniq-launcher", 0o700)
	tr.dir("run/ataniq-render", 0o750)
	tr.dir("run/ataniq-render-operator", 0o711)
	tr.dir("run/ataniq/"+svcUsersInst+"/holder/"+svcUsersStem+"/ctl", os.ModeSetgid|0o750)
	tr.file("run/ataniq/"+svcUsersInst+"/holder/"+svcUsersStem+"/peer", "peer", 0o440)
	tr.dir("run/ataniq/"+svcUsersInst+"/hook/"+svcUsersStem, os.ModeSetgid|0o750)
	tr.dir("run/ataniq/"+svcUsersInst+"/hook/bad name", 0o755)
	tr.socket("run/ataniq/"+svcUsersInst+"/admin.sock", 0o600)
	tr.file("etc/systemd/system/ataniq-launcher.service", "[Service]\n", 0o644)
	tr.file("etc/systemd/system/ataniq-m2-"+strings.Repeat("a", 32)+"-holder.service.d/override.conf", "[Service]\n", 0o644)
	tr.link("../ataniq-launcher.service", "etc/systemd/system/sockets.target.wants/ataniq-launcher.service")
	tr.link("/run/systemd/transient/ataniq-m2-"+strings.Repeat("b", 32)+"-holder.service", "etc/systemd/system/multi-user.target.wants/other.service")
	tr.file("etc/systemd/system/service.d/10-limits.conf", "[Service]\n", 0o644)
	tr.file("etc/systemd/system/ataniqd-desk.socket", "[Unit]\nDescription=x\n\n[Socket]\nListenStream=/run/ataniq/"+svcUsersInst+"/desk/desk.sock\nSocketUser=root\nSocketGroup = ataniq-desk\nSocketMode=\n\n[Install]\nWantedBy=sockets.target\nSocketMode=0600\n", 0o644)
	tr.file("run/systemd/transient/ataniq-m2-"+strings.Repeat("c", 32)+"-holder.service", "[Service]\n", 0o644)
	tr.file("run/systemd/transient/ataniq-m2-"+strings.Repeat("c", 32)+"-workload.service", "[Service]\n", 0o644)
	tr.file("run/systemd/transient/ataniq-m2-not-ours.service", "[Service]\n", 0o644)
	tr.file("etc/polkit-1/rules.d/50-both.rules", "polkit.addRule(function(a, s) { if (a.id == \"org.freedesktop.systemd1.manage-units\" && s.user == \"ataniq-desk-owner\") return polkit.Result.YES; });\n", 0o644)
	tr.file("usr/share/polkit-1/rules.d/10-systemd.rules", "// org.freedesktop.systemd1 only\n", 0o644)
	tr.file("usr/share/polkit-1/rules.d/20-other.rules", "// nothing\n", 0o644)
	tr.file("proc/sys/kernel/yama/ptrace_scope", "2\n", 0o644)
}

// svcUsersListing runs --tree on the tree and returns its lines.
func svcUsersListing(t *testing.T, tr *svcUsersTree) (string, []string) {
	t.Helper()
	svcUsersUnprivileged(t)
	out, code := svcUsersRun(t, "--self-test", "--tree", tr.root)
	if code != 0 {
		t.Fatalf("--tree: exit %d\n%s", code, out)
	}
	return out, strings.Split(strings.TrimSuffix(out, "\n"), "\n")
}

// svcUsersWant fails the test for each wanted line the listing lacks.
func svcUsersWant(t *testing.T, lines []string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !slices.Contains(lines, w) {
			t.Errorf("the listing lacks the line %q", w)
		}
	}
}

func svcUsersSha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// The tree listing is the listing --check would make if the tree were /: its
// stat records agree with os.Lstat, a link is not followed, and the other
// records say what the tree holds.
func svcUsersTreeListing(t *testing.T) {
	tr := newSvcUsersTree(t)
	tr.fill()
	out, lines := svcUsersListing(t, tr)
	stats := 0
	paths := map[string]bool{}
	for _, l := range lines {
		f := strings.SplitN(l, " ", 6)
		if f[0] != "stat" {
			continue
		}
		stats++
		paths[f[5]] = true
		if f[1] == "missing" {
			if _, err := os.Lstat(tr.path(f[5])); err == nil {
				t.Errorf("%s: listed as missing, and it is there", f[5])
			}
			continue
		}
		info, err := os.Lstat(tr.path(f[5]))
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
		want := fmt.Sprintf("%s %d %d %s", kind, sys.Uid, sys.Gid, svcUsersModeOctal(info.Mode()))
		if got := strings.Join(f[1:5], " "); got != want {
			t.Errorf("%s: listed %q, Lstat says %q", f[5], got, want)
		}
	}
	// Every ancestor of a listed path is listed, and so is each path the
	// judge reads.
	for p := range paths {
		for d := filepath.Dir(p); d != "/"; d = filepath.Dir(d) {
			if !paths[d] {
				t.Errorf("%s is listed, but not its folder %s", p, d)
			}
		}
	}
	if !paths["/"] || stats < 30 {
		t.Errorf("only %d stat records:\n%s", stats, out)
	}
	for _, p := range []string{
		"/usr/lib/ataniq/evil", "/usr/lib/ataniq/sub/extra", "/usr/lib/ataniq/ataniq-home", "/run/ataniq-home", "/run/ataniq-home/gate.sock",
		"/run/ataniq/" + svcUsersInst + "/admin.sock", "/run/ataniq/" + svcUsersInst + "/holder/" + svcUsersStem + "/ctl",
		"/run/ataniq/" + svcUsersInst + "/holder/" + svcUsersStem + "/peer", "/run/ataniq/" + svcUsersInst + "/hook/" + svcUsersStem,
		"/etc/ataniq/desks", "/etc/ataniq/roster-anchor", "/var/lib/ataniq-launcher", "/etc/systemd/system/ataniqd-desk.socket",
		"/var/lib/ataniq-render", "/var/lib/ataniq-render-witness",
		"/run/ataniq-render", "/run/ataniq-render-operator", "/run/ataniq-render-witness",
	} {
		if !paths[p] {
			t.Errorf("no stat record for %s", p)
		}
	}
	for _, p := range []string{"/usr/lib/ataniq/evil"} {
		if !strings.Contains(out, "stat l ") || !strings.Contains(out, " "+p+"\n") {
			t.Errorf("%s is not listed as a link", p)
		}
	}
	svcUsersWant(t, lines,
		"instance "+svcUsersInst,
		"passwd root:0:0:/bin/bash",
		"passwd ataniq-h01:988:988:/usr/bin/nologin",
		"passwd ataniq-render:982:982:/usr/bin/nologin",
		"passwd ataniq-render-witness:981:981:/usr/bin/nologin",
		"passwd ataniq-render-anchor-relay:978:978:/usr/bin/nologin", "pwhome ataniq-render-anchor-relay root",
		"passwd ataniq-render-egress:977:977:/usr/bin/nologin", "pwhome ataniq-render-egress root",
		"pwhome ataniq-render root", "pwhome ataniq-render-witness other",
		"pwclass ataniq-home hash", "pwclass ataniqd star", "pwclass ataniq-h01 hash", "pwclass ataniq-w01 bang",
		"group ataniq-launch:984:ataniqd,ataniq-h01",
		"subuid agent:100000:65536", "subgid agent:100000:65536",
		"logindefs SYS_UID_MIN 101", "logindefs SYS_UID_MAX 999",
		"linger agent", "linger ataniq-w01",
		"digest "+svcUsersSha("daemon bytes")+" ataniqd",
		"digest "+svcUsersSha("home bytes")+" ataniq-home",
		"digest "+svcUsersSha("extra bytes")+" sub/extra",
		"pinned "+strings.Repeat("11", 32)+" ataniqd", "pinned "+strings.Repeat("22", 32)+" ataniq-home", "pinbad 2",
		"instkey authority "+svcUsersInst+strings.Repeat("0", 48), "instkey incarnation 00112233445566778899aabbccddeeff",
		"instkey incarnation ?bad", "instkey authority -",
		"unit f /etc/systemd/system/ataniq-launcher.service",
		"unit d /etc/systemd/system/ataniq-m2-"+strings.Repeat("a", 32)+"-holder.service.d",
		"unit f /etc/systemd/system/ataniqd-desk.socket",
		"unit l /etc/systemd/system/multi-user.target.wants/other.service -> /run/systemd/transient/ataniq-m2-"+strings.Repeat("b", 32)+"-holder.service",
		"unit f /run/systemd/transient/ataniq-m2-not-ours.service",
		"globaldropin /etc/systemd/system/service.d/10-limits.conf",
		"sockunit ListenStream /run/ataniq/"+svcUsersInst+"/desk/desk.sock", "sockunit SocketUser root", "sockunit SocketGroup ataniq-desk", "sockunit SocketMode -",
		"polkit "+svcUsersSha("polkit.addRule(function(a, s) { if (a.id == \"org.freedesktop.systemd1.manage-units\" && s.user == \"ataniq-desk-owner\") return polkit.Result.YES; });\n")+" 1 1 /etc/polkit-1/rules.d/50-both.rules",
		"polkit "+svcUsersSha("// org.freedesktop.systemd1 only\n")+" 1 0 /usr/share/polkit-1/rules.d/10-systemd.rules",
		"polkit "+svcUsersSha("// nothing\n")+" 0 0 /usr/share/polkit-1/rules.d/20-other.rules",
		"badname /run/ataniq/"+svcUsersInst+"/hook/bad?name",
		"yama 2",
	)
	// The launcher's own transient units are left out, and the link in a
	// wants folder of the launcher (not to an ataniq-m2 name) is listed by name.
	for _, bad := range []string{strings.Repeat("c", 32), "Private Person", "/home/someone", "the home", "sockunit SocketMode 0600", "WantedBy"} {
		if strings.Contains(out, bad) {
			t.Errorf("the listing holds %q", bad)
		}
	}
	svcUsersWant(t, lines, "unit l /etc/systemd/system/sockets.target.wants/ataniq-launcher.service -> ../ataniq-launcher.service")
}

// svcUsersCaseFiles writes a case folder with the given files.
func svcUsersCaseFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// --fixtures takes a host.txt or a patch.txt, never both, never a link, and a
// patch must apply: each line it removes matches the clean listing exactly once.
func svcUsersFixturesRefusals(t *testing.T) {
	svcUsersUnprivileged(t)
	host, err := os.ReadFile(filepath.Join(root(t), svcUsersDir, "self-test", "clean", "host.txt"))
	if err != nil {
		t.Fatal(err)
	}
	link := t.TempDir()
	real := filepath.Join(t.TempDir(), "host.txt")
	if err := os.WriteFile(real, host, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(link, "host.txt")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		dir  string
		msg  string
	}{
		{"both", svcUsersCaseFiles(t, map[string]string{"host.txt": string(host), "patch.txt": "+ yama 2\n"}), "give host.txt or patch.txt, never both"},
		{"neither", svcUsersCaseFiles(t, map[string]string{"expected.txt": "x\n"}), "the case has neither host.txt nor patch.txt"},
		{"link", link, "host.txt is a link; a fixture file must be a regular file of its case"},
		{"removes a line that is not there", svcUsersCaseFiles(t, map[string]string{"patch.txt": "- yama 7\n"}), "the line to remove matches clean/host.txt 0 times, not once: yama 7"},
		{"neither plus nor minus", svcUsersCaseFiles(t, map[string]string{"patch.txt": "yama 7\n"}), "a patch line is neither - LINE nor + LINE: yama 7"},
		{"a missing folder", filepath.Join(t.TempDir(), "none"), "--fixtures must name a folder"},
	} {
		out, code := svcUsersRun(t, "--self-test", "--fixtures", tc.dir)
		if code != 2 || !strings.Contains(out, tc.msg) {
			t.Errorf("%s: exit %d, want 2 and %q\n%s", tc.name, code, tc.msg, out)
		}
	}
	// A patch with blank and # lines applies; it is applied in memory, so the
	// folder holds nothing but its patch afterwards.
	dir := svcUsersCaseFiles(t, map[string]string{"patch.txt": "# a comment\n\n- yama 2\n+ yama 3\n"})
	out, code := svcUsersRun(t, "--self-test", "--fixtures", dir)
	if code != 0 || !strings.Contains(out, "  | yama 3\n") || strings.Contains(out, "  | yama 2\n") {
		t.Errorf("a patch: exit %d\n%s", code, out)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Errorf("the case folder holds %d entries after the run", len(ents))
	}
}

// The self-test fails a case that is not what it says: a copy of the kit with
// one bad case beside the clean one reports it, and exits 1.
func svcUsersSelfTestCatchesBadCases(t *testing.T) {
	svcUsersUnprivileged(t)
	work := t.TempDir()
	script, err := os.ReadFile(filepath.Join(root(t), svcUsersScript))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "svc-users.sh"), script, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(work, "self-test", "clean"), os.DirFS(filepath.Join(root(t), svcUsersDir, "self-test", "clean"))); err != nil {
		t.Fatal(err)
	}
	run := func(extra map[string]string) (string, int) {
		bad := filepath.Join(work, "self-test", "bad")
		os.RemoveAll(bad)
		if err := os.Mkdir(bad, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, data := range extra {
			if err := os.WriteFile(filepath.Join(bad, name), []byte(data), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		env := svcUsersEnv(t)
		cmd := exec.Command(testShPath, filepath.Join(work, "svc-users.sh"), "--self-test")
		cmd.Dir = work
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		svcUsersEmpty(t, env)
		if err == nil {
			return string(out), 0
		}
		exit, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		return string(out), exit.ExitCode()
	}
	if out, code := run(map[string]string{"patch.txt": "# no change\n", "expected.txt": "findings: 0; stops: 0\nresult: clean: the service-user layout holds on this host, as far as this check looks\nexit: 0\n"}); code != 0 {
		t.Fatalf("a good case fails: exit %d\n%s", code, out)
	}
	for _, tc := range []struct {
		name  string
		files map[string]string
		msg   string
	}{
		{"a report that differs", map[string]string{"patch.txt": "- yama 2\n+ yama 1\n", "expected.txt": "findings: 0; stops: 0\nresult: clean: the service-user layout holds on this host, as far as this check looks\nexit: 0\n"}, "self-test: FAIL bad: the report differs from expected.txt"},
		{"a word of args.txt that is not allowed", map[string]string{"patch.txt": "# no change\n", "args.txt": "--user agent\n", "expected.txt": "x\n"}, "self-test: FAIL bad: args.txt may hold only --require-sockets and --polkit-read SHA256"},
		{"a polkit answer that is not a digest", map[string]string{"patch.txt": "# no change\n", "args.txt": "--polkit-read abc\n", "expected.txt": "x\n"}, "self-test: FAIL bad: args.txt may hold only"},
		{"no expected.txt", map[string]string{"patch.txt": "# no change\n"}, "self-test: FAIL bad: expected.txt is missing"},
		{"a patch that does not apply", map[string]string{"patch.txt": "- yama 9\n", "expected.txt": "x\n"}, "self-test: FAIL bad: the line to remove matches clean/host.txt 0 times"},
	} {
		out, code := run(tc.files)
		if code != 1 || !strings.Contains(out, tc.msg) || strings.Contains(out, "self-test: ok, ") {
			t.Errorf("%s: exit %d, want 1 and %q\n%s", tc.name, code, tc.msg, out)
		}
	}
}

// The listing the collector makes is one the judges read: a tree's listing,
// saved as the host.txt of a case, is judged without a stop on its shape, and
// what the tree holds is found.
func svcUsersTreeListingIsJudged(t *testing.T) {
	tr := newSvcUsersTree(t)
	tr.fill()
	out, _ := svcUsersListing(t, tr)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "host.txt"), []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	report, code := svcUsersRun(t, "--self-test", "--fixtures", dir)
	if code != 3 {
		t.Errorf("exit %d, want 3 (the tree has a name that cannot be listed and a polkit rule to read)\n%s", code, report)
	}
	kinds := svcUsersKinds(report)
	for _, bad := range []string{"ListingLineUnparsed", "ListingRecordMissing", "DuplicateName", "UnreadableInput"} {
		if slices.Contains(kinds, bad) {
			t.Errorf("the judges stop on the collector's listing: %s\n%s", bad, report)
		}
	}
	for _, want := range []string{"BadEntryName", "PolkitManageUnitsGrant", "PolkitUnjudgedRuleStops", "M2UnitFileOnDisk", "M2Alias", "SymlinkedTrustRoot", "DigestMismatch", "ServiceAccountHasPassword", "InstanceFileWithoutIncarnation", "DeskSocketNotFromManager", "LingerOn"} {
		if !slices.Contains(kinds, want) {
			t.Errorf("the judgement of the tree lacks %s:\n%s", want, report)
		}
	}
}

// svcUsersSockunitJudged runs the judges on the clean listing with its sockunit
// records replaced by the sockunit and badline sockunit records of a tree's
// listing (the tree's own files are the test user's, so the rest of its
// listing is not judged), and returns the report and the exit status.
func svcUsersSockunitJudged(t *testing.T, listing []string) (string, int) {
	t.Helper()
	host, err := os.ReadFile(filepath.Join(root(t), svcUsersDir, "self-test", "clean", "host.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range strings.Split(strings.TrimSuffix(string(host), "\n"), "\n") {
		if !strings.HasPrefix(l, "sockunit ") {
			out = append(out, l)
		}
	}
	for _, l := range listing {
		if strings.HasPrefix(l, "sockunit ") || strings.HasPrefix(l, "badline sockunit ") {
			out = append(out, l)
		}
	}
	dir := svcUsersCaseFiles(t, map[string]string{"host.txt": strings.Join(out, "\n") + "\n"})
	return svcUsersRun(t, "--self-test", "--fixtures", dir)
}

// The [Socket] section of the desk socket unit is read as systemd reads it:
// blanks and tabs at either end of a line are stripped, so an indented
// ListenStream or a tab-indented SocketMode is listed, and judged; blank and
// comment lines are skipped; and a line of the section that is not KEY=VALUE,
// that continues on the next line, or a section header that is not closed, is a
// badline, a stop.
func svcUsersSocketUnitIsReadAsSystemdReadsIt(t *testing.T) {
	svcUsersUnprivileged(t)
	const unit = "etc/systemd/system/ataniqd-desk.socket"
	const sock = "/run/ataniq/" + svcUsersInst + "/desk/desk.sock"
	tr := newSvcUsersTree(t)
	tr.fill()
	tr.file(unit, "[Unit]\nDescription=x\n\n[Socket]\nListenStream="+sock+"\n  ListenStream=/tmp/open.sock\n"+
		"SocketUser=root\nSocketGroup=ataniq-desk\n\tSocketMode=0666  \nSocketMode=0660\nFileDescriptorName=ataniq-desk\nBind-IPv6Only=both\nListen2=x\n; a comment\n  # another\n\n"+
		" [Install] \n  WantedBy=sockets.target\n", 0o644)
	out, lines := svcUsersListing(t, tr)
	svcUsersWant(t, lines, "sockunit ListenStream "+sock, "sockunit ListenStream /tmp/open.sock", "sockunit SocketMode 0666", "sockunit SocketMode 0660",
		"sockunit Bind-IPv6Only both", "sockunit Listen2 x")
	if strings.Contains(out, "badline sockunit") || strings.Contains(out, "WantedBy") {
		t.Errorf("a readable unit has a badline, or its [Install] section is listed:\n%s", out)
	}
	report, code := svcUsersSockunitJudged(t, lines)
	if code != 1 {
		t.Errorf("exit %d, want 1\n%s", code, report)
	}
	for _, want := range []string{
		"\nfinding: DeskSocketNotFromManager: the unit ataniqd-desk.socket sets ListenStream=/tmp/open.sock, not ListenStream=" + sock + "\n",
		"\nfinding: DeskSocketNotFromManager: the unit ataniqd-desk.socket sets SocketMode=0666, not SocketMode=0660\n",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("the judgement lacks %q:\n%s", want, report)
		}
	}
	for _, tc := range []struct{ name, text string }{
		{"a line with no equals sign", "ListenStream=" + sock + "\n  junk\n"},
		{"a line that continues", "ListenStream=" + sock + "\nSocketMode=0660 \\\n"},
		{"a key that is not a key", "ListenStream=" + sock + "\n=0660\n"},
		{"a key that starts with a digit", "ListenStream=" + sock + "\n1Mode=0660\n"},
		{"a header that is not closed", "ListenStream=" + sock + "\n[Install\n"},
	} {
		tr := newSvcUsersTree(t)
		tr.fill()
		tr.file(unit, "[Socket]\n"+tc.text, 0o644)
		out, lines := svcUsersListing(t, tr)
		var bad []string
		for _, l := range lines {
			if strings.HasPrefix(l, "badline sockunit ") {
				bad = append(bad, l)
			}
		}
		if len(bad) != 1 {
			t.Errorf("%s: the listing has %d sockunit badlines, want one\n%s", tc.name, len(bad), out)
		}
		report, code := svcUsersSockunitJudged(t, lines)
		if code != 3 || !strings.Contains(report, "\nstop: UnreadableInput: the check could not read or parse /etc/systemd/system/ataniqd-desk.socket (line ") {
			t.Errorf("%s: exit %d, want a stop\n%s", tc.name, code, report)
		}
	}
}

// A desk socket unit that is a link is not read, whether the link leads to a
// file in the tree or outside it: the listing shows the link and prints nothing
// of the file. The judges fail such a host for the link alone.
func svcUsersSocketUnitLinkIsNotRead(t *testing.T) {
	svcUsersUnprivileged(t)
	const unit = "/etc/systemd/system/ataniqd-desk.socket"
	const planted = "planted-value"
	const text = "[Socket]\nListenStream=/run/" + planted + "\n" + planted + " and no equals sign\n"
	inside := newSvcUsersTree(t)
	inside.fill()
	inside.file("etc/elsewhere/desk.socket", text, 0o644)
	outside := newSvcUsersTree(t)
	outside.fill()
	target := filepath.Join(t.TempDir(), "desk.socket")
	if err := os.WriteFile(target, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		tr     *svcUsersTree
		target string
	}{
		{"a relative link in the tree", inside, "../../elsewhere/desk.socket"},
		{"an absolute link out of the tree", outside, target},
	} {
		// fill wrote the unit as a file, and link replaces none.
		if err := os.Remove(tc.tr.path(unit)); err != nil {
			t.Fatal(err)
		}
		tc.tr.link(tc.target, unit)
		if data, err := os.ReadFile(tc.tr.path(unit)); err != nil || string(data) != text {
			t.Fatalf("%s: the link does not lead to the planted file: %v", tc.name, err)
		}
		out, lines := svcUsersListing(t, tc.tr)
		svcUsersWant(t, lines, "unit l "+unit+" -> "+tc.target)
		if got := svcUsersLines(out, "sockunit ", "badline sockunit"); len(got) != 0 {
			t.Errorf("%s: the unit was read through the link: %q", tc.name, got)
		}
		if strings.Contains(out, planted) {
			t.Errorf("%s: the listing holds text of the file:\n%s", tc.name, out)
		}

		// The clean host with the tree's records of the unit in place of its own.
		host, err := os.ReadFile(filepath.Join(root(t), svcUsersDir, "self-test", "clean", "host.txt"))
		if err != nil {
			t.Fatal(err)
		}
		ofUnit := func(l string) bool {
			return strings.HasPrefix(l, "sockunit ") || strings.HasPrefix(l, "badline sockunit") ||
				strings.HasPrefix(l, "stat ") && strings.HasSuffix(l, " "+unit) ||
				strings.HasPrefix(l, "unit ") && strings.Contains(l+" ", " "+unit+" ")
		}
		judged := slices.DeleteFunc(strings.Split(strings.TrimSuffix(string(host), "\n"), "\n"), ofUnit)
		for _, l := range lines {
			if ofUnit(l) {
				judged = append(judged, l)
			}
		}
		report, code := svcUsersRun(t, "--self-test", "--fixtures", svcUsersCaseFiles(t, map[string]string{"host.txt": strings.Join(judged, "\n") + "\n"}))
		want, _ := svcUsersExpected(t, "desk-socket-unit-link")
		if got := svcUsersLines(report, "finding: ", "stop: "); code != 1 || !slices.Equal(got, want) {
			t.Errorf("%s: exit %d, want 1 and the findings\n got  %q\n want %q", tc.name, code, got, want)
		}
	}
}

// svcUsersUnitsJudged runs the judges on the clean listing with the unit and
// globaldropin records of a tree's listing added (the tree's own files are the
// test user's, so the rest of its listing is not judged), and returns the
// report and the exit status.
func svcUsersUnitsJudged(t *testing.T, listing []string) (string, int) {
	t.Helper()
	host, err := os.ReadFile(filepath.Join(root(t), svcUsersDir, "self-test", "clean", "host.txt"))
	if err != nil {
		t.Fatal(err)
	}
	out := append(strings.Split(strings.TrimSuffix(string(host), "\n"), "\n"), svcUsersTreeRecords(listing)...)
	dir := svcUsersCaseFiles(t, map[string]string{"host.txt": strings.Join(out, "\n") + "\n"})
	return svcUsersRun(t, "--self-test", "--fixtures", dir)
}

// svcUsersTreeRecords returns the unit, globaldropin, badname and badline find
// records of a tree's listing.
func svcUsersTreeRecords(lines []string) []string {
	var got []string
	for _, l := range lines {
		if strings.HasPrefix(l, "unit ") || strings.HasPrefix(l, "globaldropin ") || strings.HasPrefix(l, "badname ") || strings.HasPrefix(l, "badline find") {
			got = append(got, l)
		}
	}
	return got
}

// systemd applies the drop-ins of the folder socket.d, directly in a unit
// search path, to every socket unit, and those of ataniqd-.socket.d and
// ataniq-.socket.d to the sockets whose names start so. The listing has a
// record for each: a *.conf file or link (not one to /dev/null) under socket.d
// is a globaldropin, socket.d that is a link is a unit record, the prefix folders
// are unit records; one that is lower down gives none. The judges report each.
func svcUsersSocketDropInFolders(t *testing.T) {
	svcUsersUnprivileged(t)
	const finding = "finding: DeskSocketNotFromManager: "
	const everySocket = "which could change what the desk and launcher sockets set"
	for _, d := range []string{"/etc/systemd/system", "/usr/lib/systemd/system"} {
		rel := strings.TrimPrefix(d, "/")
		for _, tc := range []struct {
			name  string
			build func(tr *svcUsersTree)
			want  []string // the records
			found []string // the findings
		}{
			{"a socket.d with a .conf", func(tr *svcUsersTree) { tr.file(rel+"/socket.d/10-x.conf", "[Socket]\n", 0o644) },
				[]string{"globaldropin " + d + "/socket.d/10-x.conf"},
				[]string{finding + d + "/socket.d/10-x.conf is a drop-in of every socket unit of the host, " + everySocket}},
			{"a socket.d with no .conf", func(tr *svcUsersTree) {
				tr.dir(rel+"/socket.d", 0o755)
				tr.file(rel+"/socket.d/README", "x", 0o644)
				tr.file(rel+"/socket.d/10-x.conf.bak", "x", 0o644)
			}, nil, nil},
			{"a .conf that is a link to /dev/null", func(tr *svcUsersTree) { tr.link("/dev/null", rel+"/socket.d/10-x.conf") }, nil, nil},
			{"a .conf that is a link to a file", func(tr *svcUsersTree) {
				tr.link("/srv/units/x.conf", rel+"/socket.d/10-x.conf")
			}, []string{"globaldropin " + d + "/socket.d/10-x.conf"},
				[]string{finding + d + "/socket.d/10-x.conf is a drop-in of every socket unit of the host, " + everySocket}},
			{"a socket.d that is a link", func(tr *svcUsersTree) {
				tr.link("/srv/units/socket.d", rel+"/socket.d")
			}, []string{"unit l " + d + "/socket.d -> /srv/units/socket.d"},
				[]string{finding + d + "/socket.d is a link, and the check reads nothing through a link: the drop-ins of every socket unit in it cannot be judged"}},
			{"a socket.d with a .conf and a name of the layout", func(tr *svcUsersTree) {
				tr.file(rel+"/socket.d/ataniq-x.conf", "[Socket]\n", 0o644)
			}, []string{"globaldropin " + d + "/socket.d/ataniq-x.conf", "unit f " + d + "/socket.d/ataniq-x.conf"},
				[]string{finding + d + "/socket.d/ataniq-x.conf is a drop-in of every socket unit of the host, " + everySocket}},
		} {
			t.Run(strings.ReplaceAll(rel, "/", "-")+": "+tc.name, func(t *testing.T) {
				tr := newSvcUsersTree(t)
				tr.dir(rel, 0o755)
				tc.build(tr)
				_, lines := svcUsersListing(t, tr)
				got := svcUsersTreeRecords(lines)
				if !slices.Equal(got, tc.want) {
					t.Errorf("records\n got  %q\n want %q", got, tc.want)
				}
				report, code := svcUsersUnitsJudged(t, lines)
				wantCode := 0
				if len(tc.found) > 0 {
					wantCode = 1
				}
				if gotF := svcUsersLines(report, "finding: ", "stop: "); code != wantCode || !slices.Equal(gotF, tc.found) {
					t.Errorf("exit %d, want %d, and the findings\n got  %q\n want %q", code, wantCode, gotF, tc.found)
				}
			})
		}
	}

	t.Run("run-systemd-transient", func(t *testing.T) {
		tr := newSvcUsersTree(t)
		tr.file("run/systemd/transient/socket.d/10-x.conf", "[Socket]\n", 0o644)
		tr.file("run/systemd/transient/service.d/10-x.conf", "[Service]\n", 0o644)
		_, lines := svcUsersListing(t, tr)
		want := []string{"globaldropin /run/systemd/transient/socket.d/10-x.conf"}
		if got := svcUsersTreeRecords(lines); !slices.Equal(got, want) {
			t.Errorf("records\n got  %q\n want %q", got, want)
		}
		report, code := svcUsersUnitsJudged(t, lines)
		wantF := []string{finding + "/run/systemd/transient/socket.d/10-x.conf is a drop-in of every socket unit of the host, " + everySocket}
		if got := svcUsersLines(report, "finding: ", "stop: "); code != 1 || !slices.Equal(got, wantF) {
			t.Errorf("exit %d, want 1, and the findings\n got  %q\n want %q", code, got, wantF)
		}
	})

	// A socket.d one level down is no drop-in folder of the search path.
	t.Run("a socket.d one level deeper", func(t *testing.T) {
		tr := newSvcUsersTree(t)
		tr.file("etc/systemd/system/sub/socket.d/10-x.conf", "[Socket]\n", 0o644)
		tr.link("/srv/units/socket.d", "etc/systemd/system/other/socket.d")
		_, lines := svcUsersListing(t, tr)
		if got := svcUsersTreeRecords(lines); len(got) != 0 {
			t.Errorf("records %q, want none", got)
		}
		report, code := svcUsersUnitsJudged(t, lines)
		if got := svcUsersLines(report, "finding: ", "stop: "); code != 0 || len(got) != 0 {
			t.Errorf("exit %d, findings %q, want none", code, got)
		}
	})

	t.Run("the two prefix folders", func(t *testing.T) {
		tr := newSvcUsersTree(t)
		tr.dir("etc/systemd/system/ataniqd-.socket.d", 0o755)
		tr.dir("usr/lib/systemd/system/ataniq-.socket.d", 0o755)
		_, lines := svcUsersListing(t, tr)
		want := []string{"unit d /etc/systemd/system/ataniqd-.socket.d", "unit d /usr/lib/systemd/system/ataniq-.socket.d"}
		if got := svcUsersTreeRecords(lines); !slices.Equal(got, want) {
			t.Errorf("records\n got  %q\n want %q", got, want)
		}
		report, code := svcUsersUnitsJudged(t, lines)
		wantF := []string{
			finding + "/etc/systemd/system/ataniqd-.socket.d is a drop-in folder of every socket unit whose name starts with ataniqd-, which could change what the desk socket sets",
			finding + "/usr/lib/systemd/system/ataniq-.socket.d is a drop-in folder of every socket unit whose name starts with ataniq-, which could change what the launcher socket sets",
		}
		if got := svcUsersLines(report, "finding: ", "stop: "); code != 1 || !slices.Equal(got, wantF) {
			t.Errorf("exit %d, want 1, and the findings\n got  %q\n want %q", code, got, wantF)
		}
	})

	// A socket.d on another filesystem is searched like the rest, and judged by
	// what is in it: tf_find does not stay on one filesystem (no -xdev). A test
	// cannot mount, so the script is read.
	t.Run("tf_find has no -xdev", func(t *testing.T) {
		data, err := os.ReadFile(filepath.Join(root(t), svcUsersScript))
		if err != nil {
			t.Fatal(err)
		}
		_, body, ok := strings.Cut(string(data), "\ntf_find() {\n")
		if !ok {
			t.Fatal("no function tf_find in the script")
		}
		body, _, _ = strings.Cut(body, "\n}\n")
		if strings.Contains(body, "-xdev") || strings.Contains(body, "-mount") {
			t.Errorf("tf_find stays on one filesystem: a socket.d that is a mount point would not be searched\n%s", body)
		}
	})

	// A global drop-in for services stays a note.
	t.Run("a service.d with a .conf is a note", func(t *testing.T) {
		tr := newSvcUsersTree(t)
		tr.file("etc/systemd/system/service.d/20-x.conf", "[Service]\n", 0o644)
		_, lines := svcUsersListing(t, tr)
		report, code := svcUsersUnitsJudged(t, lines)
		if code != 0 || !strings.Contains(report, "\nnote: a global drop-in applies to every service: /etc/systemd/system/service.d/20-x.conf ") {
			t.Errorf("exit %d, want 0 and the note\n%s", code, report)
		}
	})
}

// A link named *.socket directly in a search path, with one of the two socket
// units as a part of its target, can be a second name of the unit: systemd
// applies the drop-ins of that name to the unit too. The listing has a record
// for it and the judges report it, in any search path; a link in a wants folder
// is none, and neither is one named otherwise or to a name that only ends so.
func svcUsersSocketAliases(t *testing.T) {
	svcUsersUnprivileged(t)
	const finding = "finding: DeskSocketNotFromManager: "
	const tail = ": systemd applies the drop-ins of that name to the unit too"
	const desk, launcher = "ataniqd-desk.socket", "ataniq-launcher.socket"
	for _, tc := range []struct {
		name  string
		link  [][2]string // target, path
		want  []string    // the records
		found []string    // the findings
	}{
		{"an alias of the desk socket in each of three paths", [][2]string{
			{"/etc/systemd/system/" + desk, "etc/systemd/system/other.socket"},
			{"/etc/systemd/system/" + desk, "usr/lib/systemd/system/other.socket"},
			{"/etc/systemd/system/" + desk, "run/systemd/transient/other.socket"},
		}, []string{
			"unit l /etc/systemd/system/other.socket -> /etc/systemd/system/" + desk,
			"unit l /usr/lib/systemd/system/other.socket -> /etc/systemd/system/" + desk,
			"unit l /run/systemd/transient/other.socket -> /etc/systemd/system/" + desk,
		}, []string{
			finding + "/etc/systemd/system/other.socket is a second name (an alias) of " + desk + tail,
			finding + "/usr/lib/systemd/system/other.socket is a second name (an alias) of " + desk + tail,
			finding + "/run/systemd/transient/other.socket is a second name (an alias) of " + desk + tail,
		}},
		{"an alias of the launcher socket in each of three paths", [][2]string{
			{"/etc/systemd/system/" + launcher, "etc/systemd/system/other.socket"},
			{"/etc/systemd/system/" + launcher, "usr/lib/systemd/system/other.socket"},
			{"/etc/systemd/system/" + launcher, "run/systemd/transient/other.socket"},
		}, []string{
			"unit l /etc/systemd/system/other.socket -> /etc/systemd/system/" + launcher,
			"unit l /usr/lib/systemd/system/other.socket -> /etc/systemd/system/" + launcher,
			"unit l /run/systemd/transient/other.socket -> /etc/systemd/system/" + launcher,
		}, []string{
			finding + "/etc/systemd/system/other.socket is a second name (an alias) of " + launcher + tail,
			finding + "/usr/lib/systemd/system/other.socket is a second name (an alias) of " + launcher + tail,
			finding + "/run/systemd/transient/other.socket is a second name (an alias) of " + launcher + tail,
		}},
		{"a relative target, and one with /. at its end", [][2]string{
			{desk, "etc/systemd/system/a.socket"},
			{"../system/" + desk + "/.", "etc/systemd/system/b.socket"},
		}, []string{
			"unit l /etc/systemd/system/a.socket -> " + desk,
			"unit l /etc/systemd/system/b.socket -> ../system/" + desk + "/.",
		}, []string{
			finding + "/etc/systemd/system/a.socket is a second name (an alias) of " + desk + tail,
			finding + "/etc/systemd/system/b.socket is a second name (an alias) of " + desk + tail,
		}},
		{"an alias named ataniq-x.socket", [][2]string{{"/etc/systemd/system/" + desk, "etc/systemd/system/ataniq-x.socket"}},
			[]string{"unit l /etc/systemd/system/ataniq-x.socket -> /etc/systemd/system/" + desk},
			[]string{finding + "/etc/systemd/system/ataniq-x.socket is a second name (an alias) of " + desk + tail}},
		{"the launcher socket as a link to the desk socket", [][2]string{{desk, "usr/lib/systemd/system/" + launcher}},
			[]string{"unit l /usr/lib/systemd/system/" + launcher + " -> " + desk},
			[]string{finding + "/usr/lib/systemd/system/" + launcher + " is a second name (an alias) of " + desk + tail}},
		{"an alias named like a managed unit has both findings", [][2]string{{"/etc/systemd/system/" + desk, "etc/systemd/system/ataniq-m2-x.socket"}},
			[]string{"unit l /etc/systemd/system/ataniq-m2-x.socket -> /etc/systemd/system/" + desk},
			[]string{
				finding + "/etc/systemd/system/ataniq-m2-x.socket is a second name (an alias) of " + desk + tail,
				"finding: M2Alias: /etc/systemd/system/ataniq-m2-x.socket is a link named like a managed unit (to /etc/systemd/system/" + desk + ")",
			}},
		{"links that are no alias", [][2]string{
			{"../" + desk, "etc/systemd/system/sub.wants/other.socket"},
			{"../" + desk, "etc/systemd/system/sub.wants/ataniq-x.socket"},
			{"/etc/systemd/system/" + desk, "etc/systemd/system/other.service"},
			{"/nowhere/x" + desk, "etc/systemd/system/other.socket"},
		}, []string{
			"unit l /etc/systemd/system/sub.wants/ataniq-x.socket -> ../" + desk,
			"unit l /etc/systemd/system/other.socket -> /nowhere/x" + desk,
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := newSvcUsersTree(t)
			for _, l := range tc.link {
				tr.link(l[0], l[1])
			}
			_, lines := svcUsersListing(t, tr)
			got := svcUsersTreeRecords(lines)
			slices.Sort(got)
			want := slices.Clone(tc.want)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("records\n got  %q\n want %q", got, want)
			}
			report, code := svcUsersUnitsJudged(t, lines)
			wantCode := 0
			if len(tc.found) > 0 {
				wantCode = 1
			}
			gotF := svcUsersLines(report, "finding: ", "stop: ")
			slices.Sort(gotF)
			wantF := slices.Clone(tc.found)
			slices.Sort(wantF)
			if code != wantCode || !slices.Equal(gotF, wantF) {
				t.Errorf("exit %d, want %d, and the findings\n got  %q\n want %q", code, wantCode, gotF, wantF)
			}
		})
	}
}

// The desk socket unit is not read through /etc/systemd or /etc/systemd/system
// when that folder is a link: the listing holds no sockunit record and nothing
// of the file. And a host whose unit folder is a link, or belongs to another
// account, fails for the folder alone, with the unit's records left out.
func svcUsersSocketUnitFolderLinkIsNotRead(t *testing.T) {
	svcUsersUnprivileged(t)
	const planted = "planted-value"
	const text = "[Socket]\nListenStream=/run/" + planted + "\n" + planted + " and no equals sign\n"
	host, err := os.ReadFile(filepath.Join(root(t), svcUsersDir, "self-test", "clean", "host.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{"/etc/systemd", "/etc/systemd/system"} {
		t.Run(strings.ReplaceAll(strings.TrimPrefix(folder, "/"), "/", "-"), func(t *testing.T) {
			tr := newSvcUsersTree(t)
			tr.fill()
			tr.file("etc/systemd/system/ataniqd-desk.socket", text, 0o644)
			// The folder is moved, and a link stands in its place.
			rel := strings.TrimPrefix(folder, "/")
			moved := "srv/moved-" + strings.ReplaceAll(rel, "/", "-")
			tr.dir("srv", 0o755)
			if err := os.Rename(tr.path(rel), tr.path(moved)); err != nil {
				t.Fatal(err)
			}
			back, err := filepath.Rel(filepath.Dir(rel), moved)
			if err != nil {
				t.Fatal(err)
			}
			tr.link(back, rel)
			if data, err := os.ReadFile(tr.path("etc/systemd/system/ataniqd-desk.socket")); err != nil || string(data) != text {
				t.Fatalf("the link does not lead to the planted file: %v", err)
			}
			out, lines := svcUsersListing(t, tr)
			if got := svcUsersLines(out, "sockunit ", "badline sockunit"); len(got) != 0 {
				t.Errorf("the unit was read through the link: %q", got)
			}
			if strings.Contains(out, planted) {
				t.Errorf("the listing holds text of the file:\n%s", out)
			}
			var st string
			for _, l := range lines {
				if strings.HasPrefix(l, "stat ") && strings.HasSuffix(l, " "+folder) {
					st = l
				}
			}
			if !strings.HasPrefix(st, "stat l ") {
				t.Fatalf("the listing has no link record of %s: %q", folder, st)
			}

			// The clean host, with the folder's record as a link, and as a folder of
			// another account, and without the unit's own records.
			for _, tc := range []struct{ name, stat, want string }{
				{"a link", "stat l 0 0 777 " + folder, "finding: DeskSocketNotFromManager: " + folder + " is a link, and the check reads no unit through a link"},
				{"a folder of another account", "stat d 1000 1000 755 " + folder, "finding: DeskSocketNotFromManager: " + folder + " is owned by uid 1000, not by root"},
				{"a regular file", "stat f 0 0 644 " + folder, "finding: DeskSocketNotFromManager: " + folder + " is a regular file, not a folder"},
				{"a folder others can write", "stat d 0 0 757 " + folder, "finding: DeskSocketNotFromManager: " + folder + " is writable by its group or by others (mode 757)"},
			} {
				var judged []string
				for _, l := range strings.Split(strings.TrimSuffix(string(host), "\n"), "\n") {
					switch {
					case strings.HasPrefix(l, "sockunit "):
					case strings.HasPrefix(l, "stat ") && strings.HasSuffix(l, " "+folder):
						judged = append(judged, tc.stat)
					default:
						judged = append(judged, l)
					}
				}
				report, code := svcUsersRun(t, "--self-test", "--fixtures", svcUsersCaseFiles(t, map[string]string{"host.txt": strings.Join(judged, "\n") + "\n"}))
				if got := svcUsersLines(report, "finding: ", "stop: "); code != 1 || !slices.Equal(got, []string{tc.want}) {
					t.Errorf("%s: exit %d, want 1 and the finding\n got  %q\n want %q", tc.name, code, got, []string{tc.want})
				}
			}
		})
	}

	// The unit is not read either when a folder above it or the unit can be
	// written by its group or by others (the owner is tested on a real host alone,
	// the files of a tree belong to the test user).
	for _, tc := range []struct {
		name, path string
		mode       os.FileMode
	}{
		{"nothing changed", "", 0},
		{"/etc/systemd writable by its group", "etc/systemd", 0o775},
		{"/etc/systemd/system writable by others", "etc/systemd/system", 0o757},
		{"the unit writable by others", "etc/systemd/system/ataniqd-desk.socket", 0o666},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := newSvcUsersTree(t)
			tr.fill()
			tr.file("etc/systemd/system/ataniqd-desk.socket", text, 0o644)
			if tc.path != "" {
				if err := os.Chmod(tr.path(tc.path), tc.mode); err != nil {
					t.Fatal(err)
				}
			}
			out, _ := svcUsersListing(t, tr)
			got := svcUsersLines(out, "sockunit ", "badline sockunit")
			if (tc.path == "") != (len(got) > 0) || strings.Contains(strings.Join(got, "\n"), "badline") != (tc.path == "") {
				t.Errorf("sockunit records %q", got)
			}
			if tc.path != "" && strings.Contains(out, planted) {
				t.Errorf("the listing holds text of the file:\n%s", out)
			}
		})
	}
}

// Systemd searches a unit path that is itself a link, and so does the listing:
// what lies below it has its records under the path of the search path, and a
// name there that cannot be listed gives a badname record of that path.
func svcUsersLinkedUnitPathIsSearched(t *testing.T) {
	svcUsersUnprivileged(t)
	const d = "/usr/local/lib/systemd/system"
	const to = "../../../../etc/elsewhere/units"
	tr := newSvcUsersTree(t)
	tr.file("etc/elsewhere/units/socket.d/10-x.conf", "[Socket]\n", 0o644)
	tr.file("etc/elsewhere/units/service.d/10-x.conf", "[Service]\n", 0o644)
	tr.dir("etc/elsewhere/units/ataniqd-desk.socket.d", 0o755)
	tr.file("etc/elsewhere/units/ataniq-m2-x.service", "[Service]\n", 0o644)
	tr.link(to, strings.TrimPrefix(d, "/"))
	_, lines := svcUsersListing(t, tr)
	got := svcUsersTreeRecords(lines)
	want := []string{
		"globaldropin " + d + "/socket.d/10-x.conf",
		"globaldropin " + d + "/service.d/10-x.conf",
		"unit d " + d + "/ataniqd-desk.socket.d",
		"unit f " + d + "/ataniq-m2-x.service",
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("records\n got  %q\n want %q", got, want)
	}

	// A name with a blank below the link gives the badname record of the path.
	bad := newSvcUsersTree(t)
	bad.file("etc/elsewhere/units/ataniq x.service", "[Service]\n", 0o644)
	bad.link(to, strings.TrimPrefix(d, "/"))
	out, lines := svcUsersListing(t, bad)
	if got := svcUsersTreeRecords(lines); !slices.Equal(got, []string{"badname " + d}) {
		t.Errorf("records %q, want only badname %s\n%s", got, d, out)
	}
}

// The password field of an account never reaches the output: only its class.
func svcUsersTreeNeverPrintsPasswordField(t *testing.T) {
	tr := newSvcUsersTree(t)
	tr.fill()
	out, lines := svcUsersListing(t, tr)
	for _, bad := range []string{svcUsersFakeHash, svcUsersLockedHash, "fakesalt", "FAKEHASH", "lockedsalt", "FAKELOCKED", "$6$", "19000", "99999"} {
		if strings.Contains(out, bad) {
			t.Errorf("the listing holds %q:\n%s", bad, out)
		}
	}
	svcUsersWant(t, lines, "pwclass ataniq-home hash", "pwclass ataniq-h01 hash")
	// An unreadable shadow file is a missing class, not an error.
	if err := os.Remove(tr.path("etc/shadow")); err != nil {
		t.Fatal(err)
	}
	out, lines = svcUsersListing(t, tr)
	svcUsersWant(t, lines, "pwclass ataniq-home missing", "pwclass ataniqd missing")
	if strings.Contains(out, "x:19000") {
		t.Errorf("the listing holds a shadow line:\n%s", out)
	}
}

// --tree refuses the filesystem root, by any spelling, and a name that is not
// a folder; it reads nothing of / for them.
func svcUsersTreeRefusesFilesystemRoot(t *testing.T) {
	svcUsersUnprivileged(t)
	toRoot := filepath.Join(t.TempDir(), "to-root")
	if err := os.Symlink("/", toRoot); err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{"/", "//", "/.", "/tmp/..", toRoot, toRoot + "/"} {
		out, code := svcUsersRun(t, "--self-test", "--tree", arg)
		if code != 2 || !strings.Contains(out, "--tree must not be the filesystem root") || strings.Contains(out, "passwd ") {
			t.Errorf("--tree %s: exit %d\n%s", arg, code, out)
		}
	}
	for _, arg := range []string{filepath.Join(t.TempDir(), "missing"), os.Args[0]} {
		out, code := svcUsersRun(t, "--self-test", "--tree", arg)
		if code != 2 || !strings.Contains(out, "--tree must name a folder") {
			t.Errorf("--tree %s: exit %d\n%s", arg, code, out)
		}
	}
	out, code := svcUsersRun(t, "--self-test", "--fixtures", "/")
	if code != 2 || !strings.Contains(out, "--fixtures must not be the filesystem root") {
		t.Errorf("--fixtures /: exit %d\n%s", code, out)
	}
}
