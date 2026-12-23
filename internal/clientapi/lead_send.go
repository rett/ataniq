package clientapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxSendText is the longest text of a [LeadSend], in bytes. The whole text
// that reaches a lead is at most 4096 bytes and starts with a header line. 256
// bytes are kept for that line, so a text accepted here is never too long later.
const MaxSendText = 4096 - 256

// The reasons of a send's receipt with the result "not-done": nothing was
// written to the lead. A send can also end with a reason that other commands
// have, such as "launch-changed". The first five are the holder's own words.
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
	// SendUnsettled: an earlier send to this launch is uncertain, and the
	// request does not name it in UncertainID.
	SendUnsettled = "unsettled"
)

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
// library. The daemon's send handler must apply it, with its own test, before
// it writes the header. The error wraps [ErrSendText] and never repeats any of
// the text.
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
