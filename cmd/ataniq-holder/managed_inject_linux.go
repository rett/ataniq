//go:build linux && ataniq_devlaunch

package main

// The inject part of the dev launch build's managed session (an optional part
// of managed_seam_linux.go). It is never in a release build. It gives the
// holder's inject handler a deliverer for the managed session, so that the
// daemon's lead.send reaches the lead, but only when the send table
// (sendtable.Sendable) accepts the start's runtime, version, permission mode
// and managed settings file:
//
//   - the runtime and the version are those of the inputs that the managed
//     start judged;
//   - the managed settings file's SHA-256 is the one of those inputs, which the
//     start checked against the file it hashed before the session began;
//   - the permission mode is the one of the managed file's start card, and
//     counts only when an argument of the agent after the first is that word
//     or ends in "=" and that word (the rule of the daemon's dev define).
//
// None of them is a field a lead could write. A missing card, an empty mode or
// a mode missing from the arguments is not sendable, and so is a launch whose
// capture part was not taken: the bridge needs the tracker of the one OSC 7501
// status-report hook, which only the capture attaches. Without a match the
// handler keeps no deliverer and answers disabled as before, and the status
// never says takes_messages.
//
// With a match the deliverer is set before the service is made, and sending
// is turned on only by the part's start, once the start was released: it
// makes the bridge over the session and the fence's deliverer
// (injectbridge.NewDeliverer) with the same mode. Until then, once the seam
// has judged the start not successful (partStart.Stopped), and once the
// session is done, the deliverer writes nothing and answers not-now,
// not-ready, nothing, and the status says no. The status says
// takes_messages exactly while sending is on, the start has not been judged
// unsuccessful and the session's Done is open: also while the server is
// closing or finishing, when it refuses a send busy itself.
//
// A start step that turns sending on just before the seam's deadline and
// returns just after it is judged late. Between the moment it turned sending
// on and the seam's closing of Stopped, a delivery can begin and the status
// can say takes_messages. Sending stops once the seam has judged the start not
// successful; a delivery that began before that judgement may still be
// written, through the whole fence.
//
// Before the fence, in this order, the deliverer
//
//  1. answers a message id it took before refused, text, nothing, with the
//     detail "the message id was used before", and writes nothing;
//  2. otherwise records the id as consumed, before anything is written;
//  3. refuses a text whose first line is not exactly the daemon's header of a
//     desk send for that id (command.HeaderLine, the sender ataniq and the
//     kind desk), whose body, after the first newline, the body rule of the
//     injection library refuses (command.CheckBody: no other line may carry
//     the marker of a header), or whose body holds a character that draws
//     nothing (the Unicode properties Other_Default_Ignorable_Code_Point and
//     Variation_Selector, which the desk refuses too). Each refusal is
//     refused, text, nothing, with a fixed detail that repeats no text.
//
// Only then is the fence run: header line first, one bracketed paste, a
// second check, one Enter. A repeated id is a replay, because the desk uses a
// new id for every try, and the wire has no other outcome for it. The ids
// are kept in memory, the newest injectIDsKept of the launch, and not in a
// durable log: a holder that restarts is a new launch with a new session,
// and the daemon never sends again by itself.
//
// The fence compares the mode with the mode the lead's screen shows, in the
// screen's own short names. A mode those names do not know reads as a screen
// that is not recognised, so the fence then writes nothing.

import (
	"context"
	"strings"
	"sync"
	"unicode"

	"ataniq/internal/inject/command"
	"ataniq/internal/inject/osc7501"
	"ataniq/internal/inject/sendtable"
	"ataniq/internal/leadholder/injectbridge"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/managedprovision"
)

// The dev launch build's optional parts, in their one fixed order: the
// capture first, because the inject part reads in its prepare the tracker
// that the capture's prepare hands over, and the prepare steps run one after
// the other in this order under one deadline; then the inject part; and the
// record part (managed_record_linux.go) last, since it needs nothing of the
// others, and its prepare, a group lookup that may be slow, so runs after
// theirs and cannot take their time.
func init() {
	managedParts = append(managedParts,
		managedPart{name: "capture", prepare: prepareCapture},
		managedPart{name: "inject", prepare: prepareInject},
		managedPart{name: "record", prepare: prepareRecord},
	)
}

// sendableFn is the send table's answer. Only the holder's tests replace it.
var sendableFn = sendtable.Sendable

// newInner makes the fence's deliverer over the session. Only the holder's
// tests replace it.
var newInner = func(s *session.Session, cfg injectbridge.Config, mode string) serve.Deliverer {
	return injectbridge.NewDeliverer(injectbridge.New(s, cfg), mode)
}

// injectKind is the kind word of the header of a desk send (the desk client
// API's SendKind, which this command may not import; a test holds the two
// equal).
const injectKind = "desk"

// injectIDsKept is how many consumed message ids the part keeps for a
// launch: the newest ones, the oldest evicted first.
const injectIDsKept = 1024

// The details of the part's answers: printable ASCII, and never a value of
// the text.
const (
	injectNotOn      = "the holder does not take messages now"
	injectUsedBefore = "the message id was used before"
	injectBadHeader  = "the first line of the text is not the header of this message"
	injectBadBody    = "the body of the text breaks the rules of a message"
	injectBlankChar  = "the body of the text has a character that draws nothing"
)

// injectPart is the part's state for one launch. It is the deliverer the
// handler is given.
type injectPart struct {
	key     sendtable.SendKey
	tracker *osc7501.Tracker

	mu      sync.Mutex
	inner   serve.Deliverer // nil until the start turned sending on
	done    <-chan struct{} // the session's Done
	stopped <-chan struct{} // the start's Stopped
	ids     injectIDs
}

// prepareInject works out from the launch whether a message may be sent, and
// gives the part's serve and start steps only when it may.
func prepareInject(cfg *session.Config, l partLaunch) (partSteps, error) {
	tracker := captureTracker.Swap(nil)
	key, ok := injectKey(l.Inputs)
	if !ok || tracker == nil || statusHooks(cfg.OSC) != 1 || sendableFn(key) != nil {
		return partSteps{}, nil
	}
	p := &injectPart{key: key, tracker: tracker, ids: newInjectIDs(injectIDsKept)}
	return partSteps{serve: p.serve, start: p.start}, nil
}

// statusHooks counts the OSC 7501 hooks of a configuration.
func statusHooks(hooks []session.OSCHook) int {
	n := 0
	for _, h := range hooks {
		if h.Cmd == injectbridge.OSCCommand {
			n++
		}
	}
	return n
}

// injectKey is the send key of the start, from what the start verified: the
// inputs' runtime, version and managed settings SHA-256, and the permission
// mode of the managed file's card when the agent's arguments carry it.
func injectKey(mi sandboxstart.ManagedInputs) (sendtable.SendKey, bool) {
	m, err := managedprovision.Decode(mi.Raw)
	if err != nil || m.Card == nil {
		return sendtable.SendKey{}, false
	}
	// The mode is never empty here: Decode refuses a card whose mode does
	// not follow the card's grammar (one to 32 bytes), and Sendable refuses
	// a key with an empty part in any case.
	mode := m.Card.Provider.PermissionMode
	if !modeInArgv(mode, mi.Inputs.AgentArgv) {
		return sendtable.SendKey{}, false
	}
	in := mi.Inputs
	return sendtable.SendKey{
		Runtime: in.Runtime, Version: in.RuntimeVersion, PermissionMode: mode,
		SettingsSHA256: in.Sources.ManagedSettingsSHA256,
	}, true
}

// modeInArgv reports whether an argument of the agent after the first is the
// mode or ends in "=" and the mode: the rule of devModeInArgv in the daemon
// (internal/leaddaemon/devlaunch_define_linux.go), which this command may not
// import. It knows no grammar of the provider's arguments, so it does not know
// which option a word belongs to: a word equal to the mode may be the value of
// another option, and the agent may run in another mode than the card names.
// What binds the real mode is the fence's comparison with the mode the lead's
// screen shows. A grammar of the provider's arguments is needed before a row
// with a mode is added to the send table.
func modeInArgv(mode string, argv []string) bool {
	if len(argv) < 2 {
		return false
	}
	for _, w := range argv[1:] {
		if w == mode || strings.HasSuffix(w, "="+mode) {
			return true
		}
	}
	return false
}

// serve gives the handler the part as its deliverer, and the status its
// answer.
func (p *injectPart) serve(ic *serve.InjectConfig) error {
	ic.Deliverer = p
	ic.TakesMessages = p.takes
	return nil
}

// start turns sending on over the released session.
func (p *injectPart) start(st partStart) error {
	inner := newInner(st.Session, injectbridge.Config{Runtime: p.key.Runtime, Version: p.key.Version, Tracker: p.tracker}, p.key.PermissionMode)
	p.on(inner, st.Session.Done(), st.Stopped)
	return nil
}

// on turns sending on: inner delivers until done or stopped is closed.
func (p *injectPart) on(inner serve.Deliverer, done, stopped <-chan struct{}) {
	p.mu.Lock()
	p.inner, p.done, p.stopped = inner, done, stopped
	p.mu.Unlock()
}

// live returns the inner deliverer while sending is on, and nil otherwise. It
// never waits.
func (p *injectPart) live() serve.Deliverer {
	p.mu.Lock()
	inner, done, stopped := p.inner, p.done, p.stopped
	p.mu.Unlock()
	if inner == nil || isShut(done) || isShut(stopped) {
		return nil
	}
	return inner
}

// isShut says c is closed, without waiting. A nil channel is never closed.
func isShut(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// takes says the holder takes messages now: the status's answer.
func (p *injectPart) takes() bool { return p.live() != nil }

// Deliver applies the part's rules and, when the text passes them, runs the
// fence once (see the file's comment).
func (p *injectPart) Deliver(ctx context.Context, messageID, text string) wire.InjectResult {
	inner := p.live()
	if inner == nil {
		return wire.InjectResult{Outcome: wire.InjectOutcomeNotNow, Reason: wire.InjectReasonNotReady, Written: wire.InjectWrittenNothing, Detail: injectNotOn}
	}
	if !p.consume(messageID) {
		return injectRefused(injectUsedBefore)
	}
	header, body, ok := strings.Cut(text, "\n")
	if !ok || header != command.HeaderLine(messageID, command.Daemon(), injectKind) {
		return injectRefused(injectBadHeader)
	}
	if reason, _ := command.CheckBody(body); reason != "" {
		// CheckBody's own detail names a code point: it is not passed on.
		return injectRefused(injectBadBody)
	}
	if strings.ContainsFunc(body, drawsNothing) {
		return injectRefused(injectBlankChar)
	}
	return inner.Deliver(ctx, messageID, text)
}

// consume records id as consumed, and says false when it was before.
func (p *injectPart) consume(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ids.add(id)
}

// injectRefused is the answer refused, text, nothing with detail.
func injectRefused(detail string) wire.InjectResult {
	return wire.InjectResult{Outcome: wire.InjectOutcomeRefused, Reason: wire.InjectReasonText, Written: wire.InjectWrittenNothing, Detail: detail}
}

// drawsNothing reports a character that is printable and draws nothing.
func drawsNothing(r rune) bool {
	return unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) || unicode.Is(unicode.Variation_Selector, r)
}

// injectIDs is a bounded set of message ids: the newest ones, in a ring in
// the order they came.
type injectIDs struct {
	set  map[string]struct{}
	ring []string
	next int // the slot the next id takes, holding the oldest once full
}

func newInjectIDs(n int) injectIDs {
	return injectIDs{set: make(map[string]struct{}, n), ring: make([]string, 0, n)}
}

// add records id and says true, or says false when the set holds it. A full
// set evicts its oldest id for the new one.
func (s *injectIDs) add(id string) bool {
	if _, ok := s.set[id]; ok {
		return false
	}
	if len(s.ring) < cap(s.ring) {
		s.ring = append(s.ring, id)
	} else {
		delete(s.set, s.ring[s.next])
		s.ring[s.next] = id
		s.next = (s.next + 1) % len(s.ring)
	}
	s.set[id] = struct{}{}
	return true
}
