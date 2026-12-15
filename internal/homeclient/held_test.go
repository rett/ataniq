package homeclient

import (
	"errors"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/homegate"
)

func TestHeldLedger(t *testing.T) {
	r, _, _ := homeWorld(t, 0)
	c := r.start()
	calls := 0
	use := func(homegate.LedgerHead, map[assignment.Key]assignment.Row) error { calls++; return nil }
	if err := c.WithHeldLedger(use); !errors.Is(err, ErrServeCheck) {
		t.Fatalf("before serve check: %v", err)
	}
	if err := c.ServeCheck(bg); err != nil {
		t.Fatal(err)
	}
	if err := c.WithHeldLedger(use); !errors.Is(err, ErrRegistryBehind) {
		t.Fatalf("before catch-up: %v", err)
	}
	if err := c.LaunchCheck(bg); err != nil {
		t.Fatal(err)
	}
	dials := r.dialCount()
	if err := c.WithHeldLedger(use); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func()
		want   error
	}{
		{"duplicate key", func() { row := goodRow(t, leadKey("sample")); c.snap.Rows = []homegate.SnapshotRow{row, row} }, ErrRowMissing},
		{"activation mismatch", func() { c.activation = LocalActivation{State: ActivationValid, Digest: "other"} }, ErrActivationMiss},
		{"activation", func() { c.activation = LocalActivation{} }, ErrActivationOff},
		{"pending", func() { c.pending = &pendingBind{seq: 1} }, ErrLaunchPending},
		{"witness", func() { c.viewOK = false }, ErrWitnessStale},
		{"undecodable row", func() { c.snap.Rows = []homegate.SnapshotRow{{}} }, ErrRowMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c.mu.Lock()
			act, pending, ok, rows := c.activation, c.pending, c.viewOK, c.snap.Rows
			tc.change()
			c.mu.Unlock()
			err := c.WithHeldLedger(use)
			c.mu.Lock()
			c.activation, c.pending, c.viewOK, c.snap.Rows = act, pending, ok, rows
			c.mu.Unlock()
			if !errors.Is(err, tc.want) {
				t.Fatalf("gate: %v", err)
			}
		})
	}
	if calls != 1 || r.dialCount() != dials {
		t.Fatalf("uses %d, dials %d to %d", calls, dials, r.dialCount())
	}
}
