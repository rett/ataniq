//go:build linux && ataniq_devlaunch

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/hostlayout"
	"ataniq/internal/inject/osc7501"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/injectbridge"
	"ataniq/internal/leadholder/screenrec"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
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
			dir, err := captureDir(root, lay.RecordingsDir, "demo", uid)
			if c.ok {
				if err != nil || dir != p.capture {
					t.Fatalf("captureDir: %q, %v; want %q", dir, err, p.capture)
				}
				var st unix.Stat_t
				if err := unix.Lstat(p.capture, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&0o7777 != captureFolderMode && !hadCapture {
					t.Errorf("the capture folder has the mode %o: %v", st.Mode, err)
				}
				return
			}
			if err == nil || dir != "" {
				t.Fatalf("captureDir: %q, %v; want a refusal", dir, err)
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

// captureRig is a serve rig whose start the fake RunHolder releases, with the
// dev launch build's own parts, root's uid the test user's and quick
// counters. Its slave is raw, so that a reply of the holder can be read as it
// is.
func captureRig(t *testing.T, started func(*screenrec.Recorder)) *srig {
	t.Helper()
	f := newMFix(t)
	r := newSRig(t, f)
	r.start, r.serveEndsWithSession = releaseStart, true
	withCapture(t, captureSettings{rootUID: uint32(os.Geteuid()), counterEvery: 10 * time.Millisecond, started: started})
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
	<-r.started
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
	<-r.started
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
