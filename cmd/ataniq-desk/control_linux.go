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

	// opened is set when a status read showed requestID's window open on
	// this connection: the request is then answered, not waiting for the
	// seat. It goes with the request.
	opened bool

	// startTarget and startLaunch name the lead startCard was raised for. A
	// card that waits for the seat survives the row's absence only to be
	// checked against the status of that lead when the row returns.
	startTarget, startLaunch string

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

// can reports whether the desk offers op now. deriveView decides.
func (s deskState) can(op string) bool { return s.viewAt(time.Now()).Ops.has(op) }

func (s deskState) viewAt(now time.Time) deskView { return deriveView(s.viewInput(now)) }

// viewInput reduces the state to the facts deriveView reads.
func (s deskState) viewInput(now time.Time) viewInput {
	row, sel := s.row(), s.selection()
	in := viewInput{
		Locked:     s.status.Locked,
		Rows:       len(s.rows),
		RowPresent: row.Target != "",
		HasLaunch:  sel.Launch != "",
		StaleFirst: row.Launch == nil && row.Stale,
		Status:     s.statusFact(),
		Request:    requestNone,
		Card:       cardNone,
		StartCard:  s.startCard != "",
		Opened:     s.opened && s.requestID != "",
		Epoch:      sel.Epoch,
		Count:      sel.Count,
		Offered: deskOps{
			View:         s.offered(viewwire.OpViewOpen),
			Request:      s.offered(clientapi.OpWindowRequest),
			StartRequest: s.offered(clientapi.OpStartRequest),
			Start:        s.offered(clientapi.OpLeadStart),
			Stop:         s.offered(clientapi.OpLeadStop),
			Brake:        s.offered(clientapi.OpBrakeStop),
			Close:        s.offered(clientapi.OpWindowClose),
			Lock:         s.offered(clientapi.OpDeskLock),
		},
	}
	if s.requestID != "" {
		in.Request = requestHeldAway
		if sel.Target == s.requestTarget && sel.Launch == s.requestLaunch {
			in.Request = requestHeldHere
		}
	}
	if s.card.ID != "" {
		in.Card = cardExpired
		if now.Before(s.card.Expires) {
			in.Card = cardLive
		}
	}
	return in
}

// statusFact is what the last read of the selected lead's window status
// showed. Anything the desk could not read is unreadable.
func (s deskState) statusFact() statusFact {
	if s.row().Target == "" || s.statusUnavailable || !s.offered(clientapi.OpWindowStatus) {
		return statusUnreadable
	}
	sel, st := s.selection(), s.status
	switch {
	case s.requestID != "" && sel.Target == s.requestTarget &&
		st.PendingID != s.requestID && st.OpenedRequest != s.requestID:
		return statusDenied
	case sel.Epoch != 0 && st.PendingID != "":
		return statusOpenPending
	case sel.Epoch != 0:
		return statusOpen
	case st.Epoch != 0:
		return statusForeign
	case st.PendingID != "":
		return statusPending
	}
	return statusNone
}

type deskRPC interface {
	Hello(context.Context) (clientapi.ManagedHelloResult, error)
	Directory(context.Context, clientapi.TargetCapabilities) (clientapi.DirectoryListResult, error)
	Call(context.Context, string, string, any, any) error
}

// dropRequest forgets the window request the desk held.
func (s *deskState) dropRequest() {
	s.requestID, s.requestTarget, s.requestLaunch, s.opened = "", "", "", false
}

func (s *deskState) clearCard() {
	s.card = clientapi.DeskCard{}
	s.startCard, s.startTarget, s.startLaunch = "", "", ""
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
	if s.startCard != "" && sel.Target != "" && (sel.Target != s.startTarget || sel.Launch != s.startLaunch) {
		s.clearCard()
	}
	if sel.Target == "" {
		// The directory offers connection revocation but has no row status. Keep
		// only the window this parent requested and its last known lock state.
		s.status = clientapi.DeskWindowStatus{Epoch: old.Epoch, OpenedRequest: s.status.OpenedRequest, Locked: s.status.Locked}
		// Keep the card of the request, and a start card that still waits:
		// neither is shown without a row, and the status of the lead
		// confirms or ends them when it returns. An approved start card,
		// which the status does not show, is forgotten.
		if s.card.ID == "" || (s.card.ID != s.requestID && s.card.ID != s.startCard) {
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
		s.clearCard()
		s.confirm = desk.Confirmation{}
	}
	// A status read of the requested lead that shows the request neither
	// pending nor open says it ended, as a denial does: the desk holds no
	// request then, and a vanished row must not bring the close back. A
	// refused status read never gets here and keeps the request.
	if s.statusFact() == statusDenied {
		s.dropRequest()
	}
	if sel.Target == s.requestTarget && s.selection().Epoch != 0 {
		s.requestLaunch = sel.Launch
		s.opened = true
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
	// The reply says the card is pending, as a status read would.
	expires := card.Expires
	s.status.PendingID, s.status.ShortCode, s.status.PendingExpiresAt = card.ID, card.Code, &expires
	if op == clientapi.OpWindowRequest {
		s.opened = false
		s.requestID = card.ID
		s.requestTarget, s.requestLaunch = sel.Target, sel.Launch
	} else {
		s.startCard, s.startTarget, s.startLaunch = card.ID, sel.Target, sel.Launch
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
