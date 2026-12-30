package clientapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxSendText is the longest text of a [LeadSend], in bytes. The whole text
// that reaches a lead, [SendText], is at most 4096 bytes and starts with the
// header line and a newline. 256 bytes are kept for those, and the longest
// header line, with a command ID of 64 bytes, is 102 bytes, so a text accepted
// here is never too long later.
const MaxSendText = 4096 - 256

// SendKind is the kind word of the header line of a desk send.
const SendKind = "desk"

// maxMessageID is the longest message ID of the holder's inject operation.
const maxMessageID = 64

// ErrSendCommandID is the error of [SendHeader] and [SendText] for a command
// ID that is not a message ID.
var ErrSendCommandID = errors.New("clientapi: the command ID of a send is not a message ID")

// validMessageID reports whether s is a message ID of the holder's inject
// operation: [a-z0-9][a-z0-9._-]{0,63}. It is the rule of CheckMessageID in
// internal/leadholder/wire, written here because this package may import no
// other package of the repository but peercred. It is also the name grammar
// of the injection library's header. Every such ID is a valid command ID.
func validMessageID(s string) bool {
	if len(s) < 1 || len(s) > maxMessageID {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		alnum := c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
		if !alnum && (i == 0 || (c != '.' && c != '_' && c != '-')) {
			return false
		}
	}
	return true
}

// SendHeader returns the header line that the daemon puts before the text of
// a [LeadSend], without its newline:
//
//	[ataniq-msg id=<commandID> from=ataniq kind=desk]
//
// The command ID is the message ID. A command ID that is not a message ID is
// [ErrSendCommandID]. The desk shows this line before the text when it asks
// to confirm a send, and the daemon writes it, so the two cannot differ.
//
// This package may not import the injection library. A test in that library
// holds that SendHeader equals its header line for the same ID, the sender
// ataniq and the kind [SendKind]. The library's body rule (command.CheckBody),
// which [CheckSendText] does not apply, is applied to the text by the lead's
// holder before it writes anything.
func SendHeader(commandID string) (string, error) {
	if !validMessageID(commandID) {
		return "", ErrSendCommandID
	}
	return "[ataniq-msg id=" + commandID + " from=ataniq kind=" + SendKind + "]", nil
}

// SendText returns the whole text that reaches the lead: [SendHeader] of the
// command ID, a newline and the text. A text that [CheckSendText] refuses is
// its error, so the result is never over 4096 bytes. No error repeats the
// text.
func SendText(s LeadSend) (string, error) {
	header, err := SendHeader(s.CommandID)
	if err != nil {
		return "", err
	}
	if err := CheckSendText(s.Text); err != nil {
		return "", err
	}
	return header + "\n" + s.Text, nil
}

// The reasons of a send's receipt. Each goes with the result "not-done": with
// it nothing of this message was written to the lead. [SendEarlierRemoved]
// also goes with "done". A send can also end with a reason that other commands
// have, such as "launch-changed". The first six are the holder's own words.
const (
	// SendNotReady: the lead is working, or its screen is not one that takes
	// a message. The same text may be sent again later.
	SendNotReady = "not-ready"
	// SendBlocked: the lead waits for an answer to a dialog.
	SendBlocked = "blocked"
	// SendUntested: the lead's runtime and version are not qualified.
	SendUntested = "untested"
	// SendTextRefused: this text cannot be delivered.
	SendTextRefused = "text"
	// SendDisabled: the lead's holder takes no messages.
	SendDisabled = "disabled"
	// SendComposer: the lead's composer holds text that a send does not
	// remove, and nothing was written.
	SendComposer = "composer"
	// SendUnsettled: an earlier send to this launch is uncertain, and the
	// request does not name it in UncertainID.
	SendUnsettled = "unsettled"
	// SendEarlierRemoved: keys were written to remove the text that an earlier
	// send left unsent in the composer. With "done" that text was removed and
	// then this message was sent. With "not-done" the keys were written and
	// then a check refused: nothing of this message was written.
	SendEarlierRemoved = "earlier-removed"
)

// CodeSendRefused is the answer of [OpLeadSend] that the daemon gives a send it
// refused before its admission: nothing was admitted, nothing was written to
// the journal of sends but what a refusal already writes, and nothing reached
// the lead. Its message is the reason, exactly one of the words below. A send
// whose outcome is unknown, refused or not after its admission, is never
// answered this way. A desk older than this code shows it as a refusal of its
// code and keeps the draft.
const CodeSendRefused ErrorCode = "send-refused"

// The reasons of [CodeSendRefused], a closed list that [CodeInterruptRefused]
// shares: for an interrupt the words speak of that operation. None of them is
// a reason of a send's receipt: those come after an admission. A refusal of
// the lead's holder to take messages after admission stays the receipt's
// "disabled".
const (
	// SendRefusedWaiver: the waiver no longer permits send.
	SendRefusedWaiver = "waiver"
	// SendRefusedRate: the principal had six sends admitted in the last
	// minute. For an interrupt it means that the lead's last admitted
	// interrupt was less than [InterruptSpacing] ago.
	SendRefusedRate = "rate"
	// SendRefusedNotOffered: the lead does not take messages now, its launch
	// is not the current one, or its holder did not say in time that it takes
	// them.
	SendRefusedNotOffered = "not-offered"
	// SendRefusedNoSession: the home has no session.
	SendRefusedNoSession = "no-session"
	// SendRefusedWindow: no open window of this connection allows send on the
	// launch: it was never opened, it expired or closed, the desk is locked,
	// or the window holds another launch or epoch.
	SendRefusedWindow = "window"
	// SendRefusedAdmission: the desk refused the admission, before any
	// record, for another reason that the daemon names (a malformed request,
	// no randomness for the admission ID).
	SendRefusedAdmission = "admission"
)

// sendRefusals is the closed list of the reasons of [CodeSendRefused] and of
// [CodeInterruptRefused].
var sendRefusals = []string{SendRefusedWaiver, SendRefusedRate, SendRefusedNotOffered, SendRefusedNoSession,
	SendRefusedWindow, SendRefusedAdmission}

// SendRefusal returns the error body of a send refused before its admission
// for reason, which must be one of the list.
func SendRefusal(reason string) *ErrorBody {
	return refusalBody(CodeSendRefused, reason)
}

// refusalBody is the body of a refusal before admission with code: the reason
// when it is one of [sendRefusals], else [SendRefusedAdmission]. A send and an
// interrupt share the list and differ in the code.
func refusalBody(code ErrorCode, reason string) *ErrorBody {
	if !slices.Contains(sendRefusals, reason) {
		reason = SendRefusedAdmission
	}
	return &ErrorBody{Code: code, Message: reason}
}

// refusalReason reports whether err is an [*Error] with code, and returns its
// message when it is one of [sendRefusals], or "" for any other word.
func refusalReason(err error, code ErrorCode) (reason string, refused bool) {
	var e *Error
	if !errors.As(err, &e) || e.Code != code {
		return "", false
	}
	if slices.Contains(sendRefusals, e.Message) {
		return e.Message, true
	}
	return "", true
}

// SendRefusalReason reports whether err is the daemon's refusal of a send
// before its admission (an [*Error] with [CodeSendRefused]), and returns its
// reason when the reason is one of the list, or "" for a word this version
// does not know. The reason is never other text from the daemon.
func SendRefusalReason(err error) (reason string, refused bool) {
	return refusalReason(err, CodeSendRefused)
}

// LeadSend is the request of [OpLeadSend]. It is the only type here that has
// the text of a message. Everything kept or looked up later uses
// [LeadSend.Command].
type LeadSend struct {
	Version     int    `json:"v"`
	CommandID   string `json:"command_id"`
	Launch      string `json:"launch"`
	WindowEpoch uint64 `json:"window_epoch"`
	// UncertainID is the command ID of an earlier send to this launch whose
	// outcome is uncertain and which the operator has looked at.
	UncertainID string `json:"uncertain_id,omitempty"`
	Text        string `json:"text"`
}

// Command returns the record of the send: the same command with the SHA-256
// of the text in place of the text. The desk keeps it for a [ReceiptLookup],
// and the daemon takes the command's payload digest over it, so that the
// request and a later lookup have the same digest.
func (s LeadSend) Command() LeadCommand {
	sum := sha256.Sum256([]byte(s.Text))
	return LeadCommand{Version: s.Version, CommandID: s.CommandID, Launch: s.Launch, WindowEpoch: s.WindowEpoch,
		TextSHA256: hex.EncodeToString(sum[:]), UncertainID: s.UncertainID}
}

// Format keeps the text out of an error or a log line that prints the send.
func (s LeadSend) Format(f fmt.State, _ rune) {
	fmt.Fprintf(f, "%s with %d bytes of text, %+v", OpLeadSend, len(s.Text), s.Command())
}

// ErrSendText is wrapped by every error of [CheckSendText].
var ErrSendText = errors.New("clientapi: the text cannot be sent")

// CheckSendText checks the text of a send: 1 to [MaxSendText] bytes of valid
// UTF-8, only newlines and characters that [unicode.IsPrint] accepts, and not
// only spaces and newlines. These are the rules for the body of an injected
// message except one: this package does NOT apply the rule against a forged
// header (command.CheckBody), because it may not import the injection
// library. The lead's holder applies that rule before it writes anything. The
// error wraps [ErrSendText] and never repeats any of the text.
func CheckSendText(text string) error {
	switch {
	case len(text) > MaxSendText:
		return fmt.Errorf("%w: it is %d bytes, the limit is %d", ErrSendText, len(text), MaxSendText)
	case !utf8.ValidString(text):
		return fmt.Errorf("%w: it is not valid UTF-8", ErrSendText)
	case strings.ContainsFunc(text, func(r rune) bool { return r != '\n' && !unicode.IsPrint(r) }):
		return fmt.Errorf("%w: it has a character that is neither a newline nor printable", ErrSendText)
	case strings.Trim(text, " \n") == "":
		return fmt.Errorf("%w: it is empty", ErrSendText)
	}
	return nil
}

var errLeadSend = errors.New("invalid lead send")

// DecodeLeadSend reads the params of [OpLeadSend] strictly: exactly the
// members of a [LeadSend], each once, with a text that [CheckSendText] accepts
// and a record that [DecodeLeadCommand] accepts. The error is a fixed text.
func DecodeLeadSend(raw json.RawMessage) (LeadSend, error) {
	names := []string{"v", "command_id", "launch", "window_epoch", "text"}
	named := rawField(raw, "uncertain_id") != nil
	if named {
		names = append(names, "uncertain_id")
	}
	_, ok := strictObject(raw, names...)
	var s LeadSend
	if !ok || !utf8.Valid(raw) || json.Unmarshal(raw, &s) != nil || named != (s.UncertainID != "") || CheckSendText(s.Text) != nil {
		return LeadSend{}, errLeadSend
	}
	record, err := json.Marshal(s.Command())
	if err != nil {
		return LeadSend{}, errLeadSend
	}
	if _, err := DecodeLeadCommand(OpLeadSend, record); err != nil {
		return LeadSend{}, errLeadSend
	}
	return s, nil
}
