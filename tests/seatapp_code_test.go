package tests

import (
	"strings"
	"testing"

	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/seatapp"
)

// TestSeatListCodeIsTheWires: the seat app may import only the standard library,
// so it has its own copy of the form of a control card's short code. The same
// samples go through both: a code the wire takes is listed as it is, and any
// other is not listed.
func TestSeatListCodeIsTheWires(t *testing.T) {
	const good = "K7Q-4MZ"
	samples := []string{"", "-", "---", "-------", good, "000-000", "999-ZZZ", "K7Q4MZ", "K7Q-4M", "K7Q-4MZ9", "K7Q--4MZ", "K7-Q4MZ", "K7Q4-MZ",
		"K7Q 4MZ", " " + good, good + " ", good + "\n", strings.ToLower(good), good + good, "K7Q-4M\u00c9", "K7\u00c9-4M", "\u00c9\u00c9\u00c9-"}
	first := len(samples)
	// Each byte in each place of a code.
	for i := range len(good) {
		for c := range 256 {
			samples = append(samples, good[:i]+string([]byte{byte(c)})+good[i+1:])
		}
	}
	taken := 0
	for n, s := range samples {
		want := ""
		if ownerwire.ValidControlCode(s) {
			want = s
			if n >= first {
				taken++
			}
		}
		if got := seatapp.ListCode(s); got != want {
			t.Errorf("the list shows %q for %q, and the wire takes that code: %t", got, s, want != "")
		}
	}
	// Each character of the alphabet in six places, and the dash in the seventh.
	if want := 6*len(ownerwire.ControlCodeAlphabet) + 1; taken != want {
		t.Errorf("the wire takes %d of the codes of one changed byte, want %d", taken, want)
	}
}
