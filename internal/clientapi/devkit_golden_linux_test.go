//go:build linux

package clientapi

import (
	"os"
	"testing"
)

// The dev configuration kit (qualification/devlaunch/prepare.sh) writes the
// desk map. This test holds its golden, the file the kit renders from the
// sample identities, to this package's own reader.

const devKitGoldenDir = "../../qualification/devlaunch/prepare-self-test/golden/full/"

func TestDevKitGolden(t *testing.T) {
	t.Run("DeskMapParses", func(t *testing.T) {
		data, err := os.ReadFile(devKitGoldenDir + "desks")
		if err != nil {
			t.Fatal(err)
		}
		m, err := ParseDeskMap(data)
		if err != nil {
			t.Fatalf("the golden desk map is refused: %v", err)
		}
		if m.Len() != 1 {
			t.Fatalf("the golden has %d entries, want 1", m.Len())
		}
		e, ok := m.ByClientID("desk:owner")
		if !ok || e.Name != "owner" || e.Role != DeskRoleOwner || e.UID != 931 {
			t.Errorf("the entry is %+v (found %v), want the sample desk account as desk:owner", e, ok)
		}
	})
}
