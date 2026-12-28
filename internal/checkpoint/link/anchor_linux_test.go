package link

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"testing/cryptotest"
	"time"

	cp "ataniq/internal/checkpoint"
	"ataniq/internal/checkpoint/anchor"
	"ataniq/internal/checkpoint/link/internal/frame"
	"ataniq/internal/checkpoint/link/linktest"
	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbsig"
	"ataniq/internal/seatgate"
)

type anchorKey struct{ ed25519.PrivateKey }

func fixedKey(label string) anchorKey {
	seed := sha256.Sum256([]byte("anchor link fixture " + label))
	return anchorKey{ed25519.NewKeyFromSeed(seed[:])}
}
func (k anchorKey) KeyID() string { id, _ := rbsig.KeyID(public(k.PrivateKey)); return id }
func (k anchorKey) Sign(body []byte) (rbsig.EdSignature, error) {
	return rbsig.SignEd25519(k.PrivateKey, body)
}

// Each received poll gives the test one authenticated stream. Holding that
// stream open without sending a frame models a stuck peer after handshake.
type testPoll struct {
	conn    *tls.Conn
	release chan struct{}
}

func polledPeer(t *testing.T, id, witness seatgate.Identity) (Remote, <-chan testPoll) {
	t.Helper()
	polls := make(chan testPoll)
	r := serveNetwork(t, "pipe", func(l net.Listener) error {
		return serveListener(l, serverTLS(id, witness.Fingerprint()), 1, requestTimeout, homeAdmission(loopbackTrust()),
			func(ctx context.Context, conn *tls.Conn, m frame.Message) {
				if m.Kind != frame.Poll {
					return
				}
				p := testPoll{conn, make(chan struct{})}
				select {
				case polls <- p:
					select {
					case <-ctx.Done():
					case <-p.release:
					}
				case <-ctx.Done():
				}
			})
	})
	r.ServerPin = id.Fingerprint()
	return r, polls
}

// nextPoll waits longer than the witness may pause after a refused request,
// which is two seconds, and less than a stuck peer holds its connection.
func nextPoll(t *testing.T, polls <-chan testPoll) testPoll {
	t.Helper()
	select {
	case p := <-polls:
		return p
	case <-time.After(requestTimeout / 3):
		t.Fatal("other peer delayed the poll")
		return testPoll{}
	}
}
func (p testPoll) exchange(t *testing.T, m frame.Message) (frame.Message, error) {
	t.Helper()
	defer close(p.release)
	if m.Kind.Mutation() {
		rand.Read(m.Nonce[:])
	}
	must(t, p.conn.SetDeadline(time.Now().Add(2*time.Second)))
	must(t, m.WriteToStream(p.conn))
	return frame.ReadMessage(p.conn)
}

type testAnchorAdmin struct {
	cp.Administration
	store *anchor.Store
}

func (a testAnchorAdmin) AnchorEnroll(_ context.Context, pub ed25519.PublicKey) error {
	return a.store.Enroll(pub)
}
func (a testAnchorAdmin) AnchorStatus(_ context.Context, id string) (anchor.Status, error) {
	return a.store.Status(id)
}
func (a testAnchorAdmin) AnchorRetire(_ context.Context, id string) error { return a.store.Retire(id) }

func TestAnchorWitnessPollAndOwner(t *testing.T) {
	cryptotest.SetGlobalRandom(t, 29)
	authority, broker := fixedKey("authority"), fixedKey("broker")
	pin, pub := public(authority.PrivateKey), public(broker.PrivateKey)
	w, err := cp.NewMemory("witness", 7, authority.PrivateKey)
	must(t, err)
	dir := t.TempDir()
	must(t, os.Chmod(dir, 0700))
	store, err := anchor.Create(dir, anchor.Config{Epoch: 7, Authority: authority.PrivateKey})
	must(t, err)
	defer store.Close()
	wid, home, peer, ownerID := identity(t, "witness"), identity(t, "home"), identity(t, "anchor"), identity(t, "owner")
	h, homePolls := polledPeer(t, home, wid)
	s, err := NewServer(wid, pin, h, cp.Slot{Witness: "witness", Authority: "authority", Store: "store"})
	must(t, err)
	r, polls := polledPeer(t, peer, wid)
	r.WitnessPin, r.Epoch = pin, 7
	var proxy linktest.Proxy
	r = proxied(t, r, identity(t, "proxy"), wid, &proxy, true)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 2)
	go func() { done <- s.Poll(ctx, memoryWitness{w}) }()
	go func() { done <- s.PollAnchor(ctx, r, 25*time.Millisecond, 7, store) }()
	defer func() {
		cancel()
		for range 2 {
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Error(err)
				}
			case <-time.After(2 * time.Second):
				t.Error("poll did not stop")
			}
		}
	}()
	held := nextPoll(t, polls)
	// Keep the authenticated anchor connection open through two home polls.
	hp := nextPoll(t, homePolls)
	must(t, frame.New(frame.Idle).WriteToStream(hp.conn))
	close(hp.release)
	hp = nextPoll(t, homePolls)
	// Now leave the home waiting while the anchor and owner exchange requests.
	defer close(hp.release)
	adminRemote := testOwner(t, s, w, testAnchorAdmin{w.Administration(), store}, ownerID.Fingerprint())
	adminRemote.ServerPin, adminRemote.WitnessPin, adminRemote.Epoch = wid.Fingerprint(), pin, 7
	ad, err := adminRemote.Administration(ownerID)
	must(t, err)
	owner := ad.(AnchorAdministration)
	must(t, owner.AnchorEnroll(ctx, pub))
	if err := owner.AnchorEnroll(ctx, pub); !errors.Is(err, cp.ErrStale) {
		t.Fatal("duplicate enroll", err)
	}
	record := anchor.Record{Epoch: 7, Generation: 2, Mark: anchor.Mark{Seq: 3, Head: rbjson.ByteDigest([]byte("head"))}, Time: "2026-01-02T03:04:05Z"}
	wire, err := anchor.SignRecord(broker, record)
	must(t, err)
	advance := frame.New(frame.AnchorAdvance, wire)
	proxy.DropNextReply()
	if _, err := held.exchange(t, advance); err == nil {
		t.Fatal("proxy delivered dropped receipt")
	}
	st, err := owner.AnchorStatus(ctx, broker.KeyID())
	must(t, err)
	if st.Mark != record.Mark || st.Count != 1 {
		t.Fatal("lost reply must follow commit", st)
	}
	answer := func(m frame.Message) []byte {
		t.Helper()
		resp, err := nextPoll(t, polls).exchange(t, m)
		must(t, err)
		if resp.Kind != frame.AnchorAnswer {
			t.Fatal(resp.Kind)
		}
		return resp.Fields[0]
	}
	got := answer(advance)
	a, err := anchor.VerifyAdvance(pin, 7, wire, got)
	must(t, err)
	if a.StoreSeq != 2 || !bytes.Equal(got, answer(advance)) {
		t.Fatal("repeat changed receipt", a)
	}
	nonce := anchor.Challenge{4}
	sig := ed25519.Sign(broker.PrivateKey, AnchorReadBody(pin, pub, 7, nonce))
	read := frame.New(frame.AnchorRead, pub, nonce[:], sig)
	b := answer(read)
	rec, reason, err := anchor.VerifyRead(pin, pub, 7, nonce, b)
	must(t, err)
	if reason != "" || rec == nil || rec.Mark != record.Mark {
		t.Fatal("read did not return held mark")
	}
	if _, _, err := anchor.VerifyRead(pin, pub, 7, anchor.Challenge{5}, b); err == nil {
		t.Fatal("accepted another challenge")
	}
	read.Fields[2] = ed25519.Sign(authority.PrivateKey, AnchorReadBody(pin, pub, 7, nonce))
	if _, err := nextPoll(t, polls).exchange(t, read); err == nil {
		t.Fatal("accepted another signer")
	}
	epoch := binary.BigEndian.AppendUint64(nil, 7)
	for _, m := range []frame.Message{frame.New(frame.OwnerAnchorEnroll, epoch, pub), frame.New(frame.OwnerAnchorStatus, epoch, []byte(broker.KeyID()), nonce[:]), frame.New(frame.OwnerAnchorRetire, epoch, []byte(broker.KeyID()))} {
		if _, err := nextPoll(t, polls).exchange(t, m); err == nil {
			t.Fatalf("anchor peer accepted owner kind %d", m.Kind)
		}
		if _, err := s.dispatch(ctx, memoryWitness{w}, nil, w, m); !errors.Is(err, cp.ErrRefused) {
			t.Fatal("home accepted owner command", m.Kind, err)
		}
	}
	must(t, owner.AnchorRetire(ctx, broker.KeyID()))
	a, err = anchor.VerifyAdvance(pin, 7, wire, answer(advance))
	must(t, err)
	if a.Reason != anchor.UnknownKey {
		t.Fatal("retired slot", a.Reason)
	}
}

func TestAnchorPeerServesOneRequestToPinnedWitness(t *testing.T) {
	cryptotest.SetGlobalRandom(t, 53)
	relay, witness := identity(t, "relay"), identity(t, "witness")
	var taken atomic.Int32
	delivered := make(chan []byte, 1)
	remote := serveNetwork(t, "pipe", func(l net.Listener) error {
		return ServeAnchorPeer(l, relay, witness.Fingerprint(), func() (AnchorRequest, func([]byte)) {
			taken.Add(1)
			return NewAnchorAdvance([]byte("signed bytes")), func(b []byte) { delivered <- b }
		})
	})
	poll, err := frame.New(frame.Poll).Marshal()
	must(t, err)
	for _, id := range []seatgate.Identity{identity(t, "other"), witness} {
		tr := transport{Remote: remote, tls: clientTLS(relay.Fingerprint(), id)}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		c, err := tr.connect(ctx)
		cancel()
		if err != nil {
			if id.Fingerprint() == witness.Fingerprint() {
				t.Fatal(err)
			}
			continue
		}
		defer c.NetConn().Close()
		must(t, c.SetDeadline(time.Now().Add(time.Second)))
		m, werr, rerr := sendFirst(c, poll, true)
		if id.Fingerprint() != witness.Fingerprint() {
			if werr == nil && rerr == nil {
				t.Fatal("untrusted witness received a response")
			}
			continue
		}
		must(t, werr)
		must(t, rerr)
		if m.Kind != frame.AnchorAdvance {
			t.Fatalf("poll returned kind %d", m.Kind)
		}
		must(t, frame.New(frame.AnchorAnswer, []byte("answer")).WriteToStream(c))
		if _, err := frame.ReadMessage(c); err == nil || os.IsTimeout(err) {
			t.Fatalf("poll connection remained open: %v", err)
		}
	}
	if taken.Load() != 1 {
		t.Fatalf("took %d requests", taken.Load())
	}
	select {
	case answer := <-delivered:
		if string(answer) != "answer" {
			t.Fatalf("wrong answer %q", answer)
		}
	default:
		t.Fatal("missing answer")
	}
}
