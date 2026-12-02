package desklink

import (
	"context"
	"errors"
	"maps"
	"net"
	"strings"
	"sync"

	"ataniq/internal/seatgate"
)

// Principal identifies a device's enrolled principal and role at this desk.
// Both strings come from the local enrollment authority.
type Principal struct {
	ID   string
	Role string
}

// Peer binds the authenticated TLS key to its enrollment for this connection.
type Peer struct {
	Fingerprint    string
	Principal      Principal
	ChannelBinding ChannelBinding
}

// Registry holds the desk's device enrollments and their open connections in
// memory. Share one registry across connections. Its zero value admits nobody.
type Registry struct {
	mu      sync.Mutex
	devices map[string]*device
	// stopping holds, by pin, the sessions of removed pins whose ServeConn
	// has not returned yet, so that a later RevokeDevice of the same device
	// waits for them too. ServeConn forgets its session when it returns.
	stopping map[string]map[*session]struct{}
}

type device struct {
	principal Principal
	live      map[*session]struct{}
}

type session struct {
	raw    net.Conn
	pin    string // set before attach
	cancel context.CancelFunc
	// done is closed by ServeConn when it returns, after the handler.
	done chan struct{}
}

// Enroll pins a device's SPKI fingerprint to p. A duplicate pin is an error,
// including an attempt to change its principal or role.
func (r *Registry) Enroll(fingerprint string, p Principal) error {
	if !seatgate.ValidFingerprint(fingerprint) {
		return errors.New("desklink: invalid device fingerprint")
	}
	if strings.TrimSpace(p.ID) == "" || strings.TrimSpace(p.Role) == "" {
		return errors.New("desklink: missing principal ID or role")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.devices[fingerprint] != nil {
		return errors.New("desklink: device already enrolled")
	}
	if r.devices == nil {
		r.devices = make(map[string]*device)
	}
	r.devices[fingerprint] = &device{principal: p, live: make(map[*session]struct{})}
	return nil
}

// Revoke removes every enrollment with the given principal ID, cancels its
// handlers and closes their transports. It reports whether it removed any pins.
// It does not wait for the handlers; a later [Registry.RevokeDevice] of one of
// its devices does.
func (r *Registry) Revoke(principalID string) bool {
	r.mu.Lock()
	var live []*session
	removed := false
	for pin, d := range r.devices {
		if d.principal.ID == principalID {
			delete(r.devices, pin)
			for s := range d.live {
				live = append(live, s)
			}
			r.keepStoppingLocked(pin, d)
			removed = true
		}
	}
	r.mu.Unlock()
	for _, s := range live {
		s.cancel()
		s.raw.Close()
	}
	return removed
}

// RevokeDevice removes the one pin of a device, keeping the other pins of its
// principal, cancels each of its live sessions, closes their transports, and
// waits until every handler of those sessions has returned or ctx ends. This is
// the local stop of a TLS desk: when it returns nil, no byte of that device's
// connections is being served any more. It reports whether it removed the pin.
// A handler that has not returned when ctx ends gives (removed, ctx.Err()): the
// pin is already gone, and the caller treats the revocation as pending. The
// sessions of a pin removed earlier (by a call that timed out, or by
// [Registry.Revoke]) are kept until their ServeConn returns, and every call
// for that pin waits for them again, so a retry never reports a stop while a
// handler still runs. A handshake in flight for the pin is refused by attach,
// as for [Registry.Revoke]. It refuses an invalid fingerprint, and an unknown
// pin with no session left removes nothing and returns nil.
func (r *Registry) RevokeDevice(ctx context.Context, fingerprint string) (bool, error) {
	if !seatgate.ValidFingerprint(fingerprint) {
		return false, errors.New("desklink: invalid device fingerprint")
	}
	r.mu.Lock()
	d := r.devices[fingerprint]
	removed := d != nil
	if removed {
		delete(r.devices, fingerprint)
		r.keepStoppingLocked(fingerprint, d)
	}
	live := make([]*session, 0, len(r.stopping[fingerprint]))
	for s := range r.stopping[fingerprint] {
		live = append(live, s)
	}
	r.mu.Unlock()
	for _, s := range live {
		s.cancel()
		s.raw.Close()
	}
	for _, s := range live {
		select {
		case <-s.done:
			continue
		default:
		}
		select {
		case <-s.done:
		case <-ctx.Done():
			return removed, ctx.Err()
		}
	}
	return removed, nil
}

// keepStoppingLocked records the live sessions of a removed device under its
// pin until each ServeConn returns.
func (r *Registry) keepStoppingLocked(pin string, d *device) {
	if len(d.live) == 0 {
		return
	}
	if r.stopping == nil {
		r.stopping = make(map[string]map[*session]struct{})
	}
	set := r.stopping[pin]
	if set == nil {
		set = make(map[*session]struct{}, len(d.live))
		r.stopping[pin] = set
	}
	for s := range d.live {
		set[s] = struct{}{}
	}
}

// snapshot preserves enrollment identity across the TLS handshake. If the
// same key is revoked and re-enrolled, it gets a different *device.
func (r *Registry) snapshot() map[string]*device {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.devices)
}

func (r *Registry) attach(pin string, d *device, s *session) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d == nil || r.devices[pin] != d {
		return false
	}
	d.live[s] = struct{}{}
	return true
}

func (r *Registry) detach(d *device, s *session) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(d.live, s)
}

// forget drops a session whose ServeConn has returned from the sessions a
// revocation still waits for.
func (r *Registry) forget(s *session) {
	r.mu.Lock()
	defer r.mu.Unlock()
	set := r.stopping[s.pin]
	if set == nil {
		return
	}
	delete(set, s)
	if len(set) == 0 {
		delete(r.stopping, s.pin)
	}
}
