package deskcontrol

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/clientapi"
)

// Principal and ConnID are the desk principal and the connection ID of
// [clientapi].
type (
	Principal = clientapi.Principal
	ConnID    = clientapi.ConnID
)

// Target is a lead as the directory names it (the home's target, version 2).
// The package holds it as an opaque value and compares it for equality.
type Target string

// LaunchID is the full launch ID of a lead's launch. The package holds it as
// an opaque value and compares it for equality. The zero value says that the
// target has never been launched.
type LaunchID string

// TargetRef is a target at one launch: what a window holds and what a control
// operation names.
type TargetRef struct {
	Target Target
	Launch LaunchID
}

// A view token is only needed for the child dial and opening handshake.
const viewTokenTTL = 30 * time.Second

// Keep the issue time in the connection's private map key. Only the random
// hex token goes on the wire. The offset from connection open preserves
// elapsed time across wall clock steps and leaves TargetRef unchanged.
func viewTokenKey(token string, issued time.Duration) string {
	return token + ":" + strconv.FormatInt(int64(issued), 10)
}

func viewTokenIssued(key string) (time.Duration, error) {
	_, offset, _ := strings.Cut(key, ":")
	ns, err := strconv.ParseInt(offset, 10, 64)
	return time.Duration(ns), err
}

func (c *controlConn) findViewToken(token string) (string, bool) {
	for key := range c.tokens {
		if id, _, _ := strings.Cut(key, ":"); id == token {
			return key, true
		}
	}
	return "", false
}

// Op is an operation a window may allow.
type Op string

// The operations of a window, as the control card names them.
const (
	OpStop      Op = controlcard.OpStop
	OpStart     Op = controlcard.OpStart
	OpSend      Op = controlcard.OpSend
	OpInterrupt Op = controlcard.OpInterrupt
)

// maxIDLen caps legacy identifiers and launch IDs.
const maxIDLen = 256

func validID(s string, empty bool) bool {
	if s == "" {
		return empty
	}
	if len(s) > maxIDLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// validTarget reports whether t can be named by a request that may reach the
// control journal. Only a framed directory ID can use the wider target grammar.
func validTarget(t Target) bool {
	if !strings.HasPrefix(string(t), "lead2/") {
		return journalSafe(string(t), maxIDLen)
	}
	if len(t) > maxDirectoryTarget || !utf8.ValidString(string(t)) || strings.ContainsFunc(string(t), func(r rune) bool {
		return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
	}) {
		return false
	}
	_, _, ok := t.DirectoryLead()
	return ok
}

// A full-width generation and the managed binding reference fit with both
// occurrences of the longest project name and the authority fingerprint.
const maxDirectoryTarget = 512

// JournalID preserves a printable target verbatim. A directory binding can
// contain UTF-8, spaces or quotes. Encode that target reversibly under a
// prefix whose space cannot occur in a legacy journal identifier.
func (t Target) JournalID() string {
	if t != "" && !validTarget(t) {
		return "\x00" // invalid in a journal field and distinct from every receipt key
	}
	if t == "" || journalSafe(string(t), maxDirectoryTarget) {
		return string(t)
	}
	return "base64 " + base64.RawURLEncoding.EncodeToString([]byte(t))
}

// DirectoryLead reads the project and role of a length-framed directory ID.
func (t Target) DirectoryLead() (project, lead string, ok bool) {
	rest, ok := strings.CutPrefix(string(t), "lead2/")
	if !ok {
		return "", "", false
	}
	var fields []string
	for len(fields) < 5 {
		n, after, found := strings.Cut(rest, ":")
		size, err := strconv.Atoi(n)
		if !found || err != nil || size <= 0 || size > len(after) || strconv.Itoa(size) != n {
			return "", "", false
		}
		fields, rest = append(fields, after[:size]), after[size:]
	}
	if rest != "" {
		return "", "", false
	}
	generation, err := strconv.ParseUint(fields[3], 10, 64)
	if err != nil || generation == 0 || strconv.FormatUint(generation, 10) != fields[3] {
		return "", "", false
	}
	return fields[1], fields[2], true
}

// validLaunch is validTarget for a launch ID; empty is the one value taken
// only when empty is true.
func validLaunch(l LaunchID, empty bool) bool {
	if l == "" {
		return empty
	}
	return validID(string(l), false) && journalSafe(string(l), maxIDLen)
}

// RequestID names a request for a window or a renewal. It is drawn at random
// by the process that took the request, so no other process can know it.
type RequestID string

// RequestKind says what a request asks for.
type RequestKind string

// The kinds of request.
const (
	KindWindow RequestKind = "window"
	KindRenew  RequestKind = "renew"
)

// CloseReason says why a window closed; it is the word the card and the
// control journal carry.
type CloseReason string

// The reasons a window closes.
const (
	CloseIdle       CloseReason = "idle"
	CloseAbsolute   CloseReason = "absolute"
	CloseConsole    CloseReason = "console"
	CloseSeat       CloseReason = "seat"
	CloseLock       CloseReason = "lock"
	CloseConnection CloseReason = "connection-ended"
	CloseSecondConn CloseReason = "second-connection"
	CloseNoTargets  CloseReason = "no-targets"
	// CloseRefusals: the principal's counted refusals reached
	// [Limits].RefusalsToClose within [Limits].RefusalSpan.
	CloseRefusals CloseReason = "refusals"
)

// HoldReason says why the sends queued under a window epoch become held.
type HoldReason string

// The reasons a send is held by this package.
const (
	HoldWindowClosed    HoldReason = "window-closed"
	HoldWindowRenewed   HoldReason = "window-renewed"
	HoldConnectionEnded HoldReason = "connection-ended"
	HoldTargetChanged   HoldReason = "target-changed"
	// HoldLaunchChanged: the target's launch ID changed by anything but a
	// start under the window. HoldTargetChanged is the other drop: an
	// ownership commit changed the target itself.
	HoldLaunchChanged HoldReason = "launch-changed"
	// The reasons of the dispatch gate ([Desk.GateDispatch]) that are not the
	// end of a window or a dropped target. HoldDaemonRestart: the epoch is one
	// that this process never opened. HoldTurnMoved: a foreign turn completed
	// since the admission. HoldSessionChanged: the home session is not the one
	// bound at admission, or there is none. HoldWitnessStale: the view is
	// older than the limit.
	HoldDaemonRestart  HoldReason = "daemon-restart"
	HoldTurnMoved      HoldReason = "turn-moved"
	HoldSessionChanged HoldReason = "session-changed"
	HoldWitnessStale   HoldReason = "witness-stale"
)

// VoidReason says why a decision had no effect.
type VoidReason string

// The reasons a decision is void.
const (
	// VoidUnknown: this process does not know the request. It never did
	// (a restart forgot it) or it is already decided or withdrawn.
	VoidUnknown VoidReason = "unknown"
	// VoidExpired: the request outlived its time to live.
	VoidExpired VoidReason = "expired"
	// VoidConnection: the request's connection is not the live control
	// connection of the principal.
	VoidConnection VoidReason = "connection"
	// VoidLocked: the principal is locked.
	VoidLocked VoidReason = "locked"
	// VoidTarget: a target is gone or is at another launch.
	VoidTarget VoidReason = "target"
	// VoidWindow: a renewal's window is not the current one.
	VoidWindow VoidReason = "window"
)

// The refusals of a call. Each is a state, not a crash: none of them has
// changed anything.
var (
	ErrNoConnection   = errors.New("deskcontrol: not the live control connection of the principal")
	ErrSecondControl  = errors.New("deskcontrol: the principal already has a control connection")
	ErrLocked         = errors.New("deskcontrol: the principal is locked")
	ErrWindowOpen     = errors.New("deskcontrol: a control window is open")
	ErrNoWindow       = errors.New("deskcontrol: no control window is open on this connection")
	ErrWindowChanged  = errors.New("deskcontrol: no control window is open at that epoch")
	ErrNoTarget       = errors.New("deskcontrol: no such target for this principal")
	ErrTargetNotHeld  = errors.New("deskcontrol: the window does not hold the target at that launch")
	ErrOpNotAllowed   = errors.New("deskcontrol: the window does not allow the operation")
	ErrBadRequest     = errors.New("deskcontrol: the request is malformed")
	ErrRate           = errors.New("deskcontrol: over the rate limit")
	ErrBrakeOff       = errors.New("deskcontrol: the brake is switched off for this desk")
	ErrNotLocked      = errors.New("deskcontrol: the desk is neither locked nor without its brake")
	ErrLockChanged    = errors.New("deskcontrol: the desk is under another lock than the one named")
	ErrUnknownToken   = errors.New("deskcontrol: unknown view token")
	ErrTooManyTokens  = errors.New("deskcontrol: too many view tokens outstanding")
	ErrStartRebind    = errors.New("deskcontrol: only a start under the window rebinds a target")
	ErrRandomness     = errors.New("deskcontrol: no randomness")
	ErrConnContext    = errors.New("deskcontrol: the context does not carry the connection ID")
	errViewClock      = errors.New("deskcontrol: inconsistent view token clock")
	errNilDirectory   = errors.New("deskcontrol: Config.Directory is required")
	errNilRandom      = errors.New("deskcontrol: Config.Rand is required")
	errNilClock       = errors.New("deskcontrol: Config.Now is required")
	errNilEndConn     = errors.New("deskcontrol: Config.EndConn is required")
	errNegativeLimits = errors.New("deskcontrol: a limit is negative")
)

// The refusals of a break-glass window ([Desk.BreakGlass] and the renewal of
// one). None of them has changed anything.
var (
	// ErrStartNever: a break-glass window never allows start, in any phase.
	ErrStartNever = errors.New("deskcontrol: break-glass never allows start")
	// ErrBreakGlassDuration: a break-glass window lasts a whole number of
	// minutes from 1 to 30.
	ErrBreakGlassDuration = errors.New("deskcontrol: a break-glass window lasts 1 to 30 whole minutes")
	// ErrBreakGlassLog: the record of a break-glass window could not be
	// written, so no window opened. It wraps the cause.
	ErrBreakGlassLog = errors.New("deskcontrol: the break-glass record was not written")
	// ErrBreakGlassRenew: a break-glass window is not renewed.
	ErrBreakGlassRenew = errors.New("deskcontrol: a break-glass window is not renewed")
)

// VoidError is the result of a decision that had no effect.
type VoidError struct{ Reason VoidReason }

func (e *VoidError) Error() string { return fmt.Sprintf("deskcontrol: decision void (%s)", e.Reason) }

// ErrVoid matches every [VoidError] with errors.Is.
var ErrVoid = errors.New("deskcontrol: decision void")

// Is makes errors.Is(err, ErrVoid) true for a [VoidError].
func (e *VoidError) Is(target error) bool { return target == ErrVoid }

// Directory is the daemon's view of the directory rows. It is called with the
// package's lock held, so it must not call back into the [Desk].
type Directory interface {
	// Launch returns the current launch ID of a target that the principal
	// may control, and false for a target that is not a current row of the
	// principal's directory.
	Launch(p Principal, t Target) (LaunchID, bool)
}

// Sends is what the queued sends of the control windows answer to. The
// package calls it, after it released its lock, when sends queued under a
// window epoch must become held.
type Sends interface {
	// Hold holds every send of the principal queued under epoch, for the one
	// target, or for every target when target is empty.
	Hold(p Principal, epoch uint64, target Target, reason HoldReason)
}

// EventKind names an [Event].
type EventKind string

// The events the package reports.
const (
	EventRequested     EventKind = "requested"
	EventWithdrawn     EventKind = "withdrawn"
	EventDenied        EventKind = "denied"
	EventVoid          EventKind = "void"
	EventOpened        EventKind = "opened"
	EventRenewed       EventKind = "renewed"
	EventClosed        EventKind = "closed"
	EventTargetDropped EventKind = "target-dropped"
	EventSecondConn    EventKind = "second-connection"
	EventRebound       EventKind = "rebound"
	EventLocked        EventKind = "locked"
	EventUnlocked      EventKind = "unlocked"
	EventBrakeOff      EventKind = "brake-off"
	EventBrake         EventKind = "brake"
)

// RequestAudit records the scope, limits and digests of a window request.
type RequestAudit struct {
	Targets                                  []TargetRef
	Ops                                      []Op
	NonceDigest, ShortCodeDigest, CardDigest string
	IdleLimit, AbsoluteLimit, RequestTTL     time.Duration
}

// DecisionEvidence identifies the verified control challenge, passkey assertion
// and seat credential. It contains no assertion or credential bytes.
type DecisionEvidence struct{ DecisionDigest, AssertionDigest, SeatKeyID string }

// Event is one desk transition with its bounded audit evidence.
type Event struct {
	WindowRequest *RequestAudit
	Decision      DecisionEvidence
	Actor         string
	// Seq numbers the events of a [Desk] from 1, in the order they happened.
	// It is assigned under the Desk's mutex, while the sink is called after
	// the mutex is released, so two events of two calls may reach the sink
	// out of order: a journal orders them by Seq.
	Seq       uint64
	Kind      EventKind
	Principal Principal
	Conn      ConnID
	Request   RequestID
	Epoch     uint64
	Target    Target
	Launch    LaunchID
	// Reason identifies the transition, for example why a window closed.
	Reason string
	At     time.Time
}

// Limits are the numbers of the lifecycle. A zero field takes its default.
type Limits struct {
	// IdleTimeout is how long a window stays open after the last operation
	// that had an effect on a lead. Default 30 minutes.
	IdleTimeout time.Duration
	// AbsoluteTimeout is the longest life of a window. Default 8 hours.
	AbsoluteTimeout time.Duration
	// RequestTTL is how long a request waits for a decision. The note names
	// no length; default 5 minutes.
	RequestTTL time.Duration
	// RequestsPerHour caps the window requests of a principal, renewals
	// included. Default 6.
	RequestsPerHour int
	// BrakePerHour caps the brake stops of a principal. Default 6.
	BrakePerHour int
	// BrakePerTarget is the spacing of the brake on one target. Default one
	// minute.
	BrakePerTarget time.Duration
	// MaxViewTokens caps unused, unexpired tokens on a control connection.
	// Default 16.
	MaxViewTokens int
	// StopsPerMinute caps the admitted stops of a principal in any minute.
	// Default 10.
	StopsPerMinute int
	// MaxCommandIDs is how many admitted command IDs the package remembers
	// per principal, the oldest dropped first. Default 4096.
	MaxCommandIDs int
	// StartRequestSpacing is the spacing of start requests on one target,
	// across the desk. Default 2 minutes.
	StartRequestSpacing time.Duration
	// InterruptSpacing is the spacing of admitted interrupts on one target,
	// across the desk. Default 5 seconds.
	InterruptSpacing time.Duration
	// RefusalsToClose is how many counted refusals within RefusalSpan close
	// the window. Default 5.
	RefusalsToClose int
	// RefusalSpan is the span the refusals are counted in. Default 10
	// minutes.
	RefusalSpan time.Duration
}

// The defaults of [Limits].
const (
	DefaultIdleTimeout     = 30 * time.Minute
	DefaultAbsoluteTimeout = 8 * time.Hour
	DefaultRequestTTL      = 5 * time.Minute
	DefaultRequestsPerHour = 6
	DefaultBrakePerHour    = 6
	DefaultBrakePerTarget  = time.Minute
	DefaultMaxViewTokens   = 16
	DefaultStopsPerMinute  = 10
	DefaultMaxCommandIDs   = 4096

	DefaultStartRequestSpacing = 2 * time.Minute
	DefaultInterruptSpacing    = 5 * time.Second
	DefaultRefusalsToClose     = 5
	DefaultRefusalSpan         = 10 * time.Minute
)

func (l Limits) withDefaults() (Limits, error) {
	if l.IdleTimeout < 0 || l.AbsoluteTimeout < 0 || l.RequestTTL < 0 || l.RequestsPerHour < 0 ||
		l.BrakePerHour < 0 || l.BrakePerTarget < 0 || l.MaxViewTokens < 0 || l.StopsPerMinute < 0 ||
		l.MaxCommandIDs < 0 || l.StartRequestSpacing < 0 || l.InterruptSpacing < 0 || l.RefusalsToClose < 0 ||
		l.RefusalSpan < 0 {
		return l, errNegativeLimits
	}
	if l.IdleTimeout == 0 {
		l.IdleTimeout = DefaultIdleTimeout
	}
	if l.AbsoluteTimeout == 0 {
		l.AbsoluteTimeout = DefaultAbsoluteTimeout
	}
	if l.RequestTTL == 0 {
		l.RequestTTL = DefaultRequestTTL
	}
	if l.RequestsPerHour == 0 {
		l.RequestsPerHour = DefaultRequestsPerHour
	}
	if l.BrakePerHour == 0 {
		l.BrakePerHour = DefaultBrakePerHour
	}
	if l.BrakePerTarget == 0 {
		l.BrakePerTarget = DefaultBrakePerTarget
	}
	if l.MaxViewTokens == 0 {
		l.MaxViewTokens = DefaultMaxViewTokens
	}
	if l.StopsPerMinute == 0 {
		l.StopsPerMinute = DefaultStopsPerMinute
	}
	if l.MaxCommandIDs == 0 {
		l.MaxCommandIDs = DefaultMaxCommandIDs
	}
	if l.StartRequestSpacing == 0 {
		l.StartRequestSpacing = DefaultStartRequestSpacing
	}
	if l.InterruptSpacing == 0 {
		l.InterruptSpacing = DefaultInterruptSpacing
	}
	if l.RefusalsToClose == 0 {
		l.RefusalsToClose = DefaultRefusalsToClose
	}
	if l.RefusalSpan == 0 {
		l.RefusalSpan = DefaultRefusalSpan
	}
	return l, nil
}

// Config configures a [Desk].
type Config struct {
	// Now is the clock. It must carry a monotonic reading (time.Now does), so
	// elapsed limits survive clock steps. Signed window closing times also
	// constrain the wall clock. A test passes a fake.
	Now func() time.Time
	// Rand draws request IDs, view tokens and short codes; crypto/rand's
	// reader in the daemon.
	Rand io.Reader
	// Directory answers which targets a principal may control, and at which
	// launch.
	Directory Directory
	// Sends hears of sends that must become held. Nil holds nothing.
	Sends Sends
	// Sink hears of every [Event], after the lock is released. Nil drops them.
	Sink func(Event)
	// AppendEvent syncs audit evidence. At decision commit it runs with the
	// desk mutex held, before granting control. It must not call the desk.
	AppendEvent func(Event) error
	// EndConn ends one desk connection (control or view stream) of a
	// principal, as a lock does. It is called after the lock is released, and
	// may be slow; it must not call a method of the [Desk] and wait for it.
	// A lock calls it concurrently for the view streams, then for their
	// parent after every view call returns.
	// The caller later sees the end through OnClose, which finds nothing left
	// to do. It is required: a lock must always end every connection.
	EndConn func(p Principal, id ConnID)
	// Home answers which home session the daemon holds. It is called with the
	// package's lock held. Required.
	Home Home
	// Admissions records each control admission durably. It is called with the
	// package's lock held. Required.
	Admissions AdmissionLog
	// Ops is the set of operations a window may allow in the phase that is
	// built. Empty means stop and start (phase 1).
	Ops []Op
	// LaunchSupersedes says whether a launch that [Desk.LaunchChanged] reports
	// replaces the one a window holds, which is false for a launch that is
	// the same or older, so that a notice that was read before a window
	// opened on a newer launch cannot revoke it. It is called with the
	// package's lock held and must not call the desk. Nil means any other
	// launch replaces it.
	LaunchSupersedes func(held, reported LaunchID) bool
	// Limits are the numbers; a zero field takes its default.
	Limits Limits
}

// HashConn returns the hash of a connection ID that a control card carries:
// the 64 lower-case hexadecimal digits of [clientapi.ConnID.Hash], the
// domain-separated SHA-256 that an attach ticket binds. There is one hash of a
// desk connection, so the card's desk.conn.hash and the ticket's connection
// are the same value. The ID itself never leaves the daemon.
func HashConn(id ConnID) string {
	h := id.Hash()
	return hex.EncodeToString(h[:])
}
