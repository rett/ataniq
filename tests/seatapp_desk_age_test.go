package tests

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The Now page and both documents say how old a desk request on it can be. The
// number is the sum of two memories, that of the app and that of the seat's link,
// which no one package knows.
func TestSeatDeskRequestAge(t *testing.T) {
	read := func(path string) string {
		b, err := os.ReadFile(filepath.Join(root(t), path))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(strings.Fields(string(b)), " ")
	}
	sum := 0
	for _, path := range []string{"internal/seatapp/controlseat.go", "internal/seatlink/control.go"} {
		m := regexp.MustCompile(`\bcontrolFresh = (\d+) \* time\.Second\b`).FindAllStringSubmatch(read(path), -1)
		if len(m) != 1 {
			t.Fatalf("%s: %d values of controlFresh in seconds, want 1", path, len(m))
		}
		n, _ := strconv.Atoi(m[0][1])
		sum += n
	}
	for path, want := range map[string]string{
		"internal/seatapp/templates/cards.html": "Read at most about %d seconds before this page was made.",
		"docs/seat-gate.md":                     "is at most about %d seconds old: the seat's link to the gate keeps",
		"docs/design/seat-gate.md":              "a control request on the page is at most about %d seconds old.",
	} {
		if want = fmt.Sprintf(want, sum); !strings.Contains(read(path), want) {
			t.Errorf("%s does not say %q", path, want)
		}
	}
}
