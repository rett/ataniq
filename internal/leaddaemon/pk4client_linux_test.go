package leaddaemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/leadholder/wire"
)

// The PK-4 client against wire's holder halves, over net.Pipe connections
// handed out by a test dial function: no socket file, no listener, no network.

const pk4Prestart = "../leadholder/wire/testdata/prestart/"

func pk4Fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(pk4Prestart + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// pk4Vector is the part of auth-vector-v3.json the tests read.
type pk4Vector struct {
	Secret      string             `json:"secret"`
	DaemonNonce string             `json:"daemon_nonce"`
	HolderNonce string             `json:"holder_nonce"`
	Binding     wire.LaunchBinding `json:"binding"`
}

func pk4ReadVector(t *testing.T) (secret, daemonNonce []byte, v pk4Vector) {
	t.Helper()
	if err := json.Unmarshal(pk4Fixture(t, "auth-vector-v3.json"), &v); err != nil {
		t.Fatal(err)
	}
	secret, err := hex.DecodeString(v.Secret)
	if err != nil {
		t.Fatal(err)
	}
	daemonNonce, err = hex.DecodeString(v.DaemonNonce)
	if err != nil {
		t.Fatal(err)
	}
	return secret, daemonNonce, v
}

// pk4Secret is an obvious test secret; pk4OtherSecret is an impostor's.
var (
	pk4Secret      = bytes.Repeat([]byte{0x5a}, wire.LaunchAuthSecretSize)
	pk4OtherSecret = bytes.Repeat([]byte{0xa5}, wire.LaunchAuthSecretSize)
)

func pk4TestBinding() wire.LaunchBinding {
	return wire.LaunchBinding{
		Role: "project/lead", Home: strings.Repeat("1", 64), BindingID: "binding-1:test",
		Holder: wire.LaunchHolder{Authority: strings.Repeat("2", 64), Store: "store-1", Incarnation: strings.Repeat("3", 32)},
		Epoch:  7, Intent: strings.Repeat("4", 32),
	}
}

var pk4Build = wire.HolderBuild{Module: "ataniq", Version: "v1.0.0", Revision: "abc123"}

// pk4Seen is what the holder end of one connection read: every frame, and the
// error that ended its reading (io.EOF when the client closed).
type pk4Seen struct {
	frames [][]byte
	end    error
	proved bool
	// taboo holds the nonces and MACs this connection's holder made.
	taboo []string
}

func (s *pk4Seen) next(r *wire.Reader) ([]byte, bool) {
	f, err := r.Next()
	if err != nil {
		s.end = err
		return nil, false
	}
	s.frames = append(s.frames, f.Payload)
	return f.Payload, true
}

// pk4Peer serves the holder end of one connection.
type pk4Peer func(conn net.Conn, r *wire.Reader, s *pk4Seen)

// pk4Net hands out net.Pipe connections, the i-th served by peers[i] (the last
// peer serves every later one), and counts the dial calls.
type pk4Net struct {
	mu    sync.Mutex
	peers []pk4Peer
	calls atomic.Int32
	wg    sync.WaitGroup
	seen  []*pk4Seen
}

func pk4NewNet(peers ...pk4Peer) *pk4Net { return &pk4Net{peers: peers} }

func (n *pk4Net) dial(ctx context.Context) (net.Conn, error) {
	i := int(n.calls.Add(1)) - 1
	client, server := net.Pipe()
	s := &pk4Seen{}
	n.mu.Lock()
	n.seen = append(n.seen, s)
	n.mu.Unlock()
	peer := n.peers[min(i, len(n.peers)-1)]
	n.wg.Add(1)
	go func() {
		defer n.wg.Done()
		defer server.Close()
		peer(server, wire.NewReader(server, wire.ControlRequests), s)
	}()
	return client, nil
}

// wait waits for every holder end to finish; a holder end that still waits
// means the client left a connection open.
func (n *pk4Net) wait(t *testing.T) []*pk4Seen {
	t.Helper()
	done := make(chan struct{})
	go func() { n.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a holder end is still open: the client did not close a connection")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.seen
}

func pk4Write(conn net.Conn, payload []byte) {
	_ = wire.Write(conn, wire.ControlResponses, wire.TypeResponse, payload)
}

func pk4Respond(conn net.Conn, r wire.Response) {
	p, err := wire.EncodeResponse(r)
	if err != nil {
		panic(err)
	}
	pk4Write(conn, p)
}

// pk4Answer reads the opening frame, answers it with payload and reads on.
func pk4Answer(payload []byte) pk4Peer {
	return func(conn net.Conn, r *wire.Reader, s *pk4Seen) {
		if _, ok := s.next(r); !ok {
			return
		}
		pk4Write(conn, payload)
		s.next(r)
	}
}

// pk4Refuse answers the opening frame with a refusal code.
func pk4Refuse(code string) pk4Peer {
	p, err := wire.EncodeResponse(wire.Response{Code: code, Text: "refused"})
	if err != nil {
		panic(err)
	}
	return pk4Answer(p)
}

// pk4Fake is a managed holder made of wire's holder halves, as
// serve/prestart_linux.go runs them.
type pk4Fake struct {
	secret  []byte
	binding wire.LaunchBinding
	// hello holds the v2 members of the hello it seals.
	hello wire.ControlHello
	// want is the holder's own launch requirements (its Config.Launch).
	want   wire.LaunchRequirements
	status wire.Status
	// sealAs, when set, changes the binding the hello is sealed for, so the
	// hello names another launch.
	sealAs func(wire.LaunchBinding) wire.LaunchBinding
	// specAnswer, when set, answers a spec that agrees instead of ok.
	specAnswer *wire.Response
	// answer, when set, is the raw payload the holder answers the frame after
	// a verified proof with, whatever the frame is.
	answer func(wire.LaunchAuthOffer, wire.LaunchAuthProof) []byte
}

func pk4NewFake(t *testing.T) *pk4Fake {
	t.Helper()
	resp, err := wire.DecodeResponse(pk4Fixture(t, "status-v1.json"))
	if err != nil || resp.Status == nil {
		t.Fatalf("status-v1.json: %v", err)
	}
	pk := wire.PackIdentity{Name: "sample@1.0.0+r1", DeclarationDigest: strings.Repeat("b", 64)}
	return &pk4Fake{
		secret: pk4Secret, binding: pk4TestBinding(),
		hello: wire.ControlHello{
			Build: pk4Build, Packs: []wire.PackIdentity{pk}, HookFrames: []uint16{1}, Session: true,
		},
		status: *resp.Status,
	}
}

func (f *pk4Fake) peer(conn net.Conn, r *wire.Reader, s *pk4Seen) {
	first, ok := s.next(r)
	if !ok {
		return
	}
	offer, err := wire.DecodeLaunchAuthOffer(first)
	if err != nil {
		pk4Respond(conn, wire.Response{Code: string(wire.RefuseAuthRequired)})
		s.next(r)
		return
	}
	if offer.Binding != f.binding {
		pk4Respond(conn, wire.Response{Code: string(wire.RefuseBindingMismatch)})
		s.next(r)
		return
	}
	sealed := offer
	if f.sealAs != nil {
		sealed.Binding = f.sealAs(offer.Binding)
	}
	nonce := make([]byte, wire.LaunchAuthNonceSize)
	if _, err := rand.Read(nonce); err != nil {
		panic(err)
	}
	h := f.hello
	h.SpecDigest = f.want.SpecDigest
	if f.hello.SpecDigest != "" {
		h.SpecDigest = f.hello.SpecDigest
	}
	hello, err := wire.SealLaunchAuthHello(f.secret, sealed, h, nonce)
	if err != nil {
		panic(err)
	}
	s.taboo = append(s.taboo, hello.HolderNonce, hello.HolderMAC)
	p, err := wire.EncodeLaunchAuthHello(hello)
	if err != nil {
		panic(err)
	}
	pk4Write(conn, p)
	pf, ok := s.next(r)
	if !ok {
		return
	}
	proof, err := wire.DecodeLaunchAuthProof(pf)
	if err != nil || wire.VerifyLaunchAuthProof(f.secret, offer, hello, proof) != nil {
		pk4Respond(conn, wire.Response{Code: string(wire.RefuseAuthFailed)})
		s.next(r)
		return
	}
	s.proved = true
	last, ok := s.next(r)
	if !ok {
		return
	}
	if f.answer != nil {
		pk4Write(conn, f.answer(offer, proof))
		s.next(r)
		return
	}
	if req, err := wire.DecodeRequest(last); err == nil {
		switch {
		case req.Epoch != f.binding.Epoch:
			pk4Respond(conn, wire.Response{Code: wire.CodeWrongEpoch})
		case req.Op == wire.OpStatus:
			st := f.status
			pk4Respond(conn, wire.Response{OK: true, Status: &st})
		default:
			pk4Respond(conn, wire.Response{OK: true})
		}
	} else {
		pk4Respond(conn, f.pk4Spec(offer, hello, last))
	}
	s.next(r)
}

// pk4Spec checks a spec as serve/prestart_linux.go does: the agreement, then
// the epoch and the intent.
func (f *pk4Fake) pk4Spec(offer wire.LaunchAuthOffer, hello wire.LaunchAuthHello, payload []byte) wire.Response {
	spec, err := wire.NegotiateLaunchAuth(offer.Range, &hello, f.want, payload)
	var r wire.NegotiationRefusal
	switch {
	case errors.As(err, &r):
		return wire.Response{Code: string(r)}
	case err != nil:
		return wire.Response{Code: wire.CodeBadRequest}
	case spec.Epoch != f.binding.Epoch:
		return wire.Response{Code: wire.CodeWrongEpoch}
	case spec.IntentID != f.binding.Intent:
		return wire.Response{Code: string(wire.RefuseBindingMismatch)}
	case f.specAnswer != nil:
		return *f.specAnswer
	}
	return wire.Response{OK: true}
}

func pk4Config0(dial func(context.Context) (net.Conn, error)) pk4Config {
	return pk4Config{
		Dial: dial, Binding: pk4TestBinding(), Secret: pk4Secret,
		Local:   wire.VersionRange{Min: wire.ControlVersion, Max: wire.LaunchAuthVersion},
		Timeout: 5 * time.Second,
	}
}

// pk4Counted is a dial function that counts its calls and connects nothing.
type pk4Counted struct{ calls atomic.Int32 }

func (c *pk4Counted) dial(context.Context) (net.Conn, error) {
	c.calls.Add(1)
	return nil, errors.New("pk4: no connection in this test")
}

func pk4MustHolder(t *testing.T, c pk4Config) *pk4Holder {
	t.Helper()
	h, err := pk4NewHolder(c)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// pk4OnlyOffer checks that the client sent the offer and nothing else, and
// closed the connection.
func pk4OnlyOffer(t *testing.T, s *pk4Seen) {
	t.Helper()
	if len(s.frames) != 1 {
		t.Fatalf("the holder read %d frames, want only the offer", len(s.frames))
	}
	if _, err := wire.DecodeLaunchAuthOffer(s.frames[0]); err != nil {
		t.Fatalf("the first frame is not an authenticated offer: %v", err)
	}
	if s.end != io.EOF {
		t.Fatalf("the holder's next read ended with %v, want EOF (no proof, closed)", s.end)
	}
}

// pk4Errs collects the errors and values of the refusals for SecretNeverInErrors.
type pk4Errs struct {
	mu     sync.Mutex
	values []any
	taboo  []string
}

func (e *pk4Errs) add(vs ...any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.values = append(e.values, vs...)
}

func (e *pk4Errs) addSeen(seen []*pk4Seen) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, s := range seen {
		e.taboo = append(e.taboo, s.taboo...)
		for _, f := range s.frames {
			if o, err := wire.DecodeLaunchAuthOffer(f); err == nil {
				e.taboo = append(e.taboo, o.DaemonNonce)
			}
			if p, err := wire.DecodeLaunchAuthProof(f); err == nil {
				e.taboo = append(e.taboo, p.DaemonMAC)
			}
		}
	}
}

var pk4Collected = &pk4Errs{}

func TestPK4(t *testing.T) {
	t.Run("OfferAndProofGolden", pk4TestOfferAndProofGolden)
	t.Run("HandshakeWithHolderHalf", pk4TestHandshakeWithHolderHalf)
	t.Run("AuthenticatedStatusCall", pk4TestAuthenticatedStatusCall)
	t.Run("StatusOfAnotherLaunchRefused", pk4TestStatusOfAnotherLaunchRefused)
	t.Run("ImpostorHolderRefused", pk4TestImpostorHolderRefused)
	t.Run("HelloForOtherLaunchRefused", pk4TestHelloForOtherLaunchRefused)
	t.Run("HolderRefusalsMapped", pk4TestHolderRefusalsMapped)
	t.Run("MalformedHelloRefused", pk4TestMalformedHelloRefused)
	t.Run("PeerTextNotEchoed", pk4TestPeerTextNotEchoed)
	t.Run("NonceFreshAndRequired", pk4TestNonceFreshAndRequired)
	t.Run("NonceReaderSerialized", pk4TestNonceReaderSerialized)
	t.Run("DeadlineBoundsExchange", pk4TestDeadlineBoundsExchange)
	t.Run("ConfigRefusedBeforeDial", pk4TestConfigRefusedBeforeDial)
	t.Run("DisplayAuthenticated", pk4TestDisplayAuthenticated)
	t.Run("DisplayV2Holder", pk4TestDisplayV2Holder)
	t.Run("DisplayV1Holder", pk4TestDisplayV1Holder)
	t.Run("DisplayGrantsNoLaunch", pk4TestDisplayGrantsNoLaunch)
	t.Run("SpecAgreed", pk4TestSpecAgreed)
	t.Run("RecheckedRecognizer", pk4TestRecheckedRecognizer)
	t.Run("RecheckRefusesBeforeDial", pk4TestRecheckRefusesBeforeDial)
	t.Run("SpecDigestMismatch", pk4TestSpecDigestMismatch)
	t.Run("BuildSkew", pk4TestBuildSkew)
	t.Run("PackMismatch", pk4TestPackMismatch)
	t.Run("CapabilityMissing", pk4TestCapabilityMissing)
	t.Run("SpecForOtherLaunchRefused", pk4TestSpecForOtherLaunchRefused)
	t.Run("HolderRefusesSpec", pk4TestHolderRefusesSpec)
	t.Run("AgreementIsABareOk", pk4TestAgreementIsABareOk)
	t.Run("AgreementIsNotGo", pk4TestAgreementIsNotGo)
	t.Run("SecretNeverInErrors", pk4TestSecretNeverInErrors)
	t.Run("FileUntaggedNoPathsNoDial", pk4TestFileUntaggedNoPathsNoDial)
}

// pk4Battery are the refusals SecretNeverInErrors runs again and reads.
var pk4Battery = []struct {
	name string
	fn   func(*testing.T)
}{
	{"StatusOfAnotherLaunchRefused", pk4TestStatusOfAnotherLaunchRefused},
	{"ImpostorHolderRefused", pk4TestImpostorHolderRefused},
	{"HelloForOtherLaunchRefused", pk4TestHelloForOtherLaunchRefused},
	{"HolderRefusalsMapped", pk4TestHolderRefusalsMapped},
	{"MalformedHelloRefused", pk4TestMalformedHelloRefused},
	{"PeerTextNotEchoed", pk4TestPeerTextNotEchoed},
	{"NonceFreshAndRequired", pk4TestNonceFreshAndRequired},
	{"DeadlineBoundsExchange", pk4TestDeadlineBoundsExchange},
	{"ConfigRefusedBeforeDial", pk4TestConfigRefusedBeforeDial},
	{"DisplayAuthenticated", pk4TestDisplayAuthenticated},
	{"DisplayV2Holder", pk4TestDisplayV2Holder},
	{"DisplayV1Holder", pk4TestDisplayV1Holder},
	{"DisplayGrantsNoLaunch", pk4TestDisplayGrantsNoLaunch},
	{"SpecAgreed", pk4TestSpecAgreed},
	{"RecheckRefusesBeforeDial", pk4TestRecheckRefusesBeforeDial},
	{"SpecDigestMismatch", pk4TestSpecDigestMismatch},
	{"BuildSkew", pk4TestBuildSkew},
	{"PackMismatch", pk4TestPackMismatch},
	{"CapabilityMissing", pk4TestCapabilityMissing},
	{"SpecForOtherLaunchRefused", pk4TestSpecForOtherLaunchRefused},
	{"HolderRefusesSpec", pk4TestHolderRefusesSpec},
	{"AgreementIsABareOk", pk4TestAgreementIsABareOk},
}

func pk4TestOfferAndProofGolden(t *testing.T) {
	secret, daemonNonce, _ := pk4ReadVector(t)
	offerBytes := pk4Fixture(t, "auth-offer-v3.json")
	helloBytes := pk4Fixture(t, "auth-hello-v3.json")
	proofBytes := pk4Fixture(t, "auth-proof-v3.json")
	statusBytes := pk4Fixture(t, "status-v1.json")
	offer, err := wire.DecodeLaunchAuthOffer(offerBytes)
	if err != nil {
		t.Fatal(err)
	}
	n := pk4NewNet(func(conn net.Conn, r *wire.Reader, s *pk4Seen) {
		if _, ok := s.next(r); !ok {
			return
		}
		pk4Write(conn, helloBytes)
		if _, ok := s.next(r); !ok {
			return
		}
		if _, ok := s.next(r); !ok {
			return
		}
		pk4Write(conn, statusBytes)
		s.next(r)
	})
	c := pk4Config0(n.dial)
	c.Secret, c.Binding, c.Nonce = secret, offer.Binding, bytes.NewReader(daemonNonce)
	h := pk4MustHolder(t, c)
	if _, _, _, err := h.pk4Status(context.Background()); err != nil {
		t.Fatal(err)
	}
	seen := n.wait(t)
	if len(seen) != 1 || len(seen[0].frames) != 3 {
		t.Fatalf("frames: %d connections", len(seen))
	}
	if !bytes.Equal(seen[0].frames[0], offerBytes) {
		t.Fatalf("the offer is not auth-offer-v3.json:\n%s\n%s", seen[0].frames[0], offerBytes)
	}
	if !bytes.Equal(seen[0].frames[1], proofBytes) {
		t.Fatalf("the proof is not auth-proof-v3.json:\n%s\n%s", seen[0].frames[1], proofBytes)
	}
}

func pk4TestHandshakeWithHolderHalf(t *testing.T) {
	f := pk4NewFake(t)
	n := pk4NewNet(f.peer, f.peer)
	h := pk4MustHolder(t, pk4Config0(n.dial))
	for range 2 {
		if _, _, _, err := h.pk4Status(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	seen := n.wait(t)
	if len(seen) != 2 {
		t.Fatalf("%d connections, want 2", len(seen))
	}
	for i, s := range seen {
		if !s.proved {
			t.Fatalf("connection %d: the holder did not verify the daemon's proof", i)
		}
	}
	if seen[0].taboo[0] == seen[1].taboo[0] {
		t.Fatal("the fake holder reused its nonce")
	}
}

func pk4TestAuthenticatedStatusCall(t *testing.T) {
	f := pk4NewFake(t)
	n := pk4NewNet(f.peer)
	h := pk4MustHolder(t, pk4Config0(n.dial))
	st, build, packs, err := h.pk4Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want, _ := wire.DecodeResponse(pk4Fixture(t, "status-v1.json"))
	if fmt.Sprint(st) != fmt.Sprint(*want.Status) {
		t.Fatalf("status %+v, want %+v", st, *want.Status)
	}
	if build != pk4Build || len(packs) != 1 || packs[0] != f.hello.Packs[0] {
		t.Fatalf("build %+v packs %+v", build, packs)
	}
	seen := n.wait(t)
	s := seen[0]
	if len(s.frames) != 3 || s.end != io.EOF {
		t.Fatalf("the holder read %d frames and ended with %v; want offer, proof, request, then EOF", len(s.frames), s.end)
	}
	if _, err := wire.DecodeLaunchAuthOffer(s.frames[0]); err != nil {
		t.Fatalf("frame 1: %v", err)
	}
	if _, err := wire.DecodeLaunchAuthProof(s.frames[1]); err != nil {
		t.Fatalf("frame 2: %v", err)
	}
	req, err := wire.DecodeRequest(s.frames[2])
	if err != nil || req.Op != wire.OpStatus || req.Epoch != 7 {
		t.Fatalf("frame 3: %+v %v", req, err)
	}
}

// pk4TestStatusOfAnotherLaunchRefused: a status that does not name the
// connection's own role and epoch is no answer of this launch's holder, and
// is not shown as authenticated.
func pk4TestStatusOfAnotherLaunchRefused(t *testing.T) {
	for name, edit := range map[string]func(*wire.Status){
		"another epoch": func(s *wire.Status) { s.Epoch = 8 },
		"another lead":  func(s *wire.Status) { s.Lead = "project/other" },
	} {
		t.Run(name, func(t *testing.T) {
			f := pk4NewFake(t)
			edit(&f.status)
			n := pk4NewNet(f.peer)
			h := pk4MustHolder(t, pk4Config0(n.dial))
			d, err := h.pk4Show(context.Background())
			var pe *pk4ProtocolError
			if !errors.As(err, &pe) {
				t.Fatalf("err %v (%T), want a protocol error", err, err)
			}
			if d.Authenticated || d.Status != nil {
				t.Fatalf("display %+v shows the other launch's status", d)
			}
			if _, _, _, err := h.pk4Status(context.Background()); err == nil {
				t.Fatal("pk4Status returned the other launch's status")
			}
			seen := n.wait(t)
			pk4Collected.add(err)
			pk4Collected.addSeen(seen)
		})
	}
}

func pk4TestImpostorHolderRefused(t *testing.T) {
	f := pk4NewFake(t)
	f.secret = pk4OtherSecret
	n := pk4NewNet(f.peer)
	h := pk4MustHolder(t, pk4Config0(n.dial))
	_, _, _, err := h.pk4Status(context.Background())
	if !errors.Is(err, wire.RefuseAuthFailed) {
		t.Fatalf("err %v, want launch-auth-failed", err)
	}
	var he *pk4HelloError
	if !errors.As(err, &he) {
		t.Fatalf("err %T is not a hello refusal", err)
	}
	seen := n.wait(t)
	pk4OnlyOffer(t, seen[0])
	pk4Collected.add(err, h, pk4Config0(n.dial))
	pk4Collected.addSeen(seen)
}

func pk4TestHelloForOtherLaunchRefused(t *testing.T) {
	for name, change := range map[string]func(wire.LaunchBinding) wire.LaunchBinding{
		"intent": func(b wire.LaunchBinding) wire.LaunchBinding { b.Intent = strings.Repeat("5", 32); return b },
		"epoch":  func(b wire.LaunchBinding) wire.LaunchBinding { b.Epoch = 8; return b },
	} {
		t.Run(name, func(t *testing.T) {
			f := pk4NewFake(t)
			f.sealAs = change
			n := pk4NewNet(f.peer)
			h := pk4MustHolder(t, pk4Config0(n.dial))
			_, _, _, err := h.pk4Status(context.Background())
			if !errors.Is(err, wire.RefuseBindingMismatch) {
				t.Fatalf("err %v, want launch-binding-mismatch", err)
			}
			seen := n.wait(t)
			pk4OnlyOffer(t, seen[0])
			pk4Collected.add(err)
			pk4Collected.addSeen(seen)
		})
	}
}

func pk4TestHolderRefusalsMapped(t *testing.T) {
	for _, code := range []string{"launch-binding-mismatch", "no-common-version", "launch-auth-failed", "launch-auth-unavailable", "bad-request", "some-other-code"} {
		t.Run(code, func(t *testing.T) {
			n := pk4NewNet(pk4Refuse(code))
			h := pk4MustHolder(t, pk4Config0(n.dial))
			_, _, _, err := h.pk4Status(context.Background())
			switch code {
			case "launch-auth-unavailable", "bad-request":
				var ue *pk4UnauthenticatedError
				if !errors.As(err, &ue) || ue.Code != code {
					t.Fatalf("err %v, want the unauthenticated kind with %s", err, code)
				}
				var nr wire.NegotiationRefusal
				if errors.As(err, &nr) {
					t.Fatalf("err %v is also a negotiation refusal", err)
				}
			case "some-other-code":
				var re *pk4RefusalError
				if !errors.As(err, &re) || re.Code != pk4UnknownRefusal {
					t.Fatalf("err %v, want a refusal with %s", err, pk4UnknownRefusal)
				}
				if strings.Contains(err.Error(), code) {
					t.Fatalf("err %v repeats the holder's unrecognized code", err)
				}
			default:
				var nr wire.NegotiationRefusal
				if !errors.As(err, &nr) || string(nr) != code || !errors.Is(err, wire.NegotiationRefusal(code)) {
					t.Fatalf("err %v, want the negotiation refusal %s", err, code)
				}
			}
			seen := n.wait(t)
			pk4OnlyOffer(t, seen[0])
			pk4Collected.add(err)
			pk4Collected.addSeen(seen)
		})
	}
}

// pk4Raw reads the opening frame, writes raw bytes and, unless closeAfter,
// reads on.
func pk4Raw(raw []byte, closeAfter bool) pk4Peer {
	return func(conn net.Conn, r *wire.Reader, s *pk4Seen) {
		if _, ok := s.next(r); !ok {
			return
		}
		_, _ = conn.Write(raw)
		if closeAfter {
			s.end = io.EOF
			return
		}
		s.next(r)
	}
}

func pk4TestMalformedHelloRefused(t *testing.T) {
	hello := pk4Fixture(t, "auth-hello-v3.json")
	unknown := append(bytes.TrimSuffix(bytes.Clone(hello), []byte("}")), []byte(`,"extra":1}`)...)
	header := func(typ byte, n int) []byte {
		return []byte{typ, byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}
	}
	cases := map[string]pk4Peer{
		"v2 hello":       pk4Answer(pk4Fixture(t, "hello-v2.json")),
		"unknown member": pk4Answer(unknown),
		"over the cap":   pk4Raw(header(wire.TypeResponse, wire.MaxControlPayload+1), false),
		"wrong type":     pk4Raw(header(wire.TypeWelcome, 2), false),
		"ok response":    pk4Answer([]byte(`{"ok":true}`)),
		"truncated":      pk4Raw(append(header(wire.TypeResponse, 100), `{"ok":`...), true),
		"eof": func(conn net.Conn, r *wire.Reader, s *pk4Seen) {
			s.next(r)
			s.end = io.EOF
		},
	}
	for name, peer := range cases {
		t.Run(name, func(t *testing.T) {
			n := pk4NewNet(peer)
			h := pk4MustHolder(t, pk4Config0(n.dial))
			_, _, _, err := h.pk4Status(context.Background())
			var pe *pk4ProtocolError
			if !errors.As(err, &pe) {
				t.Fatalf("err %v (%T), want a protocol error", err, err)
			}
			seen := n.wait(t)
			pk4OnlyOffer(t, seen[0])
			pk4Collected.add(err)
			pk4Collected.addSeen(seen)
		})
	}
}

// pk4ReflectOffer answers the offer with a refusal whose code is the daemon's
// nonce, or with an answer whose member name is.
func pk4ReflectOffer(shape func(nonce string) []byte) pk4Peer {
	return func(conn net.Conn, r *wire.Reader, s *pk4Seen) {
		first, ok := s.next(r)
		if !ok {
			return
		}
		o, err := wire.DecodeLaunchAuthOffer(first)
		if err != nil {
			return
		}
		pk4Write(conn, shape(o.DaemonNonce))
		s.next(r)
	}
}

// pk4TestPeerTextNotEchoed: whatever the holder sends back, as a refusal code
// or as a member name, the daemon's nonce and MAC do not reach an error.
func pk4TestPeerTextNotEchoed(t *testing.T) {
	refusal := func(code string) []byte {
		p, err := wire.EncodeResponse(wire.Response{Code: code})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	member := func(name string) []byte { return []byte(`{"ok":true,"` + name + `":1}`) }
	cases := map[string]struct {
		peer func(f *pk4Fake) pk4Peer
	}{
		"nonce as the offer's refusal": {
			peer: func(*pk4Fake) pk4Peer {
				return pk4ReflectOffer(func(n string) []byte { return refusal(n) })
			},
		},
		"nonce as a member of the hello": {
			peer: func(*pk4Fake) pk4Peer {
				return pk4ReflectOffer(func(n string) []byte { return member(n) })
			},
		},
		"MAC as the status refusal": {
			peer: func(f *pk4Fake) pk4Peer {
				f.answer = func(_ wire.LaunchAuthOffer, p wire.LaunchAuthProof) []byte { return refusal(p.DaemonMAC) }
				return f.peer
			},
		},
		"MAC as a member of the response": {
			peer: func(f *pk4Fake) pk4Peer {
				f.answer = func(_ wire.LaunchAuthOffer, p wire.LaunchAuthProof) []byte { return member(p.DaemonMAC) }
				return f.peer
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			n := pk4NewNet(tc.peer(pk4NewFake(t)))
			h := pk4MustHolder(t, pk4Config0(n.dial))
			_, _, _, err := h.pk4Status(context.Background())
			if err == nil {
				t.Fatal("the status call succeeded")
			}
			seen := n.wait(t)
			var taboo []string
			for _, f := range seen[0].frames {
				if o, e := wire.DecodeLaunchAuthOffer(f); e == nil {
					taboo = append(taboo, o.DaemonNonce)
				}
				if p, e := wire.DecodeLaunchAuthProof(f); e == nil {
					taboo = append(taboo, p.DaemonMAC)
				}
			}
			if len(taboo) == 0 {
				t.Fatal("no daemon nonce or MAC was seen")
			}
			for _, bad := range taboo {
				if strings.Contains(strings.ToLower(err.Error()), bad) {
					t.Fatalf("err %q holds a daemon nonce or MAC", err)
				}
			}
			pk4Collected.add(err)
			pk4Collected.addSeen(seen)
		})
	}
}

// pk4ErrReader fails every read.
type pk4ErrReader struct{}

func (pk4ErrReader) Read([]byte) (int, error) { return 0, errors.New("no entropy") }

func pk4TestNonceFreshAndRequired(t *testing.T) {
	f := pk4NewFake(t)
	n := pk4NewNet(f.peer)
	h := pk4MustHolder(t, pk4Config0(n.dial))
	for range 2 {
		if _, _, _, err := h.pk4Status(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	seen := n.wait(t)
	var nonces []string
	for _, s := range seen {
		o, err := wire.DecodeLaunchAuthOffer(s.frames[0])
		if err != nil {
			t.Fatal(err)
		}
		nonces = append(nonces, o.DaemonNonce)
	}
	if len(nonces) != 2 || nonces[0] == nonces[1] {
		t.Fatalf("the daemon nonces are not fresh: %d", len(nonces))
	}
	for name, src := range map[string]io.Reader{
		"failing": pk4ErrReader{},
		"zero":    bytes.NewReader(make([]byte, wire.LaunchAuthNonceSize)),
		"short":   bytes.NewReader([]byte{1, 2, 3}),
	} {
		t.Run(name, func(t *testing.T) {
			n := pk4NewNet(f.peer)
			c := pk4Config0(n.dial)
			c.Nonce = src
			h := pk4MustHolder(t, c)
			_, _, _, err := h.pk4Status(context.Background())
			if !errors.Is(err, pk4ErrNonce) {
				t.Fatalf("err %v, want the nonce refusal", err)
			}
			if n.calls.Load() != 0 {
				t.Fatalf("%d dial calls, want none", n.calls.Load())
			}
			pk4Collected.add(err)
		})
	}
}

// pk4Silent reads the offer and never answers; it reads on until the client
// closes.
func pk4Silent(conn net.Conn, r *wire.Reader, s *pk4Seen) {
	if _, ok := s.next(r); !ok {
		return
	}
	s.next(r)
}

func pk4TestDeadlineBoundsExchange(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		n := pk4NewNet(pk4Silent)
		c := pk4Config0(n.dial)
		c.Timeout = 200 * time.Millisecond
		h := pk4MustHolder(t, c)
		start := time.Now()
		_, _, _, err := h.pk4Status(context.Background())
		took := time.Since(start)
		var pe *pk4ProtocolError
		if !errors.As(err, &pe) || !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("err %v, want a protocol error past the deadline", err)
		}
		if took > c.Timeout+2*time.Second {
			t.Fatalf("took %v with a timeout of %v", took, c.Timeout)
		}
		pk4OnlyOffer(t, n.wait(t)[0])
		pk4Collected.add(err)
	})
	t.Run("cancelled", func(t *testing.T) {
		n := pk4NewNet(pk4Silent)
		c := pk4Config0(n.dial)
		c.Timeout = time.Hour
		h := pk4MustHolder(t, c)
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(200*time.Millisecond, cancel)
		start := time.Now()
		_, _, _, err := h.pk4Status(ctx)
		took := time.Since(start)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err %v, want the context's end", err)
		}
		if took > 2200*time.Millisecond {
			t.Fatalf("took %v after a cancel at 200ms", took)
		}
		pk4OnlyOffer(t, n.wait(t)[0])
		pk4Collected.add(err)
	})
}

func pk4TestConfigRefusedBeforeDial(t *testing.T) {
	type change func(*pk4Config)
	bind := func(f func(*wire.LaunchBinding)) change {
		return func(c *pk4Config) { f(&c.Binding) }
	}
	cases := []struct {
		name, member string
		change       change
	}{
		{"secret 31", "Secret", func(c *pk4Config) { c.Secret = pk4Secret[:31] }},
		{"secret 33", "Secret", func(c *pk4Config) { c.Secret = append(bytes.Clone(pk4Secret), 1) }},
		{"secret zero", "Secret", func(c *pk4Config) { c.Secret = make([]byte, 32) }},
		{"bad home", "Binding", bind(func(b *wire.LaunchBinding) { b.Home = "home" })},
		{"no intent", "Binding", bind(func(b *wire.LaunchBinding) { b.Intent = "" })},
		{"upper-case intent", "Binding", bind(func(b *wire.LaunchBinding) { b.Intent = strings.Repeat("A", 32) })},
		{"epoch 0", "Binding", bind(func(b *wire.LaunchBinding) { b.Epoch = 0 })},
		{"range 1-2", "Local", func(c *pk4Config) { c.Local = wire.VersionRange{Min: 1, Max: 2} }},
		{"range 2-3", "Local", func(c *pk4Config) { c.Local = wire.VersionRange{Min: 2, Max: 3} }},
		{"range 1-4", "Local", func(c *pk4Config) { c.Local = wire.VersionRange{Min: 1, Max: 4} }},
		{"zero timeout", "Timeout", func(c *pk4Config) { c.Timeout = 0 }},
		{"nil dial", "Dial", func(c *pk4Config) { c.Dial = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := &pk4Counted{}
			c := pk4Config0(n.dial)
			tc.change(&c)
			h, err := pk4NewHolder(c)
			var ce *pk4ConfigError
			if h != nil || !errors.As(err, &ce) || ce.Member != tc.member {
				t.Fatalf("holder %v err %v, want a refusal of %s", h, err, tc.member)
			}
			if n.calls.Load() != 0 {
				t.Fatalf("%d dial calls", n.calls.Load())
			}
			pk4Collected.add(err, c)
		})
	}
	// The holder keeps its own copy of the secret.
	c := pk4Config0((&pk4Counted{}).dial)
	c.Secret = bytes.Clone(pk4Secret)
	h := pk4MustHolder(t, c)
	c.Secret[0] ^= 0xff
	if !bytes.Equal(h.secret, pk4Secret) {
		t.Fatal("the holder shares the caller's secret slice")
	}
}

// pk4SlowReader is a nonce source that is not safe for concurrent use: it
// notes a second Read that starts while one is under way, and hands out
// distinct non-zero bytes.
type pk4SlowReader struct {
	inFlight atomic.Int32
	overlap  atomic.Bool
	next     byte
}

func (r *pk4SlowReader) Read(p []byte) (int, error) {
	if r.inFlight.Add(1) > 1 {
		r.overlap.Store(true)
	}
	defer r.inFlight.Add(-1)
	time.Sleep(5 * time.Millisecond)
	for i := range p {
		r.next++
		if r.next == 0 {
			r.next++
		}
		p[i] = r.next
	}
	return len(p), nil
}

// pk4TestNonceReaderSerialized: a caller-supplied nonce source is read by one
// call at a time, and every concurrent call gets its own bytes.
func pk4TestNonceReaderSerialized(t *testing.T) {
	src := &pk4SlowReader{}
	c := pk4Config0((&pk4Counted{}).dial)
	c.Nonce = src
	h := pk4MustHolder(t, c)
	const calls = 8
	nonces := make([]string, calls)
	var wg sync.WaitGroup
	for i := range calls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			offer, _, err := h.pk4Offer()
			if err != nil {
				t.Error(err)
				return
			}
			nonces[i] = offer.DaemonNonce
		}()
	}
	wg.Wait()
	if src.overlap.Load() {
		t.Fatal("the nonce source was read by two calls at once")
	}
	seen := map[string]bool{}
	for _, n := range nonces {
		if n == "" || seen[n] {
			t.Fatalf("the daemon nonces are not distinct: %q", nonces)
		}
		seen[n] = true
	}
}

func pk4TestSecretNeverInErrors(t *testing.T) {
	e := &pk4Errs{}
	pk4Collected = e
	defer func() { pk4Collected = &pk4Errs{} }()
	for _, b := range pk4Battery {
		if !t.Run(b.name, b.fn) {
			t.FailNow()
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.values) < 20 {
		t.Fatalf("only %d values collected", len(e.values))
	}
	taboo := append([]string{
		hex.EncodeToString(pk4Secret), hex.EncodeToString(pk4OtherSecret),
		string(pk4Secret), string(pk4OtherSecret),
		fmt.Sprint(pk4Secret), fmt.Sprintf("%#v", pk4Secret),
		fmt.Sprint(pk4OtherSecret), fmt.Sprintf("%#v", pk4OtherSecret),
	}, e.taboo...)
	if len(e.taboo) == 0 {
		t.Fatal("no nonce or MAC was collected")
	}
	c := pk4Config0((&pk4Counted{}).dial)
	values := append([]any{pk4MustHolder(t, c), c}, e.values...)
	for i, v := range values {
		var texts []string
		if err, ok := v.(error); ok && err != nil {
			texts = append(texts, err.Error())
		}
		texts = append(texts, fmt.Sprintf("%v", v), fmt.Sprintf("%+v", v), fmt.Sprintf("%#v", v), fmt.Sprintf("%s", v))
		for _, text := range texts {
			for _, bad := range taboo {
				if bad != "" && strings.Contains(strings.ToLower(text), strings.ToLower(bad)) {
					t.Fatalf("value %d (%T) holds a secret, a nonce or a MAC: %q", i, v, text)
				}
			}
		}
	}
}

func pk4TestFileUntaggedNoPathsNoDial(t *testing.T) {
	const name = "pk4client_linux.go"
	src, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	for _, line := range strings.Split(string(src), "\n") {
		if strings.HasPrefix(line, "//go:build") || strings.HasPrefix(line, "// +build") {
			t.Fatalf("%s has a build constraint line: %s", name, line)
		}
	}
	f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{
		"ataniq/internal/leadholder/wire": true, "ataniq/internal/launchpolicy": true, "ataniq/internal/pack": true,
	}
	refused := map[string]bool{
		"os": true, "os/exec": true, "log": true, "log/slog": true, "syscall": true,
		"golang.org/x/sys/unix": true, "path": true, "path/filepath": true,
	}
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		first, _, _ := strings.Cut(p, "/")
		switch {
		case allowed[p]:
		case refused[p]:
			t.Errorf("%s imports %s", name, p)
		case strings.HasPrefix(p, "ataniq/"), strings.Contains(first, "."):
			t.Errorf("%s imports %s, outside the allowed set", name, p)
		}
	}
	for _, bad := range []string{"net.Dial", "DialContext", "Listen"} {
		if strings.Contains(string(src), bad) {
			t.Errorf("%s holds %q", name, bad)
		}
	}
	for _, prefix := range []string{`"/etc/`, `"/run/`, `"/var/`, `"/usr/`, `"/home/`, "`/etc/", "`/run/", "`/var/", "`/usr/", "`/home/"} {
		if strings.Contains(string(src), prefix) {
			t.Errorf("%s holds a string literal starting %s", name, prefix[1:])
		}
	}
}

func pk4TestDisplayAuthenticated(t *testing.T) {
	f := pk4NewFake(t)
	n := pk4NewNet(f.peer)
	h := pk4MustHolder(t, pk4Config0(n.dial))
	d, err := h.pk4Show(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if d.Version != 3 || !d.Authenticated || d.Build != pk4Build || len(d.Packs) != 1 || d.Packs[0] != f.hello.Packs[0] {
		t.Fatalf("display %+v", d)
	}
	if d.Status == nil || fmt.Sprint(*d.Status) != fmt.Sprint(f.status) || d.Note() != "authenticated" {
		t.Fatalf("display %+v (%s)", d, d.Note())
	}
	seen := n.wait(t)
	if len(seen) != 1 || len(seen[0].frames) != 3 || !seen[0].proved {
		t.Fatalf("the display was not one authenticated status call")
	}
	pk4Collected.add(d, d.Note())
	pk4Collected.addSeen(seen)
}

// pk4V2Holder answers the v2 offer with hello-v2.json and reads on.
func pk4V2Holder(t *testing.T) pk4Peer {
	return pk4Answer(pk4Fixture(t, "hello-v2.json"))
}

// pk4V1Status answers the legacy status request with status-v1.json.
func pk4V1Status(t *testing.T) pk4Peer {
	return pk4Answer(pk4Fixture(t, "status-v1.json"))
}

func pk4TestDisplayV2Holder(t *testing.T) {
	n := pk4NewNet(pk4Refuse("launch-auth-unavailable"), pk4V2Holder(t), pk4Silent)
	h := pk4MustHolder(t, pk4Config0(n.dial))
	d, err := h.pk4Show(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if d.Version != 2 || d.Authenticated || d.Status != nil || d.Build != pk4Build {
		t.Fatalf("display %+v", d)
	}
	if !strings.HasPrefix(d.Note(), "not authenticated") {
		t.Fatalf("note %q", d.Note())
	}
	seen := n.wait(t)
	if len(seen) != 2 {
		t.Fatalf("%d connections, want 2 (no third)", len(seen))
	}
	pk4OnlyOffer(t, seen[0])
	if len(seen[1].frames) != 1 || !bytes.Equal(seen[1].frames[0], pk4Fixture(t, "offer-v2.json")) || seen[1].end != io.EOF {
		t.Fatalf("the second connection read %q and ended %v; want offer-v2.json, then EOF", seen[1].frames, seen[1].end)
	}
	pk4Collected.add(d, d.Note())
	pk4Collected.addSeen(seen)
}

func pk4TestDisplayV1Holder(t *testing.T) {
	n := pk4NewNet(pk4Refuse("bad-request"), pk4Refuse("bad-request"), pk4V1Status(t), pk4Silent)
	h := pk4MustHolder(t, pk4Config0(n.dial))
	d, err := h.pk4Show(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want, _ := wire.DecodeResponse(pk4Fixture(t, "status-v1.json"))
	if d.Version != 1 || d.Authenticated || d.Status == nil || fmt.Sprint(*d.Status) != fmt.Sprint(*want.Status) || len(d.Packs) != 0 {
		t.Fatalf("display %+v", d)
	}
	seen := n.wait(t)
	if len(seen) != 3 {
		t.Fatalf("%d connections, want 3", len(seen))
	}
	pk4OnlyOffer(t, seen[0])
	if !bytes.Equal(seen[1].frames[0], pk4Fixture(t, "offer-v2.json")) {
		t.Fatalf("the second connection's frame is not offer-v2.json")
	}
	if len(seen[2].frames) != 1 || seen[2].end != io.EOF {
		t.Fatalf("the third connection read %d frames and ended %v", len(seen[2].frames), seen[2].end)
	}
	req, err := wire.DecodeRequest(seen[2].frames[0])
	if err != nil || req.Op != wire.OpStatus || req.Epoch != 7 {
		t.Fatalf("the third connection's frame: %+v %v", req, err)
	}
	pk4Collected.add(d, d.Note())
	pk4Collected.addSeen(seen)
}
