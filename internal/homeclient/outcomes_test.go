package homeclient

import (
	"context"
	"errors"
	"testing"

	"ataniq/internal/assignment/launchrec"
)

func init() {
	// The serve check takes the registry's outcome words from launchrec, with
	// "" for a pending launch, and no copy of its own.
	hc("OutcomeWordsAreLaunchrecs", func(t *testing.T) {
		check := func(word string) error {
			r := newRig(t)
			r.reg.add(goodChain(t)...)
			r.reg.setOutcome(1, word)
			return r.start().ServeCheck(context.Background())
		}
		words := append([]string{""}, launchrec.SupersededOutcomes()...)
		if len(words) < 2 {
			t.Fatal("launchrec has no outcome word")
		}
		for _, w := range words {
			if err := check(w); err != nil {
				t.Errorf("outcome %q: the serve check refused: %v", w, err)
			}
		}
		for _, w := range []string{"pending", "stopped", "Launched", "launched ", "unrecognized"} {
			if err := check(w); !errors.Is(err, ErrServeCheck) {
				t.Errorf("outcome %q: ServeCheck = %v, want a serve-check refusal", w, err)
			}
		}
	})
}
