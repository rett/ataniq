package ownerchannel

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"

	"ataniq/internal/approval/credkind"
	"ataniq/internal/approval/ownerjournal"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/approval/seatauth"
)

// decisionChallenges is how many decision challenges the service's store holds
// now, expired ones included: the one read of the store the tests make.
func (s *Service) decisionChallenges() int { return s.auth.Store().Len(seatauth.KindDecision) }

// verified is [seatauth.Auth.Verified] as the tests of the counter call it.
func (s *Service) verified(k ownerjournal.StoredKey, res credkind.Result, session string) {
	s.auth.Verified(k, res, session)
}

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
		"ErrOwnerRecovery":     {seatauth.ErrOwnerRecovery, ErrOwnerRecovery},
		"ErrEnrolled":          {seatauth.ErrEnrolled, ErrEnrolled},
		"ErrNotEnrolled":       {seatauth.ErrNotEnrolled, ErrNotEnrolled},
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
		"ErrKeyProbation":      {seatauth.ErrKeyProbation, ErrKeyProbation},
		"ErrClockBack":         {seatauth.ErrClockBack, ErrClockBack},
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

	t.Run("CauseKept", func(t *testing.T) {
		store := errors.New("the store is down")
		for _, c := range []struct {
			name  string
			leaf  error
			svc   error
			cause error
			word  string
		}{
			{"assertion, credkind cause", seatauth.ErrAssertionInvalid, ErrAssertionInvalid, credkind.ErrOrigin, "assertion-invalid"},
			{"assertion, other credential", seatauth.ErrAssertionInvalid, ErrAssertionInvalid, errOtherCredential, "assertion-invalid"},
			{"keys, store cause", seatauth.ErrKeysUnavailable, ErrKeysUnavailable, store, "keys-unavailable"},
		} {
			wrapped := fmt.Errorf("%w: %w", c.leaf, c.cause)
			got := mapAuth(wrapped)
			if !errors.Is(got, c.svc) || !errors.Is(got, c.cause) {
				t.Errorf("%s: %v lost the service's sentinel or the cause", c.name, got)
			}
			if errors.Is(got, c.leaf) {
				t.Errorf("%s: %v is still the leaf's sentinel", c.name, got)
			}
			if want := c.svc.Error() + ": " + c.cause.Error(); got.Error() != want {
				t.Errorf("%s: the text is %q, want %q", c.name, got, want)
			}
			// The gate answers it with the word it answered before, and the
			// leaf's own error carries the same word.
			if g := gateCodeOf(t, got); g != c.word {
				t.Errorf("%s: the gate answers %q, want %q", c.name, g, c.word)
			}
			if g := gateCodeOf(t, wrapped); g != c.word {
				t.Errorf("%s: the gate answers the leaf's error %q, want %q", c.name, g, c.word)
			}
		}
		// An error that is not the leaf's, a refusal among them, passes as it is.
		other := fmt.Errorf("%w: %w", errors.New("another error"), seatauth.ErrKeyUnknown)
		if mapAuth(other) != other {
			t.Error("an error that does not begin with a sentinel of the leaf was changed")
		}
		refusal := &record.Error{Code: record.CodeRecordInvalid, Detail: "x"}
		if mapAuth(refusal) != error(refusal) {
			t.Error("a refusal was changed")
		}
	})

	t.Run("CauseKeptThroughTheService", func(t *testing.T) {
		w := newSeatWorld(t)
		w.phone.Origin = "https://evil.example"
		err := w.login(w.phone)
		if !errors.Is(err, ErrAssertionInvalid) || !errors.Is(err, credkind.ErrOrigin) || !strings.HasPrefix(err.Error(), ErrAssertionInvalid.Error()+": ") {
			t.Fatalf("a login for another origin: %v", err)
		}
		w.keys.failRead = errStoreDown
		_, err = w.svc.SeatLoginChallenge(context.Background(), gateSrc, testGate)
		if !errors.Is(err, ErrKeysUnavailable) || !errors.Is(err, errStoreDown) || !strings.HasPrefix(err.Error(), ErrKeysUnavailable.Error()+": ") {
			t.Fatalf("a login challenge on a list that cannot be read: %v", err)
		}
	})

	t.Run("RecordRefusalsPass", func(t *testing.T) {
		// The refusals of the pairing call, which are the record's, are not
		// the leaf's to map: they reach the caller as they are made.
		e, _ := pairEnv(t)
		code := e.mustStart()
		for name, c := range map[string]struct {
			src  Source
			p    ownerwire.SeatPairParams
			code record.Code
			text string
		}{
			"a session not well formed": {Source{Surface: SurfaceSeat, Session: "XYZ"}, newPhone(t, 1).params(code), record.CodeRecordInvalid, "the session is not well formed"},
			"params not valid":          {Source{Surface: SurfaceSeat, Session: "ab12ab12ab12ab12"}, ownerwire.SeatPairParams{Code: code}, record.CodeRecordInvalid, "the parameters are not valid for this operation"},
		} {
			_, err := e.svc.PairPresent(context.Background(), c.src, c.p)
			var re *record.Error
			if !errors.As(err, &re) || re.Code != c.code || re.Detail != c.text {
				t.Errorf("%s: %v, want a refusal %s with the detail %q", name, err, c.code, c.text)
			}
			if _, ok := err.(*record.Error); !ok {
				t.Errorf("%s: the refusal was wrapped: %T", name, err)
			}
		}
	})

	t.Run("OneAuthPerService", func(t *testing.T) {
		// The login and the decision of one service share one counter memory:
		// a login that reports 5, then a decision by the same key that reports
		// 5, is told as a clone. So the service holds one Auth, not one for each
		// operation.
		w := newSeatWorld(t)
		w.phone.SignCount, w.phone.CounterStep = 5, 0
		if err := w.login(w.phone); err != nil {
			t.Fatal(err)
		}
		if got := w.noticed(); len(got) != 0 {
			t.Fatalf("the first use was told: %q", got)
		}
		p := w.card("feature-a")
		if _, err := w.decide(gateSrc, w.signed(denyFrame(p, ""))); err != nil {
			t.Fatal(err)
		}
		notes := w.noticed()
		if len(notes) != 1 || !strings.Contains(notes[0], "may have been copied") || !strings.Contains(notes[0], w.key.ID) {
			t.Fatalf("a decision that reports the counter the login did: %q", notes)
		}
	})
}
