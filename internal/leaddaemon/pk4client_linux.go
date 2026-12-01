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
	"net"
	"time"

	"ataniq/internal/leadholder/wire"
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
// refusal of the wire package. Code is the holder's code; the holder's text is
// not kept.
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

// pk4Refusal maps a holder's refusal code. At the offer, a holder that cannot
// authenticate is one kind of its own.
func pk4Refusal(code string, atOffer bool) error {
	if atOffer && (code == string(wire.RefuseAuthUnavailable) || code == wire.CodeBadRequest) {
		return &pk4UnauthenticatedError{Code: code}
	}
	if r := wire.NegotiationRefusal(code); pk4KnownRefusals[r] {
		return r
	}
	return &pk4RefusalError{Code: code}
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
	if _, err := io.ReadFull(h.nonce, n); err != nil {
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
			return nil, &pk4ProtocolError{Step: "hello", Err: herr}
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
		return wire.Response{}, wire.HolderBuild{}, nil, &pk4ProtocolError{Step: "response", Err: err}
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
			return pk4Display{}, false, &pk4ProtocolError{Step: "display", Err: herr}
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
		return pk4Display{}, &pk4ProtocolError{Step: "display", Err: err}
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
