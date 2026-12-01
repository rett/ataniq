package leaddaemon

import (
	"slices"
	"testing"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/deskcontrol"
)

// The tests of a card's binding to what its decision commits: what the card
// shows is what the desk installs, at the window, the lock and the epoch the
// card was raised under, and nothing a caller holds can change it after.

func init() {
	// A raise takes the card's values from the desk's own pending request,
	// never from the copy it is handed: a copy with fewer operations or
	// targets than the request shows on the card what the desk will
	// install.
	cgCase("RaiseTakesTheDesksRequest", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		conn, _ := r.connect(cgOwner)
		info, err := r.desk.Request(cgOwner, conn, deskcontrol.WindowRequest{
			Targets: []deskcontrol.TargetRef{{Target: "tools", Launch: "L1"}, {Target: "web", Launch: "L2"}},
			Ops:     []deskcontrol.Op{deskcontrol.OpStop, deskcontrol.OpStart}, Nonce: cgNonce})
		if err != nil {
			t.Fatal(err)
		}
		narrow := info
		narrow.Ops = []deskcontrol.Op{deskcontrol.OpStop}
		narrow.Targets = info.Targets[:1]
		ref, err := r.svc.RaiseRequest(narrow)
		if err != nil {
			t.Fatal(err)
		}
		shown, code := r.show(ref.ID)
		if code != "" {
			t.Fatal(code)
		}
		card, err := controlcard.Decode(shown.Card)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(card.Window.Ops, []string{"stop", "start"}) || len(card.Window.Targets) != 2 {
			t.Fatalf("the card shows %q over %d targets; the request asks for %q over %d", card.Window.Ops, len(card.Window.Targets), info.Ops, len(info.Targets))
		}
		if out, code := r.decideCard(ref.ID, "approve"); code != "" || out.State != "approved" {
			t.Fatalf("approve: %+v %s", out, code)
		}
		w := r.desk.State(cgOwner).Window
		if w == nil || !slices.Equal(w.Ops, info.Ops) || len(w.Targets) != 2 {
			t.Fatalf("the window %+v", w)
		}
	})
}
