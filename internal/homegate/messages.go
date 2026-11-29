package homegate

import (
	"encoding/json"
	"fmt"
	"regexp"

	"ataniq/internal/homegate/frame"
)

// Namespaces of the SSHSIG signatures.
const (
	// NamespaceHome is the home key's namespace for hello-home and ready.
	NamespaceHome = "ataniq.homegate.v1"
	// NamespaceClient is the instance key's namespace for hello-proof.
	NamespaceClient = "ataniq.homegate.client.v1"
	// NamespaceReply is the home key's namespace for every reply after ready.
	NamespaceReply = "ataniq.homegate.reply.v1"
	// ChallengeDomain starts the challenge of a nonce-bound witness read.
	ChallengeDomain = "ataniq.homegate.challenge.v1\x00"
)

// Protocol is the only protocol version.
const Protocol = 1

// MaxDetail bounds the detail text of a refusal.
const MaxDetail = 256

// Frame kinds. The handshake kinds are 1 to 15, requests 16 to 31 and replies
// and pushes 32 and up.
const (
	KindHello      byte = 1
	KindHelloHome  byte = 2
	KindHelloProof byte = 3
	KindReady      byte = 4
	KindRefused    byte = 5

	KindSnapshot     byte = 16
	KindBindLaunch   byte = 17
	KindLookupLaunch byte = 18
	KindWatch        byte = 19
	KindPing         byte = 20

	KindSnapshotReply     byte = 32
	KindBindLaunchReply   byte = 33
	KindLookupLaunchReply byte = 34
	KindPong              byte = 35
	KindChanged           byte = 36
	KindKeepalive         byte = 37
)

// Refusal codes (section 2.6).
const (
	CodeProtoVersion      = "proto-version"
	CodeUnauthenticated   = "unauthenticated"
	CodeSuperseded        = "superseded"
	CodeMalformed         = "malformed"
	CodeTooLarge          = "too-large"
	CodeActivationOff     = "activation-off"
	CodeWitnessStale      = "witness-stale"
	CodeWitnessFenced     = "witness-fenced"
	CodeHomeClosed        = "home-closed"
	CodeHeadChanged       = "head-changed"
	CodePhaseClosed       = "phase-closed"
	CodeNotHolder         = "not-holder"
	CodeDigestMismatch    = "digest-mismatch"
	CodeFreezePending     = "freeze-pending"
	CodePredecessorOpen   = "predecessor-open"
	CodeRegistryBehind    = "registry-behind"
	CodeDecisionMissing   = "decision-missing"
	CodeRequestConflict   = "request-conflict"
	CodeEpochExhausted    = "epoch-exhausted"
	CodeAnchorBudget      = "anchor-budget"
	CodeBusy              = "busy"
	CodeRateLimited       = "rate-limited"
	CodeLaunchLogBehind   = "launch-log-behind"
	CodeLaunchLogAhead    = "launch-log-ahead"
	CodeLaunchLogFork     = "launch-log-fork"
	CodeLaunchHeadMissing = "launch-head-missing"
	CodeLaunchLogMissing  = "launch-log-missing"
)

// Ledger names the home's ledger, as pinned by the daemon and as the home
// announces it.
type Ledger struct {
	Authority   string `json:"authority"`
	Store       string `json:"store"`
	Incarnation string `json:"incarnation"`
	LedgerID    string `json:"ledger_id"`
}

// Hello opens a gate connection.
type Hello struct {
	ProtoMin    frame.Counter `json:"proto_min"`
	ProtoMax    frame.Counter `json:"proto_max"`
	Authority   string        `json:"authority"`
	Incarnation string        `json:"incarnation"`
	Store       string        `json:"store"`
	KeyID       string        `json:"key_id"`
	ClientNonce string        `json:"client_nonce"`
}

// HelloHomeBody is hello-home without its signature, the part T covers.
type HelloHomeBody struct {
	Proto       frame.Counter `json:"proto"`
	Ledger      Ledger        `json:"ledger"`
	LogID       string        `json:"log_id"`
	HomeKeyID   string        `json:"home_key_id"`
	ServerNonce string        `json:"server_nonce"`
}

// HelloHome is the home's answer to hello.
type HelloHome struct {
	HelloHomeBody
	HomeSig string `json:"home_sig"`
}

// HelloProof is the daemon's proof of its key.
type HelloProof struct {
	ClientSig string `json:"client_sig"`
}

// WitnessView is what the home reports of its witness: the state, the
// witness's own signed receipt (as text, opaque here), when the challenge was
// sent on the CLOCK_BOOTTIME clock, the host's boot id and whether the read
// was bound to the caller's nonce.
type WitnessView struct {
	State          string        `json:"state"`
	FreshReceipt   string        `json:"fresh_receipt"`
	SentBoottimeNS frame.Counter `json:"sent_boottime_ns"`
	BootID         string        `json:"boot_id"`
	NonceBound     bool          `json:"nonce_bound"`
}

// ReadyBody is ready without its signature: which witness session the home
// holds and the witness read made after the proof verified.
type ReadyBody struct {
	SessionKeyID string        `json:"session_key_id"`
	Fence        frame.Counter `json:"fence"`
	Witness      WitnessView   `json:"witness"`
}

// Ready ends the handshake.
type Ready struct {
	ReadyBody
	HomeSig string `json:"home_sig"`
}

// RefusedBody is a refusal without its signature.
type RefusedBody struct {
	Seq          frame.Counter `json:"seq"`
	Code         string        `json:"code"`
	Detail       string        `json:"detail"`
	Retry        bool          `json:"retry"`
	RetryAfterMS frame.Counter `json:"retry_after_ms"`
}

// Refused is a refusal. Before ready it is unsigned (empty HomeSig), and only
// the proto-version refusal is sent then; afterwards it is signed like a
// reply.
type Refused struct {
	RefusedBody
	HomeSig string `json:"home_sig"`
}

// Raw is a structured member that this package carries as canonical JSON and
// does not interpret: a key, a head, a holder, a unit, a signed record. The
// owner of the member decodes it with frame.Unmarshal.
type Raw = json.RawMessage

// SnapshotRequest asks for the rows of the given keys ("all", or an array of
// keys) and the daemon's witness view. With a nonce the home reads the
// witness again with the challenge of [Session.Challenge], budget permitting.
type SnapshotRequest struct {
	Seq   frame.Counter `json:"seq"`
	Keys  Raw           `json:"keys"`
	Nonce string        `json:"nonce,omitempty"`
}

// LedgerHead is the ledger's sequence and digest.
type LedgerHead struct {
	Sequence frame.Counter `json:"sequence"`
	Digest   string        `json:"digest"`
}

// LaunchHead is the launch log's sequence and chain hash.
type LaunchHead struct {
	Sequence  frame.Counter `json:"sequence"`
	ChainHash string        `json:"chain_hash"`
}

// SnapshotRow is one ledger row with its signed public bytes.
type SnapshotRow struct {
	Head         Raw    `json:"head"`
	Holder       Raw    `json:"holder"`
	PublicDigest string `json:"public_digest"`
	Envelope     string `json:"envelope"`
}

// Activation says whether the home has a managed activation record.
type Activation struct {
	Present bool   `json:"present"`
	Digest  string `json:"digest"`
}

// SnapshotBody is the reply to a snapshot without its signature and seq.
type SnapshotBody struct {
	Ledger       LedgerHead     `json:"ledger"`
	Rows         []SnapshotRow  `json:"rows"`
	LaunchLog    LaunchHead     `json:"launch_log"`
	LatestLaunch map[string]Raw `json:"latest_launch"`
	Witness      WitnessView    `json:"witness"`
	Activation   Activation     `json:"activation"`
}

// SnapshotReplyBody is the signed part of a snapshot reply.
type SnapshotReplyBody struct {
	Seq frame.Counter `json:"seq"`
	SnapshotBody
}

// SnapshotReply answers a snapshot request.
type SnapshotReply struct {
	SnapshotReplyBody
	HomeSig string `json:"home_sig"`
}

// BindLaunchBody is the part of a bind-launch request that request_digest
// covers (everything but seq).
type BindLaunchBody struct {
	RequestID         string        `json:"request_id"`
	Key               Raw           `json:"key"`
	Head              Raw           `json:"head"`
	PublicDigest      string        `json:"public_digest"`
	Role              string        `json:"role"`
	Parent            Raw           `json:"parent,omitempty"`
	Decision          Raw           `json:"decision"`
	Unit              Raw           `json:"unit"`
	ProfileDigest     string        `json:"profile_digest"`
	BootID            string        `json:"boot_id"`
	Supersedes        Raw           `json:"supersedes"`
	RegistryLaunchSeq frame.Counter `json:"registry_launch_seq"`
}

// BindLaunchRequest asks the home to sign a launch binding.
type BindLaunchRequest struct {
	Seq frame.Counter `json:"seq"`
	BindLaunchBody
}

// LookupLaunchRequest reads launch records, either one by request id or a
// page from a sequence: exactly one of RequestID, or Since with Limit (1 to
// 64).
type LookupLaunchRequest struct {
	Seq       frame.Counter  `json:"seq"`
	RequestID string         `json:"request_id,omitempty"`
	Since     *frame.Counter `json:"since,omitempty"`
	Limit     *frame.Counter `json:"limit,omitempty"`
}

// MaxLookupLimit is the largest page of lookup-launch.
const MaxLookupLimit = 64

// BindLaunchReply is the signed answer to bind-launch: the signed LaunchBound
// line.
type BindLaunchReplyBody struct {
	Seq    frame.Counter `json:"seq"`
	Record Raw           `json:"record"`
}

// BindLaunchReply answers bind-launch.
type BindLaunchReply struct {
	BindLaunchReplyBody
	HomeSig string `json:"home_sig"`
}

// LookupLaunchBody is the reply to lookup-launch without seq and signature.
type LookupLaunchBody struct {
	Records []Raw      `json:"records"`
	Head    LaunchHead `json:"head"`
}

// LookupLaunchReplyBody is the signed part of a lookup-launch reply.
type LookupLaunchReplyBody struct {
	Seq frame.Counter `json:"seq"`
	LookupLaunchBody
}

// LookupLaunchReply answers lookup-launch.
type LookupLaunchReply struct {
	LookupLaunchReplyBody
	HomeSig string `json:"home_sig"`
}

// WatchRequest opens the push stream of changes.
type WatchRequest struct {
	Seq         frame.Counter `json:"seq"`
	AfterLedger frame.Counter `json:"after_ledger"`
	AfterLaunch frame.Counter `json:"after_launch"`
}

// Change says the ledger or the launch log moved, to these sequences.
type Change struct {
	Ledger frame.Counter `json:"ledger"`
	Launch frame.Counter `json:"launch"`
}

// ChangedBody is a push without its signature; its Seq is the watch's.
type ChangedBody struct {
	Seq frame.Counter `json:"seq"`
	Change
}

// Changed is the push of a change.
type Changed struct {
	ChangedBody
	HomeSig string `json:"home_sig"`
}

// KeepaliveBody is a keepalive without its signature; its Seq is the watch's.
type KeepaliveBody struct {
	Seq frame.Counter `json:"seq"`
}

// Keepalive is pushed every 15 s while a watch is open.
type Keepalive struct {
	KeepaliveBody
	HomeSig string `json:"home_sig"`
}

// Ping and Pong are the liveness probe. A pong is not signed.
type Ping struct {
	Seq frame.Counter `json:"seq"`
}

// Pong answers a ping.
type Pong struct {
	Seq frame.Counter `json:"seq"`
}

// RequestDigest is the hex SHA-256 of the canonical bind-launch body without
// seq (J-H1), the value that makes two requests with one request_id comparable.
func RequestDigest(b BindLaunchBody) (string, error) {
	raw, err := frame.Marshal(b, frame.MaxFrame)
	if err != nil {
		return "", err
	}
	return sha256Hex(raw), nil
}

var (
	hexNonce = regexp.MustCompile(`^[0-9a-f]{64}$`)
	token    = regexp.MustCompile(`^[\x21-\x7e]{1,128}$`)
)

func validNonce(s string) bool { return hexNonce.MatchString(s) }
func validToken(s string) bool { return token.MatchString(s) }

func (h Hello) check() error {
	switch {
	case h.ProtoMin == 0 || h.ProtoMin > h.ProtoMax:
		return fmt.Errorf("protocol range %d..%d", h.ProtoMin, h.ProtoMax)
	case !validToken(h.Authority) || !validToken(h.Incarnation) || !validToken(h.Store) || !validToken(h.KeyID):
		return fmt.Errorf("an identity member is not a token")
	case !validNonce(h.ClientNonce):
		return fmt.Errorf("client_nonce is not 32 bytes of lowercase hex")
	}
	return nil
}

func (b HelloHomeBody) check() error {
	switch {
	case !validToken(b.Ledger.Authority) || !validToken(b.Ledger.Store) || !validToken(b.Ledger.Incarnation) ||
		!validToken(b.Ledger.LedgerID) || !validToken(b.LogID) || !validToken(b.HomeKeyID):
		return fmt.Errorf("a ledger member is not a token")
	case !validNonce(b.ServerNonce):
		return fmt.Errorf("server_nonce is not 32 bytes of lowercase hex")
	}
	return nil
}
