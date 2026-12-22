//go:build linux

package sandboxstart

import (
	"slices"
	"strings"
	"sync"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/managedprovision"
)

// LaunchIntent is independent of both the daemon's payload and the sandbox
// profile digest. RequestedDigest covers the original owner request.
type LaunchIntent struct {
	Want                        wire.LaunchRequirements
	RegistryID, RequestedDigest string
}

// LaunchEvidence is a value snapshot of the one event that opened the link.
// The string preserves every wire byte without sharing a mutable slice.
type LaunchEvidence struct {
	binding   wire.LaunchBinding
	want      wire.LaunchRequirements
	raw       string
	proofOnly bool
}

func (LaunchEvidence) String() string     { return "sandboxstart.LaunchEvidence{redacted}" }
func (e LaunchEvidence) GoString() string { return e.String() }

// LaunchGate belongs to one start link. The winner stores its evidence before
// waking the holder and admitting connections. Closing a waiting link prevents
// a late callback from opening it.
type LaunchGate struct {
	binding  wire.LaunchBinding
	intent   LaunchIntent
	once     sync.Once
	opened   chan struct{}
	evidence LaunchEvidence

	mu      sync.Mutex
	pending *launchACK
}

type launchACK struct {
	deadline time.Time
	done     chan struct{}
	opened   bool // fixed before done closes, independent of any later retry
}

func NewLaunchGate(binding wire.LaunchBinding, intent LaunchIntent) *LaunchGate {
	return &LaunchGate{binding: binding, intent: intent, opened: make(chan struct{})}
}

func (g *LaunchGate) Opened() <-chan struct{} { return g.opened }

func (g *LaunchGate) Close() { g.once.Do(func() {}) }

// BeginACK brackets one attempt on the authenticated control connection.
// The server serializes attempts through the completion callback. Snapshot
// the result here so a subsequent successful retry cannot rescue a failed dial.
func (g *LaunchGate) BeginACK(deadline time.Time) func() {
	ack := &launchACK{deadline: deadline, done: make(chan struct{})}
	g.mu.Lock()
	g.pending = ack
	g.mu.Unlock()
	return func() {
		g.mu.Lock()
		g.pending = nil
		ack.opened = g.Evidence().raw != ""
		close(ack.done)
		g.mu.Unlock()
	}
}

// WaitOpen decides one dial. Only an ACK already in progress can delay
// refusal. No proof, future attempt or failed write can satisfy that wait.
func (g *LaunchGate) WaitOpen(stop <-chan struct{}) bool {
	g.mu.Lock()
	ack := g.pending
	select {
	case <-g.opened:
		g.mu.Unlock()
		return true
	default:
	}
	g.mu.Unlock()
	if ack == nil {
		return false
	}
	timer := time.NewTimer(time.Until(ack.deadline))
	defer timer.Stop()
	select {
	case <-stop:
		return false
	case <-timer.C:
		return false
	case <-ack.done:
		return ack.opened && time.Now().Before(ack.deadline)
	}
}

// Agreed is the authenticated service's post-write callback.
func (g *LaunchGate) Agreed(b wire.LaunchBinding, want wire.LaunchRequirements, raw string) {
	if b != g.binding || b.Validate() != nil || want != g.intent.Want || raw == "" ||
		len(raw) > wire.MaxControlPayload || managedprovision.Digest([]byte(raw)) != want.SpecDigest {
		return
	}
	g.once.Do(func() {
		g.evidence = LaunchEvidence{binding: b, want: want, raw: raw}
		close(g.opened)
	})
}

// WaivedProof is only for the command's explicit dev waiver. Even a partial
// spec expectation excludes this route.
func (g *LaunchGate) WaivedProof() {
	if g.intent != (LaunchIntent{}) || g.binding.Validate() != nil {
		return
	}
	g.once.Do(func() {
		g.evidence = LaunchEvidence{binding: g.binding, proofOnly: true}
		close(g.opened)
	})
}

func (g *LaunchGate) Evidence() LaunchEvidence {
	select {
	case <-g.opened:
		return g.evidence
	default:
		return LaunchEvidence{}
	}
}

// checkLaunch runs before the first host call. Check the full binding against
// the verified record, its tuple and the approved input bytes. Never use the
// peer's values as expectations or copy them into the plan or a diagnostic.
func (h *holder) checkLaunch() error {
	c := &h.cfg
	b, t, e, intent := c.Binding, c.Tuple, c.Evidence, c.Intent
	bad := func() error {
		return refused(wire.StartSpecRefused, "the launch evidence does not match the approved inputs")
	}
	if b.Validate() != nil || b != e.binding || b.Role != t.Role || b.Epoch != t.Launch.Epoch ||
		b.Intent != t.Launch.Intent || b.Holder.Authority != t.Authority || b.Holder.Incarnation != t.Incarnation ||
		h.mi.SHA256 != c.InputsSHA256 {
		return bad()
	}
	if e.proofOnly {
		// A strict reservation always requires a spec ACK, even in dev.
		if c.seams.strictDelivery == nil && intent == (LaunchIntent{}) && e.raw == "" &&
			e.want == (wire.LaunchRequirements{}) && devProofAllowed(c) {
			return nil
		}
		return bad()
	}
	if e.want != intent.Want || intent.Want.Build.Revision == "" || len(e.raw) > wire.MaxControlPayload {
		return bad()
	}
	spec, err := wire.DecodeLaunchSpec([]byte(e.raw), intent.Want.SpecDigest)
	in := h.mi.Inputs
	if err != nil || spec.Pack != intent.Want.Pack || !strings.HasPrefix(spec.Pack.Name, in.Runtime+"@") ||
		spec.Epoch != b.Epoch || spec.IntentID != b.Intent || spec.RegistryID != intent.RegistryID ||
		spec.ProfileDigest != intent.RequestedDigest || !slices.Equal(spec.Argv, in.AgentArgv) ||
		len(spec.Env) != len(in.AgentEnv) {
		return bad()
	}
	for i, pair := range spec.Env {
		if pair.Name != in.AgentEnv[i].Name || pair.Value != in.AgentEnv[i].Value {
			return bad()
		}
	}
	// No build has an independent managed policy and delivery verifier.
	// Comparing the wire digest cannot establish either fact.
	if h.cfg.seams.policyAndDelivery == nil || !h.cfg.seams.policyAndDelivery(spec) {
		return refused(wire.StartNoRelease, "managed policy and delivery are unverified")
	}
	return nil
}
