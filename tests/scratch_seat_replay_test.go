package tests

import (
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/inject/versions"
)

// TestScratchSeatPrepareReplayScreensAreTheCanaryKits: the proof's place gets
// the two replay screens the canary run kit copies, those the plan names, and
// the fence accepts them in the version, the mode and the size they were
// recorded in. No lead of the proof draws them, so its config declares its own.
func TestScratchSeatPrepareReplayScreensAreTheCanaryKits(t *testing.T) {
	e := canaryStubKit(t)
	plan, code := e.run(t, canaryPrepareScript, "", e.prepareArgs(t, filepath.Join(e.dir, "set-up"), "--dry")...)
	if code != 0 {
		t.Fatalf("the canary kit's --dry: exit %d:\n%s", code, plan)
	}
	wantIdle, wantPasted, wantRecorded := replayPlan(t, plan)

	k := newScratchSeatKit(t)
	r := filepath.Join(k.dir, "proof")
	plan, code = k.run(t, nil, k.args("--dry", r, false)...)
	if code != 0 {
		t.Fatalf("--dry: exit %d:\n%s", code, plan)
	}
	idle, pasted, recorded := replayPlan(t, plan)
	if idle != wantIdle || pasted != wantPasted || recorded != wantRecorded {
		t.Errorf("the plan names %s and %s of %s, the canary kit's %s and %s of %s", idle, pasted, recorded, wantIdle, wantPasted, wantRecorded)
	}
	runtime, version, _ := strings.Cut(recorded, " ")
	entry, ok := versions.Lookup(runtime, version)
	if !ok {
		t.Fatalf("the plan names %s, which the table does not list", recorded)
	}

	if out, code := k.run(t, nil, k.args("--write", r, false)...); code != 0 {
		t.Fatalf("--write: exit %d:\n%s", code, out)
	}
	screens := filepath.Join(r, "conf/replay-screens")
	checkReplayFolder(t, screens, entry, idle, pasted)
	if err := checkReplayPair(runtime, version, "acceptEdits", 80, 24,
		loadReplayScreen(t, filepath.Join(screens, "1")), loadReplayScreen(t, filepath.Join(screens, "2"))); err != nil {
		t.Errorf("the fence would not submit on these screens: %v", err)
	}
}
