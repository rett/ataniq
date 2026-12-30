package leadlifecycle

import (
	"context"
	"errors"
	"fmt"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
)

// RetireTarget is one earlier launch of a role whose folders a caller asks to
// retire: the launch and the exact signed line of its record, as the registry
// holds it (with its LF).
type RetireTarget struct {
	Launch assignment.LaunchID
	Line   []byte
}

// RetireOutcome is what [Controller.RetireClosed] found for one target.
type RetireOutcome struct {
	Launch assignment.LaunchID
	// Retired says the launcher retired the launch's folders.
	Retired bool
	// Code is why the folders were not retired: a code of the launcher's
	// list, retire-not-built, retire-failed or "unavailable"; "" when Retired.
	Code string
}

// ErrRoleOpen is the error of [Controller.RetireClosed] for a role that holds
// an open dispatch entry, or whose entries cannot be read: nothing is retired.
var ErrRoleOpen = errors.New("leadlifecycle: the role holds an open entry")

// RetireClosed retires the folders of earlier launches of a role of a managed
// registry, in the order given, and returns what each answer was (N7 section
// 7: a launch that ran keeps its folders until the role's next start). A
// scratch registry is refused with ErrCrossMode before anything is read.
// Under the role's lock:
//
//  1. The role's dispatch entries are read. A read error, a role the registry
//     does not know, or any open entry is an error wrapping ErrRoleOpen, with
//     no outcome and no launcher call.
//  2. For each target, its line is decoded: a line that does not decode, whose
//     record's role is not the role or whose launch is not the target's, is
//     retire-failed and nothing is bound. Otherwise a handle is bound from
//     the line. A line that does not bind is retire-failed; a handle without
//     a retire is retire-not-built and no call; otherwise the handle's retire is asked once and its answer is
//     read as [Controller.CloseLaunch] reads it: "" after a retire, a refusal
//     by the launcher's code, retire-failed for anything else. The launcher
//     refuses a launch with a name still open, never consumed, of another boot
//     or not this instance's, by its code.
//  3. A launcher that does not answer (an ended context, or an unavailable
//     error that names no code of the launcher's) ends the loop: the outcomes
//     so far, the unanswered one "unavailable", and an error wrapping
//     leadunit.ErrUnavailable. The launcher's own refusal "unavailable" is an
//     answer about one launch: it is recorded and the loop goes on, and the
//     error after the loop wraps leadunit.ErrUnavailable, with every outcome.
//
// The caller tries again, and repeating is safe: the launcher records no
// retire. It never fences, signals, observes or starts a unit, never asks the
// launcher's consumed record, never asks the home and never writes the
// registry.
func (c *Controller) RetireClosed(ctx context.Context, role leadrole.Role, targets []RetireTarget) ([]RetireOutcome, error) {
	if !c.managed {
		return nil, fmt.Errorf("%w: a launch's retire is the managed registry's", ErrCrossMode)
	}
	unlock, err := c.lock(ctx, role)
	if err != nil {
		return nil, err
	}
	defer unlock()
	entries, err := c.reg.Dispatches(role)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: the dispatch entries cannot be read: %w", ErrRoleOpen, role, err)
	}
	if anyOpen(entries) {
		return nil, fmt.Errorf("%w: %s", ErrRoleOpen, role)
	}
	out := make([]RetireOutcome, 0, len(targets))
	refusedUnavailable := false
	for _, t := range targets {
		o := RetireOutcome{Launch: t.Launch}
		if rec, err := launchrec.Decode(t.Line); err != nil || rec.Role != role.String() || rec.LaunchID() != t.Launch {
			// A line that is not the target's launch of this role is not
			// bound: its retire would be another launch's, outside the lock.
			o.Code = retireFailed
			out = append(out, o)
			continue
		}
		h, err := c.launch.Launch(t.Line)
		if err != nil {
			o.Code = retireFailed
			out = append(out, o)
			continue
		}
		rt, ok := h.(launchRetirer)
		if !ok {
			o.Code = retireNotBuilt
			out = append(out, o)
			continue
		}
		err = rt.Retire(ctx)
		code, unanswered := retireReply(ctx, err)
		o.Retired, o.Code = err == nil, code
		out = append(out, o)
		if unanswered == nil {
			continue
		}
		var coder LauncherCoder
		if ctx.Err() != nil || !errors.As(err, &coder) {
			return out, fmt.Errorf("leadlifecycle: the launcher did not answer the retire of launch %d/%s: %w (%w)",
				t.Launch.Epoch, t.Launch.Intent, leadunit.ErrUnavailable, sealed(err))
		}
		refusedUnavailable = true
	}
	if refusedUnavailable {
		return out, fmt.Errorf("leadlifecycle: the launcher could not retire a launch's folders: %w", leadunit.ErrUnavailable)
	}
	return out, nil
}
