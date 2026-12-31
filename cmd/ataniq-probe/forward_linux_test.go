//go:build linux

package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/sandboxforward"
)

// The tests of a policy without a network device. The test binary is the probe
// and the agent, as in the end-to-end tests. The probe gets the gate connection
// at 3 and 4, as the launch plan gives it, and the test plays the holder. The
// answers of the sandbox are made up, but the open descriptors are the real
// ones of the process. The policy's port is a fixed one of the machine that
// other programs may use, so the forwarder gets a free port in its place.
const (
	modeForward = "forward"
	// portEnv and socketEnv are where the forwarder of a test listens and what
	// it connects to, in place of the policy's values.
	portEnv   = "ATANIQ_PROBE_TEST_PORT"
	socketEnv = "ATANIQ_PROBE_TEST_SOCKET"
	// forwardAgentArg is the first argument of the agents of these tests.
	forwardAgentArg = "forwardagent"

	policyPort   = 21443
	policySocket = "/ataniq/egress/egress.sock"
)

// init sets up the helper processes of these tests before TestMain runs them.
func init() {
	if os.Getenv(modeEnv) == "" {
		return
	}
	if len(os.Args) > 2 && os.Args[1] == forwardAgentArg {
		os.Exit(forwardAgent(os.Args[2], os.Args[3:]))
	}
	if os.Getenv(modeEnv) != modeForward {
		return
	}
	newSystem = func(s assert.Spec) assert.System { return newSocketSystem(s) }
	runForwarder = func(port int, socket string, argv []string) (int, error) {
		if port != policyPort || socket != policySocket {
			return 0, fmt.Errorf("the forwarder was given %d and %s", port, socket)
		}
		port, err := strconv.Atoi(os.Getenv(portEnv))
		if err != nil {
			return 0, err
		}
		return sandboxforward.Run(port, os.Getenv(socketEnv), argv)
	}
}

// forwardAgent is an agent that shows one thing.
func forwardAgent(what string, args []string) int {
	switch what {
	case "kill": // ends itself with the signal
		n, _ := strconv.Atoi(args[0])
		unix.Kill(unix.Getpid(), syscall.Signal(n))
		time.Sleep(guard)
	case "connect": // sends its word through the forwarder and prints the answer
		c, err := net.Dial("tcp4", "127.0.0.1:"+os.Getenv(portEnv))
		if err != nil {
			fmt.Println(err)
			return 1
		}
		fmt.Fprint(c, args[0])
		c.(*net.TCPConn).CloseWrite()
		io.Copy(os.Stdout, c)
		return 0
	case "rights": // prints its credentials, signal state and limits
		status, _ := os.ReadFile("/proc/self/status")
		for _, line := range strings.Split(string(status), "\n") {
			switch name, _, _ := strings.Cut(line, ":"); name {
			case "Uid", "Gid", "Groups", "CapInh", "CapPrm", "CapEff", "CapBnd", "CapAmb", "NoNewPrivs", "Seccomp", "SigBlk", "SigIgn":
				fmt.Println(line)
			}
		}
		limits, _ := os.ReadFile("/proc/self/limits")
		os.Stdout.Write(limits)
		return 0
	case "terminal": // prints each signal with the terminal's size until SIGTERM
		got := make(chan os.Signal, 16)
		signal.Notify(got, syscall.SIGWINCH, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM)
		fmt.Println("READY")
		for s := range got {
			size, err := unix.IoctlGetWinsize(0, unix.TIOCGWINSZ)
			if err != nil {
				fmt.Println(err)
				return 1
			}
			fmt.Println("got", int(s.(syscall.Signal)), size.Row, size.Col)
			if s == syscall.SIGTERM {
				return 42
			}
		}
	}
	return 1
}

// socketSystem answers as a sandbox under provider-socket/1 does, but lists the
// descriptors that this process really has.
type socketSystem struct {
	*fakeSystem
	policy sandboxnet.Policy
}

var _ assert.SocketSystem = socketSystem{}

func newSocketSystem(s assert.Spec) socketSystem {
	p, err := sandboxnet.LookupPolicy(s.NetworkPolicy)
	if err != nil {
		panic(err)
	}
	f := passSystem(s)
	f.data["/etc/resolv.conf"] = p.ResolvConf()
	f.data["/proc/self/net/dev"] = "    lo:       0       0\n"
	f.data["/proc/self/net/route"] = ""
	f.data["/proc/self/net/ipv6_route"] = ""
	return socketSystem{f, p}
}

func (s socketSystem) ReadFile(p string, limit int) ([]byte, error) {
	data, err := s.fakeSystem.ReadFile(p, limit)
	return bytes.Replace(data, []byte("Seccomp:\t0\n"), []byte("Seccomp:\t2\n"), 1), err
}

func (socketSystem) SendDatagram(netip.AddrPort) error { return syscall.ENETUNREACH }

func (socketSystem) LookupHost(string, time.Duration) ([]string, error) {
	return nil, syscall.ENETUNREACH
}

func (socketSystem) RawSocket(family, _, _ int) error {
	if family == unix.AF_INET {
		return syscall.EPERM
	}
	return syscall.EAFNOSUPPORT
}

func (socketSystem) Ask(netip.AddrPort, []byte, int, time.Duration) ([]byte, error) {
	return nil, errors.New("this policy has no proxy at an address")
}

func (s socketSystem) AskSocket(path string, request []byte, _ int, _ time.Duration) ([]byte, error) {
	if path != policySocket {
		return nil, fmt.Errorf("the proxy was asked at %s", path)
	}
	status := "200 Connection established"
	for _, target := range s.policy.RefusedTunnels() {
		if bytes.Equal(request, sandboxnet.ProxyRequest(target)) {
			status = "403 Forbidden"
		}
	}
	return []byte("HTTP/1.1 " + status + "\r\nAtaniq-Egress: " + s.policy.EgressSignature() + "\r\n\r\n"), nil
}

func (socketSystem) TIOCSTINowhere() error { return syscall.EPERM }

func (socketSystem) Descriptors(limit int) ([]assert.Descriptor, error) {
	return assert.HostSystem{}.Descriptors(limit)
}

// socketSpec is testSpec under the policy without a network device, for a probe
// with the gate connection at 3 and 4.
func socketSpec(t *testing.T) assert.Spec {
	t.Helper()
	p, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderSocket)
	must(t, err)
	s := testSpec(t)
	s.NetworkPolicy = p.Name()
	s.NetworkDenied, s.NetworkAllowed = assert.NetworkSentinels(p)
	s.ProviderHost = p.TunnelHosts()[0]
	s.SeccompExpected = true
	s.OpenDescriptors = []int{3, 4}
	return s
}

// forwardOpts says how startForward starts the probe.
type forwardOpts struct {
	port    int      // 0: a free one
	leak    int      // an inherited descriptor of this number, 0 for none
	tty     *os.File // the slave side of a PTY as descriptors 0 to 2
	setpgid bool     // the probe leads its process group
}

// forwardRun is a started probe with the gate connection. report, in the
// embedded probeRun, is the holder's end.
type forwardRun struct {
	*probeRun
	spec   assert.Spec
	port   int
	socket string
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// startForward starts the probe with the test binary as the agent, which gets
// the arguments agent. When agent is empty it is agentMain with the status 0.
func startForward(t *testing.T, o forwardOpts, agent ...string) *forwardRun {
	t.Helper()
	dir := t.TempDir()
	r := &forwardRun{probeRun: &probeRun{t: t, stderr: &bytes.Buffer{}, out: filepath.Join(dir, "agent.json")}, spec: socketSpec(t), port: o.port}
	if r.port == 0 {
		r.port = freePort(t)
	}
	r.socket = filepath.Join(dir, "s")
	r.env = append(baseEnv(modeForward), portEnv+"="+strconv.Itoa(r.port), socketEnv+"="+r.socket)
	if len(agent) == 0 {
		agent = []string{"agent", r.out, "0", holdNone}
	}
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	must(t, err)
	// Non-blocking before NewFile, so that a read takes a deadline.
	must(t, unix.SetNonblock(pair[0], true))
	r.report = os.NewFile(uintptr(pair[0]), "holder")
	gate := os.NewFile(uintptr(pair[1]), "gate")
	defer gate.Close()
	t.Cleanup(func() { r.report.Close() })

	bind, err := r.binding().Arg()
	must(t, err)
	exe := testExe(t)
	r.cmd = exec.Command(exe, append([]string{"--spec", writeSpec(t, r.spec), "--report-fd", "3", "--release-fd", "4", optReleaseExpect, bind, "--", exe}, agent...)...)
	r.cmd.Env = r.env
	r.cmd.ExtraFiles = []*os.File{gate, gate}
	if o.leak != 0 {
		f, err := os.Open("/dev/null")
		must(t, err)
		defer f.Close()
		// A nil entry is a closed descriptor.
		r.cmd.ExtraFiles = append(r.cmd.ExtraFiles, make([]*os.File, o.leak-5)...)
		r.cmd.ExtraFiles = append(r.cmd.ExtraFiles, f)
	}
	r.cmd.Stdout, r.cmd.Stderr = r.stderr, r.stderr
	if o.tty != nil {
		r.cmd.Stdin, r.cmd.Stdout, r.cmd.Stderr = o.tty, o.tty, o.tty
	}
	r.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: o.setpgid}
	must(t, r.cmd.Start())
	t.Cleanup(func() {
		if !r.waited {
			r.cmd.Process.Kill()
			r.cmd.Wait()
		}
	})
	return r
}

func (r *forwardRun) binding() assert.ReleaseBinding {
	return assert.ReleaseBinding{RoleEpoch: gateEpoch, Intent: gateIntent, Digest: r.spec.Digest}
}

// line reads the report line, which must pass, as the holder does.
func (r *forwardRun) line() []byte {
	r.t.Helper()
	r.report.SetReadDeadline(time.Now().Add(guard))
	line, err := bufio.NewReader(r.report).ReadBytes('\n')
	if err != nil {
		r.t.Fatalf("reading the report: %v (stderr: %s)", err, r.stderr)
	}
	rep, err := assert.ParseProbeLine(line)
	must(r.t, err)
	if assert.Failed(rep, r.spec) {
		r.t.Fatalf("the report does not pass: %v", assert.Problems(rep, r.spec, assert.RequireInside))
	}
	return line
}

// release sends the release frame for the report line.
func (r *forwardRun) release(line []byte) {
	r.t.Helper()
	frame, err := assert.BoundReleaseFrame(r.binding(), line)
	must(r.t, err)
	_, err = r.report.Write(frame)
	must(r.t, err)
}

func TestForwardPlace(t *testing.T) {
	for _, name := range []sandboxnet.PolicyName{
		sandboxnet.PolicyOpen, sandboxnet.PolicyDropLocal, sandboxnet.PolicyProviderOnly1, sandboxnet.PolicyProviderOnly,
	} {
		if port, socket, ok := forwardPlace(assert.Spec{NetworkPolicy: name}); ok {
			t.Errorf("%s: a forwarder at %d to %s", name, port, socket)
		}
	}
	port, socket, ok := forwardPlace(assert.Spec{NetworkPolicy: sandboxnet.PolicyProviderSocket})
	if !ok || port != policyPort || socket != policySocket {
		t.Errorf("%d %s %v", port, socket, ok)
	}
	// The port is the one the agent's environment names.
	p, err := profile.Inputs{Network: sandboxnet.PolicyProviderSocket}.NetworkPolicy()
	must(t, err)
	if want := fmt.Sprintf("http://127.0.0.1:%d", port); p.ProxyURL() != want {
		t.Errorf("the proxy is %s, the forwarder %s", p.ProxyURL(), want)
	}
}

func TestForwardLeakedDescriptorStopsTheStart(t *testing.T) {
	r := startForward(t, forwardOpts{leak: 9})
	line := r.readReport()
	if code := r.wait(); code != exitFailed {
		t.Fatalf("exit %d, want %d (stderr: %s)", code, exitFailed, r.stderr)
	}
	r.noAgent()
	rep, err := assert.ParseProbeLine(line)
	must(t, err)
	if !assert.Failed(rep, r.spec) {
		t.Error("the report passes")
	}
	// Nothing but the leak is wrong.
	for _, res := range rep.Results {
		if (res.Status == assert.StatusOK) != (res.Number != 1) {
			t.Errorf("assertion %d: %s %q", res.Number, res.Status, res.Detail)
		}
	}
	if want := `descriptor 9 is open and is not one of the listed [3 4]: "/dev/null"`; !strings.Contains(r.stderr.String(), want) {
		t.Errorf("stderr %q does not contain %q", r.stderr, want)
	}
}

func TestForwardNoAgentBeforeTheRelease(t *testing.T) {
	r := startForward(t, forwardOpts{})
	line := r.line()
	// All but the last byte of the frame, so that the probe is in its wait.
	frame, err := assert.BoundReleaseFrame(r.binding(), line)
	must(t, err)
	_, err = r.report.Write(frame[:len(frame)-1])
	must(t, err)
	time.Sleep(200 * time.Millisecond)
	r.noAgent()
	if c, err := net.Dial("tcp4", "127.0.0.1:"+strconv.Itoa(r.port)); err == nil {
		c.Close()
		t.Error("the forwarder listens before the release")
	}
	_, err = r.report.Write(frame[len(frame)-1:])
	must(t, err)
	if code := r.wait(); code != 0 {
		t.Fatalf("exit %d (stderr: %s)", code, r.stderr)
	}
	a := r.agent()
	if a.PID == r.cmd.Process.Pid {
		t.Error("the agent is the probe: there is no forwarder")
	}
	if len(a.FDs) != 0 {
		t.Errorf("the agent has descriptors above 2: %+v", a.FDs)
	}
	if !slices.Equal(sorted(a.EnvRaw), sorted(r.env)) {
		t.Errorf("environment %q, want %q", a.EnvRaw, r.env)
	}
}

func TestForwardWithoutAReleaseThereIsNoAgent(t *testing.T) {
	for name, end := range map[string]func(r *forwardRun, line []byte){
		"the holder hangs up": func(r *forwardRun, _ []byte) { must(t, r.report.Close()) },
		"another frame": func(r *forwardRun, line []byte) {
			b := r.binding()
			b.RoleEpoch++
			frame, err := assert.BoundReleaseFrame(b, line)
			must(t, err)
			_, err = r.report.Write(frame)
			must(t, err)
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := startForward(t, forwardOpts{})
			end(r, r.line())
			if code := r.wait(); code != exitNotReleased {
				t.Errorf("exit %d, want %d (stderr: %s)", code, exitNotReleased, r.stderr)
			}
			oneLine(t, r.stderr.String())
			r.noAgent()
		})
	}
	t.Run("no release descriptor", func(t *testing.T) {
		s := socketSpec(t)
		s.OpenDescriptors = []int{3}
		r := startInside(t, runOpts{mode: modeForward}, writeSpec(t, s), "3")
		if line := r.readReport(); len(line) != 0 {
			t.Errorf("a report was written: %q", line)
		}
		if code := r.wait(); code != exitSetup {
			t.Errorf("exit %d, want %d", code, exitSetup)
		}
		oneLine(t, r.stderr.String())
		if !strings.Contains(r.stderr.String(), "provider-socket/1 needs --release-fd") {
			t.Errorf("stderr %q", r.stderr)
		}
		r.noAgent()
	})
}

func TestForwardKeepsTheExitStatus(t *testing.T) {
	out := filepath.Join(t.TempDir(), "agent.json")
	for _, c := range []struct {
		name  string
		agent []string
		want  int
	}{
		{"0", []string{"agent", out, "0", holdNone}, 0},
		{"3", []string{"agent", out, "3", holdNone}, 3},
		{"SIGTERM", []string{forwardAgentArg, "kill", "15"}, 128 + 15},
		{"SIGKILL", []string{forwardAgentArg, "kill", "9"}, 128 + 9},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := startForward(t, forwardOpts{}, c.agent...)
			r.release(r.line())
			if code := r.wait(); code != c.want {
				t.Errorf("exit %d, want %d (stderr: %s)", code, c.want, r.stderr)
			}
		})
	}
}

func TestForwardPortInUse(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	defer ln.Close()
	r := startForward(t, forwardOpts{port: ln.Addr().(*net.TCPAddr).Port})
	r.release(r.line())
	if code := r.wait(); code != exitSetup {
		t.Errorf("exit %d, want %d", code, exitSetup)
	}
	r.noAgent()
	if s := r.stderr.String(); !strings.Contains(s, "cannot run the agent ") || !strings.Contains(s, "address already in use") {
		t.Errorf("stderr %q", s)
	}
}

func TestForwardCarriesToTheSocket(t *testing.T) {
	r := startForward(t, forwardOpts{}, forwardAgentArg, "connect", "a word")
	ln, err := net.Listen("unix", r.socket)
	must(t, err)
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		fmt.Fprint(c, "the proxy got: ")
		io.Copy(c, c)
	}()
	r.release(r.line())
	if code := r.wait(); code != 0 || !strings.HasSuffix(r.stderr.String(), "\nthe proxy got: a word") {
		t.Errorf("exit %d, output %q", code, r.stderr)
	}
}

// The agent has the credentials, signal state and limits that the present form
// gives it.
func TestForwardGivesNoMoreRights(t *testing.T) {
	r := startForward(t, forwardOpts{}, forwardAgentArg, "rights")
	r.release(r.line())
	if code := r.wait(); code != 0 {
		t.Fatalf("exit %d (stderr: %s)", code, r.stderr)
	}
	_, got, _ := strings.Cut(r.stderr.String(), "\n")

	exe := testExe(t)
	_, w, err := os.Pipe()
	must(t, err)
	defer w.Close()
	present := exec.Command(exe, "--spec", writeSpec(t, testSpec(t)), "--report-fd", "3", "--", exe, forwardAgentArg, "rights")
	present.Env = baseEnv(modeFake)
	present.ExtraFiles = []*os.File{w}
	out, err := present.CombinedOutput()
	must(t, err)
	_, want, _ := strings.Cut(string(out), "\n")

	if !strings.Contains(want, "CapEff:") || !strings.Contains(want, "Max open files") {
		t.Fatalf("the present form shows %q", out)
	}
	if got != want {
		t.Errorf("under the forwarder:\n%s\nin the present form:\n%s", got, want)
	}
}

// SIGINT and SIGQUIT come from the terminal, see TestForwardTerminal.
func TestForwardPassesSignalsOn(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(unix.SignalName(sig), func(t *testing.T) {
			master, slave := openPTY(t)
			r := startForward(t, forwardOpts{tty: slave}, sigAgentArg, filepath.Join(t.TempDir(), "sig.txt"))
			slave.Close()
			r.release(r.line())
			waitReady(t, master)
			must(t, r.cmd.Process.Signal(sig))
			if code := r.wait(); code != 100+int(sig) {
				t.Errorf("exit %d, want %d", code, 100+int(sig))
			}
		})
	}
	// The kernel tells only the leader of the session, which is the probe.
	t.Run("the terminal goes away", func(t *testing.T) {
		master, slave := openPTY(t)
		r := startForward(t, forwardOpts{tty: slave}, sigAgentArg, filepath.Join(t.TempDir(), "sig.txt"))
		slave.Close()
		r.release(r.line())
		waitReady(t, master)
		must(t, master.Close())
		if code := r.wait(); code != 100+int(syscall.SIGHUP) {
			t.Errorf("exit %d, want %d", code, 100+int(syscall.SIGHUP))
		}
	})
}

func TestForwardTerminal(t *testing.T) {
	t.Run("session", func(t *testing.T) {
		master, slave := openPTY(t)
		r := startForward(t, forwardOpts{tty: slave})
		slave.Close()
		r.release(r.line())
		if code := r.wait(); code != 0 {
			t.Fatalf("exit %d", code)
		}
		a, probe := r.agent(), r.cmd.Process.Pid
		if a.SID != probe || a.PGID != probe || a.TIOCGSID != probe || !a.DevTTY {
			t.Errorf("the probe is %d, the agent has %+v", probe, a)
		}
		if len(a.FDs) != 0 {
			t.Errorf("descriptors above 2: %+v", a.FDs)
		}
		master.Close()
	})
	t.Run("keys and size", func(t *testing.T) {
		master, slave := openPTY(t)
		r := startForward(t, forwardOpts{tty: slave}, forwardAgentArg, "terminal")
		slave.Close()
		r.release(r.line())
		waitReady(t, master)
		lines := bufio.NewScanner(master)
		expect := func(want string) {
			t.Helper()
			master.SetReadDeadline(time.Now().Add(guard))
			for lines.Scan() {
				// The terminal shows a typed key as ^C or ^\.
				if got := strings.TrimPrefix(strings.TrimPrefix(lines.Text(), "^C"), `^\`); got == want {
					return
				} else if got != "" {
					t.Fatalf("the agent said %q, want %q", got, want)
				}
			}
			t.Fatalf("the agent did not say %q: %v", want, lines.Err())
		}
		conn, err := master.SyscallConn()
		must(t, err)
		var sizeErr error
		must(t, conn.Control(func(fd uintptr) {
			sizeErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Row: 40, Col: 100})
		}))
		must(t, sizeErr)
		expect("got 28 40 100")
		_, err = master.Write([]byte{3})
		must(t, err)
		expect("got 2 40 100")
		_, err = master.Write([]byte{0x1c})
		must(t, err)
		expect("got 3 40 100")
		// Time for a second delivery, which would come before the next signal.
		time.Sleep(100 * time.Millisecond)
		must(t, r.cmd.Process.Signal(syscall.SIGTERM))
		expect("got 15 40 100")
		if code := r.wait(); code != 42 {
			t.Errorf("exit %d, want the agent's 42", code)
		}
	})
	t.Run("a group leader starts nothing", func(t *testing.T) {
		_, slave := openPTY(t)
		r := startForward(t, forwardOpts{tty: slave, setpgid: true})
		slave.Close()
		r.release(r.line())
		if code := r.wait(); code != exitSetup {
			t.Errorf("exit %d, want %d", code, exitSetup)
		}
		r.noAgent()
	})
}
