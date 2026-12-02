package terminalconsole

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// The dev launch band on every view of the console.

const (
	bandWords  = "acorn almond anchor anvil apple arrow aspen atlas"
	bandLineOf = "DEV LAUNCH · waiver " + bandWords + " · expires 2026-01-08T00:00:00Z"
	bandAmber  = "\x1b[0;1;38;2;0;0;0;48;2;240;180;41m"
	bandRed    = "\x1b[0;1;38;2;255;255;255;48;2;192;28;40m"
)

var (
	bandNotAfter = time.Date(2026, 1, 8, 0, 0, 0, 0, time.UTC)
	bandClock    = time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
)

func testBand() *DevBand { return &DevBand{Words: bandWords, NotAfter: bandNotAfter} }

func fixedNow(t time.Time) func() time.Time { return func() time.Time { return t } }

// bandSource is a source whose snapshot is another's with a band.
type bandSource struct {
	src  Source
	band *DevBand
}

func (b bandSource) Snapshot() Projection {
	p := b.src.Snapshot()
	p.DevBand = copyBand(b.band)
	return p
}

// wantBandRow is the band's text as the first row shows it at width w: cut
// from the right, or padded with spaces.
func wantBandRow(text string, w int) string {
	r := []rune(text)
	if len(r) >= w {
		return string(r[:w])
	}
	return text + strings.Repeat(" ", w-len(r))
}

// bandModel is a console of the fixture whose timers do nothing, driven
// through the leads rig's pump so that the commands a key starts run.
func bandModel(t *testing.T, src Source, w, h int, o Options) *leadsRig {
	t.Helper()
	if o.Theme == "" {
		o.Theme = "dark"
	}
	if o.Now == nil {
		o.Now = fixedNow(bandClock)
	}
	m := NewWithOptions(src, o)
	t.Cleanup(m.Close)
	m.after = func(time.Duration, func(time.Time) tea.Msg) tea.Cmd { return nil }
	r := &leadsRig{t: t, m: m}
	r.send(tea.WindowSizeMsg{Width: w, Height: h})
	return r
}

// liveBandModel is a live console of a fake holder, sized: the command that
// waits for the holder's wake-up is not run.
func liveBandModel(t *testing.T, w, h int, o Options) *leadsRig {
	t.Helper()
	o.Theme, o.Now, o.Live = "dark", fixedNow(bandClock), newFake(LiveViewer)
	m := NewWithOptions(nil, o)
	t.Cleanup(m.Close)
	m.after = func(time.Duration, func(time.Time) tea.Msg) tea.Cmd { return nil }
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return &leadsRig{t: t, m: m}
}

// twins makes two consoles with the same options: one whose source carries
// the band, w by h, and one without, w by h-1. Each step is done to both.
type twins struct {
	t           *testing.T
	band, plain *leadsRig
	w, h        int
}

func newTwins(t *testing.T, w, h int, o func() Options) *twins {
	t.Helper()
	return &twins{t: t, w: w, h: h,
		band:  bandModel(t, bandSource{Fixture{}, testBand()}, w, h, o()),
		plain: bandModel(t, Fixture{}, w, h-1, o()),
	}
}

func (tw *twins) press(keys ...string) {
	tw.t.Helper()
	for _, k := range keys {
		tw.band.press(k)
		tw.plain.press(k)
	}
}

func (tw *twins) send(msg tea.Msg) {
	tw.t.Helper()
	tw.band.send(msg)
	tw.plain.send(msg)
}

// check fails the test unless row 0 of the band console is the band and the
// rest of its content is the plain console's, drawn one row shorter.
func (tw *twins) check(what string) {
	tw.t.Helper()
	got := tw.band.m.View().Content
	want := tw.plain.m.View().Content
	first, rest, _ := strings.Cut(got, "\n")
	if s := ansi.Strip(first); s != wantBandRow(bandLineOf, tw.w) {
		tw.t.Fatalf("%s: row 0 is %q, want the band", what, s)
	}
	if !strings.Contains(first, bandAmber) {
		tw.t.Fatalf("%s: row 0 is not in the band's colours: %q", what, first)
	}
	if rest != want {
		tw.t.Fatalf("%s: the view below the band is not the view at one row less:\n%s\n---- want\n%s",
			what, ansi.Strip(rest), ansi.Strip(want))
	}
	// A view that fills its rows ends on the window's last row; the fallback
	// pages draw as many lines as they have, as without the band.
	n, below := len(strings.Split(got, "\n")), len(strings.Split(want, "\n"))
	if n != below+1 || n > tw.h || below == tw.h-1 && n != tw.h {
		tw.t.Fatalf("%s: %d lines over a view of %d, in a window of %d", what, n, below, tw.h)
	}
}

// fills fails the test unless the band console's content has exactly the
// window's height in lines.
func (tw *twins) fills(what string) {
	tw.t.Helper()
	if n := len(strings.Split(tw.band.m.View().Content, "\n")); n != tw.h {
		tw.t.Fatalf("%s: %d lines, want the window's %d", what, n, tw.h)
	}
}

func TestDevLaunchBanner(t *testing.T) {
	t.Run("BandShown", func(t *testing.T) {
		for _, theme := range []string{"dark", "light"} {
			for _, sz := range [][2]int{{120, 40}, {60, 12}} {
				tw := newTwins(t, sz[0], sz[1], func() Options { return Options{Theme: theme} })
				tw.check(theme)
				if sz[0] == 120 {
					tw.fills(theme + " cockpit")
				}
				lines := strings.Split(ansi.Strip(tw.band.m.View().Content), "\n")
				if lines[0] != wantBandRow(bandLineOf, sz[0]) {
					t.Fatalf("%s %v: %q", theme, sz, lines[0])
				}
				plain := strings.Split(ansi.Strip(tw.plain.m.View().Content), "\n")
				if lines[1] != plain[0] {
					t.Fatalf("%s %v: the second line %q, want %q", theme, sz, lines[1], plain[0])
				}
			}
		}
	})

	t.Run("BandNotDismissable", func(t *testing.T) {
		var keys []tea.KeyPressMsg
		for _, c := range []rune{tea.KeyEscape, tea.KeyEnter, tea.KeyTab, tea.KeyUp, tea.KeyDown, tea.KeyLeft, tea.KeyRight,
			tea.KeyPgUp, tea.KeyPgDown, tea.KeyHome, tea.KeyEnd, tea.KeyBackspace, tea.KeyDelete, tea.KeyInsert} {
			keys = append(keys, tea.KeyPressMsg{Code: c})
		}
		keys = append(keys, tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
		for c := tea.KeyF1; c <= tea.KeyF12; c++ {
			keys = append(keys, tea.KeyPressMsg{Code: c})
		}
		for c := rune(0x20); c < 0x7f; c++ {
			keys = append(keys, tea.KeyPressMsg{Code: c, Text: string(c)})
		}
		keys = append(keys, tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl}, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		seqs := [][]tea.KeyPressMsg{}
		for _, k := range keys {
			seqs = append(seqs, []tea.KeyPressMsg{k})
		}
		esc := tea.KeyPressMsg{Code: tea.KeyEscape}
		seqs = append(seqs,
			[]tea.KeyPressMsg{{Code: 'L', Text: "L"}, esc},
			[]tea.KeyPressMsg{{Code: 'g', Text: "g"}, esc},
			[]tea.KeyPressMsg{{Code: 'P', Text: "P"}, esc},
			[]tea.KeyPressMsg{{Code: zoomKey}, {Code: zoomKey}},
			[]tea.KeyPressMsg{{Code: tea.KeyTab}, {Code: tea.KeyEnter}, {Code: '\\', Mod: tea.ModCtrl}},
			[]tea.KeyPressMsg{{Code: 'k', Mod: tea.ModCtrl}, {Code: tea.KeyEnter}},
		)
		for _, sz := range [][2]int{{120, 40}, {60, 12}} {
			for _, seq := range seqs {
				r := bandModel(t, bandSource{Fixture{}, testBand()}, sz[0], sz[1], Options{Leads: &leadsFake{}})
				for _, k := range seq {
					r.send(k)
					content := r.m.View().Content
					first, _, _ := strings.Cut(content, "\n")
					if ansi.Strip(first) != wantBandRow(bandLineOf, sz[0]) {
						t.Fatalf("%v after %q: row 0 is %q", sz, k.String(), ansi.Strip(first))
					}
					if n := len(strings.Split(content, "\n")); n > sz[1] {
						t.Fatalf("%v after %q: %d lines", sz, k.String(), n)
					}
				}
			}
		}
		// A paste does not move it either.
		r := bandModel(t, bandSource{Fixture{}, testBand()}, 120, 40, Options{})
		r.send(tea.PasteMsg{Content: "\x1b[2J pasted"})
		if first, _, _ := strings.Cut(ansi.Strip(r.m.View().Content), "\n"); first != wantBandRow(bandLineOf, 120) {
			t.Fatalf("after a paste row 0 is %q", first)
		}
	})

	t.Run("RedLastDay", func(t *testing.T) {
		day := bandNotAfter.Add(-24 * time.Hour)
		for _, c := range []struct {
			name    string
			now     time.Time
			style   string
			expired bool
		}{
			{"one second before the last day", day.Add(-time.Second), bandAmber, false},
			{"the last day", day, bandRed, false},
			{"after not_after", bandNotAfter.Add(time.Hour), bandRed, true},
		} {
			r := bandModel(t, bandSource{Fixture{}, testBand()}, 140, 40, Options{Now: fixedNow(c.now)})
			first, _, _ := strings.Cut(r.m.View().Content, "\n")
			other := bandRed
			if c.style == bandRed {
				other = bandAmber
			}
			if !strings.Contains(first, c.style) || strings.Contains(first, other) {
				t.Fatalf("%s: row 0 %q", c.name, first)
			}
			text := bandLineOf
			if c.expired {
				text += " (expired)"
			}
			if got := ansi.Strip(first); got != wantBandRow(text, 140) {
				t.Fatalf("%s: row 0 %q", c.name, got)
			}
		}
	})

	t.Run("AbsentNoBand", func(t *testing.T) {
		check := func(what string, r *leadsRig, h int, head string) {
			t.Helper()
			content := ansi.Strip(r.m.View().Content)
			lines := strings.Split(content, "\n")
			if strings.Contains(content, "DEV LAUNCH") {
				t.Fatalf("%s: a band without one:\n%s", what, content)
			}
			if len(lines) != h && !strings.HasPrefix(head, "ATANIQ / ") || len(lines) > h {
				t.Fatalf("%s: %d lines, want %d", what, len(lines), h)
			}
			if !strings.Contains(lines[0], head) {
				t.Fatalf("%s: the first line %q is not the view's own (%q)", what, lines[0], head)
			}
		}
		// After a band was dropped: a source that had one answers without it.
		src := &fakeSource{p: leadsOf("alpha:one")}
		src.p.DevBand = testBand()
		dropped := newSourceRig(t, src, 120, 40, Options{Label: testLabel, Now: fixedNow(bandClock)})
		src.set(leadsOf("alpha:one"), nil)
		dropped.refresh(0)
		if dropped.m.DevBand() != nil {
			t.Fatal("an answer without the band kept it")
		}
		check("the dropped band's cockpit", &leadsRig{t: t, m: dropped.m}, 40, "ATANIQ")
		for _, c := range []struct {
			name, key, head string
			w, h            int
		}{
			{"the cockpit", "", "ATANIQ", 120, 40},
			{"the fallback", "", "ATANIQ / ", 60, 12},
			{"the leads view", "L", "LEAD CONTROL", 120, 40},
			{"the approvals view", "g", "APPROVALS", 120, 40},
		} {
			r := bandModel(t, Fixture{}, c.w, c.h, Options{Leads: &leadsFake{}})
			if c.key != "" {
				r.press(c.key)
			}
			check(c.name, r, c.h, c.head)
		}
	})

	t.Run("BandOnEveryView", func(t *testing.T) {
		withLeads := func() Options { return Options{Leads: &leadsFake{}} }
		tw := newTwins(t, 120, 40, withLeads)
		tw.check("the cockpit")
		tw.fills("the cockpit")
		tw.send(tea.KeyPressMsg{Code: zoomKey})
		tw.check("the zoomed cockpit")
		tw.fills("the zoomed cockpit")
		tw.send(tea.KeyPressMsg{Code: zoomKey})
		tw.press("L")
		tw.check("the leads view")
		tw.fills("the leads view")
		tw.press("esc", "g")
		tw.check("the approvals view without a backend")
		tw.fills("the approvals view without a backend")

		none := newTwins(t, 120, 40, func() Options { return Options{} })
		none.press("L")
		none.check("the no-lead-control screen")
		none.fills("the no-lead-control screen")

		fb := newTwins(t, 60, 12, withLeads)
		fb.check("the fallback projects page")
		fb.press("?")
		fb.check("the fallback help page")
		fb.press("esc")
		fb.send(tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl})
		fb.check("the fallback actions page")
		fb.press("esc", "enter")
		fb.check("the fallback leads page")
		fb.press("t")
		fb.check("the fallback tasks page")
		fb.press("esc", "enter")
		fb.check("the fallback conversation page")

		pair := newTwins(t, 120, 40, func() Options {
			return Options{}.WithPairing(&pairFake{expires: bandClock.Add(10 * time.Minute)}, pairTestOrigin)
		})
		pair.press("P")
		pair.check("the pair-a-phone view")
		pair.fills("the pair-a-phone view")

		// A live console has no snapshot: its band is the one it was handed.
		live := &twins{t: t, w: 120, h: 40,
			band:  liveBandModel(t, 120, 40, Options{DevBand: testBand()}),
			plain: liveBandModel(t, 120, 39, Options{}),
		}
		live.check("the live console")
		live.fills("the live console")
	})

	t.Run("BandKeptWhileDaemonUnreadable", func(t *testing.T) {
		src := &fakeSource{p: leadsOf("alpha:one")}
		src.p.DevBand = testBand()
		r := newSourceRig(t, src, 120, 40, Options{Label: testLabel, Now: fixedNow(bandClock)})
		r.refresh(0)
		for _, c := range []struct {
			name string
			p    Projection
			err  error
		}{
			{"offline", Projection{Offline: true, Problem: "the daemon is not running"}, nil},
			{"refused", Projection{Problem: "the daemon refused this user"}, nil},
			{"a failed refresh", Projection{}, errors.New("failed")},
		} {
			src.set(c.p, c.err)
			r.refresh(3 * time.Second)
			if first := r.rows()[0]; first != wantBandRow(bandLineOf, 120) {
				t.Fatalf("%s: row 0 %q", c.name, first)
			}
			if r.m.height != 39 {
				t.Fatalf("%s: the views have %d rows, want 39", c.name, r.m.height)
			}
		}
	})

	t.Run("BandDroppedByAnswerWithout", func(t *testing.T) {
		src := &fakeSource{p: leadsOf("alpha:one")}
		src.p.DevBand = testBand()
		r := newSourceRig(t, src, 120, 40, Options{Label: testLabel, Now: fixedNow(bandClock)})
		src.set(Projection{Offline: true, Problem: "the daemon is not running"}, nil)
		r.refresh(3 * time.Second)
		src.set(leadsOf("alpha:one"), nil)
		_, cmd := r.m.Update(refreshAnswer(t, r.refreshTick(3*time.Second)))
		if r.m.DevBand() != nil {
			t.Fatal("the band stayed after an answer without it")
		}
		_ = cmd // the resize is done in Update; its commands may be none
		rows := r.rows()
		if len(rows) != 40 || strings.Contains(r.view(), "DEV LAUNCH") || !strings.HasPrefix(strings.TrimSpace(rows[0]), "ATANIQ") {
			t.Fatalf("the views did not get the window back:\n%s", r.view())
		}
		if r.m.height != 40 || r.m.layout().canvas.Dy() != 40 {
			t.Fatalf("height %d, canvas %v", r.m.height, r.m.layout().canvas)
		}
		// And a band that comes back takes the row again.
		src.set(Projection{Projects: leadsOf("alpha:one").Projects, DevBand: testBand()}, nil)
		r.refresh(3 * time.Second)
		if r.m.height != 39 || r.rows()[0] != wantBandRow(bandLineOf, 120) {
			t.Fatalf("height %d, row 0 %q", r.m.height, r.rows()[0])
		}
	})

	t.Run("MouseBelowBand", func(t *testing.T) {
		selBand := func(h int, band bool) *rig {
			var src Source = Fixture{}
			if band {
				src = bandSource{Fixture{}, testBand()}
			}
			r := newSourceRig(t, src, 140, h, Options{Linger: time.Hour, Now: fixedNow(bandClock)})
			r.play(600 * time.Millisecond)
			r.m.rep.pane.Write([]byte("\x1b[2J\x1b[H" + selText))
			return r
		}
		withBand, without := selBand(46, true), selBand(45, false)
		before := withBand.m.View().Content
		for _, msg := range []tea.MouseMsg{
			tea.MouseClickMsg{X: 5, Y: 0, Button: tea.MouseLeft},
			tea.MouseReleaseMsg{X: 5, Y: 0, Button: tea.MouseLeft},
			tea.MouseWheelMsg{X: 5, Y: 0, Button: tea.MouseWheelDown},
		} {
			if got := withBand.mouse(msg); got != nil {
				t.Fatalf("a mouse event on the band gave %#v", got)
			}
		}
		if after := withBand.m.View().Content; after != before {
			t.Fatal("a mouse event on the band changed the view")
		}
		x0, y0 := without.win(0, 0)
		x1, y1 := without.win(4, 1)
		wantCopy(t, without.drag(x0, y0, x1, y1), "hello world\nsecon")
		wantCopy(t, withBand.drag(x0, y0+1, x1, y1+1), "hello world\nsecon")
	})

	t.Run("CursorBelowBand", func(t *testing.T) {
		cursor := func(band bool, h int, ended bool) *tea.Cursor {
			var src Source = Fixture{}
			if band {
				src = bandSource{Fixture{}, testBand()}
			}
			o := Options{Linger: time.Hour, Now: fixedNow(bandClock)}
			if ended {
				o.Linger = 0
			}
			r := newSourceRig(t, src, 140, h, o)
			r.play(100 * time.Millisecond)
			r.focusSession()
			r.m.rep.pane.Write([]byte("\x1b[5;5H"))
			if ended {
				r.play(900 * time.Millisecond)
				if !r.m.sessionEnded() {
					t.Fatal("the session did not end")
				}
			}
			return r.m.View().Cursor
		}
		with, without := cursor(true, 46, false), cursor(false, 45, false)
		if with == nil || without == nil {
			t.Fatalf("cursor with the band %v, without %v", with, without)
		}
		if with.Y != without.Y+1 || with.X != without.X {
			t.Fatalf("cursor with the band %+v, without %+v: want one row lower", with.Position, without.Position)
		}
		if c := cursor(true, 46, true); c != nil {
			t.Fatalf("an ended session has a cursor under the band: %+v", c)
		}
		if c := cursor(false, 45, true); c != nil {
			t.Fatalf("an ended session has a cursor: %+v", c)
		}
	})

	t.Run("HostileWordsUnreadable", func(t *testing.T) {
		band := &DevBand{Words: "acorn\x1b[31mhostile ALMOND anchor anvil apple arrow aspen atlas", NotAfter: bandNotAfter}
		r := bandModel(t, bandSource{Fixture{}, band}, 140, 40, Options{})
		content := r.m.View().Content
		first, _, _ := strings.Cut(content, "\n")
		want := "DEV LAUNCH · waiver words unreadable · expires 2026-01-08T00:00:00Z"
		if ansi.Strip(first) != wantBandRow(want, 140) || !strings.Contains(first, bandRed) {
			t.Fatalf("row 0 %q", first)
		}
		for _, bad := range []string{"hostile", "ALMOND", "\x1b[31m", "acorn"} {
			if strings.Contains(content, bad) {
				t.Fatalf("%q of the words reached the content", bad)
			}
		}
	})

	t.Run("OneRowWindow", func(t *testing.T) {
		r := bandModel(t, bandSource{Fixture{}, testBand()}, 80, 1, Options{})
		content := r.m.View().Content
		if strings.Contains(content, "\n") || ansi.Strip(content) != wantBandRow(bandLineOf, 80) {
			t.Fatalf("a one-row window: %q", content)
		}
		r.send(tea.WindowSizeMsg{Width: 0, Height: 0})
		if content := r.m.View().Content; content != "" {
			t.Fatalf("a window of no size: %q", content)
		}
		r.send(tea.WindowSizeMsg{Width: 80, Height: 0})
		if content := r.m.View().Content; content != "" {
			t.Fatalf("a window of no rows: %q", content)
		}
	})
}

// refreshAnswer runs a refresh request and returns its answer.
func refreshAnswer(t *testing.T, request tea.Cmd) tea.Msg {
	t.Helper()
	if request == nil {
		t.Fatal("no request was started")
	}
	msg := request()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			if c == nil {
				continue
			}
			if m, ok := c().(refreshMsg); ok {
				return m
			}
		}
	}
	if _, ok := msg.(refreshMsg); !ok {
		t.Fatalf("the request answered %T", msg)
	}
	return msg
}
