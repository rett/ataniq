package checkpoint

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"strings"
)

// The text form of a receipt, as the home carries the witness's own signed
// receipt in the fresh_receipt member of a witness view, is
//
//	BODY "." SIGNATURE
//
// where BODY is the unpadded base64url (RFC 4648 section 5, no "=") of the
// receipt's body, the canonical JSON the witness signed, and SIGNATURE is the
// receipt's signature as the witness gives it: the unpadded base64url text of
// its SSHSIG. Neither part holds a ".". The home writes it with ReceiptText,
// and the daemon reads it back with ParseReceiptText and opens it with
// VerifySlotReceipt.

// ReceiptText returns the text form of a receipt.
func ReceiptText(r Receipt) string {
	return base64.RawURLEncoding.EncodeToString(r.Body) + "." + string(r.Signature)
}

// ParseReceiptText reads the text form back into the receipt. It accepts only
// the exact form ReceiptText writes. The base64 decoder skips CR and LF even
// in strict mode, so a line break is refused before it decodes: no second
// spelling of a receipt parses. A refusal is an InvalidRequest [Reason].
func ParseReceiptText(text string) (Receipt, error) {
	body, sig, ok := strings.Cut(text, ".")
	if !ok || body == "" || sig == "" || strings.Contains(sig, ".") || strings.ContainsAny(text, "\r\n") {
		return Receipt{}, &Reason{Kind: InvalidRequest}
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(body)
	if err != nil {
		return Receipt{}, &Reason{Kind: InvalidRequest}
	}
	if _, err := base64.RawURLEncoding.Strict().DecodeString(sig); err != nil {
		return Receipt{}, &Reason{Kind: InvalidRequest}
	}
	return Receipt{Body: raw, Signature: []byte(sig)}, nil
}

// VerifySlotReceipt opens a slot view receipt for a caller that holds only the
// receipt. It is for the daemon, which receives the witness's receipt through
// the home and holds no View: it verifies the signature under the pinned
// witness key before it decodes the body, takes the signed state and challenge
// out of the body, and then checks them with VerifySlotView (the operation, the
// key ID, the audience, the challenge, the pinned slot against the signed one,
// the state and the guard), whose checks it does not repeat.
//
// It proves what the witness signed, for the pinned slot. It proves nothing
// about the receipt's age, which the caller judges.
//
// On success it returns the signed state, the signed challenge and the view's
// information. An authenticated inhibited view returns the same with
// ErrUnavailable. Any other refusal returns zero values and an InvalidRequest
// [Reason]; a pin that is not a usable key returns the error of KeyID.
func VerifySlotReceipt(pin ed25519.PublicKey, op string, slot Slot, r Receipt) (State, ID, SlotInfo, error) {
	if _, err := KeyID(pin); err != nil {
		return State{}, ID{}, SlotInfo{}, err
	}
	bad := &Reason{Kind: InvalidRequest}
	// The signature first: no byte of an unauthenticated body is parsed.
	if len(r.Body) > maxFrame || !witnessProfile.verify(pin, r.Body, r.Signature) {
		return State{}, ID{}, SlotInfo{}, bad
	}
	var rec slotViewRecord
	if decode(r.Body, &rec) != nil || !digestOK(rec.Challenge) {
		return State{}, ID{}, SlotInfo{}, bad
	}
	var challenge ID
	if _, err := hex.Decode(challenge[:], []byte(rec.Challenge)); err != nil {
		return State{}, ID{}, SlotInfo{}, bad
	}
	st := rec.Current.state()
	info, err := VerifySlotView(pin, op, ReadRequest{Slot: slot, Challenge: challenge}, View{Current: st, Fresh: r})
	switch {
	case err == nil:
		return st, challenge, info, nil
	case err == ErrUnavailable:
		return st, challenge, info, ErrUnavailable
	}
	return State{}, ID{}, SlotInfo{}, bad
}
