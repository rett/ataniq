//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"testing"
	"time"

	"ataniq/internal/controljournal"
)

// Exercise the boot waiver through the desk connection and the deciding seat.
// The fake waiver expires inside the lifetime of both the window and the card.
func TestDevDeskWaiverExpiry(t *testing.T) {
	for _, stage := range []string{"request", "approval", "start"} {
		t.Run(stage, func(t *testing.T) {
			f := newStartFixture(t)
			f.m.starter.Expiry = NewDevExpiry(f.clock.Now().Add(time.Second), f.clock.Now, nil)
			switch stage {
			case "request":
				f.clock.Advance(time.Second)
				reply := f.request()
				if reply.Error == nil || reply.Error.Code != AdminDevWaiverExpired || len(f.seat.pendingIDs()) != 0 {
					t.Fatalf("request at expiry: result %s, error %+v", reply.Result, reply.Error)
				}
			case "approval":
				card := f.card()
				f.clock.Advance(time.Second)
				if _, code := f.seat.decideCard(card, "approve"); code != "approval-void" {
					t.Fatalf("approval at expiry: %q", code)
				}
				if f.start(card, "expired").OK {
					t.Fatal("void card authorized a start")
				}
			case "start":
				card := f.card()
				f.approve(card)
				f.clock.Advance(time.Second)
				reply := f.start(card, "expired")
				if reply.Error == nil || reply.Error.Code != AdminDevWaiverExpired {
					t.Fatalf("start at expiry: result %s, error %+v", reply.Result, reply.Error)
				}
			}
			if _, admitted := f.m.journal.Lookup(controljournal.Principal(f.x.r.owner()), "expired"); admitted || len(f.home.calls) != 0 {
				t.Fatal("expiry allowed a new admission or bind")
			}
		})
	}
}
