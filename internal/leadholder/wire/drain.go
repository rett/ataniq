package wire

import (
	"crypto/hmac"
	"fmt"
)

const (
	// MaxDrainConns is the most desk connections one [DrainOrder] names.
	MaxDrainConns = 16
	// MaxDrainCount is the largest viewer or ticket count of a [DrainReceipt].
	MaxDrainCount = 255

	// revokeIDSize is the length of a revocation id: 128 bits as lower-case
	// hexadecimal text.
	revokeIDSize = 32
)

// DrainOrder is the payload of an [OpDrain] request: the fence of a revoked
// viewer, sent by the enrolled daemon to the managed holder of one launch.
//
// RevokeID and Revision name the revocation the order belongs to (32
// lower-case hexadecimal characters that are not all zero, and a revision
// from 1); the holder returns both in its [DrainReceipt]. Launch is the
// holder's own launch, which the holder compares with its own before it
// changes anything. DeskConns are the desk connection hashes to fence, the
// same hashes an [AttachBinding] carries: 1 to [MaxDrainConns] entries of
// [DeskConnLen] lower-case hexadecimal characters, none all zero and all
// distinct. An order names desk connections and never a redemption.
//
// The desk connection hashes and the launch intent never go into a log:
// [DrainOrder.String] and [DrainOrder.GoString] leave them out, and so does
// every refusal of this package.
type DrainOrder struct {
	RevokeID  string   `json:"revoke_id" wire:"required"`
	Revision  uint64   `json:"revision" wire:"required"`
	Launch    LaunchID `json:"launch" wire:"required"`
	DeskConns []string `json:"desk_conns" wire:"required"`
}

// DrainReceipt is the holder's answer to a drain order, written only after
// every viewer the order drained has had its sender return. RevokeID,
// Revision and Launch repeat the order's (Launch is the holder's own).
// Viewers is how many viewers the order took out, attached or half open, and
// Tickets how many registered tickets it voided; each is 0 to
// [MaxDrainCount]. The receipt is the holder's word that it dropped its own
// queues and slots; it does not say that no byte reached the desk.
type DrainReceipt struct {
	RevokeID string   `json:"revoke_id" wire:"required"`
	Revision uint64   `json:"revision" wire:"required"`
	Launch   LaunchID `json:"launch" wire:"required"`
	Viewers  int      `json:"viewers" wire:"required"`
	Tickets  int      `json:"tickets" wire:"required"`
}

// checkNonZeroHex checks exactly n lower-case hexadecimal characters that are
// not all zero.
func checkNonZeroHex(field, s string, n int) error {
	if err := checkHex(field, s, n); err != nil {
		return err
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '0' {
			return nil
		}
	}
	return invalidf("%s is all zero (unset)", field)
}

func checkRevocation(id string, revision uint64, launch LaunchID) error {
	if err := checkNonZeroHex("revoke_id", id, revokeIDSize); err != nil {
		return err
	}
	if revision < 1 {
		return invalidf("revision is 0, want 1 or more")
	}
	return launch.validate()
}

func (d *DrainOrder) validate() error {
	if err := checkRevocation(d.RevokeID, d.Revision, d.Launch); err != nil {
		return err
	}
	if n := len(d.DeskConns); n < 1 || n > MaxDrainConns {
		return invalidf("desk_conns has %d entries, want 1 to %d", n, MaxDrainConns)
	}
	for i, c := range d.DeskConns {
		if err := checkNonZeroHex("desk_conns entry", c, DeskConnLen); err != nil {
			return err
		}
		for _, o := range d.DeskConns[:i] {
			if hmac.Equal([]byte(c), []byte(o)) {
				return invalidf("desk_conns names an entry twice")
			}
		}
	}
	return nil
}

// Validate checks every member of the order.
func (d DrainOrder) Validate() error { return d.validate() }

// String never prints a desk connection hash or the launch intent.
func (d DrainOrder) String() string {
	return fmt.Sprintf("wire.DrainOrder{revision %d, %d desk connections, redacted}", d.Revision, len(d.DeskConns))
}

// GoString is String, for %#v.
func (d DrainOrder) GoString() string { return d.String() }

func (r *DrainReceipt) validate() error {
	if err := checkRevocation(r.RevokeID, r.Revision, r.Launch); err != nil {
		return err
	}
	if r.Viewers < 0 || r.Viewers > MaxDrainCount {
		return invalidf("viewers is %d, want 0 to %d", r.Viewers, MaxDrainCount)
	}
	if r.Tickets < 0 || r.Tickets > MaxDrainCount {
		return invalidf("tickets is %d, want 0 to %d", r.Tickets, MaxDrainCount)
	}
	return nil
}

// Validate checks every member of the receipt.
func (r DrainReceipt) Validate() error { return r.validate() }

// String never prints the launch intent.
func (r DrainReceipt) String() string {
	return fmt.Sprintf("wire.DrainReceipt{revision %d, %d viewers, %d tickets, redacted}", r.Revision, r.Viewers, r.Tickets)
}

// GoString is String, for %#v.
func (r DrainReceipt) GoString() string { return r.String() }

// checkDrainOrder checks an optional drain member of a request as it was
// decoded: d is the value and present says the member was in the payload. A
// present null is refused.
func checkDrainOrder(d *DrainOrder, present bool) error {
	if d == nil && present {
		return invalidf("drain is null")
	}
	return nil
}

// checkDrainReceipt is [checkDrainOrder] for a response.
func checkDrainReceipt(d *DrainReceipt, present bool) error {
	if d == nil && present {
		return invalidf("drain is null")
	}
	return nil
}
