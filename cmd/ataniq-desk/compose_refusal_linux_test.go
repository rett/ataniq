package main

import (
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/clientapi"
)

// A send that the daemon refused before its admission comes back through the
// desk's client (clientapi.DeskClient, over the fixture's socket) as the
// typed refusal, clientapi.CodeSendRefused with its reason, which is the body
// the daemon's handler answers with (clientapi.SendRefusal). The desk shows
// one line of plain words for it in the place of a send's result, keeps the
// draft, the session and the window, and the next try sends the same draft
// with a new command ID. An admitted send whose answer is lost is still one
// whose outcome is unknown.

// refusedSend is the desk at the compose screen's send, refused for reason:
// it sends "hello" once, holds the refusal's line and what stays, and sends
// the draft again.
func refusedSend(t *testing.T, before int, reason, words string) {
	synctest.Test(t, func(t *testing.T) {
		f, w := composeStart(t)
		for i := range before {
			w.compose("earlier")
			w.press('y')
			if sent := f.sends(); len(sent) != i+1 || !strings.Contains(w.painted(), "lead.send: sent") {
				t.Fatalf("send %d before the refusal: %d sends, %s", i, len(sent), w.painted())
			}
		}
		f.mu.Lock()
		f.sendRefusals = []string{reason}
		f.mu.Unlock()
		const text = "hello"
		w.compose(text)
		first := w.screen.send.request.CommandID
		w.press('y')
		painted := w.painted()
		if w.screen.note != words || !strings.Contains(painted, words) {
			t.Fatalf("note %q, want %q:\n%s", w.screen.note, words, painted)
		}
		if reason != "" && !isSendRefusal(reason) && strings.Contains(painted, reason) {
			t.Fatalf("the daemon's own word %q is shown:\n%s", reason, painted)
		}
		// Nothing was admitted: no unresolved command, the draft stays, and
		// the session and the window go on.
		if w.screen.waiting != "" || w.screen.pending.count != 0 || w.screen.draft.Body() != text {
			t.Fatalf("after the refusal: waiting %q, %d unresolved, draft %q", w.screen.waiting, w.screen.pending.count, w.screen.draft.Body())
		}
		if !w.screen.can(clientapi.OpLeadSend) || !w.screen.can(clientapi.OpLeadStop) {
			t.Fatal("the window's operations are gone after the refusal:", painted)
		}
		w.press('m')
		if d, _, _ := w.screen.compose.state(); d.Body() != text {
			t.Fatalf("draft %q after the refusal", d.Body())
		}
		w.press(keyReview)
		second := w.screen.send.request.CommandID
		if second == first || second == "" {
			t.Fatalf("the next try has command ID %q, the refused one %q", second, first)
		}
		w.press('y')
		sent := f.sends()
		if len(sent) != before+2 || sent[before].CommandID != first || sent[before+1].CommandID != second || sent[before+1].Text != text {
			t.Fatalf("sends %v", sent)
		}
		if !strings.Contains(w.painted(), "lead.send: sent ("+second+")") || w.screen.draft.Body() != "" {
			t.Fatal("the next try was not sent:", w.painted())
		}
	})
}

func isSendRefusal(word string) bool {
	r, ok := clientapi.SendRefusalReason(&clientapi.Error{Code: clientapi.CodeSendRefused, Message: word})
	return ok && r != ""
}

func TestDeskSendRefused(t *testing.T) {
	for _, c := range []struct {
		name, reason, words string
		before              int
	}{
		{"WaiverWithdrawn", clientapi.SendRefusedWaiver, "not sent: the waiver does not permit messages now", 0},
		{"SeventhInAMinute", clientapi.SendRefusedRate, "not sent: six messages a minute at most; send it again later", 6},
		{"LeadEndedSinceTheStatus", clientapi.SendRefusedNotOffered, "not sent: this lead does not take messages now", 0},
		{"NoHomeSession", clientapi.SendRefusedNoSession, "not sent: the home has no session", 0},
		{"WindowEnded", clientapi.SendRefusedWindow, "not sent: no open window allows messages to this lead", 0},
		{"OtherAdmissionRefusal", clientapi.SendRefusedAdmission, "not sent: refused before it was admitted", 0},
		{"WordOfANewerDaemon", "a-newer-word", "not sent: refused before it was admitted", 0},
	} {
		t.Run(c.name, func(t *testing.T) { refusedSend(t, c.before, c.reason, c.words) })
	}

	// Every reason of the list has words of its own; only an admission
	// refusal without a reason of its own has the plain ones.
	t.Run("EveryReasonHasWords", func(t *testing.T) {
		plain := sendRefusedWords("")
		seen := map[string]bool{}
		for _, r := range []string{clientapi.SendRefusedWaiver, clientapi.SendRefusedRate, clientapi.SendRefusedNotOffered,
			clientapi.SendRefusedNoSession, clientapi.SendRefusedWindow, clientapi.SendRefusedAdmission} {
			w := sendRefusedWords(r)
			if !isSendRefusal(r) || !strings.HasPrefix(w, "not sent: ") || seen[w] || (w == plain) != (r == clientapi.SendRefusedAdmission) {
				t.Fatalf("words %q for %q", w, r)
			}
			seen[w] = true
		}
	})

	// An admitted send whose answer the daemon withholds (forbidden after
	// admission) is still unknown: the session ends with the outcome unknown
	// for its command ID, as before.
	t.Run("LostAnswerAfterAdmission", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f, w := composeStart(t)
			f.mu.Lock()
			f.refuseOp = clientapi.OpLeadSend
			f.mu.Unlock()
			w.compose("hello")
			id := w.screen.send.request.CommandID
			w.keys <- deskKey{w.screen, 'y', testRows, testCols, 0}
			for {
				select {
				case err := <-w.done:
					w.stopped = true
					if !errors.Is(err, clientapi.ErrBadResponse) || !strings.Contains(err.Error(), "Outcome unknown for command "+id) {
						t.Fatalf("the session ended with %v, want the outcome unknown for %s", err, id)
					}
					if _, refused := clientapi.SendRefusalReason(err); refused {
						t.Fatalf("a lost answer read as a refusal: %v", err)
					}
					if o := w.outcome.diagnostic(); !strings.Contains(o, "lead.send: Outcome unknown for command "+id) {
						t.Fatalf("diagnostic %q", o)
					}
					return
				case s := <-w.updates:
					if s.submitting != nil {
						s.submitting <- 0
					}
				case <-time.After(5 * time.Second):
					t.Fatal("the session did not end")
				}
			}
		})
	})
}
