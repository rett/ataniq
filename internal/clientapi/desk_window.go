package clientapi

import (
	"encoding/json"
	"strings"
	"time"
)

const (
	OpWindowRequest = "window.request"
	OpWindowStatus  = "window.status"
)

// DeskWindowStatus is the projection the broker needs for the selected row.
// It is read only when advertised. The count is unknown when omitted and
// can never default to zero. Neither directory labels nor terminal output
// supply any of these fields.
type DeskWindowStatus struct {
	Target        string
	Launch        string
	Epoch         uint64
	OpenedRequest string
	PendingID     string
	Coordinators  *int
	DialogWaiting bool
}

// DecodeDeskWindowStatus requires the identity the caller actually selected.
// An open epoch and the ID of its opening request come as a pair.
func DecodeDeskWindowStatus(raw json.RawMessage, target, launch string) (DeskWindowStatus, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return DeskWindowStatus{}, ErrBadResponse
	}
	names := []string{"v", "target", "launch", "window_epoch", "window_request_id", "pending_id", "dialog_waiting"}
	if _, ok := fields["coordinator_count"]; ok {
		names = append(names, "coordinator_count")
	}
	fields, ok := strictObject(raw, names...)
	var s DeskWindowStatus
	if !ok || !strictVersion(fields["v"]) || json.Unmarshal(fields["target"], &s.Target) != nil || s.Target != target ||
		json.Unmarshal(fields["launch"], &s.Launch) != nil || s.Launch != launch ||
		json.Unmarshal(fields["window_epoch"], &s.Epoch) != nil ||
		json.Unmarshal(fields["window_request_id"], &s.OpenedRequest) != nil ||
		json.Unmarshal(fields["pending_id"], &s.PendingID) != nil || json.Unmarshal(fields["dialog_waiting"], &s.DialogWaiting) != nil ||
		(s.Epoch == 0) != (s.OpenedRequest == "") || (s.OpenedRequest != "" && !controlHex(s.OpenedRequest, 32, 32)) {
		return DeskWindowStatus{}, ErrBadResponse
	}
	if count, present := fields["coordinator_count"]; present {
		var n int
		if json.Unmarshal(count, &n) != nil || n < 0 {
			return DeskWindowStatus{}, ErrBadResponse
		}
		s.Coordinators = &n
	}
	return s, nil
}

// DeskCard is the comparison code for one request on this connection.
type DeskCard struct {
	ID, Code string
	Expires  time.Time
}

func DecodeDeskCard(op string, raw json.RawMessage) (DeskCard, error) {
	name := "request_id"
	if op == OpStartRequest {
		name = "card_id"
	} else if op != OpWindowRequest {
		return DeskCard{}, ErrBadResponse
	}
	fields, ok := strictObject(raw, name, "short_code", "expires_at")
	id, _ := strictString(fields[name])
	code, _ := strictString(fields["short_code"])
	digits := "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	idOK := controlHex(id, 32, 32)
	if op == OpStartRequest {
		idOK = strings.HasPrefix(id, "cc-") && controlHex(strings.TrimPrefix(id, "cc-"), 32, 32)
	}
	var expires time.Time
	if !ok || !idOK || len(code) != 7 || code[3] != '-' || strings.Trim(code[:3]+code[4:], digits) != "" ||
		json.Unmarshal(fields["expires_at"], &expires) != nil || expires.IsZero() {
		return DeskCard{}, ErrBadResponse
	}
	return DeskCard{id, code, expires}, nil
}

// DecodeDeskReceipt checks the admitted reply against the command the
// keyboard confirmed. Only the closed set of outcome words is displayed.
func DecodeDeskReceipt(raw json.RawMessage, id string) (LeadReceipt, error) {
	fields, ok := strictObject(raw, "command_id", "admission", "receipt")
	cmd, _ := strictString(fields["command_id"])
	admission, _ := strictString(fields["admission"])
	if !ok || cmd != id || !validRequestID(admission) {
		return LeadReceipt{}, ErrBadResponse
	}
	raw = fields["receipt"]
	var r LeadReceipt
	if !envelopeMembersOnce(raw) || !exactKeys(raw, "result", "reason", "launch") || json.Unmarshal(raw, &r) != nil {
		return LeadReceipt{}, ErrBadResponse
	}
	switch r.Result {
	case "done", "not-done", "uncertain":
		return r, nil
	}
	return LeadReceipt{}, ErrBadResponse
}
