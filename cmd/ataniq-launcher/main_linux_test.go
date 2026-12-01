package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"ataniq/internal/buildtags/buildtagstest"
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

func TestLauncherCmd(t *testing.T) {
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
			err := checkOwn()
			if err == nil || !strings.Contains(err.Error(), word) {
				t.Errorf("%s: %v, want a refusal naming %s", variant, err, word)
			}
		}
		openSelf = func() (*os.File, error) { return os.Open(fx[buildtagstest.Untagged]) }
		if err := checkOwn(); err != nil {
			t.Errorf("an untagged build: %v", err)
		}
		openSelf = func() (*os.File, error) { return nil, os.ErrNotExist }
		if err := checkOwn(); err == nil {
			t.Error("an executable that cannot be opened")
		}
	})

	t.Run("UsageGolden", func(t *testing.T) {
		const golden = `usage: ataniq-launcher serve
       ataniq-launcher settle --instance INST16

serve   serves the broker socket the system manager passes in. Root only.
settle  closes the open names of an old incarnation of one instance after root
        has stopped its units. Root only. Stop the launcher's socket and
        service first: settle refuses while serve runs.
`
		asUser(t, 0) // the usage is judged before the user
		for name, args := range map[string][]string{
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
		} {
			var out, errb bytes.Buffer
			if code := run(args, &out, &errb); code != 2 {
				t.Errorf("%s: exit %d", name, code)
			}
			if out.Len() != 0 || errb.String() != golden {
				t.Errorf("%s: stdout %q stderr %q", name, out.String(), errb.String())
			}
		}
		// Only the two commands are named.
		for _, w := range strings.Fields(golden) {
			if strings.HasPrefix(w, "--") && w != "--instance" {
				t.Errorf("the usage names the flag %s", w)
			}
		}
		if r, ok := parseArgs([]string{"settle", "--instance=0123456789abcdef"}); !ok || r.instance != "0123456789abcdef" {
			t.Errorf("the = form: %+v %v", r, ok)
		}
	})
}
