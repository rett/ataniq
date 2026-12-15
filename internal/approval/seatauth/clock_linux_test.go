package seatauth

import (
	"context"
	"strings"
	"testing"
	"time"

	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/approval/seatpair"
	"ataniq/internal/approval/webauthntest"
)

// memKeys is the least list of keys a pairing needs: empty, and it takes what
// it is given.
type memKeys struct{ keys []seatkeys.StoredKey }

func (m *memKeys) Keys() ([]seatkeys.StoredKey, error) { return m.keys, nil }
func (m *memKeys) AddKey(n seatkeys.NewKey) (seatkeys.StoredKey, error) {
	k := seatkeys.StoredKey{ID: seatkeys.KeyDisplayID(n.CredentialID), CredentialID: n.CredentialID, PublicKey: n.PublicKey, Kind: n.Kind}
	m.keys = append(m.keys, k)
	return k, nil
}
func (m *memKeys) AppendRejected(seatkeys.RejectedPairing) error { return nil }
func (m *memKeys) RaiseCounter(string, uint32, time.Time) error  { return nil }

// The pairing's deadlines are measured with the clock's reading as the clock
// gives it, monotonic part included: the pairing is handed the reading the
// start took, and what is shown is the wall reading of the same call, in the
// record's form.
func TestThePairingKeepsTheMonotonicReadingOfTheClock(t *testing.T) {
	has := func(tm time.Time) bool { return strings.Contains(tm.String(), "m=") }
	now := time.Now()
	if !has(now) {
		t.Skip("this clock has no monotonic reading")
	}
	clock := now
	a, err := New(Config{Keys: &memKeys{}, Now: func() (time.Time, time.Time) { return clock, clock.Round(0) }})
	if err != nil {
		t.Fatal(err)
	}
	code, ends, err := a.PairStart(false)
	if err != nil {
		t.Fatal(err)
	}
	if !has(a.pr.at) {
		t.Fatalf("the pairing was given a reading without a monotonic part: %v", a.pr.at)
	}
	if has(ends) || !ends.Equal(now.Add(seatpair.CodeLifetime)) {
		t.Fatalf("the code ends at %v, want the wall reading plus the code's life", ends)
	}
	clock = clock.Add(time.Minute)
	phone, err := webauthntest.New("seat.example", "https://seat.example")
	if err != nil {
		t.Fatal(err)
	}
	src := ownerwire.Source{Surface: ownerwire.SurfaceSeat, Session: "ab12ab12ab12ab12"}
	if _, err := a.PairPresent(context.Background(), src, ownerwire.SeatPairParams{Code: code, CredentialID: phone.CredentialID, PublicKey: phone.SPKI()}); err != nil {
		t.Fatal(err)
	}
	if !has(a.pr.at) {
		t.Fatalf("seat.pair left the pairing a reading without a monotonic part: %v", a.pr.at)
	}
	st := a.PairStatus()
	if st.Phase != ownerwire.PairPending {
		t.Fatalf("%+v", st)
	}
	// What is shown and journaled is wall time, in the record's form.
	if want := record.FormatTime(now.Add(time.Minute + seatpair.PendingLifetime)); st.ExpiresAt != want {
		t.Fatalf("expires at %q, want %q", st.ExpiresAt, want)
	}
}

func (f *memKeys) EnrollmentKeys() ([]seatkeys.StoredKey, error)             { return f.Keys() }
func (f *memKeys) AddFirstKey(n seatkeys.NewKey) (seatkeys.StoredKey, error) { return f.AddKey(n) }

func (f *memKeys) RecordPairRejection(r seatkeys.RejectedPairing) error { return f.AppendRejected(r) }
