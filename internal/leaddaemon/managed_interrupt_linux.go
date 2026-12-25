package leaddaemon

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/wire"
)

// An interrupt (lead.interrupt) asks a managed lead's holder, once, to write
// its interrupt key. It exists only in the dev launch build with an installed,
// verified waiver of phase 2: the daemon then gives the desk the interrupt
// operation, a window card may list it, and the handler below serves it. Every
// other build composes none, and the operation answers as an unknown one does.
//
// One request does everything, in this order, on the pattern of lead.stop: the
// strict decode, the waiver's phase again, the holder's status, the desk's
// admission under the control window with a durable admitted record, then one
// authenticated interrupt request to the holder and nothing else, the outcome
// and a receipt. There is no retry, no queue and no second request. The desk's
// admission spaces the interrupts of one lead.
//
// The holder's own status, read anew for each interrupt, is all that says that
// the lead takes one. Neither an earlier answer nor a view counts: a view can
// show the last picture of a lead whose output hangs.
//
// An interrupt takes none of the locks of [managedSends] and has none of its
// own, so it waits for no send, also none to the same lead, and nothing waits
// for it but the later requests of its own connection. An uncertain one locks
// nothing. It raises, decides and withdraws no card. The control journal holds
// its command ID, target, launch and result, and nothing of the lead's screen.

// interruptCallBound is the one bound of the request of an admitted interrupt:
// the dial, the authenticated greeting, the request and the holder's answer
// together. The dial under it tries once (withSingleTry). The desk's worker
// waits for this request, so while it runs no key of that desk acts, stop
// included, and the dial and control timeouts of the other holder calls would
// be too long. A holder that is missing, refuses or does not answer in time
// leaves the interrupt uncertain, and nothing is sent again.
//
// It must stay above the time in which the holder answers the request,
// InterruptTimeout of internal/leadholder/serve (3 s), with room for the dial,
// the greeting and the answer's way back, or an answer that the holder still
// gives is lost. It is a number here because that constant is in a tagged part
// of a package that the daemon does not import; a test of the dev launch build
// holds the two together.
const interruptCallBound = 5 * time.Second

// errInterruptNotPermitted: the waiver does not permit an interrupt now.
var errInterruptNotPermitted = errors.New("leaddaemon: the waiver does not permit an interrupt")

// interruptHolders is the daemon's way to the holder of a lead at one launch,
// for an interrupt. Each method makes one authenticated request, or none when
// the holder cannot be resolved, and never a second one.
type interruptHolders interface {
	// takesInterrupt reports whether the holder's status says it takes an
	// interrupt. Any failure is false. The daemon calls it only through
	// [managedInterrupts.offers], whose context carries sendQuestionBound
	// and withSingleTry; its dial and its exchange with the holder must give
	// up when that context ends. Its reads of the directory and the registry
	// take no context and are not cut off.
	takesInterrupt(ctx context.Context, p clientapi.Principal, target string, launch deskcontrol.LaunchID) bool
	// interrupt sends one interrupt request with the command ID and returns
	// the holder's answer as it gave it. An error says that no answer was
	// read; the request may have left. Its dial tries once, and its dial and
	// exchange together end at interruptCallBound or with ctx, whichever is
	// first; its reads of the directory and the registry are not cut off.
	interrupt(ctx context.Context, p clientapi.Principal, target string, launch deskcontrol.LaunchID, commandID string) (wire.Response, error)
}

// managedInterrupts holds what an interrupt is offered by: the check that the
// waiver permits it, which reads the waiver at each call, and the holders.
type managedInterrupts struct {
	permit  func() error
	holders interruptHolders
}

// offers reports whether an interrupt may be offered now for every one of
// refs: the waiver permits it, every ref has a launch, and each holder's
// status says that it takes one. A nil receiver offers none, and so does a
// question that names no ref. A waiver that does not permit it asks no holder.
//
// The question has the rules of [managedSends.asks]: one bound for all refs
// together, which is sendQuestionBound or the end of ctx, whichever is first;
// one try for each dial; a ref named twice is asked once; the first no ends
// it; and a holder that has not answered when the bound passes is a no.
func (i *managedInterrupts) offers(ctx context.Context, p clientapi.Principal, refs ...deskcontrol.TargetRef) bool {
	if i == nil || len(refs) == 0 || i.permit() != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(withSingleTry(ctx), sendQuestionBound)
	defer cancel()
	asked := map[deskcontrol.TargetRef]bool{}
	for _, ref := range refs {
		if asked[ref] {
			continue
		}
		asked[ref] = true
		if ref.Launch == "" || !i.holders.takesInterrupt(ctx, p, string(ref.Target), ref.Launch) || ctx.Err() != nil {
			return false
		}
	}
	return true
}

// interrupt is lead.interrupt. Only a capability check that found interrupt in
// the window's operations, which only a phase 2 waiver of the dev build puts
// there, calls it. Of two requests with one command ID, Admit admits one; the
// other reads its receipt.
func (h *deskOperations) interrupt(ctx context.Context, target string, raw json.RawMessage) (any, *clientapi.ErrorBody) {
	p, pok := clientapi.PrincipalFromContext(ctx)
	conn, cok := clientapi.ConnFromContext(ctx)
	is := h.interrupts
	if !pok || !cok || is == nil {
		return nil, controlForbidden
	}
	cmd, err := clientapi.DecodeLeadCommand(clientapi.OpLeadInterrupt, raw)
	if err != nil {
		h.m.desk.NoteRefusal(p, conn)
		return nil, controlForbidden
	}
	req := commandAdmission(cmd, target, deskcontrol.OpInterrupt)
	if old, ok := h.previous(p, req, ""); ok {
		return old.reply(h.m.desk, p, conn)
	}
	if is.permit() != nil {
		return nil, clientapi.InterruptRefusal(clientapi.SendRefusedWaiver)
	}
	if !is.offers(ctx, p, req.Ref) {
		return nil, clientapi.InterruptRefusal(clientapi.SendRefusedNotOffered)
	}
	adm, err := h.m.desk.Admit(p, conn, req)
	if err != nil {
		if old, ok := h.previous(p, req, ""); ok {
			return old.reply(h.m.desk, p, conn)
		}
		// Admit has counted a refusal that counts. One that is not
		// certainly from before the admission answers forbidden: the desk
		// reads its outcome as unknown.
		body, before := interruptRefusal(err)
		if !before {
			return nil, controlForbidden
		}
		return nil, body
	}
	out := clientapi.LeadReceipt{Launch: cmd.Launch}
	out.Result, out.Reason = interruptResult(is.holders.interrupt(ctx, p, target, req.Ref.Launch, cmd.CommandID))
	if out.Result == resultDone {
		h.m.desk.Effected(adm.Authorization)
	}
	return h.finish(adm, out), nil
}

// interruptRefusal reads a refusal of [deskcontrol.Desk.Admit] for an
// interrupt. before is true only when the refusal is certainly from before the
// admission, so that nothing was admitted; the body is then the refusal to
// answer. The rate is one: Admit tests the spacing of interrupts before it
// appends the admitted record. Every other error is read as [admitRefusal]
// reads it. ErrJournal is ruled out first, because it wraps the log's own
// error, which may itself name the rate, and the record may be in the journal.
func interruptRefusal(err error) (body *clientapi.ErrorBody, before bool) {
	if !errors.Is(err, deskcontrol.ErrJournal) && errors.Is(err, deskcontrol.ErrRate) {
		return clientapi.InterruptRefusal(clientapi.SendRefusedRate), true
	}
	reason, before := admitRefusal(err)
	if !before {
		return nil, false
	}
	return clientapi.InterruptRefusal(reason), true
}

// interruptResult reads the holder's answer to an interrupt request. done is
// only an ok answer: the key was written. not-done is only a refusal that says
// nothing was written. Anything else, an error with any answer included, is
// uncertain: the key may have reached the lead.
func interruptResult(resp wire.Response, err error) (result, reason string) {
	switch {
	case err != nil:
		return resultUncertain, clientapi.InterruptUnproven
	case resp.OK:
		return resultDone, ""
	case resp.Code == wire.CodeDisabled:
		return resultNotDone, clientapi.InterruptDisabled
	case resp.Code == wire.CodeBusy:
		return resultNotDone, clientapi.InterruptBusy
	case resp.Code == wire.CodeWrongEpoch:
		return resultNotDone, "launch-changed"
	}
	return resultUncertain, clientapi.InterruptUnproven
}

var _ interruptHolders = managedSendHolders{}

func (h managedSendHolders) takesInterrupt(ctx context.Context, p clientapi.Principal, target string, launch deskcontrol.LaunchID) bool {
	holder, done, err := h.holder(ctx, p, target, launch)
	if err != nil {
		return false
	}
	defer done()
	st, _, _, err := holder.pk4Status(ctx)
	return err == nil && st.TakesInterrupt
}

func (h managedSendHolders) interrupt(ctx context.Context, p clientapi.Principal, target string, launch deskcontrol.LaunchID, commandID string) (wire.Response, error) {
	ctx, cancel := context.WithTimeout(withSingleTry(ctx), interruptCallBound)
	defer cancel()
	holder, done, err := h.holder(ctx, p, target, launch)
	if err != nil {
		return wire.Response{}, err
	}
	defer done()
	resp, _, _, err := holder.pk4Call(ctx, wire.Request{Op: wire.OpInterrupt, Epoch: holder.binding.Epoch, CommandID: commandID})
	return resp, err
}
