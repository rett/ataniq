package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/activation"
	"ataniq/internal/buildtags/buildtagstest"
	"ataniq/internal/launcher"
	"ataniq/internal/launcher/brokerwire"
)

func TestMain(m *testing.M) {
	code := m.Run()
	buildtagstest.Cleanup()
	os.Exit(code)
}

// asUser makes the command believe it runs as the user, and fails the test if
// it opens its own executable, which it does only after the root check.
func asUser(t *testing.T, uid int) {
	t.Helper()
	oldEuid, oldOpen := geteuid, openSelf
	geteuid = func() int { return uid }
	openSelf = func() (*os.File, error) {
		t.Error("the command read a file before it checked the user")
		return nil, os.ErrNotExist
	}
	t.Cleanup(func() { geteuid, openSelf = oldEuid, oldOpen })
}

// asRootWithOwn makes the command believe it runs as root with no
// socket-activation variables, and that its own executable checks as check
// says.
func asRootWithOwn(t *testing.T, check func() (string, error)) {
	t.Helper()
	oldEuid, oldEnv, oldOwn := geteuid, lookupEnv, ownCheck
	geteuid = func() int { return 0 }
	lookupEnv = func(string) (string, bool) { return "", false }
	ownCheck = check
	t.Cleanup(func() { geteuid, lookupEnv, ownCheck = oldEuid, oldEnv, oldOwn })
}

// usageGolden is the release usage, and usageCases the argument lists that get
// it: the dev build's start check is the only thing that may come before it.
const usageGolden = `usage: ataniq-launcher serve
       ataniq-launcher settle --instance INST16

serve   serves the broker socket the system manager passes in. Root only.
settle  closes the open names of an old incarnation of one instance after root
        has stopped its units. Root only. Stop the launcher's socket and
        service first: settle refuses while serve runs.
`

var usageCases = map[string][]string{
	"no argument":             nil,
	"an unknown subcommand":   {"start"},
	"serve with an argument":  {"serve", "--socket", "/x"},
	"settle without instance": {"settle"},
	"settle with a bad one":   {"settle", "--instance", "xyz"},
	"settle with upper case":  {"settle", "--instance", "0123456789ABCDEF"},
	"settle with a longer":    {"settle", "--instance", "0123456789abcdef0"},
	"settle with extra":       {"settle", "--instance", "0123456789abcdef", "--force"},
	"a flag that names a key": {"serve", "--home-key", "/x"},
	"help":                    {"--help"},
}

func TestLauncherCmd(t *testing.T) {
	t.Run("UnhashedOwnBuildServes", func(t *testing.T) {
		// A build the rule accepts but that cannot be hashed goes on to the
		// socket: every start is then refused with build-mismatch. Here the
		// inherited-socket check fails first, so nothing is bound.
		asRootWithOwn(t, func() (string, error) {
			return "", &launcher.Refusal{Code: brokerwire.CodeBuildMismatch, Detail: "builds.ataniq-launcher: own executable not hashed"}
		})
		var out, errb bytes.Buffer
		if code := run([]string{"serve"}, &out, &errb); code != 1 {
			t.Errorf("exit %d", code)
		}
		e := errb.String()
		i, j := strings.Index(e, "every start is refused with build-mismatch"), strings.Index(e, "LISTEN_PID is not set")
		if !strings.Contains(e, "own executable not hashed") || i < 0 || j < 0 || j < i {
			t.Errorf("stderr %q", e)
		}
	})

	t.Run("RefusedOwnBuildExits", func(t *testing.T) {
		for name, err := range map[string]error{
			"tagged":     &launcher.Refusal{Code: brokerwire.CodeTaggedExecutable, Detail: "own executable: ataniq_canary"},
			"unreadable": &launcher.Refusal{Code: brokerwire.CodeTaggedExecutable, Detail: "own executable: unreadable"},
			"not opened": fmt.Errorf("own executable: %w", os.ErrNotExist),
		} {
			asRootWithOwn(t, func() (string, error) { return "", err })
			var out, errb bytes.Buffer
			if code := run([]string{"serve"}, &out, &errb); code != 1 {
				t.Errorf("%s: exit %d", name, code)
			}
			e := errb.String()
			if !strings.Contains(e, err.Error()) || strings.Contains(e, "LISTEN_PID") || strings.Contains(e, "every start") {
				t.Errorf("%s: stderr %q", name, e)
			}
		}
	})

	t.Run("ServeNeedsRoot", func(t *testing.T) {
		asUser(t, 1000)
		var out, errb bytes.Buffer
		if code := run([]string{"serve"}, &out, &errb); code != 1 {
			t.Errorf("exit %d", code)
		}
		if out.Len() != 0 || !strings.Contains(errb.String(), "root") {
			t.Errorf("stdout %q stderr %q", out.String(), errb.String())
		}
	})

	t.Run("SettleNeedsRoot", func(t *testing.T) {
		asUser(t, 1000)
		var out, errb bytes.Buffer
		if code := run([]string{"settle", "--instance", "0123456789abcdef"}, &out, &errb); code != 1 {
			t.Errorf("exit %d", code)
		}
		if out.Len() != 0 || !strings.Contains(errb.String(), "root") {
			t.Errorf("stdout %q stderr %q", out.String(), errb.String())
		}
	})

	t.Run("InheritedBrokerOnly", func(t *testing.T) {
		const want = "/run/x/broker.sock"
		env := func(pairs ...string) func(string) (string, bool) {
			m := map[string]string{}
			for i := 0; i+1 < len(pairs); i += 2 {
				m[pairs[i]] = pairs[i+1]
			}
			return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
		}
		good := []string{"LISTEN_PID", "4242", "LISTEN_FDS", "1", "LISTEN_FDNAMES", "ataniq-broker"}
		if err := checkInherited(env(good...), 4242, want, want); err != nil {
			t.Fatalf("the right environment: %v", err)
		}
		bad := map[string]struct {
			env       []string
			pid       int
			got, want string
		}{
			"no LISTEN_PID":         {env: good[2:], pid: 4242, got: want, want: want},
			"another LISTEN_PID":    {env: []string{"LISTEN_PID", "4243", "LISTEN_FDS", "1", "LISTEN_FDNAMES", "ataniq-broker"}, pid: 4242, got: want, want: want},
			"a padded LISTEN_PID":   {env: []string{"LISTEN_PID", "04242", "LISTEN_FDS", "1", "LISTEN_FDNAMES", "ataniq-broker"}, pid: 4242, got: want, want: want},
			"LISTEN_PID not number": {env: []string{"LISTEN_PID", "x", "LISTEN_FDS", "1", "LISTEN_FDNAMES", "ataniq-broker"}, pid: 4242, got: want, want: want},
			"no LISTEN_FDS":         {env: []string{"LISTEN_PID", "4242", "LISTEN_FDNAMES", "ataniq-broker"}, pid: 4242, got: want, want: want},
			"LISTEN_FDS 0":          {env: []string{"LISTEN_PID", "4242", "LISTEN_FDS", "0", "LISTEN_FDNAMES", "ataniq-broker"}, pid: 4242, got: want, want: want},
			"LISTEN_FDS 2":          {env: []string{"LISTEN_PID", "4242", "LISTEN_FDS", "2", "LISTEN_FDNAMES", "ataniq-broker:x"}, pid: 4242, got: want, want: want},
			"another name":          {env: []string{"LISTEN_PID", "4242", "LISTEN_FDS", "1", "LISTEN_FDNAMES", "ataniq-desk"}, pid: 4242, got: want, want: want},
			"no names":              {env: []string{"LISTEN_PID", "4242", "LISTEN_FDS", "1"}, pid: 4242, got: want, want: want},
			"another path":          {env: good, pid: 4242, got: "/run/x/other.sock", want: want},
			"no path":               {env: good, pid: 4242, got: "", want: want},
			"an empty wanted path":  {env: good, pid: 4242, got: "", want: ""},
		}
		for name, c := range bad {
			if err := checkInherited(env(c.env...), c.pid, c.got, c.want); err == nil {
				t.Errorf("%s: accepted", name)
			}
		}
	})

	t.Run("OwnTagRefused", func(t *testing.T) {
		fx := buildtagstest.Fixtures(t)
		old := openSelf
		t.Cleanup(func() { openSelf = old })
		for variant, word := range map[string]string{
			buildtagstest.Canary: "ataniq_canary", buildtagstest.Owner: "ataniq_ownerchannel", buildtagstest.DevLaunch: "ataniq_devlaunch",
			buildtagstest.MarkOnly: "mark", buildtagstest.Unreadable: "unreadable",
		} {
			openSelf = func() (*os.File, error) { return os.Open(fx[variant]) }
			sha, err := checkOwn()
			if acceptsOwnTag(word) {
				if err != nil || sha == "" {
					t.Errorf("%s: %q %v, want the build accepted and hashed", variant, sha, err)
				}
				continue
			}
			if err == nil || !strings.Contains(err.Error(), word) || sha != "" {
				t.Errorf("%s: %q %v, want a refusal naming %s and no hash", variant, sha, err, word)
			}
		}
		openSelf = func() (*os.File, error) { return os.Open(fx[buildtagstest.Untagged]) }
		if _, err := checkOwn(); err != nil {
			t.Errorf("an untagged build: %v", err)
		}
		openSelf = func() (*os.File, error) { return nil, os.ErrNotExist }
		if _, err := checkOwn(); err == nil {
			t.Error("an executable that cannot be opened")
		}
	})

	t.Run("SelfHashFromCheckedDescriptor", func(t *testing.T) {
		fx := buildtagstest.Fixtures(t)
		old := openSelf
		t.Cleanup(func() { openSelf = old })
		// The descriptor is opened once, and the hash is the one of its bytes.
		opens := 0
		openSelf = func() (*os.File, error) {
			opens++
			return os.Open(fx[buildtagstest.Untagged])
		}
		b, err := os.ReadFile(fx[buildtagstest.Untagged])
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		got, err := checkOwn()
		if err != nil || got != hex.EncodeToString(sum[:]) {
			t.Errorf("checkOwn: %q %v, want the SHA-256 of the file", got, err)
		}
		if opens != 1 {
			t.Errorf("the executable was opened %d times", opens)
		}
		// The hash is the one the configuration carries.
		if cfg := newConfig(nil, got); cfg.SelfSHA256 != got {
			t.Errorf("SelfSHA256 %q", cfg.SelfSHA256)
		}
		// A refused build gives no hash.
		for _, variant := range []string{buildtagstest.Canary, buildtagstest.Owner, buildtagstest.DevLaunch} {
			if variant == buildtagstest.DevLaunch && acceptsOwnTag("ataniq_devlaunch") {
				continue
			}
			openSelf = func() (*os.File, error) { return os.Open(fx[variant]) }
			if got, err := checkOwn(); err == nil || got != "" {
				t.Errorf("%s: %q %v", variant, got, err)
			}
		}
	})

	t.Run("ReaderIsLoad", func(t *testing.T) {
		cfg := newConfig(nil, "")
		if cfg.Activation == nil || reflect.ValueOf(cfg.Activation).Pointer() != reflect.ValueOf(activation.Load).Pointer() {
			t.Error("the reader the command configures is not activation.Load")
		}
		// Nothing else in the command sets a reader: one keyed member or
		// assignment in all of its non-test files.
		fset := token.NewFileSet()
		files, err := filepath.Glob("*.go")
		if err != nil {
			t.Fatal(err)
		}
		sets := 0
		for _, name := range files {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(fset, name, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.KeyValueExpr:
					if id, ok := n.Key.(*ast.Ident); ok && id.Name == "Activation" {
						sets++
					}
				case *ast.AssignStmt:
					for _, l := range n.Lhs {
						if sel, ok := l.(*ast.SelectorExpr); ok && sel.Sel.Name == "Activation" {
							sets++
						}
					}
				}
				return true
			})
		}
		if sets != 1 {
			t.Errorf("the command sets an Activation member %d times", sets)
		}
	})

	t.Run("UsageGolden", func(t *testing.T) {
		asUser(t, 0) // the usage is judged before the user
		for name, args := range usageCases {
			var out, errb bytes.Buffer
			if code := run(args, &out, &errb); code != 2 {
				t.Errorf("%s: exit %d", name, code)
			}
			if out.Len() != 0 || errb.String() != usageGolden {
				t.Errorf("%s: stdout %q stderr %q", name, out.String(), errb.String())
			}
		}
		// Only the two commands are named.
		for _, w := range strings.Fields(usageGolden) {
			if strings.HasPrefix(w, "--") && w != "--instance" {
				t.Errorf("the usage names the flag %s", w)
			}
		}
		if r, ok := parseArgs([]string{"settle", "--instance=0123456789abcdef"}); !ok || r.instance != "0123456789abcdef" {
			t.Errorf("the = form: %+v %v", r, ok)
		}
	})
}
