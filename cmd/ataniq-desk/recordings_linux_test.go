package main

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/leadholder/recorder"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadrecord"
	"ataniq/internal/leadrole"
	"ataniq/internal/terminalconsole/deskgrid"
)

// recordingsFixture is a recordings folder in a short temporary folder, owned
// by the test user, which the listing takes as root, and a project folder in
// it that the listing takes as the holder's.
type recordingsFixture struct {
	t      *testing.T
	root   string
	src    *recordings
	launch clientapi.DirectoryLaunch
	now    time.Time
}

const recordingsProject = "tools"

func newRecordingsFixture(t *testing.T) *recordingsFixture {
	t.Helper()
	root := filepath.Join(shortDir(t), "rec")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	f := &recordingsFixture{
		t: t, root: root,
		launch: clientapi.DirectoryLaunch{Epoch: 12, Intent: strings.Repeat("a", 32)},
		now:    time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC),
	}
	f.src = newRecordings(root, uint32(os.Getuid()))
	me, group := uint32(os.Getuid()), uint32(os.Getgid())
	f.src.projectOK = func(uid, gid uint32) bool { return uid == me && gid == group }
	f.project(recordingsProject)
	return f
}

// project makes a project folder as the recorder does: setgid, 0750.
func (f *recordingsFixture) project(name string) string {
	f.t.Helper()
	p := filepath.Join(f.root, name)
	if err := os.Mkdir(p, 0o750); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Chmod(p, fs.ModeSetgid|0o750); err != nil {
		f.t.Fatal(err)
	}
	if fi, err := os.Stat(p); err != nil || fi.Mode() != fs.ModeDir|fs.ModeSetgid|0o750 {
		f.t.Fatalf("the project folder has mode %v (%v)", fi.Mode(), err)
	}
	return p
}

func (f *recordingsFixture) path(name string) string {
	return filepath.Join(f.root, recordingsProject, name)
}

func (f *recordingsFixture) list() string {
	f.t.Helper()
	return f.src.list(recordingsProject, f.launch, f.now)
}

func (f *recordingsFixture) wireLaunch() wire.LaunchID {
	return wire.LaunchID{Epoch: f.launch.Epoch, Intent: f.launch.Intent}
}

// header is the bytes of a segment's header for launch, starting at start.
func header(t *testing.T, lead string, launch wire.LaunchID, start time.Time) []byte {
	t.Helper()
	var b bytes.Buffer
	if _, err := leadrecord.NewWriter(&b, leadrecord.Header{Lead: lead, Launch: launch, Start: start, Size: wire.Size{Columns: 80, Rows: 24}}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// segment writes a segment of launch that starts at start, named as the
// recorder names it, whose last write is at mtime. It returns its name.
func (f *recordingsFixture) segment(launch wire.LaunchID, start, mtime time.Time) string {
	f.t.Helper()
	name := recorder.SegmentName(start)
	f.file(name, header(f.t, "tools/lead", launch, start), mtime)
	return name
}

// file writes a file of the project's folder with data and mtime.
func (f *recordingsFixture) file(name string, data []byte, mtime time.Time) {
	f.t.Helper()
	p := f.path(name)
	if err := os.WriteFile(p, data, 0o640); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		f.t.Fatal(err)
	}
}

// tree is every name, mode, size and time of modification below the root.
func (f *recordingsFixture) tree() []string {
	f.t.Helper()
	var out []string
	filepath.WalkDir(f.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			f.t.Fatal(err)
		}
		fi, err := os.Lstat(p)
		if err != nil {
			f.t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s %v %d %d", p, fi.Mode(), fi.Size(), fi.ModTime().UnixNano()))
		return nil
	})
	return out
}

// recordedAt is the row's text for a segment last written at t.
func recordedAt(t time.Time) string { return recordingLast + t.UTC().Format("2006-01-02T15:04:05Z") }

func TestDeskRecordingsListing(t *testing.T) {
	t.Run("folder faults", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			setup func(f *recordingsFixture)
			want  string
		}{
			{"no recordings folder", func(f *recordingsFixture) { os.RemoveAll(f.root) }, recordingUnknown},
			{"recordings folder is a file", func(f *recordingsFixture) {
				os.RemoveAll(f.root)
				os.WriteFile(f.root, nil, 0o644)
			}, recordingUnknown},
			{"recordings folder is a link", func(f *recordingsFixture) {
				moved := f.root + "-real"
				if err := os.Rename(f.root, moved); err != nil {
					f.t.Fatal(err)
				}
				if err := os.Symlink(moved, f.root); err != nil {
					f.t.Fatal(err)
				}
			}, recordingUnknown},
			{"a link above the recordings folder", func(f *recordingsFixture) {
				parent := filepath.Dir(f.root)
				if err := os.Symlink(parent, parent+"/up"); err != nil {
					f.t.Fatal(err)
				}
				f.src.path = filepath.Join(parent, "up", "rec")
			}, recordingUnknown},
			{"recordings folder of another owner", func(f *recordingsFixture) { f.src.owner++ }, recordingUnknown},
			{"group-writable recordings folder", func(f *recordingsFixture) { os.Chmod(f.root, 0o775) }, recordingUnknown},
			{"world-writable recordings folder", func(f *recordingsFixture) { os.Chmod(f.root, 0o757) }, recordingUnknown},
			{"no project folder", func(f *recordingsFixture) { os.RemoveAll(filepath.Join(f.root, recordingsProject)) }, recordingNone},
			{"project folder is a file", func(f *recordingsFixture) {
				p := filepath.Join(f.root, recordingsProject)
				os.RemoveAll(p)
				os.WriteFile(p, nil, 0o640)
			}, recordingUnknown},
			{"project folder is a link", func(f *recordingsFixture) {
				p := filepath.Join(f.root, recordingsProject)
				if err := os.Rename(p, p+"-real"); err != nil {
					f.t.Fatal(err)
				}
				if err := os.Symlink(recordingsProject+"-real", p); err != nil {
					f.t.Fatal(err)
				}
			}, recordingUnknown},
			{"project folder without setgid", func(f *recordingsFixture) { os.Chmod(filepath.Join(f.root, recordingsProject), 0o750) }, recordingUnknown},
			{"project folder readable by others", func(f *recordingsFixture) {
				os.Chmod(filepath.Join(f.root, recordingsProject), fs.ModeSetgid|0o755)
			}, recordingUnknown},
			{"project folder writable by its group", func(f *recordingsFixture) {
				os.Chmod(filepath.Join(f.root, recordingsProject), fs.ModeSetgid|0o770)
			}, recordingUnknown},
			{"project folder sticky", func(f *recordingsFixture) {
				os.Chmod(filepath.Join(f.root, recordingsProject), fs.ModeSetgid|fs.ModeSticky|0o750)
			}, recordingUnknown},
			{"project folder of the wrong owner or group", func(f *recordingsFixture) {
				f.src.projectOK = func(uint32, uint32) bool { return false }
			}, recordingUnknown},
			{"empty project folder", func(f *recordingsFixture) {
				os.Remove(f.path(recorder.SegmentName(f.now.Add(-time.Minute))))
			}, recordingNone},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newRecordingsFixture(t)
				f.segment(f.wireLaunch(), f.now.Add(-time.Minute), f.now)
				tc.setup(f)
				if got := f.list(); got != tc.want {
					t.Fatalf("%q, want %q", got, tc.want)
				}
			})
		}
	})

	t.Run("the four answers", func(t *testing.T) {
		f := newRecordingsFixture(t)
		older := f.segment(f.wireLaunch(), f.now.Add(-2*time.Hour), f.now.Add(-time.Hour))
		for _, tc := range []struct {
			mtime time.Time
			want  string
		}{
			{f.now, recordingOn},
			{f.now.Add(-time.Minute), recordingOn},
			{f.now.Add(-recordingFresh), recordingOn},
			{f.now.Add(-recordingFresh - time.Second), recordedAt(f.now.Add(-recordingFresh - time.Second))},
			{f.now.Add(-30 * 24 * time.Hour), recordedAt(f.now.Add(-30 * 24 * time.Hour))},
			{f.now.Add(time.Hour), recordingOn}, // a write in the future is recent
		} {
			name := f.segment(f.wireLaunch(), f.now.Add(-time.Hour), tc.mtime)
			if got := f.list(); got != tc.want {
				t.Errorf("last write %v: %q, want %q", tc.mtime, got, tc.want)
			}
			os.Remove(f.path(name))
		}
		if got, want := f.list(), recordedAt(f.now.Add(-time.Hour)); got != want {
			t.Errorf("the older segment: %q, want %q", got, want)
		}
		// A newer segment of another launch decides, whatever is older.
		for _, other := range []wire.LaunchID{
			{Epoch: f.launch.Epoch + 1, Intent: f.launch.Intent},
			{Epoch: f.launch.Epoch, Intent: strings.Repeat("b", 32)},
		} {
			name := f.segment(other, f.now.Add(-time.Minute), f.now)
			if got := f.list(); got != recordingNone {
				t.Errorf("a newer segment of launch %+v: %q", other, got)
			}
			os.Remove(f.path(name))
		}
		os.Remove(f.path(older))
		if got := f.list(); got != recordingNone {
			t.Errorf("no segment: %q", got)
		}
	})

	t.Run("a header without its snapshot is a segment", func(t *testing.T) {
		f := newRecordingsFixture(t)
		// segment writes the header only.
		f.segment(f.wireLaunch(), f.now.Add(-time.Minute), f.now)
		if got := f.list(); got != recordingOn {
			t.Fatalf("%q", got)
		}
	})

	t.Run("names that are no segment are never opened", func(t *testing.T) {
		f := newRecordingsFixture(t)
		start := f.now.Add(-time.Minute)
		good := recorder.SegmentName(start)
		// Unreadable, so that opening one would make the state unknown.
		for _, name := range []string{
			recorder.StartFileName, "x.seg", strings.TrimSuffix(good, ".seg"), good + ".tmp",
			strings.Replace(good, ".", "", 1), strings.ToLower(good), strings.Replace(good, "Z", "+0000", 1),
			"9" + good, strings.Replace(good, ".seg", ".SEG", 1), "20261302T030405.678Z.seg",
		} {
			if err := os.WriteFile(f.path(name), header(t, "tools/lead", f.wireLaunch(), start), 0); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range []string{recorder.StartTempName, "capture"} {
			if err := os.Mkdir(f.path(name), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if got := f.list(); got != recordingNone {
			t.Fatalf("%q", got)
		}
		f.segment(f.wireLaunch(), start.Add(-time.Hour), f.now.Add(-time.Hour))
		if got, want := f.list(), recordedAt(f.now.Add(-time.Hour)); got != want {
			t.Fatalf("%q, want %q", got, want)
		}
	})

	t.Run("a name that gives no segment is passed over", func(t *testing.T) {
		damagedHeader := header(t, "tools/lead", recordingsFixtureLaunch(), time.UnixMilli(5))
		damagedHeader[len(damagedHeader)-1] ^= 1
		otherVersion := header(t, "tools/lead", recordingsFixtureLaunch(), time.UnixMilli(5))
		otherVersion[11] = 2
		cutOff := header(t, "tools/lead", recordingsFixtureLaunch(), time.UnixMilli(5))[:40]
		for _, tc := range []struct {
			name string
			make func(f *recordingsFixture, name string)
		}{
			{"damaged", func(f *recordingsFixture, name string) { f.file(name, damagedHeader, f.now) }},
			{"of another version", func(f *recordingsFixture, name string) { f.file(name, otherVersion, f.now) }},
			{"cut off", func(f *recordingsFixture, name string) { f.file(name, cutOff, f.now) }},
			{"empty", func(f *recordingsFixture, name string) { f.file(name, nil, f.now) }},
			{"zeros", func(f *recordingsFixture, name string) { f.file(name, make([]byte, 4096), f.now) }},
			{"garbage", func(f *recordingsFixture, name string) { f.file(name, bytes.Repeat([]byte("x"), 4096), f.now) }},
			{"a link to a segment", func(f *recordingsFixture, name string) {
				target := f.segment(f.wireLaunch(), f.now.Add(-30*time.Minute), f.now)
				os.Rename(f.path(target), filepath.Join(f.root, "elsewhere"))
				if err := os.Symlink("../elsewhere", f.path(name)); err != nil {
					f.t.Fatal(err)
				}
			}},
			{"a folder", func(f *recordingsFixture, name string) { os.Mkdir(f.path(name), 0o750) }},
			{"a pipe", func(f *recordingsFixture, name string) {
				if err := syscall.Mkfifo(f.path(name), 0o640); err != nil {
					f.t.Fatal(err)
				}
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newRecordingsFixture(t)
				f.segment(f.wireLaunch(), f.now.Add(-2*time.Hour), f.now.Add(-time.Hour))
				tc.make(f, recorder.SegmentName(f.now.Add(-time.Minute)))
				if got, want := f.list(), recordedAt(f.now.Add(-time.Hour)); got != want {
					t.Fatalf("%q, want %q", got, want)
				}
			})
		}
	})

	t.Run("a segment the desk may not open", func(t *testing.T) {
		f := newRecordingsFixture(t)
		f.segment(f.wireLaunch(), f.now.Add(-2*time.Hour), f.now.Add(-time.Hour))
		name := f.segment(f.wireLaunch(), f.now.Add(-time.Minute), f.now)
		os.Chmod(f.path(name), 0)
		if got := f.list(); got != recordingUnknown {
			t.Fatalf("%q", got)
		}
	})

	t.Run("at most eight headers", func(t *testing.T) {
		for _, damaged := range []int{maxRecordingHeaders - 1, maxRecordingHeaders} {
			f := newRecordingsFixture(t)
			f.segment(f.wireLaunch(), f.now.Add(-2*time.Hour), f.now.Add(-time.Hour))
			for i := range damaged {
				f.file(recorder.SegmentName(f.now.Add(-time.Duration(i+1)*time.Minute)), []byte("no segment"), f.now)
			}
			want := recordedAt(f.now.Add(-time.Hour))
			if damaged == maxRecordingHeaders {
				want = recordingUnknown
			}
			if got := f.list(); got != want {
				t.Errorf("%d damaged newer names: %q, want %q", damaged, got, want)
			}
		}
		// Eight names that give no segment and no ninth: nothing is left
		// unread, so there is no segment.
		f := newRecordingsFixture(t)
		for i := range maxRecordingHeaders {
			f.file(recorder.SegmentName(f.now.Add(-time.Duration(i+1)*time.Minute)), []byte("no segment"), f.now)
		}
		if got := f.list(); got != recordingNone {
			t.Errorf("exactly %d names that give no segment: %q", maxRecordingHeaders, got)
		}
	})

	t.Run("at most so many entries", func(t *testing.T) {
		f := newRecordingsFixture(t)
		f.segment(f.wireLaunch(), f.now.Add(-time.Minute), f.now)
		for i := 1; i < maxRecordingEntries; i++ {
			if err := os.WriteFile(f.path(fmt.Sprintf("f%d", i)), nil, 0o640); err != nil {
				t.Fatal(err)
			}
		}
		if got := f.list(); got != recordingOn {
			t.Fatalf("a full folder: %q", got)
		}
		os.WriteFile(f.path("one-more"), nil, 0o640)
		if got := f.list(); got != recordingUnknown {
			t.Fatalf("a folder over the bound: %q", got)
		}
	})

	t.Run("the longest header", func(t *testing.T) {
		f := newRecordingsFixture(t)
		lead := strings.Repeat("l", wire.MaxLead)
		start := f.now.Add(-time.Minute)
		b := header(t, lead, f.wireLaunch(), start)
		if len(b) > maxRecordingHeader {
			t.Fatalf("a header of %d bytes is over the bound of %d", len(b), maxRecordingHeader)
		}
		name := recorder.SegmentName(start)
		// What follows the header is not read.
		f.file(name, append(b, bytes.Repeat([]byte{0xff}, 1<<20)...), f.now)
		dir, err := syscall.Open(filepath.Join(f.root, recordingsProject), syscall.O_RDONLY|syscall.O_DIRECTORY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer syscall.Close(dir)
		h, mtime, found := readSegmentHeader(dir, name)
		if found != segmentFound || h.Lead != lead || h.Launch != f.wireLaunch() || !h.Start.Equal(start) || !mtime.Equal(f.now) {
			t.Fatalf("%v %+v %v", found, h, mtime)
		}
		if got := f.list(); got != recordingOn {
			t.Fatalf("%q", got)
		}
		// Of a header followed by much data at most the bound is read.
		for _, data := range [][]byte{
			append(b, bytes.Repeat([]byte{0xff}, 1<<20)...),
			append(header(t, "tools/lead", f.wireLaunch(), start), make([]byte, 1<<20)...),
			bytes.Repeat([]byte("x"), 1<<20),
			make([]byte, 1<<20),
		} {
			r := &countingReader{r: bytes.NewReader(data)}
			segmentHeader(r)
			if r.n > maxRecordingHeader {
				t.Errorf("read %d bytes, over the bound of %d", r.n, maxRecordingHeader)
			}
		}
	})

	t.Run("the listing writes nothing", func(t *testing.T) {
		f := newRecordingsFixture(t)
		f.segment(f.wireLaunch(), f.now.Add(-2*time.Hour), f.now.Add(-time.Hour))
		f.file(recorder.SegmentName(f.now.Add(-time.Minute)), []byte("damaged"), f.now)
		f.file(recorder.StartFileName, []byte("2026-03-04T03:06:07.000Z\n"), f.now)
		before := f.tree()
		for range 3 {
			f.list()
		}
		if after := f.tree(); !slices.Equal(before, after) {
			t.Fatalf("before %q\nafter %q", before, after)
		}
	})
}

// The parts of the listing tell apart what the listing itself does not: which
// fault the names gave, and a name that is gone or of another format version
// from one that is no segment. For list this test holds only that it passes
// over a segment of another format version and counts it as one of its headers.
// A name that is gone takes the same branch in list; no test holds that.
func TestDeskRecordingsOutcomes(t *testing.T) {
	f := newRecordingsFixture(t)
	start := f.now.Add(-time.Minute)
	version := header(t, "tools/lead", f.wireLaunch(), start)
	version[11] = 2
	good := f.segment(f.wireLaunch(), start, f.now)

	dir, state := f.src.openProject(recordingsProject)
	if state != "" || dir < 0 {
		t.Fatalf("the project folder: %d %q", dir, state)
	}
	defer syscall.Close(dir)
	if gone, state := f.src.openProject("absent"); gone != -1 || state != recordingNone {
		t.Errorf("a missing project folder: %d %q", gone, state)
	}
	f.src.owner++
	if refused, state := f.src.openProject(recordingsProject); refused != -1 || state != recordingUnknown {
		t.Errorf("a refused recordings folder: %d %q", refused, state)
	}
	f.src.owner--

	if names, err := readNames(dir, 0); names != nil || err != errTooManyNames {
		t.Errorf("one name over the bound: %q %v", names, err)
	}
	if _, err := syscall.Seek(dir, 0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if names, err := readNames(dir, 1); err != nil || !slices.Equal(names, []string{good}) {
		t.Errorf("a folder at the bound: %q %v", names, err)
	}
	file, err := syscall.Open(f.path(good), syscall.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(file)
	if names, err := readNames(file, 1); names != nil || err != syscall.ENOTDIR {
		t.Errorf("a file read as a folder: %q %v", names, err)
	}

	f.file("version", version, f.now)
	f.file("damaged", []byte("no segment"), f.now)
	f.file("closed", version, f.now)
	os.Chmod(f.path("closed"), 0)
	if err := os.Symlink(good, f.path("link")); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int{
		good: segmentFound, "absent": segmentGone, "version": segmentVersion,
		"damaged": segmentNone, "link": segmentNone, "closed": segmentFault,
	} {
		if _, _, got := readSegmentHeader(dir, name); got != want {
			t.Errorf("%s: outcome %d, want %d", name, got, want)
		}
	}

	// A header of another version counts as one of the headers.
	for i := range maxRecordingHeaders {
		if got := f.list(); got != recordingOn {
			t.Errorf("%d newer headers of another version: %q", i, got)
		}
		f.file(recorder.SegmentName(f.now.Add(time.Duration(i)*time.Second)), version, f.now)
	}
	if got := f.list(); got != recordingUnknown {
		t.Errorf("%d newer headers of another version: %q", maxRecordingHeaders, got)
	}
}

// countingReader counts the bytes read through it.
type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func recordingsFixtureLaunch() wire.LaunchID {
	return wire.LaunchID{Epoch: 12, Intent: strings.Repeat("a", 32)}
}

// The desk's copies of the recorder's names, the project rule and the dev
// band's time form are held to their sources.
func TestDeskRecordingsCopies(t *testing.T) {
	for _, start := range []time.Time{
		time.UnixMilli(1), time.Date(2026, 1, 2, 3, 4, 5, 678e6, time.UTC),
		time.Date(2026, 1, 2, 3, 4, 5, 678e6, time.FixedZone("x", -9*3600)),
		time.Date(9999, 12, 31, 23, 59, 59, 999e6, time.UTC),
	} {
		name := recorder.SegmentName(start)
		if got := start.UTC().Format(recordingSegmentLayout) + recordingSegmentSuffix; got != name || !segmentName(name) {
			t.Errorf("%v: the desk names %q, the recorder %q", start, got, name)
		}
	}
	if !strings.HasSuffix(recorder.SegmentName(time.UnixMilli(1)), recordingSegmentSuffix) || recorder.SegmentSuffix != recordingSegmentSuffix {
		t.Error("the suffix differs from the recorder's")
	}

	for _, name := range []string{
		"", "a", "tools", "a-b", "-a", "a-", "A", "a_b", "a.b", "a/b", "0", "9-9", "a--b",
		strings.Repeat("a", 63), strings.Repeat("a", 64), "é", "a b", "..",
	} {
		if got, want := validRecordingProject(name), leadrole.ValidProject(name); got != want {
			t.Errorf("project %q: %v, leadrole says %v", name, got, want)
		}
	}
	if maxRecordingProject != leadrole.MaxProjectLen {
		t.Error("the longest project key differs")
	}

	for _, at := range []time.Time{
		time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		time.Date(2026, 12, 31, 23, 59, 59, 999e6, time.FixedZone("x", -9*3600)),
	} {
		text, _ := deskgrid.DevBandText("", at, at)
		if !strings.Contains(text, " expires "+at.UTC().Format(recordedLayout)) {
			t.Errorf("the dev band shows %q, the desk %q", text, at.UTC().Format(recordedLayout))
		}
		if got := recordedAt(at); got != recordingLast+at.UTC().Format(recordedLayout) {
			t.Errorf("%q", got)
		}
	}

	// A segment ends after at most an hour, and the age rule keeps 30 days.
	if perMonth := 30 * 24; maxRecordingEntries < 4*perMonth {
		t.Errorf("a bound of %d entries is not well above %d segments", maxRecordingEntries, perMonth)
	}
	if maxRecordingHeaders < 1 || maxRecordingHeaders > 16 {
		t.Errorf("%d headers", maxRecordingHeaders)
	}
}

func TestDeskRecordingsGroupFolder(t *testing.T) {
	me, group := uint32(os.Geteuid()), uint32(os.Getegid())
	if deskGroupFolder(me, group) {
		t.Error("accepted a folder of the desk's own account")
	}
	if !deskGroupFolder(me+1, group) {
		t.Error("refused a folder of another account in the desk's group")
	}
	groups, _ := os.Getgroups()
	for _, g := range groups {
		if !deskGroupFolder(me+1, uint32(g)) {
			t.Errorf("refused group %d", g)
		}
	}
	other := uint32(1)
	for slices.Contains(groups, int(other)) || other == group {
		other++
	}
	if deskGroupFolder(me+1, other) {
		t.Errorf("accepted group %d, not one of the process's", other)
	}
}
