package leaddaemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"ataniq/internal/leadholder/wire"
)

// pk4Config is what one managed launch's control client is made from. The
// caller dials the holder's control socket (at the path it takes from the host
// layout); this file knows no path.
type pk4Config struct {
	// Dial opens one connection to the holder's control socket.
	Dial func(context.Context) (net.Conn, error)
	// Binding is the launch's binding, its launch intent and role epoch
	// included.
	Binding wire.LaunchBinding
	// Secret is the per-launch secret: exactly wire.LaunchAuthSecretSize
	// bytes, not all zero. The holder value keeps a copy.
	Secret []byte
	// Nonce is where the daemon's nonces come from; nil means crypto/rand.
	Nonce io.Reader
	// Local is the daemon's protocol range: exactly
	// {wire.ControlVersion, wire.LaunchAuthVersion}.
	Local wire.VersionRange
	// Timeout bounds each connection, from the dial to the close.
	Timeout time.Duration
}

// String and GoString keep the secret out of anything that formats a config.
func (c pk4Config) String() string   { return "leaddaemon.pk4Config{redacted}" }
func (c pk4Config) GoString() string { return c.String() }

// pk4Holder is the control client of one managed launch's holder.
type pk4Holder struct {
	dial    func(context.Context) (net.Conn, error)
	binding wire.LaunchBinding
	secret  []byte
	nonce   io.Reader
	local   wire.VersionRange
	timeout time.Duration
}

// String and GoString keep the secret out of anything that formats a holder.
func (h *pk4Holder) String() string   { return "leaddaemon.pk4Holder{redacted}" }
func (h *pk4Holder) GoString() string { return h.String() }

// pk4ConfigError is a refusal of the configuration. It names the member and
// never holds the secret.
type pk4ConfigError struct {
	Member string
	Err    error
}

func (e *pk4ConfigError) Error() string {
	return "leaddaemon: holder control config: " + e.Member + ": " + e.Err.Error()
}
func (e *pk4ConfigError) Unwrap() error { return e.Err }

// pk4NewHolder checks the configuration, before anything is dialled, and
// returns the client. The secret is copied.
func pk4NewHolder(c pk4Config) (*pk4Holder, error) {
	bad := func(member string, err error) (*pk4Holder, error) {
		return nil, &pk4ConfigError{Member: member, Err: err}
	}
	if c.Dial == nil {
		return bad("Dial", errors.New("no dial function"))
	}
	if err := c.Binding.Validate(); err != nil {
		return bad("Binding", err)
	}
	if err := wire.CheckLaunchAuthSecret(c.Secret); err != nil {
		return bad("Secret", err)
	}
	if c.Local != (wire.VersionRange{Min: wire.ControlVersion, Max: wire.LaunchAuthVersion}) {
		return bad("Local", fmt.Errorf("the range is not {%d, %d}", wire.ControlVersion, wire.LaunchAuthVersion))
	}
	if c.Timeout <= 0 {
		return bad("Timeout", errors.New("the timeout is not greater than zero"))
	}
	src := c.Nonce
	if src == nil {
		src = rand.Reader
	}
	return &pk4Holder{
		dial: c.Dial, binding: c.Binding, secret: bytes.Clone(c.Secret),
		nonce: src, local: c.Local, timeout: c.Timeout,
	}, nil
}
