//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"net"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/hostlayout"
	"ataniq/internal/peercred"
	"ataniq/internal/seatgate"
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
	start.Key.Project, start.Key.Role, start.Role = project, role, project+"/"+role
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
	spy     *drSpyDesk
	admin   *Admin
	rec     *adRec
	planner *drPlanner
	starter *drStarter
	src     *drSource
}

// drSpyDesk is the real desk with a record of the principals every call of the
// control cards' desk was made for: the test that the reserved desk's principal
// never reaches the real desk reads it.
type drSpyDesk struct {
	ControlDesk
	mu    sync.Mutex
	calls []deskcontrol.Principal
}

func (d *drSpyDesk) saw(p deskcontrol.Principal) {
	d.mu.Lock()
	d.calls = append(d.calls, p)
	d.mu.Unlock()
}

func (d *drSpyDesk) State(p deskcontrol.Principal) deskcontrol.State {
	d.saw(p)
	return d.ControlDesk.State(p)
}

func (d *drSpyDesk) CloseFromSeatAt(p deskcontrol.Principal, epoch uint64) error {
	d.saw(p)
	return d.ControlDesk.CloseFromSeatAt(p, epoch)
}

func (d *drSpyDesk) LockFromSeat(p deskcontrol.Principal) error {
	d.saw(p)
	return d.ControlDesk.LockFromSeat(p)
}

func (d *drSpyDesk) BrakeOffFromSeat(p deskcontrol.Principal) error {
	d.saw(p)
	return d.ControlDesk.BrakeOffFromSeat(p)
}

func (d *drSpyDesk) UnlockAt(p deskcontrol.Principal, gen uint64) error {
	d.saw(p)
	return d.ControlDesk.UnlockAt(p, gen)
}

// sawRoot says whether any call was made for the reserved desk's client id.
func (d *drSpyDesk) sawRoot() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, p := range d.calls {
		if p.ClientID == drRootClient {
			return true
		}
	}
	return false
}

// drConfig is the service's configuration over the rig and the fakes.
func drConfig(r *cgRig, planner *drPlanner, starter *drStarter, src *drSource) DevRequestsConfig {
	return DevRequestsConfig{
		Issuer: drIssuer, Activation: src.activation, Host: src.host, Planner: planner, Starter: starter,
		Now: r.clk.now, Rand: mrand.NewChaCha8([32]byte{11}),
		Log: func(format string, a ...any) {
			r.mu.Lock()
			r.logs = append(r.logs, fmt.Sprintf(format, a...))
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
			r.logs = append(r.logs, fmt.Sprintf(format, a...))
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
	w.spy = &drSpyDesk{ControlDesk: r.desk}
	drRemake(t, r, dev.Desk(w.spy), append(slices.Clone(adDesks), dev.DeskName()))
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
		drRemake(t, r, dev.Desk(r.desk), append(slices.Clone(adDesks), dev.DeskName()))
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

// drRoot is the reserved desk's principal.
var drRoot = deskcontrol.Principal{Issuer: drIssuer, ClientID: drRootClient}

// rootDesk is the reserved desk as the seat's state lists it.
func (w *drWorld) rootDesk() ownerwire.ControlDesk {
	w.t.Helper()
	for _, d := range w.r.state().Desks {
		if d.Principal == drRootClient {
			return d
		}
	}
	w.t.Fatal("the state lists no dev request desk")
	return ownerwire.ControlDesk{}
}

// card shows a card and decodes it.
func (w *drWorld) card(id string) controlcard.Card {
	w.t.Helper()
	shown, code := w.r.show(id)
	if code != "" {
		w.t.Fatalf("show %s: %s", id, code)
	}
	c, err := controlcard.Decode(shown.Card)
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}

// noCard fails unless no card waits, none was ever raised, and the reserved
// desk has no window.
func (w *drWorld) noCard(what string) {
	w.t.Helper()
	if ids := w.r.pendingIDs(); len(ids) != 0 {
		w.t.Fatalf("%s: cards wait: %v", what, ids)
	}
	for _, e := range w.r.cardEvents() {
		if e.Kind == CardRaised {
			w.t.Fatalf("%s: a card was raised", what)
		}
	}
	if d := w.rootDesk(); d.Window != nil {
		w.t.Fatalf("%s: the dev request desk has a window: %+v", what, d.Window)
	}
}

func init() {
	// A request raises one start card of the unchanged kind: the account root,
	// the principal devlaunch-root, the request's own connection, the planner's
	// start block under the request's epoch and opening, and the code the reply
	// holds. The seat lists the reserved desk with one lead in its window.
	drCase("RaisesSeatCard", func(t *testing.T) {
		w := newDRWorld(t)
		sup := &controlcard.Supersedes{RoleEpoch: "11", Intent: strings.Repeat("ab", 16), Outcome: "stopped"}
		w.planner.fn = func(project, role string) (DevStartPlan, error) {
			plan := drPlanFor(project, role)
			plan.Start.Supersedes = sup
			return plan, nil
		}
		out, word := w.request("tools", "lead")
		if word != "" {
			t.Fatalf("request: %s", word)
		}
		c := w.card(out.Card)
		if c.Kind != controlcard.KindStart || c.Desk.Account != "root" || c.Desk.Principal != drRootClient || c.Start == nil {
			t.Fatalf("the card is %+v", c)
		}
		if c.Desk.Conn == nil || c.Desk.Conn.Count != 1 || len(c.Desk.Conn.Hash) != 64 || len(c.Desk.Conn.Nonce) != 32 || c.Desk.Conn.Opened != record.FormatTime(cgStart) {
			t.Fatalf("the card's connection is %+v", c.Desk.Conn)
		}
		want := drPlanFor("tools", "lead").Start
		want.Supersedes = sup
		want.WindowOpened, want.WindowEpoch = record.FormatTime(cgStart), 1
		if !reflect.DeepEqual(*c.Start, want) {
			t.Fatalf("the start block is\n%+v\nwant\n%+v", *c.Start, want)
		}
		if c.Code != out.Code || c.ID != out.Card || out.Project != "tools" || out.Role != "lead" || out.Target != "tools" ||
			out.Supersedes != "11·ababab (stopped)" || out.WaiverSHA256 != drDigest || out.WaiverNotAfter != drNotAfter ||
			out.ExpiresAt != record.FormatTime(cgStart.Add(cgStartLife)) {
			t.Fatalf("the reply is %+v", out)
		}
		if shown, _ := w.r.show(out.Card); shown.State != "pending" || shown.ExpiresAt != out.ExpiresAt {
			t.Fatalf("the shown card is %+v", shown)
		}
		d := w.rootDesk()
		if d.Account != "root" || d.Window == nil || d.Window.Epoch != 1 || d.Window.Leads != 1 || d.Locked || d.BrakeOff {
			t.Fatalf("the dev request desk is %+v", d)
		}
		st := w.r.state()
		if got := st.Desks[0].Principal + "," + st.Desks[1].Principal + "," + st.Desks[2].Principal; got != "desk:owner,desk:other,devlaunch-root" {
			t.Fatalf("the desks are %s", got)
		}
		if len(st.Pending) != 1 || st.Pending[0].ID != out.Card || st.Pending[0].Kind != "start" || st.Pending[0].Principal != drRootClient {
			t.Fatalf("pending %+v", st.Pending)
		}
		evs := w.r.cardEvents()
		if len(evs) != 1 || evs[0].Kind != CardRaised || evs[0].Card != out.Card || evs[0].CardKind != "start" || evs[0].Principal != drRootClient {
			t.Fatalf("card events %+v", evs)
		}
		if w.planner.calls() != 1 || w.starter.calls() != 0 {
			t.Fatalf("planner %d, starter %d", w.planner.calls(), w.starter.calls())
		}
		if len(w.r.deskEvs) != 0 || w.spy.sawRoot() {
			t.Fatalf("the real desk saw the request: %d events, root %v", len(w.r.deskEvs), w.spy.sawRoot())
		}
		// A role's first launch has nothing to follow.
		w2 := newDRWorld(t)
		out2, word := w2.request("tools", "lead")
		if word != "" || out2.Supersedes != "" {
			t.Fatalf("the first launch: %q, %s", out2.Supersedes, word)
		}
	})

	// Only root's peer is served: any other peer gets no byte, and nothing is
	// called, read or raised.
	drCase("RootOnly", func(t *testing.T) {
		for name, peer := range map[string]*peercred.Fake{
			"uid 1000":          {Cred: peercred.Cred{UID: 1000, PID: 7}},
			"the daemon's uid":  {Cred: peercred.Cred{UID: adDaemonUID, PID: 7}},
			"a peer read error": {Err: peercred.ErrNoPidfd},
		} {
			t.Run(name, func(t *testing.T) {
				w := newDRWorld(t)
				cfg := adConfig(w.r, &adRec{})
				cfg.Peer = peer
				s := adNew(t, cfg)
				if err := s.AttachDevRequests(w.dev); err != nil {
					t.Fatal(err)
				}
				srv, cli := net.Pipe()
				done := make(chan struct{})
				go func() { defer close(done); s.ServeConn(context.Background(), srv) }()
				cli.SetDeadline(time.Now().Add(5 * time.Second))
				go cli.Write(drDevFrame(`{"project":"tools","role":"lead"}`))
				n, err := io.Copy(io.Discard, cli)
				<-done
				if n != 0 || err != nil {
					t.Fatalf("%d bytes written to a refused peer (%v)", n, err)
				}
				if w.src.read() != 0 || w.src.hostSeen != 0 || w.planner.calls() != 0 || w.starter.calls() != 0 {
					t.Fatalf("a port was called: waiver %d, host %d, planner %d", w.src.read(), w.src.hostSeen, w.planner.calls())
				}
				w.noCard("a refused peer")
			})
		}
	})

	// Every refusal of the waiver, the host, the sunset and the scope raises no
	// card; the planner is not called before the waiver and the seat check pass.
	drCase("WaiverRefusals", func(t *testing.T) {
		invalid := func(r activation.Reason) activation.State {
			return activation.State{Status: activation.Invalid, Reason: &activation.Error{Reason: r}}
		}
		phase := func(n int) activation.State {
			st := drWaiver()
			st.Verified.Record.Phase = n
			return st
		}
		nilVerified := activation.State{Status: activation.Valid}
		ended := drWaiver()
		ended.Verified.Record.Waiver.NotAfter = record.FormatTime(cgStart)
		garbled := drWaiver()
		garbled.Verified.Record.Waiver.NotAfter = "tomorrow"
		for _, tc := range []struct {
			name  string
			state activation.State
			word  string
		}{
			{"off", activation.State{Status: activation.Off, Reason: &activation.Error{Reason: activation.ReasonAbsent}}, "waiver-off"},
			{"expired", invalid(activation.ReasonWaiverExpired), "waiver-expired"},
			{"not yet valid", invalid(activation.ReasonWaiverNotYetValid), "waiver-not-yet-valid"},
			{"another machine", invalid(activation.ReasonMachineMismatch), "machine-mismatch"},
			{"no production pins", invalid(activation.ReasonProductionPinsMissing), "production-pins-missing"},
			{"the waiver's sunset", invalid(activation.ReasonSunset), "devlaunch-sunset"},
			{"another reason", invalid(activation.ReasonInvalid), "waiver-invalid"},
			{"a rollback", invalid(activation.ReasonRollback), "waiver-invalid"},
			{"invalid with no reason", activation.State{Status: activation.Invalid}, "waiver-invalid"},
			{"valid with no verified record", nilVerified, "waiver-invalid"},
			{"an unknown status", activation.State{Status: 9}, "waiver-invalid"},
			{"an end that passed", ended, "waiver-expired"},
			{"an end that is no time", garbled, "waiver-invalid"},
			{"phase 3", phase(3), "phase"},
			{"phase 0", phase(0), "phase"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				w := newDRWorld(t)
				w.src.set(tc.state)
				if _, word := w.request("tools", "lead"); word != tc.word {
					t.Fatalf("refused %q, want %q", word, tc.word)
				}
				if w.planner.calls() != 0 || w.starter.calls() != 0 {
					t.Fatalf("planner %d, starter %d", w.planner.calls(), w.starter.calls())
				}
				w.noCard(tc.name)
			})
		}
		t.Run("a host with a production marker", func(t *testing.T) {
			w := newDRWorld(t)
			w.src.hostErr = errors.New("a production marker at etc/ataniq")
			if _, word := w.request("tools", "lead"); word != "production-host" {
				t.Fatalf("refused %q", word)
			}
			if w.src.read() != 0 || w.planner.calls() != 0 {
				t.Fatalf("the waiver was read %d times, the planner called %d", w.src.read(), w.planner.calls())
			}
			w.noCard("a production host")
		})
		t.Run("a clock at the sunset", func(t *testing.T) {
			w := newDRWorld(t)
			w.r.clk.mu.Lock()
			w.r.clk.t = hostlayout.Sunset
			w.r.clk.mu.Unlock()
			if _, word := w.request("tools", "lead"); word != "devlaunch-sunset" {
				t.Fatalf("refused %q", word)
			}
			if w.src.read() != 0 || w.src.hostSeen != 0 || w.planner.calls() != 0 {
				t.Fatalf("a port was called after the sunset: waiver %d, host %d, planner %d", w.src.read(), w.src.hostSeen, w.planner.calls())
			}
			w.noCard("the sunset")
		})
		t.Run("a project outside the scope", func(t *testing.T) {
			w := newDRWorld(t)
			if _, word := w.request("web", "lead"); word != "out-of-scope" {
				t.Fatalf("refused %q", word)
			}
			if w.planner.calls() != 1 {
				t.Fatalf("planner %d", w.planner.calls())
			}
			w.noCard("a project outside the scope")
		})
		t.Run("a home outside the scope", func(t *testing.T) {
			w := newDRWorld(t)
			w.planner.fn = func(project, role string) (DevStartPlan, error) {
				plan := drPlanFor(project, role)
				plan.Start.Key.Home = strings.Repeat("1e", 32)
				return plan, nil
			}
			if _, word := w.request("tools", "lead"); word != "out-of-scope" {
				t.Fatalf("refused %q", word)
			}
			w.noCard("a home outside the scope")
		})
	})

	// The planner's refusals have words, and a plan that is not the request's is
	// no plan.
	drCase("PlanRefusals", func(t *testing.T) {
		plans := func(edit func(*DevStartPlan)) func(string, string) (DevStartPlan, error) {
			return func(project, role string) (DevStartPlan, error) {
				plan := drPlanFor(project, role)
				edit(&plan)
				return plan, nil
			}
		}
		fail := func(err error) func(string, string) (DevStartPlan, error) {
			return func(string, string) (DevStartPlan, error) { return DevStartPlan{}, err }
		}
		for _, tc := range []struct {
			name string
			fn   func(string, string) (DevStartPlan, error)
			word string
		}{
			{"an unknown lead", fail(ErrDevLeadUnknown), "lead-unknown"},
			{"a running lead", fail(ErrDevLeadRunning), "lead-running"},
			{"the launch gate", fail(ErrDevLaunchGate), "launch-gate"},
			{"a wrapped sentinel", fail(fmt.Errorf("the registry: %w", ErrDevLeadRunning)), "lead-running"},
			{"another error", fail(errors.New("the registry could not be read")), "plan-invalid"},
			{"another project", func(string, string) (DevStartPlan, error) { return drPlanFor("web", "lead"), nil }, "plan-invalid"},
			{"another role", func(string, string) (DevStartPlan, error) { return drPlanFor("tools", "build"), nil }, "plan-invalid"},
			{"another key role", plans(func(p *DevStartPlan) { p.Start.Key.Role = "build" }), "plan-invalid"},
			{"another start role", plans(func(p *DevStartPlan) { p.Start.Role = "build" }), "plan-invalid"},
			{"another start project", plans(func(p *DevStartPlan) { p.Start.Key.Project = "web" }), "plan-invalid"},
			{"a target with a space", plans(func(p *DevStartPlan) { p.Target = "to ols" }), "plan-invalid"},
			{"no target", plans(func(p *DevStartPlan) { p.Target = "" }), "plan-invalid"},
			{"a launch with a quote", plans(func(p *DevStartPlan) { p.Launch = `L"1` }), "plan-invalid"},
			{"a window epoch", plans(func(p *DevStartPlan) { p.Start.WindowEpoch = 3 }), "plan-invalid"},
			{"a window opening", plans(func(p *DevStartPlan) { p.Start.WindowOpened = "2026-11-28T10:40:00Z" }), "plan-invalid"},
			{"a start block the card does not take", plans(func(p *DevStartPlan) { p.Start.ProfileDigest = "x" }), "plan-invalid"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				w := newDRWorld(t)
				w.planner.fn = tc.fn
				if _, word := w.request("tools", "lead"); word != tc.word {
					t.Fatalf("refused %q, want %q", word, tc.word)
				}
				if w.planner.calls() != 1 || w.starter.calls() != 0 {
					t.Fatalf("planner %d, starter %d", w.planner.calls(), w.starter.calls())
				}
				w.noCard(tc.name)
			})
		}
		// The text of another error is logged, for the owner who reads the log.
		w := newDRWorld(t)
		w.planner.fn = func(string, string) (DevStartPlan, error) {
			return DevStartPlan{}, errors.New("the registry could not be read")
		}
		w.request("tools", "lead")
		if !strings.Contains(strings.Join(w.r.logLines(), "\n"), "the registry could not be read") {
			t.Fatalf("the log has not the planner's error: %q", w.r.logLines())
		}
	})

	// The start block's role is the canonical role text, the one bind-launch
	// carries; the key's role is the ledger's short word.
	drCase("PlanRoleIsTheCanonicalRole", func(t *testing.T) {
		w := newDRWorld(t)
		out, word := w.request("tools", "lead")
		if c := w.card(out.Card); word != "" || c.Start == nil || c.Start.Role != "tools/lead" || c.Start.Key.Role != "lead" {
			t.Fatalf("request %q, card %+v", word, c.Start)
		}
		w = newDRWorld(t)
		w.planner.fn = func(project, role string) (DevStartPlan, error) {
			plan := drPlanFor(project, role)
			plan.Start.Role = role
			return plan, nil
		}
		if _, word := w.request("tools", "lead"); word != "plan-invalid" {
			t.Fatalf("a start role of the short word: %q", word)
		}
		w.noCard("a start role of the short word")
	})

	// One request waits at a time, whichever way the second comes.
	drCase("OneAtATime", func(t *testing.T) {
		w := newDRWorld(t)
		first, word := w.request("tools", "lead")
		if word != "" {
			t.Fatal(word)
		}
		if _, word := w.request("tools", "lead"); word != "request-waiting" {
			t.Fatalf("a second request: %s", word)
		}
		if w.planner.calls() != 1 || len(w.r.pendingIDs()) != 1 {
			t.Fatalf("planner %d, cards %v", w.planner.calls(), w.r.pendingIDs())
		}
		// After the card ran out, a new request raises a new card with the next
		// epoch.
		w.r.clk.advance(cgStartLife)
		second, word := w.request("tools", "lead")
		if word != "" {
			t.Fatalf("a request after the card ran out: %s", word)
		}
		if w.card(second.Card).Start.WindowEpoch != 2 || second.Card == first.Card {
			t.Fatalf("the new card: %+v", w.card(second.Card).Start)
		}
		if w.r.showState(first.Card) != "expired" || w.r.showState(second.Card) != "pending" {
			t.Fatalf("the cards are %s and %s", w.r.showState(first.Card), w.r.showState(second.Card))
		}

		// A desk's own start card, under a desk window, waits: the one start
		// card a home allows.
		w = newDRWorld(t)
		conn, epoch := w.r.openWindow(cgOwner, "tools")
		deskCard, err := w.r.svc.RaiseStart(cgOwner, conn, epoch, cgNonce, cgStartBlock(), func(bool, controlcard.Decision) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		if _, word := w.request("tools", "lead"); word != "request-waiting" {
			t.Fatalf("a request under a desk's start card: %s", word)
		}
		if w.r.showState(deskCard.ID) != "pending" || len(w.r.pendingIDs()) != 1 {
			t.Fatalf("the desk's card is %s, cards %v", w.r.showState(deskCard.ID), w.r.pendingIDs())
		}
		if d := w.rootDesk(); d.Window != nil {
			t.Fatalf("the refused request left a window: %+v", d.Window)
		}

		// Two requests at once over two connections: the planner holds both
		// until each has passed it, and only one is raised.
		w = newDRWorld(t)
		var inPlanner atomic.Int32
		both := make(chan struct{})
		w.planner.fn = func(project, role string) (DevStartPlan, error) {
			if inPlanner.Add(1) == 2 {
				close(both)
			}
			select {
			case <-both:
			case <-time.After(5 * time.Second):
			}
			return drPlanFor(project, role), nil
		}
		type result struct {
			out  AdminDevRequested
			word string
		}
		results := make(chan result, 2)
		for range 2 {
			go func() {
				var out AdminDevRequested
				err := adCall(t, w.admin, AdminDevRequestStart, AdminDevRequestParams{Project: "tools", Role: "lead"}, &out)
				results <- result{out, adWord(err)}
			}()
		}
		var raised, waiting int
		for range 2 {
			switch r := <-results; r.word {
			case "":
				raised++
			case "request-waiting":
				waiting++
			default:
				t.Errorf("a concurrent request: %s", r.word)
			}
		}
		if raised != 1 || waiting != 1 || w.planner.calls() != 2 || len(w.r.pendingIDs()) != 1 {
			t.Fatalf("raised %d, waiting %d, planner %d, cards %v", raised, waiting, w.planner.calls(), w.r.pendingIDs())
		}
	})

	// A seat that is away gets nothing queued: the request is refused before the
	// planner, and also when the seat leaves while the plan is made.
	drCase("SeatAwayRefused", func(t *testing.T) {
		seat := seatgate.Peer{Fingerprint: ""}
		w := newDRWorld(t)
		seat.Fingerprint = w.r.seatID.Fingerprint()
		w.r.svc.PeerUp(seat, false)
		if _, word := w.request("tools", "lead"); word != "seat-unreachable" {
			t.Fatalf("refused %q", word)
		}
		if w.planner.calls() != 0 {
			t.Fatalf("the planner was called %d times with the seat away", w.planner.calls())
		}
		w.noCard("the seat away")
		// The seat comes back: nothing was queued for it.
		w.r.svc.PeerUp(seat, true)
		if ids := w.r.pendingIDs(); len(ids) != 0 {
			t.Fatalf("a request was queued: %v", ids)
		}

		w = newDRWorld(t)
		seat.Fingerprint = w.r.seatID.Fingerprint()
		w.planner.fn = func(project, role string) (DevStartPlan, error) {
			w.r.svc.PeerUp(seat, false)
			return drPlanFor(project, role), nil
		}
		if _, word := w.request("tools", "lead"); word != "seat-unreachable" {
			t.Fatalf("a seat that left: %s", word)
		}
		w.noCard("a seat that left")
		// The failed raise left no reservation: the next request is not
		// waiting.
		w.planner.fn = nil
		w.r.svc.PeerUp(seat, true)
		if _, word := w.request("tools", "lead"); word != "" {
			t.Fatalf("a request after the seat came back: %s", word)
		}
	})

	// The seat's acts on the reserved desk: a close withdraws the request, and
	// the card with it; a lock, a brake-off and an unlock change nothing and
	// reach nothing.
	drCase("RootDeskActs", func(t *testing.T) {
		w := newDRWorld(t)
		out, word := w.request("tools", "lead")
		if word != "" {
			t.Fatal(word)
		}
		before := len(w.r.deskEvs)
		// Another epoch is not the request's.
		if _, code := w.r.act(ownerwire.ControlActClose, drRoot, 2); code != ownerwire.CodeWindowChanged {
			t.Fatalf("a close of another epoch: %s", code)
		}
		if w.r.showState(out.Card) != "pending" {
			t.Fatalf("the card is %s", w.r.showState(out.Card))
		}
		for act, want := range map[string]string{ownerwire.ControlActLock: "failed", ownerwire.ControlActBrakeOff: "failed", ownerwire.ControlActUnlock: ownerwire.CodeNotLocked} {
			if _, code := w.r.act(act, drRoot, 0); code != want {
				t.Errorf("act %s: %s, want %s", act, code, want)
			}
		}
		if notices := w.notices(); len(notices) != 0 {
			t.Fatalf("notices %+v", notices)
		}
		if w.r.showState(out.Card) != "pending" || w.rootDesk().Window == nil || len(w.r.deskEvs) != before {
			t.Fatalf("an act of the seat changed the request: card %s, events %d", w.r.showState(out.Card), len(w.r.deskEvs)-before)
		}
		if _, code := w.r.act(ownerwire.ControlActClose, drRoot, 1); code != "" {
			t.Fatalf("close: %s", code)
		}
		if got := w.r.showState(out.Card); got != "withdrawn" {
			t.Fatalf("the card is %s after the close", got)
		}
		if w.rootDesk().Window != nil || len(w.r.pendingIDs()) != 0 {
			t.Fatal("the window or the card stays after the close")
		}
		if got := w.r.cardEvents(); got[len(got)-1].Kind != CardWithdrawn || got[len(got)-1].Card != out.Card {
			t.Fatalf("card events %+v", got)
		}
		// No request waits: a close has no window, an unlock nothing to lift.
		wrapper := w.dev.Desk(w.spy)
		if err := wrapper.CloseFromSeatAt(drRoot, 1); !errors.Is(err, deskcontrol.ErrNoWindow) {
			t.Fatalf("a close with no request: %v", err)
		}
		if err := wrapper.LockFromSeat(drRoot); !errors.Is(err, deskcontrol.ErrBadRequest) {
			t.Fatalf("lock: %v", err)
		}
		if err := wrapper.BrakeOffFromSeat(drRoot); !errors.Is(err, deskcontrol.ErrBadRequest) {
			t.Fatalf("brake-off: %v", err)
		}
		if err := wrapper.UnlockAt(drRoot, 1); !errors.Is(err, deskcontrol.ErrBadRequest) {
			t.Fatalf("unlock: %v", err)
		}
		// A principal of the reserved client id under another issuer is the
		// reserved desk's too.
		stranger := deskcontrol.Principal{Issuer: "elsewhere", ClientID: drRootClient}
		if err := wrapper.LockFromSeat(stranger); !errors.Is(err, deskcontrol.ErrBadRequest) {
			t.Fatalf("lock of another issuer's: %v", err)
		}
		if st := wrapper.State(stranger); st.Window != nil || st.HasConn {
			t.Fatalf("state of another issuer's: %+v", st)
		}
		// Nothing of it reached the real desk.
		if w.spy.sawRoot() {
			t.Fatal("a call of the reserved desk's principal reached the inner desk")
		}
		if got := w.r.desk.State(drRoot); !reflect.DeepEqual(got, deskcontrol.State{}) {
			t.Fatalf("the real desk holds state of the reserved desk: %+v", got)
		}
		if len(w.r.deskEvs) != before {
			t.Fatalf("the real desk reported %d events", len(w.r.deskEvs)-before)
		}
		// The wrapper embeds nothing: a method added to ControlDesk must fail
		// the build here, not pass through.
		typ := reflect.TypeOf(devRootDesk{})
		for i := 0; i < typ.NumField(); i++ {
			if typ.Field(i).Anonymous {
				t.Errorf("the wrapper embeds %s", typ.Field(i).Name)
			}
		}
		if n := typ.NumMethod() + reflect.TypeOf(&devRootDesk{}).NumMethod(); n != 6 {
			t.Errorf("the wrapper has %d methods", n)
		}
	})

	// The real desks behave as they did without the wrapper: a window card
	// opens a window and a start card of a desk decides.
	drCase("OtherDesksUnchanged", func(t *testing.T) {
		w := newDRWorld(t)
		conn, _ := w.r.connect(cgOwner)
		info := w.r.request(cgOwner, conn, "tools", "web")
		ref, err := w.r.svc.RaiseRequest(info)
		if err != nil {
			t.Fatal(err)
		}
		if out, code := w.r.decideCard(ref.ID, "approve"); code != "" || out.State != "approved" {
			t.Fatalf("the window card: %+v %s", out, code)
		}
		win := w.r.desk.State(cgOwner).Window
		if win == nil || len(win.Targets) != 2 {
			t.Fatalf("no window opened: %+v", win)
		}
		var got []controlcard.Decision
		start, err := w.r.svc.RaiseStart(cgOwner, conn, win.Epoch, cgNonce, cgStartBlock(), func(approve bool, d controlcard.Decision) error {
			if !approve {
				t.Error("an approval was a denial")
			}
			got = append(got, d)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if out, code := w.r.decideCard(start.ID, "approve"); code != "" || out.State != "approved" || len(got) != 1 || got[0].CardID != start.ID {
			t.Fatalf("the desk's start card: %+v %s %+v", out, code, got)
		}
		// A lock from the seat reaches the real desk.
		if _, code := w.r.act(ownerwire.ControlActLock, cgOwner, 0); code != "" || !w.r.desk.State(cgOwner).Locked {
			t.Fatalf("lock: %s, state %+v", code, w.r.desk.State(cgOwner))
		}
		if w.spy.sawRoot() {
			t.Fatal("the reserved desk's principal reached the inner desk")
		}
		if w.starter.calls() != 0 || w.planner.calls() != 0 {
			t.Fatal("a desk's card called a port of the dev request")
		}
	})
}

// notices reads the seat's notices.
func (w *drWorld) notices() []ownerwire.ControlNotice {
	w.t.Helper()
	res, code := w.r.call(ownerwire.SeatControlParams{Verb: ownerwire.ControlVerbNotices})
	if code != "" {
		w.t.Fatalf("notices: %s", code)
	}
	return res.Notices.Notices
}

// drWaiverEnding is a valid waiver that ends at end, with the digest.
func drWaiverEnding(end, digest string) activation.State {
	st := drWaiver()
	st.Verified.Record.Waiver.NotAfter, st.Verified.Digest = end, digest
	return st
}

// pending says the card waits, and returns its digest and a challenge for an
// approval of it with the rig's phone.
func (w *drWorld) challenge(card string) (digest string, ch ownerwire.SeatControlChallenge) {
	w.t.Helper()
	digest = w.r.digest(card)
	ch, code := w.r.challenge(card, digest, "approve")
	if code != "" {
		w.t.Fatalf("challenge: %s", code)
	}
	return digest, ch
}

func init() {
	// A request, a card that waits, a denial, a card that runs out and one that
	// the seat withdraws never reach the start port.
	drCase("NoStartWithoutDecision", func(t *testing.T) {
		w := newDRWorld(t)
		first, word := w.request("tools", "lead")
		if word != "" {
			t.Fatal(word)
		}
		if w.starter.calls() != 0 {
			t.Fatal("the starter was called by a request")
		}
		// A denial with a real assertion.
		if out, code := w.r.decideCard(first.Card, "deny"); code != "" || out.State != "denied" {
			t.Fatalf("deny: %+v %s", out, code)
		}
		if w.starter.calls() != 0 || w.r.showState(first.Card) != "denied" || w.rootDesk().Window != nil {
			t.Fatalf("a denial: starter %d, card %s", w.starter.calls(), w.r.showState(first.Card))
		}
		// A card that runs out, whose approval was signed in time.
		second, word := w.request("tools", "lead")
		if word != "" {
			t.Fatalf("a request after a denial: %s", word)
		}
		w.r.clk.advance(4 * time.Minute)
		digest, ch := w.challenge(second.Card)
		w.r.clk.advance(90 * time.Second)
		if _, code := w.r.decide(ch.ChallengeID, second.Card, digest, "approve", cgSign(t, w.r.phone, ch.Challenge)); code != "approval-expired" {
			t.Fatalf("an approval after the card ran out: %s", code)
		}
		if w.starter.calls() != 0 || w.r.showState(second.Card) != "expired" {
			t.Fatalf("an expired card: starter %d, card %s", w.starter.calls(), w.r.showState(second.Card))
		}
		// A card the seat withdrew.
		third, word := w.request("tools", "lead")
		if word != "" {
			t.Fatalf("a request after the card ran out: %s", word)
		}
		digest, ch = w.challenge(third.Card)
		if _, code := w.r.act(ownerwire.ControlActClose, drRoot, 3); code != "" {
			t.Fatalf("close: %s", code)
		}
		if _, code := w.r.decide(ch.ChallengeID, third.Card, digest, "approve", cgSign(t, w.r.phone, ch.Challenge)); code != "approval-void" {
			t.Fatalf("an approval of a withdrawn card: %s", code)
		}
		if _, code := w.r.decideCard(third.Card, "approve"); code == "" {
			t.Fatal("a withdrawn card was approved")
		}
		if w.starter.calls() != 0 || w.r.showState(third.Card) != "withdrawn" {
			t.Fatalf("a withdrawn card: starter %d, card %s", w.starter.calls(), w.r.showState(third.Card))
		}
	})

	// One approval with the owner's passkey calls the start port once, with the
	// plan the card shows and the decision whose digest the seat signed; a
	// second approval of the card is refused, and the request is out.
	drCase("ApprovalHandsTheDecision", func(t *testing.T) {
		w := newDRWorld(t)
		out, word := w.request("tools", "lead")
		if word != "" {
			t.Fatal(word)
		}
		digest := w.r.digest(out.Card)
		res, code := w.r.decideCard(out.Card, "approve")
		if code != "" || res.State != "approved" {
			t.Fatalf("approve: %+v %s", res, code)
		}
		if w.starter.calls() != 1 {
			t.Fatalf("the starter was called %d times", w.starter.calls())
		}
		wantPlan := drPlanFor("tools", "lead")
		wantPlan.Start.WindowOpened, wantPlan.Start.WindowEpoch = record.FormatTime(cgStart), 1
		if !reflect.DeepEqual(w.starter.plans[0], wantPlan) {
			t.Fatalf("the plan is\n%+v\nwant\n%+v", w.starter.plans[0], wantPlan)
		}
		wantDecision := controlcard.Decision{Kind: "seat-start", CardID: out.Card, CardSHA256: digest, DecidedAt: record.FormatTime(cgStart)}
		if w.starter.decs[0] != wantDecision {
			t.Fatalf("the decision is %+v, want %+v", w.starter.decs[0], wantDecision)
		}
		// The planner was asked again, and so was the waiver.
		if w.planner.calls() != 2 || w.src.read() != 2 || w.src.hostSeen != 2 {
			t.Fatalf("planner %d, waiver %d, host %d", w.planner.calls(), w.src.read(), w.src.hostSeen)
		}
		if _, code := w.r.decideCard(out.Card, "approve"); code != "approval-void" {
			t.Fatalf("a second approval: %s", code)
		}
		if w.starter.calls() != 1 || w.r.showState(out.Card) != "approved" {
			t.Fatalf("a second approval: starter %d, card %s", w.starter.calls(), w.r.showState(out.Card))
		}
		// The request is out: no window stays, and the next request is
		// raised at the next epoch.
		if w.rootDesk().Window != nil {
			t.Fatal("the window stays after the approval")
		}
		next, word := w.request("tools", "lead")
		if word != "" || w.card(next.Card).Start.WindowEpoch != 2 {
			t.Fatalf("the next request: %s", word)
		}
		evs := w.r.cardEvents()
		if len(evs) < 2 || evs[1].Kind != CardApproved || evs[1].Card != out.Card {
			t.Fatalf("card events %+v", evs)
		}
		// A starter that refuses makes the card void.
		w = newDRWorld(t)
		w.starter.err = errors.New("the start is refused")
		out, _ = w.request("tools", "lead")
		if _, code := w.r.decideCard(out.Card, "approve"); code != "approval-void" {
			t.Fatalf("approve with a refusing starter: %s", code)
		}
		if w.r.showState(out.Card) != "void" || w.starter.calls() != 1 || w.rootDesk().Window != nil {
			t.Fatalf("a refused start: card %s, starter %d", w.r.showState(out.Card), w.starter.calls())
		}
	})

	// A waiver that ended, a clock past the sunset: no card is raised, and an
	// approval after the waiver ended is void.
	drCase("RefusedAfterExpiry", func(t *testing.T) {
		w := newDRWorld(t)
		w.src.set(activation.State{Status: activation.Invalid, Reason: &activation.Error{Reason: activation.ReasonWaiverExpired}})
		if _, word := w.request("tools", "lead"); word != "waiver-expired" {
			t.Fatalf("an expired waiver: %s", word)
		}
		if w.planner.calls() != 0 || w.starter.calls() != 0 {
			t.Fatalf("planner %d, starter %d", w.planner.calls(), w.starter.calls())
		}
		w.noCard("an expired waiver")

		w = newDRWorld(t)
		w.r.clk.mu.Lock()
		w.r.clk.t = hostlayout.Sunset
		w.r.clk.mu.Unlock()
		if _, word := w.request("tools", "lead"); word != "devlaunch-sunset" {
			t.Fatalf("at the sunset: %s", word)
		}
		if w.src.read() != 0 || w.planner.calls() != 0 || w.starter.calls() != 0 {
			t.Fatalf("a port was called at the sunset: waiver %d, planner %d", w.src.read(), w.planner.calls())
		}
		w.noCard("the sunset")

		// The waiver expires between the raise and the approval: the reader says
		// so, or the clock reaches its end.
		for name, expire := range map[string]func(*drWorld){
			"the reader says so": func(w *drWorld) {
				w.src.set(activation.State{Status: activation.Invalid, Reason: &activation.Error{Reason: activation.ReasonWaiverExpired}})
			},
			"the clock reaches its end": func(w *drWorld) { w.r.clk.advance(3 * time.Minute) },
		} {
			t.Run(name, func(t *testing.T) {
				w := newDRWorld(t)
				w.src.set(drWaiverEnding(record.FormatTime(cgStart.Add(2*time.Minute)), drDigest))
				out, word := w.request("tools", "lead")
				if word != "" {
					t.Fatal(word)
				}
				digest, ch := w.challenge(out.Card)
				expire(w)
				if _, code := w.r.decide(ch.ChallengeID, out.Card, digest, "approve", cgSign(t, w.r.phone, ch.Challenge)); code != "approval-void" {
					t.Fatalf("an approval after the waiver ended: %s", code)
				}
				if w.starter.calls() != 0 || w.r.showState(out.Card) != "void" {
					t.Fatalf("starter %d, card %s", w.starter.calls(), w.r.showState(out.Card))
				}
				if w.rootDesk().Window != nil {
					t.Fatal("the request was not taken out")
				}
			})
		}
	})

	// An approval is held again to what the request was: the same waiver, the
	// host, the sunset, the phase, the scope, the same plan and the same
	// request.
	drCase("RecheckedAtDecision", func(t *testing.T) {
		later := func(w *drWorld) {
			w.src.set(drWaiverEnding("2027-02-02T00:00:00Z", drDigest))
		}
		for _, tc := range []struct {
			name   string
			before func(*drWorld)
			change func(*drWorld)
			word   string
		}{
			{"the waiver's digest changes", nil, func(w *drWorld) { w.src.set(drWaiverEnding(drNotAfter, strings.Repeat("cd", 32))) }, "waiver-changed"},
			{"the plan's launch changes", nil, func(w *drWorld) {
				w.planner.mu.Lock()
				w.planner.fn = func(p, r string) (DevStartPlan, error) { plan := drPlanFor(p, r); plan.Launch = "L2"; return plan, nil }
				w.planner.mu.Unlock()
			}, "plan-changed"},
			{"the plan's target changes", nil, func(w *drWorld) {
				w.planner.mu.Lock()
				w.planner.fn = func(p, r string) (DevStartPlan, error) {
					plan := drPlanFor(p, r)
					plan.Target = "tools-2"
					return plan, nil
				}
				w.planner.mu.Unlock()
			}, "plan-changed"},
			{"the plan's start block changes", nil, func(w *drWorld) {
				w.planner.mu.Lock()
				w.planner.fn = func(p, r string) (DevStartPlan, error) {
					plan := drPlanFor(p, r)
					plan.Start.ProfileDigest = strings.Repeat("e2", 32)
					return plan, nil
				}
				w.planner.mu.Unlock()
			}, "plan-changed"},
			{"the plan follows another launch", nil, func(w *drWorld) {
				w.planner.mu.Lock()
				w.planner.fn = func(p, r string) (DevStartPlan, error) {
					plan := drPlanFor(p, r)
					plan.Start.Supersedes = &controlcard.Supersedes{RoleEpoch: "1", Intent: strings.Repeat("ab", 16), Outcome: "stopped"}
					return plan, nil
				}
				w.planner.mu.Unlock()
			}, "plan-changed"},
			{"the planner refuses", nil, func(w *drWorld) {
				w.planner.mu.Lock()
				w.planner.fn = func(string, string) (DevStartPlan, error) { return DevStartPlan{}, ErrDevLeadRunning }
				w.planner.mu.Unlock()
			}, "plan-changed"},
			{"the host fails", nil, func(w *drWorld) {
				w.src.mu.Lock()
				w.src.hostErr = errors.New("a production marker")
				w.src.mu.Unlock()
			}, "production-host"},
			{"the waiver goes off", nil, func(w *drWorld) { w.src.set(activation.State{Status: activation.Off}) }, "waiver-off"},
			{"the phase drops", nil, func(w *drWorld) {
				st := drWaiver()
				st.Verified.Record.Phase = 0
				w.src.set(st)
			}, "phase"},
			{"the scope drops the project", nil, func(w *drWorld) {
				st := drWaiver()
				st.Verified.Record.Scope = []activation.Scope{{Home: drHome[:64], Project: "web"}}
				w.src.set(st)
			}, "out-of-scope"},
			{"the clock reaches the sunset", later, func(w *drWorld) {
				w.r.clk.mu.Lock()
				w.r.clk.t = hostlayout.Sunset.Add(time.Minute)
				w.r.clk.mu.Unlock()
			}, "devlaunch-sunset"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				w := newDRWorld(t)
				if tc.before != nil {
					tc.before(w)
				}
				if tc.name == "the clock reaches the sunset" {
					w.r.clk.mu.Lock()
					w.r.clk.t = hostlayout.Sunset.Add(-2 * time.Minute)
					w.r.clk.mu.Unlock()
				}
				out, word := w.request("tools", "lead")
				if word != "" {
					t.Fatal(word)
				}
				digest, ch := w.challenge(out.Card)
				tc.change(w)
				if _, code := w.r.decide(ch.ChallengeID, out.Card, digest, "approve", cgSign(t, w.r.phone, ch.Challenge)); code != "approval-void" {
					t.Fatalf("an approval: %s", code)
				}
				if w.starter.calls() != 0 || w.r.showState(out.Card) != "void" || w.rootDesk().Window != nil {
					t.Fatalf("starter %d, card %s", w.starter.calls(), w.r.showState(out.Card))
				}
				lines := strings.Join(w.r.logLines(), "\n")
				if !strings.Contains(lines, "is void: "+tc.word) {
					t.Fatalf("the log has not the word %q:\n%s", tc.word, lines)
				}
			})
		}

		// A decision for an epoch that is not the waiting one is void, and takes
		// nothing out.
		w := newDRWorld(t)
		first, word := w.request("tools", "lead")
		if word != "" {
			t.Fatal(word)
		}
		dec := controlcard.Decision{Kind: "seat-start", CardID: first.Card, CardSHA256: strings.Repeat("0", 64), DecidedAt: record.FormatTime(cgStart)}
		if err := w.dev.decider(2)(true, dec); err == nil {
			t.Fatal("a decider of another epoch was accepted")
		}
		if w.rootDesk().Window == nil || w.starter.calls() != 0 {
			t.Fatal("a decider of another epoch took the request out")
		}
		if err := w.dev.decider(1)(true, dec); err != nil || w.starter.calls() != 1 {
			t.Fatalf("the decider of the waiting epoch: %v, starter %d", err, w.starter.calls())
		}
		if err := w.dev.decider(1)(true, dec); err == nil || w.starter.calls() != 1 {
			t.Fatalf("a second decision of the epoch: %v, starter %d", err, w.starter.calls())
		}
		// A decision after the card's end is void.
		w = newDRWorld(t)
		if _, word := w.request("tools", "lead"); word != "" {
			t.Fatal(word)
		}
		w.r.clk.advance(cgStartLife)
		if err := w.dev.decider(1)(true, dec); err == nil || w.starter.calls() != 0 {
			t.Fatalf("a decision after the end: %v, starter %d", err, w.starter.calls())
		}
	})

	// No line of the log holds a code, a nonce, a connection id, a challenge or
	// an assertion, over a raise, a denial, an approval and a void.
	drCase("NoSecretsInLogs", func(t *testing.T) {
		w := newDRWorld(t)
		var secrets []string
		note := func(out AdminDevRequested, ch ownerwire.SeatControlChallenge, sig []byte) {
			c := w.card(out.Card)
			w.dev.mu.Lock()
			conn := w.dev.req.conn
			w.dev.mu.Unlock()
			secrets = append(secrets, out.Code, strings.ReplaceAll(out.Code, "-", ""), c.Desk.Conn.Nonce, c.Desk.Conn.Hash, c.Desk.Conn.Hash[:16],
				hex.EncodeToString(conn[:]), ch.ChallengeID, hex.EncodeToString(ch.Challenge), base64.StdEncoding.EncodeToString(ch.Challenge),
				base64.RawURLEncoding.EncodeToString(ch.Challenge), hex.EncodeToString(sig), base64.StdEncoding.EncodeToString(sig),
				base64.RawURLEncoding.EncodeToString(sig))
		}
		flow := func(decision string, fail bool) {
			out, word := w.request("tools", "lead")
			if word != "" {
				t.Fatal(word)
			}
			digest := w.r.digest(out.Card)
			ch, code := w.r.challenge(out.Card, digest, decision)
			if code != "" {
				t.Fatal(code)
			}
			a := cgSign(t, w.r.phone, ch.Challenge)
			note(out, ch, a.Signature)
			if fail {
				w.src.set(activation.State{Status: activation.Off})
			}
			w.r.decide(ch.ChallengeID, out.Card, digest, decision, a)
			w.src.set(drWaiver())
		}
		flow("approve", false)
		flow("deny", false)
		flow("approve", true)
		w.starter.err = errors.New("the start is refused")
		flow("approve", false)
		text := strings.Join(w.r.logLines(), "\n") + "\n" + w.rec.logText()
		for _, want := range []string{"raised", "was denied", "handed to the start port", "is void: waiver-off", "start port refused it"} {
			if !strings.Contains(text, want) {
				t.Errorf("the log has no line with %q:\n%s", want, text)
			}
		}
		if !strings.Contains(text, drDigest) {
			t.Error("the log does not name the waiver")
		}
		for _, secret := range secrets {
			if len(secret) < 6 {
				t.Fatalf("a secret too short to look for: %q", secret)
			}
			if strings.Contains(text, secret) {
				t.Errorf("the log holds %q", secret)
			}
		}
	})
}

func init() {
	// The drive's recheck of a root desk's grant (managed-start-drive): the
	// request's recheck without the request, over the plan the grant carries.
	drCase("RecheckPlanForTheDrive", func(t *testing.T) {
		plan := drPlanFor("tools", "lead")
		for _, tc := range []struct {
			name   string
			change func(*drWorld)
			plan   func(DevStartPlan) DevStartPlan
			word   string
		}{
			{"the request's plan", nil, nil, ""},
			{"the window fields are the grant's", nil, func(p DevStartPlan) DevStartPlan { p.Start.WindowEpoch = 9; return p }, ""},
			{"the sunset", func(w *drWorld) {
				w.r.clk.mu.Lock()
				w.r.clk.t = hostlayout.Sunset.Add(time.Minute)
				w.r.clk.mu.Unlock()
			}, nil, AdminDevSunset},
			{"a production host", func(w *drWorld) {
				w.src.mu.Lock()
				w.src.hostErr = errors.New("a production marker")
				w.src.mu.Unlock()
			}, nil, AdminDevProductionHost},
			{"a waiver out of scope", func(w *drWorld) {
				st := drWaiver()
				st.Verified.Record.Scope = []activation.Scope{{Home: drHome[:64], Project: "web"}}
				w.src.set(st)
			}, nil, AdminDevOutOfScope},
			{"a changed plan", nil, func(p DevStartPlan) DevStartPlan { p.Launch = "L2"; return p }, AdminDevPlanChanged},
		} {
			t.Run(tc.name, func(t *testing.T) {
				w := newDRWorld(t)
				if tc.change != nil {
					tc.change(w)
				}
				p := plan
				if tc.plan != nil {
					p = tc.plan(p)
				}
				calls := w.starter.calls()
				if got := w.dev.RecheckPlan(p); got != tc.word {
					t.Fatalf("RecheckPlan: %q, want %q", got, tc.word)
				}
				if w.starter.calls() != calls {
					t.Fatal("the recheck called the start port")
				}
			})
		}
	})
}
