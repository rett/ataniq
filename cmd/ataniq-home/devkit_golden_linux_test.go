//go:build linux

package main

import (
	"os"
	"strings"
	"testing"
)

// The dev configuration kit (qualification/devlaunch/prepare.sh) writes the
// home's configuration in two forms: the identity form, before the witness
// exists, and the full form. This test holds both goldens, the files the kit
// renders from the sample inputs, to this package's own reader.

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

func devKitGoldenRead(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(devKitGoldenDir + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestDevKitGolden(t *testing.T) {
	t.Run("EarlyConfigDecodes", func(t *testing.T) {
		data := devKitGoldenRead(t, "early/home-config.json")
		c, err := decodeConfig(data, identityPhase)
		if err != nil {
			t.Fatalf("the early golden is refused in the identity phase: %v", err)
		}
		if c.WitnessCert != "" || c.WitnessTLSPin != "" || c.WitnessPublicKey != "" {
			t.Errorf("the early golden holds a witness member: %+v", c)
		}
		if _, err := decodeConfig(data, fullPhase); err == nil {
			t.Error("the full phase takes the early golden")
		}
	})
	t.Run("FullConfigDecodes", func(t *testing.T) {
		c, err := decodeConfig(devKitGoldenRead(t, "full/home-config.json"), fullPhase)
		if err != nil {
			t.Fatalf("the full golden is refused in the full phase: %v", err)
		}
		root := devKitGoldenName(t, "HOME_ROOT")
		if want := root + "/state"; c.State != want {
			t.Errorf("State = %q, want %q", c.State, want)
		}
		if want := devKitGoldenName(t, "HOME_RECORDS") + "/binding.json"; c.Binding != want {
			t.Errorf("Binding = %q, want %q", c.Binding, want)
		}
		if c.Epoch != 2 {
			t.Errorf("Epoch = %d, want 2, the sample's slot epoch", c.Epoch)
		}
		if want := root + "/witness.pem"; c.WitnessCert != want {
			t.Errorf("WitnessCert = %q, want %q", c.WitnessCert, want)
		}
		if c.WitnessTLSPin == "" || c.WitnessPublicKey == "" {
			t.Errorf("the full golden lacks the witness pins: %+v", c)
		}
		if len(c.TrustSources) != 1 {
			t.Errorf("TrustSources = %v, want one prefix", c.TrustSources)
		}
	})
}
