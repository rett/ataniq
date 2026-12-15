package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/hostlayout"
)

func TestAnchorRelayPins(t *testing.T) {
	l := hostlayout.Current()
	dir := t.TempDir()
	l.RenderAnchorPinsPath = filepath.Join(dir, "pins")
	l.RenderAnchorRelaySocketDir = filepath.Join(dir, "relay")
	seed := sha256.Sum256([]byte("anchor pin file test"))
	pub := ed25519.NewKeyFromSeed(seed[:]).Public().(ed25519.PublicKey)
	blob := binary.BigEndian.AppendUint32(nil, uint32(len("ssh-ed25519")))
	blob = append(blob, "ssh-ed25519"...)
	blob = binary.BigEndian.AppendUint32(blob, uint32(len(pub)))
	blob = append(blob, pub...)
	pins := anchorPins{AuthorityKey: "ssh-ed25519 " + base64.StdEncoding.EncodeToString(blob), WitnessTLS: strings.Repeat("1", 64), Epoch: 1, Listen: "127.0.0.1:3000", Socket: filepath.Join(l.RenderAnchorRelaySocketDir, "anchor.sock"), IdentityDir: filepath.Join(dir, "identity")}
	b, err := json.Marshal(pins)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.RenderAnchorPinsPath, b, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := loadAnchorPins(l, self())
	if err != nil || !bytes.Equal(got.Authority, pub) {
		t.Fatalf("load pins: %v", err)
	}
	// The normal entry point supplies root as owner and reaches the pin file
	// using only the two accounts. All broker state and key paths are absent.
	h := &fakeHost{selfImage: "broker", euid: 101, users: map[string]uint32{l.RenderAnchorRelayUser: 101, l.RenderUser: 102}}
	if self() != 0 {
		var diag bytes.Buffer
		code := run(t.Context(), []string{"anchor-relay"}, &diag, h, l, options{})
		if code != 1 || !strings.Contains(diag.String(), errAnchorPins.Error()) {
			t.Fatalf("subcommand returned %d: %s", code, &diag)
		}
	}
	if _, err := loadAnchorPins(l, self()+1); !errors.Is(err, errAnchorPins) {
		t.Fatalf("wrong owner: %v", err)
	}
	for _, mode := range []os.FileMode{0620, 0602} {
		if err := os.Chmod(l.RenderAnchorPinsPath, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := loadAnchorPins(l, self()); !errors.Is(err, errAnchorPins) {
			t.Fatalf("mode %o: %v", mode, err)
		}
	}
}

func TestAnchorRelayRefusesActivationBeforeSetup(t *testing.T) {
	// The image matches only the witness. Even looking up the relay account
	// would fail on this host, before the pin, identity and listener setup.
	h := &fakeHost{selfImage: "witness"}
	var diag bytes.Buffer
	code := run(t.Context(), []string{"anchor-relay"}, &diag, h, hostlayout.Layout{}, options{})
	if code != 1 || diag.String() != "activation: hash mismatch\nataniq-render: refused: activation-render-hash\n" {
		t.Fatalf("exit %d: %s", code, &diag)
	}
}
