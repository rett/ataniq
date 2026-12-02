package homeserve

import (
	"encoding/base64"
	"errors"
	"strings"

	"ataniq/internal/checkpoint"
)

// The text of fresh_receipt, the witness's own signed receipt of the read a
// witness view rests on, is
//
//	BODY "." SIGNATURE
//
// where BODY is the unpadded base64url (RFC 4648 section 5, no "=") of the
// receipt's body, the canonical JSON the witness signed, and SIGNATURE is the
// receipt's signature as the witness gives it: the unpadded base64url text of
// its SSHSIG. Neither part holds a ".". The daemon decodes it with
// ParseReceipt and verifies the receipt against its pinned witness key, with
// checkpoint.VerifySlotView for a session read, and, when the view is
// nonce-bound, the challenge of its own nonce on its connection.

// FormatReceipt returns the fresh_receipt text of a receipt.
func FormatReceipt(r checkpoint.Receipt) string {
	return base64.RawURLEncoding.EncodeToString(r.Body) + "." + string(r.Signature)
}

var errReceiptText = errors.New("homeserve: fresh_receipt is not BODY.SIGNATURE in unpadded base64url")

// ParseReceipt reads the fresh_receipt text back into the receipt. It accepts
// only the exact form FormatReceipt writes. The base64 decoder skips CR and
// LF even in strict mode, so a line break is refused before it decodes: no
// second spelling of a receipt parses.
func ParseReceipt(text string) (checkpoint.Receipt, error) {
	body, sig, ok := strings.Cut(text, ".")
	if !ok || body == "" || sig == "" || strings.Contains(sig, ".") || strings.ContainsAny(text, "\r\n") {
		return checkpoint.Receipt{}, errReceiptText
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(body)
	if err != nil {
		return checkpoint.Receipt{}, errReceiptText
	}
	if _, err := base64.RawURLEncoding.Strict().DecodeString(sig); err != nil {
		return checkpoint.Receipt{}, errReceiptText
	}
	return checkpoint.Receipt{Body: raw, Signature: []byte(sig)}, nil
}
