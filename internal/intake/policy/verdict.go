package policy

import (
	"slices"

	"ataniq/internal/intake"
	"ataniq/internal/intake/verify"
)

// Reason is why a change is not ordinary. The reasons are closed: these six,
// in this order.
type Reason string

const (
	// ReasonFlagged: the review flagged a path (any kind).
	ReasonFlagged Reason = "flagged"
	// ReasonBinary: a changed file is binary.
	ReasonBinary Reason = "binary"
	// ReasonTooLarge: the change is over a bound of [Small].
	ReasonTooLarge Reason = "too-large"
	// ReasonTarget: the target is not one the policy allows.
	ReasonTarget Reason = "target"
	// ReasonGates: the clean pass ran other gates than the policy's.
	ReasonGates Reason = "gates"
	// ReasonNoPass: there is no clean pass for the exact tip.
	ReasonNoPass Reason = "no-pass"
)

// Finding is one reason with its count: the number of flags, of binary
// files, of bounds passed, or 1.
type Finding struct {
	Reason Reason
	Count  int
}

// Verdict says whether a change is ordinary, and if not, why.
type Verdict struct {
	// Ordinary is true only when Reasons is empty.
	Ordinary bool
	// Reasons are the findings, in the order of the Reason constants.
	Reasons []Finding
}

// VerdictInput holds the plain values a command fills from the review, the
// summary and the newest verification record of the review's tip. A
// negative number counts against the change: a negative count is read as
// one, a negative size as over its bound.
type VerdictInput struct {
	// Flags is the number of flags of the review by kind (Review.Flagged).
	Flags map[intake.FlagKind]int
	// Binary is the number of binary files (Summary.Binary).
	Binary int
	// Commits, Paths and PatchBytes are the review's commits, changed paths
	// and bytes of patch; LargestNewFile is the bytes of the largest new
	// side of a changed file.
	Commits, Paths             int
	PatchBytes, LargestNewFile int64
	// TargetRef is the full ref of the target (Request.BaseRef).
	TargetRef string
	// Passed is true when a clean pass exists for the exact tip, and
	// PassGates are the gates that pass ran.
	Passed    bool
	PassGates []verify.Gate
}

// Verdict judges a change by the policy. It is ordinary only when the review
// flagged nothing, no file is binary, the change is within every bound of
// [Small], the target is allowed ([Policy.TargetAllowed]), and a clean pass
// exists for the tip that ran exactly the policy's gates (the same names and
// argv, in order).
func (p *Policy) Verdict(in VerdictInput) Verdict {
	var v Verdict
	add := func(r Reason, n int) {
		if n != 0 {
			v.Reasons = append(v.Reasons, Finding{Reason: r, Count: n})
		}
	}
	flags := 0
	for _, n := range in.Flags {
		flags += atLeastOne(n)
	}
	add(ReasonFlagged, flags)
	add(ReasonBinary, atLeastOne(in.Binary))
	over := 0
	for _, b := range []struct{ v, max int64 }{
		{int64(in.Commits), p.small.MaxCommits},
		{int64(in.Paths), p.small.MaxPaths},
		{in.PatchBytes, p.small.MaxPatchBytes},
		{in.LargestNewFile, p.small.MaxFileBytes},
	} {
		if b.v < 0 || b.v > b.max {
			over++
		}
	}
	add(ReasonTooLarge, over)
	if !p.TargetAllowed(in.TargetRef) {
		add(ReasonTarget, 1)
	}
	if in.Passed && !sameGates(in.PassGates, p.gates) {
		add(ReasonGates, 1)
	}
	if !in.Passed {
		add(ReasonNoPass, 1)
	}
	v.Ordinary = len(v.Reasons) == 0
	return v
}

// atLeastOne returns n, or 1 for a negative n.
func atLeastOne(n int) int {
	if n < 0 {
		return 1
	}
	return n
}

// sameGates reports whether a and b have the same names and argv, in order.
func sameGates(a, b []verify.Gate) bool {
	return slices.EqualFunc(a, b, func(x, y verify.Gate) bool {
		return x.Name == y.Name && slices.Equal(x.Argv, y.Argv)
	})
}
