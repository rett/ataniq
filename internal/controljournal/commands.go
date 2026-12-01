package controljournal

import (
	"errors"
	"fmt"
)

// Errors of the command entry points. Use errors.Is.
var (
	// ErrDuplicate is the refusal of a second `admitted` for a known command
	// ID of the same principal. The error is a *[DuplicateError] and carries the earlier command, so
	// that control admission can return its receipt. Nothing was written.
	ErrDuplicate = errors.New("controljournal: command ID already admitted")
	// ErrUnknownCommand means an outcome names a command ID that no `admitted`
	// record of that principal holds.
	ErrUnknownCommand = errors.New("controljournal: unknown command ID")
	// ErrBadTransition means the outcome may not follow the command's state:
	// a second terminal outcome, uncertain after uncertain, or any outcome
	// after done or not-done. Nothing was written.
	ErrBadTransition = errors.New("controljournal: outcome not allowed in the command's state")
)

// State is where a command stands.
type State string

// The states of a command.
const (
	// StatePending: admitted in this run, no outcome yet.
	StatePending State = "pending"
	// StateUncertain: an explicit outcome uncertain, or admitted in an earlier
	// run with no outcome, which the restart left in doubt.
	StateUncertain State = "uncertain"
	StateDone      State = "done"
	StateNotDone   State = "not-done"
)

// ReasonRestart is the reason of a command that a restart made uncertain.
const ReasonRestart = reasonRestart

// transitions is the whole table: the outcomes each state takes.
var transitions = map[State][]Result{
	StatePending:   {ResultDone, ResultNotDone, ResultUncertain},
	StateUncertain: {ResultDone, ResultNotDone},
}

func (s State) takes(r Result) bool {
	for _, t := range transitions[s] {
		if t == r {
			return true
		}
	}
	return false
}

// Admitted is the `admitted` record of one control admission: what was
// admitted, for whom, under which window and bound to which turn and session.
// Every member except ExpectedTurn and BoundSession is required; LaunchID may
// be empty only for a start of a target never launched.
type Admitted struct {
	CommandID string
	// AdmissionID is the ID that the console's receipt carries, 32 lower-case
	// hexadecimal digits, so that a receipt recovered after a restart is the
	// same receipt.
	AdmissionID string
	// DeskSeq is the desk's event counter at the admission, so that the record
	// is ordered among the desk events.
	DeskSeq       uint64
	Issuer        string
	ClientID      string
	ConnHash      string
	WindowEpoch   uint64
	Target        string
	LaunchID      string
	Op            Op
	PayloadDigest string
	// ExpectedTurn is the turn token of a send ([TurnToken]); empty otherwise.
	ExpectedTurn string
	// BoundSession is the home session at admission; empty when there was none.
	BoundSession string
}

// Principal is the desk principal that a command belongs to. A command is
// known by the principal and the command ID together: two principals may use
// the same command ID, and each holds its own command.
type Principal struct {
	Issuer   string
	ClientID string
}

// Principal returns the principal of the command: its Issuer and ClientID.
func (a Admitted) Principal() Principal { return Principal{Issuer: a.Issuer, ClientID: a.ClientID} }

// Outcome is the `outcome` record of a command. Issuer and ClientID are the
// principal of the `admitted` record it settles, and are required: the command
// ID alone does not name a command.
type Outcome struct {
	Issuer    string
	ClientID  string
	CommandID string
	Result    Result
	// Reason is a word of [a-z0-9-], optional.
	Reason string
	// LaunchID is the launch that a start made, from the home's record;
	// optional.
	LaunchID string
}

// Command is a command as the journal knows it: the `admitted` record and
// where the command stands now.
type Command struct {
	Admitted
	// N is the line of the `admitted` record, and Run the run that wrote it.
	N   uint64
	Run string
	// State is the state in the current run: a command admitted in an earlier
	// run with no outcome is uncertain.
	State State
	// Reason is the reason of the latest outcome, or [ReasonRestart] for a
	// command that a restart made uncertain.
	Reason string
	// OutcomeLaunchID is the launch of the latest outcome, when it named one.
	OutcomeLaunchID string
}

// DuplicateError is the refusal of a second `admitted` for a command ID of the
// same principal. Command is the earlier one.
type DuplicateError struct{ Command Command }

func (e *DuplicateError) Error() string {
	return fmt.Sprintf("controljournal: command ID already admitted (%s)", e.Command.State)
}

// Is makes errors.Is(err, ErrDuplicate) true.
func (e *DuplicateError) Is(target error) bool { return target == ErrDuplicate }

func (a Admitted) record() Record {
	return Record{
		Kind: KindAdmitted, CommandID: a.CommandID, AdmissionID: a.AdmissionID, DeskSeq: a.DeskSeq,
		Issuer: a.Issuer, ClientID: a.ClientID, ConnHash: a.ConnHash, WindowEpoch: a.WindowEpoch,
		Target: a.Target, LaunchID: a.LaunchID, Op: a.Op, PayloadDigest: a.PayloadDigest,
		ExpectedTurn: a.ExpectedTurn, BoundSession: a.BoundSession,
	}
}

func admittedOf(r Record) Admitted {
	return Admitted{
		CommandID: r.CommandID, AdmissionID: r.AdmissionID, DeskSeq: r.DeskSeq,
		Issuer: r.Issuer, ClientID: r.ClientID, ConnHash: r.ConnHash, WindowEpoch: r.WindowEpoch,
		Target: r.Target, LaunchID: r.LaunchID, Op: r.Op, PayloadDigest: r.PayloadDigest,
		ExpectedTurn: r.ExpectedTurn, BoundSession: r.BoundSession,
	}
}

func (o Outcome) record() Record {
	return Record{
		Kind: KindOutcome, Issuer: o.Issuer, ClientID: o.ClientID, CommandID: o.CommandID,
		Result: o.Result, Reason: o.Reason, LaunchID: o.LaunchID,
	}
}

func (o Outcome) key() cmdKey { return cmdKey{Principal{o.Issuer, o.ClientID}, o.CommandID} }

// cmdKey is what names a command: the principal and the command ID. Every
// lookup, admission check and outcome goes through it.
type cmdKey struct {
	p  Principal
	id string
}

func (a Admitted) key() cmdKey { return cmdKey{a.Principal(), a.CommandID} }

// cmdTable is the commands of a journal, in admission order, and the run
// that is current. It does no I/O.
type cmdTable struct {
	byID  map[cmdKey]*Command
	order []cmdKey
	run   string
}

func newCmdTable() *cmdTable { return &cmdTable{byID: map[cmdKey]*Command{}} }

// view returns c as it stands in the current run.
func (t *cmdTable) view(c *Command) Command {
	v := *c
	if v.State == StatePending && v.Run != t.run {
		v.State, v.Reason = StateUncertain, ReasonRestart
	}
	return v
}

func (t *cmdTable) lookup(k cmdKey) (Command, bool) {
	c, ok := t.byID[k]
	if !ok {
		return Command{}, false
	}
	return t.view(c), true
}

// checkAdmit refuses a known command, by principal and ID, with the earlier
// command.
func (t *cmdTable) checkAdmit(k cmdKey) error {
	if c, ok := t.lookup(k); ok {
		return &DuplicateError{Command: c}
	}
	return nil
}

func (t *cmdTable) admit(a Admitted, n uint64) {
	k := a.key()
	t.byID[k] = &Command{Admitted: a, N: n, Run: t.run, State: StatePending}
	t.order = append(t.order, k)
}

// checkOutcome refuses an outcome for an unknown command or one that the
// command's state does not take.
func (t *cmdTable) checkOutcome(o Outcome) error {
	if !knownResult(o.Result) {
		return invalid("outcome: %q is not a result word", string(o.Result))
	}
	c, ok := t.lookup(o.key())
	if !ok {
		return ErrUnknownCommand
	}
	if !c.State.takes(o.Result) {
		return fmt.Errorf("%w: %s after %s", ErrBadTransition, o.Result, c.State)
	}
	return nil
}

// settle applies an outcome that checkOutcome took.
func (t *cmdTable) settle(o Outcome) {
	c := t.byID[o.key()]
	c.State, c.Reason, c.OutcomeLaunchID = State(o.Result), o.Reason, o.LaunchID
}

func (t *cmdTable) uncertain() []Command {
	var out []Command
	for _, k := range t.order {
		if v := t.view(t.byID[k]); v.State == StateUncertain {
			out = append(out, v)
		}
	}
	return out
}
