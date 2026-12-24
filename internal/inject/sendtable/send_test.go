package sendtable

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"ataniq/internal/inject/versions"
)

var (
	digestA = strings.Repeat("a1", 32)
	digestB = strings.Repeat("b2", 32)

	// tested is a version the tested table lists, so that a row of it can
	// count.
	tested = versions.Tested()[0]

	qualifiedKey = SendKey{Runtime: tested.Runtime, Version: tested.Version, PermissionMode: "quiet", SettingsSHA256: digestA}
	candidateKey = SendKey{Runtime: tested.Runtime, Version: tested.Version, PermissionMode: "quiet", SettingsSHA256: digestB}

	sampleRows = []SendRow{
		{SendKey: qualifiedKey, State: SendQualified},
		{SendKey: candidateKey, State: SendCandidate},
	}
)

// wantNotSendable checks a refusal: its beginning, that it says word, and that
// it is short printable ASCII, so that it can be shown and sent as it is.
func wantNotSendable(t *testing.T, err error, word string) {
	t.Helper()
	if err == nil {
		t.Errorf("sendable, want it refused with %q", word)
		return
	}
	s := err.Error()
	if !strings.HasPrefix(s, "not sendable: ") || !strings.Contains(s, word) {
		t.Errorf("refusal %q, want %q after \"not sendable: \"", s, word)
	}
	if len(s) > 200 || strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r > '~' }) {
		t.Errorf("refusal %q is long or not printable ASCII", s)
	}
}

// TestSendTableRows pins the table itself. A row changes what may be sent to a
// lead, so it is added here too.
func TestSendTableRows(t *testing.T) {
	var want []SendRow
	if !reflect.DeepEqual(sendTable, want) {
		t.Fatalf("the send table is %+v, want %+v", sendTable, want)
	}
	for _, p := range sendTableProblems(sendTable) {
		t.Error(p)
	}
}

// TestSendTableAllowsNothingYet: with no row, Sendable refuses every key, even
// of the tested versions.
func TestSendTableAllowsNothingYet(t *testing.T) {
	for _, e := range versions.Tested() {
		for _, v := range e.Spellings() {
			wantNotSendable(t, Sendable(SendKey{e.Runtime, v, "quiet", digestA}), "this lead's runtime")
		}
	}
}

// TestSendTableNeedsEveryKey changes one part of a listed key at a time.
func TestSendTableNeedsEveryKey(t *testing.T) {
	if err := sendable(sampleRows, qualifiedKey, false); err != nil {
		t.Fatalf("the listed key is refused: %v", err)
	}
	const (
		unknown  = "is not known"
		runtime  = "this lead's runtime"
		version  = "this version"
		mode     = "for this lead's permission mode"
		settings = "this lead was started with"
	)
	rt, v := tested.Runtime, tested.Version
	for _, c := range []struct {
		name string
		key  SendKey
		want string
	}{
		{"zero key", SendKey{}, unknown},
		{"no runtime", SendKey{"", v, "quiet", digestA}, unknown},
		{"no version", SendKey{rt, "", "quiet", digestA}, unknown},
		{"no mode", SendKey{rt, v, "", digestA}, unknown},
		{"no settings", SendKey{rt, v, "quiet", ""}, unknown},
		{"other runtime", SendKey{rt + "x", v, "quiet", digestA}, runtime},
		{"runtime in capitals", SendKey{strings.ToUpper(rt), v, "quiet", digestA}, runtime},
		{"next version", SendKey{rt, v + "1", "quiet", digestA}, version},
		{"shorter version", SendKey{rt, v[:len(v)-1], "quiet", digestA}, version},
		{"padded version", SendKey{rt, v + " ", "quiet", digestA}, version},
		{"other mode", SendKey{rt, v, "loud", digestA}, mode},
		{"mode in capitals", SendKey{rt, v, "Quiet", digestA}, mode},
		{"settings of no row", SendKey{rt, v, "quiet", strings.Repeat("c3", 32)}, settings},
		{"digest in capitals", SendKey{rt, v, "quiet", strings.ToUpper(digestA)}, settings},
		{"digest cut short", SendKey{rt, v, "quiet", digestA[:63]}, settings},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, candidates := range []bool{false, true} {
				wantNotSendable(t, sendable(sampleRows, c.key, candidates), c.want)
			}
		})
	}
	// An empty value is refused even by a table that lists it.
	wantNotSendable(t, sendable([]SendRow{{State: SendQualified}}, SendKey{}, true), unknown)
}

// TestSendTableStates: a qualified row counts whether candidates count or not,
// a candidate row only when they do, and a row of any other state never.
func TestSendTableStates(t *testing.T) {
	for _, candidates := range []bool{false, true} {
		if err := sendable(sampleRows, qualifiedKey, candidates); err != nil {
			t.Errorf("candidates %v: a qualified row is refused: %v", candidates, err)
		}
		err := sendable(sampleRows, candidateKey, candidates)
		if !candidates {
			wantNotSendable(t, err, "on trial")
		} else if err != nil {
			t.Errorf("a candidate row is refused where candidates count: %v", err)
		}
		for _, s := range []SendState{"", "Qualified", "tested"} {
			wantNotSendable(t, sendable([]SendRow{{qualifiedKey, s}}, qualifiedKey, candidates), "does not say")
		}
	}
}

// TestSendTableRefusesUntestedRow: a row of a version the tested table does not
// list never counts, even when it matches exactly.
func TestSendTableRefusesUntestedRow(t *testing.T) {
	key := SendKey{tested.Runtime, tested.Version + "1", "quiet", digestA}
	if _, ok := versions.Lookup(key.Runtime, key.Version); ok {
		t.Fatalf("%s %s is tested: this test must name a version that is not", key.Runtime, key.Version)
	}
	for _, s := range []SendState{SendQualified, SendCandidate} {
		wantNotSendable(t, sendable([]SendRow{{key, s}}, key, true), "not tested")
	}
}

var lowerSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)

// sendTableProblems returns what is wrong with the rows of a send table: a
// version the fence is not tested with, which never counts, a value that no
// lead can match, an unknown state, and a key listed twice whatever the
// states of its rows.
func sendTableProblems(rows []SendRow) []string {
	var out []string
	seen := map[SendKey]bool{}
	for i, r := range rows {
		bad := func(what string) { out = append(out, fmt.Sprintf("row %d %+v: %s", i, r, what)) }
		if _, ok := versions.Lookup(r.Runtime, r.Version); !ok {
			bad("untested version")
		}
		if r.PermissionMode == "" || strings.TrimSpace(r.PermissionMode) != r.PermissionMode {
			bad("empty or padded permission mode")
		}
		if !lowerSHA256.MatchString(r.SettingsSHA256) {
			bad("bad digest")
		}
		if r.State != SendCandidate && r.State != SendQualified {
			bad("unknown state")
		}
		if seen[r.SendKey] {
			bad("listed twice")
		}
		seen[r.SendKey] = true
	}
	return out
}

// TestSendTableCheck runs the check of the rows over samples, since the table
// has none yet. Each broken sample is checked beside the good row and must
// give exactly its one problem.
func TestSendTableCheck(t *testing.T) {
	good := SendRow{qualifiedKey, SendCandidate}
	if got := sendTableProblems([]SendRow{good}); got != nil {
		t.Fatalf("a good row is refused: %q", got)
	}
	for _, c := range []struct {
		want   string
		change func(*SendRow)
	}{
		{"untested version", func(r *SendRow) { r.Version += "9" }},
		{"empty or padded permission mode", func(r *SendRow) { r.PermissionMode = "" }},
		{"empty or padded permission mode", func(r *SendRow) { r.PermissionMode = " quiet" }},
		{"bad digest", func(r *SendRow) { r.SettingsSHA256 = strings.ToUpper(digestA) }},
		// A key is listed twice whatever the states of its rows, so the
		// sample of an unknown state has a key of its own.
		{"unknown state", func(r *SendRow) { r.State = ""; r.SettingsSHA256 = digestB }},
		{"listed twice", func(r *SendRow) { r.State = SendQualified }},
	} {
		r := good
		c.change(&r)
		got := sendTableProblems([]SendRow{good, r})
		if len(got) != 1 || !strings.HasSuffix(got[0], ": "+c.want) {
			t.Errorf("problems %q, want one of %q", got, c.want)
		}
	}
}

// TestSendTableSeamIsTestOnly holds the seam to the tests: in the package's
// code, sendable is called once, by Sendable, with the table and the build's
// constant, and the table and the constant are named nowhere else but where
// they are declared. Every Go file that is not a test is read, whatever its
// build constraint.
func TestSendTableSeamIsTestOnly(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	// Each name's declarations: sendable's in send.go, the table's in
	// send.go, the constant's once in each of the two build files.
	want := map[string]int{"sendable": 1, "sendTable": 1, "sendCandidates": 2}
	got := map[string]int{}
	calls := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncDecl:
				if n.Name.Name != "Sendable" || n.Recv != nil {
					return true
				}
				ast.Inspect(n.Body, func(m ast.Node) bool {
					if c, ok := m.(*ast.CallExpr); ok && isIdent(c.Fun, "sendable") && len(c.Args) == 3 &&
						isIdent(c.Args[0], "sendTable") && isIdent(c.Args[1], "key") && isIdent(c.Args[2], "sendCandidates") {
						calls++
						got["sendable"]--
						got["sendTable"]--
						got["sendCandidates"]--
					}
					return true
				})
			case *ast.Ident:
				if _, ok := want[n.Name]; ok {
					got[n.Name]++
				}
			}
			return true
		})
	}
	if calls != 1 {
		t.Errorf("Sendable calls sendable(sendTable, key, sendCandidates) %d times, want once", calls)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the package's code names the seam %v times beside Sendable's call, want only the declarations %v", got, want)
	}
}

func isIdent(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}
