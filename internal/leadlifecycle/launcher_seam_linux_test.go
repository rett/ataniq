package leadlifecycle_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"net"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/assignment/wire"
	"ataniq/internal/launcher/client"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadunit"
	"ataniq/internal/peercred"
	"ataniq/internal/unitid"
)

// The client's per-launch handle is the seam's handle, and the seam never
// imports the client in non-test code: this file is the one place that does.
var _ leadlifecycle.LaunchUnits = (*client.Launch)(nil)

func hex(seed string, n int) string { return strings.Repeat(seed, n/len(seed)) }

// sealed is a signed launch line of a made-up lead, as the home writes it.
func sealed(t *testing.T) ([]byte, launchrec.Record) {
	t.Helper()
	authority := hex("0123456789abcdef", 64)
	key := assignment.Key{Home: authority, Project: "alpha", Role: "lead"}
	rec := launchrec.Record{
		Schema: launchrec.Schema, Sequence: 1, PreviousHash: hex("00112233", 64), LogID: hex("d462b91e", 32),
		Ledger:       launchrec.LedgerRef{Digest: hex("9a8b7c6d", 64), LedgerID: hex("e1a7c35f", 32), Sequence: 5},
		Key:          key,
		Head:         assignment.Head{BindingID: "bind-alpha", Generation: 1, Key: key, Phase: assignment.PhaseConfirmed, Revision: 1},
		PublicDigest: hex("1d2c3b4a", 64),
		Holder:       launchrec.Holder{Authority: authority, BindingID: "bind-alpha", Incarnation: hex("00112233", 32), Store: launchrec.DaemonStore},
		Role:         "alpha/lead", RoleEpoch: 1, LaunchIntent: hex("a3f1c0de", 32),
		ProfileDigest: hex("b0b1b2b3", 64), BootID: "0f8e7d6c-5b4a-4938-8271-605f4e3d2c1b",
		IssuedBoottimeNS: 1_000_000_000_000, NotAfterBoottimeNS: 1_000_000_000_000 + launchrec.StartWindowNS,
		Session:          launchrec.Session{Fence: 7, SessionKeyID: wire.KeyID(ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize)).Public().(ed25519.PublicKey)), WitnessRevision: 12},
		WitnessView:      launchrec.WitnessView{FreshReceiptDigest: hex("0e1f2a3b", 64), SentBoottimeNS: 999_000_000_000, SentRealtimeNS: 1_795_000_000_000_000_000},
		ActivationDigest: hex("44556677", 64), RequestID: hex("0a1b2c3d", 32), RequestDigest: hex("f1e2d3c4", 64),
	}
	u, err := launchrec.DeriveUnit(rec)
	if err != nil {
		t.Fatal(err)
	}
	rec.Unit = u
	line, err := launchrec.Seal(ed25519.NewKeyFromSeed(bytes.Repeat([]byte("h"), ed25519.SeedSize)), rec)
	if err != nil {
		t.Fatal(err)
	}
	return line, rec
}

func TestLauncherSeam(t *testing.T) {
	t.Run("ClientLaunchSatisfiesLaunchUnits", func(t *testing.T) {
		c, err := client.New(client.Config{
			Dial: func(ctx context.Context) (net.Conn, error) {
				t.Error("the client dialled the launcher: the seam test makes no call")
				return nil, errors.New("not dialled")
			},
			Peers: &peercred.Fake{},
		})
		if err != nil {
			t.Fatal(err)
		}
		// The func-pair adapts the client without leadlifecycle importing it.
		var l leadlifecycle.Launcher = leadlifecycle.LauncherFuncs{
			LaunchFunc: func(binding []byte) (leadlifecycle.LaunchUnits, error) {
				h, err := c.Launch(binding)
				if err != nil {
					return nil, err
				}
				return h, nil
			},
			ConsumedFunc: func(ctx context.Context, name string) (bool, bool, string, error) {
				r, err := c.Consumed(ctx, name)
				return r.Consumed, r.Sent, r.Closed, err
			},
		}
		line, rec := sealed(t)
		h, err := l.Launch(line)
		if err != nil {
			t.Fatalf("Launch: %v", err)
		}
		holder, err := rec.Tuple().UnitName(unitid.Holder)
		if err != nil {
			t.Fatal(err)
		}
		if got := h.(*client.Launch).Holder(); got != holder {
			t.Fatalf("the handle's holder is %q, the record's is %q", got, holder)
		}
		// The handle refuses a name outside its launch without a call.
		ctx := context.Background()
		if _, err := h.Inspect(ctx, "ataniq-m2-other.service"); !errors.Is(err, leadunit.ErrUnbound) {
			t.Fatalf("Inspect of a name outside the launch: %v, want ErrUnbound", err)
		}
		if _, err := h.Fence(ctx, "ataniq-lead-alpha.service"); !errors.Is(err, leadunit.ErrUnbound) {
			t.Fatalf("Fence of a legacy name: %v, want ErrUnbound", err)
		}
		if _, err := l.Launch([]byte("not a launch record\n")); err == nil {
			t.Fatal("Launch took a line that is not a launch record")
		}
		// An unset function is an error, not a panic.
		if _, err := (leadlifecycle.LauncherFuncs{}).Launch(line); err == nil {
			t.Fatal("an unset LaunchFunc answered")
		}
		if _, _, _, err := (leadlifecycle.LauncherFuncs{}).Consumed(ctx, "x"); err == nil {
			t.Fatal("an unset ConsumedFunc answered")
		}
	})
}
