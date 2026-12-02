//go:build linux

package serve

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/wire"
)

var intentMember = regexp.MustCompile(`"intent_id":"[^"]*"`)

// boundSpec renders a launch spec for a launch intent and returns it with its
// digest, the one a holder for that launch expects. The fixture's own intent is
// the scratch one (a v2 holder has no bound intent).
func boundSpec(spec []byte, intent string) ([]byte, string) {
	out := intentMember.ReplaceAll(spec, []byte(`"intent_id":"`+intent+`"`))
	sum := sha256.Sum256(out)
	return out, hex.EncodeToString(sum[:])
}

// otherIntent is a valid launch intent that is not the rig's.
func otherIntent() string { return strings.Repeat("6b", 16) }

// proofOver sends a proof that is made over another binding than the offer's:
// the daemon's MAC of the changed launch, with the right nonces and digest.
func (d *dconn) proofOver(o wire.LaunchAuthOffer, h wire.LaunchAuthHello, mod func(*wire.LaunchBinding)) {
	d.t.Helper()
	in := wire.LaunchAuthInput{
		Version: h.Selected, Binding: o.Binding,
		DaemonNonce: mustHexBytes(d.t, o.DaemonNonce), HolderNonce: mustHexBytes(d.t, h.HolderNonce), SpecDigest: h.SpecDigest,
	}
	mod(&in.Binding)
	mac, err := wire.LaunchAuthMAC(wire.AuthEndpointDaemon, d.r.secret, in)
	if err != nil {
		d.t.Fatal(err)
	}
	p, err := wire.EncodeLaunchAuthProof(wire.LaunchAuthProof{Version: wire.LaunchAuthVersion, DaemonMAC: hex.EncodeToString(mac)})
	if err != nil {
		d.t.Fatal(err)
	}
	d.mustSend(p)
}

// onlyReason checks that the refusal event carries the reason and nothing else
// the intent could be in.
func onlyReason(t *testing.T, r *rig, code string) {
	t.Helper()
	ev := r.e.waitEvent("refusal "+code, named(eventlog.EventRefusal, code))
	if !reflect.DeepEqual(ev.Fields, eventlog.Fields{Reason: code}) {
		t.Errorf("the refusal event carries %+v, want the reason alone", ev.Fields)
	}
}

// untouched checks that the session still runs and no ticket was registered.
func (r *rig) untouched(t *testing.T) {
	t.Helper()
	r.sessionRunning(t)
	if n := r.tickets(); n != 0 {
		t.Errorf("%d tickets are registered", n)
	}
}

func TestHolderLaunchBound(t *testing.T) {
	t.Run("HelloNamesLaunch", func(t *testing.T) {
		r := newRig(t)
		if r.binding.Intent == "" || r.binding.Epoch != testEpoch {
			t.Fatalf("the rig's launch is %d, %q", r.binding.Epoch, r.binding.Intent)
		}
		d := r.dial(t)
		o, p := d.offer(r.binding)
		d.mustSend(p)
		raw := d.read()
		want := `"launch":{"role_epoch":7,"launch_intent":"` + r.binding.Intent + `"}`
		if !bytes.Contains(raw, []byte(want)) {
			t.Fatalf("the hello does not carry %s: %s", want, raw)
		}
		h, err := wire.DecodeLaunchAuthHello(raw)
		if err != nil {
			t.Fatal(err)
		}
		if h.Launch != r.binding.Launch() {
			t.Fatalf("the hello names %+v, the binding is %+v", h.Launch, r.binding.Launch())
		}
		if err := wire.VerifyLaunchAuthHello(r.secret, o, h); err != nil {
			t.Fatalf("the daemon half refused the hello: %v", err)
		}
		d.proof(o, h)
		// The spec of the bound launch is agreed.
		d.mustSend(r.spec)
		if b := d.read(); string(b) != `{"ok":true}` {
			t.Fatalf("agreement: %s", b)
		}
		d.closed()
		var spec wire.LaunchSpec
		if err := json.Unmarshal(r.spec, &spec); err != nil || spec.Epoch != r.binding.Epoch || spec.IntentID != r.binding.Intent {
			t.Fatalf("the rig's spec is for %d, %q: %v", spec.Epoch, spec.IntentID, err)
		}
		r.untouched(t)
	})

	t.Run("OtherIntentRefused", func(t *testing.T) {
		r := newRig(t)
		// (a) An offer for another intent, with the right epoch: no hello.
		other := r.binding
		other.Intent = otherIntent()
		d := r.dial(t)
		_, p := d.offer(other)
		d.mustSend(p)
		d.refused(string(wire.RefuseBindingMismatch))
		onlyReason(t, r, string(wire.RefuseBindingMismatch))
		if got := r.e.count(cntControlAuth); got != 1 {
			t.Errorf("%s is %d, want 1", cntControlAuth, got)
		}
		r.untouched(t)
		// (b) A proof over another intent: refused, and the spec is never read.
		d = r.dial(t)
		o, h := d.hello(r.binding)
		d.proofOver(o, h, func(b *wire.LaunchBinding) { b.Intent = otherIntent() })
		d.refusal(string(wire.RefuseAuthFailed))
		d.closed()
		if err := d.send(r.spec); err == nil {
			t.Error("the spec was written to a connection the holder had closed")
		}
		if got := r.e.count(cntControlOther); got != 0 {
			t.Errorf("%s is %d: a spec may have been read", cntControlOther, got)
		}
		r.untouched(t)
		// (c) After a good proof, a spec for another intent, whose digest is
		// the one the holder expects: refused, connection ended, no OK.
		spec, digest := boundSpec(r.spec, otherIntent())
		if bytes.Equal(spec, r.spec) {
			t.Fatal("the other spec is the bound one")
		}
		r2 := newRig(t, func(c *Config) { c.Launch.SpecDigest = digest })
		d = r2.dial(t)
		d.handshake()
		d.mustSend(spec)
		d.refused(string(wire.RefuseBindingMismatch))
		onlyReason(t, r2, string(wire.RefuseBindingMismatch))
		r2.untouched(t)
		if got := r2.e.count(cntControlEpoch); got != 0 {
			t.Errorf("%s is %d: the epoch was not the reason", cntControlEpoch, got)
		}
		// The bound spec is still agreed by a rig that expects it.
		d = r.dial(t)
		d.handshake()
		d.mustSend(r.spec)
		if b := d.read(); string(b) != `{"ok":true}` {
			t.Fatalf("agreement after the refusals: %s", b)
		}
	})

	t.Run("OtherEpochRefused", func(t *testing.T) {
		r := newRig(t)
		// (a) An offer for another role epoch with the same intent: no hello.
		other := r.binding
		other.Epoch++
		d := r.dial(t)
		_, p := d.offer(other)
		d.mustSend(p)
		d.refused(string(wire.RefuseBindingMismatch))
		onlyReason(t, r, string(wire.RefuseBindingMismatch))
		r.untouched(t)
		// (b) A proof over another epoch.
		d = r.dial(t)
		o, h := d.hello(r.binding)
		d.proofOver(o, h, func(b *wire.LaunchBinding) { b.Epoch++ })
		d.refusal(string(wire.RefuseAuthFailed))
		d.closed()
		if got := r.e.count(cntControlOther); got != 0 {
			t.Errorf("%s is %d: a spec may have been read", cntControlOther, got)
		}
		r.untouched(t)
		// (c) After a good proof, a spec for another epoch with the bound
		// intent: wrong-epoch, as before.
		spec := bytes.Replace(r.spec, []byte(`"epoch":7`), []byte(`"epoch":8`), 1)
		sum := sha256.Sum256(spec)
		r2 := newRig(t, func(c *Config) { c.Launch.SpecDigest = hex.EncodeToString(sum[:]) })
		d = r2.dial(t)
		d.handshake()
		d.mustSend(spec)
		if resp, err := wire.DecodeResponse(d.read()); err != nil || resp.OK || resp.Code != wire.CodeWrongEpoch {
			t.Fatalf("a spec of another epoch: %+v, %v", resp, err)
		}
		d.closed()
		r2.untouched(t)
	})

	t.Run("UnnamedOfferRefused", func(t *testing.T) {
		r := newRig(t)
		d := r.dial(t)
		_, p := d.offer(r.binding)
		var m map[string]any
		if err := json.Unmarshal(p, &m); err != nil {
			t.Fatal(err)
		}
		delete(m["binding"].(map[string]any), "launch_intent")
		j3, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(j3, []byte("launch_intent")) {
			t.Fatal("the offer still names the intent")
		}
		d.mustSend(j3)
		// A refusal and nothing else: no hello.
		raw := d.read()
		resp, err := wire.DecodeResponse(raw)
		if err != nil || resp.OK || resp.Code != wire.CodeBadRequest {
			t.Fatalf("answer %s, %v; want a bad request", raw, err)
		}
		d.closed()
		r.e.waitCount(cntControlOther, 1)
		if got := r.e.count(cntControlAuth); got != 0 {
			t.Errorf("%s is %d: the offer reached the exchange", cntControlAuth, got)
		}
		r.untouched(t)
		// The exchange of the right binding still works.
		d = r.dial(t)
		d.handshake()
		d.mustSend(r.spec)
		if b := d.read(); string(b) != `{"ok":true}` {
			t.Fatalf("agreement after the refusal: %s", b)
		}
	})

	t.Run("ConfigRefusesBadIntent", func(t *testing.T) {
		secret := cf01Secret()
		for _, c := range []struct{ name, intent string }{
			{"empty", ""},
			{"upper-case", strings.Repeat("AB", 16)},
			{"31 hex", strings.Repeat("ab", 15) + "a"},
			{"33 hex", strings.Repeat("ab", 16) + "a"},
			{"not hex", strings.Repeat("xy", 16)},
		} {
			t.Run(c.name, func(t *testing.T) {
				e, _ := newBase(t, "raw; wait")
				a := &LaunchAuth{Binding: cf01Binding(), Secret: bytes.Clone(secret)}
				a.Binding.Intent = c.intent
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
					if _, serr := os.Lstat(filepath.Join(e.dir, name)); !os.IsNotExist(serr) {
						t.Errorf("%s exists after the refusal: %v", name, serr)
					}
				}
				// The session's subscriber slot is still free, and a good
				// configuration is accepted.
				a.Binding.Intent = cf01Binding().Intent
				if srv, err = New(e.cfg); err != nil {
					t.Fatalf("a good configuration after the refusal: %v", err)
				}
				srv.Close()
			})
		}
	})

	t.Run("ManagedHolderNamesLaunch", func(t *testing.T) {
		m := newManaged(t)
		d := m.dialDaemon()
		_, h := d.handshake()
		if h.Launch != m.binding.Launch() || h.Launch.Intent == "" {
			t.Fatalf("the managed holder's hello names %+v, the binding is %+v", h.Launch, m.binding.Launch())
		}
		// An offer for another intent from the enrolled daemon is refused.
		other := m.binding
		other.Intent = otherIntent()
		d = m.dialDaemon()
		_, p := d.offer(other)
		d.mustSend(p)
		d.refused(string(wire.RefuseBindingMismatch))
		onlyReason(t, m.rig, string(wire.RefuseBindingMismatch))
	})

	t.Run("ScratchSpecUnchanged", func(t *testing.T) {
		cfg, spec := preStartConfig(t)
		e := newEnv(t, "raw; say READY; wait", func(o *envOpts) {
			o.cfg = func(c *Config) { c.Launch, c.holderHello = cfg.Launch, cfg.holderHello }
		})
		if !bytes.Contains(spec, []byte(`"intent_id":"intent-7"`)) {
			t.Fatal("the scratch spec fixture changed")
		}
		r := &rig{e: e, secret: cf01Secret(), binding: cf01Binding(), spec: spec, dnonce: bytes.Repeat([]byte{0x41, 0x42}, 16)}
		d := r.dial(t)
		d.mustSend(preStartFixture(t, "offer-v2"))
		if b := d.read(); !bytes.Equal(b, preStartFixture(t, "hello-v2")) {
			t.Fatalf("v2 hello: %s", b)
		}
		d.mustSend(spec)
		if b := d.read(); string(b) != `{"ok":true}` {
			t.Fatalf("v2 agreement: %s", b)
		}
		// An authenticated offer is still unavailable.
		d = r.dial(t)
		_, p := d.offer(r.binding)
		d.mustSend(p)
		d.refused(string(wire.RefuseAuthUnavailable))
	})
}
