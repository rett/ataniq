//go:build linux && ataniq_canary

package leaddaemon

import (
	"context"
	"encoding/json"
	"sync"

	"ataniq/internal/clientapi"
	"ataniq/internal/leadcanary"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
)

// leadInstance is one role's share of the daemon: the config derived for it,
// the lifecycle's preflight and holder command for it, its evidence file and
// the epochs that file shows as spent. The operations and the state they change
// (the admission, the in-flight flag, the spent epochs and the lock around
// them) are in the role's [canaryExt], which the router builds once the daemon
// listens; every lock is the role's own.
type leadInstance struct {
	cfg       leadcanary.Config
	preflight leadlifecycle.Preflight
	// holder is the lifecycle's holder command for the role. The canary's is
	// set when the daemon is set up and never changes. A lead of scratch mode
	// has none until its record was read or its define finished, and that
	// command is replaced when it is defined, always under the role's operation
	// lock ([leadMode]); the accessors below make the read of the lifecycle
	// safe whatever the lock is.
	holder leadlifecycle.HolderCommand
	hmu    sync.RWMutex
	ev     *leadcanary.Evidence
	// spent is the epochs whose message the evidence shows as sent, read when
	// the evidence is opened.
	spent map[uint64]bool
	// effects is the largest counter of an effect id the evidence holds, read
	// when the evidence is opened; the extension's command ids continue from
	// it.
	effects uint64
	ext     *canaryExt
}

// holderCommand returns the role's holder command, nil when it has none.
func (in *leadInstance) holderCommand() leadlifecycle.HolderCommand {
	in.hmu.RLock()
	defer in.hmu.RUnlock()
	return in.holder
}

// setHolderCommand replaces the role's holder command.
func (in *leadInstance) setHolderCommand(h leadlifecycle.HolderCommand) {
	in.hmu.Lock()
	in.holder = h
	in.hmu.Unlock()
}

// The instance answers the lifecycle's seams for its role: the router's
// generic half, in router_linux.go, asks it through [roleSeams].
var _ roleSeams = (*leadInstance)(nil)

func (in *leadInstance) routedRole() leadrole.Role { return in.cfg.Role }

func (in *leadInstance) routedPreflight() leadlifecycle.Preflight { return in.preflight }

func (in *leadInstance) routedHolder() leadlifecycle.HolderCommand { return in.holderCommand() }

// routedLimits is the three limits of the role's config.
func (in *leadInstance) routedLimits() leadunit.Limits {
	l := in.cfg.Limits
	return leadunit.Limits{MemoryMax: l.MemoryMaxBytes, SwapMax: l.SwapMaxBytes, TasksMax: l.TasksMax}
}

// leadRouter is the set of roles a daemon runs, fixed when the daemon starts:
// the generic router of router_linux.go over the canary's instances. Canary
// mode is the router with one role. A role that is not in the set is refused
// with [leadcanary.ErrPreflightRefused] by the preflight.
type leadRouter = roleRouter[*leadInstance]

var (
	_ leadlifecycle.Preflight     = (*leadRouter)(nil)
	_ leadlifecycle.HolderCommand = (*leadRouter)(nil)
)

// newLeadRouter returns an empty router whose refusal of an unknown role says
// notLead.
func newLeadRouter(notLead string) *leadRouter {
	return newRoleRouter[*leadInstance](notLead, leadcanary.ErrPreflightRefused)
}

// routerExt is the clientapi extension the router registers: the five
// operations, each carried out by the extension of the role the params name.
type routerExt struct {
	router *leadRouter
}

var _ clientapi.Extension = (*routerExt)(nil)

// Operations lists the five operations.
func (x *routerExt) Operations() []string { return CanaryOperations() }

// Mutating is true: define, start, ticket, inject and stop change things.
func (x *routerExt) Mutating() bool { return true }

// Handle decodes the strict params of op and carries it out on the extension of
// the role they name; a role of no instance is refused with the router's text,
// after the params were found well formed and before anything else.
func (x *routerExt) Handle(ctx context.Context, op string, params json.RawMessage) (any, *clientapi.ErrorBody) {
	role, call, f := decodeOp(op, params)
	if f != nil {
		return nil, f
	}
	in, ok := x.router.lookup(role)
	if !ok || in.ext == nil {
		return nil, refused(x.router.notLead)
	}
	return call(ctx, in.ext)
}
