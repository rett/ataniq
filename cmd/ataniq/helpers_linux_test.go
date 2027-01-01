package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	_ "unsafe" // for go:linkname

	"ataniq/internal/leadholder/buildid"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/localagent"
)

// No test starts a unit, bubblewrap or a client. The machine below stands for
// all of them. The store of the agents is the real one, in a made-up home.

const (
	clientVersion = "9.9.9"
	clientData    = "\x7fELF a stand-in for the client\n"
)

// The client that Ataniq was tested with. The linker sets another in a test build;
// a test of this package sets it here.
//
//go:linkname pinVersion ataniq/internal/localagent.pinVersion
var pinVersion string

//go:linkname pinSHA256 ataniq/internal/localagent.pinSHA256
var pinSHA256 string

// clientJSON names places of the client that can be there on the machine that runs
// the test.
//
//go:linkname clientJSON ataniq/internal/localagent.clientJSON
var clientJSON []byte

// revision is that of the files that Ataniq writes.
//
//go:linkname revision ataniq/internal/localagent.revision
var revision int

// asCommand makes the test's program the command itself, for a test that needs a
// process of its own.
const asCommand = "ATANIQ_TEST_COMMAND"

func TestMain(m *testing.M) {
	sum := sha256.Sum256([]byte(clientData))
	pinVersion, pinSHA256 = clientVersion, hex.EncodeToString(sum[:])
	clientJSON = bytes.ReplaceAll(clientJSON, []byte(`"/usr/`), []byte(`"/nonexistent/`))
	if os.Getenv(asCommand) != "" {
		main()
	}
	os.Exit(m.Run())
}

var testBuild = buildid.Identity{Module: "ataniq", Version: "v0.0.1", Revision: strings.Repeat("2", 40)}

// How the holder of a fake start behaves.
const (
	holderAnswers = ""
	holderEnds    = "ends"
	holderSilent  = "silent"
	holderRefuses = "refuses"
	// holderEndsSoon answers, and its agent ends before a window is there.
	holderEndsSoon = "ends soon"
	// holderIsDone has done its job before anybody asks it.
	holderIsDone = "is done"
)

// machine is a user's computer: the home, the user's systemd and the programs.
type machine struct {
	t    *testing.T
	base string
	env  map[string]string

	managerEnv map[string]string // of the user's systemd
	lim        limits

	// What the machine lacks, or does wrong.
	systemdVersion int
	systemdErr     error
	startErr       map[string]error // by the unit's name
	stopErr        error
	bwrapErr       error
	sandboxErr     error
	settings       map[string]string
	files          map[string]bool
	noProgram      string
	programs       string // the folder of Ataniq's programs, when they have moved
	noTerminal     bool
	beforeLock     func() // runs after open has loaded the agent, before it has the lock
	noSocket       bool
	helper         func(c net.Conn, place string) // answers for the network helper, which else refuses all
	lingers        bool
	uid            int
	holder         string
	holderLog      string
	holderBuild    buildid.Identity
	deafToStop     bool
	slowToStop     bool // the holder ends a little after it was asked
	handoverErr    error
	typed          string    // what the user answers to a question
	in             io.Reader // the user, when typed is not enough
	hideErr        error
	hidden         bool // the terminal does not show what is typed
	noRunner       bool // the unit of a job starts, and its program does nothing
	noTimer        bool // the timer for the jobs is not installed
	timerErr       error
	getenvErr      error

	mu      sync.Mutex
	units   map[string]*process
	started []unit
	stopped []string
	forced  []string // of them, those that were still running
	windows [][]string
	asked   []string // of the network helper
	secrets []string
	clock   time.Time
	work    []string // what the agents got to do as jobs
	ran     []said   // by the units of jobs
	timerOn bool
}

// process is a unit that runs.
type process struct {
	m       *machine
	u       unit
	ag      localagent.Agent // the holder's
	ln      net.Listener
	epoch   uint64
	tickets map[wire.Role]string
	present map[wire.Role]bool

	job    bool // the holder's agent does a job
	status int  // with which that ends, and its last screen
	screen string

	// For the unit of a job, whose program is the command itself.
	stop   context.CancelFunc
	killed bool
	done   chan struct{}
}

func newMachine(t *testing.T) *machine {
	t.Helper()
	// Not t.TempDir: its long names leave no room for a socket's path.
	base, err := os.MkdirTemp("", "at")
	if err != nil {
		t.Fatal(err)
	}
	if base, err = filepath.EvalSymlinks(base); err != nil {
		t.Fatal(err)
	}
	m := &machine{
		t: t, base: base, uid: 1000, systemdVersion: 257, holderBuild: testBuild,
		startErr: map[string]error{}, settings: map[string]string{}, units: map[string]*process{},
		clock: time.Date(2027, 1, 1, 12, 0, 0, 0, time.FixedZone("", -9*3600)), // a Friday
		lim: limits{
			lock: 20 * time.Second, egress: 20 * time.Second, refuse: 20 * time.Second, start: 20 * time.Second,
			answer: 20 * time.Second, stop: 20 * time.Second, poll: 2 * time.Millisecond,
			watch: 2 * time.Millisecond,
		},
	}
	m.env = map[string]string{"HOME": base + "/h", "XDG_RUNTIME_DIR": base + "/r", "PATH": base + "/bin"}
	m.managerEnv = map[string]string{"HOME": base + "/h"}
	for _, d := range []string{"h/notes", "r", "bin", "tools"} {
		if err := os.MkdirAll(base+"/"+d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	m.installClient(clientData)
	m.clientSays(clientVersion)
	t.Cleanup(func() {
		m.crash()
		filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				os.Chmod(p, 0o700)
			}
			return nil
		})
		if err := os.RemoveAll(base); err != nil {
			t.Error(err)
		}
	})
	return m
}

// program is the name of the client's program, which only the provider's data
// says.
func program(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../internal/localagent/client.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct{ Program string }
	if err := json.Unmarshal(b, &c); err != nil || c.Program == "" {
		t.Fatal("the client's program is not known: ", err)
	}
	return c.Program
}

func (m *machine) installClient(data string) {
	m.t.Helper()
	if err := os.WriteFile(m.base+"/bin/"+program(m.t), []byte(data), 0o755); err != nil {
		m.t.Fatal(err)
	}
}

// clientSays makes the stand-in for bubblewrap, which answers for the program that
// it gets.
func (m *machine) clientSays(version string) {
	m.t.Helper()
	if err := os.WriteFile(m.base+"/tools/bwrap", []byte("#!/bin/sh\necho '"+version+"'\n"), 0o755); err != nil {
		m.t.Fatal(err)
	}
}

// said is what one command did.
type said struct {
	code        int
	out, errout string
}

// app is the command on this machine. What it says to a nil buffer is lost.
func (m *machine) app(out, errout *bytes.Buffer) *app {
	if out == nil {
		out = new(bytes.Buffer)
	}
	if errout == nil {
		errout = new(bytes.Buffer)
	}
	in := m.in
	if in == nil {
		in = strings.NewReader(m.typed)
	}
	return &app{
		in: in, out: out, errout: errout, getenv: func(n string) string { return m.env[n] }, uid: m.uid,
		units: m, host: m, lim: m.lim, now: m.now,
		build: func() (*buildid.Checker, error) {
			return &buildid.Checker{
				Expected:   testBuild,
				Executable: func(string) (buildid.Identity, error) { return m.holderBuild, nil },
				Record:     func(dir string, _ uint64) (buildid.Record, error) { return buildid.ReadRecord(dir) },
			}, nil
		},
	}
}

func (m *machine) runCtx(ctx context.Context, args ...string) said {
	return m.runAs(ctx, func(*app) {}, args...)
}

// runAs runs the command after change has made the app another one.
func (m *machine) runAs(ctx context.Context, change func(*app), args ...string) said {
	var out, errout bytes.Buffer
	a := m.app(&out, &errout)
	change(a)
	code := a.run(ctx, args)
	s := said{code, out.String(), errout.String()}
	m.noSecret(s)
	return s
}

var loginPath = regexp.MustCompile(`-lead/(home|config)|credentials|` + profile.HomeInside)

// noSecret holds for every output of every test.
func (m *machine) noSecret(s said) {
	all := s.out + s.errout
	if p := loginPath.FindString(all); p != "" {
		m.t.Errorf("the output names %q, where the login is:\n%s", p, all)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, secret := range m.secrets {
		if strings.Contains(all, secret) {
			m.t.Errorf("the output has a ticket in it:\n%s", all)
		}
	}
}

// ok runs a command that must succeed.
func (m *machine) ok(args ...string) said {
	m.t.Helper()
	s := m.runCtx(context.Background(), args...)
	if s.code != exitOK {
		m.t.Fatalf("ataniq %v: status %d\n%s%s", args, s.code, s.out, s.errout)
	}
	return s
}

// refused runs a command that must fail and say every one of the words.
func (m *machine) refused(args []string, words ...string) said {
	m.t.Helper()
	s := m.runCtx(context.Background(), args...)
	m.isRefusal(s, words...)
	return s
}

func (m *machine) isRefusal(s said, words ...string) {
	m.t.Helper()
	if s.code != exitFail {
		m.t.Fatalf("status %d, want %d\n%s%s", s.code, exitFail, s.out, s.errout)
	}
	has(m.t, s.errout, words...)
}

func has(t *testing.T, text string, words ...string) {
	t.Helper()
	for _, w := range words {
		if !strings.Contains(text, w) {
			t.Errorf("the output does not say %q:\n%s", w, text)
		}
	}
}

func lacks(t *testing.T, text string, words ...string) {
	t.Helper()
	for _, w := range words {
		if strings.Contains(text, w) {
			t.Errorf("the output says %q:\n%s", w, text)
		}
	}
}

// agent loads the agent as the command does.
func (m *machine) agent(name string) localagent.Agent {
	m.t.Helper()
	ag, err := load(func(n string) string { return m.env[n] }, name)
	if err != nil {
		m.t.Fatal(err)
	}
	return ag
}

func load(getenv func(string) string, name string) (localagent.Agent, error) {
	s, err := localagent.Open(getenv)
	if err != nil {
		return localagent.Agent{}, err
	}
	return s.Load(name)
}

// ---- the user's systemd ----

func (m *machine) Version() (int, error) { return m.systemdVersion, m.systemdErr }

func (m *machine) Running(name string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if name == jobsTimer {
		return m.timerOn, m.systemdErr
	}
	return m.units[name] != nil, m.systemdErr
}

func (m *machine) Enable(timer string) error  { return m.turn(timer, true) }
func (m *machine) Disable(timer string) error { return m.turn(timer, false) }

func (m *machine) turn(timer string, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case timer != jobsTimer:
		return errors.New("another timer")
	case m.noTimer && on:
		return errNotInstalled
	case m.timerErr != nil:
		return m.timerErr
	}
	m.timerOn = on
	return nil
}

// Getenv is the environment that systemd gives.
func (m *machine) Getenv(name string) (string, error) {
	return m.managerEnv[name], errors.Join(m.systemdErr, m.getenvErr)
}

func flagOf(argv []string, name string) string {
	if i := slices.Index(argv, name); i >= 0 && i+1 < len(argv) {
		return argv[i+1]
	}
	return ""
}

func (m *machine) Start(u unit) error {
	if strings.HasPrefix(u.Name, "ataniq-job-") {
		return m.startRunner(u)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.units[u.Name] != nil {
		return errors.New("the unit is there already")
	}
	if err := m.startErr[u.Name]; err != nil {
		return err
	}
	m.started = append(m.started, u)
	p := &process{m: m, u: u, tickets: map[wire.Role]string{}, present: map[wire.Role]bool{}}
	m.units[u.Name] = p
	if strings.HasPrefix(u.Name, "ataniq-egress-") {
		if m.noSocket {
			return nil
		}
		s, err := localagent.Open(p.getenv)
		if err != nil {
			return err
		}
		if helper, err := s.Helper(u.Argv[1]); err != nil || helper.Digest() != u.Argv[2] {
			return fmt.Errorf("the helper refuses the access and the sign-in %+v (%v)", helper, err)
		}
		helper := m.helper
		if helper == nil {
			helper = func(c net.Conn, _ string) { io.WriteString(c, helperAnswer(m.t, 403)) }
		}
		return p.listen(p.getenv("XDG_RUNTIME_DIR")+"/ataniq/egress/"+u.Argv[1]+"/egress.sock", func(c net.Conn) {
			c.SetDeadline(time.Now().Add(20 * time.Second))
			head, err := sandboxnet.ReadProxyHead(c, 4096)
			if err != nil {
				return
			}
			place := strings.Fields(string(head))[1]
			m.mu.Lock()
			m.asked = append(m.asked, place)
			m.mu.Unlock()
			helper(c, place)
		})
	}
	for _, prop := range u.Properties {
		if file, ok := strings.CutPrefix(prop, "StandardError=append:"); ok {
			f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
			if err != nil {
				return err
			}
			_, err = f.WriteString(m.holderLog)
			if err = errors.Join(err, f.Close()); err != nil {
				return err
			}
		}
	}
	var err error
	if p.epoch, err = strconv.ParseUint(flagOf(u.Argv, "--epoch"), 10, 64); err != nil {
		return err
	}
	if p.ag, err = load(p.getenv, flagOf(u.Argv, "--local")); err != nil {
		return err
	}
	if p.job = slices.Contains(u.Argv, "--job"); p.job {
		if err := p.ag.CheckJob(); err != nil {
			return err
		}
		text, err := os.ReadFile(p.ag.State + "/assignment/job.md")
		if err != nil {
			return err
		}
		m.work = append(m.work, string(text))
		p.status = 128 + 15
	}
	// The record of the start before is moved away.
	if err := os.Remove(p.ag.HolderState + "/" + session.FinalName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	switch m.holder {
	case holderEnds:
		p.end()
		return nil
	case holderSilent:
		return nil
	}
	state, _ := json.Marshal(map[string]any{"epoch": p.epoch, "launch_intent": flagOf(u.Argv, "--launch-intent"), "build": m.holderBuild, "profile_digest": p.ag.ProfileDigest})
	if err := os.WriteFile(p.ag.HolderState+"/"+buildid.RecordFileName, state, 0o600); err != nil {
		return err
	}
	if err := p.listen(p.ag.Runtime+"/control.sock", p.serve); err != nil {
		return err
	}
	if m.holder == holderIsDone {
		p.status, p.screen = 0, `{"type":"result","result":"quick"}`
		p.end()
	}
	return nil
}

// helperAnswer is an answer of the network helper with the right signature.
func helperAnswer(t *testing.T, status int) string {
	p, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderSocket)
	if err != nil {
		t.Error(err)
	}
	return fmt.Sprintf("HTTP/1.1 %d X\r\nAtaniq-Egress: %s\r\n\r\n", status, p.EgressSignature())
}

// getenv is the environment of the unit, and nothing of the shell's.
func (p *process) getenv(name string) string {
	for _, e := range p.u.Env {
		if v, ok := strings.CutPrefix(e, name+"="); ok {
			return v
		}
	}
	return ""
}

func (p *process) listen(sock string, serve func(net.Conn)) error {
	os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return err
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	p.ln = ln
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			serve(c)
			c.Close()
		}
	}()
	return nil
}

// serve answers one request as a holder does.
func (p *process) serve(c net.Conn) {
	c.SetDeadline(time.Now().Add(20 * time.Second))
	fr, err := wire.NewReader(c, wire.ControlRequests).Next()
	if err != nil {
		return
	}
	req, err := wire.DecodeRequest(fr.Payload)
	if err != nil {
		return
	}
	payload, err := wire.EncodeResponse(p.answer(req))
	if err != nil {
		return
	}
	wire.NewWriter(c, wire.ControlResponses).WriteFrame(wire.TypeResponse, payload)
}

func (p *process) answer(req wire.Request) wire.Response {
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	if req.Epoch != p.epoch {
		return wire.Response{Code: wire.CodeWrongEpoch, Text: "another epoch"}
	}
	switch req.Op {
	case wire.OpStatus:
		st := wire.Status{
			Lead: p.ag.Name + "/lead", Epoch: p.epoch, Runtime: "x", Idle: wire.IdleUnknown,
			Size: wire.Size{Columns: 100, Rows: 30}, Caps: wire.DefaultCaps(), Counters: map[string]uint64{},
			WriterPresent: p.present[wire.RoleWriter], ViewerPresent: p.present[wire.RoleViewer],
			Facts: wire.Facts{StreamEnded: wire.FactNo, TUIExited: wire.FactNo, TreeGone: wire.FactUnknown},
		}
		if p.m.holder == holderRefuses {
			st.Start = &wire.StartStatus{Phase: wire.StartRefused, Reason: wire.StartInsideFailed}
		}
		return wire.Response{OK: true, Status: &st}
	case wire.OpTicket:
		if p.m.holder == holderEndsSoon {
			p.end()
			return wire.Response{Code: wire.CodeDisabled, Text: "the agent has ended"}
		}
		if p.job && req.Role != wire.RoleViewer {
			return wire.Response{Code: wire.CodeWriterRefused, Text: "it does a job"}
		}
		if p.present[req.Role] || p.tickets[req.Role] != "" {
			return wire.Response{Code: wire.CodeBusy, Text: "taken"}
		}
		p.tickets[req.Role] = req.Ticket
		p.m.secrets = append(p.m.secrets, req.Ticket)
		return wire.Response{OK: true}
	case wire.OpStop:
		switch {
		case p.m.deafToStop:
		case p.m.slowToStop:
			time.AfterFunc(20*time.Millisecond, func() {
				p.m.mu.Lock()
				defer p.m.mu.Unlock()
				if p.m.units[p.u.Name] == p {
					p.end()
				}
			})
		default:
			p.end()
		}
		return wire.Response{OK: true}
	}
	return wire.Response{Code: wire.CodeDisabled, Text: "not in this fake"}
}

// end ends a unit in good order. The lock is held.
func (p *process) end() {
	if p.ln != nil {
		p.ln.Close()
	}
	delete(p.m.units, p.u.Name)
	name, ok := strings.CutPrefix(p.u.Name, "ataniq-agent-")
	if !ok {
		return
	}
	if p.ln != nil {
		is := session.FinalRecord{Epoch: strconv.FormatUint(p.epoch, 10)}
		if p.job {
			is.Facts.Status = &session.ExitStatus{Status: p.status}
			is.Screen = session.FinalScreen{Cols: localagent.JobCols, Text: p.screen}
		}
		rec, _ := json.Marshal(is)
		if err := os.WriteFile(p.ag.HolderState+"/"+session.FinalName, rec, 0o600); err != nil {
			p.m.t.Error(err)
		}
	}
	if helper := p.m.units["ataniq-egress-"+name]; helper != nil { // its ExecStopPost
		helper.end()
	}
}

func (m *machine) Stop(names ...string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stopLocked(names)
}

func (m *machine) stopLocked(names []string) error {
	if m.stopErr != nil {
		return m.stopErr
	}
	for _, n := range names {
		m.stopped = append(m.stopped, n)
		p := m.units[n]
		switch {
		case p == nil:
		case p.stop != nil:
			p.stop()
			m.mu.Unlock()
			<-p.done
			m.mu.Lock()
		default:
			m.forced = append(m.forced, n)
			p.end()
		}
	}
	return nil
}

// crash ends every unit at once, with no word to anyone.
func (m *machine) crash() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for name := range m.units {
		if strings.HasPrefix(name, "ataniq-job-") {
			m.killRunner(name)
		}
	}
	for name, p := range m.units {
		if p.ln != nil {
			p.ln.Close()
		}
		delete(m.units, name)
	}
}

// startRunner starts the unit of a job, which is this command in the background.
func (m *machine) startRunner(u unit) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.units[u.Name] != nil {
		return errors.New("the unit is there already")
	}
	if err := m.startErr[u.Name]; err != nil {
		return err
	}
	m.started = append(m.started, u)
	ctx, stop := context.WithCancel(context.Background())
	p := &process{m: m, u: u, stop: stop, done: make(chan struct{})}
	m.units[u.Name] = p
	go func() {
		defer func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			delete(m.units, u.Name)
			close(p.done)
		}()
		if m.noRunner {
			<-ctx.Done()
			return
		}
		s := m.runAs(ctx, func(a *app) {
			a.getenv, a.units, a.now = p.getenv, runnerUnits{m, p}, func() time.Time { p.alive(); return m.now() }
		}, u.Argv[1:]...)
		m.mu.Lock()
		defer m.mu.Unlock()
		m.ran = append(m.ran, s)
	}()
	return nil
}

// alive ends the goroutine of a runner that was killed. It records nothing more,
// because it takes the time before each record.
func (p *process) alive() {
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	if p.killed {
		runtime.Goexit()
	}
}

// runnerUnits is the machine for the runner of a job.
type runnerUnits struct {
	*machine
	p *process
}

func (r runnerUnits) Running(name string) (bool, error) {
	r.p.alive()
	return r.machine.Running(name)
}

// killRunner ends the program of a job's unit at once. The lock is held.
func (m *machine) killRunner(name string) {
	p := m.units[name]
	p.killed = true
	p.stop()
	m.mu.Unlock()
	<-p.done
	m.mu.Lock()
}

func (m *machine) now() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.clock
}

// pass lets time pass.
func (m *machine) pass(d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.clock = m.clock.Add(d)
}

func (m *machine) running() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for n := range m.units {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

func (m *machine) startedNames() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, u := range m.started {
		out = append(out, u.Name)
	}
	return out
}

// ---- the rest of the machine ----

func (m *machine) Program(name string) (string, error) {
	if name == m.noProgram {
		return "", errors.New("not found")
	}
	if m.programs != "" {
		return m.programs + "/" + name, nil
	}
	return "/usr/lib/ataniq/" + name, nil
}

func (m *machine) Bwrap() (string, error) {
	if m.bwrapErr != nil {
		return "", m.bwrapErr
	}
	return m.base + "/tools/bwrap", nil
}

func (m *machine) TrySandbox(string) error    { return m.sandboxErr }
func (m *machine) Setting(name string) string { return m.settings[name] }
func (m *machine) Exists(file string) bool    { return m.files[file] }
func (m *machine) Terminal() (int, int, bool) {
	if m.beforeLock != nil {
		m.beforeLock()
	}
	return 120, 40, !m.noTerminal
}
func (m *machine) Lingers() bool { return m.lingers }

func (m *machine) HideTyping() (func() error, bool, error) {
	if m.hideErr != nil {
		return nil, false, m.hideErr
	}
	m.hidden = true
	return func() error { m.hidden = false; return nil }, !m.noTerminal, nil
}

// Handover is a console that attaches at once: it takes the ticket out of its
// file, and the holder has a window for it.
func (m *machine) Handover(argv []string) error {
	if m.handoverErr != nil {
		return m.handoverErr
	}
	file := flagOf(argv, "--ticket-file")
	st, err := os.Lstat(file)
	if err != nil {
		return err
	}
	if st.Mode() != 0o600 {
		m.t.Errorf("the ticket file has the mode %v", st.Mode())
	}
	ticket, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if err := os.Truncate(file, 0); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	role := wire.RoleWriter
	if slices.Contains(argv, "--viewer") {
		role = wire.RoleViewer
	}
	for _, p := range m.units {
		if p.tickets[role] != "" && p.tickets[role] == string(ticket) {
			p.present[role], p.tickets[role] = true, ""
			m.windows = append(m.windows, argv)
			return nil
		}
	}
	return errors.New("no holder knows the ticket")
}

// closeWindows ends every console.
func (m *machine) closeWindows() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.units {
		clear(p.present)
	}
}
