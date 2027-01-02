package phonesetup

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/phonectl"
)

// No test starts tailscale, systemctl or loginctl, or listens on a port. The
// machine below stands for them. The settings and the link to the service are the
// real ones, in a folder of the test.

const (
	code      = "0123456789ABCDEFGHJK"
	shownCode = "0123-4567-89AB-CDEF-GHJK"
	words     = "acorn badge cabin daisy eagle fabric galaxy harbor"
	tailname  = "box.tail1234.ts.net"
	own       = "https://box.example.net"
)

func tailscaleSays(state, name, domains string) Result {
	return Result{Out: `{"Version":"1","BackendState":"` + state + `","Self":{"ID":"n1","DNSName":"` + name + `"},"CertDomains":` + domains + `,"Peer":null}`}
}

var tailscaleRuns = tailscaleSays("Running", tailname+".", `["`+tailname+`"]`)

// machine is the user's computer with the user's systemd and the service.
type machine struct {
	t      *testing.T
	env    map[string]string
	places phonectl.Places

	cols, rows int
	noTerminal bool
	busy       map[int]bool             // ports of other programs
	times      map[time.Duration]string // waits that end soon

	tailscale    Result
	tailscaleErr error
	linger       string
	failing      string // a word of systemctl that fails
	deaf         bool   // the service does not start

	mu    sync.Mutex
	argvs []string
	stop  func()
	svc   *service
}

func newMachine(t *testing.T) *machine {
	t.Helper()
	// Not t.TempDir: its long names leave no room for a socket's path.
	base, err := os.MkdirTemp("", "ps")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	if base, err = filepath.EvalSymlinks(base); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(base+"/r", 0o700); err != nil {
		t.Fatal(err)
	}
	m := &machine{
		t: t, cols: 120, rows: 60, tailscale: tailscaleRuns, linger: "yes\n",
		env:  map[string]string{"HOME": base, "XDG_RUNTIME_DIR": base + "/r", "TERM": "xterm"},
		busy: map[int]bool{}, times: map[time.Duration]string{},
	}
	m.svc = &service{code: code}
	if m.places, err = phonectl.FindPlaces(m.getenv); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.down)
	return m
}

func (m *machine) getenv(name string) string { return m.env[name] }

// setUp is a machine whose setup is done, with the service running.
func (m *machine) setUp(s phonectl.Settings) {
	m.t.Helper()
	if err := errors.Join(m.places.Make(), phonectl.WriteSettings(m.places.State, s)); err != nil {
		m.t.Fatal(err)
	}
	m.up()
}

func (m *machine) settings() phonectl.Settings {
	m.t.Helper()
	s, err := phonectl.ReadSettings(m.places.State)
	if err != nil {
		m.t.Fatal(err)
	}
	return s
}

// up starts the service, which reads its settings then.
func (m *machine) up() {
	s, err := phonectl.ReadSettings(m.places.State)
	if err != nil {
		m.t.Error(err)
		return
	}
	m.svc.mu.Lock()
	m.svc.settings = s
	m.svc.mu.Unlock()
	link, err := phonectl.Listen(m.places.Control, m.svc)
	if err != nil {
		m.t.Error(err)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- link.Serve(ctx) }()
	m.stop = func() {
		cancel()
		if err := <-done; err != nil {
			m.t.Error(err)
		}
	}
}

func (m *machine) down() {
	if m.stop != nil {
		m.stop()
	}
	m.stop = nil
}

func (m *machine) run(_ context.Context, argv ...string) (Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	line := strings.Join(argv, " ")
	m.argvs = append(m.argvs, line)
	if m.failing != "" && strings.Contains(line, m.failing) {
		return Result{Code: 1, Errout: "Unit is \x1b[31mbad\nmore"}, nil
	}
	switch line {
	case "tailscale status --json --peers=false":
		return m.tailscale, m.tailscaleErr
	case "loginctl show-user " + uid() + " --property=Linger --value":
		return Result{Out: m.linger}, nil
	case "systemctl --user reset-failed ataniq-phone.service":
		return Result{Code: 1, Errout: "Unit not loaded."}, nil
	case "systemctl --user enable --now ataniq-phone.service":
		if m.stop == nil && !m.deaf {
			m.up()
		}
	case "systemctl --user restart ataniq-phone.service":
		m.down()
		m.up()
	case "systemctl --user disable --now ataniq-phone.service":
		m.down()
	default:
		m.t.Errorf("an unexpected program: %s", line)
	}
	return Result{}, nil
}

func (m *machine) ran(line string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Contains(m.argvs, line)
}

// service is what the service does for the calls of the link.
type service struct {
	mu       sync.Mutex
	settings phonectl.Settings
	code     string
	phones   []phonectl.Phone
	open     int
	test     phonectl.Test
	pairing  phonectl.Pairing
	starts   chan struct{} // if set, a start of a pairing waits for it
	log      []string
}

func (s *service) note(text string) { s.log = append(s.log, text) }

func (s *service) did(text string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, l := range s.log {
		if l == text {
			n++
		}
	}
	return n
}

// present is a phone with the right code.
func (s *service) present(words, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pairing = phonectl.Pairing{Words: words, ID: id}
}

func (s *service) State() (phonectl.State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	phones := append([]phonectl.Phone{}, s.phones...)
	return phonectl.State{Version: "1", Origin: s.settings.Origin, Notices: s.settings.Notices, Phones: phones, Open: s.open}, nil
}

func (s *service) StartPairing() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.note("start")
	s.pairing = phonectl.Pairing{Open: true}
	if s.starts != nil {
		close(s.starts)
		s.mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		s.mu.Lock()
	}
	return s.code, nil
}

func (s *service) Pairing() phonectl.Pairing {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pairing
}

func (s *service) Confirm(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id != s.pairing.ID {
		return errors.New("this pairing has ended: start a new one")
	}
	s.note("confirm")
	s.pairing = phonectl.Pairing{}
	s.phones = append(s.phones, phonectl.Phone{ID: id, Paired: testTime.UTC()})
	return nil
}

func (s *service) Reject() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.note("reject")
	s.pairing = phonectl.Pairing{}
}

func (s *service) Forget(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.note("forget " + id)
	s.phones = slices.DeleteFunc(s.phones, func(p phonectl.Phone) bool { return p.ID == id })
	return nil
}

func (s *service) TestNotice(context.Context) (phonectl.Test, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.test, nil
}

var testTime = time.Date(2030, 3, 4, 20, 30, 0, 0, time.UTC)

// step is what the user does once the terminal shows a text that it did not show
// before.
type step struct {
	see   string
	typed string
	do    func()
}

// user is the terminal and who sits at it.
type user struct {
	mu    sync.Mutex
	shown strings.Builder
	from  int
	steps []step
	in    *io.PipeWriter
	wg    sync.WaitGroup
}

func (u *user) Write(b []byte) (int, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.shown.Write(b)
	for len(u.steps) > 0 {
		s := u.steps[0]
		i := strings.Index(u.shown.String()[u.from:], s.see)
		if i < 0 {
			break
		}
		u.from += i + len(s.see)
		u.steps = u.steps[1:]
		if s.do != nil {
			s.do()
		}
		if s.typed != "" {
			u.wg.Go(func() { io.WriteString(u.in, s.typed) })
		}
	}
	return len(b), nil
}

func (m *machine) cmd(ctx context.Context, args string, steps ...step) (string, error) {
	m.t.Helper()
	in, typed := io.Pipe()
	u := &user{steps: steps, in: typed}
	for i := range u.steps {
		if u.steps[i].typed == "^D" {
			u.steps[i].typed, u.steps[i].do = "", func() { typed.Close() }
		}
	}
	err := Run(ctx, strings.Fields(args), World{
		In: in, Out: u, Getenv: m.getenv, Run: m.run,
		Terminal: func() (int, int, bool) { return m.cols, m.rows, !m.noTerminal },
		Now:      func() time.Time { return testTime.In(time.FixedZone("here", 3600)) },
		After: func(d time.Duration) <-chan time.Time {
			if _, soon := m.times[d]; soon || d == poll {
				d = 5 * time.Millisecond
			}
			return time.After(d)
		},
		listen: func(network, address string) (net.Listener, error) {
			a, err := net.ResolveTCPAddr(network, address)
			if err != nil || network != "tcp4" || !a.IP.IsLoopback() {
				m.t.Errorf("it listens on %s %s", network, address)
			} else if m.busy[a.Port] {
				return nil, errors.New("in use")
			}
			return noListener{}, nil
		},
	})
	in.Close()
	u.wg.Wait()
	out := u.shown.String()
	if len(u.steps) > 0 {
		m.t.Errorf("the terminal never showed %q (error %v):\n%s", u.steps[0].see, err, out)
	}
	m.check(out, err)
	return out, err
}

type noListener struct{ net.Listener }

func (noListener) Close() error { return nil }

const ink, noInk = "\x1b[38;2;0;0;0;48;2;255;255;255m", "\x1b[0m"

// check holds after every run: the code is nowhere but on the terminal, and no
// other text has a control character.
func (m *machine) check(out string, err error) {
	m.t.Helper()
	secret := func(where, text string) {
		if strings.Contains(strings.ReplaceAll(text, "-", ""), code) {
			m.t.Errorf("the pairing code is in %s: %q", where, text)
		}
	}
	if err != nil {
		secret("an error", err.Error())
		if strings.ContainsAny(err.Error(), "\n\x1b") {
			m.t.Errorf("the error is not one plain line: %q", err)
		}
	}
	for _, argv := range m.argvs {
		secret("the arguments of a program", argv)
	}
	filepath.WalkDir(m.env["HOME"], func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				m.t.Error(err)
			}
			secret("the file "+p, string(b))
		}
		return nil
	})
	plain := strings.NewReplacer(ink, "", noInk, "").Replace(out)
	if i := strings.IndexFunc(plain, func(r rune) bool { return r < ' ' && r != '\n' || r == 0x7f || r >= 0x80 && r < 0xa0 }); i >= 0 {
		m.t.Errorf("the terminal got a control character: %q", plain[max(0, i-20):min(len(plain), i+20)])
	}
}

func wantError(t *testing.T, err error, text string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), text) {
		t.Errorf("error %v, want one with %q", err, text)
	}
}

func wantShown(t *testing.T, out string, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if !strings.Contains(out, text) {
			t.Errorf("the terminal does not show %q:\n%s", text, out)
		}
	}
}

var notThere = &exec.Error{Name: "tailscale", Err: exec.ErrNotFound}
