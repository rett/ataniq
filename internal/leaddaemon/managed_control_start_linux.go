package leaddaemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/record"
	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homeclient"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
)

const startReceiptDeadline = 40 * time.Second
const startGrantLife = 5 * time.Minute

type approvedStart struct {
	grant           StartGrant
	card            controlcard.Card
	expires         time.Time // wall deadline from the serialized decision
	elapsedDeadline time.Time // retains the decision clock's monotonic reading
}

func (a approvedStart) live(now time.Time) bool {
	return now.Before(a.expires) && now.Before(a.elapsedDeadline)
}

type deskStarts struct {
	planner managedPlanner
	// The dev launch judge accepts root's words while the waiver lists
	// pk4-client (O-pk4 (b)). Other builds have no judge and refuse with
	// policy-unavailable. pk4-launch-spec replaces it with the policy verdict.
	judge    func(StartPlan) error
	drive    func(context.Context, StartGrant, StartRechecks, *deskcontrol.Admission) DriveResult
	requests sync.Mutex
	mu       sync.Mutex
	grants   map[string]approvedStart
	now      func() time.Time
}

func (m *managedDaemon) deskStarts(planner managedPlanner) *deskStarts {
	return m.deskStartsWith(planner, m.drive)
}

func (m *managedDaemon) deskStartsWith(planner managedPlanner, drive *managedDrive) *deskStarts {
	s := &deskStarts{planner: planner, grants: make(map[string]approvedStart), now: m.Clock.Now}
	if hostlayout.Mode == "devlaunch" && drive != nil && m.cfg.DeskRecheck != nil {
		s.drive = drive.driveGranted
		s.judge = m.devDeskJudge(drive.readActivation)
	}
	return s
}

func (s *deskStarts) pruneLocked() {
	now := s.now()
	for id, a := range s.grants {
		if !a.live(now) {
			delete(s.grants, id)
		}
	}
}
func (a approvedStart) matches(p clientapi.Principal, conn clientapi.ConnID, epoch uint64, ref deskcontrol.TargetRef) bool {
	g := a.grant
	return g.Principal == p && g.Conn == conn && g.Epoch == epoch && g.Target == ref.Target && g.Launch == ref.Launch
}
func (s *deskStarts) approved(p clientapi.Principal, conn clientapi.ConnID, epoch uint64, ref deskcontrol.TargetRef) bool {
	id, _ := s.latestApproval(p, conn, epoch, ref)
	return id != ""
}

// Several decisions can still be live. Report the latest matching decision
// consistently; an older card cannot confer its authority on a newer request.
func (s *deskStarts) latestApproval(p clientapi.Principal, conn clientapi.ConnID, epoch uint64, ref deskcontrol.TargetRef) (string, approvedStart) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	var latest approvedStart
	var id string
	for k, a := range s.grants {
		if a.matches(p, conn, epoch, ref) && (id == "" || a.elapsedDeadline.After(latest.elapsedDeadline) || (a.elapsedDeadline.Equal(latest.elapsedDeadline) && k > id)) {
			id, latest = k, a
		}
	}
	return id, latest
}
func (s *deskStarts) take(id string, p clientapi.Principal, conn clientapi.ConnID, req deskcontrol.AdmitRequest) (approvedStart, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	a, ok := s.grants[id]
	if !ok || !a.matches(p, conn, req.Epoch, req.Ref) {
		return approvedStart{}, false
	}
	delete(s.grants, id)
	return a, true
}

func startFailure(code clientapi.ErrorCode, message string) (any, *clientapi.ErrorBody) {
	return nil, &clientapi.ErrorBody{Code: code, Message: message}
}

func (h *deskOperations) requestStart(p clientapi.Principal, conn clientapi.ConnID, cmd clientapi.LeadCommand, req deskcontrol.AdmitRequest) (any, *clientapi.ErrorBody) {
	s := h.starts
	s.requests.Lock()
	defer s.requests.Unlock()
	st := h.m.desk.State(p)
	g := StartGrant{Principal: p, Conn: conn, Epoch: req.Epoch, Target: req.Ref.Target, Launch: req.Ref.Launch}
	if !windowHolds(st, g) || !slices.Contains(st.Window.Ops, deskcontrol.OpStart) {
		h.m.desk.NoteRefusal(p, conn)
		return nil, controlForbidden
	}
	if launch, visible := (managedDeskDirectory{h.m}).Launch(p, g.Target); !visible || launch != g.Launch {
		h.m.desk.NoteRefusal(p, conn)
		return nil, controlForbidden
	}
	project, full, ok := targetLead(g.Target)
	role, err := leadrole.Parse(full)
	if !ok || err != nil || role.Kind() != leadrole.KindLead || role.Project() != project ||
		strings.HasPrefix(project, leadrole.ScratchPrefix) || strings.HasPrefix(project, leadrole.ThrowawayPrefix) {
		return nil, controlForbidden
	}
	g.Project, g.Role = project, planRoleWord
	if code := h.m.starter.startRefusal(); code != "" {
		return startFailure(clientapi.ErrorCode(code), "the start waiver has expired")
	}
	cur, err := h.m.reg.Get(role)
	if err != nil || (cur.Shown.State != leadregistry.StateStopped && cur.Shown.State != leadregistry.StateDesired && cur.Shown.State != leadregistry.StateEnded) {
		h.m.desk.NoteRefusal(p, conn)
		return startFailure("lead-running", "the target must be stopped")
	}
	cards := h.m.cards.Load()
	if cards != nil && cards.startWaiting() {
		h.m.desk.NoteRefusal(p, conn)
		return startFailure("start-pending", "a start card is pending for this home")
	}
	if err := h.m.desk.CheckStartRequest(p, conn, req.Epoch, req.Ref); err != nil {
		return nil, controlForbidden
	}
	plan, err := s.planner.PlanStart(project, planRoleWord)
	if errors.Is(err, ErrPlanLaunchGate) {
		return startFailure("launch-gate", "starts need the authority host")
	}
	if err != nil || plan.Target != g.Target || plan.Launch != g.Launch || plan.Project != g.Project || plan.Role != g.Role {
		return nil, controlForbidden
	}
	if cards == nil || !cards.Reachable() {
		return startFailure("seat-unreachable", "decisions need the seat")
	}
	if s.judge == nil || s.drive == nil {
		err = errors.New("no judge in this build")
	} else {
		err = s.judge(plan)
	}
	if err != nil {
		h.m.logf("desk start of %s/lead: policy-unavailable: %s", SafeText(project), SafeText(err.Error()))
		return startFailure("policy-unavailable", "the start lacks a verified launch policy")
	}
	g.Start = plan.Start
	if g.Start.Key.Home != h.m.starter.home || !h.m.starter.registryHolds(g) {
		return nil, controlForbidden
	}
	if err := planRequestEgress(project, planRoleWord, h.m.logf); err != nil {
		return nil, controlForbidden
	}
	ready := false
	ref, err := cards.RaiseStart(p, conn, g.Epoch, cmd.Nonce, g.Start, func(approve bool, dec controlcard.Decision, decidedAt time.Time) error {
		s.requests.Lock()
		defer s.requests.Unlock()
		if !ready || !windowHolds(h.m.desk.State(p), g) {
			return ErrNoStartWindow
		}
		if !approve {
			return nil
		}
		if code := h.m.starter.startRefusal(); code != "" {
			return h.m.starter.refuse(g, code)
		}
		cards.mu.Lock()
		held := cards.cards[dec.CardID]
		if held == nil || held.digest != dec.CardSHA256 || held.state != cgDeciding {
			cards.mu.Unlock()
			return ErrCardInvalid
		}
		card, canonical := held.card, string(held.raw)
		cards.mu.Unlock()
		at, err := record.ParseTime(dec.DecidedAt)
		if err != nil || card.Start == nil || dec.Kind != controlcard.DecisionKindSeatStart {
			return ErrCardInvalid
		}
		g.Approve, g.Decision, g.Start, g.ApprovedCard = true, dec, *card.Start, canonical
		if !h.m.starter.registryHolds(g) {
			return ErrCardInvalid
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.pruneLocked()
		if len(s.grants) >= maxDeskStartGrants {
			return ErrCardsFull
		}
		s.grants[dec.CardID] = approvedStart{grant: g, card: card,
			expires: at.Add(startGrantLife), elapsedDeadline: decidedAt.Add(startGrantLife)}
		return nil
	})
	if err != nil {
		return startFailure("card-unavailable", "the start card could not be raised")
	}
	if err := h.m.desk.StartRequest(p, conn, req.Epoch, req.Ref, ref.ExpiresAt); err != nil {
		cards.withdrawStart(ref.ID)
		return nil, controlForbidden
	}
	ready = true
	now, wallNow := h.replyTime()
	expires := pendingExpiry(ref.ExpiresAt, now, wallNow)
	return clientapi.StartCardRef{ID: ref.ID, ShortCode: ref.Code, ExpiresAt: record.FormatTime(expires)}, nil
}

const maxDeskStartGrants = 128

func (s *ControlCards) startWaiting() bool {
	s.mu.Lock()
	evs := s.sweepLocked()
	waiting := false
	for _, h := range s.cards {
		if h.card.Kind == controlcard.KindStart && (h.state == cgPending || h.state == cgDeciding) {
			waiting = true
			break
		}
	}
	s.mu.Unlock()
	s.emit(evs)
	return waiting
}
func (s *ControlCards) withdrawStart(id string) {
	s.mu.Lock()
	var events []CardEvent
	if h := s.cards[id]; h != nil && h.state == cgPending {
		events = append(events, s.endLocked(h, cgWithdrawn, ""))
	}
	s.mu.Unlock()
	s.emit(events)
}

// checkPlan recomputes the signed digest with the entire newly read start
// block. Only the immutable display fields of the original card are reused.
func (s *deskStarts) checkPlan(a approvedStart, read func(string, string) (StartPlan, error)) error {
	if read == nil {
		return ErrCardInvalid
	}
	g := a.grant
	plan, err := read(g.Project, g.Role)
	if err != nil || plan.Project != g.Project || plan.Role != g.Role || plan.Target != g.Target || plan.Launch != g.Launch {
		return ErrCardInvalid
	}
	c := a.card
	plan.Start.WindowEpoch, plan.Start.WindowOpened = g.Start.WindowEpoch, g.Start.WindowOpened
	c.Start = &plan.Start
	digest, err := controlcard.Digest(c)
	if err != nil || digest != g.Decision.CardSHA256 || s.judge == nil {
		return ErrCardInvalid
	}
	return s.judge(plan)
}

// commandRequestID namespaces a desk's stable command ID by its principal.
// Journal identifiers cannot contain NUL, so the framing is unambiguous.
func commandRequestID(p clientapi.Principal, id string) string {
	sum := sha256.Sum256([]byte("ataniq.desk.bind-launch/1\x00" + p.Issuer + "\x00" + p.ClientID + "\x00" + id))
	return hex.EncodeToString(sum[:16])
}

func (h *deskOperations) start(ctx context.Context, p clientapi.Principal, conn clientapi.ConnID, cmd clientapi.LeadCommand, req deskcontrol.AdmitRequest) (any, *clientapi.ErrorBody) {
	if old, ok := h.previous(p, req, cmd.Card); ok {
		return old.reply(h.m.desk, p, conn)
	}
	if code := h.m.starter.startRefusal(); code != "" {
		return startFailure(clientapi.ErrorCode(code), "the start waiver has expired")
	}
	s := h.starts
	a, ok := s.take(cmd.Card, p, conn, req)
	if !ok || s.checkPlan(a, s.planner.PlanStart) != nil || s.drive == nil || !windowHolds(h.m.desk.State(p), a.grant) || !h.m.starter.registryHolds(a.grant) {
		h.m.desk.NoteRefusal(p, conn)
		return nil, controlForbidden
	}
	adm, err := h.m.desk.Admit(p, conn, req)
	if err != nil {
		if old, ok := h.previous(p, req, cmd.Card); ok {
			return old.reply(h.m.desk, p, conn)
		}
		return nil, controlForbidden
	}
	// The timer starts at admission. A lost or late reply never retries a bind.
	deadline := adm.Record.At.Add(startReceiptDeadline)
	timer := h.m.Clock.After(deadline.Sub(h.m.Clock.Now()))
	done := make(chan clientapi.Admitted, 1)
	h.m.startWorkers.Add(1)
	go func() {
		defer h.m.startWorkers.Done()
		g := a.grant
		both := h.m.starter.startRechecks(g)
		rechecks := StartRechecks{recheck: func(c context.Context, actual *deskcontrol.Admission, beforeBind bool) error {
			read := s.planner.boundFacts
			if beforeBind {
				if !s.now().Before(deadline) {
					return leadlifecycle.RecheckFailure{Reason: leadregistry.OutcomeReasonLaunchChanged}
				}
				read = s.planner.PlanStart
			}
			if s.checkPlan(a, read) != nil {
				return leadlifecycle.RecheckFailure{Reason: leadregistry.OutcomeReasonLaunchChanged}
			}
			if ctx.Err() != nil || c.Err() != nil || actual == nil || actual.Record.AdmissionID != adm.Record.AdmissionID {
				if err := both.recheck(c, actual, beforeBind); err != nil {
					return err
				}
				return leadlifecycle.RecheckFailure{Reason: leadregistry.OutcomeReasonWindowClosed}
			}
			if !a.live(s.now()) || adm.Record.BoundSession == "" ||
				(managedHomeView{h.m.home}).Current().Session != adm.Record.BoundSession ||
				h.m.cfg.DeskRecheck == nil || h.m.cfg.DeskRecheck(c, g) != nil {
				return leadlifecycle.RecheckFailure{Reason: leadregistry.OutcomeReasonLaunchChanged}
			}
			if err := both.recheck(c, actual, beforeBind); err != nil {
				return err
			}
			// The authority reads can span a disconnect or either deadline.
			if ctx.Err() != nil || c.Err() != nil {
				return leadlifecycle.RecheckFailure{Reason: leadregistry.OutcomeReasonWindowClosed}
			}
			now := s.now()
			if !a.live(now) || (beforeBind && !now.Before(deadline)) {
				return leadlifecycle.RecheckFailure{Reason: leadregistry.OutcomeReasonLaunchChanged}
			}
			return nil
		}}
		worker := homeclient.WithBindDeadlines(h.m.starter.ctx, s.now, deadline, a.expires, a.elapsedDeadline)
		res := s.drive(worker, g, rechecks, &adm)
		out := clientapi.LeadReceipt{Result: res.Result, Reason: res.Reason}
		if res.Launch.Validate() == nil {
			launch := deskLaunchOf(res.Launch.Epoch, res.Launch.Intent)
			out.Launch = "launch/" + string(launch)
			if res.Result == resultDone {
				h.m.desk.StartRebind(adm.Authorization, launch)
			}
		}
		// The starter's window holds the verified launch (rebound above); its
		// start ends, and a launch it did not rebind to leaves it stale. A
		// launch the registry bound invalidates every other window, also when
		// the drive could not prove its outcome and reports no launch.
		h.m.desk.EndStart(adm)
		h.m.grantLaunchChanged(g, res.Launch)
		h.m.logf("%s", formatResult(g, res))
		done <- h.finish(adm, out)
	}()
	select {
	case r := <-done:
		if h.m.Clock.Now().Before(deadline) {
			return r, nil
		}
	case <-ctx.Done():
	case <-timer:
	}
	pending := clientapi.LeadReceipt{Result: resultUncertain, Reason: "receipt-pending"}
	// The admission is already durable. Do not wait for an outcome fsync
	// on the response deadline. The worker alone settles this command.
	return adm.Receipt(pending), nil
}
