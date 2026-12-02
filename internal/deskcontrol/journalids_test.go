package deskcontrol

import (
	"errors"
	"testing"
)

// unsafeIDs are values the desk's own grammar takes (printable ASCII) that
// the control journal cannot encode as an identifier.
var unsafeIDs = map[string]string{"quote": `a"b`, "backslash": `a\b`}

func init() {
	// Every entry point that takes a target or a launch ID and can lead to a
	// journaled event refuses a quote or a backslash as malformed first,
	// before any event, hold or record: the journal would refuse the event
	// after the effect, and a refused event is not a refused request.
	n4("TargetsUseTheJournalGrammar", func(t *testing.T) {
		for name, bad := range unsafeIDs {
			tgt, launch := Target(bad), LaunchID(bad)
			t.Run("Brake/"+name, func(t *testing.T) {
				r := newRig(t)
				r.rows.set(deskP, tgt, "L1")
				conn := r.connect(deskP)
				ev, h := r.mark()
				_, err := r.d.Brake(deskP, conn, tgt)
				wantErr(t, err, ErrBadRequest)
				r.noneSince(ev, h)
			})
			t.Run("BrakeLaunchFromDirectory/"+name, func(t *testing.T) {
				// The launch the brake would journal comes from the
				// directory, not from the caller.
				r := newRig(t)
				r.rows.set(deskP, "a", launch)
				conn := r.connect(deskP)
				ev, h := r.mark()
				_, err := r.d.Brake(deskP, conn, "a")
				wantErr(t, err, ErrNoTarget)
				r.noneSince(ev, h)
			})
			t.Run("IssueView/"+name, func(t *testing.T) {
				r := newRig(t)
				r.rows.set(deskP, tgt, "L1")
				conn := r.connect(deskP)
				_, err := r.d.IssueView(deskP, conn, tgt)
				wantErr(t, err, ErrBadRequest)
			})
			t.Run("Request/"+name, func(t *testing.T) {
				r := newRig(t)
				r.rows.set(deskP, tgt, "L1")
				r.rows.set(deskP, "b", launch)
				conn := r.connect(deskP)
				ev, h := r.mark()
				for _, rf := range []TargetRef{ref(tgt, "L1"), ref("b", launch)} {
					_, err := r.d.Request(deskP, conn, WindowRequest{Targets: []TargetRef{rf}, Ops: []Op{OpStop}, Nonce: nonce})
					wantErr(t, err, ErrBadRequest)
				}
				r.noneSince(ev, h)
			})
			t.Run("RenewRequest/"+name, func(t *testing.T) {
				r := newRig(t)
				conn := r.connect(deskP)
				r.window(deskP, conn, ref("a", "L1"))
				ev, h := r.mark()
				for _, rf := range []TargetRef{ref(tgt, "L1"), ref("a", launch)} {
					_, err := r.d.RenewRequest(deskP, conn, RenewRequest{Nonce: nonce, Targets: []TargetRef{rf}})
					wantErr(t, err, ErrBadRequest)
				}
				r.noneSince(ev, h)
			})
			t.Run("StartRequest/"+name, func(t *testing.T) {
				r := newRig(t, manyRefusals)
				conn := r.connect(deskP)
				w := r.window(deskP, conn, ref("a", "L1"))
				ev, h := r.mark()
				for _, rf := range []TargetRef{ref(tgt, "L1"), ref("a", launch)} {
					wantErr(t, r.d.StartRequest(deskP, conn, w.Epoch, rf), ErrBadRequest)
				}
				r.noneSince(ev, h)
			})
			t.Run("Admit/"+name, func(t *testing.T) {
				r := newRig(t, manyRefusals)
				conn := r.connect(deskP)
				w := r.window(deskP, conn, ref("a", "L1"))
				for _, rf := range []TargetRef{ref(tgt, "L1"), ref("a", launch)} {
					if _, err := r.d.Admit(deskP, conn, areq("cmd-1", w.Epoch, rf, OpStop)); !errors.Is(err, ErrBadRequest) {
						t.Errorf("Admit %+v: %v", rf, err)
					}
				}
				if n := len(r.log.records()); n != 0 {
					t.Fatalf("%d records", n)
				}
			})
			t.Run("StartRebind/"+name, func(t *testing.T) {
				r := newRig(t)
				conn := r.connect(deskP)
				w := r.window(deskP, conn, ref("a", "L1"))
				adm := r.admitOK(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStart))
				ev, h := r.mark()
				wantErr(t, r.d.StartRebind(adm.Authorization, launch), ErrStartRebind)
				r.noneSince(ev, h)
				if st := r.d.State(deskP); st.Window == nil || st.Window.Targets[0] != ref("a", "L1") {
					t.Fatalf("the target was rebound: %+v", st.Window)
				}
			})
		}
	})
}
