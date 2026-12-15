package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/cryptotest"
	"time"

	"ataniq/internal/authorityhost/decisionguard"
	cp "ataniq/internal/checkpoint"
	"ataniq/internal/checkpoint/anchor"
	"ataniq/internal/checkpoint/durable"
	"ataniq/internal/checkpoint/link"
	"ataniq/internal/renderbroker/rbsig"
)

func anchorFixture(t *testing.T) (config, string) {
	t.Helper()
	cryptotest.SetGlobalRandom(t, 29)
	c, path := fixture(t)
	host, _, err := net.SplitHostPort(c.Home)
	must(t, err)
	pin := sha256.Sum256([]byte("anchor peer pin"))
	c.Anchor = &anchorConfig{Endpoint: net.JoinHostPort(host, "8222"), Pin: fmt.Sprintf("%x", pin), Store: filepath.Join(filepath.Dir(path), "anchor"), PollMS: 1000}
	return c, path
}

func TestAnchorConfig(t *testing.T) {
	c, _ := anchorFixture(t)
	raw, err := json.Marshal(c)
	must(t, err)
	parsed, _, err := decodeConfig(raw)
	must(t, err)
	if *parsed.Anchor != *c.Anchor {
		t.Fatal(parsed.Anchor)
	}
	original := *c.Anchor
	for _, change := range []func(*anchorConfig){
		func(a *anchorConfig) { a.Endpoint = "example.invalid:42" },
		func(a *anchorConfig) { a.Endpoint = c.Home },
		func(a *anchorConfig) { a.Pin = c.OwnerPin },
		func(a *anchorConfig) { a.Pin = c.HomePin },
		func(a *anchorConfig) { a.Pin = "" },
		func(a *anchorConfig) { a.Store = filepath.Join(c.State, "nested") },
		func(a *anchorConfig) { a.PollMS = 0 },
	} {
		*c.Anchor = original
		change(c.Anchor)
		raw, err := json.Marshal(c)
		must(t, err)
		if _, _, err := decodeConfig(raw); !errors.Is(err, errConfig) {
			t.Fatal(*c.Anchor, err)
		}
	}
	c.Anchor = nil
	raw, err = json.Marshal(c)
	must(t, err)
	parsed, _, err = decodeConfig(raw)
	must(t, err)
	if parsed.Anchor != nil || bytes.Contains(raw, []byte(`"anchor"`)) {
		t.Fatal("legacy config enabled anchor")
	}
}

func TestAnchorProvision(t *testing.T) {
	c, path := anchorFixture(t)
	must(t, os.Mkdir(c.Anchor.Store, 0700))
	// fixture wrote the legacy configuration. Its init/check leave the
	// separately provisioned directory empty.
	call(t, path, "init", 0)
	call(t, path, "check", 0)
	entries, err := os.ReadDir(c.Anchor.Store)
	must(t, err)
	if len(entries) != 0 {
		t.Fatal(entries)
	}
	writeConfig(t, path, c)
	call(t, path, "check", 1)
	var out bytes.Buffer
	init := []string{"init", "--anchor", "--config", path}
	if code := run(t.Context(), filepath.Dir(path), init, &out, &out); code != 0 || out.String() != "anchor store initialized\n" {
		t.Fatal(code, out.String())
	}
	if code := run(t.Context(), filepath.Dir(path), init, &out, &out); code != 1 {
		t.Fatal("initialized twice", code)
	}
	call(t, path, "check", 0)
	_, store, err := loadConfig(path)
	must(t, err)
	a, err := openAnchor(c, store, false)
	must(t, err)
	defer a.Close()
	b, err := a.Advance(nil)
	must(t, err)
	ans, err := anchor.VerifyAdvance(store.Pin, c.Identity.Epoch, nil, b)
	must(t, err)
	if ans.Reason != anchor.Malformed {
		t.Fatal(ans)
	}
}

type brokerFixture struct{ ed25519.PrivateKey }

func (k brokerFixture) KeyID() string {
	id, _ := rbsig.KeyID(k.Public().(ed25519.PublicKey))
	return id
}
func (k brokerFixture) Sign(b []byte) (rbsig.EdSignature, error) {
	return rbsig.SignEd25519(k.PrivateKey, b)
}

func TestAnchorCommands(t *testing.T) {
	seed := sha256.Sum256([]byte("anchor command witness"))
	key := ed25519.NewKeyFromSeed(seed[:])
	s, err := anchor.NewMemory(anchor.Config{Authority: key, Epoch: 7})
	must(t, err)
	defer s.Close()
	guard := t.TempDir()
	a := &anchorService{Store: s, guard: guard}
	seed = sha256.Sum256([]byte("anchor command broker"))
	broker := brokerFixture{ed25519.NewKeyFromSeed(seed[:])}
	pub := broker.Public().(ed25519.PublicKey)
	blob := binary.BigEndian.AppendUint32(nil, uint32(len("ssh-ed25519")))
	blob = append(blob, "ssh-ed25519"...)
	blob = binary.BigEndian.AppendUint32(blob, uint32(len(pub)))
	line := "ssh-ed25519 " + base64.StdEncoding.EncodeToString(append(blob, pub...))
	cmdRun := func(op, opt, value string) (string, error) {
		t.Helper()
		args := []string{op, "--config", "CONFIG", opt, value}
		cmd, ok := parseCommand(args)
		if !ok {
			t.Fatal("usage refused", op)
		}
		if os.Geteuid() != ownerUID {
			if err := execute(t.Context(), "/", cmd, io.Discard, io.Discard); !errors.Is(err, cp.ErrRefused) {
				t.Fatal("non-root owner operation", op, err)
			}
		}
		var out bytes.Buffer
		err := anchorCommand(t.Context(), a, cmd, &out)
		return out.String(), err
	}
	id := broker.KeyID()
	got, err := cmdRun("anchor-enroll", "--broker-key", line)
	must(t, err)
	if got != "slot="+id+" fingerprint="+id+"\n" {
		t.Fatal(got)
	}
	if _, err := cmdRun("anchor-enroll", "--broker-key", line); !errors.Is(err, anchor.ErrEnrolled) {
		t.Fatal(err)
	}
	record := anchor.Record{Epoch: 7, Generation: 2, Mark: anchor.Mark{Seq: 4, Head: "sha256:" + strings.Repeat("a", 64)}, Time: "2026-01-02T03:04:05Z"}
	wire, err := anchor.SignRecord(broker, record)
	must(t, err)
	_, err = a.Advance(wire)
	must(t, err)
	got, err = cmdRun("anchor-status", "--slot", id)
	must(t, err)
	if got != "slot="+id+" sequence=4 head="+record.Head+" generation=2 count=1 retired=false\n" {
		t.Fatal(got)
	}
	inhibit := filepath.Join(guard, decisionguard.GuardFile)
	must(t, os.WriteFile(inhibit, nil, 0600))
	if _, err := cmdRun("anchor-retire", "--slot", id); !errors.Is(err, cp.ErrUnavailable) {
		t.Fatal("inhibited retire", err)
	}
	if _, err := a.Advance(wire); !errors.Is(err, cp.ErrUnavailable) {
		t.Fatal("inhibited advance", err)
	}
	challenge := anchor.Challenge{1}
	if reply, err := a.Read(id, challenge); reply != nil || !errors.Is(err, cp.ErrUnavailable) {
		t.Fatal("inhibited read", err)
	}
	must(t, os.Remove(inhibit))
	reply, err := a.Read(id, challenge)
	must(t, err)
	held, reason, err := anchor.VerifyRead(key.Public().(ed25519.PublicKey), pub, 7, challenge, reply)
	if err != nil || reason != "" || held == nil || held.Mark != record.Mark {
		t.Fatalf("read after switch: %v %s %v", held, reason, err)
	}
	got, err = cmdRun("anchor-retire", "--slot", id)
	must(t, err)
	if got != "slot="+id+" retired=true\n" {
		t.Fatal(got)
	}
	b, err := a.Advance(wire)
	must(t, err)
	ans, err := anchor.VerifyAdvance(key.Public().(ed25519.PublicKey), 7, wire, b)
	must(t, err)
	if ans.Reason != anchor.UnknownKey {
		t.Fatal(ans)
	}
}

func TestAnchorStatusBroken(t *testing.T) {
	dir := t.TempDir()
	must(t, os.Chmod(dir, 0700))
	_, key, err := ed25519.GenerateKey(nil)
	must(t, err)
	store, err := anchor.Create(dir, anchor.Config{Authority: key, Epoch: 1})
	must(t, err)
	defer store.Close()
	pub, _, err := ed25519.GenerateKey(nil)
	must(t, err)
	must(t, store.Enroll(pub))
	id, err := rbsig.KeyID(pub)
	must(t, err)
	// Prevent staging the retirement frame, then remove the obstruction.
	pending := filepath.Join(dir, "pending")
	must(t, os.Mkdir(pending, 0700))
	if err := store.Retire(id); !errors.Is(err, anchor.ErrBroken) {
		t.Fatal(err)
	}
	must(t, os.Remove(pending))

	a := &anchorService{Store: store}
	if _, err := a.AnchorStatus(t.Context(), id); err != nil {
		t.Fatalf("owner endpoint cannot sign the status: %v", err)
	}
	cmd := command{op: "anchor-status", anchorSlot: id}
	var out, diag bytes.Buffer
	err = anchorCommand(t.Context(), a, cmd, &out)
	if !errors.Is(err, anchor.ErrBroken) || out.Len() != 0 {
		t.Fatalf("broken status: %q, %v", out.String(), err)
	}
	diagnose(&diag, cmd, err)
	if got := diag.String(); got != "anchor store broken: storage failure, reopen required\n" {
		t.Fatal(got)
	}
}

// The fake links hold each poll until shutdown, so a serial startup cannot
// reach both peers. Each channel is inspected again after serve joins them.
type witnessPolls struct {
	home   chan struct{}
	anchor chan link.Remote
	owner  chan bool
}

func (p witnessPolls) Poll(ctx context.Context, _ link.Witness) error {
	p.home <- struct{}{}
	<-ctx.Done()
	return ctx.Err()
}
func (p witnessPolls) PollAnchor(ctx context.Context, r link.Remote, _ time.Duration, _ uint64, _ link.AnchorWitness) error {
	p.anchor <- r
	<-ctx.Done()
	return ctx.Err()
}
func (p witnessPolls) ServeOwner(l net.Listener, a cp.Administration, _ link.WitnessEvidence, _ string, _ uint32) error {
	_, enabled := a.(link.AnchorAdministration)
	p.owner <- enabled
	_, err := l.Accept()
	return err
}

type heldListener struct {
	net.Listener
	closed chan struct{}
}

func (l heldListener) Accept() (net.Conn, error) { <-l.closed; return nil, net.ErrClosed }
func (l heldListener) Close() error              { close(l.closed); return nil }

func TestAnchorOptionalPoll(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("enabled=%t", enabled), func(t *testing.T) {
			c, _ := anchorFixture(t)
			g := &guardedWitness{Witness: &durable.Witness{}}
			if enabled {
				g.anchor = &anchorService{config: *c.Anchor}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			p := witnessPolls{make(chan struct{}, 1), make(chan link.Remote, 1), make(chan bool, 1)}
			done := make(chan error, 1)
			go func() { done <- serve(ctx, p, g, heldListener{closed: make(chan struct{})}, c.OwnerPin, ownerUID) }()
			select {
			case <-p.home:
			case <-ctx.Done():
				t.Fatal("home poll did not start")
			}
			select {
			case got := <-p.owner:
				if got != enabled {
					t.Fatal("wrong owner capability", got)
				}
			case <-ctx.Done():
				t.Fatal("owner did not start")
			}
			if enabled {
				select {
				case r := <-p.anchor:
					if r.Address != c.Anchor.Endpoint || r.ServerPin != c.Anchor.Pin || r.Network != "tcp" {
						t.Fatal("wrong anchor route")
					}
				case <-ctx.Done():
					t.Fatal("anchor poll did not start")
				}
			}
			cancel()
			must(t, <-done)
			if len(p.anchor) != 0 {
				t.Fatal("unexpected anchor poll")
			}
		})
	}
}
