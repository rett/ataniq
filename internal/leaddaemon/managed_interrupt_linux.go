package leaddaemon

import (
	"context"

	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/wire"
)

// The daemon's parts of an interrupt: the question whether a lead's holder
// takes one, and the one request that asks the holder to write its interrupt
// key. No build composes them yet, so no desk operation, status or log line
// comes from this file. Nothing here writes a journal, a log line or a card.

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
	// read; the request may have left.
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
	holder, done, err := h.holder(ctx, p, target, launch)
	if err != nil {
		return wire.Response{}, err
	}
	defer done()
	resp, _, _, err := holder.pk4Call(ctx, wire.Request{Op: wire.OpInterrupt, Epoch: holder.binding.Epoch, CommandID: commandID})
	return resp, err
}
