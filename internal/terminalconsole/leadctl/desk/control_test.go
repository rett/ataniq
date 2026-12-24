package desk

import (
	"strings"
	"testing"
)

// The line of an interrupt names the lead and its launch, and says that the
// lead keeps running. Without a window epoch or a launch there is no line, so
// the desk confirms nothing.
func TestInterruptLine(t *testing.T) {
	launch := "launch/12/" + strings.Repeat("a", 32)
	for _, tc := range []struct {
		name string
		sel  Selection
		want string
	}{
		{"window and launch", Selection{Role: "tools/lead", Launch: launch, Epoch: 7}, "Interrupt tools/lead (launch 12·aaaaaa)? It keeps running."},
		{"no coordinator count", Selection{Role: "tools/lead", Launch: launch, Epoch: 7, Count: -1}, "Interrupt tools/lead (launch 12·aaaaaa)? It keeps running."},
		{"no window", Selection{Role: "tools/lead", Launch: launch}, ""},
		{"no launch", Selection{Role: "tools/lead", Epoch: 7}, ""},
		{"not a launch ID", Selection{Role: "tools/lead", Launch: "launch/12", Epoch: 7}, ""},
	} {
		if got := (Confirmation{Selection: tc.sel, Op: "lead.interrupt"}).Line(); got != tc.want {
			t.Errorf("%s: line %q, want %q", tc.name, got, tc.want)
		}
	}
}
