package sendtable

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/inject/versions"
)

var (
	digestA = strings.Repeat("a1", 32)
	digestB = strings.Repeat("b2", 32)
	envA    = strings.Repeat("c3", 32)
	envB    = strings.Repeat("d4", 32)

	// tested is a version the tested table lists, so that a row of it can
	// count.
	tested = versions.Tested()[0]

	qualifiedKey = SendKey{Runtime: tested.Runtime, Version: tested.Version, PermissionMode: "quiet", SettingsSHA256: digestA, AgentEnvSHA256: envA}
	candidateKey = SendKey{Runtime: tested.Runtime, Version: tested.Version, PermissionMode: "quiet", SettingsSHA256: digestB, AgentEnvSHA256: envB}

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
	want := []SendRow{{
		SendKey: SendKey{
			Runtime:        "claude",
			Version:        "2.1.351",
			PermissionMode: "acceptEdits",
			SettingsSHA256: "8594871745a84d00107e2597021f47573d99b19ccf99077ff46fa7692bc5b6a2",
			AgentEnvSHA256: "4cd921f93fed5e118a47e8cc244b79f25025d3bfbc55f85d5bcb0693113a30d8",
		},
		State: SendCandidate,
	}}
	if !reflect.DeepEqual(sendTable, want) {
		t.Fatalf("the send table is %+v, want %+v", sendTable, want)
	}
	for _, p := range sendTableProblems(sendTable) {
		t.Error(p)
	}
}

// repoFile reads a file of the repository.
func repoFile(t *testing.T, path ...string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(append([]string{"..", "..", ".."}, path...)...))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// kitEnv is the environment entries of the dev agent kit's golden of its Claude
// lead that a key covers: the agent's own, and those of the terminal. TZ is not
// one of them.
func kitEnv(t *testing.T) []string {
	t.Helper()
	var lead struct {
		Agent struct {
			Env []string `json:"env"`
		} `json:"agent"`
		Inputs struct {
			Terminal struct {
				Term      string `json:"term"`
				ColorTerm string `json:"colorterm"`
				Lang      string `json:"lang"`
			} `json:"terminal"`
		} `json:"inputs"`
	}
	if err := json.Unmarshal(repoFile(t, "qualification", "devlaunch", "agent-kit-self-test", "golden-claude", "lead.json"), &lead); err != nil {
		t.Fatal(err)
	}
	term := lead.Inputs.Terminal
	if len(lead.Agent.Env) == 0 || term.Term == "" {
		t.Fatalf("the golden has %d entries and the terminal %+v", len(lead.Agent.Env), term)
	}
	return append(lead.Agent.Env, "TERM="+term.Term, "COLORTERM="+term.ColorTerm, "LANG="+term.Lang)
}

// TestSendTableCandidateRow holds the row to what it stands for: the pack's
// settings file, which denies what would ask and the three tools that open a
// dialog, and the environment of the agent kit's golden, with the visible cursor.
// The row takes its own key and no key that differs in one part.
func TestSendTableCandidateRow(t *testing.T) {
	if len(sendTable) != 1 {
		t.Fatalf("%d rows, want one", len(sendTable))
	}
	row := sendTable[0]

	raw := repoFile(t, "packs", row.Runtime, "sandbox", "dev", row.Version, "managed-settings.json")
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != row.SettingsSHA256 {
		t.Errorf("the pack's settings file has the hash %x, the row %s", sum, row.SettingsSHA256)
	}
	var settings struct {
		Permissions struct {
			DefaultMode            string   `json:"defaultMode"`
			Deny                   []string `json:"deny"`
			DenyInsteadOfPrompting bool     `json:"denyInsteadOfPrompting"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		t.Fatal(err)
	}
	p := settings.Permissions
	if !p.DenyInsteadOfPrompting || p.DefaultMode != row.PermissionMode || p.DefaultMode != "acceptEdits" {
		t.Errorf("denyInsteadOfPrompting %v, defaultMode %q", p.DenyInsteadOfPrompting, p.DefaultMode)
	}
	for _, tool := range []string{"AskUserQuestion", "EnterPlanMode", "ExitPlanMode"} {
		if !slices.Contains(p.Deny, tool) {
			t.Errorf("the settings file does not deny %s", tool)
		}
	}

	env := kitEnv(t)
	if got := EnvSHA256(env); got != row.AgentEnvSHA256 {
		t.Errorf("the golden's environment has the hash %s, the row %s", got, row.AgentEnvSHA256)
	}
	cursor := slices.Index(env, "CLAUDE_CODE_ACCESSIBILITY=1")
	if cursor < 0 || !slices.Contains(env, "CLAUDE_CODE_NO_FLICKER=1") {
		t.Fatalf("the golden's environment %q lacks a setting the screens were recorded with", env)
	}

	if err := sendable(sendTable, row.SendKey, true); err != nil {
		t.Errorf("the row's own key is refused: %v", err)
	}
	for _, c := range []struct {
		name, want string
		change     func(*SendKey)
	}{
		{"runtime", "for this lead's runtime", func(k *SendKey) { k.Runtime = "other" }},
		{"version", "for this version", func(k *SendKey) { k.Version = "2.1.325" }},
		{"mode", "for this lead's permission mode", func(k *SendKey) { k.PermissionMode = "default" }},
		{"settings", "with the managed settings file", func(k *SendKey) { k.SettingsSHA256 = digestA }},
		{"environment", "with the environment", func(k *SendKey) { k.AgentEnvSHA256 = envA }},
		{"no visible cursor", "with the environment", func(k *SendKey) {
			k.AgentEnvSHA256 = EnvSHA256(slices.Delete(slices.Clone(env), cursor, cursor+1))
		}},
	} {
		key := row.SendKey
		c.change(&key)
		t.Run("another "+c.name, func(t *testing.T) {
			wantNotSendable(t, sendable(sendTable, key, true), c.want)
			wantNotSendable(t, Sendable(key), c.want)
		})
	}
}

// TestSendTableRefusesWorkSettings: no row names the pack's second settings file,
// for a lead that may run every shell command. The candidate row's key with that
// file is refused, also where a candidate row counts. A row for it needs an
// attended check of its own.
func TestSendTableRefusesWorkSettings(t *testing.T) {
	key := sendTable[0].SendKey
	sum := sha256.Sum256(repoFile(t, "packs", key.Runtime, "sandbox", "dev", key.Version, "work", "managed-settings.json"))
	work := hex.EncodeToString(sum[:])
	for _, r := range sendTable {
		if r.SettingsSHA256 == work {
			t.Errorf("a row names the work settings: %+v", r)
		}
	}
	key.SettingsSHA256 = work
	wantNotSendable(t, sendable(sendTable, key, true), "with the managed settings file")
	wantNotSendable(t, Sendable(key), "with the managed settings file")
}

// TestSendTableEnvDigest: the hash of an environment does not change with the
// order of its entries, and changes with every value, with an entry that is
// missing and with one more.
func TestSendTableEnvDigest(t *testing.T) {
	pairs := []string{"B_NAME=2", "A_NAME=1", "C_NAME="}
	given := slices.Clone(pairs)
	sum := sha256.Sum256([]byte("A_NAME=1\nB_NAME=2\nC_NAME=\n"))
	want := hex.EncodeToString(sum[:])
	if got := EnvSHA256(pairs); got != want || !lowerSHA256.MatchString(got) {
		t.Errorf("the hash is %s, want %s", got, want)
	}
	if !slices.Equal(pairs, given) {
		t.Errorf("the entries were changed to %q", pairs)
	}
	for _, same := range [][]string{{"A_NAME=1", "B_NAME=2", "C_NAME="}, {"C_NAME=", "B_NAME=2", "A_NAME=1"}} {
		if got := EnvSHA256(same); got != want {
			t.Errorf("the order %q changes the hash", same)
		}
	}
	for name, other := range map[string][]string{
		"a changed value":  {"B_NAME=3", "A_NAME=1", "C_NAME="},
		"a changed name":   {"B_NAMES=2", "A_NAME=1", "C_NAME="},
		"a missing entry":  {"B_NAME=2", "A_NAME=1"},
		"an added entry":   {"B_NAME=2", "A_NAME=1", "C_NAME=", "D_NAME=4"},
		"an entry twice":   {"B_NAME=2", "A_NAME=1", "C_NAME=", "A_NAME=1"},
		"an empty entry":   {"B_NAME=2", "A_NAME=1", "C_NAME=", ""},
		"values exchanged": {"B_NAME=1", "A_NAME=2", "C_NAME="},
	} {
		if EnvSHA256(other) == want {
			t.Errorf("%s does not change the hash", name)
		}
	}
	// The hash of the empty list is that of one line feed.
	const empty = "01ba4719c80b6fe911b091a7c05124b64eeece964e09c058ef8f9805daca546b"
	if got := EnvSHA256(nil); got != empty || EnvSHA256([]string{}) != empty {
		t.Errorf("the hash of no entry is %s, want %s", got, empty)
	}
}

// TestSendTableNeedsEveryKey changes one part of a listed key at a time.
func TestSendTableNeedsEveryKey(t *testing.T) {
	if err := sendable(sampleRows, qualifiedKey, false); err != nil {
		t.Fatalf("the listed key is refused: %v", err)
	}
	const (
		unknown     = "is not known"
		runtime     = "this lead's runtime"
		version     = "this version"
		mode        = "for this lead's permission mode"
		settings    = "with the managed settings file this lead was started with"
		environment = "with the environment this lead was started with"
	)
	rt, v := tested.Runtime, tested.Version
	for _, c := range []struct {
		name string
		key  SendKey
		want string
	}{
		{"zero key", SendKey{}, unknown},
		{"no runtime", SendKey{"", v, "quiet", digestA, envA}, unknown},
		{"no version", SendKey{rt, "", "quiet", digestA, envA}, unknown},
		{"no mode", SendKey{rt, v, "", digestA, envA}, unknown},
		{"no settings", SendKey{rt, v, "quiet", "", envA}, unknown},
		{"no environment", SendKey{rt, v, "quiet", digestA, ""}, unknown},
		{"other runtime", SendKey{rt + "x", v, "quiet", digestA, envA}, runtime},
		{"runtime in capitals", SendKey{strings.ToUpper(rt), v, "quiet", digestA, envA}, runtime},
		{"next version", SendKey{rt, v + "1", "quiet", digestA, envA}, version},
		{"shorter version", SendKey{rt, v[:len(v)-1], "quiet", digestA, envA}, version},
		{"padded version", SendKey{rt, v + " ", "quiet", digestA, envA}, version},
		{"other mode", SendKey{rt, v, "loud", digestA, envA}, mode},
		{"mode in capitals", SendKey{rt, v, "Quiet", digestA, envA}, mode},
		{"settings of no row", SendKey{rt, v, "quiet", strings.Repeat("e5", 32), envA}, settings},
		{"digest in capitals", SendKey{rt, v, "quiet", strings.ToUpper(digestA), envA}, settings},
		{"digest cut short", SendKey{rt, v, "quiet", digestA[:63], envA}, settings},
		{"environment of no row", SendKey{rt, v, "quiet", digestA, strings.Repeat("e5", 32)}, environment},
		{"environment of the other row", SendKey{rt, v, "quiet", digestA, envB}, environment},
		{"environment in capitals", SendKey{rt, v, "quiet", digestA, strings.ToUpper(envA)}, environment},
		{"environment cut short", SendKey{rt, v, "quiet", digestA, envA[:63]}, environment},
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
	key := SendKey{tested.Runtime, tested.Version + "1", "quiet", digestA, envA}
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
		if !lowerSHA256.MatchString(r.AgentEnvSHA256) {
			bad("bad environment digest")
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

// TestSendTableCheck runs the check of the rows over samples, since the table's
// own row is a good one. Each broken sample is checked beside the good row and
// must give exactly its one problem.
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
		{"bad environment digest", func(r *SendRow) { r.AgentEnvSHA256 = "" }},
		{"bad environment digest", func(r *SendRow) { r.AgentEnvSHA256 = strings.ToUpper(envA) }},
		{"bad environment digest", func(r *SendRow) { r.AgentEnvSHA256 = envA[:63] }},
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
