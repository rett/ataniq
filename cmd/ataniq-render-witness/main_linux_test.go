package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/hostlayout"
	"ataniq/internal/peercred"
	"ataniq/internal/renderbroker/ipc"
	"ataniq/internal/renderbroker/rbstate"
	"ataniq/internal/renderbroker/witnessd"
)

const (
	brokerUID = 4242
	brokerGID = 4343
)

// fakeHost is the system as the command reads it: the accounts, the
// inherited socket (a socket bound on a temporary path) and the peer of
// each connection.
type fakeHost struct {
	selfImage string
	euid      int
	users     map[string][2]uint32
	listener  net.Listener
	listenErr error
	peer      peercred.Reader
	gotPath   string
	gotGID    uint32
	unset     []string
}

func (h *fakeHost) OpenSelf() (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(h.selfImage)), nil
}

func (h *fakeHost) LoadActivation() activation.State {
	b := activation.Builds{
		RenderWitness: fmt.Sprintf("%x", sha256.Sum256([]byte("witness"))),
		Render:        fmt.Sprintf("%x", sha256.Sum256([]byte("broker"))),
	}
	return activation.State{Status: activation.Valid, Verified: &activation.Verified{Record: activation.Record{Builds: b}}}
}

func (h *fakeHost) Geteuid() int { return h.euid }
func (h *fakeHost) LookupUser(name string) (uint32, uint32, error) {
	u, ok := h.users[name]
	if !ok {
		return 0, 0, errors.New("unknown user")
	}
	return u[0], u[1], nil
}
func (h *fakeHost) Inherited(path string, gid uint32) (net.Listener, error) {
	h.gotPath, h.gotGID = path, gid
	return h.listener, h.listenErr
}
func (h *fakeHost) Peer() peercred.Reader { return h.peer }
func (h *fakeHost) Unsetenv(key string) error {
	h.unset = append(h.unset, key)
	return nil
}

func layoutIn(t *testing.T) hostlayout.Layout {
	t.Helper()
	l := hostlayout.Current()
	l.RenderWitnessStateDir = filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(l.RenderWitnessStateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A short name: a Unix socket address holds 107 bytes.
	run, err := os.MkdirTemp("", "ws")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	l.RenderWitnessSocketDir = run
	return l
}

func goodHost(t *testing.T, l hostlayout.Layout) *fakeHost {
	self := uint32(os.Geteuid())
	return &fakeHost{selfImage: "witness", euid: int(self), peer: &peercred.Fake{Cred: peercred.Cred{UID: brokerUID}},
		users: map[string][2]uint32{l.RenderWitnessUser: {self, self}, l.RenderUser: {brokerUID, brokerGID}}}
}

// The command serves the witness in the layout's state folder on the
// inherited socket, to the broker's account, until it is stopped.
func TestWitnessCommandServes(t *testing.T) {
	if os.Geteuid() == 0 || os.Geteuid() == brokerUID {
		t.Fatal("run the tests as an ordinary user")
	}
	l := layoutIn(t)
	h := goodHost(t, l)
	socket := witnessd.SocketPath(l.RenderWitnessSocketDir)
	var err error
	if h.listener, err = ipc.Listen(socket, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var stderr bytes.Buffer
	var code int
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		code = run(ctx, []string{"serve"}, &stderr, h, l)
	}()
	anchorDir := filepath.Join(t.TempDir(), "broker")
	os.Mkdir(anchorDir, 0o700)
	a, err := witnessd.OpenAnchor(anchorDir)
	if err != nil {
		t.Fatal(err)
	}
	c, err := witnessd.NewClient(witnessd.ClientConfig{Socket: socket, WitnessUID: uint32(os.Geteuid()), Anchor: a,
		Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	_, w, err := rbstate.NewDomains(rbstate.Config{InstalledPacks: map[string]string{}, KeyEntries: map[string]rbstate.KeyEntry{}})
	if err != nil {
		t.Fatal(err)
	}
	wire, err := w.Encode()
	if err != nil {
		t.Fatal(err)
	}
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SaveWitness(wire, rbstate.Evidence{BrokerKey: pub}); err != nil {
		t.Fatal(err)
	}
	got, err := c.LoadWitness()
	if err != nil || !bytes.Equal(got, wire) {
		t.Fatalf("load: %v", err)
	}
	cancel()
	wg.Wait()
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if h.gotPath != socket || h.gotGID != brokerGID {
		t.Fatalf("took the socket %s of group %d", h.gotPath, h.gotGID)
	}
	if strings.Join(h.unset, " ") != "LISTEN_PID LISTEN_FDS LISTEN_FDNAMES" {
		t.Fatalf("unset %v", h.unset)
	}
	if _, err := os.Stat(filepath.Join(l.RenderWitnessStateDir, witnessd.JournalName)); err != nil {
		t.Fatal(err)
	}
}

// The command refuses a wrong use, root, another account than the
// witness's, a broker that is root or the witness itself, and a socket it
// cannot take, before it opens the state folder.
func TestWitnessCommandRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		args   []string
		change func(h *fakeHost, l hostlayout.Layout)
		code   int
		want   string
	}{
		"no command":       {args: []string{}, code: 2, want: "usage"},
		"other command":    {args: []string{"run"}, code: 2, want: "usage"},
		"extra argument":   {args: []string{"serve", "now"}, code: 2, want: "usage"},
		"root":             {change: func(h *fakeHost, _ hostlayout.Layout) { h.euid = 0 }, code: 1, want: "root"},
		"another account":  {change: func(h *fakeHost, _ hostlayout.Layout) { h.euid++ }, code: 1, want: "not the witness's account"},
		"no witness user":  {change: func(h *fakeHost, l hostlayout.Layout) { delete(h.users, l.RenderWitnessUser) }, code: 1, want: "witness's account"},
		"no broker user":   {change: func(h *fakeHost, l hostlayout.Layout) { delete(h.users, l.RenderUser) }, code: 1, want: "broker's account"},
		"root broker":      {change: func(h *fakeHost, l hostlayout.Layout) { h.users[l.RenderUser] = [2]uint32{0, 0} }, code: 1, want: "root or the witness's own"},
		"broker is itself": {change: func(h *fakeHost, l hostlayout.Layout) { h.users[l.RenderUser] = h.users[l.RenderWitnessUser] }, code: 1, want: "root or the witness's own"},
		"no socket":        {change: func(h *fakeHost, _ hostlayout.Layout) { h.listenErr = errors.New("no inherited socket") }, code: 1, want: "no inherited socket"},
	} {
		t.Run(name, func(t *testing.T) {
			l := layoutIn(t)
			h := goodHost(t, l)
			args := []string{"serve"}
			if c.args != nil {
				args = c.args
			}
			if c.change != nil {
				c.change(h, l)
			}
			var stderr bytes.Buffer
			code := run(context.Background(), args, &stderr, h, l)
			if code != c.code || !strings.Contains(stderr.String(), c.want) {
				t.Fatalf("exit %d: %s", code, stderr.String())
			}
			if entries, _ := os.ReadDir(l.RenderWitnessStateDir); len(entries) != 0 {
				t.Fatalf("a refused start wrote %v", entries)
			}
		})
	}
}

// The command takes its names from the layout: the witness's socket in its
// socket folder under the unit's descriptor name.
func TestWitnessCommandLayout(t *testing.T) {
	l := hostlayout.Current()
	if l.RenderWitnessStateDir == "" || l.RenderWitnessSocketDir == "" || l.RenderWitnessUser == "" || l.RenderUser == "" {
		t.Fatal("the layout names no render witness")
	}
	if witnessd.SocketPath(l.RenderWitnessSocketDir) != l.RenderWitnessSocketDir+"/witness.sock" {
		t.Fatal(witnessd.SocketPath(l.RenderWitnessSocketDir))
	}
}

func TestServeRefusesActivationHashBeforeState(t *testing.T) {
	l := layoutIn(t)
	h := &fakeHost{selfImage: "broker"} // The other signed executable.
	var stderr bytes.Buffer
	code := run(context.Background(), []string{"serve"}, &stderr, h, l)
	if code != 1 || stderr.String() != "activation: hash mismatch\nataniq-render-witness: refused: activation-render-hash\n" {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	entries, err := os.ReadDir(l.RenderWitnessStateDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("state after refusal: %v, %v", entries, err)
	}
}
