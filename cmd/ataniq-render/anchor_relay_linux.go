package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"strings"

	"ataniq/internal/activation"
	"ataniq/internal/activation/selfcheck"
	"ataniq/internal/assignment/wire"
	"ataniq/internal/hostlayout"
	"ataniq/internal/renderbroker/anchorlink"
	"ataniq/internal/renderbroker/ipc"
	"ataniq/internal/seatgate"
)

var errAnchorPins = errors.New("the render anchor pin file is refused")

type anchorPins struct {
	AuthorityKey string            `json:"authority_key"`
	WitnessTLS   string            `json:"witness_tls_pin"`
	Epoch        uint64            `json:"epoch,string"`
	Listen       string            `json:"listen"`
	Socket       string            `json:"socket"`
	IdentityDir  string            `json:"identity_dir"`
	Authority    ed25519.PublicKey `json:"-"`
}

func loadAnchorPins(l hostlayout.Layout, owner uint32) (anchorPins, error) {
	data, err := readOwnedConfig(l.RenderAnchorPinsPath, owner, 16<<10, errAnchorPins)
	if err != nil {
		return anchorPins{}, err
	}
	var p anchorPins
	if seatgate.DecodeStrict(data, &p) != nil {
		return anchorPins{}, errAnchorPins
	}
	p.Authority, _, err = wire.LoadPublicKey(p.AuthorityKey)
	if err != nil || !seatgate.ValidFingerprint(p.WitnessTLS) || p.WitnessTLS == strings.Repeat("0", 64) || p.Epoch == 0 {
		return anchorPins{}, fmt.Errorf("%w: invalid witness identity or epoch", errAnchorPins)
	}
	addr, err := netip.ParseAddrPort(p.Listen)
	if err != nil || addr.Port() == 0 || addr.Addr().IsUnspecified() {
		return anchorPins{}, fmt.Errorf("%w: listen requires a local IP address and port", errAnchorPins)
	}
	if !filepath.IsAbs(p.IdentityDir) || filepath.Clean(p.IdentityDir) != p.IdentityDir || filepath.Clean(p.Socket) != p.Socket || filepath.Dir(p.Socket) != l.RenderAnchorRelaySocketDir {
		return anchorPins{}, fmt.Errorf("%w: invalid identity directory or socket path", errAnchorPins)
	}
	return p, nil
}

func serveAnchorRelay(ctx context.Context, stderr io.Writer, h host, l hostlayout.Layout) error {
	if err := selfcheck.Check(h, stderr, activation.ExeRender); err != nil {
		return err
	}
	self, _, err := h.LookupUser(l.RenderAnchorRelayUser)
	if err != nil {
		return err
	}
	if self == 0 || int(self) != h.Geteuid() {
		return errors.New("refused: the anchor relay requires its own service account")
	}
	broker, _, err := h.LookupUser(l.RenderUser)
	if err != nil {
		return err
	}
	if broker == self || broker == 0 {
		return errors.New("refused: the broker requires a separate unprivileged account")
	}
	pins, err := loadAnchorPins(l, 0)
	if err != nil {
		return err
	}
	identity, err := seatgate.LoadIdentity(pins.IdentityDir)
	if err != nil {
		return err
	}
	relay, err := anchorlink.NewRelay(identity, pins.WitnessTLS, broker)
	if err != nil {
		return err
	}
	// The setgid socket directory supplies the broker group. The relay also
	// checks the kernel peer UID before reading each request.
	local, err := ipc.Listen(pins.Socket, 0660)
	if err != nil {
		return err
	}
	defer local.Close()
	polls, err := net.Listen("tcp", pins.Listen)
	if err != nil {
		return err
	}
	defer polls.Close()
	return relay.Serve(ctx, polls, local)
}
