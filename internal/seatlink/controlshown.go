package seatlink

import (
	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
)

// ShownControlBytes returns the canonical bytes of the control card the link
// showed under id, when its digest is sha256: the bytes the phone was shown
// and the passkey's challenge is drawn over. They are encoded again from the
// card the link remembers with [controlcard.Encode], and are returned only
// when the remembered digest is sha256 (64 lower-case hexadecimal digits), id
// is a control card's id, and the digest of the bytes is sha256. Anything
// else gives nil and false. It asks the gate nothing and returns a fresh
// slice each time. The seat's own journal (command ataniq-seat) keeps these
// bytes beside each control decision it relays.
func (d *Daemon) ShownControlBytes(id, sha256 string) ([]byte, bool) {
	if !ownerwire.ValidControlCardID(id) || !record.IsLowerHex(sha256, 64) {
		return nil, false
	}
	s, ok := d.shownControl(id)
	if !ok || s.digest != sha256 {
		return nil, false
	}
	b, err := controlcard.Encode(s.card)
	if err != nil || record.Digest(b) != sha256 {
		return nil, false
	}
	return b, true
}
