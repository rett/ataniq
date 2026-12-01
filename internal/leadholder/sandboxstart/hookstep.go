//go:build linux && ataniq_canary

package sandboxstart

import (
	"context"
	"errors"
	"fmt"
	"path"

	"ataniq/internal/leadsandbox/profile"
)

// SkipNoHookPorts is the reason the step hook-port is recorded as skipped when
// the holder gave no HookPorts.
const SkipNoHookPorts = "the holder gave no hook port: nothing is opened or checked"

// HookPorts is the holder's seam for the hook port of one attempt. It is passed
// in Options so that System does not grow a method, and so that this package
// binds and dials nothing: the real port is the holder's.
type HookPorts interface {
	// Open opens the hook port of the attempt the request names. A port it
	// returns has a folder and can be invalidated; an error returns no port.
	Open(ctx context.Context, req HookPortRequest) (HookPort, error)
}

// HookPort is one attempt's hook port.
type HookPort interface {
	// Folder is the host folder the port's socket lies in: absolute, clean,
	// made by the launcher and not by this sequence, and outside every folder
	// the lead can write and outside the sequence's own folders.
	Folder() string
	// Invalidate ends this attempt's binding: no later peer, claim or exchange
	// is accepted. It is safe to call twice and bounded in time.
	Invalidate() error
}

// HookPortRequest carries only values Run has already derived. It adds nothing
// to Inputs.
type HookPortRequest struct {
	Project     string
	LayoutRole  string
	RuntimeRoot string
	StateRoot   string
	// LeadIdentity is the qualified lead identity of the attempt
	// (profile.QualifiedLeadIdentity).
	LeadIdentity string
	UID, GID     uint32
}

// hookSkip says why the step hook-port is skipped, or "" when it runs.
func (a *attempt) hookSkip() string {
	if a.opts.HookPorts == nil {
		return SkipNoHookPorts
	}
	return ""
}

// hookPort is the step hook-port. It opens the port once, keeps it on the
// attempt before it checks anything, and refuses a port whose folder is not a
// clean absolute path, or is, lies in or contains a folder the lead can write
// or a folder of this sequence. A refusal here is ended by abort, which
// invalidates the port.
func (a *attempt) hookPort() error {
	p, err := a.opts.HookPorts.Open(a.ctx, HookPortRequest{
		Project: a.in.Project, LayoutRole: a.in.LayoutRole,
		RuntimeRoot: a.in.RuntimeRoot, StateRoot: a.in.StateRoot,
		LeadIdentity: a.pin.LeadIdentity, UID: a.uid, GID: a.gid,
	})
	if err != nil {
		return fmt.Errorf("open the hook port: %w", err)
	}
	if p == nil {
		return errors.New("the hook ports gave no port and no error")
	}
	a.hook = p
	return a.checkHookFolder(p.Folder())
}

func (a *attempt) checkHookFolder(f string) error {
	switch {
	case !path.IsAbs(f):
		return fmt.Errorf("the hook port's folder %q is not an absolute path", clipText(f))
	case path.Clean(f) != f:
		return fmt.Errorf("the hook port's folder %q is not a clean path", clipText(f))
	case f == "/":
		return errors.New("the hook port's folder is /")
	}
	binds, err := a.pin.Binds()
	if err != nil {
		return fmt.Errorf("the bind table, to check the hook port's folder: %w", err)
	}
	for _, b := range binds {
		if b.Kind == profile.KindRwBind && b.Source != "" && related(f, b.Source) {
			return fmt.Errorf("the hook port's folder %s is, lies in or contains %s, a folder the lead can write (bound at %s)", clipText(f), b.Source, b.Inside)
		}
	}
	for _, own := range []string{a.reportDir, a.boundDir} {
		if related(f, own) {
			return fmt.Errorf("the hook port's folder %s is, lies in or contains %s, a folder of the start sequence", clipText(f), own)
		}
	}
	return nil
}

// invalidateHook ends the attempt's hook port, if one was opened and not ended
// yet: once only, whatever the number of calls.
func (a *attempt) invalidateHook() error {
	if a.hook == nil || a.hookEnded {
		return nil
	}
	a.hookEnded = true
	return a.hook.Invalidate()
}
