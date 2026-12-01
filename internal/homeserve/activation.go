package homeserve

import (
	"errors"

	"ataniq/internal/activation"
	"ataniq/internal/assignment"
	"ataniq/internal/homegate"
)

// EpochStore keeps the highest activation epoch the home accepted and the
// digest of the record that carried it. The command keeps it in the binding
// directory, beside the launch log's head file.
type EpochStore interface {
	// Seen returns what was accepted, the zero value before the first record.
	Seen() (activation.Seen, error)
	// Accept records a higher epoch, durably, before it returns.
	Accept(activation.Seen) error
}

// judgeActivation checks the record of st as the home checks it (N6 section
// 3.3, the home's row): it is valid; it names the daemon's instance, this
// home and this witness; its phase allows a start; and its epoch is not below
// the one seen. With key set it also requires the key's home and project in
// the record's scope. It reads no other member: builds, profile digests, the
// report digest and the providers are other parties' to check. It returns the
// record and the seen epoch, or the refusal.
func (b *Backend) judgeActivation(st activation.State, key *assignment.Key) (*activation.Verified, activation.Seen, *homegate.Refusal) {
	if st.Status != activation.Valid || st.Verified == nil {
		return nil, activation.Seen{}, activationOff(stateDetail(st))
	}
	v := st.Verified
	r := v.Record
	h := b.cfg.Binding.Header
	slot := b.cfg.Binding.Slot
	checks := []func() error{
		func() error { return r.CheckInstance(h.Authority, b.cfg.Daemon.Incarnation) },
		func() error {
			return r.CheckHome(activation.Home{KeyID: h.KeyID, LedgerID: h.LedgerID, Store: h.Store, Incarnation: h.Incarnation})
		},
		func() error {
			return r.CheckWitness(activation.Witness{
				Slot:            activation.Slot{Witness: slot.Witness, Authority: slot.Authority, Store: slot.Store},
				SlotEpoch:       b.cfg.Binding.Epoch,
				PublicKeySHA256: activation.WitnessKeySHA256(b.cfg.Binding.WitnessPin),
			})
		},
		func() error { return r.CheckPhase(activation.OpStart) },
	}
	for _, check := range checks {
		if err := check(); err != nil {
			return nil, activation.Seen{}, activationOff(errorDetail(err))
		}
	}
	seen, err := b.cfg.Epochs.Seen()
	if err != nil {
		return nil, activation.Seen{}, activationOff("seen epoch unreadable")
	}
	if err := v.CheckEpoch(seen); err != nil {
		return nil, activation.Seen{}, activationOff(errorDetail(err))
	}
	if key != nil {
		if err := r.CheckScope(key.Home, key.Project); err != nil {
			return nil, activation.Seen{}, activationOff(errorDetail(err))
		}
	}
	return v, seen, nil
}

// snapshotActivation is the snapshot's activation: present, with the digest,
// when the record passes every check of the home but the scope, which belongs
// to a key. It reads the record once and never accepts an epoch.
func (b *Backend) snapshotActivation() homegate.Activation {
	v, _, refused := b.judgeActivation(b.activation(), nil)
	if refused != nil {
		return homegate.Activation{Present: false, Digest: ""}
	}
	return homegate.Activation{Present: true, Digest: v.Digest}
}

// acceptEpoch records the record's epoch when it is above the one seen.
func (b *Backend) acceptEpoch(v *activation.Verified, seen activation.Seen) *homegate.Refusal {
	if v.Record.ActivationEpoch <= seen.Epoch {
		return nil
	}
	if err := b.cfg.Epochs.Accept(activation.Seen{Epoch: v.Record.ActivationEpoch, Digest: v.Digest}); err != nil {
		return activationOff("seen epoch not saved")
	}
	return nil
}

func activationOff(detail string) *homegate.Refusal {
	return refusal(homegate.CodeActivationOff, detail, false, 0)
}

// stateDetail is the detail of a record that is not valid: the reason word
// alone. The reader's detail can name what the file holds (a decoder names an
// unknown member by the name the file gives it), so it is never forwarded.
func stateDetail(st activation.State) string {
	if st.Reason != nil {
		return reasonWord(st.Reason)
	}
	switch st.Status {
	case activation.Off:
		return string(activation.ReasonAbsent)
	case activation.Valid:
		return string(activation.ReasonInvalid) + ": no verified record"
	}
	return string(activation.ReasonInvalid)
}

// errorDetail is the reason word of a refusal of the home's own checks of a
// verified record, then its detail. Those checks name schema members and
// rules only, never a value of the record.
func errorDetail(err error) string {
	var e *activation.Error
	if !errors.As(err, &e) || e.Detail == "" {
		return reasonWord(err)
	}
	return reasonWord(err) + ": " + e.Detail
}

// reasonWord is the reason word of an activation refusal: 1 to 32 bytes of
// a-z and hyphen, as every reason of the activation package is, or invalid.
func reasonWord(err error) string {
	var e *activation.Error
	if !errors.As(err, &e) || !isWord(string(e.Reason)) {
		return string(activation.ReasonInvalid)
	}
	return string(e.Reason)
}

func isWord(s string) bool {
	if len(s) == 0 || len(s) > 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < 'a' || c > 'z') && c != '-' {
			return false
		}
	}
	return true
}
