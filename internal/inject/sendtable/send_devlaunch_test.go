//go:build linux && ataniq_devlaunch

package sendtable

import (
	"testing"

	"ataniq/internal/hostlayout"
)

// TestSendTableDevLaunchBuild asks with the constant of the dev launch build,
// as Sendable does: a candidate row counts there, and so does a qualified row.
// make test-devlaunch runs it, because send_devlaunch.go names the tag.
func TestSendTableDevLaunchBuild(t *testing.T) {
	if hostlayout.Mode != "devlaunch" || !sendCandidates {
		t.Fatalf("layout mode %q, candidates count %v: want the dev launch build, which counts them", hostlayout.Mode, sendCandidates)
	}
	if err := sendable(sampleRows, candidateKey, sendCandidates); err != nil {
		t.Errorf("a candidate row is refused: %v", err)
	}
	if err := sendable(sampleRows, qualifiedKey, sendCandidates); err != nil {
		t.Errorf("a qualified row is refused: %v", err)
	}
}
