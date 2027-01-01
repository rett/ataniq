package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ataniq/internal/holderctl"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/localagent"
)

// The programs of the end-to-end test. They are the real ones, built from this
// tree. Only the client's pin is another: it names the stand-in.

const (
	pinPackage    = "ataniq/internal/localagent"
	standin       = "standin"
	deadProxy     = "deadproxy"
	fakeSystemctl = "systemctl"
)

var realPrograms = []string{"ataniq", probeProgram, holderProgram, egressProgram, consoleProgram}

// buildPrograms builds the stand-ins and then the real programs into dir. It
// fails unless the programs that judge the client carry the stand-in's pin: the
// linker says nothing when a variable of -X is not there.
func buildPrograms(t *testing.T, dir string) {
	t.Helper()
	build := func(flags []string, packages ...string) {
		t.Helper()
		// The version control stamp is how the programs know each other.
		argv := append([]string{"build", "-buildvcs=true", "-o", dir + "/"}, flags...)
		cmd := exec.Command("go", append(argv, packages...)...)
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=", "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("building %v: %v\n%s", packages, err, out)
		}
		for _, p := range packages {
			// A start refuses a program that the user's group may change.
			if err := os.Chmod(filepath.Join(dir, filepath.Base(p)), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	build(nil, "./testdata/"+standin, "./testdata/"+deadProxy, "./testdata/"+fakeSystemctl)
	digest := fileDigest(t, filepath.Join(dir, standin))
	var packages []string
	for _, p := range realPrograms {
		packages = append(packages, "ataniq/cmd/"+p)
	}
	build([]string{"-ldflags=-X " + pinPackage + ".pinVersion=" + clientVersion + " -X " + pinPackage + ".pinSHA256=" + digest}, packages...)
	for _, p := range []string{"ataniq", holderProgram} {
		if err := checkPin(filepath.Join(dir, p), clientVersion, digest); err != nil {
			t.Fatalf("the program %s does not take the stand-in for the client: %v", p, err)
		}
	}
}

func fileDigest(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func checkPin(program, version, digest string) error {
	for name, want := range map[string]string{"pinVersion": version, "pinSHA256": digest} {
		got, err := linkedString(program, pinPackage+"."+name)
		if err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("%s is %q, not %q", name, got, want)
		}
	}
	return nil
}

// linkedString reads the first value of a string variable out of a program for
// linux/amd64.
func linkedString(program, name string) (string, error) {
	f, err := elf.Open(program)
	if err != nil {
		return "", err
	}
	defer f.Close()
	symbols, err := f.Symbols()
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(symbols, func(s elf.Symbol) bool { return s.Name == name })
	if i < 0 {
		return "", fmt.Errorf("it has no variable %s", name)
	}
	at := func(addr, n uint64) ([]byte, error) {
		for _, p := range f.Progs {
			if p.Type == elf.PT_LOAD && addr >= p.Vaddr && addr+n <= p.Vaddr+p.Filesz {
				b := make([]byte, n)
				_, err := p.ReadAt(b, int64(addr-p.Vaddr))
				return b, err
			}
		}
		return nil, fmt.Errorf("the value of %s is not in the file", name)
	}
	head, err := at(symbols[i].Value, 16) // the address and the length
	if err != nil {
		return "", err
	}
	text, err := at(binary.LittleEndian.Uint64(head), min(binary.LittleEndian.Uint64(head[8:]), 1<<10))
	return string(text), err
}

// shortDir is a private folder with a name that leaves room for a socket's path.
// It is not in /tmp or /dev/shm: the sandbox has its own /tmp and /dev, and
// refuses to start for a home that lies below one of them.
// The caller removes it.
func shortDir(t *testing.T) string {
	t.Helper()
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(cache, "e2e-")
	if err == nil {
		dir, err = filepath.EvalSymlinks(dir)
	}
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// The parts of the end-to-end test that need no sandbox and no systemd, so that
// a mistake in them shows before somebody runs it.
func TestEndToEndParts(t *testing.T) {
	dir := shortDir(t)
	t.Cleanup(func() { os.RemoveAll(dir) })
	bin := filepath.Join(dir, "bin")
	buildPrograms(t, bin)

	t.Run("a wrong pin is found", func(t *testing.T) {
		program, digest := filepath.Join(bin, "ataniq"), fileDigest(t, filepath.Join(bin, standin))
		for name, err := range map[string]error{
			"version":    checkPin(program, "9.9.8", digest),
			"digest":     checkPin(program, clientVersion, strings.Repeat("0", 64)),
			"no program": checkPin(filepath.Join(bin, "nothing"), clientVersion, digest),
			"no pin":     checkPin(filepath.Join(bin, deadProxy), clientVersion, digest),
		} {
			if err == nil {
				t.Errorf("%s: no error", name)
			}
		}
	})
	t.Run("the stand-in answers", func(t *testing.T) { standinAnswers(t, bin, dir) })
	t.Run("the stand-in does a job", func(t *testing.T) { standinDoesJobs(t, bin, dir) })
	t.Run("the stand-in looks for a trace", func(t *testing.T) { standinLooksForATrace(t, bin, dir) })
	t.Run("the units of the package are left alone", func(t *testing.T) { packageUnitsLeftAlone(t, bin, dir) })
	t.Run("the dead proxy", func(t *testing.T) { deadProxyIsDead(t, bin, dir) })
	t.Run("the console in a window", func(t *testing.T) { consoleInAWindow(t, bin, dir) })
}

func standinAnswers(t *testing.T, bin, dir string) {
	site := httptest.NewTLSServer(http.NotFoundHandler())
	defer site.Close()
	ca := filepath.Join(dir, "ca.pem")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: site.Certificate().Raw})
	if err := os.WriteFile(ca, cert, 0o600); err != nil {
		t.Fatal(err)
	}
	proxy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	go func() {
		for {
			c, err := proxy.Accept()
			if err != nil {
				return
			}
			go smallProxy(c, site.Listener.Addr().String())
		}
	}()
	work := filepath.Join(dir, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	w := openWindow(t, t, []string{"HTTPS_PROXY=http://" + proxy.Addr().String(), "SSL_CERT_FILE=" + ca},
		"/usr/bin/env", "-C", work, filepath.Join(bin, standin), "--one", "two")
	id := standinID(t, w, answerLimit)
	for _, tc := range []struct{ question, want string }{
		{"id", id},
		{"say hello there", "HELLO THERE"},
		{"write note.txt two words", "written"},
		{"write no/note.txt two words", "failed: no such file or directory"},
		{"look note.txt", "it is there"},
		{"folder deep/er", "made"},
		{"write deep/er/note.txt two words", "written"},
		{"folder note.txt/er", "failed: not a directory"},
		{"arguments", `["--one" "two"]`},
		{"look " + dir + "/nothing", "failed: no such file or directory"},
		{"connect tcp " + proxy.Addr().String(), "connected"},
		{"connect unix " + dir + "/nothing", "failed: no such file or directory"},
		{"lookup localhost", "found "},
		{"vsock", ""},
		{"tunnel example.com:443", "tunnel and TLS handshake done"},
		{"tunnel refused.invalid:443", "the proxy refused with 403"},
		{"tunnel closed.invalid:443", "the connection was closed without an answer"},
		{"dance", "not a question"},
	} {
		if got := w.ask(t, answerLimit, tc.question); !strings.HasPrefix(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.question, got, tc.want)
		}
	}
	for file, want := range map[string]string{"note.txt": "two words\n", "started": id + "\n"} {
		if got, err := os.ReadFile(filepath.Join(work, file)); string(got) != want {
			t.Errorf("%s holds %q (%v), want %q", file, got, err, want)
		}
	}
	w.close(t)
}

// smallProxy opens a tunnel to site for example.com, gives closed.invalid no
// answer and refuses all else.
func smallProxy(c net.Conn, site string) {
	defer c.Close()
	r := bufio.NewReader(c)
	req, err := http.ReadRequest(r)
	if err == nil && req.Host == "closed.invalid:443" {
		return
	}
	if err != nil || req.Host != "example.com:443" {
		io.WriteString(c, "HTTP/1.1 403 Forbidden\r\n\r\n")
		return
	}
	up, err := net.Dial("tcp", site)
	if err != nil {
		return
	}
	defer up.Close()
	io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
	go io.Copy(up, r)
	io.Copy(c, up)
}

func deadProxyIsDead(t *testing.T, bin, dir string) {
	folder := filepath.Join(dir, "ataniq/egress/x")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(bin, deadProxy), "x", localagent.Access{}.Digest())
	cmd.Env = []string{"XDG_RUNTIME_DIR=" + dir}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	var conn net.Conn
	if !until(t, answerLimit, func() (ok bool) {
		var err error
		conn, err = net.Dial("unix", folder+"/egress.sock")
		return err == nil
	}) {
		t.Fatal("it does not listen")
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(answerLimit))
	if n, err := conn.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Errorf("it gave %d bytes and %v, want an end and nothing before it", n, err)
	}
	policy, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderSocket)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), answerLimit)
	defer cancel()
	head, err := askTunnel(ctx, folder+"/egress.sock", policy.TunnelHosts()[0]+":443")
	if err == nil {
		err = policy.CheckProxyAnswer(head, 403)
	}
	if err != nil {
		t.Errorf("asked for the provider: %v", err)
	}
}

// consoleInAWindow drives the real console and holder as the end-to-end test
// does. The holder's scratch mode runs the stand-in here, with no sandbox.
func consoleInAWindow(t *testing.T, bin, dir string) {
	if (realHost{}).Setting("dev.tty.legacy_tiocsti") == "1" {
		t.Skip("the holder starts nothing without a sandbox while dev.tty.legacy_tiocsti is 1")
	}
	for _, d := range []string{"state", "run", "tree"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	state, run := filepath.Join(dir, "state"), filepath.Join(dir, "run")
	ctl := holderctl.Client{State: state, Runtime: run}
	hold, err := ctl.NextEpoch()
	if err != nil {
		t.Fatal(err)
	}
	hold.Release()
	holder := exec.Command(filepath.Join(bin, holderProgram), "--scratch", "--role", "scratch/e2e", "--epoch", "1",
		"--launch-intent", "e2e", "--runtime", "scratch", "--runtime-version", "0", "--profile-digest", "none",
		"--tree", filepath.Join(dir, "tree"), "--state-dir", state, "--runtime-dir", run,
		"--role-lock", state+"/role.lock", "--daemon-lock", state+"/daemon.lock",
		"--cols", strconv.Itoa(windowCols), "--rows", strconv.Itoa(windowRows), "--", filepath.Join(bin, standin))
	var said strings.Builder
	holder.Stderr = &said
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { holder.Wait(); close(ended) }()
	defer func() {
		ctl.Stop(1)
		select {
		case <-ended:
		case <-time.After(answerLimit):
			holder.Process.Kill()
			<-ended
		}
	}()
	if !until(t, answerLimit, func() bool { _, err := ctl.Status(1); return err == nil }) {
		holder.Process.Kill()
		<-ended
		t.Fatalf("the holder does not answer: %s", said.String())
	}
	open := func() *window {
		ticket, err := ctl.Ticket(1, wire.RoleWriter)
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(run, "ticket")
		if err := writeTicket(file, ticket); err != nil {
			t.Fatal(err)
		}
		return openWindow(t, t, windowEnv, filepath.Join(bin, consoleProgram), "--attach", run, "--ticket-file", file, "--agent", "e2e")
	}
	w := open()
	id := standinID(t, w, answerLimit)
	w.toAgent(t)
	if got := w.ask(t, answerLimit, "say hello there"); got != "HELLO THERE" {
		t.Errorf("the answer is %q", got)
	}
	w.close(t)
	if !until(t, answerLimit, func() bool { st, err := ctl.Status(1); return err == nil && !st.WriterPresent }) {
		t.Fatal("the closed window still has its place")
	}
	w = open()
	w.toAgent(t)
	if got := w.ask(t, answerLimit, "id"); got != id {
		t.Errorf("the agent is %s after the window was opened again, and was %s", got, id)
	}
}
