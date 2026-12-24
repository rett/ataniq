package sandboxnet

// Freezing a policy when it is ready. frozenPolicies only grows; a listed
// golden is never edited; a change of a frozen policy's values is a new name;
// a name is frozen the moment it becomes ready. Each golden in
// testdata/frozen holds every accessor's value of one listed policy, in the
// fixed text form of renderFrozen, so a changed value of a frozen policy
// fails here whatever other test missed it.

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var frozenPolicies = []PolicyName{PolicyOpen, PolicyDropLocal}

// frozenFile is the golden of a policy: its name with "/" replaced by "_".
func frozenFile(name PolicyName) string {
	return filepath.Join("testdata", "frozen", strings.ReplaceAll(string(name), "/", "_")+".txt")
}

// renderFrozen writes every accessor of p, one line each in the order of
// the method names: every exported method that takes no argument. One that
// does not return exactly one value, or a value of a type it does not know,
// is an error, so a new accessor cannot be left out silently.
func renderFrozen(p Policy) (string, error) {
	var b strings.Builder
	v := reflect.ValueOf(p)
	ty := v.Type()
	for i := range ty.NumMethod() {
		m := ty.Method(i)
		if m.Type.NumIn() != 1 {
			continue
		}
		if m.Type.NumOut() != 1 {
			return "", fmt.Errorf("%s returns %d values, not one", m.Name, m.Type.NumOut())
		}
		text, err := frozenValue(v.Method(i).Call(nil)[0].Interface())
		if err != nil {
			return "", fmt.Errorf("%s: %w", m.Name, err)
		}
		fmt.Fprintf(&b, "%s: %s\n", m.Name, text)
	}
	return b.String(), nil
}

func frozenValue(x any) (string, error) {
	list := func(n int, item func(int) string) string {
		if n == 0 {
			return "[]"
		}
		out := make([]string, n)
		for i := range out {
			out[i] = item(i)
		}
		return "[" + strings.Join(out, " ") + "]"
	}
	switch x := x.(type) {
	case string:
		return strconv.Quote(x), nil
	case PolicyName:
		return strconv.Quote(string(x)), nil
	case bool:
		return strconv.FormatBool(x), nil
	case uint16:
		return strconv.Itoa(int(x)), nil
	case []string:
		return list(len(x), func(i int) string { return strconv.Quote(x[i]) }), nil
	case []netip.Prefix:
		return list(len(x), func(i int) string { return x[i].String() }), nil
	case []netip.Addr:
		return list(len(x), func(i int) string { return frozenAddr(x[i]) }), nil
	case netip.Addr:
		return frozenAddr(x), nil
	case netip.AddrPort:
		if !x.IsValid() {
			return "none", nil
		}
		return x.String(), nil
	}
	return "", fmt.Errorf("a value of type %T has no frozen form", x)
}

func frozenAddr(a netip.Addr) string {
	if !a.IsValid() {
		return "none"
	}
	return a.String()
}

func TestFrozenPoliciesKeepTheirValues(t *testing.T) {
	if len(frozenPolicies) == 0 {
		t.Fatal("no policy is frozen")
	}
	for i, name := range frozenPolicies {
		if slices.Contains(frozenPolicies[:i], name) {
			t.Errorf("%s is frozen twice", name)
		}
		if !slices.Contains(knownPolicies, name) {
			t.Errorf("the frozen %s is not a known policy", name)
		}
		got, err := renderFrozen(mustPolicy(t, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want, err := os.ReadFile(frozenFile(name))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got != string(want) {
			t.Errorf("%s does not keep the values of %s:\ngot\n%s\nwant\n%s", name, frozenFile(name), got, want)
		}
	}
}

// Every exported method of Policy that takes no argument has its line in the
// frozen form, so a value added later is frozen too. The method set is read
// by reflection, apart from the renderer's own walk.
func TestFrozenRenderingCoversEveryAccessor(t *testing.T) {
	p := mustPolicy(t, PolicyProviderOnly)
	got, err := renderFrozen(p)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	keys := map[string]string{}
	for _, l := range lines {
		k, v, ok := strings.Cut(l, ": ")
		if !ok {
			t.Fatalf("the line %q is not key: value", l)
		}
		if _, seen := keys[k]; seen {
			t.Errorf("%s has two lines", k)
		}
		keys[k] = v
	}
	accessors := 0
	ty := reflect.TypeOf(Policy{})
	for i := range ty.NumMethod() {
		m := ty.Method(i)
		if m.Type.NumIn() != 1 {
			continue
		}
		accessors++
		if _, ok := keys[m.Name]; !ok {
			t.Errorf("the frozen form has no %s", m.Name)
		}
	}
	if accessors != len(keys) {
		t.Errorf("the frozen form has %d lines for %d accessors", len(keys), accessors)
	}
	// The values of the proxy are in it now, as the accessors give them.
	for k, want := range map[string]string{
		"ProxyHostPort":   strconv.Itoa(int(p.ProxyHostPort())),
		"ProxyNSPort":     strconv.Itoa(int(p.ProxyNSPort())),
		"RefusalProbe":    strconv.Quote(p.RefusalProbe()),
		"NoProxy":         strconv.Quote(p.NoProxy()),
		"OutsideLoopback": p.OutsideLoopback().String(),
	} {
		if keys[k] != want {
			t.Errorf("%s: frozen as %q, want %q", k, keys[k], want)
		}
	}
	for _, k := range []string{"ProxyHostPort", "ProxyNSPort", "RefusalProbe", "NoProxy", "OutsideLoopback"} {
		if v := keys[k]; v == "" || v == "0" || v == `""` || v == "none" {
			t.Errorf("%s is empty in the form of provider-only/1", k)
		}
	}
}

func TestEveryReadyPolicyIsFrozen(t *testing.T) {
	for _, name := range knownPolicies {
		if !mustPolicy(t, name).Ready() {
			continue
		}
		if !slices.Contains(frozenPolicies, name) {
			t.Errorf("%s is ready and not frozen", name)
		}
		if _, err := os.Stat(frozenFile(name)); err != nil {
			t.Errorf("%s is ready and has no golden: %v", name, err)
		}
	}
}
