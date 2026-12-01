package ownerchannel

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"

	"ataniq/internal/approval/seatauth"
)

// decisionChallenges is how many decision challenges the service's store holds
// now, expired ones included: the one read of the store the tests make.
func (s *Service) decisionChallenges() int { return s.seat.Len(seatauth.KindDecision) }

// leafErrVars are the exported error variables of package seatauth, by name,
// read from its source files (not its tests).
func leafErrVars(t *testing.T) []string {
	t.Helper()
	const dir = "../seatauth"
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	fset := token.NewFileSet()
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, dir+"/"+n, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				continue
			}
			for _, sp := range gd.Specs {
				for _, id := range sp.(*ast.ValueSpec).Names {
					if strings.HasPrefix(id.Name, "Err") && id.IsExported() {
						names = append(names, id.Name)
					}
				}
			}
		}
	}
	sort.Strings(names)
	if len(names) < 18 {
		t.Fatalf("read %d exported errors of the leaf: %v", len(names), names)
	}
	return names
}

func TestSeatAuthAdapter(t *testing.T) {
	// pairs is every error of the leaf, by its name, with the error of this
	// package it stands for.
	pairs := map[string]struct{ leaf, svc error }{
		"ErrKeysUnavailable":   {seatauth.ErrKeysUnavailable, ErrKeysUnavailable},
		"ErrKeysFull":          {seatauth.ErrKeysFull, ErrKeysFull},
		"ErrKeyUnknown":        {seatauth.ErrKeyUnknown, ErrKeyUnknown},
		"ErrPairingOpen":       {seatauth.ErrPairingOpen, ErrPairingOpen},
		"ErrNoPairing":         {seatauth.ErrNoPairing, ErrNoPairing},
		"ErrPairingExpired":    {seatauth.ErrPairingExpired, ErrPairingExpired},
		"ErrPairingChanged":    {seatauth.ErrPairingChanged, ErrPairingChanged},
		"ErrPairRefused":       {seatauth.ErrPairRefused, ErrPairRefused},
		"ErrCredentialInvalid": {seatauth.ErrCredentialInvalid, ErrCredentialInvalid},
		"ErrSeatParams":        {seatauth.ErrSeatParams, ErrSeatParams},
		"ErrChallengeStale":    {seatauth.ErrChallengeStale, ErrChallengeStale},
		"ErrChallengesFull":    {seatauth.ErrChallengesFull, ErrChallengesFull},
		"ErrAssertionInvalid":  {seatauth.ErrAssertionInvalid, ErrAssertionInvalid},
		"ErrKeyRevoked":        {seatauth.ErrKeyRevoked, ErrKeyRevoked},
		"ErrKindRefused":       {seatauth.ErrKindRefused, ErrKindRefused},
		"ErrNotSeat":           {seatauth.ErrNotSeat, ErrNotSeat},
		"ErrPrincipal":         {seatauth.ErrPrincipal, ErrPrincipal},
		"ErrGate":              {seatauth.ErrGate, errGate},
	}
	wordOf := func(err error) (string, bool) {
		g, ok := err.(interface{ GateCode() string })
		if !ok {
			return "", false
		}
		return g.GateCode(), true
	}

	t.Run("EveryErrorMapped", func(t *testing.T) {
		// The list of the leaf's errors is the table's: a new one cannot go
		// unmapped by accident.
		found := leafErrVars(t)
		if len(found) != len(pairs) {
			t.Errorf("the leaf declares %d exported errors, the test maps %d: %v", len(found), len(pairs), found)
		}
		for _, n := range found {
			if _, ok := pairs[n]; !ok {
				t.Errorf("%s is a new exported error of the leaf: map it in auth.go and here", n)
			}
		}
		seen := map[error]bool{}
		for n, p := range pairs {
			if got := mapAuth(p.leaf); got != p.svc {
				t.Errorf("%s became %v, want the service's own", n, got)
			}
			lw, lok := wordOf(p.leaf)
			sw, sok := wordOf(p.svc)
			if lok != sok || lw != sw {
				t.Errorf("%s: the leaf's word is %q (%v) and the service's %q (%v)", n, lw, lok, sw, sok)
			}
			if seen[p.svc] {
				t.Errorf("%s: two errors of the leaf map to one of the service", n)
			}
			seen[p.svc] = true
			if p.leaf.Error() == p.svc.Error() || !strings.HasPrefix(p.leaf.Error(), "seatauth: ") {
				t.Errorf("%s: texts %q and %q", n, p.leaf, p.svc)
			}
		}
		// The table in auth.go has no entry the test lacks, and no other
		// error maps to an error of the service.
		if len(authPairs) != len(pairs) {
			t.Errorf("auth.go maps %d errors, the test %d", len(authPairs), len(pairs))
		}
		if mapAuth(nil) != nil {
			t.Error("nil became an error")
		}
	})
}
