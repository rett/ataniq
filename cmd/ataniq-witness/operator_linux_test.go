package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	cp "ataniq/internal/checkpoint"
	"ataniq/internal/checkpoint/durable"
	"ataniq/internal/checkpoint/link"
	"ataniq/internal/seatgate"
)

func TestWitnessProvisionFromOperatorGuide(t *testing.T) {
	data, err := os.ReadFile("../../docs/authority-host-witness.md")
	must(t, err)
	_, example, ok := strings.Cut(string(data), "```json\n")
	if !ok {
		t.Fatal("missing configuration example")
	}
	example, _, ok = strings.Cut(example, "\n```")
	if !ok {
		t.Fatal("incomplete configuration example")
	}
	var c config
	must(t, seatgate.DecodeStrict([]byte(example), &c))
	if c.State != "/var/lib/ataniq-witness/store" || c.Socket != "/run/ataniq-witness/owner.sock" {
		t.Fatalf("guide paths do not match the service: %s %s", c.State, c.Socket)
	}
	f, path := fixture(t)
	c.State, c.Seed, c.Socket = f.State, f.Seed, f.Socket
	c.ServiceTLS, c.OwnerTLS = f.ServiceTLS, f.OwnerTLS
	c.ServicePin, c.OwnerPin, c.HomePin = f.ServicePin, f.OwnerPin, f.HomePin
	c.SigningKey, c.HomeKey = f.SigningKey, f.HomeKey
	writeConfig(t, path, c)
	call(t, path, "init", 0)
	call(t, path, "check", 0)
	call(t, path, "init", 1)
}

func TestWitnessOfflinePublication(t *testing.T) {
	c, path := fixture(t)
	if got := call(t, path, "init", 0); got != "witness store initialized\n" {
		t.Errorf("init: %q", got)
	}
	journal := filepath.Join(c.State, "journal.v1")
	staged := filepath.Join(c.State, ".create-fixture-journal.v1")
	original, err := os.ReadFile(journal)
	must(t, err)
	must(t, os.Rename(journal, staged))
	call(t, path, "run", 1)
	call(t, path, "init", 1)
	_, store, err := loadConfig(path)
	must(t, err)
	w, err := durable.OpenForRecovery(store)
	must(t, err)
	call(t, path, "complete-publication", 1) // Inspector still holds the lock.
	must(t, w.Close())
	if got := call(t, path, "complete-publication", 0); got != "witness publication completed\n" {
		t.Errorf("complete-publication: %q", got)
	}
	call(t, path, "complete-publication", 1)
	got, err := os.ReadFile(journal)
	must(t, err)
	if !bytes.Equal(original, got) {
		t.Fatal("published different journal")
	}
	call(t, path, "check", 0)
}

func privateListener(t *testing.T, path string) *net.UnixListener {
	t.Helper()
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
		t.Skipf("private Unix socket denied: %v", err)
	}
	must(t, err)
	return l
}

// Exercise the attended procedure with real pins and the two TLS links.
// Substitute a private Unix listener for the home transport.
func TestWitnessAttendedEnrollment(t *testing.T) {
	c, path := fixture(t)
	pub, homeKey, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	_, sessionKey, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	homeID, err := seatgate.WriteIdentityFiles(filepath.Join(filepath.Dir(path), "home-tls"), "fixture")
	must(t, err)
	c.HomePin, c.HomeKey = homeID.Fingerprint(), hex.EncodeToString(pub)
	writeConfig(t, path, c)
	call(t, path, "init", 0)
	_, store, err := loadConfig(path)
	must(t, err)
	w, err := durable.Open(store)
	must(t, err)
	defer w.Close()
	must(t, w.Grant(c.Slot, pub, true))
	id, err := loadTLS(c.ServiceTLS, c.ServicePin)
	must(t, err)
	cert := seatgate.ServerTLS(id, nil).Certificates[0].Certificate[0]
	home, err := link.NewEndpoint(homeID, cert, store.Pin, c.Identity.Epoch, c.Slot, link.TrustSources{netip.MustParsePrefix("192.0.2.1/32")})
	must(t, err)
	hl := privateListener(t, filepath.Join(filepath.Dir(path), "home.sock"))
	defer hl.Close()
	ol := privateListener(t, c.Socket)
	homeDone := make(chan error, 1)
	go func() { homeDone <- home.Serve(hl) }()
	defer func() {
		hl.Close()
		if err := <-homeDone; !errors.Is(err, net.ErrClosed) {
			t.Error(err)
		}
	}()

	server, err := link.NewServer(id, store.Pin, link.Remote{Network: "unix", Address: hl.Addr().String(), ServerPin: c.HomePin}, c.Slot)
	must(t, err)
	g := &guardedWitness{Witness: w, slot: c.Slot, dir: filepath.Join(filepath.Dir(path), guardDirectory), turn: make(chan struct{}, 1)}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, server, g, ol, c.OwnerPin, uint32(os.Geteuid())) }()
	defer func() { cancel(); must(t, <-done) }()

	owner, err := loadTLS(c.OwnerTLS, c.OwnerPin)
	must(t, err)
	remote := link.Remote{Network: "unix", Address: c.Socket, ServerPin: c.ServicePin, WitnessPin: store.Pin, Epoch: c.Identity.Epoch}
	admin, err := remote.Administration(owner)
	must(t, err)
	cmd, _, _ := prepareOnHome(t, c, homeKey, path)
	var output bytes.Buffer
	args := []string{"enroll-submit", "--config", path, "--prepared", cmd.prepared, "--receipt-out", cmd.receiptOut, "--expect-digest", cmd.expectDigest}
	if code := run(ctx, filepath.Dir(path), args, &output, &output); code != 0 || !strings.Contains(output.String(), "slots=1 receipts=1 ") {
		t.Fatalf("enroll-submit: exit %d, %s", code, &output)
	}
	cl, err := home.Connect(ctx, c.Slot, homeKey, sessionKey)
	must(t, err)
	q := cp.ReadRequest{Slot: c.Slot, Challenge: cp.ID{2}}
	v, err := cl.Read(ctx, q)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(g.dir, "decisions.inhibit"), nil, 0600))
	q.Challenge = cp.ID{3}
	inhibited, err := cl.Read(ctx, q)
	if !errors.Is(err, cp.ErrUnavailable) || !errors.Is(cp.VerifyView(store.Pin, q, inhibited), cp.ErrUnavailable) {
		t.Fatal("missing signed inhibited view", err)
	}
	retire := cp.Retirement{Mutation: cp.Mutation{ID: cp.ID{4}, Expected: v.Current}, DispositionDigest: cp.RequestDigest([]byte("owner disposition"))}
	if _, err = admin.Retire(ctx, retire); !errors.Is(err, cp.ErrUnavailable) {
		t.Fatal(err)
	}
	must(t, os.Remove(filepath.Join(g.dir, "decisions.inhibit")))
	_, err = cl.Claim(ctx, cp.Claim{Mutation: cp.Mutation{ID: cp.ID{6}, Expected: v.Current}, NewSessionPublicKey: sessionKey.Public().(ed25519.PublicKey)})
	must(t, err)
	// The session-read crosses the guard like every other home call and
	// renews the lease of the session that signs it.
	sq := cp.ReadRequest{Slot: c.Slot, Challenge: cp.ID{7}}
	sv, err := cl.(cp.SessionClient).SessionRead(ctx, sq)
	must(t, err)
	if info, err := cp.VerifySlotView(store.Pin, cp.OpSessionRead, sq, sv); err != nil || !info.Renewed || info.Hold || info.Lease != cp.SessionLease {
		t.Fatalf("session read: %+v %v", info, err)
	}
	// The owner's reclaim commands, on the real socket. Nothing wires the
	// notice path yet, so the policy cannot be turned on.
	for _, step := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"slot-status", "--config", path}, 0, "auto_reclaim=off notice=not-ready hold=no hold_next_claim=no reclaims=0 reclaims_since_ack=0 cap=3 "},
		{[]string{"slot-policy", "--config", path, "--auto-reclaim", "on", "--asked", "try"}, 1, "automatic reclaim stays off: the witness has no ready notice path"},
		// With nothing to change, neither command commits anything, and both say so.
		{[]string{"slot-policy", "--config", path, "--auto-reclaim", "off", "--asked", "keep it off"}, 0, "policy_set_committed=no reason=unchanged "},
		{[]string{"slot-reclaim-ack", "--config", path, "--asked", "seen"}, 0, "reclaim_ack_committed=no reason=nothing-to-acknowledge "},
	} {
		output.Reset()
		if code := run(ctx, filepath.Dir(path), step.args, &output, &output); code != step.code || !strings.HasPrefix(output.String(), step.want) || strings.Count(output.String(), "\n") != 1 {
			t.Fatalf("%s: exit %d, %q", step.args[0], code, &output)
		}
	}
	for _, args := range [][]string{
		{"slot-read", "--config", path, "--archive-out", filepath.Join(filepath.Dir(path), "archive")},
		{"slot-release", "--config", path, "--asked", "previous writer fenced"},
		{"slot-retire", "--config", path, "--asked", "mirror retired"},
	} {
		output.Reset()
		if code := run(ctx, filepath.Dir(path), args, &output, &output); code != 0 || strings.Count(output.String(), "\n") != 1 {
			t.Fatalf("%s: exit %d, %q", args[0], code, &output)
		}
	}
	q.Challenge = cp.ID{5}
	v, err = admin.Read(ctx, q)
	must(t, err)
	if v.Current.Status != cp.Retired {
		t.Fatal("missing retirement tombstone")
	}
}

func TestWitnessRecoveryGuide(t *testing.T) {
	data, err := os.ReadFile("../../docs/authority-host-witness.md")
	must(t, err)
	_, recovery, ok := strings.Cut(string(data), "## Storage error and interrupted publication")
	if !ok {
		t.Fatal("missing storage recovery procedure")
	}
	recovery, backup, ok := strings.Cut(recovery, "## Backup, restore and rollback")
	if !ok {
		t.Fatal("missing backup procedure")
	}
	for _, step := range []string{"WITNESS status --config CONFIG", "interrupted publication", "`acknowledge` always refuses staged publication", "WITNESS complete-publication --config CONFIG", "ah-switch status", "ah-switch recover", "ah-switch inhibit-clear --asked", "decisions: not inhibited", "WITNESS acknowledge --config CONFIG"} {
		var found bool
		_, recovery, found = strings.Cut(recovery, step)
		if !found {
			t.Errorf("missing or out-of-order recovery step %q", step)
			break
		}
	}
	for _, term := range []string{"signing seed separately", "offline custody", "higher externally"} {
		if !strings.Contains(backup, term) {
			t.Errorf("missing backup safeguard %q", term)
		}
	}
}
