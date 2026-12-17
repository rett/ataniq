//go:build linux

package serve

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"ataniq/internal/leadholder/buildid"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/wire"
)

func (c Config) localHolderHello() (wire.ControlHello, error) {
	id, err := buildid.Self()
	if err != nil {
		return wire.ControlHello{}, wire.RefuseBuild
	}
	packs := []wire.PackIdentity{}
	if c.PackIdentities != nil {
		packs, err = c.PackIdentities(id)
		if err != nil {
			return wire.ControlHello{}, err
		}
	}
	return wire.ControlHello{
		Version: wire.PreStartVersion,
		Range:   wire.VersionRange{Min: wire.ControlVersion, Max: wire.PreStartVersion},
		Build:   wire.HolderBuild{Module: id.Module, Version: id.Version, Revision: id.Revision, Modified: id.Modified},
		Packs:   packs,
		// This service has no hook port or session block in Status yet.
		HookFrames: []uint16{}, Session: false,
	}, nil
}

// preStart answers one offer and checks at most one subsequent spec. The
// selected hello lives on this connection's stack. Closing after the hello
// completes a display-only exchange.
func (s *Server) preStart(conn net.Conn, reader *wire.Reader, offer wire.ControlOffer) {
	h, err := s.cfg.holderHello()
	if err != nil {
		s.controlRefusal(conn, err)
		return
	}
	h.Selected, err = wire.NegotiateVersion(offer.Range, h.Range)
	if err != nil {
		s.controlRefusal(conn, err)
		return
	}
	h.SpecDigest = s.cfg.Launch.SpecDigest
	p, err := wire.EncodeControlHello(h)
	if err != nil {
		s.controlRefusal(conn, err)
		return
	}
	if wire.Write(conn, wire.ControlResponses, wire.TypeResponse, p) != nil {
		return
	}
	f, err := reader.Next()
	if err != nil {
		if !errors.Is(err, io.EOF) {
			s.count(cntControlOther)
			s.emit(eventlog.EventRefusal, eventlog.Fields{Reason: "control-bad-frame"})
		}
		return
	}
	spec, err := wire.NegotiateLaunch(offer.Range, &h, s.cfg.Launch, f.Payload)
	if err != nil {
		s.controlRefusal(conn, err)
		return
	}
	if spec.Epoch != s.cfg.Epoch {
		s.count(cntControlEpoch)
		s.emit(eventlog.EventRefusal, eventlog.Fields{Reason: "wrong-epoch"})
		s.respond(conn, refusal(wire.CodeWrongEpoch, "the request is for another epoch"))
		return
	}
	// Agreement on these bytes does not authorize starting an agent.
	s.respond(conn, wire.Response{OK: true})
}

// cntControlAuth counts the control connections that the launch authentication
// refused, for any reason.
const cntControlAuth = "control_refused_auth"

// LaunchAuth is what makes a holder prove itself and require the daemon's
// proof on its control socket (wire.LaunchAuthVersion). Without it the holder
// is as it was: a legacy request or a v2 exchange is served, and an
// authenticated offer is refused as unavailable. A holder started by a daemon
// that has a per-launch secret has one; nothing else sets it yet.
type LaunchAuth struct {
	// Binding is what this launch is bound to, launch included: Epoch is the
	// launch record's role epoch and Intent its launch intent (32 lower-case
	// hexadecimal characters), and the two together name the launch. Its Role
	// must be Config.Lead and its Epoch Config.Epoch. An offer for any other
	// binding, another intent or another role epoch included, is refused before
	// the holder says anything, and a spec for another intent is refused after
	// the proof. Until the managed holder mode feeds it from the verified launch
	// record, only tests set it.
	Binding wire.LaunchBinding
	// Secret is the per-launch secret: exactly wire.LaunchAuthSecretSize bytes,
	// not all zero. It is never logged, counted or put in an answer.
	Secret []byte
	// Nonce is where the holder's nonce comes from; nil means crypto/rand.
	Nonce io.Reader
}

// String and GoString keep the secret out of anything that formats a
// LaunchAuth, a Config that holds one included.
func (a LaunchAuth) String() string   { return "serve.LaunchAuth{redacted}" }
func (a LaunchAuth) GoString() string { return a.String() }

// checkLaunchAuth validates Config.LaunchAuth before any socket exists, and
// replaces it with a private copy, so that the caller's slice is not shared. A
// nil LaunchAuth is valid, but not with a start callback of the Config, which
// only a holder with a LaunchAuth calls. No error text holds the secret.
func (c *Config) checkLaunchAuth() error {
	if err := c.checkStartCallbacks(); err != nil {
		return err
	}
	if c.LaunchAuth == nil {
		return nil
	}
	a := *c.LaunchAuth
	if err := wire.CheckLaunchAuthSecret(a.Secret); err != nil {
		return fmt.Errorf("serve: Config.LaunchAuth.Secret: %w", err)
	}
	if err := a.Binding.Validate(); err != nil {
		return fmt.Errorf("serve: Config.LaunchAuth.Binding: %w", err)
	}
	if a.Binding.Epoch != c.Epoch {
		return errors.New("serve: Config.LaunchAuth.Binding.Epoch is not Config.Epoch")
	}
	if a.Binding.Role != c.Lead {
		return errors.New("serve: Config.LaunchAuth.Binding.Role is not Config.Lead")
	}
	a.Secret = bytes.Clone(a.Secret)
	c.LaunchAuth = &a
	return nil
}

// launchAuthRefusal answers and counts a refusal of the authentication, with
// an event that carries the reason and nothing else.
func (s *Server) launchAuthRefusal(conn net.Conn, code wire.NegotiationRefusal) {
	s.count(cntControlAuth)
	s.emit(eventlog.EventRefusal, eventlog.Fields{Reason: string(code)})
	s.respond(conn, wire.Response{Code: string(code)})
}

// launchAuthClosed counts and logs a connection that ended, or sent a frame
// the reader refuses, before the exchange was done. Nothing is answered: there
// is no one to read it, or no frame to answer.
func (s *Server) launchAuthClosed(err error) {
	s.count(cntControlAuth)
	reason := "control-bad-frame"
	if errors.Is(err, io.EOF) {
		reason = "launch-auth-closed"
	}
	s.emit(eventlog.EventRefusal, eventlog.Fields{Reason: reason})
}

// launchAuth runs a control connection whose first frame was an authenticated
// offer, or any first frame while the holder has a LaunchAuth. offer is the
// decoded authenticated offer, or nil when the first frame was something else.
//
//  1. Without a LaunchAuth the offer is refused: launch-auth-unavailable.
//  2. With one, anything but an authenticated offer is refused
//     (launch-auth-required) and nothing is dispatched.
//  3. The offer must include version 3 and carry exactly this holder's
//     binding, launch intent and role epoch included; otherwise it is refused
//     (no-common-version, launch-binding-mismatch) and the holder says nothing
//     else.
//  4. The holder draws its nonce and sends its hello, which names its launch
//     (role epoch and intent), with its MAC. A failure to draw is refused and
//     no hello is sent.
//  5. It reads exactly one frame, which must be the daemon's proof. Anything
//     else, or a proof that does not verify, is refused (launch-auth-failed)
//     and the connection ends without a spec being read.
//  6. After a proof that verifies it accepts exactly one more frame: the spec,
//     or one legacy request. A spec for another role epoch is refused
//     (wrong-epoch), and so is a spec whose intent_id is not the bound launch
//     intent (launch-binding-mismatch): a holder never takes a spec rendered
//     for another launch.
//
// The whole exchange is inside the deadline controlExchange set. The secret,
// the nonces and the MACs never reach a log, an event, an error or an answer.
func (s *Server) launchAuth(conn net.Conn, reader *wire.Reader, offer *wire.LaunchAuthOffer) {
	la := s.cfg.LaunchAuth
	if la == nil {
		s.launchAuthRefusal(conn, wire.RefuseAuthUnavailable)
		return
	}
	if offer == nil {
		s.launchAuthRefusal(conn, wire.RefuseAuthRequired)
		return
	}
	if !offer.Offers() {
		s.launchAuthRefusal(conn, wire.RefuseNoVersion)
		return
	}
	if offer.Binding != la.Binding {
		s.launchAuthRefusal(conn, wire.RefuseBindingMismatch)
		return
	}
	nonce := make([]byte, wire.LaunchAuthNonceSize)
	src := la.Nonce
	if src == nil {
		src = rand.Reader
	}
	if _, err := io.ReadFull(src, nonce); err != nil {
		s.launchAuthRefusal(conn, wire.RefuseAuthFailed)
		return
	}
	h, err := s.cfg.holderHello()
	if err != nil {
		s.controlRefusal(conn, err)
		return
	}
	h.SpecDigest = s.cfg.Launch.SpecDigest
	hello, err := wire.SealLaunchAuthHello(la.Secret, *offer, h, nonce)
	if err != nil {
		// An all-zero draw, or a hello that cannot encode.
		s.launchAuthRefusal(conn, wire.RefuseAuthFailed)
		return
	}
	p, err := wire.EncodeLaunchAuthHello(hello)
	if err != nil {
		s.launchAuthRefusal(conn, wire.RefuseAuthFailed)
		return
	}
	if wire.Write(conn, wire.ControlResponses, wire.TypeResponse, p) != nil {
		return
	}
	f, err := reader.Next()
	if err != nil {
		s.launchAuthClosed(err)
		return
	}
	proof, err := wire.DecodeLaunchAuthProof(f.Payload)
	if err != nil || wire.VerifyLaunchAuthProof(la.Secret, *offer, hello, proof) != nil {
		s.launchAuthRefusal(conn, wire.RefuseAuthFailed)
		return
	}
	// The daemon is proven. The callback runs before the next frame is read.
	if s.cfg.DaemonProven != nil {
		s.provenProofOnce.Do(func() { s.cfg.DaemonProven(ProvenProof) })
	}
	// One more frame: a legacy request, or the spec.
	f, err = reader.Next()
	if err != nil {
		s.launchAuthClosed(err)
		return
	}
	if req, rerr := wire.DecodeRequest(f.Payload); rerr == nil {
		resp := s.dispatch(req)
		// The phase an answer carried is told after the write returned, from
		// the response that was written.
		if s.respond(conn, resp) == nil {
			if req.Op == wire.OpDrain && resp.OK && resp.Drain != nil {
				s.commandEvent(req, "ok")
			}
			s.statusServed(req, resp)
		}
		return
	}
	spec, err := wire.NegotiateLaunchAuth(offer.Range, &hello, s.cfg.Launch, f.Payload)
	if err != nil {
		s.controlRefusal(conn, err)
		return
	}
	if spec.Epoch != s.cfg.Epoch {
		s.count(cntControlEpoch)
		s.emit(eventlog.EventRefusal, eventlog.Fields{Reason: "wrong-epoch"})
		s.respond(conn, refusal(wire.CodeWrongEpoch, "the request is for another epoch"))
		return
	}
	if spec.IntentID != la.Binding.Intent {
		// The refusal is the code alone: the intent is in no text or event.
		s.launchAuthRefusal(conn, wire.RefuseBindingMismatch)
		return
	}
	s.ackLaunch(conn, f.Payload)
}

// ackLaunch reserves the first ACK, then checks again after the blocking
// write. An identical retry can recover an answer without republishing.
// Neither the answer nor the evidence authorizes a release.
func (s *Server) ackLaunch(conn net.Conn, payload []byte) {
	s.mu.Lock()
	switch {
	case s.closed || s.finishing || s.start.Phase != wire.StartWaiting || s.agreeing:
		s.mu.Unlock()
		s.respond(conn, refusal(wire.CodeBusy, "the holder is not waiting for a spec"))
		return
	case s.agreed:
		// NegotiateLaunchAuth already checked this retry against the
		// same fixed digest. The server need not retain another copy.
		s.mu.Unlock()
		s.respond(conn, wire.Response{OK: true})
		return
	}
	s.agreeing = true
	s.mu.Unlock()

	// Keep retries out until the link has resolved this attempt, including
	// on failure. The daemon can see OK before the write even returns.
	agreed := s.publishLaunch(conn, payload)
	s.mu.Lock()
	s.agreeing = false
	s.mu.Unlock()
	if agreed && s.cfg.DaemonProven != nil {
		s.cfg.DaemonProven(ProvenAgreement)
	}
}

func (s *Server) publishLaunch(conn net.Conn, payload []byte) bool {
	if begin := s.cfg.LaunchPending; begin != nil {
		finish := begin(time.Now().Add(s.cfg.HandshakeTimeout))
		defer finish()
	}
	err := s.respond(conn, wire.Response{OK: true})
	s.mu.Lock()
	if err != nil || s.closed || s.finishing || s.start.Phase != wire.StartWaiting {
		s.mu.Unlock()
		return false
	}
	s.agreed = true
	s.mu.Unlock()
	if s.cfg.LaunchAgreed != nil {
		s.cfg.LaunchAgreed(s.cfg.LaunchAuth.Binding, s.cfg.Launch, string(payload))
	}
	return true
}
