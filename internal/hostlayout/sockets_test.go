package hostlayout

import (
	"errors"
	"path"
	"strings"
	"testing"
)

// TestSockets holds the desk and broker socket paths to the build's table. The
// file has no build constraint, so it runs in the release build and in the dev
// build alike.
func TestSockets(t *testing.T) {
	const inst = "0123456789abcdef"

	t.Run("DeskSocketUnderInstanceRun", func(t *testing.T) {
		l := Current()
		got, err := l.DeskSocket(inst)
		if err != nil {
			t.Fatal(err)
		}
		if want := l.InstanceRun + "/" + inst + "/desk/desk.sock"; got != want {
			t.Fatalf("DeskSocket = %q, want %q", got, want)
		}
		switch Mode {
		case "release":
			if got != "/run/ataniq/"+inst+"/desk/desk.sock" {
				t.Fatalf("release DeskSocket = %q", got)
			}
		case "devlaunch":
			if strings.HasPrefix(got, production.InstanceRun+"/") {
				t.Fatalf("dev DeskSocket = %q is under the production run folder", got)
			}
		default:
			t.Fatalf("unknown layout mode %q", Mode)
		}
		if path.Clean(got) != got || !path.IsAbs(got) {
			t.Fatalf("DeskSocket = %q is not clean and absolute", got)
		}
	})

	t.Run("AdminAndDeskShareTheInstanceFolder", func(t *testing.T) {
		l := Current()
		desk, err := l.DeskSocket(inst)
		if err != nil {
			t.Fatal(err)
		}
		admin, err := l.AdminSocket(inst)
		if err != nil {
			t.Fatal(err)
		}
		if path.Dir(admin) != path.Dir(path.Dir(desk)) || path.Dir(admin) != l.InstanceRun+"/"+inst {
			t.Fatalf("admin %q and desk %q are not in one instance folder", admin, desk)
		}
		other, err := l.DeskSocket("fedcba9876543210")
		if err != nil || other == desk {
			t.Fatalf("another instance: %q, %v", other, err)
		}
	})

	t.Run("BrokerSocketInLauncherSock", func(t *testing.T) {
		l := Current()
		got := l.BrokerSocket()
		if path.Dir(got) != l.LauncherSock || path.Base(got) != "broker.sock" {
			t.Fatalf("BrokerSocket = %q, not broker.sock in %q", got, l.LauncherSock)
		}
		switch Mode {
		case "release":
			if got != "/run/ataniq-launcher-sock/broker.sock" {
				t.Fatalf("release BrokerSocket = %q", got)
			}
		case "devlaunch":
			if path.Dir(got) == production.LauncherSock {
				t.Fatalf("dev BrokerSocket = %q is the production one", got)
			}
		}
	})

	t.Run("BadInstanceRefused", func(t *testing.T) {
		for _, bad := range []string{
			"", "0123456789abcde", "0123456789abcdef0", "0123456789ABCDEF",
			"01234567/9abcdef", "..", "../0123456789abc", "0123456789abcde\n",
		} {
			got, err := Current().DeskSocket(bad)
			if !errors.Is(err, ErrInvalid) || got != "" {
				t.Errorf("DeskSocket(%q) = %q, %v; want ErrInvalid", bad, got, err)
			}
		}
	})
}

// Systemd pairs each socket with the service of the same name in both layouts.
func TestHostLayoutSocketUnits(t *testing.T) {
	l := Current()
	for _, pair := range []struct{ service, socket string }{
		{l.LauncherUnit, l.LauncherSocket},
		{l.RenderUnit, l.RenderSocketUnit},
		{l.RenderWitnessUnit, l.RenderWitnessSocketUnit},
	} {
		stem, ok := strings.CutSuffix(pair.service, ".service")
		if !ok || pair.socket != stem+".socket" {
			t.Errorf("service %q and socket %q do not pair", pair.service, pair.socket)
		}
	}
}
