//go:build linux

package serve

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/wire"
)

// seqReader is a nonce source that never repeats: each byte it gives is one
// more than the last.
type seqReader struct {
	mu   sync.Mutex
	next byte
}

func (r *seqReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range p {
		p[i] = r.next
		r.next++
	}
	return len(p), nil
}

// failReader is a nonce source that fails after n bytes.
type failReader struct {
	n   int
	err error
}

func (r *failReader) Read(p []byte) (int, error) {
	if r.n <= 0 {
		return 0, r.err
	}
	n := min(len(p), r.n)
	r.n -= n
	for i := range n {
		p[i] = 0x55
	}
	return n, nil
}

// zeroReader gives only zero bytes.
type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// rig is a holder with a LaunchAuth on a real session, spoken to over pipes in
// the part of the daemon.
type rig struct {
	e       *env
	secret  []byte
	binding wire.LaunchBinding
	spec    []byte
	want    wire.LaunchRequirements
	dnonce  []byte
}

func cf01Secret() []byte {
	b := make([]byte, wire.LaunchAuthSecretSize)
	for i := range b {
		b[i] = 0x10 + byte(i)
	}
	return b
}

func cf01Binding() wire.LaunchBinding {
	return wire.LaunchBinding{
		Role: "proj-lead", Home: strings.Repeat("ab", 32), BindingID: "binding-1:test",
		Holder: wire.LaunchHolder{Authority: strings.Repeat("cd", 32), Store: "store-1", Incarnation: strings.Repeat("ef", 16)},
		Epoch:  testEpoch, Intent: strings.Repeat("5a", 16),
	}
}

func newRig(t *testing.T, mods ...func(*Config)) *rig {
	t.Helper()
	cfg, spec := preStartConfig(t)
	// The spec is the one the daemon renders for the bound launch: its intent
	// is the binding's, and the holder expects that spec's digest.
	spec, cfg.Launch.SpecDigest = boundSpec(spec, cf01Binding().Intent)
	r := &rig{secret: cf01Secret(), binding: cf01Binding(), spec: spec, want: cfg.Launch, dnonce: bytes.Repeat([]byte{0x41, 0x42}, 16)}
	r.e = newEnv(t, "raw; say READY; wait", func(o *envOpts) {
		o.cfg = func(c *Config) {
			c.Launch, c.holderHello = cfg.Launch, cfg.holderHello
			c.LaunchAuth = &LaunchAuth{Binding: r.binding, Secret: bytes.Clone(r.secret), Nonce: &seqReader{next: 0x80}}
			for _, m := range mods {
				m(c)
			}
		}
	})
	return r
}

// dconn is one control connection, with the daemon's side of it.
type dconn struct {
	t  *testing.T
	r  *rig
	c  net.Conn
	rd *wire.Reader
}

func (r *rig) dial(t *testing.T) *dconn {
	t.Helper()
	c := pipeControl(t, r.e.srv)
	return &dconn{t: t, r: r, c: c, rd: wire.NewReader(c, wire.ControlResponses)}
}

func (d *dconn) send(p []byte) error {
	d.t.Helper()
	return wire.Write(d.c, wire.ControlRequests, wire.TypeRequest, p)
}

func (d *dconn) mustSend(p []byte) {
	d.t.Helper()
	if err := d.send(p); err != nil {
		d.t.Fatalf("send: %v", err)
	}
}

func (d *dconn) read() []byte {
	d.t.Helper()
	f, err := d.rd.Next()
	if err != nil {
		d.t.Fatalf("read: %v", err)
	}
	return f.Payload
}

func (d *dconn) offer(b wire.LaunchBinding) (wire.LaunchAuthOffer, []byte) {
	d.t.Helper()
	o, err := wire.NewLaunchAuthOffer(wire.VersionRange{Min: 1, Max: 3}, b, d.r.dnonce)
	if err != nil {
		d.t.Fatal(err)
	}
	p, err := wire.EncodeLaunchAuthOffer(o)
	if err != nil {
		d.t.Fatal(err)
	}
	return o, p
}

// hello sends the offer and reads the holder's hello, which the daemon checks.
func (d *dconn) hello(b wire.LaunchBinding) (wire.LaunchAuthOffer, wire.LaunchAuthHello) {
	d.t.Helper()
	o, p := d.offer(b)
	d.mustSend(p)
	raw := d.read()
	h, err := wire.DecodeLaunchAuthHello(raw)
	if err != nil {
		d.t.Fatalf("hello %s: %v", raw, err)
	}
	if err := wire.VerifyLaunchAuthHello(d.r.secret, o, h); err != nil {
		d.t.Fatalf("the holder's hello does not verify: %v", err)
	}
	return o, h
}

// proof sends the daemon's proof for the hello.
func (d *dconn) proof(o wire.LaunchAuthOffer, h wire.LaunchAuthHello) {
	d.t.Helper()
	pr, err := wire.SealLaunchAuthProof(d.r.secret, o, h)
	if err != nil {
		d.t.Fatal(err)
	}
	p, err := wire.EncodeLaunchAuthProof(pr)
	if err != nil {
		d.t.Fatal(err)
	}
	d.mustSend(p)
}

// handshake runs the whole authentication.
func (d *dconn) handshake() (wire.LaunchAuthOffer, wire.LaunchAuthHello) {
	d.t.Helper()
	o, h := d.hello(d.r.binding)
	d.proof(o, h)
	return o, h
}

// refusal reads a refusal and checks that it is the code alone.
func (d *dconn) refusal(code string) wire.Response {
	d.t.Helper()
	raw := d.read()
	resp, err := wire.DecodeResponse(raw)
	if err != nil || resp.OK || resp.Code != code || resp.Text != "" || resp.Status != nil {
		d.t.Fatalf("answer %s, %v; want the refusal %q", raw, err, code)
	}
	return resp
}

// closed checks that the holder has ended the connection.
func (d *dconn) closed() {
	d.t.Helper()
	if f, err := d.rd.Next(); err == nil {
		d.t.Fatalf("a frame after the refusal: %q %s", f.Type, f.Payload)
	}
}

// refused checks the refusal, the end of the connection, the counter and the
// event that carries the reason.
func (d *dconn) refused(code string) {
	d.t.Helper()
	d.refusal(code)
	d.closed()
	d.r.e.waitCount(cntControlAuth, 1)
	ev := d.r.e.waitEvent("refusal "+code, named(eventlog.EventRefusal, code))
	if ev.Reason != code {
		d.t.Errorf("event reason %q", ev.Reason)
	}
}

func (r *rig) tickets() int {
	r.e.srv.mu.Lock()
	defer r.e.srv.mu.Unlock()
	return len(r.e.srv.tickets)
}

func (r *rig) sessionRunning(t *testing.T) {
	t.Helper()
	select {
	case <-r.e.sess.Done():
		t.Fatal("the session was stopped")
	default:
	}
}

func TestCF01(t *testing.T) {
	t.Run("WrongRole", func(t *testing.T) {
		r := newRig(t)
		// An offer that names another lead role: refused before any hello.
		other := r.binding
		other.Role = "other-lead"
		d := r.dial(t)
		_, p := d.offer(other)
		d.mustSend(p)
		d.refused(string(wire.RefuseBindingMismatch))
		// The holder's own MAC returned as the daemon's proof: refused, and the
		// spec is never read.
		d = r.dial(t)
		_, h := d.hello(r.binding)
		bad, err := wire.EncodeLaunchAuthProof(wire.LaunchAuthProof{Version: wire.LaunchAuthVersion, DaemonMAC: h.HolderMAC})
		if err != nil {
			t.Fatal(err)
		}
		d.mustSend(bad)
		d.refusal(string(wire.RefuseAuthFailed))
		d.closed()
		if err := d.send(r.spec); err == nil {
			t.Error("the spec was written to a connection the holder had closed")
		}
		if got := r.e.count(cntControlOther); got != 0 {
			t.Errorf("%s is %d: a spec may have been read", cntControlOther, got)
		}
	})

	t.Run("WrongEpoch", func(t *testing.T) {
		r := newRig(t)
		other := r.binding
		other.Epoch++
		d := r.dial(t)
		_, p := d.offer(other)
		d.mustSend(p)
		d.refused(string(wire.RefuseBindingMismatch))
		// A proof computed over another epoch.
		d = r.dial(t)
		o, h := d.hello(r.binding)
		in := wire.LaunchAuthInput{
			Version: h.Selected, Binding: o.Binding,
			DaemonNonce: mustHexBytes(t, o.DaemonNonce), HolderNonce: mustHexBytes(t, h.HolderNonce), SpecDigest: h.SpecDigest,
		}
		in.Binding.Epoch++
		mac, err := wire.LaunchAuthMAC(wire.AuthEndpointDaemon, r.secret, in)
		if err != nil {
			t.Fatal(err)
		}
		p, err = wire.EncodeLaunchAuthProof(wire.LaunchAuthProof{Version: wire.LaunchAuthVersion, DaemonMAC: hex.EncodeToString(mac)})
		if err != nil {
			t.Fatal(err)
		}
		d.mustSend(p)
		d.refused(string(wire.RefuseAuthFailed))
	})

	t.Run("WrongHome", func(t *testing.T) {
		r := newRig(t)
		other := r.binding
		other.Home = strings.Repeat("ba", 32)
		d := r.dial(t)
		_, p := d.offer(other)
		d.mustSend(p)
		d.refused(string(wire.RefuseBindingMismatch))
	})

	t.Run("WrongBinding", func(t *testing.T) {
		r := newRig(t)
		other := r.binding
		other.BindingID = "binding-2:test"
		d := r.dial(t)
		_, p := d.offer(other)
		d.mustSend(p)
		d.refused(string(wire.RefuseBindingMismatch))
	})

	t.Run("WrongHolder", func(t *testing.T) {
		r := newRig(t)
		for name, f := range map[string]func(b *wire.LaunchBinding){
			"authority":   func(b *wire.LaunchBinding) { b.Holder.Authority = strings.Repeat("dc", 32) },
			"store":       func(b *wire.LaunchBinding) { b.Holder.Store = "store-2" },
			"incarnation": func(b *wire.LaunchBinding) { b.Holder.Incarnation = strings.Repeat("fe", 16) },
		} {
			other := r.binding
			f(&other)
			d := r.dial(t)
			_, p := d.offer(other)
			d.mustSend(p)
			d.refused(string(wire.RefuseBindingMismatch))
			_ = name
		}
	})

	t.Run("WrongSecret", func(t *testing.T) {
		r := newRig(t)
		wrong := bytes.Clone(r.secret)
		wrong[0] ^= 0xff
		d := r.dial(t)
		o, h := d.hello(r.binding)
		// The daemon's check of the hello fails under the wrong secret.
		if err := wire.VerifyLaunchAuthHello(wrong, o, h); !errors.Is(err, wire.RefuseAuthFailed) {
			t.Fatalf("hello under the wrong secret: %v", err)
		}
		// And a proof made under it is refused.
		in := wire.LaunchAuthInput{
			Version: h.Selected, Binding: o.Binding,
			DaemonNonce: mustHexBytes(t, o.DaemonNonce), HolderNonce: mustHexBytes(t, h.HolderNonce), SpecDigest: h.SpecDigest,
		}
		mac, err := wire.LaunchAuthMAC(wire.AuthEndpointDaemon, wrong, in)
		if err != nil {
			t.Fatal(err)
		}
		p, err := wire.EncodeLaunchAuthProof(wire.LaunchAuthProof{Version: wire.LaunchAuthVersion, DaemonMAC: hex.EncodeToString(mac)})
		if err != nil {
			t.Fatal(err)
		}
		d.mustSend(p)
		d.refused(string(wire.RefuseAuthFailed))
		if err := d.send(r.spec); err == nil {
			t.Error("the spec was accepted after a bad proof")
		}
	})

	t.Run("ReplayedProof", func(t *testing.T) {
		r := newRig(t)
		// One good connection, whose offer and proof an attacker records.
		d := r.dial(t)
		o, h := d.hello(r.binding)
		offerBytes, err := wire.EncodeLaunchAuthOffer(o)
		if err != nil {
			t.Fatal(err)
		}
		pr, err := wire.SealLaunchAuthProof(r.secret, o, h)
		if err != nil {
			t.Fatal(err)
		}
		proofBytes, err := wire.EncodeLaunchAuthProof(pr)
		if err != nil {
			t.Fatal(err)
		}
		d.mustSend(proofBytes)
		d.mustSend(r.spec)
		if b := d.read(); string(b) != `{"ok":true}` {
			t.Fatalf("the first exchange: %s", b)
		}
		// The same offer on another connection draws another holder nonce, so
		// the recorded proof is not the proof of this hello.
		d2 := r.dial(t)
		d2.mustSend(offerBytes)
		h2, err := wire.DecodeLaunchAuthHello(d2.read())
		if err != nil {
			t.Fatal(err)
		}
		if h2.HolderNonce == h.HolderNonce || h2.HolderMAC == h.HolderMAC {
			t.Fatal("two connections got one holder nonce")
		}
		d2.mustSend(proofBytes)
		d2.refused(string(wire.RefuseAuthFailed))
	})

	t.Run("SpecBeforeProof", func(t *testing.T) {
		r := newRig(t)
		// The spec in the place of the proof.
		d := r.dial(t)
		d.hello(r.binding)
		d.mustSend(r.spec)
		d.refused(string(wire.RefuseAuthFailed))
		// A legacy request in the place of the proof.
		d = r.dial(t)
		d.hello(r.binding)
		d.mustSend([]byte(`{"op":"status","epoch":7}`))
		d.refused(string(wire.RefuseAuthFailed))
		// A v2 offer in the place of the proof.
		d = r.dial(t)
		d.hello(r.binding)
		d.mustSend(preStartFixture(t, "offer-v2"))
		d.refused(string(wire.RefuseAuthFailed))
		// The spec as the first frame is refused and agreed to nothing.
		d = r.dial(t)
		d.mustSend(r.spec)
		if resp, err := wire.DecodeResponse(d.read()); err != nil || resp.OK {
			t.Fatalf("a spec as the first frame: %+v, %v", resp, err)
		}
		d.closed()
		if got := r.e.count(cntControlAuth); got < 3 {
			t.Errorf("%s is %d, want at least 3", cntControlAuth, got)
		}
	})

	t.Run("ProofTimeout", func(t *testing.T) {
		r := newRig(t, func(c *Config) { c.HandshakeTimeout = 300 * time.Millisecond })
		d := r.dial(t)
		d.hello(r.binding)
		// The daemon says nothing more: the holder gives up at the deadline.
		start := time.Now()
		d.closed()
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("the holder waited %v for a proof", took)
		}
		r.e.waitCount(cntControlAuth, 1)
	})

	t.Run("UnauthenticatedRefused", func(t *testing.T) {
		r := newRig(t)
		tk, err := wire.NewTicket()
		if err != nil {
			t.Fatal(err)
		}
		for name, payload := range map[string][]byte{
			"v2 offer": preStartFixture(t, "offer-v2"),
			"status":   []byte(`{"op":"status","epoch":7}`),
			"stop":     []byte(`{"op":"stop","epoch":7}`),
			"ticket":   []byte(`{"op":"ticket","epoch":7,"role":"writer","ticket":"` + tk + `"}`),
			"release":  []byte(`{"op":"release-writer","epoch":7}`),
		} {
			t.Run(name, func(t *testing.T) {
				d := r.dial(t)
				d.mustSend(payload)
				d.refused(string(wire.RefuseAuthRequired))
			})
		}
		r.sessionRunning(t)
		if n := r.tickets(); n != 0 {
			t.Errorf("%d tickets were registered", n)
		}
		if got := r.e.count(cntControlAuth); got != 5 {
			t.Errorf("%s is %d, want 5", cntControlAuth, got)
		}
		// Still running after the others: an authenticated status answers.
		d := r.dial(t)
		d.handshake()
		d.mustSend([]byte(`{"op":"status","epoch":7}`))
		resp, err := wire.DecodeResponse(d.read())
		if err != nil || !resp.OK || resp.Status == nil {
			t.Fatalf("authenticated status: %+v, %v", resp, err)
		}
	})

	t.Run("AuthenticatedSpecAgrees", func(t *testing.T) {
		r := newRig(t)
		d := r.dial(t)
		o, h := d.hello(r.binding)
		if h.SpecDigest != r.want.SpecDigest || h.Build != r.want.Build || h.Selected != wire.LaunchAuthVersion {
			t.Errorf("hello %+v", h)
		}
		d.proof(o, h)
		d.mustSend(r.spec)
		if b := d.read(); string(b) != `{"ok":true}` {
			t.Fatalf("agreement: %s", b)
		}
		d.closed()
		r.sessionRunning(t)
		// A spec of another epoch, for the digest the holder expects, is
		// refused after the proof as it is in v2.
		other := bytes.Replace(r.spec, []byte(`"epoch":7`), []byte(`"epoch":8`), 1)
		r2 := newRig(t, func(c *Config) { c.Launch.SpecDigest = fmt.Sprintf("%x", sha256.Sum256(other)) })
		d = r2.dial(t)
		o, h = d.hello(r2.binding)
		d.proof(o, h)
		d.mustSend(other)
		if resp, err := wire.DecodeResponse(d.read()); err != nil || resp.OK || resp.Code != wire.CodeWrongEpoch {
			t.Fatalf("a spec of another epoch: %+v, %v", resp, err)
		}
		// A spec whose bytes are not the digest's.
		d = r.dial(t)
		o, h = d.hello(r.binding)
		d.proof(o, h)
		d.mustSend(append(bytes.Clone(r.spec), ' '))
		if resp, err := wire.DecodeResponse(d.read()); err != nil || resp.OK || resp.Code != string(wire.RefuseSpecDigest) {
			t.Fatalf("a spec of other bytes: %+v, %v", resp, err)
		}
	})

	t.Run("AuthenticatedLegacyRequest", func(t *testing.T) {
		r := newRig(t)
		d := r.dial(t)
		d.handshake()
		d.mustSend([]byte(`{"op":"status","epoch":7}`))
		resp, err := wire.DecodeResponse(d.read())
		if err != nil || !resp.OK || resp.Status == nil || resp.Status.Epoch != testEpoch {
			t.Fatalf("status: %+v, %v", resp, err)
		}
		d.closed() // exactly one request
		// A ticket is registered by an authenticated request.
		tk, err := wire.NewTicket()
		if err != nil {
			t.Fatal(err)
		}
		d = r.dial(t)
		d.handshake()
		d.mustSend([]byte(`{"op":"ticket","epoch":7,"role":"viewer","ticket":"` + tk + `"}`))
		if resp, err := wire.DecodeResponse(d.read()); err != nil || !resp.OK {
			t.Fatalf("ticket: %+v, %v", resp, err)
		}
		if n := r.tickets(); n != 1 {
			t.Errorf("%d tickets, want 1", n)
		}
		// The epoch check of dispatch applies after the proof.
		d = r.dial(t)
		d.handshake()
		d.mustSend([]byte(`{"op":"status","epoch":8}`))
		if resp, err := wire.DecodeResponse(d.read()); err != nil || resp.OK || resp.Code != wire.CodeWrongEpoch {
			t.Fatalf("status for another epoch: %+v, %v", resp, err)
		}
		// And stop stops the session.
		d = r.dial(t)
		d.handshake()
		d.mustSend([]byte(`{"op":"stop","epoch":7}`))
		if resp, err := wire.DecodeResponse(d.read()); err != nil || !resp.OK {
			t.Fatalf("stop: %+v, %v", resp, err)
		}
		select {
		case <-r.e.sess.Done():
		case <-time.After(patience):
			t.Fatal("the session did not stop")
		}
	})

	t.Run("ScratchRefusesAuthOffer", func(t *testing.T) {
		cfg, spec := preStartConfig(t)
		e := newEnv(t, "raw; say READY; wait", func(o *envOpts) {
			o.cfg = func(c *Config) { c.Launch, c.holderHello = cfg.Launch, cfg.holderHello }
		})
		r := &rig{e: e, secret: cf01Secret(), binding: cf01Binding(), spec: spec, dnonce: bytes.Repeat([]byte{0x41, 0x42}, 16)}
		d := r.dial(t)
		_, p := d.offer(r.binding)
		d.mustSend(p)
		d.refused(string(wire.RefuseAuthUnavailable))
		// Everything else is as it was: status, and the v2 exchange.
		d = r.dial(t)
		d.mustSend([]byte(`{"op":"status","epoch":7}`))
		if resp, err := wire.DecodeResponse(d.read()); err != nil || !resp.OK || resp.Status == nil {
			t.Fatalf("status: %+v, %v", resp, err)
		}
		d = r.dial(t)
		d.mustSend(preStartFixture(t, "offer-v2"))
		if b := d.read(); !bytes.Equal(b, preStartFixture(t, "hello-v2")) {
			t.Fatalf("v2 hello: %s", b)
		}
		d.mustSend(spec)
		if b := d.read(); string(b) != `{"ok":true}` {
			t.Fatalf("v2 agreement: %s", b)
		}
	})

	t.Run("ConfigRefusesBadAuth", func(t *testing.T) {
		secret := cf01Secret()
		cases := []struct {
			name string
			mod  func(a *LaunchAuth, c *Config)
		}{
			{"secret nil", func(a *LaunchAuth, c *Config) { a.Secret = nil }},
			{"secret short", func(a *LaunchAuth, c *Config) { a.Secret = a.Secret[:31] }},
			{"secret long", func(a *LaunchAuth, c *Config) { a.Secret = append(a.Secret, 1) }},
			{"secret zero", func(a *LaunchAuth, c *Config) { a.Secret = make([]byte, 32) }},
			{"binding role empty", func(a *LaunchAuth, c *Config) { a.Binding.Role = "" }},
			{"binding home", func(a *LaunchAuth, c *Config) { a.Binding.Home = "ab" }},
			{"binding id", func(a *LaunchAuth, c *Config) { a.Binding.BindingID = "a b" }},
			{"binding holder", func(a *LaunchAuth, c *Config) { a.Binding.Holder.Store = "" }},
			{"binding epoch 0", func(a *LaunchAuth, c *Config) { a.Binding.Epoch = 0 }},
			{"epoch differs", func(a *LaunchAuth, c *Config) { a.Binding.Epoch++ }},
			{"role differs", func(a *LaunchAuth, c *Config) { a.Binding.Role = "other-lead" }},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				e, _ := newBase(t, "raw; wait")
				a := &LaunchAuth{Binding: cf01Binding(), Secret: bytes.Clone(secret)}
				c.mod(a, &e.cfg)
				e.cfg.LaunchAuth = a
				srv, err := New(e.cfg)
				if err == nil {
					srv.Close()
					t.Fatal("New accepted the configuration")
				}
				if strings.Contains(err.Error(), hex.EncodeToString(secret)) || strings.Contains(err.Error(), string(secret)) {
					t.Errorf("the error carries the secret: %v", err)
				}
				for _, name := range []string{AttachSocket, ControlSocket} {
					if _, serr := os.Lstat(filepath.Join(e.dir, name)); !errors.Is(serr, os.ErrNotExist) {
						t.Errorf("%s exists after the refusal: %v", name, serr)
					}
				}
				// The session's subscriber slot is still free.
				e.cfg.LaunchAuth = nil
				if srv, err = New(e.cfg); err != nil {
					t.Fatalf("a good configuration after the refusal: %v", err)
				}
				srv.Close()
			})
		}
		// A start callback without a LaunchAuth is refused before any socket
		// exists, and naming the member.
		for name, mod := range map[string]func(c *Config){
			"DaemonProven": func(c *Config) { c.DaemonProven = func(ProvenKind) {} },
			"StatusServed": func(c *Config) { c.StatusServed = func(wire.StartPhase) {} },
		} {
			t.Run(name+" without LaunchAuth", func(t *testing.T) {
				e, _ := newBase(t, "raw; wait")
				mod(&e.cfg)
				e.cfg.LaunchAuth = nil
				srv, err := New(e.cfg)
				if err == nil {
					srv.Close()
					t.Fatal("New accepted the configuration")
				}
				if !strings.Contains(err.Error(), "Config."+name) {
					t.Errorf("the error does not name the member: %v", err)
				}
				for _, sock := range []string{AttachSocket, ControlSocket} {
					if _, serr := os.Lstat(filepath.Join(e.dir, sock)); !errors.Is(serr, os.ErrNotExist) {
						t.Errorf("%s exists after the refusal: %v", sock, serr)
					}
				}
				e.cfg.DaemonProven, e.cfg.StatusServed = nil, nil
				if srv, err = New(e.cfg); err != nil {
					t.Fatalf("a good configuration after the refusal: %v", err)
				}
				srv.Close()
			})
		}
		{
			e, _ := newBase(t, "raw; wait")
			rec := newStartRec()
			rec.mod(&e.cfg)
			e.cfg.LaunchAuth = &LaunchAuth{Binding: cf01Binding(), Secret: bytes.Clone(secret)}
			srv, err := New(e.cfg)
			if err != nil {
				t.Fatalf("both callbacks with a LaunchAuth: %v", err)
			}
			srv.Close()
		}
		// A good one is accepted, with the nonce source left to crypto/rand,
		// and the server keeps its own copy of the secret.
		e, _ := newBase(t, "raw; wait")
		a := &LaunchAuth{Binding: cf01Binding(), Secret: bytes.Clone(secret)}
		e.cfg.LaunchAuth = a
		srv, err := New(e.cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()
		clear(a.Secret)
		if got := srv.cfg.LaunchAuth; got == a || !bytes.Equal(got.Secret, secret) {
			t.Error("the server shares the caller's secret")
		}
	})

	t.Run("NonceFailureRefuses", func(t *testing.T) {
		for name, src := range map[string]io.Reader{
			"error":     &failReader{err: errors.New("no entropy")},
			"short":     &failReader{n: 16, err: io.EOF},
			"all zero":  zeroReader{},
			"read zero": &failReader{n: 0, err: io.ErrUnexpectedEOF},
		} {
			t.Run(name, func(t *testing.T) {
				r := newRig(t, func(c *Config) { c.LaunchAuth.Nonce = src })
				d := r.dial(t)
				_, p := d.offer(r.binding)
				d.mustSend(p)
				// No hello: the answer is the refusal.
				d.refused(string(wire.RefuseAuthFailed))
			})
		}
	})

	t.Run("SecretNeverLogged", func(t *testing.T) {
		r := newRig(t)
		var seen [][]byte // what the holder said that is not the hello
		take := func(d *dconn, code string) {
			d.t.Helper()
			raw := d.read()
			seen = append(seen, raw)
			if resp, err := wire.DecodeResponse(raw); err != nil || resp.Code != code {
				d.t.Fatalf("answer %s, %v; want %q", raw, err, code)
			}
		}
		var secrets [][]byte
		secrets = append(secrets, r.secret, r.dnonce)
		// A good exchange, and each way to fail.
		d := r.dial(t)
		o, h := d.hello(r.binding)
		d.proof(o, h)
		d.mustSend(r.spec)
		d.read()
		secrets = append(secrets, mustHexBytes(t, h.HolderNonce), mustHexBytes(t, h.HolderMAC))
		pr, err := wire.SealLaunchAuthProof(r.secret, o, h)
		if err != nil {
			t.Fatal(err)
		}
		secrets = append(secrets, mustHexBytes(t, pr.DaemonMAC))
		other := r.binding
		other.BindingID = "binding-2:test"
		d = r.dial(t)
		_, p := d.offer(other)
		d.mustSend(p)
		take(d, string(wire.RefuseBindingMismatch))
		d = r.dial(t)
		_, h2 := d.hello(r.binding)
		secrets = append(secrets, mustHexBytes(t, h2.HolderNonce), mustHexBytes(t, h2.HolderMAC))
		bad, _ := wire.EncodeLaunchAuthProof(wire.LaunchAuthProof{Version: wire.LaunchAuthVersion, DaemonMAC: h2.HolderMAC})
		d.mustSend(bad)
		take(d, string(wire.RefuseAuthFailed))
		d = r.dial(t)
		d.mustSend([]byte(`{"op":"stop","epoch":7}`))
		take(d, string(wire.RefuseAuthRequired))

		forms := func(b []byte) []string {
			return []string{string(b), hex.EncodeToString(b), strings.ToUpper(hex.EncodeToString(b)), fmt.Sprint(b), base64.StdEncoding.EncodeToString(b)}
		}
		var haystack []string
		for _, b := range seen {
			haystack = append(haystack, string(b))
		}
		r.e.waitEvent("the last refusal", named(eventlog.EventRefusal, string(wire.RefuseAuthRequired)))
		evs := r.e.eventsNow()
		for _, ev := range evs {
			haystack = append(haystack, fmt.Sprintf("%+v", ev))
		}
		files, err := os.ReadDir(r.e.logDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if b, err := os.ReadFile(filepath.Join(r.e.logDir, f.Name())); err == nil {
				haystack = append(haystack, string(b))
			}
		}
		for k, v := range r.e.sess.Counters() {
			haystack = append(haystack, fmt.Sprintf("%s=%d", k, v))
		}
		la := r.e.cfg.LaunchAuth
		haystack = append(haystack,
			fmt.Sprintf("%v|%+v|%#v|%s", la, la, la, la),
			fmt.Sprintf("%v|%+v|%#v", *la, *la, *la),
			fmt.Sprintf("%v|%+v", r.e.cfg, r.e.srv.cfg))
		for i, s := range secrets {
			for _, form := range forms(s) {
				for _, h := range haystack {
					if strings.Contains(h, form) {
						t.Errorf("secret material %d (%.8q...) appears in %.60q", i, form, h)
					}
				}
			}
		}
		// The refusals name only a reason.
		reasons := map[string]bool{}
		for _, ev := range evs {
			if ev.Event == eventlog.EventRefusal {
				reasons[ev.Reason] = true
				if ev.Digest != "" || ev.Counters != nil || ev.ClientCommand != "" {
					t.Errorf("a refusal event carries more than its reason: %+v", ev.Fields)
				}
			}
		}
		for _, want := range []string{string(wire.RefuseBindingMismatch), string(wire.RefuseAuthFailed), string(wire.RefuseAuthRequired)} {
			if !reasons[want] {
				t.Errorf("no refusal event with reason %q (have %v)", want, reasons)
			}
		}
	})

	for _, c := range boundCases { // bound viewer tickets: attach_bound_linux_test.go
		t.Run(c.name, c.f)
	}
	for _, c := range drainCases { // the drain of a managed holder: drain_linux_test.go
		t.Run(c.name, c.f)
	}
	t.Run("ProofSignalsOnce", func(t *testing.T) {
		rec := newStartRec()
		r := newRig(t, rec.mod)
		d := r.dial(t)
		d.handshake()
		// The callback ran before the holder read another frame: the next
		// frame is sent from here and is read only after the callback returned
		// (the pipe has no buffer, so the send waits for the holder's read).
		sent := make(chan struct{})
		go func() {
			defer close(sent)
			d.statusRequest()
		}()
		if k := rec.recvProven(t); k != ProvenProof {
			t.Fatalf("the kind is %q", k)
		}
		d.readStatus()
		<-sent
		// Two more whole handshakes signal nothing; no agreement was signalled.
		for range 2 {
			d := r.dial(t)
			d.handshake()
			d.statusRequest()
			d.readStatus()
		}
		if n := len(rec.proven); n != 0 {
			t.Errorf("DaemonProven was called %d more times", n)
		}
		// Each of the three answers is told, after its write; wait for each.
		for range 3 {
			if got := rec.recvServed(t); got != wire.StartWaiting {
				t.Errorf("the callback got %q", got)
			}
		}
	})

	t.Run("AgreementSignalsOnce", func(t *testing.T) {
		rec := newStartRec()
		r := newRig(t, rec.mod)
		d := r.dial(t)
		d.handshake()
		d.mustSend(r.spec)
		if k := rec.recvProven(t); k != ProvenProof {
			t.Fatalf("the first kind is %q", k)
		}
		// The holder's write of the answer is blocked on the pipe: the
		// agreement cannot have been signalled before the test reads it.
		if n := len(rec.proven); n != 0 {
			t.Fatalf("an agreement was signalled before the answer was read (%d)", n)
		}
		if b := d.read(); string(b) != `{"ok":true}` {
			t.Fatalf("agreement: %s", b)
		}
		if k := rec.recvProven(t); k != ProvenAgreement {
			t.Fatalf("the second kind is %q", k)
		}
		d.closed()
		// A second connection that agrees again signals nothing.
		r.settle(t, "again", func(t *testing.T, d *dconn) {
			d.handshake()
			d.mustSend(r.spec)
			if b := d.read(); string(b) != `{"ok":true}` {
				t.Fatalf("second agreement: %s", b)
			}
		})
		rec.quiet(t)
	})

	t.Run("RefusedProofSignalsNothing", func(t *testing.T) {
		rec := newStartRec()
		r := newRig(t, rec.mod)
		// A proof under another secret.
		wrong := bytes.Clone(r.secret)
		wrong[0] ^= 0xff
		d := r.dial(t)
		o, h := d.hello(r.binding)
		in := wire.LaunchAuthInput{
			Version: h.Selected, Binding: o.Binding,
			DaemonNonce: mustHexBytes(t, o.DaemonNonce), HolderNonce: mustHexBytes(t, h.HolderNonce), SpecDigest: h.SpecDigest,
		}
		mac, err := wire.LaunchAuthMAC(wire.AuthEndpointDaemon, wrong, in)
		if err != nil {
			t.Fatal(err)
		}
		bad, err := wire.EncodeLaunchAuthProof(wire.LaunchAuthProof{Version: wire.LaunchAuthVersion, DaemonMAC: hex.EncodeToString(mac)})
		if err != nil {
			t.Fatal(err)
		}
		d.mustSend(bad)
		d.refused(string(wire.RefuseAuthFailed))
		rec.quiet(t)
		// A replayed proof: recorded from a holder of the same secret and
		// binding, replayed to this one, which draws another nonce.
		src := newRig(t, func(c *Config) { c.LaunchAuth.Nonce = &seqReader{next: 0x20} })
		sd := src.dial(t)
		so, sh := sd.hello(src.binding)
		offerBytes, err := wire.EncodeLaunchAuthOffer(so)
		if err != nil {
			t.Fatal(err)
		}
		spr, err := wire.SealLaunchAuthProof(src.secret, so, sh)
		if err != nil {
			t.Fatal(err)
		}
		proofBytes, err := wire.EncodeLaunchAuthProof(spr)
		if err != nil {
			t.Fatal(err)
		}
		d = r.dial(t)
		d.mustSend(offerBytes)
		d.read()
		d.mustSend(proofBytes)
		d.refusal(string(wire.RefuseAuthFailed))
		d.closed()
		rec.quiet(t)
		// The spec in the place of the proof.
		d = r.dial(t)
		d.hello(r.binding)
		d.mustSend(r.spec)
		d.refusal(string(wire.RefuseAuthFailed))
		d.closed()
		rec.quiet(t)
		// A connection closed after the hello.
		d = r.dial(t)
		d.hello(r.binding)
		d.c.Close()
		r.e.waitEvent("a closed connection", named(eventlog.EventRefusal, "launch-auth-closed"))
		rec.quiet(t)
		// On a server that has its proof, a spec that is refused signals no
		// agreement: for another intent, and for another epoch.
		spec, digest := boundSpec(r.spec, otherIntent())
		r2 := newRig(t, rec.mod, func(c *Config) { c.Launch.SpecDigest = digest })
		d = r2.dial(t)
		d.handshake()
		if k := rec.recvProven(t); k != ProvenProof {
			t.Fatalf("the kind is %q", k)
		}
		d.mustSend(spec)
		d.refused(string(wire.RefuseBindingMismatch))
		rec.quiet(t)
		other := bytes.Replace(r.spec, []byte(`"epoch":7`), []byte(`"epoch":8`), 1)
		r3 := newRig(t, rec.mod, func(c *Config) { c.Launch.SpecDigest = fmt.Sprintf("%x", sha256.Sum256(other)) })
		d = r3.dial(t)
		d.handshake()
		if k := rec.recvProven(t); k != ProvenProof {
			t.Fatalf("the kind is %q", k)
		}
		d.mustSend(other)
		if resp, err := wire.DecodeResponse(d.read()); err != nil || resp.OK || resp.Code != wire.CodeWrongEpoch {
			t.Fatalf("a spec of another epoch: %+v, %v", resp, err)
		}
		d.closed()
		// A spec of other bytes is refused after the proof too.
		r.settle(t, "digest", func(t *testing.T, d *dconn) {
			d.handshake()
			d.mustSend(append(bytes.Clone(r.spec), ' '))
			if resp, err := wire.DecodeResponse(d.read()); err != nil || resp.OK {
				t.Fatalf("a spec of other bytes: %+v, %v", resp, err)
			}
		})
		if k := rec.recvProven(t); k != ProvenProof {
			t.Fatalf("the kind is %q", k)
		}
		rec.quiet(t)
	})

	t.Run("StatusServedSignalsAfterTheWrite", func(t *testing.T) {
		rec := newStartRec()
		r := newRig(t, rec.mod)
		for _, ph := range []wire.StartPhase{wire.StartPreparing, wire.StartLaunched, wire.StartReported, wire.StartJudged} {
			if err := r.e.srv.SetStart(wire.StartStatus{Phase: ph}); err != nil {
				t.Fatal(err)
			}
		}
		d := r.dial(t)
		d.handshake()
		rec.recvProven(t)
		d.statusRequest()
		// The holder's write is blocked on the pipe: the callback has not run.
		if n := len(rec.served); n != 0 {
			t.Fatalf("StatusServed ran before the answer was read (%d)", n)
		}
		resp := d.readStatus()
		if resp.Status.Start == nil || resp.Status.Start.Phase != wire.StartJudged {
			t.Fatalf("the answer carries %+v", resp.Status.Start)
		}
		if got := rec.recvServed(t); got != wire.StartJudged {
			t.Errorf("the callback got %q", got)
		}
		// A connection closed before the answer was read: the write fails and
		// nothing is called. The sub-test's end is the end of the exchange.
		r.settle(t, "closed before the read", func(t *testing.T, d *dconn) {
			d.handshake()
			d.statusRequest()
			d.c.Close()
		})
		rec.quiet(t)
		// A refusal, and another operation, call nothing.
		r.settle(t, "another epoch", func(t *testing.T, d *dconn) {
			d.handshake()
			d.mustSend([]byte(`{"op":"status","epoch":8}`))
			if resp, err := wire.DecodeResponse(d.read()); err != nil || resp.OK || resp.Code != wire.CodeWrongEpoch {
				t.Fatalf("status for another epoch: %+v, %v", resp, err)
			}
		})
		rec.quiet(t)
		r.settle(t, "ticket", func(t *testing.T, d *dconn) {
			tk, err := wire.NewTicket()
			if err != nil {
				t.Fatal(err)
			}
			d.handshake()
			d.mustSend([]byte(`{"op":"ticket","epoch":7,"role":"viewer","ticket":"` + tk + `"}`))
			if resp, err := wire.DecodeResponse(d.read()); err != nil || !resp.OK {
				t.Fatalf("ticket: %+v, %v", resp, err)
			}
		})
		rec.quiet(t)
		// The callback may call SetStart, and the next answer carries it.
		rec.onServed = func(p wire.StartPhase) {
			if p == wire.StartJudged {
				if err := r.e.srv.SetStart(wire.StartStatus{Phase: wire.StartReleased}); err != nil {
					t.Errorf("SetStart from the callback: %v", err)
				}
			}
		}
		d = r.dial(t)
		d.handshake()
		d.statusRequest()
		if got := d.readStatus().Status.Start; got == nil || got.Phase != wire.StartJudged {
			t.Fatalf("the answer carries %+v", got)
		}
		if got := rec.recvServed(t); got != wire.StartJudged {
			t.Errorf("the callback got %q", got)
		}
		d.closed()
		d = r.dial(t)
		d.handshake()
		d.statusRequest()
		if got := d.readStatus().Status.Start; got == nil || got.Phase != wire.StartReleased {
			t.Fatalf("the answer after the callback carries %+v", got)
		}
		if got := rec.recvServed(t); got != wire.StartReleased {
			t.Errorf("the callback got %q", got)
		}
	})

	t.Run("UnauthenticatedStatusSignalsNothing", func(t *testing.T) {
		rec := newStartRec()
		r := newRig(t, rec.mod)
		d := r.dial(t)
		d.statusRequest()
		d.refused(string(wire.RefuseAuthRequired))
		rec.quiet(t)
		// A scratch holder answers a status request with no start member, and
		// has no start status to set.
		cfg, spec := preStartConfig(t)
		e := newEnv(t, "raw; say READY; wait", func(o *envOpts) {
			o.cfg = func(c *Config) { c.Launch, c.holderHello = cfg.Launch, cfg.holderHello }
		})
		sr := &rig{e: e, secret: cf01Secret(), binding: cf01Binding(), spec: spec, dnonce: bytes.Repeat([]byte{0x41, 0x42}, 16)}
		sd := sr.dial(t)
		sd.statusRequest()
		raw := sd.read()
		if resp, err := wire.DecodeResponse(raw); err != nil || !resp.OK || resp.Status == nil || resp.Status.Start != nil {
			t.Fatalf("scratch status: %s, %v", raw, err)
		}
		if bytes.Contains(raw, []byte(`"start"`)) {
			t.Errorf("a scratch holder's answer has a start member: %s", raw)
		}
		if err := e.srv.SetStart(wire.StartStatus{Phase: wire.StartPreparing}); err == nil {
			t.Error("SetStart was accepted on a scratch holder")
		}
		if st, ok := e.srv.Start(); ok {
			t.Errorf("a scratch holder has a start status: %+v", st)
		}
	})

}

func mustHexBytes(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
