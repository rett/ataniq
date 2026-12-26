//go:build linux

package sandboxstart

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/leadsandbox/startwire"
	"ataniq/internal/managedprovision"
)

func TestHolderInputsSnapshot(t *testing.T) {
	r := newHRig(t)
	writeFile(t, r.root+rigInputs, []byte("replacement"), 0644)
	h := holder{cfg: r.hcfg}
	if err := h.validate(); err != nil {
		t.Fatal(err)
	}
	if h.mi.SHA256 != managedprovision.Digest(r.raw) {
		t.Fatal("workload digest differs from the pre-filter inputs")
	}
}

// refusedWith checks a refusal: the reason in the error and in the last
// status, no release asked and none written, and both connections and
// start.sock closed.
func (r *hRig) refusedWith(err error, reason wire.StartReason, afterRelease bool) {
	t := r.t
	t.Helper()
	var me *ManagedError
	if !errors.As(err, &me) || me.Reason != reason {
		t.Fatalf("RunHolder gave %v, want %s", err, reason)
	}
	if last := r.status.last(); last != (wire.StartStatus{Phase: wire.StartRefused, Reason: reason}) {
		t.Errorf("last status %+v", last)
	}
	if !afterRelease && (r.rel.asks != 0 || len(r.frame) != 0) {
		t.Errorf("%d asks, frame %q", r.rel.asks, r.frame)
	}
	took := slices.Contains(r.phases(), wire.StartPreparing) // the holder took the starter's connection
	if r.link.closes == 0 || (r.gate != nil && r.gate.closes == 0) || (took && r.hStarter.closes == 0) {
		t.Errorf("not closed: link %d, gate %v, starter %v", r.link.closes, r.gate, r.hStarter)
	}
}

// released checks a start that was released, with one ask and one frame.
func (r *hRig) released(st HolderStarted, err error) {
	t := r.t
	t.Helper()
	if err != nil {
		t.Fatalf("RunHolder: %v", err)
	}
	if r.status.last().Phase != wire.StartReleased || r.rel.asks != 1 || st.Plan == nil || st.Starter == nil {
		t.Errorf("status %+v, %d asks", r.status.last(), r.rel.asks)
	}
}

// notReleased checks that the phase released was never set and that the gate
// got only the admission byte.
func (r *hRig) notReleased() {
	r.t.Helper()
	if slices.Contains(r.phases(), wire.StartReleased) {
		r.t.Errorf("released was set: %v", r.phases())
	}
	if r.gate == nil || len(r.gate.writes) != 1 || !bytes.Equal(r.gate.writes[0], []byte{startwire.GateAdmit}) {
		r.t.Errorf("the gate got %q", r.gate.writes)
	}
}

// editSpec changes the spec of ready.
func editSpec(t *testing.T, edit func(*assert.Spec)) func(*startwire.Ready) {
	return func(rdy *startwire.Ready) {
		s, err := assert.DecodeSpecBytes(rdy.Spec)
		if err != nil {
			t.Fatal(err)
		}
		edit(&s)
		if rdy.Spec, err = assert.EncodeSpec(s); err != nil {
			t.Fatal(err)
		}
	}
}

// editSpecUnchecked is editSpec for a change that the managed policy may give a
// spec no valid form for: a starter can write any bytes, so they are encoded
// without the spec's own checks.
func editSpecUnchecked(t *testing.T, edit func(*assert.Spec)) func(*startwire.Ready) {
	return func(rdy *startwire.Ready) {
		s, err := assert.DecodeSpecBytes(rdy.Spec)
		if err != nil {
			t.Fatal(err)
		}
		edit(&s)
		if rdy.Spec, err = json.Marshal(s); err != nil {
			t.Fatal(err)
		}
	}
}

// lineWith is the honest report line with another status for assertion n.
func (r *hRig) lineWith(n int, st assert.Status) func(digest string) []byte {
	return func(digest string) []byte {
		rep, err := assert.ParseProbeLine(r.honestLine(digest))
		if err != nil {
			r.t.Error(err)
		}
		found := false
		for i := range rep.Results {
			if rep.Results[i].Number == n {
				rep.Results[i].Status, found = st, true
			}
		}
		if !found {
			r.t.Errorf("the honest report has no assertion %d", n)
		}
		return assert.EncodeLine(rep)
	}
}

// nowHook is a host whose clock runs f once before it answers: the outside
// step (step 6) is the only caller of Now on the managed path, so f runs at
// its start, on the sequence's goroutine.
type nowHook struct {
	HolderHost
	once sync.Once
	f    func()
}

func (n *nowHook) Now() time.Time {
	n.once.Do(n.f)
	return n.HolderHost.Now()
}

// openNetwork gives a spec the network policy that limits nothing.
func openNetwork(s *assert.Spec) {
	s.NetworkPolicy, s.NetworkDenied, s.NetworkAllowed = sandboxnet.PolicyOpen, nil, ""
}

// A holder whose own pin were open must not agree with a starter whose spec is
// open: checkReady refuses the pair, though each matches the other.
func TestCheckReadyRefusesAnOpenPin(t *testing.T) {
	r := newHRig(t)
	pin, err := r.pin()
	if err != nil {
		t.Fatal(err)
	}
	canary := &assert.Canary{TCP: "127.0.0.1:40123", Abstract: "sample"}
	h := &holder{cfg: r.hcfg, pin: pin, pl: r.expected(), canary: canary, holderPaths: managedHolderPaths(r.hcfg.LaunchFolder, r.hook, "", pin)}
	h.ready = r.honestReady(startwire.Start{HolderFacts: startwire.HolderFacts{Canary: startwire.Canary{TCP: canary.TCP, Abstract: canary.Abstract}}})
	if err := h.checkReady(); err != nil {
		t.Fatalf("the honest pair: %v", err)
	}
	editSpec(t, openNetwork)(&h.ready)
	for _, name := range []sandboxnet.PolicyName{"", sandboxnet.PolicyOpen} {
		h.pin.Network = name
		var re *refusal
		if err := h.checkReady(); !errors.As(err, &re) || re.reason != wire.StartSpecRefused || !strings.Contains(err.Error(), "the holder's own network policy") {
			t.Errorf("a pin and a spec for the open policy (%q): %v", name, err)
		}
	}
}

// A pin with an earlier policy of managed starts is refused by the check of the
// name, although that policy could be checked and the starter's spec agrees
// with it.
func TestCheckReadyRefusesAnEarlierPolicysPin(t *testing.T) {
	for _, name := range []sandboxnet.PolicyName{sandboxnet.PolicyDropLocal, sandboxnet.PolicyProviderOnly1} {
		t.Run(string(name), func(t *testing.T) { checkReadyRefusesThePin(t, name) })
	}
}

func checkReadyRefusesThePin(t *testing.T, name sandboxnet.PolicyName) {
	r := newHRig(t)
	pin, err := r.pin()
	if err != nil {
		t.Fatal(err)
	}
	policy, err := sandboxnet.LookupPolicy(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := networkLock(policy); err != nil {
		t.Fatalf("the lock by content refuses the policy, so this test proves nothing of the name: %v", err)
	}
	canary := &assert.Canary{TCP: "127.0.0.1:40123", Abstract: "sample"}
	h := &holder{cfg: r.hcfg, pin: pin, pl: r.expected(), canary: canary, holderPaths: managedHolderPaths(r.hcfg.LaunchFolder, r.hook, "", pin)}
	h.ready = r.honestReady(startwire.Start{HolderFacts: startwire.HolderFacts{Canary: startwire.Canary{TCP: canary.TCP, Abstract: canary.Abstract}}})
	if err := h.checkReady(); err != nil {
		t.Fatalf("the honest pair: %v", err)
	}
	editSpec(t, func(s *assert.Spec) {
		s.NetworkPolicy = policy.Name()
		s.NetworkDenied, s.NetworkAllowed = assert.NetworkSentinels(policy)
	})(&h.ready)
	h.pin.Network = policy.Name()
	var re *refusal
	if err := h.checkReady(); !errors.As(err, &re) || re.reason != wire.StartSpecRefused ||
		!strings.Contains(err.Error(), "the holder's own network policy is not the one of managed starts") {
		t.Errorf("a pin and a spec for %s: %v", policy.Name(), err)
	}
}

// checkNetwork compares the allowed address itself, for a spec value that no
// decoder has checked: the managed policy's own sentinels pass, and the same
// ones with another allowed address are refused.
func TestCheckNetworkComparesTheAllowedAddress(t *testing.T) {
	policy := managedPolicyOf(t)
	h := &holder{pin: profile.Inputs{Network: policy.Name()}}
	spec := assert.Spec{NetworkPolicy: policy.Name()}
	spec.NetworkDenied, spec.NetworkAllowed = assert.NetworkSentinels(policy)
	if err := h.checkNetwork(spec); err != nil {
		t.Fatalf("the policy's own sentinels: %v", err)
	}
	spec.NetworkAllowed = "192.0.2.2"
	var re *refusal
	if err := h.checkNetwork(spec); !errors.As(err, &re) || re.reason != wire.StartSpecRefused ||
		!strings.Contains(err.Error(), "does not hold the network policy's sentinels") {
		t.Errorf("another allowed address: %v", err)
	}
}

// The sentinels of provider-only/1 are those of the managed policy, so only the
// name shows that a starter's spec is made for that policy. It is refused.
func TestCheckNetworkComparesThePolicysName(t *testing.T) {
	policy := managedPolicyOf(t)
	first, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderOnly1)
	if err != nil {
		t.Fatal(err)
	}
	spec := assert.Spec{NetworkPolicy: first.Name()}
	spec.NetworkDenied, spec.NetworkAllowed = assert.NetworkSentinels(first)
	if denied, allowed := assert.NetworkSentinels(policy); !slices.Equal(spec.NetworkDenied, denied) || spec.NetworkAllowed != allowed {
		t.Fatalf("the sentinels of %s are not those of %s, so this test proves nothing of the name", first.Name(), policy.Name())
	}
	h := &holder{pin: profile.Inputs{Network: policy.Name()}}
	var re *refusal
	if err := h.checkNetwork(spec); !errors.As(err, &re) || re.reason != wire.StartSpecRefused ||
		!strings.Contains(err.Error(), "does not hold the network policy's sentinels") {
		t.Errorf("a spec for %s: %v", first.Name(), err)
	}
}

// networkLock passes a policy that a check from inside can prove, whatever its
// name, and refuses one that gives such a check nothing.
func TestNetworkLockRefusesWhatCannotBeChecked(t *testing.T) {
	for _, name := range []sandboxnet.PolicyName{sandboxnet.PolicyDropLocal, sandboxnet.ManagedPolicy} {
		p, err := sandboxnet.LookupPolicy(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := networkLock(p); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	open, err := sandboxnet.LookupPolicy(sandboxnet.PolicyOpen)
	if err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]sandboxnet.Policy{"open": open, "the zero Policy": {}} {
		var re *refusal
		if err := networkLock(p); !errors.As(err, &re) || re.reason != wire.StartSpecRefused ||
			!strings.Contains(err.Error(), "the holder's own network policy has nothing to check") {
			t.Errorf("%s: %v, want the refusal of a policy with nothing to check", name, err)
		}
	}
}

func TestManagedHolderStart(t *testing.T) {
	for _, c := range []struct {
		name   string
		reason wire.StartReason
		setup  func(t *testing.T, r *hRig)
	}{
		{"PlanWithoutGateNoLaunch", wire.StartPlanMismatch, func(t *testing.T, r *hRig) { r.hcfg.build = dropGate }},
		{"DigestDisagreementRefused", wire.StartPlanMismatch, func(t *testing.T, r *hRig) {
			r.editReady = func(rdy *startwire.Ready) { rdy.Plan.Digest = strings.Repeat("1", 64) }
		}},
		{"SpecWithoutCanaryRefused", wire.StartSpecRefused, func(t *testing.T, r *hRig) {
			r.editReady = editSpec(t, func(s *assert.Spec) { s.LoopbackTCP = "127.0.0.1:1" })
		}},
		{"SpecWithOtherHolderPathsRefused", wire.StartSpecRefused, func(t *testing.T, r *hRig) {
			r.editReady = editSpec(t, func(s *assert.Spec) { s.HolderPaths = s.HolderPaths[1:] })
		}},
		{"SpecSeccompNotThePinsRefused", wire.StartSpecRefused, func(t *testing.T, r *hRig) {
			// Assertion 5's outside half reads the expectation from the spec.
			r.editReady = editSpec(t, func(s *assert.Spec) { s.SeccompExpected = !s.SeccompExpected })
		}},
		{"SpecWithoutOneDeniedAddressRefused", wire.StartSpecRefused, func(t *testing.T, r *hRig) {
			r.editReady = editSpec(t, func(s *assert.Spec) { s.NetworkDenied = s.NetworkDenied[1:] })
		}},
		{"SpecWithDeniedAddressesSwappedRefused", wire.StartSpecRefused, func(t *testing.T, r *hRig) {
			r.editReady = editSpec(t, func(s *assert.Spec) {
				s.NetworkDenied[0], s.NetworkDenied[1] = s.NetworkDenied[1], s.NetworkDenied[0]
			})
		}},
		{"SpecWithAnotherDeniedAddressRefused", wire.StartSpecRefused, func(t *testing.T, r *hRig) {
			r.editReady = editSpec(t, func(s *assert.Spec) { s.NetworkDenied[0] = "10.0.0.10" })
		}},
		{"SpecWithOneMoreDeniedAddressRefused", wire.StartSpecRefused, func(t *testing.T, r *hRig) {
			r.editReady = editSpec(t, func(s *assert.Spec) { s.NetworkDenied = append(s.NetworkDenied, "10.0.0.10") })
		}},
		{"SpecWithTheOpenPolicyRefused", wire.StartSpecRefused, func(t *testing.T, r *hRig) {
			r.editReady = editSpec(t, openNetwork)
		}},
		// Under a policy with an egress proxy a spec may name no allowed address,
		// so the decoder refuses this one before checkNetwork compares it:
		// TestCheckNetworkComparesTheAllowedAddress holds that comparison.
		{"SpecWithAnotherAllowedAddressRefused", wire.StartSpecRefused, func(t *testing.T, r *hRig) {
			r.editReady = editSpecUnchecked(t, func(s *assert.Spec) { s.NetworkAllowed = "192.0.2.2" })
		}},
		{"SpecWithAnOptionalAssertionRefused", wire.StartSpecRefused, func(t *testing.T, r *hRig) {
			r.editReady = editSpec(t, func(s *assert.Spec) { s.Optional = []int{assert.OptionalAssertion} })
		}},
		{"FailedNetworkLimitsZeroReleases", wire.StartInsideFailed, func(t *testing.T, r *hRig) {
			r.report = r.lineWith(12, assert.StatusFailed)
		}},
		{"NetworkLimitsNotCheckedZeroReleases", wire.StartNoRelease, func(t *testing.T, r *hRig) {
			r.report = r.lineWith(12, assert.StatusNotChecked)
		}},
		{"StartSockNotClosedNoRelease", wire.StartNoRelease, func(t *testing.T, r *hRig) {
			r.link.closeErr = errors.New("sample")
		}},
		{"ReportTimeoutRefuses", wire.StartReportTimeout, func(t *testing.T, r *hRig) { r.noReport = true }},
		{"OldBwrapLineRefused", wire.StartStarterRefused, func(t *testing.T, r *hRig) {
			r.editReady = func(rdy *startwire.Ready) { rdy.Versions.Bwrap = "bubblewrap 0.4.0" }
		}},
		{"NoLockRefused", wire.StartStarterRefused, func(t *testing.T, r *hRig) { r.editReady = func(rdy *startwire.Ready) { rdy.LockHeld = false } }},
		{"StarterGoneRefuses", wire.StartWorkloadSilent, func(t *testing.T, r *hRig) { r.starterGone = true }},
		{"NoStarterRefuses", wire.StartWorkloadSilent, func(t *testing.T, r *hRig) { r.noStarter = true; r.fireWait(waitStarter) }},
		{"ByteBeforeReleaseZeroReleases", wire.StartGateNoise, func(t *testing.T, r *hRig) {
			r.status.served = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
			r.afterReport = func(g *halfConn) { g.Write([]byte("x")) }
		}},
		{"FailedInsideReportZeroReleases", wire.StartInsideFailed, func(t *testing.T, r *hRig) {
			r.report = func(d string) []byte {
				return bytes.Replace(r.honestLine(d), []byte(`"status":"ok"`), []byte(`"status":"failed"`), 1)
			}
		}},
		{"NoJudgedAnswerNoRelease", wire.StartDaemonSilent, func(t *testing.T, r *hRig) {
			r.status.served = func(ctx context.Context) error { r.fireWait(waitServed); <-ctx.Done(); return ctx.Err() }
		}},
		{"NoSeamZeroReleases", wire.StartNoRelease, func(t *testing.T, r *hRig) { r.hcfg.Release = nil }},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newHRig(t)
			c.setup(t, r)
			_, err := r.run()
			r.refusedWith(err, c.reason, false)
			if c.name == "PlanWithoutGateNoLaunch" && len(r.phases()) != 1 {
				t.Errorf("phases %v: a connection was served", r.phases())
			}
		})
	}
	t.Run("GateOnlyAfterLaunch", func(t *testing.T) {
		r := newHRig(t)
		r.preLaunch = true
		r.released(r.run())
		if len(r.preGot) != 0 || r.pre == nil {
			t.Errorf("the connection before launch got %q", r.preGot)
		}
	})
	t.Run("GateNeverAcceptedBeforeLaunch", func(t *testing.T) {
		// Accept took the connection during the ready wait and hands it
		// over after: it is still closed with no byte, never the gate.
		r := newHRig(t)
		r.lateAccept = true
		r.released(r.run())
		if h := r.lateHolder; h == nil || h.admitted || len(h.writes) != 0 || h.closes == 0 {
			t.Errorf("the connection accepted before launch: %+v", h)
		}
	})
	t.Run("GateFromAnotherCgroupRefused", func(t *testing.T) {
		r := newHRig(t)
		r.badGate = true
		r.released(r.run())
		if r.badHolder == nil || len(r.badHolder.writes) != 0 || r.badHolder.closes == 0 {
			t.Errorf("the refused peer: %+v", r.badHolder)
		}
	})
	t.Run("AdmissionByteAfterThePeerCheck", func(t *testing.T) {
		r := newHRig(t)
		r.released(r.run())
		if !r.gate.admitted || len(r.gate.early) != 0 || !bytes.Equal(r.admitByte, []byte{startwire.GateAdmit}) {
			t.Errorf("admitted %v, before the check %q, byte %q", r.gate.admitted, r.gate.early, r.admitByte)
		}
	})
	t.Run("StartSockGoneBeforeRelease", func(t *testing.T) {
		r := newHRig(t)
		r.released(r.run())
		ev := r.log.list()
		if i, j := slices.Index(ev, "link closed"), slices.Index(ev, "release asked"); i < 0 || j < i {
			t.Errorf("events %v", ev)
		}
		r = newHRig(t)
		r.link.notGone = true
		_, err := r.run()
		r.refusedWith(err, wire.StartNoRelease, false)
	})
	t.Run("ReleasesOnItsOwnWrite", func(t *testing.T) {
		r := newHRig(t)
		r.released(r.run())
	})
	t.Run("CanaryHitBeforeWriteRefusesWithoutFrame", func(t *testing.T) {
		r := newHRig(t)
		r.hcfg.seams.beforeWrite = func(<-chan struct{}) {
			if err := (assert.HostSystem{}).Dial("tcp", r.hh.canary[0].TCP, time.Second); err != nil {
				t.Error(err)
			}
		}
		_, err := r.run()
		r.refusedWith(err, wire.StartOutsideFailed, true)
		r.notReleased()
		if r.rel.asks != 1 || len(r.frame) != 0 || !strings.Contains(err.Error(), "1 on loopback") {
			t.Errorf("%d asks, frame %q, error %v", r.rel.asks, r.frame, err)
		}
	})
	for _, peer := range []string{"gate", "starter"} {
		t.Run("PeerEndsDuringFinalDrain/"+peer, func(t *testing.T) {
			r := newHRig(t)
			var gateDone, starterDone <-chan struct{}
			r.hcfg.seams.starterWatched = func(done <-chan struct{}) { starterDone = done }
			r.hcfg.seams.beforeWrite = func(done <-chan struct{}) { gateDone = done }
			r.hcfg.seams.drain = func(check func() assert.Result) assert.Result {
				if peer == "gate" {
					r.gatePeer.CloseWrite()
					if !within(gateDone) {
						t.Error("gate reader did not end")
					}
				} else {
					r.starter.Close()
					if !within(starterDone) {
						t.Error("starter reader did not end")
					}
				}
				return check()
			}
			_, err := r.run()
			reason := wire.StartGateNoise
			if peer == "starter" {
				reason = wire.StartWorkloadSilent
			}
			r.refusedWith(err, reason, true)
			r.notReleased()
		})
	}
	t.Run("ReleaseCarriesThisAttemptsBinding", func(t *testing.T) {
		r := newHRig(t)
		r.released(r.run())
		want, err := assert.BoundReleaseFrame(assert.ReleaseBinding{RoleEpoch: r.tup.Launch.Epoch, Intent: r.tup.Launch.Intent, Digest: r.expected().Digest}, r.honestLine(r.expected().Digest))
		if err != nil || !bytes.Equal(r.frame, want) {
			t.Errorf("frame %q, want %q (%v)", r.frame, want, err)
		}
	})
	t.Run("OneReleaseThenShutdown", func(t *testing.T) {
		r := newHRig(t)
		r.released(r.run())
		if len(r.gate.writes) != 2 || !bytes.Equal(r.gate.writes[1], r.frame) || !bytes.HasPrefix(r.frame, []byte(assert.ReleasePrefix+"v2 ")) || !r.gate.shut {
			t.Errorf("writes %q, shut %v", r.gate.writes, r.gate.shut)
		}
	})
	t.Run("ReleasedOnlyAfterTheGateEnded", func(t *testing.T) {
		r := newHRig(t)
		var before wire.StartPhase
		r.afterFrame = func(g *halfConn) { before = r.status.last().Phase; g.CloseWrite() }
		r.released(r.run())
		if before != wire.StartJudged {
			t.Errorf("the phase before the gate ended was %s", before)
		}
	})
	t.Run("ByteAfterReleaseRefusesAndEndsTheStarter", func(t *testing.T) {
		r := newHRig(t)
		r.afterFrame = func(g *halfConn) { g.Write([]byte("x")) }
		_, err := r.run()
		r.refusedWith(err, wire.StartGateNoise, true)
		if r.rel.asks != 1 || len(r.frame) == 0 {
			t.Errorf("%d asks, frame %q", r.rel.asks, r.frame)
		}
	})
	t.Run("GateNotEndedAfterReleaseRefuses", func(t *testing.T) {
		r := newHRig(t)
		r.afterFrame = func(*halfConn) { r.fireWait(waitEnd) }
		_, err := r.run()
		r.refusedWith(err, wire.StartGateUnclosed, true)
		r = newHRig(t)
		r.gateShutErr = errors.New("sample")
		r.afterFrame = func(g *halfConn) { g.CloseWrite() }
		_, err = r.run()
		r.refusedWith(err, wire.StartGateUnclosed, true)
	})
	t.Run("GateEndBeforeReleaseZeroReleases", func(t *testing.T) {
		// The judged answer is held; the inside probe shuts its sending side
		// after the report line and keeps reading.
		r := newHRig(t)
		r.status.hold()
		r.afterReport = func(g *halfConn) { g.CloseWrite() }
		_, err := r.run()
		r.refusedWith(err, wire.StartGateNoise, false)
		r.notReleased()
	})
	t.Run("GateEndBeforeTheWriteIsNoise", func(t *testing.T) {
		// The inside probe shuts its sending side (and keeps reading) after
		// the holder's last checks and before its release write: the read
		// completed before the mark, so its end is not the gate's end after
		// the release, however the wait after the write finds it.
		r := newHRig(t)
		r.hcfg.seams.afterChecks = func(gateDone <-chan struct{}) {
			r.gatePeer.CloseWrite()
			if !within(gateDone) {
				t.Error("the gate reader did not end")
			}
		}
		_, err := r.run()
		r.refusedWith(err, wire.StartGateNoise, true)
		if r.rel.asks != 1 || len(r.frame) == 0 {
			t.Errorf("%d asks, frame %q", r.rel.asks, r.frame)
		}
		if slices.Contains(r.phases(), wire.StartReleased) {
			t.Errorf("released was set: %v", r.phases())
		}
		if !strings.Contains(err.Error(), "before the release") {
			t.Errorf("the refusal's words: %s", err)
		}
	})
	t.Run("GateReadErrorBeforeReleaseZeroReleases", func(t *testing.T) {
		r := newHRig(t)
		r.status.hold()
		r.gateEOFAs = errors.New("sample read error")
		r.afterReport = func(g *halfConn) { g.CloseWrite() }
		_, err := r.run()
		r.refusedWith(err, wire.StartGateNoise, false)
		r.notReleased()
	})
	t.Run("GateReadErrorAfterReleaseIsNotTheEnd", func(t *testing.T) {
		// After the frame the probe shuts its sending side, and the holder's
		// read gives an error, not end of file.
		r := newHRig(t)
		r.gateEOFAs = errors.New("sample read error")
		_, err := r.run()
		r.refusedWith(err, wire.StartGateUnclosed, true)
		if r.rel.asks != 1 || len(r.frame) == 0 || slices.Contains(r.phases(), wire.StartReleased) {
			t.Errorf("%d asks, frame %q, phases %v", r.rel.asks, r.frame, r.phases())
		}
	})
	t.Run("ByteWhileReleaseDecisionPendingZeroReleases", func(t *testing.T) {
		// The seam is held; once it was asked, the inside probe writes a byte.
		r := newHRig(t)
		r.rel.hold()
		r.afterReport = func(g *halfConn) {
			go func() {
				if within(r.rel.asked) {
					g.Write([]byte("x"))
				}
			}()
		}
		_, err := r.run()
		r.refusedWith(err, wire.StartGateNoise, true)
		if r.rel.asks != 1 || !r.rel.ctxEnded.Load() || len(r.frame) != 0 {
			t.Errorf("%d asks, the seam's context ended %v, frame %q", r.rel.asks, r.rel.ctxEnded.Load(), r.frame)
		}
		r.notReleased()
	})
	t.Run("StarterGoneBeforeTheGateRefuses", func(t *testing.T) {
		r := newHRig(t)
		r.goneAfterLaunch = true
		_, err := r.run()
		r.refusedWith(err, wire.StartWorkloadSilent, false)
		if want := []wire.StartPhase{wire.StartPreparing, wire.StartLaunched, wire.StartRefused}; !slices.Equal(r.phases(), want) {
			t.Errorf("phases %v", r.phases())
		}
	})
	t.Run("StarterGoneWhileJudgedPendingRefuses", func(t *testing.T) {
		r := newHRig(t)
		r.status.hold()
		r.afterReport = func(*halfConn) {
			if within(r.status.entered) {
				r.starter.Close()
			}
		}
		_, err := r.run()
		r.refusedWith(err, wire.StartWorkloadSilent, false)
		r.notReleased()
	})
	t.Run("StarterGoneWhileReleaseDecisionPendingRefuses", func(t *testing.T) {
		r := newHRig(t)
		r.rel.hold()
		r.afterReport = func(*halfConn) {
			if within(r.rel.asked) {
				r.starter.Close()
			}
		}
		_, err := r.run()
		r.refusedWith(err, wire.StartWorkloadSilent, true)
		if r.rel.asks != 1 || !r.rel.ctxEnded.Load() || len(r.frame) != 0 {
			t.Errorf("%d asks, the seam's context ended %v, frame %q", r.rel.asks, r.rel.ctxEnded.Load(), r.frame)
		}
		r.notReleased()
	})
	t.Run("StarterEndBeforeReleaseRefuses", func(t *testing.T) {
		const mark = "zqmark"
		r := newHRig(t)
		r.status.hold()
		r.afterReport = func(*halfConn) {
			if within(r.status.entered) {
				end := startwire.End{V: startwire.Version, Code: startwire.CodeLaunchFailed, Step: "launch", Detail: "sample " + mark}
				go startwire.Write(r.starter, end)
			}
		}
		_, err := r.run()
		r.starter.Close() // a write no holder read ends
		r.refusedWith(err, wire.StartStarterRefused, false)
		r.notReleased()
		text := err.Error()
		for _, s := range r.status.set {
			text += string(s.Phase) + string(s.Reason)
		}
		var me *ManagedError
		if errors.As(err, &me) {
			text += me.Err.Error()
		}
		if strings.Contains(text, mark) {
			t.Errorf("the refusal carries the peer's text: %s", text)
		}
	})
	t.Run("StarterGoneDuringOutsideNeverJudged", func(t *testing.T) {
		// The starter goes away after the report line, while the outside step
		// runs, and only after its reader saw it: the guard before judged
		// refuses; the later checks are never reached, so this guard is the
		// only one that can.
		r := newHRig(t)
		var watched <-chan struct{}
		r.hcfg.seams.starterWatched = func(done <-chan struct{}) { watched = done }
		r.hcfg.Host = &nowHook{HolderHost: r.hh, f: func() {
			r.starter.Close()
			if watched == nil || !within(watched) {
				t.Error("the starter's reader did not end")
			}
		}}
		_, err := r.run()
		r.refusedWith(err, wire.StartWorkloadSilent, false)
		if slices.Contains(r.phases(), wire.StartJudged) {
			t.Errorf("judged was set: %v", r.phases())
		}
		r.notReleased()
		// The words are the holder's own: the starter sent nothing to quote.
		if !strings.Contains(err.Error(), "the starter is gone before the release") {
			t.Errorf("the refusal's words: %s", err)
		}
	})
	t.Run("WaitEndGivesTheSavedEnd", func(t *testing.T) {
		r := newHRig(t)
		st, err := r.run()
		r.released(st, err)
		defer r.starter.Close()
		want := startwire.End{V: startwire.Version, Code: startwire.CodeExited, Step: "wait", Detail: "", Exit: &startwire.Exit{How: startwire.HowExited, Code: 3}}
		go startwire.Write(r.starter, want)
		type result struct {
			end startwire.End
			err error
		}
		got := make(chan [2]result, 1)
		go func() {
			var two [2]result
			for i := range two {
				two[i].end, two[i].err = st.Starter.WaitEnd()
			}
			got <- two
		}()
		select {
		case two := <-got:
			for i, g := range two {
				if g.err != nil || !reflect.DeepEqual(g.end, want) {
					t.Errorf("call %d: %+v, %v", i+1, g.end, g.err)
				}
			}
		case <-time.After(refuseBound):
			t.Fatal("WaitEnd did not return")
		}
	})
	t.Run("ReportBeforeOutsideBeforeRelease", func(t *testing.T) {
		r := newHRig(t)
		r.released(r.run())
		var got []string
		for _, e := range r.log.list() {
			if e != "link closed" && (len(got) == 0 || got[len(got)-1] != e) {
				got = append(got, e)
			}
		}
		if want := []string{"report read", "delivery", "outside", "judged", "judged-served", "release asked", "release written"}; !slices.Equal(got, want) {
			t.Errorf("events %v, want %v", got, want)
		}
	})
	t.Run("StartsNoProcess", func(t *testing.T) {
		r := newHRig(t)
		r.released(r.run())
		ty := reflect.TypeFor[HolderConfig]()
		for i := 0; i < ty.NumField(); i++ {
			if strings.Contains(ty.Field(i).Type.String(), "Launcher") {
				t.Errorf("HolderConfig has a launcher: %s", ty.Field(i).Name)
			}
		}
		if _, ok := HolderHost(r.hh).(interface {
			ToolVersions(context.Context, ToolPaths) ToolVersions
		}); ok {
			t.Error("the holder's host can ask a version")
		}
	})
	t.Run("PhasesInOrder", func(t *testing.T) {
		r := newHRig(t)
		r.released(r.run())
		want := []wire.StartPhase{wire.StartPreparing, wire.StartLaunched, wire.StartReported, wire.StartJudged, wire.StartReleased}
		got := r.phases()
		if !slices.Equal(got, want) {
			t.Fatalf("phases %v", got)
		}
		for i, from := range append([]wire.StartPhase{wire.StartWaiting}, got[:len(got)-1]...) {
			if !wire.StartStepAllowed(from, got[i]) {
				t.Errorf("%s to %s is not allowed", from, got[i])
			}
		}
	})
	t.Run("RefusalCarriesNoPeerText", func(t *testing.T) {
		const mark = "zqmark"
		for _, setup := range []func(r *hRig){
			func(r *hRig) {
				r.endInstead = &startwire.End{V: startwire.Version, Code: startwire.CodeCheckFailed, Step: "check", Detail: mark}
			},
			func(r *hRig) {
				r.editReady = func(rdy *startwire.Ready) {
					rdy.Notes, rdy.Versions.Pasta, rdy.LockHeld = []string{mark}, "pasta "+mark, false
				}
			},
		} {
			r := newHRig(t)
			setup(r)
			_, err := r.run()
			r.refusedWith(err, wire.StartStarterRefused, false)
			text := err.Error()
			for _, s := range r.status.set {
				text += string(s.Phase) + string(s.Reason)
			}
			var me *ManagedError
			errors.As(err, &me)
			if strings.Contains(text, mark) || strings.Contains(me.Err.Error(), mark) {
				t.Errorf("the refusal carries the peer's text: %s", text)
			}
		}
	})
}
