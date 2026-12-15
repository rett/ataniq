package rbjson

import (
	"strings"
	"testing"
)

func TestCommonTypes(t *testing.T) {
	label := strings.Repeat("a", 63)
	longestHost := strings.Repeat(label+".", 3) + strings.Repeat("a", 61)
	for _, tc := range []struct {
		name           string
		valid          func(string) bool
		accept, reject []string
	}{
		{"identifier", ValidIdentifier,
			[]string{"0", "a-", "gate-0", label + "0"},
			[]string{"", "-a", "A", "a_b", "é", label + "00"}},
		{"code", ValidCode,
			[]string{"ABC", "___", strings.Repeat("A", 40)},
			[]string{"AB", strings.Repeat("_", 41), "A-B", "ABC1", "aBC"}},
		{"decimal", ValidDecimal,
			[]string{"0", "000", "001.05", "999999999.123456789"},
			[]string{"", "1.", ".1", ".1234567890", "1.1234567890", "1234567890", "-1", "+0", "1e3", "１"}},
		{"time", ValidTime,
			[]string{"2024-02-29T00:00:00Z", "2026-12-31T23:59:59Z"},
			[]string{"2023-02-29T00:00:00Z", "2026-12-01T24:00:00Z", "2026-01-01T00:00Z",
				"2026-01-01T00:00:00+00:00", "2026-01-01T00:00:00z", "2026-01-01T00:00:00.1Z"}},
		{"hostname", ValidHostname,
			[]string{"a", "example.test", "0.api-2.example", longestHost},
			[]string{"", "*.example", "api.Test", ".a", "a.", "a..b", "-a.test", "a-.test",
				"a_b", "example.test:443", "127.0.0.1", "[::1]", "é.test", label + "0.test", longestHost + "a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, s := range tc.accept {
				if !tc.valid(s) {
					t.Errorf("refused %q", s)
				}
				if tc.valid(s + "\n") {
					t.Errorf("accepted trailing LF on %q", s)
				}
			}
			for _, s := range tc.reject {
				if tc.valid(s) {
					t.Errorf("accepted %q", s)
				}
			}
		})
	}
}
