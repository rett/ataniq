package main

import (
	"time"

	"ataniq/internal/clientapi"
)

// An interrupt (the key i) asks the selected lead's holder, once, to write its
// interrupt key, so that the lead stops what it does now and keeps running. The
// desk offers it only while its open window holds interrupt and the row's status
// offers it (see deriveView), confirms it like a stop, and never sends one again
// by itself. The holder knows only that it wrote a key, so no word here says
// what the lead did with it.

// interruptMark names the lead of the last interrupt submitted on this
// connection, and its time, whatever its answer was. One is enough: a window
// covers one lead, and another lead needs a new approval.
type interruptMark struct {
	target string
	at     time.Time
}

// soon reports whether that interrupt was one of target and is younger at now
// than the least time between two that the daemon admits. The desk then
// withholds its key, because the daemon counts a refusal for the rate toward
// closing the window.
func (m interruptMark) soon(target string, now time.Time) bool {
	return m.target != "" && m.target == target && now.Sub(m.at) < clientapi.InterruptSpacing
}

// launchChanged is the reason of a not-done receipt whose lead has another
// launch than the command named.
const launchChanged = "launch-changed"

// daemonRestart is the reason of an uncertain receipt whose command was
// admitted and had no outcome when the daemon's run ended. Only the handler of
// that run could have written one, so no later lookup says more.
const daemonRestart = "daemon-restart"

// interruptSettled reports whether an uncertain receipt of an interrupt is
// final. The desk then shows it and frees its place, since an interrupt locks
// nothing. After any other reason, also an unknown one, a later lookup may say
// more.
func interruptSettled(reason string) bool {
	return reason == clientapi.InterruptUnproven || reason == daemonRestart
}

// interruptResultWords are the words of an interrupt's receipt. Only reasons the
// desk knows are shown.
func interruptResultWords(r clientapi.LeadReceipt) string {
	switch r.Result {
	case "done":
		return "key sent; look at the view"
	case "uncertain":
		return "uncertain: look at the view"
	case "not-done":
		switch r.Reason {
		case clientapi.InterruptBusy:
			return "not sent: the lead's terminal is busy; try again"
		case clientapi.InterruptDisabled:
			return "not sent: this lead takes no interrupt"
		case launchChanged:
			return "not sent: the lead's launch changed"
		}
		return "not sent"
	}
	return r.Result
}

// interruptRefusedWords is the one line of an interrupt that the daemon refused
// before its admission (clientapi.CodeInterruptRefused), by its reason. A reason
// the desk does not know gets the plain words; the daemon's text is never shown.
func interruptRefusedWords(reason string) string {
	switch reason {
	case clientapi.SendRefusedWaiver:
		return "not sent: the waiver does not permit interrupts now"
	case clientapi.SendRefusedRate:
		return "not sent: one interrupt in five seconds for a lead"
	case clientapi.SendRefusedNotOffered:
		return "not sent: this lead takes no interrupt now"
	case clientapi.SendRefusedNoSession:
		return "not sent: the home has no session"
	case clientapi.SendRefusedWindow:
		return "not sent: no open window allows interrupts for this lead"
	}
	return "not sent: refused before it was admitted"
}
