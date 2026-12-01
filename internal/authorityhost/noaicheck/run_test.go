package noaicheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRunAllClean(t *testing.T) {
	f := cleanFixture(t)
	c := f.checker(testLists())
	var r Report
	within(t, func() { r = c.RunAll(nil) })
	if len(r.Hits) != 0 {
		t.Errorf("hits on a clean tree: %v", r.Hits)
	}
	var out bytes.Buffer
	if err := r.WriteText(&out); err != nil {
		t.Fatal(err)
	}
	if want := "NOTE packages not enforced\nNOTE nft not pinned\nRUN incomplete\nok\n"; out.String() != want {
		t.Errorf("text %q, want %q", out.String(), want)
	}
}

// With RequirePolicy every policy the release leaves unset is a hit, and a
// run with every policy set and nothing planted is complete.
func TestRunAllRequirePolicy(t *testing.T) {
	listing := []byte("table inet filter {\n}\n")
	policy := func(list, detail string) Hit { return Hit{Kind: KindPolicy, Path: list, Detail: detail} }
	cases := []struct {
		name     string
		edit     func(l *Lists)
		want     []Hit
		complete bool
	}{
		{"every policy set", nil, nil, true},
		{"empty units.allow", func(l *Lists) { l.UnitsAllow = nil }, []Hit{
			policy(FileUnitsAllow, DetailEmpty),
			{Kind: KindUnit, Path: "/etc/systemd/system/getty.target.wants/getty@tty1.service"},
			{Kind: KindUnit, Path: "/etc/systemd/system/multi-user.target.wants/sshd.service"},
		}, false},
		{"empty ports.allow", func(l *Lists) { l.PortsAllow = nil }, []Hit{
			policy(FilePortsAllow, DetailEmpty),
			{Kind: KindPort, Path: "tcp:0.0.0.0:22"},
			{Kind: KindPort, Path: "tcp6:[::]:443"},
		}, false},
		{"empty packages.allow", func(l *Lists) { l.PackagesAllow = nil }, nil, true},
		{"no nft.digest", func(l *Lists) { l.NFTDigest = "" }, []Hit{policy(FileNFTDigest, DetailMissing)}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := testLists()
			l.PackagesAllow = []string{"bash"}
			l.NFTDigest = NFTDigest(listing)
			if tc.edit != nil {
				tc.edit(l)
			}
			c := cleanFixture(t).checker(l)
			c.RequirePolicy = true
			var r Report
			within(t, func() { r = c.RunAll(listing) })
			if !(len(r.Hits) == 0 && len(tc.want) == 0) && !reflect.DeepEqual(r.Hits, tc.want) {
				t.Errorf("hits\n got %v\nwant %v", r.Hits, tc.want)
			}
			// An empty packages.allow is the rule: only its note.
			notes := 0
			if tc.name == "empty packages.allow" {
				notes = 1
			}
			if r.Complete != tc.complete || len(r.Notes) != notes {
				t.Errorf("complete %v notes %v, want %v and %d note(s)", r.Complete, r.Notes, tc.complete, notes)
			}
			var out bytes.Buffer
			if err := r.WriteText(&out); err != nil {
				t.Fatal(err)
			}
			want := "RUN complete\nok\n"
			if notes == 1 {
				want = "NOTE " + NotePackagesNotEnforced + "\n" + want
			}
			if tc.complete && out.String() != want {
				t.Errorf("text %q", out.String())
			}
		})
	}
}

// A listening port not in ports.allow fails the main run, not only the
// ports subcommand.
func TestRunAllChecksPorts(t *testing.T) {
	f := cleanFixture(t)
	f.file("proc/net/tcp", tcpHeader+
		"   0: 00000000:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1 1 0 100 0 0 10 0\n")
	r := f.checker(testLists()).RunAll(nil)
	if want := []Hit{{Kind: KindPort, Path: "tcp:0.0.0.0:8080"}}; !reflect.DeepEqual(r.Hits, want) {
		t.Errorf("hits %v, want %v", r.Hits, want)
	}
}

// A tree with one plant per check fails every check, and neither report
// holds a planted file's content.
func TestRunAllPlanted(t *testing.T) {
	const content = "CONTENT-OF-A-PLANTED-FILE"
	f := cleanFixture(t)
	f.file("usr/local/bin/claude", content)
	f.file("usr/bin/node", content)
	f.file("home/user/.claude/credentials.json", content)
	f.file("etc/environment", "OPENAI_API_KEY="+secret+"\n")
	f.file("proc/99/comm", "codex\n")
	f.link("etc/systemd/system/multi-user.target.wants/agent.service", "/etc/systemd/system/agent.service")
	f.file("etc/systemd/system/agent.service", "[Service]\nExecStart=/usr/local/bin/claude "+content+"\n")
	f.file("var/lib/pacman/local/nodejs-22-1/desc", "%NAME%\nnodejs\n")
	f.file("home/user/.local/bin/x\nok", content) // a name that tries to forge a line
	f.file("proc/net/tcp6", tcp6Header+
		"   0: 00000000000000000000000000000000:0BB8 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 3 1 0 100 0 0 10 0\n")
	l := testLists()
	l.AINames = append(l.AINames, "x\nok")
	l.NFTDigest = NFTDigest([]byte("table inet filter {\n}\n"))
	c := f.checker(l)
	r := c.RunAll([]byte("table inet filter {\n\tchain input {\n\t}\n}\n"))

	kinds := map[string]bool{}
	for _, h := range r.Hits {
		kinds[h.Kind] = true
	}
	for _, k := range []string{KindBinary, KindTool, KindCredential, KindEnv, KindProcess, KindUnit, KindPort, KindPackage, KindNFT} {
		if !kinds[k] {
			t.Errorf("no %s hit in %v", k, r.Hits)
		}
	}
	var text, js bytes.Buffer
	if err := r.WriteText(&text); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteJSON(&js); err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{text.String(), js.String()} {
		if strings.Contains(out, content) || strings.Contains(out, secret) {
			t.Errorf("a report holds planted content:\n%s", out)
		}
	}
	lines := strings.Split(strings.TrimSuffix(text.String(), "\n"), "\n")
	if lines[len(lines)-1] != "FAILED "+strconv.Itoa(len(r.Hits))+" hit(s)" {
		t.Errorf("last line %q", lines[len(lines)-1])
	}
	for _, line := range lines {
		if line == "ok" {
			t.Errorf("a planted name forged an ok line:\n%s", text.String())
		}
	}
	if !strings.Contains(text.String(), `HIT binary "/home/user/.local/bin/x\nok"`) {
		t.Errorf("the planted name is not quoted:\n%s", text.String())
	}
	var decoded struct {
		Result string
		Count  int
		Hits   []Hit
	}
	if err := json.Unmarshal(js.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Result != "failed" || decoded.Count != len(r.Hits) || len(decoded.Hits) != len(r.Hits) {
		t.Errorf("json %+v", decoded)
	}
}

func TestWriteJSONClean(t *testing.T) {
	var b bytes.Buffer
	if err := (Report{}).WriteJSON(&b); err != nil {
		t.Fatal(err)
	}
	if want := `{"result":"ok","complete":false,"count":0,"hits":[],"notes":[]}` + "\n"; b.String() != want {
		t.Errorf("got %s want %s", b.String(), want)
	}
}

// TestImportGuard keeps the check small and inert: its non-test files import
// only the standard library, with os/exec confined to the fixed live systemctl
// query. They import no network package except
// net/netip (address values, no I/O), no cgo and no unsafe, and calls none
// of the syscall package's ways to start a process or open a socket. The one
// package of this repository they import is internal/buildtags, itself
// standard library only and inert.
func TestImportGuard(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, call := range []string{"os.StartProcess", "syscall.Exec", "syscall.ForkExec", "syscall.StartProcess",
			"syscall.Socket", "syscall.Connect", "syscall.Open(", "os.WriteFile", "os.Create", "os.Remove", "os.Rename"} {
			if strings.Contains(string(src), call) {
				t.Errorf("%s calls %s", name, call)
			}
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range file.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			first, _, _ := strings.Cut(p, "/")
			switch {
			case p == "net/netip", p == "os/exec" && name == "witness_systemd.go":
			case p == "C" || p == "unsafe" || p == "os/exec" || p == "plugin" || p == "os/signal":
				t.Errorf("%s imports %s", name, p)
			case p == "net" || strings.HasPrefix(p, "net/") || strings.HasPrefix(p, "crypto/tls"):
				t.Errorf("%s imports the network package %s", name, p)
			case strings.Contains(first, "."):
				t.Errorf("%s imports %s from outside the standard library", name, p)
			case p == "ataniq/internal/buildtags":
			case strings.HasPrefix(p, "ataniq/"):
				t.Errorf("%s imports %s; the check stands alone", name, p)
			}
		}
	}
}

// The direct AI tests run first and to completion, each on a budget of its
// own: a nested or oversized tree that spends the run's budget cannot take
// from them. Here /opt holds far more entries than the run may list, and so
// does the candidate release the first stage reads; a running agent, a
// forbidden package, a planted binary and a credential path are all still
// reported, besides the budget hit.
func TestDirectTestsSurviveBudgetExhaustion(t *testing.T) {
	f := cleanFixture(t)
	f.file("proc/77/comm", "claude\n")
	f.file("var/lib/pacman/local/nodejs-1-1/desc", "%NAME%\nnodejs\n")
	f.exe("usr/bin/codex")
	f.file("home/user/.claude/credentials", "x")
	f.file("home/user/.profile", "export OPENAI_API_KEY=x\n")
	f.file("etc/systemd/system/svc.service", "[Service]\nEnvironment=GEMINI_API_KEY=x\n")
	rel := t.TempDir()
	for i := 0; i < 400; i++ {
		f.file(fmt.Sprintf("opt/wide/entry-%03d/file", i), "")
		// A release with more units than the run may list spends the budget
		// of the first stage, not that of the stages after it.
		if err := os.MkdirAll(filepath.Join(rel, "etc/systemd/system"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(rel, "etc/systemd/system", fmt.Sprintf("pad-%03d.service", i)), []byte("[Service]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	deep := "opt/deep"
	for i := 0; i < 30; i++ {
		deep += fmt.Sprintf("/d%02d", i)
	}
	f.file(deep+"/file", "")
	c := f.checker(testLists())
	c.LimitEntries(300)
	var r Report
	within(t, func() {
		var err error
		if r, err = c.RunPhase(PhasePre, rel, nil); err != nil {
			t.Error(err)
		}
	})
	for _, want := range []Hit{
		{Kind: KindProcess, Path: "/proc/77", Detail: "claude"},
		{Kind: KindPackage, Path: "nodejs", Detail: DetailForbidden},
		{Kind: KindBinary, Path: "/usr/bin/codex"},
		{Kind: KindCredential, Path: "/home/user/.claude"},
		{Kind: KindEnv, Path: "/home/user/.profile", Detail: "OPENAI_API_KEY"},
		{Kind: KindEnv, Path: "/etc/systemd/system/svc.service", Detail: "GEMINI_API_KEY"},
		{Kind: KindIncomplete, Path: PathBudget, Detail: budgetEntries},
	} {
		if !slices.Contains(r.Hits, want) {
			t.Errorf("%v is not in the hits %v", want, r.Hits)
		}
	}
	if r.ExitStatus() != ExitAIFinding {
		t.Errorf("exit status %d", r.ExitStatus())
	}
}

// The order of a run is part of the guarantee: the time a run may take is
// the run's and every stage's alike, so a walk that spends it must come
// after the direct tests, never before. Here the open-ended walks spend the
// deadline the moment they begin (the hook stands for a walk that took the
// time), and the running agent, the forbidden package, the planted binary,
// the credential path and the keys are still reported. With the walks first
// every direct stage would find the deadline spent and report nothing.
func TestDirectTestsRunBeforeTheOpenWalks(t *testing.T) {
	f := cleanFixture(t)
	f.file("proc/77/comm", "claude\n")
	f.file("var/lib/pacman/local/nodejs-1-1/desc", "%NAME%\nnodejs\n")
	f.exe("usr/bin/codex")
	f.file("home/user/.claude/credentials", "x")
	f.file("home/user/.profile", "export OPENAI_API_KEY=x\n")
	f.file("etc/systemd/system/svc.service", "[Service]\nEnvironment=GEMINI_API_KEY=x\n")
	f.file("opt/wide/entry/file", "")
	c := f.checker(testLists())
	walked := false
	testHookOpenWalks = func(c *Checker) {
		walked = true
		c.t.b.deadline = time.Now().Add(-time.Second)
	}
	defer func() { testHookOpenWalks = nil }()
	var r Report
	within(t, func() {
		var err error
		if r, err = c.RunPhase(PhaseFull, "", nil); err != nil {
			t.Error(err)
		}
	})
	if !walked {
		t.Fatal("the open-ended walks did not run")
	}
	for _, want := range []Hit{
		{Kind: KindProcess, Path: "/proc/77", Detail: "claude"},
		{Kind: KindPackage, Path: "nodejs", Detail: DetailForbidden},
		{Kind: KindBinary, Path: "/usr/bin/codex"},
		{Kind: KindCredential, Path: "/home/user/.claude"},
		{Kind: KindEnv, Path: "/home/user/.profile", Detail: "OPENAI_API_KEY"},
		{Kind: KindEnv, Path: "/etc/systemd/system/svc.service", Detail: "GEMINI_API_KEY"},
		{Kind: KindIncomplete, Path: PathBudget, Detail: budgetTime},
	} {
		if !slices.Contains(r.Hits, want) {
			t.Errorf("%v is not in the hits %v", want, r.Hits)
		}
	}
	if r.ExitStatus() != ExitAIFinding {
		t.Errorf("exit status %d", r.ExitStatus())
	}
}

// The direct binaries stage asks each PATH folder, each system bin folder
// and each home's bin folders for each known name, and never lists one: a
// folder that holds millions of entries costs a few lookups. Only the
// open-ended stage lists (and may spend the budget); the planted tool is
// reported by the stage before it.
func TestDirectBinariesNeverList(t *testing.T) {
	f := cleanFixture(t)
	f.exe("usr/bin/codex")
	f.exe("usr/local/bin/npm")
	f.exe("home/user/.local/bin/claude")
	f.exe("opt/tools/bin/claude")
	f.file("home/user/.profile", "export PATH=/opt/tools/bin:$PATH\n")
	for i := 0; i < 400; i++ {
		f.file(fmt.Sprintf("usr/bin/pad-%03d", i), "")
		f.file(fmt.Sprintf("opt/tools/bin/pad-%03d", i), "")
	}
	c := f.checker(testLists())
	// The direct stage alone, on a budget that a listing of one of the
	// folders would spend: no hit says the budget is spent.
	c.LimitEntries(200)
	within(t, func() {
		c.stage(func() { c.scanDirectBinaries(); c.reportBinaries() })
	})
	r := c.Report()
	for _, want := range []Hit{
		{Kind: KindBinary, Path: "/usr/bin/codex"},
		{Kind: KindTool, Path: "/usr/local/bin/npm"},
		{Kind: KindBinary, Path: "/home/user/.local/bin/claude"},
		{Kind: KindBinary, Path: "/opt/tools/bin/claude"},
	} {
		if !slices.Contains(r.Hits, want) {
			t.Errorf("%v is not in the hits %v", want, r.Hits)
		}
	}
	for _, h := range r.Hits {
		if h.Kind == KindIncomplete || h.Kind == KindUnreadable {
			t.Errorf("the lookup gave %v", h)
		}
	}
}
