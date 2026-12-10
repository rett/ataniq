package rbstate

import (
	"bytes"
	"errors"
	"fmt"
	"runtime"
	"testing"

	"ataniq/internal/renderbroker/rbrecord"
)

// WitnessJudge, when set, answers a Witness that holds seed in a witnessd
// journal in a temporary folder and sends every save to it as the broker's
// witness client does, so a save the witness refuses fails. The external
// test package sets it on Linux (judge_linux_test.go): witnessd imports this
// package, so these tests cannot import it.
var WitnessJudge func(t *testing.T, seed []byte) Witness

// errSave is the failure an armed fault injects.
var errSave = errors.New("injected save failure")

// fault fails the save at, counting every save of either domain from the
// one after it was armed (1 for the first). A lost save is applied and then
// answers the failure, as a save whose answer never came back.
type fault struct {
	at, saves int
	lost      bool
}

// decide counts one save and tells whether to apply it and what it answers.
func (f *fault) decide() (apply bool, err error) {
	if f == nil {
		return true, nil
	}
	f.saves++
	if f.saves != f.at {
		return true, nil
	}
	if f.lost {
		return true, fmt.Errorf("%w: the answer was lost", errSave)
	}
	return false, errSave
}

// judged puts the memory's witness under the judge, seeded with the witness
// as it is now. Every later save the memory applies is judged first.
func (m *memory) judged(t *testing.T) {
	t.Helper()
	if WitnessJudge == nil {
		if runtime.GOOS == "linux" {
			t.Fatal("no witness judge: judge_linux_test.go sets it")
		}
		t.Log("no witness judge on this platform: the saves are not judged")
		return
	}
	m.judge = WitnessJudge(t, bytes.Clone(m.witness))
}

// A haltFlow is one write path: the setup before it, the operation that
// writes, the number of saves it makes and, for each save failed or lost,
// what the restart and a later operation answer.
type haltFlow struct {
	name  string
	saves int
	setup func(t *testing.T) *admitEnv
	op    func(t *testing.T, e *admitEnv) Answer
	again func(t *testing.T, e *admitEnv) Answer
	// want is indexed by save (from 1) and lost: the restart's code and
	// receipt count and the later operation's kind and code.
	want map[haltCase]haltWant
}

type haltCase struct {
	save int
	lost bool
}

type haltWant struct {
	restart  rbrecord.Code
	receipts int
	again    string
	code     rbrecord.Code
}

// Finding 1 of the witness re-review: a write that fails once it has sent
// its first witness save takes the broker down, whichever save fails and
// whether the save failed or only its answer was lost. Only a startup brings
// it back, and it resolves what the write left; a later operation then
// works, and the witness (judged by witnessd's rules where available)
// refuses nothing along the way.
func TestWriteFailureTakesBrokerDown(t *testing.T) {
	stopAgain := func(t *testing.T, e *admitEnv) Answer {
		e.tick("2026-12-09T10:05:00Z")
		return e.b.Stop(e.notification(t, "OUTPUT_MISMATCH", nil, nil))
	}
	releaseSetup := func(t *testing.T) *admitEnv {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.quarantine(t, "STORE_STALE", corrupt)
		e.tick("2026-12-09T10:02:00Z")
		return e
	}
	var releaseWire []byte
	release := func(t *testing.T, e *admitEnv) Answer {
		if releaseWire == nil {
			releaseWire = sealRelease(t, e.k1, e.releaseRecord(t))
		}
		return e.b.Release(releaseWire)
	}
	changed := func(t *testing.T, e *admitEnv) Answer {
		c := cloneConfig(e.storeConfig(t))
		c.Limits.HistoryPage = 50
		return e.b.Operator(configChange(t, c))
	}
	flows := []haltFlow{
		{
			name: "the three-step write", saves: 3,
			setup: func(t *testing.T) *admitEnv { return newAdmitEnv(t, nil) },
			op: func(t *testing.T, e *admitEnv) Answer {
				return e.b.Stop(e.notification(t, "OUTPUT_MISMATCH", nil, nil))
			},
			again: stopAgain,
			want: map[haltCase]haltWant{
				// The store never took the entry: the startup rolls the
				// prepared summary back, and the stop is new again.
				{1, false}: {"", 0, "receipt", rbrecord.QargiStop},
				{1, true}:  {"", 0, "receipt", rbrecord.QargiStop},
				{2, false}: {"", 0, "receipt", rbrecord.QargiStop},
				// The store took it: the startup marks it committed, and the
				// same stop only binds the new notification.
				{2, true}:  {"", 0, "stored", ""},
				{3, false}: {"", 0, "stored", ""},
				{3, true}:  {"", 0, "stored", ""},
			},
		},
		{
			name: "the release's phases", saves: 3,
			setup: func(t *testing.T) *admitEnv { releaseWire = nil; return releaseSetup(t) },
			op:    release,
			again: release,
			want: map[haltCase]haltWant{
				// The release never reached the store: the startup drops it,
				// the quarantine holds, and the release applies again.
				{1, false}: {rbrecord.Quarantined, 0, "receipt", rbrecord.OwnerReleased},
				{1, true}:  {rbrecord.Quarantined, 0, "receipt", rbrecord.OwnerReleased},
				{2, false}: {rbrecord.Quarantined, 0, "receipt", rbrecord.OwnerReleased},
				// The store took it: the startup completes it, and the
				// record replays.
				{2, true}:  {"", 0, "stored", ""},
				{3, false}: {"", 0, "stored", ""},
				{3, true}:  {"", 0, "stored", ""},
			},
		},
		{
			name: "the successor's binding", saves: 2,
			setup: frozenPredecessor,
			op: func(t *testing.T, e *admitEnv) Answer {
				return e.b.Register(e.successor(t, "renv-s", spentSoFar, nil))
			},
			again: func(t *testing.T, e *admitEnv) Answer {
				return e.b.Register(e.successor(t, "renv-t", spentSoFar, nil))
			},
			want: map[haltCase]haltWant{
				// Nothing was bound: another successor retires renv-a.
				{1, false}: {rbrecord.Quarantined, 0, "ack", ""},
				// renv-s is bound with no store entry: stranded, so another
				// successor replaces it (vector 66i).
				{1, true}:  {rbrecord.Quarantined, 0, "ack", ""},
				{2, false}: {rbrecord.Quarantined, 0, "ack", ""},
				// renv-s is live: another successor conflicts.
				{2, true}: {rbrecord.Quarantined, 0, "error", rbrecord.SuccessorConflict},
			},
		},
		{
			name: "the startup's recovery", saves: 4,
			setup: func(t *testing.T) *admitEnv {
				e := newAdmitEnv(t, nil)
				e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
				e.b.Crash()
				return e
			},
			op:    func(t *testing.T, e *admitEnv) Answer { return e.b.Restart() },
			again: stopAgain,
			want: map[haltCase]haltWant{
				// The generation, the prepared recovery and the store: the
				// recovery receipt is owed again.
				{1, false}: {"", 1, "receipt", rbrecord.QargiStop},
				{1, true}:  {"", 1, "receipt", rbrecord.QargiStop},
				{2, false}: {"", 1, "receipt", rbrecord.QargiStop},
				{2, true}:  {"", 1, "receipt", rbrecord.QargiStop},
				{3, false}: {"", 1, "receipt", rbrecord.QargiStop},
				// The store holds the recovery: nothing is owed.
				{3, true}:  {"", 0, "receipt", rbrecord.QargiStop},
				{4, false}: {"", 0, "receipt", rbrecord.QargiStop},
				{4, true}:  {"", 0, "receipt", rbrecord.QargiStop},
			},
		},
		{
			name: "a change that names no envelope", saves: 2,
			setup: func(t *testing.T) *admitEnv { return newAdmitEnv(t, nil) },
			op:    changed,
			again: changed,
			want: map[haltCase]haltWant{
				{1, false}: {"", 0, "ok", ""},
				// The witness holds the new policy and the store does not:
				// the startup defers, and the same change restores
				// agreement.
				{1, true}:  {rbrecord.StoreStale, 0, "ok", ""},
				{2, false}: {rbrecord.StoreStale, 0, "ok", ""},
				{2, true}:  {"", 0, "ok", ""},
			},
		},
	}
	for _, f := range flows {
		for save := 1; save <= f.saves; save++ {
			for _, lost := range []bool{false, true} {
				c := haltCase{save, lost}
				name := fmt.Sprintf("%s/save %d failed", f.name, save)
				if lost {
					name = fmt.Sprintf("%s/save %d lost its answer", f.name, save)
				}
				t.Run(name, func(t *testing.T) {
					w, ok := f.want[c]
					if !ok {
						t.Fatal("no expectation")
					}
					e := f.setup(t)
					e.m.judged(t)
					e.m.fault = &fault{at: save, lost: lost}
					a := f.op(t, e)
					if e.m.fault.saves < save {
						t.Fatalf("the operation made %d saves, want at least %d", e.m.fault.saves, save)
					}
					e.m.fault = nil
					if code(a) != rbrecord.BrokerDown || !errors.Is(a.Err, errSave) {
						t.Fatalf("the failed write answered %s %q (%v), want BROKER_DOWN", a.Kind, code(a), a.Err)
					}
					if !e.b.Down() {
						t.Fatal("the broker serves after a write failed past its witness save")
					}
					before := e.domains()
					if a := e.b.Status(e.gateRequest(t, "render-status/1", map[string]any{"attempt_id": "att-1",
						"known_head": nil}), false); code(a) != rbrecord.BrokerDown {
						t.Fatalf("a down broker answered %s %q", a.Kind, code(a))
					}
					if !bytes.Equal(before, e.domains()) {
						t.Fatal("a down broker wrote")
					}
					r := e.b.Restart()
					if r.Kind != "recovered" || code(r) != w.restart || len(r.Receipts) != w.receipts || e.b.Down() {
						t.Fatalf("the restart answered %s %q with %d receipts (%v), want recovered %q with %d",
							r.Kind, code(r), len(r.Receipts), r.Err, w.restart, w.receipts)
					}
					again := f.again(t, e)
					if again.Kind != w.again || code(again) != w.code {
						t.Fatalf("the later operation answered %s %q (%v), want %s %q",
							again.Kind, code(again), again.Err, w.again, w.code)
					}
					if len(e.m.refused) > 0 {
						t.Fatalf("the witness refused: %v", e.m.refused)
					}
					if e.m.judge != nil {
						if held, err := e.m.judge.LoadWitness(); err != nil || !bytes.Equal(held, e.m.witness) {
							t.Fatalf("the judge does not hold the memory's witness: %v", err)
						}
					}
				})
			}
		}
	}
}
