package rbjson

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

func hexBytes(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCanonicalVectors(t *testing.T) {
	var vectors struct {
		Accept []struct {
			Name, SHA256 string
			Wire         string `json:"wire_hex"`
			Hex          string `json:"canonical_hex"`
			Text         string `json:"canonical_utf8"`
		}
		Reject []struct {
			Name string
			Wire string `json:"wire_hex"`
		}
		Preimages []struct {
			Name, Kind, SHA256 string
			Hex                string `json:"preimage_hex"`
			Value              json.RawMessage
		}
	}
	b, err := os.ReadFile("../testdata/render-broker/vectors/common/canonical-json.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &vectors); err != nil {
		t.Fatal(err)
	}
	for _, tc := range vectors.Accept {
		t.Run(tc.Name, func(t *testing.T) {
			got, err := Canonicalize(hexBytes(t, tc.Wire))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, hexBytes(t, tc.Hex)) || string(got) != tc.Text {
				t.Fatalf("canonical bytes = %x, want %s", got, tc.Hex)
			}
			if digest := ByteDigest(got); digest != tc.SHA256 {
				t.Fatalf("digest = %s, want %s", digest, tc.SHA256)
			}
		})
	}
	for _, tc := range vectors.Reject {
		t.Run(tc.Name, func(t *testing.T) {
			if _, err := Canonicalize(hexBytes(t, tc.Wire)); err != ErrMalformed {
				t.Fatalf("got %v, want MALFORMED", err)
			}
		})
	}
	for _, tc := range vectors.Preimages {
		t.Run(tc.Name, func(t *testing.T) {
			want := hexBytes(t, tc.Hex)
			var preimage []byte
			var digest string
			var err error
			switch tc.Kind {
			case "record":
				preimage, err = RecordBytes(tc.Value)
				if err == nil {
					digest, err = RecordDigest(tc.Value)
				}
			case "body":
				preimage, err = Canonicalize(tc.Value)
				if err == nil {
					digest, err = BodyDigest(tc.Value)
				}
			case "bytes":
				preimage = want
				digest = ByteDigest(preimage)
			default:
				t.Fatalf("unknown digest kind %q", tc.Kind)
			}
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(preimage, want) || digest != tc.SHA256 {
				t.Fatalf("got preimage %x, digest %s; want %x, %s", preimage, digest, want, tc.SHA256)
			}
		})
	}
}
