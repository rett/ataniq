package assignment

import (
	"slices"
	"testing"
)

func TestLedgerKeys(t *testing.T) {
	// Three rows, seeded in an order that is not the sorted one. Every key
	// names the ledger's home, so the order is decided by project and role.
	seedRows := func(t *testing.T, keys ...Key) trace {
		t.Helper()
		s := fresh(t)
		for _, k := range keys {
			s.accept(t, next(s.ledger, k, Seed, "seed", ""))
		}
		return s
	}
	beta := Key{"home", "beta", "lead"}
	alphaWorker := Key{"home", "alpha", "worker"}
	alphaLead := Key{"home", "alpha", "lead"}

	t.Run("EveryRowSorted", func(t *testing.T) {
		s := seedRows(t, beta, alphaWorker, alphaLead)
		got := s.ledger.Keys()
		want := []Key{alphaLead, alphaWorker, beta}
		if !slices.Equal(got, want) {
			t.Fatalf("keys %v, want %v", got, want)
		}
	})

	t.Run("EmptyLedger", func(t *testing.T) {
		s := fresh(t)
		if got := s.ledger.Keys(); len(got) != 0 {
			t.Fatalf("keys of an empty ledger: %v", got)
		}
	})

	t.Run("ReturnsCopy", func(t *testing.T) {
		s := seedRows(t, beta, alphaLead)
		first := s.ledger.Keys()
		first[0] = Key{"home", "changed", "changed"}
		first = append(first, Key{"home", "added", "added"})
		if len(first) != 3 {
			t.Fatalf("append to the result: %v", first)
		}
		second := s.ledger.Keys()
		if want := []Key{alphaLead, beta}; !slices.Equal(second, want) {
			t.Fatalf("a changed result reached the ledger: %v, want %v", second, want)
		}
		for _, k := range []Key{alphaLead, beta} {
			if _, ok := s.ledger.Row(k); !ok {
				t.Fatalf("row %v is gone", k)
			}
		}
		if _, ok := s.ledger.Row(Key{"home", "changed", "changed"}); ok {
			t.Fatal("a changed result added a row")
		}
	})
}
