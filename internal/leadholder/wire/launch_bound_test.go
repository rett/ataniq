package wire_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/leadholder/wire"
)

// The J3 construction's MACs, for the fixture's secret, nonces, spec digest
// and binding without a launch intent. They are the golden MACs the exchange
// had before the launch intent was bound; no verifier may take them now.
const (
	j3HolderMAC = "459fc11c521c7191aa80097b298f3455f06d5f0fcfedf42d4fa1869bbcb92530"
	j3DaemonMAC = "0e45d2a778b70b8d399bfa58001652114e2e2ddaf333bfc2c28cb8bbe2bf3362"
)

func otherIntent() string { return strings.Repeat("45", 16) }

// offerFor is the fixture's offer for another launch.
func offerFor(f authFixtures, epoch uint64, intent string) wire.LaunchAuthOffer {
	o := f.offer
	o.Binding.Epoch, o.Binding.Intent = epoch, intent
	return o
}

// helloFor seals the holder's half for an offer, from the fixture's v2 hello
// and nonce.
func helloFor(t *testing.T, f authFixtures, o wire.LaunchAuthOffer) wire.LaunchAuthHello {
	t.Helper()
	h, err := wire.SealLaunchAuthHello(f.secret, o, f.v2, mustHex(t, f.v.HolderNonce))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestHolderLaunchBound(t *testing.T) {
	t.Run("HelloNamesLaunch", func(t *testing.T) {
		f := loadAuth(t)
		// The fixture carries the launch member, equal to the offer's binding.
		var raw struct {
			Launch struct {
				Epoch  uint64 `json:"role_epoch"`
				Intent string `json:"launch_intent"`
			} `json:"launch"`
		}
		if err := json.Unmarshal(f.helloB, &raw); err != nil {
			t.Fatal(err)
		}
		if raw.Launch.Epoch != f.offer.Binding.Epoch || raw.Launch.Intent != f.offer.Binding.Intent || raw.Launch.Intent == "" {
			t.Fatalf("the hello fixture names launch %+v, the offer's binding is %d, %q", raw.Launch, f.offer.Binding.Epoch, f.offer.Binding.Intent)
		}
		if !strings.Contains(string(f.helloB), `"launch":{"role_epoch":7,"launch_intent":"`+f.offer.Binding.Intent+`"}`) {
			t.Errorf("the hello fixture does not carry the launch member as written: %s", f.helloB)
		}
		if f.hello.Launch != f.offer.Binding.Launch() {
			t.Errorf("the decoded hello names %+v, the offer's binding is %+v", f.hello.Launch, f.offer.Binding.Launch())
		}
		// Sealing fills the launch from the offer.
		h := helloFor(t, f, f.offer)
		if h.Launch != f.offer.Binding.Launch() || h.HolderMAC != f.hello.HolderMAC || h.HolderNonce != f.hello.HolderNonce {
			t.Errorf("SealLaunchAuthHello names %+v", h.Launch)
		}
		if err := wire.VerifyLaunchAuthHello(f.secret, f.offer, h); err != nil {
			t.Fatalf("the daemon refused a hello that names the launch: %v", err)
		}
		// A hello that names another launch than the offer's is refused before
		// a MAC is computed, by every half that reads it, and no proof is made.
		for _, c := range []struct {
			name string
			l    wire.LaunchID
		}{
			{"epoch", wire.LaunchID{Epoch: h.Launch.Epoch + 1, Intent: h.Launch.Intent}},
			{"intent", wire.LaunchID{Epoch: h.Launch.Epoch, Intent: otherIntent()}},
			{"both", wire.LaunchID{Epoch: h.Launch.Epoch + 1, Intent: otherIntent()}},
		} {
			bad := h
			bad.Launch = c.l
			if err := wire.VerifyLaunchAuthHello(f.secret, f.offer, bad); !errors.Is(err, wire.RefuseBindingMismatch) {
				t.Errorf("%s: VerifyLaunchAuthHello: %v", c.name, err)
			}
			if proof, err := wire.SealLaunchAuthProof(f.secret, f.offer, bad); !errors.Is(err, wire.RefuseBindingMismatch) || proof != (wire.LaunchAuthProof{}) {
				t.Errorf("%s: a proof was made for a hello that names another launch: %+v, %v", c.name, proof, err)
			}
			if err := wire.VerifyLaunchAuthProof(f.secret, f.offer, bad, f.proof); !errors.Is(err, wire.RefuseBindingMismatch) {
				t.Errorf("%s: VerifyLaunchAuthProof: %v", c.name, err)
			}
		}
		// The refusal text holds no secret material and not the intent.
		bad := h
		bad.Launch.Intent = otherIntent()
		err := wire.VerifyLaunchAuthHello(f.secret, f.offer, bad)
		for _, leak := range []string{f.v.Secret, f.v.DaemonNonce, f.v.HolderNonce, f.v.HolderMAC, f.v.DaemonMAC, f.offer.Binding.Intent, otherIntent()} {
			if err != nil && strings.Contains(err.Error(), leak) {
				t.Errorf("a refusal text carries %q", leak[:8])
			}
		}
	})

	t.Run("OtherIntentRefused", func(t *testing.T) {
		f := loadAuth(t)
		other := offerFor(f, f.offer.Binding.Epoch, otherIntent())
		checkOtherLaunch(t, f, other)
	})

	t.Run("OtherEpochRefused", func(t *testing.T) {
		f := loadAuth(t)
		other := offerFor(f, f.offer.Binding.Epoch+1, f.offer.Binding.Intent)
		checkOtherLaunch(t, f, other)
	})

	t.Run("LaunchCodecStrict", func(t *testing.T) {
		f := loadAuth(t)
		type tc struct {
			name string
			f    func(m map[string]any)
		}
		bind := func(f func(b map[string]any)) func(m map[string]any) {
			return func(m map[string]any) { f(sub(m, "binding")) }
		}
		launch := func(f func(l map[string]any)) func(m map[string]any) {
			return func(m map[string]any) { f(sub(m, "launch")) }
		}
		set := func(key string, v any) func(m map[string]any) { return func(m map[string]any) { m[key] = v } }
		bad := []struct {
			name  string
			value any
		}{
			{"upper-case", strings.Repeat("AB", 16)},
			{"31 characters", strings.Repeat("ab", 15) + "a"},
			{"33 characters", strings.Repeat("ab", 16) + "a"},
			{"not hex", strings.Repeat("g", 32)},
			{"empty", ""},
			{"a number", 44444444444444444},
			{"null", nil},
			{"a list", []string{strings.Repeat("ab", 16)}},
		}
		var offerCases, helloCases []tc
		for _, b := range bad {
			b := b
			offerCases = append(offerCases, tc{"intent " + b.name, bind(func(m map[string]any) { m["launch_intent"] = b.value })})
			helloCases = append(helloCases, tc{"intent " + b.name, launch(func(m map[string]any) { m["launch_intent"] = b.value })})
		}
		offerCases = append(offerCases,
			tc{"intent missing", bind(func(m map[string]any) { delete(m, "launch_intent") })},
			tc{"intent at the top level instead", func(m map[string]any) {
				delete(sub(m, "binding"), "launch_intent")
				m["launch_intent"] = f.offer.Binding.Intent
			}},
		)
		helloCases = append(helloCases,
			tc{"launch missing", func(m map[string]any) { delete(m, "launch") }},
			tc{"launch null", set("launch", nil)},
			tc{"launch a string", set("launch", f.offer.Binding.Intent)},
			tc{"launch empty", set("launch", map[string]any{})},
			tc{"launch list", set("launch", []any{})},
			tc{"launch unknown member", launch(func(l map[string]any) { l["extra"] = 0 })},
			tc{"launch epoch missing", launch(func(l map[string]any) { delete(l, "role_epoch") })},
			tc{"launch intent missing", launch(func(l map[string]any) { delete(l, "launch_intent") })},
			tc{"launch epoch 0", launch(func(l map[string]any) { l["role_epoch"] = 0 })},
			tc{"launch epoch negative", launch(func(l map[string]any) { l["role_epoch"] = -1 })},
			tc{"launch epoch a string", launch(func(l map[string]any) { l["role_epoch"] = "7" })},
			tc{"launch epoch null", launch(func(l map[string]any) { l["role_epoch"] = nil })},
			tc{"launch wrong case", launch(func(l map[string]any) { l["Role_Epoch"] = l["role_epoch"]; delete(l, "role_epoch") })},
			tc{"launch member of the binding", func(m map[string]any) {
				m["launch"] = map[string]any{"epoch": 7, "launch_intent": f.offer.Binding.Intent}
			}},
		)
		for _, c := range offerCases {
			b := mutate(t, f.offerB, c.f)
			if _, err := wire.DecodeLaunchAuthOffer(b); !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("offer, %s: %v", c.name, err)
			}
			if _, _, a, err := wire.DecodeControlOpeningAuth(b); err == nil || a != nil {
				t.Errorf("opening, offer, %s: accepted", c.name)
			}
		}
		for _, c := range helloCases {
			b := mutate(t, f.helloB, c.f)
			if _, err := wire.DecodeLaunchAuthHello(b); !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("hello, %s: %v", c.name, err)
			}
		}
		// The encoders refuse the same: a binding or a hello with a bad intent
		// does not reach the wire, and a MAC is never computed over one.
		for _, intent := range []string{"", strings.Repeat("AB", 16), strings.Repeat("ab", 15), strings.Repeat("ab", 17), strings.Repeat("g", 32)} {
			o := f.offer
			o.Binding.Intent = intent
			if _, err := wire.EncodeLaunchAuthOffer(o); !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("encoded an offer with intent %q: %v", intent, err)
			}
			if _, err := wire.NewLaunchAuthOffer(wire.VersionRange{Min: 1, Max: 3}, o.Binding, mustHex(t, f.v.DaemonNonce)); !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("made an offer with intent %q: %v", intent, err)
			}
			in := f.v.input(t)
			in.Binding.Intent = intent
			if m, err := wire.LaunchAuthMAC(wire.AuthEndpointHolder, f.secret, in); m != nil || !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("a MAC over intent %q: %x, %v", intent, m, err)
			}
			if err := o.Binding.Validate(); !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("Binding.Validate accepted intent %q: %v", intent, err)
			}
			if err := (wire.LaunchID{Epoch: 1, Intent: intent}).Validate(); !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("LaunchID.Validate accepted intent %q: %v", intent, err)
			}
			h := f.hello
			h.Launch.Intent = intent
			if _, err := wire.EncodeLaunchAuthHello(h); !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("encoded a hello with launch intent %q: %v", intent, err)
			}
		}
		if err := (wire.LaunchID{Epoch: 0, Intent: f.offer.Binding.Intent}).Validate(); !errors.Is(err, wire.ErrInvalid) {
			t.Errorf("LaunchID.Validate accepted epoch 0: %v", err)
		}
		// An all-zero intent is not refused, as the launch record does not
		// refuse it.
		zero := f.offer
		zero.Binding.Intent = strings.Repeat("0", 32)
		if _, err := wire.EncodeLaunchAuthOffer(zero); err != nil {
			t.Errorf("an all-zero intent: %v", err)
		}
		if got := f.offer.Binding.Launch(); got != (wire.LaunchID{Epoch: 7, Intent: f.offer.Binding.Intent}) {
			t.Errorf("Binding.Launch is %+v", got)
		}
	})

	t.Run("J3ConstructionRefused", func(t *testing.T) {
		f := loadAuth(t)
		// The J3 construction, written out here from its rule: the v1 label and
		// no intent. Its MACs for the fixture's inputs are the two literals, so
		// they are the J3 vector and nothing else.
		j3 := func(endpoint string) []byte {
			b := []byte("ataniq.holder.launch-auth.v1\x00")
			for _, m := range [][]byte{
				[]byte(endpoint), []byte(strconv.Itoa(int(f.v.Version))),
				[]byte(f.v.Binding.Role), []byte(f.v.Binding.Home), []byte(f.v.Binding.BindingID),
				[]byte(f.v.Binding.Holder.Authority), []byte(f.v.Binding.Holder.Store), []byte(f.v.Binding.Holder.Incarnation),
				[]byte(strconv.FormatUint(f.v.Binding.Epoch, 10)),
				mustHex(t, f.v.DaemonNonce), mustHex(t, f.v.HolderNonce), []byte(f.v.SpecDigest),
			} {
				b = binary.BigEndian.AppendUint32(b, uint32(len(m)))
				b = append(b, m...)
			}
			return b
		}
		for endpoint, want := range map[string]string{"holder": j3HolderMAC, "daemon": j3DaemonMAC} {
			m := hmac.New(sha256.New, f.secret)
			m.Write(j3(endpoint))
			if got := hex.EncodeToString(m.Sum(nil)); got != want {
				t.Fatalf("the J3 rule gives %s for the %s, the literal is %s", got, endpoint, want)
			}
		}
		// The canonical bytes of the construction start with the v2 label, and
		// the J3 label starts no canonical byte string of it.
		label := hex.EncodeToString([]byte("ataniq.holder.launch-auth.v2\x00"))
		for _, c := range []string{f.v.CanonicalHolder, f.v.CanonicalDaemon, hex.EncodeToString(canonicalOf("holder", f.v)), hex.EncodeToString(canonicalOf("daemon", f.v))} {
			if !strings.HasPrefix(c, label) {
				t.Errorf("canonical bytes do not start with the v2 label: %.80s", c)
			}
		}
		// Neither a J3 MAC nor one over J3 bytes verifies, whatever the intent.
		for _, intent := range []string{f.offer.Binding.Intent, otherIntent(), strings.Repeat("0", 32), strings.Repeat("f", 32)} {
			in := f.v.input(t)
			in.Binding.Intent = intent
			for endpoint, old := range map[wire.LaunchAuthEndpoint]string{wire.AuthEndpointHolder: j3HolderMAC, wire.AuthEndpointDaemon: j3DaemonMAC} {
				mac, err := wire.LaunchAuthMAC(endpoint, f.secret, in)
				if err != nil {
					t.Fatal(err)
				}
				if hex.EncodeToString(mac) == old {
					t.Errorf("the %s MAC of intent %q is the J3 MAC", endpoint, intent)
				}
			}
			offer := offerFor(f, f.offer.Binding.Epoch, intent)
			hello := helloFor(t, f, offer)
			hello.HolderMAC = j3HolderMAC
			if err := wire.VerifyLaunchAuthHello(f.secret, offer, hello); !errors.Is(err, wire.RefuseAuthFailed) {
				t.Errorf("a J3 holder MAC, intent %q: %v", intent, err)
			}
			if proof, err := wire.SealLaunchAuthProof(f.secret, offer, hello); !errors.Is(err, wire.RefuseAuthFailed) || proof != (wire.LaunchAuthProof{}) {
				t.Errorf("a proof was made for a J3 holder MAC: %+v, %v", proof, err)
			}
			good := helloFor(t, f, offer)
			if err := wire.VerifyLaunchAuthProof(f.secret, offer, good, wire.LaunchAuthProof{Version: wire.LaunchAuthVersion, DaemonMAC: j3DaemonMAC}); !errors.Is(err, wire.RefuseAuthFailed) {
				t.Errorf("a J3 daemon MAC, intent %q: %v", intent, err)
			}
		}
		// A MAC of the J3 label over the new members does not verify either.
		bytes3 := []byte(strings.Replace(string(canonicalOf("holder", f.v)), "launch-auth.v2", "launch-auth.v1", 1))
		m := hmac.New(sha256.New, f.secret)
		m.Write(bytes3)
		h := f.hello
		h.HolderMAC = hex.EncodeToString(m.Sum(nil))
		if err := wire.VerifyLaunchAuthHello(f.secret, f.offer, h); !errors.Is(err, wire.RefuseAuthFailed) {
			t.Errorf("a MAC of the J3 label over the new members: %v", err)
		}
	})
}

// checkOtherLaunch checks one other launch (another intent, or another role
// epoch) against the fixture's: every MAC differs, a hello sealed for one does
// not verify against the other, and a proof made for one does not verify for
// the other.
func checkOtherLaunch(t *testing.T, f authFixtures, other wire.LaunchAuthOffer) {
	t.Helper()
	if other.Binding == f.offer.Binding {
		t.Fatal("the other launch is the same")
	}
	// The MACs differ, for each endpoint.
	for _, e := range []wire.LaunchAuthEndpoint{wire.AuthEndpointHolder, wire.AuthEndpointDaemon} {
		in := f.v.input(t)
		a, err := wire.LaunchAuthMAC(e, f.secret, in)
		if err != nil {
			t.Fatal(err)
		}
		in.Binding = other.Binding
		b, err := wire.LaunchAuthMAC(e, f.secret, in)
		if err != nil {
			t.Fatal(err)
		}
		if hmac.Equal(a, b) {
			t.Errorf("the %s MAC is the same for another launch", e)
		}
	}
	helloX, helloY := helloFor(t, f, f.offer), helloFor(t, f, other)
	if helloX.HolderMAC == helloY.HolderMAC {
		t.Error("the holder MAC is the same for another launch")
	}
	// A hello sealed for one launch does not verify against the other's offer:
	// it names the wrong launch, and a hello that names the right one with
	// the other's MAC fails the MAC.
	if err := wire.VerifyLaunchAuthHello(f.secret, other, helloX); !errors.Is(err, wire.RefuseBindingMismatch) {
		t.Errorf("a hello sealed for one launch verified for the other: %v", err)
	}
	if err := wire.VerifyLaunchAuthHello(f.secret, f.offer, helloY); !errors.Is(err, wire.RefuseBindingMismatch) {
		t.Errorf("a hello sealed for the other launch verified for this one: %v", err)
	}
	moved := helloX
	moved.Launch = other.Binding.Launch()
	if err := wire.VerifyLaunchAuthHello(f.secret, other, moved); !errors.Is(err, wire.RefuseAuthFailed) {
		t.Errorf("a MAC made for one launch carried to a hello that names the other: %v", err)
	}
	if proof, err := wire.SealLaunchAuthProof(f.secret, other, moved); !errors.Is(err, wire.RefuseAuthFailed) || proof != (wire.LaunchAuthProof{}) {
		t.Errorf("a proof was made for a moved MAC: %+v, %v", proof, err)
	}
	// A proof sealed for one launch does not verify for the other, with the
	// hello and offer of either.
	proofX, err := wire.SealLaunchAuthProof(f.secret, f.offer, helloX)
	if err != nil {
		t.Fatal(err)
	}
	proofY, err := wire.SealLaunchAuthProof(f.secret, other, helloY)
	if err != nil {
		t.Fatal(err)
	}
	if proofX.DaemonMAC == proofY.DaemonMAC {
		t.Error("the daemon MAC is the same for another launch")
	}
	for name, c := range map[string]struct {
		o wire.LaunchAuthOffer
		h wire.LaunchAuthHello
		p wire.LaunchAuthProof
	}{
		"proof for the other, offer and hello for this": {f.offer, helloX, proofY},
		"proof for this, offer and hello for the other": {other, helloY, proofX},
	} {
		err := wire.VerifyLaunchAuthProof(f.secret, c.o, c.h, c.p)
		if !errors.Is(err, wire.RefuseAuthFailed) && !errors.Is(err, wire.RefuseBindingMismatch) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := wire.VerifyLaunchAuthProof(f.secret, f.offer, helloX, proofX); err != nil {
		t.Errorf("the proof of this launch: %v", err)
	}
	if err := wire.VerifyLaunchAuthProof(f.secret, other, helloY, proofY); err != nil {
		t.Errorf("the proof of the other launch: %v", err)
	}
	// A proof for the other launch with this launch's hello and the other's
	// offer: the hello names the wrong launch.
	if err := wire.VerifyLaunchAuthProof(f.secret, other, helloX, proofY); !errors.Is(err, wire.RefuseBindingMismatch) {
		t.Errorf("a hello for one launch with an offer for the other: %v", err)
	}
}
