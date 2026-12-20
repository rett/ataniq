package sandboxstart

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"syscall"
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

// Only the pipe playing the gate advertises the raw capability. The fake
// binder checks its identity without performing any descriptor operations.
type admittedPipe struct {
	*halfConn
	syscall.Conn
}

type strictLink struct{ StartLink }

func (l strictLink) Accept(ctx context.Context) (LinkConn, error) {
	c, err := l.StartLink.Accept(ctx)
	if p, ok := c.(*halfConn); ok {
		return admittedPipe{halfConn: p}, err
	}
	return c, err
}

type fakeBinder struct {
	bind          func(context.Context, LaunchEvidence, syscall.Conn) (DeliveryVerifier, error)
	calls, closes int
}

func (b *fakeBinder) Close() { b.closes++ }

func (b *fakeBinder) BindDelivery(ctx context.Context, ack LaunchEvidence, gate syscall.Conn) (DeliveryVerifier, error) {
	b.calls++
	return b.bind(ctx, ack, gate)
}

func TestStrictAdmittedDelivery(t *testing.T) {
	for _, name := range []string{
		"policy", "proof", "no raw gate", "both", "noncanonical", "unchecked", "failed report",
		"bind error", "missing verifier", "projection", "exchange error", "outside",
		"cancelled", "late", "gate byte", "gate EOF", "starter EOF", "exchange deadline",
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newHRig(t)
				r.hcfg.Host = inertCanaryHost{r.hh}
				r.hcfg.Link = strictLink{r.link}
				x := r.hcfg.seams.delivery.(*fakeDelivery)
				b := new(fakeBinder)
				r.hcfg.seams.delivery, r.hcfg.seams.strictDelivery = nil, b
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				want := wire.StartNoRelease
				binds, exchanges, closes := 1, 0, 1
				var duringBind func(context.Context) error
				switch name {
				case "policy", "proof":
					if name == "proof" {
						r.hcfg.Intent = LaunchIntent{}
						g := NewLaunchGate(r.hcfg.Binding, r.hcfg.Intent)
						g.WaivedProof()
						r.hcfg.Evidence = g.Evidence()
						r.hcfg.Release = waivedRelease{r.rel, r.hcfg.Binding}
						want = wire.StartSpecRefused
					}
					r.hcfg.seams.policyAndDelivery = nil
					r.hcfg.Host = nil
					_, err := RunHolder(ctx, r.hcfg)
					r.refusedWith(err, want, false)
					if b.calls != 0 || b.closes != 1 {
						t.Fatal("reservation bypassed policy or leaked")
					}
					return
				case "no raw gate":
					r.hcfg.Link = r.link
					binds, closes = 0, 0
				case "both":
					r.hcfg.seams.delivery = x
					binds = 0
				case "noncanonical", "unchecked", "failed report":
					binds, closes = 0, 0
					if name == "failed report" {
						want = wire.StartInsideFailed
					}
					r.report = func(d string) []byte {
						line := r.honestLine(d)
						if name == "noncanonical" {
							return bytes.Replace(line, []byte("{"), []byte("{ "), 1)
						}
						status := "not-checked"
						if name == "failed report" {
							status = "failed"
						}
						return bytes.Replace(line, []byte(`"ok"`), []byte(`"`+status+`"`), 1)
					}
				case "bind error":
					duringBind = func(context.Context) error { return errors.New("private bind") }
				case "missing verifier":
					closes = 0
				case "projection":
					x.inputs += " "
				case "outside":
					exchanges, want = 1, wire.StartOutsideFailed
				case "exchange error", "exchange deadline":
					exchanges = 1
				default:
					want = r.interruptDelivery(name, x, cancel)
					duringBind, x.reply = x.reply, nil
				}
				b.bind = func(bound context.Context, ack LaunchEvidence, gate syscall.Conn) (DeliveryVerifier, error) {
					if gate != (admittedPipe{halfConn: r.gate}) || !r.gate.admitted || ack != r.hcfg.Evidence ||
						r.status.last().Phase != wire.StartReported {
						t.Fatal("bind did not receive the admitted report gate and ACK")
					}
					end, ok := bound.Deadline()
					if !ok || time.Until(end) != deliveryLimit {
						t.Fatal("missing bind deadline")
					}
					if name == "missing verifier" {
						return nil, nil
					}
					if duringBind != nil {
						return x, duringBind(bound)
					}
					if name == "exchange deadline" {
						time.Sleep(deliveryLimit - time.Second)
					}
					x.reply = func(exchange context.Context) error {
						if exchange != bound || expired(exchange) {
							t.Fatal("exchange lost the live bind context")
						}
						if name == "exchange error" {
							return errors.New("private exchange")
						}
						if name == "exchange deadline" {
							<-exchange.Done()
							if !time.Now().Equal(end) {
								t.Fatal("exchange restarted the deadline")
							}
						}
						return nil
					}
					return x, nil
				}
				_, err := r.runContext(ctx)
				r.refusedWith(err, want, false)
				r.notReleased()
				if b.calls != binds || b.closes != 1 || x.calls != exchanges || x.closes != closes {
					t.Fatalf("bind %d/%d, exchange %d/%d (calls/closes)", b.calls, b.closes, x.calls, x.closes)
				}
				if exchanges != 0 && !bytes.Equal(x.line, r.honestLine(r.m.ProfileDigest)) {
					t.Fatal("lost original gate report")
				}
				if strings.Contains(err.Error(), "private") || slices.Contains(r.phases(), wire.StartJudged) ||
					slices.Contains(r.log.list(), "outside") != (name == "outside") {
					t.Fatal("unexpected judgement or diagnostic", r.phases(), err)
				}
			})
		})
	}
}
