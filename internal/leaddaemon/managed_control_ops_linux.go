package leaddaemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homeclient"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadrole"
)

type deskOperations struct {
	clientapi.ManagedHandler
	m      *managedDaemon
	starts *deskStarts
	// sends is lead.send: nil in every build and run that composes no send.
	sends *managedSends
	// interrupts is lead.interrupt: nil in every build and run that composes
	// no interrupt.
	interrupts *managedInterrupts
	replyTime  func() (elapsed, wall time.Time)
}

func (h *deskOperations) Capabilities(ctx context.Context) (clientapi.TargetCapabilities, error) {
	caps, err := h.ManagedHandler.Capabilities(ctx)
	if err != nil {
		return nil, err
	}
	p, pok := clientapi.PrincipalFromContext(ctx)
	conn, cok := clientapi.ConnFromContext(ctx)
	if !pok || !cok {
		return caps, nil
	}
	st := h.m.desk.State(p)
	if !st.HasConn || st.Conn != conn {
		return caps, nil
	}
	var current map[string]clientapi.DirectoryRow
	if st.Window != nil && !st.Locked {
		current = make(map[string]clientapi.DirectoryRow)
		for _, row := range h.m.rowsOf(p) {
			if rowLaunchKnown(row) {
				current[row.Target] = row
			}
		}
		// Reading the directory can outlive the window or the parent.
		st = h.m.desk.State(p)
		if !st.HasConn || st.Conn != conn {
			return caps, nil
		}
	}
	for target, ops := range caps {
		// Close and lock are connection operations. The directory target
		// remains addressable even when this desk has no lead rows.
		ops = append(ops, clientapi.OpWindowClose, clientapi.OpDeskLock)
		caps[target] = ops
		if !strings.HasPrefix(target, viewOpenTargetPrefix) {
			continue
		}
		if st.Window == nil || !st.Window.BreakGlass {
			ops = append(ops, clientapi.OpWindowStatus)
		}
		if !st.Locked && st.Window == nil && h.m.journal.Available() {
			ops = append(ops, clientapi.OpWindowRequest)
		}
		if !st.BrakeOff {
			ops = append(ops, clientapi.OpBrakeStop)
		}
		row, known := current[target]
		if w := st.Window; known && !st.Locked && w != nil && w.Conn == conn {
			if w.BreakGlass {
				if _, ok := h.rootStopStatus(st, p, conn, row); ok {
					ops = append(ops, clientapi.OpWindowStopStatus, clientapi.OpLeadStop)
				}
				caps[target] = ops
				continue
			}
			for _, ref := range w.Targets {
				if string(ref.Target) != target || ref.Launch != rowLaunch(row) {
					continue
				}
				if h.starts != nil && slices.Contains(w.Ops, deskcontrol.OpStart) {
					ops = append(ops, clientapi.OpStartRequest)
					if h.starts.approved(p, conn, w.Epoch, ref) {
						ops = append(ops, clientapi.OpLeadStart)
					}
				}
				if ref.Launch != "" && slices.Contains(w.Ops, deskcontrol.OpStop) {
					ops = append(ops, clientapi.OpLeadStop)
				}
				if ref.Launch != "" && h.sends != nil && slices.Contains(w.Ops, deskcontrol.OpSend) {
					ops = append(ops, clientapi.OpLeadSend)
				}
				if ref.Launch != "" && h.interrupts != nil && slices.Contains(w.Ops, deskcontrol.OpInterrupt) {
					ops = append(ops, clientapi.OpLeadInterrupt)
				}
			}
		}
		caps[target] = ops
	}
	return caps, nil
}

var controlForbidden = &clientapi.ErrorBody{Code: clientapi.CodeForbidden, Message: "the desk operation is not authorized"}

func (h *deskOperations) HandleManaged(ctx context.Context, target, op string, raw json.RawMessage) (any, *clientapi.ErrorBody) {
	switch op {
	case clientapi.OpWindowRequest, clientapi.OpWindowStatus, clientapi.OpWindowStopStatus, clientapi.OpWindowClose, clientapi.OpDeskLock:
		return h.windowOperation(ctx, target, op, raw)
	}
	if op == clientapi.OpLeadSend && h.sends != nil {
		return h.send(ctx, target, raw)
	}
	if op == clientapi.OpLeadInterrupt && h.interrupts != nil {
		return h.interrupt(ctx, target, raw)
	}
	if op != clientapi.OpLeadStop && op != clientapi.OpBrakeStop && op != clientapi.OpLeadStart && op != clientapi.OpStartRequest {
		return h.ManagedHandler.HandleManaged(ctx, target, op, raw)
	}
	p, pok := clientapi.PrincipalFromContext(ctx)
	conn, cok := clientapi.ConnFromContext(ctx)
	if !pok || !cok {
		return nil, controlForbidden
	}
	cmd, err := clientapi.DecodeLeadCommand(op, raw)
	if err != nil {
		h.m.desk.NoteRefusal(p, conn)
		return nil, controlForbidden
	}
	if op == clientapi.OpStartRequest || op == clientapi.OpLeadStart {
		if h.starts == nil {
			return nil, controlForbidden
		}
		req := commandAdmission(cmd, target, deskcontrol.OpStart)
		if op == clientapi.OpStartRequest {
			return h.requestStart(p, conn, cmd, req)
		}
		return h.start(ctx, p, conn, cmd, req)
	}
	req := commandAdmission(cmd, target, deskcontrol.OpStop)
	admit := h.m.desk.Admit
	if op == clientapi.OpBrakeStop {
		req.Op = deskcontrol.OpBrakeStop
		admit = h.m.desk.AdmitBrake
	}
	if old, ok := h.previous(p, req, ""); ok {
		return old.reply(h.m.desk, p, conn)
	}
	adm, err := admit(p, conn, req)
	if err != nil {
		if old, ok := h.previous(p, req, ""); ok {
			return old.reply(h.m.desk, p, conn)
		}
		if op == clientapi.OpBrakeStop && (errors.Is(err, deskcontrol.ErrRate) || errors.Is(err, deskcontrol.ErrBrakeOff) || errors.Is(err, deskcontrol.ErrNoTarget)) {
			h.m.desk.NoteRefusal(p, conn)
		}
		return nil, controlForbidden
	}
	rec := adm.Record
	project, roleName, valid := targetLead(rec.Target)
	role, err := leadrole.Parse(roleName)
	id, ok := parseDeskLaunch(rec.Launch)
	out := clientapi.LeadReceipt{Result: resultNotDone, Reason: "launch-changed", Launch: cmd.Launch}
	if valid && ok && err == nil && role.Kind() == leadrole.KindLead && role.Project() == project {
		key := assignment.Key{Home: h.m.cfg.Instance.Authority, Project: project, Role: planRoleWord}
		var effected bool
		_, effected, err = h.m.stopLaunch(ctx, key, role, assignment.LaunchID{Epoch: id.Epoch, Intent: id.Intent})
		switch {
		case err == nil:
			if effected && adm.Op == deskcontrol.OpStop {
				h.m.desk.Effected(adm.Authorization)
			}
			out.Result, out.Reason = resultDone, ""
		case errors.Is(err, leadlifecycle.ErrLaunchMismatch), errors.Is(err, homeclient.ErrNoRecord):
		default:
			out.Result, out.Reason = resultUncertain, "stop-unproven"
		}
	}
	return h.finish(adm, out), nil
}

func commandAdmission(cmd clientapi.LeadCommand, target string, op deskcontrol.Op) deskcontrol.AdmitRequest {
	b, _ := json.Marshal(cmd)
	sum := sha256.Sum256(b)
	return deskcontrol.AdmitRequest{CommandID: cmd.CommandID, Epoch: cmd.WindowEpoch, Op: op,
		Ref:           deskcontrol.TargetRef{Target: deskcontrol.Target(target), Launch: deskcontrol.LaunchID(strings.TrimPrefix(cmd.Launch, "launch/"))},
		PayloadDigest: hex.EncodeToString(sum[:])}
}

type previousCommand struct{ receipt *clientapi.Admitted }

func (c previousCommand) reply(d *deskcontrol.Desk, p clientapi.Principal, conn clientapi.ConnID) (any, *clientapi.ErrorBody) {
	if c.receipt == nil {
		d.NoteRefusal(p, conn)
		return nil, &clientapi.ErrorBody{Code: "command-conflict", Message: "the command ID belongs to a different request"}
	}
	return *c.receipt, nil
}

func (h *deskOperations) previous(p clientapi.Principal, req deskcontrol.AdmitRequest, card string) (previousCommand, bool) {
	c, ok := h.m.journal.Lookup(controljournal.Principal(p), req.CommandID)
	if !ok {
		return previousCommand{}, false
	}
	if c.WindowEpoch != req.Epoch || c.Target != req.Ref.Target.JournalID() || c.LaunchID != string(req.Ref.Launch) || c.Op != controljournal.Op(req.Op) || c.PayloadDigest != req.PayloadDigest {
		return previousCommand{}, true
	}
	out := clientapi.LeadReceipt{Result: string(c.State), Reason: c.Reason, Launch: c.OutcomeLaunchID}
	if c.State == controljournal.StatePending {
		out.Result = resultUncertain
		out.Reason = "in-progress"
		if req.Op == deskcontrol.OpStart {
			out.Reason = "receipt-pending"
		}
	}
	if out.Result == resultUncertain && out.Launch == "" && req.Op == deskcontrol.OpStart && card != "" {
		out.Launch = h.recoveredLaunch(p, req, card)
	}
	return previousCommand{&clientapi.Admitted{CommandID: c.CommandID, Admission: c.AdmissionID, Receipt: out}}, true
}

// Recovery reads the records already reconciled by the home's lookup-launch.
// A signed binding proves the launch ID. It cannot prove workload release.
func (h *deskOperations) recoveredLaunch(p clientapi.Principal, req deskcontrol.AdmitRequest, card string) string {
	ls, err := h.m.reg.BoundLaunches()
	if err != nil {
		return ""
	}
	want := commandRequestID(p, req.CommandID)
	var found string
	for _, l := range ls {
		r, err := launchrec.Decode(l.Line)
		if err != nil {
			return ""
		}
		if r.RequestID != want {
			continue
		}
		id := assignment.LaunchID{Epoch: r.RoleEpoch, Intent: r.LaunchIntent}
		v, err := h.m.home.StopRecord(r.Key, r.Role, id)
		if found != "" || err != nil || v.RequestID != want || v.Decision == nil || v.Decision.CardID != card {
			return ""
		}
		target := clientapi.DirectoryTarget{Authority: v.Key.Home, ProjectID: v.Key.Project, LeadRole: v.Role, Generation: v.Head.Generation, BindingID: v.Head.BindingID}
		var prior deskcontrol.LaunchID
		if v.Supersedes != nil {
			prior = deskLaunchOf(v.Supersedes.RoleEpoch, v.Supersedes.LaunchIntent)
		}
		if target.ID() != string(req.Ref.Target) || prior != req.Ref.Launch {
			return ""
		}
		found = "launch/" + string(deskLaunchOf(id.Epoch, id.Intent))
	}
	return found
}

func (h *deskOperations) finish(adm deskcontrol.Admission, out clientapi.LeadReceipt) clientapi.Admitted {
	if err := h.m.journal.Outcome(controljournal.Outcome{Issuer: adm.Principal.Issuer, ClientID: adm.Principal.ClientID,
		CommandID: adm.Record.CommandID, Result: controljournal.Result(out.Result), Reason: out.Reason, LaunchID: out.Launch}); err != nil {
		out.Result, out.Reason = resultUncertain, "journal-unavailable"
	}
	return adm.Receipt(out)
}

func (h *deskOperations) RecoverReceipt(ctx context.Context, target, op string, params json.RawMessage) *clientapi.Admitted {
	p, pok := clientapi.PrincipalFromContext(ctx)
	conn, cok := clientapi.ConnFromContext(ctx)
	if !pok || !cok {
		return nil
	}
	// Never advertise lead.receipt as a dispatch capability. A miss, even
	// for a malformed lookup, must not count against the live window.
	if op == clientapi.OpReceiptLookup {
		q, err := clientapi.DecodeReceiptLookup(params)
		if err != nil {
			return nil
		}
		return h.lookupReceipt(p, target, q.Op, q.Command)
	}
	if op == clientapi.OpLeadSend && h.sends != nil {
		if s, err := clientapi.DecodeLeadSend(params); err == nil {
			if receipt := h.lookupReceipt(p, target, op, s.Command()); receipt != nil {
				return receipt
			}
		}
		h.m.desk.NoteRefusal(p, conn)
		return nil
	}
	if op != clientapi.OpBrakeStop && op != clientapi.OpLeadStop && op != clientapi.OpLeadStart && op != clientapi.OpStartRequest &&
		(op != clientapi.OpLeadInterrupt || h.interrupts == nil) {
		return nil
	}
	if cmd, err := clientapi.DecodeLeadCommand(op, params); err == nil {
		if receipt := h.lookupReceipt(p, target, op, cmd); receipt != nil {
			return receipt
		}
	}
	h.m.desk.NoteRefusal(p, conn)
	return nil
}

func (h *deskOperations) lookupReceipt(p clientapi.Principal, target, op string, cmd clientapi.LeadCommand) *clientapi.Admitted {
	var kind deskcontrol.Op
	switch op {
	case clientapi.OpLeadStart:
		kind = deskcontrol.OpStart
	case clientapi.OpLeadStop:
		kind = deskcontrol.OpStop
	case clientapi.OpBrakeStop:
		kind = deskcontrol.OpBrakeStop
	case clientapi.OpLeadSend:
		if h.sends == nil {
			return nil
		}
		kind = deskcontrol.OpSend
	case clientapi.OpLeadInterrupt:
		if h.interrupts == nil {
			return nil
		}
		kind = deskcontrol.OpInterrupt
	default:
		return nil
	}
	old, _ := h.previous(p, commandAdmission(cmd, target, kind), cmd.Card)
	return old.receipt
}
