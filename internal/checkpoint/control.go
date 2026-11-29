package checkpoint

import (
	"crypto/ed25519"
	"encoding/hex"
	"math"
)

// The owner's reclaim controls, policy-set and reclaim-ack, are kept out of the
// slot's State. A running home proves its place with State.Revision and
// State.LastReceiptDigest and treats any difference as a lost fence, so a
// control operation that moved either would stop the home's next advance. The
// controls have their own revision and their own receipt chain instead: the
// owner's compare-and-swap is on the ControlPosition it read, and a control
// receipt is a different record (not an acknowledgement of a State change), so
// no reader of State, a home or an older home, ever meets it.
//
// A reclaim does not move the control position either, so the position alone
// cannot tell an acknowledgement which reclaims it covers. A reclaim-ack therefore also carries the reclaim count
// and the last reclaim digest the owner read, the witness refuses it when
// either changed, and both are signed into the control receipt.

type controlPositionRecord struct {
	Slot              Slot   `json:"slot"`
	Revision          uint64 `json:"control_revision,string"`
	LastReceiptDigest string `json:"last_receipt_digest"`
}

func positionRecord(p ControlPosition) controlPositionRecord {
	return controlPositionRecord{p.Slot, p.Revision, p.LastReceiptDigest}
}
func (r controlPositionRecord) position() ControlPosition {
	return ControlPosition{r.Slot, r.Revision, r.LastReceiptDigest}
}

type seenRecord struct {
	Count  uint64 `json:"reclaims_since_ack,string"`
	Digest string `json:"last_reclaim_receipt_digest"`
}

func (r seenRecord) seen() ReclaimsSeen { return ReclaimsSeen{r.Count, r.Digest} }

type controlRecord struct {
	recordHeader
	ID          string                `json:"id"`
	Expected    controlPositionRecord `json:"expected"`
	AutoReclaim *bool                 `json:"auto_reclaim,omitempty"`
	Seen        *seenRecord           `json:"seen,omitempty"`
}

// controlBody is the saved intent of an owner control operation. Only a
// policy-set carries a policy value and only a reclaim-ack carries the
// reclaims the owner saw.
func controlBody(op, witnessKeyID string, m ControlMutation, auto *bool, seen *ReclaimsSeen) ([]byte, error) {
	if !textOK(witnessKeyID) || m.ID == (ID{}) || !m.Expected.valid() || (op == "policy-set") != (auto != nil) ||
		(op == "reclaim-ack") != (seen != nil) || seen != nil && !seen.valid() {
		return nil, &Reason{Kind: InvalidRequest}
	}
	r := controlRecord{recordHeader: recordHeader{1, op, m.Expected.Slot.Witness, witnessKeyID}, ID: idString(m.ID), Expected: positionRecord(m.Expected)}
	if auto != nil {
		v := *auto
		r.AutoReclaim = &v
	}
	if seen != nil {
		r.Seen = &seenRecord{seen.Count, seen.Digest}
	}
	return encode(r)
}

func parseControl(op, witnessKeyID string, body []byte) (Intent, error) {
	var r controlRecord
	if decode(body, &r) != nil || !digestOK(r.ID) {
		return nil, &Reason{Kind: InvalidRequest}
	}
	m := ControlMutation{Expected: r.Expected.position()}
	if _, err := hex.Decode(m.ID[:], []byte(r.ID)); err != nil {
		return nil, &Reason{Kind: InvalidRequest}
	}
	var q Intent
	if op == "policy-set" {
		if r.AutoReclaim == nil {
			return nil, &Reason{Kind: InvalidRequest}
		}
		if r.Seen != nil {
			return nil, &Reason{Kind: InvalidRequest}
		}
		q = PolicySet{m, *r.AutoReclaim}
	} else {
		if r.AutoReclaim != nil || r.Seen == nil {
			return nil, &Reason{Kind: InvalidRequest}
		}
		q = ReclaimAck{m, r.Seen.seen()}
	}
	return exactIntent(q, witnessKeyID, body)
}

// ControlOf returns the control mutation of a PolicySet or ReclaimAck.
func ControlOf(q Intent) (ControlMutation, bool) {
	switch v := q.(type) {
	case PolicySet:
		return v.ControlMutation, true
	case ReclaimAck:
		return v.ControlMutation, true
	}
	return ControlMutation{}, false
}

type controlAckRecord struct {
	recordHeader
	ID                string `json:"id"`
	RequestDigest     string `json:"request_digest"`
	Slot              Slot   `json:"slot"`
	Epoch             uint64 `json:"epoch,string"`
	JournalSequence   uint64 `json:"journal_sequence,string"`
	Revision          uint64 `json:"control_revision,string"`
	PredecessorDigest string `json:"predecessor_digest"`
	AutoReclaim       bool   `json:"auto_reclaim"`
	Hold              bool   `json:"hold"`
	SinceAck          uint64 `json:"reclaims_since_ack,string"`
	// Covered is what a reclaim-ack covered: the reclaims the owner saw.
	Covered *seenRecord `json:"covered,omitempty"`
}

func (r controlAckRecord) valid() bool {
	return r.Schema == 1 && (r.Operation == "policy-set" && r.Covered == nil || r.Operation == "reclaim-ack" && r.Covered != nil && r.Covered.seen().valid()) &&
		digestOK(r.ID) && digestOK(r.RequestDigest) &&
		r.Slot.valid() && r.Audience == r.Slot.Authority && r.Epoch != 0 && r.JournalSequence != 0 && r.Revision != 0 &&
		(r.Revision == 1 && r.PredecessorDigest == "" || r.Revision > 1 && digestOK(r.PredecessorDigest))
}

// ControlAckInput gathers what a witness backend signs as the receipt of a
// control operation. Revision is the control revision after the operation and
// PredecessorDigest the digest of the control receipt it follows ("" for the
// first). AutoReclaim, Hold and SinceAck are the policy and the hold counters
// the operation left. Covered is set for a reclaim-ack, and only then: the
// reclaims it was made against.
type ControlAckInput struct {
	Operation, KeyID  string
	ID                ID
	RequestDigest     string
	Slot              Slot
	Epoch             uint64
	JournalSequence   uint64
	Revision          uint64
	PredecessorDigest string
	AutoReclaim, Hold bool
	SinceAck          uint64
	Covered           *ReclaimsSeen
}

// EncodeControlAck is the canonical body a witness signs for a control operation.
func EncodeControlAck(in ControlAckInput) ([]byte, error) {
	r := controlAckRecord{recordHeader: recordHeader{1, in.Operation, in.Slot.Authority, in.KeyID}, ID: idString(in.ID), RequestDigest: in.RequestDigest,
		Slot: in.Slot, Epoch: in.Epoch, JournalSequence: in.JournalSequence, Revision: in.Revision, PredecessorDigest: in.PredecessorDigest,
		AutoReclaim: in.AutoReclaim, Hold: in.Hold, SinceAck: in.SinceAck}
	if in.Covered != nil {
		r.Covered = &seenRecord{in.Covered.Count, in.Covered.Digest}
	}
	if !r.valid() || !textOK(in.KeyID) || in.ID == (ID{}) {
		return nil, &Reason{Kind: InvalidRequest}
	}
	return encode(r)
}

// ControlAcknowledgement is a verified control receipt. Position is where the
// controls stand after the operation: its LastReceiptDigest is the digest of
// the receipt itself, and PredecessorDigest the one it followed. Covered is the
// reclaims a reclaim-ack covered (zero for a policy-set).
type ControlAcknowledgement struct {
	Operation                        string
	ID                               ID
	RequestDigest, PredecessorDigest string
	Position                         ControlPosition
	Epoch, JournalSequence           uint64
	AutoReclaim, Hold                bool
	SinceAck                         uint64
	Covered                          ReclaimsSeen
}

// VerifyControlReceipt authenticates the receipt of a policy-set or reclaim-ack
// under the pinned witness key.
func VerifyControlReceipt(pin ed25519.PublicKey, r Receipt) (ControlAcknowledgement, error) {
	keyID, err := KeyID(pin)
	if err != nil {
		return ControlAcknowledgement{}, err
	}
	return verifyControlReceipt(pin, keyID, r)
}
func verifyControlReceipt(pin ed25519.PublicKey, keyID string, r Receipt) (ControlAcknowledgement, error) {
	var a controlAckRecord
	if decode(r.Body, &a) != nil || !witnessProfile.verify(pin, r.Body, r.Signature) || a.KeyID != keyID || !a.valid() {
		return ControlAcknowledgement{}, &Reason{Kind: InvalidRequest}
	}
	var id ID
	if _, err := hex.Decode(id[:], []byte(a.ID)); err != nil || id == (ID{}) {
		return ControlAcknowledgement{}, &Reason{Kind: InvalidRequest}
	}
	var covered ReclaimsSeen
	if a.Covered != nil {
		covered = a.Covered.seen()
	}
	return ControlAcknowledgement{a.Operation, id, a.RequestDigest, a.PredecessorDigest,
		ControlPosition{a.Slot, a.Revision, ReceiptDigest(r)}, a.Epoch, a.JournalSequence, a.AutoReclaim, a.Hold, a.SinceAck, covered}, nil
}

// matchControl is MatchReceipt for the owner's control operations: the pinned
// witness, the epoch, the exact saved request and the position it led to.
func matchControl(pin ed25519.PublicKey, wid string, epoch uint64, op string, body []byte, r Receipt) error {
	a, err := verifyControlReceipt(pin, wid, r)
	if err != nil || a.Operation != op || a.RequestDigest != RequestDigest(body) || a.Epoch != epoch {
		return ErrUnknownOutcome
	}
	intent, err := ParseIntent(op, wid, body)
	if err != nil {
		return ErrUnknownOutcome
	}
	m, ok := ControlOf(intent)
	if !ok || m.Expected.Revision == math.MaxUint64 || a.ID != m.ID || a.Position.Slot != m.Expected.Slot ||
		a.Position.Revision != m.Expected.Revision+1 || a.PredecessorDigest != m.Expected.LastReceiptDigest {
		return ErrUnknownOutcome
	}
	switch q := intent.(type) {
	case PolicySet:
		if a.AutoReclaim != q.AutoReclaim {
			return ErrUnknownOutcome
		}
	case ReclaimAck:
		if a.Hold || a.SinceAck != 0 || a.Covered != q.Seen {
			return ErrUnknownOutcome
		}
	}
	return nil
}

// Position is where the owner's controls stand on slot.
func (c *Control) Position(slot Slot) ControlPosition {
	return ControlPosition{slot, c.Rev, c.Digest}
}

// CheckControl applies the compare-and-swap of a control operation: the owner
// must have read the position the controls stand at now.
func (c *Control) CheckControl(p ControlPosition) error {
	if p != c.Position(p.Slot) {
		return &Reason{Kind: PredecessorMismatch}
	}
	if c.Rev == math.MaxUint64 {
		return &Reason{Kind: CounterExhausted}
	}
	return nil
}

// Reclaimed is what a reclaim-ack made now would have to name: the reclaim count
// since the last acknowledgement and the digest of the latest reclaim or claim
// after a yield, as a slot status reports them.
func (c *Control) Reclaimed() ReclaimsSeen { return ReclaimsSeen{c.SinceAck, c.LastDigest} }

// CheckAck refuses a reclaim-ack made against reclaims other than the ones on
// the slot now. A reclaim leaves the control position as it is, so this is the
// check that stops an acknowledgement from lifting the hold for a reclaim the
// owner never saw. The caller checks the control position first.
func (c *Control) CheckAck(q ReclaimAck) error {
	if q.Seen != c.Reclaimed() {
		return &Reason{Kind: ReclaimsChanged}
	}
	return nil
}

// Outcome is what a control operation would leave: the policy, the hold and the
// reclaim count since the acknowledgement. The backend signs it into the receipt.
func (c *Control) Outcome(q Intent) (auto, hold bool, sinceAck uint64) {
	auto, hold, sinceAck = c.AutoReclaim, c.Hold, c.SinceAck
	switch v := q.(type) {
	case PolicySet:
		auto = v.AutoReclaim
	case ReclaimAck:
		hold, sinceAck = false, 0
	}
	return auto, hold, sinceAck
}

// AfterControl records a committed control operation and its receipt.
func (c *Control) AfterControl(q Intent, receiptDigest string) {
	switch v := q.(type) {
	case PolicySet:
		c.AutoReclaim = v.AutoReclaim
	case ReclaimAck:
		c.Acknowledge()
	}
	c.Rev++
	c.Digest = receiptDigest
}
