//go:build linux && ataniq_devlaunch

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/hostlayout"
	"ataniq/internal/inject/osc7501"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/injectbridge"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/screenrec"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/unitid"
)

// The tests of the dev launch build's capture part (managed_capture_linux.go):
// its rules on the switch and the folders, on a test root, and its run in a
// released managed start of the serve rig. Root's uid is the test user's, so
// that the test can make root's files.

// withCapture sets the capture's settings for the test.
func withCapture(t *testing.T, s captureSettings) {
	old := captureConfig
	captureConfig = s
	t.Cleanup(func() { captureConfig = old })
}

// capDir makes dir and its missing parents with mode.
func capDir(t *testing.T, dir string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, mode); err != nil {
		t.Fatal(err)
	}
}

// capFile writes a file with mode.
func capFile(t *testing.T, p string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(p, []byte("on\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

// capRoot is a test root that is its own real path.
func capRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// switchOn makes root's switch of key under root, as the rules want it, and
// returns the switch's path.
func switchOn(t *testing.T, root, key string) string {
	t.Helper()
	sw := hostJoin(root, hostlayout.Current().RecordingSwitchDir)
	capDir(t, sw, 0o755)
	capDir(t, filepath.Join(sw, captureSwitchFolder), 0o755)
	p := filepath.Join(sw, captureSwitchFolder, key)
	capFile(t, p, 0o644)
	return p
}

// projectFolder makes the recordings folder and the project's folder of key
// under root, as the rules want them, and returns the project's folder.
func projectFolder(t *testing.T, root, key string) string {
	t.Helper()
	recs := hostJoin(root, hostlayout.Current().RecordingsDir)
	capDir(t, recs, 0o755)
	p := filepath.Join(recs, key)
	capDir(t, p, os.ModeSetgid|0o750)
	return p
}

// TestManagedCaptureConstants: the names and rules the recording kit step
// reads.
func TestManagedCaptureConstants(t *testing.T) {
	if captureSwitchFolder != "capture" || captureFolderName != "capture" || captureFolderMode != 0o700 || captureFolderOwner != "holder" {
		t.Errorf("the capture's names and rules are %q, %q, %o, %q", captureSwitchFolder, captureFolderName, captureFolderMode, captureFolderOwner)
	}
	if !slices.ContainsFunc(managedParts, func(p managedPart) bool { return p.name == "capture" }) {
		t.Error("the dev launch build has no capture part")
	}
}

// TestManagedCaptureSwitch: only a regular file of root's, writable by no
// group and no other user, in root's folders of the same rule, at the
// project key in the folder capture of the switch folder, is on.
func TestManagedCaptureSwitch(t *testing.T) {
	lay := hostlayout.Current()
	self := uint32(os.Geteuid())
	for _, c := range []struct {
		name string
		edit func(t *testing.T, sw, file string)
		key  string
		uid  uint32
		on   bool
	}{
		{name: "on", on: true},
		{name: "missing", edit: func(t *testing.T, sw, file string) { os.Remove(file) }},
		{name: "a link to a switch", edit: func(t *testing.T, sw, file string) {
			other := filepath.Join(filepath.Dir(file), "other")
			capFile(t, other, 0o644)
			os.Remove(file)
			if err := os.Symlink(other, file); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "group-writable", edit: func(t *testing.T, sw, file string) { os.Chmod(file, 0o664) }},
		{name: "writable by others", edit: func(t *testing.T, sw, file string) { os.Chmod(file, 0o646) }},
		{name: "a folder", edit: func(t *testing.T, sw, file string) { os.Remove(file); capDir(t, file, 0o755) }},
		{name: "a capture folder that is a link", edit: func(t *testing.T, sw, file string) {
			real := filepath.Join(sw, "real")
			if err := os.Rename(filepath.Join(sw, captureSwitchFolder), real); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(real, filepath.Join(sw, captureSwitchFolder)); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a group-writable capture folder", edit: func(t *testing.T, sw, file string) { os.Chmod(filepath.Dir(file), 0o775) }},
		{name: "a switch folder writable by others", edit: func(t *testing.T, sw, file string) { os.Chmod(sw, 0o757) }},
		{name: "not root's", uid: self + 1},
		{name: "a key that names a parent", key: ".."},
		{name: "a key with a slash", key: "a/b"},
		{name: "no key", key: "-"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := capRoot(t)
			file := switchOn(t, root, "demo")
			if c.edit != nil {
				c.edit(t, hostJoin(root, lay.RecordingSwitchDir), file)
			}
			key := "demo"
			switch c.key {
			case "":
			case "-":
				key = ""
			default:
				key = c.key
			}
			uid := self
			if c.uid != 0 {
				uid = c.uid
			}
			if got := captureSwitchOn(root, lay.RecordingSwitchDir, key, uid); got != c.on {
				t.Errorf("the switch is on %v, want %v", got, c.on)
			}
		})
	}
}

// TestManagedCaptureFolder: the capture folder is made, mode 0700, below a
// recordings folder of root's and a project's folder of the holder's, and a
// wrong folder on the way is refused with nothing made.
func TestManagedCaptureFolder(t *testing.T) {
	lay := hostlayout.Current()
	self := uint32(os.Geteuid())
	type paths struct{ recs, proj, capture string }
	for _, c := range []struct {
		name string
		edit func(t *testing.T, p paths)
		uid  uint32
		ok   bool
	}{
		{name: "made", ok: true},
		{name: "there", edit: func(t *testing.T, p paths) { capDir(t, p.capture, 0o700) }, ok: true},
		{name: "a recordings folder that is missing", edit: func(t *testing.T, p paths) { os.RemoveAll(p.recs) }},
		{name: "a recordings folder that is a link", edit: func(t *testing.T, p paths) {
			real := p.recs + "-real"
			if err := os.Rename(p.recs, real); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(real, p.recs); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a group-writable recordings folder", edit: func(t *testing.T, p paths) { os.Chmod(p.recs, 0o775) }},
		{name: "a recordings folder that is not root's", uid: self + 1},
		{name: "a project's folder that is missing", edit: func(t *testing.T, p paths) { os.Remove(p.proj) }},
		{name: "a project's folder that is a link", edit: func(t *testing.T, p paths) {
			real := filepath.Join(p.recs, "real")
			if err := os.Rename(p.proj, real); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(real, p.proj); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a group-writable project's folder", edit: func(t *testing.T, p paths) { os.Chmod(p.proj, 0o770) }},
		{name: "a project's folder that is a file", edit: func(t *testing.T, p paths) { os.Remove(p.proj); capFile(t, p.proj, 0o640) }},
		{name: "a capture folder that is a link", edit: func(t *testing.T, p paths) {
			real := filepath.Join(p.proj, "real")
			capDir(t, real, 0o700)
			if err := os.Symlink(real, p.capture); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a group-writable capture folder", edit: func(t *testing.T, p paths) { capDir(t, p.capture, 0o770) }},
		{name: "a capture folder writable by others", edit: func(t *testing.T, p paths) { capDir(t, p.capture, 0o702) }},
		{name: "a capture folder that is a file", edit: func(t *testing.T, p paths) { capFile(t, p.capture, 0o600) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := capRoot(t)
			proj := projectFolder(t, root, "demo")
			p := paths{recs: filepath.Dir(proj), proj: proj, capture: filepath.Join(proj, captureFolderName)}
			if c.edit != nil {
				c.edit(t, p)
			}
			uid := self
			if c.uid != 0 {
				uid = c.uid
			}
			var before unix.Stat_t
			hadCapture := unix.Lstat(p.capture, &before) == nil
			fd, err := captureDir(root, lay.RecordingsDir, "demo", uid)
			if c.ok {
				if err != nil || fd < 0 {
					t.Fatalf("captureDir: %d, %v; want the capture folder", fd, err)
				}
				defer unix.Close(fd)
				var st, got unix.Stat_t
				if err := unix.Lstat(p.capture, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&0o7777 != captureFolderMode && !hadCapture {
					t.Errorf("the capture folder has the mode %o: %v", st.Mode, err)
				}
				if err := unix.Fstat(fd, &got); err != nil || got.Dev != st.Dev || got.Ino != st.Ino {
					t.Errorf("the descriptor is not the capture folder's: %v", err)
				}
				return
			}
			if err == nil || fd != -1 {
				t.Fatalf("captureDir: %d, %v; want a refusal", fd, err)
			}
			if strings.Contains(err.Error(), root) {
				t.Errorf("the refusal names a path: %v", err)
			}
			var st unix.Stat_t
			if !hadCapture && unix.Lstat(p.capture, &st) == nil {
				t.Error("the capture folder was made below a wrong folder")
			}
		})
	}
}

// captureStepWait is the seam's wait for the steps in the capture's tests, so
// that a loaded host does not make the capture's start late: the bounds of
// the seam are the seam's tests' (managed_seam_linux_test.go).
const captureStepWait = 10 * time.Second

// withStepWait sets the seam's wait for the steps for the test.
func withStepWait(t *testing.T, d time.Duration) {
	old := partStepWait
	partStepWait = d
	t.Cleanup(func() { partStepWait = old })
}

// captureRig is a serve rig whose start the fake RunHolder releases, with the
// dev launch build's own parts, root's uid the test user's, quick counters and
// captureStepWait. Its slave is raw, so that a reply of the holder can be read
// as it is. A test may change captureConfig before the rig serves.
func captureRig(t *testing.T, started func(*screenrec.Recorder)) *srig {
	t.Helper()
	f := newMFix(t)
	r := newSRig(t, f)
	r.start, r.serveEndsWithSession = releaseStart, true
	withCapture(t, captureSettings{rootUID: uint32(os.Geteuid()), counterEvery: 10 * time.Millisecond, started: started})
	withStepWait(t, captureStepWait)
	tio, err := unix.IoctlGetTermios(int(r.slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	tio.Lflag &^= unix.ICANON | unix.ECHO | unix.ISIG | unix.IEXTEN
	tio.Iflag &^= unix.ICRNL | unix.IXON
	tio.Cc[unix.VMIN], tio.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(int(r.slave.Fd()), unix.TCSETS, tio); err != nil {
		t.Fatal(err)
	}
	return r
}

// capturePartLines are the reasons of the capture part's event lines.
func capturePartLines(r *srig) []string {
	var out []string
	for _, e := range r.events() {
		if e.Event == eventlog.EventState && e.State == partStatePrefix+"capture" {
			out = append(out, e.Reason)
		}
	}
	return out
}

// readUntil reads the slave until what it read holds want, for at most 10 s.
func readUntil(t *testing.T, r *srig, want string) {
	t.Helper()
	got := make(chan string, 1)
	go func() {
		var b []byte
		buf := make([]byte, 256)
		for !strings.Contains(string(b), want) {
			n, err := r.slave.Read(buf)
			if err != nil {
				break
			}
			b = append(b, buf[:n]...)
		}
		got <- string(b)
	}()
	select {
	case s := <-got:
		if !strings.Contains(s, want) {
			t.Fatalf("the terminal read %q, want %q", s, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("the terminal did not read %q", want)
	}
}

// TestManagedCaptureHookWithoutSwitch: without the switch the status-report
// hook is still on the session: the holder answers the client's query on the
// handed terminal, and its tracker counts the query and a report, which the
// counters show. Nothing is recorded and nothing is made below the recordings
// folder; the one line is capture-off.
func TestManagedCaptureHookWithoutSwitch(t *testing.T) {
	r := captureRig(t, nil)
	r.serving()
	if c := r.sessionConfig(); c == nil || !slices.ContainsFunc(c.OSC, func(h session.OSCHook) bool { return h.Cmd == injectbridge.OSCCommand }) {
		t.Fatal("the session's configuration has no OSC 7501 hook")
	}
	r.open(serve.ProvenAgreement)
	starterOf(t, r)
	r.stillServing()
	if _, err := r.slave.Write([]byte("\x1b]7501;?\x07")); err != nil {
		t.Fatal(err)
	}
	readUntil(t, r, osc7501.QueryReply)
	if _, err := r.slave.Write([]byte("\x1b]7501;state=idle:app=sample-app\x07")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond) // the counters are copied every 10 ms
	r.slave.Close()
	r.endedWith(exitOK, "", "")
	if got := capturePartLines(r); !slices.Equal(got, []string{captureOff}) {
		t.Errorf("the capture's lines are %v, want %q", got, captureOff)
	}
	var queries, reports uint64
	for _, e := range r.events() {
		queries, reports = max(queries, e.Counters[counterQueries]), max(reports, e.Counters[counterReports])
	}
	if queries < 1 || reports < 1 {
		t.Errorf("the event log counts %d queries and %d reports, want one each at least", queries, reports)
	}
	if _, err := os.Lstat(hostJoin(r.root, hostlayout.Current().RecordingsDir)); err == nil {
		t.Error("the recordings folder exists")
	}
}

// TestManagedCaptureRecords: with the switch on and the folders right, the
// recorder writes the launch's screens and OSC 7501 payloads into
// capture/<launch intent> of the project's folder, made 0700; the line is
// capture-on, and no log line holds a captured byte or a path below the
// recordings folder.
func TestManagedCaptureRecords(t *testing.T) {
	opened := make(chan struct{})
	r := captureRig(t, func(*screenrec.Recorder) { close(opened) })
	key := r.base.Key.Project
	switchOn(t, r.root, key)
	proj := projectFolder(t, r.root, key)
	r.serving()
	r.open(serve.ProvenAgreement)
	starterOf(t, r)
	select {
	case <-opened:
	case <-time.After(10 * time.Second):
		t.Fatalf("the recorder did not open; the capture's lines are %v", capturePartLines(r))
	}
	if _, err := r.slave.Write([]byte("a captured screen\r\n\x1b]7501;state=idle:app=sample-app\x07")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(screenrec.Settle + screenrec.PairInterval)
	r.slave.Close()
	r.endedWith(exitOK, "", "")
	if got := capturePartLines(r); !slices.Equal(got, []string{captureOn}) {
		t.Errorf("the capture's lines are %v, want %q", got, captureOn)
	}
	dir := filepath.Join(proj, captureFolderName, r.base.LaunchIntent)
	var st unix.Stat_t
	if err := unix.Lstat(filepath.Join(proj, captureFolderName), &st); err != nil || st.Mode&0o7777 != captureFolderMode {
		t.Errorf("the capture folder has the mode %o: %v", st.Mode&0o7777, err)
	}
	if _, err := os.Stat(filepath.Join(dir, screenrec.ReadmeName)); err != nil {
		t.Fatalf("the launch's folder has no %s: %v", screenrec.ReadmeName, err)
	}
	osc, err := os.ReadFile(filepath.Join(dir, screenrec.OSCName))
	if err != nil || !strings.Contains(string(osc), "state=idle") {
		t.Errorf("%s holds %q: %v", screenrec.OSCName, osc, err)
	}
	ents, _ := os.ReadDir(dir)
	screen := false
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".txt") && e.Name() != screenrec.ReadmeName {
			b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
			screen = screen || strings.Contains(string(b), "a captured screen")
		}
	}
	if !screen {
		t.Errorf("no recorded screen shows the text; the folder holds %v", ents)
	}
	recs := hostJoin(r.root, hostlayout.Current().RecordingsDir)
	for _, e := range r.events() {
		b, _ := json.Marshal(e)
		if strings.Contains(string(b), recs) || strings.Contains(string(b), "captured screen") || strings.Contains(string(b), "sample-app") {
			t.Errorf("an event line holds a path or a captured byte: %s", b)
		}
	}
}

// TestManagedCaptureWrongFolder: with the switch on and the project's folder
// missing, nothing is recorded, nothing is made and the lead runs on: one
// line, capture-folder.
func TestManagedCaptureWrongFolder(t *testing.T) {
	r := captureRig(t, nil)
	key := r.base.Key.Project
	switchOn(t, r.root, key)
	recs := hostJoin(r.root, hostlayout.Current().RecordingsDir)
	capDir(t, recs, 0o755)
	releasedRun(t, r)
	if got := capturePartLines(r); !slices.Equal(got, []string{captureFolder}) {
		t.Errorf("the capture's lines are %v, want %q", got, captureFolder)
	}
	if ents, _ := os.ReadDir(recs); len(ents) != 0 {
		t.Errorf("the recordings folder holds %v", ents)
	}
}

// TestManagedCaptureLaunchFolderThere: a launch's folder that exists already
// is neither written to nor replaced: one line, capture-recorder.
func TestManagedCaptureLaunchFolderThere(t *testing.T) {
	r := captureRig(t, nil)
	key := r.base.Key.Project
	switchOn(t, r.root, key)
	proj := projectFolder(t, r.root, key)
	there := filepath.Join(proj, captureFolderName, r.base.LaunchIntent)
	capDir(t, there, 0o700)
	releasedRun(t, r)
	if got := capturePartLines(r); !slices.Equal(got, []string{captureRecorder}) {
		t.Errorf("the capture's lines are %v, want %q", got, captureRecorder)
	}
	if ents, _ := os.ReadDir(there); len(ents) != 0 {
		t.Errorf("the launch's folder holds %v", ents)
	}
}

// TestManagedCaptureFolderReplaced: a capture folder that is renamed away and
// replaced by another after the check and before the recorder makes the
// launch's folder still gets the launch's folder, the checked one, and the
// replacement gets nothing.
func TestManagedCaptureFolderReplaced(t *testing.T) {
	r := captureRig(t, nil)
	key := r.base.Key.Project
	switchOn(t, r.root, key)
	proj := projectFolder(t, r.root, key)
	capture, checked := filepath.Join(proj, captureFolderName), filepath.Join(proj, "checked")
	captureConfig.beforeOpen = func() {
		if err := os.Rename(capture, checked); err != nil {
			t.Error(err)
		}
		if err := os.Mkdir(capture, 0o700); err != nil {
			t.Error(err)
		}
	}
	releasedRun(t, r)
	if got := capturePartLines(r); !slices.Equal(got, []string{captureOn}) {
		t.Errorf("the capture's lines are %v, want %q", got, captureOn)
	}
	if ents, err := os.ReadDir(capture); err != nil || len(ents) != 0 {
		t.Errorf("the folder put at the capture folder's path holds %v: %v", ents, err)
	}
	if _, err := os.Stat(filepath.Join(checked, r.base.LaunchIntent, screenrec.ReadmeName)); err != nil {
		t.Errorf("the checked folder has no launch's folder: %v", err)
	}
}

// startStepWait makes the seam's wait for the start steps d, and leaves the
// prepare and serve steps the wait of captureRig: the rig's released start,
// which the holder runs after those steps and before the start steps, sets
// it. captureRig puts the wait back at the test's end.
func startStepWait(r *srig, d time.Duration) {
	r.start = func(r *srig, ctx context.Context, cfg sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error) {
		partStepWait = d
		return releaseStart(r, ctx, cfg)
	}
}

// TestManagedCaptureStartAfterEnd: a start that the seam left running past its
// wait, and that goes on only after the session ended and the part's end
// returned, opens nothing: no recorder, no capture folder and no capture-on.
func TestManagedCaptureStartAfterEnd(t *testing.T) {
	var opened atomic.Bool
	r := captureRig(t, func(*screenrec.Recorder) { opened.Store(true) })
	key := r.base.Key.Project
	switchOn(t, r.root, key)
	proj := projectFolder(t, r.root, key)
	startStepWait(r, 20*time.Millisecond)
	release, done := make(chan struct{}), make(chan struct{})
	var once sync.Once
	let := func() { once.Do(func() { close(release) }) }
	t.Cleanup(let)
	captureConfig.beforeStart = func() { <-release }
	captureConfig.startDone = func() { close(done) }
	releasedRun(t, r)
	let()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the late start did not return")
	}
	if opened.Load() {
		t.Error("the late start opened the recorder after the end")
	}
	if ents, _ := os.ReadDir(proj); len(ents) != 0 {
		t.Errorf("the project's folder holds %v", ents)
	}
	if got, want := capturePartLines(r), []string{"start-" + partLate}; !slices.Equal(got, want) {
		t.Errorf("the capture's lines are %v, want %q", got, want)
	}
}

// TestManagedCaptureEndBeforeOpen: a start that the seam left running past
// its wait, that checked the folders before the part's end and goes on only
// after it, looks again before the recorder makes the launch's folder and
// opens nothing: no recorder, nothing in the capture folder and no
// capture-on.
func TestManagedCaptureEndBeforeOpen(t *testing.T) {
	var opened atomic.Bool
	r := captureRig(t, func(*screenrec.Recorder) { opened.Store(true) })
	key := r.base.Key.Project
	switchOn(t, r.root, key)
	proj := projectFolder(t, r.root, key)
	startStepWait(r, 20*time.Millisecond)
	release, done := make(chan struct{}), make(chan struct{})
	var once sync.Once
	let := func() { once.Do(func() { close(release) }) }
	t.Cleanup(let)
	captureConfig.beforeOpen = func() { <-release }
	captureConfig.startDone = func() { close(done) }
	releasedRun(t, r)
	let()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the late start did not return")
	}
	if opened.Load() {
		t.Error("the late start opened the recorder after the end")
	}
	if ents, err := os.ReadDir(filepath.Join(proj, captureFolderName)); err != nil || len(ents) != 0 {
		t.Errorf("the capture folder holds %v: %v", ents, err)
	}
	if got, want := capturePartLines(r), []string{"start-" + partLate}; !slices.Equal(got, want) {
		t.Errorf("the capture's lines are %v, want %q", got, want)
	}
}

// partSession starts a session over a new terminal pair, with the hooks osc,
// for a test of a part's steps without a holder. It returns the session and
// the terminal's other end, whose close ends the session.
func partSession(t *testing.T, osc ...session.OSCHook) (*session.Session, *os.File) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	log, err := eventlog.Open(dir, eventlog.Options{})
	if err != nil {
		t.Fatal(err)
	}
	master, slave := openPTY(t)
	s, err := session.Start(session.Config{
		Role: "demo/lead", Epoch: "1", AdoptedMaster: master, Cols: managedCols, Rows: managedRows,
		RoleLock: filepath.Join(dir, managedRoleLock), StateDir: dir, Log: log, StreamWait: 50 * time.Millisecond, OSC: osc,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { slave.Close(); s.Close(); log.Close() })
	return s, slave
}

// endSession closes the terminal's other end and the session, and waits for
// the session to be done, for at most 10 s.
func endSession(t *testing.T, s *session.Session, slave *os.File) {
	t.Helper()
	slave.Close()
	s.Close()
	select {
	case <-s.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the session is not done")
	}
}

// TestManagedCaptureIntent: with the switch on, a launch intent that cannot
// name a folder (of a wrong length, in upper case, with a slash) is no
// capture: the one line is capture-off, and the start, which runs over a
// session, makes no folder. A good intent is the control: the start makes
// the launch's folder and the line is capture-on.
func TestManagedCaptureIntent(t *testing.T) {
	good := strings.Repeat("0a", unitid.IntentLen/2)
	for _, c := range []struct {
		name, intent string
		on           bool
	}{
		{name: "good", intent: good, on: true},
		{name: "short", intent: good[1:]},
		{name: "long", intent: good + "0"},
		{name: "upper case", intent: strings.ToUpper(good)},
		{name: "a slash", intent: "0/" + good[2:]},
		{name: "a parent", intent: "../" + good[3:]},
		{name: "empty"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := capRoot(t)
			switchOn(t, root, "demo")
			proj := projectFolder(t, root, "demo")
			withCapture(t, captureSettings{rootUID: uint32(os.Geteuid())})
			var mu sync.Mutex
			var notes []string
			l := partLaunch{
				Root: root, Layout: hostlayout.Current(),
				Record: launchrec.Verified{Record: launchrec.Record{Key: assignment.Key{Project: "demo"}, LaunchIntent: c.intent}},
				Note:   func(code string) { mu.Lock(); notes = append(notes, code); mu.Unlock() },
			}
			var cfg session.Config
			steps, err := prepareCapture(&cfg, l)
			if err != nil || len(cfg.OSC) != 1 || steps.start == nil || steps.end == nil {
				t.Fatalf("prepare: %v, %d hooks", err, len(cfg.OSC))
			}
			sess, slave := partSession(t, cfg.OSC...)
			if err := steps.start(partStart{Session: sess, Launch: l}); err != nil {
				t.Fatalf("start: %v", err)
			}
			endSession(t, sess, slave)
			steps.end(time.Now().Add(5 * time.Second))
			want := []string{captureOff}
			if c.on {
				want = []string{captureOn}
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(notes, want) {
				t.Errorf("the capture's lines are %v, want %v", notes, want)
			}
			ents, _ := os.ReadDir(proj)
			if !c.on && len(ents) != 0 {
				t.Errorf("the project's folder holds %v", ents)
			}
			if _, err := os.Stat(filepath.Join(proj, captureFolderName, c.intent, screenrec.ReadmeName)); c.on && err != nil {
				t.Errorf("the start made no launch's folder: %v", err)
			}
		})
	}
}

// TestManagedCaptureScreensFull: the recorder's line that the screens ended is
// capture-screens-full, not capture-stopped, and its text is not logged.
func TestManagedCaptureScreensFull(t *testing.T) {
	if captureLogWord(screenrec.LogScreensEnded) != captureScreensFull || captureLogWord(screenrec.LogStopped) != captureStopped {
		t.Fatal("the words of the recorder's lines are wrong")
	}
	opened := make(chan struct{})
	r := captureRig(t, func(*screenrec.Recorder) { close(opened) })
	captureConfig.tweak = func(c *screenrec.Config) {
		c.MaxPairs, c.PairInterval, c.Settle, c.PollInterval = 1, 10*time.Millisecond, 10*time.Millisecond, 5*time.Millisecond
	}
	key := r.base.Key.Project
	switchOn(t, r.root, key)
	projectFolder(t, r.root, key)
	r.serving()
	r.open(serve.ProvenAgreement)
	starterOf(t, r)
	select {
	case <-opened:
	case <-time.After(10 * time.Second):
		t.Fatalf("the recorder did not open; the capture's lines are %v", capturePartLines(r))
	}
	for _, s := range []string{"the first screen\r\n", "\x1b[2J\x1b[Hthe second screen\r\n", "\x1b[2J\x1b[Hthe third screen\r\n"} {
		if _, err := r.slave.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	r.slave.Close()
	r.endedWith(exitOK, "", "")
	if got := capturePartLines(r); !slices.Equal(got, []string{captureOn, captureScreensFull}) {
		t.Errorf("the capture's lines are %v, want %q and %q", got, captureOn, captureScreensFull)
	}
	for _, e := range r.events() {
		b, _ := json.Marshal(e)
		if strings.Contains(string(b), "no more screens") || strings.Contains(string(b), "first screen") {
			t.Errorf("an event line holds the recorder's text or a captured byte: %s", b)
		}
	}
}
