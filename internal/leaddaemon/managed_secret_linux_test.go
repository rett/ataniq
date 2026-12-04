package leaddaemon

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/leadholder/wire"
)

// The holder names of the table's tests: well-formed one-use names of obvious
// test stems.
var (
	secretHolderA   = "ataniq-m2-" + strings.Repeat("a", 32) + "-holder.service"
	secretHolderB   = "ataniq-m2-" + strings.Repeat("b", 32) + "-holder.service"
	secretWorkloadA = "ataniq-m2-" + strings.Repeat("a", 32) + "-workload.service"
)

// secretMarker is 32 obvious test bytes.
var secretMarker = bytes.Repeat([]byte{0x5a}, wire.LaunchAuthSecretSize)

func markerForms() []string {
	h := hex.EncodeToString(secretMarker)
	return []string{string(secretMarker), h, strings.ToUpper(h), base64.StdEncoding.EncodeToString(secretMarker),
		base64.URLEncoding.EncodeToString(secretMarker), base64.RawStdEncoding.EncodeToString(secretMarker),
		base64.RawURLEncoding.EncodeToString(secretMarker)}
}

func TestManagedSecret(t *testing.T) {
	t.Run("ReleasedMarkGoesWithTheSecret", func(t *testing.T) {
		tab := newLaunchSecrets(bytes.NewReader(bytes.Repeat(secretMarker, 2)))
		unreleased := func() {
			t.Helper()
			if b, ok := tab.releasedSecret(secretHolderA); ok || b != nil {
				t.Fatal("the table returned a secret before release")
			}
		}
		if tab.markReleased(secretHolderA) {
			t.Fatal("marked an absent launch")
		}
		unreleased()
		draw := func() {
			t.Helper()
			if _, err := tab.draw(secretHolderA); err != nil {
				t.Fatal(err)
			}
		}
		draw()
		unreleased()
		format := func() string { return fmt.Sprintf("%#v %v", tab, tab.entries[secretHolderA]) }
		before := format()
		if !tab.markReleased(secretHolderA) || format() != before {
			t.Fatal("missing release mark or mark visible in formatted output")
		}
		for _, form := range markerForms() {
			if strings.Contains(before, form) {
				t.Fatal("formatted output holds the secret")
			}
		}
		for i := 0; i < 2; i++ {
			b, ok := tab.releasedSecret(secretHolderA)
			if !ok || !bytes.Equal(b, secretMarker) {
				t.Fatal("did not get a fresh copy of the released secret")
			}
			clear(b)
		}
		tab.forget(secretHolderA)
		unreleased()
		draw()
		unreleased()
	})

	t.Run("HeldInMemoryOnly", func(t *testing.T) {
		other := bytes.Repeat([]byte{0x3c}, wire.LaunchAuthSecretSize)
		tab := newLaunchSecrets(bytes.NewReader(append(append([]byte(nil), secretMarker...), other...)))
		got, err := tab.draw(secretHolderA)
		if err != nil || !bytes.Equal(got, secretMarker) {
			t.Fatalf("draw: %x %v", got, err)
		}
		got[0] ^= 0xff
		again, ok := tab.secret(secretHolderA)
		if !ok || !bytes.Equal(again, secretMarker) {
			t.Fatal("changing a drawn copy changed what is stored")
		}
		again[1] ^= 0xff
		if s, _ := tab.secret(secretHolderA); !bytes.Equal(s, secretMarker) {
			t.Fatal("changing a read copy changed what is stored")
		}
		b, err := tab.draw(secretHolderB)
		if err != nil || !bytes.Equal(b, other) {
			t.Fatalf("a second holder: %v", err)
		}
		if s, _ := tab.secret(secretHolderA); !bytes.Equal(s, secretMarker) {
			t.Error("a second holder changed the first one's secret")
		}
		// A second draw for a holder is refused and keeps the first.
		if _, err := tab.draw(secretHolderA); err == nil {
			t.Error("a second draw was taken")
		}
		if s, _ := tab.secret(secretHolderA); !bytes.Equal(s, secretMarker) {
			t.Error("a refused draw changed the secret")
		}
		// A short read and an all-zero read store nothing.
		short := newLaunchSecrets(bytes.NewReader(secretMarker[:31]))
		if _, err := short.draw(secretHolderA); err == nil {
			t.Error("a short read was taken")
		}
		zero := newLaunchSecrets(bytes.NewReader(make([]byte, wire.LaunchAuthSecretSize)))
		if _, err := zero.draw(secretHolderA); err == nil {
			t.Error("an all-zero read was taken")
		}
		for _, tb := range []*launchSecrets{short, zero} {
			if _, ok := tb.secret(secretHolderA); ok || len(tb.entries) != 0 {
				t.Error("a failed draw stored a secret")
			}
		}
		// Only a holder's name is a key.
		for _, n := range []string{secretWorkloadA, "", "not a unit", "ataniq-lead-p.service"} {
			if _, err := tab.draw(n); err == nil {
				t.Errorf("%q was taken as a key", n)
			}
		}
		// A nil reader draws from crypto/rand.
		r, err := newLaunchSecrets(nil).draw(secretHolderA)
		if err != nil || len(r) != wire.LaunchAuthSecretSize || wire.CheckLaunchAuthSecret(r) != nil {
			t.Errorf("a draw from crypto/rand: %d bytes, %v", len(r), err)
		}
	})

	t.Run("WritesNoFile", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("TMPDIR", dir)
		t.Setenv("HOME", dir)
		tab := newLaunchSecrets(bytes.NewReader(secretMarker))
		if _, err := tab.draw(secretHolderA); err != nil {
			t.Fatal(err)
		}
		tab.secret(secretHolderA)
		tab.forget(secretHolderA)
		if ents, err := os.ReadDir(dir); err != nil || len(ents) != 0 {
			t.Errorf("the folder holds %d entries (%v)", len(ents), err)
		}
		f, err := parser.ParseFile(token.NewFileSet(), "managed_secret_linux.go", nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		forbidden := map[string]bool{
			"os": true, "io/ioutil": true, "path/filepath": true, "syscall": true, "golang.org/x/sys/unix": true,
			"log": true, "log/slog": true, "encoding/hex": true, "encoding/base64": true, "encoding/json": true,
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if forbidden[p] {
				t.Errorf("the table's file imports %s", p)
			}
		}
	})

	t.Run("ZeroedWhenTheLaunchCloses", func(t *testing.T) {
		tab := newLaunchSecrets(bytes.NewReader(append(append([]byte(nil), secretMarker...), bytes.Repeat([]byte{0x3c}, 32)...)))
		if _, err := tab.draw(secretHolderA); err != nil {
			t.Fatal(err)
		}
		held := tab.entries[secretHolderA]
		tab.forget(secretHolderA)
		if held == nil || held.b != [wire.LaunchAuthSecretSize]byte{} {
			t.Error("the array the table held is not zero after forget")
		}
		if _, ok := tab.secret(secretHolderA); ok {
			t.Error("a forgotten secret is still answered")
		}
		tab.forget(secretHolderA)
		tab.forget(secretHolderB)
		s, err := tab.draw(secretHolderA)
		if err != nil || bytes.Equal(s, secretMarker) {
			t.Errorf("a draw after forget: %v, or the old secret", err)
		}
	})

	t.Run("NeverFormatted", func(t *testing.T) {
		tab := newLaunchSecrets(bytes.NewReader(secretMarker))
		if _, err := tab.draw(secretHolderA); err != nil {
			t.Fatal(err)
		}
		held := tab.entries[secretHolderA]
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%x", "%X", "%q", "%d"} {
			for what, v := range map[string]any{"the table": tab, "an entry": held, "an entry's value": *held, "the entries": tab.entries} {
				out := fmt.Sprintf(verb, v)
				for _, f := range markerForms() {
					if strings.Contains(out, f) {
						t.Errorf("%s of %s holds the secret: %q", verb, what, out)
					}
				}
				if strings.Contains(out, "90 90 90") || strings.Contains(out, "\\x5a") {
					t.Errorf("%s of %s holds the secret's bytes: %q", verb, what, out)
				}
			}
		}
	})
}
