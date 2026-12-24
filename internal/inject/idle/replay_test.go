package idle

import (
	"strings"
	"testing"

	"ataniq/internal/inject/osc7501"
	"ataniq/internal/inject/screen"
)

// replayCase says what one recorded screen classifies as, with the report an
// agent would plausibly have sent for what the screen shows.
type replayCase struct {
	report osc7501.State // empty: no report yet
	mode   string        // ExpectedMode for claude; default "manual"
	state  State
}

// replayExtra holds what a few rows need beyond replayCase.
type replayExtra struct {
	// title, when set, replaces the title of the recording.
	title string
	// reportOnly is the wanted Classification.ReportOnly.
	reportOnly bool
}

// replayExtras is by runtime and fixture name. A fixture without an entry
// keeps its recorded title and must not be ReportOnly.
var replayExtras = map[string]replayExtra{
	// The recorded title of -a and -b is U+FFFD: a capture defect of the
	// emulator (the title leak, row1 checklist item a), not claude's title,
	// which began with the idle glyph. The replay gives them that title and a
	// topic; the broken title is a case of the table in idle_test.go.
	"claude/collapsed-paste-footer-a": {"✳ topic", true},
	"claude/collapsed-paste-footer-b": {"✳ topic", true},
	"claude/collapsed-paste-footer-c": {"", true},
}

const noReport = osc7501.State("")

// replayWant is the table of the replay, by runtime and fixture name. A
// fixture without a row fails the test, so a new recording is classified on
// purpose.
var replayWant = map[string]replayCase{
	// claude 2.1.351: no recorded screen has a visible cursor, so the one after
	// a turn is unknown and none is idle.
	"claude/accept-background-running":  {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/accept-continue-start":      {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/accept-idle-after-turn":     {osc7501.StateDone, "acceptEdits", StateUnknown},
	"claude/accept-plan-attempt":        {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/accept-question-attempt":    {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/accept-refused-tool":        {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/accept-start":               {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/accept-working":             {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/background-shell-a":         {osc7501.StateIdle, "", StateWorking},
	"claude/background-shell-b":         {osc7501.StateIdle, "", StateWorking},
	"claude/blank-main-screen":          {noReport, "", StateUnknown},
	"claude/collapsed-paste-footer-a":   {osc7501.StateIdle, "", StateIdle}, // title overridden, see replayExtras
	"claude/collapsed-paste-footer-b":   {osc7501.StateIdle, "", StateIdle}, // same
	"claude/collapsed-paste-footer-c":   {osc7501.StateIdle, "", StateIdle},
	"claude/dialog-write-after-paste":   {osc7501.StateBlocked, "", StateBlocked},
	"claude/dialog-write-before-paste":  {osc7501.StateBlocked, "", StateBlocked},
	"claude/dialog-write-open":          {osc7501.StateBlocked, "", StateBlocked},
	"claude/exit-resume":                {osc7501.StateClear, "", StateUnknown},
	"claude/idle-after-approval":        {osc7501.StateIdle, "", StateIdle},
	"claude/idle-after-background-done": {osc7501.StateIdle, "", StateIdle},
	"claude/idle-after-three-turns":     {osc7501.StateIdle, "", StateIdle},
	"claude/idle-after-turn":            {osc7501.StateIdle, "", StateIdle},
	"claude/idle-before-paste":          {osc7501.StateIdle, "", StateIdle},
	"claude/idle-ghost-suggestion":      {osc7501.StateIdle, "", StateIdle},
	"claude/idle-hint-manual":           {osc7501.StateIdle, "", StateIdle},
	"claude/pasted-header-accepted":     {osc7501.StateIdle, "", StateIdle},
	"claude/start-hint-auto":            {noReport, "auto", StateIdle},
	"claude/typed-long-prompt":          {osc7501.StateIdle, "", StateIdle},
	"claude/typed-one-row":              {osc7501.StateIdle, "", StateIdle},
	"claude/typed-slash-exit":           {osc7501.StateIdle, "", StateIdle},
	"claude/typed-two-rows":             {osc7501.StateIdle, "", StateIdle},
	"claude/working-spinner":            {osc7501.StateWorking, "", StateWorking},
	"codex/blank-alt-screen":            {noReport, "", StateUnknown},
	"codex/dialog-command-after-paste":  {osc7501.StateBlocked, "", StateBlocked},
	"codex/dialog-command-before-paste": {osc7501.StateBlocked, "", StateBlocked},
	"codex/dialog-command-open":         {osc7501.StateBlocked, "", StateBlocked},
	"codex/exit-disconnected":           {osc7501.StateClear, "", StateUnknown},
	"codex/idle-after-ack":              {osc7501.StateIdle, "", StateIdle},
	"codex/idle-after-approval":         {osc7501.StateIdle, "", StateIdle},
	"codex/idle-after-three-turns":      {osc7501.StateIdle, "", StateIdle},
	"codex/idle-after-turn":             {osc7501.StateIdle, "", StateIdle},
	"codex/idle-before-paste":           {osc7501.StateIdle, "", StateIdle},
	"codex/pasted-header-accepted":      {osc7501.StateIdle, "", StateIdle},
	"codex/pasted-header-accepted-b":    {osc7501.StateIdle, "", StateIdle},
	"codex/start-animation":             {noReport, "", StateUnknown},
	"codex/start-hint":                  {osc7501.StateIdle, "", StateIdle},
	"codex/tall-composer-a":             {osc7501.StateIdle, "", StateIdle},
	"codex/tall-composer-b":             {osc7501.StateIdle, "", StateIdle},
	"codex/typed-slash-popup":           {osc7501.StateIdle, "", StateIdle},
	"codex/typed-two-rows":              {osc7501.StateIdle, "", StateIdle},
	"codex/working-after-long-answer":   {osc7501.StateWorking, "", StateWorking},
	"codex/working-line":                {osc7501.StateWorking, "", StateWorking},
}

// replayInput builds the input of a fixture with a report state; noReport is
// no report at all.
func replayInput(rec recorded, st osc7501.State, mode string) Input {
	in := Input{Screen: rec.snap, ExpectedMode: mode}
	if st != noReport {
		in.Report = status(st, appOf(rec.runtime))
	}
	return in
}

func TestReplay(t *testing.T) {
	all := loadAll(t)
	if len(all) < 40 {
		t.Fatalf("only %d fixtures, want at least 40", len(all))
	}
	seen := map[string]bool{}
	for _, rec := range all {
		key := rec.runtime + "/" + rec.name
		seen[key] = true
		t.Run(key, func(t *testing.T) {
			want, ok := replayWant[key]
			if !ok {
				t.Fatalf("no row for %s in replayWant", key)
			}
			mode := want.mode
			if mode == "" {
				mode = "manual"
			}
			c := lookup(t, rec.runtime, rec.version)
			in := replayInput(rec, want.report, mode)
			extra := replayExtras[key]
			if extra.title != "" {
				in.Screen.Title = extra.title
			}
			cl := c.Classify(in)
			if cl.ReportOnly != extra.reportOnly {
				t.Errorf("ReportOnly %v, want %v", cl.ReportOnly, extra.reportOnly)
			}
			if cl.State != want.state {
				t.Fatalf("state %q, want %q\nscreen: %+v\ntitle: %+v\nsignals: %+v", cl.State, want.state, cl.Screen, cl.Title, cl.Signals)
			}
			if cl.ComposerEmpty != cl.Screen.ComposerEmpty {
				t.Errorf("ComposerEmpty %v differs from the screen's %v", cl.ComposerEmpty, cl.Screen.ComposerEmpty)
			}
			checkSignalShape(t, cl)

			// The rules the task states, whatever the table says.
			rd := readScreen(rec, t)
			if rd.Known && rd.Dialog && cl.State != StateBlocked {
				t.Errorf("a fixture showing a dialog is %q, want blocked", cl.State)
			}
			if rd.Known && rd.ComposerEmpty && !rd.Working && !rd.BackgroundTask && want.report == osc7501.StateIdle &&
				!cl.Title.Busy && cl.State != StateIdle {
				t.Errorf("an empty composer with an idle report is %q, want idle", cl.State)
			}
			if (want.report == osc7501.StateWorking || want.report == osc7501.StateBlocked) && cl.State == StateIdle {
				t.Errorf("idle with a %s report", want.report)
			}
		})
	}
	for key := range replayWant {
		if !seen[key] {
			t.Errorf("replayWant has a row for %s, which is not a fixture", key)
		}
	}
}

// readScreen is the screen package's own reading of a fixture.
func readScreen(rec recorded, t testing.TB) screen.Reading {
	t.Helper()
	r, ok := screen.For(rec.runtime, rec.version)
	if !ok {
		t.Fatalf("no recogniser for %s %s", rec.runtime, rec.version)
	}
	return r.Read(rec.snap)
}

// reportVariants are the statuses every fixture is classified with in the
// sweep.
func reportVariants(runtime string) map[string]osc7501.Status {
	app := appOf(runtime)
	v := map[string]osc7501.Status{
		"none":       {},
		"stale-none": {Stale: true},
		"other-app":  status(osc7501.StateIdle, "other"),
		"other-blk":  status(osc7501.StateBlocked, "other"),
	}
	for _, st := range []osc7501.State{
		osc7501.StateIdle, osc7501.StateDone, osc7501.StateWorking,
		osc7501.StateBlocked, osc7501.StateError, osc7501.StateClear,
	} {
		v[string(st)] = status(st, app)
		s := status(st, app)
		s.Stale = true
		v["stale-"+string(st)] = s
	}
	return v
}

// The sweep classifies every fixture with every kind of report, with and
// without Ended, and holds each result to the rules of the package.
func TestReplaySweep(t *testing.T) {
	for _, rec := range loadAll(t) {
		c := lookup(t, rec.runtime, rec.version)
		rd := readScreen(rec, t)
		dialog := rd.Known && rd.Dialog && rec.snap.AltScreen
		for name, st := range reportVariants(rec.runtime) {
			for _, end := range []bool{false, true} {
				in := Input{Screen: rec.snap, Report: st, Ended: end, ExpectedMode: "manual"}
				cl := c.Classify(in)
				where := rec.runtime + "/" + rec.name + " report " + name
				switch {
				case end:
					if cl.State != StateEnded {
						t.Errorf("%s ended: state %q", where, cl.State)
					}
				case st.Has && !st.Stale && st.Report.App == appOf(rec.runtime) && st.Report.State == osc7501.StateBlocked:
					if cl.State != StateBlocked {
						t.Errorf("%s: a blocked report gave %q", where, cl.State)
					}
				case dialog:
					if cl.State != StateBlocked {
						t.Errorf("%s: a dialog gave %q", where, cl.State)
					}
				}
				checkProperty(t, c, in, cl, where)
				checkTaskVeto(t, c, in, cl, where)
			}
		}
	}
}

// For claude 2.1.325 the report is not needed: with no report the recogniser
// decides as with an idle report, except under the paste footer, where the
// screen does not show the state and the answer is unknown. A version whose
// entry does not say IdleWithoutReport is unknown without one.
func TestClaudeNoReportEqualsIdleReport(t *testing.T) {
	for _, rec := range loadAll(t) {
		if rec.runtime != "claude" {
			continue
		}
		c := lookup(t, rec.runtime, rec.version)
		rd := readScreen(rec, t)
		mode := "manual"
		if !c.withoutReport {
			mode = rec.mode
			rec.snap.CursorHidden = false
		}
		withIdle := c.Classify(replayInput(rec, osc7501.StateIdle, mode))
		without := c.Classify(replayInput(rec, noReport, mode))
		switch {
		case (rd.StateHidden || !c.withoutReport) && withIdle.State == StateIdle:
			if without.State != StateUnknown {
				t.Errorf("%s, no report: %q, want unknown", rec.name, without.State)
			}
		case withIdle.State != without.State:
			t.Errorf("%s: no report %q, report idle %q", rec.name, without.State, withIdle.State)
		}
	}
}

// allModes are the values of ExpectedMode the tests below try.
var allModes = []string{"manual", "auto", "acceptEdits", "default", "plan", ""}

// TestHiddenCursorRefuses351: the recorded screens of claude 2.1.351 are never
// idle and never an empty composer, whatever the session reports and whatever
// mode is expected. With a visible cursor only the screen after a turn is idle,
// and only with an idle or done report and in its own mode.
func TestHiddenCursorRefuses351(t *testing.T) {
	n, idle := 0, 0
	for _, rec := range loadAll(t) {
		if rec.runtime != "claude" || rec.version != "2.1.351" {
			continue
		}
		n++
		c := lookup(t, rec.runtime, rec.version)
		for name, st := range reportVariants(rec.runtime) {
			for _, mode := range allModes {
				where := rec.name + " report " + name + " mode " + mode
				in := Input{Screen: rec.snap, Report: st, ExpectedMode: mode}
				if cl := c.Classify(in); !in.Screen.CursorHidden || cl.State == StateIdle || cl.ComposerEmpty {
					t.Errorf("%s: cursor hidden %v, state %q, ComposerEmpty %v", where, in.Screen.CursorHidden, cl.State, cl.ComposerEmpty)
				}

				in.Screen.CursorHidden = false
				cl := c.Classify(in)
				want := rec.name == "accept-idle-after-turn" && (name == "idle" || name == "done") && mode == "acceptEdits"
				if (cl.State == StateIdle) != want || cl.ReportOnly {
					t.Errorf("%s, cursor visible: state %q, ReportOnly %v, want idle %v", where, cl.State, cl.ReportOnly, want)
				}
				if want {
					idle++
				}
				checkProperty(t, c, in, cl, where)
				checkTaskVeto(t, c, in, cl, where)
			}
		}
	}
	if n != 8 || idle != 2 {
		t.Errorf("%d screens and %d idle inputs, want 8 and 2", n, idle)
	}
}

// cutTo cuts every row of a screen to cols columns, as a terminal of that width
// that does not wrap would show it.
func cutTo(s screen.Snapshot, cols int) screen.Snapshot {
	rows := strings.Split(s.Text, "\n")
	for i, r := range rows {
		if rs := []rune(r); len(rs) > cols {
			rows[i] = string(rs[:cols])
		}
	}
	s.Text, s.Cols = strings.Join(rows, "\n"), cols
	return s
}

// TestNarrowScreensRefuse351: cut at the right edge, a working footer of claude
// 2.1.351 can be the resting one to the letter. Below 80 columns, the width of
// every recorded screen, no screen of it is known, so none is idle.
func TestNarrowScreensRefuse351(t *testing.T) {
	const resting = "  ⏵⏵ accept edits on (shift+tab to cycle)"
	looksResting := 0
	for _, rec := range loadAll(t) {
		if rec.runtime != "claude" || rec.version != "2.1.351" {
			continue
		}
		c := lookup(t, rec.runtime, rec.version)
		rec.snap.CursorHidden = false
		if rec.snap.Cols != 80 {
			t.Fatalf("%s: recorded with %d columns, the narrowest known width is 80", rec.name, rec.snap.Cols)
		}
		rests := rec.name == "accept-idle-after-turn"
		if got := c.Classify(replayInput(rec, osc7501.StateDone, "acceptEdits")); (got.State == StateIdle) != rests || !got.Screen.Known {
			t.Errorf("%s at 80 columns: state %q, screen %+v", rec.name, got.State, got.Screen)
		}
		for cols := 20; cols < 80; cols++ {
			cut := rec
			cut.snap = cutTo(rec.snap, cols)
			rows := strings.Split(strings.TrimRight(cut.snap.Text, "\n"), "\n")
			if !rests && strings.TrimRight(rows[len(rows)-1], " ") == resting {
				looksResting++
			}
			got := c.Classify(replayInput(cut, osc7501.StateDone, "acceptEdits"))
			if got.State != StateUnknown || got.ComposerEmpty || got.Screen.Known {
				t.Errorf("%s cut to %d columns: state %q, ComposerEmpty %v, screen %+v, want unknown",
					rec.name, cols, got.State, got.ComposerEmpty, got.Screen)
			}
		}
	}
	// The cuts must hold the case this is about.
	if looksResting == 0 {
		t.Error("no cut of a working footer is the resting one")
	}
}

// TestDialogsRefuseWithoutTheCursor: the recorded claude dialogs have a hidden
// cursor, which must not be what refuses them. With the cursor visible where the
// composer has it, no recorded dialog is idle, whatever the session reports and
// whatever mode is expected, in any tested version of its runtime.
func TestDialogsRefuseWithoutTheCursor(t *testing.T) {
	all := loadAll(t)
	usual := map[string]screen.Snapshot{}
	for _, rec := range all {
		if rec.name == "idle-after-turn" {
			usual[rec.runtime] = rec.snap
		}
	}
	dialogs := map[string]int{}
	for _, rec := range all {
		if !readScreen(rec, t).Dialog {
			continue
		}
		dialogs[rec.runtime]++
		at, ok := usual[rec.runtime]
		if !ok || at.Rows != rec.snap.Rows || at.CursorHidden {
			t.Fatalf("%s/%s: no recorded composer of its size with a visible cursor", rec.runtime, rec.name)
		}
		for _, e := range Tested() {
			if e.Runtime != rec.runtime {
				continue
			}
			c := lookup(t, e.Runtime, e.Version)
			for name, st := range reportVariants(rec.runtime) {
				for _, mode := range allModes {
					in := Input{Screen: rec.snap, Report: st, ExpectedMode: mode}
					in.Screen.CursorX, in.Screen.CursorY, in.Screen.CursorHidden = at.CursorX, at.CursorY, false
					if cl := c.Classify(in); cl.State != StateBlocked || cl.ComposerEmpty {
						t.Errorf("%s/%s read as %s, report %s, mode %q: state %q, ComposerEmpty %v, want blocked",
							rec.runtime, rec.name, e.Version, name, mode, cl.State, cl.ComposerEmpty)
					}
				}
			}
		}
	}
	if dialogs["claude"] == 0 || dialogs["codex"] == 0 {
		t.Errorf("recorded dialogs by runtime: %v, want some of each", dialogs)
	}
}
