package wire_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/leadholder/wire"
)

// authVector is testdata/prestart/auth-vector-v3.json: fixed test bytes and
// the MACs of the construction, computed outside this package.
type authVector struct {
	Secret          string             `json:"secret"`
	DaemonNonce     string             `json:"daemon_nonce"`
	HolderNonce     string             `json:"holder_nonce"`
	SpecDigest      string             `json:"spec_digest"`
	Version         uint16             `json:"version"`
	Binding         wire.LaunchBinding `json:"binding"`
	CanonicalHolder string             `json:"canonical_holder"`
	CanonicalDaemon string             `json:"canonical_daemon"`
	HolderMAC       string             `json:"holder_mac"`
	DaemonMAC       string             `json:"daemon_mac"`
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func loadAuthVector(t *testing.T) authVector {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "prestart", "auth-vector-v3.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v authVector
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func (v authVector) input(t *testing.T) wire.LaunchAuthInput {
	t.Helper()
	return wire.LaunchAuthInput{
		Version: v.Version, Binding: v.Binding,
		DaemonNonce: mustHex(t, v.DaemonNonce), HolderNonce: mustHex(t, v.HolderNonce), SpecDigest: v.SpecDigest,
	}
}

// canonicalOf builds the canonical bytes a second time, from the rule written
// in the design, without the package's code.
func canonicalOf(endpoint string, v authVector) []byte {
	b := []byte("ataniq.holder.launch-auth.v2\x00")
	for _, m := range [][]byte{
		[]byte(endpoint), []byte(strconv.Itoa(int(v.Version))),
		[]byte(v.Binding.Role), []byte(v.Binding.Home), []byte(v.Binding.BindingID),
		[]byte(v.Binding.Holder.Authority), []byte(v.Binding.Holder.Store), []byte(v.Binding.Holder.Incarnation),
		[]byte(strconv.FormatUint(v.Binding.Epoch, 10)), []byte(v.Binding.Intent),
		mustHexNoT(v.DaemonNonce), mustHexNoT(v.HolderNonce), []byte(v.SpecDigest),
	} {
		var n [4]byte
		binary.BigEndian.PutUint32(n[:], uint32(len(m)))
		b = append(b, n[:]...)
		b = append(b, m...)
	}
	return b
}

func mustHexNoT(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

// authFixtures reads the offer, hello and proof fixtures through the real
// frame reader and decoders.
type authFixtures struct {
	v      authVector
	secret []byte
	offer  wire.LaunchAuthOffer
	hello  wire.LaunchAuthHello
	proof  wire.LaunchAuthProof
	// v2 is the v2 hello the holder's answer was made from.
	v2                                    wire.ControlHello
	offerB, helloB, proofB, v2OfferB, v2B []byte
}

func loadAuth(t *testing.T) authFixtures {
	t.Helper()
	var f authFixtures
	var err error
	f.v = loadAuthVector(t)
	f.secret = mustHex(t, f.v.Secret)
	f.offerB = preStartFixture(t, "auth-offer-v3", wire.ControlRequests)
	f.helloB = preStartFixture(t, "auth-hello-v3", wire.ControlResponses)
	f.proofB = preStartFixture(t, "auth-proof-v3", wire.ControlRequests)
	f.v2OfferB = preStartFixture(t, "offer-v2", wire.ControlRequests)
	f.v2B = preStartFixture(t, "hello-v2", wire.ControlResponses)
	if f.offer, err = wire.DecodeLaunchAuthOffer(f.offerB); err != nil {
		t.Fatal(err)
	}
	if f.hello, err = wire.DecodeLaunchAuthHello(f.helloB); err != nil {
		t.Fatal(err)
	}
	if f.proof, err = wire.DecodeLaunchAuthProof(f.proofB); err != nil {
		t.Fatal(err)
	}
	if f.v2, err = wire.DecodeControlHello(f.v2B); err != nil {
		t.Fatal(err)
	}
	return f
}

// mutate decodes a payload into a tree, applies f and encodes it again.
func mutate(t *testing.T, payload []byte, f func(m map[string]any)) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(payload, &m); err != nil {
		t.Fatal(err)
	}
	f(m)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func sub(m map[string]any, key string) map[string]any { return m[key].(map[string]any) }

func TestCF01(t *testing.T) {
	t.Run("AuthVectorGolden", func(t *testing.T) {
		f := loadAuth(t)
		for _, c := range []struct {
			endpoint  wire.LaunchAuthEndpoint
			canonical string
			mac       string
		}{
			{wire.AuthEndpointHolder, f.v.CanonicalHolder, f.v.HolderMAC},
			{wire.AuthEndpointDaemon, f.v.CanonicalDaemon, f.v.DaemonMAC},
		} {
			name := string(c.endpoint)
			own := canonicalOf(name, f.v)
			if hex.EncodeToString(own) != c.canonical {
				t.Errorf("%s: the canonical bytes of the rule are not the fixture's", name)
			}
			m := hmac.New(sha256.New, f.secret)
			m.Write(mustHex(t, c.canonical))
			if got := hex.EncodeToString(m.Sum(nil)); got != c.mac {
				t.Errorf("%s: HMAC of the fixture's canonical bytes is %s, fixture says %s", name, got, c.mac)
			}
			got, err := wire.LaunchAuthMAC(c.endpoint, f.secret, f.v.input(t))
			if err != nil || hex.EncodeToString(got) != c.mac {
				t.Errorf("%s: LaunchAuthMAC is %x, %v, want %s", name, got, err, c.mac)
			}
		}
		if f.v.HolderMAC == f.v.DaemonMAC {
			t.Error("the two endpoints have one MAC")
		}
		// The three payloads are the bytes the halves make, in the shapes the
		// decoders read.
		if f.hello.HolderMAC != f.v.HolderMAC || f.proof.DaemonMAC != f.v.DaemonMAC {
			t.Error("the payload fixtures carry other MACs than the vector")
		}
		offer, err := wire.NewLaunchAuthOffer(wire.VersionRange{Min: 1, Max: 3}, f.v.Binding, mustHex(t, f.v.DaemonNonce))
		if err != nil {
			t.Fatal(err)
		}
		b, err := wire.EncodeLaunchAuthOffer(offer)
		expectBytes(t, f.offerB, b, err)
		hello, err := wire.SealLaunchAuthHello(f.secret, offer, f.v2, mustHex(t, f.v.HolderNonce))
		if err != nil {
			t.Fatal(err)
		}
		b, err = wire.EncodeLaunchAuthHello(hello)
		expectBytes(t, f.helloB, b, err)
		if err := wire.VerifyLaunchAuthHello(f.secret, offer, hello); err != nil {
			t.Fatalf("the daemon refused the holder's hello: %v", err)
		}
		proof, err := wire.SealLaunchAuthProof(f.secret, offer, hello)
		if err != nil {
			t.Fatal(err)
		}
		b, err = wire.EncodeLaunchAuthProof(proof)
		expectBytes(t, f.proofB, b, err)
		if err := wire.VerifyLaunchAuthProof(f.secret, offer, hello, proof); err != nil {
			t.Fatalf("the holder refused the daemon's proof: %v", err)
		}
		// The agreed hello passes the spec checks at version 3, as v2 does.
		spec := preStartFixture(t, "launch-spec-v1", wire.ControlRequests)
		want := wire.LaunchRequirements{
			Build:      wire.HolderBuild{Module: "ataniq", Version: "v1.0.0", Revision: "abc123"},
			Pack:       wire.PackIdentity{Name: "sample@1.0.0+r1", DeclarationDigest: "b42d849b14aa2fd6ad03d886d0ab30efa195bfbba30478f850394e164d417e5f"},
			SpecDigest: f.v.SpecDigest, HookFrame: 1, Session: true,
		}
		if s, err := wire.NegotiateLaunchAuth(offer.Range, &hello, want, spec); err != nil || s.Epoch != 7 {
			t.Fatalf("spec at version 3: %+v, %v", s, err)
		}
		if _, err := wire.NegotiateLaunchAuth(offer.Range, nil, want, spec); err != wire.RefuseLaunchVersion {
			t.Fatalf("spec without a hello: %v", err)
		}
		// A secret of the wrong size or all zero never computes a MAC.
		for _, s := range [][]byte{nil, f.secret[:31], append(bytes.Clone(f.secret), 0), make([]byte, 32)} {
			if m, err := wire.LaunchAuthMAC(wire.AuthEndpointHolder, s, f.v.input(t)); m != nil || !errors.Is(err, wire.ErrLaunchSecret) {
				t.Errorf("a secret of %d bytes: %x, %v", len(s), m, err)
			}
			if err := wire.VerifyLaunchAuthHello(s, offer, hello); !errors.Is(err, wire.ErrLaunchSecret) {
				t.Errorf("verify with a secret of %d bytes: %v", len(s), err)
			}
		}
	})

	t.Run("AuthCodecStrict", func(t *testing.T) {
		f := loadAuth(t)
		type tc struct {
			name string
			f    func(m map[string]any)
		}
		bind := func(f func(b map[string]any)) func(m map[string]any) {
			return func(m map[string]any) { f(sub(m, "binding")) }
		}
		holder := func(f func(h map[string]any)) func(m map[string]any) {
			return func(m map[string]any) { f(sub(sub(m, "binding"), "holder")) }
		}
		set := func(key string, v any) func(m map[string]any) { return func(m map[string]any) { m[key] = v } }
		drop := func(key string) func(m map[string]any) { return func(m map[string]any) { delete(m, key) } }
		offerCases := []tc{
			{"unknown top-level field", set("extra", 0)},
			{"unknown binding field", bind(func(b map[string]any) { b["extra"] = 0 })},
			{"unknown holder field", holder(func(h map[string]any) { h["extra"] = 0 })},
			{"wrong case of a field", func(m map[string]any) { m["Range"] = m["range"]; delete(m, "range") }},
			{"version 2", set("version", 2)},
			{"version 4", set("version", 4)},
			{"range min 0", set("range", map[string]any{"min": 0, "max": 3})},
			{"range reversed", set("range", map[string]any{"min": 3, "max": 1})},
			{"missing version", drop("version")},
			{"missing range", drop("range")},
			{"missing binding", drop("binding")},
			{"missing daemon nonce", drop("daemon_nonce")},
			{"null binding", set("binding", nil)},
			{"missing role", bind(func(b map[string]any) { delete(b, "role") })},
			{"missing home", bind(func(b map[string]any) { delete(b, "home") })},
			{"missing binding id", bind(func(b map[string]any) { delete(b, "binding_id") })},
			{"missing holder", bind(func(b map[string]any) { delete(b, "holder") })},
			{"missing epoch", bind(func(b map[string]any) { delete(b, "epoch") })},
			{"missing authority", holder(func(h map[string]any) { delete(h, "authority") })},
			{"missing store", holder(func(h map[string]any) { delete(h, "store") })},
			{"missing incarnation", holder(func(h map[string]any) { delete(h, "incarnation") })},
			{"epoch 0", bind(func(b map[string]any) { b["epoch"] = 0 })},
			{"epoch negative", bind(func(b map[string]any) { b["epoch"] = -1 })},
			{"epoch a string", bind(func(b map[string]any) { b["epoch"] = "7" })},
			{"empty role", bind(func(b map[string]any) { b["role"] = "" })},
			{"role over 128 bytes", bind(func(b map[string]any) { b["role"] = strings.Repeat("r", 129) })},
			{"role with a control character", bind(func(b map[string]any) { b["role"] = "a\nb" })},
			{"home upper-case", bind(func(b map[string]any) { b["home"] = strings.Repeat("AB", 32) })},
			{"home short", bind(func(b map[string]any) { b["home"] = strings.Repeat("ab", 31) + "a" })},
			{"home long", bind(func(b map[string]any) { b["home"] = strings.Repeat("ab", 33) })},
			{"home not hex", bind(func(b map[string]any) { b["home"] = strings.Repeat("g", 64) })},
			{"binding id empty", bind(func(b map[string]any) { b["binding_id"] = "" })},
			{"binding id over 128 bytes", bind(func(b map[string]any) { b["binding_id"] = strings.Repeat("b", 129) })},
			{"binding id with a slash", bind(func(b map[string]any) { b["binding_id"] = "a/b" })},
			{"binding id with a space", bind(func(b map[string]any) { b["binding_id"] = "a b" })},
			{"authority upper-case", holder(func(h map[string]any) { h["authority"] = strings.Repeat("AB", 32) })},
			{"authority short", holder(func(h map[string]any) { h["authority"] = strings.Repeat("ab", 16) })},
			{"store empty", holder(func(h map[string]any) { h["store"] = "" })},
			{"store over 64 bytes", holder(func(h map[string]any) { h["store"] = strings.Repeat("s", 65) })},
			{"store with a colon", holder(func(h map[string]any) { h["store"] = "a:b" })},
			{"incarnation upper-case", holder(func(h map[string]any) { h["incarnation"] = strings.Repeat("AB", 16) })},
			{"incarnation 64 characters", holder(func(h map[string]any) { h["incarnation"] = strings.Repeat("ab", 32) })},
			{"incarnation short", holder(func(h map[string]any) { h["incarnation"] = strings.Repeat("ab", 15) })},
			{"nonce upper-case", set("daemon_nonce", strings.Repeat("AB", 32))},
			{"nonce short", set("daemon_nonce", strings.Repeat("ab", 31))},
			{"nonce long", set("daemon_nonce", strings.Repeat("ab", 33))},
			{"nonce zero", set("daemon_nonce", strings.Repeat("00", 32))},
			{"nonce not hex", set("daemon_nonce", strings.Repeat("zz", 32))},
		}
		for _, c := range offerCases {
			b := mutate(t, f.offerB, c.f)
			if _, err := wire.DecodeLaunchAuthOffer(b); !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("offer, %s: %v", c.name, err)
			}
			if _, _, _, err := wire.DecodeControlOpeningAuth(b); err == nil {
				t.Errorf("opening, offer, %s: accepted", c.name)
			}
		}
		helloCases := []tc{
			{"unknown field", set("extra", 0)},
			{"v2 version", set("version", 2)},
			{"selected 2", set("selected", 2)},
			{"selected outside the range", set("range", map[string]any{"min": 1, "max": 2})},
			{"missing nonce", drop("holder_nonce")},
			{"missing mac", drop("holder_mac")},
			{"missing spec digest", drop("spec_digest")},
			{"missing session", drop("session")},
			{"missing build", drop("build_id")},
			{"nonce zero", set("holder_nonce", strings.Repeat("00", 32))},
			{"nonce short", set("holder_nonce", strings.Repeat("ab", 31))},
			{"nonce upper-case", set("holder_nonce", strings.Repeat("AB", 32))},
			{"mac upper-case", set("holder_mac", strings.ToUpper(f.v.HolderMAC))},
			{"mac short", set("holder_mac", f.v.HolderMAC[:62])},
			{"mac long", set("holder_mac", f.v.HolderMAC+"00")},
			{"mac empty", set("holder_mac", "")},
			{"spec digest upper-case", set("spec_digest", strings.ToUpper(f.v.SpecDigest))},
			{"hooks repeated", set("hook_frames", []int{1, 1})},
		}
		for _, c := range helloCases {
			b := mutate(t, f.helloB, c.f)
			if _, err := wire.DecodeLaunchAuthHello(b); !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("hello, %s: %v", c.name, err)
			}
		}
		proofCases := []tc{
			{"unknown field", set("extra", 0)},
			{"version 2", set("version", 2)},
			{"missing version", drop("version")},
			{"missing mac", drop("daemon_mac")},
			{"mac upper-case", set("daemon_mac", strings.ToUpper(f.v.DaemonMAC))},
			{"mac short", set("daemon_mac", f.v.DaemonMAC[:62])},
			{"mac empty", set("daemon_mac", "")},
		}
		for _, c := range proofCases {
			b := mutate(t, f.proofB, c.f)
			if _, err := wire.DecodeLaunchAuthProof(b); !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("proof, %s: %v", c.name, err)
			}
		}
		// A repeated key, data after the object and an oversized buffer.
		for _, b := range [][]byte{
			bytes.Replace(f.proofB, []byte(`"version":3`), []byte(`"version":3,"version":3`), 1),
			append(bytes.Clone(f.proofB), []byte(`{}`)...),
		} {
			if _, err := wire.DecodeLaunchAuthProof(b); !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("proof %s: %v", b, err)
			}
		}
		big := bytes.Repeat([]byte(" "), wire.MaxControlPayload+1)
		_, a := wire.DecodeLaunchAuthOffer(big)
		_, b := wire.DecodeLaunchAuthHello(big)
		_, c := wire.DecodeLaunchAuthProof(big)
		_, _, _, d := wire.DecodeControlOpeningAuth(big)
		for _, err := range []error{a, b, c, d} {
			if !errors.Is(err, wire.ErrTooLarge) {
				t.Errorf("oversized buffer: %v", err)
			}
		}
		// Every payload is only its own kind.
		spec := preStartFixture(t, "launch-spec-v1", wire.ControlRequests)
		status := []byte(`{"op":"status","epoch":7}`)
		kinds := map[string][]byte{"auth offer": f.offerB, "auth hello": f.helloB, "auth proof": f.proofB, "v2 offer": f.v2OfferB, "v2 hello": f.v2B, "spec": spec, "status": status}
		for name, p := range kinds {
			_, e1 := wire.DecodeLaunchAuthOffer(p)
			_, e2 := wire.DecodeLaunchAuthHello(p)
			_, e3 := wire.DecodeLaunchAuthProof(p)
			for i, want := range []string{"auth offer", "auth hello", "auth proof"} {
				got := []error{e1, e2, e3}[i]
				if (got == nil) != (name == want) {
					t.Errorf("a %s read as an %s: %v", name, want, got)
				}
			}
		}
		// The encoders refuse what the decoders refuse.
		bad := f.offer
		bad.Binding.Epoch = 0
		if _, err := wire.EncodeLaunchAuthOffer(bad); !errors.Is(err, wire.ErrInvalid) {
			t.Errorf("encoded an offer for epoch 0: %v", err)
		}
		if _, err := wire.NewLaunchAuthOffer(wire.VersionRange{Min: 1, Max: 2}, f.v.Binding, mustHex(t, f.v.DaemonNonce)); err != wire.RefuseNoVersion {
			t.Errorf("an offer whose range lacks 3: %v", err)
		}
		for _, n := range [][]byte{nil, make([]byte, 32), mustHex(t, f.v.DaemonNonce)[:31]} {
			if _, err := wire.NewLaunchAuthOffer(wire.VersionRange{Min: 1, Max: 3}, f.v.Binding, n); !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("an offer with a nonce of %d bytes: %v", len(n), err)
			}
		}
	})

	t.Run("EveryMemberBound", func(t *testing.T) {
		f := loadAuth(t)
		base := f.v.input(t)
		flip := func(raw []byte) []byte { r := bytes.Clone(raw); r[0] ^= 0xff; return r }
		type variant struct {
			name     string
			endpoint wire.LaunchAuthEndpoint
			in       func(in *wire.LaunchAuthInput)
		}
		same := wire.AuthEndpointHolder
		vs := []variant{
			{"endpoint", wire.AuthEndpointDaemon, func(in *wire.LaunchAuthInput) {}},
			{"version", same, func(in *wire.LaunchAuthInput) { in.Version = 4 }},
			{"role", same, func(in *wire.LaunchAuthInput) { in.Binding.Role = "project/other" }},
			{"home", same, func(in *wire.LaunchAuthInput) { in.Binding.Home = strings.Repeat("12", 32) }},
			{"binding id", same, func(in *wire.LaunchAuthInput) { in.Binding.BindingID = "binding-2:test" }},
			{"authority", same, func(in *wire.LaunchAuthInput) { in.Binding.Holder.Authority = strings.Repeat("23", 32) }},
			{"store", same, func(in *wire.LaunchAuthInput) { in.Binding.Holder.Store = "store-2" }},
			{"incarnation", same, func(in *wire.LaunchAuthInput) { in.Binding.Holder.Incarnation = strings.Repeat("34", 16) }},
			{"epoch", same, func(in *wire.LaunchAuthInput) { in.Binding.Epoch = 8 }},
			{"intent", same, func(in *wire.LaunchAuthInput) { in.Binding.Intent = strings.Repeat("45", 16) }},
			{"daemon nonce", same, func(in *wire.LaunchAuthInput) { in.DaemonNonce = flip(in.DaemonNonce) }},
			{"holder nonce", same, func(in *wire.LaunchAuthInput) { in.HolderNonce = flip(in.HolderNonce) }},
			{"spec digest", same, func(in *wire.LaunchAuthInput) { in.SpecDigest = strings.Repeat("ab", 32) }},
			{"spec digest empty", same, func(in *wire.LaunchAuthInput) { in.SpecDigest = "" }},
			// The length prefixes keep the members apart: bytes moved from
			// one member to the next are another message.
			{"role into binding id", same, func(in *wire.LaunchAuthInput) {
				in.Binding.Role, in.Binding.BindingID = "project/lea", "d"+in.Binding.BindingID
			}},
			// The intent has a fixed length, so a byte cannot move between it
			// and the epoch without leaving its form: the nearest valid move
			// takes the intent's first character into the epoch and makes
			// up the intent's length at its end.
			{"epoch into intent", same, func(in *wire.LaunchAuthInput) {
				in.Binding.Epoch = 74
				in.Binding.Intent = in.Binding.Intent[1:] + "4"
			}},
			{"store into incarnation", same, func(in *wire.LaunchAuthInput) {
				in.Binding.Holder.Store = "store-"
				in.Binding.Holder.Incarnation = "1" + in.Binding.Holder.Incarnation[1:]
			}},
		}
		ref, err := wire.LaunchAuthMAC(same, f.secret, base)
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]string{hex.EncodeToString(ref): "the base"}
		for _, v := range vs {
			in := base
			in.DaemonNonce, in.HolderNonce = bytes.Clone(base.DaemonNonce), bytes.Clone(base.HolderNonce)
			v.in(&in)
			mac, err := wire.LaunchAuthMAC(v.endpoint, f.secret, in)
			if err != nil {
				t.Errorf("%s: %v", v.name, err)
				continue
			}
			if hmac.Equal(mac, ref) {
				t.Errorf("changing the %s does not change the MAC", v.name)
			}
			if other, dup := seen[hex.EncodeToString(mac)]; dup {
				t.Errorf("the %s and %s give one MAC", v.name, other)
			}
			seen[hex.EncodeToString(mac)] = v.name
		}
		other := bytes.Clone(f.secret)
		other[31] ^= 1
		if mac, err := wire.LaunchAuthMAC(same, other, base); err != nil || hmac.Equal(mac, ref) {
			t.Errorf("another secret gives the same MAC: %v", err)
		}
		// The halves bind them too: a hello for another binding fails.
		wrong := f.offer
		wrong.Binding.Holder.Store = "store-2"
		if err := wire.VerifyLaunchAuthHello(f.secret, wrong, f.hello); !errors.Is(err, wire.RefuseAuthFailed) {
			t.Errorf("hello for another binding: %v", err)
		}
		wrong = f.offer
		wrong.DaemonNonce = hex.EncodeToString(flip(mustHex(t, f.offer.DaemonNonce)))
		if err := wire.VerifyLaunchAuthHello(f.secret, wrong, f.hello); !errors.Is(err, wire.RefuseAuthFailed) {
			t.Errorf("hello for another daemon nonce: %v", err)
		}
		h := f.hello
		h.SpecDigest = strings.Repeat("ab", 32)
		if err := wire.VerifyLaunchAuthHello(f.secret, f.offer, h); !errors.Is(err, wire.RefuseAuthFailed) {
			t.Errorf("hello with another spec digest: %v", err)
		}
		h = f.hello
		h.HolderNonce = hex.EncodeToString(flip(mustHex(t, f.hello.HolderNonce)))
		if err := wire.VerifyLaunchAuthHello(f.secret, f.offer, h); !errors.Is(err, wire.RefuseAuthFailed) {
			t.Errorf("hello with another holder nonce: %v", err)
		}
		if err := wire.VerifyLaunchAuthProof(f.secret, wrong, f.hello, f.proof); !errors.Is(err, wire.RefuseAuthFailed) {
			t.Errorf("proof for another daemon nonce: %v", err)
		}
		p := f.proof
		p.DaemonMAC = strings.Repeat("0", 64)
		if err := wire.VerifyLaunchAuthProof(f.secret, f.offer, f.hello, p); !errors.Is(err, wire.RefuseAuthFailed) {
			t.Errorf("proof with another MAC: %v", err)
		}
	})

	t.Run("ReflectedMACRefused", func(t *testing.T) {
		f := loadAuth(t)
		// The holder's own MAC returned as the daemon's proof.
		p := wire.LaunchAuthProof{Version: wire.LaunchAuthVersion, DaemonMAC: f.hello.HolderMAC}
		if err := wire.VerifyLaunchAuthProof(f.secret, f.offer, f.hello, p); !errors.Is(err, wire.RefuseAuthFailed) {
			t.Errorf("the holder's MAC accepted as the daemon's: %v", err)
		}
		// The daemon's proof presented as the holder's MAC.
		h := f.hello
		h.HolderMAC = f.proof.DaemonMAC
		if err := wire.VerifyLaunchAuthHello(f.secret, f.offer, h); !errors.Is(err, wire.RefuseAuthFailed) {
			t.Errorf("the daemon's MAC accepted as the holder's: %v", err)
		}
		// The daemon never proves itself to a hello that did not prove itself.
		if proof, err := wire.SealLaunchAuthProof(f.secret, f.offer, h); !errors.Is(err, wire.RefuseAuthFailed) || proof != (wire.LaunchAuthProof{}) {
			t.Errorf("a proof was made for a reflected hello: %+v, %v", proof, err)
		}
		// Each label alone computes its own MAC and not the other's.
		holder, err1 := wire.LaunchAuthMAC(wire.AuthEndpointHolder, f.secret, f.v.input(t))
		daemon, err2 := wire.LaunchAuthMAC(wire.AuthEndpointDaemon, f.secret, f.v.input(t))
		if err1 != nil || err2 != nil || hmac.Equal(holder, daemon) {
			t.Errorf("holder and daemon MACs: %v, %v, equal %v", err1, err2, hmac.Equal(holder, daemon))
		}
		if _, err := wire.LaunchAuthMAC("peer", f.secret, f.v.input(t)); !errors.Is(err, wire.ErrInvalid) {
			t.Errorf("an unknown endpoint label: %v", err)
		}
		// The error texts hold none of the secret material.
		for _, err := range []error{
			wire.VerifyLaunchAuthProof(f.secret, f.offer, f.hello, p),
			wire.VerifyLaunchAuthHello(f.secret, f.offer, h),
		} {
			for _, leak := range []string{f.v.Secret, f.v.DaemonNonce, f.v.HolderNonce, f.v.HolderMAC, f.v.DaemonMAC} {
				if strings.Contains(err.Error(), leak) {
					t.Errorf("an error text carries %q", leak[:8])
				}
			}
		}
	})

	t.Run("V2FixturesUnchanged", func(t *testing.T) {
		// The v2 fixtures are the bytes scratch holders and daemons already
		// speak. Their hashes are pinned, and they still decode and encode as
		// before.
		pins := map[string]string{
			"offer-v2":       "3ec6cbabffe9f0ccb9dd676d0aeae55dbbb6b4a1b6ab85de3934352dfe3d32c1",
			"hello-v2":       "0397064f67e89e345a2df957f20b65b625f7d9f8c2dc1459323c0e1e6854d7e3",
			"launch-spec-v1": "9fa09898a45171af266102ce216972f45e9b5bd4f72b574538f51f88769970a0",
			"status-v1":      "2e14d1a5e96ae5770ff949ac64c18c99e3e56cd8b0ce68c6b7e586b6e61cfef0",
		}
		for name, want := range pins {
			b, err := os.ReadFile(filepath.Join("testdata", "prestart", name+".json"))
			if err != nil {
				t.Fatal(err)
			}
			if got := hex.EncodeToString(sum(b)); got != want {
				t.Errorf("%s.json changed: sha256 %s", name, got)
			}
		}
		f := loadAuth(t)
		offer, err := wire.DecodeControlOffer(f.v2OfferB)
		if err != nil {
			t.Fatal(err)
		}
		b, err := wire.EncodeControlOffer(offer)
		expectBytes(t, f.v2OfferB, b, err)
		b, err = wire.EncodeControlHello(f.v2)
		expectBytes(t, f.v2B, b, err)
		// The opening decoder of v2 reads what it read, and the sibling reads
		// the same of every v2 form.
		spec := preStartFixture(t, "launch-spec-v1", wire.ControlRequests)
		for _, p := range [][]byte{f.v2OfferB, spec, []byte(`{"op":"status","epoch":7}`), []byte(`{"version":2,"range":{"min":2,"max":1}}`)} {
			r1, o1, e1 := wire.DecodeControlOpening(p)
			r2, o2, a2, e2 := wire.DecodeControlOpeningAuth(p)
			if r1 != r2 || (o1 == nil) != (o2 == nil) || (o1 != nil && *o1 != *o2) || a2 != nil || !sameErr(e1, e2) {
				t.Errorf("%s: v2 opening %+v %+v %v, sibling %+v %+v %+v %v", p, r1, o1, e1, r2, o2, a2, e2)
			}
		}
		// The v2 decoders know nothing of the new payloads.
		for name, p := range map[string][]byte{"offer": f.offerB, "hello": f.helloB, "proof": f.proofB} {
			if _, err := wire.DecodeControlOffer(p); !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("v2 offer decoder read the auth %s: %v", name, err)
			}
			if _, err := wire.DecodeControlHello(p); !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("v2 hello decoder read the auth %s: %v", name, err)
			}
			if _, err := wire.DecodeRequest(p); !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("legacy request decoder read the auth %s: %v", name, err)
			}
			if _, _, err := wire.DecodeControlOpening(p); !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("v2 opening decoder read the auth %s: %v", name, err)
			}
		}
		// The sibling recognizes the authenticated offer, and only it.
		req, o, a, err := wire.DecodeControlOpeningAuth(f.offerB)
		if err != nil || req != (wire.Request{}) || o != nil || a == nil || *a != f.offer {
			t.Errorf("opening of the auth offer: %+v %+v %+v %v", req, o, a, err)
		}
		if _, _, _, err := wire.DecodeControlOpeningAuth(f.proofB); !errors.Is(err, wire.ErrInvalid) {
			t.Errorf("opening of a proof: %v", err)
		}
		// The v2 hello still negotiates a launch at version 2 and not at 3.
		want := wire.LaunchRequirements{
			Build:      wire.HolderBuild{Module: "ataniq", Version: "v1.0.0", Revision: "abc123"},
			Pack:       wire.PackIdentity{Name: "sample@1.0.0+r1", DeclarationDigest: "b42d849b14aa2fd6ad03d886d0ab30efa195bfbba30478f850394e164d417e5f"},
			SpecDigest: f.v.SpecDigest, HookFrame: 1, Session: true,
		}
		if s, err := wire.NegotiateLaunch(offer.Range, &f.v2, want, spec); err != nil || s.Epoch != 7 {
			t.Errorf("v2 launch: %+v, %v", s, err)
		}
		h3 := f.v2
		h3.Version, h3.Range, h3.Selected = wire.LaunchAuthVersion, wire.VersionRange{Min: 1, Max: 3}, wire.LaunchAuthVersion
		if _, err := wire.NegotiateLaunch(wire.VersionRange{Min: 1, Max: 3}, &h3, want, spec); !errors.Is(err, wire.ErrInvalid) {
			t.Errorf("the v2 negotiation took a version 3 hello: %v", err)
		}
	})
}

func sum(b []byte) []byte { s := sha256.Sum256(b); return s[:] }

func sameErr(a, b error) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a == b || a.Error() == b.Error()
}
