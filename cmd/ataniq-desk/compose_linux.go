package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/terminalconsole/leadctl/desk"
)

// The key m opens the compose screen for the selected lead, only while the
// open window's status offers send for it (see deriveView). There the owner
// writes or pastes a message with the draft editor of the desk package. Every
// key but these control keys writes text, which a draft never takes as one of
// them.
const (
	// keyReview (Ctrl-S) shows the confirmation of the draft: the lead, the
	// launch and the whole text as the lead receives it. Only y on that
	// prompt sends, under the prompt's own guard against an early or held key.
	keyReview = 0x13
	// keyComposeClose (Ctrl-X) closes the compose screen. The draft is kept
	// for the same lead and launch, and m opens it again.
	keyComposeClose = 0x18
)

const (
	// noApprovalLine is the compose screen's sentence on what a message is,
	// wrapped on a narrow screen.
	noApprovalLine = "Nothing here can answer a prompt of the lead or approve anything."
	// refusedKindsLine follows desk.RefusedCharacter, which does not name the
	// character, with the kinds of character the draft refuses.
	refusedKindsLine = "Refused: characters that draw nothing, controls such as tab and escape, format characters such as a bidirectional mark, line and paragraph separators, and spaces other than the plain space."
	composeHelp      = "^S review   ^X close, draft kept   ^C quit"
	// composeHelpShort and composeHelpNarrow stand for composeHelp on
	// narrower screens; the way to leave stays, down to 24 columns.
	composeHelpShort  = "^S review ^X close ^C quit"
	composeHelpNarrow = "^C quit  ^S review"
	// composeMissedNarrow and composeWaitsNarrow are the whole footer with a
	// note on a compose screen where the note and a help do not fit: below 45
	// columns after a missed key, and below 31 while a key waits.
	composeMissedNarrow = "Key missed. ^C quit"
	composeWaitsNarrow  = "Key waits. ^C quit"
	// composePasting and composePastingNarrow are the whole footer while a
	// paste is open: every key goes into it then, ^C too, so none is named.
	composePasting       = "Pasting: every key goes into the paste"
	composePastingNarrow = "Pasting"
	emptyDraftNote       = "Nothing to send."
	// sendNotOfferedNote ends a compose screen whose send is no longer
	// offered, or whose lead is no longer selected.
	sendNotOfferedNote = "Send is not offered now. The draft is kept."
)

// pasteLimit is the longest paste the compose screen keeps. Line ends of a
// paste become one newline each, which halves a paste at most, so a longer
// paste can never fit in a draft: it is refused for room without being kept.
const pasteLimit = 2 * desk.MaxBodyBytes

const pasteEnd = "\x1b[201~"

// composeSession is one showing of the compose screen. The keyboard reader
// applies what is typed and pasted to its draft as it reads it, under mu, so a
// repaint or an input flush never drops text. The worker takes the draft when
// the owner presses keyReview or keyComposeClose.
type composeSession struct {
	mu      sync.Mutex
	draft   desk.Draft
	refusal desk.Refusal // of the last input; Accepted after one that was taken
	note    string       // the worker's word on the draft, until the next input
	dec     composeDecoder
}

func newComposeSession(d desk.Draft) *composeSession { return &composeSession{draft: d} }

// input applies the bytes of one read. It returns the compose screen's key
// (keyReview, keyComposeClose, or Ctrl-C or Ctrl-D, which quit) at which it
// stopped, or 0. The bytes after that key in the read are dropped, as an
// input flush drops them: the screen changes. The worker takes the draft when
// it acts on the key, and the confirmation shows the draft it took.
func (c *composeSession) input(b []byte) byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, x := range b {
		in := c.dec.next(x)
		switch {
		case in.key != 0:
			return in.key
		case in.refusal != desk.Accepted:
			c.refusal, c.note = in.refusal, ""
		case in.event != nil:
			c.draft, c.refusal = c.draft.Apply(*in.event)
			c.note = ""
		}
	}
	c.dec.endRead()
	return 0
}

// enter starts the decoder afresh each time the screen takes the keyboard,
// inside a paste when the terminal was in one: what a paste or a sequence
// left when the screen was last left is dropped, never joined to later input.
func (c *composeSession) enter(pasting bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dec = composeDecoder{seq: c.dec.seq[:0], paste: c.dec.paste[:0], pasting: pasting}
}

// footer is the compose screen's footer for cols columns, with the note on a key
// that waits or was missed. An open paste comes before both.
func (c *composeSession) footer(cols int, note keyNote) string {
	switch {
	case c.pasting() && len(composePasting) <= cols:
		return composePasting
	case c.pasting():
		return composePastingNarrow
	case note != noKeyNote:
		return composeNotedFor(cols, note)
	}
	return composeHelpFor(cols)
}

// composeHelpFor is the footer that names the compose screen's keys.
func composeHelpFor(cols int) string {
	for _, h := range []string{composeHelp, composeHelpShort} {
		if len(h) <= cols {
			return h
		}
	}
	return composeHelpNarrow
}

// composeNotedFor is the compose screen's footer for cols columns with a note:
// the note before the longest help that fits beside it, or, where none does, a
// short footer that keeps the way to leave.
func composeNotedFor(cols int, note keyNote) string {
	for _, h := range []string{composeHelp, composeHelpShort, composeHelpNarrow} {
		if s := note.words() + "   " + h; len(s) <= cols {
			return s
		}
	}
	if note == keyWaits {
		return composeWaitsNarrow
	}
	return composeMissedNarrow
}

// pasting reports whether the session ends inside a paste.
func (c *composeSession) pasting() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dec.pasting
}

func (c *composeSession) state() (desk.Draft, desk.Refusal, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.draft, c.refusal, c.note
}

func (c *composeSession) setNote(note string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.note, c.refusal = note, desk.Accepted
}

// composeInput is what one byte completed: an event for the draft, a refusal
// of a paste that was not kept, or a key of the screen. The zero value is
// nothing yet, or something the screen ignores (an unknown key sequence).
type composeInput struct {
	event   *desk.Event
	refusal desk.Refusal
	key     byte
}

func editKey(k desk.Key) composeInput {
	e := desk.Press(k)
	return composeInput{event: &e}
}

func typed(b []byte) composeInput {
	e := desk.Type(string(b))
	return composeInput{event: &e}
}

// composeDecoder reads the raw keyboard on the compose screen, byte by byte,
// without the terminal's parser: a paste is every byte from ESC [ 200 ~ to
// ESC [ 201 ~, kept as it came, so that nothing in it is lost to a sequence
// the parser would take. The draft then takes it whole or refuses it whole.
type composeDecoder struct {
	seq     []byte // an escape sequence or a character not yet complete
	skip    int    // bytes of an X10 mouse report still to skip
	pasting bool
	paste   []byte
	over    bool // the paste passed pasteLimit; its bytes are not kept
}

func (d *composeDecoder) next(b byte) composeInput {
	switch {
	case d.pasting:
		return d.pasteByte(b)
	case d.skip > 0:
		d.skip--
		return composeInput{}
	case len(d.seq) > 0 && d.seq[0] == 0x1b:
		return d.escape(b)
	case len(d.seq) > 0:
		d.seq = append(d.seq, b)
		if !utf8.FullRune(d.seq) {
			return composeInput{}
		}
		in := typed(d.seq)
		d.seq = d.seq[:0]
		return in
	}
	switch {
	case b == 0x1b:
		d.seq = append(d.seq[:0], b)
	case b == '\r' || b == '\n':
		return editKey(desk.KeyNewline)
	case b == 0x7f || b == 0x08:
		return editKey(desk.KeyBackspace)
	case b == keyReview || b == keyComposeClose || b == 3 || b == 4:
		return composeInput{key: b}
	case b >= 0x80 && utf8.RuneStart(b) && !utf8.FullRune([]byte{b}):
		d.seq = append(d.seq[:0], b)
	default:
		// A printable byte, or one the draft refuses with its word.
		return typed([]byte{b})
	}
	return composeInput{}
}

// endRead ends a read. A lone escape at its end is the escape key, which the
// compose screen ignores; a sequence comes in one read.
func (d *composeDecoder) endRead() {
	if len(d.seq) == 1 && d.seq[0] == 0x1b {
		d.seq = d.seq[:0]
	}
}

func (d *composeDecoder) escape(b byte) composeInput {
	d.seq = append(d.seq, b)
	s := d.seq
	switch {
	case len(s) == 2:
		if b != '[' && b != 'O' {
			d.seq = d.seq[:0] // escape and one key: ignored
		}
		return composeInput{}
	case s[1] == 'O':
		d.seq = d.seq[:0]
		return cursorKey(b)
	case b >= 0x40 && b <= 0x7e:
		params := string(s[2 : len(s)-1])
		d.seq = d.seq[:0]
		return d.csi(params, b)
	case b >= 0x20 && b <= 0x3f && len(s) < 32:
		return composeInput{}
	}
	d.seq = d.seq[:0] // not a sequence: ignored
	return composeInput{}
}

func (d *composeDecoder) csi(params string, final byte) composeInput {
	switch {
	case final == '~' && params == "200":
		d.pasting, d.paste, d.over = true, d.paste[:0], false
	case final == '~' && params == "3":
		return editKey(desk.KeyDelete)
	case final == '~' && (params == "1" || params == "7"):
		return editKey(desk.KeyHome)
	case final == '~' && (params == "4" || params == "8"):
		return editKey(desk.KeyEnd)
	case final == 'M' && params == "":
		d.skip = 3
	case params == "" || params == "1":
		return cursorKey(final)
	}
	return composeInput{}
}

func cursorKey(final byte) composeInput {
	switch final {
	case 'A':
		return editKey(desk.KeyUp)
	case 'B':
		return editKey(desk.KeyDown)
	case 'C':
		return editKey(desk.KeyRight)
	case 'D':
		return editKey(desk.KeyLeft)
	case 'H':
		return editKey(desk.KeyHome)
	case 'F':
		return editKey(desk.KeyEnd)
	}
	return composeInput{}
}

func (d *composeDecoder) pasteByte(b byte) composeInput {
	d.paste = append(d.paste, b)
	if bytes.HasSuffix(d.paste, []byte(pasteEnd)) {
		text := string(d.paste[:len(d.paste)-len(pasteEnd)])
		over := d.over
		d.pasting, d.over, d.paste = false, false, d.paste[:0]
		switch {
		case over:
			return composeInput{refusal: desk.RefusedRoom}
		case text == "":
			return composeInput{}
		}
		e := desk.Paste(text)
		return composeInput{event: &e}
	}
	if len(d.paste) > pasteLimit {
		// Keep only what can begin the end of the paste.
		keep := len(pasteEnd) - 1
		copy(d.paste, d.paste[len(d.paste)-keep:])
		d.paste, d.over = d.paste[:keep], true
	}
	return composeInput{}
}

// sendPrompt is the send that a confirmation of lead.send shows. Its request
// carries the draft's body as its text, because the daemon puts the header
// line before it; text is what the lead receives, which the screen shows.
type sendPrompt struct {
	// request has no UncertainID: the desk sets it only after the owner
	// pressed the confirm key (see submitSend).
	request clientapi.LeadSend
	text    string
	// uncertain is the command ID of the earlier send to this launch that the
	// confirmation names (see uncertainSend).
	uncertain string
}

// Format keeps the text out of anything that prints the prompt.
func (p sendPrompt) Format(f fmt.State, _ rune) {
	fmt.Fprintf(f, "send prompt of %d bytes, uncertain %q, %v", len(p.text), p.uncertain, p.request)
}

// sendCommandID is the command ID of a new send. It is also the send's
// message ID, which freshID's lower-case hexadecimal always is.
func sendCommandID() string { return freshID() }

// openCompose shows the compose screen for the selected lead, with the draft
// kept for that lead and launch, or an empty one.
func (s *deskState) openCompose() {
	sel := s.selection()
	row := clientapi.WindowTarget{Target: sel.Target, Launch: sel.Launch}
	if s.draftRow != row {
		s.draft, s.draftRow = desk.Draft{}, row
	}
	s.compose = newComposeSession(s.draft)
	s.note = ""
}

// closeCompose ends the compose screen and keeps its draft.
func (s *deskState) closeCompose() {
	if s.compose == nil {
		return
	}
	s.draft, _, _ = s.compose.state()
	s.compose = nil
}

// review turns the draft into the confirmation of a send with a new command
// ID, or says on the compose screen why it cannot.
func (s *deskState) review() {
	c := s.compose
	s.closeCompose()
	if !s.can(clientapi.OpLeadSend) {
		s.note = sendNotOfferedNote
		return
	}
	id := sendCommandID()
	header, err := clientapi.SendHeader(id)
	var msg desk.Message
	if err == nil {
		msg, err = s.draft.Message(header)
	}
	if err != nil {
		s.compose = c
		if errors.Is(err, desk.ErrEmptyDraft) {
			c.setNote(emptyDraftNote)
		} else {
			c.setNote("This draft cannot be sent.")
		}
		return
	}
	sel := s.selectionFor(clientapi.OpLeadSend)
	s.generation = new(confirmationGeneration)
	s.confirm = desk.Confirmation{Selection: sel, Op: clientapi.OpLeadSend}
	s.send = sendPrompt{
		request:   clientapi.LeadSend{Version: 1, CommandID: id, Launch: sel.Launch, WindowEpoch: sel.Epoch, Text: s.draft.Body()},
		text:      msg.Text(),
		uncertain: s.pending.uncertainSend(sel.Target, sel.Launch),
	}
}

// sendStillShown reports whether the send the confirmation shows can still be
// submitted: the same lead, launch and window (see leadStillShown), and the same
// uncertain send.
func (s deskState) sendStillShown(c desk.Confirmation) bool {
	return s.send.request.CommandID != "" && s.send.request.Launch == c.Launch && s.send.request.WindowEpoch == c.Epoch &&
		s.send.uncertain == s.pending.uncertainSend(c.Target, c.Launch) &&
		s.leadStillShown(c)
}

// submitSend sends the confirmed message. It names the uncertain send the
// confirmation showed, now that the owner has confirmed. Its text never
// reaches a note, a receipt or an error: those carry its command ID.
func (s *deskState) submitSend(ctx context.Context, c deskRPC, shown desk.Confirmation, outcome *string) error {
	req := s.send.request
	req.UncertainID = s.send.uncertain
	kept := s.send.uncertain
	s.send = sendPrompt{}
	// From here this send counts for its launch, also when its reply is lost.
	// Only a refusal that settled nothing puts the message named before back.
	named := s.pending.named
	if named.target == shown.Target && named.launch == shown.Launch {
		s.pending.named = namedSend{}
	}
	item := pendingCommand{shown.Target, clientapi.ReceiptLookup{Op: clientapi.OpLeadSend, Command: req.Command()}, "unknown"}
	s.pending.add(item)
	s.note, *outcome = "", ""
	var raw json.RawMessage
	if err := c.Call(ctx, shown.Target, clientapi.OpLeadSend, req, &raw); err != nil {
		if reason, before := clientapi.SendRefusalReason(err); before {
			// The daemon refused the send before its admission: nothing was
			// admitted or written. The draft, the session and the window stay,
			// and the uncertain send it named stays unresolved. The next try
			// gets a new command ID.
			s.pending.settle()
			s.pending.named = named
			s.setResult(outcome, sendRefusedWords(reason), item.lead(), false)
			return nil
		}
		var refused *clientapi.Error
		if errors.As(err, &refused) {
			// Nothing was admitted: the draft stays for another try.
			s.pending.settle()
			s.pending.named = named
			s.setResult(outcome, refused.Error()+" ("+req.CommandID+")", item.lead(), false)
			return nil
		}
		return err
	}
	receipt, err := s.readReceipt(raw, outcome)
	if err != nil {
		return err
	}
	if receipt.Result != "not-done" {
		// Sent, or uncertain: never offered again by itself.
		s.draft = desk.Draft{}
	}
	// Nothing of it was written after not-done, so the draft stays, and the next
	// try gets a new command ID. A send that reached the lead's holder settles
	// the uncertain one; an uncertain send takes its place.
	if receipt.Result != "not-done" || slices.Contains(holderReasons, receipt.Reason) {
		s.pending.forget(clientapi.OpLeadSend, kept)
		return nil
	}
	s.pending.named = named
	if receipt.UncertainID != "" {
		s.pending.named = namedSend{shown.Target, shown.Launch, receipt.UncertainID}
	}
	return nil
}

// namedSend is the message that the daemon named when it refused a send to a
// locked launch: the only one that opens the launch again. It may be another
// desk's, or from before this login. The desk keeps one, the latest of any lead:
// the next refusal for another names its message again. It is no command of this
// desk, so r, n and the exit diagnostic do not have it.
type namedSend struct{ target, launch, id string }

// holderReasons are the reasons of a send that the lead's holder refused:
// the send went to the holder, so the daemon settled the launch's uncertain
// send. After any other not-done, such as unsettled, it stays.
var holderReasons = []string{clientapi.SendNotReady, clientapi.SendBlocked, clientapi.SendUntested, clientapi.SendTextRefused, clientapi.SendDisabled,
	clientapi.SendComposer, clientapi.SendEarlierRemoved}

// sendResultWords are the words of a send's receipt. Only reasons the desk
// knows are shown.
func sendResultWords(r clientapi.LeadReceipt) string {
	switch r.Result {
	case "done":
		if r.Reason == clientapi.SendEarlierRemoved {
			return "sent; an earlier message was still in the composer and was removed"
		}
		return "sent"
	case "uncertain":
		return "uncertain: look at the view; it is not sent again"
	case "not-done":
		switch r.Reason {
		case clientapi.SendNotReady:
			return "not sent: the lead is working or not at its prompt"
		case clientapi.SendBlocked:
			return "not sent: the lead waits on a dialog"
		case clientapi.SendUntested:
			return "not sent: this lead's version takes no messages yet"
		case clientapi.SendTextRefused:
			return "not sent: the lead's holder refused this text"
		case clientapi.SendDisabled:
			return "not sent: this lead takes no messages"
		case clientapi.SendComposer:
			return "not sent: the composer holds other text; stop and start the lead"
		case clientapi.SendEarlierRemoved:
			return "not sent: removing an earlier message from the composer; send again"
		case clientapi.SendUnsettled:
			return "not sent: an earlier message's outcome is uncertain; look at it first"
		}
		return "not sent"
	}
	return r.Result
}

// sendRefusedWords is the one line of a send that the daemon refused before
// its admission (clientapi.CodeSendRefused), by its reason. A reason the desk
// does not know gets the plain words; the daemon's text is never shown.
func sendRefusedWords(reason string) string {
	switch reason {
	case clientapi.SendRefusedWaiver:
		return "not sent: the waiver does not permit messages now"
	case clientapi.SendRefusedRate:
		return "not sent: six messages a minute at most; send it again later"
	case clientapi.SendRefusedNotOffered:
		return "not sent: this lead does not take messages now"
	case clientapi.SendRefusedNoSession:
		return "not sent: the home has no session"
	case clientapi.SendRefusedWindow:
		return "not sent: no open window allows messages to this lead"
	}
	return "not sent: refused before it was admitted"
}

// uncertainSend is the command ID that a send to target at launch names once
// the owner confirms: the one the daemon named for that launch, or else the
// latest send of this desk to it whose outcome the desk does not know, because
// its reply was lost or it is uncertain.
func (p *pendingCommands) uncertainSend(target, launch string) string {
	if p.named.id != "" && p.named.target == target && p.named.launch == launch {
		return p.named.id
	}
	for i := p.count - 1; i >= 0; i-- {
		it := p.items[i]
		if it.Op == clientapi.OpLeadSend && it.target == target && it.Command.Launch == launch {
			return it.Command.CommandID
		}
	}
	return ""
}

// forget drops the unresolved command op with this ID, which a later send
// settled. The cursor stays on the command it showed.
func (p *pendingCommands) forget(op, id string) {
	if id == "" {
		return
	}
	for i := 0; i < p.count; i++ {
		if p.items[i].Op != op || p.items[i].Command.CommandID != id {
			continue
		}
		copy(p.items[i:], p.items[i+1:p.count])
		p.count--
		p.items[p.count] = pendingCommand{}
		if p.cursor > i {
			p.cursor--
		}
		return
	}
}

// launchEnded reports whether the directory of the last read proves that this
// launch of target has ended: its fresh row has a launch of a higher epoch. A
// lead gets a new launch only once the one before has ended, and never an epoch
// again. Whatever is missing or cannot be read proves nothing.
func (s *deskState) launchEnded(target, launch string) bool {
	i := slices.IndexFunc(s.rows, func(r clientapi.DirectoryRow) bool { return r.Target == target })
	if i < 0 || s.rows[i].Stale || s.rows[i].Launch == nil || !s.rows[i].Launch.Valid() {
		return false
	}
	old, ok := clientapi.ParseDirectoryLaunchID(launch)
	return ok && s.rows[i].Launch.Epoch > old.Epoch
}

// dropEndedSends takes the unresolved sends of ended launches out of the table.
// Nobody sends to such a launch again, so no later send would settle them and
// free their places. Whether they arrived stays unknown, which the note says
// once, with the ID of the newest. It also goes to o, so that a lost
// connection cannot take it off the screen, and so do all the IDs, for the
// exit: the note may never reach a screen, or not fit on it. The cursor then shows no command:
// r must not read the receipt of another one than the user last saw.
//
// The note takes the place of an earlier one of its kind only. Any other can be
// the only word on a settled command, such as the refusal of the very start that
// ended the launch. The sends then wait in the table for a later read, until a
// key has cleared that note: n does so whenever more than the shown command waits.
func (s *deskState) dropEndedSends(o *deskOutcome) {
	if s.note != "" && s.note != o.dropNote {
		return
	}
	kept := pendingCommands{named: s.pending.named}
	var dropped []string
	var lead commandLead // of the newest; the note itself says that the launch ended
	for _, it := range s.pending.items[:s.pending.count] {
		if it.Op == clientapi.OpLeadSend && s.launchEnded(it.target, it.Command.Launch) {
			dropped, lead = append(dropped, it.Command.CommandID), commandLead{target: it.target}
			continue
		}
		kept.add(it)
	}
	if len(dropped) == 0 {
		return
	}
	kept.cursor = kept.count
	s.pending = kept
	note := droppedSend(dropped[len(dropped)-1])
	if len(dropped) > 1 {
		note = fmt.Sprintf("lead.send: arrival of %d unknown, launch ended (%s)", len(dropped), dropped[len(dropped)-1])
	}
	s.setResult(&o.note, note, lead, true)
	o.dropNote = note
	o.dropped = append(o.dropped, dropped...)
	o.dropped = o.dropped[max(0, len(o.dropped)-maxDropped):]
}

// maxDropped bounds the dropped sends that the exit names. The oldest go first.
const maxDropped = 32

func droppedSend(id string) string {
	return "lead.send: arrival unknown, launch ended (" + id + ")"
}

// sendLike reports whether op is a send or an interrupt. An unresolved one by
// itself withholds no key: m and i stay offered until maxSends of the two are
// unresolved (see blocksSend), and a stop, start or brake is never withheld for
// one, so the owner can stop a lead whose message or interrupt is uncertain.
func sendLike(op string) bool {
	return op == clientapi.OpLeadSend || op == clientapi.OpLeadInterrupt
}

// awaits reports whether a command other than a send or an interrupt is
// unresolved.
func (p *pendingCommands) awaits() bool {
	for _, it := range p.items[:p.count] {
		if !sendLike(it.Op) {
			return true
		}
	}
	return false
}

// maxSends is the most unresolved sends and interrupts, counted together, that
// the desk keeps, so these two alone never fill the table. The last two places
// go to other commands: after one unresolved stop or start no other stop or
// start is offered (awaits), so the other place can go only to a brake-stop of
// another lead, and two brake-stops can take both.
const maxSends = len(pendingCommands{}.items) - 2

// blocksSend reports whether no send and no interrupt can be added: maxSends of
// the two are unresolved, the table is full, or another command is unresolved.
func (p *pendingCommands) blocksSend() bool {
	n := 0
	for _, it := range p.items[:p.count] {
		if sendLike(it.Op) {
			n++
		}
	}
	return n >= maxSends || p.full() || p.awaits()
}

// blankCell reports whether nobody can see r on the screen: the plain space, the
// other runes a draft takes that fonts draw as an empty cell, and each rune
// without a cell, such as a combining mark, which is not drawn at all.
func blankCell(r rune) bool {
	switch r {
	case ' ',
		0x2800,           // braille pattern blank
		0x13441, 0x13442, // Egyptian hieroglyph full and half blank
		0x1d159: // musical symbol null notehead
		return true
	}
	return deskgrid.RuneWidth(r) == 0
}

// textRows lays out lines on rows of at most cols cells, after a gutter of two
// cells: a reversed cell starts each line, a plain one continues it, so a line
// that wraps is not taken for two. A rune is never split. With cursorLine at
// zero or more, the cell at byte cursorOff of that line, or a cell after its
// end, is reversed, and at is the index of its row. With markEnds the blank
// cells at the end of each line are reversed too, which moves neither a cell nor
// at.
func textRows(lines []string, cols, cursorLine, cursorOff int, markEnds bool) (rows [][]deskgrid.Cell, at int) {
	width := max(cols-2, 1)
	at = -1
	for i, line := range lines {
		row := []deskgrid.Cell{{Rune: ' ', Attrs: deskgrid.Reverse}, {Rune: ' '}}
		used := 0
		put := func(c deskgrid.Cell) {
			w := deskgrid.RuneWidth(c.Rune)
			if used+w > width {
				rows = append(rows, row)
				row, used = []deskgrid.Cell{{Rune: ' '}, {Rune: ' '}}, 0
			}
			row = append(row, c)
			used += w
		}
		end := len(line)
		if markEnds {
			end = len(strings.TrimRightFunc(line, blankCell))
		}
		for off, r := range line {
			c := deskgrid.Cell{Rune: r}
			cursor := i == cursorLine && off == cursorOff
			if cursor || off >= end {
				c.Attrs = deskgrid.Reverse
			}
			put(c)
			if cursor {
				at = len(rows)
			}
		}
		if i == cursorLine && cursorOff == len(line) {
			put(deskgrid.Cell{Rune: ' ', Attrs: deskgrid.Reverse})
			at = len(rows)
		}
		rows = append(rows, row)
	}
	return rows, at
}

// wrapWords breaks fixed ASCII text into rows of at most cols bytes at
// spaces, and a word longer than a row across rows.
func wrapWords(text string, cols int) []string {
	var rows []string
	line := ""
	for _, w := range strings.Fields(text) {
		for len(w) > cols {
			if line != "" {
				rows, line = append(rows, line), ""
			}
			rows, w = append(rows, w[:cols]), w[cols:]
		}
		switch {
		case w == "":
		case line == "":
			line = w
		case len(line)+1+len(w) <= cols:
			line += " " + w
		default:
			rows = append(rows, line)
			line = w
		}
	}
	return append(rows, line)
}

func plainRow(s string) []deskgrid.Cell {
	var cells []deskgrid.Cell
	for _, r := range s {
		cells = append(cells, deskgrid.Cell{Rune: r})
	}
	return cells
}

// composeGrid is the compose screen's pane: its sentence on what a message is,
// the refused kinds after a refused character, and the draft from the row of
// its cursor up, as much as fits. On a low pane the sentences take only the
// rows that leave one for the draft's cursor, the first row at least.
func (c *composeSession) grid(paneRows, cols int) *deskgrid.Grid {
	draft, refusal, _ := c.state()
	g := &deskgrid.Grid{}
	lines := wrapWords(noApprovalLine, cols)
	if refusal == desk.RefusedCharacter {
		lines = append(lines, wrapWords(refusedKindsLine, cols)...)
	}
	if keep := max(paneRows-1, 1); len(lines) > keep {
		// The last row kept holds the rest, cut at the screen's edge.
		lines = append(lines[:keep-1:keep-1], strings.Join(lines[keep-1:], " "))
	}
	for _, l := range lines {
		g.Rows = append(g.Rows, plainRow(l))
	}
	line, off := draft.Cursor()
	rows, at := textRows(draft.Lines(), cols, line, off, false)
	room := paneRows - len(g.Rows)
	if room <= 0 {
		return g
	}
	start := 0
	if len(rows) > room {
		start = min(max(at-room+1, 0), len(rows)-room)
	}
	g.Rows = append(g.Rows, rows[start:min(start+room, len(rows))]...)
	return g
}

// composeStatus is the line under the compose screen's pane.
func (c *composeSession) status() string {
	draft, refusal, note := c.state()
	switch {
	case refusal != desk.Accepted:
		return string(refusal)
	case note != "":
		return note
	}
	return fmt.Sprintf("%d of %d bytes", len(draft.Body()), desk.MaxBodyBytes)
}

// sendGrid is the pane of a send's confirmation: the uncertain send it names,
// a word on marks the screen does not draw, and the whole text the lead
// receives, header first, with the spaces that end a line marked.
func (p sendPrompt) grid(cols int) *deskgrid.Grid {
	g := &deskgrid.Grid{}
	if p.uncertain != "" {
		for _, l := range wrapWords("Message "+p.uncertain+" to this launch is uncertain. Sending this one says that you have looked at it.", cols) {
			g.Rows = append(g.Rows, plainRow(l))
		}
	}
	marks := 0
	for _, r := range p.text {
		if r != '\n' && deskgrid.RuneWidth(r) == 0 {
			marks++
		}
	}
	if marks > 0 {
		for _, l := range wrapWords(fmt.Sprintf("Combining marks in the text that this screen does not draw: %d.", marks), cols) {
			g.Rows = append(g.Rows, plainRow(l))
		}
	}
	rows, _ := textRows(strings.Split(p.text, "\n"), cols, -1, 0, true)
	g.Rows = append(g.Rows, rows...)
	return g
}
