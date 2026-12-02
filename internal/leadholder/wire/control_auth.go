package wire

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strconv"
)

// LaunchAuthVersion is the pre-start version in which the control exchange
// proves both ends to each other. The daemon's offer, the holder's hello and
// the daemon's proof use the same control frame types as the v2 exchange
// ([PreStartVersion]), with payloads of their own that no v2 decoder reads.
//
// The proof is an HMAC-SHA256 under a secret of exactly [LaunchAuthSecretSize]
// bytes that only the daemon and one launch's holder hold. Each side proves
// itself over the same canonical bytes, a label naming the endpoint apart, so a
// MAC of one side never verifies as the other's. The bytes bind the endpoint,
// the selected version, the lead role, the home, the binding, the holder, the
// launch (its role epoch and its launch intent), both nonces and the hello's
// spec digest, so a MAC cannot be moved to another launch, another connection
// or another holder. The role epoch alone does not name a launch: a re-enrolled
// home restarts role epochs at 1, so the launch intent is bound too, and the
// holder's hello names the launch ([LaunchID]).
//
// The exchange is
//
//  1. daemon to holder: [LaunchAuthOffer], with the binding the daemon means and
//     a fresh daemon nonce;
//  2. holder to daemon: [LaunchAuthHello], with a fresh holder nonce and the
//     holder's MAC (the daemon checks it before it goes on);
//  3. daemon to holder: [LaunchAuthProof], with the daemon's MAC (the holder
//     checks it before it reads anything else).
//
// The package only computes and compares. Where the secret comes from, how the
// nonces are drawn and what is done after the proof are the callers' affair.
// No error or value of this package holds the secret, a nonce or a MAC.
const LaunchAuthVersion = 3

const (
	// LaunchAuthSecretSize is the exact length of the secret, in bytes.
	LaunchAuthSecretSize = 32
	// LaunchAuthNonceSize is the length of each nonce, in bytes.
	LaunchAuthNonceSize = 32

	// launchAuthLabel starts the canonical bytes. It names the construction and
	// its version; v2 adds the launch intent after the epoch.
	launchAuthLabel = "ataniq.holder.launch-auth.v2\x00"
)

// ErrLaunchSecret is returned for a secret that is not exactly
// [LaunchAuthSecretSize] bytes, or is all zero. The error never holds the
// bytes.
var ErrLaunchSecret = errors.New("wire: invalid launch secret")

// LaunchAuthEndpoint says which end a MAC proves. The value is the first
// member of the canonical bytes.
type LaunchAuthEndpoint string

const (
	AuthEndpointHolder LaunchAuthEndpoint = "holder"
	AuthEndpointDaemon LaunchAuthEndpoint = "daemon"
)

// CheckLaunchAuthSecret refuses a secret that is not exactly
// [LaunchAuthSecretSize] bytes or is all zero.
func CheckLaunchAuthSecret(secret []byte) error {
	if len(secret) != LaunchAuthSecretSize || allZero(secret) {
		return ErrLaunchSecret
	}
	return nil
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// LaunchHolder names the holder a launch is for, as the store's holder member
// does: the authority that owns the store, the store and the incarnation.
type LaunchHolder struct {
	Authority   string `json:"authority" wire:"required"`
	Store       string `json:"store" wire:"required"`
	Incarnation string `json:"incarnation" wire:"required"`
}

// launchIntentSize is the length of a launch intent: 128 bits as lower-case
// hexadecimal text, as the launch record writes it.
const launchIntentSize = 32

// LaunchID names one launch: the record's role epoch and its 128-bit launch
// intent. The role epoch alone is never enough: a re-enrolled home restarts
// role epochs at 1. It mirrors the shape of the daemon's launch identity
// without importing it.
type LaunchID struct {
	// Epoch is the record's role epoch, from 1.
	Epoch uint64 `json:"role_epoch" wire:"required"`
	// Intent is the record's launch intent: 32 lower-case hexadecimal
	// characters. An all-zero intent is not refused here, as the record's own
	// checks do not refuse it.
	Intent string `json:"launch_intent" wire:"required"`
}

func (l LaunchID) validate() error {
	if err := checkEpoch(l.Epoch); err != nil {
		return err
	}
	return checkHex("launch_intent", l.Intent, launchIntentSize)
}

// Validate checks both members of the launch.
func (l LaunchID) Validate() error { return l.validate() }

// LaunchBinding is what one launch is bound to. Two bindings are the same
// when they are equal as values.
type LaunchBinding struct {
	// Role is the lead's role name, as the attach protocol spells it.
	Role string `json:"role" wire:"required"`
	// Home is 64 lower-case hexadecimal characters.
	Home string `json:"home" wire:"required"`
	// BindingID is 1 to 128 bytes of letters, digits and . _ : -
	BindingID string       `json:"binding_id" wire:"required"`
	Holder    LaunchHolder `json:"holder" wire:"required"`
	// Epoch is the launch record's role epoch, which is the holder's epoch,
	// from 1.
	Epoch uint64 `json:"epoch" wire:"required"`
	// Intent is the launch record's launch intent: 32 lower-case hexadecimal
	// characters.
	Intent string `json:"launch_intent" wire:"required"`
}

// Launch returns the launch the binding names: its role epoch and intent.
func (b LaunchBinding) Launch() LaunchID { return LaunchID{Epoch: b.Epoch, Intent: b.Intent} }

const (
	alnum = lower + upper + digits
	// maxStoreName and maxBindingID are the length caps of those two members.
	maxStoreName = 64
	maxBindingID = 128
)

func (h LaunchHolder) validate() error {
	if err := checkHex("holder authority", h.Authority, 64); err != nil {
		return err
	}
	if !charsIn(h.Store, 1, maxStoreName, alnum+"._-") {
		return invalidf("holder store is not 1 to %d bytes of letters, digits and . _ -", maxStoreName)
	}
	return checkHex("holder incarnation", h.Incarnation, 32)
}

func (b LaunchBinding) validate() error {
	if err := checkText("role", b.Role, 1, MaxLead, false); err != nil {
		return err
	}
	if err := checkHex("home", b.Home, 64); err != nil {
		return err
	}
	if !charsIn(b.BindingID, 1, maxBindingID, alnum+"._:-") {
		return invalidf("binding_id is not 1 to %d bytes of letters, digits and . _ : -", maxBindingID)
	}
	if err := b.Holder.validate(); err != nil {
		return err
	}
	return b.Launch().validate()
}

// Validate checks every member of the binding.
func (b LaunchBinding) Validate() error { return b.validate() }

// checkNonce checks a nonce member: 64 lower-case hexadecimal characters that
// are not all zero. It returns the raw bytes.
func checkNonce(field, s string) ([]byte, error) {
	if err := checkHex(field, s, 2*LaunchAuthNonceSize); err != nil {
		return nil, err
	}
	raw, err := hex.DecodeString(s)
	if err != nil {
		return nil, invalidf("%s is not hexadecimal", field)
	}
	if allZero(raw) {
		return nil, invalidf("%s is all zero", field)
	}
	return raw, nil
}

func nonceHex(field string, raw []byte) (string, error) {
	if len(raw) != LaunchAuthNonceSize || allZero(raw) {
		return "", invalidf("%s is not %d bytes that are not all zero", field, LaunchAuthNonceSize)
	}
	return hex.EncodeToString(raw), nil
}

// LaunchAuthOffer is the daemon's authenticated offer. Version is
// [LaunchAuthVersion]; Range is the daemon's protocol range, which must
// include it.
type LaunchAuthOffer struct {
	Version     uint16        `json:"version" wire:"required"`
	Range       VersionRange  `json:"range" wire:"required"`
	Binding     LaunchBinding `json:"binding" wire:"required"`
	DaemonNonce string        `json:"daemon_nonce" wire:"required"`
}

func (o *LaunchAuthOffer) validate() error {
	if o.Version != LaunchAuthVersion {
		return invalidf("unsupported authenticated offer version")
	}
	if !o.Range.valid() {
		return errors.Join(ErrInvalid, RefuseRange)
	}
	if err := o.Binding.validate(); err != nil {
		return err
	}
	_, err := checkNonce("daemon_nonce", o.DaemonNonce)
	return err
}

// NewLaunchAuthOffer makes the daemon's offer for a binding, with its nonce.
// The range is the daemon's own and must include [LaunchAuthVersion].
func NewLaunchAuthOffer(local VersionRange, b LaunchBinding, daemonNonce []byte) (LaunchAuthOffer, error) {
	n, err := nonceHex("daemon nonce", daemonNonce)
	if err != nil {
		return LaunchAuthOffer{}, err
	}
	o := LaunchAuthOffer{Version: LaunchAuthVersion, Range: local, Binding: b, DaemonNonce: n}
	if err := o.validate(); err != nil {
		return LaunchAuthOffer{}, err
	}
	if !o.Range.holds(LaunchAuthVersion) {
		return LaunchAuthOffer{}, RefuseNoVersion
	}
	return o, nil
}

func (r VersionRange) holds(v uint16) bool { return r.valid() && r.Min <= v && v <= r.Max }

// Offers reports whether the offer's range includes [LaunchAuthVersion].
func (o LaunchAuthOffer) Offers() bool { return o.Range.holds(LaunchAuthVersion) }

func EncodeLaunchAuthOffer(o LaunchAuthOffer) ([]byte, error) { return encodeMessage(TypeRequest, &o) }

// DecodeLaunchAuthOffer decodes and validates the payload of an authenticated
// offer. A v2 offer, a legacy request and a launch spec are refused.
func DecodeLaunchAuthOffer(payload []byte) (LaunchAuthOffer, error) {
	var o LaunchAuthOffer
	err := decodePreStart(&o, payload)
	return pick(o, err)
}

// LaunchAuthHello is the holder's answer to a [LaunchAuthOffer]: the members
// of the v2 [ControlHello], the launch the holder is for, the holder's nonce
// and the holder's MAC. Its Version and Selected are [LaunchAuthVersion]. Its
// Launch is the offer's binding's launch: the holder has already compared the
// binding with its own, and the daemon refuses a hello that names another.
type LaunchAuthHello struct {
	Version     uint16         `json:"version" wire:"required"`
	Range       VersionRange   `json:"range" wire:"required"`
	Selected    uint16         `json:"selected" wire:"required"`
	Build       HolderBuild    `json:"build_id" wire:"required"`
	Packs       []PackIdentity `json:"packs" wire:"required"`
	HookFrames  []uint16       `json:"hook_frames" wire:"required"`
	Session     bool           `json:"session" wire:"required"`
	SpecDigest  string         `json:"spec_digest" wire:"required"`
	Launch      LaunchID       `json:"launch" wire:"required"`
	HolderNonce string         `json:"holder_nonce" wire:"required"`
	HolderMAC   string         `json:"holder_mac" wire:"required"`
}

// control returns the hello's v2 members as a [ControlHello] that still has
// the authenticated version, to be checked by the same rules.
func (h LaunchAuthHello) control() ControlHello {
	return ControlHello{
		Version: h.Version, Range: h.Range, Selected: h.Selected, Build: h.Build,
		Packs: h.Packs, HookFrames: h.HookFrames, Session: h.Session, SpecDigest: h.SpecDigest,
	}
}

func (h *LaunchAuthHello) validate() error {
	if h.Selected != LaunchAuthVersion {
		return invalidf("unsupported hello selection")
	}
	c := h.control()
	if err := c.validateAs(LaunchAuthVersion); err != nil {
		return err
	}
	if err := h.Launch.validate(); err != nil {
		return err
	}
	if _, err := checkNonce("holder_nonce", h.HolderNonce); err != nil {
		return err
	}
	return checkHex("holder_mac", h.HolderMAC, 2*sha256.Size)
}

func EncodeLaunchAuthHello(h LaunchAuthHello) ([]byte, error) { return encodeMessage(TypeResponse, &h) }

// DecodeLaunchAuthHello decodes and validates the payload of an authenticated
// hello. A v2 hello is refused.
func DecodeLaunchAuthHello(payload []byte) (LaunchAuthHello, error) {
	var h LaunchAuthHello
	err := decodePreStart(&h, payload)
	return pick(h, err)
}

// LaunchAuthProof is the daemon's last frame: its MAC.
type LaunchAuthProof struct {
	Version   uint16 `json:"version" wire:"required"`
	DaemonMAC string `json:"daemon_mac" wire:"required"`
}

func (p *LaunchAuthProof) validate() error {
	if p.Version != LaunchAuthVersion {
		return invalidf("unsupported proof version")
	}
	return checkHex("daemon_mac", p.DaemonMAC, 2*sha256.Size)
}

func EncodeLaunchAuthProof(p LaunchAuthProof) ([]byte, error) { return encodeMessage(TypeRequest, &p) }

// DecodeLaunchAuthProof decodes and validates the payload of the daemon's
// proof. A legacy request, an offer and a launch spec are refused.
func DecodeLaunchAuthProof(payload []byte) (LaunchAuthProof, error) {
	var p LaunchAuthProof
	err := decodePreStart(&p, payload)
	return pick(p, err)
}

// LaunchAuthInput is what a MAC covers besides the endpoint and the secret.
// The nonces are raw bytes. SpecDigest is the hello's spec_digest as text, and
// may be empty.
type LaunchAuthInput struct {
	Version     uint16
	Binding     LaunchBinding
	DaemonNonce []byte
	HolderNonce []byte
	SpecDigest  string
}

// LaunchAuthMAC computes the MAC of one endpoint: HMAC-SHA256 under the secret
// over the canonical bytes. The canonical bytes are the label
// "ataniq.holder.launch-auth.v2" and a zero byte, then each of these members as
// a 4-byte big-endian length and its bytes, in this order:
//
//	the endpoint label ("holder" or "daemon");
//	the selected version, in decimal;
//	the role;
//	the home;
//	the binding id;
//	the holder's authority;
//	the holder's store;
//	the holder's incarnation;
//	the epoch (the record's role epoch), in decimal;
//	the launch intent (32 lower-case hexadecimal characters, the text);
//	the daemon nonce, raw;
//	the holder nonce, raw;
//	the spec digest (empty, or 64 lower-case hexadecimal characters).
//
// Hexadecimal members are the text, not the decoded bytes. It refuses a
// secret that is not exactly [LaunchAuthSecretSize] bytes or is all zero, an
// invalid binding, a nonce that is not [LaunchAuthNonceSize] bytes or is all
// zero, and a spec digest of another form.
func LaunchAuthMAC(endpoint LaunchAuthEndpoint, secret []byte, in LaunchAuthInput) ([]byte, error) {
	if endpoint != AuthEndpointHolder && endpoint != AuthEndpointDaemon {
		return nil, invalidf("unknown endpoint label")
	}
	if err := CheckLaunchAuthSecret(secret); err != nil {
		return nil, err
	}
	if in.Version == 0 {
		return nil, invalidf("version is 0")
	}
	if err := in.Binding.validate(); err != nil {
		return nil, err
	}
	if _, err := nonceHex("daemon nonce", in.DaemonNonce); err != nil {
		return nil, err
	}
	if _, err := nonceHex("holder nonce", in.HolderNonce); err != nil {
		return nil, err
	}
	if in.SpecDigest != "" {
		if err := checkHex("spec_digest", in.SpecDigest, 2*sha256.Size); err != nil {
			return nil, err
		}
	}
	m := hmac.New(sha256.New, secret)
	m.Write(launchAuthBytes(endpoint, in))
	return m.Sum(nil), nil
}

func launchAuthBytes(endpoint LaunchAuthEndpoint, in LaunchAuthInput) []byte {
	b := []byte(launchAuthLabel)
	member := func(p []byte) {
		b = binary.BigEndian.AppendUint32(b, uint32(len(p)))
		b = append(b, p...)
	}
	b2 := in.Binding
	member([]byte(endpoint))
	member([]byte(strconv.FormatUint(uint64(in.Version), 10)))
	member([]byte(b2.Role))
	member([]byte(b2.Home))
	member([]byte(b2.BindingID))
	member([]byte(b2.Holder.Authority))
	member([]byte(b2.Holder.Store))
	member([]byte(b2.Holder.Incarnation))
	member([]byte(strconv.FormatUint(b2.Epoch, 10)))
	member([]byte(b2.Intent))
	member(in.DaemonNonce)
	member(in.HolderNonce)
	member([]byte(in.SpecDigest))
	return b
}

// authInput reads what both MACs cover from an offer and the hello it was
// answered with. The two must already be valid.
func authInput(offer LaunchAuthOffer, hello LaunchAuthHello) (LaunchAuthInput, error) {
	dn, err := checkNonce("daemon_nonce", offer.DaemonNonce)
	if err != nil {
		return LaunchAuthInput{}, err
	}
	hn, err := checkNonce("holder_nonce", hello.HolderNonce)
	if err != nil {
		return LaunchAuthInput{}, err
	}
	return LaunchAuthInput{
		Version: hello.Selected, Binding: offer.Binding,
		DaemonNonce: dn, HolderNonce: hn, SpecDigest: hello.SpecDigest,
	}, nil
}

// checkMAC compares a MAC member with the one computed, in constant time.
func checkMAC(endpoint LaunchAuthEndpoint, secret []byte, in LaunchAuthInput, got string) error {
	want, err := LaunchAuthMAC(endpoint, secret, in)
	if err != nil {
		return err
	}
	have, err := hex.DecodeString(got)
	if err != nil || !hmac.Equal(have, want) {
		return RefuseAuthFailed
	}
	return nil
}

// SealLaunchAuthHello is the holder's half, the first step: it answers the
// offer with the v2 hello h, the launch of the offer's binding, the holder's
// nonce and the holder's MAC. It
// refuses an offer whose range lacks [LaunchAuthVersion]. The offer is the one
// decoded from the wire; the holder has already compared its binding with its
// own.
func SealLaunchAuthHello(secret []byte, offer LaunchAuthOffer, h ControlHello, holderNonce []byte) (LaunchAuthHello, error) {
	if err := CheckLaunchAuthSecret(secret); err != nil {
		return LaunchAuthHello{}, err
	}
	if err := offer.validate(); err != nil {
		return LaunchAuthHello{}, err
	}
	hn, err := nonceHex("holder nonce", holderNonce)
	if err != nil {
		return LaunchAuthHello{}, err
	}
	out := LaunchAuthHello{
		Version: LaunchAuthVersion, Range: VersionRange{Min: ControlVersion, Max: LaunchAuthVersion}, Selected: LaunchAuthVersion,
		Build: h.Build, Packs: h.Packs, HookFrames: h.HookFrames, Session: h.Session, SpecDigest: h.SpecDigest,
		Launch: offer.Binding.Launch(), HolderNonce: hn,
	}
	if v, err := NegotiateVersion(offer.Range, out.Range); err != nil || v != LaunchAuthVersion {
		return LaunchAuthHello{}, RefuseNoVersion
	}
	in, err := authInput(offer, out)
	if err != nil {
		return LaunchAuthHello{}, err
	}
	mac, err := LaunchAuthMAC(AuthEndpointHolder, secret, in)
	if err != nil {
		return LaunchAuthHello{}, err
	}
	out.HolderMAC = hex.EncodeToString(mac)
	if err := out.validate(); err != nil {
		return LaunchAuthHello{}, err
	}
	return out, nil
}

// VerifyLaunchAuthProof is the holder's half, the last step: it checks the
// daemon's proof against the offer it read and the hello it sent. It returns
// [RefuseAuthFailed] for a MAC that does not match.
func VerifyLaunchAuthProof(secret []byte, offer LaunchAuthOffer, hello LaunchAuthHello, proof LaunchAuthProof) error {
	if err := CheckLaunchAuthSecret(secret); err != nil {
		return err
	}
	if err := proof.validate(); err != nil {
		return err
	}
	in, err := checkedInput(offer, hello)
	if err != nil {
		return err
	}
	return checkMAC(AuthEndpointDaemon, secret, in, proof.DaemonMAC)
}

// VerifyLaunchAuthHello is the daemon's half, the first step: it checks the
// holder's hello against the offer it sent, including the holder's MAC. It
// returns [RefuseAuthFailed] for a MAC that does not match.
func VerifyLaunchAuthHello(secret []byte, offer LaunchAuthOffer, hello LaunchAuthHello) error {
	if err := CheckLaunchAuthSecret(secret); err != nil {
		return err
	}
	in, err := checkedInput(offer, hello)
	if err != nil {
		return err
	}
	return checkMAC(AuthEndpointHolder, secret, in, hello.HolderMAC)
}

// SealLaunchAuthProof is the daemon's half, the last step: the proof of the
// daemon, made only for a hello that [VerifyLaunchAuthHello] accepts, so a
// daemon never proves itself to a holder that did not prove itself first.
func SealLaunchAuthProof(secret []byte, offer LaunchAuthOffer, hello LaunchAuthHello) (LaunchAuthProof, error) {
	if err := VerifyLaunchAuthHello(secret, offer, hello); err != nil {
		return LaunchAuthProof{}, err
	}
	in, err := checkedInput(offer, hello)
	if err != nil {
		return LaunchAuthProof{}, err
	}
	mac, err := LaunchAuthMAC(AuthEndpointDaemon, secret, in)
	if err != nil {
		return LaunchAuthProof{}, err
	}
	return LaunchAuthProof{Version: LaunchAuthVersion, DaemonMAC: hex.EncodeToString(mac)}, nil
}

// checkedInput validates the offer and the hello, checks that the hello names
// the launch of the offer's binding (before any MAC is computed) and that the
// hello's selection is the one the two ranges give.
func checkedInput(offer LaunchAuthOffer, hello LaunchAuthHello) (LaunchAuthInput, error) {
	if err := offer.validate(); err != nil {
		return LaunchAuthInput{}, err
	}
	if err := hello.validate(); err != nil {
		return LaunchAuthInput{}, err
	}
	if hello.Launch != offer.Binding.Launch() {
		return LaunchAuthInput{}, RefuseBindingMismatch
	}
	v, err := NegotiateVersion(offer.Range, hello.Range)
	if err != nil {
		return LaunchAuthInput{}, err
	}
	if v != hello.Selected {
		return LaunchAuthInput{}, RefuseSelection
	}
	return authInput(offer, hello)
}

// NegotiateLaunchAuth is [NegotiateLaunch] for the authenticated hello: it
// verifies the hello's build, packs, capabilities and spec digest against the
// intent and decodes the exact spec bytes, at [LaunchAuthVersion]. It does not
// look at the MACs: the caller has checked them first. Agreement on the spec
// authorizes nothing to start.
func NegotiateLaunchAuth(local VersionRange, h *LaunchAuthHello, want LaunchRequirements, payload []byte) (LaunchSpec, error) {
	if h == nil {
		return LaunchSpec{}, RefuseLaunchVersion
	}
	c := h.control()
	return negotiateLaunch(local, &c, LaunchAuthVersion, want, payload)
}
