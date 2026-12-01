package ownerjournal

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// goldenDir is the folder of the golden files of the key file's bytes. They
// belong to package seatkeys, where the key file lives; this test holds that the
// journal's names write the same bytes.
const goldenDir = "../seatkeys/testdata/golden"

// goldenAt is a fixed time, n minutes after the first.
func goldenAt(n int) time.Time {
	return time.Date(2026, 11, 20, 14, n, 0, 0, time.UTC)
}

// goldenKey is the credential of the number n, made of fixed patterns.
func goldenKey(n int) NewKey {
	return NewKey{
		CredentialID: bytes.Repeat([]byte{byte(n), 0x41, 0x42, 0x43}, 6),
		PublicKey:    bytes.Repeat([]byte{byte(n), 0x30, 0x31}, 30),
		Kind:         "unverified",
		PairedAt:     goldenAt(n),
		Words:        "acorn bridge cedar delta ember falcon garden harbor",
	}
}

// goldenSequence writes the list the golden files hold: eight calls, nine
// records.
func goldenSequence(t *testing.T, path string) {
	t.Helper()
	k, err := OpenKeys(path)
	if err != nil {
		t.Fatalf("OpenKeys: %v", err)
	}
	defer func() {
		if err := k.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()
	step := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	// 1. A legacy credential: kind unverified, no claims, no principal.
	one, err := k.AddKey(goldenKey(1))
	step("add 1", err)
	// 2. A credential with claims.
	claimed := goldenKey(2)
	claimed.Kind = "vault-passkey"
	claimed.AAGUID = [16]byte{0x10, 0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18, 0x19, 0x1a, 0x1b, 0x1c, 0x1d, 0x1e, 0x1f}
	claimed.BackupEligible, claimed.BackupState = true, true
	claimed.Counter = 7
	two, err := k.AddKey(claimed)
	step("add 2", err)
	// 3. A credential bound to a principal.
	bound := goldenKey(3)
	bound.Principal = "desk-one"
	three, err := k.AddKey(bound)
	step("add 3", err)
	// 4. The counter of credential 2 raised to 9.
	step("raise", k.RaiseCounter(two.ID, 9, goldenAt(10)))
	// 5. A rejected pairing.
	step("reject", k.AppendRejected(RejectedPairing{ID: KeyDisplayID(goldenKey(9).CredentialID), Words: goldenKey(9).Words, At: goldenAt(11)}))
	// 6. Credential 1 revoked.
	step("revoke 1", k.RevokeKeys([]string{one.ID}, goldenAt(12)))
	// 7. A fourth credential.
	four, err := k.AddKey(goldenKey(4))
	step("add 4", err)
	// 8. Credentials 3 and 4 revoked in one call: two records in one write.
	step("revoke 3 and 4", k.RevokeKeys([]string{three.ID, four.ID}, goldenAt(13)))
}

func TestKeysGolden(t *testing.T) {
	t.Run("OpenKeysWritesGoldenBytes", func(t *testing.T) {
		path := newKeyPath(t)
		goldenSequence(t, path)
		for name, got := range map[string]string{KeysFileName: path, KeysHeadFileName: headPathOf(path)} {
			want, err := os.ReadFile(filepath.Join(goldenDir, name))
			if err != nil {
				t.Fatal(err)
			}
			if have := fileBytes(t, got); !bytes.Equal(have, want) {
				t.Errorf("%s differs from the golden file:\nhave %q\nwant %q", name, have, want)
			}
		}
	})
}
