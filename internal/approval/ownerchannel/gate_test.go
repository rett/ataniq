package ownerchannel

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"

	"ataniq/internal/approval/gatehost"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/seatgate"
)

// errPort is the gate handler's Port whose every call answers err: what a
// handler reads of an error of the service, with no service behind it.
type errPort struct{ err error }

func (p errPort) PairPresent(context.Context, Source, ownerwire.SeatPairParams) (ownerwire.SeatPairResult, error) {
	return ownerwire.SeatPairResult{}, p.err
}
func (p errPort) List(context.Context) (ownerwire.Listing, error) {
	return ownerwire.Listing{}, p.err
}
func (p errPort) Show(context.Context, string) (ownerwire.ShowResult, error) {
	return ownerwire.ShowResult{}, p.err
}
func (p errPort) Paths(context.Context, ownerwire.PageParams) (ownerwire.PathsPage, error) {
	return ownerwire.PathsPage{}, p.err
}
func (p errPort) Patch(context.Context, ownerwire.PageParams) (ownerwire.PatchPage, error) {
	return ownerwire.PatchPage{}, p.err
}

// gatePeer is a peer the handlers of these tests pin: a key fingerprint of
// 64 lower-case hexadecimal digits.
var gatePeer = seatgate.Peer{Fingerprint: strings.Repeat("ab12", 16)}

func gatePinned(fp string) bool { return fp == gatePeer.Fingerprint }

// gateCodeOf is the code the gate handler answers an error of the service
// with, asked as a seat does: owner.list, from a pinned peer.
func gateCodeOf(t *testing.T, err error) string {
	t.Helper()
	h, herr := gatehost.New(errPort{err: err}, gatePinned, nil)
	if herr != nil {
		t.Fatal(herr)
	}
	out, herr := h.Handle(context.Background(), gatePeer, ownerwire.OpList, nil)
	var ce seatgate.CodedError
	if out != nil || !errors.As(herr, &ce) {
		t.Fatalf("%v: %s, %v", err, out, herr)
	}
	return ce.Code()
}

// exportedSentinels are every exported error variable of the package, by
// name. A new one must be put here, and then in gateGolden or in
// gateUnworded below.
func exportedSentinels() map[string]error {
	return map[string]error{
		"ErrAssertionInvalid":  ErrAssertionInvalid,
		"ErrChallengeStale":    ErrChallengeStale,
		"ErrChallengesFull":    ErrChallengesFull,
		"ErrClockBack":         ErrClockBack,
		"ErrClosed":            ErrClosed,
		"ErrCredentialInvalid": ErrCredentialInvalid,
		"ErrDoorUnavailable":   ErrDoorUnavailable,
		"ErrJournalReopened":   ErrJournalReopened,
		"ErrKeyAmbiguous":      ErrKeyAmbiguous,
		"ErrKeyProbation":      ErrKeyProbation,
		"ErrKeyRevoked":        ErrKeyRevoked,
		"ErrKeyUnknown":        ErrKeyUnknown,
		"ErrKeysFull":          ErrKeysFull,
		"ErrOwnerRecovery":     ErrOwnerRecovery,
		"ErrEnrolled":          ErrEnrolled,
		"ErrKeysUnavailable":   ErrKeysUnavailable,
		"ErrKindRefused":       ErrKindRefused,
		"ErrNoPairing":         ErrNoPairing,
		"ErrNoPrincipalOf":     ErrNoPrincipalOf,
		"ErrNotEnrolled":       ErrNotEnrolled,
		"ErrNotSeat":           ErrNotSeat,
		"ErrNothingToMerge":    ErrNothingToMerge,
		"ErrPairRefused":       ErrPairRefused,
		"ErrPairingChanged":    ErrPairingChanged,
		"ErrPairingExpired":    ErrPairingExpired,
		"ErrPairingOpen":       ErrPairingOpen,
		"ErrPinUnclear":        ErrPinUnclear,
		"ErrPrincipal":         ErrPrincipal,
		"ErrSeatParams":        ErrSeatParams,
		"ErrStopped":           ErrStopped,
		"ErrWaitFull":          ErrWaitFull,
		"ErrWaitRecovery":      ErrWaitRecovery,
	}
}

// gateGolden is the table the gate handler had before its codes moved to the
// errors themselves (gatehost's codes.go at the commit that moved them): each
// sentinel of the service that has a code of its own, in the order it was
// looked for, with its word written out.
var gateGolden = []struct{ name, word string }{
	{"ErrClosed", "unavailable"},
	{"ErrStopped", "unavailable"},
	{"ErrOwnerRecovery", "owner-recovery-needed"},
	{"ErrEnrolled", "seat-confirm-needed"},
	{"ErrKeysUnavailable", "keys-unavailable"},
	{"ErrKeysFull", "keys-full"},
	{"ErrKeyUnknown", "key-unknown"},
	{"ErrKeyAmbiguous", "key-ambiguous"},
	{"ErrPairingOpen", "pairing-open"},
	{"ErrNoPairing", "pairing-none"},
	{"ErrPairingExpired", "pairing-expired"},
	{"ErrPairingChanged", "pairing-changed"},
	{"ErrPairRefused", "pairing-refused"},
	{"ErrCredentialInvalid", "credential-invalid"},
	{"ErrDoorUnavailable", "door-unavailable"},
	{"ErrJournalReopened", "journal-reopened"},
	{"ErrSeatParams", "bad-params"},
	{"ErrChallengeStale", "challenge-stale"},
	{"ErrChallengesFull", "challenges-full"},
	{"ErrAssertionInvalid", "assertion-invalid"},
	{"ErrKeyRevoked", "key-revoked"},
	{"ErrKeyProbation", "key-probation"},
	{"ErrClockBack", "clock-back"},
	{"ErrKindRefused", "kind-refused"},
	{"ErrWaitFull", "wait-full"},
	{"ErrWaitRecovery", "unavailable"},
}

// gateUnworded are the exported errors of the package that carry no word, and
// are answered failed.
var gateUnworded = []string{
	"ErrNotEnrolled",
	"ErrNotSeat",
	"ErrPrincipal",
	"ErrNoPrincipalOf",
	"ErrNothingToMerge",
	"ErrPinUnclear",
}

// textGolden is the text of each exported error that has a word, and of
// ErrNotSeat and ErrNotEnrolled beside them.
var textGolden = map[string]string{
	"ErrClosed":            "ownerchannel: the service is closed",
	"ErrStopped":           "ownerchannel: the service stopped",
	"ErrOwnerRecovery":     "ownerchannel: owner-recovery-needed",
	"ErrEnrolled":          "ownerchannel: seat-confirm-needed",
	"ErrNotEnrolled":       "ownerchannel: not-enrolled",
	"ErrKeysUnavailable":   "ownerchannel: the list of deciding keys cannot be used",
	"ErrKeysFull":          "ownerchannel: the list of deciding keys is full",
	"ErrKeyUnknown":        "ownerchannel: no credential has this id",
	"ErrKeyAmbiguous":      "ownerchannel: the id names more than one credential",
	"ErrPairingOpen":       "ownerchannel: a pairing is already open",
	"ErrNoPairing":         "ownerchannel: no credential waits at the desk",
	"ErrPairingExpired":    "ownerchannel: the pending credential expired",
	"ErrPairingChanged":    "ownerchannel: the pending credential is not the one named",
	"ErrPairRefused":       "ownerchannel: the pairing code was refused",
	"ErrCredentialInvalid": "ownerchannel: the credential cannot be used",
	"ErrDoorUnavailable":   "ownerchannel: the door could not be reached",
	"ErrJournalReopened":   "ownerchannel: the journal was reopened after a write that may not have been made; look at the card again",
	"ErrSeatParams":        "ownerchannel: the params are not of their form",
	"ErrChallengeStale":    "ownerchannel: no outstanding challenge has this id, or the frame is not the one it was drawn for",
	"ErrChallengesFull":    "ownerchannel: every decision challenge is taken",
	"ErrAssertionInvalid":  "ownerchannel: the assertion was not accepted",
	"ErrKeyRevoked":        "ownerchannel: the credential was revoked",
	"ErrKeyProbation":      "ownerchannel: credential probation prevents this key change",
	"ErrClockBack":         "ownerchannel: the clock is before the newest record",
	"ErrKindRefused":       "ownerchannel: the credential's kind is not accepted",
	"ErrWaitFull":          "ownerchannel: too many waits are held",
	"ErrWaitRecovery":      "ownerchannel: the journal must be recovered first; the service's tick recovers it",
	"ErrNotSeat":           "ownerchannel: the call is not from a seat",
}

func TestGateAdapter(t *testing.T) {
	sentinels := exportedSentinels()
	t.Run("EveryCodeMapped", func(t *testing.T) {
		if len(gateGolden) != 26 {
			t.Fatalf("the golden list holds %d sentinels, want 26", len(gateGolden))
		}
		for _, g := range gateGolden {
			err, ok := sentinels[g.name]
			if !ok {
				t.Fatalf("%s is not a sentinel of the package", g.name)
			}
			if got := gateCodeOf(t, err); got != g.word {
				t.Errorf("%s: code %q, want %q", g.name, got, g.word)
			}
			// The sentinel is itself, however it is wrapped.
			if !errors.Is(err, err) || !errors.Is(fmt.Errorf("x: %w", err), err) || err != sentinels[g.name] {
				t.Errorf("%s: errors.Is does not find it", g.name)
			}
			if got := gateCodeOf(t, fmt.Errorf("wrapped: %w", err)); got != g.word {
				t.Errorf("%s wrapped: code %q, want %q", g.name, got, g.word)
			}
			for _, other := range gateGolden {
				if other.name != g.name && errors.Is(err, sentinels[other.name]) {
					t.Errorf("%s is %s", g.name, other.name)
				}
			}
		}
		// The forms the service wraps its errors in.
		for _, c := range []struct {
			name string
			err  error
			word string
		}{
			{"stopped at a point", fmt.Errorf("%w at %s: %w", ErrStopped, "the journal", errors.New("injected")), "unavailable"},
			{"stopped, journal not reopened", fmt.Errorf("%w: the journal could not be reopened: %w", ErrStopped, ErrJournalReopened), "unavailable"},
			{"door down", errors.Join(ErrDoorUnavailable, errors.New("dial: refused")), "door-unavailable"},
			{"door refusal", errors.Join(ErrDoorUnavailable, &record.Error{Code: record.CodeApprovalVoid}), "approval-void"},
			{"assertion", fmt.Errorf("%w: %w", ErrAssertionInvalid, errors.New("origin mismatch")), "assertion-invalid"},
			{"assertion, other credential", fmt.Errorf("%w: %w", ErrAssertionInvalid, errOtherCredential), "assertion-invalid"},
			{"keys", fmt.Errorf("%w: %w", ErrKeysUnavailable, errors.New("open /some/path: denied")), "keys-unavailable"},
			{"assertion first", fmt.Errorf("%w: %w", ErrAssertionInvalid, ErrKeyUnknown), "assertion-invalid"},
			{"cancelled", fmt.Errorf("%w: %w", ErrKeysFull, context.Canceled), "unavailable"},
			{"expired", fmt.Errorf("%w: %w", ErrKeysFull, context.DeadlineExceeded), "deadline-exceeded"},
		} {
			if got := gateCodeOf(t, c.err); got != c.word {
				t.Errorf("%s: code %q, want %q", c.name, got, c.word)
			}
		}
		// Every exported error variable of the package is classed.
		classed := map[string]bool{}
		for _, g := range gateGolden {
			classed[g.name] = true
		}
		for _, n := range gateUnworded {
			classed[n] = true
			err, ok := sentinels[n]
			if !ok {
				t.Fatalf("%s is not a sentinel of the package", n)
			}
			if got := gateCodeOf(t, err); got != "failed" {
				t.Errorf("%s: code %q, want failed", n, got)
			}
			var g interface{ GateCode() string }
			if errors.As(err, &g) {
				t.Errorf("%s carries a word", n)
			}
		}
		found := exportedErrVars(t)
		for _, n := range found {
			if !classed[n] {
				t.Errorf("%s is a new exported error: put it in gateGolden with its word, or in gateUnworded", n)
			}
		}
		if len(found) != len(classed) {
			t.Errorf("the package declares %d exported errors, the test classes %d: %v", len(found), len(classed), found)
		}
	})
	t.Run("ServiceIsPort", func(t *testing.T) {
		var s any = (*Service)(nil)
		if _, ok := s.(gatehost.Port); !ok {
			t.Error("*Service is not a gatehost.Port")
		}
		if _, ok := s.(gatehost.SeatPort); !ok {
			t.Error("*Service is not a gatehost.SeatPort")
		}
		if _, ok := s.(gatehost.WaitPort); !ok {
			t.Error("*Service is not a gatehost.WaitPort")
		}
		if _, ok := s.(gatehost.ChatWaitPort); !ok {
			t.Error("*Service is not a gatehost.ChatWaitPort")
		}
		if _, ok := s.(gatehost.PairPort); !ok {
			t.Error("*Service is not a gatehost.PairPort")
		}
		if _, ok := s.(gatehost.LoginPort); !ok {
			t.Error("*Service is not a gatehost.LoginPort")
		}
		e := newEnv(t)
		e.start()
		gate := Gate{Instance: strings.Repeat("9f", 32), Origin: "https://seat.example", RPID: "seat.example"}
		d, err := gatehost.NewDeciding(e.svc, e.svc, gate, gatePinned, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := d.Caps(), []string{"pair", "read", "login", "decide", "watch"}; !slices.Equal(got, want) {
			t.Errorf("a deciding handler over the service lists %v, want %v", got, want)
		}
		// The control handler over the same service serves pairing and login
		// alone, though the service is every port the other handlers take.
		c, err := gatehost.NewControl(e.svc, e.svc, gate, gatePinned, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := c.Caps(), []string{"pair", "login"}; !slices.Equal(got, want) {
			t.Errorf("a control handler over the service lists %v, want %v", got, want)
		}
		out, herr := c.Handle(context.Background(), gatePeer, ownerwire.OpList, nil)
		var ce seatgate.CodedError
		if out != nil || !errors.As(herr, &ce) || ce.Code() != "unknown-op" {
			t.Errorf("a control handler answered owner.list with %s, %v", out, herr)
		}
	})
	t.Run("TextsUnchanged", func(t *testing.T) {
		for _, g := range gateGolden {
			if want, ok := textGolden[g.name]; !ok || sentinels[g.name].Error() != want {
				t.Errorf("%s says %q, want %q", g.name, sentinels[g.name].Error(), want)
			}
		}
		for _, name := range []string{"ErrNotSeat", "ErrNotEnrolled"} {
			if got, want := sentinels[name].Error(), textGolden[name]; got != want {
				t.Errorf("%s says %q, want %q", name, got, want)
			}
		}
	})
}

// exportedErrVars parses the package's own files, tests excluded, and lists
// the exported variables named Err...: the sentinels, found by reading the
// source, so that a new one cannot be missed.
func exportedErrVars(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(".")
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
		f, err := parser.ParseFile(fset, n, nil, 0)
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
	if len(names) < 20 {
		t.Fatalf("read %d exported errors: %v", len(names), names)
	}
	return names
}
