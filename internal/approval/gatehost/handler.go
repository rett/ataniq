package gatehost

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/seatgate"
)

// PairPort is what the handler needs of the owner channel's service for the
// seat's pairing call, seat.pair, and nothing else: the control gate's handler
// ([NewControl]) is made with it, so that it holds no way to a read of the
// cards. The service is the real one; a test gives a fake.
type PairPort interface {
	PairPresent(ctx context.Context, src ownerwire.Source, p ownerwire.SeatPairParams) (ownerwire.SeatPairResult, error)
}

// Port is what the handler needs of the owner channel's service: the seat's
// pairing call and the four reads. The service is the real one; a test gives
// a fake.
type Port interface {
	PairPort
	List(ctx context.Context) (ownerwire.Listing, error)
	Show(ctx context.Context, id string) (ownerwire.ShowResult, error)
	Paths(ctx context.Context, p ownerwire.PageParams) (ownerwire.PathsPage, error)
	Patch(ctx context.Context, p ownerwire.PageParams) (ownerwire.PatchPage, error)
}

// LoginPort is what the handler needs of the service for a login from the
// phone, the two operations seat.login-challenge and seat.login, each with the
// gate's own values; [NewControl] is made with it and a [PairPort] alone. The
// service is the real one; a test gives a fake.
type LoginPort interface {
	SeatLoginChallenge(ctx context.Context, src ownerwire.Source, g ownerwire.Gate) (ownerwire.SeatLoginChallengeResult, error)
	SeatLogin(ctx context.Context, src ownerwire.Source, g ownerwire.Gate, p ownerwire.SeatLoginParams) (ownerwire.SeatLoginResult, error)
}

// SeatPort is what the handler needs of the service for a login and a
// decision from the phone: the four operations only the gate serves, each
// with the gate's own values. The service is the real one; a test gives a
// fake.
type SeatPort interface {
	LoginPort
	SeatChallenge(ctx context.Context, src ownerwire.Source, g ownerwire.Gate, p ownerwire.SeatChallengeParams) (ownerwire.SeatChallengeResult, error)
	SeatDecide(ctx context.Context, src ownerwire.Source, g ownerwire.Gate, p ownerwire.SeatDecideParams) (ownerwire.DecideResult, error)
}

// WaitPort is what the handler needs of the service for seat.wait, the long
// wait for a change of the pending cards. The service is the real one. A
// handler serves the operation, and lists [CapWatch] in its hello,
// only when the service it was made with is a WaitPort: it is looked for
// once, in [New], so that a service that cannot wait is simply not asked.
type WaitPort interface {
	WaitPending(ctx context.Context, since string) (ownerwire.SeatWaitResult, error)
}

// GenesisPort is what the handler needs of the daemon for seat.genesis, the
// guided new-project interview: one call that takes the params as the wire's
// decoder read them and answers the wire's result. The daemon's thread store
// ([ataniq/internal/genesis/thread].Store) is the real one; a test gives a
// fake. A refusal is an error that carries the gate's word, which is found by
// its method
//
//	GateCode() string
//
// through [errors.As]: one of the nine words of seat.genesis
// ([ownerwire.CodeGenesisBusy] and the rest) or [CodeBadParams]. A refusal
// that carries any other word, and every other error, is answered failed and
// logged, as are a cancelled call (unavailable) and an expired one
// (deadline-exceeded). A handler serves the operation, and lists [CapGenesis]
// in its hello, only when it was given a port with [WithGenesis].
type GenesisPort interface {
	Genesis(ctx context.Context, p ownerwire.SeatGenesisParams) (ownerwire.SeatGenesisResult, error)
}

// The capabilities the handler serves, the names the gate's hello lists.
const (
	// CapPair is the seat's pairing call, seat.pair.
	CapPair = "pair"
	// CapRead is the reads of the cards: owner.list, owner.show,
	// owner.paths and owner.patch.
	CapRead = "read"
	// CapLogin is a login from the phone: seat.login-challenge and
	// seat.login. Only a handler made with [NewDeciding] or [NewControl]
	// serves it.
	CapLogin = "login"
	// CapDecide is a decision from the phone: seat.challenge and
	// seat.decide. Only a handler made with [NewDeciding] serves it.
	CapDecide = "decide"
	// CapWatch is the long wait for a change of the pending cards, seat.wait.
	// A handler serves it, with either constructor, when its service is a
	// [WaitPort]; it needs no seat origin, since it only learns that the
	// cards changed and decides nothing.
	CapWatch = "watch"
	// CapGenesis is the guided new-project interview, seat.genesis. A
	// handler serves it, with either constructor, only when it was made with
	// [WithGenesis]; like seat.wait it needs no seat origin, since an answer
	// is a message from the owner and decides nothing.
	CapGenesis = "genesis"
)

// MaxWaitsPerPeer is how many seat.wait calls the handler holds at once for
// one peer. The seat holds one; the second is room for a reconnect, whose
// predecessor may still be unwinding on its connection's context. A third is
// answered [ownerwire.CodeWaitFull].
const MaxWaitsPerPeer = 2

// waitFullLogEvery is the least time between two log lines about wait-full
// for one peer: the answer is not counted by the refusal bound (see
// countedFor), so the log, which the bound keeps short, is bounded here.
const waitFullLogEvery = time.Minute

// Caps returns the capability list of a handler made with [New] over a service
// that cannot wait, pairing and the reads, in a new slice. [Handler.Caps] is
// the list of a given handler, which adds [CapWatch] when its service can wait.
func Caps() []string { return []string{CapPair, CapRead} }

// DecidingCaps returns the capability list of a handler made with
// [NewDeciding] over a service that cannot wait, in a new slice.
func DecidingCaps() []string { return []string{CapPair, CapRead, CapLogin, CapDecide} }

// ControlCaps returns the capability list of a handler made with
// [NewControl], pairing and login, in a new slice. It is the whole list of
// such a handler: [Handler.Caps] gives exactly it.
func ControlCaps() []string { return []string{CapPair, CapLogin} }

// opCaps maps each operation the handler may serve to its capability.
var opCaps = map[string]string{
	ownerwire.OpSeatPair:           CapPair,
	ownerwire.OpList:               CapRead,
	ownerwire.OpShow:               CapRead,
	ownerwire.OpPaths:              CapRead,
	ownerwire.OpPatch:              CapRead,
	ownerwire.OpSeatLoginChallenge: CapLogin,
	ownerwire.OpSeatLogin:          CapLogin,
	ownerwire.OpSeatChallenge:      CapDecide,
	ownerwire.OpSeatDecide:         CapDecide,
	ownerwire.OpSeatWait:           CapWatch,
	ownerwire.OpSeatGenesis:        CapGenesis,
	ownerwire.OpSeatChat:           CapChat,
}

// Operations returns the operations a handler made with [New] serves, in a
// new slice, in the order of the package documentation. A handler made with
// [NewDeciding] serves [ownerwire.GateOperations] as well.
func Operations() []string {
	return []string{ownerwire.OpSeatPair, ownerwire.OpList, ownerwire.OpShow, ownerwire.OpPaths, ownerwire.OpPatch}
}

// ControlOperations returns the operations a handler made with [NewControl]
// serves, in a new slice: seat.pair, seat.login-challenge and seat.login. It
// serves no other: no read, no decision, no wait, no interview and no chat.
func ControlOperations() []string {
	return []string{ownerwire.OpSeatPair, ownerwire.OpSeatLoginChallenge, ownerwire.OpSeatLogin}
}

// Handler is the [seatgate.Handler] of the daemon's gate. Make one with
// [New], [NewDeciding] or [NewControl]. It is safe for concurrent use, as the
// gate needs.
type Handler struct {
	// pair is the service's pairing call, held by every handler. svc is its
	// reads, nil for a handler made with NewControl, which holds none.
	pair   PairPort
	svc    Port
	pinned func(fingerprint string) bool
	log    func(format string, a ...any)
	now    func() time.Time // the clock of the refusal bound
	bound  bound
	// login is the service's login, held by a deciding handler and a control
	// handler; seat is the service's login and decision, held by a deciding
	// handler alone and nil for the others. gate is the gate's own values
	// handed to them, and gated says the handler holds a gate (a deciding
	// handler or a control one).
	login LoginPort
	seat  SeatPort
	gate  ownerwire.Gate
	gated bool
	// control says the handler was made with NewControl: its capabilities
	// are exactly ControlCaps, and CapControl when it was given the control
	// cards, whatever its ports are also.
	control bool
	// cards is the daemon's control-card port, or nil (CapControl is then
	// not served). Only NewControl takes it, with WithControlCards.
	cards ControlPort
	// wait is the service's wait, or nil when it cannot wait (CapWatch is
	// then not served).
	wait  WaitPort
	waits waitSlots
	// genesis is the daemon's thread store, or nil (CapGenesis is then not
	// served).
	genesis GenesisPort
	// chat is the daemon's chat port, or nil (CapChat is then not served).
	chat ChatPort
	// chatWait is the service's extended wait and cursor the chat port's
	// cursor, each nil when absent; with both, and the wait and the chat
	// port, the handler lists CapWaitChat (see waitchat.go).
	chatWait ChatWaitPort
	cursor   ownerwire.ChatCursorSource
	caps     map[string]bool
	// counts holds how often each code was answered, in memory.
	cmu    sync.Mutex
	counts map[string]int64
}

var _ seatgate.Handler = (*Handler)(nil)

// Option changes what a handler serves beyond what its service gives.
type Option func(*Handler)

// WithGenesis gives the handler the daemon's thread store, so that it serves
// seat.genesis and lists [CapGenesis]. A nil port serves nothing.
func WithGenesis(p GenesisPort) Option {
	return func(h *Handler) {
		if p != nil {
			h.genesis = p
			h.caps[CapGenesis] = true
		}
	}
}

// New returns the handler that serves pairing and the reads with svc. pinned
// says whether a key fingerprint is pinned now; it is asked on every call, and
// a peer it says no to is refused not-pinned. log receives one line for each
// refusal, within the refusal bound (see the package documentation); nil
// discards them. svc and pinned are required. The options add what the daemon
// supplies beyond the service.
func New(svc Port, pinned func(fingerprint string) bool, log func(format string, a ...any), opts ...Option) (*Handler, error) {
	if svc == nil || pinned == nil {
		return nil, errors.New("gatehost: the service and the pin check are required")
	}
	if log == nil {
		log = func(string, ...any) {}
	}
	h := &Handler{pair: svc, svc: svc, pinned: pinned, log: log, now: time.Now,
		caps: map[string]bool{CapPair: true, CapRead: true}, counts: map[string]int64{}}
	if w, ok := svc.(WaitPort); ok {
		h.wait = w
		h.caps[CapWatch] = true
		if cw, ok := svc.(ChatWaitPort); ok {
			h.chatWait = cw
		}
	}
	for _, o := range opts {
		o(h)
	}
	h.cursor = chatCursorOf(h.chat)
	return h, nil
}

// NewDeciding returns the handler that also serves a login and a decision
// from the phone, with seat and the gate's own values g: the gate's key
// fingerprint, and the seat origin and its relying party id, which the daemon
// read once when the gate started. The daemon makes one only when the origin
// is configured and its service can decide; the service checks g on every
// call. The rest is as for [New]; seat is required.
func NewDeciding(svc Port, seat SeatPort, g ownerwire.Gate, pinned func(fingerprint string) bool, log func(format string, a ...any), opts ...Option) (*Handler, error) {
	if seat == nil {
		return nil, errors.New("gatehost: a deciding handler needs the service's seat operations")
	}
	h, err := New(svc, pinned, log, opts...)
	if err != nil {
		return nil, err
	}
	h.login, h.seat, h.gate, h.gated = seat, seat, g, true
	h.caps[CapLogin], h.caps[CapDecide] = true, true
	return h, nil
}

// NewControl returns the handler of the control gate: it serves seat.pair,
// seat.login-challenge and seat.login, and nothing else ([ControlOperations],
// listed as [ControlCaps]). It is made with the pairing call and the login
// alone, and with the gate's own values g (as for [NewDeciding], and held to
// their form here: [ownerwire.Gate.Valid]), so it holds no read of the cards
// and no decision. It never looks at what else its ports are: a port that
// also is a [Port], a [SeatPort], a [WaitPort], a [ChatWaitPort], a [ChatPort]
// or a [GenesisPort] gives the handler no capability of it, and each of those
// operations is unknown-op, before its params are read and without a call on
// any port. It takes no [Option].
//
// As for [NewDeciding], a seat.pair that relays a registration for another
// relying party than the gate's is refused credential-invalid without the
// port, and the login operations are handed seatSource and the gate's values,
// never the decider. pinned, the refusal bound, the log and the codes are as
// for [New]; every argument but log is required, and an error returns no
// handler.
//
// The control-card operation of the managed control gate, seat.control, is
// served only with [WithControlCards], the one [ControlOption]: the handler
// then serves [ControlCardOperations] and lists [ControlCardCaps], and hands
// the operation to the port alone (control.go). Without it a control handler
// serves exactly [ControlOperations], as before.
func NewControl(pair PairPort, login LoginPort, g ownerwire.Gate, pinned func(fingerprint string) bool, log func(format string, a ...any), opts ...ControlOption) (*Handler, error) {
	switch {
	case pair == nil:
		return nil, errors.New("gatehost: a control handler needs the service's pairing call")
	case login == nil:
		return nil, errors.New("gatehost: a control handler needs the service's login")
	case pinned == nil:
		return nil, errors.New("gatehost: the pin check is required")
	case !g.Valid():
		return nil, errors.New("gatehost: the gate's instance, origin or relying party id is not of its form")
	}
	if log == nil {
		log = func(string, ...any) {}
	}
	h := &Handler{pair: pair, login: login, gate: g, gated: true, control: true,
		pinned: pinned, log: log, now: time.Now,
		caps: map[string]bool{CapPair: true, CapLogin: true}, counts: map[string]int64{}}
	for _, o := range opts {
		o(h)
	}
	return h, nil
}

// Caps returns the capability list of the handler, for the gate's hello
// ([seatgate.ServerConfig].Caps), in a new slice: [Caps] or [DecidingCaps],
// [CapWatch] after them when the handler's service can wait, [CapGenesis]
// when the handler was given the thread store, [CapChat] when it was given
// the chat port, and [CapWaitChat] last when it offers the extended wait
// (waitchat.go). A handler made with [NewControl] lists [ControlCaps], and
// [ControlCardCaps] when it was given the control cards, and nothing else.
func (h *Handler) Caps() []string {
	if h.control {
		if h.cards != nil {
			return ControlCardCaps()
		}
		return ControlCaps()
	}
	caps := Caps()
	if h.seat != nil {
		caps = DecidingCaps()
	}
	if h.wait != nil {
		caps = append(caps, CapWatch)
	}
	if h.genesis != nil {
		caps = append(caps, CapGenesis)
	}
	if h.chat != nil {
		caps = append(caps, CapChat)
	}
	if h.waitChat() {
		caps = append(caps, CapWaitChat)
	}
	return caps
}

// Counts returns how often the handler answered each refusal code since it
// was made, too-many-refusals included, in a new map. It is kept in memory
// only.
func (h *Handler) Counts() map[string]int64 {
	h.cmu.Lock()
	defer h.cmu.Unlock()
	out := make(map[string]int64, len(h.counts))
	for k, v := range h.counts {
		out[k] = v
	}
	return out
}

// note counts one answer of a code.
func (h *Handler) note(code string) {
	h.cmu.Lock()
	h.counts[code]++
	h.cmu.Unlock()
}

// Handle serves one request of a seat. It is called by the gate, in a
// goroutine of the request's own; see the package documentation for what it
// answers.
func (h *Handler) Handle(ctx context.Context, peer seatgate.Peer, op string, params json.RawMessage) (json.RawMessage, error) {
	key := boundKey(peer)
	if ok, first := h.bound.admit(key, h.now()); !ok {
		if first {
			h.log("seat gate: the peer %s was refused %d times within %v; it is refused %s, unlogged, until they age out", peerName(peer), RefusalBound, RefusalWindow, CodeTooManyRefusals)
		}
		h.note(CodeTooManyRefusals)
		return nil, seatgate.NewCodedError(CodeTooManyRefusals)
	}
	var o outcome
	if !seatgate.ValidFingerprint(peer.Fingerprint) || !h.pinned(peer.Fingerprint) {
		o = outcome{code: CodeNotPinned}
	} else {
		o = h.serve(ctx, peer, op, params)
	}
	if o.code == "" {
		if o.issued {
			h.log("seat gate: %s issued a challenge (peer %s)", op, peerName(peer))
		}
		return o.out, nil
	}
	h.note(o.code)
	counted := countedFor(op, o.code)
	if o.control {
		// seat.control counts by its verb (control.go).
		counted = controlCounted(o.verb, o.code)
	}
	if counted && !h.bound.count(key, h.now()) {
		// Past the bound, by requests admitted before it was reached: the
		// peer is shut out from here, and the line was or will be written.
		return nil, seatgate.NewCodedError(o.code)
	}
	if o.code == ownerwire.CodeWaitFull && !h.waits.mayLogFull(key, h.now()) {
		return nil, seatgate.NewCodedError(o.code)
	}
	return nil, h.refused(peer, op, o)
}

// outcome is what serving one request came to: a result, or a code and,
// for a failure, its cause, which goes to the log and not to the seat.
type outcome struct {
	out   json.RawMessage
	code  string
	cause error
	// issued says a challenge was drawn, which the log tells.
	issued bool
	// control says the outcome is of a seat.control call that reached its
	// route, and verb is its verb when the params were read: the refusal
	// bound counts it by controlCounted.
	control bool
	verb    string
}

// serve runs one request that came from a pinned peer. An operation whose
// capability the handler does not serve is unknown-op, before its params
// are read.
func (h *Handler) serve(ctx context.Context, peer seatgate.Peer, op string, params json.RawMessage) outcome {
	c, ok := opCaps[op]
	if !ok {
		c, ok = controlOpCaps[op]
	}
	if !ok || !h.caps[c] || !h.holds(c) {
		return outcome{code: CodeUnknownOp}
	}
	switch op {
	case ownerwire.OpSeatPair:
		p, ok := decodeParams(params, ownerwire.DecodeSeatPairParams)
		if !ok {
			return outcome{code: CodeBadParams}
		}
		// A gate with a seat origin registers a credential only for its own
		// relying party, the one every login and decision is checked
		// against: the service registers with the id the seat relayed.
		if h.gated && p.RPID != "" && p.RPID != h.gate.RPID {
			return outcome{code: CodeCredentialInvalid}
		}
		r, err := h.pair.PairPresent(ctx, seatSource(peer), p)
		return answer(r, err, ownerwire.EncodeSeatPairResult)
	case ownerwire.OpList:
		if _, ok := decodeParams(params, decodeNothing); !ok {
			return outcome{code: CodeBadParams}
		}
		r, err := h.svc.List(ctx)
		return answer(r, err, ownerwire.EncodeListing)
	case ownerwire.OpShow:
		p, ok := decodeParams(params, ownerwire.DecodeShowParams)
		if !ok {
			return outcome{code: CodeBadParams}
		}
		r, err := h.svc.Show(ctx, p.ID)
		return answer(r, err, ownerwire.EncodeShowResult)
	case ownerwire.OpPaths:
		p, ok := decodeParams(params, ownerwire.DecodePageParams)
		if !ok {
			return outcome{code: CodeBadParams}
		}
		r, err := h.svc.Paths(ctx, p)
		return answer(r, err, ownerwire.EncodePathsPage)
	case ownerwire.OpPatch:
		p, ok := decodeParams(params, ownerwire.DecodePageParams)
		if !ok {
			return outcome{code: CodeBadParams}
		}
		r, err := h.svc.Patch(ctx, p)
		return answer(r, err, ownerwire.EncodePatchPage)
	case ownerwire.OpSeatLoginChallenge:
		if _, ok := decodeParams(params, decodeNothing); !ok {
			return outcome{code: CodeBadParams}
		}
		r, err := h.login.SeatLoginChallenge(ctx, seatSource(peer), h.gate)
		o := answer(r, err, ownerwire.EncodeSeatLoginChallengeResult)
		o.issued = o.code == ""
		return o
	case ownerwire.OpSeatLogin:
		// The envelope only: the service takes the challenge before it
		// judges the assertion.
		p, ok := decodeParams(params, ownerwire.DecodeSeatLoginParams)
		if !ok {
			return outcome{code: CodeBadParams}
		}
		r, err := h.login.SeatLogin(ctx, seatSource(peer), h.gate, p)
		return answer(r, err, ownerwire.EncodeSeatLoginResult)
	case ownerwire.OpSeatChallenge:
		p, ok := decodeParams(params, ownerwire.DecodeSeatChallengeParams)
		if !ok {
			return outcome{code: CodeBadParams}
		}
		r, err := h.seat.SeatChallenge(ctx, seatSource(peer), h.gate, p)
		o := answer(r, err, ownerwire.EncodeSeatChallengeResult)
		o.issued = o.code == ""
		return o
	case ownerwire.OpSeatDecide:
		// The envelope only (ownerwire.DecodeSeatDecideParams): the frame's
		// content is checked by the service after it took and burnt the
		// challenge.
		p, ok := decodeParams(params, ownerwire.DecodeSeatDecideParams)
		if !ok {
			return outcome{code: CodeBadParams}
		}
		r, err := h.seat.SeatDecide(ctx, seatSource(peer), h.gate, p)
		return answer(r, err, ownerwire.EncodeDecideResult)
	case ownerwire.OpSeatWait:
		p, extended, ok := h.decodeWait(params)
		if !ok {
			return outcome{code: CodeBadParams}
		}
		// One slot for the call's whole life. The service holds the call
		// for the request's own deadline less a margin (ctx is the gate's,
		// which carries it) and returns when ctx is done, which is when the
		// request ends or the peer's connection does: the slot is then
		// given back and nothing is left running.
		key := boundKey(peer)
		if !h.waits.take(key) {
			return outcome{code: ownerwire.CodeWaitFull}
		}
		defer h.waits.give(key)
		if extended {
			// The extended wait (waitchat.go): the Card result as the
			// plain wait's, and the chat cursor of the desk-enabled leads.
			r, err := h.chatWait.WaitPendingChat(ctx, p.Since, *p.Chat, h.cursor)
			return answer(r, err, ownerwire.EncodeSeatWaitChatResult)
		}
		r, err := h.wait.WaitPending(ctx, p.Since)
		return answer(r, err, ownerwire.EncodeSeatWaitResult)
	case ownerwire.OpSeatGenesis:
		// The wire's strict decoder holds the verb and exactly the members
		// the verb takes, each within its grammar and caps. Whether the thread
		// exists, the node is a question of the round and the text looks like
		// a secret are the store's, and each has its word.
		p, ok := decodeParams(params, ownerwire.DecodeSeatGenesisParams)
		if !ok {
			return outcome{code: CodeBadParams}
		}
		r, err := h.genesis.Genesis(ctx, p)
		return genesisAnswer(r, err)
	case ownerwire.OpSeatChat:
		// The route is in chat.go, and holds the chat port alone.
		return h.serveChat(ctx, params)
	case ownerwire.OpSeatControl:
		// The route is in control.go, and holds the control port alone.
		return h.serveControl(ctx, seatSource(peer), params)
	}
	return outcome{code: CodeUnknownOp}
}

// holds says the handler has the port the capability c needs, a second guard
// behind the capability check: a route never dereferences a port that is not
// there. It reads the capability and not the operation, so that serve stays
// the one place the operations are told apart.
func (h *Handler) holds(c string) bool {
	switch c {
	case CapPair:
		return h.pair != nil
	case CapRead:
		return h.svc != nil
	case CapLogin:
		return h.login != nil
	case CapDecide:
		return h.seat != nil
	case CapWatch:
		return h.wait != nil
	case CapGenesis:
		return h.genesis != nil
	case CapChat:
		return h.chat != nil
	case CapControl:
		return h.cards != nil
	}
	return false
}

// seatSource is the source every call of a seat is handed to the service
// with: the seat's surface, a session named by the peer's key, and never the
// decider. peer's fingerprint has been checked to be 64 hexadecimal digits.
func seatSource(peer seatgate.Peer) ownerwire.Source {
	return ownerwire.Source{Surface: ownerwire.SurfaceSeat, Session: peer.Fingerprint[:16]}
}

// decodeParams reads params, absent ones as {}, by the gate's strict rules
// and then by dec, the ownerwire decoder of the operation, and reports
// whether both took them. Nothing of a refusal is kept: its text could name
// what the params held.
func decodeParams[T any](params json.RawMessage, dec func([]byte) (T, error)) (T, bool) {
	var zero T
	raw := params
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	var probe T
	if seatgate.DecodeStrict(raw, &probe) != nil {
		return zero, false
	}
	v, err := dec(raw)
	if err != nil {
		return zero, false
	}
	return v, true
}

// decodeNothing is [ownerwire.DecodeNothing] in the shape of the other
// decoders.
func decodeNothing(b []byte) (ownerwire.Nothing, error) {
	return ownerwire.Nothing{}, ownerwire.DecodeNothing(b)
}

// answer encodes the result of a service call with the encoder of its type,
// which holds the same caps and checks as the seat's decoder, or turns the
// service's error into its code.
func answer[T any](v T, err error, enc func(T) ([]byte, error)) outcome {
	if err != nil {
		code, cause := codeAndCause(err)
		switch code {
		case CodeFailed, CodeKeysUnavailable:
			// The cause, which may name a path, is for the log; the fixed
			// one stands in for an error whose word is not one of the
			// service's.
			if cause == nil {
				cause = err
			}
			return outcome{code: code, cause: cause}
		case ownerwire.CodeAssertionInvalid:
			// The cause names the check that failed, from the verifier's
			// fixed list; it holds no byte of the assertion.
			return outcome{code: code, cause: err}
		}
		return outcome{code: code}
	}
	b, err := enc(v)
	if err != nil {
		return outcome{code: CodeFailed, cause: errResultInvalid}
	}
	return outcome{out: b}
}

// errResultInvalid is the cause logged for a result of the service that its
// encoder refused. The encoder's own text is not kept: it could name the
// content.
var errResultInvalid = errors.New("the service's result does not encode")

// refused logs a refusal and returns the error that carries its code.
func (h *Handler) refused(peer seatgate.Peer, op string, o outcome) error {
	who := peerName(peer)
	if o.cause != nil {
		h.log("seat gate: %s refused %s: %s (peer %s)", h.opName(op), o.code, safeText(o.cause.Error()), who)
	} else {
		h.log("seat gate: %s refused %s (peer %s)", h.opName(op), o.code, who)
	}
	return seatgate.NewCodedError(o.code)
}

// opName is the operation as the log names it: one the handler may serve,
// or a fixed word for any other, which a peer chose.
func (h *Handler) opName(op string) string {
	if c, ok := opCaps[op]; ok && h.caps[c] {
		return op
	}
	if c, ok := controlOpCaps[op]; ok && h.caps[c] {
		return op
	}
	return "an unknown operation"
}

// peerName is the peer as the log names it: the first 16 hexadecimal digits
// of its key fingerprint.
func peerName(peer seatgate.Peer) string {
	if !seatgate.ValidFingerprint(peer.Fingerprint) {
		return "with no valid fingerprint"
	}
	return peer.Fingerprint[:16]
}

// maxLogText caps the error text of one log line.
const maxLogText = 300

// safeText makes s one printable line of at most maxLogText bytes: a control
// character or a byte that is not UTF-8 becomes a question mark.
func safeText(s string) string {
	out := make([]rune, 0, len(s))
	n := 0
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == '�' {
			r = '?'
		}
		n += len(string(r))
		if n > maxLogText {
			break
		}
		out = append(out, r)
	}
	return string(out)
}
