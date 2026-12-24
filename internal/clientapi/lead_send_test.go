package clientapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	sendLaunch = "launch/7/0123456789abcdef0123456789abcdef"
	sendID     = "0157af30dcb84e69b32322f144921c2e"
	// sendDigest is the SHA-256 of "hello\nlead".
	sendDigest = "66d78d32bfdc465489afb7ab202d6175c4723bbade8fae075180811917078872"
)

func testSend() LeadSend {
	return LeadSend{Version: 1, CommandID: sendID, Launch: sendLaunch, WindowEpoch: 8, Text: "hello\nlead"}
}

func TestLeadSendRoundTrip(t *testing.T) {
	plain, named, longest := testSend(), testSend(), testSend()
	named.UncertainID = "earlier"
	// The encoder writes six bytes for each of these.
	longest.Text = strings.Repeat("<", MaxSendText)
	for _, want := range []LeadSend{plain, named, longest} {
		raw, err := json.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := DecodeLeadSend(raw); err != nil || got != want {
			t.Fatalf("decoded %v as %v, %v", want, got, err)
		}
	}
}

func TestLeadSendStrictDecode(t *testing.T) {
	const valid = `{"v":1,"command_id":"a","launch":"` + sendLaunch + `","window_epoch":8,"text":"secret"}`
	if _, err := DecodeLeadSend([]byte(valid)); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		``, `null`, `[]`,
		strings.Replace(valid, `"v":1`, `"v":2`, 1),
		strings.Replace(valid, `"v":1`, `"v":1,"v":1`, 1),
		strings.Replace(valid, `"v":1,`, ``, 1),
		strings.Replace(valid, `"command_id":"a"`, `"command_id":""`, 1),
		strings.Replace(valid, `"command_id":"a"`, `"command_id":"a b"`, 1),
		strings.Replace(valid, sendLaunch, "", 1),
		strings.Replace(valid, sendLaunch, "launch/7/short", 1),
		strings.Replace(valid, `:8`, `:0`, 1),
		strings.Replace(valid, `"text"`, `"Text"`, 1),
		strings.Replace(valid, `"text":"secret"`, `"text":null`, 1),
		strings.Replace(valid, `"text":"secret"`, `"text":["secret"]`, 1),
		strings.Replace(valid, `"secret"`, `""`, 1),
		strings.Replace(valid, `secret`, `secret\u001b[201~`, 1),
		strings.Replace(valid, `secret`, "secret\xff", 1),
		strings.Replace(valid, `,"text":"secret"`, ``, 1),
		strings.Replace(valid, `}`, `,"text":"secret"}`, 1),
		strings.Replace(valid, `}`, `,"text_sha256":"`+sendDigest+`"}`, 1),
		strings.Replace(valid, `}`, `,"card_id":"cc-0123456789abcdef0123456789abcdef"}`, 1),
		strings.Replace(valid, `}`, `,"uncertain_id":""}`, 1),
		strings.Replace(valid, `}`, `,"uncertain_id":null}`, 1),
		strings.Replace(valid, `}`, `,"uncertain_id":"a"}`, 1), // its own ID
		strings.Replace(valid, `}`, `,"uncertain_id":"b c"}`, 1),
	} {
		got, err := DecodeLeadSend([]byte(raw))
		if err == nil || got != (LeadSend{}) {
			t.Errorf("accepted %s", raw)
		} else if strings.Contains(err.Error(), "secret") {
			t.Errorf("the error repeats the text: %v", err)
		}
	}
	// The generic decoder reads the record only, so it can never pass a text on.
	if _, err := DecodeLeadCommand(OpLeadSend, []byte(valid)); err == nil {
		t.Error("the record decoder accepted a request with a text")
	}
}

func TestLeadSendTextRules(t *testing.T) {
	for name, text := range map[string]string{
		"one byte": "y", "lines": "a\n\n b \n", "other scripts": "\u00e9 \u6f22 \U0001f600",
		"command sign": "/clear", "longest": strings.Repeat("a", MaxSendText),
	} {
		if err := CheckSendText(text); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, text := range map[string]string{
		"empty": "", "blank": " \n \n", "too long": strings.Repeat("a", MaxSendText+1),
		"invalid UTF-8": "secret\xff", "tab": "secret\tx", "carriage return": "secret\r\n", "escape": "secret\x1b[201~",
		"delete": "secret\x7f", "C1 control": "secret\u009b", "line separator": "secret\u2028",
		"bidirectional control": "secret\u202e", "no-break space": "secret\u00a0",
	} {
		if err := CheckSendText(text); !errors.Is(err, ErrSendText) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestLeadSendReceiptLookup(t *testing.T) {
	send := testSend()
	named := send
	named.UncertainID = "earlier"
	for _, s := range []LeadSend{send, named} {
		q := ReceiptLookup{Op: OpLeadSend, Command: s.Command()}
		raw, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "hello") || !strings.Contains(string(raw), `"text_sha256":"`+sendDigest+`"`) {
			t.Fatalf("lookup %s", raw)
		}
		if got, err := DecodeReceiptLookup(raw); err != nil || got != q {
			t.Fatalf("lookup %s decoded as %+v, %v", raw, got, err)
		}
	}
	// A daemon digests the record, so every difference below must show in it.
	for name, change := range map[string]func(*LeadSend){
		"text":         func(s *LeadSend) { s.Text += "." },
		"uncertain ID": func(s *LeadSend) { s.UncertainID = "earlier" },
		"command ID":   func(s *LeadSend) { s.CommandID = "other" },
		"epoch":        func(s *LeadSend) { s.WindowEpoch++ },
		"launch":       func(s *LeadSend) { s.Launch = strings.Replace(s.Launch, "/7/", "/8/", 1) },
	} {
		other := send
		change(&other)
		if other.Command() == send.Command() {
			t.Errorf("a different %s has the same record", name)
		}
	}
	const valid = `{"op":"lead.send","command":{"v":1,"command_id":"a","launch":"` + sendLaunch + `","window_epoch":8,"text_sha256":"` + sendDigest + `"}}`
	if _, err := DecodeReceiptLookup([]byte(valid)); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		strings.Replace(valid, `"text_sha256":"`+sendDigest+`"`, `"text":"hello"`, 1),
		strings.Replace(valid, `"v":1`, `"v":1,"text":"hello"`, 1),
		strings.Replace(valid, sendDigest, sendDigest[1:], 1),
		strings.Replace(valid, sendDigest, strings.ToUpper(sendDigest), 1),
		strings.Replace(valid, `,"text_sha256":"`+sendDigest+`"`, ``, 1),
		strings.Replace(valid, `:8`, `:0`, 1),
		strings.Replace(valid, `"v":1`, `"v":1,"uncertain_id":""`, 1),
		strings.Replace(valid, `"v":1`, `"v":1,"uncertain_id":"a"`, 1),
		strings.Replace(valid, OpLeadSend, OpLeadStop, 1),
	} {
		if _, err := DecodeReceiptLookup([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

// The daemon digests the encoding of a command. A journal written before the
// send existed must still match a lookup of its commands.
func TestLeadSendKeepsOlderCommandEncoding(t *testing.T) {
	raw, err := json.Marshal(LeadCommand{Version: 1, CommandID: "a", Launch: sendLaunch, WindowEpoch: 8})
	if want := `{"v":1,"command_id":"a","launch":"` + sendLaunch + `","window_epoch":8}`; err != nil || string(raw) != want {
		t.Fatalf("a stop encodes as %s, %v", raw, err)
	}
}

func TestLeadSendFormatHidesText(t *testing.T) {
	s := testSend()
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"} {
		for _, v := range []any{s, &s, struct{ S LeadSend }{s}, []LeadSend{s}} {
			out := fmt.Sprintf(verb, v)
			if strings.Contains(out, "hello") || strings.Contains(out, "68656c6c6f") || !strings.Contains(out, sendDigest) {
				t.Errorf("%s of %T: %s", verb, v, out)
			}
		}
	}
}

// deskCall opens a desk stream to a daemon that answers one request with
// response, and returns the request line the daemon read and the call's error.
// The line is empty when nothing was sent.
func deskCall(t *testing.T, op string, params any, response string) (string, json.RawMessage, error) {
	t.Helper()
	client, daemon := net.Pipe()
	defer daemon.Close()
	sent := make(chan string, 1)
	go func() {
		defer close(sent)
		br := bufio.NewReader(daemon)
		if _, err := br.ReadString('\n'); err != nil {
			return
		}
		fmt.Fprintln(daemon, `{"protocol":"ataniq.client/2","request_id":"desk","ok":true,"result":{"kind":"control","conn":"1234abcd"}}`)
		if line, err := br.ReadString('\n'); err == nil {
			sent <- line
			fmt.Fprintln(daemon, response)
		}
	}()
	desk, err := OpenDesk(client)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var raw json.RawMessage
	err = desk.Call(ctx, "row", op, params, &raw)
	desk.Close()
	return <-sent, raw, err
}

func TestLeadSendLostReplyKeepsCommandID(t *testing.T) {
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
			line, _, err := deskCall(t, OpLeadSend, testSend(), tc.response)
			if !strings.Contains(line, `"op":"lead.send"`) || !strings.Contains(line, `"text":"hello\nlead"`) {
				t.Fatalf("sent %s", line)
			}
			var refused *Error
			if tc.unknown && (!errors.Is(err, ErrBadResponse) || !strings.Contains(err.Error(), "Outcome unknown for command "+sendID)) ||
				!tc.unknown && (!errors.As(err, &refused) || refused.Code != "command-conflict") {
				t.Fatalf("error %v", err)
			}
			if strings.Contains(err.Error(), "hello") {
				t.Fatalf("the error repeats the text: %v", err)
			}
		})
	}
}

// A send refused before its admission reaches the caller as the typed
// refusal with its reason, and never as an outcome unknown; the same code on
// another command, which has no such refusal, is unknown.
func TestLeadSendRefusedBeforeAdmission(t *testing.T) {
	const prefix = `{"protocol":"ataniq.client/2","request_id":"c-1",`
	answer := func(reason string) string {
		return prefix + `"ok":false,"error":{"code":"send-refused","message":"` + reason + `"}}`
	}
	for _, reason := range sendRefusals {
		t.Run(reason, func(t *testing.T) {
			_, _, err := deskCall(t, OpLeadSend, testSend(), answer(reason))
			got, refused := SendRefusalReason(err)
			var typed *Error
			if !refused || got != reason || !errors.As(err, &typed) || typed.Code != CodeSendRefused || errors.Is(err, ErrBadResponse) {
				t.Fatalf("error %v, want the refusal %q", err, reason)
			}
			if body := SendRefusal(reason); body.Code != CodeSendRefused || body.Message != reason || !refusedBeforeAdmission(OpLeadSend, body) {
				t.Fatalf("the daemon's body %+v", body)
			}
		})
	}
	t.Run("a word of a newer daemon", func(t *testing.T) {
		_, _, err := deskCall(t, OpLeadSend, testSend(), answer("later-word"))
		if got, refused := SendRefusalReason(err); !refused || got != "" {
			t.Fatalf("error %v: reason %q, refused %v", err, got, refused)
		}
		if body := SendRefusal("later-word"); body.Message != SendRefusedAdmission || refusedBeforeAdmission(OpLeadStop, body) {
			t.Fatalf("a word off the list gives %+v", body)
		}
	})
	t.Run("another command", func(t *testing.T) {
		stop := LeadCommand{Version: 1, CommandID: sendID, Launch: sendLaunch, WindowEpoch: 8}
		_, _, err := deskCall(t, OpLeadStop, stop, answer(SendRefusedRate))
		if _, refused := SendRefusalReason(err); refused || !errors.Is(err, ErrBadResponse) || !strings.Contains(err.Error(), "Outcome unknown for command "+sendID) {
			t.Fatalf("a stop answered send-refused: %v", err)
		}
	})
}

// The encoder would replace invalid bytes, and the lead would then get another
// text than the one whose digest the desk keeps.
func TestLeadSendRefusesTextBeforeSending(t *testing.T) {
	s := testSend()
	s.Text = "secret\xff"
	line, _, err := deskCall(t, OpLeadSend, s, "")
	if line != "" || !errors.Is(err, ErrSendText) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("sent %q, %v", line, err)
	}
}

// From a pointer Call could not read the ID to keep, and the text of a
// *LeadSend would skip its check.
func TestLeadSendRefusesPointerParams(t *testing.T) {
	send, stop := testSend(), LeadCommand{Version: 1, CommandID: sendID, Launch: sendLaunch, WindowEpoch: 8}
	bad := send
	bad.Text = "secret\xff"
	for _, tc := range []struct {
		name, op string
		params   any
	}{
		{"send pointer", OpLeadSend, &send},
		{"send pointer with a bad text", OpLeadSend, &bad},
		{"command pointer as a send", OpLeadSend, &stop},
		{"command value as a send", OpLeadSend, stop},
		{"map as a send", OpLeadSend, map[string]any{"v": 1, "command_id": sendID, "text": "secret"}},
		{"stop pointer", OpLeadStop, &stop},
		{"start pointer", OpLeadStart, &stop},
		{"brake pointer", OpBrakeStop, &stop},
		{"send pointer as a stop", OpLeadStop, &send},
	} {
		t.Run(tc.name, func(t *testing.T) {
			line, _, err := deskCall(t, tc.op, tc.params, "")
			if line != "" || !errors.Is(err, ErrBadParams) || errors.Is(err, ErrBadResponse) || strings.Contains(err.Error(), "secret") {
				t.Fatalf("sent %q, %v", line, err)
			}
		})
	}
}

func TestLeadSendHeader(t *testing.T) {
	longestID := "a" + strings.Repeat("9._-", 15) + "zzz"
	if len(longestID) != 64 {
		t.Fatalf("the longest ID is %d bytes", len(longestID))
	}
	for _, id := range []string{sendID, "a", "0", longestID} {
		got, err := SendHeader(id)
		if want := "[ataniq-msg id=" + id + " from=ataniq kind=desk]"; err != nil || got != want {
			t.Errorf("header of %q is %q, %v", id, got, err)
		}
	}
	if SendKind != "desk" {
		t.Errorf("kind %q", SendKind)
	}
	for _, id := range []string{"", "-a", ".a", "_a", "A", "aB", "a b", "a/b", "a:b", "a]", "a\n", "\u00e9", longestID + "a"} {
		if got, err := SendHeader(id); got != "" || !errors.Is(err, ErrSendCommandID) {
			t.Errorf("header of %q is %q, %v", id, got, err)
		}
	}

	// The whole text, for the longest text and the longest ID, fits the 4096
	// bytes of the injection library.
	s := testSend()
	s.CommandID, s.Text = longestID, strings.Repeat("a", MaxSendText)
	whole, err := SendText(s)
	header, _ := SendHeader(longestID)
	if err != nil || whole != header+"\n"+s.Text || len(whole) > 4096 || len(header) != 102 {
		t.Fatalf("whole text of %d bytes with a header of %d, %v", len(whole), len(header), err)
	}
	for name, change := range map[string]func(*LeadSend){
		"command ID": func(s *LeadSend) { s.CommandID = "Secret" },
		"text":       func(s *LeadSend) { s.Text = "secret\x1b" },
		"long text":  func(s *LeadSend) { s.Text = "secret" + strings.Repeat("a", MaxSendText) },
	} {
		bad := testSend()
		change(&bad)
		if got, err := SendText(bad); got != "" || err == nil || strings.Contains(strings.ToLower(err.Error()), "secret") {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}

// A command ID that a stop accepts need not be a message ID. A send, and the
// lookup of one, take only a message ID, so that every accepted send has a
// header.
func TestLeadSendCommandIDIsMessageID(t *testing.T) {
	const send = `{"v":1,"command_id":"ID","launch":"` + sendLaunch + `","window_epoch":8,"text":"secret"}`
	const record = `{"v":1,"command_id":"ID","launch":"` + sendLaunch + `","window_epoch":8,"text_sha256":"` + sendDigest + `"}`
	const stop = `{"v":1,"command_id":"ID","launch":"` + sendLaunch + `","window_epoch":8}`
	for _, id := range []string{"Upper", "a/b", "a:b", "-a", "a]", "a" + strings.Repeat("b", 64)} {
		if _, err := DecodeLeadSend([]byte(strings.Replace(send, "ID", id, 1))); err == nil {
			t.Errorf("a send with command ID %q accepted", id)
		}
		if _, err := DecodeLeadCommand(OpLeadSend, []byte(strings.Replace(record, "ID", id, 1))); err == nil {
			t.Errorf("a send record with command ID %q accepted", id)
		}
		named := strings.Replace(strings.Replace(send, "ID", "a", 1), `"v":1`, `"v":1,"uncertain_id":"`+id+`"`, 1)
		if _, err := DecodeLeadSend([]byte(named)); err == nil {
			t.Errorf("a send naming uncertain ID %q accepted", id)
		}
	}
	for _, id := range []string{"Upper", "a/b", "a:b", "-a", "a]"} {
		if _, err := DecodeLeadCommand(OpLeadStop, []byte(strings.Replace(stop, "ID", id, 1))); err != nil {
			t.Errorf("a stop with command ID %q refused: %v", id, err)
		}
	}
	// The desk refuses such a send before it writes anything.
	s := testSend()
	s.CommandID = "Upper"
	if line, _, err := deskCall(t, OpLeadSend, s, ""); line != "" || !errors.Is(err, ErrSendCommandID) {
		t.Fatalf("sent %q, %v", line, err)
	}
}

func TestLeadSendReceipt(t *testing.T) {
	for _, want := range []LeadReceipt{
		{Result: "done", Launch: sendLaunch},
		{Result: "not-done", Reason: SendNotReady},
		{Result: "not-done", Reason: SendBlocked},
		{Result: "not-done", Reason: SendUntested},
		{Result: "not-done", Reason: SendTextRefused},
		{Result: "not-done", Reason: SendDisabled},
		{Result: "not-done", Reason: SendUnsettled},
		{Result: "uncertain", Reason: "in-progress"},
	} {
		body, err := json.Marshal(Admitted{CommandID: sendID, Admission: "a", Receipt: want})
		if err != nil {
			t.Fatal(err)
		}
		_, raw, err := deskCall(t, OpLeadSend, testSend(), `{"protocol":"ataniq.client/2","request_id":"c-1","ok":true,"result":`+string(body)+`}`)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := DecodeDeskReceipt(raw, sendID); err != nil || got != want {
			t.Errorf("receipt %s decoded as %+v, %v", raw, got, err)
		}
	}
}

func TestLeadSendOfferedOperations(t *testing.T) {
	const older = `{"v":1,"target":"selected","launch":"","window_epoch":0,"window_request_id":"","pending_id":""}`
	with := func(list string) string { return strings.Replace(older, "}", `,"offered_ops":`+list+`}`, 1) }
	for _, tc := range []struct {
		raw   string
		words string
	}{
		{older, "stop start"},
		{with(`["stop","start"]`), "stop start"},
		{with(`["stop","start","send"]`), "stop start send"},
		{with(`["stop","start","later-word"]`), "stop start later-word"},
	} {
		s, err := DecodeDeskWindowStatus([]byte(tc.raw), "selected", "")
		if err != nil {
			t.Fatalf("%s: %v", tc.raw, err)
		}
		for _, op := range []string{"stop", "start", WindowOpSend, "interrupt", "later-word", ""} {
			if want := op != "" && strings.Contains(" "+tc.words+" ", " "+op+" "); s.Offers(op) != want {
				t.Errorf("%s: offers %q = %v", tc.raw, op, !want)
			}
		}
		// What the daemon encodes reads back the same, and a status without
		// the list has no member that an older desk would refuse.
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if back, err := DecodeDeskWindowStatus(raw, "selected", ""); err != nil || !reflect.DeepEqual(back, s) {
			t.Errorf("%s encodes as %s, %v", tc.raw, raw, err)
		}
		if tc.raw == older && strings.Contains(string(raw), "offered_ops") {
			t.Errorf("an absent list was encoded: %s", raw)
		}
	}
	for _, list := range []string{`null`, `[]`, `"send"`, `{}`, `[null]`, `[""]`, `["send","send"]`, `["Send"]`, `["send now"]`, `[1]`,
		`["` + strings.Repeat("a", 33) + `"]`, distinctWords(17)} {
		if _, err := DecodeDeskWindowStatus([]byte(with(list)), "selected", ""); !errors.Is(err, ErrBadResponse) {
			t.Errorf("accepted offered_ops %s", list)
		}
	}
	longest := `["` + strings.Repeat("a", 32) + `"]`
	for _, list := range []string{distinctWords(16), longest} {
		if _, err := DecodeDeskWindowStatus([]byte(with(list)), "selected", ""); err != nil {
			t.Errorf("refused offered_ops %s: %v", list, err)
		}
	}
}

// distinctWords returns a JSON list of n different one-letter words.
func distinctWords(n int) string {
	words := make([]string, n)
	for i := range words {
		words[i] = `"` + string(rune('a'+i)) + `"`
	}
	return "[" + strings.Join(words, ",") + "]"
}
