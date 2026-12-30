package main

import (
	"slices"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/viewwire"
)

// The desk can have a request on one target and a status read on another.
// Keep the daemon's echoed identity, including on an empty successful read.
type readOutcome uint8

const (
	notRead readOutcome = iota
	readRefused
	notOffered
	readOK
)

type statusRead struct {
	clientapi.DeskWindowStatus
	Outcome readOutcome
}

func (st statusRead) approves(id string, now time.Time) bool {
	return st.Outcome == readOK && id != "" && st.ApprovedCardID == id && st.GrantExpiresAt != nil && now.Before(*st.GrantExpiresAt)
}

type viewInput struct {
	Selected, RequestRow, StartRow clientapi.WindowTarget
	RequestID, StartID             string
	Confirmable                    bool // the selected role can appear in a lead command confirmation
	StartEpoch                     uint64
	Opened                         bool // this parent saw the held request open
	Card                           clientapi.DeskCard
	Read                           statusRead
	Root                           clientapi.DeskStopStatus
	RowOps, DirectoryOps           []string
	Rows                           int
	DirectoryCount                 *int
	Waiting, StaleFirst            bool
	AwaitReceipt, BrakeBlocked     bool
	SendBlocked                    bool // no room for a send or an interrupt, or another command is unresolved
	InterruptSoon                  bool // this desk's last interrupt of the row is younger than clientapi.InterruptSpacing
	TableFull                      bool // no place for another unresolved command ID
	Now                            time.Time

	// The rest only decides Play.
	Playback   bool // desk.conf lets this desk play recordings
	Playable   bool // a row is selected and names a lead whose recording can be looked for
	Unresolved bool // a command waits for its receipt
	Prompt     bool // a confirmation is on the screen
	Compose    bool // the compose screen is
	Submitting bool // a confirmed command is being submitted
}

type rowMatch uint8

const (
	noRow rowMatch = iota
	otherTarget
	otherLaunch
	sameRow
)

func (in viewInput) match(row clientapi.WindowTarget) rowMatch {
	switch {
	case in.Selected.Target == "":
		return noRow
	case in.Selected.Target != row.Target:
		return otherTarget
	case in.Selected.Launch != row.Launch:
		return otherLaunch
	default:
		return sameRow
	}
}

func (in viewInput) readMatches() bool {
	return in.Selected.Target != "" && in.Selected.Target == in.Read.Target && in.Selected.Launch == in.Read.Launch
}

func (in viewInput) readable() bool {
	return in.Read.Outcome == readOK && in.readMatches() && slices.Contains(in.RowOps, clientapi.OpWindowStatus) &&
		!slices.Contains(in.RowOps, clientapi.OpWindowStopStatus)
}

func rootStopOffered(ops []string) bool {
	return slices.Contains(ops, clientapi.OpWindowStopStatus) && slices.Contains(ops, clientapi.OpLeadStop) &&
		!slices.Contains(ops, clientapi.OpWindowStatus)
}

func (in viewInput) rootLive() bool {
	r := in.Root
	return rootStopOffered(in.RowOps) && in.Read.Outcome == notOffered && !in.Read.Locked && in.readMatches() &&
		r.Version == 1 && r.Target == in.Selected.Target && r.Launch != "" && r.Launch == in.Selected.Launch &&
		r.Epoch != 0 && !in.Now.IsZero() && in.Now.Before(r.ExpiresAt)
}

func (in viewInput) confirmedCount(n *int) int {
	if n != nil && (in.DirectoryCount == nil || *n == *in.DirectoryCount) {
		return *n
	}
	return -1
}

// The view-tier brake uses the directory count when seat status is absent.
// Root Stop always requires its own count.
func (in viewInput) count() int {
	switch {
	case in.readable():
		return in.confirmedCount(in.Read.Coordinators)
	case in.Read.Outcome == notOffered && in.readMatches() && !slices.Contains(in.RowOps, clientapi.OpWindowStatus) && in.DirectoryCount != nil:
		return *in.DirectoryCount
	}
	return -1
}

func (in viewInput) ownEpoch() uint64 {
	if in.readable() && in.match(in.RequestRow) == sameRow && in.RequestID != "" && in.Read.OpenedRequest == in.RequestID &&
		in.Read.WindowLaunch != nil && *in.Read.WindowLaunch == in.Selected.Launch {
		return in.Read.Epoch
	}
	return 0
}

// deriveView governs the header, comparison code, key offers and selection
// at paint and dispatch time. Only the exact held launch can use an epoch.
func deriveView(in viewInput) deskView {
	st := in.Read
	readable := in.readable()
	held := in.RequestID != ""
	epoch := in.ownEpoch()
	locked := readable && st.Locked
	usable := epoch != 0 && !in.Now.IsZero() && !locked && st.ExpiresAt != nil && in.Now.Before(*st.ExpiresAt)
	root := in.rootLive()
	rootCountKnown := in.confirmedCount(in.Root.Coordinators) >= 0
	pending := readable && st.PendingID != ""
	cardHeld := in.Card.ID != ""
	startHeld := in.StartID != ""
	startHere := usable && startHeld && in.match(in.StartRow) == sameRow && in.StartEpoch == epoch
	windowCard := held && in.Card.ID == in.RequestID && in.match(in.RequestRow) == sameRow && st.Epoch == 0
	startCard := startHere && in.Card.ID == in.StartID
	liveCard := !in.Now.IsZero() && in.Now.Before(in.Card.Expires) && (st.PendingExpiresAt == nil || in.Now.Before(*st.PendingExpiresAt))
	code := pending && !locked && liveCard && (windowCard || startCard) &&
		in.Card.ID == st.PendingID && in.Card.Code != "" && in.Card.Code == st.ShortCode
	// Nothing that was asked for waits for the owner or the daemon.
	settled := !cardHeld && !startHeld && (!held || in.Opened || epoch != 0) && !pending
	launch := in.Selected.Target != "" && in.Selected.Launch != ""
	countKnown := in.count() >= 0
	offered := func(op string) bool { return slices.Contains(in.RowOps, op) }
	// A send and an interrupt need the open window's status to offer them for
	// the row and the daemon to give the row the operation: the window holds it.
	toLead := func(word, op string) bool {
		return in.Confirmable && usable && launch && !in.StaleFirst && !in.SendBlocked && st.Offers(word) && offered(op)
	}
	v := deskView{
		Code:                 code,
		NoteCountUnknown:     offered(clientapi.OpBrakeStop) && !countKnown,
		NoteStopCountUnknown: root && !rootCountKnown,
		NoteDialogWaiting:    readable && st.DialogWaiting != nil && *st.DialogWaiting,
		Select:               in.Rows >= 2 && settled,
		// A recording hides the whole screen, so it is offered only while the
		// screen asks for nothing and the desk is known not to be locked.
		Play: in.Playback && in.Playable && readable && !locked && settled && !in.Unresolved &&
			!in.Prompt && !in.Compose && !in.Waiting && !in.Submitting,
		Ops: deskOps{
			View:  launch && offered(viewwire.OpViewOpen),
			Brake: !in.BrakeBlocked && in.Confirmable && launch && countKnown && offered(clientapi.OpBrakeStop),
			Close: held && slices.Contains(in.DirectoryOps, clientapi.OpWindowClose),
			Lock:  !locked && slices.Contains(in.DirectoryOps, clientapi.OpDeskLock),
			Request: readable && !locked && st.Epoch == 0 && st.OpenedRequest == "" && !pending &&
				!held && !cardHeld && !startHeld && !in.StaleFirst && offered(clientapi.OpWindowRequest),
			StartRequest: usable && !in.StaleFirst && !pending && !cardHeld && !startHeld && offered(clientapi.OpStartRequest),
			Start:        in.Confirmable && startHere && !in.StaleFirst && st.approves(in.StartID, in.Now) && !pending && !cardHeld && offered(clientapi.OpLeadStart),
			Stop: in.Confirmable && launch && offered(clientapi.OpLeadStop) &&
				((usable && countKnown) || (root && rootCountKnown)),
			Send:      toLead(clientapi.WindowOpSend, clientapi.OpLeadSend),
			Interrupt: !in.InterruptSoon && toLead(clientapi.WindowOpInterrupt, clientapi.OpLeadInterrupt),
		},
	}
	// Only an independently authorized brake on another target can
	// submit a lead command while earlier replies are unresolved.
	if in.AwaitReceipt {
		v.Ops.Stop, v.Ops.Start, v.Ops.StartRequest = false, false, false
	}
	// Unresolved sends and interrupts leave room for a stop or a start (see
	// maxSends), but nothing is offered that a full table has no place for.
	if in.TableFull {
		v.Ops.Stop, v.Ops.Start, v.Ops.Send, v.Ops.Interrupt = false, false, false, false
	}
	switch {
	case locked:
		v.Header = headerLocked
	case in.Waiting:
		v.Header = headerWaiting
	case root:
		v.Header, v.Epoch = headerRootStop, in.Root.Epoch
	case !readable:
		v.Header = headerUnavailable
	case usable:
		v.Header, v.Epoch = headerOpen, epoch
	case st.Epoch != 0:
		v.Header = headerForeign
	case code:
		v.Header = headerPending
	case held || pending:
		v.Header = headerUnresolved
	default:
		v.Header = headerNone
	}
	return v
}

// deskOps is a set of the desk's operations.
type deskOps struct {
	View, Request, StartRequest, Start, Stop, Brake, Close, Lock, Send, Interrupt bool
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
	case clientapi.OpLeadSend:
		return o.Send
	case clientapi.OpLeadInterrupt:
		return o.Interrupt
	}
	return false
}

type headerKind uint8

const (
	headerUnavailable headerKind = iota // window status unavailable
	headerLocked
	headerWaiting
	headerOpen       // control window open, with its epoch
	headerRootStop   // root emergency window, Stop only
	headerForeign    // control window unavailable
	headerPending    // seat decision pending
	headerUnresolved // request pending or unknown
	headerNone       // no active control window
)

// deskView is deriveView's answer.
type deskView struct {
	NoteStopCountUnknown                bool
	NoteCountUnknown, NoteDialogWaiting bool
	Header                              headerKind
	Epoch                               uint64 // of headerOpen or headerRootStop
	Code                                bool   // the comparison code line is shown
	Ops                                 deskOps
	Select                              bool // j and k move the selection
	Play                                bool // p plays the selected lead's recording; no operation of the daemon
}
