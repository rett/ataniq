package main

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/peercred"

	"golang.org/x/sys/unix"
)

func realPeers() peercred.Reader { return peercred.New() }

func init() {
	// The real hardening, then what is left: the dumpable flag and the
	// environment. run stops at its terminal check, with stdin and stdout
	// that are not terminals.
	childModes["harden"] = func() int {
		d := &deps{
			stdin: nil, stdout: nil, stderr: os.Stderr,
			dumpable: setNonDumpable, environ: os.Environ, setEnv: clearEnv,
			isTerminal: isTerminal,
		}
		code := run([]string{"ataniq-desk", "-c", "ls"}, d)
		v, _ := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
		os.Stdout.WriteString("exit=" + strconv.Itoa(code) + "\ndumpable=" + strconv.Itoa(v) + "\n")
		for _, kv := range os.Environ() {
			os.Stdout.WriteString("env=" + kv + "\n")
		}
		return 0
	}

	n4Case("BrokerNotDumpable", func(t *testing.T) {
		out := runChild(t, "harden", []string{"TERM=xterm", "PATH=/bin"})
		if got := out["dumpable"]; len(got) != 1 || got[0] != "0" {
			t.Fatalf("dumpable after run = %v, want [0]", got)
		}
		// It is the first thing run does, before it reads anything.
		d, _, steps := testDeps(t, nil, nil, nil, 0)
		d.isTerminal = func(*os.File) bool { return false }
		if code := run(nil, d); code != exitRefused {
			t.Fatalf("exit %d", code)
		}
		if got := strings.Join(*steps, ","); got != "dumpable,env,terminal" {
			t.Fatalf("steps = %s", got)
		}
		// A failure to clear the flag stops the broker before anything else.
		d, _, steps = testDeps(t, nil, nil, nil, 0)
		d.dumpable = func() error { return errors.New("no") }
		if code := run(nil, d); code != exitFailed || strings.Join(*steps, ",") != "dumpable" {
			t.Fatalf("exit %d, steps %v", code, *steps)
		}
	})

	n4Case("EnvCleared", func(t *testing.T) {
		hostile := []string{
			"LD_PRELOAD=/nonexistent/x.so", "LD_LIBRARY_PATH=/x", "HOME=/x", "PATH=/x", "SHELL=/x", "LANG=C",
			"SSH_ORIGINAL_COMMAND=id", "SSH_AUTH_SOCK=/x", "SSH_CONNECTION=1 2 3 4", "GOTRACEBACK=crash", "GODEBUG=x=1",
		}
		for _, c := range []struct{ term, want string }{
			{"xterm-kitty", "xterm-kitty"}, {"tmux-256color", "tmux-256color"},
			{"evil\x1b]52;c;x\x07", defaultTerm}, {"", defaultTerm}, {"xterm-256color; id", defaultTerm},
		} {
			out := runChild(t, "harden", append(slices.Clone(hostile), "TERM="+c.term))
			if got := out["env"]; len(got) != 1 || got[0] != "TERM="+c.want {
				t.Errorf("TERM=%q: environment %q, want only TERM=%s", c.term, got, c.want)
			}
		}
		if out := runChild(t, "harden", hostile); len(out["env"]) != 1 || out["env"][0] != "TERM="+defaultTerm {
			t.Errorf("no TERM: environment %q", out["env"])
		}
		// The fake sees what run asks for: the checked value, nothing else.
		d, _, _ := testDeps(t, nil, nil, nil, 0)
		var set []string
		d.setEnv = func(term string) error { set = append(set, term); return nil }
		d.environ = func() []string { return append(slices.Clone(hostile), "TERM=screen") }
		d.isTerminal = func(*os.File) bool { return false }
		run(nil, d)
		if !slices.Equal(set, []string{"screen"}) {
			t.Fatalf("setEnv calls = %q", set)
		}
	})

	n4Case("NoTerminalRefused", func(t *testing.T) {
		pr, pw, _ := os.Pipe()
		null, _ := os.Open("/dev/null")
		reg, _ := os.Open("/proc/self/exe")
		master, slave := openPty(t)
		_ = master
		defer func() { pr.Close(); pw.Close(); null.Close(); reg.Close() }()
		if !isTerminal(slave) || isTerminal(pr) || isTerminal(pw) || isTerminal(null) || isTerminal(reg) || isTerminal(nil) {
			t.Fatalf("isTerminal: pty %v pipe %v null %v file %v", isTerminal(slave), isTerminal(pr), isTerminal(null), isTerminal(reg))
		}
		stub := newDaemonStub(t)
		for _, c := range []struct {
			name          string
			stdin, stdout *os.File
		}{
			{"pipes", pr, pw}, {"null", null, null}, {"files", reg, reg},
			{"stdout only", pr, slave}, {"stdin only", slave, pw}, {"no files", nil, nil},
		} {
			d, errs, steps := testDeps(t, c.stdin, c.stdout, stub, uint32(os.Getuid()))
			if code := run([]string{"ataniq-desk", "-c", "whatever"}, d); code != exitRefused {
				t.Errorf("%s: exit %d", c.name, code)
			}
			if got := strings.Join(*steps, ","); got != "dumpable,env,terminal" {
				t.Errorf("%s: steps %s: the broker went on without a terminal", c.name, got)
			}
			if !strings.Contains(errs.String(), "terminal is required") {
				t.Errorf("%s: no reason given: %q", c.name, errs.String())
			}
		}
		if stub.accepted() != 0 {
			t.Fatal("the broker connected to the daemon without a terminal")
		}
	})

	n4Case("DaemonUIDChecked", func(t *testing.T) {
		me := uint32(os.Getuid())
		c := conf{socket: "/x/desk.sock", uid: 4242}
		// A fake reader over net.Pipe: the wrong user gets no byte, and the
		// connection is closed.
		for _, tc := range []struct {
			name string
			fake *peercred.Fake
			ok   bool
		}{
			{"right user", &peercred.Fake{Cred: peercred.Cred{UID: 4242}}, true},
			{"other user", &peercred.Fake{Cred: peercred.Cred{UID: 4243}}, false},
			{"root", &peercred.Fake{Cred: peercred.Cred{UID: 0}}, false},
			{"unreadable", &peercred.Fake{Err: peercred.ErrNoPidfd}, false},
		} {
			ours, theirs := net.Pipe()
			got := make(chan []byte, 1)
			go func() {
				b := make([]byte, 64)
				n, _ := theirs.Read(b)
				got <- b[:n]
			}()
			conn, err := connectDaemon(func(string) (net.Conn, error) { return ours, nil }, tc.fake, c)
			if tc.ok != (err == nil) {
				t.Fatalf("%s: err = %v", tc.name, err)
			}
			if tc.ok {
				conn.Close()
			}
			if b := <-got; len(b) != 0 {
				t.Errorf("%s: %d bytes reached the daemon", tc.name, len(b))
			}
			if !tc.ok {
				if _, werr := ours.Write([]byte("x")); werr == nil {
					t.Errorf("%s: the connection was left open", tc.name)
				}
			}
		}
		if _, err := connectDaemon(func(string) (net.Conn, error) { return nil, errors.New("down") }, &peercred.Fake{}, c); err == nil {
			t.Error("a failed dial was accepted")
		}
		// A connection that is not a unix one has no credentials: refused by
		// the real reader.
		ours, theirs := net.Pipe()
		defer theirs.Close()
		if _, err := connectDaemon(func(string) (net.Conn, error) { return ours, nil }, peercred.New(), c); !errors.Is(err, peercred.ErrNotUnix) {
			t.Errorf("net.Pipe with the real reader: %v", err)
		}
		// The real reader over a real socket: the stub runs as this user.
		stub := newDaemonStub(t)
		conn, err := connectDaemon(dialUnix, peercred.New(), conf{socket: stub.path, uid: me})
		if err != nil {
			t.Fatalf("own user: %v", err)
		}
		conn.Close()
		if _, err := connectDaemon(dialUnix, peercred.New(), conf{socket: stub.path, uid: me + 1}); !errors.Is(err, errNotDaemon) {
			t.Fatalf("other user: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
		if b := stub.received(); len(b) != 0 {
			t.Fatalf("%d bytes reached the stub", len(b))
		}
		// Through run: a wrong daemon user ends before the session, and the
		// terminal's screen was never taken over.
		master, slave := openPty(t)
		out := newSink(master)
		d, errs, steps := testDeps(t, slave, slave, stub, me+1)
		if code := run(nil, d); code != exitNotReady {
			t.Fatalf("run with the wrong daemon user: exit %d (%s)", code, errs)
		}
		if got := strings.Join(*steps, ","); got != "dumpable,env,terminal,config,connect" {
			t.Fatalf("steps = %s", got)
		}
		time.Sleep(20 * time.Millisecond)
		if s := out.String(); strings.Contains(s, "\x1b[?1049h") {
			t.Errorf("the screen was drawn: %q", s)
		}
		if len(stub.received()) != 0 {
			t.Error("bytes reached the daemon")
		}
	})

	n4Case("OriginalCommandIgnored", func(t *testing.T) {
		stub := newDaemonStub(t)
		var results []string
		for _, args := range [][]string{nil, {"-ataniq-desk"}, {"/usr/lib/ataniq/ataniq-desk", "-c", "/bin/sh -c 'id; cat /etc/shadow'"}, {"x", "render"}, {"x", "-c", "render"}} {
			d, errs, steps := testDeps(t, nil, nil, stub, uint32(os.Getuid()))
			d.environ = func() []string { return []string{"SSH_ORIGINAL_COMMAND=/bin/sh -c 'touch /tmp/pwned'", "TERM=xterm"} }
			var set []string
			d.setEnv = func(term string) error { set = append(set, term); return nil }
			code := run(args, d)
			results = append(results, strings.Join(*steps, ",")+"|"+errs.String()+"|"+strconv.Itoa(code)+"|"+strings.Join(set, ","))
		}
		for i, r := range results {
			if r != results[0] {
				t.Errorf("run %d differs: %q vs %q", i, r, results[0])
			}
		}
		// Nothing but main hands the process's arguments on, and no file
		// names the variable.
		fset := token.NewFileSet()
		files, _ := filepath.Glob("*.go")
		for _, name := range files {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(fset, name, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.BasicLit:
					if n.Kind == token.STRING && strings.Contains(n.Value, "SSH_ORIGINAL_COMMAND") {
						t.Errorf("%s names SSH_ORIGINAL_COMMAND", name)
					}
				case *ast.SelectorExpr:
					if x, ok := n.X.(*ast.Ident); ok && x.Name == "os" && n.Sel.Name == "Args" && name != "main_linux.go" {
						t.Errorf("%s reads os.Args", name)
					}
				}
				return true
			})
		}
	})

	n4Case("HangupExits", func(t *testing.T) {
		stub := newDaemonStub(t)
		start := func(t *testing.T) (master *os.File, out *sink, done chan int) {
			master, slave := openPty(t)
			out = newSink(master)
			d, errs, _ := testDeps(t, slave, slave, stub, uint32(os.Getuid()))
			done = make(chan int, 1)
			go func() { code := run([]string{"ataniq-desk"}, d); _ = errs; done <- code }()
			waitFor(t, "the broker's screen", func() bool { return strings.Contains(out.String(), "ataniq-desk") })
			return master, out, done
		}
		wait := func(t *testing.T, what string, done chan int) {
			t.Helper()
			select {
			case code := <-done:
				if code != exitOK {
					t.Errorf("%s: exit %d", what, code)
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("%s: the broker did not exit", what)
			}
		}
		// SIGHUP: the process receives it, the broker leaves, the process lives.
		_, out, done := start(t)
		if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
			t.Fatal(err)
		}
		wait(t, "SIGHUP", done)
		// The master's reader runs on its own: the restore may not be read yet.
		waitFor(t, "the terminal to be given back", func() bool { return strings.Contains(out.String(), "\x1b[?1049l") })
		// SIGTERM the same.
		_, _, done = start(t)
		syscall.Kill(os.Getpid(), syscall.SIGTERM)
		wait(t, "SIGTERM", done)
		// The terminal goes away (the ssh session ends): a read error.
		master, _, done := start(t)
		master.Close()
		wait(t, "terminal read error", done)
		// And a q ends it, a paste with a q in it does not.
		master, _, done = start(t)
		master.WriteString("hello q world")
		select {
		case <-done:
			t.Fatal("a paste that holds a q ended the broker")
		case <-time.After(150 * time.Millisecond):
		}
		master.WriteString("q")
		wait(t, "q", done)
		// The daemon closing its end ends it, with an error.
		stub2 := newDaemonStub(t)
		master2, slave2 := openPty(t)
		out2 := newSink(master2)
		d, _, _ := testDeps(t, slave2, slave2, stub2, uint32(os.Getuid()))
		done2 := make(chan int, 1)
		go func() { done2 <- run(nil, d) }()
		waitFor(t, "the screen", func() bool { return strings.Contains(out2.String(), "ataniq-desk") })
		stub2.ln.Close()
		stub2.closeAll()
		select {
		case code := <-done2:
			if code != exitFailed {
				t.Errorf("daemon gone: exit %d", code)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("the broker outlived the daemon's connection")
		}
	})

	n4Case("NoSubprocess", func(t *testing.T) {
		fset := token.NewFileSet()
		files, _ := filepath.Glob("*.go")
		seen := 0
		for _, name := range files {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			seen++
			f, err := parser.ParseFile(fset, name, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range f.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				if (p == "os/exec" || p == "plugin" || p == "C") && !execAllowed[name] {
					t.Errorf("%s imports %s", name, p)
				}
			}
			ast.Inspect(f, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				x, _ := sel.X.(*ast.Ident)
				if x == nil {
					return true
				}
				switch x.Name + "." + sel.Sel.Name {
				case "os.StartProcess", "os.FindProcess", "syscall.Exec", "syscall.ForkExec", "syscall.StartProcess", "unix.Exec", "unix.Execve", "unix.Execveat", "unix.ForkExec":
					if !execAllowed[name] {
						t.Errorf("%s calls %s.%s", name, x.Name, sel.Sel.Name)
					}
				}
				return true
			})
		}
		if seen < 5 {
			t.Fatalf("read %d files", seen)
		}
	})
}

// execAllowed names the files that may start a process: the one that starts
// the renderers, from the broker's own binary.
var execAllowed = map[string]bool{"views_linux.go": true}
