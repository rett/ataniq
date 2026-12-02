package leadregistry

import (
	"fmt"

	"ataniq/internal/leadrole"
)

// Inhibit records a durable inhibition of the starts of a key (N1 C7 and C9),
// returning only when the record is synced. It is refused, writing nothing:
// with ErrInvalid when the inhibition is malformed (a key that is not a key, a
// reason other than unit-without-record and registry-behind, a detail over
// MaxInhibitDetailBytes or with a control character, a launch that is not a
// full launch ID), checked first; then as other writes are (ErrClosed,
// ErrBroken); with ErrCrossMode in a registry of version 1 or 2; and with
// ErrInvalid when the key's home is not this daemon's authority. An
// inhibition of the same key, reason and launch as one already recorded
// writes nothing and returns nil, whatever its detail.
//
// Nothing in this package lifts an inhibition.
func (r *Registry) Inhibit(in Inhibition) error {
	p := &inhibitPayload{Key: in.Key, Reason: in.Reason, Detail: in.Detail, Launch: in.clone().Launch}
	if err := p.validate(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.usable(); err != nil {
		return err
	}
	if !r.v3() {
		return fmt.Errorf("%w: an inhibition is the managed registry's", ErrCrossMode)
	}
	if err := r.admitInhibit(p); err != nil {
		return err
	}
	if r.inhibited(p.inhibition()) {
		return nil
	}
	rec, line, sum, err := r.prepare(kindInhibit, leadrole.Role{}, p)
	if err != nil {
		return err
	}
	if err := r.commit(rec, line, sum); err != nil {
		return err
	}
	r.applyInhibit(rec.payload.(*inhibitPayload))
	return nil
}

// Inhibitions returns every inhibition the registry records, in journal order,
// as copies. A registry of version 1 or 2 is refused with ErrCrossMode.
func (r *Registry) Inhibitions() ([]Inhibition, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, ErrClosed
	}
	if !r.v3() {
		return nil, fmt.Errorf("%w: the inhibitions are the managed registry's", ErrCrossMode)
	}
	out := make([]Inhibition, 0, len(r.inhibits))
	for _, in := range r.inhibits {
		out = append(out, in.clone())
	}
	return out, nil
}

// admitInhibit checks an inhibition against the registry, for a record being
// written and for a replayed one: its key is of this daemon's home.
func (r *Registry) admitInhibit(p *inhibitPayload) error {
	if p.Key.Home != r.binding.Authority {
		return invalid("inhibition key home is not this daemon's authority")
	}
	return nil
}

// inhibited says whether an inhibition of the same key, reason and launch is
// recorded.
func (r *Registry) inhibited(in Inhibition) bool {
	for _, h := range r.inhibits {
		if h.same(in) {
			return true
		}
	}
	return false
}

// applyInhibit keeps a recorded inhibition in memory, once.
func (r *Registry) applyInhibit(p *inhibitPayload) {
	if in := p.inhibition(); !r.inhibited(in) {
		r.inhibits = append(r.inhibits, in)
	}
}
