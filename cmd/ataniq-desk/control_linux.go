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
	rows   []clientapi.DirectoryRow
	index  int
	caps   clientapi.TargetCapabilities
	status clientapi.DeskWindowStatus
	// statusUnavailable is set when the desk cannot read the window status of
	// the selected row: the daemon refused the last window.status read (the
	// row may have left between the directory read and the status read) or
	// hello no longer offers it (a root break-glass window). status then
	// holds nothing, whatever it held before, and no card is shown.
	statusUnavailable bool
	requestID         string
	card              clientapi.DeskCard
	startCard         string
	confirm           desk.Confirmation
	note              string

	// requestTarget and requestLaunch name the lead requestID was made on. A
	// status read of that lead which shows the request neither pending nor
	// open retires it.
	requestTarget, requestLaunch string

	// lastTarget and lastLaunch name the lead last selected. While this
	// connection's window request is live they stand in for a selection that
	// a vanished row emptied, so the row finds its lead again when it returns.
	lastTarget, lastLaunch string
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
	return slices.Contains(s.caps[s.operationTarget(op)], op)
}
func (s deskState) can(op string) bool {
	if !s.offered(op) {
		return false
	}
	sel := s.selection()
	switch op {
	case viewwire.OpViewOpen:
		return sel.Launch != ""
	case clientapi.OpWindowClose:
		// Without a row the desk cannot read whether the seat approved this
		// connection's request, so the close stays offered while it is live.
		// So it does while the status still reports the request pending, even
		// when the card ran out first.
		return sel.Epoch != 0 || (s.requestID != "" && (sel.Target == "" || s.statusUnavailable || s.card.ID == s.requestID || s.status.PendingID == s.requestID))
	case clientapi.OpDeskLock:
		return !s.status.Locked
	case clientapi.OpWindowRequest:
		return sel.Target != "" && !s.statusUnavailable && (s.row().Launch != nil || !s.row().Stale) && sel.Epoch == 0 && s.status.Epoch == 0 && s.card.ID == "" && s.status.PendingID == ""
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
	if old.Target != "" {
		s.lastTarget, s.lastLaunch = old.Target, old.Launch
	} else if s.requestID != "" {
		old.Target, old.Launch = s.lastTarget, s.lastLaunch
	}
	prompt := s.confirm
	// Until a status read of this pass succeeds the desk does not know the
	// window status, whatever the last pass read: a pass that fails leaves it
	// unknown, so no card is shown from it.
	s.statusUnavailable = true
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
	// Pick the first row only when the desk holds no request or window of its
	// own: moving to another row would forget the card and the epoch the
	// connection-wide close needs while the row they belong to is gone.
	if s.index < 0 && old.Target == "" && len(s.rows) > 0 && s.requestID == "" && s.card.ID == "" {
		s.index = 0
	}
	sel := s.selection()
	if sel.Target != "" && (old.Target != sel.Target || old.Launch != sel.Launch) {
		s.forgetSelection()
	}
	if sel.Target == "" {
		// The directory offers connection revocation but has no row status. Keep
		// only the window this parent requested and its last known lock state.
		s.status = clientapi.DeskWindowStatus{Epoch: old.Epoch, OpenedRequest: s.status.OpenedRequest, Locked: s.status.Locked}
		if s.card.ID != s.requestID || s.startCard != "" {
			s.clearCard()
		}
	} else {
		s.status = clientapi.DeskWindowStatus{}
	}
	if s.offered(clientapi.OpWindowStatus) {
		var raw json.RawMessage
		err := c.Call(ctx, sel.Target, clientapi.OpWindowStatus, map[string]any{"v": 1, "launch": sel.Launch}, &raw)
		var refusal *clientapi.Error
		switch {
		case errors.As(err, &refusal) && refusal.Code == clientapi.CodeForbidden:
			// The parent is authenticated and answered: this read is refused,
			// as when the row left after the directory read. Ending the
			// session would close the parent and withdraw the request the
			// desk keeps, so keep both, show no window state or comparison
			// code, and let the next refresh read the status again. A lost
			// connection or a malformed answer still ends the refresh.
			s.status = clientapi.DeskWindowStatus{}
		case err != nil:
			return err
		default:
			if err := s.readStatus(raw, sel, old); err != nil {
				return err
			}
		}
	}
	if !s.card.Expires.IsZero() && !time.Now().Before(s.card.Expires) {
		s.clearCard()
	}
	if s.startCard != "" && s.card.ID == "" && !s.offered(clientapi.OpLeadStart) {
		s.clearCard()
	}
	if prompt.Op != "" {
		if s.canSubmit(prompt) {
			s.confirm = prompt
		} else {
			s.confirm = desk.Confirmation{}
		}
	}
	return nil
}

// readStatus takes a window.status answer for sel, and retires or refreshes
// what the desk holds by it.
func (s *deskState) readStatus(raw json.RawMessage, sel, old desk.Selection) error {
	var err error
	s.status, err = clientapi.DecodeDeskWindowStatus(raw, sel.Target, sel.Launch)
	if err != nil {
		return err
	}
	s.statusUnavailable = false
	if old.Epoch != 0 && s.selection().Epoch != old.Epoch {
		s.requestID = ""
		s.clearCard()
		s.confirm = desk.Confirmation{}
	}
	// A status read of the requested lead that shows the request neither
	// pending nor open says it ended, as a denial does: the desk holds no
	// request then, and a vanished row must not bring the close back. A
	// refused status read never gets here and keeps the request.
	if s.requestID != "" && sel.Target == s.requestTarget && sel.Launch == s.requestLaunch &&
		s.status.PendingID != s.requestID && s.status.OpenedRequest != s.requestID {
		s.requestID, s.requestTarget, s.requestLaunch = "", "", ""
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
		s.requestTarget, s.requestLaunch = sel.Target, sel.Launch
	} else {
		s.startCard = card.ID
	}
	return nil
}

// A close or lock reduces access across the connection. A changed row or
// epoch cannot invalidate that intent. Lead commands bind the full selection.
func (s deskState) canSubmit(c desk.Confirmation) bool {
	switch c.Op {
	case clientapi.OpWindowClose:
		return s.offered(c.Op)
	case clientapi.OpDeskLock:
		return s.can(c.Op)
	default:
		return s.selection() == c.Selection && s.can(c.Op)
	}
}

// errReadFailed marks a failed read that an action made before it acted. Such
// a read ends the session like any other failed read: the refusal is not the
// action's, and the screen it would leave still holds what the desk could not
// confirm.
var errReadFailed = errors.New("read before the action failed")

// reread is refresh for an action: a failure other than a superseded
// directory, which the caller retries, is marked as a failed read.
func (s *deskState) reread(ctx context.Context, c deskRPC) error {
	err := s.refresh(ctx, c)
	if err == nil || errors.Is(err, errStaleDirectory) {
		return err
	}
	return errors.Join(errReadFailed, err)
}

// submit re-reads the facts and capabilities after explicit confirmation.
func (s *deskState) submit(ctx context.Context, c deskRPC, shown desk.Confirmation, outcome *string) error {
	s.confirm = desk.Confirmation{}
	if err := s.reread(ctx, c); err != nil {
		return err
	}
	if !s.canSubmit(shown) {
		s.note = "Selection or permission changed. Action cancelled."
		return nil
	}
	if revocation(shown.Op) {
		return s.revoke(ctx, c, shown.Op, outcome)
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
