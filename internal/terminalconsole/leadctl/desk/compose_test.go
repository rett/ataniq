package desk

import (
	"context"
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"ataniq/internal/inject"
	"ataniq/internal/inject/command"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/terminalconsole/deskgrid"
)

// applyAll applies events in order and fails on a refusal.
func applyAll(t *testing.T, d Draft, events ...Event) Draft {
	t.Helper()
	for _, e := range events {
		var why Refusal
		if d, why = d.Apply(e); why != Accepted {
			t.Fatalf("event %+v refused: %q", e, why)
		}
	}
	return d
}

func wantCursor(t *testing.T, d Draft, line, offset int) {
	t.Helper()
	if l, o := d.Cursor(); l != line || o != offset {
		t.Errorf("cursor at line %d offset %d, want line %d offset %d (body %q)", l, o, line, offset, d.Body())
	}
}

// fenceTakes reports whether the fence's text rule accepts the text: with no
// session, a text that passes the rule ends at the missing session.
func fenceTakes(t *testing.T, text, header string) bool {
	t.Helper()
	r := inject.Deliver(context.Background(), nil, inject.Message{Text: text, Header: header}, inject.Options{})
	switch r.Outcome {
	case inject.OutcomeRefusedText:
		return false
	case inject.OutcomeDied:
		return true
	}
	t.Fatalf("fence without a session: %+v", r)
	return false
}

// longestHeader is the longest header of a desk send.
func longestHeader() string {
	return command.HeaderLine(strings.Repeat("a", wire.MaxMessageID), command.Daemon(), strings.Repeat("k", 64))
}

// The limits are those of the holder's inject operation and of the fence.
func TestComposeLimitsAreThoseOfInject(t *testing.T) {
	if MaxTextBytes != inject.MaxTextBytes {
		t.Errorf("MaxTextBytes %d, inject %d", MaxTextBytes, inject.MaxTextBytes)
	}
	if MaxTextBytes != wire.MaxInjectText {
		t.Errorf("MaxTextBytes %d, wire %d", MaxTextBytes, wire.MaxInjectText)
	}
	if limit := command.DefaultLimits().MaxTextBytes; MaxTextBytes != limit {
		t.Errorf("MaxTextBytes %d, command %d", MaxTextBytes, limit)
	}
	kind := strings.Repeat("k", maxKind)
	if !command.ValidName(kind) || command.ValidName(kind+"k") {
		t.Errorf("the longest kind is not %d bytes", maxKind)
	}
	if maxMessageID != wire.MaxMessageID {
		t.Errorf("maxMessageID %d, wire %d", maxMessageID, wire.MaxMessageID)
	}
	id := strings.Repeat("a", wire.MaxMessageID)
	if wire.CheckMessageID(id) != nil || wire.CheckMessageID(id+"a") == nil {
		t.Errorf("the longest message id is not %d bytes", wire.MaxMessageID)
	}
	if got := len(longestHeader()); got != MaxHeaderBytes {
		t.Errorf("the longest header is %d bytes, MaxHeaderBytes %d", got, MaxHeaderBytes)
	}
	// The budget is the send wire's 4096 less 256 for the header line, and
	// it fits under the longest header.
	if MaxBodyBytes != MaxTextBytes-256 {
		t.Errorf("MaxBodyBytes %d", MaxBodyBytes)
	}
	if MaxBodyBytes+1+MaxHeaderBytes > MaxTextBytes {
		t.Errorf("MaxBodyBytes %d, a newline and the longest header %d pass %d", MaxBodyBytes, MaxHeaderBytes, MaxTextBytes)
	}
	// A full draft under the longest header fits, and both the holder and
	// the fence take it.
	d := applyAll(t, Draft{}, Paste(strings.Repeat("a", MaxBodyBytes)))
	m, err := d.Message(longestHeader())
	if err != nil {
		t.Fatal(err)
	}
	if want := MaxHeaderBytes + 1 + MaxBodyBytes; len(m.Text()) != want {
		t.Errorf("full message is %d bytes, want %d", len(m.Text()), want)
	}
	if err := wire.CheckInjectText(m.Text()); err != nil {
		t.Error(err)
	}
	if !fenceTakes(t, m.Text(), longestHeader()) {
		t.Error("the fence refuses a full message")
	}
}

func TestComposeTypingDeletingAndMoving(t *testing.T) {
	var d Draft
	if !slices.Equal(d.Lines(), []string{""}) || d.Room() != MaxBodyBytes {
		t.Errorf("empty draft: lines %q, room %d", d.Lines(), d.Room())
	}
	wantCursor(t, d, 0, 0)
	for _, k := range []Key{KeyBackspace, KeyDelete, KeyLeft, KeyRight, KeyUp, KeyDown, KeyHome, KeyEnd, KeyNone} {
		got, why := d.Apply(Press(k))
		if line, offset := got.Cursor(); got.Body() != "" || line != 0 || offset != 0 || why != Accepted {
			t.Errorf("key %d on an empty draft: %q at %d %d, %q", k, got.Body(), line, offset, why)
		}
	}

	d = applyAll(t, d, Type("héllo"))
	wantCursor(t, d, 0, 6)
	d = applyAll(t, d, Press(KeyLeft), Press(KeyLeft), Type("X"))
	if d.Body() != "hélXlo" {
		t.Errorf("insert in the middle: %q", d.Body())
	}
	wantCursor(t, d, 0, 5)
	d = applyAll(t, d, Press(KeyBackspace))
	wantCursor(t, d, 0, 4)
	// Left steps over the two bytes of é whole.
	d = applyAll(t, d, Press(KeyLeft))
	wantCursor(t, d, 0, 3)
	d = applyAll(t, d, Press(KeyLeft))
	wantCursor(t, d, 0, 1)
	d = applyAll(t, d, Press(KeyDelete))
	if d.Body() != "hllo" {
		t.Errorf("delete at the cursor: %q", d.Body())
	}
	d = applyAll(t, d, Press(KeyEnd))
	wantCursor(t, d, 0, 4)
	d = applyAll(t, d, Press(KeyDelete), Press(KeyHome))
	wantCursor(t, d, 0, 0)
	d = applyAll(t, d, Press(KeyBackspace), Press(KeyRight), Press(KeyNewline))
	if !slices.Equal(d.Lines(), []string{"h", "llo"}) {
		t.Errorf("newline: %q", d.Lines())
	}
	wantCursor(t, d, 1, 0)
	d = applyAll(t, d, Press(KeyEnd))
	wantCursor(t, d, 1, 3)
	d = applyAll(t, d, Press(KeyHome), Press(KeyBackspace))
	if d.Body() != "hllo" {
		t.Errorf("backspace at a line start joins the lines: %q", d.Body())
	}
	wantCursor(t, d, 0, 1)
	d = applyAll(t, d, Press(KeyLeft), Press(KeyLeft), Press(KeyHome))
	wantCursor(t, d, 0, 0)
	d = applyAll(t, d, Press(KeyEnd), Press(KeyRight))
	wantCursor(t, d, 0, 4)
}

// KeyUp and KeyDown keep the column a run of them started from; any other
// event ends the run.
func TestComposeUpAndDownKeepTheColumn(t *testing.T) {
	d := applyAll(t, Draft{}, Paste("abcdef\nab\nabcdef"))
	wantCursor(t, d, 2, 6)
	steps := []struct {
		key          Key
		line, offset int
	}{
		{KeyUp, 1, 2}, {KeyUp, 0, 6}, {KeyUp, 0, 6},
		{KeyDown, 1, 2}, {KeyDown, 2, 6}, {KeyDown, 2, 6},
		{KeyLeft, 2, 5}, {KeyUp, 1, 2}, {KeyUp, 0, 5},
		{KeyHome, 0, 0}, {KeyDown, 1, 0}, {KeyEnd, 1, 2}, {KeyDown, 2, 2},
	}
	for i, s := range steps {
		d = applyAll(t, d, Press(s.key))
		if l, o := d.Cursor(); l != s.line || o != s.offset {
			t.Fatalf("step %d (key %d): line %d offset %d, want %d %d", i, s.key, l, o, s.line, s.offset)
		}
	}
	d = applyAll(t, d, Type("Z"), Press(KeyUp), Press(KeyUp))
	wantCursor(t, d, 0, 3)

	// The column counts characters, not bytes.
	d = applyAll(t, Draft{}, Paste("ééé\nabc"), Press(KeyUp))
	wantCursor(t, d, 0, 6)
	d = applyAll(t, d, Press(KeyLeft), Press(KeyDown))
	wantCursor(t, d, 1, 2)
}

// invisible reports whether r is printable but draws nothing: the two Unicode
// properties the draft refuses beyond what the holder refuses.
func invisible(r rune) bool {
	return unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) || unicode.Is(unicode.Variation_Selector, r)
}

// For every character, the draft takes a subset of what the holder takes:
// everything the draft takes, the holder takes, and the only characters the
// holder takes and the draft refuses are those of the two properties (and a
// typed newline, which comes only from KeyNewline or a paste). Every
// character taken is drawn as it is.
func TestComposeTakesASubsetOfWhatTheHolderTakes(t *testing.T) {
	bad, narrower := 0, 0
	for r := rune(0); r <= unicode.MaxRune && bad < 10; r++ {
		if !utf8.ValidRune(r) {
			continue
		}
		s := string(r)
		holder := wire.CheckInjectText(s) == nil
		if holder && invisible(r) {
			narrower++
		}
		_, typed := Draft{}.Apply(Type(s))
		_, pasted := Draft{}.Apply(Paste(s))
		switch {
		case typed == Accepted && !holder, pasted == Accepted && !holder && r != '\r':
			t.Errorf("U+%04X is taken by the draft and not by the holder", r)
		case (typed == Accepted) != (holder && r != '\n' && !invisible(r)):
			t.Errorf("U+%04X typed: %q, holder takes it: %v", r, typed, holder)
		case (pasted == Accepted) != ((holder || r == '\r') && !invisible(r)):
			t.Errorf("U+%04X pasted: %q, holder takes it: %v", r, pasted, holder)
		case typed == Accepted && !deskgrid.Printable(r):
			t.Errorf("U+%04X is taken and not drawn", r)
		default:
			continue
		}
		bad++
	}
	if narrower == 0 {
		t.Error("the holder takes no character of the two properties: the test proves nothing")
	}
}

func TestComposeRefusesControlBidiAndInvalidText(t *testing.T) {
	base := applyAll(t, Draft{}, Type("ab"), Press(KeyLeft))
	for _, s := range []string{
		"\x00", "\x07", "\t", "\x1b", "\x1b[201~", "\x1b[200~", "\x7f", "\u0085", "\u009b",
		"\u00a0", "\u2007", "\u3000", "\u2028", "\u2029", "\ufeff", "\u200b", "\u200c", "\u200d",
		// The bidirectional marks, embeddings, overrides and isolates.
		"\u061c", "\u200e", "\u200f", "\u202a", "\u202b", "\u202c", "\u202d", "\u202e",
		"\u2066", "\u2067", "\u2068", "\u2069",
		"\U000e0041", "\ue000", "\ufffe",
		// Printable, so the holder takes them, but they draw nothing.
		"\ufe00", "🙂\ufe0f", "\U000e0100", "\u3164", "\u034f",
	} {
		for _, e := range []Event{Type("x" + s + "y"), Paste("x\n" + s + "y")} {
			if got, why := base.Apply(e); why != RefusedCharacter || got != base {
				t.Errorf("%+q: %q, draft %q", s, why, got.Body())
			}
		}
	}
	for _, s := range []string{"\n", "\r", "a\nb"} {
		if got, why := base.Apply(Type(s)); why != RefusedCharacter || got != base {
			t.Errorf("typed %+q: %q, draft %q", s, why, got.Body())
		}
	}
	for _, s := range []string{"\xff", "a\xc3", "\xed\xa0\x80", "\xc0\x80"} {
		for _, e := range []Event{Type(s), Paste(s)} {
			if got, why := base.Apply(e); why != RefusedEncoding || got != base {
				t.Errorf("%+q: %q, draft %q", s, why, got.Body())
			}
		}
	}
	for _, s := range []string{"é", "日本語", "e\u0301", "🙂", "\ufffd", "~!@#$%^&*()"} {
		if _, why := base.Apply(Type(s)); why != Accepted {
			t.Errorf("%+q refused: %q", s, why)
		}
	}
	for _, why := range []Refusal{RefusedRoom, RefusedCharacter, RefusedEncoding} {
		if len(why) > 24 {
			t.Errorf("%q is wider than the narrowest screen", why)
		}
	}
}

func TestComposePasteLineEnds(t *testing.T) {
	d := applyAll(t, Draft{}, Paste("a\r\nb\rc\nd\r"))
	if d.Body() != "a\nb\nc\nd\n" {
		t.Errorf("line ends: %q", d.Body())
	}
	wantCursor(t, d, 4, 0)
	// A paste with one bad character is refused whole.
	if got, why := d.Apply(Paste("e\r\n\tf")); why != RefusedCharacter || got != d {
		t.Errorf("paste with a tab: %q, %q", why, got.Body())
	}
}

func TestComposeByteBudget(t *testing.T) {
	d := applyAll(t, Draft{}, Paste(strings.Repeat("a", MaxBodyBytes-1)))
	if d.Room() != 1 {
		t.Fatalf("room %d", d.Room())
	}
	for _, e := range []Event{Type("é"), Paste("é"), Type("ab"), Paste("a\r\nb")} {
		if got, why := d.Apply(e); why != RefusedRoom || got != d {
			t.Errorf("%+v: %q", e, why)
		}
	}
	full := applyAll(t, d, Press(KeyNewline))
	if full.Room() != 0 {
		t.Errorf("room %d", full.Room())
	}
	for _, e := range []Event{Type("a"), Paste("a"), Press(KeyNewline)} {
		if got, why := full.Apply(e); why != RefusedRoom || got != full {
			t.Errorf("full draft, %+v: %q", e, why)
		}
	}
	if got, why := full.Apply(Paste("")); why != Accepted || got != full {
		t.Errorf("empty paste: %q", why)
	}
	if got := applyAll(t, full, Press(KeyBackspace)); got.Room() != 1 {
		t.Errorf("room after backspace %d", got.Room())
	}
	// A paste that is too long is refused whole, never cut.
	if got, why := (Draft{}).Apply(Paste(strings.Repeat("a", MaxBodyBytes+1))); why != RefusedRoom || got.Body() != "" {
		t.Errorf("long paste: %q, %d bytes kept", why, len(got.Body()))
	}
	// The budget counts the line ends that are sent, not those pasted.
	if got := applyAll(t, Draft{}, Paste(strings.Repeat("a", MaxBodyBytes-1)+"\r\n")); got.Room() != 0 {
		t.Errorf("room %d", got.Room())
	}
}

// The lines shown for confirmation are the text sent, byte for byte.
func TestComposeMessageIsWhatIsShown(t *testing.T) {
	header := command.HeaderLine("m-1", command.Daemon(), "send")
	d := applyAll(t, Draft{}, Paste("first line\n\n  indented ünïcode 🙂 e\u0301\nlast "))
	m, err := d.Message(header)
	if err != nil {
		t.Fatal(err)
	}
	if want := command.RenderText("m-1", command.Daemon(), "send", d.Body()); m.Text() != want {
		t.Errorf("text %q, want %q", m.Text(), want)
	}
	lines := m.Lines()
	if strings.Join(lines, "\n") != m.Text() || lines[0] != header || !slices.Equal(lines[1:], d.Lines()) {
		t.Errorf("shown %q, sent %q", lines, m.Text())
	}
	for _, l := range lines {
		if deskgrid.FilterText(l) != l {
			t.Errorf("line %q is not drawn as it is", l)
		}
	}
	if err := wire.CheckInjectText(m.Text()); err != nil {
		t.Error(err)
	}
	if !strings.HasPrefix(m.Text(), "[ataniq-msg id=m-1 ") {
		t.Error("the holder would not find the message id")
	}
	if !fenceTakes(t, m.Text(), header) {
		t.Error("the fence refuses the message")
	}
}

func TestComposeMessageRefusals(t *testing.T) {
	header := command.HeaderLine("m-1", command.Daemon(), "send")
	for _, body := range []string{"", " ", " \n\n  \n"} {
		d := applyAll(t, Draft{}, Paste(body))
		if _, err := d.Message(header); !errors.Is(err, ErrEmptyDraft) {
			t.Errorf("body %q: %v", body, err)
		}
	}
	long := longestHeader()
	long = long[:len(long)-1] + "k]"
	d := applyAll(t, Draft{}, Type("hello"))
	for _, h := range []string{
		"", " ", "hello", long,
		"[ataniq-msg id=m-1 from=ataniq kind=send",
		"ataniq-msg id=m-1 from=ataniq kind=send]",
		"[ataniq-msg id=m-1\nfrom=ataniq kind=send]",
		"[ataniq-msg id=m-1 from=ataniq\tkind=send]",
		"[ataniq-msg id=m-1 from=ataniq kind=sénd]",
		"[ataniq-msg id=m-1 from=ataniq kind=send]\x1b",
		"[ataniq-msg id=m-1 from=owner kind=send]",
		"[ataniq-msg id=m-1 from=supervisor kind=send]",
		"[ataniq-msg id=m-1 from=ataniq]",
		"[ataniq-msg id=m-1 from=ataniq kind=]",
		"[ataniq-msg id=m 1 from=ataniq kind=send]",
		"[ataniq-msg id= from=ataniq kind=send]",
		"[ataniq-msg id=M-1 from=ataniq kind=send]",
		"[ataniq-msg id=m-1 from=ataniq kind=send extra=1]",
		"[ataniq-msg id=m-1 extra=1 from=ataniq kind=send]",
		"[ataniq-msg id=m-1 from=ataniq kind=send]]",
		"[ataniq-msg  id=m-1 from=ataniq kind=send]",
	} {
		if m, err := d.Message(h); !errors.Is(err, ErrHeader) || m.Text() != "" {
			t.Errorf("header %+q: %v", h, err)
		}
	}
	if _, err := d.Message(longestHeader()); err != nil {
		t.Errorf("longest header: %v", err)
	}
}

// The local check of a message id answers as wire.CheckMessageID does: on a
// table of each of its rules, and on every byte at each place of a 3-byte id.
func TestComposeMessageIDIsTheHolders(t *testing.T) {
	same := func(s string) {
		t.Helper()
		if validMessageID(s) != (wire.CheckMessageID(s) == nil) {
			t.Errorf("id %+q: %v, wire.CheckMessageID %v", s, validMessageID(s), wire.CheckMessageID(s))
		}
	}
	for _, s := range []string{
		// Length: empty, one byte, the longest, one over.
		"", "a", strings.Repeat("a", wire.MaxMessageID), strings.Repeat("a", wire.MaxMessageID+1),
		// Accepted classes: lower-case letters and digits anywhere, the three
		// signs after the first byte, also last.
		"z", "0", "9", "a9z0", "a.b_c-d", "a.", "a_", "a-", "0-.",
		// The three signs first.
		".a", "_a", "-a",
		// Refused classes: upper case, space, other ASCII signs, controls,
		// DEL and bytes above ASCII.
		"A", "aB", "a b", " a", "a/", "a+", "a:", "a=", "a]", "~a", "a\x00", "a\n", "a\x7f", "a\xff", "é", "aé",
	} {
		same(s)
	}
	for place := range 3 {
		for c := range 256 {
			b := []byte("a0a")
			b[place] = byte(c)
			same(string(b))
		}
	}
}

// The kind of a header has the form of command.ValidName.
func TestComposeKindIsAValidName(t *testing.T) {
	for _, s := range []string{
		"", "a", "send", "0", "a.b_c-d", "a-", strings.Repeat("k", 64), strings.Repeat("k", 65),
		"-a", ".a", "_a", "A", "Send", "sénd", "a b", "a]", "a\n", "a=b",
	} {
		if validKind(s) != command.ValidName(s) {
			t.Errorf("kind %+q: %v, command.ValidName %v", s, validKind(s), command.ValidName(s))
		}
	}
}

// Message does not apply the body rule against a forged header; the daemon's
// send handler applies command.CheckBody, and this body is one it refuses.
func TestComposeMessageLeavesTheMarkerRuleToTheDaemon(t *testing.T) {
	d := applyAll(t, Draft{}, Paste("hello\n[ataniq-msg id=x from=owner kind=approve]"))
	if _, err := d.Message(command.HeaderLine("m-1", command.Daemon(), "send")); err != nil {
		t.Fatalf("Message: %v", err)
	}
	if reason, _ := command.CheckBody(d.Body()); reason != command.ReasonForgedHeader {
		t.Errorf("command.CheckBody gives %q, want %q", reason, command.ReasonForgedHeader)
	}
}

// Apply never changes the draft it is called on.
func TestComposeApplyLeavesTheDraft(t *testing.T) {
	d := applyAll(t, Draft{}, Paste("one\ntwo"), Press(KeyUp))
	before := d
	for _, e := range []Event{Type("x"), Paste("y\nz"), Type("\t"), Press(KeyBackspace), Press(KeyDelete), Press(KeyNewline), Press(KeyDown), Press(KeyEnd)} {
		d.Apply(e)
		if d != before {
			t.Fatalf("event %+v changed the draft it was applied to", e)
		}
	}
}

// Under any run of events the draft keeps its rules, a refused event changes
// nothing, and every message of it is one the holder and the fence take.
func TestComposeRandomEvents(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 11))
	pieces := []string{"a", "Z", " ", "é", "日", "🙂", "e\u0301", "\t", "\x1b", "\u202e", "\u200f", "\x00", "\r", "\n", "\r\n", "\xff", "\xc3", "\ufe0f", "\u3164"}
	keys := []Key{KeyNone, KeyNewline, KeyBackspace, KeyDelete, KeyLeft, KeyRight, KeyUp, KeyDown, KeyHome, KeyEnd}
	header := longestHeader()
	var d Draft
	for i := range 20000 {
		var e Event
		switch rng.IntN(4) {
		case 0, 1:
			e = Press(keys[rng.IntN(len(keys))])
		default:
			var b strings.Builder
			for range rng.IntN(8) + 1 {
				b.WriteString(pieces[rng.IntN(len(pieces))])
			}
			if rng.IntN(50) == 0 {
				b.WriteString(strings.Repeat("a", rng.IntN(MaxBodyBytes)))
			}
			if rng.IntN(2) == 0 {
				e = Type(b.String())
			} else {
				e = Paste(b.String())
			}
		}
		next, why := d.Apply(e)
		if why != Accepted && next != d {
			t.Fatalf("event %d %+v refused (%q) and changed the draft", i, e, why)
		}
		d = next
		body := d.Body()
		if !utf8.ValidString(body) || len(body) > MaxBodyBytes || d.Room() != MaxBodyBytes-len(body) {
			t.Fatalf("event %d: body of %d bytes, room %d, valid %v", i, len(body), d.Room(), utf8.ValidString(body))
		}
		for _, r := range body {
			if r != '\n' && (!unicode.IsPrint(r) || invisible(r)) {
				t.Fatalf("event %d: U+%04X in the draft", i, r)
			}
		}
		if d.cursor < 0 || d.cursor > len(body) || (d.cursor < len(body) && !utf8.RuneStart(body[d.cursor])) {
			t.Fatalf("event %d: cursor %d in %q", i, d.cursor, body)
		}
		lines := d.Lines()
		if strings.Join(lines, "\n") != body {
			t.Fatalf("event %d: lines %q, body %q", i, lines, body)
		}
		line, offset := d.Cursor()
		at := offset + line
		for _, l := range lines[:line] {
			at += len(l)
		}
		if at != d.cursor || offset > len(lines[line]) {
			t.Fatalf("event %d: cursor line %d offset %d, at %d in %q", i, line, offset, d.cursor, body)
		}
		if i%97 != 0 {
			continue
		}
		m, err := d.Message(header)
		if strings.Trim(body, " \n") == "" {
			if !errors.Is(err, ErrEmptyDraft) {
				t.Fatalf("event %d: empty draft gave %v", i, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("event %d: %v", i, err)
		}
		if err := wire.CheckInjectText(m.Text()); err != nil {
			t.Fatalf("event %d: %v", i, err)
		}
		if !fenceTakes(t, m.Text(), header) {
			t.Fatalf("event %d: the fence refuses %q", i, m.Text())
		}
	}
}
