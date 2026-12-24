package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"syscall"

	"ataniq/internal/activation"
	"ataniq/internal/activation/selfcheck"
	"ataniq/internal/egressproxy"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/renderbroker/transport"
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

// egressPolicy is what the egress command reads of a network policy;
// sandboxnet.Policy satisfies it.
type egressPolicy interface {
	Name() sandboxnet.PolicyName
	HasProxy() bool
	Ready() bool
	TunnelHosts() []string
	ProxyHostAddr() netip.AddrPort
	EgressSignature() string
}

// egressTunnelPort is the one port the proxy opens a tunnel to.
const egressTunnelPort = 443

// egressSetupOf is the setup of the policy p. It refuses a policy that has
// no egress proxy or is not ready, and otherwise serves exactly p's host
// list and signature on p's host address, dialing through dial(hosts) within
// sandboxnet.ProxyDialTimeout. A failure of dial is a refusal.
func egressSetupOf(p egressPolicy, dial func([]string) (egressproxy.Dialer, error)) (egressSetup, error) {
	if !p.HasProxy() {
		return egressSetup{}, fmt.Errorf("refused: the managed network policy %s has no egress proxy", p.Name())
	}
	if !p.Ready() {
		return egressSetup{}, fmt.Errorf("refused: the managed network policy %s is not ready", p.Name())
	}
	hosts := p.TunnelHosts()
	d, err := dial(slices.Clone(hosts))
	if err != nil {
		return egressSetup{}, fmt.Errorf("refused: the egress dialer of the managed network policy %s: %w", p.Name(), err)
	}
	return egressSetup{Listen: p.ProxyHostAddr(), Config: egressproxy.Config{
		Hosts: hosts, Port: egressTunnelPort, Signature: p.EgressSignature(), Dialer: d, DialTime: sandboxnet.ProxyDialTimeout}}, nil
}

// managedEgress is the real configuration: the setup of the managed network
// policy, sandboxnet.ManagedPolicy, dialing through the render broker's
// pinned dialer, so the proxy always serves the managed policy's list.
// serveEgress reads it only after checkEgressAccount has found the process
// running as the proxy's own account.
func managedEgress() (egressSetup, error) { return managedEgressWith(pinnedDial) }

// managedEgressWith is managedEgress with another dial function.
func managedEgressWith(dial func([]string) (egressproxy.Dialer, error)) (egressSetup, error) {
	p, err := sandboxnet.LookupPolicy(sandboxnet.ManagedPolicy)
	if err != nil {
		return egressSetup{}, fmt.Errorf("refused: the managed network policy %s: %w", sandboxnet.ManagedPolicy, err)
	}
	return egressSetupOf(p, dial)
}

// pinnedDial answers the render broker's pinned dialer for hosts. It makes
// no network call.
func pinnedDial(hosts []string) (egressproxy.Dialer, error) {
	d, err := transport.NewPinnedDialer(hosts)
	if err != nil {
		return nil, err
	}
	return d, nil
}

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
// verifies its running image, refuses every account but the proxy's own,
// takes its configuration (the real one refuses a managed policy without a
// ready egress proxy, before any descriptor is touched), takes its one inherited
// socket, which must listen on the configured IPv4 address and port, unsets
// the activation variables, as serve does, and serves. Every refusal's text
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
		config = managedEgress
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
	for _, k := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
		if err := h.Unsetenv(k); err != nil {
			return fmt.Errorf("refused: unsetting %s: %w", k, err)
		}
	}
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

// checkEgressAccount refuses root, the accounts of the broker, its witness
// and the anchor relay, each by its name, and then every account but the
// egress proxy's own; an account that cannot be looked up refuses too.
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
	uid, _, err := h.LookupUser(l.RenderEgressUser)
	if err != nil {
		return fmt.Errorf("refused: the account %q: %v", l.RenderEgressUser, err)
	}
	if int(uid) != self {
		return fmt.Errorf("refused: the egress proxy runs only as %s", l.RenderEgressUser)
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
