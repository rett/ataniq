package leaddaemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/approval/seatauth"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/peercred"
)

// This file is the daemon's root admin service (N4 1.1, 1.4, 2.3 and 4.2):
// root's break-glass (a stop-only window in phase 1, never one that allows
// start), the pairing of seat credentials, and root's desk unlock
// and brake-off. It serves the listener it is given, which the composition
// takes with clientapi.ListenAdminSocket from the descriptor the system
// manager passes in as ataniq-admin; it never opens a socket or a file
// itself. Every connection is root's: the peer's credentials are read before
// a byte is read or written, and any other peer is closed with nothing
// written. The service has no operation that starts a lead, admits an
// operation or decides a card, and no port that could.
//
// It has no build tag but its _linux suffix: it is the managed path's, in
// the release build. The dev launch build also serves root's request to
// define a managed lead, through the build-specific devOperation.

// AdminDesk is what the admin service needs of the desk's control state: the
// methods of a *deskcontrol.Desk it calls, and nothing that starts, admits or
// decides.
type AdminDesk interface {
	Connections() []deskcontrol.ConnInfo
	BreakGlass(req deskcontrol.BreakGlassRequest, log func(deskcontrol.Window) error) (deskcontrol.Window, error)
	Unlock(p deskcontrol.Principal) error
	BrakeOff(p deskcontrol.Principal) error
}

var _ AdminDesk = (*deskcontrol.Desk)(nil)

// AdminPairing is what the admin service needs of the seat's
// authentication: the desk's side of a pairing, the methods of a
// *seatauth.Auth. The composition passes the same Auth the gate serves
// seat.pair with, so the seat redeems the code root started.
type AdminPairing interface {
	PairStart(replace bool) (code string, ends time.Time, err error)
	PairStatus() ownerwire.PairStatus
	PairConfirm(pendingID string) (seatkeys.StoredKey, error)
	PairReject(pendingID string) error
}

var _ AdminPairing = (*seatauth.Auth)(nil)

// Root can raise an add and replace one that still waits, never decide it.
type adminKeyAdds interface {
	checkKeyAdd(AdminPairCodeParams) error
	addBlocked() error
	raiseKeyAdd(seatkeys.NewKey) (CardRef, error)
}

// AdminConfig is what an [Admin] is made of. Every field is required but
// Peer, Greet and Log.
type AdminConfig struct {
	devAdminConfig
	// Desk is the desk's control state.
	Desk AdminDesk
	// Desks are the host's desks, 1 to 8: the list the control cards use.
	Desks []ControlDeskName
	// Targets gives a principal's current directory rows, for the list.
	Targets func(deskcontrol.Principal) []deskcontrol.TargetRef
	// Pairing is the seat's authentication, and Keys the list of keys it
	// writes, read here for the rule of the first credential.
	Pairing AdminPairing
	Keys    seatauth.KeyStore
	// The card service shares authority with commits and pmu with seat.pair.
	authority sync.Locker
	pmu       sync.Locker
	keyAdds   adminKeyAdds
	// Journal writes a break-glass record durably; the composition passes
	// (*controljournal.Journal).Event. It is called with the desk's mutex
	// held and must not call into the desk.
	Journal func(controljournal.Record) error
	// SeatUp says whether a pinned seat is connected now; the composition
	// passes (*ControlCards).Reachable.
	SeatUp func() bool
	// Notice queues a notice for the seat; the composition passes
	// (*ControlCards).QueueNotice.
	Notice func(Notice)
	// Peer reads each connection's peer; nil means peercred.New().
	Peer peercred.Reader
	// Greet writes the hello with the daemon's own credentials; nil means
	// peercred.SendCredentials.
	Greet func(net.Conn, []byte) error
	// Now is the clock.
	Now func() time.Time
	// Log receives one line for what the service did; nil discards it. No
	// line holds a pairing code or root's reason.
	Log func(format string, a ...any)
}

// Admin is the root admin service.
type Admin struct {
	cfg AdminConfig
	// hold is set only by a successful add start, under pmu.
	hold func(string) (seatkeys.NewKey, error)
}

// The notices the admin service queues for the seat.
const (
	NoticeBreakGlass     = "break-glass"
	NoticeUnlockedByRoot = "unlocked-by-root"
)

// The limits of a connection: how many are served at once, how long the
// request may wait and take once begun, and how long a write may take.
const (
	adminMaxConns     = 4
	adminIdle         = 30 * time.Second
	adminStarted      = 5 * time.Second
	adminWriteTimeout = 5 * time.Second
	adminMaxMinutes   = 30
)

// NewAdmin makes the admin service. It refuses a missing required field and
// a list of desks that is not 1 to 8 desks of the seat's grammar, none twice.
func NewAdmin(cfg AdminConfig) (*Admin, error) {
	switch {
	case cfg.Desk == nil, cfg.Targets == nil, cfg.Pairing == nil, cfg.Keys == nil, cfg.authority == nil, cfg.Journal == nil,
		cfg.pmu == nil, cfg.keyAdds == nil, cfg.SeatUp == nil, cfg.Notice == nil, cfg.Now == nil:
		return nil, errors.New("admin: a required field is missing")
	case len(cfg.Desks) < 1 || len(cfg.Desks) > ownerwire.MaxControlDesks:
		return nil, fmt.Errorf("admin: 1 to %d desks", ownerwire.MaxControlDesks)
	}
	principals, accounts := map[string]bool{}, map[string]bool{}
	for _, d := range cfg.Desks {
		if !ownerwire.ValidControlWord(d.Principal.ClientID, 64, ':') || !ownerwire.ValidControlWord(d.Account, 32, '_') ||
			d.Principal.Issuer == "" || principals[d.Principal.ClientID] || accounts[d.Account] {
			return nil, errors.New("admin: a desk is not of its form, or is named twice")
		}
		principals[d.Principal.ClientID], accounts[d.Account] = true, true
	}
	cfg.Desks = slices.Clone(cfg.Desks)
	if cfg.Peer == nil {
		cfg.Peer = peercred.New()
	}
	if cfg.Greet == nil {
		cfg.Greet = peercred.SendCredentials
	}
	return &Admin{cfg: cfg}, nil
}

func (s *Admin) logf(format string, a ...any) {
	if s.cfg.Log != nil {
		s.cfg.Log(format, a...)
	}
}

// Serve accepts connections on l and serves each with [Admin.ServeConn], at
// most four at once: another is closed at once, and logged. It returns nil
// when ctx ends (it closes l then) and the accept error otherwise, after the
// connections it serves have ended.
func (s *Admin) Serve(ctx context.Context, l net.Listener) error {
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	slots := make(chan struct{}, adminMaxConns)
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case slots <- struct{}{}:
		default:
			s.logf("admin: refused a connection: %d are served", adminMaxConns)
			c.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			s.ServeConn(ctx, c)
		}()
	}
}

// ServeConn serves one connection and closes it: it reads the peer first and
// closes, with nothing written, unless it is root; it sends the hello with the
// daemon's credentials, reads one request, runs it, writes one reply and
// closes. Nothing after the first request is read.
func (s *Admin) ServeConn(ctx context.Context, c net.Conn) {
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	peer, err := s.cfg.Peer.Read(c)
	if err != nil {
		s.logf("admin: refused a peer whose credentials could not be read")
		return
	}
	uid := peer.UID()
	peer.Close()
	if uid != 0 {
		s.logf("admin: refused peer uid %d", uid)
		return
	}
	c.SetWriteDeadline(time.Now().Add(adminWriteTimeout))
	if err := s.cfg.Greet(c, AdminHello()); err != nil {
		s.logf("admin: the hello could not be sent")
		return
	}
	f, err := frame.ReadConn(c, frame.MaxFrame, adminIdle, adminStarted)
	switch {
	case errors.Is(err, frame.ErrTooLarge), errors.Is(err, frame.ErrMalformed), errors.Is(err, frame.ErrVersion):
		s.reply(c, nil, &adminRefused{word: AdminMalformed})
		return
	case err != nil:
		return
	}
	result, err := s.run(ctx, f)
	s.reply(c, result, err)
}

// adminRefused is a refusal of an operation, with its word.
type adminRefused struct {
	word                string
	credentialUncertain bool
}

func (e *adminRefused) Error() string { return "admin: refused: " + e.word }

func refuse(word string) error { return &adminRefused{word: word} }

// reply writes the one reply of a connection: ok with the result, or refused
// with the word of err (failed for an error that has none, which is logged).
func (s *Admin) reply(c net.Conn, result any, err error) {
	c.SetWriteDeadline(time.Now().Add(adminWriteTimeout))
	if err == nil {
		if werr := frame.WriteValue(c, AdminKindOK, result, frame.MaxLarge); werr == nil {
			return
		}
		err = errors.New("the result could not be written")
	}
	var r *adminRefused
	if !errors.As(err, &r) {
		s.logf("admin: failed: %s", SafeText(err.Error()))
		r = &adminRefused{word: AdminFailed}
	}
	_ = frame.WriteValue(c, AdminKindRefused, adminRefusal{Code: r.word, CredentialUncertain: r.credentialUncertain}, frame.MaxFrame)
}

// run decodes the request's params strictly and runs its operation.
func (s *Admin) run(ctx context.Context, f frame.Frame) (any, error) {
	op, ok := adminOpOfKind(f.Kind)
	if !ok {
		return nil, refuse(AdminUnknownOp)
	}
	decode := func(v any) error {
		if err := frame.Unmarshal(f.Body, v, adminBodyMax); err != nil {
			return refuse(AdminMalformed)
		}
		return nil
	}
	switch op {
	case AdminBreakGlassList:
		var p AdminEmpty
		if err := decode(&p); err != nil {
			return nil, err
		}
		return s.list(), nil
	case AdminBreakGlassOpen:
		var p AdminOpenParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		return s.open(p)
	case AdminDeskUnlock, AdminDeskBrakeOff:
		var p AdminDeskParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		return s.desk(op, p)
	case AdminPairCode, AdminPairConfirm, AdminPairReject, AdminPairStatus:
		return s.pair(op, decode)
	}
	return s.devOperation(ctx, op, decode)
}

// account returns the account of a principal among the desks.
func (s *Admin) account(p deskcontrol.Principal) (string, bool) {
	for _, d := range s.cfg.Desks {
		if d.Principal == p {
			return d.Account, true
		}
	}
	return "", false
}

// conns lists the live control connections of the host's desks, with their
// accounts.
func (s *Admin) conns() ([]deskcontrol.ConnInfo, []string) {
	var out []deskcontrol.ConnInfo
	var accounts []string
	for _, c := range s.cfg.Desk.Connections() {
		account, ok := s.account(c.Principal)
		if !ok || len(c.ConnHash) != 64 {
			s.logf("admin: a control connection of a principal that is not one of the desks is not listed")
			continue
		}
		out = append(out, c)
		accounts = append(accounts, account)
	}
	return out, accounts
}

// list is break-glass.list: what the daemon holds, and nothing else.
func (s *Admin) list() AdminList {
	conns, accounts := s.conns()
	out := AdminList{Conns: []AdminConn{}, SeatUp: s.cfg.SeatUp()}
	for i, c := range conns {
		a := AdminConn{
			Conn: c.ConnHash[:16], Principal: c.Principal.ClientID, Account: accounts[i], OpenedAt: record.FormatTime(c.Opened),
			Window: c.Window != nil, BreakGlass: c.Window != nil && c.Window.BreakGlass, Pending: c.Pending, Locked: c.Locked,
			Targets: []AdminTarget{},
		}
		for _, t := range s.cfg.Targets(c.Principal) {
			if t.Launch != "" {
				a.Targets = append(a.Targets, AdminTarget{Target: string(t.Target), Launch: string(t.Launch)})
			}
		}
		out.Conns = append(out.Conns, a)
	}
	return out
}

// validShortConn reports whether s is 16 lower-case hex digits.
func validShortConn(s string) bool {
	return len(s) == 16 && strings.Trim(s, "0123456789abcdef") == ""
}

// openOps reads the operation words of break-glass.open, which hold no
// start: stop, send or interrupt, each a word of an operation and each once.
// A duplicate is malformed, as an unknown word is.
func openOps(words []string) ([]deskcontrol.Op, error) {
	if len(words) == 0 {
		return nil, refuse(AdminMalformed)
	}
	ops := make([]deskcontrol.Op, 0, len(words))
	for _, w := range words {
		switch op := deskcontrol.Op(w); op {
		case deskcontrol.OpStop, deskcontrol.OpSend, deskcontrol.OpInterrupt:
			if slices.Contains(ops, op) {
				return nil, refuse(AdminMalformed)
			}
			ops = append(ops, op)
		default:
			return nil, refuse(AdminMalformed)
		}
	}
	return ops, nil
}

// open is break-glass.open. It never pairs, unlocks or decides a card.
func (s *Admin) open(p AdminOpenParams) (AdminOpened, error) {
	if p.Minutes < 1 || p.Minutes > adminMaxMinutes {
		return AdminOpened{}, refuse(AdminMinutes)
	}
	if p.Reason != "" && !controljournal.ValidRootReason(p.Reason) {
		return AdminOpened{}, refuse(AdminReasonInvalid)
	}
	if slices.Contains(p.Ops, string(deskcontrol.OpStart)) {
		return AdminOpened{}, refuse(AdminStartNever)
	}
	ops, err := openOps(p.Ops)
	if err != nil {
		return AdminOpened{}, err
	}
	if !validShortConn(p.Conn) || len(p.Targets) == 0 || len(p.Targets) > controlcard.MaxTargets {
		return AdminOpened{}, refuse(AdminMalformed)
	}
	targets := make([]deskcontrol.Target, 0, len(p.Targets))
	for i, t := range p.Targets {
		if !adminTargetOK(t) || slices.Contains(p.Targets[:i], t) {
			return AdminOpened{}, refuse(AdminMalformed)
		}
		targets = append(targets, deskcontrol.Target(t))
	}
	conns, accounts := s.conns()
	found := -1
	for i, c := range conns {
		if strings.HasPrefix(c.ConnHash, p.Conn) {
			if found >= 0 {
				return AdminOpened{}, refuse(AdminConnUnknown)
			}
			found = i
		}
	}
	if found < 0 {
		return AdminOpened{}, refuse(AdminConnUnknown)
	}
	conn, account := conns[found], accounts[found]
	seatUp := s.cfg.SeatUp()
	if seatUp && p.Reason == "" {
		return AdminOpened{}, refuse(AdminReasonNeeded)
	}
	req := deskcontrol.BreakGlassRequest{
		Principal: conn.Principal, ConnHash: conn.ConnHash, Targets: targets, Ops: ops,
		Duration: time.Duration(p.Minutes) * time.Minute,
	}
	if !slices.Equal(ops, []deskcontrol.Op{deskcontrol.OpStop}) {
		s.cfg.authority.Lock()
		defer s.cfg.authority.Unlock()
		if _, err := s.cfg.Keys.EnrollmentKeys(); err != nil {
			return AdminOpened{}, refuse(AdminOwnerRecovery)
		}
	}
	w, err := s.cfg.Desk.BreakGlass(req, func(w deskcontrol.Window) error {
		rec := controljournal.Record{
			Kind: controljournal.KindBreakGlass, Issuer: w.Principal.Issuer, ClientID: w.Principal.ClientID,
			ConnHash: conn.ConnHash, WindowEpoch: w.Epoch, RootReason: p.Reason,
		}
		for _, t := range w.Targets {
			rec.Targets = append(rec.Targets, controljournal.TargetLaunch{Target: t.Target.JournalID(), LaunchID: string(t.Launch)})
		}
		for _, o := range w.Ops {
			rec.Ops = append(rec.Ops, controljournal.Op(o))
		}
		return s.cfg.Journal(rec)
	})
	if err != nil {
		return AdminOpened{}, breakGlassRefusal(err)
	}
	now := s.cfg.Now()
	s.cfg.Notice(Notice{Kind: NoticeBreakGlass, Principal: conn.Principal, At: now})
	s.logf("admin: break-glass opened for %s conn %s epoch %d ops %s minutes %d targets %d",
		conn.Principal.ClientID, p.Conn, w.Epoch, opsText(w.Ops), p.Minutes, len(w.Targets))
	out := AdminOpened{
		Principal: conn.Principal.ClientID, Account: account, Conn: p.Conn, ConnHash: conn.ConnHash,
		WindowEpoch: frame.Counter(w.Epoch), Targets: []AdminTarget{}, OpenedAt: record.FormatTime(w.OpenedAt),
		ClosesAt: record.FormatTime(w.AbsoluteDeadline), Reason: p.Reason, SeatUp: seatUp, NoticeQueued: true,
	}
	for _, t := range w.Targets {
		out.Targets = append(out.Targets, AdminTarget{Target: string(t.Target), Launch: string(t.Launch)})
	}
	for _, o := range w.Ops {
		out.Ops = append(out.Ops, string(o))
	}
	return out, nil
}

// adminTargetOK reports whether s can be a target the journal encodes:
// 1 to 256 bytes of printable ASCII without a space, a quote or a backslash.
func adminTargetOK(s string) bool {
	if len(s) < 1 || len(s) > 256 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x21 || c > 0x7e || c == '"' || c == '\\' {
			return false
		}
	}
	return true
}

func opsText(ops []deskcontrol.Op) string {
	words := make([]string, 0, len(ops))
	for _, o := range ops {
		words = append(words, string(o))
	}
	return strings.Join(words, ",")
}

// breakGlassRefusal is the word of a refusal of the desk's BreakGlass.
func breakGlassRefusal(err error) error {
	for _, m := range []struct {
		err  error
		word string
	}{
		{deskcontrol.ErrNoConnection, AdminConnGone},
		{deskcontrol.ErrLocked, AdminLocked},
		{deskcontrol.ErrWindowOpen, AdminWindowOpen},
		{deskcontrol.ErrNoTarget, AdminTargetUnknown},
		{deskcontrol.ErrOpNotAllowed, AdminOpNotBuilt},
		{deskcontrol.ErrStartNever, AdminStartNever},
		{deskcontrol.ErrBreakGlassDuration, AdminMinutes},
		{deskcontrol.ErrBreakGlassLog, AdminJournal},
		{deskcontrol.ErrBadRequest, AdminMalformed},
	} {
		if errors.Is(err, m.err) {
			return refuse(m.word)
		}
	}
	return err
}

// desk is desk.unlock and desk.brake-off. An unlock raises what a desk may
// do, so the seat is told; a brake-off only lowers it.
func (s *Admin) desk(op AdminOp, p AdminDeskParams) (AdminEmpty, error) {
	var principal deskcontrol.Principal
	found := false
	for _, d := range s.cfg.Desks {
		if d.Account == p.Account {
			principal, found = d.Principal, true
		}
	}
	if !found {
		return AdminEmpty{}, refuse(AdminDeskUnknown)
	}
	s.cfg.authority.Lock()
	defer s.cfg.authority.Unlock()
	if _, err := s.cfg.Keys.EnrollmentKeys(); err != nil {
		return AdminEmpty{}, refuse(AdminOwnerRecovery)
	}
	if op == AdminDeskBrakeOff {
		if err := s.cfg.Desk.BrakeOff(principal); err != nil {
			return AdminEmpty{}, deskRefusal(err)
		}
		s.logf("admin: brake off for %s", principal.ClientID)
		return AdminEmpty{}, nil
	}
	if err := s.cfg.Desk.Unlock(principal); err != nil {
		return AdminEmpty{}, deskRefusal(err)
	}
	s.cfg.Notice(Notice{Kind: NoticeUnlockedByRoot, Principal: principal, At: s.cfg.Now()})
	s.logf("admin: unlocked %s", principal.ClientID)
	return AdminEmpty{}, nil
}

func deskRefusal(err error) error {
	switch {
	case errors.Is(err, deskcontrol.ErrRevocationUnrecorded), errors.Is(err, deskcontrol.ErrJournal):
		return refuse(AdminJournal)
	case errors.Is(err, deskcontrol.ErrNotLocked):
		return refuse(AdminNotLocked)
	case errors.Is(err, deskcontrol.ErrBadRequest):
		return refuse(AdminMalformed)
	}
	return err
}
