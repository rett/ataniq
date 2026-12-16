package leaddaemon

// view.open, the view tier's entry to the view relay (the N4 control note,
// 2.1 rule 4 and 2.2), and the bound viewer ticket the relay registers with a
// managed holder over the authenticated control exchange.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/viewwire"
)

// ViewTokens is what view.open needs of the desk control; *deskcontrol.Desk
// has both methods.
type ViewTokens interface {
	// IssueView returns a single-use view token for the selected launch on the
	// live control connection conn of p.
	IssueView(p deskcontrol.Principal, conn clientapi.ConnID, ref deskcontrol.TargetRef) (string, error)
	// State returns what the desk control holds of p, its lock included.
	State(p deskcontrol.Principal) deskcontrol.State
}

// viewOpenTargetPrefix starts the ID of every lead target (directory target
// version 2); view.open is offered on those only.
const viewOpenTargetPrefix = "lead2/"

// ViewOpen adds view.open to a managed handler. Wrap is the whole of it.
type ViewOpen struct {
	Tokens ViewTokens
}

// Wrap returns h with view.open: the operation is added to the capabilities
// of every target of h whose ID starts with "lead2/", and served here; every
// other operation passes to h unchanged.
//
// view.open takes {"v":2,"launch":ID} and answers {"v":1,"token":T}, a
// token of the calling control connection for that target and launch. It is
// refused "forbidden" (a fixed text) without a principal or a connection in
// the context, for a target h does not list, for other params, while the
// principal is locked (checked before any token is issued: a lock refuses
// every new request but the brake, N4 2.3) and for every refusal of the desk
// control but two: too many unused tokens is "view-busy" and no randomness is
// "internal".
func (o ViewOpen) Wrap(h clientapi.ManagedHandler) clientapi.ManagedHandler {
	return viewOpenHandler{inner: h, tokens: o.Tokens}
}

type viewOpenHandler struct {
	inner  clientapi.ManagedHandler
	tokens ViewTokens
}

func (h viewOpenHandler) Capabilities(ctx context.Context) (clientapi.TargetCapabilities, error) {
	caps, err := h.inner.Capabilities(ctx)
	if err != nil {
		return nil, err
	}
	out := make(clientapi.TargetCapabilities, len(caps))
	for target, ops := range caps {
		ops = slices.Clone(ops)
		if strings.HasPrefix(target, viewOpenTargetPrefix) && !slices.Contains(ops, viewwire.OpViewOpen) {
			ops = append(ops, viewwire.OpViewOpen)
		}
		out[target] = ops
	}
	return out, nil
}

var (
	viewOpenForbidden = &clientapi.ErrorBody{Code: clientapi.CodeForbidden, Message: "the view is not authorized"}
	viewOpenBusy      = &clientapi.ErrorBody{Code: viewwire.CodeViewBusy, Message: "too many view tokens are unused"}
	viewOpenInternal  = &clientapi.ErrorBody{Code: clientapi.CodeInternal, Message: "the view token could not be made"}
)

func (h viewOpenHandler) HandleManaged(ctx context.Context, target, op string, params json.RawMessage) (any, *clientapi.ErrorBody) {
	if op != viewwire.OpViewOpen {
		return h.inner.HandleManaged(ctx, target, op, params)
	}
	p, ok := clientapi.PrincipalFromContext(ctx)
	conn, connOK := clientapi.ConnFromContext(ctx)
	launch, err := viewwire.DecodeOpenParams(params)
	if !ok || !connOK || h.tokens == nil || !strings.HasPrefix(target, viewOpenTargetPrefix) || err != nil {
		return nil, viewOpenForbidden
	}
	caps, err := h.inner.Capabilities(ctx)
	if err != nil {
		return nil, viewOpenForbidden
	}
	if _, listed := caps[target]; !listed {
		return nil, viewOpenForbidden
	}
	if h.tokens.State(p).Locked {
		return nil, viewOpenForbidden
	}
	ref := deskcontrol.TargetRef{Target: deskcontrol.Target(target), Launch: deskLaunchOf(launch.Epoch, launch.Intent)}
	token, err := h.tokens.IssueView(p, conn, ref)
	switch {
	case errors.Is(err, deskcontrol.ErrTooManyTokens):
		return nil, viewOpenBusy
	case errors.Is(err, deskcontrol.ErrRandomness):
		return nil, viewOpenInternal
	case err != nil:
		return nil, viewOpenForbidden
	}
	res, err := viewwire.NewOpenResult(token)
	if err != nil {
		return nil, viewOpenInternal
	}
	return res, nil
}

// viewTicket registers a bound viewer ticket with the holder: one
// authenticated exchange carrying exactly the ticket request. An ok answer is
// nil; busy is [ErrViewHolderBusy]; writer-refused, wrong-launch, fenced and
// bad-request are [ErrViewHolderRefused]; any other refusal, and every
// transport, authentication and protocol error, is returned as it is, which
// the relay reads as an unreachable holder. No error holds the ticket or the
// binding.
func (h *pk4Holder) viewTicket(ctx context.Context, ticket string, bind wire.AttachBinding) error {
	if wire.CheckTicket(ticket) != nil || bind.Validate() != nil {
		return errors.New("leaddaemon: a malformed viewer ticket or binding; nothing was sent")
	}
	resp, _, _, err := h.pk4Call(ctx, wire.Request{
		Op: wire.OpTicket, Epoch: h.binding.Epoch, Role: wire.RoleViewer, Ticket: ticket, Bind: &bind,
	})
	switch {
	case err != nil:
		return err
	case resp.OK:
		return nil
	}
	switch resp.Code {
	case wire.CodeBusy:
		return ErrViewHolderBusy
	case wire.CodeWriterRefused, wire.CodeWrongLaunch, wire.CodeFenced, wire.CodeBadRequest:
		return ErrViewHolderRefused
	}
	return pk4Refusal(resp.Code, false)
}
