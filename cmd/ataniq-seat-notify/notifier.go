package main

import (
	"context"
	"crypto/ecdh"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"ataniq/internal/seatnotice"
	"ataniq/internal/webpush"
)

const (
	// topic is the Topic of every push: a notice not yet delivered is
	// replaced by the next one, so a phone that was off is told once.
	topic = "waiting"
	// maxPushesPerHour is the notifier's own bound on pushes, all
	// subscriptions together, whatever the seat asks: a seat that went wrong
	// cannot make the phone buzz without end. Each push attempt counts.
	maxPushesPerHour = 30
	// maxWitnessPushesPerHour is the bound of the witness's notices, apart
	// from the seat's: a seat in a loop cannot spend the places a reclaim
	// notice needs, and a witness in a loop cannot spend the cards'.
	maxWitnessPushesPerHour = 12
	// witnessTopicPrefix starts the Topic of a witness notice, which ends in
	// its kind: a notice of one kind not yet delivered is replaced by the
	// next of that kind only. The longest, witness-claim-after-yield, is 25
	// characters, within webpush's 32 of the base64url alphabet.
	witnessTopicPrefix = "witness-"
	// witnessTTL is how long a push service keeps a witness notice for a
	// phone it cannot reach: a reclaim stays relevant until the owner
	// acknowledges it.
	witnessTTL = 24 * time.Hour
	// pushTimeout bounds one push; notifyTimeout bounds all the pushes of
	// one notify, within the connection's turn for a notify (15 seconds, see
	// seatnotice.DefaultNotifyDeadline) so the notifier answers before the
	// seat gives up, and the seat's own call bound is longer still.
	pushTimeout   = 5 * time.Second
	notifyTimeout = 12 * time.Second
	// codeRateLimited is answered when the hour's pushes are spent and none
	// could be sent; the seat tries again after its own backoff.
	codeRateLimited = "rate_limited"
)

// pusher is the sender of webpush as the notifier uses it.
type pusher interface {
	Send(ctx context.Context, sub webpush.Subscription, payload []byte, opt webpush.Options) error
}

// limiter allows at most max takes in any window, counted from the clock it
// is given. It is safe for concurrent use.
type limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	now    func() time.Time
	stamps []time.Time
}

func newLimiter(max int, window time.Duration, now func() time.Time) *limiter {
	if now == nil {
		now = time.Now
	}
	return &limiter{max: max, window: window, now: now}
}

// take spends one place of the window and reports whether there was one.
func (l *limiter) take() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	keep := l.stamps[:0]
	for _, t := range l.stamps {
		if now.Sub(t) < l.window {
			keep = append(keep, t)
		}
	}
	l.stamps = keep
	if len(l.stamps) >= l.max {
		return false
	}
	l.stamps = append(l.stamps, now)
	return true
}

// notifier is the seatnotice.Handler of the unit: it holds the VAPID key's
// public half, the subscriptions and the sender, and is the only part that
// reaches a push service. It logs fixed text and counts, never an endpoint
// or a key.
type notifier struct {
	pub   string
	store *store
	push  pusher
	allow func(endpoint string) bool
	ttl   time.Duration
	limit *limiter
	// witnessLimit is the witness's own hourly bound.
	witnessLimit *limiter
	// turn lets one notify or witness notice send at a time; a call that cannot get it before
	// its context ends is answered unavailable.
	turn chan struct{}
	// total bounds all the pushes of one notify, pushWait each; notifyTimeout
	// and pushTimeout unless a test sets them.
	total, pushWait time.Duration
	logf            func(format string, args ...any)
}

var _ seatnotice.Handler = (*notifier)(nil)

func newNotifier(key *webpush.VAPIDKey, st *store, push pusher, allow func(string) bool, ttl time.Duration, limit *limiter, logf func(string, ...any)) *notifier {
	return &notifier{
		pub: key.PublicKeyString(), store: st, push: push, allow: allow, ttl: ttl,
		limit: limit, turn: make(chan struct{}, 1), logf: logf,
		witnessLimit: newLimiter(maxWitnessPushesPerHour, time.Hour, nil),
		total:        notifyTimeout, pushWait: pushTimeout,
	}
}

// endpointAllowed is the policy of the endpoints the notifier keeps and sends
// to: an https URL whose host is one the host policy accepts, with no port
// but 443. (The sender holds to the same, and refuses an IP literal as well:
// this is the same refusal made at subscribe, where the owner can see it.)
func endpointAllowed(hosts webpush.HostPolicy) func(string) bool {
	return func(endpoint string) bool {
		u, err := url.Parse(endpoint)
		if err != nil || u.Scheme != "https" || u.User != nil {
			return false
		}
		if p := u.Port(); p != "" && p != "443" {
			return false
		}
		host := strings.ToLower(u.Hostname())
		return host != "" && hosts(host)
	}
}

func (n *notifier) Info(ctx context.Context) (seatnotice.Info, error) {
	return seatnotice.Info{VAPIDPublic: n.pub, Subscriptions: n.store.count()}, nil
}

// Subscribe keeps s: refused as bad_subscription when it is not a valid
// subscription (a p256dh that is not a point of the curve included), as
// endpoint_refused when its host is not allowed, as too_many when four others
// are kept. A subscription with the endpoint of one kept replaces it.
func (n *notifier) Subscribe(ctx context.Context, s seatnotice.Subscription) error {
	if seatnotice.ValidateSubscription(s) != nil {
		return seatnotice.NewCodedError(seatnotice.CodeBadSubscription)
	}
	if p, err := webpush.DecodeKey(s.P256DH); err != nil || !onCurve(p) {
		return seatnotice.NewCodedError(seatnotice.CodeBadSubscription)
	}
	if !n.allow(s.Endpoint) {
		return seatnotice.NewCodedError(seatnotice.CodeEndpointRefused)
	}
	switch err := n.store.put(s); {
	case err == nil:
		n.logf("ataniq-seat-notify: a subscription was kept (%d held)\n", n.store.count())
		return nil
	case errors.Is(err, errTooMany):
		return seatnotice.NewCodedError(seatnotice.CodeTooMany)
	default:
		n.logf("ataniq-seat-notify: a subscription could not be kept: %v\n", err)
		return errors.New("store")
	}
}

func onCurve(p []byte) bool {
	_, err := ecdh.P256().NewPublicKey(p)
	return err == nil
}

// Unsubscribe drops the subscription whose endpoint hashes to the given
// hash; one that is not there is not an error.
func (n *notifier) Unsubscribe(ctx context.Context, endpointSHA256 string) error {
	if !seatnotice.ValidEndpointHash(endpointSHA256) {
		return seatnotice.NewCodedError(seatnotice.CodeBadSubscription)
	}
	dropped, err := n.store.remove(endpointSHA256)
	if err != nil {
		n.logf("ataniq-seat-notify: a subscription could not be dropped: %v\n", err)
		return errors.New("store")
	}
	n.logf("ataniq-seat-notify: %d subscriptions dropped on request\n", dropped)
	return nil
}

// Notify sends {"n":N} to every subscription, one after the other, with the
// topic "waiting", urgency normal and the configured TTL, as far as the
// call's context allows (its turn is 15 seconds; the notify is bounded to 12
// in all, each push to 5) and the hour's bound of pushes. A subscription the push service says is gone is dropped; any other
// failure keeps it. It returns how many pushes the service accepted. When
// none was and something other than a gone subscription stopped them, it
// answers rate_limited (the hour's pushes were spent) or unavailable, so the
// seat tries again later; a notify with nothing to send, or only gone
// subscriptions, is a success with none sent.
func (n *notifier) Notify(ctx context.Context, count int) (int, error) {
	if count < 0 || count > seatnotice.MaxN {
		return 0, seatnotice.NewCodedError(seatnotice.CodeUnavailable)
	}
	subs := n.store.list()
	if len(subs) == 0 {
		return 0, nil
	}
	payload := []byte(`{"n":` + strconv.Itoa(count) + `}`)
	opt := webpush.Options{TTL: n.ttl, Urgency: webpush.UrgencyNormal, Topic: topic}
	r := n.send(ctx, subs, payload, opt, n.limit)
	n.logf("ataniq-seat-notify: notify: %d of %d pushes accepted, %d failed, %d dropped as gone, %d held back by the hourly bound\n",
		r.sent, len(subs), r.failed, r.dropped, r.limited)
	return r.answer()
}

// sendResult counts what one notify or witness notice did.
type sendResult struct{ sent, failed, dropped, limited int }

// answer is the answer to the caller: how many pushes the service accepted;
// when none was and something other than a gone subscription stopped them,
// rate_limited (the hour's pushes were spent) or unavailable; nothing to
// send, or only gone subscriptions, is a success with none sent.
func (r sendResult) answer() (int, error) {
	if r.sent == 0 {
		switch {
		case r.limited > 0:
			return 0, seatnotice.NewCodedError(codeRateLimited)
		case r.failed > 0:
			return 0, seatnotice.NewCodedError(seatnotice.CodeUnavailable)
		}
	}
	return r.sent, nil
}

// send pushes payload to each of subs in turn, within the notifier's turn
// (one sending at a time), the bound of all the pushes and the bound limit,
// and drops the subscriptions the push service says are gone.
func (n *notifier) send(ctx context.Context, subs []seatnotice.Subscription, payload []byte, opt webpush.Options, limit *limiter) sendResult {
	ctx, cancelAll := context.WithTimeout(ctx, n.total)
	defer cancelAll()
	select {
	case n.turn <- struct{}{}:
		defer func() { <-n.turn }()
	case <-ctx.Done():
		return sendResult{failed: len(subs)}
	}
	var sent, failed, limited int
	var gone []string
	for i, s := range subs {
		if ctx.Err() != nil {
			failed += len(subs) - i
			break
		}
		if !limit.take() {
			limited = len(subs) - i
			break
		}
		ws := webpush.Subscription{Endpoint: s.Endpoint}
		var kerr, aerr error
		ws.P256dh, kerr = webpush.DecodeKey(s.P256DH)
		ws.Auth, aerr = webpush.DecodeKey(s.Auth)
		if kerr != nil || aerr != nil {
			failed++
			continue
		}
		pctx, cancel := context.WithTimeout(ctx, n.pushWait)
		err := n.push.Send(pctx, ws, payload, opt)
		cancel()
		switch {
		case err == nil:
			sent++
		case errors.Is(err, webpush.ErrGone):
			gone = append(gone, seatnotice.EndpointSHA256(s.Endpoint))
		default:
			failed++
		}
	}
	dropped := 0
	if len(gone) > 0 {
		var err error
		if dropped, err = n.store.remove(gone...); err != nil {
			n.logf("ataniq-seat-notify: gone subscriptions could not be dropped: %v\n", err)
		}
	}
	return sendResult{sent: sent, failed: failed, dropped: dropped, limited: limited}
}

// Witness sends {"w":"KIND"} and nothing else to every subscription, one
// after the other, with the topic witness-KIND, urgency high (normal for the
// test notice) and a TTL of 24 hours, within the same turn, bounds and
// answers as a notify, and the witness's own hourly bound of 12 pushes.
func (n *notifier) Witness(ctx context.Context, kind string) (int, error) {
	if !seatnotice.ValidWitnessKind(kind) {
		return 0, seatnotice.NewCodedError(seatnotice.CodeUnavailable)
	}
	subs := n.store.list()
	if len(subs) == 0 {
		n.logf("ataniq-seat-notify: witness notice %s: 0 of 0 pushes accepted, 0 failed, 0 dropped as gone, 0 held back by the hourly bound\n", kind)
		return 0, nil
	}
	urgency := webpush.UrgencyHigh
	if kind == seatnotice.WitnessTest {
		urgency = webpush.UrgencyNormal
	}
	payload := []byte(`{"w":"` + kind + `"}`)
	opt := webpush.Options{TTL: witnessTTL, Urgency: urgency, Topic: witnessTopicPrefix + kind}
	r := n.send(ctx, subs, payload, opt, n.witnessLimit)
	n.logf("ataniq-seat-notify: witness notice %s: %d of %d pushes accepted, %d failed, %d dropped as gone, %d held back by the hourly bound\n",
		kind, r.sent, len(subs), r.failed, r.dropped, r.limited)
	return r.answer()
}
