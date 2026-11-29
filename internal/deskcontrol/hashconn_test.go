package deskcontrol

import (
	"encoding/hex"
	"strings"
	"testing"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/clientapi"
)

// One hash of a desk connection: the card's desk.conn.hash is the hex of the
// hash that an attach ticket binds, and so is the same on both sides.
func TestHashConnIsTheTicketsConnHash(t *testing.T) {
	var id ConnID
	for i := range id {
		id[i] = byte(i + 1)
	}
	// The vector is computed in clientapi's test as well, from the domain
	// string; a change to either hash breaks both.
	const want = "c65bacfabbcef71d9eafef53c8ddfd9467481329ee1eb08cf36a14bc03ab465b"
	if got := HashConn(id); got != want {
		t.Fatalf("HashConn = %s, want %s", got, want)
	}
	h := clientapi.ConnID(id).Hash()
	if got := HashConn(id); got != hex.EncodeToString(h[:]) {
		t.Fatalf("HashConn %s is not the hex of the ticket's hash %x", got, h)
	}
	if got := HashConn(id); got != strings.ToLower(got) || len(got) != 64 {
		t.Fatalf("HashConn is not 64 lower-case hex digits: %q", got)
	}
	// The card carries it as its connection hash, which the card checks.
	c := controlcard.Conn{Hash: HashConn(id), Nonce: strings.Repeat("a", 16), Opened: "2026-01-01T00:00:00Z", Count: 1}
	if c.Hash != want {
		t.Fatalf("card hash %s", c.Hash)
	}
}

// One launch-ID grammar: what a ticket may name is what every desk call
// accepts, and the reverse.
func TestLaunchIDGrammarAgreesWithClientapi(t *testing.T) {
	for _, s := range []string{"", "L1", "a b", " ", "a\tb", "!~", "\x7f", "a\x7fb", "café", "\x20", strings.Repeat("x", 256), strings.Repeat("x", 257)} {
		_, err := clientapi.DecodeAttachIssue([]byte(`{"v":1,"launch":` + jsonQuote(s) + `,"mode":"viewer"}`))
		if want := validID(s, false); (err == nil) != want {
			t.Errorf("launch %q: clientapi accepts=%v, deskcontrol accepts=%v", s, err == nil, want)
		}
	}
}

func jsonQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c < 0x20 || c == 0x7f:
			b.WriteString(`\u00`)
			b.WriteString(hex.EncodeToString([]byte{c}))
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}
