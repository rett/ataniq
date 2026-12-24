package desk

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The limits of a draft are those of what it becomes: one text of the
// holder's inject operation, which the delivery fence of internal/inject
// pastes. That text is a header line, a newline and the body. Neither the wire
// nor the fence limits the number of lines, so a draft has no line limit of
// its own: the byte budget bounds it.
//
// The package imports nothing of this repository, so the values it takes from
// the holder's wire (internal/leadholder/wire) and from the desk's send
// request (internal/clientapi) are copied here, and a test holds each to its
// source: TestDeskSendAgreement in internal/inject holds the copies equal.
const (
	// MaxTextBytes is the most bytes of one whole text, header included: the
	// holder's wire.MaxInjectText, which is the fence's inject.MaxTextBytes
	// (a test checks that they agree).
	MaxTextBytes = 4096

	// MaxHeaderBytes is the longest header a desk send can carry,
	// "[ataniq-msg id=<id> from=ataniq kind=desk]" with the longest message
	// id the holder accepts (maxMessageID): 102 bytes.
	MaxHeaderBytes = len(headerStart) + maxMessageID + len(headerMiddle) + len(sendKind) + len(headerEnd)

	// MaxBodyBytes is the byte budget of a draft: the limit of the desk's
	// send request (3840 bytes, MaxTextBytes less 256 kept for the header
	// line). The test in internal/inject holds it to clientapi.MaxSendText.
	// A draft never holds more than the request takes, and every draft fits
	// beside any header that Message accepts (a test checks that
	// MaxBodyBytes, a newline and MaxHeaderBytes fit in MaxTextBytes).
	MaxBodyBytes = 3840
)

const (
	// headerStart is how every header the holder accepts begins.
	headerStart = "[ataniq-msg id="
	// headerMiddle follows the message id: the desk sends as Ataniq, never
	// as the owner.
	headerMiddle = " from=ataniq kind="
	headerEnd    = "]"
	// maxMessageID is the longest message id the holder accepts, the
	// holder's wire.MaxMessageID (a test checks that they agree).
	maxMessageID = 64
	// sendKind is the kind of the header of every desk send. The test in
	// internal/inject holds it to clientapi.SendKind.
	sendKind = "desk"
)

// Key is an editing key of a draft.
type Key uint8

const (
	KeyNone Key = iota
	// KeyNewline starts a new line at the cursor.
	KeyNewline
	// KeyBackspace deletes the character before the cursor.
	KeyBackspace
	// KeyDelete deletes the character at the cursor.
	KeyDelete
	KeyLeft
	KeyRight
	// KeyUp and KeyDown move to the line above or below, as near as it allows
	// to the column the first of a run of such moves started from.
	KeyUp
	KeyDown
	// KeyHome and KeyEnd move to the start and the end of the line.
	KeyHome
	KeyEnd
)

type eventKind uint8

const (
	eventNone eventKind = iota
	eventKey
	eventType
	eventPaste
)

// Event is one input to a draft: a key, typed text or a paste. The zero Event
// changes nothing.
type Event struct {
	kind eventKind
	key  Key
	text string
}

// Press is the event of an editing key.
func Press(k Key) Event { return Event{kind: eventKey, key: k} }

// Type is the event of typed text. It may hold printable characters only
// (see RefusedCharacter); a new line comes from KeyNewline.
func Type(text string) Event { return Event{kind: eventType, text: text} }

// Paste is the event of pasted text. Its line ends (CR LF, CR or LF) each
// become one newline; otherwise it may hold printable characters only (see
// RefusedCharacter).
func Paste(text string) Event { return Event{kind: eventPaste, text: text} }

// Refusal says why an event changed nothing. Each fits the narrowest desk
// screen, 24 columns.
type Refusal string

const (
	// Accepted: the event was applied, or there was nothing to do.
	Accepted Refusal = ""
	// RefusedRoom: the text would pass MaxBodyBytes.
	RefusedRoom Refusal = "No room for that."
	// RefusedCharacter: the text holds a character the draft does not take.
	// Those are the characters the holder does not take (a control character,
	// tab and escape among them, a format character such as a bidirectional
	// mark, a line or paragraph separator, a space other than the ASCII
	// one), a newline in typed text, and the printable characters that draw
	// nothing: those with the Unicode property Other_Default_Ignorable_Code_Point
	// or Variation_Selector (the Hangul fillers, U+034F, U+17B4, U+17B5 and
	// the variation selectors). So an emoji followed by U+FE0F is refused: a
	// message to a lead needs no emoji presentation selector, and nothing is
	// ever dropped without a word.
	RefusedCharacter Refusal = "Character not allowed."
	// RefusedEncoding: the text is not valid UTF-8.
	RefusedEncoding Refusal = "Not valid text."
)

// Draft is the text being written at the desk, and its cursor. It is a value:
// Apply returns a new draft and leaves the one it was called on as it was.
// The zero Draft is empty. Its body is always valid UTF-8 of newlines and
// printable characters (unicode.IsPrint) that draw something (see
// RefusedCharacter), of at most MaxBodyBytes, so any draft makes a text that
// the holder's wire.CheckInjectText and the fence's text rule accept. The
// draft takes less than the holder does, never more.
type Draft struct {
	body   string
	cursor int  // byte offset in body, on a character boundary
	goal   int  // column, in characters, that KeyUp and KeyDown aim for
	moving bool // the last event was KeyUp or KeyDown, so goal holds
}

// Apply applies one event. A refused event leaves the draft as it was, whole:
// a paste is taken whole or not at all, never cut.
func (d Draft) Apply(e Event) (Draft, Refusal) {
	switch e.kind {
	case eventKey:
		return d.press(e.key)
	case eventType:
		return d.insert(e.text, false)
	case eventPaste:
		return d.insert(e.text, true)
	}
	return d, Accepted
}

// takes reports whether a draft takes r other than as a newline: a printable
// character that draws something (see RefusedCharacter).
func takes(r rune) bool {
	return unicode.IsPrint(r) && !unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) && !unicode.Is(unicode.Variation_Selector, r)
}

// insert puts text at the cursor, or refuses it whole.
func (d Draft) insert(text string, pasted bool) (Draft, Refusal) {
	if !utf8.ValidString(text) {
		return d, RefusedEncoding
	}
	if pasted {
		text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	}
	for _, r := range text {
		if !takes(r) && !(pasted && r == '\n') {
			return d, RefusedCharacter
		}
	}
	if len(text) > d.Room() {
		return d, RefusedRoom
	}
	d.body = d.body[:d.cursor] + text + d.body[d.cursor:]
	d.cursor += len(text)
	d.moving = false
	return d, Accepted
}

// press applies an editing key. Only KeyNewline can be refused, for room.
func (d Draft) press(k Key) (Draft, Refusal) {
	if k == KeyNewline {
		return d.insert("\n", true)
	}
	start := d.lineStart(d.cursor)
	switch k {
	case KeyBackspace:
		if d.cursor > 0 {
			_, n := utf8.DecodeLastRuneInString(d.body[:d.cursor])
			d.body = d.body[:d.cursor-n] + d.body[d.cursor:]
			d.cursor -= n
		}
	case KeyDelete:
		if d.cursor < len(d.body) {
			_, n := utf8.DecodeRuneInString(d.body[d.cursor:])
			d.body = d.body[:d.cursor] + d.body[d.cursor+n:]
		}
	case KeyLeft:
		if d.cursor > 0 {
			_, n := utf8.DecodeLastRuneInString(d.body[:d.cursor])
			d.cursor -= n
		}
	case KeyRight:
		if d.cursor < len(d.body) {
			_, n := utf8.DecodeRuneInString(d.body[d.cursor:])
			d.cursor += n
		}
	case KeyHome:
		d.cursor = start
	case KeyEnd:
		d.cursor = d.lineEnd(d.cursor)
	case KeyUp, KeyDown:
		if !d.moving {
			d.goal = utf8.RuneCountInString(d.body[start:d.cursor])
		}
		switch {
		case k == KeyUp && start > 0:
			d.cursor = d.column(d.lineStart(start-1), d.goal)
		case k == KeyDown && d.lineEnd(d.cursor) < len(d.body):
			d.cursor = d.column(d.lineEnd(d.cursor)+1, d.goal)
		}
		d.moving = true
		return d, Accepted
	default:
		return d, Accepted
	}
	d.moving = false
	return d, Accepted
}

// lineStart is the offset of the start of the line that holds offset i.
func (d Draft) lineStart(i int) int {
	return strings.LastIndexByte(d.body[:i], '\n') + 1
}

// lineEnd is the offset of the newline that ends the line holding offset i,
// or the end of the body.
func (d Draft) lineEnd(i int) int {
	if j := strings.IndexByte(d.body[i:], '\n'); j >= 0 {
		return i + j
	}
	return len(d.body)
}

// column is the offset of the character col places into the line that starts
// at start, or of the end of that line when it is shorter.
func (d Draft) column(start, col int) int {
	end := d.lineEnd(start)
	i := start
	for ; col > 0 && i < end; col-- {
		_, n := utf8.DecodeRuneInString(d.body[i:])
		i += n
	}
	return i
}

// Body is the text of the draft.
func (d Draft) Body() string { return d.body }

// Room is how many more bytes the draft can take.
func (d Draft) Room() int { return MaxBodyBytes - len(d.body) }

// Lines are the lines of the draft to draw, without their newlines. There is
// always at least one, which may be empty.
func (d Draft) Lines() []string { return strings.Split(d.body, "\n") }

// Cursor is where the cursor is to be drawn: the index of its line in Lines,
// and its byte offset in that line.
func (d Draft) Cursor() (line, offset int) {
	start := d.lineStart(d.cursor)
	return strings.Count(d.body[:start], "\n"), d.cursor - start
}

var (
	// ErrEmptyDraft: the draft holds nothing but spaces and newlines.
	ErrEmptyDraft = errors.New("desk: the draft has no text")
	// ErrHeader: the header is not one a desk send carries.
	ErrHeader = errors.New("desk: the header is not a header of a desk send")
)

// Message is a draft under its header, as the owner confirms it and as the
// lead receives it: Text. It is made only by Draft.Message. The send request
// does not carry it: see Draft.Message.
type Message struct {
	text string
}

// Message puts the draft under header, the header line of the send. The
// header must be exactly "[ataniq-msg id=<id> from=ataniq kind=desk]" (the
// form of command.HeaderLine with the sender Ataniq and the kind of a desk
// send): an id the holder takes (validMessageID, the rule of
// wire.CheckMessageID) and no other kind. It refuses an empty draft
// (ErrEmptyDraft) and any other header (ErrHeader). Text of the message is the
// header, a newline and the body as it is: nothing is trimmed or added.
//
// Text is what the owner confirms and what the lead receives. The send
// request carries Body as its text (clientapi.LeadSend.Text), never Text,
// because the daemon puts the header before it.
//
// Message does not apply the body rule of command.CheckBody, which refuses a
// body that holds the marker word ataniq-msg in any spelling (so a body line
// cannot pass for a second header). The desk cannot import that rule. The
// holder, not the daemon, applies it against a forged header before anything
// is written, and the desk shows the refusal.
func (d Draft) Message(header string) (Message, error) {
	if strings.Trim(d.body, " \n") == "" {
		return Message{}, ErrEmptyDraft
	}
	fields, ok := strings.CutPrefix(header, headerStart)
	if ok {
		fields, ok = strings.CutSuffix(fields, headerEnd)
	}
	id, kind, cut := strings.Cut(fields, headerMiddle)
	if !ok || !cut || !validMessageID(id) || kind != sendKind {
		return Message{}, ErrHeader
	}
	return Message{text: header + "\n" + d.body}, nil
}

// validMessageID reports whether s is a message id the holder takes: the
// grammar [a-z0-9][a-z0-9._-]{0,63} of wire.CheckMessageID (a test holds the
// two to the same answers).
func validMessageID(s string) bool {
	if len(s) == 0 || len(s) > maxMessageID {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		alnum := c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
		if !alnum && (i == 0 || c != '.' && c != '_' && c != '-') {
			return false
		}
	}
	return true
}

// Text is the header, a newline and the body: what the owner confirms and what
// the lead receives. It is not the text of the send request, which is the
// body (see Draft.Message).
func (m Message) Text() string { return m.text }

// Lines are the lines to show for confirmation: Text split at its newlines,
// the header first. Joined with newlines they are Text, byte for byte, so what
// is confirmed is what the lead receives.
func (m Message) Lines() []string { return strings.Split(m.text, "\n") }
