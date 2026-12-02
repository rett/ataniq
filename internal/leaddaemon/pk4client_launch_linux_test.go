package leaddaemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/launchpolicy"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/pack"
	"ataniq/internal/pack/packtest"
)

// The launch with the spec, against the synthetic alpha pack: its policy, a
// terminal snapshot in a mode with a recognizer, the spec launchpolicy.Expand
// renders, encoded once with the binding's epoch and intent.

var pk4AlphaPack = wire.PackIdentity{Name: "alpha@1.0+r1", DeclarationDigest: strings.Repeat("c", 64)}

// pk4Intent is the test's profile intent: the digest of the requested bytes
// and the view they decode to.
func pk4Intent(raw []byte) (string, launchpolicy.View, error) {
	var v launchpolicy.View
	err := json.Unmarshal(raw, &v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), v, err
}

func pk4Digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// pk4Trial is one launch: its input and the wire spec its bytes encode.
type pk4Trial struct {
	in   pk4LaunchInput
	spec wire.LaunchSpec
}

func pk4NewTrial(t *testing.T) *pk4Trial {
	t.Helper()
	p, err := launchpolicy.Decode(packtest.AlphaPolicy(), packtest.AlphaHelp())
	if err != nil {
		t.Fatal(err)
	}
	b := pk4TestBinding()
	s := launchpolicy.Snapshot{
		Pack: packtest.Alpha.Name(), Version: "1.0", Role: b.Role, Transport: pack.Terminal,
		Mode: "m-plan", Recognizer: "plan", Model: "m-x",
	}
	s.Requested, err = json.Marshal(launchpolicy.View{Pack: s.Pack, Version: s.Version, Mode: s.Mode, Model: s.Model})
	if err != nil {
		t.Fatal(err)
	}
	s.ProfileDigest, _, _ = pk4Intent(s.Requested)
	l := pack.Launch{
		Argv:            []string{"alpha-cli", "--mode={permission_mode}", "--model={model}"},
		Env:             map[string]string{"ALPHA_OPT": "1"},
		Grammars:        map[pack.Slot]string{pack.ModelSlot: "^[a-z][a-z0-9.-]{0,31}$"},
		PermissionModes: []pack.PermissionMode{{Name: "m-plan", Lead: true}},
	}
	rendered, r := launchpolicy.Expand(p, l, s)
	if r != nil {
		t.Fatal(r)
	}
	x := &pk4Trial{
		in: pk4LaunchInput{
			Rendered: rendered, Policy: p, Snapshot: s, Intent: pk4Intent,
			Want: wire.LaunchRequirements{Build: pk4Build, Pack: pk4AlphaPack, HookFrame: 1, Session: true},
		},
		spec: wire.LaunchSpec{
			Version: wire.LaunchSpecVersion, Pack: pk4AlphaPack, RegistryID: b.Role, Epoch: b.Epoch, IntentID: b.Intent,
			RequestedProfile: s.Requested, ProfileDigest: s.ProfileDigest, Argv: slices.Clone(rendered.Argv),
			PolicyFiles: []wire.PolicyFile{}, HelperTable: "rendered/helpers", TreeOverlays: []wire.TreeOverlay{},
			TrustFile: []byte("{}"),
		},
	}
	for _, name := range slices.Sorted(maps.Keys(rendered.Env)) {
		x.spec.Env = append(x.spec.Env, wire.LaunchEnv{Name: name, Value: rendered.Env[name]})
	}
	x.encode(t)
	return x
}

// encode encodes the spec once and sets the record's digest to the bytes'.
func (x *pk4Trial) encode(t *testing.T) {
	t.Helper()
	b, err := wire.EncodeLaunchSpec(x.spec)
	if err != nil {
		t.Fatal(err)
	}
	x.in.Spec = b
	x.in.Want.SpecDigest = pk4Digest(b)
}

// fake is a holder that agrees to this trial's spec.
func (x *pk4Trial) fake(t *testing.T) *pk4Fake {
	f := pk4NewFake(t)
	f.want = x.in.Want
	f.hello.Packs = []wire.PackIdentity{pk4AlphaPack}
	return f
}

func pk4NoDial(t *testing.T, n *pk4Net) {
	t.Helper()
	if c := n.calls.Load(); c != 0 {
		t.Fatalf("%d dial calls, want none", c)
	}
}

// pk4NoSpec checks that no frame any holder end read is a launch spec.
func pk4NoSpec(t *testing.T, seen []*pk4Seen) {
	t.Helper()
	for i, s := range seen {
		for _, f := range s.frames {
			var probe map[string]json.RawMessage
			if json.Unmarshal(f, &probe) == nil && probe["argv"] != nil {
				t.Fatalf("connection %d: a spec frame was written", i)
			}
		}
	}
}

func pk4TestSpecAgreed(t *testing.T) {
	x := pk4NewTrial(t)
	n := pk4NewNet(x.fake(t).peer)
	h := pk4MustHolder(t, pk4Config0(n.dial))
	a, err := h.pk4Launch(context.Background(), x.in)
	if err != nil {
		t.Fatal(err)
	}
	if a.Version != 3 || a.Build != pk4Build || a.Pack != pk4AlphaPack || a.SpecDigest != x.in.Want.SpecDigest {
		t.Fatalf("agreement %+v", a)
	}
	if a.Class != pack.Plan || a.PolicyDigest == "" {
		t.Fatalf("agreement %+v", a)
	}
	seen := n.wait(t)
	s := seen[0]
	if len(seen) != 1 || len(s.frames) != 3 || !s.proved {
		t.Fatalf("the holder read %d frames on %d connections", len(s.frames), len(seen))
	}
	if !bytes.Equal(s.frames[2], x.in.Spec) {
		t.Fatal("the bytes after the proof are not the input bytes")
	}
	pk4Collected.add(a)
	pk4Collected.addSeen(seen)
}

func pk4TestRecheckedRecognizer(t *testing.T) {
	x := pk4NewTrial(t)
	n := pk4NewNet(x.fake(t).peer)
	h := pk4MustHolder(t, pk4Config0(n.dial))
	a, err := h.pk4Launch(context.Background(), x.in)
	if err != nil {
		t.Fatal(err)
	}
	n.wait(t)
	// The test's own recheck, on a decoded copy of the bytes.
	spec, err := wire.DecodeLaunchSpec(x.in.Spec, x.in.Want.SpecDigest)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	for _, e := range spec.Env {
		env[e.Name] = e.Value
	}
	v, r := launchpolicy.Recheck(x.in.Policy, launchpolicy.Spec{
		Role: x.in.Rendered.Role, Transport: x.in.Rendered.Transport,
		Argv: spec.Argv, Env: env, ProfileDigest: spec.ProfileDigest,
	}, x.in.Snapshot, x.in.Intent)
	if r != nil {
		t.Fatal(r)
	}
	if a.FenceRecognizer != v.Recognizer || a.FenceRecognizer != "plan" {
		t.Fatalf("fence recognizer %q, verdict %q, want the alpha mode's %q", a.FenceRecognizer, v.Recognizer, "plan")
	}
	if a.Class != v.Class || a.PolicyDigest != v.PolicyDigest {
		t.Fatalf("agreement %+v, verdict %+v", a, v)
	}
	// The client reads no recognizer but the verdict's.
	src, err := parser.ParseFile(token.NewFileSet(), "pk4client_linux.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	ast.Inspect(src, func(node ast.Node) bool {
		if sel, ok := node.(*ast.SelectorExpr); ok && sel.Sel.Name == "Recognizer" {
			if id, ok := sel.X.(*ast.Ident); !ok || id.Name != "verdict" {
				t.Errorf("pk4client_linux.go reads a Recognizer that is not the verdict's")
			}
			reads++
		}
		return true
	})
	if reads != 1 {
		t.Fatalf("pk4client_linux.go reads the verdict's recognizer %d times, want once", reads)
	}
	typ := reflect.TypeFor[pk4LaunchInput]()
	for i := range typ.NumField() {
		if f := typ.Field(i); strings.Contains(strings.ToLower(f.Name), "recogni") || f.Type == reflect.TypeFor[string]() {
			t.Fatalf("the launch input has the member %s (%s): the fence's recognizer is the recheck's only", f.Name, f.Type)
		}
	}
}

func pk4TestRecheckRefusesBeforeDial(t *testing.T) {
	cases := []struct {
		name, code, member string
		change             func(*testing.T, *pk4Trial)
	}{
		{"recognizer", "expected-recognizer", "", func(t *testing.T, x *pk4Trial) { x.in.Snapshot.Recognizer = "manual" }},
		{"env value", "env-refused", "", func(t *testing.T, x *pk4Trial) {
			x.in.Rendered.Env = map[string]string{"ALPHA_OPT": "2"}
			x.spec.Env = []wire.LaunchEnv{{Name: "ALPHA_OPT", Value: "2"}}
			x.encode(t)
		}},
		{"argv in both", "expected-differs", "", func(t *testing.T, x *pk4Trial) {
			x.in.Rendered.Argv = slices.Clone(x.in.Rendered.Argv)
			x.in.Rendered.Argv[2] = "--model=m1"
			x.spec.Argv[2] = "--model=m1"
			x.encode(t)
		}},
		{"argv token", "", "argv", func(t *testing.T, x *pk4Trial) {
			x.spec.Argv[2] = "--model=m1"
			x.encode(t)
		}},
		{"env set", "", "env", func(t *testing.T, x *pk4Trial) {
			x.spec.Env = append(x.spec.Env, wire.LaunchEnv{Name: "ALPHA_HOME", Value: "/h"})
			x.encode(t)
		}},
		{"profile digest", "", "profile_digest", func(t *testing.T, x *pk4Trial) {
			x.in.Rendered.ProfileDigest = pk4Digest([]byte("another profile"))
		}},
		{"requested profile", "", "requested_profile", func(t *testing.T, x *pk4Trial) {
			x.in.Snapshot.Requested = append(bytes.Clone(x.in.Snapshot.Requested), ' ')
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x := pk4NewTrial(t)
			tc.change(t, x)
			n := pk4NewNet(x.fake(t).peer)
			h := pk4MustHolder(t, pk4Config0(n.dial))
			a, err := h.pk4Launch(context.Background(), x.in)
			if tc.code != "" {
				var re *pk4RecheckError
				var r *launchpolicy.Refusal
				if !errors.As(err, &re) || !errors.As(err, &r) || r.Code != tc.code {
					t.Fatalf("err %v, want the recheck's %s", err, tc.code)
				}
			} else {
				var se *pk4SpecError
				if !errors.As(err, &se) || se.Member != tc.member {
					t.Fatalf("err %v, want drift of %s", err, tc.member)
				}
			}
			if a != (pk4Agreement{}) {
				t.Fatalf("agreement %+v", a)
			}
			pk4NoDial(t, n)
			pk4Collected.add(err)
		})
	}
}

// pk4Refused launches against a holder and checks that the client sent only
// the offer: no proof, no spec.
func pk4Refused(t *testing.T, x *pk4Trial, f *pk4Fake, want error) {
	t.Helper()
	n := pk4NewNet(f.peer)
	h := pk4MustHolder(t, pk4Config0(n.dial))
	a, err := h.pk4Launch(context.Background(), x.in)
	if !errors.Is(err, want) || a != (pk4Agreement{}) {
		t.Fatalf("err %v agreement %+v, want %v", err, a, want)
	}
	seen := n.wait(t)
	pk4OnlyOffer(t, seen[0])
	pk4Collected.add(err)
	pk4Collected.addSeen(seen)
}

// pk4Undialled launches and checks the spec refusal and that nothing was
// dialled.
func pk4Undialled(t *testing.T, x *pk4Trial, member string, want error) {
	t.Helper()
	n := pk4NewNet(x.fake(t).peer)
	h := pk4MustHolder(t, pk4Config0(n.dial))
	_, err := h.pk4Launch(context.Background(), x.in)
	var se *pk4SpecError
	if !errors.As(err, &se) || se.Member != member || want != nil && !errors.Is(err, want) {
		t.Fatalf("err %v, want a spec refusal of %s", err, member)
	}
	pk4NoDial(t, n)
	pk4Collected.add(err)
}

func pk4TestSpecDigestMismatch(t *testing.T) {
	t.Run("bytes", func(t *testing.T) {
		x := pk4NewTrial(t)
		x.in.Want.SpecDigest = pk4Digest([]byte("another spec"))
		pk4Undialled(t, x, "spec", wire.RefuseSpecDigest)
	})
	t.Run("hello", func(t *testing.T) {
		x := pk4NewTrial(t)
		f := x.fake(t)
		f.hello.SpecDigest = pk4Digest([]byte("another spec"))
		pk4Refused(t, x, f, wire.RefuseSpecDigest)
	})
	t.Run("oversized", func(t *testing.T) {
		x := pk4NewTrial(t)
		x.in.Spec = make([]byte, wire.MaxControlPayload+1)
		pk4Undialled(t, x, "spec", wire.ErrTooLarge)
	})
}

func pk4TestBuildSkew(t *testing.T) {
	for name, rev := range map[string]string{"other": "def456", "unstamped": ""} {
		t.Run(name, func(t *testing.T) {
			x := pk4NewTrial(t)
			f := x.fake(t)
			f.hello.Build.Revision = rev
			pk4Refused(t, x, f, wire.RefuseBuild)
		})
	}
}

func pk4TestPackMismatch(t *testing.T) {
	t.Run("hello", func(t *testing.T) {
		x := pk4NewTrial(t)
		f := x.fake(t)
		f.hello.Packs = []wire.PackIdentity{{Name: "sample@1.0.0+r1", DeclarationDigest: strings.Repeat("b", 64)}}
		pk4Refused(t, x, f, wire.RefusePack)
	})
	t.Run("want", func(t *testing.T) {
		x := pk4NewTrial(t)
		x.in.Want.Pack = wire.PackIdentity{Name: "alpha@1.0+r2", DeclarationDigest: strings.Repeat("c", 64)}
		pk4Undialled(t, x, "pack", wire.RefusePack)
	})
	t.Run("snapshot", func(t *testing.T) {
		x := pk4NewTrial(t)
		other := wire.PackIdentity{Name: "beta@1.0+r1", DeclarationDigest: strings.Repeat("d", 64)}
		x.spec.Pack, x.in.Want.Pack = other, other
		x.encode(t)
		pk4Undialled(t, x, "pack name", wire.RefusePack)
	})
}

func pk4TestCapabilityMissing(t *testing.T) {
	t.Run("session", func(t *testing.T) {
		x := pk4NewTrial(t)
		f := x.fake(t)
		f.hello.Session = false
		pk4Refused(t, x, f, wire.RefuseCapability)
	})
	t.Run("hook frame", func(t *testing.T) {
		x := pk4NewTrial(t)
		f := x.fake(t)
		f.hello.HookFrames = []uint16{2}
		pk4Refused(t, x, f, wire.RefuseCapability)
	})
}

func pk4TestSpecForOtherLaunchRefused(t *testing.T) {
	t.Run("epoch", func(t *testing.T) {
		x := pk4NewTrial(t)
		x.spec.Epoch = 8
		x.encode(t)
		pk4Undialled(t, x, "epoch", nil)
	})
	t.Run("intent", func(t *testing.T) {
		x := pk4NewTrial(t)
		x.spec.IntentID = strings.Repeat("5", 32)
		x.encode(t)
		pk4Undialled(t, x, "intent_id", nil)
	})
}

func pk4TestHolderRefusesSpec(t *testing.T) {
	for _, tc := range []struct {
		code string
		want error
	}{
		{string(wire.RefuseSpecDigest), wire.RefuseSpecDigest},
		{wire.CodeWrongEpoch, pk4ErrWrongEpoch},
	} {
		t.Run(tc.code, func(t *testing.T) {
			x := pk4NewTrial(t)
			f := x.fake(t)
			f.specAnswer = &wire.Response{Code: tc.code}
			n := pk4NewNet(f.peer)
			h := pk4MustHolder(t, pk4Config0(n.dial))
			a, err := h.pk4Launch(context.Background(), x.in)
			if !errors.Is(err, tc.want) || a != (pk4Agreement{}) {
				t.Fatalf("err %v agreement %+v, want %s", err, a, tc.code)
			}
			if tc.code == wire.CodeWrongEpoch {
				var re *pk4RefusalError
				if !errors.As(err, &re) || re.Code != tc.code {
					t.Fatalf("err %v does not carry its code", err)
				}
			}
			seen := n.wait(t)
			if len(seen[0].frames) != 3 || seen[0].end != io.EOF {
				t.Fatalf("the holder read %d frames and ended %v", len(seen[0].frames), seen[0].end)
			}
			pk4Collected.add(err)
			pk4Collected.addSeen(seen)
		})
	}
}

// pk4TestAgreementIsABareOk: an ok that carries anything is no agreement on
// the spec. A drain receipt, an inject result or a status says nothing about
// the bytes the holder was sent.
func pk4TestAgreementIsABareOk(t *testing.T) {
	launch := wire.LaunchID{Epoch: 7, Intent: strings.Repeat("4", 32)}
	st, err := wire.DecodeResponse(pk4Fixture(t, "status-v1.json"))
	if err != nil || st.Status == nil {
		t.Fatalf("status-v1.json: %v", err)
	}
	for name, r := range map[string]wire.Response{
		"drain receipt": {OK: true, Drain: &wire.DrainReceipt{
			RevokeID: strings.Repeat("ab", 16), Revision: 1, Launch: launch, Viewers: 1, Tickets: 1,
		}},
		"status": {OK: true, Status: st.Status},
	} {
		t.Run(name, func(t *testing.T) {
			x := pk4NewTrial(t)
			f := x.fake(t)
			f.specAnswer = &r
			n := pk4NewNet(f.peer)
			h := pk4MustHolder(t, pk4Config0(n.dial))
			a, err := h.pk4Launch(context.Background(), x.in)
			var pe *pk4ProtocolError
			if !errors.As(err, &pe) || a != (pk4Agreement{}) {
				t.Fatalf("err %v agreement %+v, want a protocol error and no agreement", err, a)
			}
			seen := n.wait(t)
			pk4Collected.add(err)
			pk4Collected.addSeen(seen)
		})
	}
}

func pk4TestAgreementIsNotGo(t *testing.T) {
	x := pk4NewTrial(t)
	n := pk4NewNet(x.fake(t).peer)
	h := pk4MustHolder(t, pk4Config0(n.dial))
	if _, err := h.pk4Launch(context.Background(), x.in); err != nil {
		t.Fatal(err)
	}
	seen := n.wait(t)
	if len(seen[0].frames) != 3 || seen[0].end != io.EOF {
		t.Fatalf("after the agreement the holder read %d frames and ended %v; want nothing more, then EOF", len(seen[0].frames), seen[0].end)
	}
	typ := reflect.TypeFor[pk4Agreement]()
	for i := range typ.NumField() {
		name := typ.Field(i).Name
		lower := strings.ToLower(name)
		for _, word := range []string{"release", "permit", "start", "authori", "allow"} {
			if strings.Contains(lower, word) {
				t.Fatalf("the agreement has the member %s", name)
			}
		}
		for _, w := range pk4Words(name) {
			if w == "go" {
				t.Fatalf("the agreement has the member %s", name)
			}
		}
	}
}

// pk4Words splits a Go name into its lower-case words.
func pk4Words(name string) []string {
	var words []string
	start := 0
	for i := 1; i <= len(name); i++ {
		if i == len(name) || name[i] >= 'A' && name[i] <= 'Z' {
			words = append(words, strings.ToLower(name[start:i]))
			start = i
		}
	}
	return words
}

func pk4TestDisplayGrantsNoLaunch(t *testing.T) {
	for name, peers := range map[string]func(*testing.T) []pk4Peer{
		"v2": func(t *testing.T) []pk4Peer {
			return []pk4Peer{pk4Refuse("launch-auth-unavailable"), pk4V2Holder(t), pk4Refuse("launch-auth-unavailable")}
		},
		"v1": func(t *testing.T) []pk4Peer {
			return []pk4Peer{pk4Refuse("bad-request"), pk4Refuse("bad-request"), pk4V1Status(t), pk4Refuse("bad-request")}
		},
	} {
		t.Run(name, func(t *testing.T) {
			x := pk4NewTrial(t)
			ps := peers(t)
			n := pk4NewNet(ps...)
			h := pk4MustHolder(t, pk4Config0(n.dial))
			d, err := h.pk4Show(context.Background())
			if err != nil || d.Authenticated {
				t.Fatalf("display %+v %v", d, err)
			}
			a, err := h.pk4Launch(context.Background(), x.in)
			var ue *pk4UnauthenticatedError
			if !errors.As(err, &ue) || a != (pk4Agreement{}) {
				t.Fatalf("launch after an N-1 display: err %v agreement %+v, want the unauthenticated kind", err, a)
			}
			seen := n.wait(t)
			if len(seen) != len(ps) {
				t.Fatalf("%d connections, want %d", len(seen), len(ps))
			}
			pk4OnlyOffer(t, seen[len(seen)-1])
			pk4NoSpec(t, seen)
			pk4Collected.add(err)
			pk4Collected.addSeen(seen)
		})
	}
	t.Run("v2 hello to the launch", func(t *testing.T) {
		x := pk4NewTrial(t)
		n := pk4NewNet(pk4V2Holder(t), pk4V2Holder(t))
		h := pk4MustHolder(t, pk4Config0(n.dial))
		_, err := h.pk4Launch(context.Background(), x.in)
		var pe *pk4ProtocolError
		if !errors.As(err, &pe) {
			t.Fatalf("err %v, want a protocol error", err)
		}
		seen := n.wait(t)
		if len(seen) != 1 {
			t.Fatalf("%d connections: the launch fell back", len(seen))
		}
		pk4OnlyOffer(t, seen[0])
		pk4NoSpec(t, seen)
		pk4Collected.add(err)
	})
}
