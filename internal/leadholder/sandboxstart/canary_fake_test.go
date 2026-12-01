//go:build linux && ataniq_canary

package sandboxstart

import (
	"os"
	"testing"

	"ataniq/internal/leadholder/canaryroot"
)

// canaryProject is the project of the canary world; it carries the reserved
// prefix, which the root check of canary mode needs, and canaryRole is its
// layout role, the project's lead.
const (
	canaryProject = "throwaway-one"
	canaryRole    = "throwaway-one-lead"
)

// newCanaryWorld builds the fake host of canary mode: the world of newWorld
// with the canary marker on its state root, the runtime folder of the canary
// role in place of the sample's, the inputs in canary mode for the throwaway
// project and its lead, and no record store, as the holder under --canary
// gives none. Its starts pass only through the waiver of assertion 10.
func newCanaryWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	if err := os.Remove(RuntimeFolder(w.run, sampleRole)); err != nil {
		t.Fatal(err)
	}
	mkdir(t, RuntimeFolder(w.run, canaryRole), 0o700)
	if err := canaryroot.WriteMarker(w.state, canaryProject); err != nil {
		t.Fatal(err)
	}
	w.in.Canary = true
	w.in.Project, w.in.LayoutRole = canaryProject, canaryRole
	w.opts = Options{}
	return w
}
