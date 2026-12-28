//go:build linux

package mailboxserve

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/exchange/mailboxwire"
)

// helperWord, as the first argument, makes the test binary the service of
// TestServeAsAUnitStartsIt instead of a test run.
const helperWord = "mailboxserve-helper"

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == helperWord {
		os.Exit(Run(Config{Project: "p", Role: "r", ViewRoot: os.Args[2], Mount: goodMount, Interfaces: loopbackOnly}, os.Stdin, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

func goodMount(*os.File) (bool, bool, error) { return true, false, nil }

func loopbackOnly() ([]net.Interface, error) {
	return []net.Interface{{Index: 1, Name: "lo", Flags: net.FlagUp | net.FlagLoopback}}, nil
}

// socketpair returns the two ends of a connected Unix stream socket, in
// blocking mode, as the unit hands them over.
func socketpair(t *testing.T) (srv, cli *os.File) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	srv, cli = os.NewFile(uintptr(fds[0]), "srv"), os.NewFile(uintptr(fds[1]), "cli")
	t.Cleanup(func() { srv.Close(); cli.Close() })
	return srv, cli
}

// makeView makes a view root with exactly the expected entries and an empty
// mailbox for the project p.
func makeView(t *testing.T) (root, box string) {
	t.Helper()
	root = t.TempDir()
	for _, d := range []string{"usr", "bin", "lib", "lib64", "dev"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	box = filepath.Join(root, "ataniq", "mail-in", "p")
	if err := os.MkdirAll(box, 0o700); err != nil {
		t.Fatal(err)
	}
	return root, box
}

// passing returns a Config for the view that passes every check.
func passing(root string) Config {
	return Config{Project: "p", Role: "r", ViewRoot: root, Mount: goodMount, Interfaces: loopbackOnly}
}

// nonce makes a nonce of a number.
func nonce(n int) string { return fmt.Sprintf("%032x", n) }

func hashOf(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

// hello is the line for the body.
func hello(t *testing.T, kind mailboxwire.Kind, nonce, body string) string {
	t.Helper()
	line, err := mailboxwire.FormatHello(mailboxwire.Hello{Project: "p", Role: "r", Kind: kind, Nonce: nonce, Size: int64(len(body)), SHA256: hashOf(body)})
	if err != nil {
		t.Fatal(err)
	}
	return string(line)
}

// resultBody is a valid result with the nonce, for the lead of passing.
func resultBody(t *testing.T, nonce string) string { return resultFor(t, nonce, "p", "r") }

func resultFor(t *testing.T, nonce, project, role string) string {
	t.Helper()
	b, err := mailboxwire.FormatResult(mailboxwire.Result{
		V: 1, Nonce: nonce, Project: project, Role: role, Word: mailboxwire.WordPushed, New: strings.Repeat("a1", 20), At: "2030-01-02T03:04:05Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// served is what one Run did.
type served struct {
	status int
	socket string // all that the caller's end read
	errw   string
	trace  []string
}

// number is the number of a delivered answer, or 0.
func (s served) number() int {
	a, err := mailboxwire.ParseAnswer([]byte(s.socket))
	if err != nil {
		return 0
	}
	return a.Number
}

// serve runs Run on a fresh socket pair for a caller that sends the text and
// closes its write side.
func serve(t *testing.T, cfg Config, send string) served {
	t.Helper()
	srv, cli := socketpair(t)
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		cli.Write([]byte(send))
		unix.Shutdown(int(cli.Fd()), unix.SHUT_WR)
	}()
	// Also when a test stops Run with a panic: the caller ends before its
	// socket is closed.
	defer func() { srv.Close(); <-sent }()
	var got served
	cfg.trace = func(step string) { got.trace = append(got.trace, step) }
	var errw bytes.Buffer
	got.status = Run(cfg, srv, srv, &errw)
	srv.Close()
	got.socket, got.errw = readAll(t, cli), errw.String()
	return got
}

// readAll reads the caller's end. A service that closes with bytes unread
// ends the reading with a reset after the bytes that it sent.
func readAll(t *testing.T, cli *os.File) string {
	t.Helper()
	data, err := io.ReadAll(cli)
	if err != nil && !errors.Is(err, unix.ECONNRESET) {
		t.Fatal(err)
	}
	return string(data)
}

// deliver sends one body and wants the number.
func deliver(t *testing.T, cfg Config, kind mailboxwire.Kind, nonce, body string, want int) {
	t.Helper()
	got := serve(t, cfg, hello(t, kind, nonce, body)+body)
	if got.status != 0 || got.number() != want {
		t.Fatalf("the delivery: %+v, want the number %d", got, want)
	}
}

// refused checks a refusal: the status, the one line of each side and nothing
// else.
func refused(t *testing.T, got served, code mailboxwire.Code) {
	t.Helper()
	if got.status != 1 || got.socket != "ataniq-mail 1 refused "+string(code)+"\n" || got.errw != "refused "+string(code)+"\n" {
		t.Errorf("%+v, want the refusal %s", got, code)
	}
}

// list is what a folder holds: name, type, mode and content of each entry.
func list(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		fi, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		text := ""
		if fi.Mode().IsRegular() && fi.Size() < 1<<20 {
			b, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			text = string(b)
		}
		out = append(out, fmt.Sprintf("%s %v %q", e.Name(), fi.Mode(), text))
	}
	return out
}

// unchanged runs fn and wants the folder as it was.
func unchanged(t *testing.T, dir string, fn func()) {
	t.Helper()
	before := list(t, dir)
	fn()
	if after := list(t, dir); !slices.Equal(before, after) {
		t.Errorf("the folder changed:\n%q\nwas\n%q", after, before)
	}
}

// names are the names in a folder, sorted.
func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func writeFile(t *testing.T, p, text string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// within fails when the time since start is not between the two.
func within(t *testing.T, start time.Time, least, most time.Duration) {
	t.Helper()
	if took := time.Since(start); took < least || took > most {
		t.Errorf("it took %v, want %v to %v", took, least, most)
	}
}
