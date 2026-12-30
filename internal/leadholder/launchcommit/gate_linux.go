package launchcommit

import (
	"context"
	"sync/atomic"
	"syscall"

	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/deliverywire"
	"ataniq/internal/leadsandbox/evidencelink"
)

// StrictGateReservation owns one offline qualification attempt. Copies
// compete for a single Bind or Close, including on validation failure.
type StrictGateReservation struct {
	pending *atomic.Pointer[evidencelink.StrictGateReservation]
}

// ReserveStrictGateV2 arms a rendezvous before the holder filter denies
// socketpair. Only the probe-created pair carries measurement frames.
// Defer Close immediately. Never retry or downgrade on any failure.
func ReserveStrictGateV2() (*StrictGateReservation, error) {
	rendezvous, err := evidencelink.ReserveStrictGateV2()
	if err != nil {
		return nil, err
	}
	r := &StrictGateReservation{pending: new(atomic.Pointer[evidencelink.StrictGateReservation])}
	r.pending.Store(rendezvous)
	return r, nil
}

func (r *StrictGateReservation) take() *evidencelink.StrictGateReservation {
	if r == nil || r.pending == nil {
		return nil
	}
	return r.pending.Swap(nil)
}

// Close abandons an unclaimed reservation. A winning Bind owns cleanup.
func (r *StrictGateReservation) Close() {
	r.take().Close()
}

// Bind consumes the reservation after the authenticated service's full ACK
// write. Supply this launch's independent LaunchGate.Evidence snapshot from
// that callback, never one constructed from the candidate. VerifyCandidate's
// freshness, independent facts and stable input requirements still apply.
//
// Keep ctx live through Exchange. Its deadline or evidencelink.MaxDuration
// from Bind, whichever comes first, bounds both observations, the intervening
// wait and the exchange. Bound the independent gate read separately.
//
// Bind also consumes the independent FinalProbePin, even on refusal.
// Keep the trusted holder's gate and rendezvous exclusive. Exclude forwarding,
// ptrace, private pair aliases and credential forgery. The return sender and
// pair creator checks cannot prove confinement.
//
// Defer Close on the returned exchange. Keep the borrowed gate stable and
// unbuffered through Exchange, with the reverse noise reader active and no
// concurrent release. Use deliverywire.ServeStrictGateV2 in the probe.
// Supervise and reap it separately. Success grants no release authority.
func (r *StrictGateReservation) Bind(ctx context.Context, ack sandboxstart.LaunchEvidence, c Candidate, f Facts, secret []byte,
	gate syscall.Conn, pin *FinalProbePin) (*DeliveryExchange, error) {
	return r.bind(ctx, ack, c, f, secret, gate, pin.take(), nil)
}

// bind owns the rendezvous and whichever one of probe and late it is given.
// Neither can stand in for the other.
func (r *StrictGateReservation) bind(ctx context.Context, ack sandboxstart.LaunchEvidence, c Candidate, f Facts, secret []byte,
	gate syscall.Conn, probe *finalProbe, late *deferredProbe) (*DeliveryExchange, error) {
	rendezvous := r.take()
	defer rendezvous.Close()
	// The transport retains its own independently matched live pidfd on
	// success. No path needs the issuer's duplicate beyond this call.
	defer func() { probe.close() }()
	if probe != nil && late != nil || late == nil && !probe.usable() || late != nil && late.resolve == nil {
		return nil, deliverywire.ErrRefused
	}
	if ctx == nil || rendezvous == nil || gate == nil {
		return nil, deliverywire.ErrRefused
	}
	bound, cancel := context.WithTimeout(ctx, evidencelink.MaxDuration)
	if err := contextError(bound); err != nil {
		cancel()
		return nil, err
	}
	s, err := prepareExchange(c, f, secret)
	if err != nil {
		cancel()
		return nil, err
	}
	s.bound, s.cancel = bound, cancel
	if !s.matchesACK(ack, f.Binding, c.Payload) {
		s.discard()
		return nil, deliverywire.ErrRefused
	}
	// Ask supervision only once the launch itself is established. Discarding
	// the attempt cancels bound, which releases a late answer.
	if late != nil {
		if probe, err = late.await(bound); err != nil {
			s.discard()
			return nil, err
		}
	}
	if !probe.usable() || !probe.want.valid(f) {
		s.discard()
		return nil, deliverywire.ErrRefused
	}
	w := probe.want
	s.link, err = rendezvous.BindRecipientCheckedV2(bound, w.pid, probe.fd, w.uid, w.gid, func(ctx context.Context) bool {
		// Cancellation of Bind can precede its propagation to Exchange.
		return contextError(bound) == nil && probe.check(ctx) && contextError(bound) == nil
	})
	if cause := contextError(bound); cause != nil {
		s.link.Close()
		err = cause
	}
	if err != nil {
		s.discard()
		return nil, err
	}
	s.gate = gate
	return &DeliveryExchange{state: s}, nil
}

// LaunchEvidence is opaque but comparable. Construct only the expected
// value from the verified inputs. Compare the entire independent snapshot,
// including the exact payload. A proof-only waiver cannot match.
func (s *exchangeState) matchesACK(ack sandboxstart.LaunchEvidence, binding wire.LaunchBinding, payload []byte) bool {
	expected := sandboxstart.NewLaunchGate(binding, sandboxstart.LaunchIntent{Want: s.want})
	expected.Agreed(binding, s.want, string(payload))
	return ack != (sandboxstart.LaunchEvidence{}) && ack == expected.Evidence()
}
