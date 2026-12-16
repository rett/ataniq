package clientapi

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

const (
	OpStartRequest = "lead.start-request"
	OpLeadStart    = "lead.start"
	OpLeadStop     = "lead.stop"
	OpBrakeStop    = "lead.brake-stop"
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
}

// DecodeLeadCommand requires the exact field set for this operation.
func DecodeLeadCommand(op string, raw json.RawMessage) (LeadCommand, error) {
	names := []string{"v", "command_id", "launch"}
	switch op {
	case OpLeadStop:
		names = append(names, "window_epoch")
	case OpLeadStart:
		names = append(names, "window_epoch", "card_id")
	case OpStartRequest:
		names = []string{"v", "window_epoch", "launch", "nonce"}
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
}

// ReceiptReader looks up a previous admission when the operation is no
// longer advertised. Recovery must never dispatch an effect.
type ReceiptReader interface {
	RecoverReceipt(ctx context.Context, target, op string, params json.RawMessage) *Admitted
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
