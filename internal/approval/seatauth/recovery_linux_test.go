package seatauth_test

import (
	"errors"
	"testing"

	"ataniq/internal/approval/seatauth"
)

// In owner recovery no key is usable, but a credential the list holds as
// revoked is still answered as revoked, so that its session ends; a live one
// and an unknown one are answered as recovery, and nothing is granted.
func revokedKeyToldInRecovery(t *testing.T) {
	w := newWorld(t)
	_, revoked := w.pair("", nil)
	_, other := w.pair("lead-a", nil)
	w.keys.revoke(revoked.ID)
	w.keys.mu.Lock()
	w.keys.recovery = true
	w.keys.mu.Unlock()

	if _, err := w.auth.SeatKey("", revoked.ID); !errors.Is(err, seatauth.ErrKeyRevoked) {
		t.Errorf("a revoked key in recovery: %v, want %v", err, seatauth.ErrKeyRevoked)
	}
	if _, err := w.auth.SeatKey("", "0000000000000000"); !errors.Is(err, seatauth.ErrOwnerRecovery) {
		t.Errorf("an unknown key in recovery: %v, want %v", err, seatauth.ErrOwnerRecovery)
	}
	if _, err := w.auth.SeatKey("", other.ID); !errors.Is(err, seatauth.ErrOwnerRecovery) {
		t.Errorf("a key of another principal in recovery: %v, want %v", err, seatauth.ErrOwnerRecovery)
	}
}
