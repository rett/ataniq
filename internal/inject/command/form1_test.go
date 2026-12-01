package command

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// form1Fixture is a journal written by the machine before desk sends existed:
// every record kind of the first record form, one JSON object per line.
const form1Fixture = "testdata/journal-form1.jsonl"

// form1Scenario drives a machine through every kind of record of the first
// form: a refusal at admission, accepted, queued, dispatching, a not-idle
// requeue, Enter, delivered, uncertain, a late note, a resend with its "of"
// and "replacement", a queue hold, a withdrawal, a release, a refusal after
// admission and an operator drop. It ends with no command accepted or
// dispatching, so a restore at any later time writes nothing.
func form1Scenario(t *testing.T, m *Machine) {
	t.Helper()
	n := 0
	now := func() time.Time { n++; return at(time.Duration(n) * 5 * time.Second) }
	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	fence := func(id string, w Written, o FenceOutcome) {
		t.Helper()
		_, err := m.RecordFence(id, FenceResult{Written: w, Outcome: o, Readings: "readings " + string(o)}, now())
		must("fence "+id, err)
	}
	begin := func(target Target) {
		t.Helper()
		_, err := m.BeginDispatch(target, now())
		must("begin "+target.String(), err)
	}
	submit := func(id string, from Sender, to Target) {
		t.Helper()
		_, err := m.Submit(msg(id, from, to), now())
		must("submit "+id, err)
	}

	if _, err := m.Submit(msg("f0", Supervisor(), SupervisorTarget()), now()); err == nil {
		t.Fatal("supervisor to supervisor was admitted")
	}
	submit("f1", Daemon(), leadA)
	submit("f2", Supervisor(), leadA)
	submit("f3", Daemon(), leadA)
	begin(leadA)
	fence("f1", WrittenNothing, OutcomeNotIdle)
	begin(leadA)
	fence("f1", WrittenPasteAndEnter, OutcomeSubmitted)
	must("confirm f1", m.ConfirmDelivery("f1", "file:f1:10", now()))
	begin(leadA)
	fence("f2", WrittenPaste, OutcomeNotSubmitted)
	must("late f2", m.ConfirmDelivery("f2", "file:f2:20", now()))
	_, err := m.Resolve(Resolution{ID: "f2", Decision: DecisionResend, Operator: "alice", NewID: "f2b", Note: "again", SeenLate: 1}, now())
	must("resend f2", err)
	must("late f2 after resend", m.ConfirmDelivery("f2", "file:f2:30", now()))
	must("withdraw f2b", m.Withdraw("f2b", "bob", now()))
	must("release", m.ReleaseHold(leadA, "alice", seenOf(m, leadA), now()))
	begin(leadA)
	fence("f3", WrittenNothing, OutcomeRefusedText)
	submit("f4", Daemon(), leadB)
	begin(leadB)
	fence("f4", WrittenUnknown, OutcomeDied)
	_, err = m.Resolve(Resolution{ID: "f4", Decision: DecisionDrop, Operator: "alice"}, now())
	must("drop f4", err)
}

// encodeLines encodes each record with json.Marshal, one per line.
func encodeLines(t *testing.T, recs []Record) []byte {
	t.Helper()
	var b bytes.Buffer
	for _, r := range recs {
		line, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	return b.Bytes()
}

// readForm1 reads the fixture: each line decoded with DisallowUnknownFields,
// and each line's bytes.
func readForm1(t *testing.T) ([]Record, [][]byte) {
	t.Helper()
	b, err := os.ReadFile(form1Fixture)
	if err != nil {
		t.Fatal(err)
	}
	var recs []Record
	var lines [][]byte
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := append([]byte(nil), sc.Bytes()...)
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		var r Record
		if err := dec.Decode(&r); err != nil {
			t.Fatalf("line %d: %v", len(recs)+1, err)
		}
		recs = append(recs, r)
		lines = append(lines, line)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if len(recs) < 15 {
		t.Fatalf("the fixture has %d records", len(recs))
	}
	return recs, lines
}

// liveForm1 runs the scenario on a new machine.
func liveForm1(t *testing.T) (*Machine, *fakeJournal) {
	t.Helper()
	m, j := newTest(t)
	form1Scenario(t, m)
	return m, j
}

func init() {
	// A journal of the first form, written by the code before desk sends,
	// decodes, re-encodes byte for byte and restores to what the live run had.
	n4("OldRecordFormReplays", func(t *testing.T) {
		recs, lines := readForm1(t)
		for i, r := range recs {
			again, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(again, lines[i]) {
				t.Fatalf("line %d does not re-encode:\n%s\n%s", i+1, lines[i], again)
			}
		}
		live, _ := liveForm1(t)
		end := recs[len(recs)-1].At.Add(time.Hour)
		j := &fakeJournal{}
		r, err := Restore(testLimits(), j, recs, end)
		if err != nil {
			t.Fatal(err)
		}
		sameSnap(t, "restore of the form-1 fixture", snap(live), snap(r))
		if len(j.recs) != 0 {
			t.Fatalf("the restore wrote %d records", len(j.recs))
		}
		rd, err := RestoreDesk(testLimits(), j, recs, DeskParts{Gate: &fakeGate{}, Texts: newTexts()}, end)
		if err != nil {
			t.Fatal(err)
		}
		sameSnap(t, "desk restore of the form-1 fixture", snap(live), snap(rd))
		if len(j.recs) != 0 {
			t.Fatalf("the desk restore wrote %d records", len(j.recs))
		}
		// A v 2 inserted into one record of the old form fails both restores.
		for _, k := range []int{1, 5, 17} {
			bad := strings.Replace(string(lines[k]), `{"seq":`+strconv.Itoa(k+1)+`,`, `{"seq":`+strconv.Itoa(k+1)+`,"v":2,`, 1)
			var rec Record
			if err := json.Unmarshal([]byte(bad), &rec); err != nil || rec.V != 2 {
				t.Fatalf("line %d with v 2: %v", k+1, err)
			}
			changed := append([]Record(nil), recs...)
			changed[k] = rec
			var re *RestoreError
			if _, err := Restore(testLimits(), &fakeJournal{}, changed, end); !errors.As(err, &re) || re.Seq != uint64(k+1) {
				t.Errorf("Restore with v 2 on record %d: %v", k+1, err)
			}
			if _, err := RestoreDesk(testLimits(), &fakeJournal{}, changed, DeskParts{Gate: &fakeGate{}, Texts: newTexts()}, end); !errors.As(err, &re) || re.Seq != uint64(k+1) {
				t.Errorf("RestoreDesk with v 2 on record %d: %v", k+1, err)
			}
		}
	})

	// The scenario that wrote the fixture writes exactly its bytes.
	n4("NonDeskRecordsUnchanged", func(t *testing.T) {
		_, j := liveForm1(t)
		want, err := os.ReadFile(form1Fixture)
		if err != nil {
			t.Fatal(err)
		}
		if got := encodeLines(t, j.recs); !bytes.Equal(got, want) {
			t.Fatalf("the scenario writes other bytes than the fixture:\n%s", got)
		}
	})
}
