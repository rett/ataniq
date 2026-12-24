package hostlayout

import (
	"errors"
	"path"
	"reflect"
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
		{l.RenderEgressUnit, l.RenderEgressSocketUnit},
	} {
		stem, ok := strings.CutSuffix(pair.service, ".service")
		if !ok || pair.socket != stem+".socket" {
			t.Errorf("service %q and socket %q do not pair", pair.service, pair.socket)
		}
	}
}

// The render gate group is a group of its own in both layouts: never an
// account's name (and so never an account's own primary group) nor another
// access group, so membership in it grants the broker's socket and nothing
// else.
func TestHostLayoutRenderGateGroup(t *testing.T) {
	l := Current()
	if l.RenderGateGroup == "" {
		t.Fatal("RenderGateGroup is empty")
	}
	for name, v := range stringFields(l) {
		if name == "RenderGateGroup" {
			continue
		}
		if !strings.HasSuffix(name, "User") && !strings.HasSuffix(name, "UserPrefix") && !strings.HasSuffix(name, "Group") {
			continue
		}
		if v == l.RenderGateGroup || (strings.HasSuffix(name, "UserPrefix") && strings.HasPrefix(l.RenderGateGroup, v)) {
			t.Errorf("RenderGateGroup %q clashes with %s %q", l.RenderGateGroup, name, v)
		}
	}
}

// The render units name their state folders by StateDirectory=, which takes a
// folder's name under /var/lib, so both folders lie directly in /var/lib.
func TestHostLayoutRenderStateInVarLib(t *testing.T) {
	l := Current()
	for name, v := range map[string]string{"RenderStateDir": l.RenderStateDir, "RenderWitnessStateDir": l.RenderWitnessStateDir} {
		if path.Dir(v) != "/var/lib" || path.Base(v) == "lib" {
			t.Errorf("%s %q is not a folder directly in /var/lib", name, v)
		}
	}
}

// The render broker's operator socket has a run folder of its own in both
// layouts: directly in /run (the base tmpfiles.d file makes it, root's
// alone), apart from every other path of the layout, so that no other
// account's folder holds it and it holds nothing else. Its socket unit is
// the render unit's stem and "-operator.socket": it is no unit of the same
// name as a service, so it names its service by Service=.
func TestHostLayoutRenderOperatorSocket(t *testing.T) {
	l := Current()
	if path.Dir(l.RenderOperatorSocketDir) != "/run" || path.Clean(l.RenderOperatorSocketDir) != l.RenderOperatorSocketDir {
		t.Errorf("RenderOperatorSocketDir %q is not a clean folder directly in /run", l.RenderOperatorSocketDir)
	}
	for name, v := range stringFields(l) {
		if name == "RenderOperatorSocketDir" || !strings.HasPrefix(v, "/") {
			continue
		}
		if v == l.RenderOperatorSocketDir || strings.HasPrefix(v, l.RenderOperatorSocketDir+"/") || strings.HasPrefix(l.RenderOperatorSocketDir, v+"/") {
			t.Errorf("RenderOperatorSocketDir %q and %s %q are equal or one is below the other", l.RenderOperatorSocketDir, name, v)
		}
	}
	stem, ok := strings.CutSuffix(l.RenderUnit, ".service")
	if !ok || l.RenderOperatorSocketUnit != stem+"-operator.socket" {
		t.Errorf("RenderOperatorSocketUnit %q is not the stem of %q and -operator.socket", l.RenderOperatorSocketUnit, l.RenderUnit)
	}
	for name, v := range unitFields(l) {
		if name != "RenderOperatorSocketUnit" && v == l.RenderOperatorSocketUnit {
			t.Errorf("RenderOperatorSocketUnit %q is also %s", v, name)
		}
	}
}

// Each name of the anchor relay and of the egress proxy is set, and no other
// field has the same value.
func TestAnchorRelayLayout(t *testing.T) {
	l := Current()
	values := reflect.ValueOf(l)
	for _, name := range []string{"RenderAnchorRelayUser", "RenderAnchorRelayUnit", "RenderAnchorRelaySocketDir", "RenderAnchorPinsPath",
		"RenderEgressUser", "RenderEgressUnit", "RenderEgressSocketUnit"} {
		value := values.FieldByName(name).String()
		if value == "" {
			t.Errorf("missing %s", name)
		}
		for i := 0; i < values.NumField(); i++ {
			field := values.Type().Field(i).Name
			if field != name && values.Field(i).String() == value {
				t.Errorf("%s and %s share %q", name, field, value)
			}
		}
	}
}
