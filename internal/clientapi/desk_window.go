package clientapi

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	OpWindowRequest    = "window.request"
	OpWindowStatus     = "window.status"
	OpWindowStopStatus = "window.stop-status"
)

// DeskStopStatus describes only a root-opened Stop on this parent. It
// carries no seat request, grant, comparison code or administrative data.
type DeskStopStatus struct {
	Version      int       `json:"v"`
	Target       string    `json:"target"`
	Launch       string    `json:"launch"`
	Epoch        uint64    `json:"window_epoch"`
	ExpiresAt    time.Time `json:"expires_at"`
	Coordinators *int      `json:"coordinator_count,omitempty"`
}

func DecodeDeskStopStatus(raw json.RawMessage, target, launch string) (DeskStopStatus, error) {
	names := []string{"v", "target", "launch", "window_epoch", "expires_at"}
	if rawField(raw, "coordinator_count") != nil {
		names = append(names, "coordinator_count")
	}
	fields, ok := strictObject(raw, names...)
	var s DeskStopStatus
	if !ok || !strictVersion(fields["v"]) || json.Unmarshal(raw, &s) != nil ||
		target == "" || s.Target != target || !validDirectoryLaunch(launch) || s.Launch != launch ||
		s.Epoch == 0 || s.ExpiresAt.IsZero() || (s.Coordinators != nil && *s.Coordinators < 0) {
		return DeskStopStatus{}, ErrBadResponse
	}
	return s, nil
}

// DeskWindowStatus is the projection the broker needs for the selected row.
// It is read only when advertised. The count is unknown when omitted and
// can never default to zero. Neither directory labels nor terminal output
// supply any of these fields.
type DeskWindowStatus struct {
	Version          int            `json:"v"`
	Target           string         `json:"target"`
	Launch           string         `json:"launch"`
	Epoch            uint64         `json:"window_epoch"`
	WindowLaunch     *string        `json:"window_launch,omitempty"`
	OpenedRequest    string         `json:"window_request_id"`
	PendingID        string         `json:"pending_id"`
	ApprovedCardID   string         `json:"approved_card_id,omitempty"`
	GrantExpiresAt   *time.Time     `json:"grant_expires_at,omitempty"`
	ShortCode        string         `json:"short_code,omitempty"`
	ExpiresAt        *time.Time     `json:"expires_at,omitempty"`
	PendingExpiresAt *time.Time     `json:"pending_expires_at,omitempty"`
	PendingRemaining *time.Duration `json:"pending_remaining_ns,omitempty"`
	Locked           bool           `json:"locked,omitempty"`
	Coordinators     *int           `json:"coordinator_count,omitempty"`
	DialogWaiting    *bool          `json:"dialog_waiting,omitempty"`

	// OfferedOps is every operation a window request for this row may name.
	// Read it with [DeskWindowStatus.Offers]. A daemon includes it only when
	// it offers an operation beyond stop and start, and then needs a desk of
	// the same release or newer: a desk from before this member refuses the
	// whole status when it is present.
	OfferedOps []string `json:"offered_ops,omitempty"`
}

// WindowOpSend is the word for [OpLeadSend] in a window request and in the
// OfferedOps of a [DeskWindowStatus].
const WindowOpSend = "send"

// Offers reports whether a window request for this row may name op. A status
// without the list is from a daemon that offers stop and start only.
func (s DeskWindowStatus) Offers(op string) bool {
	if s.OfferedOps == nil {
		return op == "stop" || op == "start"
	}
	return slices.Contains(s.OfferedOps, op)
}

// validOfferedOps accepts well-formed words this version does not know, so
// that a later daemon can offer more. An empty list is refused because the
// encoder would drop it, and a missing list means stop and start.
func validOfferedOps(ops []string) bool {
	if len(ops) == 0 || len(ops) > 16 {
		return false
	}
	for i, op := range ops {
		if op == "" || len(op) > 32 || strings.Trim(op, "abcdefghijklmnopqrstuvwxyz-") != "" || slices.Contains(ops[:i], op) {
			return false
		}
	}
	return true
}

// DecodeDeskWindowStatus requires the identity the caller actually selected.
// An open epoch and the ID of its opening request come as a pair.
func DecodeDeskWindowStatus(raw json.RawMessage, target, launch string) (DeskWindowStatus, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return DeskWindowStatus{}, ErrBadResponse
	}
	names := []string{"v", "target", "launch", "window_epoch", "window_request_id", "pending_id"}
	for _, name := range []string{"coordinator_count", "dialog_waiting", "short_code", "expires_at", "pending_expires_at", "pending_remaining_ns", "locked", "window_launch", "approved_card_id", "grant_expires_at", "offered_ops"} {
		if _, ok := fields[name]; ok {
			names = append(names, name)
		}
	}
	fields, ok := strictObject(raw, names...)
	var s DeskWindowStatus
	if !ok || !strictVersion(fields["v"]) || json.Unmarshal(raw, &s) != nil || s.Target != target || s.Launch != launch ||
		(s.Epoch == 0) != (s.OpenedRequest == "") || (s.OpenedRequest != "" && !controlHex(s.OpenedRequest, 32, 32)) ||
		!s.validWindowLaunch() || (fields["offered_ops"] != nil && !validOfferedOps(s.OfferedOps)) ||
		(s.ExpiresAt != nil && (s.Epoch == 0 || s.ExpiresAt.IsZero())) ||
		(fields["approved_card_id"] != nil) != (s.GrantExpiresAt != nil) ||
		(s.GrantExpiresAt != nil && (s.ExpiresAt == nil || s.ApprovedCardID == s.PendingID || s.GrantExpiresAt.IsZero() || !strings.HasPrefix(s.ApprovedCardID, "cc-") || !controlHex(strings.TrimPrefix(s.ApprovedCardID, "cc-"), 32, 32))) ||
		(s.PendingID != "" && !controlHex(strings.TrimPrefix(s.PendingID, "cc-"), 32, 32)) ||
		(s.ShortCode != "" && (s.PendingID == "" || !validDeskCode(s.ShortCode))) ||
		(s.PendingExpiresAt != nil && (s.PendingID == "" || s.PendingExpiresAt.IsZero())) ||
		(s.PendingRemaining != nil) != (s.PendingExpiresAt != nil && !strings.HasPrefix(s.PendingID, "cc-")) ||
		(s.PendingRemaining != nil && *s.PendingRemaining < 0) ||
		(s.Locked && (s.Epoch != 0 || s.PendingID != "")) || (s.Coordinators != nil && *s.Coordinators < 0) {
		return DeskWindowStatus{}, ErrBadResponse
	}
	return s, nil
}

func (s DeskWindowStatus) validWindowLaunch() bool {
	if s.WindowLaunch == nil {
		return s.Epoch == 0
	}
	held := *s.WindowLaunch
	return !s.Locked && (held == "" || validDirectoryLaunch(held)) && (s.Epoch != 0) == (held == s.Launch)
}

func validDeskCode(s string) bool {
	return len(s) == 7 && s[3] == '-' && strings.Trim(s[:3]+s[4:], "0123456789ABCDEFGHJKMNPQRSTVWXYZ") == ""
}

// DeskCard is the comparison code for one request on this connection.
type DeskCard struct {
	ID, Code  string
	Expires   time.Time
	Remaining time.Duration // window.request only, measured by the daemon at reply time
}

func DecodeDeskCard(op string, raw json.RawMessage) (DeskCard, error) {
	name := "request_id"
	if op == OpStartRequest {
		name = "card_id"
	} else if op != OpWindowRequest {
		return DeskCard{}, ErrBadResponse
	}
	names := []string{name, "short_code", "expires_at"}
	if op == OpWindowRequest {
		names = append(names, "remaining_ns")
	}
	fields, ok := strictObject(raw, names...)
	id, _ := strictString(fields[name])
	code, _ := strictString(fields["short_code"])
	idOK := controlHex(id, 32, 32)
	if op == OpStartRequest {
		idOK = strings.HasPrefix(id, "cc-") && controlHex(strings.TrimPrefix(id, "cc-"), 32, 32)
	}
	var expires time.Time
	if !ok || !idOK || !validDeskCode(code) ||
		json.Unmarshal(fields["expires_at"], &expires) != nil || expires.IsZero() {
		return DeskCard{}, ErrBadResponse
	}
	card := DeskCard{ID: id, Code: code, Expires: expires}
	if op == OpWindowRequest && (json.Unmarshal(fields["remaining_ns"], &card.Remaining) != nil || card.Remaining < 0) {
		return DeskCard{}, ErrBadResponse
	}
	return card, nil
}

func unknownDeskOutcome(localID string, err error) error {
	if !validCommandName(localID) {
		return err
	}
	return fmt.Errorf("Outcome unknown for command %s: %w", localID, err)
}

// DecodeDeskReceipt checks the admitted reply against the command the
// keyboard confirmed. Only the closed set of outcome words is displayed.
func DecodeDeskReceipt(raw json.RawMessage, id string) (LeadReceipt, error) {
	fields, ok := strictObject(raw, "command_id", "admission", "receipt")
	cmd, _ := strictString(fields["command_id"])
	admission, _ := strictString(fields["admission"])
	if !ok || cmd != id || !validRequestID(admission) {
		return LeadReceipt{}, unknownDeskOutcome(id, ErrBadResponse)
	}
	raw = fields["receipt"]
	var r LeadReceipt
	if !envelopeMembersOnce(raw) || !exactKeys(raw, "result", "reason", "launch", "uncertain_id") || json.Unmarshal(raw, &r) != nil ||
		(rawField(raw, "launch") != nil && !validDirectoryLaunch(r.Launch)) ||
		(rawField(raw, "uncertain_id") != nil && (r.Result != "not-done" || r.Reason != SendUnsettled ||
			!validMessageID(r.UncertainID) || r.UncertainID == id)) {
		return LeadReceipt{}, unknownDeskOutcome(id, ErrBadResponse)
	}
	switch r.Result {
	case "done", "not-done", "uncertain":
		return r, nil
	}
	return LeadReceipt{}, unknownDeskOutcome(id, ErrBadResponse)
}
