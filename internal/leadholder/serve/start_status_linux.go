//go:build linux

package serve

import (
	"errors"
	"fmt"

	"ataniq/internal/leadholder/wire"
)

// ProvenKind says which proof of the daemon a Config.DaemonProven callback is
// told about. It is not a wire value.
type ProvenKind string

const (
	// ProvenProof: a daemon's proof under the per-launch secret verified on
	// the control socket. The holder's own hello was sent before it.
	ProvenProof ProvenKind = "proof"
	// ProvenAgreement: after a verified proof, a spec that this holder agrees
	// to was answered ok, and the answer was written in full.
	ProvenAgreement ProvenKind = "agreement"
)

// checkStartCallbacks refuses a start callback on a holder that has no
// LaunchAuth: only an authenticated daemon is ever told about, so the callback
// could never be called. It names the member and nothing else.
func (c *Config) checkStartCallbacks() error {
	if c.LaunchAuth != nil {
		return nil
	}
	if c.DaemonProven != nil {
		return errors.New("serve: Config.DaemonProven requires Config.LaunchAuth")
	}
	if c.StatusServed != nil {
		return errors.New("serve: Config.StatusServed requires Config.LaunchAuth")
	}
	return nil
}

// SetStart sets the holder's start status, the "start" member of every status
// answer after an authenticated daemon asks (see the package comment, "Start
// status"). It refuses, and changes nothing, on a server that has no
// LaunchAuth, on a status that does not validate, and on a step that
// [wire.StartStepAllowed] does not allow from the current phase. It may be
// called before Serve and from any goroutine, and from a callback of Config.
// It emits no event and no counter.
func (s *Server) SetStart(st wire.StartStatus) error {
	if s.cfg.LaunchAuth == nil {
		return errors.New("serve: a server without Config.LaunchAuth has no start status")
	}
	if err := st.Validate(); err != nil {
		return fmt.Errorf("serve: start status: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !wire.StartStepAllowed(s.start.Phase, st.Phase) {
		return errors.New("serve: the start status does not allow that step")
	}
	s.start = st
	return nil
}

// Start returns the current start status, and false on a server that has no
// LaunchAuth. A server that has one starts at the phase waiting.
func (s *Server) Start() (wire.StartStatus, bool) {
	if s.cfg.LaunchAuth == nil {
		return wire.StartStatus{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.start, true
}

// daemonProven tells Config.DaemonProven about a kind of proof, at most once
// per kind in the server's life. It runs on the connection's goroutine with no
// lock of the server held.
func (s *Server) daemonProven(kind ProvenKind) {
	if s.cfg.DaemonProven == nil {
		return
	}
	once := &s.provenProofOnce
	if kind == ProvenAgreement {
		once = &s.provenAgreeOnce
	}
	once.Do(func() { s.cfg.DaemonProven(kind) })
}

// statusServed tells Config.StatusServed that the answer r was written in
// full, when it is the ok status answer of an authenticated request: with the
// phase that the written answer carried. It runs on the connection's goroutine
// with no lock of the server held.
func (s *Server) statusServed(req wire.Request, r wire.Response) {
	if s.cfg.StatusServed == nil || req.Op != wire.OpStatus || !r.OK || r.Status == nil || r.Status.Start == nil {
		return
	}
	s.cfg.StatusServed(r.Status.Start.Phase)
}
