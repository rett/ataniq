package holderctl

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/leadholder/wire"
	"golang.org/x/sys/unix"
)

// childEnv makes this test binary act as another command: its value is the
// action. The folders are its arguments.
const childEnv = "HOLDERCTL_TEST_CHILD"

const childCalls = 20

func TestMain(m *testing.M) {
	if action := os.Getenv(childEnv); action != "" {
		if err := childMain(action, Client{State: os.Args[1], Runtime: os.Args[2]}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func childMain(action string, c Client) error {
	fmt.Println("ready")
	switch action {
	case "status":
		io.Copy(io.Discard, os.Stdin) // the test lets all children go at once
		for range childCalls {
			if _, err := c.Status(1); err != nil {
				return err
			}
		}
		return nil
	case "stop":
		return c.Stop(1)
	case "hold":
		f, err := lockAsDaemon(filepath.Join(c.State, "daemon.lock"), time.Second)
		if err != nil {
			return err
		}
		defer f.Close()
		fmt.Println("locked")
		time.Sleep(time.Minute)
		return nil
	}
	return errors.New("unknown action")
}

type childProc struct {
	*exec.Cmd
	stdin io.Closer
	out   *bufio.Reader
	errb  *strings.Builder
}

func startChild(t *testing.T, action string, c Client) *childProc {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := &childProc{Cmd: exec.Command(exe, c.State, c.Runtime), errb: &strings.Builder{}}
	p.Env = append(os.Environ(), childEnv+"="+action)
	p.Stderr = p.errb
	in, err := p.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := p.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	p.stdin, p.out = in, bufio.NewReader(out)
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Process.Kill(); p.Wait() })
	p.expect(t, "ready")
	return p
}

func (p *childProc) expect(t *testing.T, want string) {
	t.Helper()
	if line, err := p.out.ReadString('\n'); err != nil || line != want+"\n" {
		t.Fatalf("the child said %q, %v; want %q", line, err, want)
	}
}

func (p *childProc) finish(t *testing.T) {
	t.Helper()
	if err := p.Wait(); err != nil {
		t.Errorf("child: %v: %s", err, p.errb)
	}
}

type served struct {
	pid int
	req wire.Request
}

// holder is a stand-in with the holder's rule for a control peer. answer, when
// set, replaces okAnswer; a nil response means that it never answers.
type holder struct {
	lock   string
	answer func(wire.Request) *wire.Response
	quit   chan struct{}

	mu     sync.Mutex
	log    []served
	denied int
}

// newClient returns a client of new folders. They have a short name because a
// socket path is limited to 107 bytes.
func newClient(t *testing.T) Client {
	t.Helper()
	dir, err := os.MkdirTemp("", "hc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	c := Client{State: filepath.Join(dir, "s"), Runtime: filepath.Join(dir, "r")}
	for _, d := range []string{c.State, c.Runtime} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

func startHolder(t *testing.T, c Client, answer func(wire.Request) *wire.Response) *holder {
	t.Helper()
	ln, err := net.Listen("unix", filepath.Join(c.Runtime, "control.sock"))
	if err != nil {
		t.Fatal(err)
	}
	if answer == nil {
		answer = okAnswer
	}
	h := &holder{lock: filepath.Join(c.State, "daemon.lock"), answer: answer, quit: make(chan struct{})}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer conn.Close()
				h.serve(conn.(*net.UnixConn))
			}()
		}
	}()
	t.Cleanup(func() { close(h.quit); ln.Close(); wg.Wait() })
	return h
}

func okAnswer(req wire.Request) *wire.Response {
	if req.Epoch != 1 {
		return &wire.Response{Code: wire.CodeWrongEpoch, Text: "the request is for another epoch"}
	}
	r := &wire.Response{OK: true}
	if req.Op == wire.OpStatus {
		r.Status = &wire.Status{Lead: "scratch/x", Epoch: req.Epoch, Runtime: "scratch", Idle: wire.IdleUnknown,
			Size: wire.Size{Columns: 100, Rows: 30}, Caps: wire.DefaultCaps(), Counters: map[string]uint64{},
			Facts: wire.Facts{StreamEnded: wire.FactNo, TUIExited: wire.FactNo, TreeGone: wire.FactUnknown}}
	}
	return r
}

// peer returns the pid of the peer, or 0 when the holder's rule refuses it.
func (h *holder) peer(c *net.UnixConn) int {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0
	}
	var cred *unix.Ucred
	var cerr error
	if err := raw.Control(func(fd uintptr) {
		cred, cerr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil || cerr != nil {
		return 0
	}
	b, err := os.ReadFile(h.lock)
	if err != nil || string(b) != strconv.Itoa(int(cred.Pid))+"\n" || !lockHeld(h.lock) {
		return 0
	}
	return int(cred.Pid)
}

func lockHeld(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	if unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return true
	}
	unix.Flock(int(f.Fd()), unix.LOCK_UN)
	return false
}

func (h *holder) serve(c *net.UnixConn) {
	pid := h.peer(c)
	if pid == 0 {
		h.mu.Lock()
		h.denied++
		h.mu.Unlock()
		return
	}
	fr, err := wire.NewReader(c, wire.ControlRequests).Next()
	if err != nil {
		return
	}
	req, err := wire.DecodeRequest(fr.Payload)
	if err != nil {
		return
	}
	h.mu.Lock()
	h.log = append(h.log, served{pid, req})
	h.mu.Unlock()
	resp := h.answer(req)
	if resp == nil {
		<-h.quit
		return
	}
	payload, err := wire.EncodeResponse(*resp)
	if err != nil {
		return
	}
	wire.NewWriter(c, wire.ControlResponses).WriteFrame(wire.TypeResponse, payload)
}

func (h *holder) seen() (log []served, denied int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]served(nil), h.log...), h.denied
}

func noPath(t *testing.T, c Client, err error) {
	t.Helper()
	if err == nil {
		t.Error("no error")
	} else if strings.Contains(err.Error(), filepath.Dir(c.State)) || strings.Contains(err.Error(), "control.sock") {
		t.Errorf("the error names a path: %v", err)
	}
}
