package leaddaemon

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"net"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/unitid"
	"ataniq/internal/viewwire"
)

// vhObserved leaves a launch where the holder has been observed and the
// secret drawn, before a result from the drive.
func vhObserved(t *testing.T) *dvRig {
	t.Helper()
	x := newDVRig(t)
	line, in := x.r.launch(dvProject)
	x.line = line
	var err error
	x.binding, err = bindingOf(line)
	if err != nil {
		t.Fatal(err)
	}
	id := assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID}
	for _, change := range []leadregistry.DispatchChange{
		{Stage: leadregistry.StageRequested},
		{Stage: leadregistry.StageObserved, InvocationID: "inv-holder", ControlGroupPath: dtCgroup},
	} {
		if _, err := x.r.reg.RecordDispatch(x.role, id, unitid.Holder, change); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := x.secrets.draw(x.holderName()); err != nil {
		t.Fatal(err)
	}
	return x
}

func vhReleased(t *testing.T) *dvRig {
	t.Helper()
	x := newDVRig(t)
	x.withSpec()
	x.holder(x.agree(), x.at(wire.StartJudged), x.at(wire.StartReleased))
	wantResult(t, x.drive(), resultDone, codeDevLocalRelease)
	return x
}

type vhDial struct {
	holder, cgroup, socket string
	connect                func(context.Context) (net.Conn, error)
	closes                 int
}

func (d *vhDial) Dial(ctx context.Context) (net.Conn, error) { return d.connect(ctx) }
func (d *vhDial) Close() error                               { d.closes++; return nil }

type vhView struct {
	*vrRig
	target     string
	source     managedViewHolders
	controlNet *pk4Net
	attach     *vrHolder
	opened     []*vhDial
}

func newVHView(t *testing.T, x *dvRig) *vhView {
	t.Helper()
	v := &vhView{vrRig: newVRRig(t, vrOpts{}), target: string(x.r.target(dvProject)),
		controlNet: pk4NewNet(x.fake().peer), attach: &vrHolder{conns: make(chan *vrHConn, 1)}}
	v.rows.m[vrOwner] = map[deskcontrol.Target]deskcontrol.LaunchID{
		deskcontrol.Target(v.target): deskLaunchOf(x.binding.Epoch, x.binding.Intent),
	}
	v.source = managedViewHolders{launches: v.rows, reg: x.r.reg, secrets: x.secrets, timeout: managedControlTimeout,
		dial: func(_ context.Context, holder, cgroup, socket string) (holderDialer, error) {
			d := &vhDial{holder: holder, cgroup: cgroup, socket: socket}
			v.opened = append(v.opened, d)
			switch socket {
			case managedControlSocket:
				d.connect = v.controlNet.dial
			case managedAttachSocket:
				d.connect = v.attach.dial
			default:
				return nil, errors.New("unexpected socket")
			}
			return d, nil
		}}
	return v
}

func (v *vhView) open(h ViewHolders) *vrView {
	v.t.Helper()
	v.relay.cfg.Holders = h
	conn, _ := v.control(vrOwner)
	return v.mustView(vrOwner, v.token(vrOwner, conn, v.target))
}

func (v *vhView) noLaunch() {
	v.t.Helper()
	v.open(v.source).ended(v.t, viewwire.EndNoLaunch)
	if len(v.opened) != 0 {
		v.t.Fatal("opened a holder socket for an unavailable launch")
	}
}

// vhStream exercises the complete path once and returns the authenticated
// control exchange and the Hello for the ticket assertions.
func vhStream(t *testing.T) (*dvRig, *vhView, wire.Hello) {
	t.Helper()
	x := vhReleased(t)
	v := newVHView(t, x)
	desk := v.open(v.source)
	h := v.attach.accept(t)
	hello := h.hello(t)
	want := wire.AttachBinding{DeskConn: vrDeskConn(v.streamID(v.target, 0)), Launch: x.binding.Launch()}
	if hello.Bind == nil || !hello.Bind.Equal(want) || hello.Version != wire.ProtocolVersion {
		t.Fatal("the Hello did not bind the viewer to the stream and released launch")
	}
	w := vrWelcome()
	w.Lead, w.Epoch = x.binding.Role, x.binding.Epoch
	for _, f := range []wire.Frame{
		{Type: wire.TypeWelcome, Payload: vrWelcomePayload(t, w)},
		{Type: wire.TypeSnapshot, Payload: vrPayload(wire.TypeSnapshot, 's', 8)},
	} {
		h.send(t, f.Type, f.Payload)
		if !bytes.Equal(desk.frame(t, f.Type).Payload, f.Payload) {
			t.Fatal("the relayed payload changed")
		}
	}
	desk.pe.c.Close()
	if after := h.rest(t); len(after) != 0 && !bytes.Equal(after, []byte{wire.TypeDetach}) {
		t.Fatal("unexpected client frame after the Hello")
	}
	return x, v, hello
}

type vhResolve func(context.Context, clientapi.Principal, string) (ViewHolder, error)

func (f vhResolve) ViewHolder(ctx context.Context, p clientapi.Principal, target string) (ViewHolder, error) {
	return f(ctx, p, target)
}

type vhRegistry func(leadrole.Role) ([]leadregistry.DispatchEntry, error)

func (f vhRegistry) Dispatches(r leadrole.Role) ([]leadregistry.DispatchEntry, error) { return f(r) }

type vhSecrets func(string) ([]byte, bool)

func (f vhSecrets) releasedSecret(holder string) ([]byte, bool) { return f(holder) }

func TestManagedViewHolders(t *testing.T) {
	t.Run("ReleasedLaunchViewed", func(t *testing.T) { vhStream(t) })
	t.Run("TicketIsTheBoundViewerOnly", func(t *testing.T) {
		x, v, hello := vhStream(t)
		seen := v.controlNet.wait(t)
		if len(seen) != 1 || !seen[0].proved || len(seen[0].frames) != 3 || seen[0].end != io.EOF {
			t.Fatal("expected one proved connection with one request and EOF")
		}
		req, err := wire.DecodeRequest(seen[0].frames[2])
		want := wire.Request{Op: wire.OpTicket, Epoch: x.binding.Epoch, Role: wire.RoleViewer, Ticket: hello.Ticket, Bind: hello.Bind}
		if err != nil || !reflect.DeepEqual(req, want) {
			t.Fatal("the request differs from the bound viewer ticket")
		}
		if len(v.opened) != 2 {
			t.Fatalf("opened %d sockets", len(v.opened))
		}
		for i, name := range []string{managedControlSocket, managedAttachSocket} {
			d := v.opened[i]
			if d.holder != x.holderName() || d.cgroup != dtCgroup || d.socket != name || d.closes != 1 {
				t.Fatalf("wrong holder, group, socket or close count at open %d", i)
			}
		}
	})
	t.Run("ReleaseMarksTheLaunch", testVHRelease)
	t.Run("NotReleasedNoView", func(t *testing.T) { newVHView(t, vhObserved(t)).noLaunch() })
	t.Run("StoppedLaunchNoView", testVHStop)
	t.Run("RestartedDaemonNoView", func(t *testing.T) {
		v := newVHView(t, vhReleased(t))
		v.source.secrets = newLaunchSecrets(nil)
		v.noLaunch()
	})
	t.Run("RowAndRegistryMustAgree", testVHRow)
	t.Run("NotARowReadsNothing", func(t *testing.T) {
		v := newVHView(t, vhObserved(t))
		var reg, secrets int
		v.source.reg = vhRegistry(func(leadrole.Role) ([]leadregistry.DispatchEntry, error) { reg++; return nil, nil })
		v.source.secrets = vhSecrets(func(string) ([]byte, bool) { secrets++; return nil, false })
		h, err := v.source.ViewHolder(context.Background(), vrOther, v.target)
		if err != errViewNotARow || !reflect.ValueOf(h).IsZero() || reg != 0 || secrets != 0 || len(v.opened) != 0 {
			t.Fatal("resolution continued past the directory refusal")
		}
	})
	t.Run("ComposedSourceIsTheDrives", testVHComposition)
	t.Run("NothingSecretFormatted", testVHRedaction)
	t.Run("FileUntaggedNoInputPath", testVHFile)
}

func testVHRelease(t *testing.T) {
	x := vhReleased(t)
	if secret, ok := x.secrets.releasedSecret(x.holderName()); !ok || !bytes.Equal(secret, pk4Secret) {
		t.Fatal("done did not mark the launch")
	}
	for _, tc := range []struct {
		name, result, reason string
		last                 func(*dvRig) pk4Peer
	}{
		{"refused", resultNotDone, codeWorkloadSilent, func(x *dvRig) pk4Peer { return x.at(wire.StartRefused, wire.StartWorkloadSilent) }},
		{"released before judged", resultUncertain, codeHolderRefused, func(x *dvRig) pk4Peer { return x.at(wire.StartReleased) }},
		{"lost status", resultUncertain, codeStatusLost, func(x *dvRig) pk4Peer {
			return func(c net.Conn, r *wire.Reader, s *pk4Seen) {
				f := x.fake()
				f.answer = func(wire.LaunchAuthOffer, wire.LaunchAuthProof) []byte { return []byte("{}") }
				f.peer(c, r, s)
			}
		}},
		{"in flight", "", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var x *dvRig
			if tc.last == nil {
				x = vhObserved(t)
			} else {
				x = newDVRig(t)
				x.withSpec()
				x.holder(x.agree(), tc.last(x))
				wantResult(t, x.drive(), tc.result, tc.reason)
				if held := x.life.held; held != nil && held.released {
					t.Fatal("failure marked the secret before forgetting it")
				}
			}
			v := newVHView(t, x)
			h, err := v.source.ViewHolder(context.Background(), vrOwner, v.target)
			if _, ok := x.secrets.releasedSecret(x.holderName()); ok || (err != errViewNotReleased && err != errViewNoHolder) ||
				!reflect.ValueOf(h).IsZero() || len(v.opened) != 0 {
				t.Fatal("a start without a release exposed its holder")
			}
		})
	}
}

func testVHStop(t *testing.T) {
	for _, when := range []string{"before resolution", "before ticket", "before attach"} {
		t.Run(when, func(t *testing.T) {
			x := vhReleased(t)
			v := newVHView(t, x)
			stop := func() { x.secrets.forget(x.holderName()) }
			if when == "before resolution" {
				stop()
				v.noLaunch()
				return
			}
			source := vhResolve(func(ctx context.Context, p clientapi.Principal, target string) (ViewHolder, error) {
				h, err := v.source.ViewHolder(ctx, p, target)
				if err != nil {
					return h, err
				}
				if when == "before ticket" {
					stop()
				} else {
					ticket := h.Ticket
					h.Ticket = func(ctx context.Context, tkt string, bind wire.AttachBinding) error {
						err := ticket(ctx, tkt, bind)
						if err == nil {
							stop()
						} else {
							t.Error("ticket failed before the stop")
						}
						return err
					}
				}
				return h, nil
			})
			v.open(source).ended(t, viewwire.EndHolderUnreachable)
			if when == "before ticket" {
				if len(v.opened) != 0 {
					t.Fatal("opened a socket after stop")
				}
			} else if len(v.opened) != 1 || v.opened[0].socket != managedControlSocket || v.opened[0].closes != 1 {
				t.Fatal("expected only the completed ticket exchange before stop")
			}
		})
	}
}

func testVHRow(t *testing.T) {
	x := vhObserved(t)
	v := newVHView(t, x)
	entries, err := x.r.reg.Dispatches(x.role)
	if err != nil {
		t.Fatal(err)
	}
	var holder leadregistry.DispatchEntry
	for _, e := range entries {
		if e.Purpose == unitid.Holder {
			holder = e
		}
	}
	if holder.Name == "" {
		t.Fatal("fixture has no holder")
	}
	// The same epoch and intent in a record for a different role.
	otherRole := x.r.record("other", func(r *launchrec.Record) { r.LaunchIntent = x.binding.Intent })
	otherLaunch := x.r.record(dvProject, func(r *launchrec.Record) { r.Supersedes.Outcome = string(leadregistry.OutcomeFailed) })
	for _, tc := range []struct {
		name   string
		change func(*leadregistry.DispatchEntry)
	}{
		{"older row", func(e *leadregistry.DispatchEntry) { e.Launch.Epoch++ }},
		{"other intent", func(e *leadregistry.DispatchEntry) { e.Launch.Intent = vrIntent }},
		{"closed", func(e *leadregistry.DispatchEntry) { e.Stage = leadregistry.StageGone }},
		{"unobserved", func(e *leadregistry.DispatchEntry) { e.Stage = leadregistry.StageRequested }},
		{"missing name", func(e *leadregistry.DispatchEntry) { e.Name = "" }},
		{"missing control group", func(e *leadregistry.DispatchEntry) { e.ControlGroupPath = "" }},
		{"workload only", func(e *leadregistry.DispatchEntry) { e.Purpose = unitid.Workload }},
		{"invalid binding", func(e *leadregistry.DispatchEntry) { e.Binding = nil }},
		{"binding of another role", func(e *leadregistry.DispatchEntry) { e.Binding = otherRole }},
		{"binding of another launch", func(e *leadregistry.DispatchEntry) { e.Binding = otherLaunch }},
		{"two holders", nil}, {"registry error", nil}, {"invalid role", nil}, {"wrong project", nil}, {"no launch", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := v.source
			e := holder
			if tc.change != nil {
				tc.change(&e)
			}
			var reads int
			source.secrets = vhSecrets(func(string) ([]byte, bool) { reads++; return nil, false })
			source.reg = vhRegistry(func(role leadrole.Role) ([]leadregistry.DispatchEntry, error) {
				if role != x.role {
					t.Error("queried an unrelated role")
				}
				switch tc.name {
				case "two holders":
					return []leadregistry.DispatchEntry{e, e}, nil
				case "registry error":
					return nil, errors.New("unavailable")
				}
				return []leadregistry.DispatchEntry{e}, nil
			})
			target := v.target
			want := errViewNoHolder
			id := deskLaunchOf(x.binding.Epoch, x.binding.Intent)
			switch tc.name {
			case "no launch":
				id, want = "", errViewNeverLaunched
			case "invalid role":
				target = clientapi.DirectoryTarget{Authority: x.r.id.Authority, ProjectID: dvProject, LeadRole: "bad role", Generation: 1, BindingID: "fixture"}.ID()
			case "wrong project":
				target = clientapi.DirectoryTarget{Authority: x.r.id.Authority, ProjectID: "other", LeadRole: x.role.String(), Generation: 1, BindingID: "fixture"}.ID()
			}
			dir := &mrDirectory{m: map[deskcontrol.Target]deskcontrol.LaunchID{deskcontrol.Target(target): id}}
			source.launches = dir
			h, err := source.ViewHolder(context.Background(), vrOwner, target)
			if err != want || !reflect.ValueOf(h).IsZero() || reads != 0 || len(v.opened) != 0 {
				t.Fatalf("got %v, want %v before any secret read or dial", err, want)
			}
		})
	}
}

func testVHComposition(t *testing.T) {
	if _, exists := reflect.TypeFor[ManagedConfig]().FieldByName("Secret"); exists {
		t.Fatal("ManagedConfig still has a second secret source")
	}
	for _, mode := range []string{"drive", "no instance run", "test drive"} {
		t.Run(mode, func(t *testing.T) {
			r := newMRRig(t)
			run := newMRRun(t, r)
			if mode != "no instance run" {
				withDrive(run, func() ([]byte, error) { return []byte("2\n"), nil })
			}
			if mode == "test drive" {
				run.cfg.Drive = func(context.Context, StartGrant, StartRechecks) error { return nil }
			}
			m := run.start()
			h, ok := m.viewRelay.cfg.Holders.(managedViewHolders)
			if !ok || h.launches != (managedDeskDirectory{m}) {
				t.Fatal("relay has no managed directory source")
			}
			if mode == "drive" {
				if m.drive == nil || h.secrets != m.drive.secrets || h.reg != m.reg || h.dial == nil || h.timeout != managedControlTimeout {
					t.Fatal("view source does not share the composed drive's registry and secrets")
				}
				return
			}
			if m.drive != nil || h.secrets != nil || h.reg != nil || h.dial != nil {
				t.Fatal("a drive-less view can reach the holder")
			}
			target := r.target(dvProject)
			h.launches = &mrDirectory{m: map[deskcontrol.Target]deskcontrol.LaunchID{target: deskLaunchOf(1, vrIntent)}}
			if _, err := h.ViewHolder(context.Background(), vrOwner, string(target)); err != errViewNoSecret {
				t.Fatalf("got %v for a row without a drive", err)
			}
		})
	}
}

func testVHRedaction(t *testing.T) {
	x := vhReleased(t)
	v := newVHView(t, x)
	var copies [][]byte
	v.source.secrets = vhSecrets(func(name string) ([]byte, bool) {
		b, ok := x.secrets.releasedSecret(name)
		copies = append(copies, b)
		return b, ok
	})
	bg := context.Background()
	h, err := v.source.ViewHolder(bg, vrOwner, v.target)
	if err != nil {
		t.Fatal(err)
	}
	ticket := strings.Repeat("7e", 32)
	bind := wire.AttachBinding{DeskConn: strings.Repeat("c3", 32), Launch: x.binding.Launch()}
	f := x.fake()
	f.answer = func(wire.LaunchAuthOffer, wire.LaunchAuthProof) []byte {
		payload, err := wire.EncodeResponse(wire.Response{Code: wire.CodeBusy})
		if err != nil {
			t.Error(err)
		}
		return payload
	}
	v.controlNet = pk4NewNet(f.peer)
	busy := h.Ticket(bg, ticket, bind)
	if !errors.Is(busy, ErrViewHolderBusy) || len(v.opened) != 1 || v.opened[0].closes != 1 {
		t.Fatal("failed ticket did not close its dialer")
	}
	c, err := h.Dial(bg)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	v.attach.accept(t)
	if len(v.opened) != 2 || v.opened[1].closes != 1 || len(copies) != 3 {
		t.Fatal("expected a fresh secret at each step and a closed attach dialer")
	}
	for _, b := range copies {
		if len(b) != wire.LaunchAuthSecretSize || !bytes.Equal(b, make([]byte, len(b))) {
			t.Fatal("view kept a secret copy")
		}
	}
	x.secrets.forget(x.holderName())
	stopped := h.Ticket(bg, ticket, bind)
	_, gone := h.Dial(bg)
	for _, value := range []any{v.source, h, busy, stopped, gone, errViewNoHolder, errViewNoSecret, errViewNotARow, errViewNeverLaunched, errViewNotReleased} {
		for _, verb := range []string{"%v", "%#v"} {
			s := fmt.Sprintf(verb, value)
			for _, private := range []string{string(pk4Secret), hex.EncodeToString(pk4Secret), x.holderName(), dtCgroup, ticket, bind.DeskConn, bind.Launch.Intent} {
				if strings.Contains(s, private) {
					t.Fatal("formatted view data contains a private value")
				}
			}
		}
	}
}

func testVHFile(t *testing.T) {
	const name = "managed_viewholders_linux.go"
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	for _, word := range []string{"//go:build", "// +build", "TypeInput", "TypePaste", "TypeResize", "OpInject", "OpInterrupt", "OpReleaseWriter", "OpStop", "OpDrain", "RoleWriter", "pk4Status", "pk4Launch", "pk4ProveWaived", "StartWorkload", "time.Sleep"} {
		if strings.Contains(src, word) {
			t.Errorf("view source names %s", word)
		}
	}
	f, err := parser.ParseFile(token.NewFileSet(), name, b, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	forbidden := []string{"os", "os/exec", "syscall", "golang.org/x/sys/unix", "path", "path/filepath", "log", "log/slog", "ataniq/internal/hostlayout", "ataniq/internal/launcher/client", "ataniq/internal/leadattach"}
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || slices.Contains(forbidden, p) || strings.HasPrefix(p, "ataniq/internal/terminalconsole") {
			t.Errorf("unexpected view source import %s", imp.Path.Value)
		}
	}
}
