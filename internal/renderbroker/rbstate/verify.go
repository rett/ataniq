package rbstate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
)

// The one receipt-chain check of the core. The reads (entryChainVerifies,
// readable) and the import use it; it is the check full verification needs for
// its point 2 (formats.md section 7.4).

// ledger is a receipt chain that verified: each receipt decoded, with its
// record digest, at index sequence-1.
type ledger struct {
	receipts []*rbrecord.Receipt
	digests  []string
}

// at is the receipt at sequence, or nil outside the chain.
func (l ledger) at(sequence int64) *rbrecord.Receipt {
	if sequence < 1 || sequence > int64(len(l.receipts)) {
		return nil
	}
	return l.receipts[sequence-1]
}

// verifyChain is the one receipt-chain check: full verification's point 2,
// the reads (entryChainVerifies, readable) and the import. receipts must be
// the ledger of envelope id bound to digest: each one a well-formed
// render-receipt/1 in canonical form, at its own sequence from 1, bound to
// the envelope, linked to the receipt before it, holding the section 4.7
// invariants and carrying the signature of signer, the broker key. The
// Signer exposes no public key: an Ed25519 signature is deterministic (RFC
// 8032), so a receipt carries this broker's signature exactly when signing
// its own members again gives back its bytes. It answers the chain, or why
// it does not verify.
func verifyChain(signer Signer, id, digest string, receipts []json.RawMessage) (ledger, error) {
	if signer == nil {
		return ledger{}, errors.New("no broker key")
	}
	l := ledger{receipts: make([]*rbrecord.Receipt, 0, len(receipts)), digests: make([]string, 0, len(receipts))}
	previous := ""
	for i, raw := range receipts {
		sequence := int64(i) + 1
		c, err := rbjson.Canonicalize(raw)
		if err != nil || !bytes.Equal(c, raw) {
			return ledger{}, fmt.Errorf("receipt %d is not canonical", sequence)
		}
		rec, err := rbrecord.Decode(raw)
		if err != nil {
			return ledger{}, fmt.Errorf("receipt %d: %w", sequence, err)
		}
		r, ok := rec.(*rbrecord.Receipt)
		switch {
		case !ok:
			return ledger{}, fmt.Errorf("receipt %d is not a render-receipt/1", sequence)
		case int64(r.Sequence) != sequence:
			return ledger{}, fmt.Errorf("receipt %d names sequence %d", sequence, r.Sequence)
		case string(r.Envelope.ID) != id || string(r.Envelope.SHA256) != digest:
			return ledger{}, fmt.Errorf("receipt %d is bound to another envelope", sequence)
		case (i == 0) != (r.PreviousSHA256 == nil) || (i > 0 && string(*r.PreviousSHA256) != previous):
			return ledger{}, fmt.Errorf("receipt %d does not link to the receipt before it", sequence)
		case r.Signature.KeyID != signer.KeyID():
			return ledger{}, fmt.Errorf("receipt %d is signed by another key", sequence)
		}
		again, err := rbrecord.NewReceipt(signer, r.BrokerVersion, *r)
		if err != nil {
			return ledger{}, fmt.Errorf("receipt %d: %w", sequence, err)
		}
		if !bytes.Equal(again, raw) {
			return ledger{}, fmt.Errorf("receipt %d does not carry this broker's signature", sequence)
		}
		if previous, err = rbjson.RecordDigest(raw); err != nil {
			return ledger{}, fmt.Errorf("receipt %d: %w", sequence, err)
		}
		l.receipts = append(l.receipts, r)
		l.digests = append(l.digests, previous)
	}
	return l, nil
}

// chainVerifies tells whether receipts is the verified ledger of envelope id
// bound to digest, under this broker's key (verifyChain).
func (b *Broker) chainVerifies(id, digest string, receipts []json.RawMessage) bool {
	_, err := verifyChain(b.deps.Signer, id, digest, receipts)
	return err == nil
}
