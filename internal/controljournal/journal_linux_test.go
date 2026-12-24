package controljournal

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"
)

// testClock is a fake clock that moves a millisecond with every reading.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(time.Millisecond)
	return c.t
}

// testOpts returns options with a fake clock and a fixed random reader. A test
// that opens one journal several times passes the same value each time, so the
// reader goes on where it stopped and each open draws a fresh run ID.
func testOpts() Options {
	return Options{Now: (&testClock{t: testAt}).now, Rand: rand.NewChaCha8([32]byte{1, 2, 3})}
}

func newDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func mustCreate(t *testing.T, dir string, o Options) *Journal {
	t.Helper()
	j, err := Create(dir, o)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { _ = j.Close() })
	return j
}

func mustOpen(t *testing.T, dir string, o Options) *Journal {
	t.Helper()
	j, err := Open(dir, o)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = j.Close() })
	return j
}

func fileBytes(t *testing.T, dir string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func writeFile(t *testing.T, dir string, b []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, FileName), b, 0600); err != nil {
		t.Fatal(err)
	}
}

// records decodes the file's lines.
func records(t *testing.T, dir string) []Record {
	t.Helper()
	var out []Record
	for _, line := range bytes.SplitAfter(fileBytes(t, dir), []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		r, err := Decode(line)
		if err != nil {
			t.Fatalf("line %d: %v", len(out)+1, err)
		}
		out = append(out, r)
	}
	return out
}

// event returns a valid desk event of the kind for Journal.Event. A break-glass
// event holds the operation stop only, as a new record must; sample holds the
// three operations of an older line.
func event(kind Kind, seq uint64) Record {
	r := sample(kind, 0)
	r.At = time.Time{}
	if kind == KindBreakGlass {
		r.Ops = []Op{OpStop}
	} else {
		r.DeskSeq = seq
	}
	return r
}

// The principal of the sample admissions and outcomes.
const (
	testIssuer = "instance"
	testClient = "desk:owner"
)

var testPrincipal = Principal{Issuer: testIssuer, ClientID: testClient}

// admitted returns a valid admission of the command ID.
func admitted(id string, seq uint64) Admitted {
	return admittedOf(sample(KindAdmitted, 0)).with(id, seq)
}

func (a Admitted) with(id string, seq uint64) Admitted {
	a.CommandID, a.DeskSeq = id, seq
	return a
}

func cmdID(i uint64) string { return "cmd-" + strconv.FormatUint(i, 10) }

// crashAt returns a fault hook that fails at op.
func crashAt(op string) func(string) error {
	return func(got string) error {
		if got == op {
			return errors.New("crash")
		}
		return nil
	}
}

func init() {
	n4("AppendSyncs", func(t *testing.T) {
		appends := []struct {
			name string
			kind Kind
			prep func(*Journal, uint64) // runs without the fault, so that the call under test is the one that fails
			do   func(*Journal, uint64) error
		}{
			{"Event", KindClosed, nil, func(j *Journal, i uint64) error { return j.Event(event(KindClosed, i)) }},
			{"Admitted", KindAdmitted, nil, func(j *Journal, i uint64) error { return j.Admitted(admitted(cmdID(i), i)) }},
			{"Outcome", KindOutcome,
				func(j *Journal, i uint64) {
					if err := j.Admitted(admitted(cmdID(i), i)); err != nil && !errors.Is(err, ErrBroken) {
						panic(err)
					}
				},
				func(j *Journal, i uint64) error {
					return j.Outcome(Outcome{Issuer: testIssuer, ClientID: testClient, CommandID: cmdID(i), Result: ResultDone})
				}},
		}
		for _, a := range appends {
			t.Run(a.name, func(t *testing.T) {
				dir := newDir(t)
				j, err := open(dir, testOpts(), true, nil)
				if err != nil {
					t.Fatal(err)
				}
				prep := func(i uint64) {
					if a.prep != nil {
						saved := j.fault
						j.fault = nil
						a.prep(j, i)
						j.fault = saved
					}
				}
				// The cuts come in order, and the call returns after the last.
				var seen []string
				returned := false
				prep(1)
				j.fault = func(op string) error {
					if returned {
						t.Errorf("%s after the call returned", op)
					}
					seen = append(seen, op)
					return nil
				}
				if err := a.do(j, 1); err != nil {
					t.Fatal(err)
				}
				returned = true
				if len(seen) != 2 || seen[0] != "append.written" || seen[1] != "append.synced" {
					t.Fatalf("cuts %v", seen)
				}
				// A crash at either cut leaves the journal broken, and the
				// reopened file shows the record: it reached the file at
				// both cuts.
				count := func() (n int) {
					for _, r := range records(t, dir) {
						if r.Kind == a.kind {
							n++
						}
					}
					return n
				}
				for i, cut := range []string{"append.written", "append.synced"} {
					id := uint64(2 + i*2)
					prep(id)
					j.fault = crashAt(cut)
					before := count()
					if err := a.do(j, id); !errors.Is(err, ErrBroken) {
						t.Fatalf("%s: %v", cut, err)
					}
					prep(id + 1)
					if err := a.do(j, id+1); !errors.Is(err, ErrBroken) {
						t.Fatalf("after %s: %v", cut, err)
					}
					if got := count(); got != before+1 {
						t.Fatalf("%s: %d records of the kind, want %d", cut, got, before+1)
					}
					_ = j.Close()
					j = mustOpen(t, dir, testOpts())
					if got := count(); got != before+1 {
						t.Fatalf("%s: reopened with %d records of the kind", cut, got)
					}
				}
				// The earlier records are intact.
				rs := records(t, dir)
				first := rs[2]
				if a.prep != nil {
					first = rs[3]
				}
				if first.Kind != a.kind {
					t.Fatalf("the earlier record changed: %+v", first)
				}
			})
		}
	})

	n4("FailedSyncBreaksJournal", func(t *testing.T) {
		dir := newDir(t)
		j := mustCreate(t, dir, testOpts())
		if err := j.Event(event(KindClosed, 1)); err != nil {
			t.Fatal(err)
		}
		if err := j.Admitted(admitted("cmd-known", 2)); err != nil {
			t.Fatal(err)
		}
		j.s.syncFile = func(*os.File) error { return syscall.EIO }
		err := j.Admitted(admitted("cmd-failed", 3))
		if !errors.Is(err, ErrBroken) || !errors.Is(err, syscall.EIO) {
			t.Fatalf("failed sync: %v", err)
		}
		// Every kind refuses after it, and nothing is written. No further
		// admission is possible, so no further control effect is admitted.
		j.s.syncFile = (*os.File).Sync
		size := len(fileBytes(t, dir))
		for _, k := range append(DeskKinds(), KindBreakGlass) {
			if err := j.Event(event(k, 3)); !errors.Is(err, ErrBroken) {
				t.Fatalf("%s after the failure: %v", k, err)
			}
		}
		if err := j.Admitted(admitted("cmd-after", 4)); !errors.Is(err, ErrBroken) {
			t.Fatalf("Admitted after the failure: %v", err)
		}
		if err := j.Admitted(admitted("cmd-known", 2)); !errors.Is(err, ErrBroken) {
			t.Fatalf("a duplicate Admitted after the failure: %v", err)
		}
		if err := j.Outcome(Outcome{Issuer: testIssuer, ClientID: testClient, CommandID: "cmd-known", Result: ResultDone}); !errors.Is(err, ErrBroken) {
			t.Fatalf("Outcome after the failure: %v", err)
		}
		if err := j.Outcome(Outcome{Issuer: testIssuer, ClientID: testClient, CommandID: "cmd-nobody", Result: ResultDone}); !errors.Is(err, ErrBroken) {
			t.Fatalf("Outcome of an unknown command after the failure: %v", err)
		}
		if got := len(fileBytes(t, dir)); got != size {
			t.Fatalf("the file grew from %d to %d bytes", size, got)
		}
		// The reopen replays what the file proves, and takes appends again.
		_ = j.Close()
		j2 := mustOpen(t, dir, testOpts())
		if err := j2.Admitted(admitted("cmd-again", 5)); err != nil {
			t.Fatalf("after a reopen: %v", err)
		}
	})

	n4("RefusalDoesNotBreakButBreakDoes", func(t *testing.T) {
		dir := newDir(t)
		j := mustCreate(t, dir, testOpts())
		bad := event(KindClosed, 1)
		bad.Target = "bad\"target"
		if err := j.Event(bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("a record outside the format: %v", err)
		}
		if err := j.Event(event(KindClosed, 2)); err != nil {
			t.Fatalf("a refusal alone leaves the journal usable: %v", err)
		}
		size := len(fileBytes(t, dir))
		j.Break()
		if err := j.Event(event(KindClosed, 3)); !errors.Is(err, ErrBroken) {
			t.Fatalf("after Break: %v", err)
		}
		if got := len(fileBytes(t, dir)); got != size {
			t.Fatalf("the file grew from %d to %d bytes", size, got)
		}
		_ = j.Close()
		if err := mustOpen(t, dir, testOpts()).Event(event(KindClosed, 4)); err != nil {
			t.Fatalf("a reopen takes appends again: %v", err)
		}
	})

	n4("FailedWriteOrChangedNameBreaksJournal", func(t *testing.T) {
		// A write that fails.
		dir := newDir(t)
		j := mustCreate(t, dir, testOpts())
		_ = j.s.file.Close()
		if err := j.Event(event(KindClosed, 1)); !errors.Is(err, ErrBroken) {
			t.Fatalf("failed write: %v", err)
		}
		if err := j.Event(event(KindClosed, 2)); !errors.Is(err, ErrBroken) {
			t.Fatalf("after: %v", err)
		}
		// A name that no longer points at the open file.
		dir = newDir(t)
		j = mustCreate(t, dir, testOpts())
		path := filepath.Join(dir, FileName)
		if err := os.Rename(path, path+".moved"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := j.Event(event(KindClosed, 1)); !errors.Is(err, ErrBroken) {
			t.Fatalf("replaced name: %v", err)
		}
		if b := fileBytes(t, dir); len(b) != 0 {
			t.Fatalf("the replacement was written to: %q", b)
		}
		// A name that is gone.
		dir = newDir(t)
		j = mustCreate(t, dir, testOpts())
		if err := os.Remove(filepath.Join(dir, FileName)); err != nil {
			t.Fatal(err)
		}
		if err := j.Event(event(KindClosed, 1)); !errors.Is(err, ErrBroken) {
			t.Fatalf("removed name: %v", err)
		}
	})

	n4("ReplayRoundTrip", func(t *testing.T) {
		// One record of every kind: header, run, the 14 desk words,
		// break-glass, admitted and the three outcomes. Closed and reopened,
		// the file replays to equal records and the command states that a
		// restart derives.
		dir := newDir(t)
		o := testOpts()
		j := mustCreate(t, dir, o)
		var want []Record
		add := func(err error, r Record) {
			t.Helper()
			if err != nil {
				t.Fatalf("%s: %v", r.Kind, err)
			}
			want = append(want, r)
		}
		for i, k := range append(DeskKinds(), KindBreakGlass) {
			r := event(k, uint64(i+1))
			add(j.Event(r), r)
		}
		for i, id := range []string{"c-done", "c-notdone", "c-uncertain", "c-pending", "c-recovered"} {
			a := admitted(id, uint64(20+i))
			add(j.Admitted(a), a.record())
		}
		for _, o := range []Outcome{
			{Issuer: testIssuer, ClientID: testClient, CommandID: "c-done", Result: ResultDone},
			{Issuer: testIssuer, ClientID: testClient, CommandID: "c-notdone", Result: ResultNotDone, Reason: "window-closed"},
			{Issuer: testIssuer, ClientID: testClient, CommandID: "c-uncertain", Result: ResultUncertain, Reason: "receipt-deadline"},
			{Issuer: testIssuer, ClientID: testClient, CommandID: "c-recovered", Result: ResultUncertain},
			{Issuer: testIssuer, ClientID: testClient, CommandID: "c-recovered", Result: ResultDone, Reason: "found", LaunchID: "L2"},
		} {
			add(j.Outcome(o), o.record())
		}
		ids := []string{"c-done", "c-notdone", "c-uncertain", "c-pending", "c-recovered"}
		wantStates := map[string]State{
			"c-done": StateDone, "c-notdone": StateNotDone, "c-uncertain": StateUncertain,
			"c-pending": StatePending, "c-recovered": StateDone,
		}
		if got := states(j, ids...); !reflect.DeepEqual(got, wantStates) {
			t.Fatalf("states before the restart: %v", got)
		}
		first := j.Info()
		_ = j.Close()
		j2 := mustOpen(t, dir, o)
		got := records(t, dir)
		// header, run, the records above, and the run of the second open.
		if len(got) != 2+len(want)+1 {
			t.Fatalf("%d records", len(got))
		}
		if got[0].Kind != KindHeader || got[0].JournalID != first.JournalID || got[1].Kind != KindRun || got[1].RunID != first.RunID {
			t.Fatalf("header and run: %+v %+v", got[0], got[1])
		}
		kinds := map[Kind]int{}
		for i, w := range want {
			g := got[2+i]
			if g.N != uint64(3+i) || g.At.IsZero() {
				t.Fatalf("%s: n=%d at=%v", w.Kind, g.N, g.At)
			}
			g.N, g.At = 0, time.Time{}
			if !reflect.DeepEqual(g, w) {
				t.Fatalf("%s:\n got %+v\nwant %+v", w.Kind, g, w)
			}
			kinds[g.Kind]++
		}
		for _, k := range allKinds() {
			if k != KindHeader && k != KindRun && kinds[k] == 0 {
				t.Errorf("no %s record", k)
			}
		}
		if kinds[KindOutcome] != 5 {
			t.Errorf("outcomes: %d", kinds[KindOutcome])
		}
		wantStates["c-pending"] = StateUncertain // admitted in an earlier run with no outcome
		if got := states(j2, ids...); !reflect.DeepEqual(got, wantStates) {
			t.Fatalf("states after the restart: %v", got)
		}
		c, _ := j2.Lookup(testPrincipal, "c-recovered")
		if c.State != StateDone || c.Reason != "found" || c.OutcomeLaunchID != "L2" || c.Admitted != admitted("c-recovered", 24) || c.N != 22 {
			t.Fatalf("recovered command: %+v", c)
		}
		var uncertain []string
		for _, u := range j2.Uncertain() {
			uncertain = append(uncertain, u.CommandID)
		}
		if !reflect.DeepEqual(uncertain, []string{"c-uncertain", "c-pending"}) {
			t.Fatalf("Uncertain: %v", uncertain)
		}
		if info := j2.Info(); info.JournalID != first.JournalID || info.RunID == first.RunID || info.RecoveredBytes != 0 {
			t.Fatalf("info %+v after %+v", info, first)
		}
	})

	n4("RunPerOpen", func(t *testing.T) {
		dir := newDir(t)
		o := testOpts()
		j := mustCreate(t, dir, o)
		rs := records(t, dir)
		if len(rs) != 2 || rs[0].Kind != KindHeader || rs[0].N != 1 || rs[1].Kind != KindRun || rs[1].N != 2 {
			t.Fatalf("Create wrote %+v", rs)
		}
		if rs[0].Format != Format || !hexOK(rs[0].JournalID, 32) || !hexOK(rs[1].RunID, 32) {
			t.Fatalf("header and run: %+v", rs)
		}
		ids := map[string]bool{rs[1].RunID: true}
		_ = j.Close()
		for i := 0; i < 3; i++ {
			j = mustOpen(t, dir, o)
			rs = records(t, dir)
			last := rs[len(rs)-1]
			if len(rs) != 3+i || last.Kind != KindRun || last.N != uint64(3+i) || ids[last.RunID] {
				t.Fatalf("open %d: %d records, last %+v", i, len(rs), last)
			}
			if j.Info().RunID != last.RunID || j.Info().JournalID != rs[0].JournalID {
				t.Fatalf("info %+v", j.Info())
			}
			ids[last.RunID] = true
			_ = j.Close()
		}
	})

	n4("ConcurrentAppendsOrdered", func(t *testing.T) {
		dir := newDir(t)
		o := testOpts()
		j := mustCreate(t, dir, o)
		const workers, each = 16, 25
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < each; i++ {
					if err := j.Event(event(KindClosed, uint64(w*each+i+1))); err != nil {
						t.Error(err)
						return
					}
				}
			}()
		}
		wg.Wait()
		_ = j.Close()
		j2 := mustOpen(t, dir, o) // the replay checks that n has no gap
		seen := map[uint64]bool{}
		rs := records(t, dir)
		for i, r := range rs {
			if r.N != uint64(i+1) {
				t.Fatalf("line %d has n=%d", i+1, r.N)
			}
			if r.Kind == KindClosed {
				seen[r.DeskSeq] = true
			}
		}
		if len(seen) != workers*each || len(rs) != 2+workers*each+1 {
			t.Fatalf("%d distinct events in %d records", len(seen), len(rs))
		}
		_ = j2
	})

	n4("SizeBounds", func(t *testing.T) {
		// An append that would pass MaxSize writes nothing, and the journal
		// stays usable for a record that fits.
		dir := newDir(t)
		line, err := Encode(sample(KindClosed, 3))
		if err != nil {
			t.Fatal(err)
		}
		probe := newDir(t)
		pj := mustCreate(t, probe, testOpts())
		base := int64(len(fileBytes(t, probe)))
		_ = pj.Close()
		o := testOpts()
		o.MaxSize = base + int64(len(line)) + 1
		j := mustCreate(t, dir, o)
		if err := j.Event(event(KindClosed, 1)); err != nil {
			t.Fatal(err)
		}
		size := len(fileBytes(t, dir))
		if err := j.Event(event(KindClosed, 2)); !errors.Is(err, ErrFull) {
			t.Fatalf("past MaxSize: %v", err)
		}
		if got := len(fileBytes(t, dir)); got != size {
			t.Fatalf("a refused append wrote %d bytes", got-size)
		}
		if errors.Is(j.Event(event(KindClosed, 2)), ErrBroken) {
			t.Fatal("ErrFull broke the journal")
		}
		_ = j.Close()
		// A file that is over the bound is corrupt for an Open that has a
		// smaller one.
		small := testOpts()
		small.MaxSize = int64(size) - 1
		if _, err := Open(dir, small); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("Open over MaxSize: %v", err)
		}
		// An over-long record is refused and writes nothing.
		dir = newDir(t)
		o = testOpts()
		o.MaxLine = 400
		j = mustCreate(t, dir, o)
		size = len(fileBytes(t, dir))
		r := event(KindBreakGlass, 0)
		r.Targets = nil
		for i := 0; i < 20; i++ {
			r.Targets = append(r.Targets, TargetLaunch{Target: "lead-" + string(rune('a'+i)), LaunchID: "launch-0123456789"})
		}
		if err := j.Event(r); !errors.Is(err, ErrInvalid) {
			t.Fatalf("over-long record: %v", err)
		}
		if got := len(fileBytes(t, dir)); got != size {
			t.Fatalf("the refused record wrote %d bytes", got-size)
		}
		if err := j.Event(event(KindClosed, 1)); err != nil {
			t.Fatalf("after the refusal: %v", err)
		}
	})

	n4("OptionsChecked", func(t *testing.T) {
		dir := newDir(t)
		o := testOpts()
		for name, mod := range map[string]func(*Options){
			"Now":     func(o *Options) { o.Now = nil },
			"Rand":    func(o *Options) { o.Rand = nil },
			"MaxLine": func(o *Options) { o.MaxLine = 64 },
			"MaxSize": func(o *Options) { o.MaxSize = -1 },
		} {
			bad := o
			mod(&bad)
			_, err := Create(dir, bad)
			if !errors.Is(err, ErrInvalid) || (name == "Now" || name == "Rand") && !bytes.Contains([]byte(err.Error()), []byte("Options."+name)) {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if _, err := os.Stat(filepath.Join(dir, FileName)); !os.IsNotExist(err) {
			t.Fatal("a refused Create left a file")
		}
		// A random reader that runs dry is an error, not a zero ID.
		bad := o
		bad.Rand = bytes.NewReader(make([]byte, 20))
		if _, err := Create(dir, bad); err == nil {
			t.Fatal("Create with a short random reader")
		}
	})
}

// A break-glass window holds stop only, so the journal writes no new
// break-glass record that names anything else. A line an older journal holds
// with send or interrupt is still read, and the journal takes appends after it.
func TestBreakGlassRecordStopOnly(t *testing.T) {
	opsOf := func(ops ...Op) Record {
		r := event(KindBreakGlass, 0)
		r.Ops = ops
		return r
	}
	t.Run("a new record names stop and nothing else", func(t *testing.T) {
		dir := newDir(t)
		j := mustCreate(t, dir, testOpts())
		before := fileBytes(t, dir)
		for name, r := range map[string]Record{
			"send":               opsOf(OpSend),
			"interrupt":          opsOf(OpInterrupt),
			"start":              opsOf(OpStart),
			"stop with send":     opsOf(OpStop, OpSend),
			"send with stop":     opsOf(OpSend, OpStop),
			"stop and interrupt": opsOf(OpStop, OpInterrupt),
			"the sample's three": sample(KindBreakGlass, 0),
			"no operation":       opsOf(),
		} {
			if err := j.Event(r); !errors.Is(err, ErrInvalid) {
				t.Fatalf("%s: %v", name, err)
			}
			if !bytes.Equal(fileBytes(t, dir), before) {
				t.Fatalf("%s: the file changed", name)
			}
		}
		// A refusal leaves the journal usable: the next event is written.
		if err := j.Event(event(KindClosed, 1)); err != nil {
			t.Fatalf("after the refusals: %v", err)
		}
		if err := j.Event(opsOf(OpStop)); err != nil {
			t.Fatalf("stop alone: %v", err)
		}
		var got []Record
		for _, r := range records(t, dir) {
			if r.Kind == KindBreakGlass {
				got = append(got, r)
			}
		}
		if len(got) != 1 || !reflect.DeepEqual(got[0].Ops, []Op{OpStop}) {
			t.Fatalf("break-glass records in the file: %+v", got)
		}
	})

	t.Run("an older line with send and interrupt is still read", func(t *testing.T) {
		dir := newDir(t)
		o := testOpts()
		j := mustCreate(t, dir, o)
		if err := j.Close(); err != nil {
			t.Fatal(err)
		}
		old := sample(KindBreakGlass, uint64(len(records(t, dir))+1))
		if !reflect.DeepEqual(old.Ops, []Op{OpStop, OpSend, OpInterrupt}) {
			t.Fatalf("the older sample names %v", old.Ops)
		}
		line, err := Encode(old)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, dir, append(fileBytes(t, dir), line...))
		j = mustOpen(t, dir, o)
		if err := j.Event(event(KindBreakGlass, 0)); err != nil {
			t.Fatalf("a new event after the older line: %v", err)
		}
		if err := j.Close(); err != nil {
			t.Fatal(err)
		}
		var ops [][]Op
		for _, r := range records(t, dir) {
			if r.Kind == KindBreakGlass {
				ops = append(ops, r.Ops)
			}
		}
		want := [][]Op{{OpStop, OpSend, OpInterrupt}, {OpStop}}
		if !reflect.DeepEqual(ops, want) {
			t.Fatalf("operations read back: %v, want %v", ops, want)
		}
		// The file opens again with both lines in it.
		mustOpen(t, dir, o)
	})
}
