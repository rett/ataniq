package ownerjournal

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The key file itself is package seatkeys, and its tests are there. These are
// the journal's own names for it, tried through the wrappers: what the owner
// channel and the daemon call. The helpers are the ones the journal's other
// tests use.

const keyWords = "acorn bridge cedar delta ember falcon garden harbor"

// newKeyPath returns the path of a list that does not exist yet, in a new
// folder that is the user's own.
func newKeyPath(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, KeysFileName)
}

func mustOpenKeys(t *testing.T, path string) *KeyFile {
	t.Helper()
	k, err := OpenKeys(path)
	if err != nil {
		t.Fatalf("OpenKeys: %v", err)
	}
	t.Cleanup(func() { k.Close() })
	return k
}

// aKey makes a credential of the number n: its id and key are made from n.
func aKey(n int) NewKey {
	return NewKey{
		CredentialID: bytes.Repeat([]byte{byte(n), byte(n >> 8), 0x41}, 12),
		PublicKey:    bytes.Repeat([]byte{byte(n), 0x30}, 45),
		Kind:         "unverified",
		PairedAt:     base.Add(time.Duration(n) * time.Minute),
		Words:        keyWords,
	}
}

func mustAdd(t *testing.T, k *KeyFile, n int) StoredKey {
	t.Helper()
	s, err := k.AddKey(aKey(n))
	if err != nil {
		t.Fatalf("AddKey %d: %v", n, err)
	}
	return s
}

func mustKeys(t *testing.T, k *KeyFile) []StoredKey {
	t.Helper()
	keys, err := k.Keys()
	if err != nil {
		t.Fatalf("Keys: %v", err)
	}
	return keys
}

func fileBytes(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustClose2(t *testing.T, k *KeyFile) {
	t.Helper()
	if err := k.Close(); err != nil {
		t.Fatal(err)
	}
}

// headPathOf is where the head of the list at path is.
func headPathOf(path string) string {
	return filepath.Join(filepath.Dir(path), KeysHeadFileName)
}

func TestAKeyAddedIsThereAfterARestart(t *testing.T) {
	path := newKeyPath(t)
	k := mustOpenKeys(t, path)
	first := mustAdd(t, k, 1)
	second := mustAdd(t, k, 2)
	if first.ID != KeyDisplayID(aKey(1).CredentialID) || len(first.ID) != DisplayIDLength || first.Revoked {
		t.Fatalf("the first key: %+v", first)
	}
	if err := k.Close(); err != nil {
		t.Fatal(err)
	}
	k = mustOpenKeys(t, path)
	keys := mustKeys(t, k)
	if len(keys) != 2 {
		t.Fatalf("%d keys after a restart, want 2", len(keys))
	}
	for i, want := range []StoredKey{first, second} {
		got := keys[i]
		a := aKey(i + 1)
		if got.ID != want.ID || !bytes.Equal(got.CredentialID, a.CredentialID) || !bytes.Equal(got.PublicKey, a.PublicKey) ||
			got.Kind != "unverified" || !got.PairedAt.Equal(a.PairedAt) || got.Words != keyWords || got.Revoked || !got.RevokedAt.IsZero() {
			t.Errorf("key %d is %+v", i, got)
		}
	}
	// What Keys returns is a copy.
	keys[0].CredentialID[0] ^= 0xff
	keys[0].PublicKey[0] ^= 0xff
	if again := mustKeys(t, k); !bytes.Equal(again[0].CredentialID, aKey(1).CredentialID) || !bytes.Equal(again[0].PublicKey, aKey(1).PublicKey) {
		t.Fatalf("a caller changed the list through what Keys returned")
	}
}

// A list that does not hold is refused, and left exactly as it was: it is
// never taken for an empty one, and never repaired.
func TestADamagedListIsRefusedAndLeftAlone(t *testing.T) {
	good := func(t *testing.T) (string, [][]byte) {
		path := newKeyPath(t)
		k := mustOpenKeys(t, path)
		a, b := mustAdd(t, k, 1), mustAdd(t, k, 2)
		if err := k.RevokeKeys([]string{a.ID}, base.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := k.AppendRejected(RejectedPairing{ID: b.ID, Words: keyWords, At: base}); err != nil {
			t.Fatal(err)
		}
		mustClose2(t, k)
		raw := fileBytes(t, path)
		return path, bytes.SplitAfter(raw[:len(raw)-1], []byte("\n"))
	}
	join := func(lines [][]byte) []byte {
		var out []byte
		for _, l := range lines {
			out = append(out, l...)
		}
		return out
	}
	// lines[0] is the header, 1 and 2 add, 3 revokes, 4 is the rejection.
	flip := func(l []byte, at int) []byte {
		c := append([]byte(nil), l...)
		c[at] ^= 0x01
		return c
	}
	cases := map[string]func(l [][]byte) []byte{
		"a changed digit in a digest":    func(l [][]byte) []byte { l[1] = flip(l[1], 3); return join(l) },
		"a changed byte in a record":     func(l [][]byte) []byte { l[2] = flip(l[2], 90); return join(l) },
		"a changed byte in the header":   func(l [][]byte) []byte { l[0] = flip(l[0], 2); return join(l) },
		"a missing record in the middle": func(l [][]byte) []byte { return join(append(append([][]byte{}, l[:2]...), l[3:]...)) },
		"a missing first record":         func(l [][]byte) []byte { return join(append([][]byte{l[0]}, l[2:]...)) },
		"two records swapped":            func(l [][]byte) []byte { l[1], l[2] = l[2], l[1]; return join(l) },
		"a record twice":                 func(l [][]byte) []byte { return join(append(append([][]byte{}, l[:3]...), l[2:]...)) },
		"a record cut short":             func(l [][]byte) []byte { return join(l)[:len(join(l))-20] },
		"no line feed at the end":        func(l [][]byte) []byte { b := join(l); return b[:len(b)-1] },
		"a half-written record at the end": func(l [][]byte) []byte {
			return append(join(l), l[2][:len(l[2])/2]...)
		},
		"a blank line": func(l [][]byte) []byte {
			return join(append(append([][]byte{}, l[:2]...), append([][]byte{[]byte("\n")}, l[2:]...)...))
		},
		"a record with no digest":   func(l [][]byte) []byte { _, rec, _ := bytes.Cut(l[1], []byte(" ")); l[1] = rec; return join(l) },
		"the header and no newline": func(l [][]byte) []byte { return bytes.TrimSuffix(l[0], []byte("\n")) },
		"another file's header":     func(l [][]byte) []byte { l[0] = []byte("ataniq-ownerkeys 2\n"); return join(l) },
		"binary garbage":            func(l [][]byte) []byte { return bytes.Repeat([]byte{0, 0xff, '\n'}, 40) },
		"a sqlite file":             func(l [][]byte) []byte { return append([]byte("SQLite format 3\x00"), make([]byte, 200)...) },
		"an empty file":             func(l [][]byte) []byte { return nil },
		"an enormous file":          func(l [][]byte) []byte { return bytes.Repeat([]byte("x"), 4<<20+1) },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			path, lines := good(t)
			data := edit(lines)
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			k, err := OpenKeys(path)
			if err == nil {
				k.Close()
				t.Fatalf("a damaged file was opened")
			}
			if !errors.Is(err, ErrDamaged) {
				t.Fatalf("refused with %v, want %v", err, ErrDamaged)
			}
			if after := fileBytes(t, path); !bytes.Equal(after, data) {
				t.Fatalf("the refused file was changed")
			}
			// It is not locked after a refusal.
			f, err := os.OpenFile(path, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			f.Close()
		})
	}
}
