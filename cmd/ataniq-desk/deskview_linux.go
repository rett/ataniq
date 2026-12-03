package main

import (
	"ataniq/internal/clientapi"
	"ataniq/internal/viewwire"
)

// deriveView is the one place that decides what the desk screen shows and
// offers. The renderer (the header, the comparison code line and the key
// hints), the key handler (which keys act) and the selection keys all read
// its answer, so no two of them can disagree about one state. It is a pure
// function of viewInput, which is the whole of the state that matters: what
// the daemon offers, what the last status read showed, what the desk holds
// of its own request, card and start card, and which row is selected.
//
// Fail closed. Every enumeration below has the restrictive value as its zero
// value, and a value the function does not know is read as that value:
//
//   - A status that is unreadable or unknown (the daemon refused the read, hello
//     does not offer it, there is no row, or the value is not one of the
//     known) shows no window state and no comparison code, and offers none of
//     the keys that could open or start anything: no window request, no start
//     request, no start and no stop. It keeps only the keys that cannot: the
//     read-only view, the brake-stop (it needs a recorded launch and a known
//     coordinator count, and only stops), the close of the window or request
//     the desk holds, and the lock. Each of them is offered only as far as the
//     daemon offers it.
//   - A request the desk holds that is not known to have ended may still
//     exist: the close stays offered, no second request is offered, and the
//     selection is pinned.
//   - A card the desk holds that is not live is never shown.
//
// The zero viewInput offers nothing, shows no code and cannot navigate.
func deriveView(in viewInput) deskView {
	status := in.Status
	switch status {
	case statusNone, statusPending, statusOpen, statusOpenPending, statusForeign, statusDenied:
	default:
		status = statusUnreadable
	}
	if !in.RowPresent {
		status = statusUnreadable
	}
	readable := status != statusUnreadable
	held := in.Request != requestNone
	pending := status == statusPending || status == statusOpenPending
	// ours is a window this connection requested, read from a status that
	// can be trusted. in.Epoch alone is only what the desk remembers.
	ours := readable && in.Epoch != 0 && (status == statusOpen || status == statusOpenPending)
	cardHeld := in.Card != cardNone
	cardLive := in.Card == cardLive
	offered := in.Offered

	v := deskView{
		Ops: deskOps{
			View: offered.View && in.HasLaunch,
			Lock: offered.Lock && !in.Locked,
			// A request or window may exist while the desk cannot read it.
			Close: offered.Close && (held || in.Epoch != 0),
			Brake: offered.Brake && in.Count >= 0 && in.HasLaunch,
			// Only from a status that shows nothing pending and nothing open,
			// and while the desk holds no request of its own.
			Request:      offered.Request && status == statusNone && !held && !cardHeld && !in.StaleFirst && in.Epoch == 0 && !in.Locked,
			StartRequest: offered.StartRequest && ours && !cardHeld && !in.StartCard && !pending,
			Start:        offered.Start && ours && in.StartCard && !cardHeld,
			Stop:         offered.Stop && ours && in.Count >= 0 && in.HasLaunch,
		},
		// The comparison code of a card, only for one that is live and that
		// the status shows pending (the desk updates the status when it
		// raises a card).
		Code: readable && pending && cardLive && !in.Locked,
		// Moving the selection forgets the card and the status. It is refused
		// while the desk holds a card, a start card, or a request that its
		// window has not opened, and while the status shows a card pending. A
		// request whose window a status read showed open is answered: it
		// stays held for the close, but it no longer pins the selection,
		// also while a status cannot be read.
		Select: in.Rows >= 2 && !cardHeld && !in.StartCard && (!held || ours || in.Opened) && !pending,
	}
	switch {
	case in.Locked:
		v.Header = headerLocked
	case in.Waiting:
		v.Header = headerWaiting
	case !readable:
		v.Header = headerUnavailable
	case ours:
		v.Header, v.Epoch = headerOpen, in.Epoch
	case status == statusForeign:
		v.Header = headerForeign
	case cardLive && pending:
		v.Header = headerPending
	default:
		v.Header = headerNone
	}
	return v
}

// viewInput is the state deriveView reads. Its fields are facts, never
// strings or identifiers, so a table can enumerate them.
type viewInput struct {
	Waiting bool // the worker is connecting or re-listing
	Locked  bool // the desk is locked
	Rows    int  // leads listed
	// The selected row.
	RowPresent bool
	HasLaunch  bool // it names a recorded launch
	StaleFirst bool // it awaits its first launch and is stale
	// What the last status read of the selected lead showed.
	Status statusFact
	// The window request the desk holds, and the cards it holds.
	Request   requestFact
	Opened    bool // a status read showed the held request's window open
	Card      cardFact
	StartCard bool // it keeps the ID of a start card, pending or approved
	// Epoch is the epoch of the window this connection opened, as the desk
	// remembers it; Count the coordinator count both the directory and the
	// status agree on, or -1.
	Epoch uint64
	Count int
	// Offered is what the daemon offers on the lead.
	Offered deskOps
}

type statusFact uint8

const (
	statusUnreadable  statusFact = iota // refused, not offered, no row, or unknown
	statusNone                          // nothing pending, nothing open
	statusPending                       // a card is pending, no window is open
	statusOpen                          // this connection's window is open
	statusOpenPending                   // it is open and a start card is pending
	statusForeign                       // a window is open that this connection did not request
	statusDenied                        // the request the desk holds is neither pending nor open
)

type requestFact uint8

const (
	requestHeldAway requestFact = iota // held, for another lead or no lead (or unknown)
	requestHeldHere                    // held, for the selected lead
	requestNone                        // none
)

type cardFact uint8

const (
	cardExpired cardFact = iota // held, not live (or unknown)
	cardLive                    // held and live
	cardNone                    // none
)

// deskOps is a set of the desk's operations.
type deskOps struct {
	View, Request, StartRequest, Start, Stop, Brake, Close, Lock bool
}

func (o deskOps) has(op string) bool {
	switch op {
	case viewwire.OpViewOpen:
		return o.View
	case clientapi.OpWindowRequest:
		return o.Request
	case clientapi.OpStartRequest:
		return o.StartRequest
	case clientapi.OpLeadStart:
		return o.Start
	case clientapi.OpLeadStop:
		return o.Stop
	case clientapi.OpBrakeStop:
		return o.Brake
	case clientapi.OpWindowClose:
		return o.Close
	case clientapi.OpDeskLock:
		return o.Lock
	}
	return false
}

type headerKind uint8

const (
	headerUnavailable headerKind = iota // window status unavailable
	headerLocked
	headerWaiting
	headerOpen    // control window open, with its epoch
	headerForeign // control window unavailable
	headerPending // seat decision pending
	headerNone    // no active control window
)

// deskView is deriveView's answer.
type deskView struct {
	Header headerKind
	Epoch  uint64 // of headerOpen
	Code   bool   // the comparison code line is shown
	Ops    deskOps
	Select bool // j and k move the selection
}
