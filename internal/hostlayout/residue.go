package hostlayout

// DevResidue returns the dev build's configuration folder.
//
// It is the folder whose presence a release launcher refuses every start
// under (dev launch note 4.3): a host that holds it has been set up for a dev
// launch, and a release launcher must not start a managed unit there. In a
// dev build it equals Current().ConfigDir.
//
// This file holds the one dev path literal of the untagged files of the
// package; the release layout test allows exactly this file.
func DevResidue() string { return "/etc/ataniq-devlaunch" }
