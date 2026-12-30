package launchcommit

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"sync/atomic"
	"syscall"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/delivery"
	"ataniq/internal/leadsandbox/deliverywire"
	"ataniq/internal/leadsandbox/evidencelink"
	"ataniq/internal/managedprovision"
)

// DeliveryExchange holds one private measurement attempt. Copies share
// consumption and cancellation. Success grants no launch or release authority.
type DeliveryExchange struct{ state *exchangeState }

type exchangeState struct {
	// Immutable even while the single consumer erases the transport buffers.
	expected deliverywire.Context
	want     wire.LaunchRequirements

	link               *evidencelink.Holder
	gate               syscall.Conn    // borrowed only for a strict handoff
	bound              context.Context // strict attempt lifetime, starting at Bind
	cancel             context.CancelFunc
	used, closed       atomic.Bool
	holder             deliverywire.Holder
	bootstrap, request []byte
}

func (DeliveryExchange) String() string     { return "launchcommit.DeliveryExchange{redacted}" }
func (x DeliveryExchange) GoString() string { return x.String() }

// NewDeliveryExchange runs only in the holder. Supply the independent facts
// and secret required by VerifyCandidate, keeping inputs stable until return.
// The caller owns launch freshness. No caller buffers are retained.
//
// Defer Close immediately, including on child start failure. Borrow the peer
// solely for the trusted pre-exec probe's ExtraFiles. Do not duplicate it or
// start another process with it. Have the probe write its original report
// on the independent report descriptor before deliverywire.ServeDelivery.
// Bound that read, retain the exact line including LF and call Exchange
// with it promptly.
// Supervise and reap the child separately, enforcing a process deadline even
// if filesystem measurement blocks. Any child or report error is terminal.
func NewDeliveryExchange(c Candidate, f Facts, secret []byte) (*DeliveryExchange, *os.File, error) {
	s, err := prepareExchange(c, f, secret)
	if err != nil {
		return nil, nil, err
	}
	link, peer, err := evidencelink.New()
	if err != nil {
		s.discard()
		return nil, nil, err
	}
	s.link = link
	return &DeliveryExchange{state: s}, peer, nil
}

func prepareExchange(c Candidate, f Facts, secret []byte) (*exchangeState, error) {
	pins, err := VerifyCandidate(c, f, secret)
	if err != nil {
		return nil, err
	}
	binding, err := json.Marshal(f.Binding)
	if err != nil {
		return nil, ErrInvalid
	}
	id, binds, manifest := pins.DeliveryInputs()
	digest, err := deliverywire.PinsDigest(id, binds, manifest)
	if err != nil {
		return nil, err
	}
	expected := deliverywire.Context{
		BindingSHA256:        managedprovision.Digest(binding),
		WrapperSHA256:        f.ApprovedSHA256,
		ManifestSHA256:       managedprovision.Digest(c.Manifest),
		SandboxProfileSHA256: f.SandboxProfileDigest,
		SpecSHA256:           id.SpecDigest,
		HelperSHA256:         f.HelperSHA256,
		PinsSHA256:           digest,
	}
	holder, request, key, err := deliverywire.NewRequest(expected, id, binds, manifest)
	if err != nil {
		return nil, err
	}
	bootstrap, err := deliverywire.MarshalBootstrap(expected, key)
	if err != nil {
		_, _ = holder.Verify(nil, nil)
		return nil, err
	}
	return &exchangeState{
		expected: expected, want: pins.want,
		holder: holder, request: request, bootstrap: bootstrap,
	}, nil
}

// discard runs only for the owner of the single attempt. A failed or
// abandoned transport must also spend the holder's private verification key.
func (s *exchangeState) discard() {
	if s.cancel != nil {
		s.cancel()
	}
	clear(s.bootstrap)
	clear(s.request)
	_, _ = s.holder.Verify(nil, nil)
}

// Close abandons an unused or in-flight exchange. It is safe to repeat.
func (x *DeliveryExchange) Close() {
	if x == nil || x.state == nil {
		return
	}
	s := x.state
	s.closed.Store(true)
	// A strict recheck may be waiting only on its context. Wake it even
	// when Exchange owns the buffers and will discard them on return.
	if s.cancel != nil {
		s.cancel()
	}
	s.link.Close()
	if !s.used.Swap(true) {
		s.discard()
	}
}

// Exchange consumes the attempt even on cancellation or failure. Keep the
// independently received probeLine stable throughout. For a strict attempt
// this must be the exact line from the bound gate, including LF. The caller
// can shorten the deadline set by Bind. Either caller can cancel. Without
// Bind, evidencelink.MaxDuration starts here.
func (x *DeliveryExchange) Exchange(ctx context.Context, probeLine []byte) (delivery.Evidence, error) {
	if x == nil || x.state == nil || x.state.used.Swap(true) {
		return delivery.Evidence{}, deliverywire.ErrRefused
	}
	s := x.state
	defer s.discard()
	defer s.link.Close()
	if ctx == nil {
		return delivery.Evidence{}, deliverywire.ErrRefused
	}
	ctx, cancel := s.exchangeContext(ctx)
	defer cancel()
	if s.closed.Load() || !deliverywire.ValidLine(s.expected.SandboxProfileSHA256, probeLine) {
		return delivery.Evidence{}, deliverywire.ErrRefused
	}
	if err := s.attemptError(ctx); err != nil {
		return delivery.Evidence{}, err
	}
	var response evidencelink.Response
	var err error
	if s.gate != nil {
		err = s.link.SendPeer(ctx, s.gate, s.expected.SandboxProfileSHA256, probeLine)
	}
	if err == nil {
		response, err = s.link.Exchange(ctx, s.bootstrap, s.request)
	}
	if cause := s.attemptError(ctx); cause != nil {
		return delivery.Evidence{}, cause
	}
	if err != nil {
		return delivery.Evidence{}, err
	}
	return s.verify(ctx, response, probeLine)
}

func (s *exchangeState) exchangeContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if s.bound == nil {
		return context.WithTimeout(ctx, evidencelink.MaxDuration)
	}
	deadline, _ := s.bound.Deadline()
	ctx, cancel := context.WithDeadline(ctx, deadline)
	stop := context.AfterFunc(s.bound, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

func (s *exchangeState) attemptError(ctx context.Context) error {
	if s.bound != nil {
		if err := contextError(s.bound); err != nil {
			return err
		}
	}
	return contextError(ctx)
}

func (s *exchangeState) verify(ctx context.Context, response evidencelink.Response, probeLine []byte) (delivery.Evidence, error) {
	if !bytes.Equal(response.ProbeLine, probeLine) {
		return delivery.Evidence{}, deliverywire.ErrRefused
	}
	got, err := s.holder.Verify(response.Reply, probeLine)
	if err != nil || s.closed.Load() {
		return delivery.Evidence{}, deliverywire.ErrRefused
	}
	if err := s.attemptError(ctx); err != nil {
		return delivery.Evidence{}, err
	}
	return got, nil
}

func contextError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// A timer callback can lag the actual deadline.
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return nil
}
