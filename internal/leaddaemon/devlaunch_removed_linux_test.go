//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"ataniq/internal/homegate"
)

// markSampleRemoved takes the sample's inputs file away, as the remove kit
// does, writes its mark and reloads the set, which must then hold the project.
func markSampleRemoved(t *testing.T, x *mrRun, m *managedDaemon) {
	t.Helper()
	dir := filepath.Join(x.cfg.inputsRule.Root, x.cfg.SandboxInputs, "sample")
	if err := os.Remove(filepath.Join(dir, "lead.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lead.removed"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m.removed.reload("sample")
	if !m.removed.has("sample") {
		t.Fatalf("the mark was not read\nlog:\n%s", x.log)
	}
}

func TestDefineClearsRemovedMark(t *testing.T) {
	x, m := defineFixture(t)
	raw := sampleInputs(t)
	markSampleRemoved(t, x, m)
	// A define that did not read the inputs file proves nothing.
	for _, c := range [][2]string{{"No/Name", "key-refused"}, {"scratch-sample", "key-refused"}, {"sample", "inputs-rule"}} {
		refuseDefine(t, x, m, c[0], c[1])
		if !m.removed.has("sample") {
			t.Fatalf("a define of %s refused with %s cleared the mark", c[0], c[1])
		}
	}
	// One that read it does, though it is refused after the read.
	provisionDefineProject(t, x, "sample", raw)
	if err := os.Remove(filepath.Join(x.cfg.inputsRule.Root, x.cfg.SandboxInputs, "sample", "lead.provisioned")); err != nil {
		t.Fatal(err)
	}
	refuseDefine(t, x, m, "sample", "stamp-absent")
	if m.removed.has("sample") {
		t.Fatal("a define that read the inputs file kept the mark")
	}
	markSampleRemoved(t, x, m)
	provisionDefineProject(t, x, "sample", raw)
	if err := m.home.LaunchCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	defineSample(t, m, "defined")
	if m.removed.has("sample") {
		t.Fatal("a define kept the mark")
	}
	// The old mark is still in the folder and names nothing any more.
	if m.removed.reload("sample"); m.removed.has("sample") {
		t.Fatal("the mark of a project defined again counts")
	}
}

// The planner of the composed daemon reads the inputs file through the set.
// Only this build plans, so only it can show that.
func TestPlannerReadClearsRemovedMark(t *testing.T) {
	r := newControlRig(t)
	x := newMRRun(t, r)
	raw := provisionSample(t, x)
	f := newStartHarness(t, x)
	x.home.rows = []homegate.SnapshotRow{mrRow(t, r, "sample")}
	f.compose(t)
	defineSample(t, f.m, "defined")
	f.openWindow(t, "sample")
	markSampleRemoved(t, x, f.m)
	if reply := f.request(); reply.OK || !f.m.removed.has("sample") {
		t.Fatalf("a start card without an inputs file: %+v, marked %t", reply, f.m.removed.has("sample"))
	}
	provisionDefineProject(t, x, "sample", raw)
	f.card()
	if f.m.removed.has("sample") {
		t.Fatal("the planner's read kept the mark")
	}
}
