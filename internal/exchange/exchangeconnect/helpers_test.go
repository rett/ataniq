//go:build linux

package exchangeconnect

import (
	"bytes"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/exchange/exchangewire"
)

var uid = uint32(os.Getuid())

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

// server is a test listener whose handler serves each connection.
type server struct {
	path  string
	mu    sync.Mutex
	hello []string // the first line of each connection
	wg    sync.WaitGroup
}

// listen starts a listener in a new folder; handle runs for each connection
// after its hello was read (hello is "" when none came).
func listen(t *testing.T, handle func(c *net.UnixConn, hello string)) *server {
	t.Helper()
	s := &server{path: filepath.Join(shortDir(t), "s")}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: s.path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	// The accept loop counts itself, so that Wait cannot return while a
	// connection it accepted has not been counted yet.
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			c, err := l.AcceptUnix()
			if err != nil {
				return
			}
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				defer c.Close()
				c.SetReadDeadline(time.Now().Add(2 * time.Second))
				line, _ := exchangewire.ReadLine(c)
				c.SetReadDeadline(time.Time{})
				s.mu.Lock()
				s.hello = append(s.hello, string(line))
				s.mu.Unlock()
				handle(c, string(line))
			}()
		}
	}()
	t.Cleanup(func() { l.Close(); s.wg.Wait() })
	return s
}

func (s *server) hellos() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.hello)
}

// answer is a handler that writes text and closes.
func answer(text string) func(*net.UnixConn, string) {
	return func(c *net.UnixConn, _ string) { c.Write([]byte(text)) }
}

// sink is a locked output that records its Close.
type sink struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	closed bool
}

func (s *sink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *sink) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}

func (s *sink) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func (s *sink) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// testConfig names the socket with the test user as the wanted owner and
// listener, and the system's peer reader.
func testConfig(path string, measure bool) Config {
	return Config{Socket: path, Project: "p", Role: "r", Measure: measure, WantFolderOwner: uid, WantListener: uid}
}

type result struct {
	status         int
	stdout, stderr string
}

func launch(cfg Config, stdin io.Reader) result {
	var out, errw sink
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	status := Run(cfg, stdin, &out, &errw)
	return result{status, out.String(), errw.String()}
}

func refusal(code exchangewire.Code) string {
	return "ataniq-intake connect: refused: " + string(code) + "\n"
}

// blockingReader is a standard input that never ends until the test does.
func blockingReader(t *testing.T) *io.PipeReader {
	r, w := io.Pipe()
	t.Cleanup(func() { w.Close(); r.Close() })
	return r
}
