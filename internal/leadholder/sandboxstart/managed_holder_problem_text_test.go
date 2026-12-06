//go:build linux

package sandboxstart

import (
	"strings"
	"testing"
)

// The problems of a judgement end the text of a refusal, cut to a bound, and
// none leaves the text as it was.
func TestProblemText(t *testing.T) {
	if got := problemText(nil); got != "" {
		t.Errorf("no problems: %q", got)
	}
	got := problemText([]string{"assertion 4 (provider-resolves): not checked: x", "assertion 7 (bind-walk): failed: y"})
	want := "; assertion 4 (provider-resolves): not checked: x; assertion 7 (bind-walk): failed: y"
	if got != want {
		t.Errorf("two problems: %q, want %q", got, want)
	}
	if got := problemText([]string{strings.Repeat("z", 5000)}); len(got) != maxProblemText {
		t.Errorf("a long problem is %d bytes, want %d", len(got), maxProblemText)
	}
}
