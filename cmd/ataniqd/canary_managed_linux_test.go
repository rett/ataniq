//go:build linux && ataniq_canary

package main

import (
	"testing"

	"ataniq/internal/leadholder/canaryroot"
)

// TestManagedMarkerNames: the untagged names of the two root markers, which
// the managed config's check refuses in a state folder, are the names the
// canary root package writes. That package is canary-tagged, so the untagged
// file cannot use its constants; this test holds the copies equal.
func TestManagedMarkerNames(t *testing.T) {
	if managedCanaryMarkerName != canaryroot.MarkerName {
		t.Errorf("managedCanaryMarkerName %q, canaryroot.MarkerName %q", managedCanaryMarkerName, canaryroot.MarkerName)
	}
	if managedScratchMarkerName != canaryroot.ScratchMarkerName {
		t.Errorf("managedScratchMarkerName %q, canaryroot.ScratchMarkerName %q", managedScratchMarkerName, canaryroot.ScratchMarkerName)
	}
}
