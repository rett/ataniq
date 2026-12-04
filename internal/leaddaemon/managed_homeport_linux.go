package leaddaemon

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/clientapi"
	"ataniq/internal/homeclient"
	"ataniq/internal/homegate"
	"ataniq/internal/instanceid"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
)

// This file is the home client's two ports over what the managed daemon
// holds: the registry port over the real version 3 registry (N1-09 owns the
// file and the composition adapts it), and the sink of the owner notices the
// client raises. It opens nothing and dials nothing.

// managedRegistry is the home client's [homeclient.Registry] over the managed
// registry. Every method is safe for concurrent use, as the registry's are.
type managedRegistry struct {
	reg *leadregistry.Registry
	hdr homeclient.RegistryHeader
	// launched, when set, is told the role and launch of every launch-begin
	// this port wrote: the home client's catch-up and its expired bind record launches
	// that no start of this daemon reports.
	launched func(leadrole.Role, wire.LaunchID)
}

var _ homeclient.Registry = (*managedRegistry)(nil)

// newManagedRegistry adapts reg, which OpenManaged opened in the state root
// of instance with pins: OpenManaged refused a journal whose header names
// another instance or another home, so the header is the instance's and the
// pins'.
func newManagedRegistry(reg *leadregistry.Registry, instance instanceid.Binding, pins leadregistry.HomePins) *managedRegistry {
	return &managedRegistry{reg: reg, hdr: homeclient.RegistryHeader{
		Version:     homeclient.RegistryVersion,
		Authority:   instance.Authority,
		Incarnation: instance.Incarnation,
		HomeKeyID:   homegate.KeyID(pins.Key),
		LedgerID:    pins.LedgerID,
		LaunchLogID: pins.LaunchLogID,
	}}
}

// Header is the registry's header; a closed registry has none.
func (m *managedRegistry) Header() (homeclient.RegistryHeader, error) {
	if _, err := m.reg.LaunchHead(); err != nil {
		return homeclient.RegistryHeader{}, err
	}
	return m.hdr, nil
}

// Launches is every launch-begin of the registry in registry order, with the
// registry's own outcome words, which are the ones launchrec.SupersededOutcome
// takes (a test ties them).
func (m *managedRegistry) Launches() ([]homeclient.RecordedLaunch, error) {
	ls, err := m.reg.BoundLaunches()
	if err != nil {
		return nil, err
	}
	out := make([]homeclient.RecordedLaunch, len(ls))
	for i, l := range ls {
		out[i] = homeclient.RecordedLaunch{Line: l.Line, Outcome: string(l.Outcome), Reason: string(l.Reason)}
	}
	return out, nil
}

// BeginLaunchBound writes the launch-begin of the signed line, for the role
// the line names.
func (m *managedRegistry) BeginLaunchBound(line []byte) error {
	rec, err := launchrec.Decode(line)
	if err != nil {
		return err
	}
	role, err := leadrole.Parse(rec.Role)
	if err != nil {
		return err
	}
	in, err := m.reg.BeginLaunchBound(role, line)
	if err != nil {
		return err
	}
	if m.launched != nil {
		m.launched(role, wire.LaunchID{Epoch: in.Epoch, Intent: in.ID})
	}
	return nil
}

// RecordOutcome writes the outcome of a launch with its reason; one taken
// from the home's log is marked recovered-from-log.
func (m *managedRegistry) RecordOutcome(o homeclient.Outcome) error {
	role, err := leadrole.Parse(o.Role)
	if err != nil {
		return err
	}
	reason := leadregistry.OutcomeReason(o.Reason)
	if o.RecoveredFromLog {
		reason = leadregistry.OutcomeReasonRecoveredFromLog
	}
	_, err = m.reg.RecordOutcomeWith(role, o.Launch.Intent, o.Launch.Epoch, leadregistry.Outcome(o.Outcome),
		leadregistry.UnitEvidence{}, leadregistry.OutcomeOptions{Reason: reason})
	return err
}

// Inhibit writes a durable inhibition; one of the same key, reason and launch
// as one recorded writes nothing.
func (m *managedRegistry) Inhibit(in homeclient.Inhibition) error {
	return m.reg.Inhibit(leadregistry.Inhibition{Key: in.Key, Reason: leadregistry.InhibitReason(in.Reason),
		Detail: in.Detail, Launch: cloneLaunchID(in.Launch)})
}

// Inhibitions are the registry's inhibitions in journal order.
func (m *managedRegistry) Inhibitions() ([]homeclient.Inhibition, error) {
	held, err := m.reg.Inhibitions()
	if err != nil {
		return nil, err
	}
	out := make([]homeclient.Inhibition, len(held))
	for i, in := range held {
		out[i] = homeclient.Inhibition{Key: in.Key, Reason: string(in.Reason), Detail: in.Detail, Launch: cloneLaunchID(in.Launch)}
	}
	return out, nil
}

func cloneLaunchID(l *assignment.LaunchID) *assignment.LaunchID {
	if l == nil {
		return nil
	}
	c := *l
	return &c
}

// noticeQueue is what the notice sink needs of the control cards: their
// QueueNotice.
type noticeQueue interface {
	QueueNotice(Notice)
}

// managedNotices is the home client's [homeclient.Notices]: each disposition
// is one log line, with its kind, the key's project and role and the launch's
// role epoch, and its detail through SafeText (never the rest of a key, a
// launch intent or a signature), and is counted. Once the control cards are
// attached it is queued for the seat too, under the desk's principal; a
// disposition before then is logged only.
type managedNotices struct {
	logf func(format string, a ...any)
	now  func() time.Time
	n    atomic.Int64

	mu        sync.Mutex
	cards     noticeQueue
	principal clientapi.Principal
}

var _ homeclient.Notices = (*managedNotices)(nil)

// errNoticeAttached is a second attach.
var errNoticeAttached = errors.New("leaddaemon: the notices are attached to the control cards already")

// attach makes later dispositions seat notices too, queued under principal.
func (m *managedNotices) attach(cards noticeQueue, principal clientapi.Principal) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cards != nil {
		return errNoticeAttached
	}
	m.cards, m.principal = cards, principal
	return nil
}

// Raise logs, counts and, once attached, queues the disposition.
func (m *managedNotices) Raise(d homeclient.Disposition) {
	m.n.Add(1)
	kind := SafeText(d.Kind)
	lead := "the registry"
	var project, role string
	if d.Key != nil {
		project, role = d.Key.Project, d.Key.Role
		lead = SafeText(project) + "/" + SafeText(role)
	}
	at := ""
	if d.Launch != nil {
		at = fmt.Sprintf(" at role epoch %d", d.Launch.Epoch)
	}
	if m.logf != nil {
		m.logf("home: owner notice %s for %s%s: %s", kind, lead, at, SafeText(d.Detail))
	}
	m.mu.Lock()
	cards, principal := m.cards, m.principal
	m.mu.Unlock()
	if cards == nil {
		return
	}
	n := Notice{Kind: d.Kind, Principal: principal, Project: project, Role: role}
	if m.now != nil {
		n.At = m.now()
	}
	cards.QueueNotice(n)
}

// Count is how many dispositions were raised since the daemon started.
func (m *managedNotices) Count() int64 { return m.n.Load() }
