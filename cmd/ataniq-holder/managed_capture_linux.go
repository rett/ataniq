//go:build linux && ataniq_devlaunch

package main

// The capture part of the dev launch build's managed session (an optional part
// of managed_seam_linux.go). It is never in a release build.
//
// In every managed session of this build it attaches the status-report hook
// of OSC 7501 (injectbridge.Hook) and its tracker to the session before it
// starts, so that the holder answers the client's query and knows from its
// reports whether the lead's client is idle, working or showing a dialog, and
// once the start is released it copies the tracker's totals into the
// session's counters (counterPump, record_shared_linux.go). It hands the
// tracker to the inject part (captureTracker), whose bridge reads it.
//
// Only when root's capture switch for the project is on does it also run the
// screen recorder of canary mode (package screenrec), into a new folder for
// each launch:
//
//	<RecordingsDir>/<project key>/capture/<launch intent>/
//
// The capture is for making test fixtures from a disposable project, and it
// holds everything the lead's screen showed, its OSC 7501 payloads raw. So it
// is off unless the switch is there, and no captured byte and no path below
// the recordings folder reaches a log line: the part writes only the code
// words below, as event lines of the state part-capture.
//
// The switch is the file named by the project key in the folder capture of
// the layout's switch folder (RecordingSwitchDir/capture/<project key>): a
// regular file, not a link, owned by root and writable by no group and no
// other user, in folders that are owned by root and writable by no group and
// no other user. Its content is not read. Anything else is no capture. It is
// read once, before the session starts, since the recording hook must be in
// place then.
//
// Once the start was released, the recordings folder is opened without
// following a link and checked by its descriptor (a folder owned by root and
// writable by no group and no other user), the project's folder is opened
// below it the same way (a folder of the holder's own account, writable by no
// group and no other user), and the capture folder is made below that handle
// when it is absent (captureFolderMode, never following a link) and checked in
// every case (captureFolderOwner, a folder writable by no group and no other
// user). A wrong folder is no capture, with one code line. The capture
// folder's checked descriptor is kept, and the recorder makes the launch's own
// folder relative to it (screenrec's OpenAt), so a folder put at the capture
// folder's path after the check is never written in. The recorder refuses a
// launch's folder that exists.
//
// A start that the seam left running past its wait either began to open the
// recorder before the part's end, which then waits for that open and for the
// recorder, or opens nothing: it looks again whether the end has run right
// before the recorder makes the launch's folder. The two share a lock only
// for those looks, never across a call that can block.
//
// One recorder per folder at a time: the holder holds it because each
// recorder writes only into its own launch's folder, which screenrec's OpenAt
// makes exclusively (it refuses one that exists), so two recorders can never
// share one, and a holder runs one launch with one part of each name. The
// segment recorder of package recorder, which keeps per-folder state in the
// project's folder, never writes into capture/.

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/inject/osc7501"
	"ataniq/internal/leadholder/injectbridge"
	"ataniq/internal/leadholder/screenrec"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/unitid"
)

// The names and rules of the capture, which the recording kit step reads.
const (
	// captureSwitchFolder is the folder of the capture switches in the
	// layout's RecordingSwitchDir, with one file per project named by the
	// project key.
	captureSwitchFolder = "capture"
	// captureFolderName is the folder of a project's captures in its folder
	// of the recordings folder, with one folder per launch named by the
	// launch intent.
	captureFolderName = "capture"
	// captureFolderMode is the mode the holder makes the capture folder
	// with, when it is absent.
	captureFolderMode = 0o700
	// captureFolderOwner is the owner rule of the capture folder and of the
	// project's folder: the holder's own account, the effective user of the
	// holder process (the project's holder account).
	captureFolderOwner = "holder"
)

// captureCounterInterval is how often the tracker's totals are copied into the
// session's counters.
const captureCounterInterval = time.Second

// The code words of the capture part's event lines.
const (
	// captureOff: the switch is not on for the project; nothing is recorded.
	captureOff = "capture-off"
	// captureOn: the recorder made the launch's folder and records.
	captureOn = "capture-on"
	// captureFolder: a folder on the way is wrong; nothing is recorded.
	captureFolder = "capture-folder"
	// captureRecorder: the recorder could not make the launch's folder (one
	// that exists among the reasons); nothing is recorded.
	captureRecorder = "capture-recorder"
	// captureStopped: the recorder stopped early (a bound or a failed write),
	// or could not write the count of dropped items at the end.
	captureStopped = "capture-stopped"
	// captureScreensFull: the recorder wrote the most screens a recording
	// keeps and takes no more; the titles and payloads go on.
	captureScreensFull = "capture-screens-full"
	// captureLate: the recorder had not finished at the end's deadline.
	captureLate = "capture-late"
)

// captureSettings are the capture's settings. The zero value is the real
// thing; only tests change it.
type captureSettings struct {
	// rootUID is root's: it owns the switch's folders, the switch and the
	// recordings folder.
	rootUID uint32
	// tweak changes the recorder's settings, and started is given the
	// recorder once its folder is made.
	tweak   func(*screenrec.Config)
	started func(*screenrec.Recorder)
	// counterEvery replaces captureCounterInterval when above zero.
	counterEvery time.Duration
	// beforeStart is called first in the start, before it looks whether
	// the end has run; beforeOpen after the folders are checked and before
	// the start looks again and the recorder makes the launch's folder;
	// startDone as the start returns.
	beforeStart, beforeOpen, startDone func()
}

var captureConfig captureSettings

// The capture part is the first of the dev launch build's optional parts; the
// one init of managed_inject_linux.go adds it, before the inject part.

// captureTracker hands the launch's tracker to the inject part
// (managed_inject_linux.go): each prepare of the capture stores its tracker,
// replacing what an earlier launch of the process left, and the inject part's
// prepare, which runs after it, takes it. It counts there only when the
// capture's prepare was taken, which the inject part checks by the one
// status-report hook in its copy of the session's configuration.
var captureTracker atomic.Pointer[osc7501.Tracker]

// capture is the part's state for one launch.
type capture struct {
	launch  partLaunch
	set     captureSettings
	tracker *osc7501.Tracker
	rec     *screenrec.Recorder // nil without the switch

	// mu guards the fields below. It is held only to read or set them, never
	// across a call that can block: so a start the seam left running late
	// either set opening before the end set ended, and the end then waits
	// for opened and the recorder's watch, or sees ended and opens nothing.
	mu      sync.Mutex
	ended   bool            // the end has run: a later start opens nothing
	opening bool            // the start is opening the recorder
	opened  chan struct{}   // closed when that open has returned
	watched <-chan struct{} // closed when the recorder's watch has returned
}

// prepareCapture attaches the status-report hook, wrapped for the recorder
// when the switch is on.
func prepareCapture(cfg *session.Config, l partLaunch) (partSteps, error) {
	c := &capture{launch: l, set: captureConfig, tracker: &osc7501.Tracker{}, opened: make(chan struct{})}
	captureTracker.Store(c.tracker)
	hook := injectbridge.Hook(c.tracker, nil)
	if captureSwitchOn(l.Root, l.Layout.RecordingSwitchDir, l.Record.Key.Project, c.set.rootUID) && captureIntent(l.Record.LaunchIntent) {
		// The recorder's lines are not logged, since they are text: only
		// the word of their kind is.
		rc := screenrec.Config{OnLog: func(k screenrec.LogKind) { l.Note(captureLogWord(k)) }}
		if c.set.tweak != nil {
			c.set.tweak(&rc)
		}
		c.rec = screenrec.New(rc)
		hook = recordingHook(hook, c.rec)
	} else {
		l.Note(captureOff)
	}
	cfg.OSC = append(cfg.OSC, hook)
	return partSteps{start: c.start, end: c.end}, nil
}

// captureLogWord is the code word of a line of the recorder's log.
func captureLogWord(k screenrec.LogKind) string {
	if k == screenrec.LogScreensEnded {
		return captureScreensFull
	}
	return captureStopped
}

// start copies the counters and, with the switch on, opens the recorder.
//
// The counters reach the final record and the exit event only as the pump
// copied them: the session takes its counters for both before its Done
// closes, and the pump stops at Done, while the part's end runs only after the
// session is closed. So a last copy in the end would reach neither, and the
// session offers no step before its record. The increases of up to one
// interval (captureCounterInterval) before the session's end may be missing
// from the record.
func (c *capture) start(st partStart) error {
	if c.set.startDone != nil {
		defer c.set.startDone()
	}
	if c.set.beforeStart != nil {
		c.set.beforeStart()
	}
	if c.hasEnded() {
		return nil
	}
	pump := &counterPump{tracker: c.tracker, sess: st.Session, stopped: make(chan struct{})}
	every := c.set.counterEvery
	if every <= 0 {
		every = captureCounterInterval
	}
	go pump.run(every)
	if c.rec == nil {
		return nil
	}
	l := st.Launch
	cfd, err := captureDir(l.Root, l.Layout.RecordingsDir, l.Record.Key.Project, c.set.rootUID)
	if err != nil {
		c.rec.Close()
		l.Note(captureFolder)
		return nil
	}
	// The launch's folder is made in the capture folder that was checked,
	// by its descriptor, whatever its path names by now.
	defer unix.Close(cfd)
	if c.set.beforeOpen != nil {
		c.set.beforeOpen()
	}
	if !c.beginOpen() {
		// The end has run: the recorder is closed and makes nothing.
		c.rec.Close()
		return nil
	}
	open := func() error { return c.rec.OpenAt(cfd, l.Record.LaunchIntent) }
	watched, err := startRecorder(c.rec, open, st.Session, c.set.started)
	c.endOpen(watched)
	if err != nil {
		// Open's error names a step and an errno; it is not logged.
		l.Note(captureRecorder)
		return nil
	}
	l.Note(captureOn)
	return nil
}

// hasEnded says the end has run.
func (c *capture) hasEnded() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ended
}

// beginOpen says the start may open the recorder, which it may unless the end
// has run, and then marks the open as begun.
func (c *capture) beginOpen() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ended {
		return false
	}
	c.opening = true
	return true
}

// endOpen marks the open as returned, with the recorder's watch when it
// opened (nil when it did not).
func (c *capture) endOpen(watched <-chan struct{}) {
	c.mu.Lock()
	c.opening, c.watched = false, watched
	c.mu.Unlock()
	close(c.opened)
}

// end waits, until the deadline, for an open the start has begun, then for
// the recorder's last look at the pane and its writer, or closes a recorder
// that never opened. A start that has not begun to open by then opens
// nothing.
func (c *capture) end(deadline time.Time) {
	c.mu.Lock()
	c.ended = true
	opening, watched := c.opening, c.watched
	c.mu.Unlock()
	if c.rec == nil {
		return
	}
	t := time.NewTimer(time.Until(deadline))
	defer t.Stop()
	if opening {
		select {
		case <-c.opened:
		case <-t.C:
			c.launch.Note(captureLate)
			return
		}
		c.mu.Lock()
		watched = c.watched
		c.mu.Unlock()
	}
	if watched == nil {
		c.rec.Close()
		return
	}
	select {
	case <-watched:
	case <-t.C:
		c.launch.Note(captureLate)
	}
}

// captureIntent says the launch intent can name a folder: lower-case hex of
// the intent's length.
func captureIntent(s string) bool { return lowerHexN(s, unitid.IntentLen) }

// captureKey says the project key can name one entry of a folder.
func captureKey(s string) bool {
	return s != "" && s != "." && s != ".." && len(s) <= 255 && !strings.ContainsAny(s, "/\x00")
}

// errCaptureFolder is a folder of the capture that is not as the rules say.
var errCaptureFolder = errors.New("a folder of the capture is wrong")

// openFolder opens the folder name below dirfd (an absolute path when dirfd
// is unix.AT_FDCWD) without following a link, and checks it by its
// descriptor: a folder owned by owner and writable by no group and no other
// user. It returns the descriptor.
func openFolder(dirfd int, name string, owner uint32) (int, error) {
	fd, err := unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, errCaptureFolder
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != owner || st.Mode&0o022 != 0 {
		unix.Close(fd)
		return -1, errCaptureFolder
	}
	return fd, nil
}

// captureSwitchOn says root's capture switch of the project is on: the file
// key in the folder capture of the switch folder (root and dir as the layout
// names it), a regular file owned by rootUID and writable by no group and no
// other user, in folders of the same rule. Nothing is followed and nothing is
// read but the entries' stats.
func captureSwitchOn(root, dir, key string, rootUID uint32) bool {
	if dir == "" || !captureKey(key) {
		return false
	}
	sfd, err := openFolder(unix.AT_FDCWD, hostJoin(root, dir), rootUID)
	if err != nil {
		return false
	}
	defer unix.Close(sfd)
	cfd, err := openFolder(sfd, captureSwitchFolder, rootUID)
	if err != nil {
		return false
	}
	defer unix.Close(cfd)
	var st unix.Stat_t
	if unix.Fstatat(cfd, key, &st, unix.AT_SYMLINK_NOFOLLOW) != nil {
		return false
	}
	return st.Mode&unix.S_IFMT == unix.S_IFREG && st.Uid == rootUID && st.Mode&0o022 == 0
}

// captureDir checks the folders of the project's capture and returns the
// capture folder's checked descriptor, which the caller closes. The
// recordings folder (root and dir as the layout names it) is opened without
// following a link and must be owned by rootUID; the project's folder key is
// opened below it and must be the holder's own; the capture folder is made
// below that handle when absent, mode captureFolderMode, and must be the
// holder's own; each is a folder writable by no group and no other user. Its
// error names nothing.
func captureDir(root, dir, key string, rootUID uint32) (int, error) {
	if dir == "" || !captureKey(key) {
		return -1, errCaptureFolder
	}
	self := uint32(unix.Geteuid())
	rfd, err := openFolder(unix.AT_FDCWD, hostJoin(root, dir), rootUID)
	if err != nil {
		return -1, err
	}
	defer unix.Close(rfd)
	pfd, err := openFolder(rfd, key, self)
	if err != nil {
		return -1, err
	}
	defer unix.Close(pfd)
	err = unix.Mkdirat(pfd, captureFolderName, captureFolderMode)
	if err != nil && !errors.Is(err, unix.EEXIST) {
		return -1, errCaptureFolder
	}
	made := err == nil
	cfd, err := openFolder(pfd, captureFolderName, self)
	if err != nil {
		return -1, err
	}
	// A folder made here gets exactly the mode, without the setgid bit it
	// takes from a project's folder of mode 2750.
	if made && unix.Fchmod(cfd, captureFolderMode) != nil {
		unix.Close(cfd)
		return -1, errCaptureFolder
	}
	return cfd, nil
}
