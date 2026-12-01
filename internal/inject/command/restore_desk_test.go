package command

import (
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// copyRecords copies records deep enough to change them.
func copyRecords(rs []Record) []Record {
	out := append([]Record(nil), rs...)
	for i := range out {
		if out[i].Desk != nil {
			d := *out[i].Desk
			out[i].Desk = &d
		}
	}
	return out
}

// wantRestoreError requires RestoreDesk to refuse the records at seq.
func wantDeskRestoreError(t *testing.T, name string, recs []Record, seq uint64) {
	t.Helper()
	_, err := RestoreDesk(testLimits(), &fakeJournal{}, recs, DeskParts{Gate: &fakeGate{}, Texts: newTexts()}, at(48*time.Hour))
	var re *RestoreError
	if !errors.As(err, &re) || re.Seq != seq {
		t.Errorf("%s: error %v, want a *RestoreError at record %d", name, err, seq)
	}
}

func init() {
	n4("UncertainDeskNotResent", func(t *testing.T) {
		r := newDesk(t)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		mustBegin(t, r.m, leadA, at(1))
		mustFence(t, r.m, "d1", WrittenPaste, OutcomeNotSubmitted, at(2))
		before, n := snap(r.m), len(r.j.recs)
		_, err := r.m.Resolve(Resolution{ID: "d1", Decision: DecisionResend, Operator: "alice", NewID: "d1b"}, at(3))
		wantRefusal(t, err, ReasonDeskNoResend)
		sameSnap(t, "a refused resend", before, snap(r.m))
		if len(r.j.recs) != n {
			t.Fatal("a refused resend was journaled")
		}
		if _, err := r.m.Resolve(Resolution{ID: "d1", Decision: DecisionDrop, Operator: "alice"}, at(4)); err != nil {
			t.Fatal(err)
		}
		wantState(t, r.m, "d1", StateResolved)
		if _, ok := r.texts.m["d1"]; ok {
			t.Fatal("the text of a dropped send is kept")
		}
	})

	n4("TextRemovalRetried", func(t *testing.T) {
		r := newDesk(t)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		submitted(t, r.m, leadA, at(1))
		r.texts.removeErr = errStore
		if err := r.m.ConfirmDelivery("d1", "file:1", at(2)); err != nil {
			t.Fatalf("a failed removal undid the delivery: %v", err)
		}
		wantState(t, r.m, "d1", StateDelivered)
		if got := r.m.View().TextsLeft; !reflect.DeepEqual(got, []string{"d1"}) {
			t.Fatalf("TextsLeft %v", got)
		}
		if _, err := r.m.Tick(at(3)); err != nil {
			t.Fatal(err)
		}
		if len(r.m.View().TextsLeft) != 1 {
			t.Fatal("a removal that failed again left the set")
		}
		r.texts.removeErr = nil
		n := len(r.j.recs)
		if recs, err := r.m.Tick(at(4)); err != nil || len(recs) != 0 || len(r.j.recs) != n {
			t.Fatalf("Tick wrote %v, %v", recs, err)
		}
		if _, ok := r.texts.m["d1"]; ok || len(r.m.View().TextsLeft) != 0 {
			t.Fatal("Tick did not remove the text")
		}
	})

	n4("RestoreSweepsOrphanTexts", func(t *testing.T) {
		r := newDesk(t)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		r.send(t, "d2", deskP, 1, leadB, Turn{}, at(1))
		submitted(t, r.m, leadB, at(2))
		if err := r.m.ConfirmDelivery("d2", "file:2", at(3)); err != nil {
			t.Fatal(err)
		}
		r.send(t, "d3", deskP, 1, leadB, Turn{}, at(4))
		mustBegin(t, r.m, leadB, at(5))
		mustFence(t, r.m, "d3", WrittenUnknown, OutcomeDied, at(6))
		r.texts.m["d2"] = "an orphan of an ended send"
		r.texts.m["zz"] = "an orphan of no command"
		r.restore(t, at(time.Hour))
		ids, _ := r.texts.List()
		if !reflect.DeepEqual(ids, []string{"d1", "d3"}) {
			t.Fatalf("texts after the restore: %v", ids)
		}
		r.texts.listErr = errStore
		if _, err := RestoreDesk(testLimits(), &fakeJournal{}, r.j.recs, DeskParts{Gate: r.gate, Texts: r.texts}, at(time.Hour)); !errors.Is(err, errStore) {
			t.Fatalf("a failing List: %v", err)
		}
	})

	n4("TamperedTextIsLost", func(t *testing.T) {
		r := newDesk(t)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		adm := r.send(t, "d2", deskP, 1, leadA, Turn{}, at(1))
		r.texts.m["d1"] = strings.Replace(r.texts.m["d1"], "body", "bodx", 1)
		_, err := r.m.BeginDispatch(leadA, at(2))
		if ref := wantRefusal(t, err, ReasonTextLost); ref.CommandID != "d1" {
			t.Fatalf("refusal names %q", ref.CommandID)
		}
		if c, _ := r.m.Command("d1"); c.State != StateResolved || c.Reason != ReasonTextLost {
			t.Fatalf("d1 is %s %s", c.State, c.Reason)
		}
		if _, ok := r.texts.m["d1"]; ok {
			t.Fatal("the changed text is kept")
		}
		d := mustBegin(t, r.m, leadA, at(3))
		if d.ID != "d2" || d.Text != adm.Text {
			t.Fatalf("dispatched %+v", d)
		}
		r2 := newDesk(t)
		r2.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		r2.texts.getErr = errStore
		before, n := snap(r2.m), len(r2.j.recs)
		if _, err := r2.m.BeginDispatch(leadA, at(1)); !errors.Is(err, errStore) {
			t.Fatalf("a failing store: %v", err)
		}
		sameSnap(t, "a failing store", before, snap(r2.m))
		if len(r2.j.recs) != n {
			t.Fatal("a failing store wrote a record")
		}
	})

	n4("ImportsStdlibOnly", func(t *testing.T) {
		files, err := filepath.Glob("*.go")
		if err != nil {
			t.Fatal(err)
		}
		checked := 0
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(src), "//go:build") || strings.Contains(string(src), "// +build") {
				t.Errorf("%s has a build constraint", f)
			}
			af, err := parser.ParseFile(token.NewFileSet(), f, src, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range af.Imports {
				path, _ := strconv.Unquote(imp.Path.Value)
				first, _, _ := strings.Cut(path, "/")
				switch {
				case strings.Contains(first, "."), first == "ataniq":
					t.Errorf("%s imports %s, not the standard library", f, path)
				case path == "os" || path == "os/exec" || path == "net" || path == "syscall" || path == "unsafe" || path == "plugin":
					t.Errorf("%s imports %s", f, path)
				}
			}
			checked++
		}
		if checked == 0 {
			t.Fatal("no file was checked")
		}
	})
	n4("RestoreRefusesBadDeskRecords", func(t *testing.T) {
		r := newDesk(t)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))             // 1, 2
		mustSubmit(t, r.m, "m1", Supervisor(), leadA, at(1))        // 3, 4
		r.send(t, "d2", deskP, 1, leadB, Turn{}, at(2))             // 5, 6
		mustBegin(t, r.m, leadB, at(3))                             // 7
		mustFence(t, r.m, "d2", WrittenUnknown, OutcomeDied, at(4)) // 8
		base := r.j.recs
		next := func(rec Record) []Record {
			rec.Seq = uint64(len(base) + 1)
			return append(copyRecords(base), rec)
		}
		resend := Record{
			At: at(5), ID: "d2b", Target: "lead:b", Sender: "ataniq", Kind: "send", To: StateQueued,
			Reason: ReasonOperatorResend, EvidenceKind: EvidenceOwnerDecision, Evidence: string(DecisionResend),
			Operator: "alice", Of: "d2", Text: RenderText("d2b", Daemon(), "send", "desk body d2"),
		}
		lost := Record{At: at(5), ID: "m1", Target: "lead:a", Sender: "supervisor", Kind: "note", From: StateQueued, To: StateResolved, Reason: ReasonTextLost}
		for _, c := range []struct {
			name string
			mod  func([]Record) []Record
			seq  uint64
		}{
			{"form 1 about a desk send", func(rs []Record) []Record { rs[1].V = 0; return rs }, 2},
			{"form 2 about another command", func(rs []Record) []Record { rs[3].V = 2; return rs }, 4},
			{"form 2 creation without a binding", func(rs []Record) []Record { rs[2].V = 2; return rs }, 3},
			{"form 3", func(rs []Record) []Record { rs[0].V = 3; return rs }, 1},
			{"text on a desk creation", func(rs []Record) []Record { rs[0].Text = "x"; return rs }, 1},
			{"desk member on a transition", func(rs []Record) []Record { rs[1].Desk = rs[0].Desk; return rs }, 2},
			{"epoch 0", func(rs []Record) []Record { rs[0].Desk.Epoch = 0; return rs }, 1},
			{"no digest", func(rs []Record) []Record { rs[0].Desk.Digest = "ab"; return rs }, 1},
			{"size over the cap", func(rs []Record) []Record { rs[0].Desk.Size = 5000; return rs }, 1},
			{"desk send from the supervisor", func(rs []Record) []Record { rs[0].Sender = "supervisor"; return rs }, 1},
			{"bad binding refusal of form 1", func(rs []Record) []Record {
				return append(rs, Record{Seq: 9, At: at(5), ID: "x", To: StateRefused, Reason: ReasonBadBinding})
			}, 9},
			{"resend of a desk send", func([]Record) []Record { return next(resend) }, 9},
			{"text lost of another command", func([]Record) []Record { return next(lost) }, 9},
			{"a hold word on another command", func([]Record) []Record {
				return next(Record{At: at(5), ID: "m1", Target: "lead:a", Sender: "supervisor", Kind: "note", From: StateQueued, To: StateHeld, Reason: ReasonWindowClosed})
			}, 9},
			{"held from dispatching", func(rs []Record) []Record {
				rs[7].To, rs[7].Reason, rs[7].Detail, rs[7].EvidenceKind, rs[7].Evidence = StateHeld, ReasonWindowClosed, "", "", ""
				return rs
			}, 8},
			{"held for no reason of the nine", func([]Record) []Record {
				return next(Record{V: 2, At: at(5), ID: "d1", Target: "lead:a", Sender: "ataniq", Kind: "send", From: StateQueued, To: StateHeld, Reason: ReasonNotIdle})
			}, 9},
			{"an expiry of a queued send", func([]Record) []Record {
				return next(Record{V: 2, At: at(5), ID: "d1", Target: "lead:a", Sender: "ataniq", Kind: "send", From: StateQueued, To: StateResolved, Reason: ReasonHeldExpired})
			}, 9},
		} {
			wantDeskRestoreError(t, c.name, c.mod(copyRecords(base)), c.seq)
		}
		// A release the live machine could not write: by another principal,
		// or of a window-end hold at the same epoch.
		held := Record{V: 2, At: at(5), ID: "d1", Target: "lead:a", Sender: "ataniq", Kind: "send", From: StateQueued, To: StateHeld, Reason: ReasonWindowClosed}
		release := func(p DeskPrincipal, epoch uint64) []Record {
			rel := Record{
				V: 2, Type: RecordHeldRelease, At: at(6), ID: "d1", Target: "lead:a", Sender: "ataniq", Kind: "send",
				From: StateHeld, To: StateResolved, Reason: ReasonOperatorResend, Detail: "released as d1r",
				EvidenceKind: EvidenceOwnerDecision, Evidence: releasedEvidence, Operator: "alice", Replacement: "d1r",
				Desk: deskRecord(bind(p, epoch, leadA, "d1r"), RenderText("d1r", Daemon(), "send", "desk body d1")),
			}
			rs := next(held)
			rel.Seq = uint64(len(rs) + 1)
			return append(rs, rel)
		}
		wantDeskRestoreError(t, "a release by another principal", release(otherP, 2), 10)
		wantDeskRestoreError(t, "a release of a window-end hold at the same epoch", release(deskP, 1), 10)
		if _, err := RestoreDesk(testLimits(), &fakeJournal{}, release(deskP, 2), DeskParts{Gate: r.gate, Texts: newTexts()}, at(time.Hour)); err != nil {
			t.Fatalf("a good release: %v", err)
		}
		if _, err := RestoreDesk(testLimits(), &fakeJournal{}, base, DeskParts{Gate: r.gate, Texts: r.texts.copy()}, at(time.Hour)); err != nil {
			t.Fatalf("the journal itself: %v", err)
		}
	})
}
