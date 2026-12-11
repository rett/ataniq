package rbstate

import (
	"slices"

	"ataniq/internal/renderbroker/rbrecord"
)

// The trial rule of formats.md section 6. A qualification-trial envelope
// has no qualification, so every billing fact is unknown and a fixed
// conservative rule applies to its attempts, which the admission records
// with no qualification:
//   - no zero-charge release: a 4xx that matches the pack's zero-charge
//     rule stays uncertain with its units kept (vector r15b), because only a
//     qualification establishes zero-charge outcomes (zeroChargeQualified);
//   - no recovery poll or refetch: a later operation on a trial attempt
//     answers TRIAL_RECOVERY_UNQUALIFIED and sends nothing (vector r15c),
//     because only a qualification establishes that recovery adds no paid
//     work (trialRecovery);
//   - so a trial settles only on its first operation, the launch's or the
//     execution's own, including its resumption after a pause inside
//     T-ready, at max(derived, implied) as section 8 settles every attempt;
//     an uncertain trial attempt is closed only by an owner reconciliation.

// zeroChargeQualified tells whether the qualification the admission
// recorded for the attempt is stored and lists the zero-charge-outcomes
// fact. A trial has none: a matching 4xx stays uncertain (vector r15b).
func zeroChargeQualified(s *StoreDoc, a *Attempt) bool {
	if a.Qualification == nil {
		return false
	}
	stored, ok := s.Qualifications[*a.Qualification]
	if !ok {
		return false
	}
	q, _, err := ParseQualification(stored)
	return err == nil && slices.Contains(q.Facts, "zero-charge-outcomes")
}

// trialRecovery answers TRIAL_RECOVERY_UNQUALIFIED for a recovery operation
// (a poll of a stored job or a refetch after the first operation) on an
// attempt that no qualification covers: an attempt of a qualification-trial
// envelope, or any attempt admitted with no qualification. It answers ""
// for an attempt under a qualification, which may be recovered after
// expiry, a reached cap or a stop (section 9).
func trialRecovery(env *rbrecord.Envelope, a *Attempt) rbrecord.Code {
	if a.Qualification == nil || env.Purpose == "qualification-trial" {
		return rbrecord.TrialRecoveryUnqualified
	}
	return ""
}
