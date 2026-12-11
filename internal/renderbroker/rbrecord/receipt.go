package rbrecord

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbsig"
)

// Signer holds the broker key. Sign signs the canonical §2.3 record bytes.
type Signer interface {
	KeyID() string
	Sign([]byte) (rbsig.EdSignature, error)
}

// NewReceipt returns a canonical signed §4.7 receipt. The broker supplies
// the version. Format and signature are constructed here.
func NewReceipt(signer Signer, brokerVersion string, r Receipt) ([]byte, error) {
	if signer == nil {
		return nil, rbsig.ErrKey
	}
	keyID := signer.KeyID()
	r.Format = "render-receipt/1"
	r.BrokerVersion = brokerVersion
	r.Signature = rbsig.EdSignature{}
	if (r.Sequence == 1) != (r.PreviousSHA256 == nil) {
		return nil, fmt.Errorf("receipt sequence and previous_sha256 disagree")
	}
	if err := r.checkInvariants(); err != nil {
		return nil, err
	}
	return signRecord(signer, keyID, r)
}

// VerifySignature checks a decoded receipt's invariants and authenticates
// its canonical record bytes under the broker instance's public key.
func (r *Receipt) VerifySignature(key ed25519.PublicKey, raw []byte) error {
	if err := r.checkInvariants(); err != nil {
		return err
	}
	message, err := rbjson.RecordBytes(raw)
	if err != nil {
		return err
	}
	return rbsig.VerifyEd25519(key, message, r.Signature)
}

func (r *Receipt) checkInvariants() error {
	for _, rule := range receiptInvariants {
		if rule.applies(r) && !rule.valid(r) {
			return fmt.Errorf("receipt invariant: %s", rule.row)
		}
	}
	return nil
}

// NewRegistration returns a canonical signed §4.3 acknowledgement. Its
// broker_key_id and signature identify the same instance.
func NewRegistration(signer Signer, r Registration) ([]byte, error) {
	if signer == nil {
		return nil, rbsig.ErrKey
	}
	r.Format = "render-registration/1"
	r.BrokerKeyID = signer.KeyID()
	r.Signature = rbsig.EdSignature{}
	return signRecord(signer, r.BrokerKeyID, r)
}

func signRecord(signer Signer, keyID string, record Record) ([]byte, error) {
	if !validKeyID(keyID) {
		return nil, rbsig.ErrKey
	}
	wire, err := Encode(record)
	if err != nil {
		return nil, err
	}
	message, err := rbjson.RecordBytes(wire)
	if err != nil {
		return nil, err
	}
	sig, err := signer.Sign(message)
	if err != nil {
		return nil, err
	}
	if sig.KeyID != keyID {
		return nil, rbsig.ErrKey
	}
	if sig.Alg != "ed25519" || !validBase64(sig.Value, base64.StdEncoding, ed25519.SignatureSize) {
		return nil, rbsig.ErrSignature
	}
	// Attach the signature to the snapshot that was signed. The caller's
	// nested pointers and slices may have changed while Sign was running.
	fields, err := rbjson.Parse(wire)
	if err != nil {
		return nil, err
	}
	fields["signature"] = sig
	wire, err = json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	return rbjson.Canonicalize(wire)
}

func attemptStatus(r *Receipt, status string) bool {
	return r.Kind == "attempt" && r.Status != nil && *r.Status == status
}

func hasCode(r *Receipt, code Code) bool { return r.Code != nil && *r.Code == code }

// One rule for each row of the §4.7 kind/status table. A predicate must be
// safe even when a required nested object is absent.
var receiptInvariants = [...]struct {
	row     string
	applies func(*Receipt) bool
	valid   func(*Receipt) bool
}{
	{"stop", func(r *Receipt) bool { return r.Kind == "stop" }, func(r *Receipt) bool {
		return r.AttemptID == nil && r.IntentID == nil && r.Request == nil && r.Packs == nil &&
			r.Model == nil && r.Status == nil && r.Units == nil && r.Provider == nil &&
			r.Cost == nil && r.Delivery == nil && r.OwnerRecordSHA256 == nil &&
			r.StopDetail != nil && r.Code != nil && r.EnvelopeState == "stopped" &&
			len(r.Outputs) == 0 && r.Usage.Source == "none"
	}},
	{"attempt", func(r *Receipt) bool { return r.Kind == "attempt" }, func(r *Receipt) bool {
		return r.AttemptID != nil && namedAttemptFields(r) && r.StopDetail == nil && r.OwnerRecordSHA256 == nil
	}},
	{"refused-or-unsupported", func(r *Receipt) bool {
		return attemptStatus(r, "refused") || attemptStatus(r, "unsupported")
	}, func(r *Receipt) bool {
		return r.Units != nil && r.Units.Reserved == 0 && r.Units.Settled == 0 && len(r.Outputs) == 0 &&
			r.Delivery == nil && r.Code != nil && (r.Provider != nil || r.Usage.Source == "none")
	}},
	{"uncertain", func(r *Receipt) bool { return attemptStatus(r, "uncertain") }, func(r *Receipt) bool {
		return r.Units != nil && r.Units.Derived != nil && r.Units.Reserved == *r.Units.Derived &&
			r.Units.Reserved > 0 && r.Units.Settled == 0 && r.Code != nil && r.Provider != nil &&
			(r.Delivery != nil) == hasCode(r, UsageUnreadable) && (r.Delivery != nil || len(r.Outputs) == 0)
	}},
	{"settled", func(r *Receipt) bool { return attemptStatus(r, "settled") }, func(r *Receipt) bool {
		return r.Provider != nil && r.Delivery != nil && r.Units != nil && r.Units.Reserved == 0
	}},
	{"reconcile-with-attempt", func(r *Receipt) bool { return r.Kind == "reconcile" && r.AttemptID != nil }, func(r *Receipt) bool {
		return r.Status != nil && *r.Status == "settled" && hasCode(r, OwnerReconciled) &&
			r.Units != nil && r.Units.Reserved == 0 && r.Delivery != nil && r.OwnerRecordSHA256 != nil
	}},
	{"reconcile-without-attempt", func(r *Receipt) bool { return r.Kind == "reconcile" && r.AttemptID == nil }, func(r *Receipt) bool {
		return r.Status == nil && r.Units == nil && hasCode(r, OwnerReopened) && r.OwnerRecordSHA256 != nil
	}},
	{"any-kind", func(*Receipt) bool { return true }, func(r *Receipt) bool {
		if r.Code == nil {
			return true
		}
		switch *r.Code {
		case OwnerReconciled, OwnerReopened:
			return r.Kind == "reconcile"
		case OwnerReleased:
			return r.Kind == "release"
		case ReceiptCapReached:
			return r.Kind == "stop"
		}
		return true
	}},
	{"release", func(r *Receipt) bool { return r.Kind == "release" }, func(r *Receipt) bool {
		return r.AttemptID == nil && r.IntentID == nil && r.Request == nil && r.Packs == nil && r.Model == nil &&
			len(r.OutputSlots) == 0 && r.Terms == nil && r.KeyLabel == nil && r.Status == nil && r.Units == nil &&
			r.Provider == nil && r.Cost == nil && r.Delivery == nil && r.StopDetail == nil &&
			hasCode(r, OwnerReleased) && r.OwnerRecordSHA256 != nil && len(r.Outputs) == 0
	}},
	{"named-attempt", func(r *Receipt) bool { return r.AttemptID != nil }, namedAttemptFields},
}

func namedAttemptFields(r *Receipt) bool {
	return r.Request != nil && r.Packs != nil && r.Model != nil && r.IntentID != nil && r.Status != nil && r.Units != nil
}
