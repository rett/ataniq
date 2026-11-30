package noaicheck

import (
	"path"
)

// The exit statuses of ah-noaicheck for a report (see Report.ExitStatus).
// A usage error or a read error the check cannot continue past is status 2,
// which is the program's, not a report's.
const (
	// ExitClean: the report has no hit.
	ExitClean = 0
	// ExitAIFinding: at least one hit is a finding (see Hit.Class).
	ExitAIFinding = 1
	// ExitNoticeOnly: there are hits and none is a finding: each is a
	// notice (an incomplete result the owner waived, see waivers.go) or a
	// note (an installed package that is not in a filled packages.allow).
	ExitNoticeOnly = 3
)

// Class is what a hit is to the host, and how a report marks it.
type Class string

const (
	// ClassFinding: an AI finding. It stops a boot's decisions and fails a
	// switch. The default: a hit nobody decided on is one.
	ClassFinding Class = "finding"
	// ClassNotice: an incomplete result the owner waived: a line of the
	// waiver file names its reason and its file, and the bytes the check
	// read from the file have the hash the line pins. Reported, never a
	// finding.
	ClassNotice Class = "notice"
	// ClassNote: a hit that is no finding and needs no waiver: an
	// installed package that is not in a filled packages.allow (the list
	// is empty by rule, so this arises only when it is filled all the
	// same).
	ClassNote Class = "note"
)

// The one rule of the classification of a hit, in a function, two tables
// and the waiver file, and nowhere else. A hit is a finding unless it is
//
//   - a note: an installed package that is not in a filled packages.allow
//     (Hit.Class); or
//   - a notice: an incomplete result (a hit of a kind that says the check
//     could not cover a place, kindIsFinding false) that the owner waived in
//     the waiver file: a line naming its reason, the exact path of the file
//     it is about and the sha256 of the bytes the check read from that file,
//     in a file and a folder chain only root can change (see
//     Checker.waivers). A file that changed, was read with other bytes, a
//     malformed or untrusted waiver file, and a hit that is not about one
//     regular file (the budget, a walk's depth, an input, the processes, the
//     package database, the firewall listing, a unit link, a policy of the
//     release, the waiver file itself) never make a notice: they stay
//     findings (see Hit.Waivable).
//
// A waiver applies only to a file under /etc or /usr that root alone can
// change, reached by one name and through no link: the path of the hit is the
// exact spelling the check followed (never a cleaned or resolved one), it has
// no link in any part, and every part and the file are root's and not
// writable by group or others (see Checker.waived). A file a user's home holds, a file reached through a link
// and a file reached by two names are findings, with a note that says why;
// the owner fixes the file. The boot check is a tripwire for the owner's own
// mistakes and for drift, not a wall against a local account that wants to
// hide a tool: what it guarantees is that a direct AI finding always stops,
// that no local account can turn its own file into a notice, and that
// anything unknown is a finding.
//
// An incomplete hit is named by a word in its path field ("env-source",
// "budget"), or, when it is about a path, by its detail ("depth", "type").
// incompleteByName and incompleteByDetail hold each of them with whether a
// waiver may pin it; a test reads the source's own calls that write an
// incomplete hit and fails for one that has no entry, so a new incomplete
// hit is a decision, never a default.

// waiverSubject says what a waiver may pin of an incomplete hit.
type waiverSubject int

const (
	// notWaivable: no waiver pins this hit.
	notWaivable waiverSubject = iota
	// pinsDetail: the hit's detail is the file a waiver pins.
	pinsDetail
)

// DetailReleaseSymlink is the detail of an incomplete hit for a link in the
// candidate release, which is refused.
const DetailReleaseSymlink = "release-symlink"

// incompleteByName classifies an incomplete hit by its name (its path
// field), for those whose name is a fixed word.
var incompleteByName = map[string]waiverSubject{
	PathBudget:        notWaivable, // time, entries, bytes, memory, nesting: never waived
	PathInput:         notWaivable,
	PathProc:          notWaivable,
	PathProcAccess:    notWaivable,
	PathProcIdentity:  notWaivable,
	PathPackages:      notWaivable, // a folder, not a file
	PathNFT:           notWaivable,
	PathWaivers:       notWaivable, // the waiver file's own state
	PathPATH:          pinsDetail,
	PathEnvSyntax:     pinsDetail,
	PathEnvSource:     pinsDetail,
	PathReleaseSyntax: pinsDetail,
	// A file a unit or a Caddyfile requires that is not there: the check
	// read no file, so no hash of one pins the hit, and a line could only
	// match a read of that path made before the file went missing.
	PathEnvFile:     notWaivable,
	PathCaddyImport: notWaivable,
	// An XDG_CONFIG_HOME the check could not use: whether the folders below
	// it were scanned depends on other files (one that sources this file
	// late), not on this file's bytes, so no hash of it pins the hit.
	PathEnvXDG: notWaivable,
	// An import chain stopped by its depth bound: the files beyond it are
	// never read, so no hash of the file at the bound pins them.
	PathCaddyImportDepth: notWaivable,
}

// incompleteByDetail classifies an incomplete hit whose path field is a
// path (it starts with "/"): by its detail. None is about one regular file
// that a hash can pin.
var incompleteByDetail = map[string]waiverSubject{
	DetailDepth:          notWaivable, // a walk stopped by its depth: never waived
	DetailType:           notWaivable,
	DetailNoName:         notWaivable,
	DetailHeader:         notWaivable,
	DetailReleaseSymlink: notWaivable,
}

// Class is what h is when no waiver is read: a note for an installed package
// that is not in a filled packages.allow, otherwise a finding, whatever its
// kind, also a kind nobody classified. Whether a finding was waived is for
// the checker, which reads the waiver file (see Checker.Report).
func (h Hit) Class() Class {
	if h.Kind == KindPackage && h.Detail == DetailNotAllowed {
		return ClassNote
	}
	return ClassFinding
}

// AIFinding reports whether h is a finding when no waiver is read (see
// Class).
func (h Hit) AIFinding() bool { return h.Class() == ClassFinding }

// Waivable says whether a waiver can pin h and, when it can, the reason word
// a waiver line names for it and the file the line pins. The reason is
// "unreadable" for a hit of that kind (the file is its path) and the hit's
// name for an incomplete hit that names a file it read (path, env-syntax,
// env-source, release-syntax; the file is its detail). A hit that is not
// about one file by a clean absolute path is never waivable.
func (h Hit) Waivable() (reason, file string, ok bool) {
	switch h.Kind {
	case KindUnreadable:
		reason, file = KindUnreadable, h.Path
	case KindIncomplete:
		if incompleteByName[h.Path] != pinsDetail {
			return "", "", false
		}
		reason, file = h.Path, h.Detail
	default:
		return "", "", false
	}
	if !path.IsAbs(file) || path.Clean(file) != file || file == "/" {
		return "", "", false
	}
	return reason, file, true
}

// ClassOf is the class of h in the report: the owner's waiver turns a
// finding into a notice. A hit the report does not hold has the class
// Hit.Class says.
func (r Report) ClassOf(h Hit) Class {
	if c, ok := r.classes[h]; ok {
		return c
	}
	return h.Class()
}

// AIFindings is the hits of r that are findings, in order.
func (r Report) AIFindings() []Hit {
	var out []Hit
	for _, h := range r.Hits {
		if r.ClassOf(h) == ClassFinding {
			out = append(out, h)
		}
	}
	return out
}

// ExitStatus is the exit status of ah-noaicheck for r: ExitClean with no
// hit, ExitAIFinding with any finding, otherwise ExitNoticeOnly. A switch
// and a boot fail on a finding; a notice or a note is reported and nothing
// more.
func (r Report) ExitStatus() int {
	switch {
	case len(r.Hits) == 0:
		return ExitClean
	case len(r.AIFindings()) > 0:
		return ExitAIFinding
	}
	return ExitNoticeOnly
}
