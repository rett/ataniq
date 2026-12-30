package osc7501

import (
	"strings"
	"testing"

	"ataniq/internal/inject/versions"
)

// TestRecordedAppsAreTheTableApps: the reports the package was written from
// carry exactly the app names of the table in package versions. A report names
// an app, not a version, so the package has no version of its own, but every run
// does: each entry's app was recorded by a run of that very version, and no run
// carries an app that the entry of its version does not name.
func TestRecordedAppsAreTheTableApps(t *testing.T) {
	recordedApps := map[[2]string]map[string]bool{}
	for _, r := range recorded(t) {
		for _, run := range strings.Split(r.source, ",") {
			of, ok := recordedRuns[run]
			if !ok {
				t.Fatalf("testdata/reports.txt names the run %q, which recordedRuns does not list", run)
			}
			e, ok := versions.Lookup(of[0], of[1])
			if !ok {
				t.Fatalf("the run %q is of %s %s, which is not in the table", run, of[0], of[1])
			}
			if r.want.App == "" {
				continue
			}
			if r.want.App != e.App {
				t.Errorf("the run %q reports app %q, the table says %q", run, r.want.App, e.App)
			}
			if recordedApps[of] == nil {
				recordedApps[of] = map[string]bool{}
			}
			recordedApps[of][r.want.App] = true
		}
	}
	for _, e := range versions.Tested() {
		if !recordedApps[[2]string{e.Runtime, e.Version}][e.App] {
			t.Errorf("%s %s: the table says its reports carry app %q, and testdata/reports.txt has none from a run of it", e.Runtime, e.Version, e.App)
		}
	}
}
