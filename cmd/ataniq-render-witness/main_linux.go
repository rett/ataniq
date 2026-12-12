// Command ataniq-render-witness serves the render broker's witness (package
// internal/renderbroker/witnessd) under its own account: the witness
// domain, its journal and the generation counter, in the witness's state
// folder, on the socket the system manager made and passed in. Only the
// broker's account may connect.
//
// Usage: ataniq-render-witness serve
//
// It takes every name from internal/hostlayout: the state folder, the socket
// folder and the accounts of the witness and the broker. It refuses to run
// as root, as another account than the witness's, or when the broker's
// account is root or its own. It stops on SIGTERM or SIGINT. A dev launch
// build first prints the dev mark line and refuses a host with a production
// marker and an executable that is not the dev render witness in the dev
// folder (devlaunch_linux.go).
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"os/user"
	"strconv"
	"syscall"

	"ataniq/internal/activation"
	"ataniq/internal/activation/selfcheck"
	"ataniq/internal/hostlayout"
	"ataniq/internal/peercred"
	"ataniq/internal/renderbroker/witnessd"
)

const usage = "usage: ataniq-render-witness serve"

// host is what the command reads of the system; a test replaces it.
type host interface {
	selfcheck.Source
	Geteuid() int
	// LookupUser answers an account's user and primary group.
	LookupUser(name string) (uid, gid uint32, err error)
	// Inherited takes the witness socket (witnessd.Inherited).
	Inherited(socketPath string, brokerGID uint32) (net.Listener, error)
	// Peer reads each connection's peer.
	Peer() peercred.Reader
	// Unsetenv drops the activation variables once the socket is taken.
	Unsetenv(key string) error
}

type realHost struct{ selfcheck.System }

func (realHost) Geteuid() int { return os.Geteuid() }

func (realHost) LookupUser(name string) (uint32, uint32, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, 0, err
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return 0, 0, fmt.Errorf("user %s: uid %q", name, u.Uid)
	}
	gid, err := strconv.ParseUint(u.Gid, 10, 32)
	if err != nil {
		return 0, 0, fmt.Errorf("user %s: gid %q", name, u.Gid)
	}
	return uint32(uid), uint32(gid), nil
}

func (realHost) Inherited(socketPath string, brokerGID uint32) (net.Listener, error) {
	return witnessd.Inherited(socketPath, brokerGID)
}

func (realHost) Peer() peercred.Reader     { return peercred.New() }
func (realHost) Unsetenv(key string) error { return os.Unsetenv(key) }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	code := entry(ctx, "/", os.Args[1:], os.Stderr)
	stop()
	os.Exit(code)
}

// entry is what main runs: the start check of a dev launch build (devStart;
// none in any other build), then the command on the real host and this
// build's layout. main is its only caller, so every test that calls run runs
// the command without the dev check. hostRoot is the root of the host's
// files, "/" for main. A refused dev start answers 1.
func entry(ctx context.Context, hostRoot string, args []string, stderr io.Writer) int {
	if err := devStart(hostRoot, args, stderr); err != nil {
		return 1
	}
	return run(ctx, args, stderr, realHost{}, hostlayout.Current())
}

// run serves until ctx ends. It answers 2 for a wrong use, 1 for a refusal
// or a failure and 0 after a clean stop.
func run(ctx context.Context, args []string, stderr io.Writer, h host, layout hostlayout.Layout) int {
	if len(args) != 1 || args[0] != "serve" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	if err := serve(ctx, stderr, h, layout); err != nil {
		fmt.Fprintf(stderr, "ataniq-render-witness: %v\n", err)
		return 1
	}
	return 0
}

func serve(ctx context.Context, stderr io.Writer, h host, layout hostlayout.Layout) error {
	if err := selfcheck.Check(h, stderr, activation.ExeRenderWitness); err != nil {
		return err
	}
	self := h.Geteuid()
	if self == 0 {
		return errors.New("refused: the witness never runs as root")
	}
	witnessUID, _, err := h.LookupUser(layout.RenderWitnessUser)
	if err != nil {
		return fmt.Errorf("the witness's account: %w", err)
	}
	if int(witnessUID) != self {
		return fmt.Errorf("refused: running as user %d, not the witness's account %s", self, layout.RenderWitnessUser)
	}
	brokerUID, brokerGID, err := h.LookupUser(layout.RenderUser)
	if err != nil {
		return fmt.Errorf("the broker's account: %w", err)
	}
	if brokerUID == 0 || int(brokerUID) == self {
		return fmt.Errorf("refused: the broker's account %s is root or the witness's own", layout.RenderUser)
	}
	l, err := h.Inherited(witnessd.SocketPath(layout.RenderWitnessSocketDir), brokerGID)
	if err != nil {
		return err
	}
	defer l.Close()
	for _, key := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
		if err := h.Unsetenv(key); err != nil {
			return err
		}
	}
	w, err := witnessd.Open(layout.RenderWitnessStateDir)
	if err != nil {
		return err
	}
	defer w.Close()
	srv, err := witnessd.NewServer(witnessd.Config{Witness: w, BrokerUID: brokerUID, Peer: h.Peer(),
		Log: func(format string, a ...any) { fmt.Fprintf(stderr, format+"\n", a...) }})
	if err != nil {
		return err
	}
	return srv.Serve(ctx, l)
}
