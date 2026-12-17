package launchcommit

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/delivery"
	"ataniq/internal/managedprovision"
	"ataniq/internal/pack/packtest"
)

type trial struct {
	c       Candidate
	f       Facts
	secret  []byte
	derived Result
}

// Build a complete, mutually authenticated transcript, including for
// substitutions that a peer with the right launch secret could send.
func (x *trial) seal(t *testing.T, binding wire.LaunchBinding, daemon, holder byte) {
	t.Helper()
	r := wire.VersionRange{Min: wire.ControlVersion, Max: wire.LaunchAuthVersion}
	offer, err := wire.NewLaunchAuthOffer(r, binding, bytes.Repeat([]byte{daemon}, wire.LaunchAuthNonceSize))
	if err != nil {
		t.Fatal(err)
	}
	h := wire.ControlHello{
		Build: x.derived.Want.Build, Packs: []wire.PackIdentity{x.derived.Want.Pack},
		HookFrames: []uint16{1}, Session: true, SpecDigest: sum(x.c.Payload),
	}
	hello, err := wire.SealLaunchAuthHello(x.secret, offer, h, bytes.Repeat([]byte{holder}, wire.LaunchAuthNonceSize))
	if err != nil {
		t.Fatal(err)
	}
	proof, err := wire.SealLaunchAuthProof(x.secret, offer, hello)
	if err != nil {
		t.Fatal(err)
	}
	x.c.Offer, x.c.Hello, x.c.Proof = offer, hello, proof
}

func newTrial(t *testing.T) trial {
	t.Helper()
	m, in := fixture(t)
	def, err := managedprovision.Decode(in.Definition)
	if err != nil {
		t.Fatal(err)
	}
	def.Skills = &managedprovision.Skills{
		ManifestPath: "/srv/sample/skills.json", ManifestSHA256: sum([]byte("skills")),
		InstructionSHA256: sum([]byte("instructions")),
		Packs:             []managedprovision.SkillPack{{Name: "example", SHA256: sum([]byte("pack")), Files: 1}},
	}
	in.Definition, err = managedprovision.Encode(def)
	if err != nil {
		t.Fatal(err)
	}
	m.DefinitionSHA256 = sum(in.Definition)
	manifest := encode(t, m)
	wrapper, err := managedprovision.EncodeCommitted(in.Definition, sum(manifest))
	if err != nil {
		t.Fatal(err)
	}
	want, err := Derive(manifest, sum(manifest), in)
	if err != nil {
		t.Fatal(err)
	}
	x := trial{
		derived: want, secret: bytes.Repeat([]byte{7}, wire.LaunchAuthSecretSize),
		c: Candidate{Wrapper: wrapper, Manifest: manifest, Payload: bytes.Clone(want.Payload)},
		f: Facts{
			ApprovedSHA256: sum(wrapper), Binding: in.Binding, DirectoryRole: "project/lead",
			DirectoryLaunch: wire.LaunchID{Epoch: 7, Intent: strings.Repeat("4", 32)},
			ActualBuild:     wire.HolderBuild{Module: "ataniq", Version: "v2.0", Revision: "abc123"},
			DaemonNonce:     strings.Repeat("11", wire.LaunchAuthNonceSize), HolderNonce: strings.Repeat("22", wire.LaunchAuthNonceSize),
			RequestedDigest: in.RequestedDigest, SandboxProfileDigest: in.SandboxProfileDigest,
			Layout: m.Layout, Declaration: in.Declaration, Policy: in.Policy, HelperSHA256: in.HelperSHA256,
		},
	}
	x.seal(t, in.Binding, 0x11, 0x22)
	return x
}

func TestCandidateMeasurement(t *testing.T) {
	x := newTrial(t)
	if _, err := managedprovision.Decode(x.c.Wrapper); err == nil {
		t.Fatal("ordinary managed decoder accepted version 4")
	}
	for _, failure := range []error{nil, delivery.ErrDelivery} {
		calls := 0
		counts := delivery.Evidence{Files: 6, Folders: 1, Stores: 1}
		got, err := verifyCandidate(x.c, x.f, x.secret, func(id lp.DeliveryIdentity, binds lp.DeliveryBinds, manifest lp.DeliveryEvidence) (delivery.Evidence, error) {
			calls++
			if id != x.derived.Manifest.Identity || !reflect.DeepEqual(binds, x.derived.Binds) || !reflect.DeepEqual(manifest, x.derived.Manifest) {
				t.Fatal("measurement lost independent launch or inventory pins")
			}
			return counts, failure
		})
		if failure != nil {
			counts = delivery.Evidence{}
		}
		if calls != 1 || err != failure || got != counts {
			t.Fatalf("measurement calls %d, evidence %+v, error %v", calls, got, err)
		}
	}
}

func TestCandidateRefusesBeforeMeasurement(t *testing.T) {
	// Keep the binding and both MACs valid while substituting spec fields.
	replaceSpec := func(t *testing.T, x *trial, change func(*wire.LaunchSpec)) {
		t.Helper()
		spec, err := wire.DecodeLaunchSpec(x.c.Payload, x.derived.Want.SpecDigest)
		if err != nil {
			t.Fatal(err)
		}
		change(&spec)
		x.c.Payload, err = wire.EncodeLaunchSpec(spec)
		if err != nil {
			t.Fatal(err)
		}
		x.seal(t, x.f.Binding, 0x11, 0x22)
	}
	for name, change := range map[string]func(*testing.T, *trial){
		"no approval": func(_ *testing.T, x *trial) { x.f.ApprovedSHA256 = "" },
		"changed wrapper": func(_ *testing.T, x *trial) {
			x.c.Wrapper = bytes.Replace(x.c.Wrapper, []byte("sample budget"), []byte("other budget"), 1)
		},
		"approved wrapper with stale projection pin": func(_ *testing.T, x *trial) {
			x.c.Wrapper = bytes.Replace(x.c.Wrapper, []byte("sample budget"), []byte("other budget"), 1)
			x.f.ApprovedSHA256 = sum(x.c.Wrapper)
		},
		"missing commitment": func(_ *testing.T, x *trial) { x.c.Manifest = nil },
		"changed commitment outside spec": func(_ *testing.T, x *trial) {
			x.c.Manifest = bytes.Replace(x.c.Manifest, []byte(sum([]byte(`{"rows":[]}`))), []byte(sum([]byte("other"))), 1)
		},
		"substituted wrapper and commitment": func(_ *testing.T, x *trial) {
			old := sum(x.c.Manifest)
			x.c.Manifest = bytes.Replace(x.c.Manifest, []byte("/etc/hosts"), []byte("/reserved"), 1)
			x.c.Wrapper = bytes.Replace(x.c.Wrapper, []byte(old), []byte(sum(x.c.Manifest)), 1)
			x.f.Layout.Other[0] = "/reserved"
		},
		"directory role":           func(_ *testing.T, x *trial) { x.f.DirectoryRole = "other/lead" },
		"missing directory launch": func(_ *testing.T, x *trial) { x.f.DirectoryLaunch = wire.LaunchID{} },
		"directory epoch":          func(_ *testing.T, x *trial) { x.f.DirectoryLaunch.Epoch++ },
		"directory intent":         func(_ *testing.T, x *trial) { x.f.DirectoryLaunch.Intent = strings.Repeat("5", 32) },
		"inside directory":         func(_ *testing.T, x *trial) { x.f.Layout.Tree = "/other" },
		"requested profile":        func(_ *testing.T, x *trial) { x.f.RequestedDigest = sum([]byte("other")) },
		"sandbox profile":          func(_ *testing.T, x *trial) { x.f.SandboxProfileDigest = x.f.RequestedDigest },
		"actual helper":            func(_ *testing.T, x *trial) { x.f.HelperSHA256 = sum([]byte("other")) },
		"other policy": func(t *testing.T, x *trial) {
			p, err := lp.Decode(packtest.AlphaPolicy(), packtest.AlphaHelp())
			if err != nil {
				t.Fatal(err)
			}
			x.f.Policy = p
		},
		"missing actual build": func(_ *testing.T, x *trial) { x.f.ActualBuild = wire.HolderBuild{} },
		"actual build":         func(_ *testing.T, x *trial) { x.f.ActualBuild.Modified = true },
		"peer build":           func(_ *testing.T, x *trial) { x.c.Hello.Build.Modified = true },
		"pack":                 func(_ *testing.T, x *trial) { x.c.Hello.Packs[0].DeclarationDigest = sum(nil) },
		"capability":           func(_ *testing.T, x *trial) { x.c.Hello.Session = false },
		"secret":               func(_ *testing.T, x *trial) { x.secret = nil },
		"holder mac":           func(_ *testing.T, x *trial) { x.c.Hello.HolderMAC = sum(nil) },
		"daemon mac":           func(_ *testing.T, x *trial) { x.c.Proof.DaemonMAC = sum(nil) },
		"other daemon nonce":   func(t *testing.T, x *trial) { x.seal(t, x.f.Binding, 0x33, 0x22) },
		"other holder nonce":   func(t *testing.T, x *trial) { x.seal(t, x.f.Binding, 0x11, 0x33) },
		"other binding": func(t *testing.T, x *trial) {
			b := x.f.Binding
			b.Holder.Store = "store-2"
			x.seal(t, b, 0x11, 0x22)
		},
		"wrong epoch": func(t *testing.T, x *trial) {
			b := x.f.Binding
			b.Epoch++
			x.seal(t, b, 0x11, 0x22)
		},
		"missing payload": func(_ *testing.T, x *trial) { x.c.Payload = nil },
		"reserialized spec": func(t *testing.T, x *trial) {
			x.c.Payload = append(x.c.Payload, ' ')
			x.seal(t, x.f.Binding, 0x11, 0x22)
		},
		"authenticated other epoch": func(t *testing.T, x *trial) {
			replaceSpec(t, x, func(s *wire.LaunchSpec) { s.Epoch++ })
		},
		"authenticated other profile": func(t *testing.T, x *trial) {
			replaceSpec(t, x, func(s *wire.LaunchSpec) {
				s.RequestedProfile = bytes.Replace(s.RequestedProfile, []byte("sample"), []byte("other"), 1)
				s.ProfileDigest = sum(s.RequestedProfile)
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			x := newTrial(t)
			change(t, &x)
			got, err := verifyCandidate(x.c, x.f, x.secret, func(lp.DeliveryIdentity, lp.DeliveryBinds, lp.DeliveryEvidence) (delivery.Evidence, error) {
				t.Fatal("measured a refused candidate")
				return delivery.Evidence{}, nil
			})
			if err != ErrInvalid || got != (delivery.Evidence{}) {
				t.Fatalf("expected closed refusal, got %+v, %v", got, err)
			}
		})
	}
}
