package localagent

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// written is the digest of all that the present revision writes for one agent.
const written = "7c9ce99bb233b542413a07573537b178ca2cafdd29ee2185d3ac509fe133151c"

// An agent of an older Ataniq is brought up to date only when its revision is
// lower. So what is written may not change without a new revision.
func TestRevision(t *testing.T) {
	s := &Store{
		home: "/home/user", rawHome: "/home/user", state: "/home/user/.local/state/ataniq/local",
		runtime: "/run/user/1000/ataniq", config: "/home/user/.config/ataniq",
		client: theClient(), pin: pin{pinVersion, pinSHA256},
	}
	var all strings.Builder
	for _, git := range []bool{false, true} {
		_, r, _, err := s.compose("notes", "/home/user/notes", git, Tools{Bwrap: "/usr/bin/bwrap", Probe: "/usr/lib/ataniq/ataniq-probe"})
		if err != nil {
			t.Fatal(err)
		}
		all.WriteString(r.ClientSHA256 + " " + r.ProfileDigest + "\n")
		for _, rel := range slices.Sorted(maps.Keys(r.Files)) {
			all.WriteString(rel + " " + r.Files[rel][0] + "\n")
		}
	}
	if got := sum([]byte(all.String())); got != written {
		t.Errorf("Ataniq writes other files for an agent than revision %d did. If a release has that revision, raise it by one. Then set written to %s. The parts:\n%s", revision, got, all.String())
	}
}
