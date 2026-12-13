package seatauth_test

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"math/rand"
	"os"
	"sort"
	"strings"
	"testing"

	"ataniq/internal/approval/gatehost"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/presence"
	"ataniq/internal/approval/seatauth"
	"ataniq/internal/seatgate"
)

// The pinned peer of the tests' handlers: a key fingerprint of 64 lower-case
// hexadecimal digits.
var (
	peer   = seatgate.Peer{Fingerprint: strings.Repeat("ab12", 16)}
	pinned = func(fp string) bool { return fp == peer.Fingerprint }
	// testGate is the gate's own values, of the form the seat gate's tests use.
	testGate = ownerwire.Gate{
		Instance: strings.Repeat("0123456789abcdef", 4),
		Origin:   "https://seat.example",
		RPID:     "seat.example",
	}
)

// errPorts is both ports of a control handler, every call of which answers
// err.
type errPorts struct{ err error }

func (p errPorts) PairPresent(context.Context, ownerwire.Source, ownerwire.SeatPairParams) (ownerwire.SeatPairResult, error) {
	return ownerwire.SeatPairResult{}, p.err
}

func (p errPorts) SeatLoginChallenge(context.Context, ownerwire.Source, ownerwire.Gate) (ownerwire.SeatLoginChallengeResult, error) {
	return ownerwire.SeatLoginChallengeResult{}, p.err
}

func (p errPorts) SeatLogin(context.Context, ownerwire.Source, ownerwire.Gate, ownerwire.SeatLoginParams) (ownerwire.SeatLoginResult, error) {
	return ownerwire.SeatLoginResult{}, p.err
}

// gateCodeOf is the word a control handler answers an error of its port with,
// asked as a seat does: seat.login-challenge from a pinned peer. Each call has
// a handler of its own, so no refusal count carries over.
func gateCodeOf(t *testing.T, err error) string {
	t.Helper()
	h, herr := gatehost.NewControl(errPorts{err: err}, errPorts{err: err}, testGate, pinned, nil)
	if herr != nil {
		t.Fatal(herr)
	}
	out, herr := h.Handle(context.Background(), peer, ownerwire.OpSeatLoginChallenge, nil)
	var ce seatgate.CodedError
	if out != nil || !errors.As(herr, &ce) {
		t.Fatalf("%v: %s, %v", err, out, herr)
	}
	return ce.Code()
}

// exportedErrVars are the exported error variables of the package's source
// files, by name, found by parsing them.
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
	if len(names) < 18 {
		t.Fatalf("read %d exported errors: %v", len(names), names)
	}
	return names
}

func errorsCarryGateWords(t *testing.T) {
	// Each sentinel with its word. A word is one of the seat gate's closed
	// set; a handler answers it as it is.
	words := []struct {
		name string
		err  error
		word string
	}{
		{"ErrKeysUnavailable", seatauth.ErrKeysUnavailable, "keys-unavailable"},
		{"ErrKeysFull", seatauth.ErrKeysFull, "keys-full"},
		{"ErrKeyUnknown", seatauth.ErrKeyUnknown, "key-unknown"},
		{"ErrPairingOpen", seatauth.ErrPairingOpen, "pairing-open"},
		{"ErrNoPairing", seatauth.ErrNoPairing, "pairing-none"},
		{"ErrOwnerRecovery", seatauth.ErrOwnerRecovery, "owner-recovery-needed"},
		{"ErrEnrolled", seatauth.ErrEnrolled, "seat-confirm-needed"},
		{"ErrPairingExpired", seatauth.ErrPairingExpired, "pairing-expired"},
		{"ErrPairingChanged", seatauth.ErrPairingChanged, "pairing-changed"},
		{"ErrPairRefused", seatauth.ErrPairRefused, "pairing-refused"},
		{"ErrCredentialInvalid", seatauth.ErrCredentialInvalid, "credential-invalid"},
		{"ErrSeatParams", seatauth.ErrSeatParams, "bad-params"},
		{"ErrChallengeStale", seatauth.ErrChallengeStale, ownerwire.CodeChallengeStale},
		{"ErrChallengesFull", seatauth.ErrChallengesFull, ownerwire.CodeChallengesFull},
		{"ErrAssertionInvalid", seatauth.ErrAssertionInvalid, ownerwire.CodeAssertionInvalid},
		{"ErrKeyRevoked", seatauth.ErrKeyRevoked, ownerwire.CodeKeyRevoked},
		{"ErrKeyProbation", seatauth.ErrKeyProbation, ownerwire.CodeKeyProbation},
		{"ErrClockBack", seatauth.ErrClockBack, ownerwire.CodeClockBack},
		{"ErrKindRefused", seatauth.ErrKindRefused, ownerwire.CodeKindRefused},
	}
	wordless := []struct {
		name string
		err  error
	}{
		{"ErrNotSeat", seatauth.ErrNotSeat},
		{"ErrPrincipal", seatauth.ErrPrincipal},
		{"ErrGate", seatauth.ErrGate},
		{"ErrNotEnrolled", seatauth.ErrNotEnrolled},
	}
	for _, c := range words {
		var g interface{ GateCode() string }
		if !errors.As(c.err, &g) || g.GateCode() != c.word {
			t.Errorf("%s: word %v, want %q", c.name, g, c.word)
		}
		if !strings.HasPrefix(c.err.Error(), "seatauth: ") {
			t.Errorf("%s: the text %q does not begin with the package's name", c.name, c.err)
		}
		// Bare, and wrapped as the leaf wraps a refusal: the sentinel, a colon
		// and a cause, which errors.Is still finds.
		cause := errors.New("the cause")
		wrapped := fmt.Errorf("%w: %w", c.err, cause)
		if !errors.Is(wrapped, c.err) || !errors.Is(wrapped, cause) {
			t.Errorf("%s: a wrapped one lost the sentinel or its cause", c.name)
		}
		if got := gateCodeOf(t, c.err); got != c.word {
			t.Errorf("%s, bare: the gate answers %q, want %q", c.name, got, c.word)
		}
		if got := gateCodeOf(t, wrapped); got != c.word {
			t.Errorf("%s, wrapped: the gate answers %q, want %q", c.name, got, c.word)
		}
	}
	for _, c := range wordless {
		var g interface{ GateCode() string }
		if errors.As(c.err, &g) {
			t.Errorf("%s carries a word", c.name)
		}
		if got := gateCodeOf(t, c.err); got != gatehost.CodeFailed {
			t.Errorf("%s: the gate answers %q, want %q", c.name, got, gatehost.CodeFailed)
		}
	}
	// Every exported error is in one of the two tables: a new one cannot go
	// unworded by accident.
	classed := map[string]bool{}
	for _, c := range words {
		classed[c.name] = true
	}
	for _, c := range wordless {
		classed[c.name] = true
	}
	found := exportedErrVars(t)
	for _, n := range found {
		if !classed[n] {
			t.Errorf("%s is a new exported error: put it in the table with its word, or with the wordless", n)
		}
	}
	if len(found) != len(classed) {
		t.Errorf("the package declares %d exported errors, the test classes %d: %v", len(found), len(classed), found)
	}
	// The words are the handler's closed set, found through its own list: a
	// word it does not know is answered failed.
	for _, c := range words {
		if gateCodeOf(t, c.err) == gatehost.CodeFailed {
			t.Errorf("%s: the word %q is not one of the gate's", c.name, c.word)
		}
	}
}

// ValidSession is presence.ValidSession, on a fixed corpus and on random strings.
func seatSourceOnly(t *testing.T) {
	seat := ownerwire.Source{Surface: ownerwire.SurfaceSeat, Session: "ab12ab12ab12ab12"}
	check := func(name string, src ownerwire.Source, want error) {
		t.Helper()
		if got := seatauth.SeatOnly(src); got != want {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
	check("a seat", seat, nil)
	withPrincipal := seat
	withPrincipal.Principal = "lead-a1"
	check("a seat of a principal", withPrincipal, nil)

	other := seat
	other.Surface = "console"
	check("another surface", other, seatauth.ErrNotSeat)
	other.Surface = ""
	check("no surface", other, seatauth.ErrNotSeat)
	decider := seat
	decider.Decider = true
	check("the decider", decider, seatauth.ErrNotSeat)
	badSession := seat
	badSession.Session = "AB12AB12AB12AB12"
	check("a session in upper case", badSession, seatauth.ErrNotSeat)
	for _, p := range []string{"UPPER", "has space", "a/b", strings.Repeat("a", 65), "é"} {
		bad := seat
		bad.Principal = p
		check("the principal "+fmt.Sprintf("%q", p), bad, seatauth.ErrPrincipal)
	}
	// The surface and the decider are judged before the principal.
	both := other
	both.Principal = "UPPER"
	check("another surface and a bad principal", both, seatauth.ErrNotSeat)

	check1 := func(s string) {
		t.Helper()
		if got, want := seatauth.ValidSession(s), presence.ValidSession(s); got != want {
			t.Errorf("ValidSession(%q) = %v, presence's is %v", s, got, want)
		}
	}
	for _, s := range []string{
		"", "0123456789abcde", "0123456789abcdef", "0123456789abcdef0",
		"0123456789ABCDEF", "0123456789abcdeg", "0123456789abcde\x00", "0123456789abcde ", " 123456789abcdef",
		strings.Repeat("a", 15), strings.Repeat("a", 16), strings.Repeat("a", 17), strings.Repeat("9", 16),
		"0123456789abcdé", "0123456789abcd\n\n",
	} {
		check1(s)
	}
	rng := rand.New(rand.NewSource(20261130))
	const alphabet = "0123456789abcdefABCDEFgz \x00-_é"
	valid := 0
	for i := 0; i < 4000; i++ {
		n := 16
		if i%3 == 0 {
			n = 14 + rng.Intn(5)
		}
		runes := []rune(alphabet)
		var b strings.Builder
		for j := 0; j < n; j++ {
			if i%2 == 0 {
				b.WriteByte("0123456789abcdef"[rng.Intn(16)])
			} else {
				b.WriteRune(runes[rng.Intn(len(runes))])
			}
		}
		s := b.String()
		check1(s)
		if presence.ValidSession(s) {
			valid++
		}
	}
	if valid < 1000 {
		t.Fatalf("only %d of the random strings were valid sessions: the corpus does not reach the rule", valid)
	}
}

// hexOf and b64 are the two forms in which a seat's bytes might be written into
// a text.
func hexOf(b []byte) string { return hex.EncodeToString(b) }
func b64(b []byte) string   { return base64.RawURLEncoding.EncodeToString(b) }
