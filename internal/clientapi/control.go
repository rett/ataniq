package clientapi

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

const (
	OpLeadStop  = "lead.stop"
	OpBrakeStop = "lead.brake-stop"
)

// LeadCommand carries the desk's stable command ID and the launch the
// operator saw in the directory. The view-tier brake omits WindowEpoch.
type LeadCommand struct {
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
	case OpBrakeStop:
	default:
		return LeadCommand{}, errors.New("unknown lead command")
	}
	fields, ok := strictObject(raw, names...)
	var cmd LeadCommand
	if !ok || !strictVersion(fields["v"]) || json.Unmarshal(raw, &cmd) != nil || !validCommandName(cmd.CommandID) || (op == OpLeadStop && cmd.WindowEpoch == 0) || !validDirectoryLaunch(cmd.Launch) {
		return LeadCommand{}, errors.New("invalid lead command")
	}
	return cmd, nil
}

func validCommandName(s string) bool {
	return validBoundedID(s, 64) && !strings.ContainsAny(s, " \"\\")
}

func validDirectoryLaunch(s string) bool {
	rest, ok := strings.CutPrefix(s, "launch/")
	epoch, intent, found := strings.Cut(rest, "/")
	n, err := strconv.ParseUint(epoch, 10, 64)
	l := DirectoryLaunch{Epoch: n, Intent: intent}
	return ok && found && err == nil && l.Valid() && l.ID() == s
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
