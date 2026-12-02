//go:build linux

package main

import (
	"os"
	"strings"
	"testing"
)

// The dev configuration kit (qualification/devlaunch/prepare.sh) writes the
// daemon's managed configuration. This test holds its golden, the file the
// kit renders from the sample identities, to this package's own reader.

const devKitGoldenDir = "../../qualification/devlaunch/prepare-self-test/golden/"

// devKitGoldenName is the value of a name of the dev names file the kit takes
// every path from.
func devKitGoldenName(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("../../deploy/ai-host/names/dev.names")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == name {
			return f[1]
		}
	}
	t.Fatalf("dev.names has no %s", name)
	return ""
}

func TestDevKitGolden(t *testing.T) {
	t.Run("ManagedConfigDecodes", func(t *testing.T) {
		data, err := os.ReadFile(devKitGoldenDir + "full/managed.json")
		if err != nil {
			t.Fatal(err)
		}
		c, err := decodeManagedConfig(data)
		if err != nil {
			t.Fatalf("the golden managed.json is refused: %v", err)
		}
		if want := devKitGoldenName(t, "DAEMON_STATE"); c.StateDir != want {
			t.Errorf("StateDir = %q, want %q", c.StateDir, want)
		}
		if want := devKitGoldenName(t, "DAEMON_RUN"); c.RuntimeDir != want {
			t.Errorf("RuntimeDir = %q, want %q", c.RuntimeDir, want)
		}
		if c.SeatGate == nil || c.SeatGate.Origin != "https://seat.dev.invalid" {
			t.Errorf("SeatGate = %+v, want the sample's gate", c.SeatGate)
		}
		if c.Home.LogID == "" {
			t.Error("the golden has no log_id")
		}
		if c.DaemonUID == 0 || c.HomeUID == 0 || c.DaemonUID == c.HomeUID {
			t.Errorf("uids = %d and %d", c.DaemonUID, c.HomeUID)
		}
	})
}
