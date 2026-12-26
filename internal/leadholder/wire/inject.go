package wire

import (
	"encoding/json"
	"unicode"
	"unicode/utf8"
)

// Caps of the inject operation.
const (
	// MaxInjectText is the longest text of an inject request, in bytes.
	MaxInjectText = 4096
	// MaxMessageID is the longest message id of an inject request.
	MaxMessageID = 64
	// MaxInjectDetail is the longest detail of an [InjectResult], in bytes.
	MaxInjectDetail = 512
	// MaxInjectKeys is the largest Keys of an [InjectResult].
	MaxInjectKeys = 24
)

// CheckMessageID checks the message id of an inject request: 1 to
// [MaxMessageID] bytes, the first a lower-case letter or a digit and each
// other one a lower-case letter, a digit or one of the signs . _ -.
func CheckMessageID(s string) error {
	if len(s) < 1 || len(s) > MaxMessageID {
		return invalidf("message_id is %d bytes, want 1 to %d", len(s), MaxMessageID)
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		alnum := c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
		if !alnum && (i == 0 || (c != '.' && c != '_' && c != '-')) {
			return invalidf("message_id does not match [a-z0-9][a-z0-9._-]{0,%d}", MaxMessageID-1)
		}
	}
	return nil
}

// CheckInjectText checks the text of an inject request: 1 to
// [MaxInjectText] bytes of valid UTF-8, each character a newline or one that
// [unicode.IsPrint] accepts (so no other control character, no tab, no format
// character and no line or paragraph separator). The error never repeats the
// text.
func CheckInjectText(s string) error {
	if len(s) < 1 || len(s) > MaxInjectText {
		return invalidf("text is %d bytes, want 1 to %d", len(s), MaxInjectText)
	}
	if !utf8.ValidString(s) {
		return invalidf("text is not valid UTF-8")
	}
	for _, r := range s {
		if r != '\n' && !unicode.IsPrint(r) {
			return invalidf("text has a character that is neither a newline nor printable (U+%04X)", r)
		}
	}
	return nil
}

// InjectOutcome is what happened to an inject request that reached the
// deliverer, in the words of the wire.
type InjectOutcome string

// The outcomes. A refusal of the request itself is a [Response] with a code
// and never an [InjectResult].
const (
	// InjectOutcomeNotNow: the lead is not in a state that takes a message,
	// and nothing of the message was written. Asking again later may work.
	InjectOutcomeNotNow InjectOutcome = "not-now"
	// InjectOutcomeRefused: the message cannot be delivered as it is or to
	// this lead, and nothing was written.
	InjectOutcomeRefused InjectOutcome = "refused"
	// InjectOutcomeSubmitted: the whole message was written and sent.
	InjectOutcomeSubmitted InjectOutcome = "submitted"
	// InjectOutcomeUncertain: what reached the lead is not known for sure.
	// Only a person can settle it.
	InjectOutcomeUncertain InjectOutcome = "uncertain"
)

// InjectReason says why an outcome other than submitted is what it is.
type InjectReason string

// The reasons. [InjectReasonNone] goes with [InjectOutcomeSubmitted] only.
const (
	InjectReasonNone     InjectReason = ""
	InjectReasonNotReady InjectReason = "not-ready"
	InjectReasonBlocked  InjectReason = "blocked"
	// InjectReasonComposer: the composer holds text that the holder does not
	// remove (it is not the holder's own, or no key is known for this
	// version), and no byte was written.
	InjectReasonComposer     InjectReason = "composer"
	InjectReasonUntested     InjectReason = "untested"
	InjectReasonText         InjectReason = "text"
	InjectReasonNotSubmitted InjectReason = "not-submitted"
	InjectReasonDied         InjectReason = "died"
)

// InjectWritten says how much of the message reached the lead's input. It
// speaks of this message only: what was written before it to remove earlier
// text is counted by [InjectResult.Keys].
type InjectWritten string

// The amounts.
const (
	InjectWrittenNothing InjectWritten = "nothing"
	InjectWrittenPartial InjectWritten = "partial"
	InjectWrittenWhole   InjectWritten = "whole"
	InjectWrittenUnknown InjectWritten = "unknown"
)

// InjectResult is the answer of a delivery, carried in an ok [Response]. Each
// of its three words is from a closed set, and only these combinations are
// valid, each with the keys of the last column (anything else is refused when
// it is encoded and when it is decoded):
//
//	outcome    reason         written                             keys
//	not-now    not-ready      nothing                             0 to 24
//	not-now    blocked        nothing                             0 to 24
//	not-now    composer       nothing                             none
//	refused    untested       nothing                             none
//	refused    text           nothing                             none
//	uncertain  not-submitted  partial                             0 to 24
//	submitted  (none)         whole                               0 to 24
//	uncertain  died           nothing, partial, whole or unknown  0 to 24
//
// Keys is how many keys were written to remove the holder's own earlier,
// unsent text before the message, at most [MaxInjectKeys]. The member is
// written only above 0, so a result without keys is the bytes an earlier
// build wrote, and a present 0 or null is refused on decode. With keys above 0
// the word "nothing" of Written says that nothing of this message was written,
// not that no byte was. A refusal of the message or of the version comes
// before any key, so "refused" has none.
//
// Detail is for a person reading a log: printable ASCII (0x20 to 0x7e), at
// most [MaxInjectDetail] bytes, and nothing branches on it.
type InjectResult struct {
	Outcome InjectOutcome `json:"outcome" wire:"required"`
	Reason  InjectReason  `json:"reason,omitempty"`
	Written InjectWritten `json:"written" wire:"required"`
	Keys    int           `json:"keys,omitempty"`
	Detail  string        `json:"detail,omitempty"`
}

// validInject lists the valid combinations of an [InjectResult].
var validInject = []struct {
	outcome InjectOutcome
	reason  InjectReason
	written InjectWritten
}{
	{InjectOutcomeNotNow, InjectReasonNotReady, InjectWrittenNothing},
	{InjectOutcomeNotNow, InjectReasonBlocked, InjectWrittenNothing},
	{InjectOutcomeNotNow, InjectReasonComposer, InjectWrittenNothing},
	{InjectOutcomeRefused, InjectReasonUntested, InjectWrittenNothing},
	{InjectOutcomeRefused, InjectReasonText, InjectWrittenNothing},
	{InjectOutcomeUncertain, InjectReasonNotSubmitted, InjectWrittenPartial},
	{InjectOutcomeSubmitted, InjectReasonNone, InjectWrittenWhole},
	{InjectOutcomeUncertain, InjectReasonDied, InjectWrittenNothing},
	{InjectOutcomeUncertain, InjectReasonDied, InjectWrittenPartial},
	{InjectOutcomeUncertain, InjectReasonDied, InjectWrittenWhole},
	{InjectOutcomeUncertain, InjectReasonDied, InjectWrittenUnknown},
}

// takesKeys reports whether a valid combination of an [InjectResult] may have
// keys above 0: every one but a refusal and "composer", which are decided
// before any key is written. It is the last column of the table there.
func takesKeys(outcome InjectOutcome, reason InjectReason) bool {
	return outcome != InjectOutcomeRefused && reason != InjectReasonComposer
}

// checkInjectMembers refuses what the decoded struct cannot show of the keys
// member of a response's inject result: a present 0 or null, each of which
// decodes as an absent member.
func checkInjectMembers(payload []byte) error {
	var top map[string]json.RawMessage
	if json.Unmarshal(payload, &top) != nil {
		return nil
	}
	var inject map[string]json.RawMessage
	if json.Unmarshal(top["inject"], &inject) != nil {
		return nil
	}
	raw, ok := inject["keys"]
	if !ok {
		return nil
	}
	var v *int
	if json.Unmarshal(raw, &v) != nil || v == nil || *v == 0 {
		return invalidf("keys is present and not a number above 0")
	}
	return nil
}

// CheckInjectDetail checks the detail of an [InjectResult]: at most
// [MaxInjectDetail] bytes, each printable ASCII (0x20 to 0x7e).
func CheckInjectDetail(s string) error {
	if len(s) > MaxInjectDetail {
		return invalidf("detail is %d bytes, want at most %d", len(s), MaxInjectDetail)
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return invalidf("detail has a byte outside printable ASCII at offset %d", i)
		}
	}
	return nil
}

// SanitizeDetail makes s a detail that [CheckInjectDetail] accepts: each byte
// outside printable ASCII (0x20 to 0x7e) becomes ?, so a character of more
// than one byte becomes one ? for each of its bytes, and the result is cut to
// [MaxInjectDetail] bytes. It is the one place that rule lives, for whoever
// builds an [InjectResult] from text that did not come from the wire.
func SanitizeDetail(s string) string {
	if len(s) > MaxInjectDetail {
		s = s[:MaxInjectDetail]
	}
	b := []byte(s)
	for i, c := range b {
		if c < 0x20 || c > 0x7e {
			b[i] = '?'
		}
	}
	return string(b)
}

// Validate reports whether the result is one that the wire carries: each word
// is in its set, the three together are one of the valid combinations, the
// keys are ones that combination may have, and the detail fits. The error
// wraps [ErrInvalid].
func (r InjectResult) Validate() error {
	switch r.Outcome {
	case InjectOutcomeNotNow, InjectOutcomeRefused, InjectOutcomeSubmitted, InjectOutcomeUncertain:
	default:
		return invalidf("inject outcome is %q", string(r.Outcome))
	}
	switch r.Reason {
	case InjectReasonNone, InjectReasonNotReady, InjectReasonBlocked, InjectReasonComposer,
		InjectReasonUntested, InjectReasonText, InjectReasonNotSubmitted, InjectReasonDied:
	default:
		return invalidf("inject reason is %q", string(r.Reason))
	}
	switch r.Written {
	case InjectWrittenNothing, InjectWrittenPartial, InjectWrittenWhole, InjectWrittenUnknown:
	default:
		return invalidf("inject written is %q", string(r.Written))
	}
	ok := false
	for _, v := range validInject {
		if v.outcome == r.Outcome && v.reason == r.Reason && v.written == r.Written {
			ok = true
			break
		}
	}
	if !ok {
		return invalidf("inject result %q, %q, %q is not a valid combination", string(r.Outcome), string(r.Reason), string(r.Written))
	}
	if r.Keys < 0 || r.Keys > MaxInjectKeys {
		return invalidf("inject keys is %d, want 0 to %d", r.Keys, MaxInjectKeys)
	}
	if r.Keys > 0 && !takesKeys(r.Outcome, r.Reason) {
		return invalidf("inject result %q, %q has keys and takes none", string(r.Outcome), string(r.Reason))
	}
	return CheckInjectDetail(r.Detail)
}
