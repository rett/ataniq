package deskevent

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"

	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
)

// Recover validates complete runs and visits only restrictions. Desk events
// may reach disk out of order after the desk releases its mutex. Drain each
// contiguous prefix in desk sequence order, never across a run boundary.
func Recover(src io.Reader, issuer string, visit func(deskcontrol.Restriction) error) error {
	pending := make(map[uint64]controljournal.Record)
	runs := make(map[string]bool)
	// Seat authorization precedes dispatch. A cut after a restrictive
	// authorization but before its effect is ambiguous. An unlock request
	// alone, in contrast, must leave both restrictions intact.
	awaitLock := make(map[deskcontrol.Principal]bool)
	awaitBrake := make(map[deskcontrol.Principal]bool)
	off := make(map[deskcontrol.Principal]bool)
	incomplete := func() bool {
		return len(pending) != 0 || len(awaitLock) != 0 || len(awaitBrake) != 0
	}
	var seq uint64
	var prev controljournal.Record
	err := controljournal.Replay(src, func(r controljournal.Record) error {
		if r.Issuer != "" && r.Issuer != issuer {
			return errors.New("deskevent: foreign principal")
		}
		p := deskcontrol.Principal{Issuer: r.Issuer, ClientID: r.ClientID}
		switch r.Kind {
		case controljournal.KindHeader:
			if r.Format != controljournal.Format {
				return errors.New("deskevent: legacy journal")
			}
		case controljournal.KindRun:
			if runs[r.RunID] || incomplete() {
				return errors.New("deskevent: ambiguous run")
			}
			runs[r.RunID] = true
			seq, prev = 0, controljournal.Record{}
		case controljournal.KindSeatAct:
			switch r.Reason {
			case "lock":
				awaitLock[p] = true
			case "brake-off":
				// An already disabled brake emits no second event.
				if !off[p] {
					awaitBrake[p] = true
				}
			}
		}
		if r.DeskSeq == 0 {
			return nil
		}
		if _, duplicate := pending[r.DeskSeq]; duplicate || r.DeskSeq <= seq {
			return errors.New("deskevent: duplicate sequence")
		}
		if r.DeskSeq != seq+1 {
			if len(pending) >= 1024 {
				return errors.New("deskevent: too many out-of-order records")
			}
			pending[r.DeskSeq] = r
			return nil
		}
		next := r
		for {
			seq++
			if err := restriction(next, prev, visit); err != nil {
				return fmt.Errorf("deskevent: line %d: %w", next.N, err)
			}
			who := deskcontrol.Principal{Issuer: next.Issuer, ClientID: next.ClientID}
			switch next.Kind {
			case controljournal.KindLocked:
				if next.Actor == "seat" {
					delete(awaitLock, who)
				}
			case controljournal.KindBrakeOff:
				off[who] = true
				delete(awaitBrake, who)
			case controljournal.KindUnlocked:
				delete(off, who)
			}
			prev = next
			var ok bool
			next, ok = pending[seq+1]
			if !ok {
				return nil
			}
			delete(pending, seq+1)
		}
	})
	if err != nil {
		return err
	}
	if len(runs) == 0 || incomplete() {
		return errors.New("deskevent: incomplete run")
	}
	return nil
}

func restriction(r, prev controljournal.Record, visit func(deskcontrol.Restriction) error) error {
	x := deskcontrol.Restriction{Line: r.N, At: r.At, Principal: deskcontrol.Principal{Issuer: r.Issuer, ClientID: r.ClientID}, Kind: deskcontrol.EventKind(r.Kind)}
	switch r.Kind {
	case controljournal.KindLocked:
		x.Actor = r.Actor
	case controljournal.KindBrakeOff, controljournal.KindUnlocked:
		if r.ConnHash != "" || r.RequestID != "" || r.Target != "" || r.LaunchID != "" || r.WindowEpoch != 0 {
			return errors.New("unexpected fields on restriction")
		}
		x.Actor = r.Reason
	case controljournal.KindBrake:
		if r.ConnHash == "" || r.Target == "" || r.LaunchID == "" || r.WindowEpoch != 0 || r.RequestID != "" || r.Reason != "" {
			return errors.New("invalid brake evidence")
		}
		// AdmitBrake spends at admission even if the daemon never wrote
		// its notice. A matching notice is not a second spend.
		if prev.Kind == controljournal.KindAdmitted && prev.Op == controljournal.OpBrakeStop {
			if prev.Issuer != r.Issuer || prev.ClientID != r.ClientID || prev.ConnHash != r.ConnHash || prev.Target != r.Target || prev.LaunchID != r.LaunchID {
				return errors.New("brake notice disagrees with admission")
			}
			return nil
		}
		r.Op = controljournal.OpBrakeStop
		fallthrough
	case controljournal.KindAdmitted:
		x.Kind, x.Op = "", deskcontrol.Op(r.Op)
		x.Target = deskcontrol.Target(r.Target)
		if b, ok := strings.CutPrefix(r.Target, "base64 "); ok {
			raw, err := base64.RawURLEncoding.DecodeString(b)
			if err != nil {
				return err
			}
			x.Target = deskcontrol.Target(raw)
		}
		if x.Target.JournalID() != r.Target {
			return errors.New("ambiguous target")
		}
	case controljournal.KindRequested, controljournal.KindOpened, controljournal.KindRenewed:
	default:
		// Seat acts authorize dispatch. Only a committed unlock changes
		// the lock. Other events can never restore a grant.
		return nil
	}
	return visit(x)
}
