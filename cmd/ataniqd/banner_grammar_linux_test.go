package main

import (
	"encoding/hex"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/leadrole"
)

// grammarBanner is a banner that is valid but for what a test changes.
func grammarBanner() clientapi.DevLaunch {
	return clientapi.DevLaunch{
		WaiverSHA256: strings.Repeat("ab", 32),
		Words:        "acorn almond anchor anvil apple arrow aspen atlas",
		NotAfter:     time.Date(2026, 1, 8, 0, 0, 0, 0, time.UTC),
		Epoch:        1,
		Projects:     []string{"alpha"},
	}
}

// TestDevLaunchGrammar holds the two grammars the wire member writes out
// (clientapi imports no other package of the module) to the ones they copy.
// It runs in every build.
func TestDevLaunchGrammar(t *testing.T) {
	t.Run("ProjectsMatchLeadrole", func(t *testing.T) {
		corpus := []string{
			// leadrole's own cases.
			"", "A", "a.b", "a/b", "-a", "a-", strings.Repeat("x", 64), "a b", "ü",
			"a", "z9", "a-b", strings.Repeat("x", 63),
			// Edges.
			"a-b-c", "0", "9a", "a9", "--", "-", "a--b", "a_b", "a\x00", "\x00", "a\nb", "a\tb", " a", "a ",
			"aA", "Aa", "a/", "/a", "..", "aé", strings.Repeat("a", 62), strings.Repeat("a", 65),
			"a" + strings.Repeat("-", 61) + "a", "a" + strings.Repeat("-", 62) + "a",
			"0" + strings.Repeat("0", 62), "-" + strings.Repeat("a", 62), strings.Repeat("a", 62) + "-",
		}
		// A seeded corpus, weighted toward the valid alphabet so that both
		// answers are common.
		rng := rand.New(rand.NewPCG(1, 2))
		alphabet := []string{"a", "b", "z", "0", "9", "-", "-", "a", "b", "c", "d", "1", "2", "A", "Z", "_", "/", ".", " ", "\x00", "é", "\n"}
		for i := 0; i < 6000; i++ {
			n := rng.IntN(70)
			if i%3 == 0 {
				n = rng.IntN(8)
			}
			var b strings.Builder
			for j := 0; j < n; j++ {
				if i%2 == 0 && rng.IntN(20) != 0 {
					b.WriteString(alphabet[rng.IntN(12)])
					continue
				}
				b.WriteString(alphabet[rng.IntN(len(alphabet))])
			}
			corpus = append(corpus, b.String())
		}
		accepted, refused := 0, 0
		for _, p := range corpus {
			v := grammarBanner()
			v.Projects = []string{p}
			got := v.Validate() == nil
			want := leadrole.ValidProject(p)
			if got != want {
				t.Fatalf("project %q: Validate accepts %v, leadrole.ValidProject %v", p, got, want)
			}
			if want {
				accepted++
			} else {
				refused++
			}
		}
		if accepted < 300 || refused < 300 || len(corpus) < 3000 {
			t.Errorf("a thin corpus: %d strings, %d accepted, %d refused", len(corpus), accepted, refused)
		}
	})

	t.Run("WordsFitSeatList", func(t *testing.T) {
		list := seatpairWords(t)
		if len(list) != 256 {
			t.Fatalf("the seat list has %d words", len(list))
		}
		for i, w := range list {
			// The word at the start, the middle and the end of a line.
			for _, pos := range []int{0, 3, 7} {
				words := strings.Fields("acorn almond anchor anvil apple arrow aspen atlas")
				words[pos] = w
				v := grammarBanner()
				v.Words = strings.Join(words, " ")
				if err := v.Validate(); err != nil {
					t.Fatalf("word %d %q at %d: %v", i, w, pos, err)
				}
			}
		}
		rng := rand.New(rand.NewPCG(3, 4))
		for i := 0; i < 400; i++ {
			var raw [32]byte
			for j := range raw {
				raw[j] = byte(rng.IntN(256))
			}
			digest := hex.EncodeToString(raw[:])
			words, err := digestWords(digest)
			if err != nil {
				t.Fatalf("%s: %v", digest, err)
			}
			v := grammarBanner()
			v.WaiverSHA256, v.Words = digest, words
			if err := v.Validate(); err != nil {
				t.Fatalf("%s gives %q: %v", digest, words, err)
			}
		}
	})
}
