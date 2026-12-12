package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"ataniq/internal/assignment/wire"
	"ataniq/internal/authorityhost/decisionguard"
	"ataniq/internal/authorityhost/noaicheck"
	cp "ataniq/internal/checkpoint"
	"ataniq/internal/checkpoint/anchor"
	"ataniq/internal/checkpoint/durable"
	"ataniq/internal/checkpoint/link"
	"ataniq/internal/seatgate"
)

type anchorConfig struct {
	Endpoint string `json:"endpoint"`
	Pin      string `json:"tls_pin"`
	Store    string `json:"store"`
	PollMS   int64  `json:"poll_interval_ms"`
}

func (a anchorConfig) validate(c config) error {
	home, _ := noaicheck.WitnessHomeAddress(c.Home)
	peer, ok := noaicheck.WitnessHomeAddress(a.Endpoint)
	if !ok || peer != home || a.Endpoint == c.Home {
		return fmt.Errorf("%w: anchor.endpoint requires the allowed home IP and a separate TCP port", errConfig)
	}
	if !seatgate.ValidFingerprint(a.Pin) || a.Pin == strings.Repeat("0", 64) || a.Pin == c.HomePin || a.Pin == c.ServicePin || a.Pin == c.OwnerPin {
		return fmt.Errorf("%w: invalid or reused anchor.tls_pin", errConfig)
	}
	if a.PollMS < 25 || a.PollMS > math.MaxInt64/int64(time.Millisecond) {
		return fmt.Errorf("%w: anchor.poll_interval_ms must be a representable interval of at least 25 milliseconds", errConfig)
	}
	return nil
}

func (a anchorConfig) checkFiles() error {
	d, err := directory(a.Store, true)
	if err != nil {
		return err
	}
	defer d.Close()
	for _, name := range []string{"journal", "tip"} {
		f, err := openRegular(d, name, true)
		if err != nil {
			return err
		}
		f.Close()
	}
	return nil
}

func openAnchor(c config, store durable.Config, create bool) (*anchor.Store, error) {
	d, err := directory(c.Anchor.Store, true)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	key, err := signingKey(store)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	cfg := anchor.Config{Authority: key, Epoch: c.Identity.Epoch}
	if create {
		return anchor.Create(c.Anchor.Store, cfg)
	}
	return anchor.Open(c.Anchor.Store, cfg)
}

type anchorService struct {
	*anchor.Store
	config anchorConfig
	guard  string
}

func (a *anchorService) poll(ctx context.Context, server witnessLinks, epoch uint64) error {
	peer := link.Remote{Network: "tcp", Address: a.config.Endpoint, ServerPin: a.config.Pin}
	return server.PollAnchor(ctx, peer, time.Duration(a.config.PollMS)*time.Millisecond, epoch, a)
}

func (a *anchorService) Read(id string, challenge anchor.Challenge) ([]byte, error) {
	if decisionguard.Check(a.guard) != nil {
		return nil, cp.ErrUnavailable
	}
	return a.Store.Read(id, challenge)
}

func (a *anchorService) Advance(record []byte) ([]byte, error) {
	if decisionguard.Check(a.guard) != nil {
		return nil, cp.ErrUnavailable
	}
	return a.Store.Advance(record)
}

func (s *anchorService) AnchorEnroll(ctx context.Context, pub ed25519.PublicKey) error {
	if ctx.Err() != nil || decisionguard.Check(s.guard) != nil {
		return cp.ErrUnavailable
	}
	return s.Enroll(pub)
}

func (s *anchorService) AnchorRetire(ctx context.Context, id string) error {
	if ctx.Err() != nil || decisionguard.Check(s.guard) != nil {
		return cp.ErrUnavailable
	}
	return s.Retire(id)
}

func (s *anchorService) AnchorStatus(ctx context.Context, id string) (anchor.Status, error) {
	if ctx.Err() != nil {
		return anchor.Status{}, cp.ErrUnavailable
	}
	st, err := s.Status(id)
	if errors.Is(err, anchor.ErrBroken) {
		// A status body carries the failure across the signed owner channel.
		return anchor.Status{Broken: true}, nil
	}
	return st, err
}

func anchorCommand(ctx context.Context, admin link.AnchorAdministration, cmd command, out io.Writer) error {
	switch cmd.op {
	case "anchor-enroll":
		pub, id, err := wire.LoadPublicKey(cmd.brokerKey)
		if err != nil {
			return enrollmentRefusal("invalid broker public key line")
		}
		if err := admin.AnchorEnroll(ctx, pub); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "slot=%s fingerprint=%s\n", id, id)
		return err
	case "anchor-status":
		st, err := admin.AnchorStatus(ctx, cmd.anchorSlot)
		if err != nil {
			return err
		}
		if st.Broken {
			return anchor.ErrBroken
		}
		head := st.Mark.Head
		if head == "" {
			head = "none"
		}
		_, err = fmt.Fprintf(out, "slot=%s sequence=%d head=%s generation=%d count=%d retired=%t\n", cmd.anchorSlot, st.Mark.Seq, head, st.Generation, st.Count, st.Retired)
		return err
	case "anchor-retire":
		if err := admin.AnchorRetire(ctx, cmd.anchorSlot); err != nil {
			return err
		}
		_, err := fmt.Fprintf(out, "slot=%s retired=true\n", cmd.anchorSlot)
		return err
	}
	return cp.ErrRefused
}
