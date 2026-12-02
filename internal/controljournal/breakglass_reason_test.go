//go:build linux

package controljournal

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// The tests of root's reason on a break-glass record (root_reason).

func init() {
	n4("BreakGlassReasonText", func(t *testing.T) {
		t.Run("round trip", func(t *testing.T) {
			r := sample(KindBreakGlass, 3)
			r.RootReason = "the console is stuck; stopping web before the deploy"
			line := mustEncode(t, r)
			if !strings.Contains(line, `,"root_reason":"the console is stuck; stopping web before the deploy"}`) {
				t.Fatalf("root_reason is not the last member: %s", line)
			}
			got, err := Decode([]byte(line))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, r) {
				t.Fatalf("round trip\n got %+v\nwant %+v", got, r)
			}
			if again := mustEncode(t, got); again != line {
				t.Fatal("re-encoding differs")
			}
		})

		t.Run("bounds", func(t *testing.T) {
			ok := []string{"x", "a b", strings.Repeat("r", MaxRootReason), "it's (urgent): 50% done; see #12 @ 10:40 ~ok!", "{x}[y]|z`"}
			for _, v := range ok {
				r := sample(KindBreakGlass, 1)
				r.RootReason = v
				if _, err := Encode(r); err != nil || !ValidRootReason(v) {
					t.Errorf("%q refused: %v", v, err)
				}
			}
			bad := []string{
				strings.Repeat("r", MaxRootReason+1), " a", "a ", " ", "a\nb", "a\tb", "a\rb", "a\x00b", "a\x7fb",
				"caf\xc3\xa9", `a"b`, `a\b`, "a<b", "a>b", "a&b",
			}
			for _, v := range bad {
				r := sample(KindBreakGlass, 1)
				r.RootReason = v
				if _, err := Encode(r); !errors.Is(err, ErrInvalid) || ValidRootReason(v) {
					t.Errorf("%q was not refused: %v", v, err)
				}
			}
			if ValidRootReason("") {
				t.Error("the empty reason is valid")
			}
			// Each forbidden byte alone, inside a reason.
			for c := 0; c < 256; c++ {
				v := "a" + string([]byte{byte(c)}) + "b"
				want := c >= 0x20 && c <= 0x7e && !strings.ContainsRune(`"\<>&`, rune(c))
				if ValidRootReason(v) != want {
					t.Errorf("byte %#02x: valid %v, want %v", c, !want, want)
				}
			}
		})

		t.Run("refused on every other kind", func(t *testing.T) {
			for _, k := range allKinds() {
				if k == KindBreakGlass {
					continue
				}
				r := sample(k, 2)
				r.RootReason = "why"
				if _, err := Encode(r); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "root_reason") {
					t.Errorf("%s with root_reason: %v", k, err)
				}
				line := strings.TrimSuffix(mustEncode(t, sample(k, 2)), "}\n") + `,"root_reason":"why"}` + "\n"
				if _, err := Decode([]byte(line)); !errors.Is(err, ErrCorrupt) {
					t.Errorf("%s line with root_reason decoded: %v", k, err)
				}
			}
		})

		t.Run("an earlier line without it is unchanged", func(t *testing.T) {
			// The line of a break-glass record as the format wrote it before
			// root_reason existed.
			line := `{"n":1,"kind":"break-glass","at":"2026-11-30T01:02:03.456789012Z","issuer":"instance","client_id":"desk:owner","conn_hash":"` +
				hex64a + `","window_epoch":3,"targets":[{"target":"lead-a","launch_id":"L1"},{"target":"lead-b"}],"ops":["stop","send","interrupt"]}` + "\n"
			r, err := Decode([]byte(line))
			if err != nil {
				t.Fatal(err)
			}
			if r.RootReason != "" {
				t.Fatalf("root_reason = %q", r.RootReason)
			}
			if again := mustEncode(t, r); again != line {
				t.Fatalf("re-encoded\n got %s\nwant %s", again, line)
			}
			if mustEncode(t, sample(KindBreakGlass, 1)) != line {
				t.Fatal("the sample break-glass line changed")
			}
		})

		t.Run("replay of a file that holds one", func(t *testing.T) {
			dir := newDir(t)
			o := testOpts()
			j := mustCreate(t, dir, o)
			r := event(KindBreakGlass, 0)
			r.RootReason = "seat away; stopping tools"
			if err := j.Event(r); err != nil {
				t.Fatal(err)
			}
			plain := event(KindBreakGlass, 0)
			if err := j.Event(plain); err != nil {
				t.Fatal(err)
			}
			if err := j.Close(); err != nil {
				t.Fatal(err)
			}
			j2 := mustOpen(t, dir, o)
			if err := j2.Event(event(KindBreakGlass, 0)); err != nil {
				t.Fatalf("after the replay: %v", err)
			}
			var reasons []string
			for _, got := range records(t, dir) {
				if got.Kind == KindBreakGlass {
					reasons = append(reasons, got.RootReason)
				}
			}
			if !reflect.DeepEqual(reasons, []string{"seat away; stopping tools", "", ""}) {
				t.Fatalf("break-glass reasons in the file: %q", reasons)
			}
		})
	})
}
