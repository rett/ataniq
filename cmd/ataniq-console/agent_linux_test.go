//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"

	"ataniq/internal/leadholder/ptyhost"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/localagent"
	"ataniq/internal/terminalconsole/sessionpane"
)

// consoleArgs makes this test binary the real console: the tests of the agent
// window run it on a terminal of its own.
const consoleArgs = "ATANIQ_TEST_CONSOLE_ARGS"

func init() {
	if args := os.Getenv(consoleArgs); args != "" {
		os.Exit(run(strings.Split(args, "\n"), os.Stdout, os.Stderr))
	}
}

func TestAgentNameIsTheRuleOfTheCommand(t *testing.T) {
	for _, s := range []string{
		"n", "notes", "a-1", "a--b", strings.Repeat("n", 31), strings.Repeat("n", 32),
		"", "-a", "a-", "1a", "A", "aB", "a b", "a/b", "a.b", "a\n", "\na", "é", "a\x1b",
	} {
		if got, want := agentName(s), localagent.CheckName(s) == nil; got != want {
			t.Errorf("%q: %v, and the command says %v", s, got, want)
		}
	}
}

// window is a terminal with the console of one agent in it.
type window struct {
	t      *testing.T
	host   *ptyhost.Host
	screen *sessionpane.Pane
}

func (h *holder) window(cols, rows int, role wire.Role) *window {
	h.t.Helper()
	ticket := filepath.Join(h.t.TempDir(), "ticket")
	writeTicket(h.t, ticket, h.ticket(role))
	args := []string{"--attach", h.dir, "--ticket-file", ticket, "--agent", "notes"}
	if role == wire.RoleViewer {
		args = append(args, "--viewer")
	}
	host, err := ptyhost.Start(ptyhost.Config{
		Argv: []string{os.Args[0]}, Cols: cols, Rows: rows, NoCgroup: true,
		Env: []string{consoleArgs + "=" + strings.Join(args, "\n"), "TERM=xterm-256color", "TMPDIR=" + os.TempDir()},
	})
	if err != nil {
		h.t.Fatal(err)
	}
	w := &window{t: h.t, host: host}
	w.screen = sessionpane.New(cols, rows, sessionpane.Options{Replies: func(p []byte) { _, _ = host.Write(p) }})
	read := make(chan struct{})
	go func() {
		defer close(read)
		buf := make([]byte, 4096)
		for {
			n, err := host.Read(buf)
			w.screen.Write(buf[:n])
			if err != nil {
				return
			}
		}
	}()
	h.t.Cleanup(func() {
		host.Stop(0)
		if err := host.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			h.t.Error(err)
		}
		<-read
		w.screen.Close()
	})
	return w
}

func (w *window) text() string {
	s, _ := w.screen.Text(uv.Pos(0, 0), uv.Pos(1<<10, 1<<10), 1<<20)
	return s
}

func (w *window) waitText(want string) {
	w.t.Helper()
	poll(w.t, "the window to show "+want, func() (string, bool) {
		s := w.text()
		return s, strings.Contains(s, want)
	})
}

func (w *window) write(s string) {
	w.t.Helper()
	if _, err := w.host.Write([]byte(s)); err != nil {
		w.t.Fatal(err)
	}
}

// closes waits for the end of the console: its last lines, its status and a
// terminal that is as it was.
func (w *window) closes(status int, last string) {
	w.t.Helper()
	w.waitText(last)
	poll(w.t, "the console to exit", func() (string, bool) {
		select {
		case <-w.host.Exited():
			return "", true
		default:
			return w.text(), false
		}
	})
	if e := w.host.Wait(); e.How != "exit" || e.Code != status {
		w.t.Errorf("the console %v, want the status %d", e, status)
	}
	if got := strings.TrimSpace(w.text()); got != last {
		w.t.Errorf("the terminal shows\n%s\nwant\n%s", got, last)
	}
	c, modes := w.screen.Counters(), w.screen.Modes()
	if _, cursor := w.screen.Cursor(); c.AltScreenOn != 1 || c.AltScreenOff != 1 || !cursor || modes != (sessionpane.Modes{}) {
		w.t.Errorf("the terminal is not as it was: %+v, %+v, cursor %v", c, modes, cursor)
	}
	if tm, err := w.host.Termios(); err != nil || !tm.ECHO || !tm.ICANON || !tm.ISIG {
		w.t.Errorf("the terminal is not as it was: %+v, %v", tm, err)
	}
}

func TestAgentWindowOnATerminal(t *testing.T) {
	const runs = `notes is running · Ctrl+\ then q: close`

	t.Run("close and open again", func(t *testing.T) {
		h := startHolder(t, echoAgent)
		w := h.window(80, 24, wire.RoleWriter)
		w.waitText(runs)
		if cols, rows := h.sess.Size(); cols != 80 || rows != 23 {
			t.Errorf("the agent has %d by %d", cols, rows)
		}
		w.write("q")
		w.waitText("RX:" + hexOf("q"))
		w.write("\x1c")
		w.waitText("q: close window")
		w.write("q")
		w.closes(0, "\"notes\" goes on running.\nShow it again with: ataniq open notes")
		h.waitDetaches(1)

		w = h.window(110, 34, wire.RoleWriter)
		w.waitText(runs)
		w.waitText("RX:" + hexOf("q"))
		if cols, rows := h.sess.Size(); cols != 110 || rows != 33 {
			t.Errorf("the agent has %d by %d", cols, rows)
		}
	})

	t.Run("stop", func(t *testing.T) {
		h := startHolder(t, echoAgent)
		w := h.window(80, 24, wire.RoleWriter)
		watcher := h.window(80, 24, wire.RoleViewer)
		w.waitText(runs)
		watcher.waitText("you can only watch here")
		watcher.write("v")
		if r := h.request(wire.Request{Op: wire.OpStop, Epoch: holderEpoch}); !r.OK {
			t.Fatalf("%+v", r)
		}
		const last = "\"notes\" was stopped.\nStart it again with: ataniq open notes"
		w.closes(0, last)
		watcher.closes(0, last)
	})

	for name, tc := range map[string]struct {
		end    string
		status int
		last   string
	}{
		"it leaves":  {"exit 0", 0, "\"notes\" has ended."},
		"an error":   {"exit 3", 1, "\"notes\" ended with an error (status 3)."},
		"it is shot": {"die KILL", 1, "\"notes\" was ended by force. The computer may be short of memory."},
	} {
		t.Run(name, func(t *testing.T) {
			h := startHolder(t, "raw; mode paste mouse1003 mouse1006; say READY; echo 1; "+tc.end)
			w := h.window(80, 24, wire.RoleWriter)
			w.waitText(runs)
			poll(t, "the mouse and paste modes", func() (string, bool) {
				m := w.screen.Modes()
				return "", m.Mouse == uv.MouseModeMotion && m.BracketedPaste
			})
			w.write("x")
			w.closes(tc.status, tc.last+"\nStart it again with: ataniq open notes")
		})
	}

	t.Run("the connection is lost", func(t *testing.T) {
		h := startHolder(t, echoAgent)
		w := h.window(80, 24, wire.RoleWriter)
		w.waitText(runs)
		h.srv.Close()
		w.waitText("The connection to notes is lost")
		w.closes(1, "The connection to \"notes\" was lost. It may have stopped.\nOpen it again with: ataniq open notes")
	})
}

func TestAgentWindowOnATerminalBlocksTheClipboard(t *testing.T) {
	address := "https://example.org/" + strings.Repeat("a", 60)
	h := startHolder(t, "raw; print "+hexOf(address)+"; echo 1; print "+hexOf("\x1b]52;c;aGk=\a")+"; echo")
	w := h.window(80, 24, wire.RoleWriter)
	w.waitText(address + "\n")
	w.write("c")
	w.waitText("copying by key is blocked, select with the mouse")
	if n := w.screen.ClipboardBlocked(); n != 0 {
		t.Errorf("%d requests reached the terminal", n)
	}
	if m := w.screen.Modes(); m.Mouse != uv.MouseModeNone {
		t.Errorf("the terminal cannot select: the mouse mode is %v", m.Mouse)
	}
}
