package leaddaemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/clientapi"
)

func TestManagedControlStatus(t *testing.T) {
	const ready = "managed-controls journal=ready desk=ready admin=ready seat_gate=ready"
	for _, tc := range []struct {
		name, want string
	}{
		{"ready", ready},
		{"missing pin", "managed-controls journal=degraded desk=degraded admin=degraded seat_gate=degraded"},
		{"desk lookup failed", "managed-controls journal=ready desk=degraded admin=degraded seat_gate=degraded"},
		{"disabled", "managed-controls journal=ready desk=ready admin=disabled seat_gate=disabled"},
		{"no seat", "managed-controls journal=ready desk=ready admin=degraded seat_gate=disabled"},
		{"no pins", "managed-controls journal=ready desk=ready admin=ready seat_gate=degraded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newMRRun(t, newMRRig(t))
			switch tc.name {
			case "missing pin":
				if err := os.Remove(filepath.Join(x.cfg.StateDir, controlPin)); err != nil {
					t.Fatal(err)
				}
			case "desk lookup failed":
				x.cfg.DeskOff = "private diagnostic"
			case "disabled":
				x.cfg.AdminSocket = ""
				x.cfg.Seat = nil
			case "no seat":
				x.cfg.Seat = nil
			case "no pins":
				x.cfg.ReadSeatPins = func(string) ([]string, error) { return nil, nil }
			}
			m := tryComposeDeskFixture(t, x)
			h := handler{reg: m.reg, controls: m.controls}
			res, err := h.Status(context.Background())
			if err != nil || res.ManagedControls == nil {
				t.Fatalf("status: %+v %v", res, err)
			}
			var out strings.Builder
			writeStatus(&out, "test", res)
			if !strings.HasSuffix(out.String(), "\n"+tc.want+"\n") {
				t.Fatal(out.String())
			}
			data, err := json.Marshal(res)
			var got clientapi.StatusResult
			if err != nil || json.Unmarshal(data, &got) != nil || got.ManagedControls == nil || controlLine(*got.ManagedControls) != tc.want || strings.Contains(string(data), "private diagnostic") {
				t.Fatalf("status: %s %v", data, err)
			}
			h.controls = nil
			ordinary, err := h.Status(context.Background())
			if err != nil || ordinary.ManagedControls != nil {
				t.Fatal("ordinary status acquired controls")
			}
			if tc.name != "ready" {
				return
			}
			m.journal.mu.Lock()
			busy := m.controls()
			m.journal.mu.Unlock()
			if busy.Journal != "unknown" || busy.Desk != "unknown" {
				t.Fatal(busy)
			}
			x.gate.l.onStop()
			if m.controls().SeatGate != "degraded" || res.ManagedControls.SeatGate != "ready" {
				t.Fatal("stopped gate or stale snapshot")
			}
			m.journal.Break()
			if c := m.controls(); c.Journal != "degraded" || c.Desk != "degraded" || c.Admin != "degraded" {
				t.Fatal(c)
			}
		})
	}
}
