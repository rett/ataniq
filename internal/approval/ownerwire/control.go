package ownerwire

import (
	"encoding/json"
	"strconv"
	"strings"

	"ataniq/internal/approval/record"
)

// This file holds the words of seat.control, the desk's control cards on the
// managed control gate (N4, sections 2.3 to 2.5): one operation, a union of
// six verbs tagged by the "verb" of its params, which the seat sends only to
// a gate whose hello lists the capability "control".
//
//	verb       params                                     result
//	state      none                                       SeatControlState
//	show       card                                       SeatControlShown
//	act        act, principal, epoch                      SeatControlActed
//	challenge  card, card_sha256, decision, credential    SeatControlChallenge
//	decide     challenge_id, card, card_sha256, decision,
//	           assertion                                  SeatControlDecided
//	notices    after (optional)                           SeatControlNotices
//
// The seat's own copy of the wire is in package seatlink (control.go and
// controldecide.go), which this package does not import: the names, the
// members and the caps here are the seat's, so that what the gate encodes the
// seat decodes, and an encoder refuses what the seat would drop. A test of the
// daemon runs the real seat link against the real gate to hold the two
// copies equal.
//
// seat.control is not one of [GateOperations]: it is the managed control
// gate's own, served only by a handler given a control port (package
// gatehost), and never by the scratch owner channel's gate.

// OpSeatControl is the operation of the desk's control cards. Its capability
// is "control". Params: [SeatControlParams]. Result: one member of
// [SeatControlResult], by the verb.
const OpSeatControl = "seat.control"

// The verbs of seat.control, the discriminator of its params.
const (
	// ControlVerbState reads where the desks stand: each desk's lock, brake
	// and window, the control cards waiting and the paired credentials.
	ControlVerbState = "state"
	// ControlVerbShow reads one control card: its canonical bytes, their
	// digest, its expiry and its state.
	ControlVerbShow = "show"
	// ControlVerbAct is one of the seat's own acts on a desk.
	ControlVerbAct = "act"
	// ControlVerbChallenge draws the control challenge of one decision.
	ControlVerbChallenge = "challenge"
	// ControlVerbDecide takes the owner's decision with an assertion over
	// its challenge.
	ControlVerbDecide = "decide"
	// ControlVerbNotices reads the notices queued for the seat while it was
	// away, and drops the ones it read before.
	ControlVerbNotices = "notices"
)

// The seat's acts on a desk (verb act). Each but unlock only reduces what the
// desk can do; unlock raises the unlock card, which the owner decides like any
// control card.
const (
	// ControlActClose closes the desk's window, named by its epoch.
	ControlActClose = "close"
	// ControlActLock locks the desk: its window closes and every desk
	// connection of its principal ends.
	ControlActLock = "lock"
	// ControlActBrakeOff switches the desk's brake off.
	ControlActBrakeOff = "brake-off"
	// ControlActUnlock raises the unlock card of a locked desk, or one whose
	// brake is off.
	ControlActUnlock    = "unlock"
	ControlActKeyRemove = "key-remove"
)

// The gate's words that only seat.control answers. Each is of the grammar of a
// gate code, [a-z0-9-]{1,40}.
const (
	// CodeWindowChanged answers a close whose epoch is not the desk's open
	// window's: nothing was closed.
	CodeWindowChanged = "window-changed"
	// CodeNotLocked answers an unlock of a desk that is neither locked nor
	// without its brake.
	CodeNotLocked = "not-locked"
	// CodeUnknownDesk answers an act on a principal that is not one of the
	// host's desks.
	CodeUnknownDesk = "unknown-desk"
	// CodeRemovalTargetUnavailable says the named key cannot be removed.
	CodeRemovalTargetUnavailable = "removal-target-unavailable"
)

// The bounds of seat.control: the seat's caps, which it holds again on what
// it reads.
const (
	// MaxSeatControlParamsBytes caps the params of seat.control; the largest
	// are a decide's, with the assertion.
	MaxSeatControlParamsBytes = 8 << 10
	// MaxSeatControlResultBytes caps a result of seat.control; the largest
	// is a show's, with a card of up to 16 KiB as base64.
	MaxSeatControlResultBytes = 32 << 10
	// MaxControlDesks is the most desks a state lists.
	MaxControlDesks = 8
	// MaxControlPending is the most control cards a state lists as waiting.
	MaxControlPending = 16
	// MaxControlCredentials is the most credentials a state lists.
	MaxControlCredentials = 16
	// MaxControlLine is the longest line of a decide's result, in bytes.
	MaxControlLine = 1024
	// MaxControlWord is the longest word of a result: a state, a kind.
	MaxControlWord = 64
	// MaxControlCount is the highest count a state shows: an epoch, a
	// number of leads or of operations. It is the control card's own cap
	// (controlcard.MaxCount), which this package cannot import.
	MaxControlCount = 1 << 20
	// MaxControlNotices is the most notices one read answers, and the most
	// the daemon keeps.
	MaxControlNotices = 32
	// MaxControlName is the longest project or role name of a notice.
	MaxControlName = 128
	// ControlCodeAlphabet is the alphabet of a control card's short code:
	// Crockford's base32, which leaves out I, L, O and U, so a code read
	// aloud or off a screen is not misread.
	ControlCodeAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	// maxControlCardID is the longest control card id: the prefix and 48.
	maxControlCardID = len(ControlCardIDPrefix) + 48
)

// SeatControlParams is the params of seat.control, a union tagged by Verb.
// Which other members a verb takes is closed, and a member of another verb is
// refused:
//
//	verb       members
//	state      none
//	show       card
//	act        act, principal, epoch (0, and left out or written 0, for all
//	           acts but close)
//	challenge  card, card_sha256, decision, credential
//	decide     challenge_id, card, card_sha256, decision, assertion
//	notices    after (optional)
//
// A decide is read as its envelope only: the challenge id's grammar, the
// assertion's lengths and members that are there; the card's id, its digest
// and the decision are checked by the service after it took and burnt the
// challenge, as for seat.decide.
type SeatControlParams struct {
	// Verb is one of the six verbs.
	Verb string `json:"verb"`
	// Card is a control card's id ([ValidControlCardID]), for show and
	// challenge; for decide, the card the challenge was drawn for.
	Card string `json:"card,omitempty"`
	// Act, Principal and Epoch are an act's: the act, the desk's principal
	// (1 to 64 lower-case letters, digits, dashes and colons) and, for a
	// close, the epoch of the window it closes (1 to [MaxControlCount]).
	RemoveKeyID string `json:"remove_key_id,omitempty"`
	Act         string `json:"act,omitempty"`
	Principal   string `json:"principal,omitempty"`
	Epoch       int    `json:"epoch,omitempty"`
	// CardSHA256 is the digest of the card's canonical bytes, and Decision
	// approve or deny, for challenge and decide.
	CardSHA256 string `json:"card_sha256,omitempty"`
	Decision   string `json:"decision,omitempty"`
	// Credential is the display id of the credential that will sign, for a
	// challenge.
	Credential string `json:"credential,omitempty"`
	// ChallengeID and Assertion are a decide's.
	ChallengeID string    `json:"challenge_id,omitempty"`
	Assertion   Assertion `json:"assertion,omitempty"`
	// After is the sequence number of the last notice the seat read, for
	// notices; 0 (left out) reads them all.
	After int64 `json:"after,omitempty"`
}

// SeatControlState is the result of state.
type SeatControlState struct {
	// Desks are the host's desks, at most [MaxControlDesks].
	Desks []ControlDesk `json:"desks"`
	// Pending are the control cards waiting, oldest first, at most
	// [MaxControlPending].
	Pending []ControlPending `json:"pending"`
	// Credentials are the paired credentials, at most
	// [MaxControlCredentials].
	Credentials []ControlCredential `json:"credentials"`
}

// ControlDesk is one desk of a state.
type ControlDesk struct {
	// Principal is the desk principal, 1 to 64 lower-case letters, digits,
	// dashes and colons; Account its Unix account, 1 to 32 lower-case
	// letters, digits, dashes and underscores.
	Principal string `json:"principal"`
	Account   string `json:"account"`
	Locked    bool   `json:"locked"`
	BrakeOff  bool   `json:"brake_off"`
	// Window is the open window, or nil (left out) when none is.
	Window *ControlWindow `json:"window,omitempty"`
}

// ControlWindow is an open window of a desk, as a state shows it.
type ControlWindow struct {
	// Epoch is the window epoch, 1 to [MaxControlCount].
	Epoch int `json:"epoch"`
	// Opened is when it opened, a record time.
	Opened string `json:"opened"`
	// Leads and Operations are its number of leads and of operations that
	// had an effect, each 0 to [MaxControlCount].
	Leads      int `json:"leads"`
	Operations int `json:"operations"`
}

// ControlPending is a control card that waits for a decision.
type ControlPending struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Code is the short code of the card itself ([ValidControlCode]), which
	// the console shows for the same request. It is not a secret and
	// approves nothing.
	Code      string `json:"code"`
	Principal string `json:"principal"`
	Asked     string `json:"asked"`
	ExpiresAt string `json:"expires_at"`
}

// ControlCredential is a paired credential, as a state lists it.
type ControlCredential struct {
	// ID is its display id, [KeyIDLength] lower-case hexadecimal digits.
	ID string `json:"id"`
	// Kind is its kind, a word.
	Kind string `json:"kind"`
	// Paired is when the owner confirmed it, a record time.
	Paired string `json:"paired"`
	// New says it was paired lately.
	New bool `json:"new"`
}

// SeatControlShown is the result of show.
type SeatControlShown struct {
	// Card is the card's canonical bytes, and SHA256 their digest.
	Card   []byte `json:"card"`
	SHA256 string `json:"sha256"`
	// ExpiresAt is when the card ends undecided, a record time.
	ExpiresAt string `json:"expires_at"`
	// State is a word: pending, deciding, approved, denied, withdrawn,
	// void or expired.
	State string `json:"state"`
}

// SeatControlActed is the result of act: the unlock card an unlock raised,
// and "" for every other act.
type SeatControlActed struct {
	Card string `json:"card"`
}

// SeatControlChallenge is the result of challenge: the control challenge
// ([ControlChallenge]) of the card, the decision and the daemon's nonce.
type SeatControlChallenge struct {
	ChallengeID string `json:"challenge_id"`
	Challenge   []byte `json:"challenge"`
	Nonce       []byte `json:"nonce"`
	ExpiresAt   string `json:"expires_at"`
}

// SeatControlDecided is the result of decide: the card's state after the
// decision, a word, and one line for the owner, at most [MaxControlLine]
// bytes, which the daemon writes and holds no lead's text.
type SeatControlDecided struct {
	State string `json:"state"`
	Line  string `json:"line"`
}

// SeatControlNotices is the result of notices: the notices after the one the
// seat named, oldest first, and how many the daemon dropped for room since it
// started.
type SeatControlNotices struct {
	Notices []ControlNotice `json:"notices"`
	Dropped int64           `json:"dropped"`
}

// ControlNotice is one thing the seat is told of that happened while it may
// have been away: a brake stop, a second control connection, a lock from the
// desk. It holds no code, no launch intent and no text, and it is never a
// decision.
type ControlNotice struct {
	// Seq numbers the notices of the daemon's run from 1.
	Seq int64 `json:"seq"`
	// Kind is a word, such as brake or second-connection.
	Kind string `json:"kind"`
	// Principal is the desk's principal.
	Principal string `json:"principal"`
	// At is when it happened, a record time.
	At string `json:"at"`
	// Project and Role name the lead of a brake, and are left out for
	// another kind.
	Project string `json:"project,omitempty"`
	Role    string `json:"role,omitempty"`
}

// SeatControlResult is a result of seat.control: exactly the member of its
// verb is set. It is not itself on the wire: [EncodeSeatControlResult] writes
// the member.
type SeatControlResult struct {
	Verb      string
	State     *SeatControlState
	Shown     *SeatControlShown
	Acted     *SeatControlActed
	Challenge *SeatControlChallenge
	Decided   *SeatControlDecided
	Notices   *SeatControlNotices
}

var (
	seatControlParamsForm    = payload[SeatControlParams]{"seat control", MaxSeatControlParamsBytes, record.CodeRecordInvalid, checkSeatControlParams}
	seatControlStateForm     = payload[SeatControlState]{"seat control state", MaxSeatControlResultBytes, record.CodeRecordInvalid, checkSeatControlState}
	seatControlShownForm     = payload[SeatControlShown]{"seat control shown", MaxSeatControlResultBytes, record.CodeRecordInvalid, checkSeatControlShown}
	seatControlActedForm     = payload[SeatControlActed]{"seat control acted", MaxSeatControlResultBytes, record.CodeRecordInvalid, checkSeatControlActed}
	seatControlChallengeForm = payload[SeatControlChallenge]{"seat control challenged", MaxSeatControlResultBytes, record.CodeRecordInvalid, checkSeatControlChallenge}
	seatControlDecidedForm   = payload[SeatControlDecided]{"seat control decided", MaxSeatControlResultBytes, record.CodeRecordInvalid, checkSeatControlDecided}
	seatControlNoticesForm   = payload[SeatControlNotices]{"seat control notices", MaxSeatControlResultBytes, record.CodeRecordInvalid, checkSeatControlNotices}
)

// DecodeSeatControlParams reads the params of seat.control: a verb of the six
// and exactly the members that verb takes, each within its grammar (a decide's
// as its envelope); a member another verb owns is refused when it is written,
// even as 0. Params over [MaxSeatControlParamsBytes] are refused
// record-too-large; anything else that is wrong, record-invalid.
func DecodeSeatControlParams(data []byte) (SeatControlParams, error) {
	p, err := seatControlParamsForm.decode(data)
	if err != nil {
		return SeatControlParams{}, err
	}
	// The record decoder leaves an integer written 0 and an absent one the
	// same, so what a verb is given is read here, from the member names of
	// data, which the strict reader has just accepted as one JSON object.
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil {
		return SeatControlParams{}, &record.Error{Code: record.CodeRecordInvalid, Detail: "seat control: the params are not an object"}
	}
	if _, ok := members["epoch"]; ok && p.Verb != ControlVerbAct {
		return SeatControlParams{}, &record.Error{Code: record.CodeRecordInvalid, Detail: "seat control: control.epoch is given for a " + p.Verb}
	}
	if _, ok := members["after"]; ok && p.Verb != ControlVerbNotices {
		return SeatControlParams{}, &record.Error{Code: record.CodeRecordInvalid, Detail: "seat control: control.after is given for a " + p.Verb}
	}
	return p, nil
}

// EncodeSeatControlParams writes the params of seat.control, with the checks
// of [DecodeSeatControlParams].
func EncodeSeatControlParams(p SeatControlParams) ([]byte, error) {
	return seatControlParamsForm.encode(p)
}

// EncodeSeatControlResult writes the member of r's verb. It refuses a result
// with another member set, or with none, and a member the seat would drop: a
// count past its cap, a word or a time out of its grammar, a line too long.
func EncodeSeatControlResult(r SeatControlResult) ([]byte, error) {
	if !r.onlyMember() {
		return nil, &record.Error{Code: record.CodeRecordInvalid, Detail: "the result does not hold exactly the member of its verb"}
	}
	switch r.Verb {
	case ControlVerbState:
		return seatControlStateForm.encode(*r.State)
	case ControlVerbShow:
		return seatControlShownForm.encode(*r.Shown)
	case ControlVerbAct:
		return seatControlActedForm.encode(*r.Acted)
	case ControlVerbChallenge:
		return seatControlChallengeForm.encode(*r.Challenge)
	case ControlVerbDecide:
		return seatControlDecidedForm.encode(*r.Decided)
	case ControlVerbNotices:
		return seatControlNoticesForm.encode(*r.Notices)
	}
	return nil, &record.Error{Code: record.CodeRecordInvalid, Detail: "the result's verb is not one of seat.control"}
}

// DecodeSeatControlResult reads the result of a call of the verb, with the
// checks of [EncodeSeatControlResult].
func DecodeSeatControlResult(verb string, data []byte) (SeatControlResult, error) {
	r := SeatControlResult{Verb: verb}
	var err error
	switch verb {
	case ControlVerbState:
		var v SeatControlState
		v, err = seatControlStateForm.decode(data)
		r.State = &v
	case ControlVerbShow:
		var v SeatControlShown
		v, err = seatControlShownForm.decode(data)
		r.Shown = &v
	case ControlVerbAct:
		var v SeatControlActed
		v, err = seatControlActedForm.decode(data)
		r.Acted = &v
	case ControlVerbChallenge:
		var v SeatControlChallenge
		v, err = seatControlChallengeForm.decode(data)
		r.Challenge = &v
	case ControlVerbDecide:
		var v SeatControlDecided
		v, err = seatControlDecidedForm.decode(data)
		r.Decided = &v
	case ControlVerbNotices:
		var v SeatControlNotices
		v, err = seatControlNoticesForm.decode(data)
		r.Notices = &v
	default:
		return SeatControlResult{}, &record.Error{Code: record.CodeRecordInvalid, Detail: "the verb is not one of seat.control"}
	}
	if err != nil {
		return SeatControlResult{}, err
	}
	return r, nil
}

// onlyMember reports whether exactly the member of r's verb is set.
func (r SeatControlResult) onlyMember() bool {
	set := map[string]bool{
		ControlVerbState: r.State != nil, ControlVerbShow: r.Shown != nil, ControlVerbAct: r.Acted != nil,
		ControlVerbChallenge: r.Challenge != nil, ControlVerbDecide: r.Decided != nil, ControlVerbNotices: r.Notices != nil,
	}
	if !set[r.Verb] {
		return false
	}
	for verb, on := range set {
		if on && verb != r.Verb {
			return false
		}
	}
	return true
}

// ValidControlWord reports whether s is 1 to max bytes of lower-case letters,
// digits and dashes, and of the byte extra when it is not 0: the grammar the
// seat holds the words of seat.control to (a principal with ':', an account
// with '_', a state or a kind with neither).
func ValidControlWord(s string, max int, extra byte) bool {
	if len(s) < 1 || len(s) > max {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || (extra != 0 && c == extra)) {
			return false
		}
	}
	return true
}

// ValidControlCode reports whether s has the form of a control card's short
// code: two groups of three characters of [ControlCodeAlphabet], with a dash
// between, such as "K7Q-4MZ".
func ValidControlCode(s string) bool {
	if len(s) != 7 || s[3] != '-' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if i != 3 && strings.IndexByte(ControlCodeAlphabet, s[i]) < 0 {
			return false
		}
	}
	return true
}

func (c *checker) controlWord(s string, max int, extra byte, where string) {
	c.need(ValidControlWord(s, max, extra), where+" is not 1 to "+strconv.Itoa(max)+" lower-case letters, digits and dashes")
}

func (c *checker) controlPrincipal(s, where string) {
	c.controlWord(s, 64, ':', where)
}

func (c *checker) controlCardID(s, where string) {
	c.need(ValidControlCardID(s), where+" is not cc- and 1 to 48 lower-case letters, digits and dashes")
}

func (c *checker) controlCount(n, min int, where string) {
	c.need(n >= min && n <= MaxControlCount, where+" is not "+strconv.Itoa(min)+" to "+strconv.Itoa(MaxControlCount))
}

// controlName checks a project or role name: 1 to [MaxControlName] printable
// ASCII characters with no space, the names a card shows.
func (c *checker) controlName(s, where string) {
	ok := len(s) >= 1 && len(s) <= MaxControlName
	for i := 0; ok && i < len(s); i++ {
		ok = s[i] > ' ' && s[i] < 0x7f
	}
	c.need(ok, where+" is not 1 to "+strconv.Itoa(MaxControlName)+" printable ASCII characters with no space")
}

func checkSeatControlParams(p *SeatControlParams) error {
	c := &checker{invalid: record.CodeRecordInvalid}
	c.need((p.Verb == ControlVerbAct && p.Act == ControlActKeyRemove) || p.RemoveKeyID == "", "unexpected remove_key_id")
	// none says that only the members a verb names are given.
	none := func(card, act, digest, decision, credential, challenge, assertion, after bool) {
		c.need(card || p.Card == "", "control.card is given for a "+p.Verb)
		c.need(act || (p.Act == "" && p.Principal == "" && p.Epoch == 0), "control.act, .principal or .epoch is given for a "+p.Verb)
		c.need(digest || p.CardSHA256 == "", "control.card_sha256 is given for a "+p.Verb)
		c.need(decision || p.Decision == "", "control.decision is given for a "+p.Verb)
		c.need(credential || p.Credential == "", "control.credential is given for a "+p.Verb)
		c.need(challenge || p.ChallengeID == "", "control.challenge_id is given for a "+p.Verb)
		c.need(assertion || p.Assertion.isZero(), "control.assertion is given for a "+p.Verb)
		c.need(after || p.After == 0, "control.after is given for a "+p.Verb)
	}
	switch p.Verb {
	case ControlVerbState:
		none(false, false, false, false, false, false, false, false)
	case ControlVerbShow:
		none(true, false, false, false, false, false, false, false)
		c.controlCardID(p.Card, "control.card")
	case ControlVerbAct:
		none(false, true, false, false, true, false, false, false)
		c.need(record.IsLowerHex(p.Credential, KeyIDLength), "control.act requires a credential id")
		switch p.Act {
		case ControlActKeyRemove:
			c.need(record.IsLowerHex(p.RemoveKeyID, KeyIDLength) && p.Principal == "" && p.Epoch == 0, "invalid key removal request")
		case ControlActClose:
			c.controlCount(p.Epoch, 1, "control.epoch")
		case ControlActLock, ControlActBrakeOff, ControlActUnlock:
			c.need(p.Epoch == 0, "control.epoch is given for an act that is not close")
		default:
			c.need(false, "control.act is not close, lock, brake-off or unlock")
		}
		if p.Act != ControlActKeyRemove {
			c.controlPrincipal(p.Principal, "control.principal")
		}
	case ControlVerbChallenge:
		none(true, false, true, true, true, false, false, false)
		c.controlCardID(p.Card, "control.card")
		c.sha256(p.CardSHA256, "control.card_sha256")
		// The decision is a word here; that it is approve or deny is the
		// service's check, which answers decision-invalid.
		c.controlWord(p.Decision, 16, 0, "control.decision")
		c.need(record.IsLowerHex(p.Credential, KeyIDLength), "control.credential is not "+strconv.Itoa(KeyIDLength)+" lower-case hexadecimal digits")
	case ControlVerbDecide:
		none(true, false, true, true, false, true, true, false)
		// The envelope: the frame's own members are the service's, after
		// the challenge is taken.
		c.challengeID(p.ChallengeID, "control.challenge_id")
		c.need(p.Card != "" && len(p.Card) <= maxControlCardID, "control.card is not 1 to "+strconv.Itoa(maxControlCardID)+" bytes")
		c.need(p.CardSHA256 != "" && len(p.CardSHA256) <= 64, "control.card_sha256 is not 1 to 64 bytes")
		c.need(p.Decision != "" && len(p.Decision) <= 16, "control.decision is not 1 to 16 bytes")
		c.assertion(&p.Assertion, "control.assertion")
	case ControlVerbNotices:
		none(false, false, false, false, false, false, false, true)
		c.need(p.After >= 0, "control.after is negative")
	default:
		c.need(false, "control.verb is not state, show, act, challenge, decide or notices")
	}
	return c.result()
}

// isZero reports whether an assertion has no member.
func (a Assertion) isZero() bool {
	return len(a.CredentialID) == 0 && len(a.AuthenticatorData) == 0 && len(a.ClientDataJSON) == 0 && len(a.Signature) == 0
}

func checkSeatControlState(r *SeatControlState) error {
	c := &checker{invalid: record.CodeRecordInvalid}
	c.need(len(r.Desks) <= MaxControlDesks, "control.desks is more than "+strconv.Itoa(MaxControlDesks))
	c.need(len(r.Pending) <= MaxControlPending, "control.pending is more than "+strconv.Itoa(MaxControlPending))
	c.need(len(r.Credentials) <= MaxControlCredentials, "control.credentials is more than "+strconv.Itoa(MaxControlCredentials))
	for i := range r.Desks {
		d, at := &r.Desks[i], "control.desks["+strconv.Itoa(i)+"]"
		c.controlPrincipal(d.Principal, at+".principal")
		c.controlWord(d.Account, 32, '_', at+".account")
		if w := d.Window; w != nil {
			c.controlCount(w.Epoch, 1, at+".window.epoch")
			c.time(w.Opened, at+".window.opened")
			c.controlCount(w.Leads, 0, at+".window.leads")
			c.controlCount(w.Operations, 0, at+".window.operations")
		}
	}
	for i := range r.Pending {
		p, at := &r.Pending[i], "control.pending["+strconv.Itoa(i)+"]"
		c.controlCardID(p.ID, at+".id")
		c.controlWord(p.Kind, MaxControlWord, 0, at+".kind")
		c.need(ValidControlCode(p.Code), at+".code is not two groups of three characters of the code's alphabet")
		if p.Kind == "key-remove" || p.Kind == "key-add" {
			c.need(p.Principal == "", "key change names a desk")
		} else {
			c.controlPrincipal(p.Principal, at+".principal")
		}
		c.time(p.Asked, at+".asked")
		c.time(p.ExpiresAt, at+".expires_at")
	}
	for i := range r.Credentials {
		k, at := &r.Credentials[i], "control.credentials["+strconv.Itoa(i)+"]"
		c.need(record.IsLowerHex(k.ID, KeyIDLength), at+".id is not "+strconv.Itoa(KeyIDLength)+" lower-case hexadecimal digits")
		c.controlWord(k.Kind, MaxControlWord, 0, at+".kind")
		c.time(k.Paired, at+".paired")
	}
	return c.result()
}

func checkSeatControlShown(r *SeatControlShown) error {
	c := &checker{invalid: record.CodeRecordInvalid}
	c.need(len(r.Card) > 0, "control.card is empty")
	c.sha256(r.SHA256, "control.sha256")
	if c.err == nil && record.Digest(r.Card) != r.SHA256 {
		c.fail(record.CodeBindingMismatch, "control.sha256 is not the digest of control.card")
	}
	c.time(r.ExpiresAt, "control.expires_at")
	c.controlWord(r.State, MaxControlWord, 0, "control.state")
	return c.result()
}

func checkSeatControlActed(r *SeatControlActed) error {
	c := &checker{invalid: record.CodeRecordInvalid}
	if r.Card != "" {
		c.controlCardID(r.Card, "control.card")
	}
	return c.result()
}

func checkSeatControlChallenge(r *SeatControlChallenge) error {
	c := &checker{invalid: record.CodeRecordInvalid}
	c.drawn(r.ChallengeID, r.Challenge, r.Nonce, r.ExpiresAt, "control")
	return c.result()
}

func checkSeatControlDecided(r *SeatControlDecided) error {
	c := &checker{invalid: record.CodeRecordInvalid}
	c.controlWord(r.State, MaxControlWord, 0, "control.state")
	c.need(r.Line != "" && len(r.Line) <= MaxControlLine, "control.line is not 1 to "+strconv.Itoa(MaxControlLine)+" bytes")
	return c.result()
}

func checkSeatControlNotices(r *SeatControlNotices) error {
	c := &checker{invalid: record.CodeRecordInvalid}
	c.need(len(r.Notices) <= MaxControlNotices, "control.notices is more than "+strconv.Itoa(MaxControlNotices))
	c.need(r.Dropped >= 0, "control.dropped is negative")
	last := int64(0)
	for i := range r.Notices {
		n, at := &r.Notices[i], "control.notices["+strconv.Itoa(i)+"]"
		c.need(n.Seq > last && n.Seq <= MaxChatSeq, at+".seq is not above the one before it and at most 2^53-1")
		last = n.Seq
		c.controlWord(n.Kind, MaxControlWord, 0, at+".kind")
		c.controlPrincipal(n.Principal, at+".principal")
		c.time(n.At, at+".at")
		c.need((n.Project == "") == (n.Role == ""), at+" names a project without a role, or a role without a project")
		if n.Project != "" {
			c.controlName(n.Project, at+".project")
			c.controlName(n.Role, at+".role")
		}
	}
	return c.result()
}

// CodeOwnerRecovery refuses authority until owner recovery.
const CodeOwnerRecovery = "owner-recovery-needed"

// OwnerRecovery is the ordinary guidance for a pairing recovery refusal.
const OwnerRecovery = "The owner must recover the gate. Root cannot pair a replacement."

// FirstCredentialRecovery is the fixed owner-channel detail that distinguishes
// an uncertain first credential append from other owner recovery refusals.
const FirstCredentialRecovery = "First pairing is closed. Restart the daemon to reopen the key list. Try the paired passkey at login. Use owner recovery if no usable owner key remains."

// CodeSeatConfirmNeeded refuses bootstrap and console-only key changes after enrollment.
const CodeSeatConfirmNeeded = "seat-confirm-needed"
