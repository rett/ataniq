package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"

	"ataniq/internal/checkpoint/anchor"
	"ataniq/internal/hostlayout"
	"ataniq/internal/renderbroker/anchorlink"
	"ataniq/internal/renderbroker/hostkey"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
	"ataniq/internal/renderbroker/rbstate"
	"ataniq/internal/renderbroker/witnessd"
)

const (
	anchorStartBound = 90 * time.Second
	anchorPeriod     = 30 * time.Minute
	anchorStale      = 24 * time.Hour
	anchorRetry      = time.Second
	anchorExchange   = 30 * time.Second
)

var errAnchorUnavailable = errors.New("refused: anchor-unavailable")

type brokerAnchorKey interface {
	anchorlink.Signer
	rbrecord.Signer
}

func (realHost) anchorPins(l hostlayout.Layout) (anchorPins, error) { return loadAnchorPins(l, 0) }
func (realHost) anchorPeer(p anchorPins, k brokerAnchorKey, timeout time.Duration) (witnessd.AnchorPeer, error) {
	return anchorlink.NewClient(p.Socket, p.Authority, p.Epoch, k, timeout)
}

func brokerPins(h host, l hostlayout.Layout, logf func(string, ...any)) (*anchorPins, error) {
	p, err := h.anchorPins(l)
	if err == nil {
		return &p, nil
	}
	if optionalAnchor && errors.Is(err, fs.ErrNotExist) {
		logf("remote anchor is off: %s is absent", l.RenderAnchorPinsPath)
		return nil, nil
	}
	return nil, fmt.Errorf("refused: anchor-config %s: %w", l.RenderAnchorPinsPath, err)
}

// Reading an existing identity must not run LoadOrCreate: that also cleans
// interrupted key writes. The caller has checked the private state directory.
// Without a key, a one-use in-memory identity obtains a challenged, signed
// unknown-key response before instanceKey is allowed to touch either domain.
type readKey ed25519.PrivateKey

func (k readKey) Public() ed25519.PublicKey {
	return ed25519.PrivateKey(k).Public().(ed25519.PublicKey)
}
func (k readKey) KeyID() string {
	id, _ := rbsig.KeyID(k.Public())
	return id
}
func (k readKey) Sign(b []byte) (rbsig.EdSignature, error) {
	return rbsig.SignEd25519(ed25519.PrivateKey(k), b)
}

func anchorReadKey(dir string) (readKey, bool, error) {
	f, err := os.OpenFile(filepath.Join(dir, hostkey.KeyFile), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		_, k, err := ed25519.GenerateKey(rand.Reader)
		return readKey(k), true, err
	}
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	var st syscall.Stat_t
	if err := syscall.Fstat(int(f.Fd()), &st); err != nil {
		return nil, false, err
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Mode&07077 != 0 || int(st.Uid) != os.Getuid() || st.Nlink != 1 || st.Size != ed25519.SeedSize {
		return nil, false, hostkey.ErrUntrusted
	}
	var seed [ed25519.SeedSize]byte
	defer clear(seed[:])
	if _, err = io.ReadFull(f, seed[:]); err != nil {
		return nil, false, err
	}
	return readKey(ed25519.NewKeyFromSeed(seed[:])), false, nil
}

func remoteAnchor(h host, p anchorPins, k brokerAnchorKey, previous *anchor.Mark) *witnessd.RemoteAnchor {
	return witnessd.NewRemoteAnchor(p.Epoch, k, previous, func(d time.Duration) (witnessd.AnchorPeer, error) { return h.anchorPeer(p, k, d) })
}

// Both startup exchanges spend the same budget. Each retry gets only the
// time still available, including dial and reply.
func awaitAnchor(ctx context.Context, try func(time.Duration) error) error {
	deadline, _ := ctx.Deadline()
	for ctx.Err() == nil && time.Until(deadline) > 0 {
		err := try(min(time.Until(deadline), anchorExchange))
		var refusal *anchorlink.Refusal
		if errors.As(err, &refusal) || errors.Is(err, witnessd.ErrBehind) || errors.Is(err, witnessd.ErrAnchorConflict) {
			return err
		}
		if err == nil && time.Now().Before(deadline) {
			return nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(anchorRetry):
		}
	}
	return errAnchorUnavailable
}

// A local refusal is final. Only the remote exchange uses the retry budget.
func readSlot(ctx context.Context, h host, p anchorPins, k brokerAnchorKey, w localWitness) (*anchor.Mark, error) {
	a := remoteAnchor(h, p, k, nil)
	var held *anchor.Mark
	err := awaitAnchor(ctx, func(d time.Duration) error {
		var err error
		held, err = a.ReadMark(d)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("anchor read for %s: %w", k.KeyID(), err)
	}
	if held != nil {
		if err = w.CheckMark(*held); err != nil {
			if errors.Is(err, witnessd.ErrBehind) {
				return nil, fmt.Errorf("refused: anchor-behind: %w", err)
			}
			return nil, fmt.Errorf("refused: local witness anchor check: %w", err)
		}
	}
	return held, nil
}

func checkRemote(ctx context.Context, stderr io.Writer, h host, p anchorPins, dir string, w localWitness) (*anchor.Mark, string, error) {
	key, missing, err := anchorReadKey(dir)
	if err != nil {
		return nil, "", err
	}
	defer clear(key)
	held, err := readSlot(ctx, h, p, key, w)
	var refusal *anchorlink.Refusal
	if errors.As(err, &refusal) && refusal.Reason == anchor.UnknownKey {
		if missing {
			// The new permanent identity will get its own challenged read.
			return nil, "", nil
		}
		// An existing key may predate enrollment. Print the public pin
		// directly from the checked copy, leaving interrupted writes alone.
		const alg = "ssh-ed25519"
		blob := binary.BigEndian.AppendUint32(nil, uint32(len(alg)))
		blob = append(blob, alg...)
		blob = binary.BigEndian.AppendUint32(blob, ed25519.PublicKeySize)
		blob = append(blob, key.Public()...)
		fmt.Fprintf(stderr, "broker_key_id %s\nbroker_public_key %s %s\n", key.KeyID(), alg, base64.StdEncoding.EncodeToString(blob))
	}
	if err != nil {
		return nil, "", err
	}
	if missing {
		return nil, "", errors.New("refused: unexpected slot for temporary identity")
	}
	return held, key.KeyID(), nil
}

type localWitness interface {
	rbstate.Witness
	CheckMark(anchor.Mark) error
}

type journalTip struct {
	record  atomic.Pointer[anchor.Record]
	owner   atomic.Int64
	changed chan struct{}
}

func (tip *journalTip) save(r anchor.Record, owner bool) {
	tip.record.Store(&r)
	if owner {
		tip.owner.Store(r.Seq)
		select {
		case tip.changed <- struct{}{}:
		default:
		}
	}
}

// Restart first writes the generation, then computes its recovery writes.
// Keep those writes in their original order until the authority acknowledges
// the generation. No request or concurrent domain access runs during startup.
type restartDomains struct {
	rbstate.Store
	rbstate.Witness
	generationSaved bool
	deferRecovery   bool
	writes          []func() error
}

func (d *restartDomains) SaveWitness(w []byte, e rbstate.Evidence) error {
	if !d.deferRecovery {
		return d.Witness.SaveWitness(w, e)
	}
	if !d.generationSaved {
		err := d.Witness.SaveWitness(w, e)
		d.generationSaved = err == nil
		return err
	}
	d.writes = append(d.writes, func() error { return d.Witness.SaveWitness(w, e) })
	return nil
}
func (d *restartDomains) SaveStore(s []byte) error {
	if !d.deferRecovery {
		return d.Store.SaveStore(s)
	}
	d.writes = append(d.writes, func() error { return d.Store.SaveStore(s) })
	return nil
}
func (d *restartDomains) recover() error {
	d.deferRecovery = false
	for _, write := range d.writes {
		if err := write(); err != nil {
			return err
		}
	}
	d.writes = nil
	return nil
}

// One worker owns every running advance, including the exact bytes of an
// unanswered request. Owner operations wait for coverage before returning
// their signed success. Paid requests continue during an ordinary outage.
type anchorWorker struct {
	remote   *witnessd.RemoteAnchor
	tip      *journalTip
	last     time.Time
	requests chan chan bool
	done     chan struct{}
	halt     func()
	logf     func(string, ...any)
}

func (w *anchorWorker) advance(deadline time.Time) (bool, error) {
	r := *w.tip.record.Load()
	for time.Now().Before(deadline) {
		ok, err := w.remote.Advance(r, time.Now(), min(anchorExchange, time.Until(deadline)))
		if err != nil {
			return false, err
		}
		now := time.Now()
		if !now.Before(deadline) {
			break
		}
		w.last = now
		if ok {
			return true, nil
		}
	}
	return false, errAnchorUnavailable
}

func (w *anchorWorker) run(ctx context.Context) {
	defer close(w.done)
	next := w.last.Add(anchorPeriod)
	for {
		expiry := w.last.Add(anchorStale)
		var reply chan bool
		var owner bool
		timer := time.NewTimer(min(time.Until(next), time.Until(expiry)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case reply = <-w.requests:
			owner = true
		case <-w.tip.changed:
			owner = true
		case <-timer.C:
		}
		timer.Stop()
		if !time.Now().Before(expiry) {
			w.halt()
			w.logf("refused: anchor-stale: no verified authority contact for %s", anchorStale)
			return
		}
		if owner && w.remote.Covers(w.tip.owner.Load()) {
			if reply != nil {
				reply <- true
			}
			continue
		}
		ok, err := w.advance(expiry)
		var refusal *anchorlink.Refusal
		if errors.As(err, &refusal) || errors.Is(err, witnessd.ErrAnchorConflict) {
			w.halt()
			w.logf("remote anchor halted the broker: %v", err)
			// The signed refusal names the submitted record, not the other
			// writer's mark. Fetch the authority tip after fencing the broker.
			if refusal != nil {
				if held, e := w.remote.ReadMark(anchorExchange); e == nil && held != nil {
					w.logf("authority mark=%+v", *held)
				}
			}
			return
		}
		if reply != nil {
			reply <- ok
		}
		if err != nil {
			next = time.Now().Add(anchorRetry)
		} else {
			next = time.Now().Add(anchorPeriod)
		}
	}
}

// The owner can retry an unconfirmed operation idempotently. Its local
// commit remains queued for the background retry even if the caller leaves.
func (w *anchorWorker) confirm(a rbstate.Answer) rbstate.Answer {
	reply := make(chan bool, 1)
	select {
	case w.requests <- reply:
	case <-w.done:
		return rbstate.Refuse(rbrecord.BrokerDown)
	}
	select {
	case ok := <-reply:
		if ok {
			return a
		}
	case <-w.done:
	}
	return rbstate.Refuse(rbrecord.BrokerDown)
}

type anchoredBroker struct {
	*rbstate.Broker
	worker *anchorWorker
}

func (b anchoredBroker) Register(record []byte) rbstate.Answer {
	a := b.Broker.Register(record)
	if a.Kind == "ack" {
		return b.worker.confirm(a)
	}
	return a
}
func (b anchoredBroker) Reconcile(record []byte) rbstate.Answer {
	a := b.Broker.Reconcile(record)
	if a.Kind == "stored" || a.Kind == "receipt" {
		return b.worker.confirm(a)
	}
	return a
}
func (b anchoredBroker) Release(record []byte) rbstate.Answer {
	a := b.Broker.Release(record)
	if a.Kind == "stored" || a.Code != nil && *a.Code == rbrecord.OwnerReleased {
		return b.worker.confirm(a)
	}
	return a
}
