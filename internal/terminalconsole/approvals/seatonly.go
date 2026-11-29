package approvals

import (
	"errors"
	"sync/atomic"

	"ataniq/internal/approval/card"
	"ataniq/internal/approval/record"
)

// SeatOnlyReason is the reason a backend gives, with Decider's answer false,
// to say that this console is never a decider: decisions are made on the seat
// and nowhere else. A view that is told it once never offers a decision again
// for as long as it lives, whatever a later answer says, and its lines name
// the card and the seat's status of it.
const SeatOnlyReason = "decide on the seat"

// ErrSeatOnly is the error of a decision that a seat-only backend refused. A
// view never sends one; the error is for any other caller.
var ErrSeatOnly = errors.New("decide on the seat")

// SeatOnlyBackend is a [Backend] that reads through the backend it wraps and
// decides nothing: Decider never says yes, and Decide refuses [ErrSeatOnly]
// without calling the wrapped backend. Every other method is the wrapped
// backend's. The wrapped backend is the embedded field.
type SeatOnlyBackend struct {
	Backend
	refused atomic.Int64
}

var _ Backend = (*SeatOnlyBackend)(nil)

// SeatOnly returns b as a backend that never decides.
func SeatOnly(b Backend) *SeatOnlyBackend { return &SeatOnlyBackend{Backend: b} }

// Decider says that this console may not decide. The reason is the wrapped
// backend's when it has one of its own (the daemon cannot be reached, it has
// no owner channel, another console holds the place), so that the view says
// what is wrong; otherwise it is [SeatOnlyReason]. The wrapped backend's yes
// is never passed on.
func (s *SeatOnlyBackend) Decider() (bool, string) {
	if ok, why := s.Backend.Decider(); !ok && why != "" {
		return false, why
	}
	return false, SeatOnlyReason
}

// Decide refuses and counts the decision. The wrapped backend is not called.
func (s *SeatOnlyBackend) Decide(card.Decision) (card.Outcome, error) {
	s.refused.Add(1)
	return card.Outcome{}, ErrSeatOnly
}

// Refused returns how many decisions were handed to Decide and refused.
func (s *SeatOnlyBackend) Refused() int64 { return s.refused.Load() }

// seatListLine is the list's line when the console is seat-only: the card
// under the cursor and the status the listing gives it, both from the one
// listing the rows were drawn from.
func (m *Model) seatListLine() string {
	if m.cursor >= 0 && m.cursor < len(m.items) {
		it := m.items[m.cursor]
		return seatLine(it.ID, it.BindingSHA256, it.State)
	}
	return SeatOnlyReason + ": this console reads cards and decides none"
}

// seatCardLine is the open card's line when the console is seat-only: its
// reference and the status, both taken from the card as it was last read, so
// that what the line says is the revision the card shows.
func (m *Model) seatCardLine() string {
	cs := m.cs
	if cs == nil {
		return SeatOnlyReason
	}
	id := cs.c.Title.ID
	if id == "" {
		id = cs.id
	}
	return seatLine(id, cs.c.BindingSHA256, cs.c.After.State)
}

// seatLine words the refusal: the card's reference, its four-word tag when it
// has one, and its status on the seat. It holds nothing a lead wrote.
func seatLine(id, bindingSHA256 string, st record.State) string {
	s := SeatOnlyReason + ": card " + clipRunes(id, 64)
	if tag := card.BindingTag(bindingSHA256); tag != "" {
		s += " (" + tag + ")"
	}
	status := string(st)
	if st == "" {
		status = string(record.StatePending)
	}
	return s + ", seat status " + clipRunes(status, 32)
}

// clipRunes returns the first n runes of s.
func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
