package leaddaemon

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"slices"
	"sort"
	"sync"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/gatehost"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/approval/seatauth"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/seatgate"
)

// This file is the gate's side of the desk's control cards (N4, sections 2.3
// to 2.6, and 4.1), on the managed control gate: the service that raises a
// card for a window, a renewal, a start or an unlock, withdraws it when the
// desk's control state moves on, serves the seat's reads and acts, and (in
// controlgate_decide_linux.go) verifies the control challenge with the
// owner's passkey and commits the decision into package deskcontrol. The
// seat's side is package seatlink; the route is package gatehost's
// seat.control.
//
// It has no build tag but its _linux suffix: it is the managed path's, in
// the release build. It imports none of the owner channel's service, journal
// or host adapter: the seat's authentication is package seatauth, the list of
// keys package seatkeys, the card package controlcard. It opens no socket and
// no file, and wires nothing into a running daemon: the daemon makes the
// service with the values it read (the key store, the gate's values, the
// desks) and serves [ControlCards.Handler] on its gate listener. A start
// card's approval only calls back the code that raised it; any launch stays
// behind that code's own checks.
//
// The lock rule. Package deskcontrol calls its sink in the caller's goroutine,
// after it released its own mutex, and the service's [ControlCards.Observe]
// is that sink's. So the service never holds its own mutex across a call of
// the desk ([ControlDesk.State] included, which can expire a window and
// report it), nor across a call of the key store, the leads, the counts, the
// log or its own sink: it claims under its mutex, calls out without it, and
// records the outcome under it again.

// ControlDesk is what the service needs of the desk's control state: the
// methods of a *deskcontrol.Desk it calls, and no other.
type ControlDesk interface {
	State(p deskcontrol.Principal) deskcontrol.State
	DecideVerified(id deskcontrol.RequestID, approve bool, evidence deskcontrol.DecisionEvidence) (deskcontrol.Outcome, error)
	CloseFromSeatAt(p deskcontrol.Principal, epoch uint64) error
	LockFromSeat(p deskcontrol.Principal) error
	BrakeOffFromSeat(p deskcontrol.Principal) error
	UnlockAt(p deskcontrol.Principal, gen uint64) error
}

var _ ControlDesk = (*deskcontrol.Desk)(nil)

// ControlDeskName is one desk of the host: its principal and its Unix
// account, as the seat shows them.
type ControlDeskName struct {
	Principal clientapi.Principal
	Account   string
}

// ControlLeads names what the desk holds as opaque values the way a card shows
// them: a target as the home's lead, and a launch ID as the role epoch and
// the launch intent. ok is false for one it cannot name, and a card that
// needs it is not raised.
type ControlLeads interface {
	Lead(t deskcontrol.Target) (controlcard.Lead, bool)
	Launch(id deskcontrol.LaunchID) (controlcard.Launch, bool)
}

// ControlCounts are the counts of the sends a card shows: the held sends of a
// principal, and the sends it has queued for one target.
type ControlCounts interface {
	Held(p deskcontrol.Principal) int
	Queued(p deskcontrol.Principal, t deskcontrol.Target) int
}

// StartDecider is called once with the owner's decision on a start card: the
// approve or deny, and the decision member a launch record of the start rests
// on ([controlcard.Card.SeatStartDecision]), and the original clock reading
// used for that decision. An error makes the card void.
//
// The contract of the decider. It is called without the service's mutex and
// without the desk's. The service saw the window open at the card's epoch
// with every target it held when the card was raised, but that check and the
// call are two steps: a close, a renewal, a lock or a drop of a target can
// land between them, or during the call. So the decider records nothing that
// outlives the window unless it is spent under the desk's control mutex: an
// approval is a start grant that "lead.start" spends only through
// [deskcontrol.Desk.Admit] at the card's connection, epoch and target, and
// [deskcontrol.Desk.RecheckStart] before the bind-launch (a) and after it (b)
// (N4 2.6). It binds or starts nothing inside the call. A decider that finds
// the window moved returns an error, which voids the card.
type StartDecider func(approve bool, d controlcard.Decision, decidedAt time.Time) error

// ControlCardsConfig is what a [ControlCards] is made of. Every field is
// required but Counts, Log and Sink.
type ControlCardsConfig struct {
	// Journal syncs an event. NewestAt reads the same journal's clock floor.
	Journal  func(controljournal.Record) error
	NewestAt func() time.Time
	// Desk is the desk's control state.
	Desk ControlDesk
	// Auth is the seat's authentication: the login and pairing of the gate,
	// and the store the control challenges are drawn into. Keys is the list
	// of keys it was made with, read for the credentials a state lists and
	// the number a card shows.
	Auth *seatauth.Auth
	Keys interface {
		seatauth.KeyStore
		Keys() ([]seatkeys.StoredKey, error)
		AddOwnerKey(principal, signer string, held seatkeys.NewKey, digests seatkeys.CardDigests, count int, at, journalFloor time.Time) error
		RemoveOwnerKey(principal, signer, target string, count int, at time.Time) error
	}
	// Gate is the gate's own values, held to [ownerwire.Gate.Valid].
	Gate ownerwire.Gate
	// Pinned says whether a key fingerprint is pinned now.
	Pinned func(fingerprint string) bool
	// HomeName is the home's display name, which every card shows.
	HomeName string
	// Desks are the host's desks, 1 to [ownerwire.MaxControlDesks].
	Desks []ControlDeskName
	// Leads names the targets and launches of a card.
	Leads ControlLeads
	// Counts gives the held and queued sends; nil shows none.
	Counts ControlCounts
	// Now is the clock, with a monotonic reading; Rand the source of the
	// card ids and of the codes of the start and unlock cards, which the
	// service reads one call at a time.
	Now  func() time.Time
	Rand io.Reader
	// Log receives one line for what the service did; nil discards it. No
	// line holds a code, a nonce, a challenge or an assertion.
	Log func(format string, a ...any)
	// Sink hears of every card that is raised or ends; nil drops them. It is
	// called without the service's mutex.
	Sink func(CardEvent)
}

// CardEventKind says what happened to a card.
type CardEventKind string

// The kinds of [CardEvent].
const (
	CardRaised    CardEventKind = "raised"
	CardWithdrawn CardEventKind = "withdrawn"
	CardApproved  CardEventKind = "approved"
	CardDenied    CardEventKind = "denied"
	CardVoid      CardEventKind = "void"
	CardExpired   CardEventKind = "expired"
)

// CardEvent is one card raised or ended, for the daemon's control journal. It
// holds no code, no nonce, no challenge and no assertion.
type CardEvent struct {
	Kind CardEventKind
	// Card is the card's id, CardKind its kind and Principal its desk's
	// principal (the client id).
	Card      string
	CardKind  string
	Principal string
	// SHA256 is the digest of the card's canonical bytes.
	SHA256 string
	// Credential is the display id of the credential that decided, for an
	// approved, denied or void decision.
	Credential  string
	At          time.Time
	addApproved bool // the key-add approval was synced before the card ended
}

// CardRef is a card that was raised: its id, its short code (for the
// console's fixed frame) and when it ends undecided.
type CardRef struct {
	ID        string
	Code      string
	ExpiresAt time.Time
}

// Notice is something the seat is told of when it next reads its notices: a
// kind word, the desk's principal, when it happened, and for a brake the
// lead's project and role. It holds no code, no launch intent and no text.
type Notice struct {
	Kind      string
	Principal clientapi.Principal
	At        time.Time
	Project   string
	Role      string
}

// The kinds of notice the service queues itself.
const (
	NoticeBrake          = "brake"
	NoticeSecondConn     = "second-connection"
	NoticeLockedFromDesk = "locked-from-desk"
)

// The refusals of a raise. None of them leaves a card, now or later.
var (
	// ErrSeatUnreachable: no pinned seat is connected (N4 4.1: window and
	// start requests are refused, and nothing is queued for later).
	ErrSeatUnreachable = errors.New("control cards: seat unreachable")
	// ErrRequestNotPending: the request is not the principal's pending one
	// any longer, or the service saw it end.
	ErrRequestNotPending = errors.New("control cards: the request is not pending")
	// ErrUnknownDesk: the principal is not one of the host's desks.
	ErrUnknownDesk = errors.New("control cards: the principal is not one of the desks")
	// ErrNoLead: a target or a launch has no name a card can show.
	ErrNoLead = errors.New("control cards: a lead or a launch cannot be named")
	// ErrCardsFull: no slot is available to this requester.
	ErrCardsFull = errors.New("control cards: no card slot available")
	// ErrStartCardOutstanding: the home has a start card waiting.
	ErrStartCardOutstanding = errors.New("control cards: a start card is already waiting")
	// ErrNoStartWindow: the connection is not the principal's live one, or
	// its window is not open at the epoch named.
	ErrNoStartWindow = errors.New("control cards: no window open on the connection at that epoch")
	// ErrCardInvalid: the card does not encode.
	ErrCardInvalid = errors.New("control cards: the card does not encode")
)

// The bounds of the service.
const (
	// cgStartLife and cgUnlockLife are how long a start card and an unlock
	// card wait for a decision.
	cgStartLife  = 5 * time.Minute
	cgUnlockLife = 5 * time.Minute
	// cgEndedKept is how many ended cards a show still answers with their
	// state.
	cgEndedKept = 64
	// cgTombs is how many ended requests the service remembers.
	cgTombs = 256
)

// The states of a card. A reservation is private until the raise is durable.
const (
	cgReserved  = "reserved"
	cgPending   = "pending"
	cgDeciding  = "deciding"
	cgApproved  = "approved"
	cgDenied    = "denied"
	cgWithdrawn = "withdrawn"
	cgVoid      = "void"
	cgExpired   = "expired"
)

// cgWordError is a refusal of the service that has a gate word of seat.control
// (gatehost's controlWords).
type cgWordError struct{ text, word string }

func (e *cgWordError) Error() string    { return e.text }
func (e *cgWordError) GateCode() string { return e.word }

var (
	errWindowChanged = &cgWordError{"control cards: the window is not at that epoch", ownerwire.CodeWindowChanged}
	errNotLocked     = &cgWordError{"control cards: the desk is neither locked nor without its brake", ownerwire.CodeNotLocked}
	errRemovalTarget = &cgWordError{"control cards: the removal target is unavailable", ownerwire.CodeRemovalTargetUnavailable}
	errActDesk       = &cgWordError{"control cards: the principal is not one of the desks", ownerwire.CodeUnknownDesk}
	errLockUnnamed   = errors.New("control cards: the lock of the desk has no name or time a card can show")
)

// cgRefusal is a record refusal the gate passes on.
func cgRefusal(code record.Code, detail string) error {
	return &record.Error{Code: code, Detail: detail}
}

// heldCard is one card the service raised, waiting or ended.
type heldCard struct {
	seatPrincipal string
	addKey        *seatkeys.NewKey // held only until the key-add card ends
	addApproved   bool
	card          controlcard.Card
	raw           []byte
	digest        string
	principal     deskcontrol.Principal
	// request is a window's or a renewal's request; epoch a renewal's bound
	// epoch or a start's window epoch.
	request deskcontrol.RequestID
	epoch   uint64
	// targets are a start's window's targets when it was raised: a drop of
	// one keeps the epoch, and the decision commits only while the window
	// holds every one of them.
	targets []deskcontrol.Target
	// lock is an unlock card's lock instance ([deskcontrol.State].LockGen):
	// its approval lifts that lock and no later one.
	lock uint64
	// asked and expires retain the clock's readings from card creation.
	asked, expires time.Time
	state          string
	decider        StartDecider
	order          uint64
}

// ControlCards is the gate-side control-card service. Make one with
// [NewControlCards]. It is safe for concurrent use.
type ControlCards struct {
	// Lock order for an add: authority, pmu, mu. The seat takes only
	// pmu to present a credential. Card reads take only mu.
	authority sync.Mutex
	pmu       sync.Mutex
	cfg       ControlCardsConfig
	coder     *controlcard.Coder
	replyTime func() (elapsed, wall time.Time)

	mu      sync.Mutex
	cards   map[string]*heldCard
	ended   []string
	order   uint64
	tombs   map[deskcontrol.RequestID]bool
	tombed  []deskcontrol.RequestID
	peers   map[string]int
	notices []ownerwire.ControlNotice
	seq     int64
	dropped int64

	// While emit records an expiry outside mu, pair.status must still
	// wait for the outcome before root reads the journal.
	expiringAdd bool
	// Protected by mu after startup. Only a new startup sweep can
	// clear a failed closing write.
	keyAddSweepErr error
}

var _ gatehost.ControlPort = (*ControlCards)(nil)

// NewControlCards makes the service. It refuses a config with a required
// field missing, a gate not of its form, or desks the seat cannot show.
func NewControlCards(cfg ControlCardsConfig) (*ControlCards, error) {
	switch {
	case cfg.Journal == nil, cfg.NewestAt == nil, cfg.Desk == nil, cfg.Auth == nil, cfg.Keys == nil, cfg.Pinned == nil, cfg.Leads == nil, cfg.Now == nil, cfg.Rand == nil:
		return nil, errors.New("control cards: the journal, the desk, the authentication, the keys, the pin check, the leads, the clock and the random source are required")
	case !cfg.Gate.Valid():
		return nil, errors.New("control cards: the gate's values are not of their form")
	case cfg.HomeName == "":
		return nil, errors.New("control cards: the home's name is required")
	case len(cfg.Desks) < 1 || len(cfg.Desks) > ownerwire.MaxControlDesks:
		return nil, errors.New("control cards: there must be 1 to 8 desks")
	}
	seen := map[string]bool{}
	for _, d := range cfg.Desks {
		if !ownerwire.ValidControlWord(d.Principal.ClientID, 64, ':') || !ownerwire.ValidControlWord(d.Account, 32, '_') || seen[d.Principal.ClientID] {
			return nil, errors.New("control cards: a desk's principal or account is not of the form the seat shows, or is named twice")
		}
		seen[d.Principal.ClientID] = true
	}
	cfg.Desks = slices.Clone(cfg.Desks)
	// The card ids and the coder's codes are drawn by raises that may run at
	// once; the source is read by one of them at a time.
	cfg.Rand = &lockedReader{r: cfg.Rand}
	return &ControlCards{
		cfg: cfg, coder: controlcard.NewCoder(cfg.Rand), replyTime: replyClock(cfg.Now),
		cards: map[string]*heldCard{}, tombs: map[deskcontrol.RequestID]bool{}, peers: map[string]int{},
	}, nil
}

// Handler returns the control gate's handler: the gate's pairing and login of
// cfg.Auth, and seat.control with this service.
func (s *ControlCards) Handler() (*gatehost.Handler, error) {
	return gatehost.NewControl(controlPairPort{s}, s.cfg.Auth, s.cfg.Gate, s.cfg.Pinned, s.cfg.Log, gatehost.WithControlCards(s))
}

type controlPairPort struct{ cards *ControlCards }

func (p controlPairPort) PairPresent(ctx context.Context, src ownerwire.Source, params ownerwire.SeatPairParams) (ownerwire.SeatPairResult, error) {
	p.cards.pmu.Lock()
	defer p.cards.pmu.Unlock()
	return p.cards.cfg.Auth.PairPresent(ctx, src, params)
}

func (s *ControlCards) logf(format string, a ...any) {
	if s.cfg.Log != nil {
		s.cfg.Log(format, a...)
	}
}

// emit records key-add ends and hands events to the sink without mu.
func (s *ControlCards) emit(evs []CardEvent) {
	for _, e := range evs {
		if e.CardKind == controlcard.KindKeyAdd && e.Kind != CardRaised {
			s.keyAddEnded(e)
		}
		if s.cfg.Sink != nil {
			s.cfg.Sink(e)
		}
	}
}

// PeerUp is the gate listener's Presence: a seat connection's hello was
// answered (up) or it ended.
func (s *ControlCards) PeerUp(p seatgate.Peer, up bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if up {
		s.peers[p.Fingerprint]++
		return
	}
	if s.peers[p.Fingerprint] > 1 {
		s.peers[p.Fingerprint]--
	} else {
		delete(s.peers, p.Fingerprint)
	}
}

// Reachable reports whether a seat whose key is pinned is connected now: one
// of its connections passed its hello and has not ended.
func (s *ControlCards) Reachable() bool {
	s.mu.Lock()
	fps := make([]string, 0, len(s.peers))
	for fp := range s.peers {
		fps = append(fps, fp)
	}
	s.mu.Unlock()
	for _, fp := range fps {
		if s.cfg.Pinned(fp) {
			return true
		}
	}
	return false
}

// desk returns the desk of a principal's client id.
func (s *ControlCards) desk(clientID string) (ControlDeskName, bool) {
	for _, d := range s.cfg.Desks {
		if d.Principal.ClientID == clientID {
			return d, true
		}
	}
	return ControlDeskName{}, false
}

func (s *ControlCards) deskOf(p deskcontrol.Principal) (ControlDeskName, bool) {
	d, ok := s.desk(p.ClientID)
	return d, ok && d.Principal == p
}

// seatKeys returns the principal's live owner keys, newest first, and the
// first ID in the full enrollment history, even if that key was revoked.
func (s *ControlCards) seatKeys(principal string) ([]seatkeys.StoredKey, string, error) {
	keys, err := s.cfg.Keys.EnrollmentKeys()
	if err != nil {
		return nil, "", seatauth.KeysErr(err)
	}
	var out []seatkeys.StoredKey
	for _, k := range keys {
		if !k.Revoked && k.Class == seatkeys.ClassOwner && k.Principal == principal {
			out = append(out, k)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].PairedAt.After(out[j].PairedAt) })
	return out, seatkeys.FirstAdded(keys), nil
}

// The early checks mirror seatkeys, which checks again under the list lock.
func cgProbationary(key seatkeys.StoredKey, first string, now time.Time) bool {
	return key.ID != first && now.Sub(key.PairedAt) < seatkeys.NewFor
}

// lockedReader reads its source under a mutex: the service's random source
// need not be safe for concurrent use.
type lockedReader struct {
	mu sync.Mutex
	r  io.Reader
}

func (l *lockedReader) Read(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.r.Read(p)
}

// cardID draws a card id: the prefix and 32 random lower-case hexadecimal
// digits, never a request's id.
func (s *ControlCards) cardID() (string, error) {
	var b [16]byte
	if _, err := io.ReadFull(s.cfg.Rand, b[:]); err != nil {
		return "", err
	}
	return ownerwire.ControlCardIDPrefix + hex.EncodeToString(b[:]), nil
}

// common builds the fields every card has.
func (s *ControlCards) common(kind, id, code string, d ControlDeskName, now time.Time) (controlcard.Card, error) {
	keys, _, err := s.seatKeys("")
	if err != nil {
		return controlcard.Card{}, err
	}
	if len(keys) == 0 {
		return controlcard.Card{}, ErrCardInvalid
	}
	return controlcard.Card{
		Schema: controlcard.Schema, Kind: kind, ID: id, Code: code,
		Home:      controlcard.Home{Name: s.cfg.HomeName, Gate: s.cfg.Gate.Instance},
		Desk:      controlcard.Desk{Account: d.Account, Principal: d.Principal.ClientID},
		Requested: record.FormatTime(now), SeatKeys: len(keys),
	}, nil
}

func (s *ControlCards) held(p deskcontrol.Principal) int {
	if s.cfg.Counts == nil {
		return 0
	}
	return s.cfg.Counts.Held(p)
}

// windowBlock builds the window block of a request.
func (s *ControlCards) windowBlock(info deskcontrol.RequestInfo, st deskcontrol.State) (*controlcard.Window, error) {
	if info.IdleLimit%time.Second != 0 || info.AbsoluteLimit%time.Second != 0 {
		return nil, ErrCardInvalid
	}
	w := &controlcard.Window{
		IdleSeconds: int(info.IdleLimit / time.Second), AbsoluteSeconds: int(info.AbsoluteLimit / time.Second),
		ClosesBy: record.FormatTime(info.AbsoluteDeadline), Held: s.held(info.Principal),
	}
	for _, t := range info.Targets {
		lead, ok := s.cfg.Leads.Lead(t.Target)
		if !ok {
			return nil, ErrNoLead
		}
		target := controlcard.Target{Lead: lead}
		if t.Launch != "" {
			launch, ok := s.cfg.Leads.Launch(t.Launch)
			if !ok {
				return nil, ErrNoLead
			}
			target.Launch = &launch
		}
		w.Targets = append(w.Targets, target)
	}
	for _, o := range info.Ops {
		w.Ops = append(w.Ops, string(o))
	}
	if lc := st.LastClosed; lc != nil {
		w.LastClosed = &controlcard.Closed{At: record.FormatTime(lc.At), Reason: string(lc.Reason)}
	}
	// Another desk's window open now; the principal's own is the one a
	// renewal replaces.
	for _, d := range s.cfg.Desks {
		if d.Principal != info.Principal && s.cfg.Desk.State(d.Principal).Window != nil {
			w.OtherWindowOpen = true
		}
	}
	return w, nil
}

// RaiseRequest raises the card of a window or renewal request that the desk
// took ([deskcontrol.Desk.Request] and its renewal): a card with its own id,
// the short code the desk drew (the one the console shows), the desk's
// connection and the request's targets, ending with the request. info names
// the request (its ID and connection); every value the card shows is read
// from the desk's pending request of that ID. It refuses,
// leaving no card now or later, when no seat is reachable, the principal is
// not a desk of the host, the request is not the principal's pending one any
// longer (or the service saw it end), a target or a launch cannot be named,
// the card does not encode, or 15 cards are waiting (one slot is root's).
func (s *ControlCards) RaiseRequest(info deskcontrol.RequestInfo) (CardRef, error) {
	h, err := s.prepareRequest(info)
	if err != nil {
		return CardRef{}, err
	}
	return s.publishRequest(h)
}

// prepareRequest constructs the exact card that will be published. Until the
// request record is synced, only the requesting goroutine holds these bytes.
func (s *ControlCards) prepareRequest(info deskcontrol.RequestInfo) (*heldCard, error) {
	if !s.Reachable() {
		return nil, ErrSeatUnreachable
	}
	d, ok := s.deskOf(info.Principal)
	if !ok {
		return nil, ErrUnknownDesk
	}
	if s.isTombed(info.ID) {
		return nil, ErrRequestNotPending
	}
	st := s.cfg.Desk.State(info.Principal)
	if st.Pending == nil || st.Pending.ID != info.ID || !st.HasConn || st.Conn != info.Conn {
		return nil, ErrRequestNotPending
	}
	// The card is built from the desk's own copy of the request, the one its
	// decision installs by ID, never from the caller's: a copy with other
	// operations, targets, code or connection would show a card that is not
	// what the approval commits.
	info = *st.Pending
	now := s.cfg.Now()
	id, err := s.cardID()
	if err != nil {
		return nil, err
	}
	card, err := s.common(string(info.Kind), id, info.Code, d, now)
	if err != nil {
		return nil, err
	}
	card.Desk.Conn = &controlcard.Conn{Hash: info.ConnHash, Nonce: info.Nonce, Opened: record.FormatTime(info.ConnOpened), Count: 1}
	if card.Window, err = s.windowBlock(info, st); err != nil {
		return nil, err
	}
	h := &heldCard{principal: info.Principal, request: info.ID, asked: now, expires: info.ExpiresAt}
	if info.Kind == deskcontrol.KindRenew {
		w := st.Window
		if w == nil || w.Epoch != info.Epoch {
			return nil, ErrRequestNotPending
		}
		r := &controlcard.Renew{Epoch: int(info.Epoch), Opened: record.FormatTime(w.OpenedAt), Operations: w.Effects, Queued: []controlcard.Queued{}}
		for _, t := range w.Targets {
			n := 0
			if s.cfg.Counts != nil {
				n = s.cfg.Counts.Queued(info.Principal, t.Target)
			}
			if n < 1 {
				continue
			}
			lead, ok := s.cfg.Leads.Lead(t.Target)
			if !ok {
				return nil, ErrNoLead
			}
			r.Queued = append(r.Queued, controlcard.Queued{Lead: lead, Count: n})
		}
		card.Renew, h.epoch = r, info.Epoch
	}
	if err := encodeHeldCard(h, card); err != nil {
		return nil, err
	}
	return h, nil
}

func (s *ControlCards) publishRequest(h *heldCard) (CardRef, error) {
	if !s.Reachable() {
		return CardRef{}, ErrSeatUnreachable
	}
	st := s.cfg.Desk.State(h.principal)
	if st.Pending == nil || st.Pending.ID != h.request || !st.HasConn || st.Pending.Conn != st.Conn {
		return CardRef{}, ErrRequestNotPending
	}
	return s.publish(h, func() error {
		if s.tombs[h.request] {
			return ErrRequestNotPending
		}
		for _, o := range s.cards {
			if o.request == h.request {
				return ErrRequestNotPending
			}
		}
		return nil
	})
}

// RaiseStart raises the start card of one lead under the principal's open
// window: conn must be its live control connection and the window open on it
// at epoch. The card gets its own code and ends 5 minutes after it is raised;
// its decision calls decide, once. One start card waits per home: a second is
// [ErrStartCardOutstanding]. The other refusals are those of
// [ControlCards.RaiseRequest]. The service's check of the window at the
// decision narrows the race and does not close it: decide follows the
// contract of [StartDecider] and rechecks the window itself, at the desk,
// with [deskcontrol.Desk.RecheckStart].
func (s *ControlCards) RaiseStart(p deskcontrol.Principal, conn deskcontrol.ConnID, epoch uint64, nonce string, start controlcard.Start, decide StartDecider) (CardRef, error) {
	if decide == nil {
		return CardRef{}, errors.New("control cards: a start card needs its decider")
	}
	if !s.Reachable() {
		return CardRef{}, ErrSeatUnreachable
	}
	d, ok := s.deskOf(p)
	if !ok {
		return CardRef{}, ErrUnknownDesk
	}
	st := s.cfg.Desk.State(p)
	if !st.HasConn || st.Conn != conn || st.Window == nil || st.Window.Epoch != epoch || st.Window.Conn != conn || epoch == 0 {
		return CardRef{}, ErrNoStartWindow
	}
	now := s.cfg.Now()
	id, err := s.cardID()
	if err != nil {
		return CardRef{}, err
	}
	code, err := s.coder.Next()
	if err != nil {
		return CardRef{}, err
	}
	card, err := s.common(controlcard.KindStart, id, code, d, now)
	if err != nil {
		return CardRef{}, err
	}
	card.Desk.Conn = &controlcard.Conn{Hash: deskcontrol.HashConn(conn), Nonce: nonce, Opened: record.FormatTime(st.ConnOpened), Count: 1}
	start.WindowOpened, start.WindowEpoch = record.FormatTime(st.Window.OpenedAt), int(epoch)
	// The card keeps its own copy of the caller's supersedes: its digest is
	// computed again at the decision, and must be the one the seat signed.
	if start.Supersedes != nil {
		prior := *start.Supersedes
		start.Supersedes = &prior
	}
	card.Start = &start
	h := &heldCard{principal: p, epoch: epoch, targets: cgTargetsOf(st.Window), asked: now, expires: now.Add(cgStartLife), decider: decide}
	return s.store(h, card, func() error {
		for _, o := range s.cards {
			if o.card.Kind == controlcard.KindStart && (o.state == cgPending || o.state == cgDeciding) {
				return ErrStartCardOutstanding
			}
		}
		return nil
	})
}

// raiseUnlock raises the unlock card of a principal, for the seat's act: a
// locked desk, or one whose brake is off. The card is built from one read of
// the desk, which holds the lock: its instance, when it began and what began
// it (the service keeps no lock record of its own). A lock the desk cannot
// name as the console's or the seat's, as root's brake-off cannot be, has no
// card. It replaces the principal's unlock card that waits, which is
// withdrawn.
func (s *ControlCards) raiseUnlock(d ControlDeskName) (CardRef, error) {
	p := d.Principal
	st := s.cfg.Desk.State(p)
	if !st.Locked && !st.BrakeOff {
		return CardRef{}, errNotLocked
	}
	by := st.BrakeOffBy
	if st.Locked {
		by = st.LockedBy
	}
	if (by != controlcard.LockedByConsole && by != controlcard.LockedBySeat) || st.LockedAt.IsZero() {
		return CardRef{}, errLockUnnamed
	}
	now := s.cfg.Now()
	id, err := s.cardID()
	if err != nil {
		return CardRef{}, err
	}
	code, err := s.coder.Next()
	if err != nil {
		return CardRef{}, err
	}
	card, err := s.common(controlcard.KindUnlock, id, code, d, now)
	if err != nil {
		return CardRef{}, err
	}
	card.Unlock = &controlcard.Unlock{LockedAt: record.FormatTime(st.LockedAt), LockedBy: by, Held: s.held(p), BrakeRestored: true}
	h := &heldCard{principal: p, lock: st.LockGen, asked: now, expires: now.Add(cgUnlockLife)}
	var replaced []CardEvent
	ref, err := s.store(h, card, func() error {
		for _, o := range s.cards {
			if o.card.Kind == controlcard.KindUnlock && o.principal == p && o.state == cgPending {
				replaced = append(replaced, s.endLocked(o, cgWithdrawn, ""))
			}
		}
		return nil
	})
	s.emit(replaced)
	return ref, err
}

// store encodes the card and, under the mutex, checks what check holds, the
// cap of the waiting cards, and keeps it. The card is raised only when every
// check passed; nothing is kept otherwise.
func (s *ControlCards) store(h *heldCard, card controlcard.Card, check func() error) (CardRef, error) {
	if err := encodeHeldCard(h, card); err != nil {
		return CardRef{}, err
	}
	return s.publish(h, check)
}

func encodeHeldCard(h *heldCard, card controlcard.Card) error {
	raw, err := controlcard.Encode(card)
	if err != nil {
		return ErrCardInvalid
	}
	h.card, h.raw, h.digest, h.state = card, raw, record.Digest(raw), cgPending
	return nil
}

func (s *ControlCards) publish(h *heldCard, check func() error) (CardRef, error) {
	card := h.card
	s.mu.Lock()
	keys, _, err := s.seatKeys(h.seatPrincipal)
	if err == nil && len(keys) == 0 {
		err = ErrCardInvalid
	}
	if err != nil {
		s.mu.Unlock()
		return CardRef{}, err
	}
	evs := s.sweepLocked()
	if err := check(); err != nil {
		s.mu.Unlock()
		s.emit(evs)
		return CardRef{}, err
	}
	if err := s.insertLocked(h); err != nil {
		s.mu.Unlock()
		s.emit(evs)
		return CardRef{}, err
	}
	s.mu.Unlock()
	s.emit(evs)
	s.emit([]CardEvent{s.event(h, CardRaised, "")})
	s.logf("control cards: raised a %s card %s for %s", card.Kind, card.ID, card.Desk.Principal)
	return CardRef{ID: card.ID, Code: card.Code, ExpiresAt: h.expires}, nil
}

// insertLocked keeps the last slot for root's key-add ceremony. Never
// overwrite a reservation (or another card) even if an id is drawn twice.
func (s *ControlCards) insertLocked(h *heldCard) error {
	limit := ownerwire.MaxControlPending
	if h.card.Kind != controlcard.KindKeyAdd {
		limit--
	}
	if s.waitingLocked() >= limit {
		return ErrCardsFull
	}
	if s.cards[h.card.ID] != nil {
		return ErrCardInvalid
	}
	s.order++
	h.order = s.order
	s.cards[h.card.ID] = h
	return nil
}

func (h *heldCard) occupiesSlot() bool {
	return h.state == cgReserved || h.state == cgPending || h.state == cgDeciding
}

// waitingLocked counts reservations and cards waiting or being decided.
func (s *ControlCards) waitingLocked() int {
	n := 0
	for _, c := range s.cards {
		if c.occupiesSlot() {
			n++
		}
	}
	return n
}

func (s *ControlCards) event(h *heldCard, kind CardEventKind, credential string) CardEvent {
	return CardEvent{Kind: kind, Card: h.card.ID, CardKind: h.card.Kind, Principal: h.principal.ClientID, SHA256: h.digest,
		Credential: credential, At: s.cfg.Now(), addApproved: h.addApproved}
}

// endLocked ends a card in state and keeps it among the last ended ones;
// s.mu is held. It returns the event to emit once the mutex is released.
func (s *ControlCards) endLocked(h *heldCard, state, credential string) CardEvent {
	h.state = state
	h.addKey = nil
	s.ended = append(s.ended, h.card.ID)
	for len(s.ended) > cgEndedKept {
		delete(s.cards, s.ended[0])
		s.ended = s.ended[1:]
	}
	if h.request != "" {
		s.tombLocked(h.request)
	}
	return s.event(h, CardEventKind(state), credential)
}

// sweepLocked ends the waiting cards past their time; s.mu is held.
func (s *ControlCards) sweepLocked() []CardEvent {
	now := s.cfg.Now()
	var evs []CardEvent
	for _, h := range s.cards {
		if h.state == cgPending && !now.Before(h.expires) {
			if h.card.Kind == controlcard.KindKeyAdd {
				s.expiringAdd = true
			}
			evs = append(evs, s.endLocked(h, cgExpired, ""))
		}
	}
	return evs
}

func (s *ControlCards) tombLocked(id deskcontrol.RequestID) {
	if s.tombs[id] {
		return
	}
	s.tombs[id] = true
	s.tombed = append(s.tombed, id)
	for len(s.tombed) > cgTombs {
		delete(s.tombs, s.tombed[0])
		s.tombed = s.tombed[1:]
	}
}

func (s *ControlCards) isTombed(id deskcontrol.RequestID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tombs[id]
}

// Observe is the desk's sink, or one branch of it: the events that end a
// request, close, renew or narrow a window, lock or unlock a desk withdraw the
// cards that rest on them, and the brake, a second connection and a lock from
// the desk are queued as notices. It may run at the same time as anything
// else.
//
// A lock or an unlock event is read against the desk as it is now, never
// against the order events arrived in: the desk can deliver two events of two
// goroutines out of order. So it withdraws the principal's unlock cards whose
// lock instance the desk no longer holds, or all of them when the desk is
// neither locked nor without its brake, and it raises, keeps or restores no
// card.
func (s *ControlCards) Observe(ev deskcontrol.Event) {
	var lead controlcard.Lead
	var named bool
	if ev.Kind == deskcontrol.EventBrake {
		lead, named = s.cfg.Leads.Lead(ev.Target)
	}
	// The desk is read before the mutex is taken (the lock rule): the read
	// can expire a window, whose event comes back into this method.
	var cur deskcontrol.State
	if ev.Kind == deskcontrol.EventLocked || ev.Kind == deskcontrol.EventUnlocked {
		cur = s.cfg.Desk.State(ev.Principal)
	}
	s.mu.Lock()
	var evs []CardEvent
	end := func(match func(*heldCard) bool, state string) {
		for _, h := range s.cards {
			if h.state == cgPending && match(h) {
				evs = append(evs, s.endLocked(h, state, ""))
			}
		}
	}
	same := func(h *heldCard) bool { return h.principal == ev.Principal }
	// stale is an unlock card of a lock instance the desk does not hold.
	stale := func(h *heldCard) bool {
		return same(h) && h.card.Kind == controlcard.KindUnlock && ((!cur.Locked && !cur.BrakeOff) || h.lock != cur.LockGen)
	}
	switch ev.Kind {
	case deskcontrol.EventWithdrawn, deskcontrol.EventVoid:
		s.tombLocked(ev.Request)
		end(func(h *heldCard) bool { return h.request == ev.Request }, cgWithdrawn)
	case deskcontrol.EventOpened, deskcontrol.EventRenewed:
		s.tombLocked(ev.Request)
		end(func(h *heldCard) bool { return h.request == ev.Request }, cgApproved)
		if ev.Kind == deskcontrol.EventRenewed {
			// The renewal replaced the window: a start or renew card of an
			// older epoch rests on a window that is gone (N4 2.3).
			end(func(h *heldCard) bool {
				return same(h) && h.epoch != ev.Epoch && (h.card.Kind == controlcard.KindStart || h.card.Kind == controlcard.KindRenew)
			}, cgWithdrawn)
		}
	case deskcontrol.EventTargetDropped:
		// A start card does not say which of the window's targets it starts,
		// so a drop of any target of the window withdraws the start card of
		// that window: the owner asks again for a lead that is still held.
		end(func(h *heldCard) bool {
			return same(h) && h.epoch == ev.Epoch && h.card.Kind == controlcard.KindStart
		}, cgWithdrawn)
	case deskcontrol.EventDenied:
		s.tombLocked(ev.Request)
		end(func(h *heldCard) bool { return h.request == ev.Request }, cgDenied)
	case deskcontrol.EventClosed:
		end(func(h *heldCard) bool {
			return same(h) && h.epoch == ev.Epoch && (h.card.Kind == controlcard.KindStart || h.card.Kind == controlcard.KindRenew)
		}, cgWithdrawn)
	case deskcontrol.EventLocked:
		// A lock of a locked desk keeps its instance, and its unlock card.
		end(func(h *heldCard) bool { return stale(h) || (same(h) && h.card.Kind != controlcard.KindUnlock) }, cgWithdrawn)
		if ev.Actor == controlcard.LockedByConsole {
			s.queueLocked(Notice{Kind: NoticeLockedFromDesk, Principal: ev.Principal, At: ev.At})
		}
	case deskcontrol.EventUnlocked:
		end(stale, cgWithdrawn)
	case deskcontrol.EventBrake:
		n := Notice{Kind: NoticeBrake, Principal: ev.Principal, At: ev.At}
		if named {
			n.Project, n.Role = lead.Project, lead.Role
		}
		s.queueLocked(n)
	case deskcontrol.EventSecondConn:
		s.queueLocked(Notice{Kind: NoticeSecondConn, Principal: ev.Principal, At: ev.At})
	}
	s.mu.Unlock()
	s.emit(evs)
}

// QueueNotice queues a notice for the seat, as the service does for a brake.
// A notice the seat could not read (a kind or a principal out of its grammar)
// is dropped.
func (s *ControlCards) QueueNotice(n Notice) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queueLocked(n)
}

// queueLocked queues n, dropping the oldest notice when 32 wait; s.mu is
// held.
func (s *ControlCards) queueLocked(n Notice) {
	w := ownerwire.ControlNotice{Kind: n.Kind, Principal: n.Principal.ClientID, At: record.FormatTime(n.At), Project: n.Project, Role: n.Role}
	if _, err := ownerwire.EncodeSeatControlResult(ownerwire.SeatControlResult{Verb: ownerwire.ControlVerbNotices,
		Notices: &ownerwire.SeatControlNotices{Notices: []ownerwire.ControlNotice{{Seq: 1, Kind: w.Kind, Principal: w.Principal, At: w.At, Project: w.Project, Role: w.Role}}}}); err != nil {
		// A project or role the seat cannot show is left out, and a
		// notice that is still not of the form is dropped.
		w.Project, w.Role = "", ""
		if !ownerwire.ValidControlWord(w.Kind, ownerwire.MaxControlWord, 0) || !ownerwire.ValidControlWord(w.Principal, 64, ':') {
			return
		}
	}
	s.seq++
	w.Seq = s.seq
	if len(s.notices) >= ownerwire.MaxControlNotices {
		s.notices = s.notices[1:]
		s.dropped++
	}
	s.notices = append(s.notices, w)
}

// SeatControl is the control port: one seat.control call of the seat, with
// its source and the gate's values.
func (s *ControlCards) SeatControl(ctx context.Context, src ownerwire.Source, g ownerwire.Gate, p ownerwire.SeatControlParams) (ownerwire.SeatControlResult, error) {
	if err := ctx.Err(); err != nil {
		return ownerwire.SeatControlResult{}, err
	}
	if err := seatauth.SeatOnly(src); err != nil {
		return ownerwire.SeatControlResult{}, err
	}
	if err := seatauth.CheckGate(g); err != nil || g != s.cfg.Gate {
		return ownerwire.SeatControlResult{}, seatauth.ErrGate
	}
	r := ownerwire.SeatControlResult{Verb: p.Verb}
	var err error
	switch p.Verb {
	case ownerwire.ControlVerbState:
		var v ownerwire.SeatControlState
		v, err = s.state(src.Principal)
		r.State = &v
	case ownerwire.ControlVerbShow:
		var v ownerwire.SeatControlShown
		v, err = s.show(src.Principal, p.Card)
		r.Shown = &v
	case ownerwire.ControlVerbAct:
		var v ownerwire.SeatControlActed
		v, err = s.act(src, p)
		r.Acted = &v
	case ownerwire.ControlVerbChallenge:
		var v ownerwire.SeatControlChallenge
		v, err = s.challenge(src, g, p)
		r.Challenge = &v
	case ownerwire.ControlVerbDecide:
		var v ownerwire.SeatControlDecided
		v, err = s.decide(src, g, p)
		r.Decided = &v
	case ownerwire.ControlVerbNotices:
		var v ownerwire.SeatControlNotices
		v = s.readNotices(p.After)
		r.Notices = &v
	default:
		return ownerwire.SeatControlResult{}, seatauth.ErrSeatParams
	}
	if err != nil {
		return ownerwire.SeatControlResult{}, err
	}
	return r, nil
}

// state is the verb state: each desk as the desk holds it, the cards that
// wait, oldest first, and up to 16 of the most recently paired credentials.
func (s *ControlCards) state(principal string) (ownerwire.SeatControlState, error) {
	out := ownerwire.SeatControlState{Desks: []ownerwire.ControlDesk{}, Pending: []ownerwire.ControlPending{}, Credentials: []ownerwire.ControlCredential{}}
	for _, d := range s.cfg.Desks {
		st := s.cfg.Desk.State(d.Principal)
		cd := ownerwire.ControlDesk{Principal: d.Principal.ClientID, Account: d.Account, Locked: st.Locked, BrakeOff: st.BrakeOff}
		if w := st.Window; w != nil {
			cd.Window = &ownerwire.ControlWindow{Epoch: int(min(w.Epoch, ownerwire.MaxControlCount)), Opened: record.FormatTime(w.OpenedAt),
				Leads: len(w.Targets), Operations: min(w.Effects, ownerwire.MaxControlCount)}
		}
		out.Desks = append(out.Desks, cd)
	}
	keys, _, err := s.seatKeys(principal)
	if err != nil {
		return ownerwire.SeatControlState{}, err
	}
	wall := s.cfg.Now()
	for _, k := range keys[:min(len(keys), ownerwire.MaxControlCredentials)] {
		out.Credentials = append(out.Credentials, ownerwire.ControlCredential{ID: k.ID, Kind: k.Kind, Paired: record.FormatTime(k.PairedAt),
			New: wall.Sub(k.PairedAt) < seatkeys.NewFor})
	}
	s.mu.Lock()
	evs := s.sweepLocked()
	var waiting []*heldCard
	for _, h := range s.cards {
		if h.state == cgPending && h.seatPrincipal == principal {
			waiting = append(waiting, h)
		}
	}
	sort.Slice(waiting, func(i, j int) bool { return waiting[i].order < waiting[j].order })
	elapsed, wallNow := s.replyTime()
	for _, h := range waiting[:min(len(waiting), ownerwire.MaxControlPending)] {
		out.Pending = append(out.Pending, ownerwire.ControlPending{ID: h.card.ID, Kind: h.card.Kind, Code: h.card.Code, Principal: h.principal.ClientID,
			Asked: record.FormatTime(h.asked), ExpiresAt: h.replyExpiry(elapsed, wallNow)})
	}
	s.mu.Unlock()
	s.emit(evs)
	return out, nil
}

// show is the verb show: the card's canonical bytes, their digest, its
// expiry and its state. A card the service does not hold (never, no longer,
// or since a restart) is approval-void.
func (s *ControlCards) show(principal, id string) (ownerwire.SeatControlShown, error) {
	s.mu.Lock()
	evs := s.sweepLocked()
	h, ok := s.cards[id]
	ok = ok && h.state != cgReserved && h.seatPrincipal == principal
	var out ownerwire.SeatControlShown
	if ok {
		out = ownerwire.SeatControlShown{Card: slices.Clone(h.raw), SHA256: h.digest, ExpiresAt: h.replyExpiry(s.replyTime()), State: h.state}
	}
	s.mu.Unlock()
	s.emit(evs)
	if !ok {
		return ownerwire.SeatControlShown{}, cgRefusal(record.CodeApprovalVoid, "no control card has this id")
	}
	return out, nil
}

func (h *heldCard) replyExpiry(elapsed, wall time.Time) string {
	if h.state == cgPending && h.card.Kind == controlcard.KindStart {
		return record.FormatTime(pendingExpiry(h.expires, elapsed, wall))
	}
	return record.FormatTime(h.expires)
}

// readNotices is the verb notices: the notices after the one named, and how
// many were dropped. The ones the seat read before (at or below after) are
// dropped now.
func (s *ControlCards) readNotices(after int64) ownerwire.SeatControlNotices {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := 0
	for i < len(s.notices) && s.notices[i].Seq <= after {
		i++
	}
	s.notices = s.notices[i:]
	return ownerwire.SeatControlNotices{Notices: slices.Clone(s.notices), Dropped: s.dropped}
}

// act is the verb act: the seat's own acts on a desk. Each but unlock only
// reduces what the desk can do; unlock raises the unlock card.
func (s *ControlCards) act(src ownerwire.Source, p ownerwire.SeatControlParams) (ownerwire.SeatControlActed, error) {
	s.authority.Lock()
	defer s.authority.Unlock()
	if _, err := s.cfg.Auth.SeatKey(src.Principal, p.Credential); err != nil {
		return ownerwire.SeatControlActed{}, err
	}
	if p.Act == ownerwire.ControlActKeyRemove {
		return s.requestKeyRemoval(src, p)
	}
	d, ok := s.desk(p.Principal)
	if !ok {
		return ownerwire.SeatControlActed{}, errActDesk
	}
	// Persist the authorization before dispatch. The desk may still refuse
	// a stale act and records its own resulting state changes.
	if err := s.cfg.Journal(controljournal.Record{Kind: controljournal.KindSeatAct, Issuer: d.Principal.Issuer, ClientID: d.Principal.ClientID,
		Reason: p.Act, WindowEpoch: uint64(p.Epoch), SeatKeyID: p.Credential}); err != nil {
		// Authenticated revocations still take effect if storage fails.
		// Report failure to the seat. Never grant or unlock on this path.
		switch p.Act {
		case ownerwire.ControlActLock:
			err = errors.Join(err, s.cfg.Desk.LockFromSeat(d.Principal))
		case ownerwire.ControlActBrakeOff:
			err = errors.Join(err, s.cfg.Desk.BrakeOffFromSeat(d.Principal))
		}
		return ownerwire.SeatControlActed{}, err
	}
	switch p.Act {
	case ownerwire.ControlActClose:
		// The desk compares the epoch and closes in one step under its
		// mutex: a window that a renewal put in the place of the one the
		// seat read is not closed, and the seat is told window-changed.
		if p.Epoch < 1 {
			return ownerwire.SeatControlActed{}, errWindowChanged
		}
		if err := s.cfg.Desk.CloseFromSeatAt(d.Principal, uint64(p.Epoch)); err != nil {
			if errors.Is(err, deskcontrol.ErrWindowChanged) {
				return ownerwire.SeatControlActed{}, errWindowChanged
			}
			return ownerwire.SeatControlActed{}, err
		}
	case ownerwire.ControlActLock:
		// The desk ends every desk connection of the principal (its
		// EndConn), after its mutex is released.
		if err := s.cfg.Desk.LockFromSeat(d.Principal); err != nil {
			return ownerwire.SeatControlActed{}, err
		}
	case ownerwire.ControlActBrakeOff:
		// The brake comes back only with the unlock card (N4 2.3), which
		// names what took it away from the desk's own record: the desk
		// names the seat for this act.
		if err := s.cfg.Desk.BrakeOffFromSeat(d.Principal); err != nil {
			return ownerwire.SeatControlActed{}, err
		}
	case ownerwire.ControlActUnlock:
		ref, err := s.raiseUnlock(d)
		if err != nil {
			return ownerwire.SeatControlActed{}, err
		}
		return ownerwire.SeatControlActed{Card: ref.ID}, nil
	default:
		return ownerwire.SeatControlActed{}, seatauth.ErrSeatParams
	}
	s.logf("control cards: the seat's act %s on %s", p.Act, d.Principal.ClientID)
	return ownerwire.SeatControlActed{}, nil
}

func (s *ControlCards) requestKeyRemoval(src ownerwire.Source, p ownerwire.SeatControlParams) (ownerwire.SeatControlActed, error) {
	if _, err := s.cfg.Auth.SeatKey(src.Principal, p.RemoveKeyID); err != nil {
		if errors.Is(err, seatauth.ErrKeyRevoked) || errors.Is(err, seatauth.ErrKeyUnknown) {
			return ownerwire.SeatControlActed{}, errRemovalTarget
		}
		return ownerwire.SeatControlActed{}, err
	}
	keys, first, err := s.seatKeys(src.Principal)
	if err != nil {
		return ownerwire.SeatControlActed{}, err
	}
	now := s.cfg.Now()
	if len(keys) > 1 && !slices.ContainsFunc(keys, func(k seatkeys.StoredKey) bool {
		return k.ID != p.RemoveKeyID && !cgProbationary(k, first, now)
	}) {
		return ownerwire.SeatControlActed{}, seatauth.ErrKeyProbation
	}
	id, err := s.cardID()
	if err != nil {
		return ownerwire.SeatControlActed{}, err
	}
	code, err := s.coder.Next()
	if err != nil {
		return ownerwire.SeatControlActed{}, err
	}
	card := controlcard.Card{Schema: controlcard.Schema, Kind: controlcard.KindKeyRemove, ID: id, Code: code,
		Home: controlcard.Home{Name: s.cfg.HomeName, Gate: s.cfg.Gate.Instance}, Requested: record.FormatTime(now),
		SeatKeys: len(keys), RemoveKeyID: p.RemoveKeyID}
	if err := s.cfg.Journal(controljournal.Record{Kind: controljournal.KindSeatAct, Reason: p.Act, SeatKeyID: p.Credential, RemoveKeyID: p.RemoveKeyID}); err != nil {
		return ownerwire.SeatControlActed{}, err
	}
	h := &heldCard{asked: now, expires: now.Add(cgUnlockLife), seatPrincipal: src.Principal}
	ref, err := s.store(h, card, func() error { return nil })
	return ownerwire.SeatControlActed{Card: ref.ID}, err
}
