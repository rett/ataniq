package hostkey

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/hostlayout"
	"ataniq/internal/renderbroker/rbsig"
)

const vectorDir = "../testdata/render-broker/vectors/common/"

// vectorPin is the vendored allowed_signers file of the vectors.
func vectorPin(t *testing.T) ([]byte, vectorKeys) {
	t.Helper()
	keys := loadVectorKeys(t)
	b, err := os.ReadFile(vectorDir + keys.Owner.AllowedSigners)
	if err != nil {
		t.Fatal(err)
	}
	return b, keys
}

// vectorLine splits the vendored key line into principal, option and key.
func vectorLine(t *testing.T) (principal, option, key string) {
	t.Helper()
	b, _ := vectorPin(t)
	f := strings.Fields(string(b))
	if len(f) != 4 {
		t.Fatalf("vendored allowed_signers has %d fields", len(f))
	}
	return f[0], f[1], f[2] + " " + f[3]
}

func TestSignersPathIsTheLayoutName(t *testing.T) {
	if got, want := SignersPath(), hostlayout.Current().RenderSignersPath; got != want || want == "" {
		t.Fatalf("SignersPath %q, want the layout's RenderSignersPath %q", got, want)
	}
}

func TestNamespacesAreTheSpecs(t *testing.T) {
	_, keys := vectorPin(t)
	var want []string
	for _, ns := range keys.Owner.Namespaces {
		want = append(want, ns)
	}
	got := Namespaces[:]
	slices.Sort(want)
	got = slices.Sorted(slices.Values(got))
	if !slices.Equal(got, want) {
		t.Fatalf("Namespaces %v, want the vectors' %v", got, want)
	}
}

func TestParseTheVectorPin(t *testing.T) {
	b, keys := vectorPin(t)
	p, err := ParseSigners(b)
	if err != nil {
		t.Fatal(err)
	}
	want := rbsig.OwnerPin{Principal: keys.Owner.Principal, KeyID: keys.Owner.KeyID}
	if p.Owner != want {
		t.Fatalf("pin %+v, want %+v", p.Owner, want)
	}
	if id, _ := rbsig.KeyID(p.Key); id != want.KeyID {
		t.Fatalf("pinned key's id %s, want %s", id, want.KeyID)
	}
	if err := p.Check(want); err != nil {
		t.Fatalf("Check of the equal owner_pin: %v", err)
	}
}

func TestPinCheckRefusesADifferentOwnerPin(t *testing.T) {
	b, keys := vectorPin(t)
	p, err := ParseSigners(b)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []rbsig.OwnerPin{
		{Principal: "other@test.invalid", KeyID: keys.Owner.KeyID},
		{Principal: keys.Owner.Principal, KeyID: keys.Ed25519.Keys["rogue"].KeyID},
		{Principal: keys.Owner.Principal},
		{KeyID: keys.Owner.KeyID},
		{},
	} {
		if err := p.Check(c); !errors.Is(err, ErrPinMismatch) {
			t.Errorf("Check(%+v): %v, want ErrPinMismatch", c, err)
		}
	}
}

func TestParseSignersAccepts(t *testing.T) {
	principal, option, key := vectorLine(t)
	reordered := `namespaces="render-release,render-lookup,render-qualify,render-reconcile,render-envelope"`
	for _, c := range []struct{ name, pin string }{
		{"comments and blank lines", "# owner pin\n\n" + principal + " " + option + " " + key + " a comment\n\n"},
		{"no final newline", principal + " " + option + " " + key},
		{"tabs", principal + "\t" + option + "\t" + key},
		{"namespaces in another order", principal + " " + reordered + " " + key},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, err := ParseSigners([]byte(c.pin)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestParseSignersRefuses(t *testing.T) {
	principal, option, key := vectorLine(t)
	line := principal + " " + option + " " + key
	ns := func(list string) string { return principal + ` namespaces="` + list + `" ` + key }
	cases := []struct{ name, pin string }{
		{"empty", ""},
		{"only comments", "# nothing\n\n"},
		{"two key lines", line + "\n" + line + "\n"},
		{"leading space", " " + line},
		{"CR", line + "\r\n"},
		{"NUL", line + "\x00"},
		{"invalid UTF-8", line + " \xff"},
		{"over 4 KiB", "#" + strings.Repeat("x", maxPinBytes) + "\n" + line},
		{"no option", principal + " " + key},
		{"activation namespace", principal + ` namespaces="ataniq.managed.activation.v1" ` + key},
		{"pattern namespace", ns("render-*")},
		{"four namespaces", ns("render-envelope,render-reconcile,render-qualify,render-lookup")},
		{"six namespaces", ns("render-envelope,render-reconcile,render-qualify,render-lookup,render-release,render-other")},
		{"duplicate namespace", ns("render-envelope,render-envelope,render-qualify,render-lookup,render-release")},
		{"empty namespace", ns("render-envelope,render-reconcile,render-qualify,render-lookup,render-release,")},
		{"unquoted", principal + " namespaces=render-envelope,render-reconcile,render-qualify,render-lookup,render-release " + key},
		{"second option", principal + " " + option + ",cert-authority " + key},
		{"cert-authority first", principal + " cert-authority," + option + " " + key},
		{"rsa key type", principal + " " + option + " ssh-rsa " + strings.Fields(key)[1]},
		{"key type mismatch", principal + " " + option + " ssh-ed25519 AAAAB3NzaC1yc2EAAAADAQABAAAAgQ=="},
		{"bad base64", principal + " " + option + " ssh-ed25519 not*base64"},
		{"truncated key", principal + " " + option + " ssh-ed25519 " + strings.Fields(key)[1][:40]},
		{"principal list", "a@test.invalid," + line},
		{"principal pattern", "*@test.invalid " + option + " " + key},
		{"principal negation", "!x " + option + " " + key},
		{"principal quote", `"owner" ` + option + " " + key},
		{"principal too long", strings.Repeat("p", 257) + " " + option + " " + key},
		{"missing key", principal + " " + option + " ssh-ed25519"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if p, err := ParseSigners([]byte(c.pin)); !errors.Is(err, ErrMalformed) {
				t.Fatalf("got %+v, %v, want ErrMalformed", p.Owner, err)
			}
		})
	}
}

// pinFile writes the vendored pin into a temporary file of mode.
func pinFile(t *testing.T, mode fs.FileMode) string {
	t.Helper()
	b, _ := vectorPin(t)
	path := filepath.Join(t.TempDir(), "render-signers")
	writeFile(t, path, b, mode)
	return path
}

func TestLoadSigners(t *testing.T) {
	uid := uint32(os.Getuid())
	_, keys := vectorPin(t)
	for _, mode := range []fs.FileMode{0o644, 0o640, 0o600, 0o444, 0o400} {
		p, err := loadSigners(pinFile(t, mode), uid)
		if err != nil || p.Owner.KeyID != keys.Owner.KeyID {
			t.Fatalf("mode %v: %+v, %v", mode, p.Owner, err)
		}
	}
}

func TestLoadSignersRefusals(t *testing.T) {
	uid := uint32(os.Getuid())
	t.Run("not root-owned", func(t *testing.T) {
		if uid == 0 {
			t.Fatal("the tests run unprivileged")
		}
		if _, err := LoadSigners(pinFile(t, 0o644)); !errors.Is(err, ErrUntrusted) || !strings.Contains(err.Error(), "not root") {
			t.Fatalf("%v, want ErrUntrusted for an owner other than root", err)
		}
	})
	for _, mode := range []fs.FileMode{0o664, 0o646, 0o666, 0o620, 0o602, 0o644 | fs.ModeSetuid} {
		if _, err := loadSigners(pinFile(t, mode), uid); !errors.Is(err, ErrUntrusted) {
			t.Errorf("mode %v: %v, want ErrUntrusted", mode, err)
		}
	}
	good := pinFile(t, 0o644)
	cases := []struct {
		name  string
		path  func(t *testing.T) string
		class error
	}{
		{"symlink to a good pin", func(t *testing.T) string {
			link := filepath.Join(t.TempDir(), "render-signers")
			if err := os.Symlink(good, link); err != nil {
				t.Fatal(err)
			}
			return link
		}, ErrUntrusted},
		{"folder", func(t *testing.T) string { return t.TempDir() }, ErrUntrusted},
		{"second link", func(t *testing.T) string {
			link := filepath.Join(t.TempDir(), "render-signers")
			if err := os.Link(good, link); err != nil {
				t.Fatal(err)
			}
			return link
		}, ErrUntrusted},
		{"missing", func(t *testing.T) string { return filepath.Join(t.TempDir(), "absent") }, ErrMissing},
		{"over 4 KiB", func(t *testing.T) string {
			path := filepath.Join(t.TempDir(), "render-signers")
			writeFile(t, path, []byte(strings.Repeat("#\n", maxPinBytes)), 0o644)
			return path
		}, ErrMalformed},
		{"malformed", func(t *testing.T) string {
			path := filepath.Join(t.TempDir(), "render-signers")
			writeFile(t, path, []byte("owner ssh-ed25519 AAAA\n"), 0o644)
			return path
		}, ErrMalformed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := loadSigners(c.path(t), uid); !errors.Is(err, c.class) {
				t.Fatalf("%v, want %v", err, c.class)
			}
		})
	}
	if _, err := loadSigners(good, uid+1); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("pin of another owner: %v, want ErrUntrusted", err)
	}
}
