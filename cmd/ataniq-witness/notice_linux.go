package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os/user"
	"strconv"
	"sync"
	"time"

	cp "ataniq/internal/checkpoint"
	"ataniq/internal/checkpoint/durable"
	"ataniq/internal/seatnotice"
)

// noticeRetry is how long the sender waits after a notice the notifier did not
// deliver before it tries the pending notices again, all together.
const noticeRetry = 5 * time.Minute

// noticeReadTimeout bounds the one status read that follows a home call. The
// read is the witness's own, in process; it waits only for the store's lock.
const noticeReadTimeout = 5 * time.Second

// noticeUser is the account the notifier's unit runs as (the `User=` of
// ataniq-seat-notify.service). It is a constant of the command, as the notifier
// holds the witness's account as a constant, so that nothing an operator can
// set names it. The witness counts a notice as delivered only from a socket
// this user serves.
const noticeUser = "seat-notify"

// lookupNoticeUID reads the user id of a user name. It is a variable so a test
// can stand in for the host's user database; the command never sets it.
var lookupNoticeUID = func(name string) (uint32, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseUint(u.Uid, 10, 32)
	return uint32(n), err
}

// newNoticeClient makes the client of the notifier's socket at path, which
// checks from the kernel that the user [noticeUser] serves the socket before
// it writes a byte. A host without that user has no notice path: the client
// is nil and the error is nil, with one fixed line on diag.
func newNoticeClient(path string, diag io.Writer) (*seatnotice.Client, error) {
	uid, err := lookupNoticeUID(noticeUser)
	if err != nil {
		fmt.Fprintf(diag, "ataniq-witness: witness notices off: the user %s is not a user of this host; the notice path stays not ready\n", noticeUser)
		return nil, nil
	}
	return seatnotice.NewPeerClient(path, uid)
}

// noticeOrder is the order the pending notices are sent in: the reclaims
// first, the test notice last.
var noticeOrder = []string{
	seatnotice.WitnessReclaimResumed, seatnotice.WitnessReclaim, seatnotice.WitnessClaimAfterYield,
	seatnotice.WitnessHold, seatnotice.WitnessTest,
}

// noticeClient is the notifier as the sender uses it: [*seatnotice.Client].
type noticeClient interface {
	WitnessNotice(ctx context.Context, kind string) (int, error)
}

// noticeSender pushes the witness's notices to the owner's phone through the
// seat's notifier, and keeps the witness's notice path ready only while they
// are delivered. It has two halves. The detector (observe) runs inside the
// witness's turn, after a home call, and only records a pending kind and wakes
// the sender. The sender (run) is a worker of serve: it sends the pending
// kinds, one at a time and never on the link's turn, so a slow or absent
// notifier never delays or fails a witness operation, which has already
// committed.
//
// The kind word is all that crosses to the notifier: never the slot, the
// store, the home, a boot or invocation identifier, a launch log, a digest, a
// count, a key or a path.
type noticeSender struct {
	client  noticeClient
	witness interface{ SetNoticeReady(bool) }
	slot    cp.Slot
	pin     ed25519.PublicKey
	// after is the retry's timer, time.After unless a test sets it.
	after func(time.Duration) <-chan time.Time
	logf  func(format string, args ...any)

	mu sync.Mutex
	// pending holds at most one notice of each kind; the test notice is
	// pending from the start until a notice is first delivered in this run.
	pending map[string]bool
	wake    chan struct{}
	// lastDigest and reclaims are what the last status read showed: a change
	// of the digest is a reclaim when the count grew, else a claim after a
	// yield. heldDigest is the hold already noticed, by the digest of the
	// reclaim or claim that took it.
	lastDigest, heldDigest string
	reclaims               uint64
}

// newNoticeSender makes the sender of the witness w's slot, pinned to the
// witness key pin, that sends through client and writes its fixed lines to
// diag. The test notice is pending from the start.
func newNoticeSender(client noticeClient, w interface{ SetNoticeReady(bool) }, slot cp.Slot, pin ed25519.PublicKey, diag io.Writer) *noticeSender {
	var logMu sync.Mutex
	return &noticeSender{
		client: client, witness: w, slot: slot, pin: pin, after: time.After,
		logf: func(format string, args ...any) {
			logMu.Lock()
			defer logMu.Unlock()
			fmt.Fprintf(diag, format, args...)
		},
		pending: map[string]bool{seatnotice.WitnessTest: true},
		wake:    make(chan struct{}, 1),
	}
}

// status is a freshly challenged slot status of the inner witness, read
// directly (the caller holds the turn), verified under the pin. An inhibited
// view is authentic, and is returned with ErrUnavailable.
func (n *noticeSender) status(ctx context.Context, w *durable.Witness) (cp.SlotInfo, error) {
	slots, ok := w.Administration().(cp.SlotAdministration)
	if !ok {
		return cp.SlotInfo{}, cp.ErrRefused
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), noticeReadTimeout)
	defer cancel()
	q := cp.ReadRequest{Slot: n.slot}
	rand.Read(q.Challenge[:])
	v, err := slots.SlotStatus(ctx, q)
	if err != nil && !errors.Is(err, cp.ErrUnavailable) {
		return cp.SlotInfo{}, err
	}
	return cp.VerifySlotView(n.pin, cp.OpSlotStatus, q, v)
}

// seed reads the slot's status once, before the witness serves, so that a
// restart does not repeat the notices of reclaims and claims already past. A
// slot not yet enrolled has nothing to repeat. The hold already noticed is not
// seeded: the first advance refused under a hold still unacknowledged sends
// one notice, which also covers a notice that was pending when the last run
// ended.
func (n *noticeSender) seed(ctx context.Context, w *durable.Witness) {
	info, err := n.status(ctx, w)
	if err != nil && !errors.Is(err, cp.ErrUnavailable) {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.lastDigest, n.reclaims = info.LastDigest, info.Reclaims
}

// observe runs after a home call op with body b, which returned err, inside
// the same turn. It reads the slot's status and records the notice that call,
// or one whose answer was lost, made due. A read that fails or is inhibited
// records nothing. It never sends, and is a no-op on a nil sender.
func (n *noticeSender) observe(ctx context.Context, w *durable.Witness, op string, b []byte, err error) {
	if n == nil {
		return
	}
	info, rerr := n.status(ctx, w)
	if rerr != nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	kind := ""
	if info.LastDigest != n.lastDigest {
		kind = seatnotice.WitnessClaimAfterYield
		if info.Reclaims != n.reclaims {
			kind = seatnotice.WitnessReclaim
			if op == "reclaim" && err == nil && resumed(b) {
				kind = seatnotice.WitnessReclaimResumed
			}
		}
		n.lastDigest, n.reclaims = info.LastDigest, info.Reclaims
	}
	var reason *cp.Reason
	hold := op == "advance" && errors.As(err, &reason) && reason.Kind == cp.HoldUnacknowledged &&
		info.Hold && info.LastDigest != n.heldDigest
	if hold {
		n.heldDigest = info.LastDigest
	}
	if kind != "" {
		n.pending[kind] = true
	}
	if hold {
		n.pending[seatnotice.WitnessHold] = true
	}
	if kind != "" || hold {
		select {
		case n.wake <- struct{}{}:
		default:
		}
	}
}

// resumed reports whether a reclaim's body says the home resumed a staged
// change.
func resumed(b []byte) bool {
	q, err := cp.ParseIntent("reclaim", "", b)
	if err != nil {
		return false
	}
	r, ok := q.(cp.Reclaim)
	return ok && r.Local.Stage == cp.StageResumed
}

// run sends the pending notices until ctx ends: at once when woken, and after
// a notice the notifier did not deliver, again only when the retry's time has
// come. The notices still pending at the end are dropped, with one line.
func (n *noticeSender) run(ctx context.Context) error {
	var retry <-chan time.Time
	for {
		if retry == nil && !n.flush(ctx) && ctx.Err() == nil {
			retry = n.after(noticeRetry)
		}
		select {
		case <-ctx.Done():
			n.mu.Lock()
			left := len(n.pending)
			n.mu.Unlock()
			if left > 0 {
				n.logf("ataniq-witness: %d witness notices dropped at stop\n", left)
			}
			return nil
		case <-n.wake:
		case <-retry:
			retry = nil
		}
	}
}

// flush sends the pending notices in their order and reports whether all of
// them were delivered. A notice is delivered when the notifier, served by the
// user [noticeUser], answers that it sent at least one push: that makes the notice path ready, and the test
// notice is not needed any more. One that is not stays pending, makes the path
// not ready, and ends this attempt.
func (n *noticeSender) flush(ctx context.Context) bool {
	for {
		kind := n.take()
		if kind == "" {
			return true
		}
		sent, err := n.client.WitnessNotice(ctx, kind)
		if err != nil || sent < 1 {
			n.mu.Lock()
			n.pending[kind] = true
			n.mu.Unlock()
			if ctx.Err() != nil {
				return false
			}
			n.witness.SetNoticeReady(false)
			if errors.Is(err, seatnotice.ErrServerPeer) {
				n.logf("ataniq-witness: witness notice %s not delivered: the notice socket is not served by the user %s; the notice path is not ready, next try in 5 minutes\n", kind, noticeUser)
				return false
			}
			n.logf("ataniq-witness: witness notice %s not delivered; the notice path is not ready, next try in 5 minutes\n", kind)
			return false
		}
		n.mu.Lock()
		delete(n.pending, seatnotice.WitnessTest)
		n.mu.Unlock()
		n.witness.SetNoticeReady(true)
		n.logf("ataniq-witness: witness notice %s delivered, %d pushes accepted\n", kind, sent)
	}
}

// take removes and returns the first pending kind in the sending order, or ""
// for none. A notice of the same kind made due while it is being sent is
// pending again, and is sent after it.
func (n *noticeSender) take() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, k := range noticeOrder {
		if n.pending[k] {
			delete(n.pending, k)
			return k
		}
	}
	return ""
}
