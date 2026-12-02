package homeclient

import "testing"

func TestSystemClock(t *testing.T) {
	a := SystemClock{}.BoottimeNS()
	b := SystemClock{}.BoottimeNS()
	if a == 0 || b < a {
		t.Fatalf("CLOCK_BOOTTIME read %d then %d", a, b)
	}
}
