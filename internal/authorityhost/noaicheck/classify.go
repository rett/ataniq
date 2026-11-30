package noaicheck

// The exit statuses of ah-noaicheck for a report (see Report.ExitStatus).
// A usage error or a read error the check cannot continue past is status 2,
// which is the program's, not a report's. There is no other status.
const (
	// ExitClean: no hit is a finding. The report may hold notes (an
	// installed package that is not in a filled packages.allow).
	ExitClean = 0
	// ExitAIFinding: at least one hit is a finding (see Hit.Class), and
	// every incomplete result is one.
	ExitAIFinding = 1
)

// Class is what a hit is to the host, and how a report marks it.
type Class string

const (
	// ClassFinding: a finding. It stops a boot's decisions and fails a
	// switch. The default: a hit nobody decided on is one.
	ClassFinding Class = "finding"
	// ClassNote: a hit that is no finding: an installed package that is not
	// in a filled packages.allow (the list is empty by rule, so this arises
	// only when it is filled all the same).
	ClassNote Class = "note"
)

// The one rule of the classification of a hit, in one function. A hit is a
// finding unless it is a note: an installed package that is not in a filled
// packages.allow. Every other hit is a finding, whatever its kind: what the
// check found (the direct AI tests, the host's allowlists and firewall) and
// every incomplete result (the check could not cover a place: kindIsFinding
// false), also a kind nobody classified. There are no waivers: the owner
// fixes the cause of a finding. The boot check is a tripwire for the owner's
// own mistakes and for drift, not a wall against a local account that wants
// to hide a tool: what it guarantees is that a direct AI finding always
// stops and that anything unknown is a finding.
func (h Hit) Class() Class {
	if h.Kind == KindPackage && h.Detail == DetailNotAllowed {
		return ClassNote
	}
	return ClassFinding
}

// AIFinding reports whether h is a finding (see Class).
func (h Hit) AIFinding() bool { return h.Class() == ClassFinding }

// AIFindings is the hits of r that are findings, in order.
func (r Report) AIFindings() []Hit {
	var out []Hit
	for _, h := range r.Hits {
		if h.AIFinding() {
			out = append(out, h)
		}
	}
	return out
}

// ExitStatus is the exit status of ah-noaicheck for r: ExitAIFinding with
// any finding, otherwise ExitClean. A switch and a boot fail on a finding; a
// note is reported and nothing more.
func (r Report) ExitStatus() int {
	if len(r.AIFindings()) > 0 {
		return ExitAIFinding
	}
	return ExitClean
}
