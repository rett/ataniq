package switcher

import (
	"strings"
	"testing"
)

// TestValidPath: the path rule both the builder and the switch use.
func TestValidPath(t *testing.T) {
	a, b, c := strings.Repeat("a", MaxName), strings.Repeat("b", 53), strings.Repeat("c", 100)
	for _, tc := range []struct {
		p    string
		want bool
	}{
		{"bin/ah-switch", true},
		{"etc/systemd/app@.service", true},
		{"share/a.b_c+d-e@f", true},
		// A name is at most MaxName bytes, the name field of a USTAR
		// header.
		{a, true},
		{a + "a", false},
		{a + "/x", true},
		{a + "a/x", false},
		{a + "/" + c, true},
		// 255 bytes, split after 154; 256 bytes.
		{a + "/" + b + "/" + c, true},
		{a + "/" + b + "/" + c + "c", false},
		// Under 255 bytes, but no slash leaves at most 155 bytes before it
		// and at most 100 after it.
		{strings.Repeat(strings.Repeat("n", 60)+"/", 3) + strings.Repeat("n", 60), false},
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

// TestWithinDepth: a folder of at most MaxDepth names, a file of one more.
func TestWithinDepth(t *testing.T) {
	deep := func(n int) string { return strings.TrimSuffix(strings.Repeat("d/", n), "/") }
	for _, tc := range []struct {
		p      string
		folder bool
		want   bool
	}{
		{deep(MaxDepth), true, true},
		{deep(MaxDepth + 1), true, false},
		{deep(MaxDepth + 1), false, true},
		{deep(MaxDepth + 2), false, false},
	} {
		if got := WithinDepth(tc.p, tc.folder); got != tc.want {
			t.Errorf("WithinDepth(%q, %v) = %v, want %v", tc.p, tc.folder, got, tc.want)
		}
	}
}
