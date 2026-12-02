//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"bytes"
	"context"
	"errors"
	mrand "math/rand/v2"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"

	"ataniq/internal/activation"
	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homegate/frame"
)

// The tests of the dev launch build's one request on the admin socket
// (devlaunch_request_linux.go), over the control-card rig of
// controlgate_linux_test.go and the admin helpers of admin_linux_test.go: the
// real Admin on net.Pipe, the real ControlCards and the real desk, and
// counting fakes for the three ports of the service (the planner, the starter
// and the waiver's reader). They open no socket, reach no network and run no
// binary. Every top-level name here starts with dr.

// drCases are the subtests of TestDevRequestStart, in the order they run; each
// part of this file adds its own in init.
var drCases []struct {
	name string
	fn   func(*testing.T)
}

func drCase(name string, fn func(*testing.T)) {
	drCases = append(drCases, struct {
		name string
		fn   func(*testing.T)
	}{name, fn})
}

func TestDevRequestStart(t *testing.T) {
	for _, c := range drCases {
		t.Run(c.name, c.fn)
	}
}

const (
	drHome       = "0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f"
	drDigest     = "ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12"
	drNotAfter   = "2026-11-29T10:40:00Z"
	drIssuer     = "desk"
	drRootClient = "devlaunch-root"
)

// drPlanFor is the plan the fake planner gives for a project and role: the
// card tests' start block, the target named after the project, at the launch
// L1.
func drPlanFor(project, role string) DevStartPlan {
	start := cgStartBlock()
	start.Key.Home = drHome[:64]
	start.Key.Project, start.Key.Role, start.Role = project, role, role
	return DevStartPlan{Project: project, Role: role, Target: deskcontrol.Target(project), Launch: "L1", Start: start}
}

// drPlanner counts its calls and answers what fn says, or the plan for the
// project and role.
type drPlanner struct {
	mu    sync.Mutex
	n     int
	asked [][2]string
	fn    func(project, role string) (DevStartPlan, error)
}

func (p *drPlanner) PlanStart(project, role string) (DevStartPlan, error) {
	p.mu.Lock()
	p.n++
	p.asked = append(p.asked, [2]string{project, role})
	fn := p.fn
	p.mu.Unlock()
	if fn != nil {
		return fn(project, role)
	}
	return drPlanFor(project, role), nil
}

func (p *drPlanner) calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.n
}

// drStarter counts its calls and keeps what it was handed.
type drStarter struct {
	mu    sync.Mutex
	plans []DevStartPlan
	decs  []controlcard.Decision
	err   error
}

func (s *drStarter) BeginStart(plan DevStartPlan, d controlcard.Decision) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.plans = append(s.plans, plan)
	s.decs = append(s.decs, d)
	return s.err
}

func (s *drStarter) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.plans)
}

// drWaiver is a valid dev waiver of the tests, in scope for the project tools
// at the home of the plans.
func drWaiver() activation.State {
	return activation.State{Status: activation.Valid, Verified: &activation.Verified{
		Digest: drDigest,
		Record: activation.Record{
			ActivationEpoch: 3, Phase: 1,
			Scope:  []activation.Scope{{Home: drHome[:64], Project: "tools"}},
			Waiver: activation.Waiver{NotAfter: drNotAfter, Reason: "scratch"},
		},
	}}
}

// drSource is the waiver's reader, the host check and what they were asked.
type drSource struct {
	mu       sync.Mutex
	state    activation.State
	reads    int
	hostErr  error
	hostSeen int
}

func (s *drSource) activation() activation.State {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	return s.state
}

func (s *drSource) host() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hostSeen++
	return s.hostErr
}

func (s *drSource) set(st activation.State) {
	s.mu.Lock()
	s.state = st
	s.mu.Unlock()
}

func (s *drSource) read() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

// drWorld is the rig with the dev request composed in: the service, the
// control cards that list its desk, the admin service with it attached, and the
// fakes of its ports.
type drWorld struct {
	t       *testing.T
	r       *cgRig
	dev     *DevRequests
	admin   *Admin
	rec     *adRec
	planner *drPlanner
	starter *drStarter
	src     *drSource
}

// drConfig is the service's configuration over the rig and the fakes.
func drConfig(r *cgRig, planner *drPlanner, starter *drStarter, src *drSource) DevRequestsConfig {
	return DevRequestsConfig{
		Issuer: drIssuer, Activation: src.activation, Host: src.host, Planner: planner, Starter: starter,
		Now: r.clk.now, Rand: mrand.NewChaCha8([32]byte{11}),
		Log: func(format string, a ...any) {
			r.mu.Lock()
			r.logs = append(r.logs, fmtLine(format, a...))
			r.mu.Unlock()
		},
	}
}

// drRemake replaces the rig's control cards (and the handler over them) by
// ones that list desks and read desk, over the same authentication, keys and
// clock. The desk's sink reads r.svc through the rig, so it follows.
func drRemake(t *testing.T, r *cgRig, desk ControlDesk, desks []ControlDeskName) {
	t.Helper()
	svc, err := NewControlCards(ControlCardsConfig{
		Desk: desk, Auth: r.auth, Keys: r.keys, Gate: r.gate, HomeName: cgHome,
		Pinned: func(fp string) bool { return fp == r.seatID.Fingerprint() },
		Desks:  desks, Leads: cgNames{}, Counts: r.counts, Now: r.clk.now, Rand: mrand.NewChaCha8([32]byte{9}),
		Log: func(format string, a ...any) {
			r.mu.Lock()
			r.logs = append(r.logs, fmtLine(format, a...))
			r.mu.Unlock()
		},
		Sink: func(e CardEvent) {
			r.mu.Lock()
			r.cardEvs = append(r.cardEvs, e)
			r.mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h, err := svc.Handler()
	if err != nil {
		t.Fatal(err)
	}
	r.svc, r.h = svc, h
}

// newDRWorld composes the service as its doc comment says, over a new rig, with
// the seat connected.
func newDRWorld(t *testing.T) *drWorld {
	t.Helper()
	r := newCGRig(t)
	w := &drWorld{t: t, r: r, planner: &drPlanner{}, starter: &drStarter{}, src: &drSource{state: drWaiver()}}
	dev, err := NewDevRequests(drConfig(r, w.planner, w.starter, w.src))
	if err != nil {
		t.Fatal(err)
	}
	w.dev = dev
	drRemake(t, r, r.desk, append(slices.Clone(adDesks), dev.DeskName()))
	if err := dev.AttachCards(r.svc); err != nil {
		t.Fatal(err)
	}
	w.rec = &adRec{}
	w.admin = adNew(t, adConfig(r, w.rec))
	if err := w.admin.AttachDevRequests(dev); err != nil {
		t.Fatal(err)
	}
	r.seatUp()
	return w
}

// request makes one call of the dev request over the real Admin and returns
// the reply or the refusal's word.
func (w *drWorld) request(project, role string) (AdminDevRequested, string) {
	w.t.Helper()
	var out AdminDevRequested
	err := adCall(w.t, w.admin, AdminDevRequestStart, AdminDevRequestParams{Project: project, Role: role}, &out)
	return out, adWord(err)
}

// drDevFrame is a frame of the dev request's kind with the body.
func drDevFrame(body string) []byte { return adFrame(0x40, body) }

// drFakeDaemon serves one call of a fake daemon on a pipe: the hello, then one
// request that it hands to got, then a refusal with the word.
func drFakeDaemon(word string) (net.Conn, <-chan []byte) {
	srv, cli := net.Pipe()
	got := make(chan []byte, 1)
	go func() {
		srv.Write(AdminHello())
		f, err := frame.Read(srv, frame.MaxFrame)
		if err != nil {
			got <- nil
			return
		}
		var b bytes.Buffer
		frame.Write(&b, f.Kind, f.Body, frame.MaxFrame)
		got <- b.Bytes()
		frame.WriteValue(srv, AdminKindRefused, adminRefusal{Code: word}, frame.MaxFrame)
		srv.Close()
	}()
	return cli, got
}

func init() {
	// The request's body is read as strictly as the eight operations' are:
	// canonical, no other member, none missing, and each name of the project
	// grammar. Nothing is called for a body that does not decode.
	drCase("StrictParams", func(t *testing.T) {
		w := newDRWorld(t)
		good := `{"project":"tools","role":"lead"}`
		bad := map[string]string{
			"unknown member":      `{"project":"tools","role":"lead","x":1}`,
			"missing role":        `{"project":"tools"}`,
			"missing project":     `{"role":"lead"}`,
			"non-canonical":       `{ "project":"tools","role":"lead"}`,
			"another order":       `{"role":"lead","project":"tools"}`,
			"duplicate member":    `{"project":"tools","project":"tools","role":"lead"}`,
			"not an object":       `[]`,
			"empty":               ``,
			"upper case project":  `{"project":"Tools","role":"lead"}`,
			"upper case role":     `{"project":"tools","role":"Lead"}`,
			"hyphen first":        `{"project":"-tools","role":"lead"}`,
			"hyphen last":         `{"project":"tools-","role":"lead"}`,
			"role hyphen first":   `{"project":"tools","role":"-lead"}`,
			"role hyphen last":    `{"project":"tools","role":"lead-"}`,
			"empty project":       `{"project":"","role":"lead"}`,
			"empty role":          `{"project":"tools","role":""}`,
			"underscore":          `{"project":"to_ols","role":"lead"}`,
			"a space":             `{"project":"to ols","role":"lead"}`,
			"a slash":             `{"project":"tools","role":"le/ad"}`,
			"64 characters":       `{"project":"` + strings.Repeat("a", 64) + `","role":"lead"}`,
			"a number, not text":  `{"project":1,"role":"lead"}`,
			"a member in case":    `{"Project":"tools","role":"lead"}`,
			"trailing bytes":      good + `{}`,
			"a text of a null":    `{"project":null,"role":null}`,
			"the other kind body": `{}`,
		}
		for name, body := range bad {
			if word := adRefusedWord(t)(adRaw(t, w.admin, drDevFrame(body))); word != AdminMalformed {
				t.Errorf("%s: %s", name, word)
			}
		}
		// An oversized body.
		long := `{"project":"tools","role":"lead","x":"` + strings.Repeat("a", frame.MaxFrame) + `"}`
		if word := adRefusedWord(t)(adRaw(t, w.admin, drDevFrame(long))); word != AdminMalformed {
			t.Errorf("oversized body: %s", word)
		}
		if word := adRefusedWord(t)(adRaw(t, w.admin, []byte{0, 1, 0, 1, 1, 0x40})); word != AdminMalformed {
			t.Errorf("oversized frame: %s", word)
		}
		if w.planner.calls() != 0 || w.starter.calls() != 0 || w.src.read() != 0 || w.src.hostSeen != 0 || len(w.r.pendingIDs()) != 0 {
			t.Fatalf("a body that does not decode called a port: planner %d, starter %d, waiver %d, host %d, cards %v",
				w.planner.calls(), w.starter.calls(), w.src.read(), w.src.hostSeen, w.r.pendingIDs())
		}
	})

	// The service and the admin service are attached once, before serving, and
	// a request of the dev kind is unknown until they are.
	drCase("Attach", func(t *testing.T) {
		r := newCGRig(t)
		bare := adNew(t, adConfig(r, &adRec{}))
		if word := adRefusedWord(t)(adRaw(t, bare, drDevFrame(`{"project":"tools","role":"lead"}`))); word != AdminUnknownOp {
			t.Fatalf("a request with nothing attached: %s", word)
		}
		if err := adCall(t, bare, AdminDevRequestStart, AdminDevRequestParams{Project: "tools", Role: "lead"}, &AdminDevRequested{}); adWord(err) != AdminUnknownOp {
			t.Fatalf("a call with nothing attached: %v", err)
		}
		planner, starter, src := &drPlanner{}, &drStarter{}, &drSource{state: drWaiver()}
		dev, err := NewDevRequests(drConfig(r, planner, starter, src))
		if err != nil {
			t.Fatal(err)
		}
		if err := bare.AttachDevRequests(nil); err == nil {
			t.Error("a nil service was attached")
		}
		if err := bare.AttachDevRequests(dev); err == nil {
			t.Error("a service with no cards was attached")
		}
		// Cards that do not list the dev request's desk.
		if err := dev.AttachCards(nil); err == nil {
			t.Error("nil cards were attached")
		}
		if err := dev.AttachCards(r.svc); err == nil {
			t.Error("cards without the dev request's desk were attached")
		}
		drRemake(t, r, r.desk, append(slices.Clone(adDesks), dev.DeskName()))
		if err := dev.AttachCards(r.svc); err != nil {
			t.Fatal(err)
		}
		if err := dev.AttachCards(r.svc); err == nil {
			t.Error("a second AttachCards was accepted")
		}
		if err := bare.AttachDevRequests(dev); err != nil {
			t.Fatal(err)
		}
		if err := bare.AttachDevRequests(dev); err == nil {
			t.Error("a second AttachDevRequests was accepted")
		}
		other, err := NewDevRequests(drConfig(r, planner, starter, src))
		if err != nil {
			t.Fatal(err)
		}
		if err := other.AttachCards(r.svc); err != nil {
			t.Fatal(err)
		}
		if err := bare.AttachDevRequests(other); err == nil {
			t.Error("another service was attached over the first")
		}
		// The reserved desk is the account root and the principal
		// devlaunch-root.
		if n := dev.DeskName(); n.Account != "root" || n.Principal.ClientID != drRootClient || n.Principal.Issuer != drIssuer {
			t.Errorf("the dev request's desk is %+v", n)
		}
		// Each required field.
		good := drConfig(r, planner, starter, src)
		for name, mut := range map[string]func(*DevRequestsConfig){
			"issuer":     func(c *DevRequestsConfig) { c.Issuer = "" },
			"activation": func(c *DevRequestsConfig) { c.Activation = nil },
			"host":       func(c *DevRequestsConfig) { c.Host = nil },
			"planner":    func(c *DevRequestsConfig) { c.Planner = nil },
			"starter":    func(c *DevRequestsConfig) { c.Starter = nil },
			"now":        func(c *DevRequestsConfig) { c.Now = nil },
			"rand":       func(c *DevRequestsConfig) { c.Rand = nil },
		} {
			c := good
			mut(&c)
			if _, err := NewDevRequests(c); err == nil {
				t.Errorf("a configuration without the %s was accepted", name)
			}
		}
		c := good
		c.Log = nil
		if _, err := NewDevRequests(c); err != nil {
			t.Errorf("a configuration without a log: %v", err)
		}
	})

	// The kind, the words and the bytes of the request; a dev word is a
	// refusal of the dev request and a protocol error anywhere else.
	drCase("WordsAndKind", func(t *testing.T) {
		words := []string{"waiver-off", "waiver-invalid", "waiver-expired", "waiver-not-yet-valid", "machine-mismatch",
			"production-pins-missing", "devlaunch-sunset", "production-host", "out-of-scope", "phase",
			"lead-unknown", "lead-running", "launch-gate", "plan-invalid", "plan-changed",
			"request-waiting", "seat-unreachable", "cards-full"}
		if !slices.Equal(AdminDevWords(), words) {
			t.Fatalf("dev words %v", AdminDevWords())
		}
		for _, w := range words {
			if !ownerwire.ValidControlWord(w, 32, 0) {
				t.Errorf("the word %q is not a control word", w)
			}
			if slices.Contains(AdminWords(), w) {
				t.Errorf("the dev word %q is a word of the eight operations", w)
			}
		}
		if len(AdminWords()) != 23 {
			t.Errorf("%d base words", len(AdminWords()))
		}
		if k, ok := AdminOpKind(AdminDevRequestStart); !ok || k != 0x40 || string(AdminDevRequestStart) != "devlaunch.request-start" {
			t.Fatalf("kind %#02x, %v", k, ok)
		}
		if got := AdminOps(); len(got) != 8 || slices.Contains(got, AdminDevRequestStart) {
			t.Fatalf("ops %v", got)
		}
		// The request's bytes.
		cli, got := drFakeDaemon(AdminDevLeadRunning)
		err := AdminCall(context.Background(), cli, AdminDevRequestStart, AdminDevRequestParams{Project: "tools", Role: "lead"},
			&AdminDevRequested{}, adHelloAs(adDaemonUID), adDaemonUID)
		var refused *AdminRefusedError
		if !errors.As(err, &refused) || refused.Word != "lead-running" {
			t.Fatalf("a dev word on the dev request: %v", err)
		}
		body := `{"project":"tools","role":"lead"}`
		want := append([]byte{0, 0, 0, byte(len(body) + 2), 0x01, 0x40}, body...)
		if req := <-got; !bytes.Equal(req, want) {
			t.Fatalf("request\n got %q\nwant %q", req, want)
		}
		// Every dev word decodes on the dev request, and is a protocol error
		// in the reply to any of the eight.
		for _, word := range words {
			cli, _ := drFakeDaemon(word)
			err := AdminCall(context.Background(), cli, AdminDevRequestStart, AdminDevRequestParams{Project: "tools", Role: "lead"},
				&AdminDevRequested{}, adHelloAs(adDaemonUID), adDaemonUID)
			if adWord(err) != word {
				t.Errorf("%s on the dev request: %v", word, err)
			}
			cli.Close()
			for _, op := range AdminOps() {
				cli, _ := drFakeDaemon(word)
				err := AdminCall(context.Background(), cli, op, AdminEmpty{}, &AdminEmpty{}, adHelloAs(adDaemonUID), adDaemonUID)
				if !errors.Is(err, ErrAdminProtocol) {
					t.Errorf("%s in the reply to %s: %v", word, op, err)
				}
				cli.Close()
			}
		}
		// A word that is in no set stays a protocol error on the dev request.
		cli, _ = drFakeDaemon("not-a-word")
		if err := AdminCall(context.Background(), cli, AdminDevRequestStart, AdminDevRequestParams{Project: "tools", Role: "lead"},
			&AdminDevRequested{}, adHelloAs(adDaemonUID), adDaemonUID); !errors.Is(err, ErrAdminProtocol) {
			t.Errorf("a word of no set: %v", err)
		}
		cli.Close()
		// The base words are still words of the dev request.
		for _, word := range []string{AdminMalformed, AdminFailed, AdminUnknownOp} {
			cli, _ := drFakeDaemon(word)
			err := AdminCall(context.Background(), cli, AdminDevRequestStart, AdminDevRequestParams{Project: "tools", Role: "lead"},
				&AdminDevRequested{}, adHelloAs(adDaemonUID), adDaemonUID)
			if adWord(err) != word {
				t.Errorf("%s on the dev request: %v", word, err)
			}
			cli.Close()
		}
		// The reply's own bytes decode strictly.
		srv, c := net.Pipe()
		go func() {
			srv.Write(AdminHello())
			frame.Read(srv, frame.MaxFrame)
			frame.WriteValue(srv, AdminKindOK, AdminDevRequested{Card: "cc-1", Code: "ABC-DEF", ExpiresAt: "2026-11-28T10:45:00Z", Project: "tools", Role: "lead", Target: "tools"},
				frame.MaxLarge)
			srv.Close()
		}()
		var res AdminDevRequested
		if err := AdminCall(context.Background(), c, AdminDevRequestStart, AdminDevRequestParams{Project: "tools", Role: "lead"}, &res,
			adHelloAs(adDaemonUID), adDaemonUID); err != nil || res.Card != "cc-1" || res.Supersedes != "" {
			t.Fatalf("a reply: %+v, %v", res, err)
		}
		c.Close()
	})
}
