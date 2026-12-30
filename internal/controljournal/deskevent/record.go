// Package deskevent is the adapter between the control desk and the control
// journal: it maps a desk event onto a journal record, gives the desk a sink
// that appends its events, and gives the desk the admission log that appends
// its `admitted` records. It holds no state, calls nothing but the journal,
// and starts nothing.
package deskevent

import (
	"fmt"

	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
)

// kinds maps each desk event word onto the journal's kind. The words are the
// same; the table is explicit so that a word the journal does not know is
// refused here, not passed through.
var kinds = map[deskcontrol.EventKind]controljournal.Kind{
	deskcontrol.EventRequested:     controljournal.KindRequested,
	deskcontrol.EventWithdrawn:     controljournal.KindWithdrawn,
	deskcontrol.EventDenied:        controljournal.KindDenied,
	deskcontrol.EventVoid:          controljournal.KindVoid,
	deskcontrol.EventOpened:        controljournal.KindOpened,
	deskcontrol.EventRenewed:       controljournal.KindRenewed,
	deskcontrol.EventClosed:        controljournal.KindClosed,
	deskcontrol.EventTargetDropped: controljournal.KindTargetDropped,
	deskcontrol.EventSecondConn:    controljournal.KindSecondConn,
	deskcontrol.EventRebound:       controljournal.KindRebound,
	deskcontrol.EventLocked:        controljournal.KindLocked,
	deskcontrol.EventUnlocked:      controljournal.KindUnlocked,
	deskcontrol.EventBrakeOff:      controljournal.KindBrakeOff,
	deskcontrol.EventBrake:         controljournal.KindBrake,
}

// Record maps one desk event onto a journal record: the kind word unchanged,
// desk_seq from Seq, the principal when there is one (a void for an unknown
// request has none), conn_hash as the desk hashes the connection (omitted for
// the zero ID; the ID itself is never written), and the request, epoch,
// target, launch and reason as the event has them. The event's time is not
// written: the journal stamps each record itself. An event of a kind that the
// journal does not know, or without its sequence number, is an error.
func Record(ev deskcontrol.Event) (controljournal.Record, error) {
	kind, ok := kinds[ev.Kind]
	if !ok {
		return controljournal.Record{}, fmt.Errorf("deskevent: unknown event kind %q", string(ev.Kind))
	}
	if ev.Seq == 0 {
		return controljournal.Record{}, fmt.Errorf("deskevent: the %s event has no sequence number", kind)
	}
	r := controljournal.Record{
		Kind:        kind,
		DeskSeq:     ev.Seq,
		Issuer:      ev.Principal.Issuer,
		ClientID:    ev.Principal.ClientID,
		RequestID:   string(ev.Request),
		WindowEpoch: ev.Epoch,
		Target:      ev.Target.JournalID(),
		LaunchID:    string(ev.Launch),
		Reason:      ev.Reason, Actor: ev.Actor,
		DecisionDigest: ev.Decision.DecisionDigest, AssertionDigest: ev.Decision.AssertionDigest, SeatKeyID: ev.Decision.SeatKeyID,
	}
	// The generic brake-off record has a reason field but no actor field.
	if ev.Kind == deskcontrol.EventBrakeOff && ev.Actor != "" {
		r.Reason, r.Actor = ev.Actor, ""
	}
	if a := ev.WindowRequest; a != nil {
		for _, ref := range a.Targets {
			r.Targets = append(r.Targets, controljournal.TargetLaunch{Target: ref.Target.JournalID(), LaunchID: string(ref.Launch)})
		}
		for _, op := range a.Ops {
			r.Ops = append(r.Ops, controljournal.Op(op))
		}
		r.IdleLimit, r.AbsoluteLimit, r.RequestTTL = a.IdleLimit, a.AbsoluteLimit, a.RequestTTL
		r.NonceDigest, r.ShortCodeDigest, r.CardDigest = a.NonceDigest, a.ShortCodeDigest, a.CardDigest
	}
	if !ev.Conn.IsZero() {
		r.ConnHash = deskcontrol.HashConn(ev.Conn)
	}
	return r, nil
}
