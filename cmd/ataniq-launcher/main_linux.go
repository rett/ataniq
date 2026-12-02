package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"

	"ataniq/internal/activation"
	"ataniq/internal/hostlayout"
	"ataniq/internal/launcher"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadunit/systemdmgr"
	"ataniq/internal/peercred"
)

// The seams of the command, which only its tests replace.
var (
	geteuid   = os.Geteuid
	getpid    = os.Getpid
	lookupEnv = os.LookupEnv
	// openSelf opens the command's own executable.
	openSelf = func() (*os.File, error) { return os.Open("/proc/self/exe") }
	// ownCheck checks the command's own executable and hashes it.
	ownCheck = checkOwn
)

// entry is what main runs, and main is its only caller: the start checks of a
// dev build (devStart; none in a release build), then the dev build's own
// command (devCommand; none in a release build), then run. The dev checks are
// composed only here, so a test that calls run meets none of them. hostRoot is
// the one host root of the command, "/" in main.
func entry(hostRoot string, args []string, stdout, stderr io.Writer) int {
	if err := devStart(hostRoot, args, stderr); err != nil {
		return 1
	}
	if code, handled := devCommand(hostRoot, args, stdout, stderr); handled {
		return code
	}
	return run(args, stdout, stderr)
}

func run(args []string, stdout, stderr io.Writer) int {
	req, ok := parseArgs(args)
	if !ok {
		io.WriteString(stderr, usage)
		return 2
	}
	if geteuid() != 0 {
		fmt.Fprintln(stderr, "ataniq-launcher: this command is for root")
		return 1
	}
	if req.serve {
		return serve(stdout, stderr)
	}
	return settle(req.instance, stdout, stderr)
}

// config is the launcher's configuration as the command builds it: the whole
// file system, the layout of this build, the system-scope manager, the kernel's
// peer credentials and clock, the reader of the installed activation record and
// the hash of its own executable (empty for settle, which starts nothing). There
// is no flag or file that sets any of it.
func config(selfSHA256 string) (launcher.Config, error) {
	m, err := systemdmgr.New(systemdmgr.Options{Scope: systemdmgr.SystemScope()})
	if err != nil {
		return launcher.Config{}, fmt.Errorf("the system manager: %w", err)
	}
	return newConfig(launcher.NewSystemUnits(m), selfSHA256), nil
}

// newConfig is config with the manager given: the whole of the configuration
// that needs no root. The activation reader is activation.Load, which verifies
// the record's signature against the root-owned pin itself; nothing else in the
// command names the record.
func newConfig(units launcher.Units, selfSHA256 string) launcher.Config {
	return launcher.Config{
		Root:       "/",
		Layout:     hostlayout.Current(),
		Mode:       hostlayout.Mode,
		Units:      units,
		Peers:      peercred.New(),
		Clock:      launcher.SystemClock{},
		Activation: activation.Load,
		SelfSHA256: selfSHA256,
	}
}

// checkOwn refuses to run when the command's own executable is a build a
// release launcher refuses (a canary, owner-channel or dev launch build, the dev
// mark, build information that cannot be read), by the rule of the launcher's
// mode. It returns the SHA-256 of the executable, hashed from the descriptor
// whose build information it inspected: one open, one read.
func checkOwn() (string, error) {
	f, err := openSelf()
	if err != nil {
		return "", fmt.Errorf("own executable: %w", err)
	}
	defer f.Close()
	return launcher.CheckExecutable(hostlayout.Mode, f)
}

// serve serves the broker socket. A build of its own executable that the rule
// refuses (a tagged or unreadable build, an executable that cannot be opened)
// exits before the socket is taken. A build the rule accepts but that cannot
// be hashed is served with no hash: every start is then refused with
// build-mismatch (Config.SelfSHA256), and stops, observations, fences and
// retires keep working, since a stop must work with no record.
func serve(stdout, stderr io.Writer) int {
	if line := hostlayout.StartLine(); line != "" {
		fmt.Fprintln(stdout, line)
	}
	self, err := ownCheck()
	var ref *launcher.Refusal
	switch {
	case err == nil:
	case errors.As(err, &ref) && ref.Code == brokerwire.CodeBuildMismatch:
		fmt.Fprintf(stderr, "ataniq-launcher: %v: every start is refused with build-mismatch; stops are served\n", err)
		self = ""
	default:
		fmt.Fprintf(stderr, "ataniq-launcher: %v\n", err)
		return 1
	}
	ln, err := inheritedListener(filepath.Join(hostlayout.Current().LauncherSock, launcher.BrokerSocketName))
	if err != nil {
		fmt.Fprintf(stderr, "ataniq-launcher: %v\n", err)
		return 1
	}
	defer ln.Close()
	cfg, err := config(self)
	if err != nil {
		fmt.Fprintf(stderr, "ataniq-launcher: %v\n", err)
		return 1
	}
	srv, err := launcher.New(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "ataniq-launcher: %v\n", err)
		return 1
	}
	defer srv.Close()
	if deg, why := srv.Degraded(); deg {
		fmt.Fprintf(stderr, "ataniq-launcher: the consumed record is not trusted (%s): starts, observations, fences and retires are refused\n", why)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := srv.Serve(ctx, ln); err != nil {
		fmt.Fprintf(stderr, "ataniq-launcher: %v\n", err)
		return 1
	}
	return 0
}

func settle(instance string, stdout, stderr io.Writer) int {
	cfg, err := config("")
	if err != nil {
		fmt.Fprintf(stderr, "ataniq-launcher: %v\n", err)
		return 1
	}
	if err := launcher.Settle(cfg, instance, stdout); err != nil {
		fmt.Fprintf(stderr, "ataniq-launcher: %v\n", err)
		return 1
	}
	return 0
}

// inheritedListener takes the one descriptor the system manager passes in
// under the name ataniq-broker, checks it (a listening Unix stream socket bound
// to want) and builds the listener on a duplicate of it. It binds nothing and
// never unlinks the path. The socket-activation variables are removed from the
// environment afterwards.
func inheritedListener(want string) (net.Listener, error) {
	fd := listenFDsStart
	var got string
	if sa, err := unix.Getsockname(fd); err == nil {
		if u, ok := sa.(*unix.SockaddrUnix); ok {
			got = u.Name
		}
	}
	if err := checkInherited(lookupEnv, getpid(), got, want); err != nil {
		return nil, err
	}
	for _, o := range []struct {
		opt, val int
		what     string
	}{{unix.SO_DOMAIN, unix.AF_UNIX, "a Unix-domain socket"}, {unix.SO_TYPE, unix.SOCK_STREAM, "a stream socket"}, {unix.SO_ACCEPTCONN, 1, "a listening socket"}} {
		v, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, o.opt)
		if err != nil || v != o.val {
			return nil, fmt.Errorf("the inherited descriptor is not %s", o.what)
		}
	}
	unix.CloseOnExec(fd)
	f := os.NewFile(uintptr(fd), brokerName)
	ln, err := net.FileListener(f)
	f.Close()
	if err != nil {
		return nil, fmt.Errorf("the inherited descriptor is not a usable listener: %w", err)
	}
	for _, k := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
		os.Unsetenv(k)
	}
	return ln, nil
}
