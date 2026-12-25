package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"ataniq/internal/clientapi"
)

// composerEnds are the three ends of a send that met text in the lead's
// composer, with the desk's words for each.
var composerEnds = []struct{ result, reason, words string }{
	{"done", clientapi.SendEarlierRemoved, "sent; an earlier message was still in the composer and was removed"},
	{"not-done", clientapi.SendEarlierRemoved, "not sent: removing an earlier message from the composer; send again"},
	{"not-done", clientapi.SendComposer, "not sent: the composer holds other text; stop and start the lead"},
}

// The three ends have words of their own and every other result and reason
// keeps its words. The three are whole on every screen on which the longest of
// the others is, right after the send and when r reads the receipt.
func TestSendWordsComposer(t *testing.T) {
	type pair struct{ result, reason string }
	want := map[pair]string{}
	reasons := []string{"", clientapi.SendNotReady, clientapi.SendBlocked, clientapi.SendUntested, clientapi.SendTextRefused,
		clientapi.SendDisabled, clientapi.SendComposer, clientapi.SendUnsettled, clientapi.SendEarlierRemoved, "launch-changed", "a-newer-word"}
	for _, reason := range reasons {
		want[pair{"done", reason}] = "sent"
		want[pair{"uncertain", reason}] = "uncertain: look at the view; it is not sent again"
		want[pair{"not-done", reason}] = "not sent"
		want[pair{"another", reason}] = "another"
	}
	const longest = "not sent: an earlier message's outcome is uncertain; look at it first"
	for reason, words := range map[string]string{
		clientapi.SendNotReady:    "not sent: the lead is working or not at its prompt",
		clientapi.SendBlocked:     "not sent: the lead waits on a dialog",
		clientapi.SendUntested:    "not sent: this lead's version takes no messages yet",
		clientapi.SendTextRefused: "not sent: the lead's holder refused this text",
		clientapi.SendDisabled:    "not sent: this lead takes no messages",
		clientapi.SendUnsettled:   longest,
	} {
		want[pair{"not-done", reason}] = words
	}
	for _, e := range composerEnds {
		want[pair{e.result, e.reason}] = e.words
	}
	for p, words := range want {
		if got := deskReceiptResult(clientapi.OpLeadSend, clientapi.LeadReceipt{Result: p.result, Reason: p.reason}); got != words {
			t.Errorf("%s, %q: %q, want %q", p.result, p.reason, got, words)
		}
	}

	// On a narrow screen the words have a row of their own after "lead.send: ",
	// or after "send: " where that is too wide, and the command ID has the next.
	const cols = len("send: " + longest)
	shows := func(t *testing.T, w *controlWorker, words, id string) {
		t.Helper()
		if len(words) > len(longest) {
			t.Errorf("%d columns of words, over the %d of the longest other line", len(words), len(longest))
		}
		rows := w.screen.painted(testRows, cols)
		at := slices.IndexFunc(rows, func(row string) bool { return strings.TrimPrefix(row, "lead.") == "send: "+words })
		if at < 0 || rows[at+1] != id {
			t.Errorf("at %d columns the words or the ID are not whole: %q", cols, rows)
		}
		if line := "lead.send: " + words + " (" + id + ")"; !strings.Contains(w.painted(), line) {
			t.Errorf("no line %q: %s", line, w.painted())
		}
	}
	for _, e := range composerEnds {
		receipt := clientapi.LeadReceipt{Result: e.result, Reason: e.reason}
		t.Run(fmt.Sprint(e.result, " ", e.reason), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, w := composeStart(t)
				f.set(func() { f.sendReceipts = []clientapi.LeadReceipt{receipt} })
				w.compose("hello")
				id := w.screen.send.request.CommandID
				w.press('y')
				shows(t, w, e.words, id)
			})
		})
		t.Run(fmt.Sprint(e.result, " ", e.reason, ", read by r"), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, w := composeStart(t)
				f.set(func() { f.sendReceipts = []clientapi.LeadReceipt{{Result: "uncertain", Reason: "in-progress"}} })
				w.compose("hello")
				id := w.screen.send.request.CommandID
				w.press('y')
				f.set(func() { f.lookupReply = clientapi.Admitted{CommandID: id, Admission: "adm", Receipt: receipt} })
				w.press('r')
				shows(t, w, e.words, id)
			})
		})
	}
}

// Each of the three ends comes from the lead's holder, so the uncertain send
// that this one named is settled and the desk forgets it: the desk's own, and
// one that the daemon named. The draft goes with a message that was sent and
// stays with one that was not.
func TestSendComposerSettles(t *testing.T) {
	for _, e := range composerEnds {
		for _, own := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s %s, own %v", e.result, e.reason, own), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f, w := composeStart(t)
					earlier := clientapi.LeadReceipt{Result: "uncertain", Reason: "send-unproven"}
					if !own {
						earlier = unsettledBy("k1")
					}
					f.set(func() { f.sendReceipts = []clientapi.LeadReceipt{earlier, {Result: e.result, Reason: e.reason}} })
					w.compose("one")
					uncertain := w.screen.send.request.CommandID
					if !own {
						uncertain = "k1"
					}
					w.press('y')
					w.press('m')
					w.screen.compose.input([]byte(" two"))
					w.press(keyReview)
					w.asksAbout(uncertain)
					text := w.screen.send.request.Text
					w.press('y')
					if sent := f.sends(); len(sent) != 2 || sent[1].UncertainID != uncertain || sent[1].Text != text {
						t.Fatalf("sends %v", sent)
					}
					draft := text
					if e.result == "done" {
						draft = ""
					}
					if got := w.screen.draft.Body(); got != draft {
						t.Errorf("draft %q, want %q", got, draft)
					}
					if w.screen.pending != (pendingCommands{}) {
						t.Errorf("%d unresolved, kept %+v", w.screen.pending.count, w.screen.pending.named)
					}
					w.compose("three")
					if named := w.screen.send.uncertain; named != "" {
						t.Errorf("the next confirmation names %q", named)
					}
				})
			})
		}
	}
}
