//go:build linux

package launcher

import (
	"os"
	"strings"
	"testing"
)

// The dev removal kit (qualification/devlaunch/remove-kit.sh) rewrites the
// launcher's projects file without the line of the project it removes. This
// test holds its goldens, the file after the sample's alpha is removed and
// the file after the last project is removed, to this package's own reader,
// under the layout of the dev configuration kit's test.

const removeKitGoldenDir = "../../qualification/devlaunch/remove-kit-self-test/golden/"

func removeKitGoldenRead(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(removeKitGoldenDir + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestRemoveKitGolden(t *testing.T) {
	t.Run("AfterAlpha", func(t *testing.T) {
		lay := devKitGoldenLayout(t)
		after := removeKitGoldenRead(t, "projects.after")
		ps, err := parseProjects(after, lay)
		if err != nil {
			t.Fatalf("the golden projects file after the removal is refused: %v", err)
		}
		if len(ps) != 1 || ps["beta"] == nil {
			t.Fatalf("the projects are %v, want beta alone", ps)
		}
		var kept []string
		for _, l := range strings.SplitAfter(string(devKitGoldenRead(t, "projects")), "\n") {
			if l != "" && !strings.HasPrefix(l, "project=alpha ") {
				kept = append(kept, l)
			}
		}
		if want := strings.Join(kept, ""); string(after) != want {
			t.Errorf("the golden is %q, want the configuration kit's golden without alpha's line, %q", after, want)
		}
	})
	t.Run("AfterTheLastProject", func(t *testing.T) {
		lay := devKitGoldenLayout(t)
		ps, err := parseProjects(removeKitGoldenRead(t, "projects.after-last"), lay)
		if err != nil {
			t.Fatalf("the golden projects file after the last removal is refused: %v", err)
		}
		if len(ps) != 0 {
			t.Errorf("the projects are %v, want none", ps)
		}
	})
}
