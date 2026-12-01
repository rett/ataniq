package leaddaemon

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/leadholder/wire"
)

// pk4Secret is an obvious test secret; pk4OtherSecret is an impostor's.
var (
	pk4Secret      = bytes.Repeat([]byte{0x5a}, wire.LaunchAuthSecretSize)
	pk4OtherSecret = bytes.Repeat([]byte{0xa5}, wire.LaunchAuthSecretSize)
)

func pk4TestBinding() wire.LaunchBinding {
	return wire.LaunchBinding{
		Role: "project/lead", Home: strings.Repeat("1", 64), BindingID: "binding-1:test",
		Holder: wire.LaunchHolder{Authority: strings.Repeat("2", 64), Store: "store-1", Incarnation: strings.Repeat("3", 32)},
		Epoch:  7, Intent: strings.Repeat("4", 32),
	}
}

func pk4Config0(dial func(context.Context) (net.Conn, error)) pk4Config {
	return pk4Config{
		Dial: dial, Binding: pk4TestBinding(), Secret: pk4Secret,
		Local:   wire.VersionRange{Min: wire.ControlVersion, Max: wire.LaunchAuthVersion},
		Timeout: 5 * time.Second,
	}
}

// pk4Counted is a dial function that counts its calls and connects nothing.
type pk4Counted struct{ calls atomic.Int32 }

func (c *pk4Counted) dial(context.Context) (net.Conn, error) {
	c.calls.Add(1)
	return nil, errors.New("pk4: no connection in this test")
}

func pk4MustHolder(t *testing.T, c pk4Config) *pk4Holder {
	t.Helper()
	h, err := pk4NewHolder(c)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// pk4Errs collects the errors and values of the refusals for SecretNeverInErrors.
type pk4Errs struct {
	mu     sync.Mutex
	values []any
	taboo  []string
}

func (e *pk4Errs) add(vs ...any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.values = append(e.values, vs...)
}

var pk4Collected = &pk4Errs{}

func TestPK4(t *testing.T) {
	t.Run("ConfigRefusedBeforeDial", pk4TestConfigRefusedBeforeDial)
	t.Run("SecretNeverInErrors", pk4TestSecretNeverInErrors)
	t.Run("FileUntaggedNoPathsNoDial", pk4TestFileUntaggedNoPathsNoDial)
}

// pk4Battery are the refusals SecretNeverInErrors runs again and reads.
var pk4Battery = []struct {
	name string
	fn   func(*testing.T)
}{
	{"ConfigRefusedBeforeDial", pk4TestConfigRefusedBeforeDial},
}

func pk4TestConfigRefusedBeforeDial(t *testing.T) {
	type change func(*pk4Config)
	bind := func(f func(*wire.LaunchBinding)) change {
		return func(c *pk4Config) { f(&c.Binding) }
	}
	cases := []struct {
		name, member string
		change       change
	}{
		{"secret 31", "Secret", func(c *pk4Config) { c.Secret = pk4Secret[:31] }},
		{"secret 33", "Secret", func(c *pk4Config) { c.Secret = append(bytes.Clone(pk4Secret), 1) }},
		{"secret zero", "Secret", func(c *pk4Config) { c.Secret = make([]byte, 32) }},
		{"bad home", "Binding", bind(func(b *wire.LaunchBinding) { b.Home = "home" })},
		{"no intent", "Binding", bind(func(b *wire.LaunchBinding) { b.Intent = "" })},
		{"upper-case intent", "Binding", bind(func(b *wire.LaunchBinding) { b.Intent = strings.Repeat("A", 32) })},
		{"epoch 0", "Binding", bind(func(b *wire.LaunchBinding) { b.Epoch = 0 })},
		{"range 1-2", "Local", func(c *pk4Config) { c.Local = wire.VersionRange{Min: 1, Max: 2} }},
		{"range 2-3", "Local", func(c *pk4Config) { c.Local = wire.VersionRange{Min: 2, Max: 3} }},
		{"range 1-4", "Local", func(c *pk4Config) { c.Local = wire.VersionRange{Min: 1, Max: 4} }},
		{"zero timeout", "Timeout", func(c *pk4Config) { c.Timeout = 0 }},
		{"nil dial", "Dial", func(c *pk4Config) { c.Dial = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := &pk4Counted{}
			c := pk4Config0(n.dial)
			tc.change(&c)
			h, err := pk4NewHolder(c)
			var ce *pk4ConfigError
			if h != nil || !errors.As(err, &ce) || ce.Member != tc.member {
				t.Fatalf("holder %v err %v, want a refusal of %s", h, err, tc.member)
			}
			if n.calls.Load() != 0 {
				t.Fatalf("%d dial calls", n.calls.Load())
			}
			pk4Collected.add(err, c)
		})
	}
	// The holder keeps its own copy of the secret.
	c := pk4Config0((&pk4Counted{}).dial)
	c.Secret = bytes.Clone(pk4Secret)
	h := pk4MustHolder(t, c)
	c.Secret[0] ^= 0xff
	if !bytes.Equal(h.secret, pk4Secret) {
		t.Fatal("the holder shares the caller's secret slice")
	}
}

func pk4TestSecretNeverInErrors(t *testing.T) {
	e := &pk4Errs{}
	pk4Collected = e
	defer func() { pk4Collected = &pk4Errs{} }()
	for _, b := range pk4Battery {
		if !t.Run(b.name, b.fn) {
			t.FailNow()
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.values) < 20 {
		t.Fatalf("only %d values collected", len(e.values))
	}
	taboo := append([]string{
		hex.EncodeToString(pk4Secret), hex.EncodeToString(pk4OtherSecret),
		string(pk4Secret), string(pk4OtherSecret),
		fmt.Sprint(pk4Secret), fmt.Sprintf("%#v", pk4Secret),
		fmt.Sprint(pk4OtherSecret), fmt.Sprintf("%#v", pk4OtherSecret),
	}, e.taboo...)
	c := pk4Config0((&pk4Counted{}).dial)
	values := append([]any{pk4MustHolder(t, c), c}, e.values...)
	for i, v := range values {
		var texts []string
		if err, ok := v.(error); ok && err != nil {
			texts = append(texts, err.Error())
		}
		texts = append(texts, fmt.Sprintf("%v", v), fmt.Sprintf("%+v", v), fmt.Sprintf("%#v", v), fmt.Sprintf("%s", v))
		for _, text := range texts {
			for _, bad := range taboo {
				if bad != "" && strings.Contains(strings.ToLower(text), strings.ToLower(bad)) {
					t.Fatalf("value %d (%T) holds a secret, a nonce or a MAC: %q", i, v, text)
				}
			}
		}
	}
}

func pk4TestFileUntaggedNoPathsNoDial(t *testing.T) {
	const name = "pk4client_linux.go"
	src, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	for _, line := range strings.Split(string(src), "\n") {
		if strings.HasPrefix(line, "//go:build") || strings.HasPrefix(line, "// +build") {
			t.Fatalf("%s has a build constraint line: %s", name, line)
		}
	}
	f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{
		"ataniq/internal/leadholder/wire": true, "ataniq/internal/launchpolicy": true, "ataniq/internal/pack": true,
	}
	refused := map[string]bool{
		"os": true, "os/exec": true, "log": true, "log/slog": true, "syscall": true,
		"golang.org/x/sys/unix": true, "path": true, "path/filepath": true,
	}
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		first, _, _ := strings.Cut(p, "/")
		switch {
		case allowed[p]:
		case refused[p]:
			t.Errorf("%s imports %s", name, p)
		case strings.HasPrefix(p, "ataniq/"), strings.Contains(first, "."):
			t.Errorf("%s imports %s, outside the allowed set", name, p)
		}
	}
	for _, bad := range []string{"net.Dial", "DialContext", "Listen"} {
		if strings.Contains(string(src), bad) {
			t.Errorf("%s holds %q", name, bad)
		}
	}
	for _, prefix := range []string{`"/etc/`, `"/run/`, `"/var/`, `"/usr/`, `"/home/`, "`/etc/", "`/run/", "`/var/", "`/usr/", "`/home/"} {
		if strings.Contains(string(src), prefix) {
			t.Errorf("%s holds a string literal starting %s", name, prefix[1:])
		}
	}
}
