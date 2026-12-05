package seatkeys

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// A credential bound to a principal keeps it across a restart, and a legacy
// credential, bound to none, is written exactly as every earlier build wrote
// it: a record with no "principal" in it.
func TestAKeyKeepsTheirPrincipalAcrossARestart(t *testing.T) {
	path := newKeyPath(t)
	k := mustOpenKeys(t, path)
	legacy := mustAdd(t, k, 1)
	bound := aKey(2)
	bound.Principal = "desk-one"
	stored, err := k.AddKey(bound)
	if err != nil {
		t.Fatal(err)
	}
	if legacy.Principal != "" || stored.Principal != "desk-one" {
		t.Fatalf("principals %q and %q", legacy.Principal, stored.Principal)
	}
	k.Close()
	data := fileBytes(t, path)
	if n := bytes.Count(data, []byte(`"principal"`)); n != 1 {
		t.Fatalf("the file names a principal %d times, want once (the bound key's record)", n)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.Contains(line, `"principal"`) && !strings.Contains(line, `"principal":"desk-one"`) {
			t.Fatalf("a record names a principal that was not set: %s", line)
		}
	}

	k = mustOpenKeys(t, path)
	keys := mustKeys(t, k)
	if len(keys) != 2 || keys[0].Principal != "" || keys[1].Principal != "desk-one" {
		t.Fatalf("keys after a restart: %+v", keys)
	}
	// A revoked credential keeps its principal: the list never forgets whose it was.
	if err := k.RevokeKeys([]string{keys[1].ID}, base.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := mustKeys(t, k)[1]; !got.Revoked || got.Principal != "desk-one" {
		t.Fatalf("a revoked key: %+v", got)
	}
}

func TestAKeyOfAPrincipalThatIsNotOneAWritesNothing(t *testing.T) {
	path := newKeyPath(t)
	k := mustOpenKeys(t, path)
	before := fileBytes(t, path)
	for name, principal := range map[string]string{
		"capitals":        "Desk",
		"a space":         "desk one",
		"a control byte":  "desk\x00",
		"a slash":         "a/b",
		"over 64 bytes":   strings.Repeat("d", 65),
		"a line feed":     "desk\n",
		"not ASCII":       "désk",
		"an underscore":   "desk_one",
		"a period":        "desk.one",
		"a leading space": " desk",
	} {
		n := aKey(3)
		n.Principal = principal
		if _, err := k.AddKey(n); err == nil {
			t.Errorf("AddKey took a principal with %s", name)
		}
	}
	if !bytes.Equal(fileBytes(t, path), before) {
		t.Fatal("a refused credential changed the file")
	}
	n := aKey(3)
	n.Principal = strings.Repeat("d", 64)
	if _, err := k.AddKey(n); err != nil {
		t.Fatalf("a principal of 64 bytes was refused: %v", err)
	}
}

// A principal is the claim of an added record only: any other record that
// carries one is not of the list's form, and so is an added record whose
// principal is not one.
func TestAPrincipalOnAnyRecordButAnAddIsDamage(t *testing.T) {
	n := aKey(1)
	id := KeyDisplayID(n.CredentialID)
	owner := ClassOwner
	add := keyRecord{Class: &owner, Seq: 1, Type: keyAdded, At: "2026-11-20T14:00:00Z", ID: id, Kind: "passkey", CredentialID: n.CredentialID, PublicKey: n.PublicKey, Words: keyWords, Principal: "desk-one"}
	for name, recs := range map[string][]keyRecord{
		"a bad principal on an add":  {func() keyRecord { r := add; r.Principal = "Desk One"; return r }()},
		"a principal on a revoke":    {add, {Seq: 2, Type: keyRevoked, At: "2026-11-20T15:00:00Z", ID: id, Principal: "desk-one"}},
		"a principal on a counter":   {add, {Seq: 2, Type: keyCounter, At: "2026-11-20T15:00:00Z", ID: id, Counter: 4, Principal: "desk-one"}},
		"a principal on a rejection": {{Seq: 1, Type: keyRejected, At: "2026-11-20T14:00:00Z", ID: id, Words: keyWords, Principal: "desk-one"}},
	} {
		t.Run(name, func(t *testing.T) {
			// Show that changing only the principal makes the chain valid.
			valid := append([]keyRecord(nil), recs...)
			last := &valid[len(valid)-1]
			last.Principal = ""
			if last.Type == keyAdded {
				last.Principal = "desk-one"
			}
			mustClose2(t, mustOpenKeys(t, writePrincipalRecords(t, valid)))
			path := writePrincipalRecords(t, recs)
			k, err := OpenKeys(path)
			if err == nil {
				k.Close()
				t.Fatal("opened")
			}
			if !errors.Is(err, ErrDamaged) {
				t.Fatalf("refused with %v, want %v", err, ErrDamaged)
			}
		})
	}
}

func writePrincipalRecords(t *testing.T, recs []keyRecord) string {
	t.Helper()
	path := newKeyPath(t)
	data := []byte(keysHeader + "\n")
	prev := sha256Of([]byte(keysHeader))
	for _, r := range recs {
		line, sum, err := encodeKeyRecord(prev, r)
		if err != nil {
			t.Fatal(err)
		}
		data, prev = append(data, line...), sum
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(headPathOf(path), []byte(fmt.Sprintf("%s %d %s\n", keysHeadHeader, len(recs), hex.EncodeToString(prev[:]))), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
