package noaicheck

import (
	"os"
	"strings"
	"testing"
)

// The package doc says what the exit status is and that there are no
// waivers: its words and the status codes agree.
func TestDocSaysTheExitStatus(t *testing.T) {
	data, err := os.ReadFile("doc.go")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(strings.ReplaceAll(string(data), "//", "")), " ")
	if ExitClean != 0 || ExitAIFinding != 1 {
		t.Fatalf("exit statuses %d and %d", ExitClean, ExitAIFinding)
	}
	for _, want := range []string{
		"0 for a report with no finding (notes allowed), 1 for any finding, and 2 for a usage error",
		"There are no waivers",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the package doc lacks %q", want)
		}
	}
}
