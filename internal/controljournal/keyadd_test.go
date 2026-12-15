package controljournal

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func keyAddRecord(reason string) Record {
	r := Record{N: 3, At: testAt, Kind: KindKeyAdd, CardID: "cc-add-1", Reason: reason}
	switch reason {
	case "raised":
		r.CardDigest, r.Principal = hex64b, "seat-owner"
		r.NewKeyID, r.CredentialSHA256, r.KeySHA256 = hex64a[:16], hex64a, hex32a+hex32b
	case "approved", "denied":
		r.SeatKeyID, r.DecisionDigest, r.AssertionDigest = hex32b[:16], hex64a, hex64b
	}
	return r
}

func TestKeyAddRecords(t *testing.T) {
	for _, reason := range []string{"raised", "approved", "denied", "applied", "expired", "withdrawn", "void"} {
		t.Run(reason, func(t *testing.T) {
			r := keyAddRecord(reason)
			line := mustEncode(t, r)
			got, err := Decode([]byte(line))
			if err != nil || !reflect.DeepEqual(got, r) {
				t.Fatalf("round trip %s: %+v, %v", line, got, err)
			}
			if _, err := decode([]byte(line), true); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("legacy replay accepted key-add: %v", err)
			}
			want := []string{"card_id", "reason"}
			switch reason {
			case "raised":
				want = append(want, "card_digest", "new_key_id", "credential_sha256", "key_sha256")
			case "approved", "denied":
				want = append(want, "seat_key_id", "decision_digest", "assertion_digest")
			}
			for _, key := range want {
				before, rest, found := strings.Cut(line, `,"`+key+`":"`)
				if !found {
					t.Fatalf("missing %s in %s", key, line)
				}
				_, after, _ := strings.Cut(rest, `"`)
				if _, err := Decode([]byte(before + after)); !errors.Is(err, ErrCorrupt) {
					t.Errorf("missing %s accepted: %v", key, err)
				}
			}
			if reason == "raised" {
				want = append(want, "principal")
				empty := strings.Replace(line, `"principal":"seat-owner"`, `"principal":""`, 1)
				if _, err := Decode([]byte(empty)); !errors.Is(err, ErrCorrupt) {
					t.Errorf("explicit empty principal accepted: %v", err)
				}
				r.Principal = ""
				unbound := strings.Replace(line, `,"principal":"seat-owner"`, "", 1)
				if got, err := Decode([]byte(unbound)); err != nil || !reflect.DeepEqual(got, r) || mustEncode(t, r) != unbound {
					t.Errorf("unbound owner: %+v, %v", got, err)
				}
			} else {
				r.Principal = "seat-owner"
				if _, err := Encode(r); !errors.Is(err, ErrInvalid) {
					t.Errorf("principal accepted on %s: %v", reason, err)
				}
			}
			want = append(want, "n", "kind", "at")
			slices.Sort(want)
			if keys := keysOf(t, line); !slices.Equal(keys, want) {
				t.Fatalf("keys %v, want %v", keys, want)
			}
		})
	}
}

func TestKeyAddFieldRules(t *testing.T) {
	for name, change := range map[string]func(*Record){
		"wrong card":     func(r *Record) { r.CardID = "ap-1" },
		"empty card":     func(r *Record) { r.CardID = "cc-" },
		"long card":      func(r *Record) { r.CardID = "cc-" + strings.Repeat("a", 49) },
		"principal":      func(r *Record) { r.Principal = "seat:owner" },
		"long principal": func(r *Record) { r.Principal = strings.Repeat("a", 65) },
		"wrong id":       func(r *Record) { r.NewKeyID = hex64b[:16] },
		"short id":       func(r *Record) { r.NewKeyID = hex64a[:15] },
		"credential":     func(r *Record) { r.CredentialSHA256 = hex64a[:63] },
		"public key":     func(r *Record) { r.KeySHA256 = strings.ToUpper(hex64b) },
		"desk field":     func(r *Record) { r.DeskSeq = 1 },
		"signer":         func(r *Record) { r.SeatKeyID = hex32a[:16] },
		"root reason":    func(r *Record) { r.RootReason = "no" },
	} {
		r := keyAddRecord("raised")
		change(&r)
		if _, err := Encode(r); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
	if _, err := Encode(keyAddRecord("uncertain")); !errors.Is(err, ErrInvalid) {
		t.Errorf("accepted uncertain as a journal reason: %v", err)
	}
	for _, r := range []Record{keyAddRecord("approved"), keyAddRecord("applied"), sample(KindClosed, 3)} {
		r.NewKeyID = hex64a[:16]
		r.CredentialSHA256 = hex64a
		if _, err := Encode(r); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted %+v: %v", r, err)
		}
	}
}
