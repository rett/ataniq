//go:build linux

package serve

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/managedprovision"
	"ataniq/internal/unitid"
)

// Only refusal cleanup is allowed. Any source check, accept, plan, canary,
// judged wait or release uses a nil embedded interface and fails the test.
type untouchedHost struct{ sandboxstart.HolderHost }
type closedLink struct {
	sandboxstart.StartLink
	closed bool
}

func (l *closedLink) Close() error { l.closed = true; return nil }

type refusalStatus struct {
	sandboxstart.HolderStatus
	got []wire.StartStatus
}

func (s *refusalStatus) Set(st wire.StartStatus) error { s.got = append(s.got, st); return nil }

func TestLaunchAgreementToSandbox(t *testing.T) {
	inputs, err := os.ReadFile("../../managedprovision/testdata/inputs.golden")
	if err != nil {
		t.Fatal(err)
	}
	m, err := managedprovision.Decode(inputs)
	if err != nil {
		t.Fatal(err)
	}
	// The golden names a provider host under .invalid. A managed policy with an
	// egress proxy takes only a host of its list.
	policy, err := sandboxnet.LookupPolicy(sandboxnet.ManagedPolicy)
	if err != nil {
		t.Fatal(err)
	}
	if policy.HasProxy() {
		m.Inputs = bytes.Replace(m.Inputs, []byte(`"provider_host":"provider.example.invalid"`), []byte(`"provider_host":"`+policy.TunnelHosts()[0]+`"`), 1)
		if inputs, err = managedprovision.Encode(m); err != nil {
			t.Fatal(err)
		}
	}
	cfg, raw := preStartConfig(t)
	spec, err := wire.DecodeLaunchSpec(raw, cfg.Launch.SpecDigest)
	if err != nil {
		t.Fatal(err)
	}
	b := cf01Binding()
	b.Role = m.Project + "/lead"
	spec.IntentID = b.Intent
	spec.RegistryID = b.Role
	spec.Argv = m.Agent.Argv
	spec.Env = []wire.LaunchEnv{{Name: "SAMPLE_MODE", Value: "1"}}
	tuple := unitid.Tuple{Role: b.Role, Authority: b.Holder.Authority, Incarnation: b.Holder.Incarnation,
		Launch: unitid.Launch{Epoch: b.Epoch, Intent: b.Intent}}
	mi, err := sandboxstart.JudgeManaged(m, inputs, tuple)
	if err != nil {
		t.Fatal(err)
	}
	spec.Pack.Name = mi.Inputs.Runtime + "@v1+abc"
	hello, err := cfg.holderHello()
	if err != nil {
		t.Fatal(err)
	}
	hello.Packs = []wire.PackIdentity{spec.Pack}
	cfg.holderHello = func() (wire.ControlHello, error) { return hello, nil }
	cfg.Launch.Pack = spec.Pack
	raw, err = wire.EncodeLaunchSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	// A re-encoding would lose these bytes.
	raw = append(raw, ' ', '\n')
	cfg.Launch.SpecDigest = fmt.Sprintf("%x", sha256.Sum256(raw))
	intent := sandboxstart.LaunchIntent{Want: cfg.Launch, RegistryID: b.Role, RequestedDigest: spec.ProfileDigest}
	gate := sandboxstart.NewLaunchGate(b, intent)
	cfg.Lead = b.Role
	cfg.LaunchAuth = &LaunchAuth{Binding: b, Secret: cf01Secret(), Nonce: &seqReader{}}
	cfg.LaunchAgreed = gate.Agreed
	if err := cfg.checkLaunchAuth(); err != nil {
		t.Fatal(err)
	}
	_, r := pipeLaunch(cfg)
	d := r.dial(t)
	d.handshake()
	// Substitution even of whitespace fails before any evidence appears.
	d.mustSend(bytes.TrimSpace(raw))
	d.refusal(string(wire.RefuseSpecDigest))
	d.closed()
	if gate.Evidence() != (sandboxstart.LaunchEvidence{}) {
		t.Fatal("refusal published evidence")
	}
	d = r.dial(t)
	d.handshake()
	d.mustSend(raw)
	if gate.Evidence() != (sandboxstart.LaunchEvidence{}) {
		t.Fatal("proof or pending ACK opened the link")
	}
	if string(d.read()) != `{"ok":true}` {
		t.Fatal("missing agreement")
	}
	d.closed()
	clear(raw)
	select {
	case <-gate.Opened():
	default:
		t.Fatal("agreement did not reach the start link")
	}
	c := sandboxstart.HolderConfig{Tuple: tuple,
		Binding: b, Intent: intent, Evidence: gate.Evidence(), InputsSHA256: mi.SHA256, InputsRaw: inputs, Workspace: m.Workspace, Host: untouchedHost{}}
	for _, tc := range []struct {
		name   string
		reason wire.StartReason
		change func(*sandboxstart.HolderConfig)
	}{
		{"intact but unverified policy and delivery", wire.StartNoRelease, func(*sandboxstart.HolderConfig) {}},
		{"substituted store", wire.StartSpecRefused, func(c *sandboxstart.HolderConfig) { c.Binding.Holder.Store = "another" }},
		{"substituted registry", wire.StartSpecRefused, func(c *sandboxstart.HolderConfig) { c.Intent.RegistryID = "another" }},
		{"substituted input command", wire.StartSpecRefused, func(c *sandboxstart.HolderConfig) {
			m.Agent.Argv = append(m.Agent.Argv, "private")
			raw, err := managedprovision.Encode(m)
			if err != nil {
				t.Fatal(err)
			}
			c.InputsRaw = raw
			c.InputsSHA256 = managedprovision.Digest(raw)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := c
			tc.change(&cfg)
			link, st := &closedLink{}, &refusalStatus{}
			cfg.Link, cfg.Status = link, st
			_, err := sandboxstart.RunHolder(context.Background(), cfg)
			var me *sandboxstart.ManagedError
			if !errors.As(err, &me) || me.Step != sandboxstart.StepValidate || me.Reason != tc.reason || !link.closed ||
				len(st.got) != 1 || st.got[0] != (wire.StartStatus{Phase: wire.StartRefused, Reason: tc.reason}) || strings.Contains(err.Error(), "private") {
				t.Fatalf("unexpected sandbox result: %v, status %v", err, st.got)
			}
		})
	}
}

// A real control exchange over net.Pipe with a session only for counters.
func pipeLaunch(cfg Config) (*Server, *rig) {
	s := &Server{cfg: cfg, sess: &session.Session{}, evq: make(chan evItem, eventQueue), start: wire.StartStatus{Phase: wire.StartWaiting}}
	return s, &rig{e: &env{srv: s}, secret: cf01Secret(), binding: cfg.LaunchAuth.Binding, dnonce: bytes.Repeat([]byte{1}, wire.LaunchAuthNonceSize)}
}

func TestLaunchACK(t *testing.T) {
	for _, mode := range []string{"failed", "racing", "stale"} {
		t.Run(mode, func(t *testing.T) {
			cfg, raw := preStartConfig(t)
			b := cf01Binding()
			raw, cfg.Launch.SpecDigest = boundSpec(raw, b.Intent)
			cfg.LaunchAuth = &LaunchAuth{Binding: b, Secret: cf01Secret(), Nonce: &seqReader{}}
			var calls atomic.Int32
			cfg.LaunchAgreed = func(got wire.LaunchBinding, want wire.LaunchRequirements, payload string) {
				if got != b || want != cfg.Launch || payload != string(raw) {
					t.Error("wrong evidence")
				}
				calls.Add(1)
			}
			s, r := pipeLaunch(cfg)
			r.settle(t, "first", func(t *testing.T, d *dconn) {
				d.handshake()
				d.mustSend(raw)
				// Consume just the frame type. The first write is still blocked.
				if _, err := io.ReadFull(d.c, make([]byte, 1)); err != nil {
					t.Fatal(err)
				}
				switch mode {
				case "failed":
					return // pipe cleanup interrupts and joins the writer
				case "racing":
					second := r.dial(t)
					second.handshake()
					expectDecision(t, second.c, raw, wire.CodeBusy)
					second.closed()
				case "stale":
					if err := s.SetStart(wire.StartStatus{Phase: wire.StartRefused, Reason: wire.StartNoRelease}); err != nil {
						t.Fatal(err)
					}
				}
				if calls.Load() != 0 {
					t.Fatal("early evidence")
				}
				if _, err := io.ReadAll(d.c); err != nil {
					t.Fatal(err)
				}
			})
			if mode != "racing" && (calls.Load() != 0 || s.agreed) {
				t.Fatal("failed or stale ACK published evidence")
			}
			if mode == "stale" {
				return
			}
			for range 2 {
				d := r.dial(t)
				d.handshake()
				expectDecision(t, d.c, raw, "")
				d.closed()
			}
			d := r.dial(t)
			d.handshake()
			expectDecision(t, d.c, append(bytes.Clone(raw), ' '), string(wire.RefuseSpecDigest))
			d.closed()
			if calls.Load() != 1 || !s.agreed {
				t.Fatal("accepted bytes lost or replaced")
			}
		})
	}
	c := Config{LaunchAgreed: func(wire.LaunchBinding, wire.LaunchRequirements, string) {}}
	if c.checkLaunchAuth() == nil {
		t.Fatal("callback without authentication")
	}
	c = Config{LaunchPending: (&sandboxstart.LaunchGate{}).BeginACK}
	if c.checkLaunchAuth() == nil {
		t.Fatal("pending callback without authentication")
	}
}

func TestLaunchACKPublication(t *testing.T) {
	for _, mode := range []string{"delayed", "failed", "stale"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cfg, raw := preStartConfig(t)
				b := cf01Binding()
				raw, cfg.Launch.SpecDigest = boundSpec(raw, b.Intent)
				cfg.LaunchAuth = &LaunchAuth{Binding: b, Secret: cf01Secret(), Nonce: &seqReader{}}
				gate := sandboxstart.NewLaunchGate(b, sandboxstart.LaunchIntent{Want: cfg.Launch})
				cfg.LaunchPending = gate.BeginACK
				hold, publish := context.WithCancel(context.Background())
				cfg.LaunchAgreed = func(b wire.LaunchBinding, want wire.LaunchRequirements, raw string) {
					<-hold.Done()
					gate.Agreed(b, want, raw)
				}
				s, r := pipeLaunch(cfg)
				d := r.dial(t)
				defer publish()
				d.handshake()
				synctest.Wait()
				if gate.WaitOpen(nil) {
					t.Fatal("proof opened the link")
				}
				d.mustSend(raw)
				if mode == "delayed" {
					if string(d.read()) != `{"ok":true}` {
						t.Fatal("missing agreement")
					}
				} else if _, err := io.ReadFull(d.c, make([]byte, 1)); err != nil {
					t.Fatal(err)
				}
				// The daemon has read OK (or a prefix). A dial now must
				// neither fail nor reach the starter until this ACK resolves.
				result := make(chan bool, 1)
				go func() { result <- gate.WaitOpen(nil) }()
				synctest.Wait()
				if len(result) != 0 || gate.Evidence() != (sandboxstart.LaunchEvidence{}) {
					t.Fatal("premature admission decision or publication")
				}
				switch mode {
				case "delayed":
					publish()
				case "failed":
					d.c.Close()
				case "stale":
					if err := s.SetStart(wire.StartStatus{Phase: wire.StartRefused, Reason: wire.StartNoRelease}); err != nil {
						t.Fatal(err)
					}
					if _, err := io.ReadAll(d.c); err != nil {
						t.Fatal(err)
					}
				}
				synctest.Wait()
				if len(result) != 1 || <-result != (mode == "delayed") {
					t.Fatal("dial did not resolve with its ACK")
				}
			})
		})
	}
}
