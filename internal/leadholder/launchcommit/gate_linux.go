package launchcommit

import (
	"os"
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

// ReserveStrictGateV1 arms the private pair before the holder filter denies
// socketpair. Defer Close immediately. Never retry or downgrade to an
// inherited endpoint or an ordinary gate on any failure.
func ReserveStrictGateV1() (*StrictGateReservation, error) {
	pair, err := evidencelink.ReserveStrictGateV1()
	if err != nil {
		return nil, err
	}
	r := &StrictGateReservation{pending: new(atomic.Pointer[evidencelink.StrictGateReservation])}
	r.pending.Store(pair)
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
// Independently authenticate the live final probe PID, process pidfd and UID
// in the holder's namespaces. Do not use an intermediary, gate creator or
// report claim. The pidfd is borrowed only for Bind. Only the trusted final
// probe may inherit the other end of this private connected Unix stream.
// Exclude aliases, forwarding and credential forgery. The receipt identifies
// a writer and cannot rule out other readers.
//
// Defer Close on the returned exchange. Keep the borrowed gate stable and
// unbuffered through Exchange, with the reverse noise reader active and no
// concurrent release. Use deliverywire.ServeStrictGateV1 in the probe.
// Supervise and reap it separately. Success grants no release authority.
func (r *StrictGateReservation) Bind(ack sandboxstart.LaunchEvidence, c Candidate, f Facts, secret []byte,
	gate syscall.Conn, pid int, pidfd *os.File, uid uint32) (*DeliveryExchange, error) {
	pair := r.take()
	if pair == nil {
		return nil, deliverywire.ErrRefused
	}
	defer pair.Close()
	if gate == nil {
		return nil, deliverywire.ErrRefused
	}
	s, err := prepareExchange(c, f, secret)
	if err != nil {
		return nil, err
	}
	if !s.matchesACK(ack, f.Binding, c.Payload) {
		s.discard()
		return nil, deliverywire.ErrRefused
	}
	s.link, err = pair.BindRecipient(pid, pidfd, uid)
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
