package main

import (
	"context"
	"errors"
	"net"
	"strings"
	"syscall"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/terminalconsole/leadctl/desk"
	"ataniq/internal/viewwire"
)

func publish(ctx context.Context, updates chan<- *deskScreen, s *deskScreen) bool {
	select {
	case updates <- s:
		return true
	case <-ctx.Done():
		return false
	}
}

// Only the last notice, the word on a confirmation that the lost connection ended,
// unresolved receipts and, with them, the message that the daemon named (see
// namedSend) survive a reconnect. Never carry window state,
// grants, confirmations or keyboard input across it.
type deskOutcome struct {
	note     string
	result   commandResult // the lead of note, as in deskState
	pending  pendingCommands
	unsent   unsentPrompt
	dropNote string   // the last note of dropEndedSends
	dropped  []string // command IDs of its sends, oldest first, at most maxDropped
}

func (o deskOutcome) viewer() deskState {
	return deskState{note: o.note, result: o.result, pending: o.pending, unsent: o.unsent}
}

// Read only after the worker stops, including when the terminal failed
// before it could paint the last submission. Never interpolate an error,
// directory field, notice or payload from the peer into this diagnostic.
func (o *deskOutcome) diagnostic() string {
	var lines []string
	for _, id := range o.dropped { // local too: freshID()
		lines = append(lines, droppedSend(id))
	}
	for _, p := range o.pending.items[:o.pending.count] {
		// Both fields are local: a binding constant and freshID().
		lines = append(lines, p.Op+": Outcome unknown for command "+p.Command.CommandID)
	}
	return strings.Join(lines, "\n")
}

func (outcome *deskOutcome) manageDesk(ctx context.Context, conn net.Conn, dial func() (net.Conn, error), views *Views, updates chan<- *deskScreen, keys <-chan deskKey) error {
	defer views.Close()
	c, err := openDesk(ctx, conn)
	if err != nil {
		return err
	}
	for {
		err = connectedDesk(ctx, c, dial, views, updates, keys, outcome)
		c.Close()
		if ctx.Err() != nil {
			return nil
		}
		if !errors.Is(err, errDeskDropped) {
			return err
		}
		if !publish(ctx, updates, &deskScreen{deskState: outcome.viewer(), waiting: "disconnected; reconnecting as viewer"}) {
			return nil
		}
		c, err = reconnectDesk(ctx, dial)
		if err != nil {
			return err
		}
	}
}

func openDesk(ctx context.Context, conn net.Conn) (*clientapi.DeskClient, error) {
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	return clientapi.OpenDesk(conn)
}

// A daemon restart can leave the socket absent or without a listener.
// A live daemon may still be closing our last parent. Give that gate a
// bounded number of attempts. Every attempt authenticates the new socket.
func reconnectDesk(ctx context.Context, dial func() (net.Conn, error)) (*clientapi.DeskClient, error) {
	const maxRefusals = 4
	refusals := 0
	for delay := 250 * time.Millisecond; ; delay = min(delay*2, 2*time.Second) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
		conn, err := dial()
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
			continue
		}
		if err != nil {
			return nil, err
		}
		c, err := openDesk(ctx, conn)
		var refusal *clientapi.Error
		if !errors.As(err, &refusal) || refusal.Code != clientapi.CodeForbidden {
			return c, err
		}
		refusals++
		if refusals == maxRefusals {
			return nil, err
		}
	}
}

var errDeskDropped = errors.New("desk connection ended")

// The notes on a recording.
const (
	playBusyNote        = "The last recording is still closing. Try again later."
	playUnavailableNote = "Recording unavailable."
	playClosedNote      = "Recording closed: the desk's state changed."
)

func connectedDesk(ctx context.Context, c *clientapi.DeskClient, dial func() (net.Conn, error), views *Views, updates chan<- *deskScreen, keys <-chan deskKey, outcome *deskOutcome) (ended error) {
	s := deskScreen{deskState: outcome.viewer()}
	s.playback = views.recordings.mayPlay()
	// asked is the confirmation on the screen while the worker has taken no key
	// at it, and askedAt its generation, which a cancelling key has cancelled.
	var asked unsentPrompt
	var askedAt *confirmationGeneration
	defer func() {
		if errors.Is(ended, errDeskDropped) && askedAt != nil && !askedAt.cancelled.Load() {
			s.unsent = asked
			// It takes the place of the last notice, but never of an uncertain one.
			if outcome.note != s.result.text || !s.result.uncertain {
				outcome.note = ""
			}
		}
		outcome.pending, outcome.result, outcome.unsent = s.pending, s.result, s.unsent
	}()
	var closeView func()
	endView := func() {
		if closeView != nil {
			closeView()
			closeView = nil
		}
		s.view = nil
		s.viewError = ""
	}
	defer endView()
	// endPlay closes the recording that is open, if any.
	endPlay := func() {
		if s.play != nil {
			s.play.close()
			s.play = nil
		}
	}
	defer endPlay()
	// shown is the screen last published, and nil once a screen that is not
	// made from s has replaced it.
	var shown *deskScreen
	// Every read reconciles the output stream against its previous binding
	// before the worker can publish the new row.
	readOnce := func(read context.Context) error {
		old := s.selection()
		err := s.refresh(read, c)
		now := s.selection()
		if old.Target != now.Target || old.Launch != now.Launch || !s.can(viewwire.OpViewOpen) {
			endView()
		}
		// A recording hides the row, so it goes when the row is another lead's,
		// may no longer be played, or something waits for the owner. After a
		// read that failed the status is unknown, which ends it too. A new launch
		// of the same lead does not.
		if s.play != nil && (old.Target != now.Target || !s.viewAt(time.Now()).Play) {
			endPlay()
			s.note = playClosedNote
		}
		if err != nil {
			return errors.Join(errReadFailed, err)
		}
		return nil
	}
	// A confirmation's pre-submit read can supply the first refusal too.
	// Retry only the reads, starting with hello on this authenticated parent.
	refresh := func(err error) error {
		read, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err == nil {
			err = readOnce(read)
		}
		const maxRetries = 2
		for retries := 0; errors.Is(err, errStaleDirectory) && retries < maxRetries; retries++ {
			s.confirm = desk.Confirmation{}
			endView()
			shown = nil
			if !publish(read, updates, &deskScreen{deskState: deskState{note: s.note, result: s.result, pending: s.pending, unsent: s.unsent}, waiting: "refreshing directory"}) {
				return read.Err()
			}
			err = readOnce(read)
		}
		return err
	}
	recoverCall := func(err error) error {
		var refusal *clientapi.Error
		switch {
		case err == nil:
			return nil
		case errors.Is(err, errStaleDirectory):
			if err := refresh(err); err != nil {
				return refreshError(err)
			}
			s.note = "Directory changed. Action cancelled."
			return nil
		case errors.Is(err, errReadFailed):
			return refreshError(err)
		case errors.As(err, &refusal):
			s.note = refusal.Error()
			s.confirm = desk.Confirmation{}
			return nil
		case errors.Is(err, clientapi.ErrBadResponse):
			return err
		default:
			return errDeskDropped
		}
	}
	if err := refresh(nil); err != nil {
		return refreshError(err)
	}
	// The recording state is listed off this goroutine, which never waits
	// for the disk; without the key recordings nothing is listed.
	watch := recordingWatch{src: views.recordings}
	watch.poll(&s.deskState, views.now())
	tick := time.NewTicker(views.refreshEvery)
	defer tick.Stop()
	// A periodic read, a recording answer or a deadline that changes nothing
	// publishes no screen, since each new one drains the keys typed at the
	// last one. A key typed during such a read then acts after it.
	republish := true
	for {
		if !s.promptLive() {
			// The terminal can cancel a prompt by itself, as at a paint
			// that cannot show it, so the clearing is always published.
			if s.confirm != (desk.Confirmation{}) || s.send != (sendPrompt{}) {
				republish = true
			}
			s.confirm, s.send = desk.Confirmation{}, sendPrompt{}
		}
		if republish {
			shown = new(deskScreen)
			*shown = s
			if !publish(ctx, updates, shown) {
				return nil
			}
		}
		republish = true
		asked, askedAt = s.openPrompt()
		var viewDone <-chan struct{}
		if s.view != nil {
			viewDone = s.view.Done()
		}
		select {
		case <-ctx.Done():
			return nil
		case <-c.Done():
			return errDeskDropped
		case <-viewDone:
			// The child can disconnect while the parent stays live. A
			// subsequent v must open a fresh stream for the displayed row.
			state := s.view.State()
			endView()
			if state != StateClosed {
				s.viewError = state
			}
		case <-tick.C:
			if err := refresh(nil); err != nil {
				return refreshError(err)
			}
			// Not inside refresh: its other callers write their own note after it.
			s.dropEndedSends(outcome)
			watch.poll(&s.deskState, views.now())
			republish = !s.unchanged(shown)
		case r := <-watch.result:
			republish = watch.take(&s.deskState, r, views.now())
		case <-watch.late:
			republish = watch.expire(&s.deskState, views.now())
		case k := <-keys:
			// A key for a superseded screen never acts. The terminal's loop
			// drops such keys before this and tells the user (see missedKey).
			if k.screen != shown {
				continue
			}
			// A y typed at the prompt that is gone does nothing, and must not
			// take the word on it off the screen.
			if shown.wants(missedKey{key: k.key}, time.Now()) {
				s.unsent = unsentPrompt{}
			}
			// The second layer that keeps keys from a lead while a recording is
			// shown. The terminal's loop, which is the first, sends only p.
			if s.play != nil {
				if k.key == 'p' {
					endPlay()
				}
				continue
			}
			// The keyboard reader has applied the text to the compose
			// screen's draft. Only its two keys come here.
			if s.compose != nil {
				switch k.key {
				case keyReview:
					s.review()
				case keyComposeClose:
					s.closeCompose()
				}
				continue
			}
			if s.promptLive() {
				prompt := s.confirm
				s.confirm, askedAt = desk.Confirmation{}, nil
				if k.key == 'y' && s.can(prompt.Op) && shown.fits(k.rows, k.cols) {
					call, cancel := context.WithTimeout(ctx, 50*time.Second)
					err := readOnce(call)
					if err == nil {
						if !shown.generation.cancelled.Load() && s.canSubmit(prompt) {
							verified := s
							verified.submitting = make(chan uint64, 1)
							if !publish(call, updates, &verified) {
								cancel()
								return call.Err()
							}
							// The completed paint synchronizes with every input
							// read for the old prompt, including queued cancellations.
							select {
							case resize := <-verified.submitting:
								if resize != k.resize {
									shown.generation.cancelled.Store(true)
								}
							case <-call.Done():
								cancel()
								return call.Err()
							}
							err = s.submit(call, c, prompt, &outcome.note)
							if err == nil && prompt.Op == clientapi.OpWindowClose {
								err = readOnce(call)
							}
						} else {
							s.note = "Selection or permission changed. Action cancelled."
						}
					}
					cancel()

					if e := recoverCall(err); e != nil {
						return e
					}
				}
				continue
			}
			if k.key == 'n' && s.pending.canCycle() {
				s.pending.next()
				s.note, outcome.note = "", ""
				continue
			}
			if k.key == 'r' && s.pending.current().Op != "" {
				call, cancel := context.WithTimeout(ctx, 5*time.Second)
				err := s.lookupReceipt(call, c, &outcome.note)
				cancel()
				if err != nil {
					return err
				}
				continue
			}
			if k.key == 'j' || k.key == 'k' {
				if !s.moveSelection(k.key) {
					continue
				}
				s.forgetResult(&outcome.note)
				endView()
				if err := refresh(nil); err != nil {
					return refreshError(err)
				}
				watch.poll(&s.deskState, views.now())
				continue
			}
			if k.key == 'p' && s.viewAt(time.Now()).Play {
				endView()
				row, pane := s.row(), playPane(k.rows, k.cols)
				play, err := views.recordings.openPlayback(playSinkFor(views, row.Target), row, pane.Rows, pane.Cols)
				switch {
				case errors.Is(err, errPlayBusy):
					s.note = playBusyNote
				case err != nil:
					s.note = playUnavailableNote
				default:
					s.play = play
					switch s.note {
					case playBusyNote, playUnavailableNote, playClosedNote:
						s.note = "" // no longer true when this recording closes
					}
				}
				continue
			}
			for _, b := range bindings {
				if b.key != k.key || !s.can(b.op) {
					continue
				}
				var err error
				call, cancel := context.WithTimeout(ctx, 5*time.Second)
				switch b.op {
				case viewwire.OpViewOpen:
					if s.view != nil {
						endView()
					} else {
						row := s.row()
						pane, _ := deskPane(row, min(k.rows, deskgrid.MaxRows), min(k.cols, deskgrid.MaxCols), 1)
						s.view, closeView, err = openOutput(call, c, dial, row, views, pane.Rows, pane.Cols)
						s.viewError = ""
						if err != nil {
							s.viewError = "View unavailable"
							if errors.Is(err, ErrRestartCap) {
								s.viewError = StateRestartsCap
							}
							err = nil
						}
					}
				case clientapi.OpWindowRequest, clientapi.OpStartRequest:
					err = s.request(call, c, b.op)
					if err == nil {
						err = readOnce(call)
					}
				case clientapi.OpLeadSend:
					s.openCompose()
				default:
					s.generation = new(confirmationGeneration)
					if b.op == clientapi.OpLeadStop {
						s.generation.rootExpires = s.root.ExpiresAt
					}
					s.confirm = desk.Confirmation{Selection: s.selectionFor(b.op), Op: b.op}
				}
				cancel()
				if e := recoverCall(err); e != nil {
					return e
				}
				break
			}
		}
	}
}

func refreshError(err error) error {
	var refusal *clientapi.Error
	if errors.As(err, &refusal) {
		return refusal
	}
	if errors.Is(err, clientapi.ErrBadResponse) {
		return err
	}
	return errDeskDropped
}
