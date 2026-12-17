//go:build linux

package sandboxstart

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/hostlayout"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/managedprovision"
)

func launchSum(raw []byte) string { return fmt.Sprintf("%x", sha256.Sum256(raw)) }

// The fake starter's independent expected launch. The fake verifier accepts
// only this whole fixture, including its empty delivery inventory.
func (r *hRig) installLaunch(t *testing.T) {
	t.Helper()
	c := &r.hcfg
	b := wire.LaunchBinding{Role: r.tup.Role, Epoch: r.tup.Launch.Epoch, Intent: r.tup.Launch.Intent,
		Home: strings.Repeat("a", 64), BindingID: "sample",
		Holder: wire.LaunchHolder{Authority: r.tup.Authority, Store: "store", Incarnation: r.tup.Incarnation}}
	in, err := parseInputs(r.m.Inputs)
	if err != nil {
		t.Fatal(err)
	}
	request := []byte("original request")
	spec := wire.LaunchSpec{Version: wire.LaunchSpecVersion, Epoch: b.Epoch, IntentID: b.Intent, RegistryID: "sample",
		Pack:             wire.PackIdentity{Name: in.Runtime + "@v1+abc", DeclarationDigest: strings.Repeat("1", 64)},
		RequestedProfile: request, ProfileDigest: launchSum(request), Argv: r.m.Agent.Argv, Env: []wire.LaunchEnv{},
		PolicyFiles: []wire.PolicyFile{}, HelperTable: "helpers", TreeOverlays: []wire.TreeOverlay{}, TrustFile: []byte{}}
	for _, e := range AgentEnvOf(r.m.Agent.Env) {
		spec.Env = append(spec.Env, wire.LaunchEnv{Name: e.Name, Value: e.Value})
	}
	raw, err := wire.EncodeLaunchSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	c.Binding, c.InputsSHA256 = b, managedprovision.Digest(r.raw)
	c.Intent = LaunchIntent{RegistryID: spec.RegistryID, RequestedDigest: launchSum(request),
		Want: wire.LaunchRequirements{Pack: spec.Pack, SpecDigest: launchSum(raw), Build: wire.HolderBuild{Module: "sample", Version: "v1", Revision: "abc"}}}
	g := NewLaunchGate(b, c.Intent)
	g.Agreed(b, c.Intent.Want, string(raw))
	c.Evidence = g.Evidence()
	c.seams.policyAndDelivery = func(got wire.LaunchSpec) bool { return reflect.DeepEqual(got, spec) }
	c.ApprovedWrapperSHA256 = launchSum([]byte("approved wrapper"))
	c.seams.delivery = &fakeDelivery{
		binding: b, approval: c.ApprovedWrapperSHA256, inputs: string(r.raw),
		profile: r.m.ProfileDigest, spec: launchSum(raw), log: r.log,
	}
}

func TestLaunchRevalidation(t *testing.T) {
	// Even changing both copies of the envelope digest cannot override
	// the verified tuple, the owner's request or the provisioned command.
	replace := func(change func(*wire.LaunchSpec)) func(*HolderConfig) {
		return func(c *HolderConfig) {
			s, err := wire.DecodeLaunchSpec([]byte(c.Evidence.raw), c.Intent.Want.SpecDigest)
			if err != nil {
				t.Fatal(err)
			}
			change(&s)
			raw, err := wire.EncodeLaunchSpec(s)
			if err != nil {
				t.Fatal(err)
			}
			c.Intent.Want.SpecDigest = launchSum(raw)
			c.Evidence.want = c.Intent.Want
			c.Evidence.raw = string(raw)
		}
	}
	for name, change := range map[string]func(*HolderConfig){
		"missing":             func(c *HolderConfig) { c.Evidence = LaunchEvidence{} },
		"missing intent":      func(c *HolderConfig) { c.Intent = LaunchIntent{} },
		"proof with spec":     func(c *HolderConfig) { c.Evidence.proofOnly = true },
		"different bytes":     func(c *HolderConfig) { c.Evidence.raw += " " },
		"another home":        func(c *HolderConfig) { c.Evidence.binding.Home = strings.Repeat("2", 64) },
		"another binding":     func(c *HolderConfig) { c.Binding.BindingID += "2" },
		"another tuple":       func(c *HolderConfig) { c.Tuple.Launch.Epoch++ },
		"another authority":   func(c *HolderConfig) { c.Tuple.Authority = strings.Repeat("4", 64) },
		"changed inputs":      func(c *HolderConfig) { c.InputsSHA256 = strings.Repeat("3", 64) },
		"another build":       func(c *HolderConfig) { c.Intent.Want.Build.Revision = "456" },
		"another declaration": replace(func(s *wire.LaunchSpec) { s.Pack.DeclarationDigest = strings.Repeat("5", 64) }),
		"another epoch":       replace(func(s *wire.LaunchSpec) { s.Epoch++ }),
		"another intent":      replace(func(s *wire.LaunchSpec) { s.IntentID = strings.Repeat("5", 32) }),
		"another registry":    replace(func(s *wire.LaunchSpec) { s.RegistryID = "other" }),
		"another profile": replace(func(s *wire.LaunchSpec) {
			s.RequestedProfile = []byte("private")
			s.ProfileDigest = launchSum(s.RequestedProfile)
		}),
		"argv": replace(func(s *wire.LaunchSpec) { s.Argv = append(s.Argv, "private") }),
		"env":  replace(func(s *wire.LaunchSpec) { s.Env[0].Value = "private" }),
	} {
		r := newHRig(t)
		change(&r.hcfg)
		t.Run(name, func(t *testing.T) {
			r.hcfg.seams.policyAndDelivery = func(wire.LaunchSpec) bool { t.Fatal("unexpected policy check"); return false }
			r.hcfg.Host = nil // any call, even a source check, fails the test
			_, err := RunHolder(context.Background(), r.hcfg)
			var me *ManagedError
			if !errors.As(err, &me) || me.Step != StepValidate || me.Reason != wire.StartSpecRefused || r.rel.asks != 0 || strings.Contains(err.Error(), "private") {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
	for name, change := range map[string]func(*wire.LaunchSpec){
		"policy": func(s *wire.LaunchSpec) {
			s.PolicyFiles = []wire.PolicyFile{{Source: "private", Inside: "/policy", SHA256: strings.Repeat("a", 64)}}
		},
		"helpers": func(s *wire.LaunchSpec) { s.HelperTable = "private" },
		"overlay": func(s *wire.LaunchSpec) { s.TreeOverlays = []wire.TreeOverlay{{Rel: "config", Source: "private"}} },
		"trust":   func(s *wire.LaunchSpec) { s.TrustFile = []byte("private") },
	} {
		r := newHRig(t)
		replace(change)(&r.hcfg)
		t.Run(name, func(t *testing.T) {
			r.hcfg.Host = nil
			_, err := RunHolder(context.Background(), r.hcfg)
			var me *ManagedError
			if !errors.As(err, &me) || me.Reason != wire.StartNoRelease || r.rel.asks != 0 {
				t.Fatalf("unexpected delivery verdict: %v", err)
			}
			if strings.Contains(fmt.Sprintf("%v %+v %#v", err, r.hcfg.Evidence, r.hcfg.Evidence), "private") {
				t.Fatal("spec reached a diagnostic")
			}
		})
	}
}

type waivedRelease struct {
	Releaser
	binding wire.LaunchBinding
}

func (r waivedRelease) WaivesLaunchSpec(b wire.LaunchBinding) bool { return r.binding == b }

func TestLaunchProofSeparation(t *testing.T) {
	r := newHRig(t)
	c := r.hcfg
	c.seams.policyAndDelivery = nil
	g := NewLaunchGate(c.Binding, c.Intent)
	g.WaivedProof()
	if g.Evidence() != (LaunchEvidence{}) {
		t.Fatal("proof satisfied a spec intent")
	}
	g.Close()
	g.Agreed(c.Binding, c.Intent.Want, c.Evidence.raw)
	if g.Evidence() != (LaunchEvidence{}) {
		t.Fatal("late agreement reopened the link")
	}
	c.Intent = LaunchIntent{}
	g = NewLaunchGate(c.Binding, c.Intent)
	g.WaivedProof()
	c.Evidence = g.Evidence()
	if c.Evidence.raw != "" || !c.Evidence.proofOnly {
		t.Fatal("proof confused with agreement")
	}
	h := holder{cfg: c}
	if h.validate() == nil {
		t.Fatal("proof accepted without a waiver")
	}
	h.cfg.Release = waivedRelease{c.Release, c.Binding}
	if err := h.validate(); (err == nil) != (hostlayout.Mode == "devlaunch") {
		t.Fatalf("waived proof: %v", err)
	}
}
