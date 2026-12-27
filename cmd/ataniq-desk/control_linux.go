package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/terminalconsole/leadctl/desk"
)

// deskState lives for exactly one parent stream. The seat's opening request
// must match one made on that stream before the window can be used.
type deskState struct {
	rows       []clientapi.DirectoryRow
	index      int
	caps       clientapi.TargetCapabilities
	status     statusRead
	root       clientapi.DeskStopStatus
	requestID  string
	card       clientapi.DeskCard
	startCard  string
	confirm    desk.Confirmation
	generation *confirmationGeneration
	note       string
	result     commandResult // the lead of note, while note is a command's result
	pending    pendingCommands
	unsent     unsentPrompt // until the desk takes a key that does something

	// requestTarget and requestLaunch identify the held request after any
	// observed rebind. Until the opening is observed, only seat status on
	// the requested launch or a verified root window can settle it by read.
	requestTarget, requestLaunch string
	// Earliest observed request or card deadline, retained after the code
	// is cleared so a replacement launch cannot pin selection indefinitely.
	requestExpires time.Time
	requestCode    string // matches later status even after the display card is cleared

	// opened is set when a status read showed requestID's window open on
	// this connection: the request is then answered, not waiting for the
	// seat. It goes with the request.
	opened bool

	// startTarget and startLaunch name the lead startCard was raised for. A
	// card that waits for the seat survives the row's absence only to be
	// checked against the status of that lead when the row returns.
	startTarget, startLaunch string
	startEpoch               uint64

	// lastTarget and lastLaunch name the lead last selected. While this
	// connection's window request is live they stand in for a selection that
	// a vanished row emptied, so the row finds its lead again when it returns.
	lastTarget, lastLaunch string

	// compose is the compose screen while it is shown (see openCompose). The
	// draft is kept for the lead and launch of draftRow when that screen
	// closes and after a send that was not sent; a reconnect drops it, as it
	// drops all keyboard input.
	compose  *composeSession
	draft    desk.Draft
	draftRow clientapi.WindowTarget
	// send is the send a confirmation of lead.send shows.
	send sendPrompt
	// interrupted is the last interrupt submitted on this connection.
	interrupted interruptMark

	// recording is the recording state of the lead and launch it names, from
	// the last listing for them (see recordingWatch). The selection row shows
	// it only while that lead and launch are selected.
	recording recordingState
	// playback is whether desk.conf lets this desk play recordings.
	playback bool
}

// Screens derived from the same prompt share this cancellation flag. A new
// prompt, even for the same command and selection, gets its own generation.
type confirmationGeneration struct {
	cancelled   atomic.Bool
	rootExpires time.Time // nonzero only for a Stop reviewed under root authority
}

// unchanged reports whether s, the worker's state after a periodic read, still
// is what the published screen shown lets the user see and act on. A key typed
// at shown then acts after that read. So every field counts unless the reason
// for leaving it out is here, and a field in doubt counts: a false report of a
// change only costs a key press. shown is the screen that was published, never
// the last read, so that small differences cannot add up unseen.
//
// Other goroutines write behind view, play, generation and compose, so these are
// compared by pointer only and nothing here may follow them. The rootExpires of
// a generation never changes once a screen has it.
//
// submitting and missed are left out: the worker's own state never has them.
func (s *deskScreen) unchanged(shown *deskScreen) bool {
	return shown != nil &&
		s.view == shown.view && s.play == shown.play && s.generation == shown.generation && s.compose == shown.compose &&
		s.viewError == shown.viewError && s.waiting == shown.waiting &&
		// The rows and capabilities hold plain values and pointers to them.
		reflect.DeepEqual(s.rows, shown.rows) && s.index == shown.index &&
		reflect.DeepEqual(s.caps, shown.caps) &&
		sameStatus(s.status, shown.status) && sameRoot(s.root, shown.root) && sameCard(s.card, shown.card) &&
		s.requestID == shown.requestID && s.requestCode == shown.requestCode && s.opened == shown.opened &&
		s.requestTarget == shown.requestTarget && s.requestLaunch == shown.requestLaunch &&
		// This one is exact although it can move a little at each read while a
		// window request waits. The desk then publishes more often than it has
		// to, which is safe.
		s.requestExpires.Equal(shown.requestExpires) &&
		s.startCard == shown.startCard && s.startEpoch == shown.startEpoch &&
		s.startTarget == shown.startTarget && s.startLaunch == shown.startLaunch &&
		s.lastTarget == shown.lastTarget && s.lastLaunch == shown.lastLaunch &&
		s.confirm == shown.confirm && s.send == shown.send &&
		s.draft == shown.draft && s.draftRow == shown.draftRow &&
		s.note == shown.note && s.result == shown.result && s.unsent == shown.unsent && s.pending == shown.pending && s.recording == shown.recording &&
		s.interrupted == shown.interrupted &&
		s.playback == shown.playback
}

func sameStatus(a, b statusRead) bool {
	if !sameDeadlineAt(a.ExpiresAt, b.ExpiresAt) || !sameDeadlineAt(a.GrantExpiresAt, b.GrantExpiresAt) ||
		!sameDeadlineAt(a.PendingExpiresAt, b.PendingExpiresAt) {
		return false
	}
	for _, st := range []*statusRead{&a, &b} {
		st.ExpiresAt, st.GrantExpiresAt, st.PendingExpiresAt = nil, nil, nil // compared above
		// The time left falls at every read and is not painted. Its deadline
		// is PendingExpiresAt.
		st.PendingRemaining = nil
	}
	return reflect.DeepEqual(a, b)
}

// sameRoot takes the deadline exactly: the daemon keeps it stable between
// reads, and canSubmit compares it exactly.
func sameRoot(a, b clientapi.DeskStopStatus) bool {
	if !a.ExpiresAt.Equal(b.ExpiresAt) {
		return false
	}
	a.ExpiresAt, b.ExpiresAt = time.Time{}, time.Time{}
	return reflect.DeepEqual(a, b)
}

func sameCard(a, b clientapi.DeskCard) bool {
	if !sameDeadline(a.Expires, b.Expires) {
		return false
	}
	a.Expires, b.Expires = time.Time{}, time.Time{}
	return a == b
}

// sameDeadline allows for the daemon, which puts the deadlines of a window, a
// grant and a pending card on the wall clock again for every reply: they differ
// by a tiny amount although nothing moved. No countdown is painted, and the
// worker acts on the deadline it read last, never on the published one.
func sameDeadline(a, b time.Time) bool {
	return a.IsZero() == b.IsZero() && a.Sub(b).Abs() < time.Second
}

func sameDeadlineAt(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return sameDeadline(*a, *b)
}

func (s deskState) confirmationLine() string {
	line := s.confirm.Line()
	if line != "" && s.confirm.Op == clientapi.OpLeadStop && s.generation != nil && !s.generation.rootExpires.IsZero() {
		return "ROOT stop-only   " + line
	}
	return line
}

func (s deskState) promptLive() bool {
	return s.confirm.Op != "" && s.generation != nil && !s.generation.cancelled.Load()
}

func (s deskState) row() clientapi.DirectoryRow {
	if s.index >= 0 && s.index < len(s.rows) {
		return s.rows[s.index]
	}
	return clientapi.DirectoryRow{}
}

func (s deskState) selection() desk.Selection {
	return s.selectionFor("")
}

func (s deskState) selectionFor(op string) desk.Selection {
	in := s.viewInput(time.Now())
	sel := desk.Selection{
		Target: in.Selected.Target, Launch: in.Selected.Launch, Role: s.row().LeadRole,
		Count: in.count(), Epoch: in.ownEpoch(), CardID: s.startCard,
	}
	if op == clientapi.OpLeadStop && in.rootLive() {
		sel.Epoch, sel.Count = in.Root.Epoch, in.confirmedCount(in.Root.Coordinators)
	}
	return sel
}

func (s deskState) offered(op string) bool {
	return slices.Contains(s.caps[s.operationTarget(op)], op)
}

// can reports whether the desk offers op now. deriveView decides. It does not
// know whether the screen waits, so only deskScreen.viewAt can say Play.
func (s deskState) can(op string) bool { return s.viewAt(time.Now()).Ops.has(op) }

func (s deskState) viewAt(now time.Time) deskView { return deriveView(s.viewInput(now)) }

func (s deskState) viewInput(now time.Time) viewInput {
	row := s.row()
	selected := clientapi.WindowTarget{Target: row.Target}
	if row.Launch != nil {
		selected.Launch = row.Launch.ID()
	}
	return viewInput{
		Selected:       selected,
		AwaitReceipt:   s.pending.awaits(),
		TableFull:      s.pending.full(),
		BrakeBlocked:   s.pending.blocksBrake(row.Target),
		SendBlocked:    s.pending.blocksSend(),
		InterruptSoon:  s.interrupted.soon(row.Target, now),
		Confirmable:    confirmable(row.LeadRole),
		Rows:           len(s.rows),
		StaleFirst:     row.Stale && row.Launch == nil,
		RowOps:         s.caps[row.Target],
		DirectoryOps:   s.caps[s.directoryTarget()],
		DirectoryCount: row.Coordinators,
		Read:           s.status,
		Root:           s.root,
		Now:            now,
		RequestRow:     clientapi.WindowTarget{Target: s.requestTarget, Launch: s.requestLaunch},
		RequestID:      s.requestID,
		Opened:         s.opened,
		StartRow:       clientapi.WindowTarget{Target: s.startTarget, Launch: s.startLaunch},
		StartID:        s.startCard,
		StartEpoch:     s.startEpoch,
		Card:           s.card,
		Playback:       s.playback,
		Playable: row.Target != "" && row.Target == row.DirectoryTarget.ID() && row.LeadRole != "" &&
			validRecordingProject(row.ProjectID),
		Unresolved: s.pending.count != 0,
		Prompt:     s.promptLive(),
		Compose:    s.compose != nil,
	}
}

type deskRPC interface {
	Hello(context.Context) (clientapi.ManagedHelloResult, error)
	Directory(context.Context, clientapi.TargetCapabilities) (clientapi.DirectoryListResult, error)
	Call(context.Context, string, string, any, any) error
}

// dropRequest forgets the window request the desk held.
func (s *deskState) dropRequest() {
	s.requestID, s.requestTarget, s.requestLaunch, s.opened = "", "", "", false
	s.requestCode, s.requestExpires = "", time.Time{}
}

func (s *deskState) clearCard() {
	s.card = clientapi.DeskCard{}
	s.startCard, s.startTarget, s.startLaunch, s.startEpoch = "", "", "", 0
}
func (s *deskState) forgetSelection() {
	s.status = statusRead{}
	s.root = clientapi.DeskStopStatus{}
	s.confirm = desk.Confirmation{}
	s.send = sendPrompt{}
	s.recording = recordingState{}
	s.closeCompose()
	if s.requestID == "" || s.card.ID != s.requestID {
		s.clearCard()
	}
}

// moveSelection handles j/k as one state transition, discarding the previous
// row's facts before the worker reads the new row.
func (s *deskState) moveSelection(key byte) bool {
	if !s.viewAt(time.Now()).Select {
		return false
	}
	s.forgetSelection()
	if key == 'j' {
		s.index = (s.index + 1) % len(s.rows)
	} else {
		s.index = (s.index - 1 + len(s.rows)) % len(s.rows)
	}
	s.note = ""
	return true
}

// removedLast returns a copy of rows with the rows of removed projects after
// all others, each group in the listing's order. No row is left out: one that
// j and k cannot reach could not be braked by selection.
func removedLast(rows []clientapi.DirectoryRow) []clientapi.DirectoryRow {
	rows = slices.Clone(rows)
	slices.SortStableFunc(rows, func(a, b clientapi.DirectoryRow) int {
		switch {
		case a.Removed == b.Removed:
			return 0
		case b.Removed:
			return -1
		}
		return 1
	})
	return rows
}

// Only a forbidden directory.list signals that hello may have named a
// superseded list target. Other refusals keep their operation's meaning.
var errStaleDirectory = errors.New("directory target superseded")

// refresh pins by target and launch, never by the position of the row or
// display label. A change discards the card and any half-entered action.
func (s *deskState) refresh(ctx context.Context, c deskRPC) error {
	old := s.selection()
	if old.Target != "" {
		s.lastTarget, s.lastLaunch = old.Target, old.Launch
	} else if s.requestID != "" {
		old.Target, old.Launch = s.lastTarget, s.lastLaunch
	}
	prompt := s.confirm
	// Until a status read of this pass succeeds the desk does not know the
	// window status, whatever the last pass read: a pass that fails leaves it
	// unknown, so no card is shown from it.
	s.status = statusRead{}
	s.root = clientapi.DeskStopStatus{}
	hello, err := c.Hello(ctx)
	if err != nil {
		return err
	}
	list, err := c.Directory(ctx, hello.Capabilities)
	if err != nil {
		var refusal *clientapi.Error
		if errors.As(err, &refusal) && refusal.Code == clientapi.CodeForbidden {
			return errors.Join(errStaleDirectory, err)
		}
		return err
	}
	s.rows, s.caps = removedLast(list.Rows), hello.Capabilities
	s.index = slices.IndexFunc(s.rows, func(r clientapi.DirectoryRow) bool { return r.Target == old.Target })
	// Pick the first row only when the desk holds no request or window of its
	// own. Otherwise keep the vanished selection for the next read of its lead.
	if s.index < 0 && old.Target == "" && len(s.rows) > 0 && s.requestID == "" && s.card.ID == "" {
		s.index = 0
	}
	sel := s.selection()
	if sel.Target != "" && (old.Target != sel.Target || old.Launch != sel.Launch) {
		s.forgetSelection()
	}
	if s.startCard != "" && sel.Target != "" && (sel.Target != s.startTarget || sel.Launch != s.startLaunch) {
		s.clearCard()
	}
	seatOffered := sel.Target != "" && s.offered(clientapi.OpWindowStatus)
	if sel.Target == "" {
		// Keep the card of the request, and a start card that still waits:
		// neither is shown without a row, and the status of the lead
		// confirms or ends them when it returns. An approved start card,
		// which the status does not show, is forgotten.
		if s.card.ID == "" || (s.card.ID != s.requestID && s.card.ID != s.startCard) {
			s.clearCard()
		}
	} else {
		s.status.Target, s.status.Launch = sel.Target, sel.Launch
		if !seatOffered {
			s.status.Outcome = notOffered
		}
	}
	if !seatOffered {
		if err := s.readRootStop(ctx, c); err != nil {
			return err
		}
	} else {
		var raw json.RawMessage
		err := c.Call(ctx, sel.Target, clientapi.OpWindowStatus, map[string]any{"v": 1, "launch": sel.Launch}, &raw)
		received := time.Now()
		var refusal *clientapi.Error
		switch {
		case errors.As(err, &refusal) && refusal.Code == clientapi.CodeForbidden:
			// The parent is authenticated and answered: this read is refused,
			// as when the row left after the directory read. Ending the
			// session would close the parent and withdraw the request the
			// desk keeps, so keep both, show no window state or comparison
			// code, and let the next refresh read the status again. A lost
			// connection or a malformed answer still ends the refresh.
			s.status.Outcome = readRefused
		case err != nil:
			return err
		default:
			if err := s.readStatus(raw, sel, old, received); err != nil {
				return err
			}
		}
	}
	if !s.opened && s.requestID != "" && sel.Target == s.requestTarget && sel.Launch != s.requestLaunch &&
		!s.requestExpires.IsZero() && !time.Now().Before(s.requestExpires) {
		s.dropRequest()
		s.clearCard()
	}
	// A refused status can cover a decision claimed before card expiry.
	// Keep its identity for reconciliation; unread status shows no code.
	deferredStart := s.status.Outcome == readRefused && s.startCard != "" && s.card.ID == s.startCard
	if !deferredStart && !s.card.Expires.IsZero() && !time.Now().Before(s.card.Expires) {
		s.card = clientapi.DeskCard{}
	}
	// A successful pending reply can cross the deadline while the seat
	// commits approval. Discard the expired code but reconcile the ID.
	if s.startCard != "" && s.card.ID == "" && s.status.Outcome != readRefused &&
		s.status.PendingID != s.startCard && !s.status.approves(s.startCard, time.Now()) {
		s.clearCard()
	}
	if prompt.Op != "" {
		if s.generation != nil && !s.generation.cancelled.Load() && s.canSubmit(prompt) {
			s.confirm = prompt
		} else {
			s.confirm = desk.Confirmation{}
		}
	}
	if s.compose != nil && !s.can(clientapi.OpLeadSend) {
		s.closeCompose()
		s.note = sendNotOfferedNote
	}
	return nil
}

// A root window cannot coexist with a pending seat request or a seat
// window. If stale seat state pins navigation on an uncovered (or vanished)
// row, verify a covered row before retiring it. Never transfer that row's
// authority to the selection.
func (s *deskState) readRootStop(ctx context.Context, c deskRPC) error {
	row := s.row()
	if !rootStopOffered(s.caps[row.Target]) || row.Launch == nil {
		if s.requestID == "" {
			return nil
		}
		i := slices.IndexFunc(s.rows, func(r clientapi.DirectoryRow) bool {
			return r.Launch != nil && rootStopOffered(s.caps[r.Target])
		})
		if i < 0 {
			return nil
		}
		row = s.rows[i]
	}
	launch := row.Launch.ID()
	var raw json.RawMessage
	err := c.Call(ctx, row.Target, clientapi.OpWindowStopStatus, map[string]any{"v": 1, "launch": launch}, &raw)
	var refusal *clientapi.Error
	if errors.As(err, &refusal) && refusal.Code == clientapi.CodeForbidden {
		return nil
	}
	if err != nil {
		return err
	}
	st, err := clientapi.DecodeDeskStopStatus(raw, row.Target, launch)
	if err != nil || !time.Now().Before(st.ExpiresAt) {
		return err
	}
	s.dropRequest()
	s.clearCard()
	if s.row().Target == row.Target {
		s.root = st
	}
	return nil
}

// readStatus takes a window.status answer for sel, and retires or refreshes
// what the desk holds by it.
func (s *deskState) readStatus(raw json.RawMessage, sel, old desk.Selection, received time.Time) error {
	st, err := clientapi.DecodeDeskWindowStatus(raw, sel.Target, sel.Launch)
	if err != nil {
		return err
	}
	s.status = statusRead{DeskWindowStatus: st, Outcome: readOK}
	// An unrelated read carries no decision about the held request. The
	// held launch can lag the directory while a start is being rebound.
	if s.requestID != "" && sel.Target == s.requestTarget {
		switch {
		case st.OpenedRequest == s.requestID:
			if st.WindowLaunch != nil && *st.WindowLaunch == sel.Launch {
				s.requestLaunch, s.opened = sel.Launch, true
			}
		case sel.Launch == s.requestLaunch && st.PendingID == s.requestID && st.ShortCode == s.requestCode && st.PendingRemaining != nil:
			deadline := received.Add(*st.PendingRemaining)
			if deadline.Before(s.requestExpires) {
				s.requestExpires = deadline
			}
		case st.WindowLaunch != nil && *st.WindowLaunch != sel.Launch:
			// The window still holds a different launch. Wait for its rebind or close.
		case st.PendingID != s.requestID && (s.opened || sel.Launch == s.requestLaunch):
			s.dropRequest()
			s.clearCard()
		}
	}
	epoch := s.selection().Epoch
	if old.Epoch != 0 && epoch != old.Epoch {
		s.clearCard()
		s.confirm = desk.Confirmation{}
	}
	if s.startCard != "" && epoch != s.startEpoch {
		s.clearCard()
	}
	// A status from another target cannot update or dismiss this card.
	if s.card.ID == "" || (s.card.ID == s.requestID && (sel.Target != s.requestTarget || sel.Launch != s.requestLaunch)) {
		return nil
	}
	if s.status.PendingID == s.card.ID && s.status.ShortCode == s.card.Code && s.status.PendingExpiresAt != nil {
		s.card.Expires = *s.status.PendingExpiresAt
	}
	if s.status.PendingID != s.card.ID {
		if s.startCard != "" && s.status.approves(s.startCard, time.Now()) && epoch != 0 {
			s.card = clientapi.DeskCard{}
		} else {
			s.clearCard()
		}
	}
	return nil
}

func freshID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *deskState) request(ctx context.Context, c deskRPC, op string) error {
	if !s.can(op) {
		return nil
	}
	sel := s.selection()
	params := map[string]any{"nonce": freshID()}
	switch op {
	case clientapi.OpWindowRequest:
		params["targets"] = []map[string]string{{"target": sel.Target, "launch_id": sel.Launch}}
		ops := []string{"stop", "start"}
		// Send and interrupt only where the row's status offers them: a daemon
		// refuses a request that names an operation it does not offer.
		for _, word := range []string{clientapi.WindowOpSend, clientapi.WindowOpInterrupt} {
			if s.status.Outcome == readOK && s.status.Offers(word) {
				ops = append(ops, word)
			}
		}
		params["ops"] = ops
	case clientapi.OpStartRequest:
		params["v"] = 1
		params["launch"], params["window_epoch"] = sel.Launch, sel.Epoch
	default:
		return errors.New("unknown desk request")
	}
	var raw json.RawMessage
	if err := c.Call(ctx, sel.Target, op, params, &raw); err != nil {
		return err
	}
	received := time.Now()
	card, err := clientapi.DecodeDeskCard(op, raw)
	if err != nil {
		return err
	}
	if (op == clientapi.OpWindowRequest && card.Remaining == 0) || (op == clientapi.OpStartRequest && !received.Before(card.Expires)) {
		return errors.New("seat card expired")
	}
	s.card = card
	if op == clientapi.OpWindowRequest {
		s.opened = false
		// The projection controls code display. Only elapsed time retires a
		// request on a replacement launch, even if the wall stepped in transit.
		s.requestID, s.requestCode = card.ID, card.Code
		s.requestExpires = received.Add(card.Remaining)
		s.requestTarget, s.requestLaunch = sel.Target, sel.Launch
	} else {
		s.startCard, s.startTarget, s.startLaunch, s.startEpoch = card.ID, sel.Target, sel.Launch, sel.Epoch
	}
	return nil
}

// A close or lock reduces access across the connection. A changed row or
// epoch cannot invalidate that intent. Stops and starts bind the full selection,
// sends and interrupts what leadStillShown compares.
func (s deskState) canSubmit(c desk.Confirmation) bool {
	switch c.Op {
	case clientapi.OpWindowClose, clientapi.OpDeskLock:
		return s.can(c.Op)
	case clientapi.OpLeadStop:
		if s.generation == nil || !s.generation.rootExpires.Equal(s.root.ExpiresAt) {
			return false
		}
	case clientapi.OpLeadSend:
		return s.sendStillShown(c)
	case clientapi.OpLeadInterrupt:
		return s.leadStillShown(c)
	}
	return s.selectionFor(c.Op) == c.Selection && s.can(c.Op)
}

// leadStillShown reports whether c, a send or an interrupt, still names the
// selected lead, its launch and this desk's window, and the desk offers it.
// Unlike for a stop or a start, whose selection must be the same in full, a
// changed coordinator count or start card does not matter.
func (s deskState) leadStillShown(c desk.Confirmation) bool {
	cur := s.selectionFor(c.Op)
	return cur.Target == c.Target && cur.Launch == c.Launch && cur.Role == c.Role && cur.Epoch == c.Epoch && s.can(c.Op)
}

// errReadFailed marks a failed read that an action made before it acted. Such
// a read ends the session like any other failed read: the refusal is not the
// action's, and the screen it would leave still holds what the desk could not
// confirm.
var errReadFailed = errors.New("read before the action failed")

// A value copy goes into each published screen. The card and epoch here
// are evidence for lookup only, independent of the current selection.
type pendingCommand struct {
	target string
	clientapi.ReceiptLookup
	result string
}

func (p pendingCommand) message() string {
	return fmt.Sprintf("%s: %s (%s)", p.Op, p.result, p.Command.CommandID)
}

// Keep a bounded value copy in each screen. Never evict a lost reply to
// make room for a new brake. The cursor is independent of the lead row.
type pendingCommands struct {
	items  [8]pendingCommand
	count  int
	cursor int // count while displaying a settled command's result
	// named is no command of this desk and takes no place of the table.
	named namedSend
}

// blocksBrake reports whether a brake-stop of target cannot be added: the table
// is full, or a command to target other than a send or an interrupt is
// unresolved.
func (p *pendingCommands) blocksBrake(target string) bool {
	if p.count == len(p.items) {
		return true
	}
	for _, item := range p.items[:p.count] {
		if item.target == target && !sendLike(item.Op) {
			return true
		}
	}
	return false
}

func (p *pendingCommands) current() pendingCommand {
	if p.cursor == p.count {
		return pendingCommand{}
	}
	return p.items[p.cursor]
}

func (p *pendingCommands) canCycle() bool {
	return p.count > 1 || (p.count == 1 && p.cursor == p.count)
}

func (p *pendingCommands) next() {
	p.cursor++
	if p.cursor >= p.count {
		p.cursor = 0
	}
}

// The submission gate has checked capacity and target before dispatch.
// add reports false, and adds nothing, when the table is full.
func (p *pendingCommands) add(item pendingCommand) bool {
	if p.full() {
		return false
	}
	p.cursor = p.count
	p.items[p.cursor] = item
	p.count++
	return true
}

func (p *pendingCommands) full() bool { return p.count >= len(p.items) }

func (p *pendingCommands) settle() {
	copy(p.items[p.cursor:], p.items[p.cursor+1:p.count])
	p.count--
	p.items[p.count] = pendingCommand{}
	// Repeated receipt keys must never silently switch to another ID.
	p.cursor = p.count
}

// submit uses the worker's refreshed facts and checks time-sensitive permissions
// again after the verified screen has been published.
func (s *deskState) submit(ctx context.Context, c deskRPC, shown desk.Confirmation, outcome *string) error {
	// A command needs a place for its unresolved ID: nothing is added to a
	// full table, whatever the view offered.
	if s.generation.cancelled.Load() || !s.canSubmit(shown) || (!revocation(shown.Op) && s.pending.full()) {
		s.note = "Selection or permission changed. Action cancelled."
		return nil
	}
	if revocation(shown.Op) {
		return s.revoke(ctx, c, shown.Op, outcome)
	}
	if shown.Op == clientapi.OpLeadSend {
		return s.submitSend(ctx, c, shown, outcome)
	}
	id := freshID()
	cmd := clientapi.LeadCommand{Version: 1, CommandID: id, Launch: shown.Launch}
	if shown.Op != clientapi.OpBrakeStop {
		cmd.WindowEpoch = shown.Epoch
	}
	if shown.Op == clientapi.OpLeadStart {
		cmd.Card = shown.CardID
		s.clearCard()
	}
	var raw json.RawMessage
	item := pendingCommand{shown.Target, clientapi.ReceiptLookup{Op: shown.Op, Command: cmd}, "unknown"}
	s.pending.add(item)
	s.note, *outcome = "", ""
	if shown.Op == clientapi.OpLeadInterrupt {
		s.interrupted = interruptMark{shown.Target, time.Now()}
	}
	if err := c.Call(ctx, shown.Target, shown.Op, cmd, &raw); err != nil {
		if reason, before := clientapi.InterruptRefusalReason(err); before {
			// The daemon refused the interrupt before its admission: nothing
			// was admitted or written. The session and the window stay.
			s.pending.settle()
			s.setResult(outcome, interruptRefusedWords(reason), item.lead(), false)
			return nil
		}
		var refused *clientapi.Error
		if errors.As(err, &refused) {
			s.pending.settle()
			s.setResult(outcome, refused.Error()+" ("+id+")", item.lead(), false)
			return nil
		}
		return err
	}
	_, err := s.readReceipt(raw, outcome)
	return err
}

func (s *deskState) readReceipt(raw json.RawMessage, outcome *string) (clientapi.LeadReceipt, error) {
	item := &s.pending.items[s.pending.cursor]
	receipt, err := clientapi.DecodeDeskReceipt(raw, item.Command.CommandID)
	if err != nil {
		return receipt, err
	}
	item.result = deskReceiptResult(item.Op, receipt)
	s.note, *outcome = "", ""
	if receipt.Result == "uncertain" && !(item.Op == clientapi.OpLeadInterrupt && interruptSettled(receipt.Reason)) {
		return receipt, nil
	}
	s.setResult(outcome, item.message(), item.lead(), receipt.Result == "uncertain")
	s.pending.settle()
	return receipt, nil
}

// Only the explicit lookup key calls this. A refusal, malformed reply or
// broken connection says nothing about the original command's outcome.
func (s *deskState) lookupReceipt(ctx context.Context, c deskRPC, outcome *string) error {
	var raw json.RawMessage
	item := s.pending.current()
	err := c.Call(ctx, item.target, clientapi.OpReceiptLookup, item.ReceiptLookup, &raw)
	if err == nil {
		_, err = s.readReceipt(raw, outcome)
	}
	if err != nil {
		s.note = "Receipt unavailable."
		var refusal *clientapi.Error
		if !errors.As(err, &refusal) {
			return errDeskDropped
		}
	}
	return nil
}

// deskReceiptResult displays only refusal words the desk knows.
func deskReceiptResult(op string, receipt clientapi.LeadReceipt) string {
	if op == clientapi.OpLeadSend {
		return sendResultWords(receipt)
	}
	if op == clientapi.OpLeadInterrupt {
		return interruptResultWords(receipt)
	}
	if op == clientapi.OpLeadStart && receipt.Result == "not-done" {
		if receipt.Reason == wire.PreflightRefused {
			return "refused"
		}
		if suffix, ok := strings.CutPrefix(receipt.Reason, wire.PreflightRefused+"-"); ok {
			if code := wire.PreflightCode(suffix); code != wire.PreflightRefused {
				return "refused: " + code
			}
			return "refused"
		}
	}
	return receipt.Result
}

// Only directory identity words may be interpolated in a confirmation.
func confirmable(role string) bool {
	return role != "" && len(role) <= 128 && strings.Trim(role, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789./_-") == ""
}
