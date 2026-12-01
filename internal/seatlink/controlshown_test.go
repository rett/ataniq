package seatlink

import (
	"bytes"
	"strings"
	"testing"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/record"
)

// TestShownControl: the accessor of the bytes the link showed. It is
// socket-free: the Daemon value is built here and its memory filled.
func TestShownControl(t *testing.T) {
	gate := strings.Repeat("e", 64)
	shown := func(t *testing.T) (*Daemon, controlcard.Card, string) {
		t.Helper()
		c := mkStart(gate)
		digest, err := controlcard.Digest(c)
		if err != nil {
			t.Fatal(err)
		}
		d := &Daemon{}
		d.rememberControl(c.ID, shownControl{card: c, digest: digest})
		return d, c, digest
	}
	t.Run("CanonicalBytesAtDigest", func(t *testing.T) {
		d, c, digest := shown(t)
		got, ok := d.ShownControlBytes(c.ID, digest)
		if !ok {
			t.Fatal("the shown card's bytes were not returned")
		}
		want, err := controlcard.Encode(c)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) || record.Digest(got) != digest {
			t.Errorf("the bytes are not the card's canonical bytes at the digest asked")
		}
	})
	t.Run("OtherDigestOrUnknownNone", func(t *testing.T) {
		d, c, digest := shown(t)
		other := strings.Repeat("0", 64)
		for name, tc := range map[string]struct{ id, sha string }{
			"another digest":    {c.ID, other},
			"an empty digest":   {c.ID, ""},
			"a short digest":    {c.ID, digest[:63]},
			"an upper-case one": {c.ID, strings.ToUpper(digest)},
			"an unknown id":     {"cc-other-0001", digest},
			"a Qargi id":        {"ap-start-0001", digest},
			"an empty id":       {"", digest},
		} {
			if b, ok := d.ShownControlBytes(tc.id, tc.sha); ok || b != nil {
				t.Errorf("%s: got %d bytes, %v", name, len(b), ok)
			}
		}
		// A digest that is not the remembered card's own is refused even
		// when the memory holds it: the memory is the link's, not trusted.
		d.rememberControl(c.ID, shownControl{card: c, digest: other})
		if b, ok := d.ShownControlBytes(c.ID, other); ok || b != nil {
			t.Errorf("a remembered digest that is not the card's own was answered")
		}
	})
	t.Run("ReturnsACopy", func(t *testing.T) {
		d, c, digest := shown(t)
		first, ok := d.ShownControlBytes(c.ID, digest)
		if !ok {
			t.Fatal("no bytes")
		}
		want := append([]byte{}, first...)
		for i := range first {
			first[i] = 'x'
		}
		second, ok := d.ShownControlBytes(c.ID, digest)
		if !ok || !bytes.Equal(second, want) {
			t.Errorf("a changed slice changed a later answer")
		}
	})
}
