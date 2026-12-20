package plan

import (
	"slices"
	"testing"

	"ataniq/internal/leadsandbox/profile"
)

func TestStrictProbePlan(t *testing.T) {
	in := fixture(profile.Runtimes()[0])
	present := allPresent(t, in)
	plain := options(in, present)
	scratch := mustBuild(t, in, plain)
	plain.StrictDeliveryV2 = true
	if refusedField(t, in, plain) != "strict delivery" || !hasKind(Verify(scratch, in, plain), ProbOptions) {
		t.Fatal("strict delivery accepted without a gate")
	}

	legacy := gateOptions(in, present, sampleGate())
	// An agent argument that looks like an option is never a selection.
	legacy.AgentArgv = append(legacy.AgentArgv, ProbeStrictDeliveryV2)
	strict := legacy
	strict.StrictDeliveryV2 = true
	old := mustBuild(t, in, legacy)
	p := mustBuild(t, in, strict)
	at := slices.Index(old.Inner, "--")
	if at < 0 || slices.Contains(old.Inner[:at], ProbeStrictDeliveryV2) {
		t.Fatalf("legacy gate changed: %q", old.Inner)
	}
	want := slices.Insert(slices.Clone(old.Inner), at, "--strict-delivery-v2")
	if !slices.Equal(p.Inner, want) || !slices.Equal(p.Argv[len(p.Argv)-len(want):], want) {
		t.Fatalf("wrong strict probe command: %q", p.Inner)
	}
	if p.Digest != old.Digest || ArgvSHA256(p.Argv) == ArgvSHA256(old.Argv) {
		t.Fatal("selection must change the argv hash and preserve the profile digest")
	}
	if probs := Verify(p, in, strict); len(probs) != 0 {
		t.Fatalf("strict plan refused: %v", probs)
	}
	if !hasKind(Verify(p, in, legacy), ProbGate) || !hasKind(Verify(old, in, strict), ProbGate) {
		t.Fatal("delivery modes interchangeable")
	}

	// Keep both representations in sync to exercise the verifier against
	// the trusted options even when the entire plan has been rewritten.
	bind := slices.Index(p.Inner, ProbeReleaseExpect)
	for name, change := range map[string]func([]string) []string{
		"missing":         func(a []string) []string { return slices.Delete(a, at, at+1) },
		"duplicate":       func(a []string) []string { return slices.Insert(a, at, ProbeStrictDeliveryV2) },
		"after delimiter": func(a []string) []string { return append(slices.Delete(a, at, at+1), ProbeStrictDeliveryV2) },
		"reordered": func(a []string) []string {
			return slices.Insert(slices.Delete(a, at, at+1), bind, ProbeStrictDeliveryV2)
		},
		"missing binding":   func(a []string) []string { return slices.Delete(a, bind, bind+2) },
		"duplicate binding": func(a []string) []string { return slices.Insert(a, bind, ProbeReleaseExpect, a[bind+1]) },
		"altered binding":   func(a []string) []string { a[bind+1] = "4:" + sampleIntent + ":" + p.Digest; return a },
	} {
		bad := clonePlan(p)
		bad.Inner = change(bad.Inner)
		if probs := Verify(resync(bad), in, strict); !hasKind(probs, ProbGate) {
			t.Errorf("%s: want a gate problem, got %v", name, probs)
		}
	}
	bad := clonePlan(p)
	bad.Argv[len(bad.Argv)-len(p.Inner)+at] = "--other"
	if !hasKind(Verify(bad, in, strict), ProbShape) {
		t.Fatal("changed argv accepted with intact Inner")
	}
}
