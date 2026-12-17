package leaddaemon

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homegate"
)

type opsPeer struct {
	t      *testing.T
	c      net.Conn
	br     *bufio.Reader
	target string
	launch string
}

func (p opsPeer) ask(op, params string) clientapi.Response {
	p.t.Helper()
	_, err := fmt.Fprintf(p.c, `{"protocol":"ataniq.client/2","request_id":"r","target":%q,"op":%q,"params":%s}`+"\n", p.target, op, params)
	if err != nil {
		p.t.Fatal(err)
	}
	line, err := p.br.ReadBytes('\n')
	if err != nil {
		p.t.Fatal(err)
	}
	var r clientapi.Response
	if err := json.Unmarshal(line, &r); err != nil {
		p.t.Fatal(err)
	}
	return r
}

func stopFixture(t *testing.T, down bool) (*mrRun, *managedDaemon, opsPeer) {
	r := newMRRig(t)
	r.define("alpha")
	_, in := r.requested("alpha")
	x := newMRRun(t, r)
	x.home.rows = []homegate.SnapshotRow{mrRow(t, r, "alpha")}
	x.home.setDown(down)
	m := composeDeskFixture(t, x)
	peer := openOpsPeer(t, x, r.owner())
	peer.launch = fmt.Sprintf("launch/%d/%s", in.Epoch, in.ID)
	return x, m, peer
}

var fixtureDecision = deskcontrol.DecisionEvidence{DecisionDigest: strings.Repeat("a", 64), AssertionDigest: strings.Repeat("b", 64), SeatKeyID: strings.Repeat("c", 16)}

func composeDeskFixture(t *testing.T, x *mrRun) *managedDaemon {
	t.Helper()
	m := tryComposeDeskFixture(t, x)
	x.requireDesk(t, m)
	return m
}

func (x *mrRun) requireDesk(t *testing.T, m *managedDaemon) {
	t.Helper()
	if m.journal == nil || m.desk == nil || x.desk == nil || m.deskSrv != x.desk {
		t.Fatalf("managed fixture did not open the control journal and desk\nlog:\n%s", x.log)
	}
}

// Recovery refusal tests inspect the composition even when the desk stays off.
func tryComposeDeskFixture(t *testing.T, x *mrRun) *managedDaemon {
	t.Helper()
	x.r.reg.Close()

	m := &managedDaemon{cfg: x.cfg, daemon: daemon{Config: x.cfg.Config, log: x.log}}
	m.cfg.Rand = rand.Reader
	ctx := context.Background()
	if err := m.openRegistry(ctx, mrBoot); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.reg.Close(); m.home.Close() })
	if err := m.buildManager(); err != nil {
		t.Fatal(err)
	}
	m.compose(ctx)
	t.Cleanup(m.closeStores)
	return m
}
func openOpsPeer(t *testing.T, x *mrRun, p clientapi.Principal) opsPeer {
	t.Helper()
	c, br, ans := x.openStream(p, `{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"control"}`)
	if strings.Contains(ans, "error") {
		t.Fatal(ans)
	}
	return opsPeer{t: t, c: c, br: br, target: string(x.r.target("alpha"))}
}

func (p opsPeer) stopParams(id string, epoch uint64) string {
	fields := fmt.Sprintf(`"v":1,"command_id":%q,"launch":%q`, id, p.launch)
	if epoch != 0 {
		fields += fmt.Sprintf(`,"window_epoch":%d`, epoch)
	}
	return "{" + fields + "}"
}

func expectStop(t *testing.T, r clientapi.Response) {
	t.Helper()
	if !r.OK || !strings.Contains(string(r.Result), `"result":"done"`) {
		t.Fatalf("stop receipt = %+v", r)
	}
}

func init() {
	cgCase("ManagedDaemonHasNoOwnerExtension", func(t *testing.T) {
		x := newMRRun(t, newMRRig(t))
		x.cfg.Server.Extra = []clientapi.Extension{nil}
		x.cfg.EUID = func() int { return 1000 }
		m := &managedDaemon{cfg: x.cfg, daemon: daemon{Config: x.cfg.Config}}
		if err := m.checkConfig(); err == nil || !strings.Contains(err.Error(), "accepts no extensions") {
			t.Fatalf("managed listener accepted extension registration: %v", err)
		}
	})
	cgCase("StopNeedsWindow", func(t *testing.T) {
		x, m, p := stopFixture(t, false)
		if r := p.ask("lead.stop", p.stopParams("stop", 1)); r.OK {
			t.Fatal("stop without window")
		}
		principal := x.r.owner()
		conn := m.desk.State(principal).Conn
		info, err := m.desk.Request(principal, conn, deskcontrol.WindowRequest{Ops: []deskcontrol.Op{deskcontrol.OpStop}, Targets: m.targetsOf(principal), Nonce: cgNonce})
		if err != nil {
			t.Fatal(err)
		}
		win, err := m.desk.DecideVerified(info.ID, true, fixtureDecision)
		if err != nil {
			t.Fatal(err)
		}
		params := p.stopParams("stop", win.Window.Epoch)
		first := p.ask("lead.stop", params)
		expectStop(t, first)
		m.desk.CloseFromSeat(principal)
		if retry := p.ask("lead.stop", params); !retry.OK || string(retry.Result) != string(first.Result) {
			t.Fatalf("closed window retry = %+v", retry)
		}
	})
	cgCase("DisconnectCancelsAdmittedStop", func(t *testing.T) {
		for _, op := range []string{clientapi.OpLeadStop, clientapi.OpBrakeStop} {
			t.Run(op, func(t *testing.T) {
				x, m, p := stopFixture(t, true)
				principal := x.r.owner()
				var epoch uint64
				if op == clientapi.OpLeadStop {
					conn := m.desk.State(principal).Conn
					info, err := m.desk.Request(principal, conn, deskcontrol.WindowRequest{
						Ops: []deskcontrol.Op{deskcontrol.OpStop}, Targets: m.targetsOf(principal), Nonce: cgNonce,
					})
					if err != nil {
						t.Fatal(err)
					}
					win, err := m.desk.DecideVerified(info.ID, true, fixtureDecision)
					if err != nil {
						t.Fatal(err)
					}
					epoch = win.Window.Epoch
				}
				atLauncher := make(chan context.Context, 1)
				release := make(chan struct{})
				defer close(release)
				launcher := launcherFuncs(m.launch)
				launcher.ConsumedFunc = func(ctx context.Context, name string) (bool, bool, string, error) {
					select {
					case atLauncher <- ctx:
					case <-release:
					}
					select {
					case <-ctx.Done():
						return false, false, "", ctx.Err()
					case <-release:
						return false, false, "", nil
					}
				}
				var err error
				m.ctl, err = managedController(m.reg, launcher, m.home, mrAccept{}, m.Clock)
				if err != nil {
					t.Fatal(err)
				}
				const id = "disconnected-stop"
				if _, err := fmt.Fprintf(p.c, `{"protocol":"ataniq.client/2","request_id":"r","target":%q,"op":%q,"params":%s}`+"\n", p.target, op, p.stopParams(id, epoch)); err != nil {
					t.Fatal(err)
				}
				select {
				case ctx := <-atLauncher:
					p.c.Close()
					select {
					case <-ctx.Done():
					case <-time.After(5 * time.Second):
						t.Fatal("disconnect did not cancel the in-flight stop")
					}
				case <-time.After(5 * time.Second):
					t.Fatal("stop did not reach the launcher")
				}
				cgEventually(t, "uncertain stop receipt", func() bool {
					cmd, ok := m.journal.Lookup(controljournal.Principal(principal), id)
					return ok && cmd.State == controljournal.StateUncertain && cmd.Reason == "stop-unproven"
				})
			})
		}
	})
	cgCase("BrakeStopsExactLaunch", func(t *testing.T) {
		_, _, p := stopFixture(t, true)
		wrong := p
		wrong.launch = "launch/1/" + strings.Repeat("aa", 16)
		if wrong.ask("lead.brake-stop", wrong.stopParams("wrong", 0)).OK {
			t.Fatal("braked another launch")
		}
		params := p.stopParams("brake", 0)
		first := p.ask("lead.brake-stop", params)
		expectStop(t, first)
		if retry := p.ask("lead.brake-stop", params); !retry.OK || string(retry.Result) != string(first.Result) {
			t.Fatalf("brake retry = %+v", retry)
		}
		if conflict := wrong.ask("lead.brake-stop", wrong.stopParams("brake", 0)); conflict.OK || conflict.Error == nil || conflict.Error.Code != "command-conflict" {
			t.Fatalf("changed command binding = %+v", conflict)
		}
	})
	cgCase("BrakeWithHomeDown", func(t *testing.T) {
		x, m, p := stopFixture(t, true)
		expectStop(t, p.ask("lead.brake-stop", p.stopParams("brake", 0)))
		entries, err := m.reg.Dispatches(mrRole(t, "alpha"))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.Open() {
				t.Fatal("launch still open")
			}
		}
		if x.broker.starts() != 0 {
			t.Fatal("brake started a unit")
		}
	})
	cgCase("NoNonceSnapshotPerRequest", func(t *testing.T) {
		x, _, p := stopFixture(t, false)
		dials := x.home.dials()
		before := x.home.snapshots.Load()
		expectStop(t, p.ask("lead.brake-stop", p.stopParams("brake", 0)))
		if x.home.dials() != dials || x.home.snapshots.Load() != before {
			t.Fatal("brake consulted the home")
		}
	})
}
