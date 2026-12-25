package leaddaemon

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
)

// Only the authenticated parent stream receives these capabilities. The
// mutating desk methods check the connection again under the control mutex.
func (h *deskOperations) windowOperation(ctx context.Context, target, op string, raw json.RawMessage) (any, *clientapi.ErrorBody) {
	p, pok := clientapi.PrincipalFromContext(ctx)
	conn, cok := clientapi.ConnFromContext(ctx)
	if !pok || !cok {
		return nil, controlForbidden
	}
	switch op {
	case clientapi.OpWindowRequest:
		return h.requestWindow(ctx, p, conn, target, raw)
	case clientapi.OpWindowStatus, clientapi.OpWindowStopStatus:
		launch, ok := clientapi.DecodeWindowStatusParams(raw)
		if !ok || (op == clientapi.OpWindowStopStatus && launch == "") {
			return nil, controlForbidden
		}
		return h.windowStatus(ctx, p, conn, target, launch, op)
	}
	if !clientapi.EmptyWindowParams(raw) {
		return nil, controlForbidden
	}
	receipt := clientapi.RevocationReceipt{Effect: "closed", Journal: "available"}
	var err error
	if op == clientapi.OpDeskLock {
		err = h.m.desk.LockFromConsoleWithReply(p, conn, func() bool { return clientapi.EndControlAfterReply(ctx) })
		receipt.Effect = "locked"
	} else {
		err = h.m.desk.CloseFromConsole(p, conn)
	}
	if err != nil && !errors.Is(err, deskcontrol.ErrRevocationUnrecorded) {
		return nil, controlForbidden
	}
	if err != nil || !h.m.journal.Available() {
		receipt.Journal = "unavailable"
	}
	return receipt, nil
}

// Check the grant independently for hello and for the read. The caller
// supplies a current row from this principal's directory in both cases.
func (h *deskOperations) rootStopStatus(st deskcontrol.State, p clientapi.Principal, conn clientapi.ConnID, row clientapi.DirectoryRow) (clientapi.DeskStopStatus, bool) {
	w := st.Window
	if !st.HasConn || st.Conn != conn || st.Locked || w == nil || !w.BreakGlass ||
		w.Principal != p || w.Conn != conn || w.Request != "" || w.Epoch == 0 ||
		!slices.Contains(w.Ops, deskcontrol.OpStop) || row.Target == "" || row.Launch == nil || !row.Launch.Valid() ||
		!slices.Contains(w.Targets, deskcontrol.TargetRef{Target: deskcontrol.Target(row.Target), Launch: rowLaunch(row)}) {
		return clientapi.DeskStopStatus{}, false
	}
	// Keep the wall deadline stable across confirmation reads. Also
	// enforce the elapsed limits even if the wall clock moved backwards.
	now, wall := h.replyTime()
	expires := w.AbsoluteDeadline.Round(0)
	if w.IdleDeadline.Round(0).Before(expires) {
		expires = w.IdleDeadline.Round(0)
	}
	if !now.Before(w.IdleDeadline) || !now.Before(w.AbsoluteDeadline) || !wall.Before(expires) {
		return clientapi.DeskStopStatus{}, false
	}
	return clientapi.DeskStopStatus{
		Version: 1, Target: row.Target, Launch: row.Launch.ID(), Epoch: w.Epoch,
		ExpiresAt: expires, Coordinators: row.Coordinators,
	}, true
}

func (h *deskOperations) requestWindow(ctx context.Context, p clientapi.Principal, conn clientapi.ConnID, target string, raw json.RawMessage) (any, *clientapi.ErrorBody) {
	params, ok := clientapi.DecodeWindowRequest(raw)
	if !ok || !slices.ContainsFunc(params.Targets, func(ref clientapi.WindowTarget) bool { return ref.Target == target }) {
		return nil, controlForbidden
	}
	req := deskcontrol.WindowRequest{Nonce: params.Nonce}
	for _, ref := range params.Targets {
		req.Targets = append(req.Targets, deskcontrol.TargetRef{Target: deskcontrol.Target(ref.Target), Launch: deskcontrol.LaunchID(strings.TrimPrefix(ref.Launch, "launch/"))})
	}
	for _, op := range params.Ops {
		req.Ops = append(req.Ops, deskcontrol.Op(op))
	}
	// A window may list send, or interrupt, only for leads that are offered it
	// now, asked once each for each of the two within one bound for all of
	// them (sendQuestionBound). A desk composed without an operation refuses
	// it itself, as before.
	send := h.m.sendBuilt && slices.Contains(req.Ops, deskcontrol.OpSend)
	interrupt := h.m.interruptBuilt && slices.Contains(req.Ops, deskcontrol.OpInterrupt)
	if send || interrupt {
		bounded, cancel := context.WithTimeout(ctx, sendQuestionBound)
		offered := (!send || h.offersSend(bounded, p, req.Targets...)) && (!interrupt || h.interrupts.offers(bounded, p, req.Targets...))
		cancel()
		if !offered {
			return nil, controlForbidden
		}
	}
	cards := h.m.cards.Load()
	if cards == nil || !cards.Reachable() {
		return startFailure("seat-unreachable", "decisions need the seat")
	}
	var prepared *heldCard
	var prepareErr error
	info, err := h.m.desk.RequestWithCard(p, conn, req, func(info deskcontrol.RequestInfo) string {
		prepared, prepareErr = cards.prepareRequest(info)
		if prepareErr != nil {
			return ""
		}
		return prepared.digest
	})
	if err != nil {
		return nil, controlForbidden
	}
	// Request returned after its journal sink. An unrecorded request must
	// never acquire a seat card.
	if !h.m.journal.Available() {
		h.m.desk.WithdrawUnraised(p, conn, info.ID)
		return nil, controlForbidden
	}
	var card CardRef
	err = prepareErr
	if err == nil {
		card, err = cards.publishRequest(prepared)
	}
	if err != nil {
		h.m.desk.WithdrawUnraised(p, conn, info.ID)
		if errors.Is(err, ErrSeatUnreachable) {
			return startFailure("seat-unreachable", "decisions need the seat")
		}
		return nil, controlForbidden
	}
	now, wallNow := h.replyTime()
	return struct {
		RequestID deskcontrol.RequestID `json:"request_id"`
		Code      string                `json:"short_code"`
		Expires   time.Time             `json:"expires_at"`
		Remaining time.Duration         `json:"remaining_ns"`
	}{info.ID, card.Code, pendingExpiry(card.ExpiresAt, now, wallNow), max(0, card.ExpiresAt.Sub(now))}, nil
}

func (h *deskOperations) windowStatus(ctx context.Context, p clientapi.Principal, conn clientapi.ConnID, target, launch, op string) (any, *clientapi.ErrorBody) {
	rows := h.m.rowsOf(p)
	i := slices.IndexFunc(rows, func(r clientapi.DirectoryRow) bool { return r.Target == target })
	if i < 0 {
		return nil, controlForbidden
	}
	row := rows[i]
	if (row.Launch == nil && launch != "") || (row.Launch != nil && row.Launch.ID() != launch) {
		return nil, controlForbidden
	}
	st := h.m.desk.State(p)
	if op == clientapi.OpWindowStopStatus {
		if s, ok := h.rootStopStatus(st, p, conn, row); ok {
			return s, nil
		}
		return nil, controlForbidden
	}
	if !st.HasConn || st.Conn != conn {
		return nil, controlForbidden
	}
	s := clientapi.DeskWindowStatus{Version: 1, Target: target, Launch: launch, Locked: st.Locked, Coordinators: row.Coordinators, DialogWaiting: row.DialogWaiting}
	if w := st.Window; w != nil {
		if w.BreakGlass || w.Conn != conn || w.Request == "" {
			return nil, controlForbidden
		}
		for _, held := range w.Targets {
			if string(held.Target) != target {
				continue
			}
			heldLaunch := ""
			if held.Launch != "" {
				heldLaunch = "launch/" + string(held.Launch)
			}
			s.WindowLaunch = &heldLaunch
			if heldLaunch == launch {
				s.Epoch, s.OpenedRequest = w.Epoch, string(w.Request)
			}
			break
		}
	}
	ref := deskcontrol.TargetRef{Target: deskcontrol.Target(target), Launch: rowLaunch(row)}
	var pending CardRef
	req := st.Pending
	windowPending := req != nil && req.Conn == conn && slices.Contains(req.Targets, ref)
	if windowPending {
		pending = CardRef{ID: string(req.ID), Code: req.Code, ExpiresAt: req.ExpiresAt}
	} else if cards := h.m.cards.Load(); cards != nil && s.Epoch != 0 {
		var deciding bool
		pending, deciding = cards.pendingStart(p, conn, s.Epoch, row)
		if deciding {
			return nil, controlForbidden
		}
	}
	now, wallNow := h.replyTime()
	if s.Epoch != 0 {
		expires := windowStatusExpiry(st.Window, now, wallNow)
		s.ExpiresAt = &expires
	}
	if pending.ID != "" {
		expires := pendingExpiry(pending.ExpiresAt, now, wallNow)
		s.PendingID, s.ShortCode, s.PendingExpiresAt = pending.ID, pending.Code, &expires
		if windowPending {
			remaining := max(0, pending.ExpiresAt.Sub(now))
			s.PendingRemaining = &remaining
		}
	}
	if h.starts != nil && s.Epoch != 0 {
		if id, a := h.starts.latestApproval(p, conn, s.Epoch, ref); id != "" {
			expires := wallNow.Add(min(a.expires.Sub(wallNow), a.elapsedDeadline.Sub(now)))
			s.ApprovedCardID, s.GrantExpiresAt = id, &expires
			if s.PendingID == id {
				s.PendingID, s.ShortCode, s.PendingExpiresAt = "", "", nil
			}
		}
	}
	// The list is there only when it offers more than stop and start: the
	// row's holder says, in one status call for each of the two, that it takes
	// messages or an interrupt. Both calls share one sendQuestionBound. A
	// status read is of this one row: no other row's holder is asked, and a
	// holder that does not answer in time takes neither, so the read never
	// waits on a holder longer than the bound and never fails for it.
	if !st.Locked {
		bounded, cancel := context.WithTimeout(ctx, sendQuestionBound)
		defer cancel()
		var more []string
		if h.offersSend(bounded, p, ref) {
			more = append(more, clientapi.WindowOpSend)
		}
		if h.interrupts.offers(bounded, p, ref) {
			more = append(more, clientapi.WindowOpInterrupt)
		}
		if more != nil {
			s.OfferedOps = append([]string{string(deskcontrol.OpStop), string(deskcontrol.OpStart)}, more...)
		}
	}
	return s, nil
}

func replyClock(now func() time.Time) func() (elapsed, wall time.Time) {
	return func() (time.Time, time.Time) {
		t := now()
		return t, t.Round(0)
	}
}

func pendingExpiry(deadline, elapsedNow, wallNow time.Time) time.Time {
	return wallNow.Add(deadline.Sub(elapsedNow))
}

// Project the two elapsed limits onto the current wall clock. The wall
// reading captured in the absolute deadline is the close signed on the card.
func windowStatusExpiry(w *deskcontrol.Window, elapsedNow, wallNow time.Time) time.Time {
	left := min(w.IdleDeadline.Sub(elapsedNow), w.AbsoluteDeadline.Sub(elapsedNow), w.AbsoluteDeadline.Round(0).Sub(wallNow))
	return wallNow.Add(left)
}

// A deciding card has been claimed, but its grant may not yet be stored.
// Refuse this read until both sides of the decision can be reconciled.
func (s *ControlCards) pendingStart(p clientapi.Principal, conn clientapi.ConnID, epoch uint64, row clientapi.DirectoryRow) (pending CardRef, deciding bool) {
	hash := deskcontrol.HashConn(conn)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range s.cards {
		c := h.card
		if c.Kind != controlcard.KindStart || h.principal != p || h.epoch != epoch || c.Desk.Conn == nil || c.Desk.Conn.Hash != hash ||
			(h.state != cgDeciding && (h.state != cgPending || !s.cfg.Now().Before(h.expires))) {
			continue
		}
		a := c.Start
		if a.Key.Home != row.Authority || a.Key.Project != row.ProjectID || a.Role != row.LeadRole ||
			a.Head.Generation != strconv.FormatUint(row.Generation, 10) || a.Head.BindingID != row.BindingID {
			continue
		}
		if prior := a.Supersedes; prior != nil {
			if row.Launch == nil || prior.RoleEpoch != strconv.FormatUint(row.Launch.Epoch, 10) || prior.Intent != row.Launch.Intent {
				continue
			}
		} else if row.Launch != nil {
			continue
		}
		if h.state == cgDeciding {
			return CardRef{}, true
		}
		return CardRef{ID: c.ID, Code: c.Code, ExpiresAt: h.expires}, false
	}
	return CardRef{}, false
}
