package main

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/leadholder/recorder"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadrecord"

	"golang.org/x/sys/unix"
)

// playSourceLead is the lead whose recording the tests list. Every segment is
// made up, in a temporary folder.
const playSourceLead = "tools/lead"

func playSourceHeader(f *recordingsFixture, start time.Time) leadrecord.Header {
	return leadrecord.Header{Lead: playSourceLead, Launch: f.wireLaunch(), Start: start, Size: wire.Size{Columns: 80, Rows: 24}}
}

// playSourceRecords are a snapshot and three outputs, of which the first is
// longer than what a reader reads ahead.
func playSourceRecords(t *testing.T) []leadrecord.Record {
	t.Helper()
	snapshot, err := wire.EncodeSnapshot(7, []byte("made-up snapshot"))
	if err != nil {
		t.Fatal(err)
	}
	recs := []leadrecord.Record{{At: 0, Frame: wire.Frame{Type: wire.TypeSnapshot, Payload: snapshot}}}
	pos := uint64(7)
	for i, data := range [][]byte{bytes.Repeat([]byte("long "), 4000), []byte("second"), []byte("third")} {
		payload, err := wire.EncodeOutput(pos, data)
		if err != nil {
			t.Fatal(err)
		}
		pos += uint64(len(data))
		recs = append(recs, leadrecord.Record{At: time.Duration(i+1) * time.Second, Frame: wire.Frame{Type: wire.TypeOutput, Payload: payload}})
	}
	return recs
}

// playSourceBytes is a segment with the header h and recs, and the offset at
// which each record ends.
func playSourceBytes(t *testing.T, h leadrecord.Header, recs []leadrecord.Record) (data []byte, ends []int) {
	t.Helper()
	var b bytes.Buffer
	w, err := leadrecord.NewWriter(&b, h)
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range recs {
		if err := w.Append(rec); err != nil {
			t.Fatal(err)
		}
		ends = append(ends, b.Len())
	}
	return b.Bytes(), ends
}

// playSourceSegment writes a segment with records whose name is h's start.
func playSourceSegment(f *recordingsFixture, h leadrecord.Header, mtime time.Time) string {
	f.t.Helper()
	data, _ := playSourceBytes(f.t, h, playSourceRecords(f.t))
	name := recorder.SegmentName(h.Start)
	f.file(name, data, mtime)
	return name
}

// playSourceFolder opens the fixture's project folder until the test ends.
func playSourceFolder(f *recordingsFixture) int {
	f.t.Helper()
	dir, state := f.src.openPlayFolder(recordingsProject)
	if state != "" || dir < 0 {
		f.t.Fatalf("the project folder: %d %q", dir, state)
	}
	f.t.Cleanup(func() { unix.Close(dir) })
	return dir
}

func playSourceNoProgress(int, int) {}
func playSourceNoStop() bool        { return false }

// playSourceOnly lists the folder, which must hold one entry, and returns the
// open folder and the entry.
func playSourceOnly(f *recordingsFixture) (int, playEntry) {
	f.t.Helper()
	dir := playSourceFolder(f)
	c, state := readCatalog(dir, playSourceLead, maxPlayEntries, f.now, playSourceNoProgress, playSourceNoStop)
	if state != "" || len(c.entries) != 1 || c.entries[0].kind != playSegment {
		f.t.Fatalf("%q %+v", state, c)
	}
	return dir, c.entries[0]
}

func playSourceSameEntry(a, b playEntry) bool {
	return a.name == b.name && a.kind == b.kind && a.start.Equal(b.start) && a.mtime.Equal(b.mtime) &&
		a.h.Lead == b.h.Lead && a.h.Launch == b.h.Launch && a.h.Size == b.h.Size && a.h.Start.Equal(b.h.Start)
}

func playSourceSameRecord(a, b leadrecord.Record) bool {
	return a.At == b.At && a.Frame.Type == b.Frame.Type && bytes.Equal(a.Frame.Payload, b.Frame.Payload)
}

// playSourcePass reads p to its error.
func playSourcePass(p *playReader) (recs []leadrecord.Record, err error) {
	for {
		rec, err := p.next()
		if err != nil {
			return recs, err
		}
		recs = append(recs, rec)
	}
}

func TestPlaybackCatalog(t *testing.T) {
	f := newRecordingsFixture(t)
	minute := func(i int) time.Time { return f.now.Add(-2*time.Hour + time.Duration(i)*time.Minute) }
	named := func(i int) string { return recorder.SegmentName(minute(i)) }
	older := playSourceHeader(f, minute(0))
	older.Launch = wire.LaunchID{Epoch: 11, Intent: strings.Repeat("b", 32)}
	resized := playSourceHeader(f, minute(11))
	resized.Size = wire.Size{Columns: 132, Rows: 43}
	otherLead := playSourceHeader(f, minute(1))
	otherLead.Lead = "tools/other"

	// Written from the newest name to the oldest.
	want := []playEntry{
		{kind: playSegment, h: resized, mtime: f.now.Add(-time.Minute)},
		{kind: playSegment, h: playSourceHeader(f, minute(3)), mtime: f.now.Add(-time.Hour)},
		{kind: playSegment, h: older, mtime: f.now.Add(-90 * time.Minute)},
	}
	for i := range want {
		want[i].name = playSourceSegment(f, want[i].h, want[i].mtime)
		want[i].start = want[i].h.Start
	}
	playSourceSegment(f, otherLead, f.now)
	// Another lead's segment is that lead's whatever its start is.
	f.file(named(10), header(t, "tools/other", f.wireLaunch(), minute(1)), f.now)

	version := header(t, playSourceLead, f.wireLaunch(), minute(2))
	version[11] = 2
	f.file(named(2), version, f.now)
	if err := os.Symlink(named(3), f.path(named(4))); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(f.path(named(5)), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(f.path(named(6)), 0o640); err != nil {
		t.Fatal(err)
	}
	f.file(named(7), header(t, playSourceLead, f.wireLaunch(), minute(7)), f.now)
	if err := os.Chmod(f.path(named(7)), 0); err != nil {
		t.Fatal(err)
	}
	f.file(named(8), header(t, playSourceLead, f.wireLaunch(), minute(8))[:40], f.now)
	f.file(named(9), header(t, playSourceLead, f.wireLaunch(), minute(9).Add(time.Millisecond)), f.now)
	want = append(want, playEntry{name: named(2), start: minute(2), kind: playOtherVersion})
	for i := 4; i <= 9; i++ {
		want = append(want, playEntry{name: named(i), start: minute(i), kind: playUnreadable})
	}
	slices.SortFunc(want, func(a, b playEntry) int { return a.start.Compare(b.start) })

	f.file(recorder.StartFileName, []byte("2026-03-04T03:06:07.000Z\n"), f.now)
	f.file("notes.txt", header(t, playSourceLead, f.wireLaunch(), minute(12)), f.now)
	if err := os.Mkdir(f.path("capture"), 0o700); err != nil {
		t.Fatal(err)
	}

	before := f.tree()
	dir := playSourceFolder(f)
	type answer struct {
		c     playCatalog
		state string
		calls [][2]int
	}
	listed := make(chan answer, 1)
	go func() {
		var a answer
		a.c, a.state = readCatalog(dir, playSourceLead, maxPlayEntries, f.now,
			func(done, total int) { a.calls = append(a.calls, [2]int{done, total}) }, playSourceNoStop)
		listed <- a
	}()
	var got answer
	select {
	case got = <-listed:
	case <-time.After(holderPatience):
		t.Fatal("the listing hangs")
	}
	if got.state != "" || got.c.otherLeads != 2 || !got.c.listed.Equal(f.now) {
		t.Errorf("%q, %d segments of other leads, listed %v", got.state, got.c.otherLeads, got.c.listed)
	}
	if !slices.EqualFunc(got.c.entries, want, playSourceSameEntry) {
		t.Errorf("entries\n%+v\nwant\n%+v", got.c.entries, want)
	}
	var calls [][2]int
	for i := range 13 {
		calls = append(calls, [2]int{i, 12})
	}
	if !slices.Equal(got.calls, calls) {
		t.Errorf("progress %v, want %v", got.calls, calls)
	}
	if after := f.tree(); !slices.Equal(before, after) {
		t.Errorf("the listing changed the folder: before %q\nafter %q", before, after)
	}

	t.Run("no segment", func(t *testing.T) {
		f := newRecordingsFixture(t)
		var calls [][2]int
		c, state := readCatalog(playSourceFolder(f), playSourceLead, maxPlayEntries, f.now,
			func(done, total int) { calls = append(calls, [2]int{done, total}) }, playSourceNoStop)
		if state != "" || len(c.entries) != 0 || c.otherLeads != 0 || !slices.Equal(calls, [][2]int{{0, 0}}) {
			t.Errorf("%q %+v, progress %v", state, c, calls)
		}
	})

	t.Run("gone before its open", func(t *testing.T) {
		f := newRecordingsFixture(t)
		var names []string
		for i := range 3 {
			names = append(names, playSourceSegment(f, playSourceHeader(f, minute(i)), f.now))
		}
		c, state := readCatalog(playSourceFolder(f), playSourceLead, maxPlayEntries, f.now, func(done, total int) {
			if total != 3 {
				t.Errorf("a total of %d", total)
			}
			if done == 1 {
				os.Remove(f.path(names[1]))
			}
		}, playSourceNoStop)
		if state != "" || c.otherLeads != 0 || len(c.entries) != 2 || c.entries[0].name != names[0] || c.entries[1].name != names[2] {
			t.Errorf("%q %+v", state, c)
		}
	})

	t.Run("names that cannot be read", func(t *testing.T) {
		f := newRecordingsFixture(t)
		file, err := unix.Open(f.path(playSourceSegment(f, playSourceHeader(f, minute(0)), f.now)), unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer unix.Close(file)
		c, state := readCatalog(file, playSourceLead, maxPlayEntries, f.now, playSourceNoProgress, playSourceNoStop)
		if state != recordingUnknown || len(c.entries) != 0 {
			t.Errorf("%q %+v", state, c)
		}
	})
}

// Playback has the folder checks of the recording status.
func TestPlaybackCatalogFolderChecks(t *testing.T) {
	project := func(f *recordingsFixture) string { return filepath.Join(f.root, recordingsProject) }
	swap := func(f *recordingsFixture, p string) {
		if err := os.Rename(p, p+"-real"); err != nil {
			f.t.Fatal(err)
		}
		if err := os.Symlink(p+"-real", p); err != nil {
			f.t.Fatal(err)
		}
	}
	chmod := func(f *recordingsFixture, p string, mode fs.FileMode) {
		if err := os.Chmod(p, mode); err != nil {
			f.t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name  string
		setup func(f *recordingsFixture)
		want  string
	}{
		{"a good folder", func(*recordingsFixture) {}, ""},
		{"no recordings folder", func(f *recordingsFixture) { os.RemoveAll(f.root) }, recordingUnknown},
		{"recordings folder of another owner", func(f *recordingsFixture) { f.src.owner++ }, recordingUnknown},
		{"group-writable recordings folder", func(f *recordingsFixture) { chmod(f, f.root, 0o775) }, recordingUnknown},
		{"world-writable recordings folder", func(f *recordingsFixture) { chmod(f, f.root, 0o757) }, recordingUnknown},
		{"recordings folder is a link", func(f *recordingsFixture) { swap(f, f.root) }, recordingUnknown},
		{"a link above the recordings folder", func(f *recordingsFixture) {
			parent := filepath.Dir(f.root)
			if err := os.Symlink(parent, parent+"/up"); err != nil {
				f.t.Fatal(err)
			}
			f.src.path = filepath.Join(parent, "up", "rec")
		}, recordingUnknown},
		{"project folder is a link", func(f *recordingsFixture) { swap(f, project(f)) }, recordingUnknown},
		{"project folder without setgid", func(f *recordingsFixture) { chmod(f, project(f), 0o750) }, recordingUnknown},
		{"project folder readable by others", func(f *recordingsFixture) { chmod(f, project(f), fs.ModeSetgid|0o755) }, recordingUnknown},
		{"project folder of the wrong owner or group", func(f *recordingsFixture) {
			f.src.projectOK = func(uint32, uint32) bool { return false }
		}, recordingUnknown},
		{"no project folder", func(f *recordingsFixture) { os.RemoveAll(project(f)) }, recordingNone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRecordingsFixture(t)
			name := playSourceSegment(f, playSourceHeader(f, f.now.Add(-time.Minute)), f.now)
			tc.setup(f)
			status := tc.want
			if status == "" {
				status = recordingOn
			}
			if got := f.list(); got != status {
				t.Errorf("the recording status is %q, want %q", got, status)
			}
			dir, state := f.src.openPlayFolder(recordingsProject)
			if state != tc.want || (state != "") != (dir == -1) {
				t.Fatalf("%d %q, want %q", dir, state, tc.want)
			}
			if state != "" {
				return
			}
			defer unix.Close(dir)
			c, state := readCatalog(dir, playSourceLead, maxPlayEntries, f.now, playSourceNoProgress, playSourceNoStop)
			if state != "" || len(c.entries) != 1 || c.entries[0].name != name {
				t.Errorf("%q %+v", state, c)
			}
		})
	}

	// Each refused key is one for which the open itself answers otherwise.
	t.Run("a refused project key", func(t *testing.T) {
		f := newRecordingsFixture(t)
		for key, opened := range map[string]string{"../rec/" + recordingsProject: "", "Missing": recordingNone} {
			dir, state := f.src.openProject(key)
			if state != opened {
				t.Errorf("%q: the open answers %q, want %q", key, state, opened)
			}
			if state == "" {
				unix.Close(dir)
			}
			if dir, state := f.src.openPlayFolder(key); dir != -1 || state != recordingUnknown {
				t.Errorf("%q: %d %q", key, dir, state)
			}
		}
	})
}

func TestPlaybackCatalogBound(t *testing.T) {
	const most = 5
	f := newRecordingsFixture(t)
	playSourceSegment(f, playSourceHeader(f, f.now.Add(-time.Minute)), f.now)
	for _, name := range []string{"a", "b", recorder.StartFileName, "x.seg"} {
		f.file(name, nil, f.now)
	}
	c, state := readCatalog(playSourceFolder(f), playSourceLead, most, f.now, playSourceNoProgress, playSourceNoStop)
	if state != "" || len(c.entries) != 1 {
		t.Errorf("a folder of %d entries: %q %+v", most, state, c)
	}
	f.file("one-more", nil, f.now)
	c, state = readCatalog(playSourceFolder(f), playSourceLead, most, f.now,
		func(int, int) { t.Error("progress for a folder over the bound") }, playSourceNoStop)
	if state != playTooMany || len(c.entries) != 0 {
		t.Errorf("a folder of %d entries: %q %+v", most+1, state, c)
	}

	// The numbers are the recorder's defaults, which it does not export.
	const (
		days         = 30             // the age rule
		earlyEnds    = days * 24 * 60 // one try a minute
		fullSegments = 256            // of 4 MiB in the cap of 1 GiB
		hourly       = days * 24      // one segment an hour
		otherNames   = 16             // the period file, the capture folder and the like
	)
	if maxPlayEntries != 1<<16 || maxPlayEntries < earlyEnds+fullSegments+hourly+otherNames {
		t.Errorf("a bound of %d entries", maxPlayEntries)
	}
}

// The owner can end a long listing between two files.
func TestPlaybackCatalogStop(t *testing.T) {
	const names = 5
	f := newRecordingsFixture(t)
	for i := range names {
		h := playSourceHeader(f, f.now.Add(time.Duration(i-names)*time.Minute))
		if i == 0 {
			h.Lead = "tools/other"
		}
		playSourceSegment(f, h, f.now)
	}
	for _, k := range []int{0, 2, names - 1} {
		asked, shown := 0, 0
		c, state := readCatalog(playSourceFolder(f), playSourceLead, maxPlayEntries, f.now,
			func(int, int) { shown++ }, func() bool { asked++; return asked > k })
		if state != playStopped || shown != k || asked != k+1 {
			t.Errorf("stop from call %d on: %q after %d progress calls and %d questions", k+1, state, shown, asked)
		}
		if len(c.entries) != 0 || c.otherLeads != 0 || !c.listed.IsZero() {
			t.Errorf("stop from call %d on: the catalog is not empty: %+v", k+1, c)
		}
	}
}

// What is played is what was listed.
func TestPlaybackSegmentOpen(t *testing.T) {
	replace := func(change func(h *leadrecord.Header)) func(*recordingsFixture, *playEntry) {
		return func(f *recordingsFixture, e *playEntry) {
			h := e.h
			change(&h)
			data, _ := playSourceBytes(f.t, h, playSourceRecords(f.t))
			f.file("new", data, f.now)
			if err := os.Rename(f.path("new"), f.path(e.name)); err != nil {
				f.t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		name   string
		change func(f *recordingsFixture, e *playEntry)
		ok     bool
	}{
		{"as listed", func(*recordingsFixture, *playEntry) {}, true},
		{"a copy with the same header", replace(func(*leadrecord.Header) {}), true},
		{"another epoch", replace(func(h *leadrecord.Header) { h.Launch.Epoch++ }), false},
		{"another intent", replace(func(h *leadrecord.Header) { h.Launch.Intent = strings.Repeat("b", 32) }), false},
		{"another start", replace(func(h *leadrecord.Header) { h.Start = h.Start.Add(time.Millisecond) }), false},
		{"another size", replace(func(h *leadrecord.Header) { h.Size.Rows++ }), false},
		{"another lead", replace(func(h *leadrecord.Header) { h.Lead = "tools/other" }), false},
		{"a link to the same segment", func(f *recordingsFixture, e *playEntry) {
			if err := os.Rename(f.path(e.name), f.path("moved")); err != nil {
				f.t.Fatal(err)
			}
			if err := os.Symlink("moved", f.path(e.name)); err != nil {
				f.t.Fatal(err)
			}
		}, false},
		{"a pipe", func(f *recordingsFixture, e *playEntry) {
			os.Remove(f.path(e.name))
			if err := unix.Mkfifo(f.path(e.name), 0o640); err != nil {
				f.t.Fatal(err)
			}
		}, false},
		{"gone", func(f *recordingsFixture, e *playEntry) { os.Remove(f.path(e.name)) }, false},
		// The file is good, so only the kind refuses these.
		{"an unreadable entry", func(_ *recordingsFixture, e *playEntry) { e.kind = playUnreadable }, false},
		{"an entry of another version", func(_ *recordingsFixture, e *playEntry) { e.kind = playOtherVersion }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRecordingsFixture(t)
			playSourceSegment(f, playSourceHeader(f, f.now.Add(-time.Minute)), f.now)
			dir, e := playSourceOnly(f)
			tc.change(f, &e)
			p, err := openPlaySegment(dir, e, maxPlaySegment)
			if !tc.ok {
				if p != nil || err != errPlayUnreadable {
					t.Fatalf("%v %v", p, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer p.close()
			if recs, err := playSourcePass(p); len(recs) != 4 || err != io.EOF {
				t.Errorf("%d records, then %v", len(recs), err)
			}
		})
	}
}

func TestPlaybackSegmentRead(t *testing.T) {
	recs := playSourceRecords(t)
	start := time.Date(2026, 3, 4, 5, 5, 7, 0, time.UTC)
	name := recorder.SegmentName(start)
	segment := func(f *recordingsFixture) ([]byte, []int) {
		return playSourceBytes(f.t, playSourceHeader(f, start), recs)
	}
	open := func(f *recordingsFixture, data []byte, most int64) (int, *playReader) {
		f.t.Helper()
		f.file(name, data, f.now)
		dir, e := playSourceOnly(f)
		p, err := openPlaySegment(dir, e, most)
		if err != nil {
			f.t.Fatal(err)
		}
		f.t.Cleanup(p.close)
		return dir, p
	}

	betweens := map[string]func(f *recordingsFixture){
		"the file as it was": func(*recordingsFixture) {},
		"the file removed": func(f *recordingsFixture) {
			if err := os.Remove(f.path(name)); err != nil {
				f.t.Fatal(err)
			}
		},
		"the file replaced by name": func(f *recordingsFixture) {
			h := playSourceHeader(f, start)
			h.Launch.Epoch++
			data, _ := playSourceBytes(f.t, h, recs[:1])
			f.file("new", data, f.now)
			if err := os.Rename(f.path("new"), f.path(name)); err != nil {
				f.t.Fatal(err)
			}
		},
	}
	for _, tc := range []struct {
		name string
		make func(data []byte, ends []int) ([]byte, int) // the file and the bound
		n    int
		err  error
		cut  bool
	}{
		{"whole", func(b []byte, _ []int) ([]byte, int) { return b, maxPlaySegment }, 4, io.EOF, false},
		{"cut in the last record", func(b []byte, _ []int) ([]byte, int) { return b[:len(b)-3], maxPlaySegment }, 3, io.EOF, true},
		{"damaged in the middle", func(b []byte, ends []int) ([]byte, int) {
			b[ends[1]-1] ^= 1
			return b, maxPlaySegment
		}, 1, leadrecord.ErrDamaged, false},
		{"the bound at the file's size", func(b []byte, _ []int) ([]byte, int) { return b, len(b) }, 4, io.EOF, false},
		{"the bound one byte below the file's size", func(b []byte, _ []int) ([]byte, int) { return b, len(b) - 1 }, 3, errPlayOversize, false},
		{"the bound at the end of a record", func(b []byte, ends []int) ([]byte, int) { return b, ends[1] }, 2, errPlayOversize, false},
	} {
		for between, change := range betweens {
			t.Run(tc.name+", "+between, func(t *testing.T) {
				f := newRecordingsFixture(t)
				data, most := tc.make(segment(f))
				_, p := open(f, data, int64(most))
				for pass := range 3 {
					got, err := playSourcePass(p)
					if !slices.EqualFunc(got, recs[:tc.n], playSourceSameRecord) {
						t.Fatalf("pass %d: %d records, want the first %d as written", pass, len(got), tc.n)
					}
					if err != tc.err || p.cutOff() != tc.cut {
						t.Fatalf("pass %d: %v, cut off %v", pass, err, p.cutOff())
					}
					if _, again := p.next(); again != tc.err {
						t.Fatalf("pass %d: %v, then %v", pass, err, again)
					}
					if pass == 0 {
						change(f)
					}
					if err := p.rewind(); err != nil {
						t.Fatalf("rewind after pass %d: %v", pass, err)
					}
				}
			})
		}
	}

	// The bound does not depend on the sizes of the reads.
	t.Run("the counter at every read size", func(t *testing.T) {
		const data = "0123456789"
		for most := range len(data) + 2 {
			for size := 1; size <= len(data)+1; size++ {
				src := &countingReader{r: strings.NewReader(data)}
				c := &playCounter{r: src, left: int64(most)}
				want, end := data[:min(most, len(data))], io.EOF
				if most < len(data) {
					end = errPlayOversize
				}
				var got []byte
				var err error
				for b := make([]byte, size); err == nil; {
					var n int
					n, err = c.Read(b)
					got = append(got, b[:n]...)
				}
				if string(got) != want || err != end || src.n > most+1 {
					t.Errorf("bound %d, reads of %d: %q, then %v, after %d bytes", most, size, got, err, src.n)
				}
				if n, again := c.Read(make([]byte, size)); n != 0 || again != end || src.n > most+1 {
					t.Errorf("bound %d, reads of %d: %v, then %d bytes and %v", most, size, err, n, again)
				}
			}
		}
	})

	t.Run("rewind within a pass", func(t *testing.T) {
		f := newRecordingsFixture(t)
		data, _ := segment(f)
		_, p := open(f, data, int64(len(data)))
		for n := range len(recs) {
			for range n {
				if _, err := p.next(); err != nil {
					t.Fatal(err)
				}
			}
			if err := p.rewind(); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := playSourcePass(p); !slices.EqualFunc(got, recs, playSourceSameRecord) || err != io.EOF {
			t.Fatalf("%d records, then %v", len(got), err)
		}
	})

	t.Run("another header in the same file", func(t *testing.T) {
		f := newRecordingsFixture(t)
		data, _ := segment(f)
		_, p := open(f, data, maxPlaySegment)
		h := playSourceHeader(f, start)
		h.Launch.Epoch++
		other, _ := playSourceBytes(t, h, recs)
		// file writes into the file that is open.
		f.file(name, other, f.now)
		for range 2 {
			if err := p.rewind(); err != errPlayUnreadable {
				t.Fatalf("rewind: %v", err)
			}
			if _, err := p.next(); err != errPlayUnreadable || p.cutOff() {
				t.Fatalf("next: %v", err)
			}
		}
		f.file(name, data, f.now)
		if err := p.rewind(); err != nil {
			t.Fatal(err)
		}
		if got, err := playSourcePass(p); len(got) != len(recs) || err != io.EOF {
			t.Fatalf("%d records, then %v", len(got), err)
		}
	})

	t.Run("a read that fails", func(t *testing.T) {
		f := newRecordingsFixture(t)
		data, _ := segment(f)
		dir, p := open(f, data, maxPlaySegment)
		// A folder under the reader's descriptor number: every read fails.
		if err := unix.Dup3(dir, p.fd, unix.O_CLOEXEC); err != nil {
			t.Fatal(err)
		}
		if got, err := playSourcePass(p); len(got) != 1 || err != errPlayUnreadable {
			t.Fatalf("%d records, then %v", len(got), err)
		}
		if _, err := p.next(); err != errPlayUnreadable {
			t.Fatalf("next: %v", err)
		}
		if err := p.rewind(); err != errPlayUnreadable {
			t.Fatalf("rewind: %v", err)
		}
	})

	t.Run("closed", func(t *testing.T) {
		f := newRecordingsFixture(t)
		data, _ := segment(f)
		_, p := open(f, data, maxPlaySegment)
		if _, err := p.next(); err != nil {
			t.Fatal(err)
		}
		p.close()
		// The next descriptor most likely gets the number that is free now.
		other, err := unix.Open(f.path(name), unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		p.close()
		if err := p.rewind(); err != errPlayUnreadable {
			t.Errorf("rewind: %v", err)
		}
		if _, err := p.next(); err != errPlayUnreadable {
			t.Errorf("next: %v", err)
		}
		if at, err := unix.Seek(other, 0, io.SeekCurrent); at != 0 || err != nil {
			t.Errorf("another descriptor was used: offset %d, %v", at, err)
		}
		if err := unix.Close(other); err != nil {
			t.Errorf("another descriptor was closed: %v", err)
		}
	})
}

func TestPlaybackSourceDescriptors(t *testing.T) {
	const rounds = 200
	f := newRecordingsFixture(t)
	start := f.now.Add(-time.Minute)
	name := playSourceSegment(f, playSourceHeader(f, start), f.now)
	dir, good := playSourceOnly(f)

	// Entries that openPlaySegment refuses, each at another step.
	refused := map[string]playEntry{}
	for _, other := range []string{"gone", "link", "pipe", "folder", "short", "other header"} {
		e := good
		e.name = other
		refused[other] = e
	}
	kind := good
	kind.kind = playUnreadable
	refused["kind"] = kind
	if err := os.Symlink(name, f.path("link")); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(f.path("pipe"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(f.path("folder"), 0o750); err != nil {
		t.Fatal(err)
	}
	f.file("short", []byte("no segment"), f.now)
	f.file("other header", header(t, "tools/other", f.wireLaunch(), start), f.now)
	if err := os.Mkdir(filepath.Join(f.root, "mode"), 0o700); err != nil {
		t.Fatal(err)
	}

	count := func() int {
		fds, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Fatal(err)
		}
		return len(fds)
	}
	before := count()
	for range rounds {
		d, state := f.src.openPlayFolder(recordingsProject)
		if state != "" {
			t.Fatal(state)
		}
		if _, state := readCatalog(d, playSourceLead, maxPlayEntries, f.now, playSourceNoProgress, playSourceNoStop); state != "" {
			t.Fatal(state)
		}
		unix.Close(d)

		p, err := openPlaySegment(dir, good, maxPlaySegment)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.next(); err != nil {
			t.Fatal(err)
		}
		p.close()

		for what, e := range refused {
			if _, err := openPlaySegment(dir, e, maxPlaySegment); err != errPlayUnreadable {
				t.Fatalf("%s: %v", what, err)
			}
		}
		for project, want := range map[string]string{"mode": recordingUnknown, "absent": recordingNone, "Bad": recordingUnknown} {
			if _, state := f.src.openPlayFolder(project); state != want {
				t.Fatalf("%s: %q", project, state)
			}
		}
		f.src.owner++
		if _, state := f.src.openPlayFolder(recordingsProject); state != recordingUnknown {
			t.Fatal(state)
		}
		f.src.owner--
	}
	// A descriptor that a late goroutine of an earlier test holds can close
	// meanwhile, so there may be fewer than before.
	for end := time.Now().Add(holderPatience); ; time.Sleep(5 * time.Millisecond) {
		after := count()
		if after <= before {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("%d descriptors, %d before", after, before)
		}
	}
}

// Recordings outlive the version of the desk that made them: whoever changes
// the format decides here how playback reads those of version 1.
func TestPlaybackFormatVersion(t *testing.T) {
	if leadrecord.Version != 1 {
		t.Errorf("the recording format has version %d; playback was built for version 1", leadrecord.Version)
	}
	f := newRecordingsFixture(t)
	playSourceSegment(f, playSourceHeader(f, f.now.Add(-time.Minute)), f.now)
	dir, e := playSourceOnly(f)
	p, err := openPlaySegment(dir, e, maxPlaySegment)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	got, err := playSourcePass(p)
	if !slices.EqualFunc(got, playSourceRecords(t), playSourceSameRecord) || err != io.EOF || p.cutOff() {
		t.Fatalf("%d records, then %v", len(got), err)
	}
}
