package ownerjournal

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/approval/seatkeys"
)

// both holds that err is the journal's error and seatkeys's error at once.
func both(t *testing.T, what string, err, journal, keys error) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: no error", what)
	}
	if !errors.Is(err, journal) {
		t.Errorf("%s: %v is not the journal's %v", what, err, journal)
	}
	if !errors.Is(err, keys) {
		t.Errorf("%s: %v is not seatkeys's %v", what, err, keys)
	}
}

// aListOfTwo makes a list of two credentials, closed, and returns its path.
func aListOfTwo(t *testing.T) string {
	t.Helper()
	path := newKeyPath(t)
	k := mustOpenKeys(t, path)
	mustAdd(t, k, 1)
	mustAdd(t, k, 2)
	mustClose2(t, k)
	return path
}

func TestKeysWrappers(t *testing.T) {
	t.Run("ErrorsKeepTheirIdentity", func(t *testing.T) {
		t.Run("ErrLocked", func(t *testing.T) {
			path := newKeyPath(t)
			mustOpenKeys(t, path)
			_, err := OpenKeys(path)
			both(t, "a second OpenKeys", err, ErrLocked, seatkeys.ErrLocked)
		})
		t.Run("ErrNotPrivate", func(t *testing.T) {
			path := aListOfTwo(t)
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := OpenKeys(path)
			both(t, "OpenKeys of a file of mode 0644", err, ErrNotPrivate, seatkeys.ErrNotPrivate)
			_, err = VerifyKeys(path)
			both(t, "VerifyKeys of a file of mode 0644", err, ErrNotPrivate, seatkeys.ErrNotPrivate)
		})
		t.Run("ErrDamaged", func(t *testing.T) {
			path := aListOfTwo(t)
			data := fileBytes(t, path)
			data[len(data)/2] ^= 0x01
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := OpenKeys(path)
			both(t, "OpenKeys of a flipped byte", err, ErrDamaged, seatkeys.ErrDamaged)
			_, err = VerifyKeys(path)
			both(t, "VerifyKeys of a flipped byte", err, ErrDamaged, seatkeys.ErrDamaged)
		})
		t.Run("ErrClosed", func(t *testing.T) {
			k := mustOpenKeys(t, newKeyPath(t))
			mustClose2(t, k)
			_, err := k.Keys()
			both(t, "Keys after Close", err, ErrClosed, seatkeys.ErrClosed)
			_, err = k.AddKey(aKey(1))
			both(t, "AddKey after Close", err, ErrClosed, seatkeys.ErrClosed)
		})
		t.Run("ErrKeyExists", func(t *testing.T) {
			k := mustOpenKeys(t, newKeyPath(t))
			mustAdd(t, k, 1)
			_, err := k.AddKey(aKey(1))
			both(t, "AddKey of a key on the list", err, ErrKeyExists, seatkeys.ErrKeyExists)
		})
		t.Run("ErrKeyUnknown", func(t *testing.T) {
			k := mustOpenKeys(t, newKeyPath(t))
			err := k.RevokeKeys([]string{KeyDisplayID(aKey(1).CredentialID)}, base)
			both(t, "RevokeKeys of an unknown id", err, ErrKeyUnknown, seatkeys.ErrKeyUnknown)
		})
		t.Run("ErrKeysFull", func(t *testing.T) {
			k := mustOpenKeys(t, newKeyPath(t))
			for n := 1; n <= MaxKeys; n++ {
				mustAdd(t, k, n)
			}
			_, err := k.AddKey(aKey(MaxKeys + 1))
			both(t, "the 65th key", err, ErrKeysFull, seatkeys.ErrKeysFull)
		})
		t.Run("ErrNoKeys", func(t *testing.T) {
			_, err := VerifyKeys(newKeyPath(t))
			both(t, "VerifyKeys of no file", err, ErrNoKeys, seatkeys.ErrNoKeys)
		})
		t.Run("ErrHeadBehind", func(t *testing.T) {
			path := aListOfTwo(t)
			// The head of a list of one record: the digest of the first
			// record is the first field of the second line.
			digest := strings.Fields(strings.Split(string(fileBytes(t, path)), "\n")[1])[0]
			head := fmt.Sprintf("ataniq-ownerkeys-head 1 1 %s\n", digest)
			if err := os.WriteFile(headPathOf(path), []byte(head), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := VerifyKeys(path)
			both(t, "VerifyKeys of a head that lags", err, ErrHeadBehind, seatkeys.ErrHeadBehind)
		})

		// The same through keysErr itself, on each sentinel wrapped.
		t.Run("KeysErr", func(t *testing.T) {
			pairs := []struct {
				name          string
				keys, journal error
			}{
				{"ErrKeysFull", seatkeys.ErrKeysFull, ErrKeysFull},
				{"ErrKeyExists", seatkeys.ErrKeyExists, ErrKeyExists},
				{"ErrKeyUnknown", seatkeys.ErrKeyUnknown, ErrKeyUnknown},
				{"ErrHeadBehind", seatkeys.ErrHeadBehind, ErrHeadBehind},
				{"ErrNoKeys", seatkeys.ErrNoKeys, ErrNoKeys},
				{"ErrLocked", seatkeys.ErrLocked, ErrLocked},
				{"ErrNotPrivate", seatkeys.ErrNotPrivate, ErrNotPrivate},
				{"ErrDamaged", seatkeys.ErrDamaged, ErrDamaged},
				{"ErrClosed", seatkeys.ErrClosed, ErrClosed},
				{"ErrUncertain", seatkeys.ErrUncertain, ErrUncertain},
			}
			for _, p := range pairs {
				t.Run(p.name, func(t *testing.T) {
					in := fmt.Errorf("x: %w", p.keys)
					out := keysErr(in)
					both(t, p.name, out, p.journal, p.keys)
					if out.Error() != in.Error() {
						t.Errorf("the text is %q, want %q", out.Error(), in.Error())
					}
					// It matches no other sentinel of the ten.
					for _, o := range pairs {
						if o.name == p.name {
							continue
						}
						if errors.Is(out, o.journal) || errors.Is(out, o.keys) {
							t.Errorf("%s also matches %s", p.name, o.name)
						}
					}
				})
			}
			t.Run("a joined pair", func(t *testing.T) {
				in := errors.Join(seatkeys.ErrUncertain, seatkeys.ErrNotPrivate)
				out := keysErr(in)
				both(t, "uncertain", out, ErrUncertain, seatkeys.ErrUncertain)
				both(t, "not private", out, ErrNotPrivate, seatkeys.ErrNotPrivate)
				if errors.Is(out, ErrDamaged) || errors.Is(out, seatkeys.ErrDamaged) {
					t.Error("it matches a sentinel that was not joined")
				}
				if out.Error() != in.Error() {
					t.Errorf("the text is %q, want %q", out.Error(), in.Error())
				}
			})
			t.Run("an unrelated error", func(t *testing.T) {
				in := errors.New("something else")
				if out := keysErr(in); out != in {
					t.Errorf("an unrelated error came back as %v", out)
				}
			})
			t.Run("nil", func(t *testing.T) {
				if out := keysErr(nil); out != nil {
					t.Errorf("nil came back as %v", out)
				}
			})
		})
	})

	t.Run("ConstantsAreSeatkeys", func(t *testing.T) {
		for _, c := range []struct {
			name      string
			got, want any
		}{
			{"KeysFileName", KeysFileName, seatkeys.KeysFileName},
			{"KeysHeadFileName", KeysHeadFileName, seatkeys.KeysHeadFileName},
			{"MaxKeys", MaxKeys, seatkeys.MaxKeys},
			{"MaxKeyRecords", MaxKeyRecords, seatkeys.MaxKeyRecords},
			{"FingerprintWords", FingerprintWords, seatkeys.FingerprintWords},
			{"DisplayIDLength", DisplayIDLength, seatkeys.DisplayIDLength},
			{"minCredentialIDLen", minCredentialIDLen, seatkeys.MinCredentialIDLen},
			{"maxCredentialIDLen", maxCredentialIDLen, seatkeys.MaxCredentialIDLen},
		} {
			if c.got != c.want {
				t.Errorf("%s is %v, seatkeys's is %v", c.name, c.got, c.want)
			}
		}
		// The errors that name a fact of the list are the same values.
		for name, p := range map[string][2]error{
			"ErrKeysFull":      {ErrKeysFull, seatkeys.ErrKeysFull},
			"ErrKeyExists":     {ErrKeyExists, seatkeys.ErrKeyExists},
			"ErrKeyUnknown":    {ErrKeyUnknown, seatkeys.ErrKeyUnknown},
			"ErrHeadBehind":    {ErrHeadBehind, seatkeys.ErrHeadBehind},
			"ErrNoKeys":        {ErrNoKeys, seatkeys.ErrNoKeys},
			"ErrEnrolled":      {ErrEnrolled, seatkeys.ErrEnrolled},
			"ErrOwnerRecovery": {ErrOwnerRecovery, seatkeys.ErrOwnerRecovery},
		} {
			if p[0] != p[1] {
				t.Errorf("%s is not seatkeys's value", name)
			}
		}
		// The five of the store are the store's own.
		for name, p := range map[string][2]error{
			"ErrLocked":     {ErrLocked, seatkeys.ErrLocked},
			"ErrNotPrivate": {ErrNotPrivate, seatkeys.ErrNotPrivate},
			"ErrDamaged":    {ErrDamaged, seatkeys.ErrDamaged},
			"ErrClosed":     {ErrClosed, seatkeys.ErrClosed},
			"ErrUncertain":  {ErrUncertain, seatkeys.ErrUncertain},
		} {
			if p[0] == p[1] || errors.Is(p[0], p[1]) || errors.Is(p[1], p[0]) {
				t.Errorf("%s of the store is seatkeys's", name)
			}
		}
		for _, id := range [][]byte{nil, {0}, []byte("a credential id of some length"), aKey(3).CredentialID} {
			if got, want := KeyDisplayID(id), seatkeys.KeyDisplayID(id); got != want {
				t.Errorf("KeyDisplayID(%q) is %q, seatkeys's is %q", id, got, want)
			}
		}
	})

	t.Run("SameFileBothWays", func(t *testing.T) {
		// Written through the wrapper, opened through seatkeys.
		viaWrapper := newKeyPath(t)
		w := mustOpenKeys(t, viaWrapper)
		mustAdd(t, w, 1)
		claimed := aKey(2)
		claimed.Principal = "desk-one"
		if _, err := w.AddKey(claimed); err != nil {
			t.Fatal(err)
		}
		if err := w.RaiseCounter(KeyDisplayID(aKey(1).CredentialID), 5, base); err != nil {
			t.Fatal(err)
		}
		want := mustKeys(t, w)
		mustClose2(t, w)
		s, err := seatkeys.OpenKeys(viaWrapper)
		if err != nil {
			t.Fatalf("seatkeys.OpenKeys: %v", err)
		}
		got, err := s.Keys()
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("seatkeys reads %+v, %v; the wrapper wrote %+v", got, err, want)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}

		// Written through seatkeys, opened through the wrapper.
		viaKeys := filepath.Join(t.TempDir(), "private")
		if err := os.Mkdir(viaKeys, 0o700); err != nil {
			t.Fatal(err)
		}
		viaKeys = filepath.Join(viaKeys, KeysFileName)
		s, err = seatkeys.OpenKeys(viaKeys)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddKey(aKey(1)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddKey(aKey(2)); err != nil {
			t.Fatal(err)
		}
		if err := s.RevokeKeys([]string{KeyDisplayID(aKey(2).CredentialID)}, base); err != nil {
			t.Fatal(err)
		}
		wantKeys, err := s.Keys()
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		w = mustOpenKeys(t, viaKeys)
		if got := mustKeys(t, w); !reflect.DeepEqual(got, wantKeys) {
			t.Errorf("the wrapper reads %+v; seatkeys wrote %+v", got, wantKeys)
		}
		mustClose2(t, w)

		// VerifyKeys of the two packages read the same snapshots.
		for _, path := range []string{viaWrapper, viaKeys} {
			a, errA := VerifyKeys(path)
			b, errB := seatkeys.VerifyKeys(path)
			if errA != nil || errB != nil || !reflect.DeepEqual(a, b) || a.Records == 0 {
				t.Errorf("VerifyKeys of %s: %+v, %v and %+v, %v", filepath.Base(filepath.Dir(path)), a, errA, b, errB)
			}
		}
	})
}
