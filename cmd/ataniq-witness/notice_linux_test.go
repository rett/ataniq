package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cp "ataniq/internal/checkpoint"
	"ataniq/internal/checkpoint/durable"
	"ataniq/internal/enrollment"
	"ataniq/internal/seatnotice"
)

// shortSocket is a socket path in a new short private folder: a test's own
// temporary folder holds its name, which can pass the socket address limit.
func shortSocket(t *testing.T, name string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "wn")
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, name)
}

// stubNotifier is the notifier's side for the tests: a seatnotice.Handler
// that serves the witness operation alone, records the kinds and answers what
// the test sets. A blocked stub waits for block to close.
type stubNotifier struct {
	mu      sync.Mutex
	kinds   []string
	sent    int
	err     error
	block   chan struct{}
	entered chan string
}

func (s *stubNotifier) Info(context.Context) (seatnotice.Info, error) {
	return seatnotice.Info{}, errors.New("not served")
}
func (s *stubNotifier) Notify(context.Context, int) (int, error) { return 0, errors.New("not served") }
func (s *stubNotifier) Subscribe(context.Context, seatnotice.Subscription) error {
	return errors.New("not served")
}
func (s *stubNotifier) Unsubscribe(context.Context, string) error { return errors.New("not served") }
func (s *stubNotifier) Witness(ctx context.Context, kind string) (int, error) {
	s.mu.Lock()
	s.kinds = append(s.kinds, kind)
	sent, err, block := s.sent, s.err, s.block
	s.mu.Unlock()
	select {
	case s.entered <- kind:
	default:
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	return sent, err
}

func (s *stubNotifier) answer(sent int, err error) {
	s.mu.Lock()
	s.sent, s.err = sent, err
	s.mu.Unlock()
}

func (s *stubNotifier) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.kinds...)
}

// relay sits between the witness's client and the stub: it records each
// request frame as it came and passes it on, as the same user, to the real
// server.
type relay struct {
	path   string
	mu     sync.Mutex
	frames []string
	conns  int
}

func (r *relay) record() ([]string, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.frames...), r.conns
}

// startStub serves a stub notifier with seatnotice.Serve on a short private
// socket, the witness's peer being this test's user, and returns it with the
// relay in front of it.
func startStub(t *testing.T) (*stubNotifier, *relay) {
	t.Helper()
	stub := &stubNotifier{sent: 1, entered: make(chan string, 64)}
	back := shortSocket(t, "n.sock")
	ln, err := net.Listen("unix", back)
	must(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	me := uint32(os.Geteuid())
	go func() {
		served <- seatnotice.Serve(ctx, ln, stub, seatnotice.ServeConfig{AllowedUID: me + 1, ServeWitness: true, WitnessUID: me})
	}()
	r := &relay{path: shortSocket(t, "r.sock")}
	front, err := net.Listen("unix", r.path)
	must(t, err)
	go func() {
		for {
			c, err := front.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r.mu.Lock()
				r.conns++
				r.mu.Unlock()
				var hdr [4]byte
				if _, err := io.ReadFull(c, hdr[:]); err != nil {
					return
				}
				payload := make([]byte, binary.BigEndian.Uint32(hdr[:])&0xffff)
				if _, err := io.ReadFull(c, payload); err != nil {
					return
				}
				r.mu.Lock()
				r.frames = append(r.frames, string(payload))
				r.mu.Unlock()
				b, err := net.Dial("unix", back)
				if err != nil {
					return
				}
				defer b.Close()
				b.Write(append(hdr[:], payload...))
				io.Copy(c, b)
			}()
		}
	}()
	t.Cleanup(func() {
		front.Close()
		if stub.block != nil {
			select {
			case <-stub.block:
			default:
				close(stub.block)
			}
		}
		cancel()
		must(t, <-served)
	})
	return stub, r
}

// readyLog passes the witness's notice switch through and tells the test each
// value the sender set.
type readyLog struct {
	w  *durable.Witness
	ch chan bool
}

func (r readyLog) SetNoticeReady(ready bool) {
	r.w.SetNoticeReady(ready)
	r.ch <- ready
}

// syncBuffer is a diagnostic writer the sender's goroutine and the test share.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// noticeRig is a durable witness behind its guard, enrolled for a home whose
// keys the test holds, with a notice sender whose client dials the relay.
type noticeRig struct {
	t      *testing.T
	ctx    context.Context
	c      config
	path   string
	store  durable.Config
	w      *durable.Witness
	g      *guardedWitness
	home   ed25519.PrivateKey
	clock  time.Time
	stub   *stubNotifier
	relay  *relay
	n      *noticeSender
	ready  chan bool
	retry  chan time.Time
	waits  chan time.Duration
	diag   *syncBuffer
	nextID byte
}

// ownNoticeUID answers the test's own effective user id for the notifier's
// account: the stub notifier is served by this test.
func ownNoticeUID(string) (uint32, error) { return uint32(os.Geteuid()), nil }

func newNoticeRig(t *testing.T, notices bool) *noticeRig {
	t.Helper()
	return newNoticeRigAs(t, notices, ownNoticeUID)
}

// newNoticeRigAs is newNoticeRig with lookup standing in for the host's user
// database, set before the sender is made and restored when the test ends.
func newNoticeRigAs(t *testing.T, notices bool, lookup func(string) (uint32, error)) *noticeRig {
	t.Helper()
	was := lookupNoticeUID
	lookupNoticeUID = lookup
	t.Cleanup(func() { lookupNoticeUID = was })
	c, path := fixture(t)
	c.Identity.Witness, c.Slot.Witness = "wit-node-q", "wit-node-q"
	c.Slot.Authority, c.Slot.Store = "auth-zq", "store-zq"
	homePub, home, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	c.HomeKey = hex.EncodeToString(homePub)
	r := &noticeRig{t: t, ctx: t.Context(), home: home, clock: time.Unix(1_800_000_000, 0), diag: &syncBuffer{}}
	if notices {
		r.stub, r.relay = startStub(t)
		c.NoticeSocket = r.relay.path
	}
	writeConfig(t, path, c)
	c, store, err := loadConfig(path)
	must(t, err)
	r.c, r.path, r.store = c, path, store
	r.w, err = durable.Create(store)
	must(t, err)
	t.Cleanup(func() { r.w.Close() })
	r.w.SetClock(func() time.Time { return r.clock })
	must(t, r.w.Grant(c.Slot, store.HomePin, true))
	r.g = &guardedWitness{Witness: r.w, slot: c.Slot, dir: filepath.Join(filepath.Dir(path), guardDirectory), turn: make(chan struct{}, 1)}
	root := enrollment.FileRoot{Path: t.TempDir()}
	must(t, os.Chmod(root.Path, 0700))
	_, err = enrollment.Enroll(r.ctx, root, ownerAdmin{r.g}, c.Slot, c.Identity.Epoch, home, store.Pin, nil)
	must(t, err)
	if notices {
		r.n = r.sender()
		r.g.notice = r.n
	}
	return r
}

// sender makes a notice sender on the relay, as execute does for run, seeded
// from the store, with the readiness and the retry's timer in the test's
// hands. A host without the notifier's user has none, as in execute.
func (r *noticeRig) sender() *noticeSender {
	client, err := newNoticeClient(r.c.NoticeSocket, r.diag)
	must(r.t, err)
	if client == nil {
		return nil
	}
	n := newNoticeSender(client, r.w, r.c.Slot, r.store.Pin, r.diag)
	r.ready, r.retry, r.waits = make(chan bool, 64), make(chan time.Time), make(chan time.Duration, 8)
	n.witness = readyLog{r.w, r.ready}
	n.after = func(d time.Duration) <-chan time.Time {
		r.waits <- d
		return r.retry
	}
	n.seed(r.ctx, r.w)
	return n
}

// flush sends what is pending now, from the test's goroutine.
func (r *noticeRig) flush() bool {
	r.t.Helper()
	ok := r.n.flush(r.ctx)
	for {
		select {
		case <-r.ready:
		default:
			return ok
		}
	}
}

func (r *noticeRig) pending() []string {
	r.n.mu.Lock()
	defer r.n.mu.Unlock()
	var out []string
	for _, k := range noticeOrder {
		if r.n.pending[k] {
			out = append(out, k)
		}
	}
	return out
}

func (r *noticeRig) wantPending(want ...string) {
	r.t.Helper()
	if got := r.pending(); strings.Join(got, ",") != strings.Join(want, ",") {
		r.t.Fatalf("pending %v, want %v", got, want)
	}
}

func (r *noticeRig) wantSeen(want ...string) {
	r.t.Helper()
	if got := r.stub.seen(); strings.Join(got, ",") != strings.Join(want, ",") {
		r.t.Fatalf("the notifier was told %v, want %v", got, want)
	}
}

func (r *noticeRig) id() cp.ID {
	r.nextID++
	return cp.ID{r.nextID, 0x5a}
}

func (r *noticeRig) state() cp.State {
	r.t.Helper()
	v, err := ownerAdmin{r.g}.Read(r.ctx, cp.ReadRequest{Slot: r.c.Slot, Challenge: r.id()})
	must(r.t, err)
	return v.Current
}

// info is a verified slot status, read as the owner reads it.
func (r *noticeRig) info() cp.SlotInfo {
	r.t.Helper()
	q := cp.ReadRequest{Slot: r.c.Slot, Challenge: r.id()}
	v, err := ownerAdmin{r.g}.SlotStatus(r.ctx, q)
	must(r.t, err)
	i, err := cp.VerifySlotView(r.store.Pin, cp.OpSlotStatus, q, v)
	must(r.t, err)
	return i
}

func (r *noticeRig) wantNotice(want string) {
	r.t.Helper()
	var b bytes.Buffer
	must(r.t, writeSlotStatus(&b, r.info()))
	if !strings.Contains(b.String(), " notice="+want+" ") {
		r.t.Fatalf("slot-status %q, want notice=%s", b.String(), want)
	}
}

func (r *noticeRig) setPolicy(on bool) error {
	r.t.Helper()
	q := cp.PolicySet{ControlMutation: cp.ControlMutation{ID: r.id(), Expected: r.info().Position(r.c.Slot)}, AutoReclaim: on}
	_, err := ownerAdmin{r.g}.SetPolicy(r.ctx, q)
	return err
}

// submit signs a home operation by hand, as the durable in-process client
// does, and sends it through the guard's RawSubmit.
func (r *noticeRig) submit(op string, q cp.Intent, session ed25519.PrivateKey) (cp.Receipt, error) {
	r.t.Helper()
	b, err := q.Body("")
	must(r.t, err)
	hs, err := cp.Sign(cp.HomeNamespace, r.home, b)
	must(r.t, err)
	ss, err := cp.Sign(cp.SessionNamespace, session, b)
	must(r.t, err)
	return r.g.RawSubmit(r.ctx, r.c.Slot, r.store.HomePin, op, b, hs, ss)
}

func newSession(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	return k
}

func pubOf(k ed25519.PrivateKey) ed25519.PublicKey { return k.Public().(ed25519.PublicKey) }

var noticeHead = cp.LaunchHead{LogID: "launch-log-q", Sequence: 1, ChainHash: strings.Repeat("c", 64)}

func (r *noticeRig) claim(session ed25519.PrivateKey) cp.Claim {
	r.t.Helper()
	q := cp.Claim{Mutation: cp.Mutation{ID: r.id(), Expected: r.state()}, NewSessionPublicKey: pubOf(session)}
	_, err := r.submit("claim", q, session)
	must(r.t, err)
	return q
}

func (r *noticeRig) yield(session ed25519.PrivateKey) {
	r.t.Helper()
	_, err := r.submit("yield", cp.Yield{Mutation: cp.Mutation{ID: r.id(), Expected: r.state()}, Launch: noticeHead}, session)
	must(r.t, err)
}

func (r *noticeRig) advance(session ed25519.PrivateKey) error {
	r.t.Helper()
	st := r.state()
	next := st.Head
	next.Sequence++
	next.Digest = hex.EncodeToString(append(bytes.Repeat([]byte{0xb0}, 31), byte(next.Sequence)))
	_, err := r.submit("advance", cp.Advance{Mutation: cp.Mutation{ID: r.id(), Expected: st}, Next: next}, session)
	return err
}

// reclaimBody is a reclaim by a restarted process holding session, once the
// current session's lease has lapsed on the witness's clock.
func (r *noticeRig) reclaimBody(session ed25519.PrivateKey, stage string) cp.Reclaim {
	r.t.Helper()
	r.clock = r.clock.Add(cp.SessionLease + time.Minute)
	info := r.info()
	return cp.Reclaim{
		Mutation: cp.Mutation{ID: r.id(), Expected: r.state()}, NewSessionPublicKey: pubOf(session),
		Counter: info.Reclaims + 1, BootID: "boot-q-one", Class: cp.ClassRestart,
		Process: cp.Process{InvocationID: "invocation-q", PID: 4242, Start: 1_799_999_000},
		Local:   cp.Local{RootDigest: strings.Repeat("d", 64), Stage: stage, Launch: noticeHead},
	}
}

func wantReason(t *testing.T, err error, kind cp.ReasonKind) {
	t.Helper()
	var reason *cp.Reason
	if !errors.As(err, &reason) || reason.Kind != kind {
		t.Fatalf("got %v, want %s", err, kind)
	}
}

// ready makes the notice path ready: the test notice is delivered.
func (r *noticeRig) makeReady() {
	r.t.Helper()
	r.wantPending(seatnotice.WitnessTest)
	if !r.flush() {
		r.t.Fatal("the test notice was not delivered")
	}
	r.wantNotice("ready")
}

func (r *noticeRig) waitReady(want bool) {
	r.t.Helper()
	select {
	case got := <-r.ready:
		if got != want {
			r.t.Fatalf("the notice path was made ready=%v, want %v", got, want)
		}
	case <-time.After(20 * time.Second):
		r.t.Fatalf("the notice path was not set ready=%v", want)
	}
}

func (r *noticeRig) runSender() {
	r.t.Helper()
	ctx, cancel := context.WithCancel(r.ctx)
	done := make(chan error, 1)
	go func() { done <- r.n.run(ctx) }()
	r.t.Cleanup(func() {
		cancel()
		must(r.t, <-done)
	})
}

func TestReclaimNotice(t *testing.T) {
	t.Run("ReclaimNotifies", func(t *testing.T) {
		r := newNoticeRig(t, true)
		r.makeReady()
		must(t, r.setPolicy(true))
		s1 := newSession(t)
		r.claim(s1)
		r.wantPending()
		s2 := newSession(t)
		_, err := r.submit("reclaim", r.reclaimBody(s2, cp.StageNone), s2)
		must(t, err)
		r.wantPending(seatnotice.WitnessReclaim)
		r.flush()
		s3 := newSession(t)
		_, err = r.submit("reclaim", r.reclaimBody(s3, cp.StageResumed), s3)
		must(t, err)
		r.wantPending(seatnotice.WitnessReclaimResumed)
		r.flush()
		r.wantSeen(seatnotice.WitnessTest, seatnotice.WitnessReclaim, seatnotice.WitnessReclaimResumed)
		if i := r.info(); i.Reclaims != 2 || !i.Hold {
			t.Fatalf("status %+v", i)
		}
	})

	t.Run("ClaimAfterYieldNotifies", func(t *testing.T) {
		r := newNoticeRig(t, true)
		s1 := newSession(t)
		r.claim(s1)
		r.yield(s1)
		r.wantPending(seatnotice.WitnessTest)
		r.claim(newSession(t))
		r.wantPending(seatnotice.WitnessClaimAfterYield, seatnotice.WitnessTest)
		r.flush()
		// The claim's notice proved the path: the test notice is not sent.
		r.wantSeen(seatnotice.WitnessClaimAfterYield)
		r.wantPending()
		if i := r.info(); i.AutoReclaim || !i.Hold || !i.NoticeReady {
			t.Fatalf("status %+v", i)
		}
	})

	t.Run("TestNoticeUnlocksPolicy", func(t *testing.T) {
		r := newNoticeRig(t, true)
		r.wantNotice("not-ready")
		wantReason(t, r.setPolicy(true), cp.NoticeNotReady)
		r.makeReady()
		r.wantSeen(seatnotice.WitnessTest)
		must(t, r.setPolicy(true))
		if i := r.info(); !i.AutoReclaim {
			t.Fatalf("status %+v", i)
		}
	})

	t.Run("NoNoticePolicyRefused", func(t *testing.T) {
		// No notice_socket: no sender, nothing to dial.
		r := newNoticeRig(t, false)
		if r.c.NoticeSocket != "" || r.g.notice != nil {
			t.Fatal("a notice path without notice_socket")
		}
		r.claim(newSession(t))
		wantReason(t, r.setPolicy(true), cp.NoticeNotReady)
		r.wantNotice("not-ready")
		// A notifier with no subscription: sent 0 is no delivery.
		r = newNoticeRig(t, true)
		r.stub.answer(0, nil)
		if r.flush() {
			t.Fatal("a notice sent to no subscription was delivered")
		}
		r.wantSeen(seatnotice.WitnessTest)
		r.wantPending(seatnotice.WitnessTest)
		wantReason(t, r.setPolicy(true), cp.NoticeNotReady)
		r.wantNotice("not-ready")
	})

	t.Run("NoPrivateNamesInNotice", func(t *testing.T) {
		r := newNoticeRig(t, true)
		r.makeReady()
		must(t, r.setPolicy(true))
		s1 := newSession(t)
		r.claim(s1)
		r.yield(s1)
		s2 := newSession(t)
		r.claim(s2)
		wantReason(t, r.advance(s2), cp.HoldUnacknowledged)
		r.flush()
		s3 := newSession(t)
		_, err := r.submit("reclaim", r.reclaimBody(s3, cp.StageResumed), s3)
		must(t, err)
		r.flush()
		frames, _ := r.relay.record()
		if len(frames) != 4 {
			t.Fatalf("frames %q", frames)
		}
		hexRun := regexp.MustCompile(`[0-9a-fA-F]{16,}`)
		for _, f := range frames {
			kind := strings.TrimSuffix(strings.TrimPrefix(f, `{"op":"witness","kind":"`), `"}`)
			if f != `{"op":"witness","kind":"`+kind+`"}` || !seatnotice.ValidWitnessKind(kind) {
				t.Errorf("frame %q", f)
			}
			for _, bad := range []string{r.c.Slot.Authority, r.c.Slot.Store, r.c.Slot.Witness, r.c.Identity.Store,
				r.c.Identity.Incarnation, r.c.Home, "boot-q", "invocation-q", noticeHead.LogID, "/"} {
				if strings.Contains(f, bad) {
					t.Errorf("frame %q holds %q", f, bad)
				}
			}
			if hexRun.MatchString(f) || strings.ContainsAny(f, "0123456789") {
				t.Errorf("frame %q holds a digit or a digest", f)
			}
		}
		// What the witness logs is fixed text, the kind and a count.
		for _, bad := range []string{r.c.Slot.Authority, r.c.Slot.Store, r.c.NoticeSocket, "boot-q", noticeHead.LogID} {
			if strings.Contains(r.diag.String(), bad) {
				t.Errorf("the log holds %q:\n%s", bad, r.diag.String())
			}
		}
	})

	t.Run("HoldNotifiesOnce", func(t *testing.T) {
		r := newNoticeRig(t, true)
		r.makeReady()
		s1 := newSession(t)
		r.claim(s1)
		r.yield(s1)
		s2 := newSession(t)
		r.claim(s2)
		r.flush()
		wantReason(t, r.advance(s2), cp.HoldUnacknowledged)
		r.wantPending(seatnotice.WitnessHold)
		r.flush()
		for range 2 {
			wantReason(t, r.advance(s2), cp.HoldUnacknowledged)
			r.wantPending()
		}
		r.wantSeen(seatnotice.WitnessTest, seatnotice.WitnessClaimAfterYield, seatnotice.WitnessHold)
		// Acknowledged, then a new claim after a yield: a new hold, noticed
		// once more.
		i := r.info()
		_, err := ownerAdmin{r.g}.AckReclaim(r.ctx, cp.ReclaimAck{ControlMutation: cp.ControlMutation{ID: r.id(), Expected: i.Position(r.c.Slot)}, Seen: i.Seen()})
		must(t, err)
		must(t, r.advance(s2))
		r.yield(s2)
		s3 := newSession(t)
		r.claim(s3)
		wantReason(t, r.advance(s3), cp.HoldUnacknowledged)
		r.wantPending(seatnotice.WitnessClaimAfterYield, seatnotice.WitnessHold)
		r.flush()
		r.wantSeen(seatnotice.WitnessTest, seatnotice.WitnessClaimAfterYield, seatnotice.WitnessHold,
			seatnotice.WitnessClaimAfterYield, seatnotice.WitnessHold)
		// A restart: a new sender seeded from the same store repeats no
		// claim, and notices the hold still unacknowledged once.
		r.n = r.sender()
		r.g.notice = r.n
		r.wantPending(seatnotice.WitnessTest)
		wantReason(t, r.advance(s3), cp.HoldUnacknowledged)
		r.wantPending(seatnotice.WitnessHold, seatnotice.WitnessTest)
		wantReason(t, r.advance(s3), cp.HoldUnacknowledged)
		r.flush()
		r.wantPending()
		r.wantSeen(seatnotice.WitnessTest, seatnotice.WitnessClaimAfterYield, seatnotice.WitnessHold,
			seatnotice.WitnessClaimAfterYield, seatnotice.WitnessHold, seatnotice.WitnessHold)
	})

	t.Run("RetryAndReleaseSendNothing", func(t *testing.T) {
		r := newNoticeRig(t, true)
		r.makeReady()
		must(t, r.setPolicy(true))
		s1 := newSession(t)
		r.claim(s1)
		r.yield(s1)
		s2 := newSession(t)
		claim := cp.Claim{Mutation: cp.Mutation{ID: r.id(), Expected: r.state()}, NewSessionPublicKey: pubOf(s2)}
		first, err := r.submit("claim", claim, s2)
		must(t, err)
		r.flush()
		again, err := r.submit("claim", claim, s2)
		must(t, err)
		if cp.ReceiptDigest(again) != cp.ReceiptDigest(first) {
			t.Fatal("the exact retry made a new receipt")
		}
		r.wantPending()
		s3 := newSession(t)
		reclaim := r.reclaimBody(s3, cp.StageNone)
		_, err = r.submit("reclaim", reclaim, s3)
		must(t, err)
		r.flush()
		_, err = r.submit("reclaim", reclaim, s3)
		must(t, err)
		r.wantPending()
		// The owner's release, then a claim: no yield, no notice.
		_, err = ownerAdmin{r.g}.Release(r.ctx, cp.Mutation{ID: r.id(), Expected: r.state()})
		must(t, err)
		r.claim(newSession(t))
		r.wantPending()
		// Reads and session-reads are not home changes.
		_, err = r.g.ReadHome(r.ctx, cp.ReadRequest{Slot: r.c.Slot, Challenge: r.id()}, r.store.HomePin)
		must(t, err)
		_, err = r.g.SessionReadHome(r.ctx, cp.ReadRequest{Slot: r.c.Slot, Challenge: r.id()}, r.store.HomePin, pubOf(s3))
		must(t, err)
		r.wantPending()
		r.wantSeen(seatnotice.WitnessTest, seatnotice.WitnessClaimAfterYield, seatnotice.WitnessReclaim)
	})

	t.Run("FailedNoticeClosesPolicy", func(t *testing.T) {
		r := newNoticeRig(t, true)
		r.runSender()
		r.waitReady(true)
		r.wantNotice("ready")
		must(t, r.setPolicy(true))
		r.stub.answer(0, seatnotice.NewCodedError(seatnotice.CodeUnavailable))
		s1 := newSession(t)
		r.claim(s1)
		r.yield(s1)
		s2 := newSession(t)
		r.claim(s2)
		r.waitReady(false)
		if d := <-r.waits; d != 5*time.Minute {
			t.Fatalf("the retry waits %v", d)
		}
		r.wantNotice("not-ready")
		s3 := newSession(t)
		_, err := r.submit("reclaim", r.reclaimBody(s3, cp.StageNone), s3)
		wantReason(t, err, cp.NoticeNotReady)
		r.stub.answer(1, nil)
		r.retry <- time.Time{}
		r.waitReady(true)
		r.wantNotice("ready")
		r.wantSeen(seatnotice.WitnessTest, seatnotice.WitnessClaimAfterYield, seatnotice.WitnessClaimAfterYield)
		if !strings.Contains(r.diag.String(), "ataniq-witness: witness notice claim-after-yield not delivered; the notice path is not ready, next try in 5 minutes\n") {
			t.Errorf("the log:\n%s", r.diag.String())
		}
	})

	t.Run("NotifierNeverBlocksTheWitness", func(t *testing.T) {
		r := newNoticeRig(t, true)
		r.stub.mu.Lock()
		r.stub.block = make(chan struct{})
		r.stub.mu.Unlock()
		r.runSender()
		select {
		case <-r.stub.entered:
		case <-time.After(20 * time.Second):
			t.Fatal("the test notice did not reach the notifier")
		}
		s1 := newSession(t)
		r.claim(s1)
		r.yield(s1)
		r.claim(newSession(t))
		_, err := r.g.ReadHome(r.ctx, cp.ReadRequest{Slot: r.c.Slot, Challenge: r.id()}, r.store.HomePin)
		must(t, err)
		if seen := r.stub.seen(); len(seen) != 1 {
			t.Fatalf("the notifier was told %v while it held the test notice", seen)
		}
		r.wantNotice("not-ready")
		close(r.stub.block)
		r.waitReady(true)
		r.waitReady(true)
	})

	t.Run("RecoverSendsNothing", func(t *testing.T) {
		c, path := fixture(t)
		stub, rl := startStub(t)
		c.NoticeSocket = rl.path
		writeConfig(t, path, c)
		call(t, path, "init", 0)
		ctx, cancel := context.WithCancel(t.Context())
		var out, diag syncBuffer
		done := make(chan int, 1)
		go func() { done <- run(ctx, filepath.Dir(path), []string{"recover", "--config", path}, &out, &diag) }()
		// recover listens on the owner's socket once it serves (only root's
		// connections are served there, so the test only waits for it). A
		// sender, had recover made one, would log a line at the latest when
		// it stops: its test notice is pending until delivered.
		for attempt := 0; ; attempt++ {
			if _, err := os.Lstat(c.Socket); err == nil {
				break
			}
			select {
			case code := <-done:
				t.Fatalf("recover exited %d: %s", code, diag.String())
			case <-time.After(20 * time.Millisecond):
			}
			if attempt > 500 {
				t.Fatal("recover does not serve")
			}
		}
		cancel()
		if code := <-done; code != 0 {
			t.Fatalf("recover exited %d: %s", code, diag.String())
		}
		if _, conns := rl.record(); conns != 0 || len(stub.seen()) != 0 {
			t.Fatalf("recover reached the notifier: %d connections, %v", conns, stub.seen())
		}
		if strings.Contains(diag.String(), "witness notice") {
			t.Fatalf("recover made a notice sender:\n%s", diag.String())
		}
		// The stub was there to be reached.
		client, err := seatnotice.NewClient(rl.path)
		must(t, err)
		if sent, err := client.WitnessNotice(t.Context(), seatnotice.WitnessTest); err != nil || sent != 1 {
			t.Fatalf("the stub: %d, %v", sent, err)
		}
	})

	t.Run("NotifierOfAnotherUserNotCounted", func(t *testing.T) {
		// The socket is served by this test's user, and the notifier's
		// account is another: whatever the socket answers is no delivery.
		r := newNoticeRigAs(t, true, func(string) (uint32, error) { return uint32(os.Geteuid()) + 1, nil })
		notDelivered := func() {
			t.Helper()
			if r.n.flush(r.ctx) {
				t.Fatal("a notice from a socket of another user was delivered")
			}
			for {
				select {
				case ready := <-r.ready:
					if ready {
						t.Fatal("the notice path was made ready")
					}
				default:
					return
				}
			}
		}
		notDelivered()
		r.wantNotice("not-ready")
		wantReason(t, r.setPolicy(true), cp.NoticeNotReady)
		r.wantSeen()
		if frames, _ := r.relay.record(); len(frames) != 0 {
			t.Fatalf("the client wrote to the socket: %v", frames)
		}
		r.wantPending(seatnotice.WitnessTest)
		line := "ataniq-witness: witness notice test not delivered: the notice socket is not served by the user seat-notify; the notice path is not ready, next try in 5 minutes\n"
		if got := r.diag.String(); got != line {
			t.Fatalf("the log:\n%s", got)
		}
		// A claim after a yield is refused the same way.
		s1 := newSession(t)
		r.claim(s1)
		r.yield(s1)
		r.claim(newSession(t))
		r.wantPending(seatnotice.WitnessClaimAfterYield, seatnotice.WitnessTest)
		notDelivered()
		r.wantSeen()
		r.wantNotice("not-ready")
		r.wantPending(seatnotice.WitnessClaimAfterYield, seatnotice.WitnessTest)
		want := "ataniq-witness: witness notice claim-after-yield not delivered: the notice socket is not served by the user seat-notify; the notice path is not ready, next try in 5 minutes\n"
		if got := r.diag.String(); got != line+want {
			t.Fatalf("the log:\n%s", got)
		}
		for _, bad := range []string{r.relay.path, r.c.NoticeSocket, strconv.Itoa(os.Geteuid()), strconv.Itoa(os.Geteuid() + 1)} {
			if strings.Contains(r.diag.String(), bad) {
				t.Errorf("the log names %q", bad)
			}
		}
	})

	t.Run("NotifierUserUnknownNoPath", func(t *testing.T) {
		unknown := func(string) (uint32, error) { return 0, errors.New("unknown user") }
		was := lookupNoticeUID
		lookupNoticeUID = unknown
		t.Cleanup(func() { lookupNoticeUID = was })
		var diag bytes.Buffer
		client, err := newNoticeClient(shortSocket(t, "n.sock"), &diag)
		if client != nil || err != nil {
			t.Fatalf("a client of an unknown user: %v, %v", client, err)
		}
		const line = "ataniq-witness: witness notices off: the user seat-notify is not a user of this host; the notice path stays not ready\n"
		if diag.String() != line {
			t.Fatalf("the log %q", diag.String())
		}
		// A rig built the way execute builds it has no sender, and the
		// policy stays refused.
		r := newNoticeRigAs(t, true, unknown)
		if r.g.notice != nil || r.n != nil {
			t.Fatal("a sender without the notifier's user")
		}
		if got := r.diag.String(); got != line {
			t.Fatalf("the log %q", got)
		}
		if strings.Contains(r.diag.String(), r.relay.path) {
			t.Error("the log names the socket")
		}
		r.claim(newSession(t))
		wantReason(t, r.setPolicy(true), cp.NoticeNotReady)
		r.wantNotice("not-ready")
		if frames, conns := r.relay.record(); len(frames) != 0 || conns != 0 {
			t.Fatalf("the notifier was reached: %d connections", conns)
		}
	})

	t.Run("NotifierUserIsTheUnits", func(t *testing.T) {
		unitUser := func(path string) string {
			t.Helper()
			b, err := os.ReadFile(path)
			must(t, err)
			var users []string
			for _, l := range strings.Split(string(b), "\n") {
				l = strings.TrimSpace(l)
				if strings.HasPrefix(l, "#") {
					continue
				}
				if v, ok := strings.CutPrefix(l, "User="); ok {
					users = append(users, v)
				}
			}
			if len(users) != 1 {
				t.Fatalf("%s names %d users", path, len(users))
			}
			return users[0]
		}
		notifier := unitUser("../../deploy/authority-host/notify/etc/systemd/system/ataniq-seat-notify.service")
		witness := unitUser("../../deploy/authority-host/witness/etc/systemd/system/ataniq-witness.service")
		if noticeUser != notifier {
			t.Errorf("noticeUser %q, the notifier unit runs as %q", noticeUser, notifier)
		}
		if noticeUser == witness {
			t.Error("the notifier's user is the witness's")
		}
	})

	t.Run("ConfigNoticeSocket", func(t *testing.T) {
		c, path := fixture(t)
		if _, _, err := loadConfig(path); err != nil {
			t.Fatalf("absent: %v", err)
		}
		if loaded, _, _ := loadConfig(path); loaded.NoticeSocket != "" {
			t.Fatal("a notice socket from nowhere")
		}
		for name, value := range map[string]string{
			"relative":         "seat-notify/notify.sock",
			"unclean":          "/run/seat-notify/../seat-notify/notify.sock",
			"root":             "/",
			"too long":         "/" + strings.Repeat("n", 110),
			"the state":        c.State,
			"inside the state": filepath.Join(c.State, "notify.sock"),
			"above the state":  filepath.Dir(c.State),
			"the seed":         c.Seed,
			"the guard":        guardDirectory,
			"inside the guard": filepath.Join(guardDirectory, "notify.sock"),
			"the owner socket": c.Socket,
			"in service_tls":   filepath.Join(c.ServiceTLS, "notify.sock"),
			"in owner_tls":     filepath.Join(c.OwnerTLS, "notify.sock"),
		} {
			bad := c
			bad.NoticeSocket = value
			writeConfig(t, path, bad)
			_, _, err := loadConfig(path)
			if !errors.Is(err, errConfig) || !strings.Contains(err.Error(), "invalid witness configuration") || !strings.Contains(err.Error(), "notice_socket") {
				t.Errorf("%s: %v", name, err)
			}
		}
		// check validates the member and never dials or looks at the socket.
		good := c
		good.NoticeSocket = "/nonexistent-wn-folder/notify.sock"
		writeConfig(t, path, good)
		call(t, path, "init", 0)
		if got := call(t, path, "check", 0); got != "witness check ok\n" {
			t.Fatal(got)
		}
	})
}
