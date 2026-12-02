//go:build linux && ataniq_devlaunch

package main

import (
	"errors"
	"io/fs"
	"strings"
	"syscall"
	"testing"

	"ataniq/internal/leaddaemon"
)

// The tests of ataniqd devlaunch request-start (devlaunch_linux.go): the
// command of the dev launch build that asks the daemon, over the root admin
// socket, for the seat's start card of one lead. They run over the admin
// commands' fake daemon and seams (admin_linux_test.go): net.Pipe, no socket
// and no configuration file. Every top-level name here starts with rs.

// rsReply is a reply of the dev request: the fake daemon maps a request to an
// operation through the eight's kinds, so it records the dev request under the
// empty operation.
const rsOp leaddaemon.AdminOp = ""

// rsResult is the reply the fake daemon gives.
func rsResult() leaddaemon.AdminDevRequested {
	return leaddaemon.AdminDevRequested{
		Card: "cc-0123456789abcdef0123456789abcdef", Code: "K7Q-4MZ", ExpiresAt: "2026-11-28T10:45:00Z",
		Project: "tools", Role: "lead", Target: "tools", Supersedes: "11·ababab (stopped)",
		WaiverSHA256: strings.Repeat("ab", 32), WaiverNotAfter: "2026-11-29T10:40:00Z",
	}
}

// rsRun runs ataniqd devlaunch with args as the world says, and returns the
// path of the configuration it was asked to read.
func (w *admWorld) rsRun(t *testing.T, args ...string) (code int, stdout, stderr, config string) {
	t.Helper()
	ta := newTestApp(t, nil)
	ta.geteuid = func() int { return w.euid }
	ta.readManagedConfig = func(path string) (managedConfig, error) {
		w.reads++
		config = path
		if w.cfg == nil {
			return managedConfig{}, errors.New("managed config: absent")
		}
		return *w.cfg, nil
	}
	code = ta.run(append([]string{"devlaunch"}, args...))
	return code, ta.out.String(), ta.err.String(), config
}

// rsQuiet fails unless the command read, checked and dialled nothing.
func (w *admWorld) rsQuiet(t *testing.T, what string) {
	t.Helper()
	if w.reads != 0 || len(w.checks) != 0 || len(w.dials) != 0 || len(w.daemon.requests()) != 0 {
		t.Fatalf("%s: reads %d, checks %v, dials %v, requests %d", what, w.reads, w.checks, w.dials, len(w.daemon.requests()))
	}
}

func TestDevRequestCmd(t *testing.T) {
	t.Run("RootOnly", func(t *testing.T) {
		w := admSetup(t)
		w.euid = 1000
		code, out, errText, _ := w.rsRun(t, "request-start", "tools", "lead")
		if code != 10 || out != "" || errText != "ataniqd devlaunch: run as root (sudo); nothing was read\n" {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errText)
		}
		w.rsQuiet(t, "a command that is not root's")
	})

	t.Run("ArgsChecked", func(t *testing.T) {
		long := strings.Repeat("a", 64)
		for _, args := range [][]string{
			{},
			{"stop", "tools", "lead"},
			{"request-start"},
			{"request-start", "tools"},
			{"request-start", "tools", "lead", "extra"},
			{"request-start", "Tools", "lead"},
			{"request-start", "tools", "Lead"},
			{"request-start", "-tools", "lead"},
			{"request-start", "tools", "lead-"},
			{"request-start", "to_ols", "lead"},
			{"request-start", "", "lead"},
			{"request-start", long, "lead"},
			{"request-start", "tools", long},
			{"request-start", "tools", "lead", "--nonsense"},
			{"request-start", "tools", "lead", "--config"},
			{"request-start", "tools", "lead", "--config", "relative/path"},
			{"request-start", "tools", "lead", "--config", "/etc/../x"},
			{"request-start", "--config", "/", "tools", "lead"},
		} {
			// The command line is checked before the user, so a user that is
			// not root's gets the same.
			for _, euid := range []int{0, 1000} {
				w := admSetup(t)
				w.euid = euid
				code, out, errText, _ := w.rsRun(t, args...)
				if code != 2 || out != "" || !strings.HasPrefix(errText, "usage: ataniqd devlaunch request-start PROJECT ROLE [--config CONFIG]") {
					t.Errorf("%q as %d: exit %d, stdout %q, stderr %q", args, euid, code, out, errText)
				}
				w.rsQuiet(t, strings.Join(args, " "))
			}
		}
	})

	t.Run("PrintsTheCode", func(t *testing.T) {
		w := admSetup(t)
		w.daemon.reply[rsOp] = admOK(rsResult())
		code, out, errText, config := w.rsRun(t, "request-start", "tools", "lead")
		// SafeText writes the middle dot of a launch's short form as \u00b7.
		want := `card: cc-0123456789abcdef0123456789abcdef
code: K7Q-4MZ
expires_at: 2026-11-28T10:45:00Z
lead: tools/lead (target tools)
launch after: 11\u00b7ababab (stopped)
waiver: sha256 ` + strings.Repeat("ab", 32) + `, ends 2026-11-29T10:40:00Z
Approve on the seat only the start card that shows this code.
`
		if code != 0 || out != want || errText != "" {
			t.Fatalf("exit %d\nstdout %q\nwant   %q\nstderr %q", code, out, want, errText)
		}
		if config == "" || w.reads != 1 || len(w.checks) != 1 || len(w.dials) != 1 {
			t.Fatalf("config %q, reads %d, checks %v, dials %v", config, w.reads, w.checks, w.dials)
		}
		reqs := w.daemon.requests()
		if len(reqs) != 1 || reqs[0].raw[0] != 0x40 || string(reqs[0].raw[1:]) != `{"project":"tools","role":"lead"}` {
			t.Fatalf("requests %+v", reqs)
		}
		// The flag may follow the names or come first.
		for _, args := range [][]string{
			{"request-start", "tools", "lead", "--config", "/etc/x.json"},
			{"request-start", "--config", "/etc/x.json", "tools", "lead"},
			{"request-start", "tools", "--config=/etc/x.json", "lead"},
		} {
			w = admSetup(t)
			w.daemon.reply[rsOp] = admOK(rsResult())
			if code, _, errText, config := w.rsRun(t, args...); code != 0 || config != "/etc/x.json" {
				t.Fatalf("%q: exit %d, config %q, %q", args, code, config, errText)
			}
		}
		// A role's first launch has nothing to follow.
		first := rsResult()
		first.Supersedes = ""
		w = admSetup(t)
		w.daemon.reply[rsOp] = admOK(first)
		_, out, _, _ = w.rsRun(t, "request-start", "tools", "lead")
		if !strings.Contains(out, "launch after: (the role's first launch)\n") || strings.Contains(out, "launch after: \n") {
			t.Fatalf("the first launch: %q", out)
		}
		// What the daemon sends is text, not terminal bytes.
		hostile := rsResult()
		hostile.Target = "tools\nforged: yes\x1b[31m"
		w = admSetup(t)
		w.daemon.reply[rsOp] = admOK(hostile)
		_, out, _, _ = w.rsRun(t, "request-start", "tools", "lead")
		if strings.Contains(out, "\nforged: yes") || strings.Contains(out, "\x1b") {
			t.Fatalf("hostile text reached the terminal: %q", out)
		}
	})

	t.Run("RefusalExplained", func(t *testing.T) {
		for _, word := range leaddaemon.AdminDevWords() {
			w := admSetup(t)
			w.daemon.reply[rsOp] = admRefuse(word)
			code, out, errText, _ := w.rsRun(t, "request-start", "tools", "lead")
			want := "ataniqd devlaunch: refused: " + word + "\n" + devAdminExplain(word) + "\n"
			if code != 3 || out != "" || errText != want || devAdminExplain(word) == "" {
				t.Errorf("%s: exit %d, stdout %q, stderr %q", word, code, out, errText)
			}
		}
		// A base word still has its base sentence.
		w := admSetup(t)
		w.daemon.reply[rsOp] = admRefuse(leaddaemon.AdminFailed)
		code, _, errText, _ := w.rsRun(t, "request-start", "tools", "lead")
		if code != 3 || errText != "ataniqd devlaunch: refused: failed\nthe daemon failed; its log says more\n" {
			t.Fatalf("failed: exit %d, %q", code, errText)
		}
		// A word of no set is a protocol error, and the sentence of a dev word is
		// the admin command's no more than its word is.
		w = admSetup(t)
		w.daemon.reply[rsOp] = admRefuse("not-a-word")
		if code, _, errText, _ := w.rsRun(t, "request-start", "tools", "lead"); code != 22 || !strings.Contains(errText, "protocol error") {
			t.Fatalf("a word of no set: exit %d, %q", code, errText)
		}
		w = admSetup(t)
		w.daemon.reply[leaddaemon.AdminBreakGlassList] = admRefuse(leaddaemon.AdminDevWaiverExpired)
		if code, _, errText := w.run(t, "break-glass", "list"); code != 22 || !strings.Contains(errText, "protocol error") {
			t.Fatalf("a dev word in the reply to the admin command: exit %d, %q", code, errText)
		}
		// A daemon that does not know the operation says so.
		w = admSetup(t)
		w.daemon.reply[rsOp] = admRefuse(leaddaemon.AdminUnknownOp)
		if code, _, errText, _ := w.rsRun(t, "request-start", "tools", "lead"); code != 3 || errText != "ataniqd devlaunch: refused: unknown-op\nthe daemon does not know this operation\n" {
			t.Fatalf("unknown-op: exit %d, %q", code, errText)
		}
	})

	t.Run("NoSocket", func(t *testing.T) {
		line := "ataniqd devlaunch: no admin socket (the managed daemon is down, or serves no admin socket)\n"
		w := admSetup(t)
		w.checkErr = &fs.PathError{Op: "lstat", Path: "/run/x", Err: syscall.ENOENT}
		code, out, errText, _ := w.rsRun(t, "request-start", "tools", "lead")
		if code != 20 || out != "" || errText != line || len(w.dials) != 0 {
			t.Fatalf("absent path: exit %d, dials %d, %q", code, len(w.dials), errText)
		}
		w = admSetup(t)
		w.dialErr = errors.New("connection refused")
		if code, _, errText, _ := w.rsRun(t, "request-start", "tools", "lead"); code != 20 || errText != line {
			t.Fatalf("dial failure: exit %d, %q", code, errText)
		}
		// The rest of the shared setup is the admin commands' own.
		w = admSetup(t)
		w.checkErr = errors.New("the admin socket is not owned by root")
		if code, _, errText, _ := w.rsRun(t, "request-start", "tools", "lead"); code != 10 || !strings.HasPrefix(errText, "ataniqd devlaunch: the admin socket is refused: ") {
			t.Fatalf("refused path: exit %d, %q", code, errText)
		}
		w = admSetup(t)
		w.cfg = nil
		if code, _, errText, _ := w.rsRun(t, "request-start", "tools", "lead"); code != 10 || !strings.HasPrefix(errText, "ataniqd devlaunch: no managed configuration (") {
			t.Fatalf("no configuration: exit %d, %q", code, errText)
		}
		w = admSetup(t)
		w.cfg.Instance.Authority = "abc"
		if code, _, errText, _ := w.rsRun(t, "request-start", "tools", "lead"); code != 10 || errText != "ataniqd devlaunch: the managed configuration names no instance\n" {
			t.Fatalf("no instance: exit %d, %q", code, errText)
		}
		w = admSetup(t)
		w.helloUID = admDaemonUID + 1
		if code, _, errText, _ := w.rsRun(t, "request-start", "tools", "lead"); code != 22 || !strings.HasPrefix(errText, "ataniqd devlaunch: protocol error") || len(w.daemon.requests()) != 0 {
			t.Fatalf("a hello from another uid: exit %d, %q", code, errText)
		}
	})

	t.Run("ExplainsEveryWord", func(t *testing.T) {
		words := leaddaemon.AdminDevWords()
		if len(words) != 18 {
			t.Fatalf("%d dev words", len(words))
		}
		seen := map[string]bool{}
		for _, word := range words {
			why := devAdminExplain(word)
			if why == "" || strings.ContainsAny(why, "\n\x1b") || seen[why] {
				t.Errorf("%s: the sentence is %q", word, why)
			}
			seen[why] = true
		}
		if len(devAdminExplanations) != len(words) {
			t.Errorf("%d explanations for %d words", len(devAdminExplanations), len(words))
		}
		for _, word := range []string{"", "failed", "not-a-word"} {
			if why := devAdminExplain(word); why != "" {
				t.Errorf("%q has the sentence %q", word, why)
			}
		}
	})
}
