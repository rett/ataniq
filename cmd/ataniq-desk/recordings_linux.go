package main

import (
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/leadrecord"

	"golang.org/x/sys/unix"
)

// The texts of the selection row for the selected lead's recording. The desk
// reads only the recordings folder, never the switch or the holder's state, so
// it never says that a recording stopped: a segment whose last write is old
// is the last screen recorded. No name or path of the folder is ever shown.
const (
	recordingOn      = "recording"
	recordingLast    = "last screen recorded " // and the time of the last write
	recordingNone    = "not recorded"
	recordingUnknown = "recording state unknown"
)

const (
	// recordedLayout is the form of the time in recordingLast: UTC to the
	// second, the form of the dev band (deskgrid.DevBandText).
	recordedLayout = "2006-01-02T15:04:05Z"
	// recordingSegmentLayout and recordingSegmentSuffix make the name of a
	// segment from its start, as the holder's recorder names it.
	recordingSegmentLayout = "20060102T150405.000Z"
	recordingSegmentSuffix = ".seg"
	// maxRecordingEntries is the most entries a project's folder may hold for
	// the row to give its state; playing has a bound of its own.
	// A segment ends after at most an hour and the age rule keeps 30 days,
	// so a folder of a lead that ran all that time holds 720 segments.
	maxRecordingEntries = 4096
	// maxRecordingHeaders is the most segment files opened in one listing for
	// the row.
	maxRecordingHeaders = 8
	// maxRecordingHeader is the most bytes read of a segment: more than its
	// longest header, 197 bytes with a lead name of 128 bytes.
	maxRecordingHeader = 256
	// recordingFresh is how old the last write of a recorded segment may be
	// for the row to say recording. The holder writes a check at least once
	// a minute while its lead is quiet.
	recordingFresh = 2 * time.Minute
	// recordingDeadline is how long a listing may take before the row says
	// the state is unknown. A listing never ends the session or delays it.
	recordingDeadline = time.Second
	// recordingProjectMode is the whole mode of a project's folder: a folder
	// with setgid and 0750, as the recorder makes it.
	recordingProjectMode = unix.S_IFDIR | unix.S_ISGID | 0o750
	// maxRecordingProject is the longest project key (leadrole.MaxProjectLen).
	maxRecordingProject = 63
)

// recordingTag names the lead and launch a recording state is for.
type recordingTag struct{ target, launch string }

func recordingTagOf(row clientapi.DirectoryRow) recordingTag {
	tag := recordingTag{target: row.Target}
	if row.Launch != nil {
		tag.launch = row.Launch.ID()
	}
	return tag
}

// recordingState is a text of the row for one lead and launch.
type recordingState struct {
	recordingTag
	text string
}

// recordings reads the recordings folder that desk.conf names. A listing runs
// off the worker, one at a time.
type recordings struct {
	path string
	// owner must own the recordings folder: root in a real run.
	owner uint32
	// playback is whether desk.conf lets the desk play these recordings. It
	// never changes once the session runs, and the listing does not ask it.
	playback bool
	// projectOK judges the owner and group of a project's folder.
	projectOK func(uid, gid uint32) bool
	// read is the listing; a test can replace it.
	read func(project string, launch clientapi.DirectoryLaunch, now time.Time) string

	mu sync.Mutex
	// since is when the running listing started, and zero while none runs.
	since time.Time
	// playing is whether a player's goroutine is alive (see openPlayback).
	playing bool
}

func newRecordings(path string, owner uint32) *recordings {
	r := &recordings{path: path, owner: owner, projectOK: deskGroupFolder}
	r.read = r.list
	return r
}

// mayPlay reports whether the desk may play recordings: never without a
// folder, and else as desk.conf says. The offer of p and openPlayback ask it.
func (r *recordings) mayPlay() bool { return r != nil && r.playback }

// start runs a listing of project's folder for launch in a goroutine and
// returns the channel that gets its one result, tagged with tag, and the time
// until its deadline. While a listing runs, as one of an earlier connection
// can, it starts none and returns nil and the time left until the deadline
// of the one that runs, which is not positive once that is late.
func (r *recordings) start(tag recordingTag, project string, launch clientapi.DirectoryLaunch, now time.Time) (result <-chan recordingState, left time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.since.IsZero() {
		return nil, recordingDeadline - time.Since(r.since)
	}
	r.since = time.Now()
	ch := make(chan recordingState, 1)
	go func() {
		text := r.read(project, launch, now)
		r.mu.Lock()
		r.since = time.Time{}
		r.mu.Unlock()
		ch <- recordingState{tag, text}
	}()
	return ch, recordingDeadline
}

// late reports whether a listing runs past its deadline.
func (r *recordings) late() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return !r.since.IsZero() && time.Since(r.since) >= recordingDeadline
}

// list reads the state of launch's recording in project's folder, as of now.
// It opens every folder and file without following a link, reads at most
// maxRecordingEntries names and the headers of at most maxRecordingHeaders
// segments, and writes nothing. A missing project folder is not recorded;
// any other fault is an unknown state.
func (r *recordings) list(project string, launch clientapi.DirectoryLaunch, now time.Time) string {
	dir, state := r.openProject(project)
	if state != "" {
		return state
	}
	defer unix.Close(dir)
	names, err := readNames(dir, maxRecordingEntries)
	if err != nil {
		return recordingUnknown
	}
	names = slices.DeleteFunc(names, func(name string) bool { return !segmentName(name) })
	// The names sort as the segments' starts; the newest comes first.
	slices.Sort(names)
	slices.Reverse(names)
	for i, name := range names {
		if i == maxRecordingHeaders {
			return recordingUnknown
		}
		h, mtime, found := readSegmentHeader(dir, name)
		switch {
		case found == segmentFault:
			return recordingUnknown
		case found != segmentFound:
			continue
		case h.Launch.Epoch != launch.Epoch || h.Launch.Intent != launch.Intent:
			// One recorder writes a project's folder, so a newer segment
			// of another launch means this one is not being recorded.
			return recordingNone
		case now.Sub(mtime) <= recordingFresh:
			return recordingOn
		default:
			return recordingLast + mtime.UTC().Format(recordedLayout)
		}
	}
	return recordingNone
}

// openProject opens the recordings folder and project's folder with the
// listing's checks. state is "" when dir is open (the caller closes it),
// recordingNone when the project has no folder, else recordingUnknown. dir is
// -1 when state is not "".
func (r *recordings) openProject(project string) (dir int, state string) {
	root, err := unix.Openat2(unix.AT_FDCWD, r.path, &unix.OpenHow{
		Flags:   unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
	})
	if err != nil {
		return -1, recordingUnknown
	}
	defer unix.Close(root)
	var st unix.Stat_t
	if unix.Fstat(root, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != r.owner || st.Mode&0o022 != 0 {
		return -1, recordingUnknown
	}
	dir, err = unix.Openat(root, project, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return -1, recordingNone
	}
	if err != nil {
		return -1, recordingUnknown
	}
	if unix.Fstat(dir, &st) != nil || st.Mode != recordingProjectMode || !r.projectOK(st.Uid, st.Gid) {
		unix.Close(dir)
		return -1, recordingUnknown
	}
	return dir, ""
}

// errTooManyNames is a folder with more names than readNames may read.
var errTooManyNames = errors.New("folder holds too many names")

// readNames reads the names in the folder fd, without "." and "..". It gives
// no names and errTooManyNames when the folder holds more than most, and no
// names and the system's error when the folder cannot be read. It reads names
// only and stats nothing. It starts where fd stands, so a second call on the
// same descriptor gives no names.
func readNames(fd, most int) ([]string, error) {
	buf := make([]byte, 32<<10)
	var names []string
	for {
		n, err := unix.Getdents(fd, buf)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return nil, err
		}
		if n <= 0 {
			return names, nil
		}
		_, _, names = unix.ParseDirent(buf[:n], -1, names)
		if len(names) > most {
			return nil, errTooManyNames
		}
	}
}

// segmentName reports whether name is the name of a segment: a start in the
// recorder's layout and the suffix, which parse back to the same name.
func segmentName(name string) bool {
	base, ok := strings.CutSuffix(name, recordingSegmentSuffix)
	if !ok {
		return false
	}
	t, err := time.Parse(recordingSegmentLayout, base)
	return err == nil && t.UTC().Format(recordingSegmentLayout) == base
}

// What a segment name gave.
const (
	segmentFound = iota
	// segmentGone is a name that is gone since the names were read.
	segmentGone
	// segmentVersion is a segment of another format version.
	segmentVersion
	// segmentNone is any other name that gives no segment: a link, not a
	// regular file, or a header that is cut off, damaged or unreadable.
	segmentNone
	// segmentFault is a file the desk may not open or stat.
	segmentFault
)

// readSegmentHeader opens name in the folder dir without following a link and
// reads its header, at most maxRecordingHeader bytes, and the time of its last
// write. Only a regular file is read.
func readSegmentHeader(dir int, name string) (leadrecord.Header, time.Time, int) {
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	switch {
	case errors.Is(err, unix.ENOENT):
		return leadrecord.Header{}, time.Time{}, segmentGone
	case errors.Is(err, unix.ELOOP), errors.Is(err, unix.ENXIO):
		return leadrecord.Header{}, time.Time{}, segmentNone
	case err != nil:
		return leadrecord.Header{}, time.Time{}, segmentFault
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil {
		return leadrecord.Header{}, time.Time{}, segmentFault
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return leadrecord.Header{}, time.Time{}, segmentNone
	}
	h, err := segmentHeader(fdReader(fd))
	switch {
	case errors.Is(err, leadrecord.ErrVersion):
		return leadrecord.Header{}, time.Time{}, segmentVersion
	case err != nil:
		return leadrecord.Header{}, time.Time{}, segmentNone
	}
	return h, time.Unix(st.Mtim.Unix()), segmentFound
}

// segmentHeader reads a segment's header from r, at most maxRecordingHeader
// bytes of it.
func segmentHeader(r io.Reader) (leadrecord.Header, error) {
	rd, err := leadrecord.NewReader(io.LimitReader(r, maxRecordingHeader))
	if err != nil {
		return leadrecord.Header{}, err
	}
	return rd.Header(), nil
}

// fdReader reads a descriptor that the caller closes.
type fdReader int

func (f fdReader) Read(p []byte) (int, error) {
	n, err := unix.Read(int(f), p)
	switch {
	case err != nil:
		return 0, err
	case n == 0 && len(p) > 0:
		return 0, io.EOF
	}
	return n, nil
}

// deskGroupFolder accepts a project's folder that is not the desk account's
// own and whose group is one of the process's groups: the desk cannot know
// the holder's account, and the desk group gives it its read.
func deskGroupFolder(uid, gid uint32) bool {
	if uid == uint32(os.Geteuid()) {
		return false
	}
	if gid == uint32(os.Getegid()) {
		return true
	}
	groups, err := os.Getgroups()
	return err == nil && slices.Contains(groups, int(gid))
}

// validRecordingProject is leadrole.ValidProject, which the recorder requires
// of the folder's name: 1 to 63 of a-z, 0-9 and hyphen, first and last a
// letter or digit.
func validRecordingProject(name string) bool {
	if name == "" || len(name) > maxRecordingProject {
		return false
	}
	for i := 0; i < len(name); i++ {
		switch c := name[i]; {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '-' && i > 0 && i < len(name)-1:
		default:
			return false
		}
	}
	return true
}

// recordingWatch is the worker's side of the listings: the result it waits
// for and the deadline of that listing, or of a listing of an earlier
// connection that still runs.
type recordingWatch struct {
	src    *recordings // nil without the key recordings
	result <-chan recordingState
	late   <-chan time.Time
}

// poll gives the selection of s its recording state: at once when no listing
// is needed or a listing is late, and otherwise by a listing it starts, unless
// one runs. Without the key it does nothing.
func (w *recordingWatch) poll(s *deskState, now time.Time) {
	row := s.row()
	if w.src == nil || row.Target == "" {
		return
	}
	tag := recordingTagOf(row)
	switch {
	case row.Launch == nil || !row.Launch.Valid():
		s.recording = recordingState{tag, recordingNone}
		return
	case !validRecordingProject(row.ProjectID):
		s.recording = recordingState{tag, recordingUnknown}
		return
	}
	if w.result == nil {
		ch, left := w.src.start(tag, row.ProjectID, *row.Launch, now)
		switch {
		case ch != nil:
			w.result, w.late = ch, time.After(left)
		case left <= 0:
			s.recording = recordingState{tag, recordingUnknown}
		case w.late == nil:
			// Another connection's listing runs: wake at its deadline.
			w.late = time.After(left)
		}
		return
	}
	if w.src.late() {
		s.recording = recordingState{tag, recordingUnknown}
	}
}

// take is the answer of the listing the worker waited for. An answer for a
// lead or launch that is no longer selected is dropped, and the selection
// gets a listing of its own. It reports whether the state of s changed.
func (w *recordingWatch) take(s *deskState, r recordingState, now time.Time) bool {
	before := s.recording
	w.result, w.late = nil, nil
	if r.recordingTag == recordingTagOf(s.row()) && s.row().Target != "" {
		s.recording = r
	} else {
		w.poll(s, now)
	}
	return s.recording != before
}

// expire is the deadline of the listing the worker waits for, or of another
// connection's. It reports whether the state of s changed.
func (w *recordingWatch) expire(s *deskState, now time.Time) bool {
	before := s.recording
	w.late = nil
	w.poll(s, now)
	return s.recording != before
}

// recordingText is the text the selection row shows, and empty until a state
// for the selected lead and launch has come.
func (s deskState) recordingText() string {
	row := s.row()
	if row.Target == "" || s.recording.recordingTag != recordingTagOf(row) {
		return ""
	}
	return s.recording.text
}
