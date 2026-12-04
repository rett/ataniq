//go:build linux

package sandboxstart

import (
	"context"
	"errors"
	"fmt"

	"ataniq/internal/leadsandbox/assert"
)

// ErrNotReleased is wrapped by every refusal of the release ask: the agent is
// not to be executed.
var ErrNotReleased = errors.New("sandboxstart: not released")

// ErrNoReleaseChannel is the refusal of a start that was given a release seam
// although its sequence has no release channel: the plan gives the probe no
// release descriptor, so the probe would start the agent right after its
// report, before any release. The start is refused before any step.
var ErrNoReleaseChannel = errors.New("sandboxstart: the sequence has no release channel for a release seam")

// SkipNoRelease is the reason the step release is recorded as skipped: the
// scratch sequence has no release channel.
const SkipNoRelease = "the scratch sequence has no release channel: the plan gives the probe no release descriptor, " +
	"so the probe starts the agent right after its report (scratch only), and no release seam is asked"

// Releaser is the release seam: the one decision that the agent may be
// executed. It is asked at most once per attempt, after the report was read,
// the outside checks were made and the judgement passed, and before anything
// is written to a release channel. A nil return means release; any error
// refuses. It may block (a signed go comes from the daemon) and must return
// when ctx is done. It is called from the sequence's goroutine with nothing of
// the sequence held. It writes nothing itself: the sequence writes the one
// frame on its own channel, so that no seam can write a second one.
//
// The build fills it: nothing in the untagged build, the dev-local release in
// the dev build, the signed go after the signed-go rows land.
type Releaser interface {
	Release(ctx context.Context, req ReleaseRequest) error
}

// ReleaseRequest is what the sequence knows when it asks the seam. The managed
// half of the sequence may add members of the launch (the role's epoch, the
// intent) in this package. The request carries no secret, no path and no text a
// peer chose beyond the report's own results.
type ReleaseRequest struct {
	// ProfileDigest is the plan's digest (plan.Plan.Digest).
	ProfileDigest string
	// SpecDigest is the digest of the spec the probe was given.
	SpecDigest string
	// ReportSHA256 is the SHA-256, 64 lower-case hex digits, of the exact
	// report line.
	ReportSHA256 string
	// Waiver is the text of the waiver the judgement applied, "" when none.
	Waiver string
	// Results is the judged report.
	Results []assert.Result
}

// check is the request's own check: its digests are 64 lower-case hex digits
// and it holds results. The judgement is not made again here; it is the
// sequence's step.
func (r ReleaseRequest) check() error {
	if err := checkDigest("the profile digest", r.ProfileDigest); err != nil {
		return err
	}
	if err := checkDigest("the spec digest", r.SpecDigest); err != nil {
		return err
	}
	if err := checkDigest("the report digest", r.ReportSHA256); err != nil {
		return err
	}
	if len(r.Results) == 0 {
		return errors.New("the request holds no results")
	}
	return nil
}

// releaseAsk asks the seam once. A second ask on the same value refuses and
// asks nothing, whatever the first one returned, so that a refused attempt
// cannot be asked again. It is used by one goroutine: the sequence's.
type releaseAsk struct {
	r     Releaser
	asked bool
}

// ask is the decision. Every refusal wraps ErrNotReleased; nil means released.
func (q *releaseAsk) ask(ctx context.Context, req ReleaseRequest) error {
	if q.asked {
		return fmt.Errorf("%w: the release was already asked once", ErrNotReleased)
	}
	q.asked = true
	if q.r == nil {
		return fmt.Errorf("%w: the build gives no release", ErrNotReleased)
	}
	if err := req.check(); err != nil {
		return fmt.Errorf("%w: bad request: %v", ErrNotReleased, err)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: before asking: %w", ErrNotReleased, err)
	}
	req.Results = append([]assert.Result(nil), req.Results...)
	if err := q.r.Release(ctx, req); err != nil {
		return fmt.Errorf("%w: the seam refused: %w", ErrNotReleased, err)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: a go that came after the cancellation releases nothing: %w", ErrNotReleased, err)
	}
	return nil
}
