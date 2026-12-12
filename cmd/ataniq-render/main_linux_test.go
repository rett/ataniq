package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/hostlayout"
	"ataniq/internal/peeradmit"
	"ataniq/internal/renderbroker/credstore"
	"ataniq/internal/renderbroker/diskstore"
	"ataniq/internal/renderbroker/hostkey"
	"ataniq/internal/renderbroker/ipc"
	"ataniq/internal/renderbroker/packfs"
	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbstate"
	"ataniq/internal/renderbroker/rbvector"
	"ataniq/internal/renderbroker/witnessd"
)

// The tests assemble the broker in temporary folders: the state folder, the
// packs folder and the gate peers file are the test's own (owned by its uid,
// which the fake host names as owner), the gate socket is bound on a
// temporary path, the witness is a real witnessd server on a temporary
// socket, the gate peer's process is peeradmit's fake, and no provider key
// is on file, so the transport is the one that sends nothing. Nothing
// reaches the network, a resolver, systemd or root.

const (
	gateUser  = "qargi-gate"
	gateUID   = 4242
	gateGroup = "/qargi.slice/qargi-gate.service"
	gateGID   = 4343
)

const peersFile = `{
  "format": "ataniq-render-gate-peers/1",
  "peers": [
    {"user": "qargi-gate", "cgroup": "/qargi.slice/qargi-gate.service", "below": false, "project": "alpha", "role": "gate"}
  ]
}
`

// fakeHost is the system as the command reads it.
type fakeHost struct {
	selfImage  string
	authority  *testAuthority
	usePinFile bool

	t        *testing.T
	euid     int
	users    map[string]uint32
	groups   map[string]uint32
	pin      hostkey.Pin
	gateErr  error
	operator error
	// operatorDir, when set, is where Operator binds a socket of the test's
	// own, standing for the one the system manager passes in.
	operatorDir string

	mu        sync.Mutex
	gatePath  string
	gateGID   uint32
	gateTaken bool
	opPath    string
	unset     []string
}

func (h *fakeHost) OpenSelf() (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(h.selfImage)), nil
}

func (h *fakeHost) LoadActivation() activation.State {
	b := activation.Builds{
		Render:        fmt.Sprintf("%x", sha256.Sum256([]byte("broker"))),
		RenderWitness: fmt.Sprintf("%x", sha256.Sum256([]byte("witness"))),
	}
	return activation.State{Status: activation.Valid, Verified: &activation.Verified{Record: activation.Record{Builds: b}}}
}

func (h *fakeHost) Geteuid() int { return h.euid }
func (h *fakeHost) LookupUser(name string) (uint32, uint32, error) {
	uid, ok := h.users[name]
	if !ok {
		return 0, 0, errors.New("unknown user " + name)
	}
	return uid, uid, nil
}
func (h *fakeHost) LookupGroup(name string) (uint32, error) {
	gid, ok := h.groups[name]
	if !ok {
		return 0, errors.New("unknown group " + name)
	}
	return gid, nil
}
func (h *fakeHost) Gate(path string, gid uint32) (net.Listener, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.gatePath, h.gateGID = path, gid
	if h.gateErr != nil {
		return nil, h.gateErr
	}
	l, err := ipc.Listen(path, 0o660)
	if err != nil {
		h.t.Errorf("binding the gate socket: %v", err)
		return nil, err
	}
	h.gateTaken = true
	return l, nil
}
func (h *fakeHost) Operator(path string) (net.Listener, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.opPath = path
	if h.operator != nil || h.operatorDir == "" {
		return nil, h.operator
	}
	return ipc.Listen(filepath.Join(h.operatorDir, operatorSocketName), 0o600)
}
func (h *fakeHost) Unsetenv(key string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.unset = append(h.unset, key)
	return nil
}
func (h *fakeHost) LoadPin(string) (hostkey.Pin, error) { return h.pin, nil }
func (h *fakeHost) LoadPacks(dir string) (*packfs.Registry, error) {
	return packfs.Options{Owner: uint32(os.Geteuid())}.LoadRegistry(dir)
}
func (h *fakeHost) LoadGatePeers(path string) ([]gatePeer, error) {
	return loadGatePeers(path, uint32(os.Geteuid()))
}
func (h *fakeHost) Evidence() peeradmit.Reader {
	return peeradmit.NewFake(gateUID, 77, 2, gateGroup)
}
func (h *fakeHost) Now() time.Time { return time.Now() }

func (h *fakeHost) taken() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.gateTaken
}

// shortDir is a private folder with a short path, so that a socket in it
// fits an address.
func shortDir(t *testing.T, prefix string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", prefix)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// layoutIn is the layout with every folder and file of the broker in a
// temporary tree: the state folder (0700), the socket folders, an empty
// packs folder, the configuration folder and a gate peers file naming one
// peer.
func layoutIn(t *testing.T) hostlayout.Layout {
	t.Helper()
	l := hostlayout.Current()
	root := t.TempDir()
	l.RenderStateDir = filepath.Join(root, "state")
	l.RenderWitnessStateDir = filepath.Join(root, "witness")
	l.RenderPacksDir = filepath.Join(root, "packs")
	conf := filepath.Join(root, "conf")
	for _, d := range []struct {
		path string
		mode os.FileMode
	}{{l.RenderStateDir, 0o700}, {l.RenderWitnessStateDir, 0o700}, {l.RenderPacksDir, 0o755}, {conf, 0o755}} {
		if err := os.Mkdir(d.path, d.mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(d.path, d.mode); err != nil {
			t.Fatal(err)
		}
	}
	l.ConfigDir = conf
	l.RenderAnchorPinsPath = filepath.Join(conf, "render-anchor-pins")
	l.RenderSignersPath = filepath.Join(conf, "render-signers")
	l.RenderGatePeersPath = filepath.Join(conf, "render-gate-peers")
	writePeers(t, l.RenderGatePeersPath, peersFile)
	l.RenderSocketDir = shortDir(t, "rg")
	l.RenderWitnessSocketDir = shortDir(t, "rw")
	return l
}

func writePeers(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
}

// ownerPin is the pin of a fresh owner key under principal.
func ownerPin(t *testing.T, principal string) hostkey.Pin {
	t.Helper()
	dir := t.TempDir()
	os.Chmod(dir, 0o700)
	k, _, err := hostkey.LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	line := principal + ` namespaces="render-envelope,render-reconcile,render-qualify,render-lookup,render-release" ` + k.PublicLine() + "\n"
	pin, err := hostkey.ParseSigners([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	return pin
}

func goodHost(t *testing.T, l hostlayout.Layout) *fakeHost {
	self := uint32(os.Geteuid())
	return &fakeHost{selfImage: "broker", t: t, euid: int(self), pin: ownerPin(t, "owner@test.invalid"),
		authority: newTestAuthority(t, l.RenderStateDir),
		users:     map[string]uint32{l.RenderUser: self, l.RenderWitnessUser: self + 1000, gateUser: gateUID},
		groups:    map[string]uint32{l.RenderGateGroup: gateGID}}
}

// startWitness serves a witness in the layout's witness folder on its
// socket, to this test's own user, until the test ends or stop is called.
// The witness's hello carries this process's user, so the fake host names
// that user as the witness's account.
func startWitness(t *testing.T, l hostlayout.Layout, h *fakeHost) (stop func()) {
	t.Helper()
	h.users[l.RenderWitnessUser] = uint32(os.Geteuid())
	w, err := witnessd.Open(l.RenderWitnessStateDir)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := witnessd.NewServer(witnessd.Config{Witness: w, BrokerUID: uint32(os.Geteuid())})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := ipc.Listen(witnessd.SocketPath(l.RenderWitnessSocketDir), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := srv.Serve(ctx, ln); err != nil {
			t.Errorf("witness: %v", err)
		}
	}()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			<-done
			w.Close()
		})
	}
	t.Cleanup(stop)
	return stop
}

// broker is one run of the command in the background.
type broker struct {
	cancel context.CancelFunc
	ready  chan struct{}
	done   chan int
	stderr *safeBuffer
}

type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func start(t *testing.T, h *fakeHost, l hostlayout.Layout, o options) *broker {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	b := &broker{cancel: cancel, ready: make(chan struct{}), done: make(chan int, 1), stderr: &safeBuffer{}}
	o.Ready = func() { close(b.ready) }
	o.selfWitness = true
	if o.WitnessTimeout == 0 {
		o.WitnessTimeout = 5 * time.Second
	}
	go func() { b.done <- run(ctx, []string{"serve"}, b.stderr, h, l, o) }()
	t.Cleanup(cancel)
	return b
}

// serving waits until the broker serves, failing if it exits first.
func (b *broker) serving(t *testing.T) {
	t.Helper()
	select {
	case <-b.ready:
	case code := <-b.done:
		t.Fatalf("the broker exited %d before it served:\n%s", code, b.stderr.String())
	case <-time.After(20 * time.Second):
		t.Fatalf("the broker did not serve:\n%s", b.stderr.String())
	}
}

// stop ends the run and answers its exit code.
func (b *broker) stop(t *testing.T) int {
	t.Helper()
	b.cancel()
	return b.exit(t)
}

func (b *broker) exit(t *testing.T) int {
	t.Helper()
	select {
	case code := <-b.done:
		return code
	case <-time.After(20 * time.Second):
		t.Fatalf("the broker did not stop:\n%s", b.stderr.String())
	}
	return -1
}

// runOnce runs the command to its end and answers its code and output.
func runOnce(t *testing.T, h *fakeHost, l hostlayout.Layout) (int, string) {
	t.Helper()
	var out safeBuffer
	code := run(context.Background(), []string{"serve"}, &out, h, l, options{WitnessTimeout: 5 * time.Second, selfWitness: true})
	return code, out.String()
}

// runRefused runs a start that must be refused and answers its code and
// output. A start that serves instead fails the test, after it is stopped,
// rather than serve until the test's time runs out.
func runRefused(t *testing.T, h *fakeHost, l hostlayout.Layout) (int, string) {
	t.Helper()
	b := start(t, h, l, options{})
	select {
	case code := <-b.done:
		return code, b.stderr.String()
	case <-b.ready:
		code := b.stop(t)
		t.Fatalf("the start was not refused: it served and stopped with exit %d:\n%s", code, b.stderr.String())
	case <-time.After(20 * time.Second):
		t.Fatalf("the start neither ended nor served:\n%s", b.stderr.String())
	}
	return -1, ""
}

// exchange sends one request on the gate socket and answers the reply.
func exchange(t *testing.T, path string, req ipc.Request) ipc.Reply {
	t.Helper()
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	if r := readReply(t, c); !r.Hello || r.Socket != ipc.Gate.String() {
		t.Fatalf("first frame = %+v, want the gate's hello", r)
	}
	body, err := ipc.EncodeRequest(req, ipc.Gate)
	if err != nil {
		t.Fatal(err)
	}
	if err := ipc.WriteFrame(c, body, len(body)); err != nil {
		t.Fatal(err)
	}
	return readReply(t, c)
}

func readReply(t *testing.T, c net.Conn) ipc.Reply {
	t.Helper()
	body, err := ipc.ReadFrame(c, 1<<20, 10*time.Second, 10*time.Second)
	if err != nil {
		t.Fatalf("reading a frame: %v", err)
	}
	r, err := ipc.DecodeReply(body)
	if err != nil {
		t.Fatalf("decoding %s: %v", body, err)
	}
	return r
}

func gateSocket(l hostlayout.Layout) string { return l.RenderSocketDir + "/" + gateSocketName }

// The first start makes the instance key and prints its pin text once, makes
// the witness's first document and the first store, and serves the gate: a
// gate request of the configured peer goes through ipc to the broker, which
// answers it. A second start on the same folders prints no pin text and
// takes the next generation.
func TestFirstAndSecondStart(t *testing.T) {
	if os.Geteuid() == 0 || os.Geteuid() == gateUID {
		t.Fatal("run the tests as an ordinary user")
	}
	l := layoutIn(t)
	h := goodHost(t, l)
	startWitness(t, l, h)

	b := start(t, h, l, options{})
	b.serving(t)
	r := exchange(t, gateSocket(l), ipc.Request{Kind: ipc.KindStatus, Project: "alpha", Role: "gate", Record: []byte(`{}`)})
	if r.Refused || r.Hello || r.Answer.Kind != "error" || r.Answer.Code == nil || *r.Answer.Code != rbrecord.Malformed {
		t.Fatalf("reply = %+v, want the broker's MALFORMED answer", r)
	}
	// The binding is the gate peer's: another project is ipc's refusal,
	// never the broker's.
	if r := exchange(t, gateSocket(l), ipc.Request{Kind: ipc.KindStatus, Project: "beta", Role: "gate", Record: []byte(`{}`)}); !r.Refused {
		t.Fatalf("reply = %+v, want a refusal of the binding", r)
	}
	if code := b.stop(t); code != 0 {
		t.Fatalf("exit %d:\n%s", code, b.stderr.String())
	}
	first := b.stderr.String()
	if n := strings.Count(first, "broker_key_id "); n != 1 {
		t.Fatalf("the first start printed the pin text %d times:\n%s", n, first)
	}
	for _, want := range []string{"made the first store", "started at generation 2: recovered", "the operator socket is absent", "no provider key is on file"} {
		if !strings.Contains(first, want) {
			t.Errorf("the first start's output lacks %q:\n%s", want, first)
		}
	}
	if h.gatePath != gateSocket(l) || h.gateGID != gateGID {
		t.Errorf("took the gate socket %s of group %d", h.gatePath, h.gateGID)
	}
	if strings.Join(h.unset, " ") != "LISTEN_PID LISTEN_FDS LISTEN_FDNAMES" {
		t.Errorf("unset %v", h.unset)
	}
	// The store and its lock were let go at the stop.
	s, err := diskstore.OpenStore(l.RenderStateDir)
	if err != nil {
		t.Fatalf("the store is not closed: %v", err)
	}
	s.Close()

	b = start(t, h, l, options{})
	b.serving(t)
	if code := b.stop(t); code != 0 {
		t.Fatalf("exit %d:\n%s", code, b.stderr.String())
	}
	second := b.stderr.String()
	if strings.Contains(second, "broker_key_id") || strings.Contains(second, "made the first store") {
		t.Fatalf("the second start printed the pin text or made a store again:\n%s", second)
	}
	if !strings.Contains(second, "started at generation 3: recovered") {
		t.Fatalf("the second start did not take the next generation:\n%s", second)
	}
}

// A credential store that fails its checks refuses the start, with the
// reason, before a socket is taken: the broker never falls back to the
// transport that sends nothing.
func TestBadCredentialStoreRefuses(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, state string){
		"folder readable by others": func(t *testing.T, state string) {
			dir := filepath.Join(state, "credentials")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"a file that is not a label": func(t *testing.T, state string) {
			dir := filepath.Join(state, "credentials")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "Not A Label"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"a link": func(t *testing.T, state string) {
			if err := os.Symlink(t.TempDir(), filepath.Join(state, "credentials")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := layoutIn(t)
			h := goodHost(t, l)
			startWitness(t, l, h)
			spoil(t, l.RenderStateDir)
			code, out := runOnce(t, h, l)
			if code != 1 || !strings.Contains(out, "refused: the credential store") || !strings.Contains(out, "credstore: not trusted") {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			if h.taken() || strings.Contains(out, "no provider key") {
				t.Fatalf("a refused credential store took the gate or chose a transport:\n%s", out)
			}
		})
	}
}

// A key file that fails the credential store's checks refuses the start
// with the label and the reason, before a socket is taken: the broker never
// starts on the transport that sends nothing with a log that no key is on
// file. A leftover temporary file beside it is no label and is not read.
func TestBadKeyFileRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		spoil func(t *testing.T, dir string)
		want  string
	}{
		"readable by its group": {func(t *testing.T, dir string) { writeKey(t, dir, "provider-a", "sk-test", 0o640) }, "mode 0640"},
		"readable by others":    {func(t *testing.T, dir string) { writeKey(t, dir, "provider-a", "sk-test", 0o604) }, "mode 0604"},
		"two links": {func(t *testing.T, dir string) {
			writeKey(t, dir, "provider-a", "sk-test", 0o600)
			if err := os.Link(filepath.Join(dir, "provider-a"), filepath.Join(dir, "second")); err != nil {
				t.Fatal(err)
			}
		}, "more than one link"},
		"a link": {func(t *testing.T, dir string) {
			target := filepath.Join(t.TempDir(), "key")
			if err := os.WriteFile(target, []byte("sk-test"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(dir, "provider-a")); err != nil {
				t.Fatal(err)
			}
		}, "key file: a link"},
		"a folder": {func(t *testing.T, dir string) {
			if err := os.Mkdir(filepath.Join(dir, "provider-a"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, "not a regular file"},
		"empty":           {func(t *testing.T, dir string) { writeKey(t, dir, "provider-a", "", 0o600) }, "credstore: the key is not"},
		"too long":        {func(t *testing.T, dir string) { writeKey(t, dir, "provider-a", strings.Repeat("k", 4097), 0o600) }, "credstore: the key is not"},
		"a newline in it": {func(t *testing.T, dir string) { writeKey(t, dir, "provider-a", "sk-test\n", 0o600) }, "credstore: the key is not"},
		"beside a good one": {func(t *testing.T, dir string) {
			writeKey(t, dir, "aaa", "sk-good", 0o600)
			writeKey(t, dir, "provider-a", "sk test", 0o600)
		}, "credstore: the key is not"},
	} {
		t.Run(name, func(t *testing.T) {
			l := layoutIn(t)
			h := goodHost(t, l)
			startWitness(t, l, h)
			dir := filepath.Join(l.RenderStateDir, "credentials")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			writeKey(t, dir, "leftover.new", "x y", 0o644)
			c.spoil(t, dir)
			code, out := runRefused(t, h, l)
			if code != 1 || !strings.Contains(out, "refused: the credential store in "+l.RenderStateDir+": the key under provider-a: ") ||
				!strings.Contains(out, c.want) {
				t.Fatalf("exit %d, want 1 with %q:\n%s", code, c.want, out)
			}
			if h.taken() || strings.Contains(out, "no provider key") {
				t.Fatalf("a refused key file took the gate or chose a transport:\n%s", out)
			}
			for _, key := range []string{"sk-test", "sk test", "sk-good"} {
				if strings.Contains(out, key) {
					t.Fatalf("the refusal shows a key:\n%s", out)
				}
			}
		})
	}
}

// writeKey writes a key file with the text and mode in the credentials
// folder dir.
func writeKey(t *testing.T, dir, label, text string, mode os.FileMode) {
	t.Helper()
	path := filepath.Join(dir, label)
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// Without its witness the broker stays down: on its first start it cannot
// make the witness's first document, and on a later start its startup cannot
// read the witness. It serves nothing either way.
func TestMissingWitnessKeepsBrokerDown(t *testing.T) {
	t.Run("first start", func(t *testing.T) {
		l := layoutIn(t)
		h := goodHost(t, l)
		code, out := runOnce(t, h, l)
		if code != 1 || !strings.Contains(out, "the witness: witnessd: connect to the witness") {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		if h.taken() {
			t.Fatal("a broker without its witness took the gate socket")
		}
		s, err := diskstore.OpenStore(l.RenderStateDir)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if _, err := s.LoadStore(); !errors.Is(err, diskstore.ErrEmpty) {
			t.Fatalf("a broker without its witness wrote a store: %v", err)
		}
	})
	t.Run("later start", func(t *testing.T) {
		l := layoutIn(t)
		h := goodHost(t, l)
		stop := startWitness(t, l, h)
		b := start(t, h, l, options{})
		b.serving(t)
		if code := b.stop(t); code != 0 {
			t.Fatalf("exit %d:\n%s", code, b.stderr.String())
		}
		stop()
		code, out := runOnce(t, h, l)
		if code != 1 || !strings.Contains(out, "refused: local witness anchor check") ||
			!strings.Contains(out, "connect to the witness") {
			t.Fatalf("exit %d:\n%s", code, out)
		}
	})
}

// Capture both domains, including the journal that records every generation.
func stateFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	tree := os.DirFS(dir)
	err := fs.WalkDir(tree, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			files[path+"/"] = ""
			return nil
		}
		data, err := fs.ReadFile(tree, path)
		files[path] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestMissingWitnessAnchorWithStoreRefuses(t *testing.T) {
	l := layoutIn(t)
	h := goodHost(t, l)
	key, _, err := hostkey.LoadOrCreate(l.RenderStateDir)
	if err != nil {
		t.Fatal(err)
	}
	domains, err := rbvector.NewDomains(vectorCase(t, "01-valid-request.json").Config)
	if err != nil {
		t.Fatal(err)
	}
	w, err := witnessd.Open(l.RenderWitnessStateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.Genesis(0, domains.Witness.Bytes(), key.Public()); err != nil {
		t.Fatal(err)
	}
	s, err := diskstore.OpenStore(l.RenderStateDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveStore(domains.Store.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// A refused open must leave even an interrupted store write in place.
	if err := os.WriteFile(filepath.Join(l.RenderStateDir, "store", ".tmp-interrupted"), []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, keyState := range []string{"key present", "key missing"} {
		t.Run(keyState, func(t *testing.T) {
			if keyState == "key missing" {
				if err := os.Remove(filepath.Join(l.RenderStateDir, hostkey.KeyFile)); err != nil {
					t.Fatal(err)
				}
			}
			store := stateFiles(t, l.RenderStateDir)
			witness := stateFiles(t, l.RenderWitnessStateDir)
			code, out := runRefused(t, h, l)
			const want = "ataniq-render: refused: the witness anchor is missing while the store holds state; the owner decides what follows\n"
			if code != 1 || out != want {
				t.Errorf("exit %d, output %q, want exit 1 and %q", code, out, want)
			}
			if !maps.Equal(store, stateFiles(t, l.RenderStateDir)) || !maps.Equal(witness, stateFiles(t, l.RenderWitnessStateDir)) {
				t.Error("the refused start changed state")
			}
		})
	}
}

// The instance key is made only for a new broker. A broker whose key file
// is missing while its store or its witness holds state is refused before
// it serves, makes no key and prints no pin text: it never starts under a
// new identity that Qargi has not pinned. A first start without its witness
// makes no key either, since it cannot tell the witness is empty.
func TestMissingKeyWithStateRefuses(t *testing.T) {
	keyPath := func(l hostlayout.Layout) string { return filepath.Join(l.RenderStateDir, hostkey.KeyFile) }
	// started makes a broker with state and stops it.
	started := func(t *testing.T) (hostlayout.Layout, *fakeHost) {
		t.Helper()
		l := layoutIn(t)
		h := goodHost(t, l)
		startWitness(t, l, h)
		b := start(t, h, l, options{})
		b.serving(t)
		if code := b.stop(t); code != 0 {
			t.Fatalf("exit %d:\n%s", code, b.stderr.String())
		}
		return l, h
	}
	noKey := func(t *testing.T, l hostlayout.Layout, out string) {
		t.Helper()
		if _, err := os.Lstat(keyPath(l)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a refused start made a key: %v", err)
		}
		if strings.Contains(out, "broker_key_id") || strings.Contains(out, "generation") {
			t.Errorf("a refused start printed the pin text or ran the startup:\n%s", out)
		}
	}
	t.Run("the store holds state", func(t *testing.T) {
		l, h := started(t)
		if err := os.Remove(keyPath(l)); err != nil {
			t.Fatal(err)
		}
		h.gateTaken = false
		code, out := runRefused(t, h, l)
		if code != 1 || !strings.Contains(out, "refused: the instance key is missing while the store holds state; the owner restores it") {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		noKey(t, l, out)
		if h.taken() {
			t.Error("a refused start took the gate socket")
		}
	})
	t.Run("the witness holds state", func(t *testing.T) {
		l, h := started(t)
		if err := os.Remove(keyPath(l)); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(filepath.Join(l.RenderStateDir, "store")); err != nil {
			t.Fatal(err)
		}
		code, out := runRefused(t, h, l)
		if code != 1 || !strings.Contains(out, "refused: the instance key is missing while the witness holds state; the owner restores it") {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		noKey(t, l, out)
	})
	t.Run("no witness on a first start", func(t *testing.T) {
		l := layoutIn(t)
		h := goodHost(t, l)
		code, out := runRefused(t, h, l)
		if code != 1 || !strings.Contains(out, "the witness: witnessd: connect to the witness") {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		noKey(t, l, out)
	})
	t.Run("the key on file is kept", func(t *testing.T) {
		l, h := started(t)
		before, err := os.ReadFile(keyPath(l))
		if err != nil {
			t.Fatal(err)
		}
		b := start(t, h, l, options{})
		b.serving(t)
		if code := b.stop(t); code != 0 {
			t.Fatalf("exit %d:\n%s", code, b.stderr.String())
		}
		after, err := os.ReadFile(keyPath(l))
		if err != nil || !bytes.Equal(before, after) || strings.Contains(b.stderr.String(), "broker_key_id") {
			t.Fatalf("the key changed or its pin text was printed again: %v\n%s", err, b.stderr.String())
		}
	})
}

// The broker refuses root, any account but its own and a witness account
// that is root, before it makes or opens anything in its state folder.
func TestRefusesAccounts(t *testing.T) {
	for name, c := range map[string]struct {
		change func(h *fakeHost, l hostlayout.Layout)
		code   int
		want   string
	}{
		"wrong use":       {change: nil, code: 2, want: "usage"},
		"root":            {change: func(h *fakeHost, _ hostlayout.Layout) { h.euid = 0 }, code: 1, want: "never runs as root"},
		"another account": {change: func(h *fakeHost, _ hostlayout.Layout) { h.euid++ }, code: 1, want: "not the broker's account"},
		"no broker user":  {change: func(h *fakeHost, l hostlayout.Layout) { delete(h.users, l.RenderUser) }, code: 1, want: "the broker's account"},
		"no witness user": {change: func(h *fakeHost, l hostlayout.Layout) { delete(h.users, l.RenderWitnessUser) }, code: 1, want: "the witness's account"},
		"root witness":    {change: func(h *fakeHost, l hostlayout.Layout) { h.users[l.RenderWitnessUser] = 0 }, code: 1, want: "is root or the broker's own"},
		"witness is self": {change: func(h *fakeHost, l hostlayout.Layout) { h.users[l.RenderWitnessUser] = uint32(h.euid) }, code: 1, want: "is root or the broker's own"},
		"no gate group":   {change: func(h *fakeHost, l hostlayout.Layout) { delete(h.groups, l.RenderGateGroup) }, code: 1, want: "the gate group"},
	} {
		t.Run(name, func(t *testing.T) {
			l := layoutIn(t)
			h := goodHost(t, l)
			args := []string{"serve"}
			if c.change == nil {
				args = []string{"serve", "now"}
			} else {
				c.change(h, l)
			}
			var out safeBuffer
			code := run(context.Background(), args, &out, h, l, options{})
			if code != c.code || !strings.Contains(out.String(), c.want) {
				t.Fatalf("exit %d: %s", code, out.String())
			}
			if entries, _ := os.ReadDir(l.RenderStateDir); len(entries) != 0 {
				t.Fatalf("a refused start wrote %v", entries)
			}
		})
	}
}

// The store's owner_pin must be the signers file's: a broker whose signers
// file names another key than its configuration stays down.
func TestOwnerPinMismatchRefuses(t *testing.T) {
	l := layoutIn(t)
	h := goodHost(t, l)
	startWitness(t, l, h)
	b := start(t, h, l, options{})
	b.serving(t)
	if code := b.stop(t); code != 0 {
		t.Fatalf("exit %d:\n%s", code, b.stderr.String())
	}
	h.pin = ownerPin(t, "owner@test.invalid")
	code, out := runOnce(t, h, l)
	if code != 1 || !strings.Contains(out, "refused: the operator configuration's owner_pin is not the pin of "+l.RenderSignersPath) {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if strings.Count(out, "generation") != 0 {
		t.Fatalf("a refused pin ran the startup:\n%s", out)
	}
}

// An empty store beside a witness that holds a broker's state is refused,
// never replaced by a new broker's first store.
func TestLostStoreRefuses(t *testing.T) {
	l := layoutIn(t)
	h := goodHost(t, l)
	startWitness(t, l, h)
	b := start(t, h, l, options{})
	b.serving(t)
	if code := b.stop(t); code != 0 {
		t.Fatalf("exit %d:\n%s", code, b.stderr.String())
	}
	if err := os.RemoveAll(filepath.Join(l.RenderStateDir, "store")); err != nil {
		t.Fatal(err)
	}
	code, out := runOnce(t, h, l)
	if code != 1 || !strings.Contains(out, "refused: the store is empty but the witness holds a broker's state") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

// A start that stopped between the witness's first document and the first
// store finishes on the next start: the witness holds exactly the first
// document, so only the store is saved. That start had made the instance key
// before it saved anything, as every first start does.
func TestFirstStartResumes(t *testing.T) {
	t.Run("anchor present", func(t *testing.T) { firstStartResumes(t, false) })
	t.Run("anchor removed", func(t *testing.T) { firstStartResumes(t, true) })
}

func firstStartResumes(t *testing.T, removeAnchor bool) {
	l := layoutIn(t)
	h := goodHost(t, l)
	startWitness(t, l, h)
	key, created, err := hostkey.LoadOrCreate(l.RenderStateDir)
	if err != nil || !created {
		t.Fatalf("the first start's key: created %v, %v", created, err)
	}
	anchor, err := witnessd.OpenAnchor(l.RenderStateDir)
	if err != nil {
		t.Fatal(err)
	}
	c, err := witnessd.NewClient(witnessd.ClientConfig{Socket: witnessd.SocketPath(l.RenderWitnessSocketDir),
		WitnessUID: uint32(os.Geteuid()), Anchor: anchor, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	s, err := diskstore.OpenStore(l.RenderStateDir)
	if err != nil {
		t.Fatal(err)
	}
	// The first document only: a store that never saved.
	if _, err := openDomains(s, &witnessOnly{c}, key.Public(), h.pin, func(string, ...any) {}); !errors.Is(err, errStopped) {
		t.Fatalf("openDomains = %v", err)
	}
	s.Close()
	if removeAnchor {
		if err := os.Remove(filepath.Join(l.RenderStateDir, witnessd.AnchorName)); err != nil {
			t.Fatal(err)
		}
	}
	b := start(t, h, l, options{})
	b.serving(t)
	if code := b.stop(t); code != 0 {
		t.Fatalf("exit %d:\n%s", code, b.stderr.String())
	}
	if out := b.stderr.String(); !strings.Contains(out, "made the first store") || !strings.Contains(out, "started at generation 2") {
		t.Fatalf("the resumed start:\n%s", out)
	}
}

var errStopped = errors.New("stopped after the witness's first document")

// witnessOnly saves the witness's first document and then stops the first
// start, as a crash between the two saves would (openDomains saves the
// store only after the witness answered).
type witnessOnly struct{ c *witnessd.Client }

func (w *witnessOnly) LoadWitness() ([]byte, error) { return w.c.LoadWitness() }
func (w *witnessOnly) SaveWitness(wire []byte, ev rbstate.Evidence) error {
	if err := w.c.SaveWitness(wire, ev); err != nil {
		return err
	}
	return errStopped
}

// The gate peers file is read before a socket is taken: a refused file, or a
// peer whose account is unknown, root or the broker's own, refuses the start.
func TestGatePeersRefuseTheStart(t *testing.T) {
	for name, c := range map[string]struct {
		peers  string
		change func(h *fakeHost)
		want   string
	}{
		"unknown member": {peers: strings.Replace(peersFile, `"below": false`, `"below": false, "extra": 1`, 1), want: `unknown member "extra"`},
		"unknown user":   {change: func(h *fakeHost) { delete(h.users, gateUser) }, want: "the account qargi-gate"},
		"own user":       {change: func(h *fakeHost) { h.users[gateUser] = uint32(h.euid) }, want: "the broker's own user"},
		"root user":      {change: func(h *fakeHost) { h.users[gateUser] = 0 }, want: "a gate peer is root"},
	} {
		t.Run(name, func(t *testing.T) {
			l := layoutIn(t)
			h := goodHost(t, l)
			startWitness(t, l, h)
			if c.peers != "" {
				writePeers(t, l.RenderGatePeersPath, c.peers)
			}
			if c.change != nil {
				c.change(h)
			}
			code, out := runOnce(t, h, l)
			if code != 1 || !strings.Contains(out, c.want) {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			if strings.Contains(out, "generation") {
				t.Fatalf("a refused gate peers file reached the startup:\n%s", out)
			}
		})
	}
}

// A refused gate socket or a refused operator socket refuses the start.
func TestSocketsRefuseTheStart(t *testing.T) {
	for name, change := range map[string]func(h *fakeHost){
		"no gate socket":  func(h *fakeHost) { h.gateErr = errors.New("ipc: LISTEN_PID is not set") },
		"operator socket": func(h *fakeHost) { h.operator = errors.New("ipc: /run/x/operator.sock has mode 0660, not 0600") },
	} {
		t.Run(name, func(t *testing.T) {
			l := layoutIn(t)
			h := goodHost(t, l)
			startWitness(t, l, h)
			change(h)
			code, out := runOnce(t, h, l)
			if code != 1 || strings.Contains(out, "generation") {
				t.Fatalf("exit %d:\n%s", code, out)
			}
		})
	}
}

// At a stop the broker stops accepting and closes a connection still waiting
// for its request after the grace period, without waiting for its idle limit.
func TestStopAbandonsIdleConnection(t *testing.T) {
	l := layoutIn(t)
	h := goodHost(t, l)
	startWitness(t, l, h)
	b := start(t, h, l, options{Grace: 100 * time.Millisecond})
	b.serving(t)
	c, err := net.Dial("unix", gateSocket(l))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	readReply(t, c)
	began := time.Now()
	if code := b.stop(t); code != 0 {
		t.Fatalf("exit %d:\n%s", code, b.stderr.String())
	}
	if d := time.Since(began); d > 5*time.Second {
		t.Fatalf("the stop took %v", d)
	}
	if _, err := net.Dial("unix", gateSocket(l)); err == nil {
		t.Fatal("the gate socket still accepts after the stop")
	}
}

// The gate socket's name is the ListenStream= of the broker's socket unit
// that install.sh renders for this build's layout.
func TestGateSocketMatchesUnit(t *testing.T) {
	l := hostlayout.Current()
	mode := "release"
	if hostlayout.Mode == "devlaunch" {
		mode = "dev"
	}
	unit := filepath.Join("..", "..", "deploy", "ai-host", "svc-users", "install-self-test", "golden", mode, "etc", "systemd", "system", l.RenderSocketUnit)
	text, err := os.ReadFile(unit)
	if err != nil {
		t.Fatal(err)
	}
	want := "ListenStream=" + l.RenderSocketDir + "/" + gateSocketName + "\n"
	if !strings.Contains(string(text), want) {
		t.Fatalf("%s does not hold %q:\n%s", unit, want, text)
	}
	if !strings.Contains(string(text), "FileDescriptorName="+ipc.GateFDName+"\n") {
		t.Fatalf("%s does not name the descriptor %s", unit, ipc.GateFDName)
	}
}

// The broker asks for the operator socket at operator.sock in the layout's
// RenderOperatorSocketDir and serves it beside the gate when one is passed
// in.
func TestOperatorSocketServed(t *testing.T) {
	l := layoutIn(t)
	h := goodHost(t, l)
	h.operatorDir = shortDir(t, "ro")
	startWitness(t, l, h)
	b := start(t, h, l, options{Grace: 100 * time.Millisecond})
	b.serving(t)
	h.mu.Lock()
	asked := h.opPath
	h.mu.Unlock()
	if want := l.RenderOperatorSocketDir + "/" + operatorSocketName; asked != want {
		t.Errorf("the broker asked for the operator socket at %q, want %q", asked, want)
	}
	c, err := net.Dial("unix", filepath.Join(h.operatorDir, operatorSocketName))
	if err != nil {
		t.Fatalf("the operator socket does not accept: %v", err)
	}
	c.Close()
	if code := b.stop(t); code != 0 {
		t.Fatalf("exit %d:\n%s", code, b.stderr.String())
	}
	if strings.Contains(b.stderr.String(), "the operator socket is absent") {
		t.Errorf("the broker says the operator socket is absent:\n%s", b.stderr.String())
	}
}

// The operator socket's name and folder are the ListenStream= of the
// operator socket unit that install.sh renders for this build's layout, its
// descriptor name is ipc's, and its service is the broker's unit.
func TestOperatorSocketMatchesUnit(t *testing.T) {
	l := hostlayout.Current()
	mode := "release"
	if hostlayout.Mode == "devlaunch" {
		mode = "dev"
	}
	unit := filepath.Join("..", "..", "deploy", "ai-host", "svc-users", "install-self-test", "golden", mode, "etc", "systemd", "system", l.RenderOperatorSocketUnit)
	text, err := os.ReadFile(unit)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ListenStream=" + l.RenderOperatorSocketDir + "/" + operatorSocketName, "FileDescriptorName=" + ipc.OperatorFDName,
		"Service=" + l.RenderUnit, "SocketUser=root", "SocketGroup=root", "SocketMode=0600"} {
		if !strings.Contains(string(text), want+"\n") {
			t.Errorf("%s does not hold %q:\n%s", unit, want, text)
		}
	}
}

// vectorDir holds the vector cases and their pack directories.
const vectorDir = "../../internal/renderbroker/testdata/render-broker/vectors/flux-3-1"

// vectorCase parses the vector case in vectorDir named name.
func vectorCase(t *testing.T, name string) *rbvector.Case {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(vectorDir, name))
	if err != nil {
		t.Fatal(err)
	}
	c, err := rbvector.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// memDomains holds a broker's two durable domains in memory, and passes
// every crash boundary.
type memDomains struct {
	store, witness []byte
	evidence       rbstate.Evidence
}

func (m *memDomains) LoadStore() ([]byte, error)   { return bytes.Clone(m.store), nil }
func (m *memDomains) SaveStore(wire []byte) error  { m.store = bytes.Clone(wire); return nil }
func (m *memDomains) LoadWitness() ([]byte, error) { return bytes.Clone(m.witness), nil }
func (m *memDomains) SaveWitness(wire []byte, ev rbstate.Evidence) error {
	m.witness = bytes.Clone(wire)
	m.evidence = ev
	return nil
}
func (m *memDomains) Checkpoint(string) {}

// eventClock is the time of the vector event being run.
type eventClock struct{ now string }

func (c *eventClock) Now() string { return c.now }

// The service's transport is a key holder, so admission asks it whether a key
// is on file. Before, the late-set transport the service hands the core
// forwarded the send alone: the core took it for one that holds every key,
// admitted every launch and only the send found no key. With no key file in
// the credential store, the transport the service selects and wraps holds no
// key, and a launch the vector admits with a key on file is refused at
// admission: CREDENTIAL_POLICY, nothing reserved or sent.
func TestNoKeyFileRefusesAdmission(t *testing.T) {
	via := &lateTransport{}
	if via.HoldsKey("image-prepaid") {
		t.Fatal("the late transport holds a key before its transport is set")
	}
	if _, err := via.Send(rbstate.Request{Op: "submit"}); !errors.Is(err, rbstate.ErrNotSent) {
		t.Fatalf("a send before the transport is set: %v", err)
	}

	c := vectorCase(t, "01-valid-request.json")
	d, err := rbvector.NewDomains(c.Config)
	if err != nil {
		t.Fatal(err)
	}
	mem := &memDomains{store: d.Store.Bytes(), witness: d.Witness.Bytes()}
	packs := map[string]fs.FS{}
	for _, dir := range c.PackDirs {
		packs[dir] = os.DirFS(filepath.Join(vectorDir, dir))
	}
	clock := &eventClock{}
	b := rbstate.New(rbstate.Deps{Store: mem, Witness: mem, Clock: clock, Signer: rbvector.VectorSigner(),
		Boundary: mem, Packs: packs, Transport: via})

	// The transport the service selects over an empty credential store.
	state := t.TempDir()
	if err := os.Chmod(state, 0o700); err != nil {
		t.Fatal(err)
	}
	creds, err := credstore.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	defer creds.Close()
	packsDir := filepath.Join(t.TempDir(), "render-packs")
	if err := os.Mkdir(packsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(packsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	registry, err := packfs.Options{Owner: uint32(os.Geteuid())}.LoadRegistry(packsDir)
	if err != nil {
		t.Fatal(err)
	}
	if via.t, err = selectTransport(b, registry, creds, func(string, ...any) {}); err != nil {
		t.Fatal(err)
	}
	if _, ok := via.t.(noCredential); !ok {
		t.Fatalf("the transport over an empty store is %T", via.t)
	}

	var launched *rbstate.Answer
	for _, e := range c.Events {
		clock.now = e.Now
		record, _ := e.Params["record"].(rbvector.Object)
		switch e.Kind {
		case "qualify":
			if a := b.Qualify(mustJSON(t, record)); a.Kind != "qualified" {
				t.Fatalf("qualify answered %s %v", a.Kind, a.Err)
			}
		case "register":
			if a := b.Register(mustJSON(t, record)); a.Kind != "ack" {
				t.Fatalf("register answered %s %v", a.Kind, a.Err)
			}
		case "launch":
			deferred, _ := e.Params["defer"].(bool)
			a := b.Launch(mustJSON(t, record), deferred)
			launched = &a
		}
		if launched != nil {
			break
		}
	}
	if launched == nil {
		t.Fatal("the vector launches nothing")
	}
	a := *launched
	if a.Kind != "receipt" || a.Code == nil || *a.Code != rbrecord.CredentialPolicy || len(a.Receipts) != 1 {
		t.Fatalf("the launch answered %s %v (%v)", a.Kind, a.Code, a.Err)
	}
	receipt, err := rbjson.Parse(a.Receipts[0])
	if err != nil {
		t.Fatal(err)
	}
	usage, _ := receipt["usage"].(map[string]any)
	if receipt["status"] != "unsupported" || usage["source"] != "none" || receipt["key_label"] != nil {
		t.Fatalf("the refusal is not one before admission: status %v, usage %v, key label %v",
			receipt["status"], usage["source"], receipt["key_label"])
	}
}

func TestServeRefusesActivationHashBeforeState(t *testing.T) {
	l := layoutIn(t)
	h := &fakeHost{selfImage: "witness"} // The other signed executable.
	var stderr bytes.Buffer
	code := run(context.Background(), []string{"serve"}, &stderr, h, l, options{})
	if code != 1 || stderr.String() != "activation: hash mismatch\nataniq-render: refused: activation-render-hash\n" {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	entries, err := os.ReadDir(l.RenderStateDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("state after refusal: %v, %v", entries, err)
	}
}
