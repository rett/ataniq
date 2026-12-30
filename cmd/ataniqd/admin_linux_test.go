package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leaddaemon"
	"ataniq/internal/peercred"
	"ataniq/internal/qr"
)

// The tests of root's admin commands (admin_linux.go and admin_qr_linux.go).
// They set the package's admin seams and restore them, and do not run in
// parallel: the daemon is a fake that speaks the admin wire on net.Pipe, the
// hello's credentials those the test says. Every top-level name here but
// TestN4 starts with adm.

const (
	admAuthority = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	admDaemonUID = 4300
	admOrigin    = "https://seat.example.invalid"
	admCode      = "K7QX2M9PZR4TB8WN"
)

// admDaemon is a fake daemon: it sends the hello, reads one request, records
// it and answers what reply gives for its operation.
type admDaemon struct {
	mu    sync.Mutex
	reqs  []admReq
	reply map[leaddaemon.AdminOp]func() (byte, any)
}

// admReq is one request the fake daemon read.
type admReq struct {
	op  leaddaemon.AdminOp
	raw []byte
}

type admRefusal struct {
	Code string `json:"code"`
}

func (d *admDaemon) serve(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write(leaddaemon.AdminHello()); err != nil {
		return
	}
	f, err := frame.Read(c, frame.MaxFrame)
	if err != nil {
		return
	}
	var op leaddaemon.AdminOp
	for _, o := range leaddaemon.AdminOps() {
		if k, _ := leaddaemon.AdminOpKind(o); k == f.Kind {
			op = o
		}
	}
	raw := append([]byte{f.Kind}, f.Body...)
	d.mu.Lock()
	d.reqs = append(d.reqs, admReq{op, raw})
	fn := d.reply[op]
	d.mu.Unlock()
	kind, body := leaddaemon.AdminKindOK, any(leaddaemon.AdminEmpty{})
	if fn != nil {
		kind, body = fn()
	}
	frame.WriteValue(c, kind, body, frame.MaxLarge)
}

func (d *admDaemon) requests() []admReq {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]admReq(nil), d.reqs...)
}

func (d *admDaemon) ops() []leaddaemon.AdminOp {
	var out []leaddaemon.AdminOp
	for _, r := range d.requests() {
		out = append(out, r.op)
	}
	return out
}

func admRefuse(word string) func() (byte, any) {
	return func() (byte, any) { return leaddaemon.AdminKindRefused, admRefusal{Code: word} }
}

func admOK(v any) func() (byte, any) {
	return func() (byte, any) { return leaddaemon.AdminKindOK, v }
}

// admWorld is the admin seams of one test and what they saw.
type admWorld struct {
	daemon   *admDaemon
	dials    []string
	checks   []string
	sleeps   int
	reads    int
	checkErr error
	dialErr  error
	// helloUID is the UID the hello's credentials name; noCreds says they
	// are missing.
	helloUID uint32
	noCreds  bool
	cfg      *managedConfig
	euid     int
	input    string
}

// admSetup sets the seams for the test and restores them after it.
func admSetup(t *testing.T) *admWorld {
	t.Helper()
	w := &admWorld{
		daemon:   &admDaemon{reply: map[leaddaemon.AdminOp]func() (byte, any){}},
		helloUID: admDaemonUID,
		cfg: &managedConfig{
			Version: 1, DaemonUID: admDaemonUID, Instance: activation.Instance{Authority: admAuthority},
			SeatGate: &managedSeatGate{Origin: admOrigin},
		},
	}
	saved := []func(){}
	in, sleep, dial, check, hello, now := adminInput, adminSleep, adminDial, adminCheckPath, adminReadHello, adminNow
	saved = append(saved, func() {
		adminInput, adminSleep, adminDial, adminCheckPath, adminReadHello, adminNow = in, sleep, dial, check, hello, now
	})
	t.Cleanup(func() {
		for _, f := range saved {
			f()
		}
	})
	adminSleep = func(time.Duration) { w.sleeps++ }
	adminDial = func(_ context.Context, path string) (net.Conn, error) {
		w.dials = append(w.dials, path)
		if w.dialErr != nil {
			return nil, w.dialErr
		}
		srv, cli := net.Pipe()
		go w.daemon.serve(srv)
		return cli, nil
	}
	adminCheckPath = func(path string) error {
		w.checks = append(w.checks, path)
		return w.checkErr
	}
	adminReadHello = func(c net.Conn, n int) ([]byte, peercred.Sender, error) {
		b := make([]byte, n)
		if _, err := io.ReadFull(c, b); err != nil {
			return nil, peercred.Sender{}, err
		}
		if w.noCreds {
			return nil, peercred.Sender{}, peercred.ErrNoSenderCredentials
		}
		return b, peercred.Sender{PID: 77, UID: w.helloUID}, nil
	}
	adminNow = func() time.Time { return time.Date(2026, 11, 28, 10, 40, 0, 0, time.UTC) }
	w.daemon.reply[leaddaemon.AdminBreakGlassList] = admOK(leaddaemon.AdminList{Conns: []leaddaemon.AdminConn{}})
	return w
}

// run runs ataniqd admin with args as the world says.
func (w *admWorld) run(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	adminInput = strings.NewReader(w.input)
	ta := newTestApp(t, nil)
	ta.geteuid = func() int { return w.euid }
	ta.readManagedConfig = func(string) (managedConfig, error) {
		w.reads++
		if w.cfg == nil {
			return managedConfig{}, errors.New("managed config: absent")
		}
		return *w.cfg, nil
	}
	code = ta.run(append([]string{"admin"}, args...))
	return code, ta.out.String(), ta.err.String()
}

// admCommands are one command line of each admin command.
var admCommands = [][]string{
	{"break-glass", "list"},
	{"break-glass", "open", "--conn", "0123456789abcdef", "--lead", "tools", "--minutes", "5", "--ops", "stop"},
	{"pair"},
	{"desk", "unlock", "--desk", "ataniq-desk-owner"},
	{"desk", "brake-off", "--desk", "ataniq-desk-owner"},
}

func admSkipTagged(t *testing.T) {
	t.Helper()
	if len(managedRefusingTags()) > 0 {
		t.Skip("a tagged build refuses every admin command; AdminOnlyInManagedMode holds it")
	}
}

var admWords = []string{"acorn", "bridge", "cedar", "delta", "ember", "falcon", "garden", "harbor"}

// admPairing makes the fake daemon answer a pairing: the code, then waiting
// twice, then pending with the words.
func admPairing(w *admWorld) {
	w.daemon.reply[leaddaemon.AdminPairCode] = admOK(leaddaemon.AdminPairCodeResult{Code: admCode, ExpiresAt: "2026-11-28T10:50:00Z"})
	n := 0
	w.daemon.reply[leaddaemon.AdminPairStatus] = func() (byte, any) {
		n++
		if n <= 2 {
			return leaddaemon.AdminKindOK, leaddaemon.AdminPairState{Phase: leaddaemon.AdminPhaseWaiting, ExpiresAt: "2026-11-28T10:50:00Z"}
		}
		return leaddaemon.AdminKindOK, leaddaemon.AdminPairState{Phase: leaddaemon.AdminPhasePending, Words: admWords,
			PendingID: "00112233445566778899aabbccddeeff", ExpiresAt: "2026-11-28T11:00:00Z", Kind: "vault-passkey", BackupEligible: true, BackupState: true}
	}
	w.daemon.reply[leaddaemon.AdminPairConfirm] = admOK(leaddaemon.AdminPaired{ID: "cred-1", Words: strings.Join(admWords, " "), Kind: "vault-passkey"})
}

func TestN4(t *testing.T) {
	t.Run("AdminOnlyInManagedMode", func(t *testing.T) {
		if tags := managedRefusingTags(); len(tags) > 0 {
			for _, args := range admCommands {
				w := admSetup(t)
				code, out, errText := w.run(t, args...)
				if code != 2 || w.reads != 0 || len(w.dials) != 0 || len(w.checks) != 0 || out != "" ||
					!strings.Contains(errText, "never runs managed; nothing was read") {
					t.Fatalf("%v: exit %d, reads %d, dials %d: %q", args, code, w.reads, len(w.dials), errText)
				}
			}
			return
		}
		for _, args := range admCommands {
			w := admSetup(t)
			w.cfg = nil
			code, _, errText := w.run(t, args...)
			if code != 10 || len(w.dials) != 0 || len(w.checks) != 0 || w.reads != 1 ||
				!strings.Contains(errText, "the admin socket exists only on a managed host") {
				t.Fatalf("%v without a configuration: exit %d, dials %d: %q", args, code, len(w.dials), errText)
			}
			w = admSetup(t)
			w.checkErr = errors.New("not root's")
			if code, _, _ := w.run(t, args...); code != 10 || len(w.checks) != 1 || len(w.dials) != 0 {
				t.Fatalf("%v with a configuration: exit %d, checks %v", args, code, w.checks)
			}
		}
	})

	t.Run("AdminCmdRootOnly", func(t *testing.T) {
		admSkipTagged(t)
		for _, args := range admCommands {
			w := admSetup(t)
			w.euid = 1000
			code, out, errText := w.run(t, args...)
			if code != 10 || w.reads != 0 || len(w.checks) != 0 || len(w.dials) != 0 || out != "" ||
				errText != "ataniqd admin: run as root (sudo); nothing was read\n" {
				t.Fatalf("%v: exit %d, reads %d: %q", args, code, w.reads, errText)
			}
		}
	})

	t.Run("AdminCmdChecksSocket", func(t *testing.T) {
		admSkipTagged(t)
		want, err := hostlayout.Current().AdminSocket(admAuthority[:16])
		if err != nil {
			t.Fatal(err)
		}
		w := admSetup(t)
		if code, _, errText := w.run(t, "break-glass", "list"); code != 0 {
			t.Fatalf("list: %d %q", code, errText)
		}
		if len(w.checks) != 1 || w.checks[0] != want || len(w.dials) != 1 || w.dials[0] != want {
			t.Fatalf("checks %v dials %v, want %s", w.checks, w.dials, want)
		}
		if hostlayout.Mode == "release" && want != "/run/ataniq/0123456789abcdef/admin.sock" {
			t.Fatalf("release path %s", want)
		}

		w = admSetup(t)
		w.checkErr = errors.New("the admin socket is not owned by root")
		if code, _, errText := w.run(t, "break-glass", "list"); code != 10 || len(w.dials) != 0 || !strings.Contains(errText, "refused") {
			t.Fatalf("refused path: %d %q", code, errText)
		}

		// No socket at the path is exit 20 with the no-socket line, before
		// any dial; a socket that is there but refuses a connection too.
		w = admSetup(t)
		w.checkErr = &fs.PathError{Op: "lstat", Path: want, Err: syscall.ENOENT}
		code, _, errText := w.run(t, "break-glass", "list")
		if code != 20 || len(w.dials) != 0 || errText != "ataniqd admin: no admin socket (the managed daemon is down, or serves no admin socket)\n" {
			t.Fatalf("absent path: %d dials %d %q", code, len(w.dials), errText)
		}

		w = admSetup(t)
		w.dialErr = errors.New("connection refused")
		code, _, errText = w.run(t, "break-glass", "list")
		if code != 20 || errText != "ataniqd admin: no admin socket (the managed daemon is down, or serves no admin socket)\n" {
			t.Fatalf("dial failure: %d %q", code, errText)
		}

		for name, set := range map[string]func(*admWorld){
			"another uid":    func(w *admWorld) { w.helloUID = admDaemonUID + 1 },
			"root":           func(w *admWorld) { w.helloUID = 0 },
			"no credentials": func(w *admWorld) { w.noCreds = true },
		} {
			w := admSetup(t)
			set(w)
			if code, _, errText := w.run(t, "break-glass", "list"); code != 22 || !strings.Contains(errText, "protocol error") {
				t.Fatalf("%s: %d %q", name, code, errText)
			}
			if len(w.daemon.requests()) != 0 {
				t.Fatalf("%s: a request was sent", name)
			}
		}
	})

	t.Run("AdminCmdBreakGlassList", func(t *testing.T) {
		admSkipTagged(t)
		w := admSetup(t)
		w.daemon.reply[leaddaemon.AdminBreakGlassList] = admOK(leaddaemon.AdminList{SeatUp: true, Conns: []leaddaemon.AdminConn{
			{Conn: "00aa11bb22cc33dd", Principal: "desk:owner", Account: "ataniq-desk-owner", OpenedAt: "2026-11-28T10:40:00Z",
				Window: true, BreakGlass: true, Pending: false, Locked: false,
				Targets: []leaddaemon.AdminTarget{{Target: "tools", Launch: "L1"}, {Target: "web", Launch: "L2"}}},
			{Conn: "ffee", Principal: "desk:other", Account: "ataniq_desk_other", OpenedAt: "2026-11-28T10:41:00Z",
				Pending: true, Locked: true, Targets: []leaddaemon.AdminTarget{}},
		}})
		code, out, errText := w.run(t, "break-glass", "list")
		if code != 0 || errText != "" {
			t.Fatalf("exit %d %q", code, errText)
		}
		want := `conn 00aa11bb22cc33dd
  account: ataniq-desk-owner
  principal: desk:owner
  opened: 2026-11-28T10:40:00Z
  window: yes
  break-glass: yes
  pending: no
  locked: no
  lead tools at L1
  lead web at L2
conn ffee
  account: ataniq_desk_other
  principal: desk:other
  opened: 2026-11-28T10:41:00Z
  window: no
  break-glass: no
  pending: yes
  locked: yes
seat: up
`
		if out != want {
			t.Fatalf("stdout\n%s\nwant\n%s", out, want)
		}
		if reqs := w.daemon.requests(); len(reqs) != 1 || string(reqs[0].raw) != "\x10{}" {
			t.Fatalf("requests %q", reqs)
		}

		w = admSetup(t)
		w.daemon.reply[leaddaemon.AdminBreakGlassList] = admOK(leaddaemon.AdminList{Conns: []leaddaemon.AdminConn{}})
		if code, out, _ := w.run(t, "break-glass", "list"); code != 0 || out != "no live desk control connection\nseat: away\n" {
			t.Fatalf("empty: %d %q", code, out)
		}
	})

	t.Run("AdminCmdBreakGlassOpen", func(t *testing.T) {
		admSkipTagged(t)
		base := []string{"break-glass", "open", "--conn", "0123456789abcdef", "--lead", "tools"}
		for _, ops := range []string{"start", "stop,start", "start,stop", "send,start,interrupt"} {
			w := admSetup(t)
			code, _, errText := w.run(t, append(base, "--minutes", "5", "--ops", ops)...)
			if code != 2 || w.reads != 0 || len(w.dials) != 0 || errText != "ataniqd admin: break-glass never starts a lead\n" {
				t.Fatalf("--ops %s: %d reads %d %q", ops, code, w.reads, errText)
			}
		}
		for ops, line := range map[string]string{
			"send":           "ataniqd admin: --ops takes only stop: break-glass never sends to a lead or interrupts one\n",
			"interrupt":      "ataniqd admin: --ops takes only stop: break-glass never sends to a lead or interrupts one\n",
			"stop,send":      "ataniqd admin: --ops takes only stop: break-glass never sends to a lead or interrupts one\n",
			"interrupt,stop": "ataniqd admin: --ops takes only stop: break-glass never sends to a lead or interrupts one\n",
			"send,stop,send": "ataniqd admin: --ops takes only stop: break-glass never sends to a lead or interrupts one\n",
			"restart,send":   "ataniqd admin: --ops takes only stop: break-glass never sends to a lead or interrupts one\n",
			"restart":        "ataniqd admin: --ops takes only stop\n",
			"stop,stop":      "ataniqd admin: --ops takes only stop\n",
			"stop,":          "ataniqd admin: --ops takes only stop\n",
			"Stop":           "ataniqd admin: --ops takes only stop\n",
			"sends":          "ataniqd admin: --ops takes only stop\n",
		} {
			w := admSetup(t)
			code, _, errText := w.run(t, append(base, "--minutes", "5", "--ops", ops)...)
			first, _, _ := strings.Cut(errText, "\n")
			if code != 2 || w.reads != 0 || len(w.dials) != 0 || first+"\n" != line {
				t.Fatalf("--ops %s: %d reads %d %q", ops, code, w.reads, errText)
			}
		}
		for _, bad := range [][]string{
			{"--minutes", "0", "--ops", "stop"}, {"--minutes", "31", "--ops", "stop"}, {"--minutes", "05", "--ops", "stop"},
			{"--minutes", "+5", "--ops", "stop"}, {"--minutes", "", "--ops", "stop"}, {"--minutes", " 5", "--ops", "stop"},
			{"--minutes", "5"}, {"--minutes", "5", "--ops", "stop,"}, {"--minutes", "5", "--ops", "restart"},
			{"--minutes", "5", "--ops", "stop,stop"},
			{"--minutes", "5", "--ops", "stop", "--reason", " x"}, {"--minutes", "5", "--ops", "stop", "--reason", "a<b"},
			{"--minutes", "5", "--ops", "stop", "--reason", ""}, {"--minutes", "5", "--ops", "stop", "--reason", strings.Repeat("r", 257)},
			{"--minutes", "5", "--ops", "stop", "--leads", "tools"}, {"--minutes", "5", "--ops", "stop", "extra"},
		} {
			w := admSetup(t)
			if code, _, _ := w.run(t, append(base, bad...)...); code != 2 || w.reads != 0 || len(w.dials) != 0 {
				t.Fatalf("%v: exit %d reads %d", bad, code, w.reads)
			}
		}
		for _, bad := range [][]string{
			{"break-glass", "open", "--conn", "0123", "--lead", "tools", "--minutes", "5", "--ops", "stop"},
			{"break-glass", "open", "--conn", "0123456789abcdef", "--minutes", "5", "--ops", "stop"},
		} {
			w := admSetup(t)
			if code, _, _ := w.run(t, bad...); code != 2 || w.reads != 0 {
				t.Fatalf("%v: exit %d", bad, code)
			}
		}

		w := admSetup(t)
		w.daemon.reply[leaddaemon.AdminBreakGlassOpen] = admOK(leaddaemon.AdminOpened{
			Principal: "desk:owner", Account: "ataniq-desk-owner", Conn: "0123456789abcdef",
			ConnHash: "0123456789abcdef" + strings.Repeat("ab", 24), WindowEpoch: 7,
			Targets: []leaddaemon.AdminTarget{{Target: "tools", Launch: "L1"}, {Target: "a,b", Launch: "L9"}},
			Ops:     []string{"stop"}, OpenedAt: "2026-11-28T10:40:00Z", ClosesAt: "2026-11-28T10:47:00Z",
			Reason: "seat away", SeatUp: true, NoticeQueued: true,
		})
		code, out, errText := w.run(t, "break-glass", "open", "--conn", "0123456789abcdef", "--lead", "tools", "--lead", "a,b",
			"--minutes", "7", "--ops", "stop", "--reason", "seat away")
		if code != 0 || errText != "" {
			t.Fatalf("open: %d %q", code, errText)
		}
		reqs := w.daemon.requests()
		wantReq := "\x11" + `{"conn":"0123456789abcdef","minutes":7,"ops":["stop"],"reason":"seat away","targets":["tools","a,b"]}`
		if len(reqs) != 1 || string(reqs[0].raw) != wantReq {
			t.Fatalf("request %q, want %q", reqs, wantReq)
		}
		want := `principal: desk:owner
account: ataniq-desk-owner
conn: 0123456789abcdef
conn_hash: 0123456789abcdef` + strings.Repeat("ab", 24) + `
window_epoch: 7
lead: tools at L1
lead: a,b at L9
ops: stop
opened_at: 2026-11-28T10:40:00Z
closes_at: 2026-11-28T10:47:00Z
reason: seat away
seat_up: yes
notice queued for the seat
`
		if out != want {
			t.Fatalf("stdout\n%s\nwant\n%s", out, want)
		}
		// Without --reason the request carries "".
		w = admSetup(t)
		w.daemon.reply[leaddaemon.AdminBreakGlassOpen] = admRefuse(leaddaemon.AdminReasonNeeded)
		code, out, errText = w.run(t, "break-glass", "open", "--conn", "0123456789abcdef", "--lead", "tools", "--minutes", "30", "--ops", "stop")
		if code != 3 || out != "" || !strings.HasPrefix(errText, "ataniqd admin: refused: reason-needed\n") {
			t.Fatalf("reason-needed: %d %q", code, errText)
		}
		if reqs := w.daemon.requests(); len(reqs) != 1 || !strings.Contains(string(reqs[0].raw), `"minutes":30,"ops":["stop"],"reason":"",`) {
			t.Fatalf("request %q", reqs)
		}
		// The daemon's own stop-only refusal is explained.
		w = admSetup(t)
		w.daemon.reply[leaddaemon.AdminBreakGlassOpen] = admRefuse(leaddaemon.AdminStopOnly)
		code, out, errText = w.run(t, "break-glass", "open", "--conn", "0123456789abcdef", "--lead", "tools", "--minutes", "5", "--ops", "stop")
		if code != 3 || out != "" || errText != "ataniqd admin: refused: stop-only\nbreak-glass only stops a lead; it never sends to one or interrupts it\n" {
			t.Fatalf("stop-only: %d %q", code, errText)
		}
	})

	t.Run("AdminCmdPairQR", func(t *testing.T) {
		admSkipTagged(t)
		w := admSetup(t)
		admPairing(w)
		w.input = "no\n"
		code, out, errText := w.run(t, "pair")
		if code != 1 || !strings.Contains(errText, "rejected") {
			t.Fatalf("exit %d %q", code, errText)
		}
		address := admOrigin + "/pair/#" + admCode
		for _, text := range []string{out, errText} {
			for _, secret := range []string{admCode, address, "/pair/#", "seat.example.invalid"} {
				if strings.Contains(text, secret) {
					t.Fatalf("%q occurs as text", secret)
				}
			}
		}
		lines := strings.Split(out, "\n")
		end := -1
		for i, l := range lines {
			if strings.HasPrefix(l, "the code expires at ") {
				end = i
				break
			}
		}
		if end < 1 || lines[end] != "the code expires at 10:50:00 UTC" {
			t.Fatalf("no expiry line: %q", out)
		}
		code2, err := qr.Encode(address, qr.M)
		if err != nil {
			t.Fatal(err)
		}
		n := code2.Size() + 8
		if end != (n+1)/2 {
			t.Fatalf("%d drawn lines for %d modules", end, n)
		}
		for row, l := range lines[:end] {
			cells := []rune(l)
			if len(cells) != n {
				t.Fatalf("line %d has %d cells, want %d", row, len(cells), n)
			}
			for x, cell := range cells {
				var up, down bool
				switch cell {
				case '█':
					up, down = true, true
				case '▀':
					up = true
				case '▄':
					down = true
				case ' ':
				default:
					t.Fatalf("line %d cell %d is %q", row, x, cell)
				}
				for i, light := range []bool{up, down} {
					y := 2*row + i
					if y >= n {
						if light {
							t.Fatalf("a light cell below the drawing at %d,%d", x, y)
						}
						continue
					}
					if want := !code2.Module(x-4, y-4); light != want {
						t.Fatalf("module %d,%d: light %v, want %v", x-4, y-4, light, want)
					}
				}
			}
		}
		if w.sleeps != 2 {
			t.Fatalf("%d sleeps", w.sleeps)
		}
		for i, word := range admWords {
			if !strings.Contains(out, "\n"+string(rune('1'+i))+". "+word+"\n") {
				t.Fatalf("word %d missing: %q", i+1, out)
			}
		}
		if !strings.Contains(out, "Claimed, not proven: vault-passkey, synced\n") ||
			!strings.HasSuffix(out, "Type yes if every word matches the phone, no to reject:\n") {
			t.Fatalf("stdout %q", out)
		}

		w = admSetup(t)
		admPairing(w)
		w.cfg.SeatGate = nil
		if code, _, errText := w.run(t, "pair"); code != 10 || len(w.dials) != 0 || len(w.checks) != 0 || errText != "ataniqd admin: pairing origin not configured\n" {
			t.Fatalf("no origin: %d %q", code, errText)
		}
		w = admSetup(t)
		w.cfg.SeatGate.Origin = ""
		if code, _, _ := w.run(t, "pair"); code != 10 || len(w.dials) != 0 {
			t.Fatalf("empty origin: %d", code)
		}
	})

	t.Run("AdminCmdPairConfirmOnlyYes", func(t *testing.T) {
		admSkipTagged(t)
		count := func(ops []leaddaemon.AdminOp, op leaddaemon.AdminOp) int {
			n := 0
			for _, o := range ops {
				if o == op {
					n++
				}
			}
			return n
		}
		w := admSetup(t)
		admPairing(w)
		w.input = "yes\n"
		code, out, errText := w.run(t, "pair")
		if code != 0 || count(w.daemon.ops(), leaddaemon.AdminPairConfirm) != 1 || count(w.daemon.ops(), leaddaemon.AdminPairReject) != 0 {
			t.Fatalf("yes: %d %v %q", code, w.daemon.ops(), errText)
		}
		if !strings.HasSuffix(out, "paired: cred-1\nwords: "+strings.Join(admWords, " ")+"\n") {
			t.Fatalf("stdout %q", out)
		}
		if reqs := w.daemon.requests(); string(reqs[len(reqs)-1].raw) != "\x22"+`{"pending_id":"00112233445566778899aabbccddeeff"}` {
			t.Fatalf("confirm request %q", reqs[len(reqs)-1].raw)
		}

		w = admSetup(t)
		admPairing(w)
		w.input = "no\n"
		if code, _, _ := w.run(t, "pair"); code != 1 || count(w.daemon.ops(), leaddaemon.AdminPairReject) != 1 || count(w.daemon.ops(), leaddaemon.AdminPairConfirm) != 0 {
			t.Fatalf("no: %d %v", code, w.daemon.ops())
		}

		for _, input := range []string{"y\n", "YES\n", "\n", "", "yes", "yes \n", " yes\n", "no thanks\n"} {
			w := admSetup(t)
			admPairing(w)
			w.input = input
			code, _, errText := w.run(t, "pair")
			if code != 1 || count(w.daemon.ops(), leaddaemon.AdminPairConfirm) != 0 || count(w.daemon.ops(), leaddaemon.AdminPairReject) != 0 ||
				!strings.Contains(errText, "nothing confirmed; the credential stays pending until it expires") {
				t.Fatalf("input %q: %d %v %q", input, code, w.daemon.ops(), errText)
			}
		}

		w = admSetup(t)
		admPairing(w)
		w.input = "yes\n"
		w.daemon.reply[leaddaemon.AdminPairConfirm] = admRefuse(leaddaemon.AdminSeatConfirmNeeded)
		if code, _, errText := w.run(t, "pair"); code != 3 || !strings.HasPrefix(errText, "ataniqd admin: refused: seat-confirm-needed\n") {
			t.Fatalf("seat-confirm-needed at the confirm: %d %q", code, errText)
		}
		w = admSetup(t)
		admPairing(w)
		w.input = "yes\n"
		w.daemon.reply[leaddaemon.AdminPairConfirm] = admRefuse(leaddaemon.AdminOwnerRecovery)
		if code, _, errText := w.run(t, "pair"); code != 3 || !strings.Contains(errText, "The owner must recover the gate. Root cannot pair a replacement.") || strings.Contains(errText, "First pairing is closed") {
			t.Fatalf("owner recovery at confirmation: %d %q", code, errText)
		}
		w = admSetup(t)
		admPairing(w)
		w.input = "yes\n"
		w.daemon.reply[leaddaemon.AdminPairConfirm] = func() (byte, any) {
			return leaddaemon.AdminKindRefused, map[string]any{"code": leaddaemon.AdminOwnerRecovery, "credential_uncertain": true}
		}
		if code, _, errText := w.run(t, "pair"); code != 3 || !strings.Contains(errText, leaddaemon.FirstCredentialRecovery) {
			t.Fatalf("uncertain first credential: %d %q", code, errText)
		}
		w = admSetup(t)
		w.daemon.reply[leaddaemon.AdminPairCode] = admRefuse(leaddaemon.AdminSeatConfirmNeeded)
		if code, out, _ := w.run(t, "pair"); code != 3 || out != "" || len(w.daemon.requests()) != 1 {
			t.Fatalf("seat-confirm-needed at the code: %d %q", code, out)
		}
		// A code that runs out is not waited for past its end.
		w = admSetup(t)
		admPairing(w)
		w.daemon.reply[leaddaemon.AdminPairStatus] = admOK(leaddaemon.AdminPairState{Phase: leaddaemon.AdminPhaseExpired, ExpiresAt: "2026-11-28T10:50:00Z"})
		if code, _, errText := w.run(t, "pair"); code != 1 || !strings.Contains(errText, "the code expired; nothing was paired") {
			t.Fatalf("expired: %d %q", code, errText)
		}
	})

	t.Run("AdminCmdDesk", func(t *testing.T) {
		admSkipTagged(t)
		w := admSetup(t)
		code, out, _ := w.run(t, "desk", "unlock", "--desk", "ataniq-desk-owner")
		if code != 0 || out != "unlocked ataniq-desk-owner\n" {
			t.Fatalf("unlock: %d %q", code, out)
		}
		if reqs := w.daemon.requests(); len(reqs) != 1 || string(reqs[0].raw) != "\x30"+`{"account":"ataniq-desk-owner"}` {
			t.Fatalf("request %q", reqs)
		}
		w = admSetup(t)
		code, out, _ = w.run(t, "desk", "brake-off", "--desk", "ataniq_desk_other")
		if code != 0 || out != "brake off for ataniq_desk_other\n" {
			t.Fatalf("brake-off: %d %q", code, out)
		}
		if reqs := w.daemon.requests(); len(reqs) != 1 || string(reqs[0].raw) != "\x31"+`{"account":"ataniq_desk_other"}` {
			t.Fatalf("request %q", reqs)
		}
		w = admSetup(t)
		w.daemon.reply[leaddaemon.AdminDeskUnlock] = admRefuse(leaddaemon.AdminDeskUnknown)
		if code, out, errText := w.run(t, "desk", "unlock", "--desk", "nobody"); code != 3 || out != "" || !strings.HasPrefix(errText, "ataniqd admin: refused: desk-unknown\n") {
			t.Fatalf("unknown: %d %q", code, errText)
		}
		for _, bad := range [][]string{{"desk", "unlock"}, {"desk", "lock", "--desk", "x"}, {"desk"}, {"break-glass"}, {}, {"pair", "--reason", "x"}} {
			w := admSetup(t)
			if code, _, _ := w.run(t, bad...); code != 2 || w.reads != 0 {
				t.Fatalf("%v: %d", bad, code)
			}
		}
	})
}
