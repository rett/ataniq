package clientapi

import "time"

// WindowOpInterrupt is the word for [OpLeadInterrupt] in a window request and
// in the OfferedOps of a [DeskWindowStatus]. An interrupt has no type of its
// own: its request is a [LeadCommand] with the fields of [OpLeadStop].
const WindowOpInterrupt = "interrupt"

// The reasons of the receipt of [OpLeadInterrupt] with the result "not-done"
// or "uncertain". An interrupt can also end with a reason that other commands
// have, such as "launch-changed". A receipt of "done" says that the lead's
// holder wrote the key, and nothing about what the lead's turn did with it.
const (
	// InterruptDisabled: the lead's holder writes no interrupt. Nothing was
	// written.
	InterruptDisabled = "disabled"
	// InterruptBusy: nothing was written. The interrupt may be tried again.
	InterruptBusy = "busy"
	// InterruptUnproven (result "uncertain"): it is not known whether the key
	// reached the lead. No later lookup says more, so the operator decides.
	InterruptUnproven = "interrupt-unproven"
)

// InterruptSpacing is the least time between two interrupts to one lead that
// the daemon admits. The desk withholds its key for that time, because the
// daemon's refusal for the rate ([SendRefusedRate]) is counted, and a few
// counted refusals close the window. This package may not import deskcontrol,
// so it has its own copy of deskcontrol.DefaultInterruptSpacing: the two must
// be equal.
const InterruptSpacing = 5 * time.Second

// CodeInterruptRefused is the answer of [OpLeadInterrupt] that the daemon
// gives an interrupt it refused before its admission: nothing was admitted,
// and nothing reached the lead. Its message is the reason, exactly one of the
// words of [CodeSendRefused] (the SendRefused words: the list is shared, not
// copied). An interrupt whose outcome is unknown, refused or not after its
// admission, is never answered this way, and no other operation is. A desk
// that does not know this code shows it as a refusal of its code.
const CodeInterruptRefused ErrorCode = "interrupt-refused"

// InterruptRefusal returns the error body of an interrupt refused before its
// admission for reason, which must be one of the list of the SendRefused
// words; any other word gives [SendRefusedAdmission].
func InterruptRefusal(reason string) *ErrorBody {
	return refusalBody(CodeInterruptRefused, reason)
}

// InterruptRefusalReason reports whether err is the daemon's refusal of an
// interrupt before its admission (an [*Error] with [CodeInterruptRefused]),
// and returns its reason when the reason is one of the list, or "" for a word
// this version does not know. The reason is never other text from the daemon.
// A refusal of a send is not one of an interrupt, and the reverse.
func InterruptRefusalReason(err error) (reason string, refused bool) {
	return refusalReason(err, CodeInterruptRefused)
}
