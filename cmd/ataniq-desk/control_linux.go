package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/leadctl/desk"
	"ataniq/internal/viewwire"
)

// deskState lives for exactly one parent stream. The seat's opening request
// must match one made on that stream before the window can be used.
type deskState struct {
	rows      []clientapi.DirectoryRow
	index     int
	caps      clientapi.TargetCapabilities
	status    clientapi.DeskWindowStatus
	requestID string
	card      clientapi.DeskCard
	startCard string
	confirm   desk.Confirmation
	note      string
}

func (s deskState) row() clientapi.DirectoryRow {
	if s.index >= 0 && s.index < len(s.rows) {
		return s.rows[s.index]
	}
	return clientapi.DirectoryRow{}
}
func (s deskState) selection() desk.Selection {
	row := s.row()
	sel := desk.Selection{Target: row.Target, Role: row.LeadRole, Count: -1, CardID: s.startCard}
	if row.Launch != nil {
		sel.Launch = row.Launch.ID()
	}
	count := s.status.Coordinators
	if !s.offered(clientapi.OpWindowStatus) {
		count = row.Coordinators
	} else if count != nil && row.Coordinators != nil && *count != *row.Coordinators {
		// Directory and status are separate reads. Confirm only a stable count.
		count = nil
	}
	if count != nil {
		sel.Count = *count
	}
	if s.requestID != "" && s.requestID == s.status.OpenedRequest {
		sel.Epoch = s.status.Epoch
	}
	return sel
}

func (s deskState) offered(op string) bool {
	return slices.Contains(s.caps[s.row().Target], op)
}
func (s deskState) can(op string) bool {
	if !s.offered(op) {
		return false
	}
	sel := s.selection()
	switch op {
	case viewwire.OpViewOpen:
		return sel.Launch != ""
	case clientapi.OpWindowRequest:
		return sel.Target != "" && (s.row().Launch != nil || !s.row().Stale) && sel.Epoch == 0 && s.status.Epoch == 0 && s.card.ID == ""
	case clientapi.OpStartRequest:
		return sel.Epoch != 0 && s.card.ID == "" && s.startCard == ""
	case clientapi.OpLeadStart:
		return sel.Epoch != 0 && sel.CardID != "" && s.card.ID == ""
	case clientapi.OpLeadStop:
		return sel.Epoch != 0 && sel.Count >= 0 && sel.Launch != ""
	case clientapi.OpBrakeStop:
		return sel.Count >= 0 && sel.Launch != ""
	}
	return false
}

type deskRPC interface {
	Hello(context.Context) (clientapi.ManagedHelloResult, error)
	Directory(context.Context, clientapi.TargetCapabilities) (clientapi.DirectoryListResult, error)
	Call(context.Context, string, string, any, any) error
}

func (s *deskState) clearCard() {
	s.card = clientapi.DeskCard{}
	s.startCard = ""
}
func (s *deskState) forgetSelection() {
	s.status = clientapi.DeskWindowStatus{}
	s.confirm = desk.Confirmation{}
	s.clearCard()
}

// Only a forbidden directory.list signals that hello may have named a
// superseded list target. Other refusals keep their operation's meaning.
var errStaleDirectory = errors.New("directory target superseded")

// refresh pins by target and launch, never by the position of the row or
// display label. A change discards the card and any half-entered action.
func (s *deskState) refresh(ctx context.Context, c deskRPC) error {
	old := s.selection()
	hello, err := c.Hello(ctx)
	if err != nil {
		return err
	}
	list, err := c.Directory(ctx, hello.Capabilities)
	if err != nil {
		var refusal *clientapi.Error
		if errors.As(err, &refusal) && refusal.Code == clientapi.CodeForbidden {
			return errors.Join(errStaleDirectory, err)
		}
		return err
	}
	s.rows, s.caps = list.Rows, hello.Capabilities
	s.index = slices.IndexFunc(list.Rows, func(r clientapi.DirectoryRow) bool { return r.Target == old.Target })
	if s.index < 0 && old.Target == "" && len(s.rows) > 0 {
		s.index = 0
	}
	sel := s.selection()
	if old.Target != sel.Target || old.Launch != sel.Launch {
		s.forgetSelection()
	}
	s.status = clientapi.DeskWindowStatus{}
	if s.offered(clientapi.OpWindowStatus) {
		var raw json.RawMessage
		if err := c.Call(ctx, sel.Target, clientapi.OpWindowStatus, map[string]any{"v": 1, "launch": sel.Launch}, &raw); err != nil {
			return err
		}
		s.status, err = clientapi.DecodeDeskWindowStatus(raw, sel.Target, sel.Launch)
		if err != nil {
			return err
		}
		if old.Epoch != 0 && s.selection().Epoch != old.Epoch {
			s.requestID = ""
			s.clearCard()
			s.confirm = desk.Confirmation{}
		}
		if s.card.ID != "" && s.status.PendingID == s.card.ID && s.status.ShortCode == s.card.Code && s.status.PendingExpiresAt != nil {
			s.card.Expires = *s.status.PendingExpiresAt
		}
		if s.card.ID != "" && s.status.PendingID != s.card.ID {
			if s.startCard != "" && s.offered(clientapi.OpLeadStart) && s.selection().Epoch != 0 {
				s.card = clientapi.DeskCard{}
			} else {
				s.clearCard()
			}
		}
	}
	if !s.card.Expires.IsZero() && !time.Now().Before(s.card.Expires) {
		s.clearCard()
	}
	if s.startCard != "" && s.card.ID == "" && !s.offered(clientapi.OpLeadStart) {
		s.clearCard()
	}
	if s.confirm.Op != "" && (s.selection() != s.confirm.Selection || !s.can(s.confirm.Op)) {
		s.confirm = desk.Confirmation{}
	}
	return nil
}

func freshID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *deskState) request(ctx context.Context, c deskRPC, op string) error {
	if !s.can(op) {
		return nil
	}
	sel := s.selection()
	params := map[string]any{"nonce": freshID()}
	switch op {
	case clientapi.OpWindowRequest:
		params["targets"] = []map[string]string{{"target": sel.Target, "launch_id": sel.Launch}}
		params["ops"] = []string{"stop", "start"}
	case clientapi.OpStartRequest:
		params["v"] = 1
		params["launch"], params["window_epoch"] = sel.Launch, sel.Epoch
	default:
		return errors.New("unknown desk request")
	}
	var raw json.RawMessage
	if err := c.Call(ctx, sel.Target, op, params, &raw); err != nil {
		return err
	}
	card, err := clientapi.DecodeDeskCard(op, raw)
	if err != nil {
		return err
	}
	if !time.Now().Before(card.Expires) {
		return errors.New("seat card expired")
	}
	s.card = card
	if op == clientapi.OpWindowRequest {
		s.requestID = card.ID
	} else {
		s.startCard = card.ID
	}
	return nil
}

// submit is entered only on an explicit confirmation. Repeat the read first
// so a changed launch, epoch, count, capability or grant cancels the action.
func (s *deskState) submit(ctx context.Context, c deskRPC, shown desk.Confirmation, outcome *string) error {
	s.confirm = desk.Confirmation{}
	if err := s.refresh(ctx, c); err != nil {
		return err
	}
	if s.selection() != shown.Selection || !s.can(shown.Op) {
		s.note = "Selection or permission changed. Action cancelled."
		return nil
	}
	id := freshID()
	cmd := clientapi.LeadCommand{Version: 1, CommandID: id, Launch: shown.Launch}
	if shown.Op != clientapi.OpBrakeStop {
		cmd.WindowEpoch = shown.Epoch
	}
	if shown.Op == clientapi.OpLeadStart {
		cmd.Card = shown.CardID
		s.clearCard()
	}
	var raw json.RawMessage
	*outcome = "Outcome unknown for command " + id
	s.note = *outcome
	if err := c.Call(ctx, shown.Target, shown.Op, cmd, &raw); err != nil {
		var refused *clientapi.Error
		if errors.As(err, &refused) {
			*outcome = refused.Error() + " (" + id + ")"
		}
		return err
	}
	receipt, err := clientapi.DecodeDeskReceipt(raw, id)
	if err != nil {
		return err
	}
	s.note = fmt.Sprintf("%s: %s (%s)", shown.Op, receipt.Result, id)
	*outcome = s.note
	return nil
}

// Only directory identity words may be interpolated in a confirmation.
func confirmable(s desk.Selection) bool {
	return s.Role != "" && len(s.Role) <= 128 && strings.Trim(s.Role, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789./_-") == ""
}
