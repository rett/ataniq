package clientapi

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func testInterrupt() LeadCommand {
	return LeadCommand{Version: 1, CommandID: sendID, Launch: sendLaunch, WindowEpoch: 8}
}

// The request of an interrupt has the fields of a stop and no other.
func TestLeadInterruptCommand(t *testing.T) {
	want := testInterrupt()
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeLeadCommand(OpLeadInterrupt, raw); err != nil || got != want {
		t.Fatalf("decoded %s as %+v, %v", raw, got, err)
	}
	const valid = `{"v":1,"command_id":"a","launch":"` + sendLaunch + `","window_epoch":8}`
	if _, err := DecodeLeadCommand(OpLeadInterrupt, []byte(valid)); err != nil {
		t.Fatal(err)
	}
	bad := []string{``, `null`, `[]`, `{}`,
		strings.Replace(valid, `"v":1,`, ``, 1),
		strings.Replace(valid, `"command_id":"a",`, ``, 1),
		strings.Replace(valid, `"launch":"`+sendLaunch+`",`, ``, 1),
		strings.Replace(valid, `,"window_epoch":8`, ``, 1),
		strings.Replace(valid, `"v":1`, `"v":2`, 1),
		strings.Replace(valid, `"v":1`, `"v":1,"v":1`, 1),
		strings.Replace(valid, `"command_id":"a"`, `"command_id":"a","command_id":"a"`, 1),
		strings.Replace(valid, `"window_epoch":8`, `"window_epoch":8,"window_epoch":8`, 1),
		strings.Replace(valid, `:8`, `:0`, 1),
		strings.Replace(valid, `"command_id":"a"`, `"command_id":""`, 1),
		strings.Replace(valid, `"command_id":"a"`, `"command_id":"a b"`, 1),
		strings.Replace(valid, `"command_id":"a"`, `"command_id":"a\"b"`, 1),
		strings.Replace(valid, sendLaunch, "", 1),
		strings.Replace(valid, sendLaunch, "launch/7/short", 1),
		strings.Replace(valid, `"launch"`, `"Launch"`, 1),
	}
	for _, extra := range []string{`"text":"hello"`, `"text_sha256":"` + sendDigest + `"`, `"card_id":"cc-` + strings.Repeat("a", 32) + `"`,
		`"uncertain_id":"earlier"`, `"nonce":"` + strings.Repeat("a", 16) + `"`} {
		bad = append(bad, strings.Replace(valid, `"v":1`, `"v":1,`+extra, 1))
	}
	for _, raw := range bad {
		if cmd, err := DecodeLeadCommand(OpLeadInterrupt, []byte(raw)); err == nil {
			t.Errorf("accepted %s as %+v", raw, cmd)
		}
	}
}

func TestLeadInterruptReceiptLookup(t *testing.T) {
	const command = `{"v":1,"command_id":"a","launch":"` + sendLaunch + `","window_epoch":8}`
	lookup, err := DecodeReceiptLookup([]byte(`{"op":"lead.interrupt","command":` + command + `}`))
	if err != nil || lookup.Op != OpLeadInterrupt || lookup.Command.CommandID != "a" || lookup.Command.WindowEpoch != 8 {
		t.Fatalf("decoded %+v, %v", lookup, err)
	}
	for _, member := range []string{`"text_sha256":"` + sendDigest + `"`, `"text":"hello"`, `"uncertain_id":"earlier"`,
		`"card_id":"cc-` + strings.Repeat("a", 32) + `"`, `"nonce":"` + strings.Repeat("a", 16) + `"`} {
		raw := `{"op":"lead.interrupt","command":` + strings.Replace(command, `"v":1`, `"v":1,`+member, 1) + `}`
		if _, err := DecodeReceiptLookup([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	// A lookup without its command, with an extra member, or for an operation
	// that does not exist is refused.
	for _, raw := range []string{
		`{"op":"lead.interrupt"}`,
		`{"op":"lead.interrupt","command":` + command + `,"extra":1}`,
		`{"op":"lead.interrupts","command":` + command + `}`,
	} {
		if _, err := DecodeReceiptLookup([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestLeadInterruptLostReply(t *testing.T) {
	const prefix = `{"protocol":"ataniq.client/2","request_id":"c-1",`
	for _, tc := range []struct {
		name, response string
		unknown        bool
	}{
		{"withheld after admission", prefix + `"ok":false,"error":{"code":"forbidden","message":"m"}}`, true},
		{"failed after dispatch", prefix + `"ok":false,"error":{"code":"internal","message":"m"}}`, true},
		{"malformed reply", prefix + `"ok":true}`, true},
		{"definite refusal", prefix + `"ok":false,"error":{"code":"command-conflict","message":"m"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			line, _, err := deskCall(t, OpLeadInterrupt, testInterrupt(), tc.response)
			if !strings.Contains(line, `"op":"lead.interrupt"`) || !strings.Contains(line, `"command_id":"`+sendID+`"`) {
				t.Fatalf("sent %s", line)
			}
			var refused *Error
			if tc.unknown && (!errors.Is(err, ErrBadResponse) || !strings.Contains(err.Error(), "Outcome unknown for command "+sendID)) ||
				!tc.unknown && (!errors.As(err, &refused) || refused.Code != "command-conflict" || errors.Is(err, ErrBadResponse)) {
				t.Fatalf("error %v", err)
			}
		})
	}
	// From a pointer Call could not read the ID to keep.
	cmd := testInterrupt()
	line, _, err := deskCall(t, OpLeadInterrupt, &cmd, "")
	if line != "" || !errors.Is(err, ErrBadParams) || errors.Is(err, ErrBadResponse) {
		t.Fatalf("sent %q, %v", line, err)
	}
}

// An interrupt refused before its admission reaches the caller as the typed
// refusal with its reason, and never as an outcome unknown; the same code on
// another command, and the code of a send on an interrupt, are unknown.
func TestLeadInterruptRefusedBeforeAdmission(t *testing.T) {
	const prefix = `{"protocol":"ataniq.client/2","request_id":"c-1",`
	answer := func(code, reason string) string {
		return prefix + `"ok":false,"error":{"code":"` + code + `","message":"` + reason + `"}}`
	}
	for _, reason := range sendRefusals {
		t.Run(reason, func(t *testing.T) {
			_, _, err := deskCall(t, OpLeadInterrupt, testInterrupt(), answer("interrupt-refused", reason))
			got, refused := InterruptRefusalReason(err)
			var typed *Error
			if !refused || got != reason || !errors.As(err, &typed) || typed.Code != CodeInterruptRefused || errors.Is(err, ErrBadResponse) {
				t.Fatalf("error %v, want the refusal %q", err, reason)
			}
			body := InterruptRefusal(reason)
			if body.Code != CodeInterruptRefused || body.Message != reason || !refusedBeforeAdmission(OpLeadInterrupt, body) {
				t.Fatalf("the daemon's body %+v", body)
			}
			// The two refusals share the reasons, not the operation.
			if refusedBeforeAdmission(OpLeadSend, body) || refusedBeforeAdmission(OpLeadStop, body) ||
				refusedBeforeAdmission(OpLeadInterrupt, SendRefusal(reason)) {
				t.Fatalf("the body %+v is taken for another operation's", body)
			}
			if _, sendRefused := SendRefusalReason(err); sendRefused {
				t.Fatalf("SendRefusalReason took %v", err)
			}
		})
	}
	t.Run("a word of a newer daemon", func(t *testing.T) {
		_, _, err := deskCall(t, OpLeadInterrupt, testInterrupt(), answer("interrupt-refused", "later-word"))
		if got, refused := InterruptRefusalReason(err); !refused || got != "" {
			t.Fatalf("error %v: reason %q, refused %v", err, got, refused)
		}
		if body := InterruptRefusal("later-word"); body.Code != CodeInterruptRefused || body.Message != SendRefusedAdmission ||
			refusedBeforeAdmission(OpLeadStop, body) {
			t.Fatalf("a word off the list gives %+v", body)
		}
		if refusedBeforeAdmission(OpLeadInterrupt, &ErrorBody{Code: CodeInterruptRefused, Message: "later-word"}) ||
			refusedBeforeAdmission(OpLeadInterrupt, nil) {
			t.Fatal("a word off the list, or no body, is a refusal before admission")
		}
	})
	t.Run("another command", func(t *testing.T) {
		_, _, err := deskCall(t, OpLeadStop, testInterrupt(), answer("interrupt-refused", SendRefusedRate))
		if _, refused := InterruptRefusalReason(err); refused || !errors.Is(err, ErrBadResponse) || !strings.Contains(err.Error(), "Outcome unknown for command "+sendID) {
			t.Fatalf("a stop answered interrupt-refused: %v", err)
		}
	})
	t.Run("the code of a send", func(t *testing.T) {
		_, _, err := deskCall(t, OpLeadInterrupt, testInterrupt(), answer("send-refused", SendRefusedRate))
		if _, refused := SendRefusalReason(err); refused || !errors.Is(err, ErrBadResponse) || !strings.Contains(err.Error(), "Outcome unknown for command "+sendID) {
			t.Fatalf("an interrupt answered send-refused: %v", err)
		}
		if _, refused := InterruptRefusalReason(err); refused {
			t.Fatalf("InterruptRefusalReason took %v", err)
		}
	})
	t.Run("the code of an interrupt on a send", func(t *testing.T) {
		_, _, err := deskCall(t, OpLeadSend, testSend(), answer("interrupt-refused", SendRefusedRate))
		if _, refused := InterruptRefusalReason(err); refused || !errors.Is(err, ErrBadResponse) {
			t.Fatalf("a send answered interrupt-refused: %v", err)
		}
	})
	t.Run("the error of the other kind", func(t *testing.T) {
		if _, refused := InterruptRefusalReason(&Error{Code: CodeSendRefused, Message: SendRefusedRate}); refused {
			t.Fatal("a send's refusal is an interrupt's")
		}
		if _, refused := SendRefusalReason(&Error{Code: CodeInterruptRefused, Message: SendRefusedRate}); refused {
			t.Fatal("an interrupt's refusal is a send's")
		}
		if _, refused := InterruptRefusalReason(nil); refused {
			t.Fatal("no error is a refusal")
		}
	})
}

func TestLeadInterruptReceipts(t *testing.T) {
	for _, want := range []LeadReceipt{
		{Result: "done", Launch: sendLaunch},
		{Result: "not-done", Reason: InterruptDisabled},
		{Result: "not-done", Reason: InterruptBusy},
		{Result: "uncertain", Reason: InterruptUnproven},
	} {
		body, err := json.Marshal(Admitted{CommandID: sendID, Admission: "a", Receipt: want})
		if err != nil {
			t.Fatal(err)
		}
		_, raw, err := deskCall(t, OpLeadInterrupt, testInterrupt(), `{"protocol":"ataniq.client/2","request_id":"c-1","ok":true,"result":`+string(body)+`}`)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := DecodeDeskReceipt(raw, sendID); err != nil || got != want {
			t.Errorf("receipt %s decoded as %+v, %v", raw, got, err)
		}
	}
	for want, got := range map[string]string{"disabled": InterruptDisabled, "busy": InterruptBusy, "interrupt-unproven": InterruptUnproven,
		"interrupt": WindowOpInterrupt, "lead.interrupt": OpLeadInterrupt, "interrupt-refused": string(CodeInterruptRefused)} {
		if got != want {
			t.Errorf("the word %q is %q", want, got)
		}
	}
	// deskcontrol.DefaultInterruptSpacing is five seconds, and the two must
	// be equal. This package cannot import deskcontrol, so it checks only its
	// own value.
	if InterruptSpacing != 5*time.Second {
		t.Errorf("InterruptSpacing is %v", InterruptSpacing)
	}
}

func TestLeadInterruptOffered(t *testing.T) {
	const older = `{"v":1,"target":"selected","launch":"","window_epoch":0,"window_request_id":"","pending_id":""}`
	with := func(list string) string { return strings.Replace(older, "}", `,"offered_ops":`+list+`}`, 1) }
	s, err := DecodeDeskWindowStatus([]byte(with(`["stop","start","interrupt"]`)), "selected", "")
	if err != nil {
		t.Fatal(err)
	}
	if !s.Offers(WindowOpInterrupt) || !s.Offers("stop") || !s.Offers("start") || s.Offers(WindowOpSend) {
		t.Errorf("a status that lists stop, start and interrupt offers %v", s.OfferedOps)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if back, err := DecodeDeskWindowStatus(raw, "selected", ""); err != nil || !back.Offers(WindowOpInterrupt) {
		t.Errorf("%s reads back as %+v, %v", raw, back, err)
	}
	for _, list := range []string{older, with(`["stop","start"]`), with(`["stop","start","send"]`)} {
		s, err := DecodeDeskWindowStatus([]byte(list), "selected", "")
		if err != nil {
			t.Fatalf("%s: %v", list, err)
		}
		if s.Offers(WindowOpInterrupt) {
			t.Errorf("%s offers an interrupt", list)
		}
	}
}
