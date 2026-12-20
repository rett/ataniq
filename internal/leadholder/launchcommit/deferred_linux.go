package launchcommit

import (
	"context"
	"sync/atomic"
)

// DeferredProbe holds one unresolved promise of a FinalProbePin. Independent
// supervision can register it with a reservation before the workload exists.
// Copies share one resolution or Close. Only tests issue one. There is no
// live trust source, and FinalProbePin's issuer requirements apply in full.
//
// Deferral changes when the pin arrives, never what it must prove. It adds
// no evidence that the supervisor is independent or its answer fresh.
type DeferredProbe struct {
	pending *atomic.Pointer[deferredProbe]
}

type deferredProbe struct {
	// Name the final child from supervision alone. The holder passes only
	// its context, so no gate, connector or candidate can suggest a target.
	// A returned pin belongs to the attempt, even alongside an error.
	//
	// Honor cancellation and the deadline. Nothing can stop a resolver that
	// ignores them. It then outlives the attempt, so it must own its inputs.
	// A pin it returns late is closed, but one it never returns stays its own.
	resolve func(context.Context) (*FinalProbePin, error)
}

func (d *DeferredProbe) take() *deferredProbe {
	if d == nil || d.pending == nil {
		return nil
	}
	return d.pending.Swap(nil)
}

// Close abandons an unused resolver without calling it. The issuer still
// owns whatever the resolver captured. A winning BindDelivery owns the one
// resolution, which then ends only with its context.
func (d *DeferredProbe) Close() { d.take() }

// await runs the resolver once, after every check that needs no probe. The
// caller must close the returned probe and cancel ctx when the attempt ends.
func (d *deferredProbe) await(ctx context.Context) (*finalProbe, error) {
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	// Unbuffered, so a probe is either received or still owned by the sender.
	// After cancellation nobody receives and the sender must close it.
	result := make(chan *finalProbe)
	go func() {
		pin, err := d.resolve(ctx)
		probe := pin.take()
		if err != nil {
			probe.close()
			probe = nil
		}
		select {
		case result <- probe:
		case <-ctx.Done():
			probe.close()
		}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case probe := <-result:
		if err := contextError(ctx); err != nil {
			probe.close()
			return nil, err
		}
		return probe, nil
	}
}
