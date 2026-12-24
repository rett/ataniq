//go:build linux && ataniq_devlaunch

package main

// The recent part of the dev launch build's managed session (an optional part
// of managed_seam_linux.go). It is never in a release build. It makes the
// session's pane keep the last rows that scrolled off the lead's main screen,
// so that a viewer gets them with each snapshot.
//
// The rows are in the holder's memory only, never in a file, an event line or
// a journal line, and they end with the session: a new launch starts with
// none. The pane keeps no row of the alternate screen, so a lead that draws
// there has none. The part has no step after its prepare. A part that was not
// taken means only that there are no older rows to show: the lead, its screen
// and every check are the same without it.

import (
	"ataniq/internal/leadholder/session"
)

// managedRecentRows is how many rows the holder keeps of a managed lead's main
// screen. The pane bounds them in bytes too (sessionpane.DefaultRecentBytes).
// The number is provisional: the final one is decided at a sitting.
const managedRecentRows = 2000

// prepareRecent makes the session's pane keep managedRecentRows rows.
func prepareRecent(cfg *session.Config, _ partLaunch) (partSteps, error) {
	cfg.RecentRows = managedRecentRows
	return partSteps{}, nil
}
