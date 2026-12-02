package homeserve

import (
	"ataniq/internal/checkpoint"
)

// The text of fresh_receipt, the witness's own signed receipt of the read a
// witness view rests on, is checkpoint's text form of a receipt
// (checkpoint.ReceiptText: BODY "." SIGNATURE in unpadded base64url), so the
// home and the daemon share one spelling. The daemon verifies the receipt
// against its pinned witness key with internal/homewitness, which opens it
// with checkpoint.VerifySlotReceipt and, when the view is nonce-bound,
// compares the challenge of its own nonce on its connection.

// FormatReceipt returns the fresh_receipt text of a receipt.
func FormatReceipt(r checkpoint.Receipt) string { return checkpoint.ReceiptText(r) }

// ParseReceipt reads the fresh_receipt text back into the receipt. It accepts
// only the exact form FormatReceipt writes.
func ParseReceipt(text string) (checkpoint.Receipt, error) { return checkpoint.ParseReceiptText(text) }
