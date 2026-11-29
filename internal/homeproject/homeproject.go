// Package homeproject builds the signed ledger events that enroll one managed
// project at its home: Seed, then ConfirmReceipt for each route, then Open.
// The holder is the executing daemon: a managed binding with Store "ataniqd"
// and no launch members. Launches are recorded in the home's launch log, never
// in the ownership ledger (see assignment.Binding.carriesLaunch).
//
// The package is pure. It reads an assignment.Ledger value, decides one
// command, signs it and returns the event. The caller appends the event and
// advances the witness (enrollment.AppendAndAdvance), then applies it to its
// ledger value before it builds the next step. A step the ledger already holds
// returns ErrApplied, so a command repeated after a lost reply is harmless.
//
// A managed home is enrolled in a slot whose authority is the instance
// authority of the daemon it serves, and every key of the ledger names that
// authority as its home. The disposable mirror ledger uses a free label for its
// authority and synthetic keys; every builder refuses it with ErrMirror.
package homeproject

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"slices"

	"ataniq/internal/assignment"
)

// DaemonStore is the store name every managed holder carries.
const DaemonStore = "ataniqd"

// Route is the route every project enables. assignment requires it.
const Route = "qargi"

// TransferID names the one transfer that enrolls a managed project.
const TransferID = "managed-enroll"

// Issuer attests the evidence the home builds itself.
const Issuer = "ataniq-home"

// The disposable mirror producer addresses this synthetic row.
const (
	mirrorProject = "mirror-1"
	mirrorRole    = "mirror-lead"
)

var (
	// ErrMirror: the ledger or key is the disposable mirror's.
	ErrMirror = errors.New("homeproject: mirror ledger refused")
	// ErrHolder: the holder is not a managed binding of the daemon with no
	// launch members.
	ErrHolder = errors.New("homeproject: holder must be a managed ataniqd binding without launch members")
	// ErrProject: the project does not match its ledger header.
	ErrProject = errors.New("homeproject: project does not match the ledger")
	// ErrApplied: the ledger already holds this step.
	ErrApplied = errors.New("homeproject: step already applied")
	// ErrStep: the row is not at the phase this step needs.
	ErrStep = errors.New("homeproject: step does not apply at this phase")
)

// Project is one managed project at its home.
type Project struct {
	// Header is the enrolled ledger header the signer is bound to.
	Header assignment.Header
	// Key names the row. Key.Home equals Header.Authority.
	Key assignment.Key
	// Holder is the daemon's binding: Kind "managed", Store DaemonStore and
	// the daemon's instance authority, with no role epoch and no intent.
	Holder assignment.Binding
	// ExtraRoutes are enabled besides Route. Each is confirmed before Open.
	ExtraRoutes []string
	// Actor and Authorization are the owner and the approval reference of the
	// whole enrollment. Open must carry the Authorization of the Seed.
	Actor, Authorization string
}

// Routes lists the enabled routes: Route first, then the extras.
func (p Project) Routes() []string {
	return append([]string{Route}, p.ExtraRoutes...)
}

func validAuthority(s string) bool {
	if len(s) != 64 {
		return false
	}
	b, err := hex.DecodeString(s)
	return err == nil && hex.EncodeToString(b) == s
}

// check refuses what no builder may act on. It reads only p and the ledger.
func (p Project) check(l assignment.Ledger) error {
	h := p.Header
	if !validAuthority(h.Authority) || p.Key.Project == mirrorProject || p.Key.Role == mirrorRole {
		return ErrMirror
	}
	if _, ok := l.Row(assignment.Key{Home: h.Authority, Project: mirrorProject, Role: mirrorRole}); ok {
		return ErrMirror
	}
	cp := l.Checkpoint()
	if cp.Authority != h.Authority || cp.Store != h.Store || cp.Incarnation != h.Incarnation ||
		cp.LedgerID != h.LedgerID || p.Key.Home != h.Authority || p.Key.Project == "" || p.Key.Role == "" ||
		p.Actor == "" || p.Authorization == "" {
		return ErrProject
	}
	b := p.Holder
	if b.Kind != "managed" || b.Store != DaemonStore || b.RoleEpoch != 0 || b.LaunchIntent != "" ||
		b.ID == "" || b.Incarnation == "" || b.Conversation == "" || b.Authority != h.Authority {
		return ErrHolder
	}
	seen := map[string]bool{Route: true}
	for _, r := range p.ExtraRoutes {
		if r == "" || seen[r] {
			return ErrProject
		}
		seen[r] = true
	}
	return nil
}

// NewEvidence builds one piece of evidence the home attests itself. The digest
// is deterministic over every member, so a repeated command has the same bytes.
func NewEvidence(kind, subject, outcome string, scope assignment.Head, scopeEventID, transferID string) assignment.Evidence {
	h := sha256.New()
	field := func(s string) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(s)))
		h.Write(n[:])
		h.Write([]byte(s))
	}
	h.Write([]byte("ataniq.homeproject.evidence.v1\x00"))
	for _, s := range []string{kind, subject, outcome, scope.BindingID, scope.Key.Home, scope.Key.Project,
		scope.Key.Role, string(scope.Phase), scope.TransferID, scopeEventID, transferID} {
		field(s)
	}
	var n [16]byte
	binary.BigEndian.PutUint64(n[:8], scope.Generation)
	binary.BigEndian.PutUint64(n[8:], scope.Revision)
	h.Write(n[:])
	return assignment.Evidence{
		Kind: kind, Subject: subject, Outcome: outcome, Issuer: Issuer, Revision: "1",
		Digest: hex.EncodeToString(h.Sum(nil)), Scope: scope, ScopeEventID: scopeEventID, TransferID: transferID,
	}
}

// decide runs one command through the ledger's rules and signs the result.
func decide(l assignment.Ledger, p Project, s assignment.Signer, c assignment.Command) (assignment.Event, error) {
	e, _, err := assignment.Decide(l, c)
	if err != nil {
		return assignment.Event{}, err
	}
	if e == nil {
		return assignment.Event{}, ErrApplied
	}
	body, err := e.SigningBytes()
	if err != nil {
		return assignment.Event{}, err
	}
	e.Signature, err = s.Sign(p.Header, body)
	if err != nil {
		return assignment.Event{}, err
	}
	return *e, nil
}

func (p Project) command(k assignment.Kind, expected assignment.Head, request string) assignment.Command {
	return assignment.Command{Kind: k, Expected: expected, TransferID: TransferID, RequestID: request,
		Actor: p.Actor, Authorization: p.Authorization}
}

// Seed builds the signed Seed that records the daemon as the holder of a
// project that has no row yet. The row ends committed-closed at generation 1.
func Seed(l assignment.Ledger, p Project, s assignment.Signer) (assignment.Event, error) {
	if err := p.check(l); err != nil {
		return assignment.Event{}, err
	}
	if row, ok := l.Row(p.Key); ok {
		if row.Holder == p.Holder {
			return assignment.Event{}, ErrApplied
		}
		return assignment.Event{}, ErrStep
	}
	scope := assignment.Head{Key: p.Key}
	c := p.command(assignment.Seed, scope, "seed")
	c.Candidate = p.Holder
	c.Evidence = append(c.Evidence, NewEvidence("enrollment", p.Holder.ID, "verified", scope, "", TransferID))
	for _, r := range p.Routes() {
		c.Evidence = append(c.Evidence, NewEvidence("route", r, "enabled", scope, "", TransferID))
	}
	return decide(l, p, s, c)
}

// ConfirmReceipt builds the signed confirmation that the daemon installed the
// seeded holder and refuses the stale one on one route. Each route needs one.
func ConfirmReceipt(l assignment.Ledger, p Project, s assignment.Signer, route string) (assignment.Event, error) {
	row, tr, err := p.seeded(l)
	if err != nil {
		return assignment.Event{}, err
	}
	if !slices.Contains(tr.Routes, route) {
		return assignment.Event{}, ErrProject
	}
	if row.Head.Phase == assignment.PhaseConfirmed || slices.Contains(subjects(tr.Confirmations), route) {
		return assignment.Event{}, ErrApplied
	}
	if row.Head.Phase != assignment.PhaseCommittedClosed {
		return assignment.Event{}, ErrStep
	}
	c := p.command(assignment.ConfirmReceipt, row.Head, "confirm-"+route)
	c.Evidence = append(c.Evidence, NewEvidence("route", route, "installed-stale-refused", tr.Committed, tr.CommittedEventID, TransferID))
	return decide(l, p, s, c)
}

// Open builds the signed Open that admits the holder once every route is
// confirmed. After it the row is confirmed and admits launches under its head.
func Open(l assignment.Ledger, p Project, s assignment.Signer) (assignment.Event, error) {
	row, tr, err := p.seeded(l)
	if err != nil {
		return assignment.Event{}, err
	}
	if row.Head.Phase == assignment.PhaseConfirmed {
		return assignment.Event{}, ErrApplied
	}
	if row.Head.Phase != assignment.PhaseCommittedClosed {
		return assignment.Event{}, ErrStep
	}
	for _, r := range tr.Routes {
		if !slices.Contains(subjects(tr.Confirmations), r) {
			return assignment.Event{}, ErrStep
		}
	}
	c := p.command(assignment.Open, row.Head, "open")
	c.Evidence = append(c.Evidence, NewEvidence("enrollment", row.Holder.ID, "current", row.Head, "", TransferID))
	return decide(l, p, s, c)
}

// seeded returns the row and its enrollment transfer after Seed, for a row
// this project's own Seed created.
func (p Project) seeded(l assignment.Ledger) (assignment.Row, assignment.Transfer, error) {
	if err := p.check(l); err != nil {
		return assignment.Row{}, assignment.Transfer{}, err
	}
	row, ok := l.Row(p.Key)
	if !ok || row.Holder != p.Holder {
		return assignment.Row{}, assignment.Transfer{}, ErrStep
	}
	tr, ok := l.Transfer(p.Key, TransferID)
	if !ok || row.LastTransferID != TransferID {
		return assignment.Row{}, assignment.Transfer{}, ErrStep
	}
	return row, tr, nil
}

func subjects(es []assignment.Evidence) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.Subject)
	}
	return out
}
