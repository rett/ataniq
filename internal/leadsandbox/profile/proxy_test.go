package profile

import (
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/sandboxnet"
)

// Every value below comes from the policy's accessors, so the tests hold
// whether or not provider-only/1 is ready.

// proxyPolicy is the policy with an egress proxy, read from its accessors.
func proxyPolicy(t *testing.T) sandboxnet.Policy {
	t.Helper()
	p, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderOnly)
	if err != nil {
		t.Fatal(err)
	}
	if !p.HasProxy() || p.ProxyURL() == "" || p.NoProxy() == "" {
		t.Fatalf("%s has no egress proxy", p.Name())
	}
	return p
}

// withPolicy is the fixture of a runtime under a named policy.
func withPolicy(rt Runtime, name sandboxnet.PolicyName) Inputs {
	in := fixture(rt)
	in.Network = name
	return in
}

// noProxyPolicies are the policies without an egress proxy, the empty name
// included.
var noProxyPolicies = []sandboxnet.PolicyName{"", sandboxnet.PolicyOpen, sandboxnet.PolicyDropLocal}

// A policy with an egress proxy refuses the render gate folder; the policies
// without one still bind it.
func TestRenderGateRefusedUnderProxy(t *testing.T) {
	p := proxyPolicy(t)
	for _, rt := range Runtimes() {
		in := withPolicy(rt, p.Name())
		if err := in.Validate(); err != nil {
			t.Fatalf("%s: %s without a render gate is refused: %v", rt, p.Name(), err)
		}
		in.RenderGateDir = sampleGate
		_, derr := in.Digest()
		_, berr := in.Binds()
		for what, err := range map[string]error{"Validate": in.Validate(), "Digest": derr, "Binds": berr} {
			if err == nil {
				t.Errorf("%s: %s accepts a render gate under %s", rt, what, p.Name())
				continue
			}
			r := refusalOf(t, err)
			if r.Field != "render gate folder" || r.Reason != "a network policy with an egress proxy binds no render gate" {
				t.Errorf("%s: %s: %v", rt, what, err)
			}
		}
		for _, name := range noProxyPolicies {
			g := withPolicy(rt, name)
			g.RenderGateDir = sampleGate
			if err := g.Validate(); err != nil {
				t.Errorf("%s: %q refuses the render gate: %v", rt, name, err)
			}
			if byRole, _ := gateRows(mustBinds(t, g)); len(byRole) != 1 {
				t.Errorf("%s: %q: %d render gate rows, want 1", rt, name, len(byRole))
			}
		}
	}
}

// The four proxy variables are in the environment and in the names of a
// policy with an egress proxy, with the policy's values, and in neither under
// the others. Nothing else of the environment differs from drop-local/1's.
func TestProxyEnvUnderProxyPolicy(t *testing.T) {
	p := proxyPolicy(t)
	want := map[string]string{
		"HTTPS_PROXY": p.ProxyURL(), "https_proxy": p.ProxyURL(),
		"NO_PROXY": p.NoProxy(), "no_proxy": p.NoProxy(),
	}
	for _, rt := range Runtimes() {
		in := withPolicy(rt, p.Name())
		env := envMap(t, in)
		names := in.EnvNames()
		for n, v := range want {
			if got, ok := env[n]; !ok || got != v {
				t.Errorf("%s: %s = %q (set %v), want %q", rt, n, got, ok, v)
			}
			if !contains(names, n) {
				t.Errorf("%s: EnvNames lacks %s", rt, n)
			}
		}
		d := in.definition()
		if !slices.Equal(d.EnvNames, names) {
			t.Errorf("%s: the definition's names are not EnvNames", rt)
		}
		other := envMap(t, withPolicy(rt, sandboxnet.PolicyDropLocal))
		for n := range want {
			delete(env, n)
		}
		if len(env) != len(other) {
			t.Errorf("%s: %d other variables, drop-local/1 has %d", rt, len(env), len(other))
		}
		for n, v := range other {
			if env[n] != v {
				t.Errorf("%s: %s = %q, drop-local/1 has %q", rt, n, env[n], v)
			}
		}
		for _, name := range noProxyPolicies {
			o := withPolicy(rt, name)
			oenv, onames := envMap(t, o), o.EnvNames()
			for n := range want {
				if _, ok := oenv[n]; ok {
					t.Errorf("%s: %q sets %s", rt, name, n)
				}
				if contains(onames, n) {
					t.Errorf("%s: %q names %s", rt, name, n)
				}
			}
		}
	}
}

// mixedCase is a name with the first letter of each part in upper case and
// the rest in lower case: Https_Proxy.
func mixedCase(name string) string {
	parts := strings.Split(strings.ToLower(name), "_")
	for i, s := range parts {
		if s != "" {
			parts[i] = strings.ToUpper(s[:1]) + s[1:]
		}
	}
	return strings.Join(parts, "_")
}

// Under a policy with an egress proxy a profile may not add a proxy name in
// any case; under the others it may, as CheckEnvName alone allows.
func TestProxyNamesRefusedUnderProxy(t *testing.T) {
	p := proxyPolicy(t)
	for _, base := range []string{"HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY", "NO_PROXY"} {
		for _, name := range []string{base, strings.ToLower(base), mixedCase(base)} {
			if err := CheckEnvName(name); err != nil {
				t.Errorf("CheckEnvName(%q) = %v, want it accepted", name, err)
			}
			for _, rt := range Runtimes() {
				in := withPolicy(rt, p.Name())
				in.ExtraEnv = []EnvVar{{name, "http://127.0.0.1:9"}}
				err := in.Validate()
				if err == nil {
					t.Errorf("%s: %s accepts the added %s", rt, p.Name(), name)
					continue
				}
				r := refusalOf(t, err)
				if want := "environment name " + quoteName(name); r.Field != want {
					t.Errorf("%s: %s: field %q, want %q", rt, name, r.Field, want)
				}
				if r.Reason != "a policy with an egress proxy sets the proxy itself" {
					t.Errorf("%s: %s: reason %q", rt, name, r.Reason)
				}
				for _, other := range noProxyPolicies {
					o := withPolicy(rt, other)
					o.ExtraEnv = in.ExtraEnv
					if err := o.Validate(); err != nil {
						t.Errorf("%s: %q refuses the added %s: %v", rt, other, name, err)
					}
				}
			}
		}
	}
	// A name that only contains a proxy name is no proxy name.
	for _, rt := range Runtimes() {
		in := withPolicy(rt, p.Name())
		in.ExtraEnv = []EnvVar{{"MY_HTTPS_PROXY_HINT", "1"}}
		if err := in.Validate(); err != nil {
			t.Errorf("%s: %s refuses a name that only holds a proxy name: %v", rt, p.Name(), err)
		}
	}
}
