package leaddaemon

// The daemon's half of the authenticated pre-start control exchange with one
// managed holder (PK-4; the holder's half is serve/prestart_linux.go). Every
// control connection to a managed holder is authenticated, a status poll
// included:
//
//  1. the daemon draws a fresh nonce, dials through its caller's function and
//     sends the authenticated offer (wire.NewLaunchAuthOffer);
//  2. it reads exactly one answer: an authenticated hello, which it checks
//     (wire.VerifyLaunchAuthHello: the selection, the launch the hello names
//     and the holder's MAC), or a refusal, which ends the connection;
//  3. only for a hello it has verified, it sends its proof
//     (wire.SealLaunchAuthProof), then exactly one frame: one legacy request,
//     or the launch spec with its digest.
//
// The client computes no MAC of its own: wire's halves do. It never sends its
// proof for a hello it has not verified, never retries on its own, never falls
// back to an unauthenticated exchange for anything but the display of an N-1
// holder, and closes every connection it opened before it returns. It knows no
// path and dials only through the function its caller passes; it opens no
// file, starts nothing and decides nothing. No error, result or formatted value
// holds the secret, a nonce or a MAC.

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"ataniq/internal/launchpolicy"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/pack"
)

// pk4Config is what one managed launch's control client is made from. The
// caller dials the holder's control socket (at the path it takes from the host
// layout); this file knows no path.
type pk4Config struct {
	// Dial opens one connection to the holder's control socket.
	Dial func(context.Context) (net.Conn, error)
	// Binding is the launch's binding, its launch intent and role epoch
	// included.
	Binding wire.LaunchBinding
	// Secret is the per-launch secret: exactly wire.LaunchAuthSecretSize
	// bytes, not all zero. The holder value keeps a copy.
	Secret []byte
	// Nonce is where the daemon's nonces come from; nil means crypto/rand.
	// The holder reads it one draw at a time, so it need not be safe for
	// concurrent use.
	Nonce io.Reader
	// Local is the daemon's protocol range: exactly
	// {wire.ControlVersion, wire.LaunchAuthVersion}.
	Local wire.VersionRange
	// Timeout bounds each connection, from the dial to the close.
	Timeout time.Duration
}

// String and GoString keep the secret out of anything that formats a config.
func (c pk4Config) String() string   { return "leaddaemon.pk4Config{redacted}" }
func (c pk4Config) GoString() string { return c.String() }

// pk4Holder is the control client of one managed launch's holder.
type pk4Holder struct {
	dial    func(context.Context) (net.Conn, error)
	binding wire.LaunchBinding
	secret  []byte
	// nonceMu serializes the draw: a caller's reader need not be safe for
	// concurrent use, and status polls run concurrently.
	nonceMu sync.Mutex
	nonce   io.Reader
	local   wire.VersionRange
	timeout time.Duration
}

// String and GoString keep the secret out of anything that formats a holder.
func (h *pk4Holder) String() string   { return "leaddaemon.pk4Holder{redacted}" }
func (h *pk4Holder) GoString() string { return h.String() }

// pk4ConfigError is a refusal of the configuration. It names the member and
// never holds the secret.
type pk4ConfigError struct {
	Member string
	Err    error
}

func (e *pk4ConfigError) Error() string {
	return "leaddaemon: holder control config: " + e.Member + ": " + e.Err.Error()
}
func (e *pk4ConfigError) Unwrap() error { return e.Err }

// pk4NewHolder checks the configuration, before anything is dialled, and
// returns the client. The secret is copied.
func pk4NewHolder(c pk4Config) (*pk4Holder, error) {
	bad := func(member string, err error) (*pk4Holder, error) {
		return nil, &pk4ConfigError{Member: member, Err: err}
	}
	if c.Dial == nil {
		return bad("Dial", errors.New("no dial function"))
	}
	if err := c.Binding.Validate(); err != nil {
		return bad("Binding", err)
	}
	if err := wire.CheckLaunchAuthSecret(c.Secret); err != nil {
		return bad("Secret", err)
	}
	if c.Local != (wire.VersionRange{Min: wire.ControlVersion, Max: wire.LaunchAuthVersion}) {
		return bad("Local", fmt.Errorf("the range is not {%d, %d}", wire.ControlVersion, wire.LaunchAuthVersion))
	}
	if c.Timeout <= 0 {
		return bad("Timeout", errors.New("the timeout is not greater than zero"))
	}
	src := c.Nonce
	if src == nil {
		src = rand.Reader
	}
	return &pk4Holder{
		dial: c.Dial, binding: c.Binding, secret: bytes.Clone(c.Secret),
		nonce: src, local: c.Local, timeout: c.Timeout,
	}, nil
}

// pk4ErrNonce is a nonce that could not be drawn, or was drawn all zero.
// Nothing is dialled.
var pk4ErrNonce = errors.New("leaddaemon: the daemon nonce could not be drawn")

// errPK4SpecMissing: no launch spec is produced, and this build may not prove
// a holder without one. The drive maps it to its reason spec-missing (N7
// section 7). The release build always returns it; the dev build returns it
// unless the waiver lists pk4-client. Nothing is drawn or dialled before it.
var errPK4SpecMissing = errors.New("leaddaemon: no launch spec, and this build proves no holder without one")

// errPK4StartRefused: the holder's status answer says its start is refused.
// The status returned with it carries the reason, from the wire's closed list.
// The drive maps it to holder-refused with that reason.
var errPK4StartRefused = errors.New("leaddaemon: the holder says its start is refused")

// pk4UnauthenticatedError is a holder that answered the authenticated offer as
// a holder that cannot authenticate: launch-auth-unavailable (it has no launch
// secret) or bad-request (it predates the authenticated offer). Code is the
// holder's code. Such a holder gets no proof, no spec and no request.
type pk4UnauthenticatedError struct {
	Code string
}

func (e *pk4UnauthenticatedError) Error() string {
	return "leaddaemon: the holder is not authenticated (" + e.Code + "); nothing was sent"
}

// pk4RefusalError is a refusal from the holder whose code is no negotiation
// refusal of the wire package. Code is the holder's code when it is one the
// control protocol names, and pk4UnknownRefusal otherwise; the holder's text
// is not kept.
type pk4RefusalError struct {
	Code string
}

func (e *pk4RefusalError) Error() string { return "leaddaemon: the holder refused: " + e.Code }

// Is makes a wrong-epoch refusal match pk4ErrWrongEpoch.
func (e *pk4RefusalError) Is(target error) bool {
	return target == pk4ErrWrongEpoch && e.Code == wire.CodeWrongEpoch
}

// pk4ErrWrongEpoch matches a holder's wrong-epoch refusal.
var pk4ErrWrongEpoch = errors.New("leaddaemon: the holder refused another epoch")

// pk4ProtocolError is an answer the client cannot use: a frame the reader
// refuses, an answer of the wrong kind, the end of the connection, a timeout.
// Nothing more is sent after it.
type pk4ProtocolError struct {
	Step string
	Err  error
}

func (e *pk4ProtocolError) Error() string {
	return "leaddaemon: holder control " + e.Step + ": " + e.Err.Error()
}
func (e *pk4ProtocolError) Unwrap() error { return e.Err }

// pk4HelloError is an authenticated hello that does not verify: the MAC
// (wire.RefuseAuthFailed), the launch it names (wire.RefuseBindingMismatch),
// its selection, or an agreement that does not hold (build, packs,
// capabilities, spec digest). No proof is sent.
type pk4HelloError struct {
	Err error
}

func (e *pk4HelloError) Error() string {
	return "leaddaemon: the holder's hello is refused: " + e.Err.Error()
}
func (e *pk4HelloError) Unwrap() error { return e.Err }

// pk4KnownRefusals are the codes that come back as a wire.NegotiationRefusal.
var pk4KnownRefusals = map[wire.NegotiationRefusal]bool{
	wire.RefuseRange: true, wire.RefuseNoVersion: true, wire.RefuseSelection: true,
	wire.RefuseHelloRequired: true, wire.RefuseLaunchVersion: true, wire.RefuseBuild: true,
	wire.RefusePack: true, wire.RefuseCapability: true, wire.RefuseSpecDigest: true,
	wire.RefuseAuthRequired: true, wire.RefuseAuthUnavailable: true,
	wire.RefuseBindingMismatch: true, wire.RefuseAuthFailed: true,
}

// pk4UnknownRefusal is the code an error carries for a refusal whose code the
// client does not recognize. The holder's own word is never kept: it is
// peer-controlled text, and a holder could make it the daemon's MAC.
const pk4UnknownRefusal = "unknown-refusal"

// pk4Refusal maps a holder's refusal code. At the offer, a holder that cannot
// authenticate is one kind of its own.
func pk4Refusal(code string, atOffer bool) error {
	if atOffer && (code == string(wire.RefuseAuthUnavailable) || code == wire.CodeBadRequest) {
		return &pk4UnauthenticatedError{Code: code}
	}
	if r := wire.NegotiationRefusal(code); pk4KnownRefusals[r] {
		return r
	}
	switch code {
	case wire.CodeDisabled, wire.CodeWrongEpoch, wire.CodeBusy, wire.CodeBadRequest,
		wire.CodeWriterRefused, wire.CodeWrongLaunch, wire.CodeFenced:
		return &pk4RefusalError{Code: code}
	}
	return &pk4RefusalError{Code: pk4UnknownRefusal}
}

// pk4Malformed is what an answer the wire decoders refuse becomes: a fixed
// diagnostic. The decoders' own text can quote the peer's member names and
// values, which a holder could set to the daemon's nonce or MAC, so it is
// never kept. The kind stays testable with errors.Is(err, wire.ErrInvalid).
func pk4Malformed(err error) error {
	if errors.Is(err, wire.ErrInvalid) {
		return fmt.Errorf("%w (the detail is not kept)", wire.ErrInvalid)
	}
	return errors.New("the answer cannot be decoded")
}

// pk4Conn is one open connection: the offer sent and, once verified, the
// hello. It holds nonces and a MAC and is never returned to a caller.
type pk4Conn struct {
	conn   net.Conn
	reader *wire.Reader
	ctx    context.Context
	offer  wire.LaunchAuthOffer
	hello  wire.LaunchAuthHello
	stop   func() bool
}

func (c *pk4Conn) close() {
	c.stop()
	c.conn.Close()
}

// pk4Dial dials one connection with one deadline over the whole of it: the
// earlier of the timeout and the context's deadline. A context that ends sets
// a past deadline.
func (h *pk4Holder) pk4Dial(ctx context.Context) (*pk4Conn, error) {
	dctx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	conn, err := h.dial(dctx)
	if err != nil {
		return nil, &pk4ProtocolError{Step: "dial", Err: err}
	}
	if conn == nil {
		return nil, &pk4ProtocolError{Step: "dial", Err: errors.New("no connection")}
	}
	until, _ := dctx.Deadline()
	if err := conn.SetDeadline(until); err != nil {
		conn.Close()
		return nil, &pk4ProtocolError{Step: "dial", Err: err}
	}
	// Registered after the deadline above, so a context that has already
	// ended overrides it.
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })
	return &pk4Conn{conn: conn, reader: wire.NewReader(conn, wire.ControlResponses), ctx: ctx, stop: stop}, nil
}

// pk4Offer draws the daemon's nonce and makes the offer's payload. It is pure
// but for the draw, and runs before anything is dialled.
func (h *pk4Holder) pk4Offer() (wire.LaunchAuthOffer, []byte, error) {
	n := make([]byte, wire.LaunchAuthNonceSize)
	h.nonceMu.Lock()
	_, err := io.ReadFull(h.nonce, n)
	h.nonceMu.Unlock()
	if err != nil {
		return wire.LaunchAuthOffer{}, nil, pk4ErrNonce
	}
	offer, err := wire.NewLaunchAuthOffer(h.local, h.binding, n)
	if err != nil {
		// An all-zero draw; NewLaunchAuthOffer refuses it.
		return wire.LaunchAuthOffer{}, nil, pk4ErrNonce
	}
	p, err := wire.EncodeLaunchAuthOffer(offer)
	if err != nil {
		return wire.LaunchAuthOffer{}, nil, err
	}
	return offer, p, nil
}

// pk4Fail wraps an error of the connection, with the context's when it ended.
func (c *pk4Conn) pk4Fail(step string, err error) error {
	if cerr := c.ctx.Err(); cerr != nil {
		err = errors.Join(cerr, err)
	}
	return &pk4ProtocolError{Step: step, Err: err}
}

func (c *pk4Conn) pk4Write(step string, payload []byte) error {
	if err := wire.Write(c.conn, wire.ControlRequests, wire.TypeRequest, payload); err != nil {
		return c.pk4Fail(step, err)
	}
	return nil
}

func (c *pk4Conn) pk4Read(step string) ([]byte, error) {
	f, err := c.reader.Next()
	if err != nil {
		return nil, c.pk4Fail(step, err)
	}
	return f.Payload, nil
}

// pk4Open draws the nonce, dials, sends the offer and checks the hello. On
// success the caller owns the connection; on any error it is closed and
// nothing but the offer was sent.
func (h *pk4Holder) pk4Open(ctx context.Context) (*pk4Conn, error) {
	offer, payload, err := h.pk4Offer()
	if err != nil {
		return nil, err
	}
	c, err := h.pk4Dial(ctx)
	if err != nil {
		return nil, err
	}
	c.offer = offer
	if err := c.pk4Write("offer", payload); err != nil {
		c.close()
		return nil, err
	}
	answer, err := c.pk4Read("hello")
	if err != nil {
		c.close()
		return nil, err
	}
	hello, herr := wire.DecodeLaunchAuthHello(answer)
	if herr != nil {
		c.close()
		resp, rerr := wire.DecodeResponse(answer)
		if rerr != nil {
			return nil, &pk4ProtocolError{Step: "hello", Err: pk4Malformed(herr)}
		}
		if resp.OK {
			return nil, &pk4ProtocolError{Step: "hello", Err: errors.New("an ok response where the hello belongs")}
		}
		return nil, pk4Refusal(resp.Code, true)
	}
	if err := wire.VerifyLaunchAuthHello(h.secret, offer, hello); err != nil {
		c.close()
		return nil, &pk4HelloError{Err: err}
	}
	c.hello = hello
	return c, nil
}

// pk4Prove sends the daemon's proof on a connection whose hello is verified.
func (h *pk4Holder) pk4Prove(c *pk4Conn) error {
	proof, err := wire.SealLaunchAuthProof(h.secret, c.offer, c.hello)
	if err != nil {
		return &pk4HelloError{Err: err}
	}
	p, err := wire.EncodeLaunchAuthProof(proof)
	if err != nil {
		return &pk4HelloError{Err: err}
	}
	return c.pk4Write("proof", p)
}

// pk4Call is the authenticated call: offer, hello check, proof, one legacy
// request, one response. Every control request to a managed holder goes this
// way, status polls included. The response is returned as the holder gave it,
// a refusal included; the hello's build and packs are returned with it.
func (h *pk4Holder) pk4Call(ctx context.Context, req wire.Request) (wire.Response, wire.HolderBuild, []wire.PackIdentity, error) {
	payload, err := wire.EncodeRequest(req)
	if err != nil {
		return wire.Response{}, wire.HolderBuild{}, nil, err
	}
	c, err := h.pk4Open(ctx)
	if err != nil {
		return wire.Response{}, wire.HolderBuild{}, nil, err
	}
	defer c.close()
	if err := h.pk4Prove(c); err != nil {
		return wire.Response{}, wire.HolderBuild{}, nil, err
	}
	if err := c.pk4Write("request", payload); err != nil {
		return wire.Response{}, wire.HolderBuild{}, nil, err
	}
	answer, err := c.pk4Read("response")
	if err != nil {
		return wire.Response{}, wire.HolderBuild{}, nil, err
	}
	resp, err := wire.DecodeResponse(answer)
	if err != nil {
		return wire.Response{}, wire.HolderBuild{}, nil, &pk4ProtocolError{Step: "response", Err: pk4Malformed(err)}
	}
	return resp, c.hello.Build, append([]wire.PackIdentity(nil), c.hello.Packs...), nil
}

// pk4Status is the authenticated status poll: the holder's status, or an
// error for a refusal or an answer without one.
func (h *pk4Holder) pk4Status(ctx context.Context) (wire.Status, wire.HolderBuild, []wire.PackIdentity, error) {
	resp, build, packs, err := h.pk4Call(ctx, wire.Request{Op: wire.OpStatus, Epoch: h.binding.Epoch})
	if err != nil {
		return wire.Status{}, wire.HolderBuild{}, nil, err
	}
	if !resp.OK {
		return wire.Status{}, wire.HolderBuild{}, nil, pk4Refusal(resp.Code, false)
	}
	if resp.Status == nil {
		return wire.Status{}, wire.HolderBuild{}, nil, &pk4ProtocolError{Step: "response", Err: errors.New("a status answer without a status")}
	}
	if resp.Status.Epoch != h.binding.Epoch || resp.Status.Lead != h.binding.Role {
		return wire.Status{}, wire.HolderBuild{}, nil, &pk4ProtocolError{
			Step: "response", Err: errors.New("the status identifies another launch"),
		}
	}
	return *resp.Status, build, packs, nil
}

// pk4Display is what the daemon shows of a holder's version. Only a holder
// shown at version 3 has proved itself; what an N-1 holder (version 2 or 1)
// reports is its own claim. It carries nothing a caller could use to launch:
// N/N-1 display compatibility grants no launch capability.
type pk4Display struct {
	// Version is the version the holder was shown at: 3, 2 or 1.
	Version uint16
	// Authenticated is true only at version 3.
	Authenticated bool
	// Build and Packs are the hello's (versions 3 and 2).
	Build wire.HolderBuild
	Packs []wire.PackIdentity
	// Status is the holder's status (versions 3 and 1).
	Status *wire.Status
}

// Note says plainly whether the holder is authenticated.
func (d pk4Display) Note() string {
	if d.Authenticated {
		return "authenticated"
	}
	return fmt.Sprintf("not authenticated (version %d): display only, no launch", d.Version)
}

// pk4Show reports the holder's version and status. It sends no spec and no
// request but a status request:
//
//  1. the authenticated status call: version 3, authenticated;
//  2. if the holder answered the offer as a holder that cannot authenticate,
//     a second connection sends the v2 offer and checks the v2 hello: version
//     2, not authenticated, and the connection is closed after the hello;
//  3. if that answer is bad-request, a third connection sends the legacy
//     status request: version 1, not authenticated.
//
// Any other answer at any step is an error.
func (h *pk4Holder) pk4Show(ctx context.Context) (pk4Display, error) {
	st, build, packs, err := h.pk4Status(ctx)
	if err == nil {
		return pk4Display{Version: wire.LaunchAuthVersion, Authenticated: true, Build: build, Packs: packs, Status: &st}, nil
	}
	var ue *pk4UnauthenticatedError
	if !errors.As(err, &ue) {
		return pk4Display{}, err
	}
	d, legacy, err := h.pk4ShowV2(ctx)
	if err != nil || !legacy {
		return d, err
	}
	return h.pk4ShowV1(ctx)
}

// pk4V2Range is the range of the display offer to an N-1 holder.
var pk4V2Range = wire.VersionRange{Min: wire.ControlVersion, Max: wire.PreStartVersion}

// pk4Plain runs one unauthenticated display exchange: one frame out, one
// frame back, close.
func (h *pk4Holder) pk4Plain(ctx context.Context, payload []byte) ([]byte, error) {
	c, err := h.pk4Dial(ctx)
	if err != nil {
		return nil, err
	}
	defer c.close()
	if err := c.pk4Write("display", payload); err != nil {
		return nil, err
	}
	return c.pk4Read("display")
}

// pk4ShowV2 sends the v2 offer. legacy is true when the holder answered it
// bad-request (a v1 holder).
func (h *pk4Holder) pk4ShowV2(ctx context.Context) (d pk4Display, legacy bool, err error) {
	payload, err := wire.EncodeControlOffer(wire.ControlOffer{Version: wire.PreStartVersion, Range: pk4V2Range})
	if err != nil {
		return pk4Display{}, false, err
	}
	answer, err := h.pk4Plain(ctx, payload)
	if err != nil {
		return pk4Display{}, false, err
	}
	hello, herr := wire.DecodeControlHello(answer)
	if herr != nil {
		resp, rerr := wire.DecodeResponse(answer)
		switch {
		case rerr != nil:
			return pk4Display{}, false, &pk4ProtocolError{Step: "display", Err: pk4Malformed(herr)}
		case !resp.OK && resp.Code == wire.CodeBadRequest:
			return pk4Display{}, true, nil
		case !resp.OK:
			return pk4Display{}, false, pk4Refusal(resp.Code, false)
		}
		return pk4Display{}, false, &pk4ProtocolError{Step: "display", Err: errors.New("an ok response where the hello belongs")}
	}
	v, err := wire.DisplayVersion(pk4V2Range, &hello)
	if err != nil {
		return pk4Display{}, false, &pk4ProtocolError{Step: "display", Err: err}
	}
	if v != wire.PreStartVersion {
		return pk4Display{}, false, &pk4ProtocolError{Step: "display", Err: fmt.Errorf("the hello selects version %d", v)}
	}
	return pk4Display{Version: v, Build: hello.Build, Packs: hello.Packs}, false, nil
}

// pk4ShowV1 sends the legacy status request to a v1 holder.
func (h *pk4Holder) pk4ShowV1(ctx context.Context) (pk4Display, error) {
	payload, err := wire.EncodeRequest(wire.Request{Op: wire.OpStatus, Epoch: h.binding.Epoch})
	if err != nil {
		return pk4Display{}, err
	}
	answer, err := h.pk4Plain(ctx, payload)
	if err != nil {
		return pk4Display{}, err
	}
	resp, err := wire.DecodeResponse(answer)
	if err != nil {
		return pk4Display{}, &pk4ProtocolError{Step: "display", Err: pk4Malformed(err)}
	}
	if !resp.OK {
		return pk4Display{}, pk4Refusal(resp.Code, false)
	}
	if resp.Status == nil {
		return pk4Display{}, &pk4ProtocolError{Step: "display", Err: errors.New("a status answer without a status")}
	}
	v, err := wire.DisplayVersion(pk4V2Range, nil)
	if err != nil {
		return pk4Display{}, &pk4ProtocolError{Step: "display", Err: err}
	}
	return pk4Display{Version: v, Status: resp.Status}, nil
}

// pk4LaunchInput is what the launch sends and what it is checked against. It
// has no recognizer member: the fence's recognizer is the one the daemon's
// own recheck returns, never a copy the caller passes.
type pk4LaunchInput struct {
	// Spec is the exact spec bytes, as the renderer encoded them once.
	Spec []byte
	// Want is what the launch record and the build expect of the holder: its
	// build, the pack identity, the spec digest, the hook frame and session.
	Want wire.LaunchRequirements
	// Rendered is the spec the renderer judged: its role and transport, and
	// the argv, environment and profile digest the bytes must carry.
	Rendered launchpolicy.Spec
	Policy   *launchpolicy.Policy
	Snapshot launchpolicy.Snapshot
	Intent   launchpolicy.Intent
	// Only the managed producer supplies the independent pins and file
	// evidence for the managed policy stages.
	managed *pk4ManagedCheck
}

// pk4Agreement is the holder's agreement on the exact spec bytes. Agreement
// authorizes nothing to start: the go is the signed go's (G-12), and nothing
// here starts a unit or a lead.
type pk4Agreement struct {
	// Version is the selected version (3).
	Version uint16
	// Build is the hello's build; Pack and SpecDigest are the agreed ones.
	Build      wire.HolderBuild
	Pack       wire.PackIdentity
	SpecDigest string
	// Class and PolicyDigest are the recheck's verdict.
	Class        pack.ModeClass
	PolicyDigest string
	// FenceRecognizer is the recognizer the fence uses: Verdict.Recognizer of
	// the daemon's recheck of the bytes it sent, and nothing else.
	FenceRecognizer string
}

// pk4SpecError refuses spec bytes before anything is dialled: bytes that are
// too large, that do not decode or do not have the launch record's digest,
// or that name another pack, launch or profile, or another argv, environment
// or profile digest, than the rendered spec. Member names what differs.
type pk4SpecError struct {
	Member string
	Err    error
}

func (e *pk4SpecError) Error() string {
	return "leaddaemon: the launch spec is refused before any dial: " + e.Member + ": " + e.Err.Error()
}
func (e *pk4SpecError) Unwrap() error { return e.Err }

// pk4RecheckError is the recheck's refusal of the decoded spec. Nothing is
// dialled.
type pk4RecheckError struct {
	Refusal *launchpolicy.Refusal
}

func (e *pk4RecheckError) Error() string {
	return "leaddaemon: the recheck refused the launch spec: " + e.Refusal.Error()
}
func (e *pk4RecheckError) Unwrap() error { return e.Refusal }

// pk4Recheck is every step of the launch before the dial, and is pure: the
// bytes are bounded and decoded against the record's digest (the digest of
// the bytes as given, never of a re-encoding), compared with the binding, the
// snapshot and the rendered spec, and rechecked on a decoded copy.
func (h *pk4Holder) pk4Recheck(in pk4LaunchInput) (launchpolicy.Verdict, error) {
	bad := func(member string, err error) (launchpolicy.Verdict, error) {
		return launchpolicy.Verdict{}, &pk4SpecError{Member: member, Err: err}
	}
	if len(in.Spec) > wire.MaxControlPayload {
		return bad("spec", wire.ErrTooLarge)
	}
	spec, err := wire.DecodeLaunchSpec(in.Spec, in.Want.SpecDigest)
	if err != nil {
		return bad("spec", err)
	}
	if spec.Pack != in.Want.Pack {
		return bad("pack", wire.RefusePack)
	}
	if name, _, _ := strings.Cut(spec.Pack.Name, "@"); name != string(in.Snapshot.Pack) {
		return bad("pack name", wire.RefusePack)
	}
	if spec.Epoch != h.binding.Epoch {
		return bad("epoch", errors.New("not the binding's role epoch"))
	}
	if spec.IntentID != h.binding.Intent {
		return bad("intent_id", errors.New("not the binding's launch intent"))
	}
	if !bytes.Equal(spec.RequestedProfile, in.Snapshot.Requested) {
		return bad("requested_profile", errors.New("not the snapshot's requested profile"))
	}
	if !slices.Equal(spec.Argv, in.Rendered.Argv) {
		return bad("argv", errors.New("not the rendered argv"))
	}
	decoded := pk4DecodedSpec(spec, in.Rendered.Transport)
	if !maps.Equal(decoded.Env, in.Rendered.Env) {
		return bad("env", errors.New("not the rendered environment"))
	}
	if spec.ProfileDigest != in.Rendered.ProfileDigest {
		return bad("profile_digest", errors.New("not the rendered profile digest"))
	}
	if in.managed != nil {
		return in.managed.recheck(h.binding, in, spec, decoded)
	}
	decoded.Role = in.Rendered.Role
	v, r := launchpolicy.Recheck(in.Policy, decoded, in.Snapshot, in.Intent)
	if r != nil {
		return launchpolicy.Verdict{}, &pk4RecheckError{Refusal: r}
	}
	return v, nil
}

func pk4DecodedSpec(spec wire.LaunchSpec, transport pack.Transport) launchpolicy.Spec {
	env := make(map[string]string, len(spec.Env))
	for _, e := range spec.Env {
		env[e.Name] = e.Value
	}
	return launchpolicy.Spec{
		Role: spec.RegistryID, Transport: transport,
		Argv: slices.Clone(spec.Argv), Env: env, ProfileDigest: spec.ProfileDigest,
	}
}

// pk4Launch sends the launch spec with its digest:
//
//  1. before any dial, the bytes are bounded, decoded against the record's
//     digest, compared with the binding, the snapshot and the rendered spec,
//     and rechecked on a decoded copy. Managed inputs also remeasure
//     their files and run launchpolicy.RecheckManaged before the dial.
//  2. the offer and the hello check, as every connection;
//  3. before the proof, wire.NegotiateLaunchAuth checks the hello's build,
//     packs, capabilities and spec digest against Want and the bytes: the
//     daemon never proves itself for a launch it will not send;
//  4. the proof, then the bytes exactly as given, one frame; one answer; close.
//     Nothing is written after the spec.
//
// The agreement's fence recognizer is the recheck's Verdict.Recognizer. The
// client never reads Snapshot.Recognizer (Recheck compares it). Agreement
// authorizes nothing to start.
func (h *pk4Holder) pk4Launch(ctx context.Context, in pk4LaunchInput) (pk4Agreement, error) {
	verdict, err := h.pk4Recheck(in)
	if err != nil {
		return pk4Agreement{}, err
	}
	c, err := h.pk4Open(ctx)
	if err != nil {
		return pk4Agreement{}, err
	}
	defer c.close()
	if _, err := wire.NegotiateLaunchAuth(h.local, &c.hello, in.Want, in.Spec); err != nil {
		return pk4Agreement{}, &pk4HelloError{Err: err}
	}
	if err := h.pk4Prove(c); err != nil {
		return pk4Agreement{}, err
	}
	if err := c.pk4Write("spec", in.Spec); err != nil {
		return pk4Agreement{}, err
	}
	answer, err := c.pk4Read("spec answer")
	if err != nil {
		return pk4Agreement{}, err
	}
	resp, err := wire.DecodeResponse(answer)
	if err != nil {
		return pk4Agreement{}, &pk4ProtocolError{Step: "spec answer", Err: pk4Malformed(err)}
	}
	if !resp.OK {
		return pk4Agreement{}, pk4Refusal(resp.Code, false)
	}
	if resp.Status != nil || resp.Inject != nil || resp.Drain != nil {
		return pk4Agreement{}, &pk4ProtocolError{Step: "spec answer", Err: errors.New("the agreement is not a bare ok")}
	}
	return pk4Agreement{
		Version: c.hello.Selected, Build: c.hello.Build, Pack: in.Want.Pack, SpecDigest: in.Want.SpecDigest,
		Class: verdict.Class, PolicyDigest: verdict.PolicyDigest, FenceRecognizer: verdict.Recognizer,
	}, nil
}
