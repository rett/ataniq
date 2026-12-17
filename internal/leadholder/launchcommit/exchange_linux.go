package launchcommit

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"sync/atomic"
	"time"

	"ataniq/internal/leadsandbox/delivery"
	"ataniq/internal/leadsandbox/deliverywire"
	"ataniq/internal/leadsandbox/evidencelink"
	"ataniq/internal/managedprovision"
)

// DeliveryExchange holds one private measurement attempt. Copies share
// consumption and cancellation. Success grants no launch or release authority.
type DeliveryExchange struct{ state *exchangeState }

type exchangeState struct {
	link               *evidencelink.Holder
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
// on the independent report descriptor before ServeDelivery. Bound that read,
// retain the exact line including LF and call Exchange with it promptly.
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
	raw, err := json.Marshal(expected)
	if err != nil {
		return nil, ErrInvalid
	}
	holder, request, key, err := deliverywire.NewRequest(expected, id, binds, manifest)
	if err != nil {
		return nil, err
	}
	k, err := key.Take()
	if err != nil {
		return nil, err
	}
	defer clear(k[:])
	return &exchangeState{holder: holder, request: request, bootstrap: append(raw, k[:]...)}, nil
}

// discard runs only for the owner of the single attempt. A failed or
// abandoned transport must also spend the holder's private verification key.
func (s *exchangeState) discard() {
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
	s.link.Close()
	if !s.used.Swap(true) {
		s.discard()
	}
}

// Exchange consumes the attempt even on cancellation or failure. Keep the
// independently received probeLine stable throughout. The earlier of ctx's
// deadline and evidencelink.MaxDuration bounds acceptance.
func (x *DeliveryExchange) Exchange(ctx context.Context, probeLine []byte) (delivery.Evidence, error) {
	if x == nil || x.state == nil || x.state.used.Swap(true) {
		return delivery.Evidence{}, deliverywire.ErrRefused
	}
	s := x.state
	defer s.discard()
	ctx, cancel := context.WithTimeout(ctx, evidencelink.MaxDuration)
	defer cancel()
	response, err := s.link.Exchange(ctx, s.bootstrap, s.request)
	if err != nil {
		return delivery.Evidence{}, err
	}
	return s.verify(ctx, response, probeLine)
}

func (s *exchangeState) verify(ctx context.Context, response evidencelink.Response, probeLine []byte) (delivery.Evidence, error) {
	if !bytes.Equal(response.ProbeLine, probeLine) {
		return delivery.Evidence{}, deliverywire.ErrRefused
	}
	got, err := s.holder.Verify(response.Reply, probeLine)
	if err != nil || s.closed.Load() {
		return delivery.Evidence{}, deliverywire.ErrRefused
	}
	// Verification can outlast a successful transport. The timer callback
	// can also lag the actual deadline.
	if err := ctx.Err(); err != nil {
		return delivery.Evidence{}, err
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return delivery.Evidence{}, context.DeadlineExceeded
	}
	return got, nil
}

// ServeDelivery takes ownership of the inherited peer in the trusted probe,
// in the final workload namespace with workload credentials, before any exec.
// Supply the same stable, original LF-terminated bytes written to the holder.
// The private pair is the trust boundary for provisioning the measurement key.
// A failure (including cancellation) permits no retry or release.
func ServeDelivery(ctx context.Context, peer *os.File, probeLine []byte) error {
	return evidencelink.Serve(ctx, peer, func(ctx context.Context, bootstrap, request []byte) (evidencelink.Response, error) {
		w, err := importWorkload(bootstrap)
		if err != nil {
			return evidencelink.Response{}, err
		}
		if err := ctx.Err(); err != nil {
			return evidencelink.Response{}, err
		}
		reply, err := w.Respond(request, probeLine)
		if err != nil {
			return evidencelink.Response{}, err
		}
		return evidencelink.Response{Reply: reply, ProbeLine: probeLine}, nil
	})
}

// The bootstrap is canonical Context JSON followed by the 32-byte key.
// Neither value is taken from the request authenticated by Respond.
func importWorkload(bootstrap []byte) (deliverywire.Workload, error) {
	defer clear(bootstrap)
	var expected deliverywire.Context
	n := len(bootstrap) - 32
	if n <= 0 || json.Unmarshal(bootstrap[:n], &expected) != nil {
		return deliverywire.Workload{}, deliverywire.ErrRefused
	}
	raw, err := json.Marshal(expected)
	if err != nil || !bytes.Equal(raw, bootstrap[:n]) {
		return deliverywire.Workload{}, deliverywire.ErrRefused
	}
	key, err := deliverywire.ImportKey(bootstrap[n:])
	if err != nil {
		return deliverywire.Workload{}, err
	}
	return deliverywire.NewWorkload(expected, key)
}
