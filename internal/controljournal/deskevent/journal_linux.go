package deskevent

import (
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
)

// Sink returns a [deskcontrol.Config] Sink that appends each event to the
// journal, in the order the events arrive: the desk reports an event after it
// released its lock, so two events may arrive out of order, and readers order
// the desk events of a run by desk_seq. An error, from the mapping or the
// journal, goes to onErr (which may be nil). It cannot undo the desk change
// that the event reports, so any error, a refusal as much as an I/O failure,
// breaks the journal first: an event the file does not hold is a record lost,
// and a broken journal refuses every later admission, which is the
// fail-closed end. The caller of Sink must stop control on onErr as well.
func Sink(j *controljournal.Journal, onErr func(error)) func(deskcontrol.Event) {
	appendEvent := Appender(j, onErr)
	return func(ev deskcontrol.Event) { _ = appendEvent(ev) }
}

// Appender returns the error of the durable append to the desk at commit.
func Appender(j *controljournal.Journal, onErr func(error)) func(deskcontrol.Event) error {
	return func(ev deskcontrol.Event) error {
		r, err := Record(ev)
		if err == nil {
			err = j.Event(r)
		}
		if err != nil {
			j.Break()
			if onErr != nil {
				onErr(err)
			}
		}
		return err
	}
}

// Admissions returns the [deskcontrol.AdmissionLog] that the control
// admission writes through: each record is appended to the journal and synced
// before AppendAdmitted returns nil. The journal's error is returned as it
// is, so that ErrBroken, ErrFull and ErrDuplicate reach the desk, which
// admits nothing on any of them.
func Admissions(j *controljournal.Journal) deskcontrol.AdmissionLog { return admissions{j} }

type admissions struct{ j *controljournal.Journal }

func (a admissions) AppendAdmitted(r deskcontrol.AdmittedRecord) error {
	adm := controljournal.Admitted{
		CommandID:     r.CommandID,
		AdmissionID:   r.AdmissionID,
		DeskSeq:       r.Seq,
		Issuer:        r.Principal.Issuer,
		ClientID:      r.Principal.ClientID,
		ConnHash:      r.ConnHash,
		WindowEpoch:   r.Epoch,
		Target:        r.Target.JournalID(),
		LaunchID:      string(r.Launch),
		Op:            controljournal.Op(r.Op),
		PayloadDigest: r.PayloadDigest,
		BoundSession:  string(r.BoundSession),
	}
	if t := r.ExpectedTurn; t != nil {
		adm.ExpectedTurn = controljournal.TurnToken(t.Completed, t.InProgress)
	}
	return a.j.Admitted(adm)
}
