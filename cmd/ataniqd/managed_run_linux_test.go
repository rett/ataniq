package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/checkpoint"
	"ataniq/internal/clientapi"
	"ataniq/internal/homeclient"
	"ataniq/internal/homegate"
	"ataniq/internal/homewitness"
	"ataniq/internal/hostlayout"
	"ataniq/internal/instanceid"
	"ataniq/internal/leaddaemon"
	"ataniq/internal/peercred"
	"ataniq/internal/seatgate"
)

// The command's rig of run --managed in a build that composes: a state root
// with an instance, a config naming it, and the app's seams. The daemon itself
// runs only where a test asks, over fakes of every port.

var (
	runHomeKey    = ed25519.NewKeyFromSeed([]byte("managed run test home key seed!!")).Public().(ed25519.PublicKey)
	runWitnessKey = ed25519.NewKeyFromSeed([]byte("managed run test witness seed!!!")).Public().(ed25519.PublicKey)
)

const (
	runLogID    = "6c1d9e046c1d9e046c1d9e046c1d9e04"
	runLedgerID = "5e7a01b25e7a01b25e7a01b25e7a01b2"
	runSeatPin  = "5eed0f1e5eed0f1e5eed0f1e5eed0f1e5eed0f1e5eed0f1e5eed0f1e5eed0f1e"
)

// runRig is the app with a valid config of a real state root.
type runRig struct {
	*testApp
	t       *testing.T
	base    string
	cfg     managedConfig
	ids     map[string]uint32 // the accounts and groups lookups find
	lookups int
	runs    int
	got     leaddaemon.ManagedConfig
}

func newRunRig(t *testing.T) *runRig {
	t.Helper()
	base := shortDir(t)
	initControlCLI(t, filepath.Join(base, "s"), leaddaemon.ExitOK, "--managed")
	return runRigAt(t, base)
}

// Older installations had only an identity before the first start.
func unsealedRunRig(t *testing.T) *runRig {
	t.Helper()
	base := shortDir(t)
	state := filepath.Join(base, "s")
	f, err := instanceid.OpenRoot(state, true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = instanceid.InitAt(f, "")
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	return runRigAt(t, base)
}

func runRigAt(t *testing.T, base string) *runRig {
	t.Helper()
	state := filepath.Join(base, "s")
	id, err := instanceid.Load(state)
	if err != nil {
		t.Fatal(err)
	}
	r := &runRig{testApp: newTestApp(t, nil), t: t, base: base}
	r.cfg = managedConfig{Version: 1, StateDir: state, RuntimeDir: filepath.Join(base, "r"), DaemonUID: uint32(os.Geteuid()), HomeUID: 4242,
		Instance: activation.Instance{Authority: id.Authority, Incarnation: id.Incarnation},
		Home: homegate.HomePin{PublicKey: runHomeKey, LogID: runLogID,
			Ledger: homegate.Ledger{Authority: testLedgerAuth, Store: "home-store", Incarnation: testLedgerInc, LedgerID: runLedgerID}},
		// The witness slot's authority and store are the ledger's, as a real
		// enrollment derives them.
		Witness: managedWitness{PublicKey: runWitnessKey, Slot: activation.Slot{Witness: "w", Authority: testLedgerAuth, Store: "home-store"},
			SlotEpoch: 1},
		SeatGate: &managedSeatGate{Address: netip.MustParseAddrPort("192.0.2.10:7443"), Origin: "https://seat.example.test"},
	}
	l := hostlayout.Current()
	h1, _ := l.HolderUser(1)
	h5, _ := l.HolderUser(5)
	w1, _ := l.WorkloadUser(1)
	r.ids = map[string]uint32{"group:" + l.LaunchGroup: 4100, "group:" + l.DeskGroup: 4200, "group:" + l.DaemonUser: 4300,
		h1: 5001, h5: 5005, w1: 6001}
	r.readManagedConfig = func(string) (managedConfig, error) { return r.cfg, nil }
	r.loadActivation = func() activation.State { return activation.State{Status: activation.Off} }
	r.lookupAccount = func(group bool, name string) (uint32, error) {
		r.lookups++
		key := name
		if group {
			key = "group:" + name
		}
		if id, ok := r.ids[key]; ok {
			return id, nil
		}
		if group {
			return 0, user.UnknownGroupError(name)
		}
		return 0, user.UnknownUserError(name)
	}
	r.runManaged = func(_ context.Context, mc leaddaemon.ManagedConfig) error {
		r.runs++
		r.got = mc
		return nil
	}
	return r
}

// build builds the daemon's configuration from the rig's config, with the
// instance's root open until the test ends.
func (r *runRig) build(local homeclient.LocalActivation) leaddaemon.ManagedConfig {
	r.t.Helper()
	root, err := instanceid.OpenRoot(r.cfg.StateDir, false)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { root.Close() })
	mc := leaddaemon.ManagedConfig{Config: leaddaemon.Config{StateDir: r.cfg.StateDir, RuntimeDir: r.cfg.RuntimeDir}}
	if err := r.buildManaged(&mc, r.cfg, root, local); err != nil {
		r.t.Fatalf("buildManaged: %v", err)
	}
	return mc
}

// composedRun is a daemon the composition ran over the command's
// configuration, with every port a fake.
type composedRun struct {
	mu       sync.Mutex
	desks    int // TakeDesk's calls
	log      strings.Builder
	pinsRead []string
	served   []*leaddaemon.SeatGateListener
	admin    *runListener
}

func (c *composedRun) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.log.Write(p)
}

func (c *composedRun) text() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.log.String()
}

// runDesk is the desk listener's fake: one owner desk.
type runDesk struct{ m clientapi.DeskMap }

func (d runDesk) Map() clientapi.DeskMap { return d.m }
func (d runDesk) Serve(ctx context.Context) error {
	<-ctx.Done()
	return nil
}
func (d runDesk) Close() error              { return nil }
func (d runDesk) End(clientapi.ConnID) bool { return false }

// runListener is the admin socket's fake.
type runListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func (l *runListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}
func (l *runListener) Close() error   { l.once.Do(func() { close(l.closed) }); return nil }
func (l *runListener) Addr() net.Addr { return &net.UnixAddr{Name: "admin", Net: "unix"} }

// fakePorts replaces every port of mc by a fake: the launcher and the home
// down, a desk of one owner, the admin socket, the seat's pins from
// readPins, a gate that records what it serves, and the roster anchor at
// anchor. Ready calls ready.
func (c *composedRun) fakePorts(t *testing.T, mc *leaddaemon.ManagedConfig, anchor string, ready func()) {
	t.Helper()
	down := func(context.Context) (net.Conn, error) { return nil, errors.New("down in the test") }
	mc.Log = c
	mc.Launcher.Dial, mc.Launcher.Peers = down, &peercred.Fake{Cred: peercred.Cred{UID: 0}}
	mc.Home.Dial = down
	mc.RosterAnchor = anchor
	mc.TakeDesk = func(clientapi.ManagedHandler, clientapi.ManagedOptions, clientapi.DeskOptions) (leaddaemon.DeskServer, error) {
		c.mu.Lock()
		c.desks++
		c.mu.Unlock()
		dm, err := clientapi.ParseDeskMap([]byte("4001 ataniq-desk-owner desk:owner owner\n"))
		return runDesk{dm}, err
	}
	c.admin = &runListener{conns: make(chan net.Conn), closed: make(chan struct{})}
	mc.TakeAdmin = func(string) (net.Listener, error) { return c.admin, nil }
	mc.AdminPeer = &peercred.Fake{Cred: peercred.Cred{UID: 0}}
	mc.AdminGreet = func(conn net.Conn, b []byte) error { _, err := conn.Write(b); return err }
	mc.ReadSeatPins = func(path string) ([]string, error) {
		c.mu.Lock()
		c.pinsRead = append(c.pinsRead, path)
		c.mu.Unlock()
		return []string{runSeatPin}, nil
	}
	mc.ServeGate = func(l *leaddaemon.SeatGateListener, _ seatgate.Handler, _ []string, _ string) (func(), error) {
		if err := l.Check(); err != nil {
			return nil, err
		}
		c.mu.Lock()
		c.served = append(c.served, l)
		c.mu.Unlock()
		return func() {}, nil
	}
	mc.Ready = func(string) {
		// Ready is also reported when journal recovery left control off.
		if mc.DeskOff == "" && c.desks != 1 {
			t.Errorf("managed fixture ready with %d desks, want one\nlog:\n%s", c.desks, c.text())
		}
		ready()
	}
}

// runComposed runs the composition over mc with fake ports until it is ready,
// runs during, then stops it and returns what it saw.
func runComposed(t *testing.T, mc leaddaemon.ManagedConfig, anchor string, during func(*composedRun)) *composedRun {
	t.Helper()
	c := &composedRun{}
	ready := make(chan struct{})
	c.fakePorts(t, &mc, anchor, func() { close(ready) })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- leaddaemon.RunManaged(ctx, mc) }()
	select {
	case <-ready:
	case err := <-done:
		cancel()
		t.Fatalf("RunManaged: %v\nlog:\n%s", err, c.text())
	case <-time.After(60 * time.Second):
		t.Fatal("the daemon did not become ready")
	}
	if during != nil {
		during(c)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("RunManaged at its end: %v", err)
	}
	return c
}

func TestManagedRun(t *testing.T) {
	t.Run("ReleaseNeverComposes", func(t *testing.T) {
		r := newManagedRig(t)
		runs := 0
		r.runManaged = func(context.Context, leaddaemon.ManagedConfig) error { runs++; return nil }
		code := r.run([]string{"run", "--managed", r.config})
		switch {
		case taggedBuild:
			tagRefusal(t, code, r.err.String())
		case managedComposes:
			// The dev launch build composes: it reads the config (the rig's
			// reader refuses it) and never prints the not-ready line.
			if code != leaddaemon.ExitConfig || strings.Contains(r.err.String(), "managed-not-ready") || r.seamCalls["readManagedConfig"] != 1 {
				t.Errorf("exit %d, stderr %q, reads %d", code, r.err.String(), r.seamCalls["readManagedConfig"])
			}
		default:
			if code != leaddaemon.ExitConfig || r.err.String() != notReadyLine+"\n" || runs != 0 {
				t.Errorf("exit %d, stderr %q, runs %d", code, r.err.String(), runs)
			}
			for name, n := range r.seamCalls {
				if n != 0 {
					t.Errorf("the seam %s was called %d times", name, n)
				}
			}
		}
		if runs != 0 {
			t.Errorf("the daemon ran %d times", runs)
		}
	})

	t.Run("ConfigBecomesTheManagedConfig", func(t *testing.T) {
		r := newRunRig(t)
		local := homeclient.LocalActivation{State: homeclient.ActivationValid, Digest: strings.Repeat("ab", 32)}
		mc := r.build(local)
		c := r.cfg
		switch {
		case mc.StateDir != c.StateDir || mc.RuntimeDir != c.RuntimeDir:
			t.Fatalf("folders %s %s", mc.StateDir, mc.RuntimeDir)
		case mc.Instance.Authority != c.Instance.Authority || mc.Instance.Incarnation != c.Instance.Incarnation:
			t.Fatal("not the config's instance")
		case !mc.Pins.Key.Equal(c.Home.PublicKey) || mc.Pins.LedgerID != c.Home.Ledger.LedgerID || mc.Pins.LaunchLogID != c.Home.LogID || mc.Pins.BootID != "":
			t.Fatalf("pins %+v", mc.Pins)
		case mc.Home.Gate.Home.LogID != c.Home.LogID || mc.Home.Gate.Home.Ledger != c.Home.Ledger || mc.Home.HomeUID != c.HomeUID:
			t.Fatal("the home client is not pinned to the config's home")
		case mc.Home.Gate.Identity.Authority != c.Instance.Authority || mc.Home.Gate.Signer == nil || mc.Home.Activation != local:
			t.Fatal("the home client's identity or activation")
		case mc.Home.Units != nil || mc.Home.Witness == nil || mc.Home.Registry != nil:
			t.Fatal("the command filled a port the composition fills, or set no witness verifier")
		case mc.Seat == nil || mc.Seat.Addr != c.SeatGate.Address || mc.Seat.Origin != c.SeatGate.Origin:
			t.Fatalf("seat %+v", mc.Seat)
		case mc.Drive != nil || mc.Plan != nil || mc.Cards != nil || mc.NewManager != nil || mc.ServeHook != nil:
			t.Fatal("the command set a seam the release path leaves empty")
		}
		// The whole path, from the config to the call of the daemon (in the
		// dev launch build its hook comes between: TestDevManagedComposes).
		if !managedComposes {
			r2 := newRunRig(t)
			if code := r2.managedRun("/etc/managed.json"); code != leaddaemon.ExitOK || r2.runs != 1 {
				t.Fatalf("exit %d, runs %d, stderr %q", code, r2.runs, r2.err.String())
			}
			if r2.got.Home.Activation.State != homeclient.ActivationAbsent || r2.got.Cards != nil {
				t.Fatalf("activation %+v", r2.got.Home.Activation)
			}
		}
	})

	t.Run("WitnessVerifierFromTheConfig", func(t *testing.T) {
		r := newRunRig(t)
		mc := r.build(homeclient.LocalActivation{})
		v, ok := mc.Home.Witness.(*homewitness.Verifier)
		want, err := checkpoint.KeyID(r.cfg.Witness.PublicKey)
		if !ok || err != nil || v.KeyID() != want {
			t.Fatalf("the witness port %T is not the verifier of the config's key %s (%v)", mc.Home.Witness, want, err)
		}
		if mc.Home.Units != nil {
			t.Fatal("the command set the unit inspector, which the composition fills")
		}
	})

	t.Run("WitnessPinNotTheLedgerRefused", func(t *testing.T) {
		r := newRunRig(t)
		r.cfg.Witness.Slot.Authority = strings.Repeat("e5", 32)
		root, err := instanceid.OpenRoot(r.cfg.StateDir, false)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		var mc leaddaemon.ManagedConfig
		err = r.buildManaged(&mc, r.cfg, root, homeclient.LocalActivation{})
		if err == nil || !errors.Is(err, homewitness.ErrBadPin) || !strings.Contains(err.Error(), "slot.authority") {
			t.Fatalf("buildManaged of a slot that is not the ledger's: %v", err)
		}
		// The whole path refuses before the daemon runs (in the dev launch
		// build its hook refuses the rig's absent waiver first).
		if !managedComposes {
			if code := r.managedRun("/etc/managed.json"); code != leaddaemon.ExitConfig || r.runs != 0 ||
				!strings.Contains(r.err.String(), "slot.authority") {
				t.Fatalf("exit %d, runs %d, stderr %q", code, r.runs, r.err.String())
			}
		}
	})

	t.Run("EveryPathFromTheLayout", func(t *testing.T) {
		r := newRunRig(t)
		mc := r.build(homeclient.LocalActivation{})
		l := hostlayout.Current()
		inst16 := r.cfg.Instance.Authority[:16]
		desk, _ := l.DeskSocket(inst16)
		admin, _ := l.AdminSocket(inst16)
		if mc.Desk.MapPath != l.Desks || mc.Desk.SocketPath != desk || mc.AdminSocket != admin ||
			mc.SeatPins != l.SeatPins || mc.RosterAnchor != l.RosterAnchor {
			t.Fatalf("paths %+v %s %s %s", mc.Desk, mc.AdminSocket, mc.SeatPins, mc.RosterAnchor)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := mc.Launcher.Dial(ctx); err == nil || !strings.Contains(err.Error(), l.BrokerSocket()) {
			t.Fatalf("the launcher's dial: %v, want the layout's %s", err, l.BrokerSocket())
		}
		for _, name := range []string{"managed_run_linux.go", "managed_gate_linux.go"} {
			src, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range []string{"/etc/ataniq", "/usr/lib/ataniq", "/var/lib/ataniq", "/run/ataniq"} {
				if strings.Contains(string(src), `"`+p) {
					t.Fatalf("%s names the host path %s", name, p)
				}
			}
		}
	})

	t.Run("SandboxInputsFromTheLayout", func(t *testing.T) {
		r := newRunRig(t)
		mc := r.build(homeclient.LocalActivation{})
		if want := hostlayout.Current().SandboxInputs; want == "" || mc.SandboxInputs != want || mc.Plan != nil {
			t.Fatalf("SandboxInputs = %q (want the layout's %q), planner set %v", mc.SandboxInputs, want, mc.Plan != nil)
		}
	})

	t.Run("InstanceRunFromTheLayout", func(t *testing.T) {
		// The drive's dial: the layout's instance run folder and the daemon's
		// own group (ctl/'s group); the release path's root recheck stays
		// empty.
		r := newRunRig(t)
		mc := r.build(homeclient.LocalActivation{})
		if mc.InstanceRun == "" || mc.InstanceRun != hostlayout.Current().InstanceRun {
			t.Fatalf("instance run folder %q, want the layout's %q", mc.InstanceRun, hostlayout.Current().InstanceRun)
		}
		if mc.DaemonGID != 4300 || mc.DaemonGID != int(mc.Desk.DaemonGID) {
			t.Fatalf("the daemon's group %d", mc.DaemonGID)
		}
		if mc.RootRecheck != nil {
			t.Fatal("the release path set a root recheck")
		}
	})

	t.Run("ServiceUIDsFromTheLayout", func(t *testing.T) {
		r := newRunRig(t)
		mc := r.build(homeclient.LocalActivation{})
		want := map[uint32]string{4242: clientapi.ServiceHome, 5001: clientapi.ServiceHolder, 5005: clientapi.ServiceHolder, 6001: clientapi.ServiceWorkload}
		if len(mc.Desk.ServiceUIDs) != len(want) {
			t.Fatalf("service uids %v", mc.Desk.ServiceUIDs)
		}
		for uid, role := range want {
			if mc.Desk.ServiceUIDs[uid] != role {
				t.Fatalf("uid %d is %q, want %q", uid, mc.Desk.ServiceUIDs[uid], role)
			}
		}
		if mc.Desk.DaemonGID != 4300 || mc.Desk.DeskGID != 4200 || mc.Desk.Authority != r.cfg.Instance.Authority {
			t.Fatalf("groups %d %d", mc.Desk.DaemonGID, mc.Desk.DeskGID)
		}
		// A host without the layout's groups is refused.
		delete(r.ids, "group:"+hostlayout.Current().DeskGroup)
		root, _ := instanceid.OpenRoot(r.cfg.StateDir, false)
		defer root.Close()
		var again leaddaemon.ManagedConfig
		if err := r.buildManaged(&again, r.cfg, root, homeclient.LocalActivation{}); err == nil {
			t.Fatal("a host without the desk group was taken")
		}
	})

	t.Run("DeskMapGroupIsTheDaemons", func(t *testing.T) {
		// The desk map is root:<the daemon's primary group> 0640 (U1 6,
		// both kits), and ctl/ is of that group too: neither is the launch
		// group.
		r := newRunRig(t)
		mc := r.build(homeclient.LocalActivation{})
		daemon := r.ids["group:"+hostlayout.Current().DaemonUser]
		if mc.Desk.DaemonGID != daemon || mc.DaemonGID != int(daemon) || mc.Desk.DaemonGID == 4100 || mc.DaemonGID == 4100 {
			t.Fatalf("the desk map's group %d and ctl/'s %d, want the daemon's %d", mc.Desk.DaemonGID, mc.DaemonGID, daemon)
		}
		if mc.Desk.DeskGID != 4200 {
			t.Fatalf("the desk socket's group %d", mc.Desk.DeskGID)
		}
	})

	t.Run("NoDaemonGroupRefused", func(t *testing.T) {
		r := newRunRig(t)
		delete(r.ids, "group:"+hostlayout.Current().DaemonUser)
		root, err := instanceid.OpenRoot(r.cfg.StateDir, false)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		var mc leaddaemon.ManagedConfig
		if err := r.buildManaged(&mc, r.cfg, root, homeclient.LocalActivation{}); err == nil {
			t.Fatal("a host without the daemon's group was taken")
		}
	})

	t.Run("IndeterminateLookupLeavesTheDeskOff", func(t *testing.T) {
		r := newRunRig(t)
		h5, _ := hostlayout.Current().HolderUser(5)
		lookup := r.lookupAccount
		r.lookupAccount = func(group bool, name string) (uint32, error) {
			if !group && name == h5 {
				return 0, errors.New("the account database did not answer")
			}
			return lookup(group, name)
		}
		c := runComposed(t, r.build(homeclient.LocalActivation{}), filepath.Join(r.base, "anchor"), nil)
		if c.desks != 0 || !strings.Contains(c.text(), "desk: off:") {
			t.Fatalf("TakeDesk called %d times\nlog:\n%s", c.desks, c.text())
		}
		if strings.Contains(c.text(), h5) {
			t.Fatalf("the log names the account:\n%s", c.text())
		}
	})

	t.Run("MissingAccountSkipped", func(t *testing.T) {
		r := newRunRig(t)
		l := hostlayout.Current()
		h5, _ := l.HolderUser(5)
		w1, _ := l.WorkloadUser(1)
		delete(r.ids, h5)
		delete(r.ids, w1)
		mc := r.build(homeclient.LocalActivation{})
		want := map[uint32]string{4242: clientapi.ServiceHome, 5001: clientapi.ServiceHolder}
		if len(mc.Desk.ServiceUIDs) != len(want) || mc.Desk.ServiceUIDs[5001] != clientapi.ServiceHolder {
			t.Fatalf("service uids %v, want %v", mc.Desk.ServiceUIDs, want)
		}
		if c := runComposed(t, mc, filepath.Join(r.base, "anchor"), nil); c.desks != 1 {
			t.Fatalf("TakeDesk called %d times\nlog:\n%s", c.desks, c.text())
		}
	})

	t.Run("StoresInTheStateFolder", func(t *testing.T) {
		r := newRunRig(t)
		mc := r.build(homeclient.LocalActivation{})
		gate, control := filepath.Join(r.cfg.StateDir, "gate"), filepath.Join(r.cfg.StateDir, "control")
		if mc.GateDir != gate || mc.ControlDir != control {
			t.Fatalf("stores %s %s", mc.GateDir, mc.ControlDir)
		}
		runComposed(t, mc, filepath.Join(r.base, "anchor"), nil)
		for _, dir := range []string{gate, control} {
			st, err := os.Lstat(dir)
			if err != nil || !st.IsDir() || st.Mode().Perm() != 0o700 {
				t.Fatalf("%s: %v %v", dir, st, err)
			}
		}
		for _, p := range []string{filepath.Join(gate, "keys.log"), filepath.Join(gate, seatgate.KeyFile), filepath.Join(gate, seatgate.CertFile)} {
			if _, err := os.Lstat(p); err != nil {
				t.Fatalf("%s: %v", p, err)
			}
		}
		if entries, err := os.ReadDir(control); err != nil || len(entries) == 0 {
			t.Fatalf("the control journal's folder: %v %v", entries, err)
		}
	})

	t.Run("ActivationNeverRefuses", func(t *testing.T) {
		for name, c := range map[string]struct {
			st   activation.State
			want homeclient.LocalActivation
		}{
			"absent":  {activation.State{Status: activation.Off}, homeclient.LocalActivation{State: homeclient.ActivationAbsent}},
			"invalid": {activation.State{Status: activation.Invalid}, homeclient.LocalActivation{State: homeclient.ActivationInvalid}},
			"valid": {activation.State{Status: activation.Valid, Verified: &activation.Verified{Digest: strings.Repeat("cd", 32)}},
				homeclient.LocalActivation{State: homeclient.ActivationValid, Digest: strings.Repeat("cd", 32)}},
		} {
			if got := localActivation(c.st); got != c.want {
				t.Fatalf("%s: %+v", name, got)
			}
			r := newRunRig(t)
			// Each reading serves: the daemon reaches Ready.
			runComposed(t, r.build(c.want), filepath.Join(r.base, "anchor"), nil)
		}
	})
}
