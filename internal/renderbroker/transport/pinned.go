package transport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"

	"ataniq/internal/renderbroker/rbjson"
)

// PinnedDialer is the transport's pinned dial without the rest of the
// client: a DialContext that connects only to its listed host names on port
// 443, through the same resolve, whole-name refusal and dial-time check as
// the Transport (dialPinned). It holds no key and needs no Credentials.
type PinnedDialer struct {
	hosts []string
	h     hooks
}

// NewPinnedDialer makes a dialer pinned to hosts: exact host names
// (rbjson.ValidHostname), at least one. The list is copied.
func NewPinnedDialer(hosts []string) (*PinnedDialer, error) {
	return newPinnedDialer(hosts, defaultHooks())
}

func newPinnedDialer(hosts []string, h hooks) (*PinnedDialer, error) {
	if len(hosts) == 0 {
		return nil, errors.New("transport: no host to pin")
	}
	for _, host := range hosts {
		if !rbjson.ValidHostname(host) {
			return nil, fmt.Errorf("transport: %q is not an exact host name", host)
		}
	}
	return &PinnedDialer{hosts: slices.Clone(hosts), h: h}, nil
}

// DialContext connects to address, a listed host name and port 443. An
// unlisted name is refused with ErrHostNotPinned before any resolve, so it
// is never sent to the resolver. It answers the same errors as the
// Transport's dial, each wrapping rbstate.ErrNotSent where the Transport's
// does. It has no bound of its own: ctx bounds it.
func (d *PinnedDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return dialPinned(ctx, &d.h, d.listed, network, address)
}

// listed tells whether host is byte-equal to a listed name: no case folding,
// no trailing-dot folding, and no IP literal (none is ever listed).
func (d *PinnedDialer) listed(host string) bool { return slices.Contains(d.hosts, host) }

// Hosts answers a copy of the listed host names.
func (d *PinnedDialer) Hosts() []string { return slices.Clone(d.hosts) }
