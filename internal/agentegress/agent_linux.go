package agentegress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"ataniq/internal/egressproxy"
	"ataniq/internal/leadsandbox/sandboxnet"
)

const port = 443

// Config is what one agent gets.
type Config struct {
	// Folder is an existing folder for this agent alone, owned by the user
	// that runs the proxy, with mode 0700.
	Folder string
	// Hosts are the exact names the agent may reach, as in
	// egressproxy.Config.
	Hosts []string
	// AnyName lets the agent also reach any other public name, as in
	// egressproxy.Config.
	AnyName bool
	// Signature is the Ataniq-Egress value of every answer, as in
	// egressproxy.Config: the EgressSignature of the network policy that Hosts
	// come from. It has no default.
	Signature string
	// APIHost is the one host of the provider route, as an exact DNS name. The
	// route asks nothing of Hosts and adds nothing to it. It exists only with
	// both APIHost and APIKey.
	APIHost string
	// APIKey returns the key for APIHost, without a line end. Each request calls
	// it, also several at once. Its error is not shown to anyone.
	APIKey func() (string, error)
	// Log takes the agent's journal lines, one at a time.
	Log func(line string)

	// Tests change the provider route with it.
	tuneProvider func(*provider)
}

// Agent is one agent's listening socket and proxy.
type Agent struct {
	path   string
	folder *os.File
	l      net.Listener
	id     entry
	server *egressproxy.Server
	served atomic.Bool

	closing  sync.Once
	closeErr error
}

// Listen makes the socket of one agent. The caller then calls Serve, or Close
// when it does not serve.
func Listen(c Config) (*Agent, error) { return listen(c, NewDialer(), peerUID) }

func listen(c Config, d egressproxy.Dialer, peer func(net.Conn) (uint32, error)) (*Agent, error) {
	self := uint32(os.Geteuid())
	var plain func(context.Context, *egressproxy.PlainConn)
	if c.APIHost != "" || c.APIKey != nil {
		p, err := newProvider(c, d)
		if err != nil {
			return nil, err
		}
		plain = p.serve
	}
	server, err := egressproxy.New(egressproxy.Config{
		Hosts:     c.Hosts,
		AnyName:   c.AnyName,
		Port:      port,
		Signature: c.Signature,
		Dialer:    d,
		// Below the time that the start check waits for an answer.
		DialTime: sandboxnet.ProxyDialTimeout,
		Log:      c.Log,
		// The agent's text must not get into the journal as a host.
		HostsOnly: true,
		// One user has every connection, so the limits are the agent's.
		Caller: func(conn net.Conn) (uint32, error) {
			uid, err := peer(conn)
			if err != nil {
				return 0, err
			}
			if uid != self {
				return 0, fmt.Errorf("agentegress: the peer is user %d", uid)
			}
			return self, nil
		},
		Plain: plain,
	})
	if err != nil {
		return nil, err
	}
	folder, err := openFolder(c.Folder)
	if err != nil {
		return nil, err
	}
	l, id, err := listenIn(folder)
	if err != nil {
		folder.Close()
		return nil, err
	}
	return &Agent{path: filepath.Join(c.Folder, SocketName), folder: folder, l: l, id: id, server: server}, nil
}

// Path is the socket's path.
func (a *Agent) Path() string { return a.path }

// Serve serves the agent until ctx ends. Then it closes every connection,
// removes the socket and answers nil. An agent serves once.
func (a *Agent) Serve(ctx context.Context) error {
	if a.served.Swap(true) {
		return errors.New("agentegress: the agent already served")
	}
	err := a.server.Serve(ctx, a.l)
	return errors.Join(err, a.Close())
}

// Close stops listening, removes the socket and gives the folder free. It is
// for an agent that does not serve: the context of Serve ends one that does.
func (a *Agent) Close() error {
	a.closing.Do(func() {
		a.l.Close()
		a.closeErr = removeOwn(a.folder, a.id)
		a.folder.Close()
	})
	return a.closeErr
}
