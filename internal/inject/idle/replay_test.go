package idle

import (
	"slices"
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

	// claude 2.1.351 with something in the composer.
	"claude/offline-blanks":             {"", true},
	"claude/offline-clear-long":         {"", true},
	"claude/offline-clear-long-1":       {"", true},
	"claude/offline-clear-long-2":       {"", true},
	"claude/offline-clear-long-3":       {"", true},
	"claude/offline-clear-long-4":       {"", true},
	"claude/offline-clear-rows-1":       {"", true},
	"claude/offline-clear-rows-2":       {"", true},
	"claude/offline-clear-rows-3":       {"", true},
	"claude/offline-clear-rows-4":       {"", true},
	"claude/offline-interrupted":        {"", true},
	"claude/offline-marker-back":        {"", true},
	"claude/offline-paste-after-text":   {"", true},
	"claude/offline-paste-at-menu":      {"", true},
	"claude/offline-paste-collapsed":    {"", true},
	"claude/offline-paste-command-menu": {"", true},
	"claude/offline-paste-one-line":     {"", true},
	"claude/offline-paste-three-lines":  {"", true},
	"claude/offline-slash-menu":         {"", true},
	"claude/offline-text":               {"", true},
	"claude/offline-two-rows":           {"", true},
	"claude/offline-two-rows-cut":       {"", true},

	// The same, texts with blanks or a long word.
	"claude/offline-clear-break":               {"", true},
	"claude/offline-clear-break-1":             {"", true},
	"claude/offline-clear-break-2":             {"", true},
	"claude/offline-clear-break-3":             {"", true},
	"claude/offline-clear-break-4":             {"", true},
	"claude/offline-clear-end-blank":           {"", true},
	"claude/offline-clear-end-blank-wrapped":   {"", true},
	"claude/offline-clear-end-blank-wrapped-1": {"", true},
	"claude/offline-clear-end-blank-wrapped-2": {"", true},
	"claude/offline-clear-long-word":           {"", true},
	"claude/offline-clear-long-word-1":         {"", true},
	"claude/offline-clear-mixed":               {"", true},
	"claude/offline-clear-mixed-1":             {"", true},
	"claude/offline-clear-mixed-2":             {"", true},
	"claude/offline-clear-only-long-word":      {"", true},
	"claude/offline-clear-only-long-word-1":    {"", true},
	"claude/offline-clear-only-long-word-2":    {"", true},
	"claude/offline-clear-three-blanks":        {"", true},
	"claude/offline-clear-three-blanks-1":      {"", true},
	"claude/offline-clear-three-blanks-2":      {"", true},
	"claude/offline-clear-three-blanks-3":      {"", true},
	"claude/offline-clear-two-blanks":          {"", true},
	"claude/offline-clear-two-blanks-1":        {"", true},
	"claude/offline-clear-two-blanks-2":        {"", true},
	"claude/offline-clear-two-blanks-3":        {"", true},
}

const noReport = osc7501.State("")

// replayWant is the table of the replay, by runtime and fixture name. A
// fixture without a row fails the test, so a new recording is classified on
// purpose.
var replayWant = map[string]replayCase{
	// claude 2.1.351 as a managed lead with a hidden cursor: the two after a turn
	// are unknown and none is idle.
	"claude/accept-background-running": {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/accept-continue-start":     {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/accept-idle-after-turn":    {osc7501.StateDone, "acceptEdits", StateUnknown},
	"claude/accept-plan-attempt":       {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/accept-question-attempt":   {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/accept-refused-tool":       {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/accept-rest-minutes":       {osc7501.StateDone, "acceptEdits", StateUnknown},
	"claude/accept-start":              {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/accept-working":            {osc7501.StateWorking, "acceptEdits", StateWorking},
	// claude 2.1.351 as a managed lead with a visible cursor. The reports were not
	// recorded with these screens: which one the session had sent last was worked out
	// from elapsed seconds. An interrupted turn ends in idle, not in done.
	"claude/visible-agent-ended":          {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/visible-agent-gone":           {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/visible-agent-started":        {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/visible-refused-command":      {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/visible-rest-interrupted":     {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/visible-rest-long-turn":       {osc7501.StateDone, "acceptEdits", StateIdle},
	"claude/visible-shell-closed":         {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/visible-shell-open":           {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/visible-working-long":         {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/visible-working-old-finished": {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/visible-working-star":         {osc7501.StateWorking, "acceptEdits", StateWorking},
	// claude 2.1.351 recorded offline, with a visible cursor, each with the
	// report its session had sent.
	"claude/offline-blanks":                  {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-long":              {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-long-1":            {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-long-2":            {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-long-3":            {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-long-4":            {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-rows-1":            {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-rows-2":            {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-rows-3":            {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-rows-4":            {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-rows-5":            {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-config-menu":             {osc7501.StateIdle, "acceptEdits", StateUnknown},
	"claude/offline-help-panel":              {osc7501.StateIdle, "acceptEdits", StateUnknown},
	"claude/offline-idle-empty":              {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-interrupted":             {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-interrupted-cleared":     {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-marker-back":             {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-mode-manual":             {osc7501.StateIdle, "manual", StateUnknown},
	"claude/offline-mode-plan":               {osc7501.StateIdle, "plan", StateUnknown},
	"claude/offline-model-picker":            {osc7501.StateIdle, "acceptEdits", StateUnknown},
	"claude/offline-notice-exit":             {osc7501.StateIdle, "acceptEdits", StateUnknown},
	"claude/offline-paste-after-text":        {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-paste-at-menu":           {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-paste-collapsed":         {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-paste-command-menu":      {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-paste-one-line":          {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-paste-three-lines":       {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-queued":                  {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/offline-send-failed":             {osc7501.StateError, "acceptEdits", StateUnknown},
	"claude/offline-slash-menu":              {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-start-key":               {osc7501.StateClear, "acceptEdits", StateUnknown},
	"claude/offline-start-trust":             {osc7501.StateBlocked, "acceptEdits", StateBlocked},
	"claude/offline-text":                    {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-two-rows":                {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-two-rows-cut":            {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-working-blanks":          {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/offline-working-blanks-back":     {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/offline-working-paste":           {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/offline-working-paste-collapsed": {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/offline-working-retry":           {osc7501.StateWorking, "acceptEdits", StateWorking},
	"claude/offline-working-text":            {osc7501.StateWorking, "acceptEdits", StateWorking},

	// The same, texts with blanks or a long word in the composer.
	"claude/offline-clear-break":               {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-break-1":             {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-break-2":             {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-break-3":             {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-break-4":             {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-end-blank":           {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-end-blank-wrapped":   {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-end-blank-wrapped-1": {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-end-blank-wrapped-2": {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-long-word":           {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-long-word-1":         {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-mixed":               {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-mixed-1":             {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-mixed-2":             {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-only-long-word":      {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-only-long-word-1":    {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-only-long-word-2":    {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-three-blanks":        {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-three-blanks-1":      {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-three-blanks-2":      {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-three-blanks-3":      {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-two-blanks":          {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-two-blanks-1":        {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-two-blanks-2":        {osc7501.StateIdle, "acceptEdits", StateIdle},
	"claude/offline-clear-two-blanks-3":        {osc7501.StateIdle, "acceptEdits", StateIdle},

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

// offline reports whether a fixture is one of claude 2.1.351 that was recorded
// offline. The others of that version come from a managed lead.
func offline(rec recorded) bool { return strings.HasPrefix(rec.name, "offline-") }

// visible reports whether a fixture is one of claude 2.1.351 that was recorded
// from a managed lead with a visible cursor. The other ones of a managed lead have
// a hidden cursor.
func visible(rec recorded) bool { return strings.HasPrefix(rec.name, "visible-") }

// resting reports whether a screen of a managed lead of claude 2.1.351 was recorded
// at rest.
func resting(rec recorded) bool {
	switch rec.name {
	case "accept-idle-after-turn", "accept-rest-minutes", "visible-rest-long-turn", "visible-rest-interrupted":
		return true
	}
	return false
}

// TestHiddenCursorRefuses351: the screens of claude 2.1.351 that were recorded
// from a managed lead with a hidden cursor are never idle and never an empty
// composer, whatever the session reports and whatever mode is expected. With a
// visible cursor only the two screens after a turn are idle, and only with an idle
// or done report and in their own mode.
func TestHiddenCursorRefuses351(t *testing.T) {
	n, idle := 0, 0
	for _, rec := range loadAll(t) {
		if rec.runtime != "claude" || rec.version != "2.1.351" || offline(rec) || visible(rec) {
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
				want := resting(rec) && (name == "idle" || name == "done") && mode == "acceptEdits"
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
	if n != 9 || idle != 4 {
		t.Errorf("%d screens and %d idle inputs, want 9 and 4", n, idle)
	}
}

// restingFooter351 is the footer of claude 2.1.351 over a composer that holds
// something, whether the client works or not.
const restingFooter351 = "  ⏵⏵ accept edits on (shift+tab to cycle)"

// filledOver puts a text into the empty composer of a recorded screen of claude
// 2.1.351, with the footer that every filled composer has.
func filledOver(t *testing.T, s screen.Snapshot, text string) screen.Snapshot {
	t.Helper()
	rows := strings.Split(strings.TrimSuffix(s.Text, "\n"), "\n")
	composer := len(rows) - 3
	if composer != s.CursorY || strings.TrimRight(rows[composer], " \u00a0") != "❯" {
		t.Fatalf("the composer is not the blank row %d", composer)
	}
	rows[composer], rows[len(rows)-1] = "❯ "+text, restingFooter351
	s.Text, s.CursorX = strings.Join(rows, "\n"), 2+len([]rune(text))
	return s
}

// TestVisibleScreens351: the screens of claude 2.1.351 that were recorded from a
// managed lead with a visible cursor. Only the two at rest are idle, only with an
// idle or done report of the session, only in their own mode, and never with an
// open task. A working one stays working when its composer is filled and its report
// is late: the footer is then the resting one, and only the line above the composer
// says that the client works.
func TestVisibleScreens351(t *testing.T) {
	n, idle := 0, 0
	for _, rec := range loadAll(t) {
		if !visible(rec) {
			continue
		}
		if n++; rec.runtime != "claude" || rec.version != "2.1.351" || rec.snap.CursorHidden {
			t.Errorf("%s %s %s: cursor hidden %v", rec.runtime, rec.version, rec.name, rec.snap.CursorHidden)
		}
		c := lookup(t, rec.runtime, rec.version)
		rests := rec.name == "visible-rest-long-turn" || rec.name == "visible-rest-interrupted"
		for name, st := range reportVariants(rec.runtime) {
			for _, mode := range allModes {
				where := rec.name + " report " + name + " mode " + mode
				in := Input{Screen: rec.snap, Report: st, ExpectedMode: mode}
				cl := c.Classify(in)
				want := rests && (name == "idle" || name == "done") && mode == "acceptEdits"
				if (cl.State == StateIdle) != want || cl.ReportOnly || !cl.ComposerEmpty {
					t.Errorf("%s: state %q, ReportOnly %v, ComposerEmpty %v, want idle %v", where, cl.State, cl.ReportOnly, cl.ComposerEmpty, want)
				}
				if want {
					idle++
				}
				checkProperty(t, c, in, cl, where)
				checkTaskVeto(t, c, in, cl, where)

				in.Report.OpenTasks, in.Report.TaskIDs = 1, []string{"t1"}
				if cl := c.Classify(in); cl.State == StateIdle {
					t.Errorf("%s: idle with an open task", where)
				}
			}
		}

		// The composer filled, with a report that says the turn is done.
		in := replayInput(rec, osc7501.StateDone, rec.mode)
		in.Screen = filledOver(t, rec.snap, "hello")
		cl := c.Classify(in)
		if !cl.Screen.Known || !cl.Screen.StateHidden || cl.ComposerEmpty || cl.Screen.ComposerText != "hello" {
			t.Errorf("%s, filled: %+v", rec.name, cl.Screen)
		}
		if want := map[bool]State{true: StateIdle, false: StateWorking}[rests]; cl.State != want || cl.ReportOnly != rests {
			t.Errorf("%s, filled, report done: state %q, ReportOnly %v, want %q", rec.name, cl.State, cl.ReportOnly, want)
		}
	}
	if n != 11 || idle != 4 {
		t.Errorf("%d screens and %d idle inputs, want 11 and 4", n, idle)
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
		// The offline screens at 80 columns are in the tests below.
		rests := resting(rec) || offline(rec)
		if got := c.Classify(replayInput(rec, osc7501.StateDone, "acceptEdits")); !offline(rec) && ((got.State == StateIdle) != rests || !got.Screen.Known) {
			t.Errorf("%s at 80 columns: state %q, screen %+v", rec.name, got.State, got.Screen)
		}
		for cols := 20; cols < 80; cols++ {
			cut := rec
			cut.snap = cutTo(rec.snap, cols)
			rows := strings.Split(strings.TrimRight(cut.snap.Text, "\n"), "\n")
			if !rests && strings.TrimRight(rows[len(rows)-1], " ") == restingFooter351 {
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

// offline351 returns the offline fixtures of claude 2.1.351 that keep says yes
// to, and fails when their names are not want.
func offline351(t *testing.T, keep func(recorded, screen.Reading) bool, want ...string) []recorded {
	t.Helper()
	var recs []recorded
	var names []string
	for _, rec := range loadAll(t) {
		if rec.runtime == "claude" && rec.version == "2.1.351" && offline(rec) && keep(rec, readScreen(rec, t)) {
			recs = append(recs, rec)
			names = append(names, strings.TrimPrefix(rec.name, "offline-"))
		}
	}
	slices.Sort(names)
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Errorf("the fixtures are %v, want %v", names, want)
	}
	return recs
}

// withoutWorkingLine blanks the rows of the working line above the composer. It
// returns false when there is none.
func withoutWorkingLine(s screen.Snapshot) (screen.Snapshot, bool) {
	r := strings.Split(s.Text, "\n")
	for i, l := range r {
		if strings.HasPrefix(l, "✻ Connection refused") && strings.HasPrefix(r[i+1], "  retrying in") {
			r[i], r[i+1] = "", ""
			s.Text = strings.Join(r, "\n")
			return s, true
		}
	}
	return s, false
}

// TestFilledComposerHidesTheState351: the footer of a filled composer of claude
// 2.1.351 is the resting one, also while the client works. The working line
// above the composer refuses every recorded one of those, whatever the session
// reports: a report that is late or lost makes none of them idle. Where the line
// is not shown the idle comes from an idle or done report and says so, and
// anything else the session reports, or no report, is not idle.
func TestFilledComposerHidesTheState351(t *testing.T) {
	filled := offline351(t, func(_ recorded, rd screen.Reading) bool { return rd.Composer && !rd.ComposerEmpty },
		"clear-break", "clear-break-1", "clear-break-2", "clear-break-3", "clear-break-4",
		"clear-end-blank", "clear-end-blank-wrapped", "clear-end-blank-wrapped-1", "clear-end-blank-wrapped-2",
		"clear-long-word", "clear-long-word-1", "clear-mixed", "clear-mixed-1", "clear-mixed-2",
		"clear-only-long-word", "clear-only-long-word-1", "clear-only-long-word-2",
		"clear-three-blanks", "clear-three-blanks-1", "clear-three-blanks-2", "clear-three-blanks-3",
		"clear-two-blanks", "clear-two-blanks-1", "clear-two-blanks-2", "clear-two-blanks-3",
		"clear-long", "clear-long-1", "clear-long-2", "clear-long-3", "clear-long-4",
		"clear-rows-1", "clear-rows-2", "clear-rows-3", "clear-rows-4", "marker-back",
		"blanks", "interrupted", "paste-after-text", "paste-at-menu", "paste-collapsed", "paste-command-menu",
		"paste-one-line", "paste-three-lines",
		"slash-menu", "text", "two-rows", "two-rows-cut",
		"working-blanks", "working-paste", "working-paste-collapsed", "working-text")
	for _, rec := range filled {
		c := lookup(t, rec.runtime, rec.version)
		works := strings.HasPrefix(rec.name, "offline-working-")
		if rd := readScreen(rec, t); !rd.StateHidden || rd.Working != works || len(rd.Notes) != 1 {
			t.Errorf("%s: StateHidden %v, Working %v, notes %q", rec.name, rd.StateHidden, rd.Working, rd.Notes)
		}
		if works {
			neverIdleByLine(t, c, rec)
		}
		// The line's absence proves nothing: the rest is the same without it.
		if s, ok := withoutWorkingLine(rec.snap); ok != works {
			t.Errorf("%s: a working line %v", rec.name, ok)
		} else {
			rec.snap = s
		}
		if rd := readScreen(rec, t); !rd.StateHidden || rd.Working || len(rd.Notes) != 1 {
			t.Errorf("%s: StateHidden %v, Working %v, notes %q", rec.name, rd.StateHidden, rd.Working, rd.Notes)
		}
		for name, st := range reportVariants(rec.runtime) {
			for _, mode := range allModes {
				where := rec.name + " report " + name + " mode " + mode
				in := Input{Screen: rec.snap, Report: st, ExpectedMode: mode}
				cl := c.Classify(in)
				// The paste footer shows no mode. Every other one does, and it
				// must be the expected one.
				want := (name == "idle" || name == "done") && (rec.mode == "" || mode == rec.mode)
				if (cl.State == StateIdle) != want || cl.ReportOnly != want || cl.ComposerEmpty {
					t.Errorf("%s: state %q, ReportOnly %v, ComposerEmpty %v, want idle %v", where, cl.State, cl.ReportOnly, cl.ComposerEmpty, want)
				}
				if name == "working" && cl.State != StateWorking {
					t.Errorf("%s: state %q, want working", where, cl.State)
				}
				checkProperty(t, c, in, cl, where)
				checkTaskVeto(t, c, in, cl, where)
			}
		}
	}

	// Typed blanks in a working client with the cursor back at the first column:
	// the composer and the footer are those of an empty one at rest. The line
	// refuses it. Without the line only the report does.
	back := loadFixture(t, "claude", "2.1.351", "offline-working-blanks-back")
	c := lookup(t, back.runtime, back.version)
	if rd := readScreen(back, t); !rd.ComposerEmpty || rd.StateHidden || !rd.Working {
		t.Errorf("%s: %+v", back.name, rd)
	}
	neverIdleByLine(t, c, back)
	back.snap, _ = withoutWorkingLine(back.snap)
	if rd := readScreen(back, t); !rd.ComposerEmpty || rd.StateHidden || rd.Working {
		t.Errorf("%s: %+v", back.name, rd)
	}
	for name, st := range reportVariants(back.runtime) {
		cl := c.Classify(Input{Screen: back.snap, Report: st, ExpectedMode: back.mode})
		if want := name == "idle" || name == "done"; (cl.State == StateIdle) != want {
			t.Errorf("%s report %s: state %q, want idle %v", back.name, name, cl.State, want)
		}
	}
	if cl := c.Classify(replayInput(back, osc7501.StateWorking, back.mode)); cl.State != StateWorking {
		t.Errorf("%s with its own report: state %q, want working", back.name, cl.State)
	}
}

// neverIdleByLine checks that a recorded screen with a working line is working
// under every report that does not say more, and under none, in every mode.
func neverIdleByLine(t *testing.T, c Classifier, rec recorded) {
	t.Helper()
	for name, st := range reportVariants(rec.runtime) {
		for _, mode := range allModes {
			cl := c.Classify(Input{Screen: rec.snap, Report: st, ExpectedMode: mode})
			if cl.State == StateIdle || cl.ReportOnly {
				t.Errorf("%s report %s mode %s: state %q, ReportOnly %v", rec.name, name, mode, cl.State, cl.ReportOnly)
			}
			if (name == "idle" || name == "done" || name == "none") && cl.State != StateWorking {
				t.Errorf("%s report %s mode %s: state %q, want working", rec.name, name, mode, cl.State)
			}
		}
	}
}

// TestMenusNeverIdle351: while a menu, a panel, a notice or a start question of
// claude 2.1.351 is open, the session goes on reporting idle. None of these
// screens is idle with an empty composer then, in any mode, so nothing is pasted
// there. The command menu leaves the composer in place, and what was typed is in
// it.
func TestMenusNeverIdle351(t *testing.T) {
	menus := offline351(t, func(rec recorded, rd screen.Reading) bool { return !rd.Known || rec.name == "offline-slash-menu" },
		"config-menu", "help-panel", "mode-manual", "mode-plan", "model-picker", "notice-exit", "slash-menu", "start-key", "start-trust")
	for _, rec := range menus {
		c := lookup(t, rec.runtime, rec.version)
		for name, st := range reportVariants(rec.runtime) {
			for _, mode := range allModes {
				where := rec.name + " report " + name + " mode " + mode
				in := Input{Screen: rec.snap, Report: st, ExpectedMode: mode}
				cl := c.Classify(in)
				if cl.ComposerEmpty {
					t.Errorf("%s: state %q with an empty composer", where, cl.State)
				}
				if rec.name == "offline-slash-menu" {
					if cl.State == StateIdle && (!cl.ReportOnly || cl.Screen.ComposerText != "/") {
						t.Errorf("%s: idle, ReportOnly %v, composer %q", where, cl.ReportOnly, cl.Screen.ComposerText)
					}
				} else if cl.State == StateIdle || cl.Screen.Known {
					t.Errorf("%s: state %q, screen %+v, want an unknown screen", where, cl.State, cl.Screen)
				}
				checkProperty(t, c, in, cl, where)
			}
		}
	}
}
