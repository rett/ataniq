package leaddaemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"ataniq/internal/assignment"
	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homeclient"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadrole"
)

type deskOperations struct {
	clientapi.ManagedHandler
	m *managedDaemon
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
	for target, ops := range caps {
		if !strings.HasPrefix(target, viewOpenTargetPrefix) {
			continue
		}
		if !st.BrakeOff {
			ops = append(ops, clientapi.OpBrakeStop)
		}
		if w := st.Window; !st.Locked && w != nil && w.Conn == conn {
			for _, ref := range w.Targets {
				if string(ref.Target) == target && ref.Launch != "" && slices.Contains(w.Ops, deskcontrol.OpStop) {
					ops = append(ops, clientapi.OpLeadStop)
				}
			}
		}
		caps[target] = ops
	}
	return caps, nil
}

var controlForbidden = &clientapi.ErrorBody{Code: clientapi.CodeForbidden, Message: "the desk operation is not authorized"}

func (h *deskOperations) HandleManaged(ctx context.Context, target, op string, raw json.RawMessage) (any, *clientapi.ErrorBody) {
	if op != clientapi.OpLeadStop && op != clientapi.OpBrakeStop {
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
	req := commandAdmission(cmd, target, deskcontrol.OpStop)
	admit := h.m.desk.Admit
	if op == clientapi.OpBrakeStop {
		req.Op = deskcontrol.OpBrakeStop
		admit = h.m.desk.AdmitBrake
	}
	if old, ok := h.previous(p, req); ok {
		return old.reply()
	}
	adm, err := admit(p, conn, req)
	if err != nil {
		if old, ok := h.previous(p, req); ok {
			return old.reply()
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

func (c previousCommand) reply() (any, *clientapi.ErrorBody) {
	if c.receipt == nil {
		return nil, controlForbidden
	}
	return *c.receipt, nil
}

func (h *deskOperations) previous(p clientapi.Principal, req deskcontrol.AdmitRequest) (previousCommand, bool) {
	c, ok := h.m.journal.Lookup(controljournal.Principal(p), req.CommandID)
	if !ok {
		return previousCommand{}, false
	}
	if c.WindowEpoch != req.Epoch || c.Target != string(req.Ref.Target) || c.LaunchID != string(req.Ref.Launch) || c.Op != controljournal.Op(req.Op) || c.PayloadDigest != req.PayloadDigest {
		return previousCommand{}, true
	}
	out := clientapi.LeadReceipt{Result: string(c.State), Reason: c.Reason, Launch: c.OutcomeLaunchID}
	if c.State == controljournal.StatePending {
		out.Result = resultUncertain
		out.Reason = "in-progress"
	}
	return previousCommand{&clientapi.Admitted{CommandID: c.CommandID, Admission: c.AdmissionID, Receipt: out}}, true
}

func (h *deskOperations) finish(adm deskcontrol.Admission, out clientapi.LeadReceipt) clientapi.Admitted {
	if err := h.m.journal.Outcome(controljournal.Outcome{Issuer: adm.Principal.Issuer, ClientID: adm.Principal.ClientID,
		CommandID: adm.Record.CommandID, Result: controljournal.Result(out.Result), Reason: out.Reason, LaunchID: out.Launch}); err != nil {
		out.Result, out.Reason = resultUncertain, "journal-unavailable"
	}
	return adm.Receipt(out)
}

func (h *deskOperations) RecoverReceipt(ctx context.Context, target, op string, params json.RawMessage) *clientapi.Admitted {
	if op != clientapi.OpBrakeStop && op != clientapi.OpLeadStop {
		return nil
	}
	p, pok := clientapi.PrincipalFromContext(ctx)
	conn, cok := clientapi.ConnFromContext(ctx)
	if !pok || !cok {
		return nil
	}
	cmd, err := clientapi.DecodeLeadCommand(op, params)
	if err == nil {
		kind := deskcontrol.OpStop
		if op == clientapi.OpBrakeStop {
			kind = deskcontrol.OpBrakeStop
		}
		old, _ := h.previous(p, commandAdmission(cmd, target, kind))
		if old.receipt != nil {
			return old.receipt
		}
	}
	h.m.desk.NoteRefusal(p, conn)
	return nil
}
