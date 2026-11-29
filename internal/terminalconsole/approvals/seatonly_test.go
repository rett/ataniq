package approvals

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"ataniq/internal/approval/card"
	"ataniq/internal/approval/record"
)

// seatCard is a card with a binding digest that has a four-word tag.
func seatCard(id string) card.Card {
	c := testCard(id)
	c.BindingSHA256 = strings.Repeat("ab", 32)
	return c
}

// newRigOver is newRig for a model that reads through over, which wraps the
// fake b: the fake still sees the guard of where it is called from.
func newRigOver(t *testing.T, b *fakeBackend, over Backend, w, h int) *rig {
	clk := &fakeClock{t: t0}
	m := New(Options{
		Backend: over,
		Now:     clk.Now,
		Random:  &seqReader{codes: []string{"7Q4K", "ACDE", "FGHJ", "KLMN"}},
		After: func(d time.Duration, fn func(time.Time) tea.Msg) tea.Cmd {
			return func() tea.Msg { return fn(clk.Now()) }
		},
	})
	r := &rig{t: t, m: m, b: b, clk: clk, w: w, h: h}
	r.run(m.SetSize(w, h))
	r.run(m.Init())
	return r
}

// pressEverything tries every way the view has to reach a decision on the
// open card: sign-off, the confirm field with the right code and with a wrong
// one, and the deny field, each ended with Enter.
func pressEverything(r *rig, code string) {
	r.t.Helper()
	r.key("space")
	r.key("a")
	r.typ(code)
	r.key("enter")
	r.key("a")
	r.typ("ZZZZ")
	r.key("enter")
	r.key("x")
	r.typ("no")
	r.key("enter")
	r.key("x")
	r.key("enter")
	r.key("esc")
}

// TestZeroDecideSeatOnly: over a fake backend wrapped as seat-only, no key of
// the card reaches Decide, not even with the code the card made, and the
// card says where to decide.
func TestZeroDecideSeatOnly(t *testing.T) {
	c := seatCard("p-1")
	b := backendWith(t, []card.Card{c}, nil)
	seat := SeatOnly(b)
	r := newRigOver(t, b, seat, 100, 30)

	r.seen("decide on the seat")
	r.openFirst()
	tag := card.BindingTag(c.BindingSHA256)
	r.seen("decide on the seat: card p-1 (" + tag + "), seat status pending")
	if r.code() != "" {
		t.Fatalf("a confirm code is drawn in a seat-only view:\n%s", r.screen())
	}
	rows := r.rows()
	for _, row := range rows {
		if strings.Contains(row, "[a] approve") || strings.Contains(row, "[x] deny") || strings.Contains(row, "sign off") {
			t.Fatalf("hints offer a decision: %q", row)
		}
	}
	for _, code := range []string{"7Q4K", "ACDE", "ZZZZ"} {
		r.readAll()
		r.signAll()
		pressEverything(r, code)
		r.key("enter")
		r.openFirst()
	}
	if n := len(b.decisions); n != 0 {
		t.Fatalf("%d decisions reached the backend", n)
	}
	if n := seat.Refused(); n != 0 {
		t.Fatalf("the view handed the seat-only backend %d decisions", n)
	}
	if r.m.FieldOpen() {
		t.Fatal("a field is open in a seat-only view")
	}
}

// TestZeroDecideSeatOnlyBackendRefuses holds the wrapper on its own: it never
// says yes, never decides through the wrapped backend, and counts what it
// refused.
func TestZeroDecideSeatOnlyBackendRefuses(t *testing.T) {
	b := newBackend(t)
	b.inCmd = true
	seat := SeatOnly(b)
	if ok, why := seat.Decider(); ok || why != SeatOnlyReason {
		t.Fatalf("Decider with a yes under it = %v, %q", ok, why)
	}
	b.deciderO, b.deciderW = false, "another console holds the decider's place"
	if ok, why := seat.Decider(); ok || why != "another console holds the decider's place" {
		t.Fatalf("Decider with a reason under it = %v, %q", ok, why)
	}
	b.deciderO, b.deciderW = false, ""
	if ok, why := seat.Decider(); ok || why != SeatOnlyReason {
		t.Fatalf("Decider with a no and no reason under it = %v, %q", ok, why)
	}
	out, err := seat.Decide(card.Decision{ID: "p-1", Approve: true})
	if !errors.Is(err, ErrSeatOnly) || out != (card.Outcome{}) {
		t.Fatalf("Decide = %+v, %v", out, err)
	}
	if seat.Refused() != 1 || len(b.decisions) != 0 {
		t.Fatalf("refused %d, backend decisions %d", seat.Refused(), len(b.decisions))
	}
}

// TestZeroDecideLatch: a view that was told once that it is seat-only stays
// so when the backend later says it may decide. It still decides nothing, and
// a decision handed to its command is not sent.
func TestZeroDecideLatch(t *testing.T) {
	b := backendWith(t, []card.Card{seatCard("p-1")}, nil)
	b.deciderO, b.deciderW = false, SeatOnlyReason
	r := newRig(t, b, 100, 30)
	r.openFirst()
	r.seen("decide on the seat: card p-1")

	b.deciderO, b.deciderW = true, ""
	r.run(r.m.Refresh())
	r.seen("decide on the seat: card p-1")
	if r.code() != "" {
		t.Fatal("a code is drawn after the backend changed its answer")
	}
	r.readAll()
	r.signAll()
	pressEverything(r, "7Q4K")
	r.openFirst()
	if len(b.decisions) != 0 {
		t.Fatalf("%d decisions reached the backend", len(b.decisions))
	}

	// A decision that gets as far as the command is not sent either.
	cs := r.m.cs
	if cs == nil {
		t.Fatalf("no card is open:\n%s", r.screen())
	}
	cs.sending = true
	msg := r.m.decideCmd(card.Decision{ID: "p-1", BindingSHA256: cs.c.BindingSHA256, Approve: true})()
	got, ok := msg.(decidedMsg)
	if !ok || !errors.Is(got.err, ErrSeatOnly) {
		t.Fatalf("the command answered %#v", msg)
	}
	if len(b.decisions) != 0 {
		t.Fatal("the command sent a decision")
	}
}

// TestZeroDecideListSaysTheCardAndItsStatus: the list's line names the card
// under the cursor and the status its row has, in the one listing.
func TestZeroDecideListSaysTheCardAndItsStatus(t *testing.T) {
	b := backendWith(t, []card.Card{seatCard("p-1")}, []card.Item{
		{ID: "r-9", State: record.StateDenied, Project: "project-a", Verb: "feature finish"},
	})
	b.deciderO, b.deciderW = false, SeatOnlyReason
	r := newRig(t, b, 100, 30)
	r.seen("decide on the seat: card p-1 (" + card.BindingTag(strings.Repeat("ab", 32)) + "), seat status pending")
	r.notSeen("read-only:")
	r.key("down")
	r.seen("decide on the seat: card r-9, seat status denied")
	// Enter on a recent row opens nothing that can be decided.
	if len(b.decisions) != 0 {
		t.Fatal("a decision was sent from the list")
	}
}

// TestZeroDecideCardStatusIsTheCardsOwn: the status the card's line gives is
// the one of the card as it was read, whatever the listing says of it at that
// moment, so a reference and a status are never taken from two readings.
func TestZeroDecideCardStatusIsTheCardsOwn(t *testing.T) {
	c := seatCard("p-1")
	c.After = card.After{State: record.StateApproved, Line: "decided on the seat"}
	b := backendWith(t, []card.Card{c}, nil)
	// The list says pending for the row, the card says approved.
	b.listing.Pending[0].State = ""
	b.deciderO, b.deciderW = false, SeatOnlyReason
	r := newRig(t, b, 100, 30)
	r.seen("seat status pending")
	r.key("enter")
	r.seen("decide on the seat: card p-1", "seat status approved")
	r.notSeen("seat status pending")
}

// TestZeroDecideLineHoldsNoLeadText: the line names the card and its status
// and holds nothing of the lead's plan or note.
func TestZeroDecideLineHoldsNoLeadText(t *testing.T) {
	c := seatCard("p-1")
	c.Note = card.NewLeadText("SECRET-NOTE-TEXT")
	b := backendWith(t, []card.Card{c}, nil)
	b.deciderO, b.deciderW = false, SeatOnlyReason
	r := newRig(t, b, 100, 30)
	r.openFirst()
	r.bodyHas("SECRET-NOTE-TEXT")
	for _, line := range []string{r.m.seatCardLine(), r.m.seatListLine()} {
		if !strings.HasPrefix(line, SeatOnlyReason) || strings.Contains(line, "SECRET-NOTE-TEXT") || strings.Contains(line, "feature-x") {
			t.Fatalf("the seat line holds more than the card and its status: %q", line)
		}
	}
}
