package noaicheck

import (
	"os"
	"strings"
	"testing"
)

// The package doc's waiver example is a line the check can waive: it parses
// as a waiver line and names a file under /etc or /usr, which root owns,
// never a home (a profile in a home that is not root's is never waived).
func TestDocWaiverExampleCanWaive(t *testing.T) {
	data, err := os.ReadFile("doc.go")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, line := range strings.Split(string(data), "\n") {
		text, ok := strings.CutPrefix(line, "//\t")
		if !ok {
			continue
		}
		f := strings.Fields(text)
		if len(f) != 3 || !isWaivableReason(f[0]) {
			continue
		}
		n++
		if !strings.HasPrefix(f[1], "/etc/") && !strings.HasPrefix(f[1], "/usr/") {
			t.Errorf("the example waives %s, a file root does not own", f[1])
		}
		hash := strings.Repeat("0", 64)
		if _, err := ParseWaivers([]byte(f[0] + " " + f[1] + " " + hash + "\n")); err != nil {
			t.Errorf("the example %q does not parse: %v", text, err)
		}
	}
	if n == 0 {
		t.Error("the package doc has no waiver example")
	}
}
