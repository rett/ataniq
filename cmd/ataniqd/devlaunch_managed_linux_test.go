//go:build linux && ataniq_devlaunch

package main

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/clientapi"
	"ataniq/internal/homegate"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leaddaemon"
)

// devRun is the dev launch build's run --managed in process: the rig's config
// and a waiver that is valid now, the host and sunset checks passing unless a
// case says otherwise, and the daemon run over fake ports, stopped after
// Ready (or after during).
type devRun struct {
	*runRig
	// root is the host root the production pins file is read under.
	root   string
	c      *composedRun
	during func(*devRun, leaddaemon.ManagedConfig)
	ran    bool
}

// devWaiverNow is the fixture waiver, made to end in the future so that the
// run's real clock is inside it.
func devWaiverNow(t *testing.T) activation.State {
	t.Helper()
	st := fixtureState(t)
	st.Verified.Record.Waiver.NotAfter = "2099-01-01T00:00:00Z"
	return st
}

func newDevRun(t *testing.T) *devRun {
	t.Helper()
	d := &devRun{runRig: newRunRig(t), c: &composedRun{}}
	st := devWaiverNow(t)
	d.loadActivation = func() activation.State { return st }
	sunset, host, at := devManagedSunset, devManagedHost, devManagedRoot
	devManagedSunset = func(time.Time) error { return nil }
	devManagedHost = func() error { return nil }
	// A production pins file that lists one unrelated key.
	d.root = t.TempDir()
	devManagedRoot = d.root
	d.pins("SHA256:" + strings.Repeat("B", 43))
	t.Cleanup(func() { devManagedSunset, devManagedHost, devManagedRoot = sunset, host, at })
	d.runManaged = func(ctx context.Context, mc leaddaemon.ManagedConfig) error {
		d.ran, d.got = true, mc
		// No drive is composed (no instance run folder): its preflight reads
		// the host's ptrace floor, which a test host does not fix. The drive
		// is proven in internal/leaddaemon; d.got is the command's config.
		mc.InstanceRun = ""
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		ready := make(chan struct{})
		d.c.fakePorts(t, &mc, filepath.Join(d.base, "anchor"), func() { close(ready) })
		done := make(chan error, 1)
		go func() { done <- leaddaemon.RunManaged(ctx, mc) }()
		select {
		case <-ready:
		case err := <-done:
			return err
		}
		if d.during != nil {
			d.during(d, mc)
		}
		cancel()
		return <-done
	}
	return d
}

// pins writes the production pins file of the run's root with the lines.
func (d *devRun) pins(lines ...string) {
	d.t.Helper()
	file := filepath.Join(d.root, strings.TrimPrefix(hostlayout.Current().ProductionPinsPath, "/"))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		d.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		d.t.Fatal(err)
	}
}

// pinKeyID is the production pins file's form of a 64-hex seat pin.
func pinKeyID(t *testing.T, pin string) string {
	t.Helper()
	b, err := hex.DecodeString(pin)
	if err != nil {
		t.Fatal(err)
	}
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(b)
}

func TestDevManagedComposes(t *testing.T) {
	t.Run("DeskStartAuthority", func(t *testing.T) {
		d := newDevRun(t)
		st := devWaiverNow(t)
		d.loadActivation = func() activation.State { return st }
		mc := leaddaemon.ManagedConfig{}
		mc.Config.Log = d.stderr
		stop, code := d.devLaunchManaged(&mc, st)
		if code != -1 {
			t.Fatalf("dev composition refused: %s", d.err.String())
		}
		defer stop()
		if mc.Expiry == nil {
			t.Fatal("missing boot waiver deadline")
		}
		if mc.Cards != nil || mc.Starts != nil || mc.RootRecheck != nil || mc.DeskRecheck == nil {
			t.Fatal("unexpected dev start authority")
		}
		scope := st.Verified.Record.Scope[0]
		g := leaddaemon.StartGrant{Project: scope.Project}
		g.Start.Key.Home = scope.Home
		if err := mc.DeskRecheck(context.Background(), g); err != nil {
			t.Fatal(err)
		}
		g.Root = true
		if mc.DeskRecheck(context.Background(), g) == nil {
			t.Fatal("accepted a root grant")
		}
		g.Root = false
		st.Verified.Digest = strings.Repeat("a", 64)
		if mc.DeskRecheck(context.Background(), g) == nil {
			t.Fatal("accepted a changed waiver")
		}
	})
	t.Run("Composes", func(t *testing.T) {
		d := newDevRun(t)
		if code := d.run([]string{"run", "--managed", "/etc/managed.json"}); code != leaddaemon.ExitOK || !d.ran {
			t.Fatalf("exit %d, ran %v, stderr %q", code, d.ran, d.err.String())
		}
		if hostlayout.Mode != "devlaunch" || !managedComposes {
			t.Fatal("not the dev launch build")
		}
		mc := d.got
		if mc.Cards != nil || mc.Starts != nil || mc.RootRecheck != nil || mc.DeskRecheck == nil || mc.DevLaunch == nil || mc.Drive != nil || mc.Plan != nil || mc.Secret != nil {
			t.Fatal("unexpected start authority in dev composition")
		}
		if !strings.Contains(d.err.String(), "DEV LAUNCH MODE") {
			t.Fatalf("stderr %q", d.err.String())
		}
		// The help says so; the usage value itself keeps the release text.
		h := newTestApp(t, nil)
		if code := h.run([]string{"--help"}); code != leaddaemon.ExitOK || !strings.Contains(h.out.String(), "composes run --managed CONFIG") ||
			strings.Contains(usage, "composes run --managed") {
			t.Fatalf("help %q", h.out.String())
		}
	})

	t.Run("OwnPathOutsideTheDevFolderRefused", func(t *testing.T) {
		l := hostlayout.Current()
		tmp := t.TempDir()
		root := os.DirFS(tmp)
		code := func(err error) string {
			var r *hostlayout.Refusal
			if !errors.As(err, &r) {
				return "not a refusal: " + fmt.Sprint(err)
			}
			return r.Code
		}
		if err := devHostCheck(root, path.Join(l.LibDir, l.DaemonExe)); err != nil {
			t.Fatalf("the dev daemon in the dev folder: %v", err)
		}
		for name, exe := range map[string]string{
			"the daemon elsewhere":    filepath.Join(tmp, l.DaemonExe),
			"the home in the folder":  path.Join(l.LibDir, l.HomeExe),
			"another name in the dir": path.Join(l.LibDir, "ataniqd"),
		} {
			if got := code(devHostCheck(root, exe)); got != hostlayout.CodeOutsideTrustRoot {
				t.Fatalf("%s: %s", name, got)
			}
		}
		if got := code(devHostCheck(root, "/usr/lib/ataniq/ataniqd")); got != hostlayout.CodeProductionHost {
			t.Fatalf("the production folder: %s", got)
		}
		// The real host check reads the seams.
		exe, at := devOwnExe, devManagedRoot
		t.Cleanup(func() { devOwnExe, devManagedRoot = exe, at })
		devOwnExe = func() (string, error) { return filepath.Join(tmp, l.DaemonExe), nil }
		devManagedRoot = tmp
		if got := code(devManagedHost()); got != hostlayout.CodeOutsideTrustRoot {
			t.Fatalf("devManagedHost of a daemon outside the dev folder: %s", got)
		}
	})

	t.Run("ProductionKeyRefusedBeforeServe", func(t *testing.T) {
		d := newDevRun(t)
		d.pins("SHA256:"+strings.Repeat("B", 43), homegate.KeyID(runHomeKey))
		code := d.run([]string{"run", "--managed", "/etc/managed.json"})
		if code != leaddaemon.ExitConfig || !strings.Contains(d.err.String(), hostlayout.CodeProductionHost) || d.ran {
			t.Fatalf("exit %d, ran %v, stderr %q", code, d.ran, d.err.String())
		}
	})

	t.Run("ProductionSeatPinLeavesTheGateOff", func(t *testing.T) {
		d := newDevRun(t)
		d.pins(pinKeyID(t, runSeatPin))
		if code := d.run([]string{"run", "--managed", "/etc/managed.json"}); code != leaddaemon.ExitOK || !d.ran {
			t.Fatalf("exit %d, ran %v, stderr %q", code, d.ran, d.err.String())
		}
		log := d.c.text()
		if len(d.c.served) != 0 || !strings.Contains(log, "seat gate: off:") || !strings.Contains(log, hostlayout.CodeProductionHost) {
			t.Fatalf("gate served %d times\nlog:\n%s", len(d.c.served), log)
		}
	})

	t.Run("ProductionHostRefusedBeforeAnyRead", func(t *testing.T) {
		d := newDevRun(t)
		devManagedHost = func() error { return errors.New("a production marker is present") }
		code := d.run([]string{"run", "--managed", "/etc/managed.json"})
		if code != leaddaemon.ExitConfig || !strings.Contains(d.err.String(), "production-host") || d.ran || d.lookups != 0 {
			t.Fatalf("exit %d, ran %v, lookups %d, stderr %q", code, d.ran, d.lookups, d.err.String())
		}
		if strings.Contains(d.err.String(), "DEV LAUNCH MODE") {
			t.Fatal("the banner was written before the host was checked")
		}
	})

	t.Run("SunsetRefused", func(t *testing.T) {
		d := newDevRun(t)
		devManagedSunset = hostlayout.CheckSunset
		d.now = func() time.Time { return hostlayout.Sunset }
		code := d.run([]string{"run", "--managed", "/etc/managed.json"})
		if code != leaddaemon.ExitConfig || !strings.Contains(d.err.String(), "devlaunch-sunset") || d.ran || d.lookups != 0 {
			t.Fatalf("exit %d, ran %v, stderr %q", code, d.ran, d.err.String())
		}
	})

	t.Run("WaiverOffRefusedBeforeServe", func(t *testing.T) {
		d := newDevRun(t)
		d.loadActivation = func() activation.State { return activation.State{Status: activation.Off} }
		code := d.run([]string{"run", "--managed", "/etc/managed.json"})
		if code != leaddaemon.ExitConfig || !strings.Contains(d.err.String(), "devlaunch-waiver: off") || d.ran || d.lookups != 0 {
			t.Fatalf("exit %d, ran %v, stderr %q", code, d.ran, d.err.String())
		}
	})

	t.Run("BannerOnHelloAndStatus", func(t *testing.T) {
		d := newDevRun(t)
		var hello clientapi.HelloResult
		var status clientapi.StatusResult
		d.during = func(d *devRun, mc leaddaemon.ManagedConfig) {
			c, err := clientapi.Dial(context.Background(), filepath.Join(mc.RuntimeDir, clientapi.SocketName))
			if err != nil {
				t.Error(err)
				return
			}
			defer c.Close()
			hello, _ = c.Hello(context.Background())
			status, _ = c.Status(context.Background())
		}
		if code := d.run([]string{"run", "--managed", "/etc/managed.json"}); code != leaddaemon.ExitOK {
			t.Fatalf("exit %d, stderr %q", code, d.err.String())
		}
		want := devWaiverNow(t).Verified.Digest
		if hello.DevLaunch == nil || hello.DevLaunch.WaiverSHA256 != want || status.DevLaunch == nil || status.DevLaunch.WaiverSHA256 != want {
			t.Fatalf("hello %+v, status %+v", hello.DevLaunch, status.DevLaunch)
		}
	})

	t.Run("NotReadyLineNeverPrinted", func(t *testing.T) {
		d := newDevRun(t)
		if code := d.run([]string{"run", "--managed", "/etc/managed.json"}); code != leaddaemon.ExitOK {
			t.Fatalf("exit %d, stderr %q", code, d.err.String())
		}
		r := newManagedRig(t)
		r.run([]string{"run", "--managed", r.config})
		for _, out := range []string{d.err.String(), r.err.String()} {
			if strings.Contains(out, notReadyLine) || strings.Contains(out, "managed-not-ready") {
				t.Fatalf("stderr %q", out)
			}
		}
	})

}
