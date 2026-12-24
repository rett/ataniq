package wire_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"ataniq/internal/leadholder/wire"
)

// TestInterruptRequest holds the interrupt operation: a request carries the
// epoch and at most a command id, any other member is refused, and the answer
// is a bare ok or a refusal.
func TestInterruptRequest(t *testing.T) {
	t.Run("RoundTrip", func(t *testing.T) {
		for want, r := range map[string]wire.Request{
			`{"op":"interrupt","epoch":3}`:                      {Op: wire.OpInterrupt, Epoch: 3},
			`{"op":"interrupt","epoch":3,"command_id":"int-1"}`: {Op: wire.OpInterrupt, Epoch: 3, CommandID: "int-1"},
		} {
			b, err := wire.EncodeRequest(r)
			if err != nil || string(b) != want {
				t.Errorf("encode: %s, %v, want %s", b, err, want)
				continue
			}
			got, err := wire.DecodeRequest(b)
			if err != nil || got != r {
				t.Errorf("decode %s: %+v, %v", b, got, err)
			}
		}
	})
	t.Run("OtherMembersRefusedOnEncode", func(t *testing.T) {
		binding, order := testBinding(), drainOrder()
		for name, r := range map[string]wire.Request{
			"a role":        {Role: wire.RoleViewer},
			"a ticket":      {Ticket: ticket64},
			"a binding":     {Bind: &binding},
			"a drain order": {Drain: &order},
			"a message id":  {MessageID: "m-1"},
			"a text":        {Text: "hi"},
			"a message":     {MessageID: "m-1", Text: "hi"},
		} {
			r.Op, r.Epoch = wire.OpInterrupt, 3
			if b, err := wire.EncodeRequest(r); !errors.Is(err, wire.ErrInvalid) || b != nil {
				t.Errorf("encoded an interrupt with %s: %s, %v", name, b, err)
			}
		}
	})
	t.Run("OtherMembersRefusedOnDecode", func(t *testing.T) {
		for name, member := range map[string]string{
			"a role":        `"role":"viewer"`,
			"a ticket":      `"ticket":"` + ticket64 + `"`,
			"a binding":     bindJSON,
			"a drain order": drainOrderJSON,
			"a message id":  `"message_id":"m-1"`,
			"a text":        `"text":"hi"`,
			"a message":     `"message_id":"m-1","text":"hi"`,
			"a key":         `"key":"x"`,
		} {
			p := `{"op":"interrupt","epoch":3,` + member + `}`
			if got, err := wire.DecodeRequest([]byte(p)); !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("decoded an interrupt with %s: %+v, %v", name, got, err)
			}
		}
	})
	t.Run("EpochZeroRefused", func(t *testing.T) {
		if b, err := wire.EncodeRequest(wire.Request{Op: wire.OpInterrupt}); !errors.Is(err, wire.ErrInvalid) {
			t.Errorf("encoded epoch zero: %s, %v", b, err)
		}
		if got, err := wire.DecodeRequest([]byte(`{"op":"interrupt","epoch":0}`)); !errors.Is(err, wire.ErrInvalid) {
			t.Errorf("decoded epoch zero: %+v, %v", got, err)
		}
	})
	t.Run("Answers", func(t *testing.T) {
		for want, r := range map[string]wire.Response{
			`{"ok":true}`: {OK: true},
			`{"ok":false,"code":"interrupt-unproven","text":"sample"}`: {Code: wire.CodeInterruptUnproven, Text: "sample"},
		} {
			b, err := wire.EncodeResponse(r)
			if err != nil || string(b) != want {
				t.Errorf("encode: %s, %v, want %s", b, err, want)
				continue
			}
			got, err := wire.DecodeResponse(b)
			if err != nil || got != r {
				t.Errorf("decode %s: %+v, %v", b, got, err)
			}
		}
	})
}

// TestStatusTakesInterrupt holds the optional member of a holder's status that
// says it writes its interrupt key when asked, by the rule of takes_messages:
// written only when true, absent meaning no, and any other present value
// refused by the member's name, so that a status without it is the bytes an
// earlier build wrote.
func TestStatusTakesInterrupt(t *testing.T) {
	t.Run("AbsentIsTheEarlierBytes", func(t *testing.T) {
		b := startFixture(t, "status-v1")
		got, err := wire.DecodeResponse(b)
		if err != nil || got.Status == nil || got.Status.TakesInterrupt {
			t.Fatalf("decode %s: %+v, %v", b, got, err)
		}
		again, err := wire.EncodeResponse(got)
		if err != nil || !bytes.Equal(again, b) {
			t.Fatalf("status-v1.json does not encode to its own bytes: %s (%v)", again, err)
		}
		if bytes.Contains(again, []byte("takes_interrupt")) {
			t.Fatal("a status that takes no interrupt names the member")
		}
	})
	t.Run("TrueRoundTrips", func(t *testing.T) {
		for _, messages := range []bool{false, true} {
			for _, start := range []*wire.StartStatus{nil, {Phase: wire.StartReleased}} {
				s := sampleStatus
				s.Start, s.TakesMessages, s.TakesInterrupt = start, messages, true
				b, err := wire.EncodeResponse(wire.Response{OK: true, Status: &s})
				end := `,"takes_interrupt":true}}`
				if messages {
					end = `,"takes_messages":true` + end
				}
				if err != nil || !bytes.HasSuffix(b, []byte(end)) || bytes.Contains(b, []byte("takes_messages")) != messages {
					t.Fatalf("encode: %s, %v", b, err)
				}
				got, err := wire.DecodeResponse(b)
				if err != nil || got.Status == nil || !got.Status.TakesInterrupt || got.Status.TakesMessages != messages {
					t.Fatalf("decode %s: %+v, %v", b, got, err)
				}
				again, err := wire.EncodeResponse(got)
				if err != nil || !bytes.Equal(again, b) {
					t.Fatalf("not stable: %s then %s (%v)", b, again, err)
				}
			}
		}
	})
	t.Run("NotTrueRefused", func(t *testing.T) {
		b := startFixture(t, "status-v1")
		for _, before := range []string{"", `,"takes_messages":true`} {
			for _, member := range []string{`false`, `null`, `0`, `"true"`, `{}`} {
				p := append(bytes.Clone(b[:len(b)-2]), []byte(before+`,"takes_interrupt":`+member+`}}`)...)
				mustRefuse(t, "takes_interrupt "+member, p)
			}
		}
		// The refusal names the member that is wrong.
		for name, members := range map[string]string{
			"takes_messages":  `,"takes_messages":false,"takes_interrupt":true`,
			"takes_interrupt": `,"takes_messages":true,"takes_interrupt":false`,
		} {
			p := append(bytes.Clone(b[:len(b)-2]), []byte(members+`}}`)...)
			if _, err := wire.DecodeResponse(p); !errors.Is(err, wire.ErrInvalid) || !strings.Contains(err.Error(), name+" is present and not true") {
				t.Errorf("a false %s: %v", name, err)
			}
		}
	})
}
