package switcher

import (
	"strings"
	"testing"
)

// TestValidPath: the path rule both the builder and the switch use.
func TestValidPath(t *testing.T) {
	long := func(n int) string { return strings.Repeat("a", 128) + "/" + strings.Repeat("b", n) }
	for _, tc := range []struct {
		p    string
		want bool
	}{
		{"bin/ah-switch", true},
		{"etc/systemd/app@.service", true},
		{"share/a.b_c+d-e@f", true},
		{strings.Repeat("a", MaxName), true},
		{strings.Repeat("a", MaxName+1), false},
		{long(MaxPath - 129), true},
		{long(MaxPath - 128), false},
		{"", false},
		{".", false},
		{"..", false},
		{"a/../b", false},
		{"a/./b", false},
		{"/a", false},
		{"a/", false},
		{"a//b", false},
		{"a b", false},
		{"a\nb", false},
		{"a\\b", false},
		{"a\x1bb", false},
		{"café", false},
	} {
		if got := ValidPath(tc.p); got != tc.want {
			t.Errorf("ValidPath(%q) = %v, want %v", tc.p, got, tc.want)
		}
	}
}
