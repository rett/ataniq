package homewitness

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"fmt"

	"ataniq/internal/checkpoint"
	"ataniq/internal/homeclient"
	"ataniq/internal/homegate"
)

// Pin is what the daemon's managed config pins of the witness and the home:
// the witness's public key, its slot and slot epoch (witness.public_key,
// witness.slot, witness.slot_epoch), the home's ledger (home.ledger) and the
// home's public key (home.public_key).
type Pin struct {
	Key       ed25519.PublicKey
	Slot      checkpoint.Slot
	SlotEpoch uint64
	Ledger    homegate.Ledger
	HomeKey   ed25519.PublicKey
}

// ErrBadPin is the refusal of a pin by New. Its error names the member and
// never its value.
var ErrBadPin = errors.New("homewitness: the pin is not usable")

// Verifier verifies the home's witness views under a pin. It is immutable and
// safe for concurrent use.
type Verifier struct {
	key       ed25519.PublicKey
	keyID     string
	slot      checkpoint.Slot
	slotEpoch uint64
	ledger    homegate.Ledger
	homeKeyID string
}

var _ homeclient.Witness = (*Verifier)(nil)

func badPin(member string) error { return fmt.Errorf("%w: %s", ErrBadPin, member) }

// New checks the pin and returns its verifier. It refuses a key or a home key
// that is not an Ed25519 key checkpoint takes, a home key that is the witness
// key, an empty member of the slot or the ledger, a slot epoch of 0, and a
// slot whose authority or store is not the ledger's (checkpoint requires them
// equal, so such a pin would refuse every view).
func New(p Pin) (*Verifier, error) {
	keyID, err := checkpoint.KeyID(p.Key)
	if err != nil {
		return nil, badPin("key")
	}
	homeKeyID, err := checkpoint.KeyID(p.HomeKey)
	if err != nil || bytes.Equal(p.HomeKey, p.Key) {
		return nil, badPin("home_key")
	}
	for _, m := range []struct{ name, value string }{
		{"slot.witness", p.Slot.Witness}, {"slot.authority", p.Slot.Authority}, {"slot.store", p.Slot.Store},
	} {
		if m.value == "" {
			return nil, badPin(m.name)
		}
	}
	if p.SlotEpoch == 0 {
		return nil, badPin("slot_epoch")
	}
	for _, m := range []struct{ name, value string }{
		{"ledger.authority", p.Ledger.Authority}, {"ledger.store", p.Ledger.Store},
		{"ledger.incarnation", p.Ledger.Incarnation}, {"ledger.ledger_id", p.Ledger.LedgerID},
	} {
		if m.value == "" {
			return nil, badPin(m.name)
		}
	}
	if p.Slot.Authority != p.Ledger.Authority {
		return nil, badPin("slot.authority")
	}
	if p.Slot.Store != p.Ledger.Store {
		return nil, badPin("slot.store")
	}
	return &Verifier{
		key: ed25519.PublicKey(bytes.Clone(p.Key)), keyID: keyID, slot: p.Slot, slotEpoch: p.SlotEpoch,
		ledger: p.Ledger, homeKeyID: homeKeyID,
	}, nil
}

// KeyID returns the checkpoint key ID of the pinned witness key, for
// homeclient.Config.WitnessKeyID.
func (v *Verifier) KeyID() string { return v.keyID }

// Code is a refusal of Verify, from a closed list.
type Code string

// The refusals of Verify.
const (
	CodeViewNotActive     Code = "view-not-active"
	CodeChallengeMissing  Code = "challenge-missing"
	CodeReceiptText       Code = "receipt-text"
	CodeReceiptUnverified Code = "receipt-unverified"
	CodeWitnessInhibited  Code = "witness-inhibited"
	CodeChallengeMismatch Code = "challenge-mismatch"
	CodeSlotEpoch         Code = "slot-epoch"
	CodeLedgerMismatch    Code = "ledger-mismatch"
	CodeHomeKeyMismatch   Code = "home-key-mismatch"
	CodeSessionNotCurrent Code = "session-not-current"
	CodeBootMismatch      Code = "boot-mismatch"
)

// Codes returns every code, in the order of Verify's checks, in a fresh slice.
func Codes() []Code {
	return []Code{
		CodeViewNotActive, CodeChallengeMissing, CodeReceiptText, CodeReceiptUnverified, CodeWitnessInhibited,
		CodeChallengeMismatch, CodeSlotEpoch, CodeLedgerMismatch, CodeHomeKeyMismatch, CodeSessionNotCurrent,
		CodeBootMismatch,
	}
}

// ErrRefused is what every *Refusal wraps.
var ErrRefused = errors.New("homewitness: refused")

// Refusal is a view Verify refused. It carries its code and nothing else: no
// byte of the receipt, no key ID, session, boot ID, challenge or slot member,
// all of which a peer chose.
type Refusal struct {
	Code Code
}

func (r *Refusal) Error() string { return "homewitness: " + string(r.Code) }

// Unwrap returns ErrRefused.
func (r *Refusal) Unwrap() error { return ErrRefused }

func refuse(c Code) (homeclient.WitnessSession, error) {
	return homeclient.WitnessSession{}, &Refusal{Code: c}
}

// Verify checks a witness view the home sent and returns the witness session
// its receipt names. challenge is the challenge of the caller's own nonce on
// its connection; it must be given for a nonce-bound view. For an unbound view
// a nil challenge leaves the receipt's challenge uncompared (N1: by age only);
// a given one is always compared.
func (v *Verifier) Verify(view homegate.WitnessView, challenge *[32]byte) (homeclient.WitnessSession, error) {
	if view.State != checkpoint.Active {
		return refuse(CodeViewNotActive)
	}
	if view.NonceBound && challenge == nil {
		return refuse(CodeChallengeMissing)
	}
	r, err := checkpoint.ParseReceiptText(view.FreshReceipt)
	if err != nil {
		return refuse(CodeReceiptText)
	}
	st, signed, info, err := checkpoint.VerifySlotReceipt(v.key, checkpoint.OpSessionRead, v.slot, r)
	if errors.Is(err, checkpoint.ErrUnavailable) {
		return refuse(CodeWitnessInhibited)
	}
	if err != nil {
		return refuse(CodeReceiptUnverified)
	}
	if challenge != nil && signed != checkpoint.ID(*challenge) {
		return refuse(CodeChallengeMismatch)
	}
	if st.Status != checkpoint.Active {
		return refuse(CodeViewNotActive)
	}
	if st.Epoch != v.slotEpoch {
		return refuse(CodeSlotEpoch)
	}
	if h := st.Header; h.Authority != v.ledger.Authority || h.Store != v.ledger.Store ||
		h.Incarnation != v.ledger.Incarnation || h.LedgerID != v.ledger.LedgerID {
		return refuse(CodeLedgerMismatch)
	}
	if st.HomeKeyID != v.homeKeyID {
		return refuse(CodeHomeKeyMismatch)
	}
	// The read must be signed by the slot's current session key and have
	// renewed its lease: only then does it show that the home holds the
	// session.
	if st.SessionKeyID == "" || info.Session != st.SessionKeyID || !info.Renewed {
		return refuse(CodeSessionNotCurrent)
	}
	if info.BootID != "" && info.BootID != view.BootID {
		return refuse(CodeBootMismatch)
	}
	return homeclient.WitnessSession{SessionKeyID: st.SessionKeyID, Fence: st.Fence}, nil
}
