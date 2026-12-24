package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"ataniq/internal/exchange/leadtext"
	"ataniq/internal/intake"
	"ataniq/internal/intake/policy"
)

// The bounds of the input of classify. An input over either is refused.
const (
	maxListingBytes   = 16 << 20
	maxListingRecords = 100000
)

// policyRecordsHeading is the heading of the intake records that were not made
// under the policy of the listing.
const policyRecordsHeading = "Intake records of another policy (your records, shown escaped):"

// ownersPath is a changed path that is not ordinary, with its flags.
type ownersPath struct {
	path  string
	flags []intake.Flag
}

// mergeListing is what classify found.
type mergeListing struct {
	digest  string // of the policy
	changed int    // the number of changed paths
	listed  []ownersPath
	// withRecords is true when a records folder was read, and records are
	// then the intake records of the policy's project, oldest first.
	withRecords bool
	records     []intake.IntakeRecord
}

// cmdClassify lists the changed paths of a merge that are not ordinary under
// a policy, from the raw records of git diff-tree on standard input. It reads
// the policy, its input and the records folder, starts nothing and needs
// neither git nor a state root.
//
// Its status 1 says only that the listing names something. So every error but
// one in the arguments is status 3, whatever classify in show.go makes of it,
// and nothing is written to standard output before everything was read and
// judged. Only an output that fails can leave a part of a listing there, and
// that part lacks the last line.
func (e *env) cmdClassify(args []string) int {
	fs := flagSet("classify")
	var (
		policyPath, records string
		recordsOwner        accountFlag
		allowEmpty          bool
	)
	fs.StringVar(&policyPath, "policy", "", "")
	fs.StringVar(&records, "records", "", "")
	fs.Var(&recordsOwner, "records-owner", "")
	fs.BoolVar(&allowEmpty, "allow-empty", false, "")
	once(fs)
	if code, done := e.parse("classify", fs, args); done {
		return code
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if err := need("policy", policyPath); err != nil {
		return e.fail("classify", err)
	}
	if given["records"] {
		if err := absClean("records", records); err != nil {
			return e.fail("classify", err)
		}
	}
	if err := needRecords(recordsOwner, records); err != nil {
		return e.fail("classify", err)
	}
	l, err := e.readMergeListing(policyPath, records, recordsOwner, allowEmpty)
	if err != nil {
		e.fail("classify", err)
		return exitFailed
	}
	found, err := l.print(e.stdout)
	switch {
	case err != nil:
		e.fail("classify", fmt.Errorf("the listing could not be written whole: %w", err))
		return exitFailed
	case found:
		return exitRefused
	}
	return exitOK
}

// readMergeListing reads and judges everything classify prints. Each entry
// goes through intake.JudgeEntry with the three values that policyRequest
// gives a review: this command holds no rule of its own. The policy is a
// tracked file as it is at the branch that the merge goes to, so its owner is
// not checked.
func (e *env) readMergeListing(policyPath, records string, recordsOwner accountFlag, allowEmpty bool) (*mergeListing, error) {
	data, err := readSmallFile("policy", policyPath, policy.MaxFileBytes)
	if err != nil {
		return nil, err
	}
	pol, err := policy.Parse(data)
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(e.stdin, maxListingBytes+1))
	switch {
	case err != nil:
		return nil, fmt.Errorf("standard input cannot be read: %w", err)
	case len(raw) > maxListingBytes:
		return nil, fmt.Errorf("standard input holds more than %d bytes", maxListingBytes)
	case len(raw) == 0 && !allowEmpty:
		return nil, errors.New("standard input is empty: git may have failed; give --allow-empty for a merge that changes no path")
	}
	entries, err := intake.RawEntries(raw)
	if err != nil {
		return nil, err
	}
	if len(entries) > maxListingRecords {
		return nil, fmt.Errorf("standard input holds %d records, the limit is %d", len(entries), maxListingRecords)
	}
	l := &mergeListing{digest: pol.Digest(), changed: len(entries), withRecords: records != ""}
	req := policyRequest(pol, "", "")
	for _, en := range entries {
		if flags, ok := intake.JudgeEntry(req.Rules, req.Ordinary, req.Strict, en); !ok {
			l.listed = append(l.listed, ownersPath{path: en.Path, flags: flags})
		}
	}
	if !l.withRecords {
		return l, nil
	}
	store, err := openRecords(records, recordsOwner)
	if err != nil {
		return nil, err
	}
	defer store.Close()
	all, err := store.Intakes()
	if err != nil {
		return nil, err
	}
	for _, r := range all {
		if r.Project == pol.Project() {
			l.records = append(l.records, r)
		}
	}
	return l, nil
}

// print writes the listing and reports whether it names a path or a record
// of another policy. The path is the last thing on its line, so that no text
// of a path can pass for a reason.
func (l *mergeListing) print(w io.Writer) (found bool, err error) {
	signed := map[string][]intake.IntakeRecord{}
	for _, r := range l.records {
		for _, sp := range r.SignedPaths {
			signed[sp] = append(signed[sp], r)
		}
	}
	p := &printer{w: w}
	p.f("Policy digest: %s", l.digest)
	p.f("%s", heading("Changed paths that come to the owner"))
	for _, op := range l.listed {
		var flags []string
		for _, f := range op.flags {
			flags = append(flags, fmt.Sprintf("%s (%s)", f.Kind, safeText(f.Reason)))
		}
		p.f("%s%s: %s", indent, strings.Join(flags, ", "), leadtext.Escape(op.path))
		for _, r := range signed[op.path] {
			form := "no form"
			if r.Form != "" {
				form = "form " + r.Form
			}
			p.f("%s%ssigned in the intake of %s, tip %s, %s", indent, indent, utc(r.Time), r.Tip, form)
		}
	}
	if len(l.listed) == 0 {
		p.f("%s(none)", indent)
	}
	summary := fmt.Sprintf("Listed: %d of %d changed paths", len(l.listed), l.changed)
	others := 0
	if l.withRecords {
		p.f("%s", policyRecordsHeading)
		for _, r := range l.records {
			if r.PolicyDigest == l.digest {
				continue
			}
			others++
			made := "no policy"
			if r.PolicyDigest != "" {
				made = "policy " + r.PolicyDigest
			}
			p.f("%sintake of %s, tip %s, target %s, %s", indent, utc(r.Time), r.Tip, leadtext.Escape(r.TargetRef), made)
		}
		if others == 0 {
			p.f("%s(none)", indent)
		}
		summary += fmt.Sprintf("; %d intake records of another policy", others)
	}
	p.f("%s", summary)
	return len(l.listed) > 0 || others > 0, p.err
}
