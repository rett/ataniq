package clientapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// The attach operations of version 2. A desk opens a dedicated stream per
// attach attempt, asks for a ticket with [OpAttachIssue] and redeems it with
// [OpAttachOpen] on that same stream. The ticket is the issuer's private
// record ([Ticket]); the peer is only told an opaque token, the redemption ID
// and the expiry.
const (
	// OpAttachIssue reserves the attach slot of one launch for the caller's
	// device and returns a ticket token. The request's target is the
	// capability target of the lead; "launch" is its full launch ID.
	OpAttachIssue = "attach.issue"
	// OpAttachOpen redeems a ticket on the stream that issued it.
	OpAttachOpen = "attach.open"
)

// AttachVersion is the payload version of both operations: the "v" member.
const AttachVersion = 1

// The modes a ticket can name.
const (
	// ModeViewer is a read-only screen. It is the only mode that is issued.
	ModeViewer = "viewer"
	// ModeWriter is known so that it is refused by name: no ticket is issued
	// for it in this build, and a writer needs its own authorization that this
	// package does not define.
	ModeWriter = "writer"
)

// DefaultTicketTTL is how long an unredeemed ticket holds its slot: 30 s.
const DefaultTicketTTL = 30 * time.Second

// CodeAttachBusy answers [OpAttachIssue] when another reservation holds the
// launch's slot. It is an extension code: the connection stays open.
const CodeAttachBusy ErrorCode = "attach-busy"

const msgAttachBusy = "the launch's attach slot is reserved"

// ConnHash is the issuer's hash of one desk connection's [ConnID]. It is what
// a ticket binds, and what the daemon asserts to the holder in place of the
// ID, which never leaves the connection's own process state.
type ConnHash [32]byte

// connHashDomain separates this hash from any other use of a ConnID.
const connHashDomain = "ataniq-desk-conn/1\x00"

// Hash returns the connection hash of id: SHA-256 over a fixed domain string
// and the ID.
func (id ConnID) Hash() ConnHash {
	h := sha256.New()
	h.Write([]byte(connHashDomain))
	h.Write(id[:])
	var out ConnHash
	h.Sum(out[:0])
	return out
}

// String returns the first 4 bytes in hex, so that a log line never carries
// the whole hash.
func (c ConnHash) String() string { return hex.EncodeToString(c[:4]) }

// AttachChannel is what the desk link verified about the connection that a
// call came on. It is supplied by the caller's [AttachBackend], never by the
// request.
type AttachChannel struct {
	// Device and Session identify the enrolled device and its login session:
	// 1 to 128 printable ASCII characters.
	Device, Session string
	// EnrollmentRev and PolicyRev are the revisions of the device's
	// enrollment and of the principal's scoped policy. Both are at least 1.
	EnrollmentRev, PolicyRev uint64
	// Owner tells that the principal is the owner. A principal of a lower
	// scope can neither reserve a slot nor redeem a ticket.
	Owner bool
}

func (c AttachChannel) valid() bool {
	return validBoundedID(c.Device, 128) && validBoundedID(c.Session, 128) &&
		c.EnrollmentRev > 0 && c.PolicyRev > 0
}

// AttachBackend is the caller's side of the attach operations: the facts that
// only the desk link and the directory know.
type AttachBackend interface {
	// Channel returns the verified channel of principal p on the connection in
	// ctx. It is called at issue and again at redemption, so a changed device,
	// session or revision is seen. An error, or an invalid channel, refuses.
	Channel(ctx context.Context, p Principal) (AttachChannel, error)
	// Authorize tells whether the channel may attach to launch of target in
	// mode now: the launch is the target's current one, and the policy
	// allows it. A non-nil error refuses; its text is never sent.
	Authorize(ctx context.Context, ch AttachChannel, target, launch, mode string) error
}

// Ticket is the issuer's record of one reservation. It is private state of
// the issuer and the holder: the token is never kept, only its hash, and
// nothing of it goes on the wire except [AttachIssueResult].
type Ticket struct {
	// Redemption is the opaque ID the peer redeems by: 32 lower-case hex
	// digits.
	Redemption string
	// Principal, Device, Session, EnrollmentRev and PolicyRev are the caller
	// and its channel at issue.
	Principal                Principal
	Device, Session          string
	EnrollmentRev, PolicyRev uint64
	// Target is the capability target and Launch the full launch ID.
	Target, Launch string
	// Mode is the viewer mode.
	Mode string
	// Conn is the hash of the desk connection that issued the ticket. The
	// holder compares it with the hash the daemon asserts for the connection
	// that redeems.
	Conn ConnHash
	// ExpiresAt is when an unredeemed ticket ends.
	ExpiresAt time.Time
	// TokenHash is SHA-256 of the token.
	TokenHash [32]byte
}

// ticketDomain separates the digest of a ticket.
const ticketDomain = "ataniq-attach-ticket/1"

// Digest returns a length-framed SHA-256 over every field of t, so that the
// holder can compare a ticket it holds with the one the issuer redeemed.
func (t Ticket) Digest() [32]byte {
	h := sha256.New()
	frame := func(b []byte) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(b)))
		h.Write(n[:])
		h.Write(b)
	}
	num := func(v uint64) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], v)
		frame(n[:])
	}
	frame([]byte(ticketDomain))
	frame([]byte(t.Redemption))
	frame([]byte(t.Principal.Issuer))
	frame([]byte(t.Principal.ClientID))
	frame([]byte(t.Device))
	frame([]byte(t.Session))
	num(t.EnrollmentRev)
	num(t.PolicyRev)
	frame([]byte(t.Target))
	frame([]byte(t.Launch))
	frame([]byte(t.Mode))
	frame(t.Conn[:])
	num(uint64(t.ExpiresAt.UnixNano()))
	frame(t.TokenHash[:])
	var out [32]byte
	h.Sum(out[:0])
	return out
}

// AttachIssueParams are the params of [OpAttachIssue].
type AttachIssueParams struct {
	V      int    `json:"v"`
	Launch string `json:"launch"`
	Mode   string `json:"mode"`
}

// AttachOpenParams are the params of [OpAttachOpen].
type AttachOpenParams struct {
	V          int    `json:"v"`
	Redemption string `json:"redemption"`
	Token      string `json:"token"`
	Launch     string `json:"launch"`
	Mode       string `json:"mode"`
}

// AttachIssueResult is the result of [OpAttachIssue].
type AttachIssueResult struct {
	V          int       `json:"v"`
	Redemption string    `json:"redemption"`
	Token      string    `json:"token"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// AttachOpenResult is the acknowledgement of [OpAttachOpen]: the redemption
// started, for this launch and mode.
type AttachOpenResult struct {
	V          int    `json:"v"`
	Redemption string `json:"redemption"`
	Launch     string `json:"launch"`
	Mode       string `json:"mode"`
}

const (
	maxLaunchLen  = 256
	tokenLen      = 43 // 32 bytes, unpadded base64url
	redemptionLen = 32
)

// validLaunchID reports whether s is a launch ID: 1 to maxLaunchLen bytes, each
// printable ASCII from 0x21 to 0x7e, so no space. It is the grammar of
// deskcontrol's launch and target IDs, which every desk call checks.
func validLaunchID(s string) bool {
	if s == "" || len(s) > maxLaunchLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// validBoundedID reports whether s is 1 to max printable ASCII characters.
func validBoundedID(s string, max int) bool {
	return len(s) <= max && validRequestIDChars(s)
}

// strictObject splits raw, a JSON object, into its members. It fails unless
// the member names are exactly names, each once, matched case-sensitively;
// null is not a value.
func strictObject(raw json.RawMessage, names ...string) (map[string]json.RawMessage, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' || repeatsKey(raw) {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) != len(names) {
		return nil, false
	}
	for _, n := range names {
		v, ok := fields[n]
		if !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return nil, false
		}
	}
	return fields, true
}

func strictString(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

func strictVersion(raw json.RawMessage) bool {
	return string(bytes.TrimSpace(raw)) == "1"
}

func validMode(m string) bool { return m == ModeViewer || m == ModeWriter }

func attachInvalid() *ErrorBody {
	return &ErrorBody{Code: CodeInvalidRequest, Message: msgInvalidRequest}
}

func attachForbidden() *ErrorBody {
	return &ErrorBody{Code: CodeForbidden, Message: msgForbidden}
}

// DecodeAttachIssue reads the params of [OpAttachIssue] strictly: a JSON
// object with exactly the members v, launch and mode, each once, spelled
// exactly; v is 1; the launch is a full launch ID of at most 256 printable
// ASCII characters; the mode is a known one.
func DecodeAttachIssue(raw json.RawMessage) (AttachIssueParams, error) {
	var p AttachIssueParams
	f, ok := strictObject(raw, "v", "launch", "mode")
	if !ok || !strictVersion(f["v"]) {
		return p, errAttachParams
	}
	p.V = AttachVersion
	if p.Launch, ok = strictString(f["launch"]); !ok || !validLaunchID(p.Launch) {
		return AttachIssueParams{}, errAttachParams
	}
	if p.Mode, ok = strictString(f["mode"]); !ok || !validMode(p.Mode) {
		return AttachIssueParams{}, errAttachParams
	}
	return p, nil
}

// DecodeAttachOpen reads the params of [OpAttachOpen] strictly, as
// [DecodeAttachIssue], with the members v, redemption, token, launch and mode.
// The redemption is 32 lower-case hex digits and the token 43 base64url
// characters.
func DecodeAttachOpen(raw json.RawMessage) (AttachOpenParams, error) {
	var p AttachOpenParams
	f, ok := strictObject(raw, "v", "redemption", "token", "launch", "mode")
	if !ok || !strictVersion(f["v"]) {
		return p, errAttachParams
	}
	p.V = AttachVersion
	if p.Redemption, ok = strictString(f["redemption"]); !ok || !validRedemption(p.Redemption) {
		return AttachOpenParams{}, errAttachParams
	}
	if p.Token, ok = strictString(f["token"]); !ok || !validToken(p.Token) {
		return AttachOpenParams{}, errAttachParams
	}
	if p.Launch, ok = strictString(f["launch"]); !ok || !validLaunchID(p.Launch) {
		return AttachOpenParams{}, errAttachParams
	}
	if p.Mode, ok = strictString(f["mode"]); !ok || !validMode(p.Mode) {
		return AttachOpenParams{}, errAttachParams
	}
	return p, nil
}

var errAttachParams = errors.New("clientapi: attach params are not valid")

func validRedemption(s string) bool {
	if len(s) != redemptionLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func validToken(s string) bool {
	if len(s) != tokenLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// String keeps a ticket's token hash and connection hash out of a log line
// made with %v.
func (t Ticket) String() string {
	return fmt.Sprintf("ticket %s for %s on conn %s", t.Redemption, t.Launch, t.Conn)
}
