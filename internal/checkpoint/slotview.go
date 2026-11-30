package checkpoint

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"time"
)

// SessionClient is the home capability behind yield, reclaim and session-read.
// Every witness backend and the link client offer it beside Client; a home
// that only claims and advances never needs it.
type SessionClient interface {
	Client
	// Yield ends the current session. Only the process that holds the
	// session key can sign it.
	Yield(context.Context, Yield) (Receipt, error)
	// Reclaim takes a lapsed session over with the restarting process's key.
	Reclaim(context.Context, Reclaim) (Receipt, error)
	// SessionRead is a challenged read signed by the caller's session key. It
	// renews the lease when that key is the current session; with any other
	// key it renews nothing. It reports L and the slot's bookkeeping.
	SessionRead(context.Context, ReadRequest) (View, error)
}

// SessionReader is the witness-side read behind SessionRead. The transport
// must verify the home's and the session key's signatures over the request
// first, as it does for ReadHome.
type SessionReader interface {
	SessionReadHome(ctx context.Context, q ReadRequest, home, session ed25519.PublicKey) (View, error)
}

// SlotAdministration is the owner's control of a slot's reclaim policy, beside
// the capabilities of Administration. Both mutations are compare-and-swap on
// the control position of a challenged slot status read that the command itself
// makes; a reclaim-ack also names the reclaims that read showed. They keep their
// own revision and receipt chain and never change the slot's State, so a
// running home's next advance is not affected.
type SlotAdministration interface {
	Administration
	// SetPolicy turns automatic reclaim on or off for the slot. The witness
	// refuses to turn it on until its notice path is ready.
	SetPolicy(context.Context, PolicySet) (Receipt, error)
	// AckReclaim lifts the advance hold and restarts the reclaim cap, for the
	// reclaims it names. The witness refuses it with ReclaimsChanged when a
	// reclaim or a claim after a yield has landed since.
	AckReclaim(context.Context, ReclaimAck) (Receipt, error)
	// SlotStatus is a challenged, signed read of the slot's bookkeeping.
	SlotStatus(context.Context, ReadRequest) (View, error)
}

// Slot view operations.
const (
	OpSessionRead = "session-read"
	OpSlotStatus  = "slot-status"
)

type slotRequest struct {
	recordHeader
	Slot             Slot   `json:"slot"`
	Challenge        string `json:"challenge"`
	SessionPublicKey string `json:"session_public_key,omitempty"`
}

// SlotRequestBody is the canonical request of a slot view. A session-read names
// the session key whose possession the caller proves by signing it; a
// slot-status names none.
func SlotRequestBody(op string, q ReadRequest, witnessKeyID string, session ed25519.PublicKey) ([]byte, error) {
	if !q.Slot.valid() || q.Challenge == (ID{}) || !textOK(witnessKeyID) || (op != OpSessionRead && op != OpSlotStatus) {
		return nil, &Reason{Kind: InvalidRequest}
	}
	r := slotRequest{recordHeader: recordHeader{1, op, q.Slot.Witness, witnessKeyID}, Slot: q.Slot, Challenge: idString(q.Challenge)}
	if op == OpSessionRead {
		if _, err := KeyID(session); err != nil {
			return nil, err
		}
		r.SessionPublicKey = base64.RawURLEncoding.EncodeToString(session)
	} else if len(session) != 0 {
		return nil, &Reason{Kind: InvalidRequest}
	}
	return encode(r)
}

// ParseSlotRequest checks a slot view request for the expected operation and
// witness key and returns the read it asks for and the named session key.
func ParseSlotRequest(op string, body []byte, witnessKeyID string) (ReadRequest, ed25519.PublicKey, error) {
	var r slotRequest
	var q ReadRequest
	if decode(body, &r) != nil || !digestOK(r.Challenge) {
		return q, nil, &Reason{Kind: InvalidRequest}
	}
	q.Slot = r.Slot
	if _, err := hex.Decode(q.Challenge[:], []byte(r.Challenge)); err != nil {
		return q, nil, &Reason{Kind: InvalidRequest}
	}
	var session ed25519.PublicKey
	if r.SessionPublicKey != "" {
		raw, err := base64.RawURLEncoding.Strict().DecodeString(r.SessionPublicKey)
		if err != nil {
			return q, nil, &Reason{Kind: InvalidRequest}
		}
		session = raw
	}
	exact, err := SlotRequestBody(op, q, witnessKeyID, session)
	if err != nil || string(exact) != string(body) {
		return q, nil, &Reason{Kind: InvalidRequest}
	}
	return q, session, nil
}

// SlotInfo is the bookkeeping a slot view reports.
type SlotInfo struct {
	// Session is the key ID the caller proved; Renewed says the proof renewed the lease.
	Session string
	Renewed bool
	// Lease is L. Remaining is how much of it is left on the witness's clock.
	Lease, Remaining time.Duration
	AutoReclaim      bool
	NoticeReady      bool
	Hold, HoldNext   bool
	// ControlRevision and ControlDigest are the owner's control revision and the
	// digest of the latest control receipt ("" before the first). With the slot
	// they are the position a control operation compares and swaps.
	ControlRevision  uint64
	ControlDigest    string
	Reclaims         uint64 // all reclaims on the slot
	SinceAck, Cap    uint64
	LastClass        string
	BootID, PrevBoot string
	LastDigest       string // receipt of the latest reclaim or claim after a yield
	LaunchLogs       uint64
	LastLaunch       *LaunchHead
}

type slotViewRecord struct {
	recordHeader
	JournalSequence  uint64        `json:"journal_sequence,string,omitempty"`
	PreviousDigest   string        `json:"previous_digest,omitempty"`
	Challenge        string        `json:"challenge"`
	Guard            string        `json:"guard"`
	Current          stateRecord   `json:"current"`
	Session          string        `json:"session_key_id"`
	Renewed          bool          `json:"renewed"`
	LeaseSeconds     uint64        `json:"lease_seconds,string"`
	RemainingSeconds uint64        `json:"lease_remaining_seconds,string"`
	AutoReclaim      bool          `json:"auto_reclaim"`
	NoticeReady      bool          `json:"notice_ready"`
	Hold             bool          `json:"hold"`
	HoldNext         bool          `json:"hold_next_claim"`
	ControlRevision  uint64        `json:"control_revision,string"`
	ControlDigest    string        `json:"control_receipt_digest"`
	Reclaims         uint64        `json:"reclaims,string"`
	SinceAck         uint64        `json:"reclaims_since_ack,string"`
	Cap              uint64        `json:"reclaim_cap,string"`
	LastClass        string        `json:"last_class"`
	BootID           string        `json:"boot_id"`
	PreviousBootID   string        `json:"previous_boot_id"`
	LastDigest       string        `json:"last_reclaim_receipt_digest"`
	LaunchLogs       uint64        `json:"launch_logs,string"`
	LastLaunch       *launchRecord `json:"last_launch_head,omitempty"`
}

// SlotViewInput gathers what a witness backend signs into a slot view.
type SlotViewInput struct {
	Operation, KeyID string
	Challenge        ID
	Guard            string // "ready" or "inhibited"
	// JournalSequence and PreviousDigest are the durable directory position;
	// a memory witness leaves both empty.
	JournalSequence uint64
	PreviousDigest  string
	Current         State
	Session         string
	Renewed         bool
	Remaining       time.Duration
	NoticeReady     bool
	Control         *Control
}

func seconds(d time.Duration) uint64 { return uint64((d + time.Second - 1) / time.Second) }

// EncodeSlotView is the canonical body a witness signs for a slot view.
func EncodeSlotView(in SlotViewInput) ([]byte, error) {
	c := in.Control
	if in.Challenge == (ID{}) || !validState(in.Current) || (in.Operation != OpSessionRead && in.Operation != OpSlotStatus) || c == nil {
		return nil, &Reason{Kind: InvalidRequest}
	}
	r := slotViewRecord{
		recordHeader:    recordHeader{1, in.Operation, in.Current.Slot.Authority, in.KeyID},
		JournalSequence: in.JournalSequence, PreviousDigest: in.PreviousDigest,
		Challenge: idString(in.Challenge), Guard: in.Guard, Current: recordState(in.Current),
		Session: in.Session, Renewed: in.Renewed,
		LeaseSeconds: seconds(SessionLease), RemainingSeconds: seconds(in.Remaining),
		AutoReclaim: c.AutoReclaim, NoticeReady: in.NoticeReady, Hold: c.Hold, HoldNext: c.HoldNext,
		ControlRevision: c.Rev, ControlDigest: c.Digest,
		Reclaims: c.Reclaims, SinceAck: c.SinceAck, Cap: ReclaimCap,
		LastClass: c.LastClass, BootID: c.BootID, PreviousBootID: c.PrevBoot, LastDigest: c.LastDigest,
		LaunchLogs: uint64(len(c.Heads)),
	}
	if c.Last.LogID != "" {
		r.LastLaunch = c.Last.record()
	}
	return encode(r)
}

// VerifySlotView authenticates a slot view under the pinned witness key: the
// operation, the challenge, the state and the guard. An authenticated
// inhibited view returns its information with ErrUnavailable.
func VerifySlotView(pin ed25519.PublicKey, op string, q ReadRequest, v View) (SlotInfo, error) {
	keyID, err := KeyID(pin)
	if err != nil {
		return SlotInfo{}, err
	}
	bad := &Reason{Kind: InvalidRequest}
	var r slotViewRecord
	if len(v.Fresh.Body) > maxFrame || !witnessProfile.verify(pin, v.Fresh.Body, v.Fresh.Signature) || decode(v.Fresh.Body, &r) != nil ||
		r.Schema != 1 || r.Operation != op || r.KeyID != keyID || r.Audience != q.Slot.Authority ||
		q.Challenge == (ID{}) || r.Challenge != idString(q.Challenge) || q.Slot != v.Current.Slot || !validState(v.Current) ||
		r.Current != recordState(v.Current) || (r.Guard != "ready" && r.Guard != "inhibited") {
		return SlotInfo{}, bad
	}
	if r.JournalSequence != 0 || r.PreviousDigest != "" {
		if r.JournalSequence < v.Current.JournalSequence || !digestOK(r.PreviousDigest) {
			return SlotInfo{}, bad
		}
	}
	info := SlotInfo{
		Session: r.Session, Renewed: r.Renewed,
		Lease: time.Duration(r.LeaseSeconds) * time.Second, Remaining: time.Duration(r.RemainingSeconds) * time.Second,
		AutoReclaim: r.AutoReclaim, NoticeReady: r.NoticeReady, Hold: r.Hold, HoldNext: r.HoldNext,
		ControlRevision: r.ControlRevision, ControlDigest: r.ControlDigest,
		Reclaims: r.Reclaims, SinceAck: r.SinceAck, Cap: r.Cap,
		LastClass: r.LastClass, BootID: r.BootID, PrevBoot: r.PreviousBootID, LastDigest: r.LastDigest, LaunchLogs: r.LaunchLogs,
	}
	if r.LastLaunch != nil {
		h := r.LastLaunch.head()
		info.LastLaunch = &h
	}
	if !(ControlPosition{q.Slot, info.ControlRevision, info.ControlDigest}).valid() {
		return SlotInfo{}, bad
	}
	if r.Guard == "inhibited" {
		return info, ErrUnavailable
	}
	return info, nil
}

// Seen is the reclaims the view reports: what a reclaim-ack names as the
// reclaims the owner saw.
func (i SlotInfo) Seen() ReclaimsSeen { return ReclaimsSeen{i.SinceAck, i.LastDigest} }

// Position is the control position the view reports for slot: what a control
// operation names as its expectation.
func (i SlotInfo) Position(slot Slot) ControlPosition {
	return ControlPosition{slot, i.ControlRevision, i.ControlDigest}
}
