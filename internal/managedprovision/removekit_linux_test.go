//go:build linux

package managedprovision

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// The remove kit (qualification/devlaunch/remove-kit.sh) writes the mark this
// package reads and names the file itself. This test holds the two to one name
// and one form. It compares whole lines, so that no comment and no longer name
// can satisfy it.
func TestRemoveKitMarkName(t *testing.T) {
	raw, err := os.ReadFile("../../qualification/devlaunch/remove-kit.sh")
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, line := range strings.Split(string(raw), "\n") {
		count[line]++
	}
	const word, record = "lead.remove", "lead.removing"
	for _, line := range []string{
		"  D_DIR=$L_SANDBOX_INPUTS/$A_PROJECT",
		"  D_WORD=$D_DIR/" + word,
		"  D_RECORD=$D_DIR/" + record,
		"  D_MARK=$D_DIR/" + removedName,
		`    mark) write_new "$D_MARK" 022 '' ;;`, // empty, mode 0644
	} {
		if count[line] != 1 {
			t.Errorf("the kit has the line %q %d times, want once", line, count[line])
		}
	}
	// The kit's two other files are none of this package's.
	names := []string{fileName, lockName, stampName, sourcesName, removedName}
	for _, name := range []string{word, record} {
		if slices.Contains(names, name) {
			t.Errorf("the kit's %s is a name of this package", name)
		}
	}
}
