package link

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/assignment"
	cp "ataniq/internal/checkpoint"
	"ataniq/internal/checkpoint/link/internal/frame"
	"ataniq/internal/seatgate"
)

func key(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}
func public(k ed25519.PrivateKey) ed25519.PublicKey { return k.Public().(ed25519.PublicKey) }
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type fixture struct {
	w             *cp.Memory
	pin           ed25519.PublicKey
	s             *Server
	id            seatgate.Identity
	home, session ed25519.PrivateKey
	slot          cp.Slot
}

func newFixture(t *testing.T, name string) *fixture {
	t.Helper()
	k := key(t)
	w, err := cp.NewMemory(name, 1, k)
	must(t, err)
	id := identity(t, "authority")
	slot := cp.Slot{Witness: name, Authority: name, Store: name}
	s, err := NewServer(id, public(k), Remote{Address: "localhost:1", ServerPin: id.Fingerprint()}, slot)
	must(t, err)
	f := &fixture{w, public(k), s, id, key(t), key(t), slot}
	must(t, w.Grant(f.slot, public(f.home), true))
	return f
}
func (f *fixture) endpoint(e Remote) Remote {
	e.ServerPin = f.id.Fingerprint()
	e.WitnessPin = f.pin
	e.Epoch = 1
	return e
}
func (f *fixture) listener(t *testing.T) (*Endpoint, Remote) {
	id := identity(t, "home")
	e := endpointFor(t, id, f.id, f)
	r := f.endpoint(serve(t, e.Serve))
	r.ServerPin = id.Fingerprint()
	return e, r
}
func (f *fixture) serve(t *testing.T) *Endpoint {
	e, r := f.listener(t)
	startPolling(t, f.s, r, memoryWitness{f.w})
	return e
}
func (f *fixture) enroll(t *testing.T, a cp.Administration) cp.State {
	t.Helper()
	hID, err := cp.KeyID(public(f.home))
	must(t, err)
	h := assignment.Header{Schema: 1, Authority: f.slot.Authority, Store: f.slot.Store, Incarnation: f.slot.Store, LedgerID: f.slot.Store, KeyID: hID}
	raw, err := h.Bytes()
	must(t, err)
	q := cp.Enrollment{ID: cp.ID{1}, Slot: f.slot, HeaderBytes: raw, HomePublicKey: public(f.home)}
	q.ProofOfPossession, err = cp.ProveEnrollment(f.home, q)
	must(t, err)
	r, err := a.Enroll(t.Context(), q)
	must(t, err)
	ack, err := cp.VerifyReceipt(f.pin, r)
	must(t, err)
	return ack.State
}

func TestPinAndDowngrade(t *testing.T) {
	f := newFixture(t, "witness")
	_, e := f.listener(t)
	t.Run("wrong pinned server", func(t *testing.T) {
		bad := e
		bad.ServerPin = identity(t, "other").Fingerprint()
		calls := 0
		bad.DialContext = func(ctx context.Context, n, a string) (net.Conn, error) { calls++; return e.DialContext(ctx, n, a) }
		tr, err := bad.transport(f.id)
		must(t, err)
		_, err = tr.connect(t.Context())
		if !errors.Is(err, cp.ErrRefused) || calls != 1 {
			t.Fatalf("pin mismatch: calls %d, err %v", calls, err)
		}
	})
	for _, tc := range []struct {
		name    string
		version uint16
		alpn    string
	}{
		{"TLS 1.2", tls.VersionTLS12, ALPN}, {"seat ALPN", tls.VersionTLS13, seatgate.ALPN}, {"missing ALPN", tls.VersionTLS13, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := e.DialContext(t.Context(), e.Network, e.Address)
			must(t, err)
			defer raw.Close()
			raw.SetDeadline(time.Now().Add(2 * time.Second))
			cfg := clientTLS(e.ServerPin, f.id)
			cfg.MinVersion = tc.version
			cfg.MaxVersion = tc.version
			cfg.VerifyConnection = nil // model a peer willing to downgrade
			cfg.NextProtos = nil
			if tc.alpn != "" {
				cfg.NextProtos = []string{tc.alpn}
			}
			c := tls.Client(raw, cfg)
			if err := c.Handshake(); err == nil {
				// Even a refused application call would prove that the
				// downgraded handshake reached checkpoint dispatch.
				if frame.New(frame.Release, nil).WriteToStream(c) == nil {
					if _, err := frame.ReadMessage(c); err == nil {
						t.Fatal("downgrade reached the application")
					}
				}
			}
		})
	}
}
func TestMalformedAndSlowFramesClose(t *testing.T) {
	f := newFixture(t, "witness")
	f.s.timeout = 75 * time.Millisecond
	e := f.endpoint(testOwner(t, f.s, f.w, f.w.Administration(), f.id.Fingerprint()))
	tr, err := e.transport(f.id)
	must(t, err)
	for _, tc := range []struct {
		name  string
		input []byte
	}{
		{"oversize", binary.BigEndian.AppendUint32(nil, cp.MaxFrame+1)},
		{"unknown version", []byte{0, 0, 0, 2, 1, byte(frame.Granted)}},
		{"partial prefix", []byte{0}},
		{"partial payload", []byte{0, 0, 0, 16, 1}},
		{"response as request", []byte{0, 0, 0, 2, 2, byte(frame.Idle)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := tr.connect(t.Context())
			must(t, err)
			defer c.NetConn().Close()
			c.SetDeadline(time.Now().Add(2 * time.Second))
			_, err = c.Write(tc.input)
			must(t, err)
			_, err = c.Read(make([]byte, 1))
			var timeout net.Error
			if err == nil || errors.As(err, &timeout) && timeout.Timeout() {
				t.Fatalf("peer did not close: %v", err)
			}
		})
	}
}

type pausedOwnerRead struct {
	cp.Administration
	entered, resume chan struct{}
}

func (a pausedOwnerRead) Read(ctx context.Context, q cp.ReadRequest) (cp.View, error) {
	close(a.entered)
	<-a.resume
	return a.Administration.Read(ctx, q)
}

func TestConnectionCap(t *testing.T) {
	f := newFixture(t, "witness")
	f.s.ownerCapacity = 1
	backend := pausedOwnerRead{f.w.Administration(), make(chan struct{}), make(chan struct{})}
	f.enroll(t, backend.Administration)
	e := f.endpoint(testOwner(t, f.s, f.w, backend, f.id.Fingerprint()))
	owner, err := e.Administration(f.id)
	must(t, err)
	// Backend entry proves the server holds the slot, and pausing the read
	// keeps it occupied until the excess connection has closed.
	finished := make(chan error, 1)
	go func() {
		_, err := owner.Read(t.Context(), cp.ReadRequest{Slot: f.slot, Challenge: cp.ID{1}})
		finished <- err
	}()
	defer close(backend.resume)
	select {
	case <-backend.entered:
	case err := <-finished:
		t.Fatalf("first read ended before reaching the backend: %v", err)
	}

	tr, err := e.transport(f.id)
	must(t, err)
	c, err := tr.connect(t.Context())
	must(t, err)
	defer c.NetConn().Close()
	// An admitted connection would receive a reply to this full frame, even
	// when the backend refuses status. A rejected peer may race the write.
	challenge := cp.ID{2}
	err = frame.New(frame.OwnerStatus, challenge[:]).WriteToStream(c)
	if err != nil && !errors.Is(err, io.ErrClosedPipe) && !errors.Is(err, syscall.EPIPE) && !errors.Is(err, syscall.ECONNRESET) {
		t.Fatalf("excess connection write: %v", err)
	}
	if n, err := c.Read(make([]byte, 1)); n != 0 || (!errors.Is(err, io.EOF) && !errors.Is(err, syscall.ECONNRESET)) {
		t.Fatalf("excess connection read (%d, %v), want peer close", n, err)
	}
	backend.resume <- struct{}{}
	must(t, <-finished)
}

func TestReadAuthenticationAndOwnerIsolation(t *testing.T) {
	f := newFixture(t, "witness")
	e := f.serve(t)
	f.enroll(t, f.w.Administration())
	c, err := e.Connect(t.Context(), f.slot, f.home, f.session)
	must(t, err)
	home := c.(*client)
	q := cp.ReadRequest{Slot: f.slot, Challenge: cp.ID{3}}
	m, err := home.signedRead(frame.Read, q)
	must(t, err)
	q.ReceiptID = cp.ID{1}
	m.Fields[0], err = readBody(q, home.wid, "read", 0)
	must(t, err)
	_, err = home.exchange(t.Context(), m)
	if !errors.Is(err, cp.ErrRefused) {
		t.Fatalf("changed receipt ID: %v", err)
	}
	for _, k := range []frame.Kind{frame.OwnerRead, frame.Enroll, frame.Release, frame.Retire} {
		req := frame.New(k, []byte("{}"))
		if k == frame.Enroll {
			req.Fields = append(req.Fields, nil)
		}
		_, err = home.exchange(t.Context(), req)
		if !errors.Is(err, cp.ErrRefused) {
			t.Fatalf("owner operation %v on home endpoint: %v", k, err)
		}
	}
	ownerID := identity(t, "owner")
	ownerRead := frame.New(frame.OwnerRead, m.Fields[0])
	peers := []struct {
		name  string
		id    seatgate.Identity
		alert tls.AlertError
	}{
		{"missing certificate", seatgate.Identity{}, 116},       // certificate_required
		{"untrusted certificate", identity(t, "untrusted"), 42}, // bad_certificate
	}
	ready := func(t *testing.T, oe Remote) {
		t.Helper()
		tr, err := oe.transport(ownerID)
		must(t, err)
		_, err = tr.read(t.Context(), q, ownerRead)
		must(t, err)
	}
	checkRefusal := func(t *testing.T, tr transport) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		_, err := tr.exchange(ctx, ownerRead)
		if !errors.Is(err, cp.ErrRefused) || errors.Is(err, cp.ErrUnavailable) {
			t.Fatalf("owner read: want refusal, got %v", err)
		}
	}
	t.Run("owner listener", func(t *testing.T) {
		oe := f.endpoint(testOwner(t, f.s, f.w, f.w.Administration(), ownerID.Fingerprint()))
		ready(t, oe)
		for _, peer := range peers {
			t.Run(peer.name, func(t *testing.T) {
				tr, err := oe.transport(peer.id)
				must(t, err)
				t.Run("exchange", func(t *testing.T) { checkRefusal(t, tr) })
				ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
				defer cancel()
				raw, err := oe.DialContext(ctx, oe.Network, oe.Address)
				must(t, err)
				defer raw.Close()
				deadline, _ := ctx.Deadline()
				must(t, raw.SetDeadline(deadline))
				conn := tls.Client(raw, tr.tls)
				err = conn.HandshakeContext(ctx)
				if err == nil {
					// TLS 1.3 can deliver the certificate alert after
					// the client handshake. Read it before writing.
					_, err = conn.Read(make([]byte, 1))
				}
				var op *net.OpError
				if !errors.As(err, &op) || op.Op != "remote error" || op.Err.Error() != peer.alert.Error() {
					t.Fatalf("want peer alert %v, got %v", peer.alert, err)
				}
			})
		}
	})
	t.Run("owner read exchange", func(t *testing.T) {
		// On net.Pipe the server's alert write completes only when the
		// client reads it, even if its own write is still blocked.
		oe := f.endpoint(serveNetwork(t, "pipe", func(l net.Listener) error {
			return f.s.serveOwner(l, f.w.Administration(), f.w, ownerID.Fingerprint(), func(net.Conn) func() { return func() {} })
		}))
		ready(t, oe)
		for _, peer := range peers {
			t.Run(peer.name, func(t *testing.T) {
				tr, err := oe.transport(peer.id)
				must(t, err)
				checkRefusal(t, tr)
			})
		}
	})
}

func TestRatesAcrossConnections(t *testing.T) {
	f := newFixture(t, "witness")
	e := f.serve(t)
	state := f.enroll(t, f.w.Administration())
	c, err := e.Connect(t.Context(), f.slot, f.home, f.session)
	must(t, err)
	q := cp.ReadRequest{Slot: f.slot}
	for i := 1; i < 60; i++ {
		q.Challenge[0] = byte(i)
		_, err = c.Read(t.Context(), q)
		must(t, err)
	}
	q.Challenge[0]++
	if _, err := c.Read(t.Context(), q); !errors.Is(err, cp.ErrUnavailable) {
		t.Fatalf("read limit: %v", err)
	}
	_, err = c.Claim(t.Context(), cp.Claim{Mutation: cp.Mutation{ID: cp.ID{2}, Expected: state}, NewSessionPublicKey: public(f.session)})
	if !errors.Is(err, cp.ErrUnavailable) {
		t.Fatalf("mutation exceeded shared allowance: %v", err)
	}
	_, err = e.Connect(t.Context(), f.slot, f.home, key(t))
	if !errors.Is(err, cp.ErrUnavailable) {
		t.Fatalf("grant check exceeded shared allowance: %v", err)
	}
	q.ReceiptID = cp.ID{1}
	v, err := c.Read(t.Context(), q)
	must(t, err)
	if v.Prior == nil {
		t.Fatal("missing recovery receipt")
	}
	for range 59 {
		_, err = c.Read(t.Context(), q)
		must(t, err)
	}
	if _, err = c.Read(t.Context(), q); !errors.Is(err, cp.ErrUnavailable) {
		t.Fatalf("recovery allowance: %v", err)
	}
}

type unavailableReader struct{ cp.Administration }

func (a unavailableReader) Read(ctx context.Context, q cp.ReadRequest) (cp.View, error) {
	v, _ := a.Administration.Read(ctx, q)
	return v, cp.ErrUnavailable
}

func TestReadFailureWithReadyEvidence(t *testing.T) {
	f := newFixture(t, "witness")
	f.enroll(t, f.w.Administration())
	id := identity(t, "owner")
	e := f.endpoint(testOwner(t, f.s, f.w, unavailableReader{f.w.Administration()}, id.Fingerprint()))
	a, err := e.Administration(id)
	must(t, err)
	q := cp.ReadRequest{Slot: f.slot, Challenge: cp.ID{1}, ReceiptID: cp.ID{1}}
	v, err := a.Read(t.Context(), q)
	if !errors.Is(err, cp.ErrUnavailable) || errors.Is(err, ErrInhibited) || len(v.Fresh.Body) != 0 {
		t.Fatalf("backend failure returned an admissible view: %v", err)
	}
	f.w.Inhibit(true)
	q.Challenge = cp.ID{2}
	v, err = a.Read(t.Context(), q)
	if !errors.Is(err, ErrInhibited) || !errors.Is(err, cp.ErrUnavailable) || !errors.Is(cp.VerifyView(f.pin, q, v), cp.ErrUnavailable) || v.Prior == nil {
		t.Fatalf("missing signed inhibited evidence: %v", err)
	}
}

type waitingWitness struct {
	memoryWitness
	received, release chan struct{}
}

func (w waitingWitness) RawSubmit(ctx context.Context, slot cp.Slot, h ed25519.PublicKey, op string, b, hs, ss []byte) (cp.Receipt, error) {
	r, err := w.Memory.RawSubmit(ctx, slot, h, op, b, hs, ss)
	close(w.received)
	select {
	case <-w.release:
	case <-ctx.Done():
	}
	return r, err
}

func TestCancelAfterCommit(t *testing.T) {
	f := newFixture(t, "witness")
	w := waitingWitness{memoryWitness{f.w}, make(chan struct{}), make(chan struct{})}
	e, r := f.listener(t)
	startPolling(t, f.s, r, w)
	s := f.enroll(t, f.w.Administration())
	c, err := e.Connect(t.Context(), f.slot, f.home, f.session)
	must(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	q := cp.Claim{Mutation: cp.Mutation{ID: cp.ID{2}, Expected: s}, NewSessionPublicKey: public(f.session)}
	done := make(chan error, 1)
	go func() { _, err := c.Claim(ctx, q); done <- err }()
	select {
	case <-w.received:
	case <-time.After(3 * time.Second):
		t.Fatal("request did not reach witness")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, cp.ErrUnknownOutcome) || !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel after send: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not interrupt response read")
	}
	close(w.release)
	v, err := c.Read(t.Context(), cp.ReadRequest{Slot: f.slot, Challenge: cp.ID{3}, ReceiptID: q.ID})
	must(t, err)
	if v.Prior == nil || v.Current.Revision != 2 {
		t.Fatal("could not recover cancelled claim")
	}
}

func TestReconnectAfterRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, "witness")
		home := identity(t, "home")
		e := endpointFor(t, home, f.id, f)
		r := serveNetwork(t, "pipe", e.Serve)
		r.ServerPin = home.Fingerprint()
		stop := startPolling(t, f.s, r, memoryWitness{f.w})
		f.enroll(t, f.w.Administration())
		c, err := e.Connect(t.Context(), f.slot, f.home, f.session)
		must(t, err)
		stop()
		// Poll has returned, but the home may still be handling its last
		// poll. Let that worker finish before offering a new request.
		synctest.Wait()

		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		read := make(chan error, 1)
		go func() {
			_, err := c.Read(ctx, cp.ReadRequest{Slot: f.slot, Challenge: cp.ID{3}, ReceiptID: cp.ID{1}})
			read <- err
		}()
		synctest.Wait()
		select {
		case err := <-read:
			t.Fatalf("read returned before the witness restarted: %v", err)
		default:
		}
		restarted, err := NewServer(f.id, f.pin, r, f.slot)
		must(t, err)
		startPolling(t, restarted, r, memoryWitness{f.w})
		must(t, <-read)
	})
}

// handPolled is an enrolled home whose witness has stopped. A test plays every
// later poll by hand and so chooses what becomes of the request it takes. It
// lives in a synctest bubble.
type handPolled struct {
	*fixture
	e     *Endpoint
	r     Remote
	l     net.Listener
	c     cp.Client
	state cp.State
}

func newHandPolled(t *testing.T) *handPolled {
	t.Helper()
	f := newFixture(t, "witness")
	home := identity(t, "home")
	p := &handPolled{fixture: f, e: endpointFor(t, home, f.id, f)}
	listener := make(chan net.Listener, 1)
	p.r = serveNetwork(t, "pipe", func(l net.Listener) error { listener <- l; return p.e.Serve(l) })
	p.l = <-listener
	p.r.ServerPin = home.Fingerprint()
	stop := startPolling(t, f.s, p.r, memoryWitness{f.w})
	p.state = f.enroll(t, f.w.Administration())
	var err error
	p.c, err = p.e.Connect(t.Context(), f.slot, f.home, f.session)
	must(t, err)
	stop()
	return p
}

// poll sends one poll and returns the bytes of the request it was given, or
// nil when the home was idle. With no answer it plays a stale witness: it
// takes the request and closes the connection.
func (p *handPolled) poll(t *testing.T, answer pollReply) []byte {
	t.Helper()
	synctest.Wait() // for the home to finish the last poll and offer its call
	var request []byte
	_, err := p.s.pollOnce(t.Context(), transport{Remote: p.r, tls: clientTLS(p.r.ServerPin, p.id)}, func(ctx context.Context, conn *tls.Conn, m frame.Message) error {
		var err error
		if request, err = m.Marshal(); err == nil && answer != nil {
			_ = answer(ctx, conn, m)
		}
		return err
	})
	must(t, err)
	synctest.Wait()
	return request
}

// answer is what a running witness does with a request.
func (p *handPolled) answer(ctx context.Context, conn *tls.Conn, m frame.Message) error {
	w := memoryWitness{p.w}
	return p.s.reply(ctx, conn, w, nil, w, m)
}

// call starts a call of the home and gives its error when it returns.
func call(f func() error) <-chan error {
	done := make(chan error, 1)
	go func() { done <- f() }()
	return done
}
func (p *handPolled) read(ctx context.Context, receipt cp.ID) <-chan error {
	return call(func() error {
		_, err := p.c.Read(ctx, cp.ReadRequest{Slot: p.slot, Challenge: cp.ID{3}, ReceiptID: receipt})
		return err
	})
}
func waiting(t *testing.T, done <-chan error) {
	t.Helper()
	synctest.Wait()
	select {
	case err := <-done:
		t.Fatalf("the call returned: %v", err)
	default:
	}
}

// returned gives the error of a call that has returned by now. To receive from
// done would let the bubble's clock run on to the deadline of a call that was
// offered again.
func returned(t *testing.T, done <-chan error) error {
	t.Helper()
	synctest.Wait()
	select {
	case err := <-done:
		return err
	default:
		t.Fatal("the call still waits for a poll")
		return nil
	}
}

// finalRead checks a read that ended with no view: its error is the plain
// ErrUnavailable, and the home offers it to no further poll.
func (p *handPolled) finalRead(t *testing.T, done <-chan error) {
	t.Helper()
	err := returned(t, done)
	if !errors.Is(err, cp.ErrUnavailable) {
		t.Fatalf("want ErrUnavailable, got %v", err)
	}
	if errors.As(err, new(unanswered)) {
		t.Fatal("the marker left the queue")
	}
	if p.poll(t, nil) != nil {
		t.Fatal("the read was offered again")
	}
}

func TestReadSurvivesAStalePoll(t *testing.T) {
	halfFrame := func(_ context.Context, conn *tls.Conn, _ frame.Message) error {
		_, err := conn.Write([]byte{0, 0, 0, 9, 2})
		return err
	}
	for _, tc := range []struct {
		name  string
		stale pollReply
		start func(*testing.T, *handPolled) <-chan error
	}{
		{"current read", nil, func(t *testing.T, p *handPolled) <-chan error { return p.read(t.Context(), cp.ID{}) }},
		{"recovery read", nil, func(t *testing.T, p *handPolled) <-chan error { return p.read(t.Context(), cp.ID{1}) }},
		{"grant check", nil, func(t *testing.T, p *handPolled) <-chan error {
			return call(func() error { _, err := p.e.Connect(t.Context(), p.slot, p.home, p.session); return err })
		}},
		{"half a frame", halfFrame, func(t *testing.T, p *handPolled) <-chan error { return p.read(t.Context(), cp.ID{}) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newHandPolled(t)
				done := tc.start(t, p)
				if p.poll(t, tc.stale) == nil {
					t.Fatal("the stale poll got no request")
				}
				waiting(t, done)
				restarted, err := NewServer(p.id, p.pin, p.r, p.slot)
				must(t, err)
				startPolling(t, restarted, p.r, memoryWitness{p.w})
				must(t, <-done)
			})
		})
	}
}

func TestReadGivesUpAfterTwoStalePolls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newHandPolled(t)
		done := p.read(t.Context(), cp.ID{})
		first := p.poll(t, nil)
		waiting(t, done)
		second := p.poll(t, nil)
		if first == nil || !bytes.Equal(first, second) {
			t.Fatalf("the second offer changed the request:\n%x\n%x", first, second)
		}
		p.finalRead(t, done)
	})
}

func TestMutationIsNotOfferedAgain(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(context.Context, *handPolled) error
	}{
		{"claim", func(ctx context.Context, p *handPolled) error {
			_, err := p.c.Claim(ctx, cp.Claim{Mutation: cp.Mutation{ID: cp.ID{2}, Expected: p.state}, NewSessionPublicKey: public(p.session)})
			return err
		}},
		{"settle on the recovery lane", func(ctx context.Context, p *handPolled) error {
			_, err := p.c.Settle(ctx, 1, p.slot, cp.ID{2})
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newHandPolled(t)
				done := call(func() error { return tc.mutate(t.Context(), p) })
				if p.poll(t, nil) == nil {
					t.Fatal("the stale poll got no request")
				}
				if err := returned(t, done); !errors.Is(err, cp.ErrUnknownOutcome) {
					t.Fatalf("mutation given to a stale poll: %v", err)
				}
				if p.poll(t, nil) != nil {
					t.Fatal("the mutation was offered again")
				}
			})
		})
	}
	// The queue checks the kind itself, whatever a result says.
	t.Run("marked result", func(t *testing.T) {
		kinds := 0
		for k := frame.Kind(1); k <= frame.AnchorStatus; k++ {
			if !k.Mutation() {
				continue
			}
			kinds++
			q := requestQueue{calls: make(chan pendingCall), closed: make(chan struct{})}
			done := call(func() error { _, err := q.exchange(t.Context(), k, nil, false); return err })
			(<-q.calls).result <- callResult{err: unanswered{cp.ErrUnknownOutcome}}
			select {
			case err := <-done:
				if err != cp.ErrUnknownOutcome {
					t.Fatalf("kind %d: %v", k, err)
				}
			case <-q.calls:
				t.Fatalf("kind %d was offered again", k)
			}
		}
		if kinds == 0 {
			t.Fatal("no mutation kind was tried")
		}
	})
}

func TestAnsweredReadIsNotOfferedAgain(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer func(*testing.T, *handPolled) pollReply
	}{
		{"signed failure", func(_ *testing.T, p *handPolled) pollReply {
			for p.s.limits.allow(false, ordinary) {
			}
			return p.answer
		}},
		{"unsigned failure", func(*testing.T, *handPolled) pollReply {
			return func(_ context.Context, conn *tls.Conn, _ frame.Message) error {
				return frame.New(frame.Failure, []byte("unavailable"), nil).WriteToStream(conn)
			}
		}},
		{"another kind", func(*testing.T, *handPolled) pollReply {
			return func(_ context.Context, conn *tls.Conn, _ frame.Message) error {
				return frame.New(frame.Receipt, nil, nil).WriteToStream(conn)
			}
		}},
		{"no valid frame", func(*testing.T, *handPolled) pollReply {
			return func(_ context.Context, conn *tls.Conn, _ frame.Message) error {
				_, err := conn.Write([]byte{0, 0, 0, 2, 1, byte(frame.View)})
				return err
			}
		}},
		{"first frame and a close", func(t *testing.T, p *handPolled) pollReply {
			return func(ctx context.Context, conn *tls.Conn, m frame.Message) error {
				w := memoryWitness{p.w}
				replies, err := p.s.dispatch(ctx, w, nil, w, m)
				if err != nil {
					t.Errorf("dispatch: %v", err)
					return err
				}
				return replies[0].WriteToStream(conn)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newHandPolled(t)
				done := p.read(t.Context(), cp.ID{})
				if p.poll(t, tc.answer(t, p)) == nil {
					t.Fatal("the poll got no request")
				}
				p.finalRead(t, done)
			})
		})
	}
}

func TestReadCancelledWhileOfferedAgain(t *testing.T) {
	cancelled := func(t *testing.T, p *handPolled, done <-chan error, start time.Time) {
		t.Helper()
		err := <-done
		if !errors.Is(err, context.Canceled) || !errors.Is(err, cp.ErrUnavailable) {
			t.Fatalf("cancelled read: %v", err)
		}
		if waited := time.Since(start); waited != 0 {
			t.Fatalf("the cancelled read returned after %v", waited)
		}
		if p.poll(t, nil) != nil {
			t.Fatal("the cancelled read was offered again")
		}
	}
	t.Run("second wait", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			p := newHandPolled(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := p.read(ctx, cp.ID{})
			p.poll(t, nil)
			waiting(t, done)
			start := time.Now()
			cancel()
			cancelled(t, p, done, start)
		})
	})
	t.Run("first exchange", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			p := newHandPolled(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := p.read(ctx, cp.ID{})
			start := time.Now()
			p.poll(t, func(context.Context, *tls.Conn, frame.Message) error {
				cancel()
				synctest.Wait()
				return nil
			})
			cancelled(t, p, done, start)
		})
	})
}

func TestServeEndsWhileReadIsOfferedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newHandPolled(t)
		done := p.read(t.Context(), cp.ID{})
		p.poll(t, nil)
		waiting(t, done)
		start := time.Now()
		p.l.Close()
		if err := <-done; !errors.Is(err, cp.ErrUnavailable) {
			t.Fatalf("read after the listener closed: %v", err)
		}
		if waited := time.Since(start); waited != 0 {
			t.Fatalf("the read returned %v after the listener closed", waited)
		}
	})
}

func TestReadOfferedAgainKeepsItsLane(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newHandPolled(t)
		done := p.read(t.Context(), cp.ID{})
		first := p.poll(t, nil)
		waiting(t, done)
		if err := <-p.read(t.Context(), cp.ID{}); !errors.Is(err, cp.ErrBusy) {
			t.Fatalf("a second call of the lane: %v", err)
		}
		recovered := p.read(t.Context(), cp.ID{1})
		if request := p.poll(t, p.answer); request == nil || bytes.Equal(request, first) {
			t.Fatal("the recovery read was not served first")
		}
		must(t, <-recovered)
		waiting(t, done)
		if request := p.poll(t, p.answer); !bytes.Equal(request, first) {
			t.Fatal("the read was not offered again after the recovery read")
		}
		must(t, <-done)
		next := p.read(t.Context(), cp.ID{})
		if p.poll(t, p.answer) == nil {
			t.Fatal("the lane was not released")
		}
		must(t, <-next)
	})
}

func TestEscapedIdentifiersFit(t *testing.T) {
	f := newFixture(t, strings.Repeat("<", assignment.MaxReferenceBytes))
	e := f.serve(t)
	ownerID := identity(t, "owner")
	oe := f.endpoint(testOwner(t, f.s, f.w, f.w.Administration(), ownerID.Fingerprint()))
	a, err := oe.Administration(ownerID)
	must(t, err)
	s := f.enroll(t, a)
	c, err := e.Connect(t.Context(), f.slot, f.home, f.session)
	must(t, err)
	r, err := c.Claim(t.Context(), cp.Claim{Mutation: cp.Mutation{ID: cp.ID{2}, Expected: s}, NewSessionPublicKey: public(f.session)})
	must(t, err)
	ack, err := cp.VerifyReceipt(f.pin, r)
	must(t, err)
	next := ack.State.Head
	next.Sequence++
	next.Digest = strings.Repeat("b", 64)
	r, err = c.Advance(t.Context(), cp.Advance{Mutation: cp.Mutation{ID: cp.ID{3}, Expected: ack.State}, Next: next})
	must(t, err)
	v, err := c.Read(t.Context(), cp.ReadRequest{Slot: f.slot, Challenge: cp.ID{4}, ReceiptID: cp.ID{3}})
	must(t, err)
	if v.Prior == nil || !bytes.Equal(v.Prior.Body, r.Body) {
		t.Fatal("large reply lost its historical receipt")
	}
}
