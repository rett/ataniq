package leaddaemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/unitid"
)

// A send (lead.send) puts one message, the desk's text after a fixed header
// line, into a managed lead's composer through its holder. It exists only in
// the dev launch build with an installed, verified waiver of phase 2: the
// daemon then gives the desk the send operation, a window card may list it,
// and the handler below serves it. Every other build composes no send, and the
// operation answers as an unknown one does.
//
// One request does everything, in this order, on the pattern of lead.stop:
// the strict decode (which applies clientapi.CheckSendText), the whole text
// (clientapi.SendText), the waiver's phase again, the principal's limit, the
// holder's status (send is offered only while it says it takes messages),
// the desk's admission under the control window with a durable admitted
// record, then one authenticated inject request to the holder and nothing
// else, the outcome and a receipt. There is no retry, no queue, no second
// request and no timer that sends later.
//
// The daemon relies on the holder for the rest of the send rules and checks
// none of them itself: that it refuses a text with a forged header line
// (command.CheckBody) before it writes anything; that its fence writes the
// header first, pastes the text once into an idle empty composer, checks again
// and presses Enter once; that a refusal of the request and a not-now or
// refused result mean that nothing of the message was written; that submitted
// means the whole message was sent; that a result with keys removed no text but
// the holder's own earlier unsent one; that it delivers at most one message for
// a message ID; and that its status says it takes messages only when its runtime, version,
// permission mode, settings and environment match its send table.
//
// The text is in memory for the length of the request only. The control
// journal, a receipt, a log line and an error carry the command ID, the launch,
// the digest of the text, its length, the time and the outcome, never the text.

// maxSendsPerMinute is the most sends the handler admits for one principal in
// any minute.
const maxSendsPerMinute = 6

// sendQuestionBound is the one bound of the question whether a lead takes
// messages, asked for window.status, for a window request that names send and
// before a send's admission. It cuts off the dial and the holder's exchange
// (the authenticated greeting and the status answer) together. The reads
// before them, of the in-memory directory and registry, take no context: they
// are short reads under the registry's mutex, and the bound does not cut them
// off; a question whose reads ran past the bound is answered "takes no
// messages" (asks checks the context after each holder). Under the bound the
// dial tries once (withSingleTry): a missing, refused or busy control socket
// is a no at once. A holder that answers too late, or not at all, counts as
// one that takes no messages. The desk's refresh of the status has 5 s for all
// its reads; the dial timeout (20 s) and the control timeout (30 s) of every
// other holder call (stop, the inject request after admission, a view) are
// untouched; the request of an admitted interrupt has a bound of its own
// (interruptCallBound). The question whether a lead takes an interrupt
// ([managedInterrupts.offers]) has the same bound and the same one try, and
// shares one bound with this question where one read or request asks both.
const sendQuestionBound = 300 * time.Millisecond

// sendUnproven is the reason of an uncertain send for which the holder gave no
// result that says what happened: a lost connection after the request left, a
// timeout, an answer that cannot be read, or a refusal that the daemon does not
// read as "nothing was written".
const sendUnproven = "send-unproven"

// errSendNotPermitted: the waiver does not permit send now.
var errSendNotPermitted = errors.New("leaddaemon: the waiver does not permit send")

// errSendRate: the principal had maxSendsPerMinute sends admitted in the last
// minute.
var errSendRate = errors.New("leaddaemon: the principal has no send left in this minute")

// sendHolders is the daemon's way to the holder of a lead at one launch, for a
// send. Each method makes one authenticated request, or none when the holder
// cannot be resolved.
type sendHolders interface {
	// takesMessages reports whether the holder's status says it takes
	// messages. Any failure is false. The daemon calls it only through
	// [managedSends.asks], whose context carries sendQuestionBound and
	// withSingleTry; its dial and its exchange with the holder must give up
	// when that context ends. Its reads of the directory and the registry
	// take no context and are not cut off.
	takesMessages(ctx context.Context, p clientapi.Principal, target string, launch deskcontrol.LaunchID) bool
	// inject sends one inject request with the message ID and the text and
	// returns the holder's answer as it gave it. An error says that no
	// answer was read; the request may have left.
	inject(ctx context.Context, p clientapi.Principal, target string, launch deskcontrol.LaunchID, messageID, text string) (wire.Response, error)
}

// sendLaunch names a launch as the control journal does: the target's journal
// ID and the launch ID.
type sendLaunch struct{ target, launch string }

// managedSends is the state of lead.send. It has four locks:
//
//   - commands, by principal and command ID. A send holds its own from before
//     its second journal lookup to its answer, so that a command ID is
//     admitted at most once, whatever lead a request with it names. A repeat
//     that arrives before the send's admission waits for its answer and then
//     gets its receipt or the command conflict, or goes on as a new send when
//     nothing was admitted. One that arrives after the admission takes no
//     lock: the first journal lookup answers it at once, uncertain with the
//     reason in-progress until the outcome is recorded, or with the command
//     conflict.
//   - launches, by launch. A send holds its launch's for the same time, so that
//     sends to one launch never overlap and each sees the result of the one
//     before it.
//   - mu, for the shared locks and spent. It is short: held over the desk's
//     admission, which never calls into this state, but never across a holder
//     call or a wait for a lock of commands or launches.
//   - busyMu, for busy. It is never held across a holder call or a wait for
//     one of the other three.
//
// A send takes its command lock first and its launch lock second. This cannot
// deadlock: whoever holds a launch lock never waits for a command lock.
//
// So a holder that does not answer delays only the sends to its own launch and
// the repeats that wait for a command lock, by up to sendQuestionBound and then
// managedControlTimeout plus the dial. A request that waits for a lock does not
// watch its context. The window status and the window request take none of
// these locks.
type managedSends struct {
	permit  func() error
	holders sendHolders
	now     func() time.Time

	commands keyedLock[sendCommand]
	launches keyedLock[sendLaunch]

	// mu guards locks and spent.
	mu sync.Mutex
	// locks holds, for each locked launch, the command ID of the launch's
	// latest send that the journal holds uncertain, whether or not it
	// reached the holder: after a lost outcome record that may be a send
	// that the lock refused. A later send that went to the holder replaces
	// or clears it; one that the lock refused, with its not-done outcome
	// recorded, leaves it. A send to a locked launch proceeds only when it
	// names that ID in UncertainID. The next admission of the same target
	// at another launch drops it (dropEnded). A restart reads the same rule
	// back from the journal (sendLocks). The receipt of a send that the lock
	// refused names the ID, once its not-done outcome is recorded, unless it
	// is that send's own.
	locks map[sendLaunch]string
	// spent holds the admission times of each principal's sends in the last
	// minute, over all leads.
	spent map[clientapi.Principal][]time.Time

	// busyMu guards busy, which counts, for each principal and command ID,
	// the sends in the handler now, from the decode of the request to its
	// answer, also while they wait for their command or launch lock:
	// RefuseSend answers none of them "not sent".
	busyMu sync.Mutex
	busy   map[sendCommand]int
}

// keyedLock is one mutex for each key. An entry exists only while a caller
// holds the key or waits for it: the keys come from a client, so none may stay
// behind.
type keyedLock[K comparable] struct {
	mu   sync.Mutex
	held map[K]*keyedEntry
}

// keyedEntry is the mutex of one key. users counts the callers that hold it or
// wait for it, under the keyedLock's mu.
type keyedEntry struct {
	mu    sync.Mutex
	users int
}

// lock waits for the key k and returns its unlock, which the caller calls once.
func (l *keyedLock[K]) lock(k K) (unlock func()) {
	l.mu.Lock()
	e := l.held[k]
	if e == nil {
		if l.held == nil {
			l.held = map[K]*keyedEntry{}
		}
		e = &keyedEntry{}
		l.held[k] = e
	}
	e.users++
	l.mu.Unlock()
	e.mu.Lock()
	return func() {
		e.mu.Unlock()
		l.mu.Lock()
		defer l.mu.Unlock()
		if e.users--; e.users == 0 {
			delete(l.held, k)
		}
	}
}

// sendCommand is one principal's command ID.
type sendCommand struct {
	p  clientapi.Principal
	id string
}

// enter counts a send of p with the command ID id in the handler, until the
// returned function runs.
func (s *managedSends) enter(p clientapi.Principal, id string) func() {
	k := sendCommand{p, id}
	s.busyMu.Lock()
	defer s.busyMu.Unlock()
	if s.busy == nil {
		s.busy = map[sendCommand]int{}
	}
	s.busy[k]++
	return func() {
		s.busyMu.Lock()
		defer s.busyMu.Unlock()
		if s.busy[k]--; s.busy[k] <= 0 {
			delete(s.busy, k)
		}
	}
}

// known reports whether the command ID id of p may name a send that the desk
// admitted, or may still admit: a send with that ID is in the handler now,
// the journal holds the ID in any form (this send's binding or another
// epoch, launch, operation or payload), or the journal cannot be read. The
// handler is asked first and the journal under busyMu: a send leaves the
// handler only after its admission record is in the journal, so a send that
// leaves between the two reads is still seen.
func (s *managedSends) known(j *managedJournal, p clientapi.Principal, id string) bool {
	s.busyMu.Lock()
	defer s.busyMu.Unlock()
	if s.busy[sendCommand{p, id}] > 0 || !j.Available() {
		return true
	}
	_, found := j.Lookup(controljournal.Principal(p), id)
	return found || !j.Available()
}

// newManagedSends makes the send state, with the locks read back from the
// control journal.
func newManagedSends(permit func() error, holders sendHolders, now func() time.Time, j *managedJournal) (*managedSends, error) {
	if permit == nil || holders == nil || now == nil || j == nil {
		return nil, errors.New("leaddaemon: send is not composed")
	}
	locks, err := j.sendLocks()
	if err != nil {
		return nil, err
	}
	return &managedSends{permit: permit, holders: holders, now: now, locks: locks, spent: map[clientapi.Principal][]time.Time{}}, nil
}

// sendLocks reads the launches that a restart leaves locked, by the rule of
// [managedSends].locks: of each launch's sends, in admission order, every one
// but those with a recorded not-done outcome of "unsettled" (the lock refused
// them and they changed nothing); the latest of these locks the launch when
// the journal holds it uncertain, which a send admitted in an earlier run with
// no outcome is, also one that the lock refused and never reached the holder.
// An uncertain send that a later send of the same launch settled locks
// nothing.
func (j *managedJournal) sendLocks() (map[sendLaunch]string, error) {
	type key struct {
		p  controljournal.Principal
		id string
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	uncertain := map[key]bool{}
	for _, c := range j.log.Uncertain() {
		if c.Op == controljournal.OpSend {
			uncertain[key{c.Principal(), c.CommandID}] = true
		}
	}
	type send struct {
		k  key
		at sendLaunch
	}
	var sends []send
	refused := map[key]bool{}
	err := controljournal.Replay(io.NewSectionReader(j.history, 0, j.size), func(r controljournal.Record) error {
		k := key{controljournal.Principal{Issuer: r.Issuer, ClientID: r.ClientID}, r.CommandID}
		switch {
		case r.Kind == controljournal.KindAdmitted && r.Op == controljournal.OpSend:
			sends = append(sends, send{k, sendLaunch{r.Target, r.LaunchID}})
		case r.Kind == controljournal.KindOutcome && r.Result == controljournal.ResultNotDone && r.Reason == clientapi.SendUnsettled:
			refused[k] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	latest := map[sendLaunch]key{}
	for _, s := range sends {
		if !refused[s.k] {
			latest[s.at] = s.k
		}
	}
	locks := map[sendLaunch]string{}
	for at, k := range latest {
		if uncertain[k] {
			locks[at] = k.id
		}
	}
	return locks, nil
}

// asks reports whether every one of refs is a launch whose holder says it
// takes messages, asked within one sendQuestionBound for all of them together
// and with one try for each dial. A ref named twice is asked once. The refs
// are asked in turn, and the first no ends the question, so a ref never waits
// for another's holder longer than the one bound. A holder that has not
// answered when the bound passes is a no, and its call has ended, its
// connection and dial closed, when asks returns.
func (s *managedSends) asks(ctx context.Context, p clientapi.Principal, refs ...deskcontrol.TargetRef) bool {
	if len(refs) == 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(withSingleTry(ctx), sendQuestionBound)
	defer cancel()
	asked := map[deskcontrol.TargetRef]bool{}
	for _, ref := range refs {
		if asked[ref] {
			continue
		}
		asked[ref] = true
		if ref.Launch == "" || !s.holders.takesMessages(ctx, p, string(ref.Target), ref.Launch) || ctx.Err() != nil {
			return false
		}
	}
	return true
}

// allow reports whether p may have one more send admitted at now. The caller
// holds mu.
func (s *managedSends) allow(p clientapi.Principal, now time.Time) bool {
	kept := s.spent[p][:0]
	for _, at := range s.spent[p] {
		if now.Sub(at) < time.Minute {
			kept = append(kept, at)
		}
	}
	if len(kept) == 0 {
		delete(s.spent, p)
	} else {
		s.spent[p] = kept
	}
	return len(kept) < maxSendsPerMinute
}

// admit runs admission, the desk's admission of p's send to at, in one section
// under mu with all that must hold at that moment. The rate is checked again
// (errSendRate), since another send of p may have been admitted while this one
// asked its holder. On a pass the time is spent, the locks of the target's
// ended launches are dropped, and at's own lock is read. A send that is refused
// spends and drops nothing.
func (s *managedSends) admit(p clientapi.Principal, at sendLaunch, admission func() (deskcontrol.Admission, error)) (adm deskcontrol.Admission, lock string, locked bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if !s.allow(p, now) {
		return adm, "", false, errSendRate
	}
	if adm, err = admission(); err != nil {
		return adm, "", false, err
	}
	s.spent[p] = append(s.spent[p], now)
	s.dropEnded(at)
	lock, locked = s.locks[at]
	return adm, lock, locked, nil
}

// dropEnded drops the locks of the other launches of at's target. They have
// ended: the directory has just shown at, the admitted launch. The caller
// holds mu.
func (s *managedSends) dropEnded(at sendLaunch) {
	for l := range s.locks {
		if l.target == at.target && l.launch != at.launch {
			delete(s.locks, l)
		}
	}
}

// settle replaces the lock of a launch by the result of a send of that launch
// that counts for the lock (one that went to the holder, or one that the
// journal holds uncertain). It touches no other launch's lock: a send of an
// ended launch may finish after a send of the target's new launch did.
func (s *managedSends) settle(at sendLaunch, commandID, result string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if result == resultUncertain {
		s.locks[at] = commandID
	} else {
		delete(s.locks, at)
	}
}

// send is lead.send. Only a capability check that found send in the window's
// operations, which only a phase 2 waiver of the dev build puts there, calls
// it.
func (h *deskOperations) send(ctx context.Context, target string, raw json.RawMessage) (any, *clientapi.ErrorBody) {
	p, pok := clientapi.PrincipalFromContext(ctx)
	conn, cok := clientapi.ConnFromContext(ctx)
	ss := h.sends
	if !pok || !cok || ss == nil {
		return nil, controlForbidden
	}
	s, err := clientapi.DecodeLeadSend(raw)
	var text string
	if err == nil {
		text, err = clientapi.SendText(s)
	}
	if err != nil {
		h.m.desk.NoteRefusal(p, conn)
		return nil, controlForbidden
	}
	// Counted from here, before the first journal lookup, to the answer: a
	// request with the same command ID that the capability check sends to
	// RefuseSend meanwhile is not told "not sent".
	defer ss.enter(p, s.CommandID)()
	cmd := s.Command()
	req := commandAdmission(cmd, target, deskcontrol.OpSend)
	// There is no turn source in this version: the expected turn is zero.
	req.ExpectedTurn = &deskcontrol.Turn{}
	if old, ok := h.previous(p, req, ""); ok {
		return old.reply(h.m.desk, p, conn)
	}
	// Both locks are held to the answer. managedSends says what each protects
	// and why they are taken in this order.
	at := sendLaunch{req.Ref.Target.JournalID(), string(req.Ref.Launch)}
	defer ss.commands.lock(sendCommand{p, s.CommandID})()
	defer ss.launches.lock(at)()
	// A repeat that waited for the send before it gets that send's receipt.
	if old, ok := h.previous(p, req, ""); ok {
		return old.reply(h.m.desk, p, conn)
	}
	// Every refusal from here to the admission is one of its own, which says
	// that nothing was admitted, with its reason: the desk keeps the draft.
	if ss.permit() != nil {
		return nil, clientapi.SendRefusal(clientapi.SendRefusedWaiver)
	}
	ss.mu.Lock()
	allowed := ss.allow(p, ss.now())
	ss.mu.Unlock()
	if !allowed {
		h.m.desk.NoteRefusal(p, conn)
		return nil, clientapi.SendRefusal(clientapi.SendRefusedRate)
	}
	if !ss.asks(ctx, p, req.Ref) {
		return nil, clientapi.SendRefusal(clientapi.SendRefusedNotOffered)
	}
	adm, lock, locked, err := ss.admit(p, at, func() (deskcontrol.Admission, error) { return h.m.desk.Admit(p, conn, req) })
	if errors.Is(err, errSendRate) {
		h.m.desk.NoteRefusal(p, conn)
		return nil, clientapi.SendRefusal(clientapi.SendRefusedRate)
	}
	if err != nil {
		if old, ok := h.previous(p, req, ""); ok {
			return old.reply(h.m.desk, p, conn)
		}
		// ErrJournal: the admitted record may have reached the journal, and
		// a restart would hold the send uncertain. It, and every refusal
		// that admitRefusal does not name, answers forbidden: the desk
		// reads its outcome as unknown.
		reason, before := admitRefusal(err)
		if !before {
			return nil, controlForbidden
		}
		return nil, clientapi.SendRefusal(reason)
	}
	out := clientapi.LeadReceipt{Result: resultNotDone, Reason: clientapi.SendUnsettled, Launch: cmd.Launch}
	proceeds := !locked || s.UncertainID == lock
	if proceeds {
		resp, err := ss.holders.inject(ctx, p, target, req.Ref.Launch, s.CommandID, text)
		out.Result, out.Reason = sendResult(resp, err)
		if out.Result == resultDone {
			h.m.desk.Effected(adm.Authorization)
		}
	}
	receipt := h.finish(adm, out)
	result := resultUncertain
	r, ok := receipt.Receipt.(clientapi.LeadReceipt)
	if ok {
		result = r.Result
	}
	// A send that the lock refused leaves the lock as it is when its
	// not-done outcome is recorded. When that record is lost, the journal
	// holds this send uncertain, and the lock moves to it, as a restart
	// would read it back.
	if proceeds || result == resultUncertain {
		ss.settle(at, s.CommandID, result)
	}
	// Only now is the refusal certain, so only now does it name the message
	// that the lock waits for. Two principals can use one command ID: a
	// receipt never names its own, which the desk could not read.
	if !proceeds && result == resultNotDone && lock != s.CommandID {
		r.UncertainID = lock
		receipt.Receipt = r
	}
	return receipt, nil
}

// admitRefusal reads a refusal of [deskcontrol.Desk.Admit] for a send. before
// is true only for the errors listed by name that Admit returns before it
// appends the admitted record, so that nothing was admitted: the home has no
// session; no window of the connection allows send on the launch (none,
// expired or closed, a locked desk, another connection, launch or epoch, an
// operation the window does not hold); a request that is malformed; or no
// randomness for the admission ID. Every other error is false and answers
// forbidden: ErrJournal (the record may be in the journal), ErrAlreadyAdmitted
// and ErrCommandConflict (the desk holds the command ID, which the handler's
// journal lookup before Admit missed), and any error not listed here, also
// one that a later Admit adds.
func admitRefusal(err error) (reason string, before bool) {
	switch {
	case errors.Is(err, deskcontrol.ErrJournal), errors.Is(err, deskcontrol.ErrAlreadyAdmitted), errors.Is(err, deskcontrol.ErrCommandConflict):
		return "", false
	case errors.Is(err, deskcontrol.ErrNoHomeSession):
		return clientapi.SendRefusedNoSession, true
	case errors.Is(err, deskcontrol.ErrNoWindow), errors.Is(err, deskcontrol.ErrTargetNotHeld),
		errors.Is(err, deskcontrol.ErrOpNotAllowed), errors.Is(err, deskcontrol.ErrLocked), errors.Is(err, deskcontrol.ErrNoConnection):
		return clientapi.SendRefusedWindow, true
	case errors.Is(err, deskcontrol.ErrBadRequest), errors.Is(err, deskcontrol.ErrRandomness):
		return clientapi.SendRefusedAdmission, true
	}
	return "", false
}

// RefuseSend answers a send that is not offered now and that has no
// admission (clientapi.SendRefuser): its capability is gone, because no window
// of the connection allows send on the launch, the desk is locked, or the
// lead's row or launch changed. A send that does not decode, one under root's
// break-glass window, and every request of a desk composed without send keep
// the answer forbidden, as before.
//
// It never says "not sent" for a command ID that may have been admitted: when
// a send with the ID is in the handler now (between its decode and its
// answer, also between the holder's status and the admission on another
// connection), when the journal holds the ID in any form, and when the
// journal cannot be read, the answer stays forbidden, which the desk reads as
// an unknown outcome. That covers an admission whose journal write failed
// (ErrJournal) while the journal stays unusable; a journal that works again
// and holds no record of the ID shows that it was not admitted, and the
// refusal is then true. What the daemon cannot see is a request with the same
// ID that it has not yet read, or that has passed the capability check and
// not yet reached the handler's decode: such a request is admitted, or
// refused, by its own answer.
func (h *deskOperations) RefuseSend(ctx context.Context, target string, raw json.RawMessage) *clientapi.ErrorBody {
	p, pok := clientapi.PrincipalFromContext(ctx)
	ss := h.sends
	if !pok || ss == nil {
		return nil
	}
	s, err := clientapi.DecodeLeadSend(raw)
	if err == nil {
		_, err = clientapi.SendText(s)
	}
	if err != nil || ss.known(h.m.journal, p, s.CommandID) {
		return nil
	}
	if w := h.m.desk.State(p).Window; w != nil && w.BreakGlass {
		return nil
	}
	if ss.permit() != nil {
		return clientapi.SendRefusal(clientapi.SendRefusedWaiver)
	}
	if launch, ok := (managedDeskDirectory{h.m}).Launch(p, deskcontrol.Target(target)); !ok || "launch/"+string(launch) != s.Launch {
		return clientapi.SendRefusal(clientapi.SendRefusedNotOffered)
	}
	return clientapi.SendRefusal(clientapi.SendRefusedWindow)
}

// sendResult reads the holder's answer to an inject request. done is only
// the answer that the message was submitted; not-done is only an answer that
// says nothing of the message was written, with the holder's reason word;
// anything else is uncertain. When the holder wrote keys to remove its own
// earlier unsent text, a done has the reason [clientapi.SendEarlierRemoved],
// and so has a not-done, in place of the holder's word. Keys change nothing of
// an uncertain answer. The reason speaks of this send only: the outcome of the
// send that left the text stays as the journal has it.
func sendResult(resp wire.Response, err error) (result, reason string) {
	switch {
	case err != nil:
		return resultUncertain, sendUnproven
	case !resp.OK && resp.Code == wire.CodeDisabled:
		return resultNotDone, clientapi.SendDisabled
	case !resp.OK || resp.Inject == nil || resp.Inject.Validate() != nil:
		return resultUncertain, sendUnproven
	}
	r := *resp.Inject
	removed := r.Keys > 0
	switch {
	case r.Outcome == wire.InjectOutcomeSubmitted && removed:
		return resultDone, clientapi.SendEarlierRemoved
	case r.Outcome == wire.InjectOutcomeSubmitted:
		return resultDone, ""
	case r.Outcome == wire.InjectOutcomeUncertain:
		return resultUncertain, string(r.Reason)
	case r.Written != wire.InjectWrittenNothing:
		return resultUncertain, sendUnproven
	case r.Outcome == wire.InjectOutcomeNotNow && r.Reason == wire.InjectReasonComposer:
		return resultNotDone, clientapi.SendComposer
	case r.Outcome == wire.InjectOutcomeNotNow && removed && (r.Reason == wire.InjectReasonNotReady || r.Reason == wire.InjectReasonBlocked):
		return resultNotDone, clientapi.SendEarlierRemoved
	case r.Outcome == wire.InjectOutcomeNotNow && r.Reason == wire.InjectReasonNotReady:
		return resultNotDone, clientapi.SendNotReady
	case r.Outcome == wire.InjectOutcomeNotNow && r.Reason == wire.InjectReasonBlocked:
		return resultNotDone, clientapi.SendBlocked
	case r.Outcome == wire.InjectOutcomeRefused && r.Reason == wire.InjectReasonUntested:
		return resultNotDone, clientapi.SendUntested
	case r.Outcome == wire.InjectOutcomeRefused && r.Reason == wire.InjectReasonText:
		return resultNotDone, clientapi.SendTextRefused
	}
	return resultUncertain, sendUnproven
}

// offersSend reports whether a window request for the targets at their
// launches may name send now: the waiver permits it, every target has a
// launch, and each holder's status says, within the one sendQuestionBound of
// the question, that it takes messages.
func (h *deskOperations) offersSend(ctx context.Context, p clientapi.Principal, refs ...deskcontrol.TargetRef) bool {
	ss := h.sends
	return ss != nil && ss.permit() == nil && ss.asks(ctx, p, refs...)
}

// managedSendHolders reaches a lead's holder as the managed view does: the
// current row's holder, only for a launch this daemon process drove to
// released, over the holder's control socket after the authenticated
// exchange.
type managedSendHolders struct{ views managedViewHolders }

var _ sendHolders = managedSendHolders{}

// holder resolves the holder of the target at launch, which must be the
// principal's current row, and returns its control client and the function
// that clears its secret and closes the socket's dialer. It reads the
// directory, the registry and memory, and dials nothing.
func (h managedSendHolders) holder(ctx context.Context, p clientapi.Principal, target string, launch deskcontrol.LaunchID) (*pk4Holder, func(), error) {
	v := h.views
	if v.launches == nil {
		return nil, nil, errViewNotARow
	}
	row, ok := v.launches.Launch(p, deskcontrol.Target(target))
	if !ok || row != launch {
		return nil, nil, errViewNotARow
	}
	want, ok := parseDeskLaunch(row)
	if !ok {
		return nil, nil, errViewNeverLaunched
	}
	if v.reg == nil || v.secrets == nil || v.dial == nil {
		return nil, nil, errViewNoSecret
	}
	project, lead, ok := targetLead(deskcontrol.Target(target))
	role, err := leadrole.Parse(project + "/" + strings.TrimPrefix(lead, project+"/"))
	if !ok || err != nil || role.Project() != project {
		return nil, nil, errViewNoHolder
	}
	entries, err := v.reg.Dispatches(role)
	if err != nil {
		return nil, nil, errViewNoHolder
	}
	var name, cgroup string
	var binding wire.LaunchBinding
	for _, e := range entries {
		if e.Purpose != unitid.Holder || e.Launch.Epoch != want.Epoch || e.Launch.Intent != want.Intent {
			continue
		}
		if name != "" || !e.Open() || e.Stage != leadregistry.StageObserved || e.Name == "" || e.ControlGroupPath == "" {
			return nil, nil, errViewNoHolder
		}
		binding, err = bindingOf(e.Binding)
		if err != nil || binding.Launch() != want || binding.Role != role.String() {
			return nil, nil, errViewNoHolder
		}
		name, cgroup = e.Name, e.ControlGroupPath
	}
	if name == "" {
		return nil, nil, errViewNoHolder
	}
	secret, ok := v.secrets.releasedSecret(name)
	defer clear(secret)
	if !ok {
		return nil, nil, errViewNotReleased
	}
	d, err := v.dial(ctx, name, cgroup, managedControlSocket)
	if err != nil {
		return nil, nil, err
	}
	holder, err := pk4NewHolder(pk4Config{
		Dial: d.Dial, Binding: binding, Secret: secret, Nonce: v.nonce,
		Local: wire.VersionRange{Min: wire.ControlVersion, Max: wire.LaunchAuthVersion}, Timeout: v.timeout,
	})
	if err != nil {
		d.Close()
		return nil, nil, err
	}
	return holder, func() { clear(holder.secret); d.Close() }, nil
}

func (h managedSendHolders) takesMessages(ctx context.Context, p clientapi.Principal, target string, launch deskcontrol.LaunchID) bool {
	holder, done, err := h.holder(ctx, p, target, launch)
	if err != nil {
		return false
	}
	defer done()
	st, _, _, err := holder.pk4Status(ctx)
	return err == nil && st.TakesMessages
}

func (h managedSendHolders) inject(ctx context.Context, p clientapi.Principal, target string, launch deskcontrol.LaunchID, messageID, text string) (wire.Response, error) {
	holder, done, err := h.holder(ctx, p, target, launch)
	if err != nil {
		return wire.Response{}, err
	}
	defer done()
	resp, _, _, err := holder.pk4Call(ctx, wire.Request{Op: wire.OpInject, Epoch: holder.binding.Epoch, MessageID: messageID, Text: text})
	return resp, err
}
