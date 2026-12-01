package leadlifecycle

import (
	"context"
	"encoding/json"
	"fmt"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/dispatch"
	"ataniq/internal/dispatch/admission"
	"ataniq/internal/homeclient"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
)

// Home is what the bound start needs of the home client: the bind of a launch,
// the check just before the launcher, and the live source of the admission
// boundary. [*homeclient.Client] is one; a scratch daemon never builds one, and
// [New] refuses a Home for a scratch registry. The stops never use it.
type Home interface {
	// Bind asks the home for the signed record of a launch and returns it
	// verified, kept pending in the client until the registry holds its
	// sequence. It writes nothing, except for a record that came back past
	// its start window: then it writes the launch-begin and the outcome
	// expired-unsent itself and returns homeclient.ErrExpiredUnsent.
	Bind(ctx context.Context, req homeclient.BindRequest) (launchrec.Verified, error)
	// StillValid says whether the record may still start: its window is
	// open and the home's session is the one it names.
	StillValid(v launchrec.Verified) error
	// LiveSource is the admission's live source over the latest snapshot.
	LiveSource() admission.LiveSource
}

var _ Home = (*homeclient.Client)(nil)

// BoundStart is one managed start: what the caller names. Everything the home
// is asked for besides the request ID and the decision comes from the
// registry.
type BoundStart struct {
	Role leadrole.Role
	// RequestID is 32 lower-case hex digits: the request_id of the bind
	// (N1 1.2), derived by the caller.
	RequestID string
	// Decision is the seat-start object; null or empty for a coordinator.
	Decision json.RawMessage
	// Holder is the row's holder: this daemon's managed binding, its
	// conversation included, which the admission compares whole.
	Holder assignment.Binding
	// BeforeBind is recheck (a), run after the pre-checks and before the
	// bind; nil is none.
	BeforeBind func(context.Context) error
	// AfterBind is recheck (b), run after the bind and before anything else;
	// nil is none.
	AfterBind func(context.Context) error
}

// StartBound will start a role of a managed registry from the home's signed
// launch record. A scratch registry is refused with ErrCrossMode and a
// controller without a [Home] with ErrManagedNotBuilt, before anything is
// read; the start itself is not built yet, and is refused with
// ErrManagedNotBuilt too.
func (c *Controller) StartBound(ctx context.Context, req BoundStart) (leadregistry.Entry, error) {
	switch {
	case !c.managed:
		return leadregistry.Entry{}, fmt.Errorf("%w: the bound start is the managed registry's", ErrCrossMode)
	case c.home == nil:
		return leadregistry.Entry{}, c.notBuilt("bound start without a home")
	}
	return leadregistry.Entry{}, c.notBuilt("bound start")
}

// launchBoundary is the inner boundary of a managed launch, which runs only
// after the admission boundary admitted the start. It starts nothing yet.
type launchBoundary struct{ c *Controller }

var _ dispatch.Boundary = launchBoundary{}

// Start implements dispatch.Boundary.
func (b launchBoundary) Start(ctx context.Context, in dispatch.Intent) (dispatch.StartStatus, string, error) {
	return dispatch.StartDenied, "the launch of a bound start is not built", nil
}
