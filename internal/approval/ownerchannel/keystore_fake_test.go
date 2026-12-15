package ownerchannel

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/approval/credkind"
	"ataniq/internal/approval/ownerjournal"
)

// fakeKeys is a list of deciding keys in memory, with the rules of the real
// one that the service depends on, and a way to make it fail. It outlives a
// service, so a test that restarts the service keeps its list.
type fakeKeys struct {
	mu       sync.Mutex
	keys     []ownerjournal.StoredKey
	rejected []ownerjournal.RejectedPairing
	closed   int
	// failRead and failAdd, failRevoke and failReject are the errors the
	// calls answer with while set.
	failRead, failAdd, failRevoke, failReject, failRaise error
	// raises counts the counters raised.
	raises int
	// writes counts the calls that changed the list.
	writes int
}

func newFakeKeys() *fakeKeys { return &fakeKeys{} }

func (f *fakeKeys) Keys() ([]ownerjournal.StoredKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failRead != nil {
		return nil, f.failRead
	}
	return f.copyKeys(), nil
}

func (f *fakeKeys) copyKeys() []ownerjournal.StoredKey {
	out := make([]ownerjournal.StoredKey, len(f.keys))
	for i, k := range f.keys {
		k.CredentialID = append([]byte(nil), k.CredentialID...)
		k.PublicKey = append([]byte(nil), k.PublicKey...)
		out[i] = k
	}
	return out
}

func (f *fakeKeys) AddKey(n ownerjournal.NewKey) (ownerjournal.StoredKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.addKey(n)
}

func (f *fakeKeys) addKey(n ownerjournal.NewKey) (ownerjournal.StoredKey, error) {
	if f.failAdd != nil {
		return ownerjournal.StoredKey{}, f.failAdd
	}
	id := ownerjournal.KeyDisplayID(n.CredentialID)
	for _, k := range f.keys {
		if k.ID == id {
			return ownerjournal.StoredKey{}, ownerjournal.ErrKeyExists
		}
	}
	if len(f.keys) >= ownerjournal.MaxKeys {
		return ownerjournal.StoredKey{}, ownerjournal.ErrKeysFull
	}
	k := ownerjournal.StoredKey{
		ID: id, CredentialID: bytes.Clone(n.CredentialID), PublicKey: bytes.Clone(n.PublicKey),
		Class: "owner", Kind: n.Kind, AAGUID: n.AAGUID, BackupEligible: n.BackupEligible, BackupState: n.BackupState, Counter: n.Counter,
		PairedAt: n.PairedAt.Truncate(time.Second), Words: n.Words, Principal: n.Principal,
	}
	f.keys = append(f.keys, k)
	f.writes++
	return k, nil
}

func (f *fakeKeys) RevokeKeys(ids []string, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failRevoke != nil {
		return f.failRevoke
	}
	index := make([]int, 0, len(ids))
	for _, id := range ids {
		found := -1
		for i := range f.keys {
			if f.keys[i].ID == id {
				found = i
			}
		}
		if found < 0 {
			return ownerjournal.ErrKeyUnknown
		}
		index = append(index, found)
	}
	for _, i := range index {
		if !f.keys[i].Revoked {
			f.keys[i].Revoked, f.keys[i].RevokedAt = true, at
			f.writes++
		}
	}
	return nil
}

func (f *fakeKeys) AppendRejected(r ownerjournal.RejectedPairing) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failReject != nil {
		return f.failReject
	}
	f.rejected = append(f.rejected, r)
	f.writes++
	return nil
}

func (f *fakeKeys) RaiseCounter(id string, counter uint32, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failRaise != nil {
		return f.failRaise
	}
	for i := range f.keys {
		if f.keys[i].ID != id {
			continue
		}
		if f.keys[i].Revoked || counter <= f.keys[i].Counter {
			return nil
		}
		f.keys[i].Counter = counter
		f.raises++
		f.writes++
		return nil
	}
	return ownerjournal.ErrKeyUnknown
}

func (f *fakeKeys) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed++
	return nil
}

// seed puts a credential with a display id of the test's own on the list.
func (f *fakeKeys) seed(id string, revoked bool) {
	f.seedKind(id, revoked, credkind.NameUnknown)
}

func (f *fakeKeys) seedKind(id string, revoked bool, kind string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, ownerjournal.StoredKey{
		ID: id, CredentialID: []byte(strings.Repeat("c", 16)), PublicKey: []byte("k"), Class: "owner", Kind: kind,
		PairedAt: time.Date(2026, 11, 19, 8, 0, 0, 0, time.UTC), Words: "acorn bridge cedar delta ember falcon garden harbor", Revoked: revoked,
	})
}

var errStoreDown = errors.New("the store is down at /private/path/keys.log")

func (f *fakeKeys) enrollmentError() error {
	if f.failRead != nil {
		return f.failRead
	}
	if len(f.keys) == 0 {
		return nil
	}
	for _, k := range f.keys {
		if _, ok := credkind.ByName(k.Kind); ok && !k.Revoked && k.Class == "owner" {
			return nil
		}
	}
	return ownerjournal.ErrOwnerRecovery
}

func (f *fakeKeys) EnrollmentKeys() ([]ownerjournal.StoredKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enrollmentError(); err != nil {
		return nil, err
	}
	return f.copyKeys(), nil
}

func (f *fakeKeys) AddFirstKey(n ownerjournal.NewKey) (ownerjournal.StoredKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enrollmentError(); err != nil {
		return ownerjournal.StoredKey{}, err
	}
	if len(f.keys) != 0 {
		return ownerjournal.StoredKey{}, ownerjournal.ErrEnrolled
	}
	return f.addKey(n)
}

func (f *fakeKeys) RecordPairRejection(r ownerjournal.RejectedPairing) error {
	return f.AppendRejected(r)
}

func TestFirstKeyRestrictionsMatchDisk(t *testing.T) {
	for _, store := range []string{"disk", "fake"} {
		t.Run(store, func(t *testing.T) {
			var ks interface {
				KeyStore
				RevokeKeys([]string, time.Time) error
			}
			if store == "disk" {
				dir := t.TempDir()
				if err := os.Chmod(dir, 0700); err != nil {
					t.Fatal(err)
				}
				disk, err := ownerjournal.OpenKeys(filepath.Join(dir, ownerjournal.KeysFileName))
				if err != nil {
					t.Fatal(err)
				}
				ks = disk
			} else {
				ks = newFakeKeys()
			}
			defer ks.Close()
			ph := newPhone(t, 1)
			n := ownerjournal.NewKey{CredentialID: ph.id, PublicKey: ph.spki, Kind: credkind.NameUnknown, PairedAt: start, Words: "acorn bridge cedar delta ember falcon garden harbor"}
			k, err := ks.AddFirstKey(n)
			if err != nil {
				t.Fatal(err)
			}
			ph = newPhone(t, 2)
			n.CredentialID, n.PublicKey = ph.id, ph.spki
			if _, err := ks.AddFirstKey(n); !errors.Is(err, ownerjournal.ErrEnrolled) {
				t.Fatalf("healthy enrollment: %v", err)
			}
			if err := ks.RevokeKeys([]string{k.ID}, start); err != nil {
				t.Fatal(err)
			}
			if _, err := ks.EnrollmentKeys(); !errors.Is(err, ownerjournal.ErrOwnerRecovery) {
				t.Fatalf("exhausted enrollment: %v", err)
			}
			if _, err := ks.AddFirstKey(n); !errors.Is(err, ownerjournal.ErrOwnerRecovery) {
				t.Fatalf("first key after removal: %v", err)
			}
			if keys, err := ks.Keys(); err != nil || len(keys) != 1 || !keys[0].Revoked {
				t.Fatalf("history %+v, %v", keys, err)
			}
		})
	}
}
