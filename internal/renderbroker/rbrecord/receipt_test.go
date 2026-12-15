package rbrecord

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbsig"
)

type vectorSigner struct {
	id      string
	public  ed25519.PublicKey
	private ed25519.PrivateKey
	calls   int
}

func (s *vectorSigner) KeyID() string { return s.id }

func (s *vectorSigner) Sign(message []byte) (rbsig.EdSignature, error) {
	s.calls++
	return rbsig.SignEd25519(s.private, message)
}

func brokerSigner(t *testing.T) *vectorSigner {
	t.Helper()
	wire, err := os.ReadFile(filepath.Join(vectorDir, "common", "keys.json"))
	if err != nil {
		t.Fatal(err)
	}
	var keys struct {
		Ed25519 struct {
			Keys struct {
				Broker struct {
					KeyID   string `json:"key_id"`
					SeedHex string `json:"seed_hex"`
					Public  string `json:"public"`
				}
			}
		}
	}
	if err := json.Unmarshal(wire, &keys); err != nil {
		t.Fatal(err)
	}
	k := keys.Ed25519.Keys.Broker
	seed, err := hex.DecodeString(k.SeedHex)
	if err != nil || len(seed) != ed25519.SeedSize {
		t.Fatal("invalid vector broker seed")
	}
	public, err := base64.StdEncoding.DecodeString(k.Public)
	if err != nil {
		t.Fatal(err)
	}
	return &vectorSigner{id: k.KeyID, public: public, private: ed25519.NewKeyFromSeed(seed)}
}

// Start every mutation from a broker answer that already passes the table.
// Keep the wire examples so each subtest gets fresh nested objects.
func receiptBaselines(t *testing.T) map[string][]byte {
	t.Helper()
	baselines := make(map[string][]byte)
	eachVector(t, func(e example) {
		if e.format != "render-receipt/1" || !strings.HasPrefix(e.path, "$.expected.answers[") {
			return
		}
		var fields struct{ Kind, Status string }
		if err := json.Unmarshal(e.wire, &fields); err != nil {
			t.Fatal(err)
		}
		key := fields.Kind
		if fields.Status != "" {
			key += "/" + fields.Status
		}
		if baselines[key] == nil {
			baselines[key] = e.wire
		}
	})
	return baselines
}

func TestReceiptInvariants(t *testing.T) {
	baselines := receiptBaselines(t)
	signer := brokerSigner(t)
	type mutation struct {
		baseline  string
		breakRule func(*Receipt)
	}
	for _, row := range []struct {
		name      string
		mutations []mutation
	}{
		{"stop", []mutation{{"stop", func(r *Receipt) { r.StopDetail = nil }}}},
		{"attempt", []mutation{{"attempt/settled", func(r *Receipt) { r.AttemptID = nil }}}},
		{"refused-or-unsupported", []mutation{
			{"attempt/refused", func(r *Receipt) { r.Units.Settled = 1 }},
			{"attempt/unsupported", func(r *Receipt) { r.Code = nil }},
		}},
		{"uncertain", []mutation{
			{"attempt/uncertain", func(r *Receipt) { r.Units.Derived = nil }},
			{"attempt/uncertain", func(r *Receipt) { r.Code, r.Delivery = new(UsageUnreadable), nil }},
			{"attempt/uncertain", func(r *Receipt) { r.Code, r.Delivery = new(ProviderTimeout), new("none") }},
		}},
		{"settled", []mutation{{"attempt/settled", func(r *Receipt) { r.Provider = nil }}}},
		{"reconcile-with-attempt", []mutation{{"reconcile/settled", func(r *Receipt) { r.Delivery = nil }}}},
		{"reconcile-without-attempt", []mutation{{"reconcile", func(r *Receipt) { r.OwnerRecordSHA256 = nil }}}},
		{"any-kind", []mutation{
			{"attempt/settled", func(r *Receipt) { r.Code = new(OwnerReconciled) }},
			{"attempt/settled", func(r *Receipt) { r.Code = new(OwnerReopened) }},
			{"attempt/settled", func(r *Receipt) { r.Code = new(OwnerReleased) }},
			{"attempt/settled", func(r *Receipt) { r.Code = new(ReceiptCapReached) }},
		}},
		{"release", []mutation{{"release", func(r *Receipt) { r.IntentID = new(Identifier("intent")) }}}},
		{"named-attempt", []mutation{{"reconcile/settled", func(r *Receipt) { r.Request = nil }}}},
	} {
		t.Run(row.name, func(t *testing.T) {
			for _, tc := range row.mutations {
				rec, err := Decode(baselines[tc.baseline])
				if err != nil {
					t.Fatalf("baseline %s: %v", tc.baseline, err)
				}
				r := rec.(*Receipt)
				if _, err := NewReceipt(signer, r.BrokerVersion, *r); err != nil {
					t.Fatalf("valid %s: %v", tc.baseline, err)
				}
				tc.breakRule(r)
				if _, err := Encode(r); err != nil {
					t.Fatalf("mutation also breaks wire schema: %v", err)
				}
				calls := signer.calls
				wire, err := NewReceipt(signer, r.BrokerVersion, *r)
				if wire != nil || err == nil || err.Error() != "receipt invariant: "+row.name || signer.calls != calls {
					t.Fatalf("want refusal before signing for %s, got %s, %v", row.name, wire, err)
				}
			}
		})
	}
}

func TestReceiptVectors(t *testing.T) {
	signer := brokerSigner(t)
	eachVector(t, func(e example) {
		if e.format != "render-receipt/1" {
			return
		}
		t.Run(e.file+"/"+e.path, func(t *testing.T) {
			rec, err := Decode(e.wire)
			if malformedExample(e) {
				if !errors.Is(err, rbjson.ErrMalformed) {
					t.Fatalf("want malformed wire record, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			r := *rec.(*Receipt)
			version := r.BrokerVersion
			r.Format, r.BrokerVersion, r.Signature = "", "", rbsig.EdSignature{}
			wire, err := NewReceipt(signer, version, r)
			// The common receipt-forged vector changed reserved from one
			// to zero after signing, breaking the uncertain row as well.
			if e.file == "signatures.json" && e.path == "$.checks[3].record" {
				if wire != nil || err == nil || err.Error() != "receipt invariant: uncertain" {
					t.Fatalf("want refusal for forged reservation, got %s, %v", wire, err)
				}
				return
			}
			if e.file == "q13-malformed-receipts.json" && strings.HasSuffix(e.path, ".inputs.stream[0]") {
				if err == nil || wire != nil {
					t.Fatal("emitted malformed q13 receipt")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			forged := e.file == "q07-bad-signature.json" && e.path == "$.inputs.stream[0]"
			checkSignedVector(t, signer.public, wire, e.wire, forged)
		})
	})
}

func TestReceiptConstructionErrors(t *testing.T) {
	rec, err := Decode(receiptBaselines(t)["attempt/settled"])
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*Receipt, *vectorSigner)
	}{
		{"missing-previous", func(r *Receipt, _ *vectorSigner) { r.Sequence, r.PreviousSHA256 = 2, nil }},
		{"unexpected-previous", func(r *Receipt, _ *vectorSigner) { r.Sequence, r.PreviousSHA256 = 1, &r.Envelope.SHA256 }},
		{"invalid-wire-field", func(r *Receipt, _ *vectorSigner) { r.Time = "yesterday" }},
		{"signer-error", func(_ *Receipt, s *vectorSigner) { s.private = nil }},
		{"key-id-mismatch", func(_ *Receipt, s *vectorSigner) {
			other := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
			s.private = other
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := brokerSigner(t)
			r := *rec.(*Receipt)
			tc.change(&r, s)
			if wire, err := NewReceipt(s, r.BrokerVersion, r); err == nil || wire != nil {
				t.Fatalf("want construction error, got %s, %v", wire, err)
			}
		})
	}
}

func TestRegistration(t *testing.T) {
	signer := brokerSigner(t)
	eachVector(t, func(e example) {
		if e.format != "render-registration/1" {
			return
		}
		t.Run(e.file+"/"+e.path, func(t *testing.T) {
			rec, err := Decode(e.wire)
			if err != nil {
				t.Fatal(err)
			}
			r := *rec.(*Registration)
			r.Format, r.BrokerKeyID, r.Signature = "", "", rbsig.EdSignature{}
			wire, err := NewRegistration(signer, r)
			if err != nil {
				t.Fatal(err)
			}
			checkSignedVector(t, signer.public, wire, e.wire, false)
		})
	})
	if signer.calls == 0 {
		t.Fatal("no registration vectors")
	}
}

func checkSignedVector(t *testing.T, pub ed25519.PublicKey, wire, fixture []byte, forged bool) {
	t.Helper()
	message, err := rbjson.RecordBytes(wire)
	if err != nil {
		t.Fatal(err)
	}
	var emitted, original struct{ Signature rbsig.EdSignature }
	if err := json.Unmarshal(wire, &emitted); err != nil {
		t.Fatal(err)
	}
	if err := rbsig.VerifyEd25519(pub, message, emitted.Signature); err != nil {
		t.Fatalf("emitted signature: %v", err)
	}
	if forged {
		// Q07 tampers with the record after signing. Reconstruct the same
		// unsigned fields and require a fresh, valid signature.
		if err := json.Unmarshal(fixture, &original); err != nil {
			t.Fatal(err)
		}
		want, err := rbjson.RecordBytes(fixture)
		if err != nil || !bytes.Equal(message, want) || rbsig.VerifyEd25519(pub, want, original.Signature) == nil {
			t.Fatalf("expected the original forgery with only its signature replaced: %v", err)
		}
		return
	}
	want, err := rbjson.Canonicalize(fixture)
	if err != nil || !bytes.Equal(wire, want) {
		t.Fatalf("signed bytes differ from vector: %v\ngot %s\nwant %s", err, wire, want)
	}
}
