package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"syscall"

	"ataniq/internal/activation"
	"ataniq/internal/activation/selfcheck"
	"ataniq/internal/egressproxy"
	"ataniq/internal/hostlayout"
)

// egressFDName is the egress proxy's listening socket in LISTEN_FDNAMES,
// the FileDescriptorName= of its socket unit.
const egressFDName = "ataniq-render-egress"

// egressSetup is what the egress proxy serves: its configuration and the
// address its inherited socket must listen on.
type egressSetup struct {
	Config egressproxy.Config
	Listen netip.AddrPort
}

// egressEnv is what serveEgress reads of its process: the activation
// variables and the inherited descriptor.
type egressEnv interface {
	LookupEnv(string) (string, bool)
	Getpid() int
	// Listener takes the inherited descriptor fd as a listener.
	Listener(fd int) (net.Listener, error)
}

// egressOptions are the parts a test replaces; nil fields take the real
// ones.
type egressOptions struct {
	config func() (egressSetup, error)
	env    egressEnv
}

var errEgressUnwired = errors.New("refused: egress is not wired to a network policy yet")

// unwiredEgress is the real configuration until the task egress-wire, which
// replaces it: it looks up sandboxnet.LookupPolicy(sandboxnet.ManagedPolicy)
// and refuses a policy that has no proxy or is not Ready, so the proxy
// always serves the managed policy's list; it dials through
// transport.NewPinnedDialer(policy.TunnelHosts()), listens on
// policy.ProxyHostAddr(), signs with policy.EgressSignature(), bounds a dial
// by sandboxnet.ProxyDialTimeout, and checks that the proxy runs as its own
// account, RenderEgressUser. Until then the command refuses to serve.
func unwiredEgress() (egressSetup, error) { return egressSetup{}, errEgressUnwired }

// realEgressEnv is the process's own environment and descriptors.
type realEgressEnv struct{}

func (realEgressEnv) LookupEnv(key string) (string, bool) { return os.LookupEnv(key) }
func (realEgressEnv) Getpid() int                         { return os.Getpid() }

// Listener takes fd when it is a listening IPv4 stream socket. The
// descriptor stays open only when a socket-option check refuses it (an
// option that cannot be read or does not match); in every other case fd is
// closed, and on success the listener holds a copy of it.
func (realEgressEnv) Listener(fd int) (net.Listener, error) {
	for _, c := range []struct {
		opt, want int
		what      string
	}{
		{syscall.SO_TYPE, syscall.SOCK_STREAM, "not a stream socket"},
		{syscall.SO_DOMAIN, syscall.AF_INET, "not an IPv4 socket"},
		{syscall.SO_ACCEPTCONN, 1, "not listening"},
	} {
		v, err := syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, c.opt)
		if err != nil {
			return nil, fmt.Errorf("descriptor %d: %w", fd, err)
		}
		if v != c.want {
			return nil, fmt.Errorf("descriptor %d is %s", fd, c.what)
		}
	}
	f := os.NewFile(uintptr(fd), egressFDName)
	l, err := net.FileListener(f)
	f.Close()
	if err != nil {
		return nil, fmt.Errorf("descriptor %d: %w", fd, err)
	}
	return l, nil
}

// serveEgress serves the egress proxy until ctx ends. In this order it
// verifies its running image, refuses root and the render accounts, takes
// its configuration (the real one refuses until egress-wire, before any
// descriptor is touched), takes its one inherited socket, which must listen
// on the configured IPv4 address and port, and serves. Every refusal's text
// starts with "refused:". Journal lines go to stderr unless the
// configuration names its own Log.
func serveEgress(ctx context.Context, stderr io.Writer, h host, l hostlayout.Layout, o egressOptions) error {
	if err := selfcheck.Check(h, stderr, activation.ExeRender); err != nil {
		return err
	}
	if err := checkEgressAccount(h, l); err != nil {
		return err
	}
	config := o.config
	if config == nil {
		config = unwiredEgress
	}
	setup, err := config()
	if err != nil {
		if strings.HasPrefix(err.Error(), "refused:") {
			return err
		}
		return fmt.Errorf("refused: the egress configuration: %w", err)
	}
	env := o.env
	if env == nil {
		env = realEgressEnv{}
	}
	ln, err := egressListener(env, setup.Listen)
	if err != nil {
		return err
	}
	defer ln.Close()
	c := setup.Config
	if c.Log == nil {
		out := &lockedWriter{w: stderr}
		c.Log = func(line string) { fmt.Fprintln(out, line) }
	}
	srv, err := egressproxy.New(c)
	if err != nil {
		return fmt.Errorf("refused: %w", err)
	}
	return srv.Serve(ctx, ln)
}

// checkEgressAccount refuses root and the accounts of the broker, its
// witness and the anchor relay; an account that cannot be looked up
// refuses too.
func checkEgressAccount(h host, l hostlayout.Layout) error {
	self := h.Geteuid()
	if self == 0 {
		return errors.New("refused: the egress proxy does not run as root")
	}
	for _, name := range []string{l.RenderUser, l.RenderWitnessUser, l.RenderAnchorRelayUser} {
		uid, _, err := h.LookupUser(name)
		if err != nil {
			return fmt.Errorf("refused: the account %q: %v", name, err)
		}
		if int(uid) == self {
			return fmt.Errorf("refused: the egress proxy does not run as %s", name)
		}
	}
	return nil
}

// egressListener takes exactly one inherited descriptor, named
// egressFDName, as descriptor 3, and checks that it listens on want.
func egressListener(env egressEnv, want netip.AddrPort) (net.Listener, error) {
	pidText, ok := env.LookupEnv("LISTEN_PID")
	if !ok {
		return nil, errors.New("refused: LISTEN_PID is not set")
	}
	if pid, ok := canonicalPID(pidText); !ok || pid != env.Getpid() {
		return nil, errors.New("refused: LISTEN_PID is not this process's ID")
	}
	if fds, ok := env.LookupEnv("LISTEN_FDS"); !ok || fds != "1" {
		return nil, errors.New("refused: LISTEN_FDS is not 1")
	}
	if names, ok := env.LookupEnv("LISTEN_FDNAMES"); !ok || names != egressFDName {
		return nil, fmt.Errorf("refused: LISTEN_FDNAMES is not %s", egressFDName)
	}
	if !want.Addr().Is4() || want.Port() == 0 {
		return nil, fmt.Errorf("refused: the egress address %v is not an IPv4 address and port", want)
	}
	const listenFDsStart = 3
	ln, err := env.Listener(listenFDsStart)
	if err != nil {
		return nil, fmt.Errorf("refused: the inherited egress socket: %v", err)
	}
	addr, ok := ln.Addr().(*net.TCPAddr)
	var got netip.AddrPort
	if ok {
		got = addr.AddrPort()
		got = netip.AddrPortFrom(got.Addr().Unmap(), got.Port())
	}
	if got != want {
		ln.Close()
		return nil, fmt.Errorf("refused: the inherited egress socket listens on %v, not %v", ln.Addr(), want)
	}
	return ln, nil
}

// canonicalPID reads a process ID: a decimal from 1 to 2^31-1 with no sign
// and no leading zero.
func canonicalPID(s string) (int, bool) {
	if s == "" || len(s) > 10 || s[0] == '0' {
		return 0, false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + int(s[i]-'0')
	}
	return n, n <= 1<<31-1
}
