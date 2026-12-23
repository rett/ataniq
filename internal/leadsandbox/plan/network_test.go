package plan

import (
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
)

func policyArgs(t *testing.T, name sandboxnet.PolicyName) []string {
	t.Helper()
	p, err := sandboxnet.LookupPolicy(name)
	if err != nil {
		t.Fatal(err)
	}
	return p.PastaArgs()
}

// The plan takes pasta's arguments from the policy of the inputs, and the
// empty name is open.
func TestPastaArgumentsAreThePolicys(t *testing.T) {
	for _, c := range []struct{ named, want sandboxnet.PolicyName }{
		{"", sandboxnet.PolicyOpen}, {sandboxnet.PolicyOpen, sandboxnet.PolicyOpen}, {sandboxnet.PolicyDropLocal, sandboxnet.PolicyDropLocal},
	} {
		in := fixture(profile.Claude)
		in.Network = c.named
		o := options(in, allPresent(t, in))
		p := mustBuild(t, in, o)
		if !equal(p.Pasta[1:], policyArgs(t, c.want)) {
			t.Errorf("%q: pasta part = %q", c.named, p.Pasta)
		}
		if probs := Verify(p, in, o); len(probs) > 0 {
			t.Errorf("%q: %v", c.named, probs)
		}
	}
	in := fixture(profile.Claude)
	in.Network = "drop-local/2"
	if _, err := Build(in, options(in, nil)); err == nil || !strings.Contains(err.Error(), "network policy") {
		t.Errorf("an unknown policy gives %v", err)
	}
}

// The arguments of one policy under the other are found, and so is each word
// of drop-local/1 that is missing, whatever else of the plan still agrees.
func TestVerifyHoldsPastaToThePolicy(t *testing.T) {
	open, drop := policyArgs(t, sandboxnet.PolicyOpen), policyArgs(t, sandboxnet.PolicyDropLocal)
	check := func(name string, in profile.Inputs, args []string) {
		t.Helper()
		o := options(in, allPresent(t, in))
		p := clonePlan(mustBuild(t, in, o))
		p.Pasta = append(p.Pasta[:1:1], args...)
		if probs := Verify(resync(p), in, o); len(probs) != 1 || probs[0].Kind != ProbPasta {
			t.Errorf("%s: %v, want the one problem %s", name, probs, ProbPasta)
		}
	}
	plain, local := fixture(profile.Claude), dropLocal(fixture(profile.Claude))
	check("drop-local arguments under open", plain, drop)
	check("open arguments under drop-local", local, open)
	for _, w := range []string{"-4", "--dns-forward", sandboxnet.ForwardedNameserver, "--dns-host", sandboxnet.StubNameserver} {
		i := slices.Index(drop, w)
		if i < 0 || slices.Contains(open, w) {
			t.Fatalf("%s is not a word of drop-local alone", w)
		}
		check("without "+w, local, slices.Delete(slices.Clone(drop), i, i+1))
	}
}

// A plan of drop-local says what it does not show: the address filter.
func TestNetworkNote(t *testing.T) {
	note := func(in profile.Inputs) string {
		t.Helper()
		for _, n := range mustBuild(t, in, options(in, nil)).Notes {
			if strings.HasPrefix(n, "network: ") {
				return n
			}
		}
		t.Fatal("no network note")
		return ""
	}
	if got := note(fixture(profile.Claude)); !strings.HasSuffix(got, "outbound traffic is not narrowed") {
		t.Errorf("open: %q", got)
	}
	got := note(dropLocal(fixture(profile.Claude)))
	for _, w := range []string{"policy drop-local/1", "IPv4 only", "stub resolver", "forwards no port", "workload unit", "root launcher", "does not show"} {
		if !strings.Contains(got, w) {
			t.Errorf("drop-local: %q lacks %q", got, w)
		}
	}
}
