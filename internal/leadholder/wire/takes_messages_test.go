package wire_test

import (
	"bytes"
	"testing"

	"ataniq/internal/leadholder/wire"
)

// TestStatusTakesMessages holds the optional member of a holder's status that
// says it delivers messages: written only when true, absent meaning no, and a
// present false or null refused, so that a status without it is the bytes an
// earlier build wrote.
func TestStatusTakesMessages(t *testing.T) {
	t.Run("AbsentIsTheEarlierBytes", func(t *testing.T) {
		b := startFixture(t, "status-v1")
		got, err := wire.DecodeResponse(b)
		if err != nil || got.Status == nil || got.Status.TakesMessages {
			t.Fatalf("decode %s: %+v, %v", b, got, err)
		}
		again, err := wire.EncodeResponse(got)
		if err != nil || !bytes.Equal(again, b) {
			t.Fatalf("status-v1.json does not encode to its own bytes: %s (%v)", again, err)
		}
		if bytes.Contains(again, []byte("takes_messages")) {
			t.Fatal("a status that takes no messages names the member")
		}
	})
	t.Run("TrueRoundTrips", func(t *testing.T) {
		for _, start := range []*wire.StartStatus{nil, {Phase: wire.StartReleased}} {
			s := sampleStatus
			s.Start, s.TakesMessages = start, true
			b, err := wire.EncodeResponse(wire.Response{OK: true, Status: &s})
			if err != nil || !bytes.HasSuffix(b, []byte(`,"takes_messages":true}}`)) {
				t.Fatalf("encode: %s, %v", b, err)
			}
			got, err := wire.DecodeResponse(b)
			if err != nil || got.Status == nil || !got.Status.TakesMessages {
				t.Fatalf("decode %s: %+v, %v", b, got, err)
			}
			again, err := wire.EncodeResponse(got)
			if err != nil || !bytes.Equal(again, b) {
				t.Fatalf("not stable: %s then %s (%v)", b, again, err)
			}
		}
	})
	t.Run("FalseOrNullRefused", func(t *testing.T) {
		b := startFixture(t, "status-v1")
		for _, member := range []string{`false`, `null`, `0`, `"true"`, `{}`} {
			p := append(bytes.Clone(b[:len(b)-2]), []byte(`,"takes_messages":`+member+`}}`)...)
			mustRefuse(t, "takes_messages "+member, p)
		}
	})
}
