package seatkeys

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// goldenDir holds the golden files of the file's bytes. They were made from the
// code as it was in package ownerjournal, before the file moved here, and are
// never changed: a change of a byte they hold is a change of the file format.
const goldenDir = "testdata/owner"

// goldenAt is a fixed time, n minutes after the first.
func goldenAt(n int) time.Time {
	return time.Date(2026, 11, 20, 14, n, 0, 0, time.UTC)
}

// goldenAAGUID is a fixed non-zero AAGUID.
var goldenAAGUID = [16]byte{0x10, 0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18, 0x19, 0x1a, 0x1b, 0x1c, 0x1d, 0x1e, 0x1f}

// goldenKey is the credential of the number n, made of fixed patterns.
func goldenKey(n int) NewKey {
	return NewKey{
		CredentialID: bytes.Repeat([]byte{byte(n), 0x41, 0x42, 0x43}, 6),
		PublicKey:    bytes.Repeat([]byte{byte(n), 0x30, 0x31}, 30),
		Kind:         "passkey",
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
	claimed.AAGUID = goldenAAGUID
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

func goldenBytes(t *testing.T) (log, head []byte) {
	t.Helper()
	return fileBytes(t, filepath.Join(goldenDir, KeysFileName)), fileBytes(t, filepath.Join(goldenDir, KeysHeadFileName))
}

// listFrom puts the bytes of a list and of its head (a nil head is no head
// file) into a new private folder and returns the path of the list.
func listFrom(t *testing.T, log, head []byte) string {
	t.Helper()
	path := newKeyPath(t)
	if err := os.WriteFile(path, log, 0o600); err != nil {
		t.Fatal(err)
	}
	if head != nil {
		if err := os.WriteFile(headPathOf(path), head, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

// goldenKeys is the list the sequence makes, as Keys returns it.
func goldenKeys() []StoredKey {
	stored := func(n int, kind string) StoredKey {
		k := goldenKey(n)
		return StoredKey{Class: ClassOwner, ID: KeyDisplayID(k.CredentialID), CredentialID: k.CredentialID, PublicKey: k.PublicKey, Kind: kind, PairedAt: k.PairedAt, Words: k.Words}
	}
	one := stored(1, "passkey")
	one.Revoked, one.RevokedAt = true, goldenAt(12)
	two := stored(2, "vault-passkey")
	two.AAGUID, two.BackupEligible, two.BackupState, two.Counter = goldenAAGUID, true, true, 9
	three := stored(3, "passkey")
	three.Principal, three.Revoked, three.RevokedAt = "desk-one", true, goldenAt(13)
	four := stored(4, "passkey")
	four.Revoked, four.RevokedAt = true, goldenAt(13)
	return []StoredKey{one, two, three, four}
}

// logLines splits the file of a list into its lines, each with its line feed.
func logLines(t *testing.T, data []byte) [][]byte {
	t.Helper()
	if len(data) == 0 || data[len(data)-1] != '\n' {
		t.Fatalf("the file does not end with a line feed")
	}
	return bytes.SplitAfter(data[:len(data)-1], []byte("\n"))
}

// headFields returns the number of records and the digest the head says.
func headFields(t *testing.T, head []byte) (int, string) {
	t.Helper()
	f := strings.Fields(string(head))
	if len(f) != 4 || f[0]+" "+f[1] != keysHeadHeader {
		t.Fatalf("the head is %q", head)
	}
	n, err := strconv.Atoi(f[2])
	if err != nil {
		t.Fatal(err)
	}
	return n, f[3]
}

func TestSeatKeys(t *testing.T) {
	t.Run("GoldenFileBytes", func(t *testing.T) {
		wantLog, wantHead := goldenBytes(t)
		path := newKeyPath(t)
		goldenSequence(t, path)
		if got := fileBytes(t, path); !bytes.Equal(got, wantLog) {
			t.Errorf("keys.log differs from the golden file:\nhave %q\nwant %q", got, wantLog)
		}
		if got := fileBytes(t, headPathOf(path)); !bytes.Equal(got, wantHead) {
			t.Errorf("keys.head differs from the golden file:\nhave %q\nwant %q", got, wantHead)
		}

		// A copy of the golden opens, and holds the list the sequence made.
		copied := listFrom(t, wantLog, wantHead)
		k := mustOpenKeys(t, copied)
		if got, want := mustKeys(t, k), goldenKeys(); !reflect.DeepEqual(got, want) {
			t.Errorf("the keys of the golden list:\nhave %+v\nwant %+v", got, want)
		}
		mustClose2(t, k)
		if got := fileBytes(t, copied); !bytes.Equal(got, wantLog) {
			t.Error("opening the golden list changed its file")
		}
		if got := fileBytes(t, headPathOf(copied)); !bytes.Equal(got, wantHead) {
			t.Error("opening the golden list changed its head")
		}
		snap, err := VerifyKeys(copied)
		if err != nil {
			t.Fatalf("VerifyKeys of the golden list: %v", err)
		}
		if !bytes.Equal(snap.Data, wantLog) || !bytes.Equal(snap.Head, wantHead) || snap.Records != 9 {
			t.Errorf("the snapshot: %d bytes, head %q, %d records", len(snap.Data), snap.Head, snap.Records)
		}
	})

	t.Run("ReplayRefusesDamage", func(t *testing.T) {
		goldLog, goldHead := goldenBytes(t)
		lines := func() [][]byte {
			l := logLines(t, goldLog)
			if len(l) != 10 {
				t.Fatalf("the golden list has %d lines, want a header and 9 records", len(l))
			}
			out := make([][]byte, len(l))
			for i := range l {
				out[i] = append([]byte(nil), l[i]...)
			}
			return out
		}
		join := func(l [][]byte) []byte { return bytes.Join(l, nil) }
		// flipHex changes the hexadecimal digit at i to another one.
		flipHex := func(b []byte, i int) []byte {
			c := append([]byte(nil), b...)
			if c[i] == '0' {
				c[i] = '1'
			} else {
				c[i] = '0'
			}
			return c
		}
		// A record whose chain is recomputed so that it holds, and that the rules
		// refuse: the revocation of an id that is not on the list.
		lawless := func() ([]byte, []byte) {
			_, digest := headFields(t, goldHead)
			var prev [32]byte
			raw, err := hex.DecodeString(digest)
			if err != nil || len(raw) != len(prev) {
				t.Fatalf("the golden head's digest: %v", err)
			}
			copy(prev[:], raw)
			line, sum, err := encodeKeyRecord(prev, keyRecord{Seq: 10, Type: keyRevoked, At: "2026-11-20T14:20:00Z", ID: "0123456789abcdef"})
			if err != nil {
				t.Fatal(err)
			}
			head := fmt.Sprintf("%s %d %s\n", keysHeadHeader, 10, hex.EncodeToString(sum[:]))
			return append(append([]byte(nil), goldLog...), line...), []byte(head)
		}
		cases := []struct {
			name string
			make func() (log, head []byte)
		}{
			{"a flipped hex digit of a digest", func() ([]byte, []byte) {
				l := lines()
				l[3] = flipHex(l[3], 5)
				return join(l), goldHead
			}},
			{"a flipped byte inside a record", func() ([]byte, []byte) {
				l := lines()
				l[2] = append([]byte(nil), l[2]...)
				l[2][90] ^= 0x01
				return join(l), goldHead
			}},
			{"a deleted middle record", func() ([]byte, []byte) {
				l := lines()
				return join(append(l[:5:5], l[6:]...)), goldHead
			}},
			{"two records swapped", func() ([]byte, []byte) {
				l := lines()
				l[4], l[5] = l[5], l[4]
				return join(l), goldHead
			}},
			{"a cut last record with no newline", func() ([]byte, []byte) {
				return goldLog[:len(goldLog)-15], goldHead
			}},
			{"an appended line that does not chain", func() ([]byte, []byte) {
				extra := strings.Repeat("0", 64) + ` {"at":"2026-11-20T14:20:00Z","id":"0123456789abcdef","seq":10,"type":"revoked"}` + "\n"
				return append(append([]byte(nil), goldLog...), extra...), goldHead
			}},
			{"the header changed to version 2", func() ([]byte, []byte) {
				l := lines()
				l[0] = []byte("ataniq-ownerkeys 2\n")
				return join(l), goldHead
			}},
			{"a head that counts one record more than the file", func() ([]byte, []byte) {
				_, digest := headFields(t, goldHead)
				return goldLog, []byte(fmt.Sprintf("%s %d %s\n", keysHeadHeader, 10, digest))
			}},
			{"a head with a changed digest", func() ([]byte, []byte) {
				n, digest := headFields(t, goldHead)
				return goldLog, []byte(fmt.Sprintf("%s %d %s\n", keysHeadHeader, n, string(flipHex([]byte(digest), 7))))
			}},
			{"a missing head while the list has records", func() ([]byte, []byte) {
				return goldLog, nil
			}},
			{"a record that chains and breaks the rules", lawless},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				log, head := c.make()
				path := listFrom(t, log, head)
				for _, open := range []struct {
					name string
					call func() error
				}{
					{"OpenKeys", func() error {
						k, err := OpenKeys(path)
						if err == nil {
							k.Close()
						}
						return err
					}},
					{"VerifyKeys", func() error { _, err := VerifyKeys(path); return err }},
				} {
					err := open.call()
					if err == nil {
						t.Fatalf("%s took the damaged list", open.name)
					}
					if !errors.Is(err, ErrDamaged) {
						t.Errorf("%s refused with %v, want %v", open.name, err, ErrDamaged)
					}
					if got := fileBytes(t, path); !bytes.Equal(got, log) {
						t.Errorf("%s changed keys.log", open.name)
					}
					if head == nil {
						if _, err := os.Lstat(headPathOf(path)); !errors.Is(err, os.ErrNotExist) {
							t.Errorf("%s made a head for a damaged list: %v", open.name, err)
						}
					} else if got := fileBytes(t, headPathOf(path)); !bytes.Equal(got, head) {
						t.Errorf("%s changed keys.head", open.name)
					}
					// Nothing was left locked.
					f, err := os.OpenFile(path, os.O_RDWR, 0)
					if err != nil {
						t.Fatal(err)
					}
					if err := flock(f); err != nil {
						t.Errorf("after %s the list is locked: %v", open.name, err)
					}
					f.Close()
				}
			})
		}
	})

	t.Run("AppendSyncs", func(t *testing.T) {
		var points []string
		var atRecord, atHead struct {
			log, head []byte
			seen      bool
		}
		onPoint := func(string) {}
		appendHook = func(point string) {
			points = append(points, point)
			onPoint(point)
		}
		t.Cleanup(func() { appendHook = nil })

		path := newKeyPath(t)
		k := mustOpenKeys(t, path)
		one := mustAdd(t, k, 1)
		two := mustAdd(t, k, 2)

		// run makes one call that appends records and checks what the files
		// show at each of the two points.
		run := func(name string, added int, call func() error) {
			t.Helper()
			before := fileBytes(t, path)
			beforeLines := len(logLines(t, before))
			beforeHead := fileBytes(t, headPathOf(path))
			points = nil
			atRecord.seen, atHead.seen = false, false
			onPoint = func(point string) {
				switch point {
				case "record-synced":
					atRecord.log, atRecord.head, atRecord.seen = fileBytes(t, path), fileBytes(t, headPathOf(path)), true
					l := logLines(t, atRecord.log)
					if !bytes.HasPrefix(atRecord.log, before) || len(l) != beforeLines+added {
						t.Errorf("%s: at record-synced keys.log has %d lines, want %d after the old ones", name, len(l), beforeLines+added)
					}
					if !bytes.Equal(atRecord.head, beforeHead) {
						t.Errorf("%s: at record-synced keys.head is %q, want the earlier %q", name, atRecord.head, beforeHead)
					}
				case "head-synced":
					atHead.log, atHead.head, atHead.seen = fileBytes(t, path), fileBytes(t, headPathOf(path)), true
					l := logLines(t, atHead.log)
					n, digest := headFields(t, atHead.head)
					last := strings.Fields(string(l[len(l)-1]))[0]
					if !bytes.Equal(atHead.log, atRecord.log) || n != len(l)-1 || digest != last {
						t.Errorf("%s: at head-synced keys.head is %q, want %d records and the last digest %s", name, atHead.head, len(l)-1, last)
					}
				default:
					t.Errorf("%s: the point %q", name, point)
				}
			}
			if err := call(); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if !reflect.DeepEqual(points, []string{"record-synced", "head-synced"}) {
				t.Fatalf("%s: the points seen are %v, want record-synced and head-synced", name, points)
			}

			live := mustKeys(t, k)
			// The crash after the record and before the head: VerifyKeys refuses the
			// copy, and OpenKeys makes the head right.
			crashed := listFrom(t, atRecord.log, atRecord.head)
			if _, err := VerifyKeys(crashed); !errors.Is(err, ErrHeadBehind) {
				t.Errorf("%s: VerifyKeys of the copy at record-synced: %v, want %v", name, err, ErrHeadBehind)
			}
			c := mustOpenKeys(t, crashed)
			if got := mustKeys(t, c); !reflect.DeepEqual(got, live) {
				t.Errorf("%s: the copy at record-synced opens as %+v, want %+v", name, got, live)
			}
			mustClose2(t, c)
			if got := fileBytes(t, headPathOf(crashed)); !bytes.Equal(got, atHead.head) {
				t.Errorf("%s: the head made by OpenKeys is %q, want %q", name, got, atHead.head)
			}
			if _, err := VerifyKeys(crashed); err != nil {
				t.Errorf("%s: VerifyKeys of the copy after OpenKeys: %v", name, err)
			}
			// The crash after the head: the copy is whole.
			if _, err := VerifyKeys(listFrom(t, atHead.log, atHead.head)); err != nil {
				t.Errorf("%s: VerifyKeys of the copy at head-synced: %v", name, err)
			}
		}

		run("AddKey", 1, func() error { _, err := k.AddKey(aKey(3)); return err })
		run("RevokeKeys of two ids", 2, func() error { return k.RevokeKeys([]string{one.ID, two.ID}, base.Add(time.Hour)) })
		run("AppendRejected", 1, func() error {
			return k.AppendRejected(RejectedPairing{ID: KeyDisplayID(aKey(9).CredentialID), Words: keyWords, At: base})
		})
		run("RaiseCounter", 1, func() error { return k.RaiseCounter(KeyDisplayID(aKey(3).CredentialID), 6, base) })

		// A call refused before any write never reaches the hook.
		points = nil
		onPoint = func(string) {}
		before, beforeHead := fileBytes(t, path), fileBytes(t, headPathOf(path))
		bad := aKey(4)
		bad.Kind = "Not A Kind"
		for name, err := range map[string]error{
			"an existing key":              func() error { _, err := k.AddKey(aKey(3)); return err }(),
			"a bad key":                    func() error { _, err := k.AddKey(bad); return err }(),
			"a counter that is not higher": k.RaiseCounter(KeyDisplayID(aKey(3).CredentialID), 6, base),
			"a revoke of an unknown id":    k.RevokeKeys([]string{KeyDisplayID(aKey(8).CredentialID)}, base),
		} {
			switch name {
			case "an existing key":
				if !errors.Is(err, ErrKeyExists) {
					t.Errorf("%s: %v", name, err)
				}
			case "a bad key", "a revoke of an unknown id":
				if err == nil {
					t.Errorf("%s: no error", name)
				}
			case "a counter that is not higher":
				if err != nil {
					t.Errorf("%s: %v", name, err)
				}
			}
		}
		if len(points) != 0 {
			t.Errorf("a call refused before any write reached the hook: %v", points)
		}
		if !bytes.Equal(fileBytes(t, path), before) || !bytes.Equal(fileBytes(t, headPathOf(path)), beforeHead) {
			t.Error("a refused call changed the files")
		}
		mustClose2(t, k)
	})
}
