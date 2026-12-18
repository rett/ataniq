package sandboxstart

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/hostlayout"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/deliverywire"
	"ataniq/internal/leadsandbox/evidencelink"
	"ataniq/internal/leadsandbox/startwire"
)

type fakeDelivery struct {
	binding                   wire.LaunchBinding
	approval, inputs, profile string
	want                      wire.LaunchRequirements
	matches                   int
	log                       *eventLog
	reply                     func(context.Context) error
	line                      []byte
	calls, closes             int
}

func (f *fakeDelivery) Close() { f.closes++ }

func (f *fakeDelivery) Matches(b wire.LaunchBinding, approval string, projection []byte, profile string, want wire.LaunchRequirements) bool {
	f.matches++
	return f.binding == b && f.approval == approval && f.inputs == string(projection) &&
		f.profile == profile && f.want == want
}

func (f *fakeDelivery) Exchange(ctx context.Context, line []byte) error {
	f.calls++
	f.log.add("delivery")
	f.line = bytes.Clone(line)
	if f.reply != nil {
		return f.reply(ctx)
	}
	return nil
}

// The command cannot link either package. Compare both sides here so a
// protocol change can't silently leave the holder accepting a different line.
func TestDeliveryProtocol(t *testing.T) {
	if deliveryLimit != evidencelink.MaxDuration {
		t.Fatal("holder and evidence link deadlines differ")
	}
	r := newHRig(t)
	profile := r.m.ProfileDigest
	line := r.honestLine(profile)
	for name, raw := range map[string][]byte{
		"canonical":  line,
		"profile":    r.honestLine(launchSum(nil)),
		"missing LF": bytes.TrimSuffix(line, []byte("\n")),
		"CRLF":       bytes.Replace(line, []byte("\n"), []byte("\r\n"), 1),
		"space":      bytes.Replace(line, []byte("{"), []byte("{ "), 1),
		"failed":     bytes.Replace(line, []byte(`"ok"`), []byte(`"failed"`), 1),
		"unchecked":  bytes.Replace(line, []byte(`"ok"`), []byte(`"not-checked"`), 1),
	} {
		rep, err := assert.ParseProbeLine(raw)
		got := err == nil && checkDeliveryReport(profile, raw, rep) == nil
		if got != (name == "canonical") || got != deliverywire.ValidLine(profile, raw) {
			t.Errorf("%s: holder accepted = %t, check delivery protocol", name, got)
		}
	}
}

// These cases use the complete starter protocol over pipes. No listeners
// are needed. An empty canary must fail outside even after good delivery.
type inertCanaryHost struct{ HolderHost }

func (inertCanaryHost) NewCanary() (*assert.Canary, error) {
	return &assert.Canary{TCP: "127.0.0.1:40123", Abstract: "example-canary"}, nil
}

func TestHolderDelivery(t *testing.T) {
	for _, name := range []string{
		"missing", "empty", "binding", "approval", "projection", "profile", "spec",
		"build", "hook", "session", "pack", "inside failed", "unchecked", "CRLF", "space",
		"failed", "late", "cancelled", "gate byte", "gate EOF", "starter end", "starter EOF", "outside",
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newHRig(t)
				r.hcfg.Host = inertCanaryHost{r.hh}
				x := r.hcfg.seams.delivery.(*fakeDelivery)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				want, calls := wire.StartNoRelease, 0
				invalidLine := false
				switch name {
				case "missing":
					r.hcfg.seams.delivery = nil
					// Even a dev waiver cannot excuse delivery for a spec.
					r.hcfg.Release = waivedRelease{r.rel, r.hcfg.Binding}
				case "empty":
					x = &fakeDelivery{log: r.log}
					r.hcfg.seams.delivery = x
				case "binding":
					x.binding.Holder.Store = "another-store"
				case "approval":
					x.approval = r.hcfg.InputsSHA256
				case "projection":
					x.inputs += " "
				case "profile":
					x.profile = r.hcfg.Intent.RequestedDigest
				case "spec":
					x.want.SpecDigest = r.m.ProfileDigest
				case "build":
					x.want.Build.Modified = !x.want.Build.Modified
				case "hook":
					x.want.HookFrame++
				case "session":
					x.want.Session = !x.want.Session
				case "pack":
					x.want.Pack.DeclarationDigest = r.m.ProfileDigest
				case "inside failed", "unchecked", "CRLF", "space":
					invalidLine = true
					if name == "inside failed" {
						want = wire.StartInsideFailed
					}
					r.report = func(d string) []byte {
						line := r.honestLine(d)
						switch name {
						case "CRLF":
							return bytes.Replace(line, []byte("\n"), []byte("\r\n"), 1)
						case "space":
							return bytes.Replace(line, []byte("{"), []byte("{ "), 1)
						case "unchecked":
							return bytes.Replace(line, []byte(`"ok"`), []byte(`"not-checked"`), 1)
						default:
							return bytes.Replace(line, []byte(`"ok"`), []byte(`"failed"`), 1)
						}
					}
				case "failed":
					calls = 1
					x.reply = func(context.Context) error { return errors.New("private measurement") }
				case "outside":
					calls, want = 1, wire.StartOutsideFailed
				default:
					calls, want = 1, r.interruptDelivery(name, x, cancel)
				}
				_, err := r.runContext(ctx)
				r.refusedWith(err, want, false)
				r.notReleased()
				if name != "missing" && x.closes != 1 {
					t.Fatalf("exchange closed %d times", x.closes)
				}
				if invalidLine && x.matches != 0 {
					t.Error("invalid report reached the delivery verifier")
				}
				if !slices.Contains(r.phases(), wire.StartReported) || slices.Contains(r.phases(), wire.StartJudged) ||
					strings.Contains(err.Error(), "private measurement") || x.calls != calls {
					t.Fatalf("phases %v, calls %d, err %v", r.phases(), x.calls, err)
				}
				if calls == 1 && !bytes.Equal(x.line, r.report(r.m.ProfileDigest)) {
					t.Error("exchange did not get the original LF-terminated report")
				}
				if slices.Contains(r.log.list(), "outside") != (name == "outside") {
					t.Fatalf("unexpected outside checks: %v", r.log.list())
				}
			})
		})
	}
}

func (r *hRig) interruptDelivery(name string, x *fakeDelivery, cancel context.CancelFunc) wire.StartReason {
	entered := make(chan struct{})
	x.reply = func(ctx context.Context) error {
		close(entered)
		select {
		case <-ctx.Done():
			if (ctx.Err() == context.DeadlineExceeded) != (name == "late") {
				r.t.Errorf("unexpected delivery cancellation: %v", ctx.Err())
			}
		case <-time.After(evidencelink.MaxDuration + time.Second):
			r.t.Error("delivery was not cancelled")
		}
		return nil // even a late success must be refused
	}
	r.afterReport = func(g *halfConn) {
		if !within(entered) {
			r.t.Error("delivery never started")
			return
		}
		switch name {
		case "cancelled":
			cancel()
		case "gate byte":
			g.Write([]byte("x"))
		case "gate EOF":
			g.CloseWrite()
		case "starter end":
			end := startwire.End{V: startwire.Version, Code: startwire.CodeLaunchFailed, Step: "launch", Detail: "private measurement"}
			if err := startwire.Write(r.starter, end); err != nil {
				r.t.Error(err)
			}
		case "starter EOF":
			r.starter.Close()
		}
	}
	switch name {
	case "gate byte", "gate EOF":
		return wire.StartGateNoise
	case "starter EOF":
		return wire.StartWorkloadSilent
	case "starter end":
		return wire.StartStarterRefused
	default:
		return wire.StartNoRelease
	}
}

func TestDeliveryRequiresSpecPolicy(t *testing.T) {
	// The command cannot supply either check. Even a valid agreement and
	// an explicit dev waiver must stop before the first host call.
	r := newHRig(t)
	r.hcfg.Host = nil
	r.hcfg.seams = holderSeams{}
	r.hcfg.Release = waivedRelease{r.rel, r.hcfg.Binding}
	_, err := RunHolder(t.Context(), r.hcfg)
	r.refusedWith(err, wire.StartNoRelease, false)

	// A verifier alone must not substitute for pre-host policy.
	r = newHRig(t)
	x := r.hcfg.seams.delivery.(*fakeDelivery)
	r.hcfg.Host = nil
	r.hcfg.seams.policyAndDelivery = nil
	_, err = RunHolder(t.Context(), r.hcfg)
	r.refusedWith(err, wire.StartNoRelease, false)
	if x.matches != 0 || x.closes != 1 || slices.Contains(r.log.list(), "delivery") {
		t.Fatal("delivery substituted for pre-host policy")
	}
}

func TestDeliveryDevProof(t *testing.T) {
	r := newHRig(t)
	r.hcfg.Host = inertCanaryHost{r.hh}
	r.hcfg.Intent = LaunchIntent{}
	g := NewLaunchGate(r.hcfg.Binding, r.hcfg.Intent)
	g.WaivedProof()
	r.hcfg.Evidence = g.Evidence()
	r.hcfg.Release = waivedRelease{r.rel, r.hcfg.Binding}
	r.hcfg.seams = holderSeams{}
	if hostlayout.Mode != "devlaunch" {
		r.hcfg.Host = nil
		_, err := RunHolder(t.Context(), r.hcfg)
		r.refusedWith(err, wire.StartSpecRefused, false)
		return
	}
	_, err := r.run()
	r.refusedWith(err, wire.StartOutsideFailed, false)
}
