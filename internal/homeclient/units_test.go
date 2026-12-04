package homeclient

import (
	"bytes"
	"testing"

	"ataniq/internal/assignment/launchrec"
)

func init() {
	// The inspector is given the record line of the launch it asks about:
	// the launcher's inspect verifies it before it answers (N2).
	hc("UnitInspectorGetsTheRecordLine", func(t *testing.T) {
		r, _, lines := homeWorld(t, 1, "alpha", "beta")
		v, err := launchrec.VerifyForStop(lines[1], launchrecExpect(r))
		if err != nil {
			t.Fatal(err)
		}
		c := r.serve()
		if err := c.LaunchCheck(bg); err != nil {
			t.Fatalf("LaunchCheck: %v", err)
		}
		r.units.mu.Lock()
		calls := append([]string(nil), r.units.calls...)
		got := append([][]byte(nil), r.units.lines...)
		r.units.mu.Unlock()
		if len(calls) != 2 || calls[0] != v.HolderUnit || calls[1] != v.WorkloadUnit {
			t.Fatalf("the inspector was asked %d times, or not for the holder and then the workload unit", len(calls))
		}
		if len(got) != 2 {
			t.Fatalf("the inspector recorded %d lines", len(got))
		}
		for i, line := range got {
			if !bytes.Equal(line, lines[1]) {
				t.Errorf("call %d was not given the record's line byte for byte", i)
			}
		}
		for _, in := range r.reg.inhibitions() {
			if in.Reason == InhibitUnitWithoutRecord {
				t.Fatalf("a unit-without-record inhibition was written: %+v", in)
			}
		}
		if o, why := r.reg.outcomeAt(1); o != "abandoned" || why != "never-sent" {
			t.Fatalf("outcome %q %q", o, why)
		}
	})
}
