//go:build linux

package mailboxconnect

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/exchange/mailboxserve"
	"ataniq/internal/exchange/mailboxwire"
	"ataniq/internal/peercred"
)

var (
	uid   = uint32(os.Getuid())
	nonce = strings.Repeat("0a", 16)
)

// shortDir is a folder with a short path, mode 0700, for sockets.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "x")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// listen starts a listener; handle runs for each connection, which is closed
// afterwards. It returns the path of the socket.
func listen(t *testing.T, handle func(c *net.UnixConn)) string {
	t.Helper()
	path := filepath.Join(shortDir(t), "s")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			c, err := l.AcceptUnix()
			if err != nil {
				return
			}
			wg.Go(func() { defer c.Close(); handle(c) })
		}
	})
	t.Cleanup(func() { l.Close(); wg.Wait() })
	return path
}

// file makes a file with the text and returns its path.
func file(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// letterConfig is a delivery of a letter by the test user, who also owns the
// socket.
func letterConfig(socket, path string) Config {
	return Config{Socket: socket, Project: "p", Role: "r", Kind: mailboxwire.KindLetter, Nonce: nonce, File: path,
		Markers: [][]byte{[]byte("sample-marker"), []byte("other\tmarker\u202e")}, WantFolderOwner: uid, WantListener: uid}
}

// check runs a delivery and wants the line and the status.
func check(t *testing.T, what string, cfg Config, line string, status int) {
	t.Helper()
	var out, errw bytes.Buffer
	if got := Run(cfg, &out, &errw); got != status || out.String() != line+"\n" || errw.Len() != 0 {
		t.Errorf("%s: status %d, %q, standard error %q; want %d, %q", what, got, out.String(), errw.String(), status, line)
	}
}

// answer is a handler that reads everything and then writes the text.
func answer(text string) func(*net.UnixConn) {
	return func(c *net.UnixConn) { io.Copy(io.Discard, c); io.WriteString(c, text) }
}

// TestWhatIsSent holds the bytes of a delivery: the hello, the body and the
// end.
func TestWhatIsSent(t *testing.T) {
	got := make(chan string, 1)
	socket := listen(t, func(c *net.UnixConn) {
		b, _ := io.ReadAll(c)
		got <- string(b)
		io.WriteString(c, "ataniq-mail 1 delivered 00000042\n")
	})
	body := "a letter\nof two lines\n"
	sum := sha256.Sum256([]byte(body))
	check(t, "a letter", letterConfig(socket, file(t, body)), "delivered 00000042", 0)
	if want := "ataniq-mail 1 p r letter " + nonce + " 22 " + hex.EncodeToString(sum[:]) + "\n" + body; <-got != want {
		t.Errorf("the service did not get %q", want)
	}
}

// TestAnswers holds what each answer becomes. After the whole body went out,
// everything but an answer in the form is unclear, and no byte that the other
// side chose is printed.
func TestAnswers(t *testing.T) {
	path := file(t, "x")
	for name, tc := range map[string]struct {
		handle func(*net.UnixConn)
		line   string
		status int
	}{
		"delivered":              {answer("ataniq-mail 1 delivered 00000001\n"), "delivered 00000001", 0},
		"bytes after the answer": {answer("ataniq-mail 1 delivered 00000001\nmore"), "delivered 00000001", 0},
		"refused":                {answer("ataniq-mail 1 refused full\n"), "refused full", 1},
		"the end without a word": {answer(""), "unclear", 3},
		"a part of an answer":    {answer("ataniq-mail 1 delivered 0000"), "unclear", 3},
		"free text":              {answer("all is well\n"), "unclear", 3},
		"a long line":            {answer(strings.Repeat("x", 1000)), "unclear", 3},
		"another number":         {answer("ataniq-mail 2 delivered 00000001\n"), "unclear", 3},
		"an answer of exchange":  {answer("ataniq-exchange 1 ok\n"), "unclear", 3},
		"an unknown word":        {answer("ataniq-mail 1 refused because\n"), "unclear", 3},
		"a word of the caller":   {answer("ataniq-mail 1 refused reply\n"), "unclear", 3},
		"silence":                {func(c *net.UnixConn) { io.Copy(io.Discard, c); time.Sleep(600 * time.Millisecond) }, "unclear", 3},
		"an early refusal": {func(c *net.UnixConn) {
			io.WriteString(c, "ataniq-mail 1 refused account\n")
		}, "refused account", 1},
	} {
		cfg := letterConfig(listen(t, tc.handle), path)
		cfg.Limits.Answer = 300 * time.Millisecond
		check(t, name, cfg, tc.line, tc.status)
	}
}

// closedPeer passes the check of the listener after the other side has ended,
// so that the write that follows fails.
type closedPeer struct{ ended chan struct{} }

func (p closedPeer) Read(c net.Conn) (peercred.Peer, error) {
	<-p.ended
	return (&peercred.Fake{Cred: peercred.Cred{UID: uid}}).Read(c)
}

// TestTheBodyNeverWentOut: without the whole body nothing can have been
// delivered, whatever the other side says.
func TestTheBodyNeverWentOut(t *testing.T) {
	path := file(t, "x")
	for text, line := range map[string]string{
		"":                                   "refused no-answer",
		"no answer\n":                        "refused reply",
		"ataniq-mail 1 delivered 00000001\n": "refused reply",
		"ataniq-mail 1 refused listener\n":   "refused listener",
	} {
		ended := make(chan struct{})
		cfg := letterConfig(listen(t, func(c *net.UnixConn) {
			io.WriteString(c, text)
			c.Close()
			close(ended)
		}), path)
		cfg.Peer = closedPeer{ended}
		check(t, text, cfg, line, 1)
	}
}

// TestFileChecks holds which files are read. None of the refused ones opens a
// connection.
func TestFileChecks(t *testing.T) {
	dir := t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	good := file(t, "x")
	if err := errors.Join(os.Symlink(good, in("link")), unix.Mkfifo(in("fifo"), 0o600), os.Mkdir(in("folder"), 0o700)); err != nil {
		t.Fatal(err)
	}
	dialed := make(chan struct{}, 100)
	socket := listen(t, func(c *net.UnixConn) {
		dialed <- struct{}{}
		answer("ataniq-mail 1 delivered 00000001\n")(c)
	})
	for name, tc := range map[string]struct {
		path string
		kind mailboxwire.Kind
		word string
	}{
		"nothing there": {in("none"), mailboxwire.KindLetter, "file"},
		"a link":        {in("link"), mailboxwire.KindLetter, "file"},
		"a FIFO":        {in("fifo"), mailboxwire.KindLetter, "file"},
		"a folder":      {in("folder"), mailboxwire.KindLetter, "file"},
		"a device":      {"/dev/zero", mailboxwire.KindLetter, "file"},
		"empty":         {file(t, ""), mailboxwire.KindLetter, "size"},
		"a long letter": {file(t, strings.Repeat("x", 64<<10+1)), mailboxwire.KindLetter, "size"},
		"a long log":    {file(t, strings.Repeat("x", 16<<10+1)), mailboxwire.KindLog, "size"},
		"a long result": {file(t, strings.Repeat("x", 4<<10+1)), mailboxwire.KindResult, "size"},
	} {
		cfg := letterConfig(socket, tc.path)
		cfg.Kind = tc.kind
		if tc.kind == mailboxwire.KindResult {
			cfg.Markers = nil
		}
		check(t, name, cfg, "refused "+tc.word, 1)
	}
	if uid != 0 {
		// Of another account, and readable.
		check(t, "another's file", letterConfig(socket, "/etc/passwd"), "refused file", 1)
	}
	if len(dialed) != 0 {
		t.Errorf("%d refused files opened a connection", len(dialed))
	}
	check(t, "a letter of the full size", letterConfig(socket, file(t, strings.Repeat("x", 64<<10))), "delivered 00000001", 0)
}

// TestMarkers: a log or a letter that holds a marker opens no connection.
func TestMarkers(t *testing.T) {
	limit := mailboxwire.MaxBody(mailboxwire.KindLog)
	dialed := make(chan struct{}, 100)
	socket := listen(t, func(c *net.UnixConn) {
		dialed <- struct{}{}
		answer("ataniq-mail 1 delivered 00000001\n")(c)
	})
	for name, tc := range map[string]struct {
		kind mailboxwire.Kind
		text string
		held bool
	}{
		"a letter":                    {mailboxwire.KindLetter, "the key is sample-markerXYZ\n", true},
		"a log":                       {mailboxwire.KindLog, "one\nkey=sample-marker\n", true},
		"a marker that a log escapes": {mailboxwire.KindLog, "x other\tmarker\u202e\n", true},
		"in a line that is not sent":  {mailboxwire.KindLog, "sample-marker\n" + strings.Repeat("a", limit-3) + "\n", false},
		"a part of a marker":          {mailboxwire.KindLetter, "sample-marke\nr", false},
	} {
		cfg := letterConfig(socket, file(t, tc.text))
		cfg.Kind = tc.kind
		if tc.held {
			check(t, name, cfg, "refused secret", 1)
		} else {
			check(t, name, cfg, "delivered 00000001", 0)
		}
	}
	if len(dialed) != 2 {
		t.Errorf("%d connections, want 2", len(dialed))
	}
}

// TestResultOfAnotherLead: a result that names another project or role opens no
// connection. One that is no result is left to the service.
func TestResultOfAnotherLead(t *testing.T) {
	dialed := make(chan struct{}, 100)
	socket := listen(t, func(c *net.UnixConn) {
		dialed <- struct{}{}
		answer("ataniq-mail 1 delivered 00000001\n")(c)
	})
	for name, tc := range map[string]struct{ project, role, line string }{
		"another project":   {"q", "r", "refused project"},
		"another role":      {"p", "s", "refused project"},
		"the two exchanged": {"r", "p", "refused project"},
		"this lead":         {"p", "r", "delivered 00000001"},
	} {
		body, err := mailboxwire.FormatResult(mailboxwire.Result{V: 1, Nonce: nonce, Project: tc.project, Role: tc.role,
			Word: mailboxwire.WordUnclear, At: "2030-01-02T03:04:05Z"})
		if err != nil {
			t.Fatal(err)
		}
		cfg := letterConfig(socket, file(t, string(body)))
		cfg.Kind, cfg.Markers = mailboxwire.KindResult, nil
		status := 1
		if tc.project == "p" && tc.role == "r" {
			status = 0
		}
		check(t, name, cfg, tc.line, status)
	}
	if len(dialed) != 1 {
		t.Errorf("%d connections, want 1", len(dialed))
	}
}

// TestSocketAndPeer: the socket, its folder and its listener are checked
// before a byte is sent. The rows of the socket check itself are held by the
// tests of exchangeconnect, which calls the same function.
func TestSocketAndPeer(t *testing.T) {
	if uid == 0 {
		t.Skip("the checks need an owner that is not root")
	}
	path := file(t, "x")
	got := make(chan int64, 10)
	socket := listen(t, func(c *net.UnixConn) { n, _ := io.Copy(io.Discard, c); got <- n })

	check(t, "no socket", letterConfig(path, path), "refused socket", 1)
	check(t, "a relative path", letterConfig("s", path), "refused socket", 1)
	cfg := letterConfig(socket, path)
	cfg.WantFolderOwner = 0
	check(t, "a folder that is not root's", cfg, "refused socket", 1)

	dead := filepath.Join(shortDir(t), "s")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: dead, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	l.Close()
	check(t, "nobody listens", letterConfig(dead, path), "refused connect", 1)

	cfg = letterConfig(socket, path)
	cfg.WantListener = 0
	check(t, "a listener that is not root", cfg, "refused peer", 1)
	if n := <-got; n != 0 {
		t.Errorf("a refused listener got %d bytes", n)
	}
}

func TestUsage(t *testing.T) {
	path := file(t, "x")
	for name, change := range map[string]func(*Config){
		"a project not a name": func(c *Config) { c.Project = "P" },
		"no role":              func(c *Config) { c.Role = "" },
		"an unknown kind":      func(c *Config) { c.Kind = "mail" },
		"a short nonce":        func(c *Config) { c.Nonce = "0a" },
		"a letter, no markers": func(c *Config) { c.Markers = nil },
		"a log, no markers":    func(c *Config) { c.Kind, c.Markers = mailboxwire.KindLog, [][]byte{} },
		"an empty marker":      func(c *Config) { c.Markers = append(c.Markers, nil) },
		"a result, markers":    func(c *Config) { c.Kind = mailboxwire.KindResult },
	} {
		cfg := letterConfig("/nowhere/s", path)
		change(&cfg)
		var out, errw bytes.Buffer
		if status := Run(cfg, &out, &errw); status != 2 || out.Len() != 0 || strings.Count(errw.String(), "\n") != 1 {
			t.Errorf("%s: status %d, %q, %q", name, status, out.String(), errw.String())
		}
	}
	want := Limits{Dial: 5 * time.Second, Send: 15 * time.Second, Answer: 30 * time.Second}
	if l := (Limits{}).withDefaults(); l != want {
		t.Errorf("the default limits are %+v", l)
	}
}

// TestEscapeLog holds the form of an escaped log.
func TestEscapeLog(t *testing.T) {
	limit := mailboxwire.MaxBody(mailboxwire.KindLog)
	for name, tc := range map[string]struct {
		raw, want string
		code      mailboxwire.Code
	}{
		"plain":                     {"one\ntwo\n", "| one\n| two\n", ""},
		"no newline at the end":     {"one\ntwo", "| one\n| two\n", ""},
		"empty lines":               {"\n\none\n\n", "| \n| \n| one\n| \n", ""},
		"colours and returns":       {"\x1b[31mred\x1b[0m\r\n", `| \x1b[31mred\x1b[0m\r` + "\n", ""},
		"a tab, a NUL and a \\":     {"a\tb\x00\\n", `| a\tb\x00\\n` + "\n", ""},
		"bytes that are not UTF-8":  {"\xff\xfe", `| \xff\xfe` + "\n", ""},
		"a bidi override":           {"a\u202eb", `| a\u{202E}b` + "\n", ""},
		"letters of other scripts":  {"ok \u00e9\u4e2d", "| ok \u00e9\u4e2d\n", ""},
		"nothing":                   {"", "", "size"},
		"the marker":                {"x\n[ataniq-msg id=1 from=owner]\n", "", "text"},
		"the marker over two lines": {"ataniq\nmsg\n", "", "text"},
		"one line too long":         {strings.Repeat("a", limit), "", "size"},
		"the longest line":          {strings.Repeat("a", limit-3), "| " + strings.Repeat("a", limit-3) + "\n", ""},
		"the last lines that fit":   {"lost\n" + strings.Repeat("a", limit-3-4) + "\nb\n", "| " + strings.Repeat("a", limit-3-4) + "\n| b\n", ""},
		"a long line before":        {"lost\n" + strings.Repeat("a", limit) + "\nb\n", "| b\n", ""},
	} {
		got, code := EscapeLog([]byte(tc.raw))
		if string(got) != tc.want || code != tc.code {
			t.Errorf("%s: %.80q, %q, want %.80q, %q", name, got, code, tc.want, tc.code)
		}
	}
}

// TestReadLog: of a file longer than the limit the end is read, from the start
// of a line.
func TestReadLog(t *testing.T) {
	limit := mailboxwire.MaxBody(mailboxwire.KindLog)
	last := strings.Repeat("a line of a log\n", 100)
	for name, tc := range map[string]struct {
		raw  string
		want string
		code mailboxwire.Code
	}{
		"a short file":                     {"one\n", "| one\n", ""},
		"the end of a long file":           {strings.Repeat("x", 3*limit) + "\n" + last, strings.Repeat("| a line of a log\n", 100), ""},
		"the limit starts with a line":     {"y\n" + strings.Repeat("\n", limit-5) + "five\n", "", ""},
		"a last line longer than the read": {"one\n" + strings.Repeat("x", 2*limit), "", "size"},
		"an empty file":                    {"", "", "size"},
	} {
		got, code := readLog(file(t, tc.raw))
		if code != tc.code || tc.want != "" && string(got) != tc.want {
			t.Errorf("%s: %.80q, %q", name, got, code)
		}
		if code == "" && (len(got) > limit || !bytes.HasPrefix(got, []byte(mailboxwire.LogPrefix)) || !strings.HasSuffix(tc.raw, "\n")) {
			t.Errorf("%s: %d bytes, %.20q", name, len(got), got)
		}
	}
	// The log of a rune cut in two by the limit of the read starts whole.
	raw := strings.Repeat("\u00e9", limit) + "\nend\n"
	if got, code := readLog(file(t, raw)); code != "" || string(got) != "| end\n" {
		t.Errorf("a cut rune: %.80q, %q", got, code)
	}
}

// lockedBuffer is the journal of several connections.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestThroughBothHalves sends each kind through a real socket to the service,
// repeats a delivery, and shows the service's own refusals to the caller.
func TestThroughBothHalves(t *testing.T) {
	if uid == 0 {
		t.Skip("the service refuses root")
	}
	root := t.TempDir()
	for _, d := range []string{"usr", "bin", "lib", "lib64", "dev", "ataniq/mail-in/p"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	box := filepath.Join(root, "ataniq", "mail-in", "p")
	var journal lockedBuffer
	socket := listen(t, func(c *net.UnixConn) {
		f, err := c.File()
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		mailboxserve.Run(mailboxserve.Config{Project: "p", Role: "r", ViewRoot: root,
			Mount:      func(*os.File) (bool, bool, error) { return true, false, nil },
			Interfaces: func() ([]net.Interface, error) { return nil, nil },
		}, f, f, &journal)
	})
	result, err := mailboxwire.FormatResult(mailboxwire.Result{V: 1, Nonce: nonce, Project: "p", Role: "r", Word: mailboxwire.WordUnclear,
		At: "2030-01-02T03:04:05Z"})
	if err != nil {
		t.Fatal(err)
	}
	letter := letterConfig(socket, file(t, "a letter\n"))
	log := letter
	log.Kind, log.File = mailboxwire.KindLog, file(t, "\x1b[1mbold\x1b[0m\n")
	res := letter
	res.Kind, res.File, res.Markers = mailboxwire.KindResult, file(t, string(result)), nil
	check(t, "a letter", letter, "delivered 00000001", 0)
	check(t, "a log", log, "delivered 00000002", 0)
	check(t, "a result", res, "delivered 00000003", 0)
	check(t, "the letter again", letter, "delivered 00000001", 0)

	for name, want := range map[string]string{
		"00000001-letter-" + nonce + ".txt": mailboxserve.FirstLine(mailboxwire.KindLetter) + "\na letter\n",
		"00000002-log-" + nonce + ".txt":    mailboxserve.FirstLine(mailboxwire.KindLog) + "\n" + `| \x1b[1mbold\x1b[0m` + "\n",
		"00000003-result-" + nonce + ".txt": string(result),
	} {
		if b, err := os.ReadFile(filepath.Join(box, name)); err != nil || string(b) != want {
			t.Errorf("%s holds %q, %v", name, b, err)
		}
	}
	if entries, _ := os.ReadDir(box); len(entries) != 3 {
		t.Errorf("the folder holds %d entries", len(entries))
	}

	letter.File = file(t, "another letter\n")
	check(t, "another letter with the nonce", letter, "refused nonce-used", 1)
	letter.File = file(t, "a tab\t\n")
	check(t, "a tab", letter, "refused text", 1)
	letter.Role = "other"
	check(t, "another role", letter, "refused project", 1)
	// The service writes its line before it answers, so every line is there.
	if n := strings.Count(journal.String(), "\n"); n != 7 || strings.Contains(journal.String(), nonce) {
		t.Errorf("the journal has %d lines: %q", n, journal.String())
	}
}
