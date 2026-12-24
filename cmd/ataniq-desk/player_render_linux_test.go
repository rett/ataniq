package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/leadholder/recorder"
	"ataniq/internal/leadrecord"
	"ataniq/internal/terminalconsole/deskgrid"

	"golang.org/x/sys/unix"
)

// playerHostile is the output of the case HostileBytesNoEscapeOut: control
// strings, modes, C0 and C1 controls, invalid UTF-8 and characters that may not
// be drawn.
var playerHostile = "\x1b]52;c;QUFBQQ==\x07" + // clipboard write
	"\x1b]0;TITLE-SPOOF\x07\x1b]8;;https://evil.example/\x07LINK\x1b]8;;\x07" +
	"\x1bP1$r0m\x1b\\\x1bPq#0;2;0;0;0#0~-\x1b\\" + // DCS, sixel
	"\x1b_Gf=24,s=1,v=1,a=T;AAAA\x1b\\" + // kitty graphics
	"\x1b[6n\x1b[c\x1b[?1049h\x1b[?25l\x1b[?1000h\x1b[2J\x1b[999;999H\x1b[2;1H" +
	"\x9b31m\x9d0;C1TITLE\x9c\x90x\x9c" + // C1 controls
	"\x07\x08\x0b\x0c\x00\x7f" + // C0
	"\xff\xfe\xc3\x28" + // invalid UTF-8
	"a\u200db\u202ec\u2028d\ue000e" + // joiner, bidi override, separator, private use
	"\x1b[31;1;4mRED\x1b[0m\x1b[38;2;1;2;3mRGB\x1b[48;5;200mIDX\x1b[0m" +
	strings.Repeat("W", 100) + "\r\nvisible"

// playerReal is a rig whose recording has the real, confined renderer. Its
// clock lets every wait of the play be over at once.
type playerReal struct {
	*playerRig
	vs *Views

	mu    sync.Mutex
	views []*View
}

func newPlayerReal(t *testing.T) *playerReal {
	t.Helper()
	r := &playerReal{playerRig: newPlayerRig(t), vs: testViews()}
	r.vs.exe = staticTestRenderer(t)
	r.clock.auto = func(time.Duration) bool { return true }
	t.Cleanup(r.vs.Close)
	return r
}

// open opens the recording of the row's lead as the desk does, and notes the
// renderers it starts.
func (r *playerReal) open() (*playback, error) {
	open := playSinkFor(r.vs, r.row.Target)
	p, err := r.src.openPlaybackIn(r.env, func(rows, cols int) (playSink, error) {
		s, err := open(rows, cols)
		if err != nil {
			if s != nil {
				r.t.Errorf("a failed start gave the sink %v", s)
			}
			return nil, err
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.views = append(r.views, s.(*View))
		return s, nil
	}, r.row, 24, 80)
	if err == nil {
		r.p = p
	}
	return p, err
}

// openPaused opens the recording with a pause of the owner's, whose key comes
// before the first screen.
func (r *playerReal) openPaused() *playback {
	r.t.Helper()
	folder := r.gates[playFileFolder]
	folder.close()
	defer folder.open()
	p, err := r.open()
	if err != nil {
		r.t.Fatal(err)
	}
	p.key(' ')
	return p
}

// view waits for the renderer number n of the recording, from 1.
func (r *playerReal) view(n int) *View {
	r.t.Helper()
	var v *View
	waitFor(r.t, fmt.Sprintf("renderer %d", n), func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		if len(r.views) >= n {
			v = r.views[n-1]
		}
		return v != nil
	})
	return v
}

// playerConfined waits for the first answer of the first renderer of a test.
// The test is skipped only if the host cannot confine that one, and with
// ATANIQ_REQUIRE_SECCOMP=1 not even then.
func playerConfined(t *testing.T, v *View) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if v.ended() {
			if v.State() == StateNoConfine {
				unavailable(t, StateNoConfine)
			}
			t.Fatalf("the first renderer ended: %s, log %q", v.State(), v.Log())
		}
		v.mu.Lock()
		answered := v.seen > 0
		v.mu.Unlock()
		if answered {
			return
		}
	}
	t.Fatal("the first renderer gave no answer")
}

// segment writes a segment with a real snapshot of text, outputs right after it,
// and a check after two minutes, so that a move of a minute ends inside the
// segment, with all of its output on the screen.
func (r *playerReal) segment(start time.Time, text string, outputs ...string) {
	r.t.Helper()
	recs := []leadrecord.Record{playerRec(0, r.h.snapshot(0, snapshotOf(r.t, 80, 24, text)))}
	pos := uint64(0)
	for i, out := range outputs {
		recs = append(recs, playerRec(time.Duration(i+1)*10*time.Millisecond, r.h.output(pos, out)))
		pos += uint64(len(out))
	}
	recs = append(recs, playerRec(2*time.Minute, r.h.check(pos)))
	r.write(r.wireLaunch(), start, start.Add(2*time.Minute), recs...)
}

func (r *playerReal) atEnd() playDisplay {
	r.t.Helper()
	return r.see("the end of the recording", func(d playDisplay) bool {
		return strings.HasPrefix(d.line, playLineEnd) && d.state == playPaused
	})
}

func TestPlaybackViewSettled(t *testing.T) {
	v := play(t, time.Hour, time.Hour)
	if !v.settled() {
		t.Error("a renderer that was given nothing owes an answer")
	}
	feed(t, v.View, "one")
	feed(t, v.View, "two")
	v.answer(t, '1')
	waitGrid(t, v.View, "1")
	if v.settled() {
		t.Error("settled after one of two answers")
	}
	v.answer(t, '2')
	waitGrid(t, v.View, "2")
	if !v.settled() {
		t.Error("not settled after both answers")
	}
}

func TestPlaybackRendererHostileBytes(t *testing.T) {
	r := newPlayerReal(t)
	// Whole, cut into single bytes, and left open at the end of a segment.
	r.segment(r.now.Add(-3*time.Hour), "one", playerHostile)
	var single []string
	for i := range len(playerHostile) {
		single = append(single, playerHostile[i:i+1])
	}
	r.segment(r.now.Add(-2*time.Hour), "two", single...)
	r.segment(r.now.Add(-time.Hour), "three", playerHostile, "\x1b]2;HIDDEN")

	// The terminal of this process is one that the test reads.
	master, slave := openPty(t)
	received := newSink(master)
	mode, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = slave, slave
	defer func() { os.Stdout, os.Stderr = stdout, stderr }()

	p := r.openPaused()
	playerConfined(t, r.view(1))
	r.seeEntry(3)
	for range 3 {
		p.key(']') // past the last record, two minutes on
	}
	r.atEnd()
	check := func(entry int) {
		t.Helper()
		d := r.see("the hostile screen", func(d playDisplay) bool {
			return d.entry == entry && strings.Contains(d.text(), "visible")
		})
		for _, bad := range []string{"QUFBQQ", "TITLE", "SPOOF", "evil.example", "AAAA", "HIDDEN"} {
			if strings.Contains(d.text(), bad) {
				t.Errorf("entry %d: a control string's payload %q was drawn:\n%s", entry, bad, d.text())
			}
		}
		for _, row := range d.grid.Rows {
			for _, c := range row {
				if c.Rune != 0 && !deskgrid.Printable(c.Rune) {
					t.Errorf("entry %d: the grid holds %#x", entry, c.Rune)
				}
			}
		}
		out := deskgrid.Draw(nil, deskgrid.Rect{Row: 1, Col: 1, Rows: 24, Cols: 80}, d.grid)
		if bytes.Count(out, []byte{0x1b}) != bytes.Count(out, []byte("\x1b[")) {
			t.Errorf("entry %d: an ESC that is not a sequence of the broker's own", entry)
		}
		d.grid = nil
		if s := fmt.Sprintf("%+v", d); strings.ContainsAny(s, "\x1b\x07\x9b") || strings.Contains(s, "visible") {
			t.Errorf("entry %d: the display holds output outside its grid: %q", entry, s)
		}
	}
	check(3)
	for _, entry := range []int{2, 1} {
		p.key('{')
		r.seeEntry(entry) // paused at its first screen
		p.key(']')
		check(entry)
	}
	p.key(' ')
	if d := r.atEnd(); d.entry != 3 {
		t.Errorf("%+v", d)
	}
	check(3)

	v := r.view(1)
	r.mu.Lock()
	started := len(r.views)
	r.mu.Unlock()
	if started != 1 || v.State() != StateRunning {
		t.Errorf("%d renderers, the first is %q, log %q", started, v.State(), v.Log())
	}
	if after, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS); err != nil || *after != *mode {
		t.Errorf("the terminal's mode changed (%v)", err)
	}
	slave.WriteString("last")
	waitFor(t, "the terminal's output", func() bool { return strings.HasSuffix(received.String(), "last") })
	if got := received.String(); got != "last" {
		t.Errorf("the terminal received %q", got)
	}
}

func TestPlaybackRendererOwnKey(t *testing.T) {
	r := newPlayerReal(t)
	target := r.row.Target
	if !strings.HasPrefix(target, "lead2/") {
		t.Fatalf("the lead's target is %q", target)
	}
	r.segment(r.now.Add(-2*time.Hour), "s1", "x")
	r.segment(r.now.Add(-time.Hour), "s2", "x")
	live, err := r.vs.open(target, 24, 80, false)
	if err != nil {
		t.Fatal(err)
	}
	playerConfined(t, live)
	feed(t, live, "LIVE")
	waitGrid(t, live, "LIVE")

	p := r.openPaused()
	for n := 1; n <= maxRestarts+1; n++ {
		v := r.view(n)
		if v == live || v.cmd.Process.Pid == live.cmd.Process.Pid {
			t.Fatal("the recording has the live view's renderer")
		}
		if d := r.see("a screen", func(d playDisplay) bool { return d.grid != nil }); d.state != playPaused {
			t.Errorf("renderer %d: %+v", n, d)
		}
		if err := v.cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		if d := r.seeState(playFailed); d.grid != nil {
			t.Errorf("renderer %d was killed: %+v", n, d)
		}
		p.key("{}"[(n-1)%2])
	}
	r.seeState(playRestartsCap)

	if err := r.vs.checkCap(target); err != nil {
		t.Errorf("the recording spent the lead's restarts: %v", err)
	}
	if live.State() != StateRunning {
		t.Errorf("the live view is %q", live.State())
	}
	feed(t, live, " AND WELL")
	waitGrid(t, live, "LIVE AND WELL")

	p.close()
	waitFor(t, "a new recording to be accepted", func() bool {
		p, err := r.src.openPlayback(playSinkFor(r.vs, target), r.row, 24, 80)
		if err != nil && err != errPlayBusy {
			t.Fatal(err)
		}
		if err == nil {
			r.p = p
		}
		return err == nil
	})
	r.seeState(playRestartsCap)
	r.p.close()
	r.waitIdle()
	if v, err := r.vs.open(playViewPrefix+target, 24, 80, false); !errors.Is(err, ErrRestartCap) {
		t.Errorf("an open under the recording's key: %v %v", v, err)
	}
	live.Close()
	again, err := r.vs.open(target, 24, 80, false)
	if err != nil {
		t.Fatalf("the lead's view after the close: %v", err)
	}
	feed(t, again, "AGAIN")
	waitGrid(t, again, "AGAIN")
}

// playerFDs are what this process's descriptors are open on.
func playerFDs(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if target, err := os.Readlink("/proc/self/fd/" + e.Name()); err == nil {
			out = append(out, target)
		}
	}
	return out
}

func TestPlaybackRendererStartsWithFilesOpen(t *testing.T) {
	r := newPlayerReal(t)
	r.segment(r.now.Add(-2*time.Hour), "s1", "x")
	r.segment(r.now.Add(-time.Hour), "s2", "x")
	folder, segment := r.path(""), r.path(recorder.SegmentName(r.now.Add(-time.Hour)))
	folder = strings.TrimSuffix(folder, "/")
	// The player opens the folder before it starts the renderer, and the
	// segment after. One more descriptor of a segment is open here, opened as
	// the player does.
	dir := playSourceFolder(r.recordingsFixture)
	c, state := readCatalog(dir, playSourceLead, maxPlayEntries, r.now, playSourceNoProgress, playSourceNoStop)
	if state != "" || len(c.entries) != 2 {
		t.Fatalf("%q %+v", state, c)
	}
	held, err := openPlaySegment(dir, c.entries[1], maxPlaySegment)
	if err != nil {
		t.Fatal(err)
	}
	defer held.close()
	count := func(fds []string, name string) (n int) {
		for _, fd := range fds {
			if fd == name {
				n++
			}
		}
		return n
	}
	var atStart []string
	r.vs.beforeSize = func(*View) { atStart = playerFDs(t) }
	if _, err := r.open(); err != nil {
		t.Fatal(err)
	}
	v := r.view(1)
	playerConfined(t, v)
	if count(atStart, folder) != 2 || count(atStart, segment) != 1 {
		t.Errorf("at the start of the renderer the broker had open: %q", atStart)
	}
	// The renderer refuses to run with any descriptor but its three pipes
	// (checkDescriptors), and it runs, confined.
	r.atEnd()
	if v.State() != StateRunning {
		t.Errorf("the renderer is %q, log %q", v.State(), v.Log())
	}
	status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", v.cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Seccomp:\t2", "NoNewPrivs:\t1"} {
		if !strings.Contains(string(status), want) {
			t.Errorf("no %q in the renderer's status", want)
		}
	}

	// Now the player has the folder and the segment open itself. A child that
	// is started like a renderer lists what it got.
	if fds := playerFDs(t); count(fds, folder) != 2 || count(fds, segment) != 2 {
		t.Errorf("in the play the broker has open: %q", fds)
	}
	cmd, in, out, logr, err := spawn(os.Args[0], []string{"fds"})
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	defer out.Close()
	defer logr.Close()
	text, _ := io.ReadAll(out)
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	var fds []string
	for _, line := range strings.Split(string(text), "\n") {
		if strings.HasPrefix(line, "fd=") {
			fds = append(fds, line)
		}
	}
	slices.Sort(fds)
	if want := []string{"fd=0 pipe", "fd=1 pipe", "fd=2 pipe"}; !slices.Equal(fds, want) {
		t.Errorf("a renderer gets the descriptors %q, want %q", fds, want)
	}
}

func TestPlaybackRendererDescriptors(t *testing.T) {
	const segments = 100
	r := newPlayerReal(t)
	for i := range segments {
		r.segment(r.now.Add(time.Duration(i-segments)*time.Hour), fmt.Sprintf("s%d.", i+1), "x")
	}
	before := len(playerFDs(t))
	p := r.openPaused()
	playerConfined(t, r.view(1))
	r.seeEntry(segments)
	p.key('(')
	r.seeEntry(1)
	opened := r.done(playFileOpen)
	p.key(' ')
	r.seeWithin(holderPatience, "the last screen", func(d playDisplay) bool {
		return strings.HasPrefix(d.line, playLineEnd) && strings.HasPrefix(d.text(), "s100.x")
	})
	if n := r.done(playFileOpen) - opened; n != segments-1 {
		t.Errorf("%d segments were opened", n)
	}
	p.close()
	r.waitIdle()
	for end := time.Now().Add(holderPatience); ; time.Sleep(5 * time.Millisecond) {
		after := playerFDs(t)
		if len(after) <= before {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("%d descriptors, %d before: %q", len(after), before, after)
		}
	}
}
