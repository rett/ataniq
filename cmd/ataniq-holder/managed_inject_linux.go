//go:build linux && ataniq_devlaunch

package main

// The inject part of the dev launch build's managed session (an optional part
// of managed_seam_linux.go). It is never in a release build. It gives the
// holder's inject handler a deliverer for the managed session, so that the
// daemon's lead.send reaches the lead, but only when the send table
// (sendtable.Sendable) accepts the start's runtime, version, permission mode,
// managed settings file and environment. The table has one row, a candidate:
// the provider lead of the dev agent kit. The parts of the key:
//
//   - the runtime and the version are those of the inputs that the managed
//     start judged;
//   - the managed settings file's SHA-256 is the one of those inputs, which the
//     start checked against the file it hashed before the session began;
//   - the permission mode is the one of the managed file's start card, and
//     counts only when the agent's arguments are exactly in the agent kit's
//     form and carry that mode in their one --permission-mode= option
//     (modeInArgv). This rule is stricter than the daemon's dev define,
//     which only judges whether a definition's card and arguments agree and
//     sends nothing: the holder decides what may be sent, and a word that
//     merely equals the mode may be the value of another option;
//   - the environment is the agent's own entries of the managed file and the
//     terminal's TERM, COLORTERM and LANG, as one SHA-256 (injectKey says what
//     the start checks of them).
//
// None of them is a field a lead could write. A missing card, an empty mode,
// arguments that are not in the kit's form or do not carry the card's mode
// are not sendable, and so is a launch whose capture part was not taken: the
// bridge needs the tracker of the one OSC 7501 status-report hook, which only
// the capture attaches. Without a match the handler keeps no deliverer and
// answers disabled as before, and the status never says takes_messages. Once
// the start was released, the part's start step writes one journal line:
// sendable, or the code word of the first check that refused the launch
// (prepareInject). The word sendable says that every check of the launch
// passed, not that sending is on: a start that the seam judged late writes it
// too, and only the event line start-late shows that sending did not stay on.
// A refused start writes no line of the part, so the line appears for a
// started lead only.
//
// With a match the deliverer is set before the service is made, and sending
// is turned on only by the part's start, once the start was released: it
// makes the bridge over the session and the fence's deliverer, the one that
// removes its own earlier text (injectbridge.NewRemovingDeliverer), with the
// same mode. Until then, once the seam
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
// None of these refusals wrote a byte, and none changes what the fence's
// deliverer remembers.
//
// Only then is the fence run: the removal of the holder's own earlier text when
// the composer holds it, then the header line first, one bracketed paste, a
// second check, one Enter. For the removal the fence's deliverer remembers, in
// memory and for this launch only, the text it pasted last. A key is written
// only for a version that has one in the tested table, and none has one today:
// a composer that holds text, the holder's own or another's, is then left as it
// is and answered not-now, composer, nothing. With a key, an answer that says
// nothing was written of the message can come after removal keys; its keys count
// them, and so does the state of its line in the event log. A refusal of the
// fence, and the answer composer, come before any key.
//
// A repeated id is a replay, because the desk uses a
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
	"slices"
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
// the other in this order under one deadline; then the inject part; then the
// interrupt part (managed_interrupt_linux.go), which needs nothing of the
// others and whose prepare only looks at a table; and the record part
// (managed_record_linux.go) last, since it needs nothing of the others, and
// its prepare, a group lookup that may be slow, so runs after theirs and
// cannot take their time.
func init() {
	managedParts = append(managedParts,
		managedPart{name: "capture", prepare: prepareCapture},
		managedPart{name: "inject", prepare: prepareInject},
		managedPart{name: "interrupt", prepare: prepareInterrupt},
		managedPart{name: "record", prepare: prepareRecord},
	)
}

// sendableFn is the send table's answer. Only the holder's tests replace it.
var sendableFn = sendtable.Sendable

// newInner makes the fence's deliverer over the session, one that removes its
// own earlier text. Only the holder's tests replace it.
var newInner = func(s *session.Session, cfg injectbridge.Config, mode string) serve.Deliverer {
	return injectbridge.NewRemovingDeliverer(injectbridge.New(s, cfg), mode)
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

// The code words of the part's one journal line of a started launch: every
// check of the launch passed (sendable), or the first check that refused it,
// in the order prepareInject runs them. None of them says that sending is on.
const (
	injectSendable   = "sendable"             // every check passed; a start judged late writes it too
	injectNoCard     = "not-sendable-card"    // the managed file does not decode, or has no card
	injectBadArgv    = "not-sendable-argv"    // the arguments are not the kit's form with the card's mode
	injectNoTracker  = "not-sendable-tracker" // no tracker was handed over: the capture was not taken
	injectBadHooks   = "not-sendable-hooks"   // not exactly one status-report hook
	injectNotInTable = "not-sendable-table"   // the send table refuses the key
)

// prepareInject works out from the launch whether a message may be sent, and
// gives the part's serve step only when it may. It writes nothing itself: it
// keeps the word of the first check that refused the launch, or the word
// sendable when every check passed, and its start step writes that word as
// the part's one journal line, once the start was released, also when the
// seam judges that step late. A refused start runs no start step, so
// it writes no line of the part, and the line can never take the room on a
// full journal stream that the holder's refusal line needs. The line carries
// no value of the key, no error text, no path and no argument. Sending turns
// on only at the part's start.
func prepareInject(cfg *session.Config, l partLaunch) (partSteps, error) {
	// The tracker is taken first, so that no later launch finds it.
	tracker := captureTracker.Swap(nil)
	key, code := injectKey(l.Inputs)
	switch {
	case code != "":
	case tracker == nil:
		code = injectNoTracker
	case statusHooks(cfg.OSC) != 1:
		code = injectBadHooks
	case sendableFn(key) != nil:
		code = injectNotInTable
	}
	if code != "" {
		return partSteps{start: func(st partStart) error {
			st.Launch.Journal(code, nil)
			return nil
		}}, nil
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
// inputs' runtime, version and managed settings SHA-256, the permission mode of
// the managed file's card when the agent's arguments carry it, and the SHA-256
// of the environment. It returns the key and "", or the code word of the check
// that refused it: injectNoCard or injectBadArgv.
//
// The environment is the agent's own entries (agent.env of root's file) and
// TERM, COLORTERM and LANG of the terminal, an empty value included, because
// they decide what the lead draws. TZ stays out: it differs by machine and only
// moves the text of a clock. What the start checks of them:
//
//   - JudgeManaged takes agent.env of root's file into Inputs.AgentEnv, and the
//     profile refuses a repeated name and a reserved one, TERM, COLORTERM and
//     LANG among them;
//   - the agent gets the profile's own variables and these, nothing else,
//     because the plan clears the environment (ExtraEnv);
//   - the names and values of agent.env are part of the profile digest, and the
//     start refuses a plan whose digest is not the pinned one. Of the terminal's
//     variables that digest holds the names only. Their values are in root's
//     file, and the start refuses a file whose SHA-256 is not the approved one.
//
// So the key names what the agent really got, and no field a lead could write.
// The variables that the profile itself sets are not in the key. Nor does it cover
// the client's own settings in the lead's home or the values of the model and
// effort arguments, which may also change what the lead draws.
func injectKey(mi sandboxstart.ManagedInputs) (sendtable.SendKey, string) {
	m, err := managedprovision.Decode(mi.Raw)
	if err != nil || m.Card == nil {
		return sendtable.SendKey{}, injectNoCard
	}
	// The mode is never empty here: Decode refuses a card whose mode does
	// not follow the card's grammar (one to 32 bytes), and Sendable refuses
	// a key with an empty part in any case.
	mode := m.Card.Provider.PermissionMode
	if !modeInArgv(mode, mi.Inputs.AgentArgv) {
		return sendtable.SendKey{}, injectBadArgv
	}
	in := mi.Inputs
	env := make([]string, 0, len(in.AgentEnv)+3)
	for _, e := range in.AgentEnv {
		env = append(env, e.Name+"="+e.Value)
	}
	env = append(env, "TERM="+in.Terminal.Term, "COLORTERM="+in.Terminal.ColorTerm, "LANG="+in.Terminal.Lang)
	return sendtable.SendKey{
		Runtime: in.Runtime, Version: in.RuntimeVersion, PermissionMode: mode,
		SettingsSHA256: in.Sources.ManagedSettingsSHA256, AgentEnvSHA256: sendtable.EnvSHA256(env),
	}, ""
}

// The provider's argument grammar, as far as the holder accepts it: the
// options and flags the agent kit writes after the agent's path in a
// provider lead's argv (qualification/devlaunch/agent-kit.sh, its render
// function for the provider lead), which are their one source. A new option
// of the kit needs a change here.
const injectModeOption = "--permission-mode"

var (
	// injectArgOptions are the options of the form --NAME=VALUE.
	injectArgOptions = []string{"--model", "--effort", injectModeOption}
	// injectArgFlags are the bare flags.
	injectArgFlags = []string{"--strict-mcp-config", "--continue"}
)

// modeInArgv reports whether argv is exactly in the agent kit's form and
// carries mode. argv[0], the agent's path, is not judged here (the start
// checks it). There are at least two arguments. Every argument after the
// first, but the last, is one of injectArgOptions with "=" and a value that
// is not empty, or one of injectArgFlags, in any order, each at most once.
// The mode option is there exactly once, and its value is mode, byte for
// byte. The last argument is the prompt: not empty, and not starting with
// "-". Anything else is refused: a bare mode word, the two-word form of an
// option (whose second word could be the value of another option), another
// option or flag, and a second positional argument. The daemon's dev define
// (devModeInArgv) keeps a looser rule, since it sends nothing; the holder
// decides what may be sent, so it counts the mode only in this form. What
// then binds the mode the lead really runs in is the fence's comparison with
// the mode its screen shows.
func modeInArgv(mode string, argv []string) bool {
	if len(argv) < 2 {
		return false
	}
	prompt := argv[len(argv)-1]
	if prompt == "" || strings.HasPrefix(prompt, "-") {
		return false
	}
	seen := map[string]bool{}
	for _, w := range argv[1 : len(argv)-1] {
		name, value, isOption := strings.Cut(w, "=")
		if isOption {
			if !slices.Contains(injectArgOptions, name) || value == "" {
				return false
			}
		} else if !slices.Contains(injectArgFlags, name) {
			return false
		}
		if seen[name] {
			return false
		}
		seen[name] = true
		if name == injectModeOption && value != mode {
			return false
		}
	}
	return seen[injectModeOption]
}

// serve gives the handler the part as its deliverer, and the status its
// answer.
func (p *injectPart) serve(ic *serve.InjectConfig) error {
	ic.Deliverer = p
	ic.TakesMessages = p.takes
	return nil
}

// start turns sending on over the released session, and writes the part's
// journal line sendable. The line says that every check of the launch passed,
// not that sending is on: a start judged late writes it too, and its sending
// does not stay on.
func (p *injectPart) start(st partStart) error {
	inner := newInner(st.Session, injectbridge.Config{Runtime: p.key.Runtime, Version: p.key.Version, Tracker: p.tracker}, p.key.PermissionMode)
	p.on(inner, st.Session.Done(), st.Stopped)
	st.Launch.Journal(injectSendable, nil)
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
