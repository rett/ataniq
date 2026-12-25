package clientapi

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
)

const (
	OpStartRequest  = "lead.start-request"
	OpLeadStart     = "lead.start"
	OpLeadStop      = "lead.stop"
	OpBrakeStop     = "lead.brake-stop"
	OpLeadSend      = "lead.send"
	OpLeadInterrupt = "lead.interrupt"
	OpReceiptLookup = "lead.receipt"
)

// LeadCommand carries the desk's stable command ID and the launch the
// operator saw in the directory. The view-tier brake omits WindowEpoch.
type LeadCommand struct {
	Card        string `json:"card_id,omitempty"`
	Nonce       string `json:"nonce,omitempty"`
	Version     int    `json:"v"`
	CommandID   string `json:"command_id"`
	Launch      string `json:"launch"`
	WindowEpoch uint64 `json:"window_epoch,omitempty"`

	// Only the record of a send has these. See [LeadSend.Command].
	TextSHA256  string `json:"text_sha256,omitempty"`
	UncertainID string `json:"uncertain_id,omitempty"`
}

// ReceiptLookup is sent to the original target under OpReceiptLookup only.
// Op names the journal entry to compare, never an operation to dispatch.
type ReceiptLookup struct {
	Op      string      `json:"op"`
	Command LeadCommand `json:"command"`
}

// DecodeReceiptLookup accepts only commands that carry an admission ID
// in their reply. The command's own version and field rules apply.
func DecodeReceiptLookup(raw json.RawMessage) (ReceiptLookup, error) {
	fields, ok := strictObject(raw, "op", "command")
	op, valid := strictString(fields["op"])
	if !ok || !valid || (op != OpLeadStart && op != OpLeadStop && op != OpBrakeStop && op != OpLeadSend && op != OpLeadInterrupt) {
		return ReceiptLookup{}, errors.New("invalid receipt lookup")
	}
	cmd, err := DecodeLeadCommand(op, fields["command"])
	if err != nil {
		return ReceiptLookup{}, err
	}
	return ReceiptLookup{Op: op, Command: cmd}, nil
}

// DecodeLeadCommand requires the exact field set for this operation. For
// [OpLeadSend] that is the record of a send, which has the digest of the text.
// The request to send has the text itself. [DecodeLeadSend] reads it. The
// command ID of a send, and its uncertain ID, are message IDs (see
// [SendHeader]), so that every accepted send has a header line.
func DecodeLeadCommand(op string, raw json.RawMessage) (LeadCommand, error) {
	names := []string{"v", "command_id", "launch"}
	switch op {
	case OpLeadStop, OpLeadInterrupt:
		names = append(names, "window_epoch")
	case OpLeadStart:
		names = append(names, "window_epoch", "card_id")
	case OpStartRequest:
		names = []string{"v", "window_epoch", "launch", "nonce"}
	case OpLeadSend:
		names = append(names, "window_epoch", "text_sha256")
		if rawField(raw, "uncertain_id") != nil {
			names = append(names, "uncertain_id")
		}
	case OpBrakeStop:
	default:
		return LeadCommand{}, errors.New("unknown lead command")
	}
	fields, ok := strictObject(raw, names...)
	var cmd LeadCommand
	if !ok || !strictVersion(fields["v"]) || json.Unmarshal(raw, &cmd) != nil ||
		(op != OpBrakeStop && cmd.WindowEpoch == 0) ||
		(op != OpStartRequest && !validCommandName(cmd.CommandID)) ||
		(op == OpStartRequest && !controlHex(cmd.Nonce, 16, 64)) ||
		(op == OpLeadSend && (!controlHex(cmd.TextSHA256, 64, 64) || !validMessageID(cmd.CommandID) || cmd.UncertainID == cmd.CommandID ||
			(fields["uncertain_id"] != nil && !validMessageID(cmd.UncertainID)))) ||
		(op == OpLeadStart && (!strings.HasPrefix(cmd.Card, "cc-") || !controlHex(cmd.Card[3:], 32, 32))) {
		return LeadCommand{}, errors.New("invalid lead command")
	}
	if !validDirectoryLaunch(cmd.Launch) && !(cmd.Launch == "" && (op == OpStartRequest || op == OpLeadStart)) {
		return LeadCommand{}, errors.New("invalid launch")
	}
	return cmd, nil
}

func validCommandName(s string) bool {
	return validBoundedID(s, 64) && !strings.ContainsAny(s, " \"\\")
}

func validDirectoryLaunch(s string) bool {
	_, ok := ParseDirectoryLaunchID(s)
	return ok
}

// ParseDirectoryLaunchID accepts only the canonical ID of a valid launch.
func ParseDirectoryLaunchID(s string) (DirectoryLaunch, bool) {
	rest, ok := strings.CutPrefix(s, "launch/")
	epoch, intent, found := strings.Cut(rest, "/")
	n, err := strconv.ParseUint(epoch, 10, 64)
	l := DirectoryLaunch{Epoch: n, Intent: intent}
	if !ok || !found || err != nil || !l.Valid() || l.ID() != s {
		return DirectoryLaunch{}, false
	}
	return l, true
}

// LeadReceipt reports the journal's outcome. Launch is a full directory launch ID.
type LeadReceipt struct {
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
	Launch string `json:"launch,omitempty"`
	// UncertainID is on a send's not-done/[SendUnsettled] only: the message ID
	// of the send that the daemon holds the launch for. A receipt read from
	// the journal does not have it.
	UncertainID string `json:"uncertain_id,omitempty"`
}

// ReceiptReader looks up a previous admission for an unadvertised operation.
// OpReceiptLookup always takes this path, even when the original command
// is still offered. Recovery must never dispatch an effect.
type ReceiptReader interface {
	RecoverReceipt(ctx context.Context, target, op string, params json.RawMessage) *Admitted
}

// SendRefuser is a [ReceiptReader] that also answers an [OpLeadSend] that is
// not offered now and that RecoverReceipt found no admission for: the send
// was never admitted, so its answer is [CodeSendRefused] with a reason of
// [SendRefusalReason]'s list, not a refusal whose outcome the desk cannot
// tell. A nil body keeps the answer forbidden, as for a request that does not
// decode. The server takes no other code from it, and no refusal of an
// [OpLeadInterrupt]: an interrupt whose capability is gone answers forbidden,
// as a stop does.
type SendRefuser interface {
	RefuseSend(ctx context.Context, target string, params json.RawMessage) *ErrorBody
}

// refusedBeforeAdmission reports whether fail is the answer of a send or an
// interrupt refused before its admission: [CodeSendRefused] for [OpLeadSend],
// or [CodeInterruptRefused] for [OpLeadInterrupt], with a reason of the list.
func refusedBeforeAdmission(op string, fail *ErrorBody) bool {
	if fail == nil || !slices.Contains(sendRefusals, fail.Message) {
		return false
	}
	return (op == OpLeadSend && fail.Code == CodeSendRefused) || (op == OpLeadInterrupt && fail.Code == CodeInterruptRefused)
}

func controlHex(s string, min, max int) bool {
	if len(s) < min || len(s) > max {
		return false
	}
	return strings.Trim(s, "0123456789abcdef") == ""
}

type StartCardRef struct {
	ID        string `json:"card_id"`
	ShortCode string `json:"short_code"`
	ExpiresAt string `json:"expires_at"`
}
