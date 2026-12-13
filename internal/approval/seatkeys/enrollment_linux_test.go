package seatkeys

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
)

func ownerKey(n int) NewKey {
	k := aClaimedKey(n, 7)
	k.Principal = "seat-1"
	return k
}

func cardDigests(k NewKey) CardDigests {
	return CardDigests{
		CredentialSHA256: fmt.Sprintf("%x", sha256.Sum256(k.CredentialID)),
		KeySHA256:        fmt.Sprintf("%x", sha256.Sum256(k.PublicKey)),
	}
}

func enrolledList(t *testing.T) (*KeyFile, StoredKey) {
	t.Helper()
	k := mustOpenKeys(t, newKeyPath(t))
	first, err := k.AddFirstKey(ownerKey(1))
	if err != nil {
		t.Fatal(err)
	}
	return k, first
}

func TestFirstOwnerKeyCanAddImmediately(t *testing.T) {
	for _, state := range []string{"new", "recovered"} {
		t.Run(state, func(t *testing.T) {
			k, first := enrolledList(t)
			if state == "recovered" {
				// Simulate a crash after the first credential synced but
				// while the head still counted only the enrollment.
				_, digests, _, err := k.readKeys()
				if err != nil {
					t.Fatal(err)
				}
				if err := k.writeHead(1, digests[1]); err != nil {
					t.Fatal(err)
				}
				mustClose2(t, k)
				k = mustOpenKeys(t, k.path)
			}
			held := ownerKey(2)
			held.PairedAt = base.Add(-48 * time.Hour)
			at := first.PairedAt
			if err := k.AddOwnerKey(first.Principal, first.ID, held, cardDigests(held), 1, at, at); err != nil {
				t.Fatal(err)
			}
			mustClose2(t, k)
			keys := mustKeys(t, mustOpenKeys(t, k.path))
			if len(keys) != 2 || FirstAdded(keys) != first.ID {
				t.Fatalf("after replay: %+v", keys)
			}
			want := StoredKey{
				Class: ClassOwner, ID: KeyDisplayID(held.CredentialID), Principal: held.Principal,
				CredentialID: held.CredentialID, PublicKey: held.PublicKey, Words: held.Words,
				Kind: held.Kind, AAGUID: held.AAGUID, BackupEligible: held.BackupEligible,
				BackupState: held.BackupState, Counter: held.Counter, PairedAt: at,
			}
			if !reflect.DeepEqual(keys[1], want) {
				t.Fatalf("added %+v, want %+v", keys[1], want)
			}
		})
	}
}

func TestOwnerKeyProbation(t *testing.T) {
	k, first := enrolledList(t)
	second, third := ownerKey(2), ownerKey(3)
	p, at := first.Principal, first.PairedAt.Add(time.Hour)
	id := KeyDisplayID(second.CredentialID)
	if err := k.AddOwnerKey(p, first.ID, second, cardDigests(second), 1, at, at); err != nil {
		t.Fatal(err)
	}
	mustClose2(t, k)
	k = mustOpenKeys(t, k.path)
	mature := at.Add(24 * time.Hour)
	early := mature.Add(-time.Nanosecond)
	before := fileBytes(t, k.path)
	if err := k.AddOwnerKey(p, id, third, cardDigests(third), 2, early, at); !errors.Is(err, ErrProbation) {
		t.Fatalf("probationary signer added a key: %v", err)
	}
	// Removing itself would leave the first key. Only the signer rule blocks it.
	if err := k.RemoveOwnerKey(p, id, id, 2, early); !errors.Is(err, ErrProbation) {
		t.Fatalf("probationary signer removed a key: %v", err)
	}
	if err := k.RemoveOwnerKey(p, first.ID, first.ID, 2, early); !errors.Is(err, ErrProbation) {
		t.Fatalf("would leave only a probationary key: %v", err)
	}
	if !bytes.Equal(before, fileBytes(t, k.path)) {
		t.Fatal("probation refusal changed the file")
	}
	if err := k.AddOwnerKey(p, id, third, cardDigests(third), 2, mature, at); err != nil {
		t.Fatalf("add at 24 hours: %v", err)
	}
	if err := k.RemoveOwnerKey(p, id, first.ID, 3, mature); err != nil {
		t.Fatalf("removal at 24 hours: %v", err)
	}
	// Even with the first key revoked, its exemption cannot pass to the
	// oldest live key when the clock goes back.
	if err := k.RemoveOwnerKey(p, id, KeyDisplayID(third.CredentialID), 2, early); !errors.Is(err, ErrProbation) {
		t.Fatalf("exemption transferred after revocation: %v", err)
	}
	if err := k.RemoveOwnerKey(p, id, KeyDisplayID(third.CredentialID), 2, mature); err != nil {
		t.Fatal(err)
	}
	if err := k.RemoveOwnerKey(p, id, id, 1, mature); err != nil {
		t.Fatalf("last-key removal: %v", err)
	}
	if _, err := k.EnrollmentKeys(); !errors.Is(err, ErrOwnerRecovery) {
		t.Fatalf("after last-key removal: %v", err)
	}
}

func TestOwnerKeyClockFloor(t *testing.T) {
	k, first := enrolledList(t)
	second, third := ownerKey(2), ownerKey(3)
	p, at := first.Principal, first.PairedAt
	floor := at.Add(time.Hour)
	if err := k.AddOwnerKey(p, first.ID, second, cardDigests(second), 1, at, floor); !errors.Is(err, ErrClockBack) {
		t.Fatalf("below journal floor: %v", err)
	}
	if err := k.AddOwnerKey(p, first.ID, second, cardDigests(second), 1, at, at); err != nil {
		t.Fatal(err)
	}
	if err := k.RaiseCounter(first.ID, first.Counter+1, floor); err != nil {
		t.Fatal(err)
	}
	if err := k.RemoveOwnerKey(p, first.ID, KeyDisplayID(second.CredentialID), 2, at); err != nil {
		t.Fatalf("removal below the floor: %v", err)
	}
	// The counter record still sets the floor, even across the older removal.
	for _, when := range []string{"after append", "after replay"} {
		if when == "after replay" {
			mustClose2(t, k)
			k = mustOpenKeys(t, k.path)
		}
		if err := k.AddOwnerKey(p, first.ID, third, cardDigests(third), 1, floor.Add(-time.Nanosecond), at); !errors.Is(err, ErrClockBack) {
			t.Fatalf("below list floor %s: %v", when, err)
		}
	}
	if err := k.AddOwnerKey(p, first.ID, third, cardDigests(third), 1, floor, floor); err != nil {
		t.Fatalf("at both floors: %v", err)
	}
}

func TestAddOwnerKeyChecksSignedInputs(t *testing.T) {
	k, first := enrolledList(t)
	held := ownerKey(2)
	d := cardDigests(held)
	badID, badKey := d, d
	// Keep the display id intact. The comparison must cover all 32 bytes.
	badID.CredentialSHA256 = d.CredentialSHA256[:DisplayIDLength] + d.KeySHA256[DisplayIDLength:]
	badKey.KeySHA256 = d.CredentialSHA256
	other := held
	other.Principal = "seat-2"
	at := first.PairedAt
	before := fileBytes(t, k.path)
	for _, tc := range []struct {
		name, principal, signer string
		key                     NewKey
		digests                 CardDigests
		count                   int
	}{
		{"credential digest", first.Principal, first.ID, held, badID, 1},
		{"public key digest", first.Principal, first.ID, held, badKey, 1},
		{"held principal", first.Principal, first.ID, other, d, 1},
		{"signer principal", other.Principal, first.ID, other, d, 1},
		{"self approval", first.Principal, KeyDisplayID(held.CredentialID), held, d, 1},
		{"stale count", first.Principal, first.ID, held, d, 2},
	} {
		if err := k.AddOwnerKey(tc.principal, tc.signer, tc.key, tc.digests, tc.count, at, at); err == nil {
			t.Fatalf("accepted %s", tc.name)
		}
	}
	if !bytes.Equal(before, fileBytes(t, k.path)) {
		t.Fatal("a refused add changed the file")
	}
	if err := k.AddOwnerKey(first.Principal, first.ID, held, d, 1, at, at); err != nil {
		t.Fatal(err)
	}
	if err := k.AddOwnerKey(first.Principal, first.ID, held, d, 2, at, at); !errors.Is(err, ErrKeyExists) {
		t.Fatalf("duplicate credential: %v", err)
	}
}

func TestOwnerKeyRefusalCodes(t *testing.T) {
	for err, want := range map[error]string{ErrProbation: "key-probation", ErrClockBack: "clock-back"} {
		var coded interface{ GateCode() string }
		if !errors.As(err, &coded) || coded.GateCode() != want {
			t.Errorf("%v should answer %q", err, want)
		}
	}
}
