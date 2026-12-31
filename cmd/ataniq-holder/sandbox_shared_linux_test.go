//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadsandbox/assert"
)

// The project and the names of the canary under test. The project carries the
// reserved prefix.
const (
	canaryProject    = "throwaway-one"
	canaryLayoutRole = "throwaway-one-lead"
	canaryRoleText   = "throwaway-one/lead"
)

// leadHasRunAbsent asks by the folder's handle and follows no link.
func TestLeadHasRunAbsent(t *testing.T) {
	dir := t.TempDir()
	if absent, err := leadHasRunAbsent(dir); err != nil || !absent {
		t.Fatalf("an empty folder: %v %v", absent, err)
	}
	if _, err := markLeadHasRun(dir); err != nil {
		t.Fatal(err)
	}
	if absent, err := leadHasRunAbsent(dir); err != nil || absent {
		t.Errorf("a folder with the mark: %v %v", absent, err)
	}
	linked := t.TempDir()
	if err := os.Symlink(filepath.Join(t.TempDir(), "gone"), filepath.Join(linked, leadHasRunMark)); err != nil {
		t.Fatal(err)
	}
	if absent, err := leadHasRunAbsent(linked); err != nil || absent {
		t.Errorf("a dangling link at the mark's name: %v %v", absent, err)
	}
	if _, err := leadHasRunAbsent(filepath.Join(dir, "absent")); err == nil {
		t.Error("a missing folder is not an error")
	}
}

// The launcher makes the mark before it starts the session, and a launch whose
// mark cannot be made starts nothing.
func TestLauncherMakesTheMarkFirst(t *testing.T) {
	var order []string
	l := &sessionLauncher{
		mark: func() error { order = append(order, "mark"); return nil },
		start: func(session.Config) (*session.Session, error) {
			order = append(order, "start")
			return nil, syscall.ENOENT
		},
	}
	if _, err := l.Launch([]string{"x"}); err == nil {
		t.Fatal("a failed session start was not an error")
	}
	if strings.Join(order, " ") != "mark start" {
		t.Errorf("the order was %q", order)
	}
	started := false
	l = &sessionLauncher{
		mark:  func() error { return errors.New("sample failure") },
		start: func(session.Config) (*session.Session, error) { started = true; return nil, nil },
	}
	if _, err := l.Launch([]string{"x"}); err == nil || !strings.Contains(err.Error(), "cannot be made") {
		t.Errorf("a launch with no mark: %v", err)
	}
	if started || l.called {
		t.Error("the session was started with no mark")
	}
}

// The mark is made exclusively and by the folder's handle: anything already at
// its name is the mark of an earlier start, and a link is never followed.
func TestMarkLeadHasRun(t *testing.T) {
	dir := t.TempDir()
	if first, err := markLeadHasRun(dir); err != nil || !first {
		t.Fatalf("the first mark: %v %v", first, err)
	}
	if first, err := markLeadHasRun(dir); err != nil || first {
		t.Fatalf("the second mark: %v %v", first, err)
	}
	linked := t.TempDir()
	target := filepath.Join(t.TempDir(), "target")
	if err := os.Symlink(target, filepath.Join(linked, leadHasRunMark)); err != nil {
		t.Fatal(err)
	}
	if first, err := markLeadHasRun(linked); err != nil || first {
		t.Errorf("a link at the mark's name: %v %v", first, err)
	}
	if _, err := os.Lstat(target); err == nil {
		t.Error("the link was followed")
	}
	if _, err := markLeadHasRun(filepath.Join(dir, "absent")); err == nil {
		t.Error("a missing folder is not an error")
	}
}

// The control-group check: alone only when the group lists this process and
// nothing else and has no child group; anything unreadable proves nothing.
func TestAloneInControlGroup(t *testing.T) {
	self := os.Getpid()
	build := func(t *testing.T, cgroupLine, procs string, child bool) (string, string) {
		root := t.TempDir()
		proc, cg := filepath.Join(root, "proc"), filepath.Join(root, "cg")
		os.MkdirAll(filepath.Join(proc, "self"), 0o755)
		if cgroupLine != "" {
			os.WriteFile(filepath.Join(proc, "self", "cgroup"), []byte(cgroupLine), 0o644)
		}
		dir := filepath.Join(cg, "unit")
		os.MkdirAll(dir, 0o755)
		if procs != "" {
			os.WriteFile(filepath.Join(dir, "cgroup.procs"), []byte(procs), 0o644)
		}
		if child {
			os.Mkdir(filepath.Join(dir, "sub"), 0o755)
		}
		return proc, cg
	}
	me := strconv.Itoa(self) + "\n"
	tests := []struct {
		name, line, procs string
		child, want       bool
	}{
		{"alone", "0::/unit\n", me, false, true},
		{"alone, after a v1 line", "1:name=x:/y\n0::/unit\n", me, false, true},
		{"another process", "0::/unit\n", me + "1\n", false, false},
		{"only another process", "0::/unit\n", "1\n", false, false},
		{"a child group", "0::/unit\n", me, true, false},
		{"no v2 line", "1:name=x:/unit\n", me, false, false},
		{"a deleted group", "0::/unit (deleted)\n", me, false, false},
		{"a relative group", "0::unit\n", me, false, false},
		{"no cgroup file", "", me, false, false},
		{"no procs file", "0::/unit\n", "", false, false},
		{"an unreadable procs line", "0::/unit\n", "x\n", false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			proc, cg := build(t, tc.line, tc.procs, tc.child)
			if got := aloneInControlGroup(proc, cg, self); got != tc.want {
				t.Errorf("alone %v, want %v", got, tc.want)
			}
		})
	}
}

// The holder's answer to assertion 9: only for the layout role, only while the
// lock file at the path is the file it has open.
func TestHeldRoleLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lead.lock")
	f, err := session.TakeRoleLock(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	l := heldRoleLock{fd: int(f.Fd()), path: path, layoutRole: canaryLayoutRole}
	if held, err := l.Held(canaryLayoutRole); err != nil || !held {
		t.Errorf("the layout role: %v %v", held, err)
	}
	if held, err := l.Held(canaryRoleText); err != nil || held {
		t.Errorf("the daemon's role text: %v %v", held, err)
	}
	// Still held by this holder after the question, and by no one else.
	if _, err := session.TakeRoleLock(path); !errors.Is(err, session.ErrRoleLocked) {
		t.Errorf("a second taker: %v", err)
	}
	// Another file at the path is not the lock that is held.
	os.Remove(path)
	if held, err := l.Held(canaryLayoutRole); err != nil || held {
		t.Errorf("a removed lock file: %v %v", held, err)
	}
	os.WriteFile(path, nil, 0o600)
	if held, err := l.Held(canaryLayoutRole); err != nil || held {
		t.Errorf("another lock file: %v %v", held, err)
	}
}

// The adapter's Stop relies on the session's grace being the stop rule's.
func TestSessionGraceIsTheStopRules(t *testing.T) {
	if session.DefaultStopGrace != assert.StopTermWait {
		t.Errorf("the session's grace is %v and the stop rule's %v", session.DefaultStopGrace, assert.StopTermWait)
	}
}

// A reason on stderr is one bounded line of plain text.
func TestDiagnostic(t *testing.T) {
	if got := diagnostic("a\nb\x1b[1m\x7f"); got != "a?b?[1m?" {
		t.Errorf("%q", got)
	}
	if got := diagnostic(strings.Repeat("x", 3*maxDiagnostic)); len(got) > maxDiagnostic+3 || !strings.HasSuffix(got, "...") {
		t.Errorf("a long reason is %d bytes", len(got))
	}
}

// A folder is below a root only as a clean, real path: the root itself, a
// folder beside it that shares its prefix, a path with a link or a dot-dot on
// it and a missing folder are not.
func TestRealBelow(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "root")
	for _, dir := range []string{filepath.Join(root, "a", "b"), filepath.Join(base, "root-other")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(root, "a"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, dir string
		want      bool
	}{
		{"a folder below", root + "/a/b", true},
		{"the root itself", root, false},
		{"a folder that shares the prefix", base + "/root-other", false},
		{"a path that is not clean", root + "/a/../a/b", false},
		{"a link on the path", root + "/link/b", false},
		{"a missing folder", root + "/absent", false},
	} {
		if got := realBelow(tc.dir, root); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The state file of a start that succeeded keeps what it held, takes the
// profile and the notes of the start, and names a waiver only when one was
// applied.
func TestStartedState(t *testing.T) {
	st := sandboxstart.Started{ProfileVersion: 3, ProfileDigest: "d", Notes: []string{"sample note"}, Waiver: "sample waiver text"}
	file := startedState(stateFile{Role: canaryRoleText}, st)
	if file.Role != canaryRoleText || !file.SandboxStarted || file.ProfileVersion != 3 || file.ProfileDigest != "d" ||
		len(file.StartNotes) != 1 || file.StartNotes[0] != "sample note" {
		t.Errorf("state %+v", file)
	}
	if file.Waiver != "" {
		t.Errorf("waiver %q with none applied", file.Waiver)
	}
	st.Waived = true
	if file = startedState(stateFile{}, st); file.Waiver != st.Waiver {
		t.Errorf("waiver %q with one applied", file.Waiver)
	}
}
