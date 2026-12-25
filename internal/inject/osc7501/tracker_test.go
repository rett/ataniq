package osc7501

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTracker(t *testing.T) {
	var tr Tracker
	t0 := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }

	if _, _, ok := tr.Last(); ok {
		t.Fatal("a new tracker has a last report")
	}
	if _, ok := tr.LastInvalid(); ok {
		t.Fatal("a new tracker has an invalid time")
	}

	if got := tr.Observe([]byte("?"), at(1)); got != EventQuery {
		t.Fatalf("query event = %v", got)
	}
	if _, _, ok := tr.Last(); ok {
		t.Fatal("a query is not a report")
	}

	if got := tr.Observe([]byte("state=working:app=codex"), at(2)); got != EventReport {
		t.Fatalf("report event = %v", got)
	}
	r, when, ok := tr.Last()
	if !ok || r.State != StateWorking || r.App != "codex" || !when.Equal(at(2)) {
		t.Fatalf("Last = %+v %v %v", r, when, ok)
	}

	// An unreadable payload does not replace the last report, but its time is
	// kept so the caller can see that something unreadable came after it.
	if got := tr.Observe([]byte("state=sleeping"), at(3)); got != EventInvalid {
		t.Fatalf("invalid event = %v", got)
	}
	r2, when2, ok := tr.Last()
	if !ok || r2 != r || !when2.Equal(at(2)) {
		t.Fatalf("Last after invalid = %+v %v %v", r2, when2, ok)
	}
	inv, ok := tr.LastInvalid()
	if !ok || !inv.Equal(at(3)) || !inv.After(when2) {
		t.Fatalf("LastInvalid = %v %v", inv, ok)
	}

	// clear is a report like any other and is kept.
	tr.Observe([]byte("state=clear"), at(4))
	r3, when3, ok := tr.Last()
	if !ok || r3.State != StateClear || !when3.Equal(at(4)) {
		t.Fatalf("Last after clear = %+v %v %v", r3, when3, ok)
	}
	if inv, _ := tr.LastInvalid(); !inv.Equal(at(3)) {
		t.Fatalf("a valid report moved LastInvalid to %v", inv)
	}

	tr.Observe([]byte("7501;?"), at(5))
	tr.Observe(nil, at(6))
	if c := (Counts{Queries: 2, Reports: 2, Invalid: 2}); tr.Counts() != c {
		t.Fatalf("Counts = %+v, want %+v", tr.Counts(), c)
	}
}

func TestTrackerStatus(t *testing.T) {
	var tr Tracker
	t0 := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)

	if st := tr.Status(); !reflect.DeepEqual(st, Status{}) {
		t.Fatalf("a new tracker has Status %+v", st)
	}

	// Unreadable payloads and no valid report ever: stale, nothing to show.
	tr.Observe([]byte("state=sleeping"), t0)
	if st := tr.Status(); st.Has || !st.Stale || st.Report != (Report{}) {
		t.Fatalf("Status after only an invalid payload = %+v", st)
	}

	// Equal times must not hide the order: the idle report, then an
	// unreadable one at the same instant.
	tr.Observe([]byte("state=idle:app=codex"), t0.Add(time.Second))
	if st := tr.Status(); !st.Has || st.Stale || st.Report.State != StateIdle || !st.At.Equal(t0.Add(time.Second)) {
		t.Fatalf("Status after a valid report = %+v", st)
	}
	tr.Observe([]byte("state=sleeping"), t0.Add(time.Second))
	st := tr.Status()
	if !st.Has || !st.Stale || st.Report.State != StateIdle || st.Report.App != "codex" || !st.At.Equal(t0.Add(time.Second)) {
		t.Fatalf("Status after an invalid payload at the same instant = %+v", st)
	}

	// A query and repeated reads do not change Stale.
	tr.Observe([]byte("?"), t0.Add(2*time.Second))
	tr.Status()
	if !tr.Status().Stale {
		t.Fatal("a query or a Status call cleared Stale")
	}

	// A following valid report clears it.
	tr.Observe([]byte("state=working:app=codex"), t0.Add(time.Second))
	if st := tr.Status(); !st.Has || st.Stale || st.Report.State != StateWorking {
		t.Fatalf("Status after a following valid report = %+v", st)
	}
}

// taskRun returns the three payloads recorded from the client that reports its
// tasks: one opens a task, one closes it, and one is the session's.
func taskRun(t *testing.T) (taskOpens, taskCloses, session string) {
	t.Helper()
	for _, l := range recorded(t) {
		if !slices.Contains(strings.Split(l.source, ","), taskRunSource) {
			continue
		}
		switch {
		case l.want.ID == "" && l.want.State == StateDone:
			session = l.payload
		case l.want.ID != "" && l.want.State == StateWorking:
			taskOpens = l.payload
		case l.want.ID != "" && l.want.State == StateClear:
			taskCloses = l.payload
		}
	}
	if taskOpens == "" || taskCloses == "" || session == "" {
		t.Fatalf("recorded payloads of the task run: opens %q, closes %q, session %q", taskOpens, taskCloses, session)
	}
	return taskOpens, taskCloses, session
}

// observe gives the tracker a payload that must be a valid report.
func observe(t *testing.T, tr *Tracker, payload string, at time.Time) {
	t.Helper()
	if got := tr.Observe([]byte(payload), at); got != EventReport {
		t.Fatalf("%q: event %v, want a report", payload, got)
	}
}

// A report with a task id says nothing about the session: its last report, the
// time of it, Has and Stale stay as they were, in the recorded order, before
// any report of the session and after an unreadable payload.
func TestTaskReportKeepsSessionState(t *testing.T) {
	taskOpens, taskCloses, session := taskRun(t)
	t0 := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	want := func(tr *Tracker, step string, want Status) {
		t.Helper()
		if got := tr.Status(); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: Status = %+v, want %+v", step, got, want)
		}
		if r, when, has := tr.Last(); r != want.Report || !when.Equal(want.At) || has != want.Has {
			t.Fatalf("%s: Last = %+v %v %v, want %+v", step, r, when, has, want)
		}
	}
	rep, err := Parse([]byte(session))
	if err != nil || rep.State != StateDone {
		t.Fatalf("the session's payload: %+v, %v", rep, err)
	}
	ids := []string{"b5en3r2bz"}

	var tr Tracker
	observe(t, &tr, taskOpens, at(1))
	want(&tr, "a task opens before any report of the session", Status{OpenTasks: 1, TaskIDs: ids})
	observe(t, &tr, taskCloses, at(2))
	want(&tr, "it closes", Status{})

	observe(t, &tr, session, at(3))
	want(&tr, "the session reports", Status{Report: rep, At: at(3), Has: true})
	observe(t, &tr, taskOpens, at(4))
	want(&tr, "a task opens", Status{Report: rep, At: at(3), Has: true, OpenTasks: 1, TaskIDs: ids})
	observe(t, &tr, session, at(5))
	want(&tr, "the session is done and the task runs on", Status{Report: rep, At: at(5), Has: true, OpenTasks: 1, TaskIDs: ids})
	observe(t, &tr, taskCloses, at(6))
	want(&tr, "the task closes", Status{Report: rep, At: at(5), Has: true})

	if got := tr.Observe([]byte("state=sleeping"), at(7)); got != EventInvalid {
		t.Fatalf("event %v", got)
	}
	observe(t, &tr, taskOpens, at(8))
	want(&tr, "a task opens after an unreadable payload", Status{Report: rep, At: at(5), Has: true, Stale: true, OpenTasks: 1, TaskIDs: ids})
	observe(t, &tr, taskCloses, at(9))
	want(&tr, "it closes after an unreadable payload", Status{Report: rep, At: at(5), Has: true, Stale: true})
	if inv, ok := tr.LastInvalid(); !ok || !inv.Equal(at(7)) {
		t.Fatalf("LastInvalid = %v %v", inv, ok)
	}
	observe(t, &tr, session, at(10))
	want(&tr, "the session reports again", Status{Report: rep, At: at(10), Has: true})
	if c := (Counts{Reports: 9, Invalid: 1}); tr.Counts() != c {
		t.Fatalf("Counts = %+v, want %+v", tr.Counts(), c)
	}
}

// Working, blocked and error open a task, done, idle and clear close it. A
// repeat and a close of an unknown id change nothing, and no report of the
// session closes a task.
func TestTaskStatesOpenAndClose(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	open := func(tr *Tracker, step string, want ...string) {
		t.Helper()
		if st := tr.Status(); st.OpenTasks != len(want) || !slices.Equal(st.TaskIDs, want) || st.TasksUncertain {
			t.Errorf("%s: Status = %+v, want the open tasks %q", step, st, want)
		}
	}
	opens := map[State]bool{
		StateWorking: true, StateBlocked: true, StateError: true,
		StateDone: false, StateIdle: false, StateClear: false,
	}
	for state, opened := range opens {
		task := "state=" + string(state) + ":id=t2"
		var fresh, running Tracker
		observe(t, &fresh, task, now)
		observe(t, &running, "state=working:id=t2", now)
		observe(t, &running, "state=working:app=any-app:id=t1", now)
		observe(t, &running, task, now)
		if opened {
			open(&fresh, string(state)+" of an unknown id", "t2")
			open(&running, string(state)+" of an open id", "t1", "t2")
			observe(t, &fresh, task, now)
			open(&fresh, string(state)+" again", "t2")
			observe(t, &fresh, "state=clear:id=t2", now)
			open(&fresh, string(state)+" once, then one close")
		} else {
			open(&fresh, string(state)+" of an unknown id")
			open(&running, string(state)+" of an open id", "t1")
		}

		// The session's own report of the same state leaves the task open.
		observe(t, &running, "state="+string(state), now)
		if !slices.Contains(running.Status().TaskIDs, "t1") {
			t.Errorf("a session report %s closed the task: %+v", state, running.Status())
		}
	}
}

// The set of open tasks is bounded, an open that does not fit is never
// forgotten, and what Status returns is the caller's own.
func TestTaskSetIsBounded(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	id := func(i int) string { return fmt.Sprintf("t%02d", i) }
	var tr Tracker
	var want []string
	for i := range 32 {
		// Backwards, so that the order of the ids is not that of arrival.
		observe(t, &tr, "state=working:id="+id(31-i), now)
		want = append(want, id(i))
	}
	full := tr.Status()
	if full.OpenTasks != 32 || !slices.Equal(full.TaskIDs, want) || full.TasksUncertain {
		t.Fatalf("32 open tasks: %+v", full)
	}
	full.TaskIDs[0] = "changed"
	if st := tr.Status(); !slices.Equal(st.TaskIDs, want) {
		t.Fatalf("a caller changed the tracker through a Status: %q", st.TaskIDs)
	}

	// An id that no parser rule allows is not followed: the payload is no report.
	for _, bad := range []string{"", "a b", "a.b", "a\x1b", "é", strings.Repeat("a", 65)} {
		var hostile Tracker
		if got := hostile.Observe([]byte("state=working:id="+bad), now); got != EventInvalid {
			t.Errorf("id %q: event %v, want invalid", bad, got)
		}
		if st := hostile.Status(); !reflect.DeepEqual(st, Status{Stale: true, OpenTasks: 1, TasksUncertain: true}) {
			t.Errorf("id %q: Status = %+v", bad, st)
		}
	}

	observe(t, &tr, "state=working:id="+id(0), now)
	if tr.Status().TasksUncertain {
		t.Fatal("a repeated open of a full set set the mark")
	}
	observe(t, &tr, "state=working:id=one-more", now)
	if st := tr.Status(); st.OpenTasks != 32 || !slices.Equal(st.TaskIDs, want) || !st.TasksUncertain {
		t.Fatalf("33 open tasks: %+v", st)
	}
	observe(t, &tr, "state=clear:id=one-more", now)
	for _, id := range want {
		observe(t, &tr, "state=clear:id="+id, now)
	}
	observe(t, &tr, "state=clear", now)
	if st := tr.Status(); st.OpenTasks != 1 || len(st.TaskIDs) != 0 || !st.TasksUncertain {
		t.Fatalf("every id closed after an overflow: %+v, want the mark and one open task", st)
	}
}

// A payload that cannot be read and has an id field may have opened a task. The
// next report of the session clears Stale, so the tracker keeps a mark that
// nothing clears. A payload without such a field, and a query, set none.
func TestUnreadableTaskReportIsRemembered(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	const session = "state=done:app=any-app"
	rep, err := Parse([]byte(session))
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("A", MaxPayload+4)
	var fields strings.Builder
	for i := range MaxFields {
		fmt.Fprintf(&fields, ":k%d=1", i)
	}

	for name, payload := range map[string]string{
		"too long, id first":             "state=working:id=t1:title=" + long,
		"too long, id past the limit":    "state=working:title=" + long + ":id=t1",
		"bad base64":                     "state=working:id=t1:title=!!!!",
		"bad UTF-8":                      "state=working:id=t1:title=/w==",
		"bad id":                         "state=working:id=a.b",
		"empty id":                       "state=working:id=",
		"duplicate id":                   "state=working:id=t1:id=t2",
		"missing state":                  "app=any-app:id=t1",
		"unknown state":                  "state=sleeping:id=t1",
		"more fields than the limit":     "state=working" + fields.String() + ":id=t1",
		"id is the first field":          "id=t1:state=sleeping",
		"with the prefix":                "7501;state=working:id=t1:title=!!!!",
		"with the prefix, id is first":   "7501;id=t1:title=!!!!",
		"a close, which counts the same": "state=clear:id=t1:title=!!!!",
	} {
		var tr Tracker
		observe(t, &tr, session, now)
		if got := tr.Observe([]byte(payload), now); got != EventInvalid {
			t.Fatalf("%s: event %v, want invalid", name, got)
		}
		want := Status{Report: rep, At: now, Has: true, Stale: true, OpenTasks: 1, TasksUncertain: true}
		if st := tr.Status(); !reflect.DeepEqual(st, want) {
			t.Errorf("%s: Status = %+v, want %+v", name, st, want)
		}
		for _, p := range []string{"state=clear:id=t1", "state=clear", session} {
			observe(t, &tr, p, now)
		}
		want.Stale = false
		if st := tr.Status(); !reflect.DeepEqual(st, want) {
			t.Errorf("%s, then a close and the session's reports: Status = %+v, want %+v", name, st, want)
		}
		if c := (Counts{Reports: 4, Invalid: 1}); tr.Counts() != c {
			t.Errorf("%s: Counts = %+v, want %+v", name, tr.Counts(), c)
		}
	}

	for name, payload := range map[string]string{
		"no id field":             "state=working:title=!!!!",
		"too long, no id field":   "state=working:title=" + long,
		"another key ends in id":  "state=idle:kid=x:oops",
		"the first key does":      "kid=x:state=sleeping",
		"id= inside a msg":        "state=idle:msg=id=x",
		"the key in capitals":     "state=sleeping:ID=x",
		"a query":                 "?:id=t1",
		"a query with the prefix": "7501;?:id=t1",
	} {
		var tr Tracker
		if got := tr.Observe([]byte(payload), now); got == EventReport {
			t.Fatalf("%s: a report", name)
		}
		observe(t, &tr, session, now)
		if st, want := tr.Status(), (Status{Report: rep, At: now, Has: true}); !reflect.DeepEqual(st, want) {
			t.Errorf("%s: Status = %+v, want %+v", name, st, want)
		}
	}

	// The tasks that are known stay known beside the mark.
	var tr Tracker
	observe(t, &tr, "state=working:id=t1", now)
	tr.Observe([]byte("state=clear:id=t1:title=!!!!"), now)
	if st := tr.Status(); st.OpenTasks != 1 || !slices.Equal(st.TaskIDs, []string{"t1"}) || !st.TasksUncertain {
		t.Errorf("an unreadable close of a known task: %+v", st)
	}
}

func TestEventString(t *testing.T) {
	for e, want := range map[Event]string{EventQuery: "query", EventReport: "report", EventInvalid: "invalid", Event(99): "invalid"} {
		if e.String() != want {
			t.Errorf("Event(%d) = %q, want %q", int(e), e.String(), want)
		}
	}
}

func TestTrackerConcurrent(t *testing.T) {
	var tr Tracker
	now := time.Now()
	var wg sync.WaitGroup
	payloads := []string{"?", "state=idle:app=codex", "bogus", "state=working:id=t1", "state=clear:id=t1"}
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				tr.Observe([]byte(payloads[i%len(payloads)]), now)
				tr.Last()
				if ids := tr.Status().TaskIDs; len(ids) > 1 || len(ids) == 1 && ids[0] != "t1" {
					t.Errorf("open tasks %q, want t1 or none", ids)
				}
				tr.LastInvalid()
				tr.Counts()
			}
		}()
	}
	wg.Wait()
	c := tr.Counts()
	if c.Queries != 320 || c.Reports != 960 || c.Invalid != 320 {
		t.Fatalf("Counts = %+v", c)
	}
}
