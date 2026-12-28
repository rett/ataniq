package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"syscall"

	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launchhandoff/definition"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// Launch is the daemon's handle on one launch: the two units of one signed
// launch record. It implements [leadunit.Manager] and [leadunit.Fencer] for those
// two names only, by asking the launcher.
type Launch struct {
	c        *Client
	line     string // the record line without its LF
	holder   string
	workload string

	// mu guards the secret: the holder's start takes it once.
	mu        sync.Mutex
	secret    brokerwire.HolderSecret
	hasSecret bool
	approval  []byte
}

var (
	_ leadunit.Manager = (*Launch)(nil)
	_ leadunit.Fencer  = (*Launch)(nil)
)

// Launch binds the client to the launch of a signed record line, as the home
// wrote it (with or without its closing LF). It decodes the line for its shape
// only and derives the two unit names from the record's tuple through
// internal/unitid; whether the record is genuine, fresh and this daemon's is
// the launcher's to check, from root's files.
func (c *Client) Launch(line []byte) (*Launch, error) {
	body := bytes.TrimSuffix(line, []byte{'\n'})
	rec, err := launchrec.Decode(append(bytes.Clone(body), '\n'))
	if err != nil {
		return nil, fmt.Errorf("client: the launch record: %w", err)
	}
	if len(body) == 0 || len(body) > brokerwire.MaxLine {
		return nil, errors.New("client: the launch record line is not of a length the launcher takes")
	}
	tuple := rec.Tuple()
	holder, err := tuple.UnitName(unitid.Holder)
	if err != nil {
		return nil, fmt.Errorf("client: the holder's unit name: %w", err)
	}
	workload, err := tuple.UnitName(unitid.Workload)
	if err != nil {
		return nil, fmt.Errorf("client: the workload's unit name: %w", err)
	}
	return &Launch{c: c, line: string(body), holder: holder, workload: workload}, nil
}

// LaunchWithSecret is [Client.Launch] for a launch whose holder this handle
// starts: it freezes the approved definition and keeps a copy of the secret for
// one holder start. The start consumes the secret.
func (c *Client) LaunchWithSecret(line []byte, secret brokerwire.HolderSecret, approval []byte) (*Launch, error) {
	defer clear(secret[:])
	if secret.IsZero() {
		return nil, ErrZeroHolderSecret
	}
	l, err := c.Launch(line)
	if err != nil {
		return nil, err
	}
	if _, err := definition.Parse(approval); err != nil {
		return nil, err
	}
	l.secret, l.hasSecret, l.approval = secret, true, bytes.Clone(approval)
	return l, nil
}

// takeSecret takes the handle's copy of the secret under its lock, so that it
// is sent at most once, and zeroes the copy the handle held.
func (l *Launch) takeSecret() (brokerwire.HolderSecret, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.secret, l.hasSecret
	clear(l.secret[:])
	l.hasSecret = false
	return s, ok
}

// Format prints the handle's two unit names and never its secret: fmt does
// not reach the unexported field's own Format.
func (l *Launch) Format(f fmt.State, _ rune) {
	if l == nil {
		io.WriteString(f, "launch <nil>")
		return
	}
	fmt.Fprintf(f, "launch %s %s", l.holder, l.workload)
}

// Holder and Workload return the two unit names of the launch.
func (l *Launch) Holder() string   { return l.holder }
func (l *Launch) Workload() string { return l.workload }

// ours refuses, with no connection, a name that is not one of the launch's two.
func (l *Launch) ours(unit string) error {
	if unit != l.holder && unit != l.workload {
		return fmt.Errorf("%w: %q is not a unit of this launch", leadunit.ErrUnbound, unit)
	}
	return nil
}

// stateOf turns the body of an answer into a State. The members a managed unit
// never uses (Description, Epoch, Intent, Ours) stay zero.
func stateOf(b *brokerwire.StateBody) leadunit.State {
	return leadunit.State{
		Unit: b.Unit, Loaded: b.Loaded, Active: leadunit.ParseActiveState(b.Active), InvocationID: b.InvocationID,
		ControlGroup: b.ControlGroup, ControlGroupID: b.ControlGroupID, MainPID: b.MainPID, BootID: b.BootID,
		Parent: b.Parent, Names: append([]string(nil), b.Names...), Transient: b.Transient,
		FragmentPath: b.FragmentPath, SourcePath: b.SourcePath, DropInPaths: append([]string(nil), b.DropInPaths...),
		Slice: b.Slice, User: b.User,
	}
}

// stateAnswer takes the State out of an answer that must hold one.
func (l *Launch) stateAnswer(ok *brokerwire.OK, unit string) (leadunit.State, error) {
	if ok.State == nil || ok.State.Unit != unit {
		return leadunit.State{}, fmt.Errorf("%w: the answer holds no state of %s", leadunit.ErrUnavailable, unit)
	}
	return stateOf(ok.State), nil
}

// Start asks the launcher to start the unit named by spec.Unit: start-holder for
// the launch's holder, start-workload for its workload. It sends the unit's name
// and nothing else of the spec, because the launcher builds the unit from root's
// policy: the executable, the account, the slice, the limits and the environment
// are not the daemon's to say. A name that is not one of the two is refused
// locally ([leadunit.ErrUnbound]).
//
// The holder's start also carries the launch's secret, taken from the handle
// under its lock and zeroed when the call returns, whatever the outcome: it is
// sent at most once. A holder start on a handle that has no secret, or whose
// secret was used, is refused locally with [ErrNoHolderSecret].
func (l *Launch) Start(ctx context.Context, spec leadunit.Spec) (leadunit.State, error) {
	if err := l.ours(spec.Unit); err != nil {
		return leadunit.State{}, err
	}
	var req brokerwire.Request
	kind := brokerwire.KindStartHolder
	if spec.Unit == l.workload {
		kind = brokerwire.KindStartWorkload
		req = &brokerwire.StartRequest{Seq: l.c.nextSeq(), Line: l.line}
	} else {
		secret, has := l.takeSecret()
		defer clear(secret[:])
		if !has {
			return leadunit.State{}, ErrNoHolderSecret
		}
		hr := &brokerwire.StartHolderRequest{Seq: l.c.nextSeq(), Line: l.line, HolderSecret: secret, Definition: l.approval}
		hr.BootLimitNS = frame.Counter(l.c.cfg.BootLimitNS)
		defer clear(hr.HolderSecret[:])
		req = hr
	}
	ok, err := l.c.exchange(ctx, kind, req, true)
	if err != nil {
		return leadunit.State{}, err
	}
	// The request was sent: an answer that holds no state of the unit does not
	// say nothing started, so it is a lost reply, not an unavailable launcher.
	if ok.State == nil || ok.State.Unit != spec.Unit {
		return leadunit.State{}, fmt.Errorf("%w: the start answer holds no state of %s", leadunit.ErrReplyLost, spec.Unit)
	}
	return stateOf(ok.State), nil
}

// Inspect returns the state of one of the launch's units.
func (l *Launch) Inspect(ctx context.Context, unit string) (leadunit.State, error) {
	if err := l.ours(unit); err != nil {
		return leadunit.State{}, err
	}
	ok, err := l.c.exchange(ctx, brokerwire.KindInspect, &brokerwire.NameRequest{Seq: l.c.nextSeq(), Line: l.line, Name: unit}, false)
	if err != nil {
		return leadunit.State{}, err
	}
	return l.stateAnswer(ok, unit)
}

// Observe asks the launcher to record the first sight of the unit: its invocation
// and control group, written once (N2 5.4).
func (l *Launch) Observe(ctx context.Context, unit string) (leadunit.State, error) {
	if err := l.ours(unit); err != nil {
		return leadunit.State{}, err
	}
	ok, err := l.c.exchange(ctx, brokerwire.KindObserve, &brokerwire.NameRequest{Seq: l.c.nextSeq(), Line: l.line, Name: unit}, false)
	if err != nil {
		return leadunit.State{}, err
	}
	return l.stateAnswer(ok, unit)
}

// Fence removes the go-file of the unit and inspects it ([leadunit.Fencer]). A
// name the launcher has already closed is answered as not loaded: it can never
// run.
func (l *Launch) Fence(ctx context.Context, unit string) (leadunit.State, error) {
	if err := l.ours(unit); err != nil {
		return leadunit.State{}, err
	}
	ok, err := l.c.exchange(ctx, brokerwire.KindFence, &brokerwire.NameRequest{Seq: l.c.nextSeq(), Line: l.line, Name: unit}, false)
	if err != nil {
		return leadunit.State{}, err
	}
	if ok.Consumed != nil && ok.Consumed.Closed != "" {
		return leadunit.State{Unit: unit, Active: leadunit.ActiveUnknown}, nil
	}
	return l.stateAnswer(ok, unit)
}

// Signal sends SIGTERM or SIGKILL to the invocation st names, which the launcher
// compares with its own record of the first observation. A State of another
// unit and any other signal are refused locally; so is one that records no
// invocation ([leadunit.ErrInvocationChanged]) or no control group identity
// ([leadunit.ErrNoControlGroupID]). A SIGTERM that reached some processes
// only is the refusal partial-signal, which wraps [leadunit.ErrPartialSignal]:
// the signal is out.
func (l *Launch) Signal(ctx context.Context, st leadunit.State, sig syscall.Signal) error {
	if err := l.ours(st.Unit); err != nil {
		return err
	}
	var name string
	switch sig {
	case syscall.SIGTERM:
		name = brokerwire.SIGTERM
	case syscall.SIGKILL:
		name = brokerwire.SIGKILL
	default:
		return fmt.Errorf("%w: %v", ErrUnsupportedSignal, sig)
	}
	if st.InvocationID == "" {
		return fmt.Errorf("%w: the state names no invocation", leadunit.ErrInvocationChanged)
	}
	if st.ControlGroupID == "" || st.ControlGroup == "" {
		return leadunit.ErrNoControlGroupID
	}
	_, err := l.c.exchange(ctx, brokerwire.KindSignal, &brokerwire.SignalRequest{
		Seq: l.c.nextSeq(), Line: l.line, Name: st.Unit, Signal: name,
		InvocationID: st.InvocationID, ControlGroup: st.ControlGroup, ControlGroupID: st.ControlGroupID,
	}, false)
	return err
}

// Empty asks for the emptiness proof of the recorded invocation. A State that
// names no invocation is not asked ([ErrNoInvocation]): a name that was never
// observed is fenced instead.
func (l *Launch) Empty(ctx context.Context, st leadunit.State) (bool, error) {
	if err := l.ours(st.Unit); err != nil {
		return false, err
	}
	if st.InvocationID == "" {
		return false, fmt.Errorf("%w: fence the name instead", ErrNoInvocation)
	}
	if st.ControlGroupID == "" || st.ControlGroup == "" {
		return false, leadunit.ErrNoControlGroupID
	}
	ok, err := l.c.exchange(ctx, brokerwire.KindEmpty, &brokerwire.EmptyRequest{
		Seq: l.c.nextSeq(), Line: l.line, Name: st.Unit,
		InvocationID: st.InvocationID, ControlGroup: st.ControlGroup, ControlGroupID: st.ControlGroupID,
	}, false)
	if err != nil {
		return false, err
	}
	if ok.Empty == nil {
		return false, fmt.Errorf("%w: the answer holds no emptiness", leadunit.ErrUnavailable)
	}
	return *ok.Empty, nil
}

// Retire asks the launcher to remove the runtime folders of the launch, which it
// does once both names are closed.
func (l *Launch) Retire(ctx context.Context) error {
	_, err := l.c.exchange(ctx, brokerwire.KindRetire, &brokerwire.StartRequest{Seq: l.c.nextSeq(), Line: l.line}, false)
	return err
}
