package idle

import (
	"math/rand"
	"testing"

	"ataniq/internal/inject/osc7501"
	"ataniq/internal/inject/versions"
)

// checkProperty holds one classification to the rule that matters most: idle
// only when every required signal says so. It is used by the sweep, the random
// test and the fuzz test.
func checkProperty(t testing.TB, c Classifier, in Input, cl Classification, where string) {
	t.Helper()
	if cl.ComposerEmpty != cl.Screen.ComposerEmpty {
		t.Errorf("%s: ComposerEmpty %v is not the screen's %v", where, cl.ComposerEmpty, cl.Screen.ComposerEmpty)
	}
	if cl.State == StateEnded && !in.Ended {
		t.Errorf("%s: ended without Ended", where)
	}
	if in.Ended && cl.State != StateEnded {
		t.Errorf("%s: Ended gave %q", where, cl.State)
	}
	if cl.ReportOnly && cl.State != StateIdle {
		t.Errorf("%s: ReportOnly with state %q", where, cl.State)
	}
	if cl.State != StateIdle {
		return
	}
	st, sr, tr := in.Report, cl.Screen, cl.Title
	runtime := c.Runtime()
	app := appOf(runtime)
	switch {
	case in.Ended:
		t.Errorf("%s: idle but ended", where)
	case st.Stale:
		t.Errorf("%s: idle with a stale report", where)
	case st.OpenTasks > 0 || st.TasksUncertain:
		t.Errorf("%s: idle with an open task: %d, uncertain %v", where, st.OpenTasks, st.TasksUncertain)
	case st.Has && st.Report.App != app:
		t.Errorf("%s: idle with a report from app %q", where, st.Report.App)
	case st.Has && (st.Report.State == osc7501.StateBlocked || st.Report.State == osc7501.StateWorking ||
		st.Report.State == osc7501.StateError || st.Report.State == osc7501.StateClear):
		t.Errorf("%s: idle with a %s report", where, st.Report.State)
	case !sr.Known || !in.Screen.AltScreen || !sr.Composer:
		t.Errorf("%s: idle without a known composer on the alternate screen: %+v", where, sr)
	case sr.Dialog || sr.BackgroundTask || sr.Working:
		t.Errorf("%s: idle with a dialog, a background task or a working line: %+v", where, sr)
	case tr.Busy:
		t.Errorf("%s: idle with a busy title", where)
	case runtime == "codex" && (!st.Has || !(st.Report.State == osc7501.StateIdle || st.Report.State == osc7501.StateDone)):
		t.Errorf("%s: codex idle without an idle or done report", where)
	case runtime == "codex" && tr.ActionRequired:
		t.Errorf("%s: codex idle with Action Required", where)
	case runtime == "claude" && !sr.CursorInComposer:
		t.Errorf("%s: claude idle without the cursor in the composer", where)
	case runtime == "claude" && sr.StateHidden && !cl.ReportOnly:
		t.Errorf("%s: claude idle under the paste footer without ReportOnly", where)
	case runtime == "claude" && sr.StateHidden &&
		!(st.Has && (st.Report.State == osc7501.StateIdle || st.Report.State == osc7501.StateDone)):
		t.Errorf("%s: claude ReportOnly idle without an idle or done report", where)
	case !c.withoutReport && !(st.Has && (st.Report.State == osc7501.StateIdle || st.Report.State == osc7501.StateDone)):
		t.Errorf("%s: idle without the idle or done report its version needs", where)
	case !sr.StateHidden && cl.ReportOnly:
		t.Errorf("%s: ReportOnly idle with the state shown on screen", where)
	case runtime == "codex" && cl.ReportOnly:
		t.Errorf("%s: codex idle with ReportOnly", where)
	case runtime == "codex" && !sr.CursorInComposer:
		t.Errorf("%s: codex idle without the cursor in the composer", where)
	case runtime == "claude" && !sr.StateHidden && (in.ExpectedMode == "" || sr.Mode != in.ExpectedMode):
		t.Errorf("%s: claude idle with mode %q, expected %q", where, sr.Mode, in.ExpectedMode)
	}
}

// checkTaskVeto classifies an input that came out idle again, once with an open
// task and once with the tracker's mark alone: both must be working.
func checkTaskVeto(t testing.TB, c Classifier, in Input, cl Classification, where string) {
	t.Helper()
	if cl.State != StateIdle {
		return
	}
	task, mark := in, in
	task.Report.OpenTasks, task.Report.TaskIDs = 1, []string{"t1"}
	mark.Report.TasksUncertain = true
	for name, in := range map[string]Input{"an open task": task, "the mark": mark} {
		again := c.Classify(in)
		if again.State != StateWorking || again.ReportOnly {
			t.Errorf("%s with %s: state %q, ReportOnly %v, want working", where, name, again.State, again.ReportOnly)
		}
		checkProperty(t, c, in, again, where+" with "+name)
	}
}

// mutate builds an input from a random choice. It is used by the random test
// and by the fuzz test.
func mutate(all []recorded, fixture, repKind, repState, titleKind, flags uint8, ttl string) (recorded, Input) {
	rec := all[int(fixture)%len(all)]
	// Half of the inputs expect the mode the fixture's own footer shows, so
	// that the fixtures of one mode do not thin out the idles of another. Bit
	// 6 is also one of Ended's, which reads it only together with bit 7.
	modes := []string{rec.mode, "manual", rec.mode, "auto", rec.mode, "", rec.mode, "other"}
	in := Input{Screen: rec.snap, ExpectedMode: modes[int(flags>>4)%len(modes)]}
	states := []osc7501.State{
		osc7501.StateIdle, osc7501.StateWorking, osc7501.StateDone, osc7501.StateBlocked,
		osc7501.StateError, osc7501.StateClear, "", "bogus",
	}
	apps := []string{appOf(rec.runtime), appOf(rec.runtime), appOf(rec.runtime), "claude-code", "codex", "", "other"}
	switch repKind % 4 {
	case 0: // no report
	default:
		in.Report = osc7501.Status{
			Has:    true,
			Report: osc7501.Report{State: states[int(repState)%len(states)], App: apps[int(repKind>>2)%len(apps)]},
		}
	}
	in.Report.Stale = flags&1 != 0 && repKind%7 == 0 || flags&1 != 0 && flags&2 != 0
	if flags&4 != 0 {
		in.Screen.AltScreen = !in.Screen.AltScreen
	}
	if flags&8 != 0 {
		in.Screen.CursorHidden = !in.Screen.CursorHidden
	}
	in.Ended = flags&0x40 != 0 && flags&0x80 != 0 && repKind%5 == 0
	titles := []string{
		in.Screen.Title, "", "✳ topic", "◐ topic", "⠙ topic", "[ ! ] Action Required | x", "★ x", "plain", "\xff", ttl,
	}
	in.Screen.Title = titles[int(titleKind)%len(titles)]
	return rec, in
}

// drawRandom classifies 20000 random inputs made from the fixtures, holds each
// to the property and calls idle for each that came out idle.
func drawRandom(t *testing.T, fixtures []recorded, idle func(recorded, Input)) {
	t.Helper()
	rng := rand.New(rand.NewSource(7501))
	for i := 0; i < 20000; i++ {
		rec, in := mutate(fixtures, uint8(rng.Intn(256)), uint8(rng.Intn(256)), uint8(rng.Intn(256)),
			uint8(rng.Intn(256)), uint8(rng.Intn(256)), "x")
		c := lookup(t, rec.runtime, rec.version)
		cl := c.Classify(in)
		if cl.State == StateIdle {
			idle(rec, in)
		}
		checkProperty(t, c, in, cl, rec.runtime+"/"+rec.name)
		checkTaskVeto(t, c, in, cl, rec.runtime+"/"+rec.name)
	}
}

func TestPropertyRandom(t *testing.T) {
	idle := 0
	drawRandom(t, loadAll(t), func(recorded, Input) { idle++ })
	t.Logf("%d of 20000 random inputs were idle", idle)
	if idle < 100 {
		t.Errorf("only %d of 20000 random inputs were idle: the property is not exercised", idle)
	}
}

// neverIdle lists the versions of the table that no recorded screen of theirs
// lets read idle, with the reason. An entry goes as soon as a fixture is idle.
var neverIdle = map[string]string{
	"claude 2.1.351": "every recorded screen of it has a hidden cursor",
}

// idleAsRecorded returns the names of the fixtures that are idle as they were
// recorded, with an idle report and the mode of their own footer.
func idleAsRecorded(t *testing.T, fixtures []recorded) []string {
	t.Helper()
	var names []string
	for _, rec := range fixtures {
		in := replayInput(rec, osc7501.StateIdle, rec.mode)
		if lookup(t, rec.runtime, rec.version).Classify(in).State == StateIdle {
			names = append(names, rec.name)
		}
	}
	return names
}

// TestEveryVersionReachesIdle: a total can hide a version that never reads
// idle, for which the property then says nothing. Each version of the table is
// drawn from its own fixtures, and an idle counts only when the cursor flag and
// the screen flag are the recorded ones. A version of neverIdle is the exception,
// and the test fails when it has an idle fixture after all.
func TestEveryVersionReachesIdle(t *testing.T) {
	all, listed := loadAll(t), 0
	for _, e := range versions.Tested() {
		var own []recorded
		for _, rec := range all {
			if rec.runtime == e.Runtime && rec.version == e.Version {
				own = append(own, rec)
			}
		}
		if len(own) == 0 {
			t.Errorf("%s %s: no fixtures", e.Runtime, e.Version)
			continue
		}
		asRecorded := 0
		drawRandom(t, own, func(rec recorded, in Input) {
			if in.Screen.CursorHidden == rec.snap.CursorHidden && in.Screen.AltScreen == rec.snap.AltScreen {
				asRecorded++
			}
		})
		t.Logf("%s %s: %d of 20000 random inputs were idle with the recorded flags", e.Runtime, e.Version, asRecorded)
		names := idleAsRecorded(t, own)
		if reason, ok := neverIdle[e.Runtime+" "+e.Version]; ok {
			listed++
			if len(names) > 0 || asRecorded > 0 {
				t.Errorf("%s %s is in neverIdle (%s), but %v are idle, and so were %d random inputs: remove the entry",
					e.Runtime, e.Version, reason, names, asRecorded)
			}
			continue
		}
		if len(names) == 0 || asRecorded == 0 {
			t.Errorf("%s %s: idle fixtures %v, and %d random inputs were idle with the recorded flags: the property is not exercised",
				e.Runtime, e.Version, names, asRecorded)
		}
	}
	if listed != len(neverIdle) {
		t.Errorf("neverIdle lists %d versions, %d of them are in the table", len(neverIdle), listed)
	}
}

func FuzzClassify(f *testing.F) {
	for fixture := 0; fixture < 48; fixture += 3 {
		f.Add(uint8(fixture), uint8(1), uint8(0), uint8(0), uint8(0), "")
		f.Add(uint8(fixture), uint8(1), uint8(3), uint8(1), uint8(0), "x")
		f.Add(uint8(fixture), uint8(0), uint8(0), uint8(0), uint8(0x40), "")
	}
	all := loadAll(f)
	f.Fuzz(func(t *testing.T, fixture, repKind, repState, titleKind, flags uint8, ttl string) {
		rec, in := mutate(all, fixture, repKind, repState, titleKind, flags, ttl)
		c := lookup(t, rec.runtime, rec.version)
		cl := c.Classify(in)
		checkProperty(t, c, in, cl, rec.runtime+"/"+rec.name)
		checkTaskVeto(t, c, in, cl, rec.runtime+"/"+rec.name)
	})
}

// A snapshot from no recording at all: a fuzzed screen text with a fixture's
// geometry never panics.
func TestShuffledText(t *testing.T) {
	all := loadAll(t)
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 2000; i++ {
		rec := all[rng.Intn(len(all))]
		b := []byte(rec.snap.Text)
		for j := 0; j < 1+rng.Intn(8) && len(b) > 0; j++ {
			b[rng.Intn(len(b))] = byte(rng.Intn(256))
		}
		in := Input{Screen: rec.snap, ExpectedMode: "manual", Report: status(osc7501.StateIdle, appOf(rec.runtime))}
		in.Screen.Text = string(b)
		c := lookup(t, rec.runtime, rec.version)
		cl := c.Classify(in)
		checkProperty(t, c, in, cl, rec.runtime+"/"+rec.name)
	}
}
