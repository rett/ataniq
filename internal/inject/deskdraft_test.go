package inject

import (
	"context"
	"errors"
	"math/rand/v2"
	"strings"
	"testing"

	"ataniq/internal/inject/command"
	"ataniq/internal/terminalconsole/leadctl/desk"
)

// The desk's draft editor (internal/terminalconsole/leadctl/desk) writes out
// the limit of this package and the header form of package command, since
// nothing below internal/terminalconsole may import internal/inject. These
// tests hold its copies to their sources, through its exported API only.

// draftOf applies events to an empty draft and fails on a refusal.
func draftOf(t *testing.T, events ...desk.Event) desk.Draft {
	t.Helper()
	var d desk.Draft
	for _, e := range events {
		var why desk.Refusal
		if d, why = d.Apply(e); why != desk.Accepted {
			t.Fatalf("event %+v refused: %q", e, why)
		}
	}
	return d
}

// fenceTakesText reports whether the text rule of Deliver accepts the text:
// with no session, a text that passes the rule ends at the missing session.
func fenceTakesText(t *testing.T, text, header string) bool {
	t.Helper()
	r := Deliver(context.Background(), nil, Message{Text: text, Header: header}, Options{})
	switch r.Outcome {
	case OutcomeRefusedText:
		return false
	case OutcomeDied:
		return true
	}
	t.Fatalf("fence without a session: %+v", r)
	return false
}

// longestDeskHeader is the longest header of a desk send, as command writes it.
func longestDeskHeader() string {
	return command.HeaderLine(strings.Repeat("a", 64), command.Daemon(), strings.Repeat("k", 64))
}

func TestDeskDraftLimits(t *testing.T) {
	if desk.MaxTextBytes != MaxTextBytes {
		t.Errorf("desk.MaxTextBytes %d, inject %d", desk.MaxTextBytes, MaxTextBytes)
	}
	if limit := command.DefaultLimits().MaxTextBytes; desk.MaxTextBytes != limit {
		t.Errorf("desk.MaxTextBytes %d, command %d", desk.MaxTextBytes, limit)
	}
	kind := strings.Repeat("k", 64)
	if !command.ValidName(kind) || command.ValidName(kind+"k") {
		t.Error("the longest kind is not 64 bytes")
	}
	if got := len(longestDeskHeader()); got != desk.MaxHeaderBytes {
		t.Errorf("the longest header is %d bytes, desk.MaxHeaderBytes %d", got, desk.MaxHeaderBytes)
	}
	// A full draft under the longest header is taken by the fence.
	d := draftOf(t, desk.Paste(strings.Repeat("a", desk.MaxBodyBytes)))
	m, err := d.Message(longestDeskHeader())
	if err != nil {
		t.Fatal(err)
	}
	if !fenceTakesText(t, m.Text(), longestDeskHeader()) {
		t.Error("the fence refuses a full draft under the longest header")
	}
}

// A header that command.HeaderLine writes for the sender Ataniq is one the
// editor takes, and the text is command.RenderText's; another sender's is
// refused.
func TestDeskDraftHeaderIsTheCommandHeader(t *testing.T) {
	d := draftOf(t, desk.Paste("one\ntwo "))
	for _, p := range []struct{ id, kind string }{
		{"m-1", "send"}, {"0", "a"}, {"a.b_c-d", "x9"}, {strings.Repeat("a", 64), strings.Repeat("k", 64)},
	} {
		m, err := d.Message(command.HeaderLine(p.id, command.Daemon(), p.kind))
		if err != nil {
			t.Errorf("id %q kind %q: %v", p.id, p.kind, err)
			continue
		}
		if want := command.RenderText(p.id, command.Daemon(), p.kind, d.Body()); m.Text() != want {
			t.Errorf("text %q, want %q", m.Text(), want)
		}
	}
	for _, from := range []command.Sender{command.Supervisor(), command.Lead("p")} {
		if _, err := d.Message(command.HeaderLine("m-1", from, "send")); !errors.Is(err, desk.ErrHeader) {
			t.Errorf("sender %q: %v", from, err)
		}
	}
}

// The editor takes a header with kind k exactly when command.ValidName(k):
// on a table of its rules, and on every byte at each place of a 3-byte kind.
func TestDeskDraftKindIsAValidName(t *testing.T) {
	d := draftOf(t, desk.Type("hello"))
	same := func(k string) {
		t.Helper()
		_, err := d.Message("[ataniq-msg id=m-1 from=ataniq kind=" + k + "]")
		if (err == nil) != command.ValidName(k) {
			t.Errorf("kind %+q: %v, command.ValidName %v", k, err, command.ValidName(k))
		}
	}
	for _, k := range []string{
		"", "a", "send", "0", "a.b_c-d", "a-", "a.", "a_", strings.Repeat("k", 64), strings.Repeat("k", 65),
		"-a", ".a", "_a", "A", "Send", "sénd", "a b", "a]", "a\n", "a=b", "a\x00", "a\x7f", "a\xff",
	} {
		same(k)
	}
	for place := range 3 {
		for c := range 256 {
			b := []byte("a0a")
			b[place] = byte(c)
			same(string(b))
		}
	}
}

// Every text the editor makes passes the fence's text rule, and a character
// the fence refuses is one the editor refuses.
func TestDeskDraftFenceTakesWhatTheEditorMakes(t *testing.T) {
	short := command.HeaderLine("m-1", command.Daemon(), "send")
	for _, s := range []string{"\x00", "\t", "\x1b", "\x7f", "\u0085", "\u00a0", "\u2028", "\u200e", "\u202e", "\u2066", "\ufeff"} {
		if fenceTakesText(t, short+"\nx"+s, short) {
			t.Errorf("%+q: the fence takes it", s)
		}
		for _, e := range []desk.Event{desk.Type("x" + s), desk.Paste("x" + s)} {
			if _, why := (desk.Draft{}).Apply(e); why == desk.Accepted {
				t.Errorf("%+q: the editor takes it", s)
			}
		}
	}

	rng := rand.New(rand.NewPCG(3, 5))
	pieces := []string{"a", " ", "é", "日", "🙂", "e\u0301", "\t", "\x1b", "\u202e", "\r", "\n", "\r\n", "\xff", "\ufe0f"}
	keys := []desk.Key{desk.KeyNewline, desk.KeyBackspace, desk.KeyDelete, desk.KeyLeft, desk.KeyRight, desk.KeyUp, desk.KeyDown, desk.KeyHome, desk.KeyEnd}
	var d desk.Draft
	for i := range 5000 {
		var e desk.Event
		switch rng.IntN(3) {
		case 0:
			e = desk.Press(keys[rng.IntN(len(keys))])
		default:
			var b strings.Builder
			for range rng.IntN(6) + 1 {
				b.WriteString(pieces[rng.IntN(len(pieces))])
			}
			if rng.IntN(40) == 0 {
				b.WriteString(strings.Repeat("a", rng.IntN(desk.MaxBodyBytes)))
			}
			if rng.IntN(2) == 0 {
				e = desk.Type(b.String())
			} else {
				e = desk.Paste(b.String())
			}
		}
		d, _ = d.Apply(e)
		if i%50 != 0 || strings.Trim(d.Body(), " \n") == "" {
			continue
		}
		for _, h := range []string{short, longestDeskHeader()} {
			m, err := d.Message(h)
			if err != nil {
				t.Fatalf("event %d: %v", i, err)
			}
			if !fenceTakesText(t, m.Text(), h) {
				t.Fatalf("event %d: the fence refuses %q", i, m.Text())
			}
		}
	}
}

// The editor does not apply the body rule against a forged header: it takes a
// body that command.CheckBody refuses, which the daemon's send handler applies
// before anything is sent.
func TestDeskDraftMarkerRuleIsTheDaemons(t *testing.T) {
	d := draftOf(t, desk.Paste("hello\n[ataniq-msg id=x from=owner kind=approve]"))
	if _, err := d.Message(command.HeaderLine("m-1", command.Daemon(), "send")); err != nil {
		t.Fatalf("Message: %v", err)
	}
	if reason, _ := command.CheckBody(d.Body()); reason != command.ReasonForgedHeader {
		t.Errorf("command.CheckBody gives %q, want %q", reason, command.ReasonForgedHeader)
	}
}
