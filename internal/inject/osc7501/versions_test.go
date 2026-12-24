package osc7501

import (
	"strings"
	"testing"

	"ataniq/internal/inject/versions"
)

// TestRecordedAppsAreTheTableApps: the reports the package was written from
// carry exactly the app names of the table in package versions (a report names
// an app, not a version, so the package has no version of its own): every
// entry's app was recorded, and every recorded app belongs to an entry. A line
// that only the run outside the table sent is no evidence for an entry; the
// app it names must still be one of the table's.
func TestRecordedAppsAreTheTableApps(t *testing.T) {
	recordedApps := map[string]bool{} // by any run
	tabledApps := map[string]bool{}   // by a run of a version in the table
	for _, r := range recorded(t) {
		if r.want.App == "" {
			continue
		}
		recordedApps[r.want.App] = true
		for _, run := range strings.Split(r.source, ",") {
			if run != untabledRun {
				tabledApps[r.want.App] = true
			}
		}
	}
	tableApps := map[string]bool{}
	for _, e := range versions.Tested() {
		tableApps[e.App] = true
		if !tabledApps[e.App] {
			t.Errorf("%s %s: the table says its reports carry app %q, and testdata/reports.txt has none from a run of a version in the table", e.Runtime, e.Version, e.App)
		}
	}
	for app := range recordedApps {
		if !tableApps[app] {
			t.Errorf("testdata/reports.txt has reports of app %q, which no table entry names", app)
		}
	}
}
