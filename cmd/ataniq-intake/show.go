package main

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"ataniq/internal/exchange/leadtext"
	"ataniq/internal/exchange/sandboxplan"
	"ataniq/internal/intake"
	"ataniq/internal/intake/verify"
	"ataniq/internal/mirror"
)

// Rule of the output: a line that starts in the first column is the
// command's own text. Lead text is escaped with leadtext, is written on a
// line that starts with two spaces, and sits under a heading that names
// leadtext.Label. A line of lead text therefore can never be taken for one
// of the command's own headings.

// indent starts every line of lead text.
const indent = "  "

// heading returns a heading for a section that holds lead text.
func heading(title string) string {
	return title + " (" + leadtext.Label + "):"
}

// quote returns s escaped and in double quotes, for text that is not trusted
// but is not a lead's, such as an argument the owner typed.
func quote(s string) string {
	return `"` + leadtext.Escape(s) + `"`
}

// safeText returns s as one line that holds no control byte. Text that the
// packages already escaped, such as a ref name inside an error, is left as it
// is: it is escaped again only when it holds something that Escape changes
// besides the backslash.
func safeText(s string) string {
	plain := strings.ReplaceAll(s, `\`, "")
	if leadtext.Escape(plain) == plain {
		return s
	}
	return leadtext.Escape(s)
}

// capLine escapes s and cuts it to max bytes.
func capLine(s string, max int) string {
	out, cut := leadtext.Line(s, max)
	if cut {
		out += " [cut]"
	}
	return out
}

// printer writes lines and remembers the first write error.
type printer struct {
	w   io.Writer
	err error
}

func (p *printer) f(format string, args ...any) {
	if p.err != nil {
		return
	}
	_, p.err = fmt.Fprintf(p.w, format+"\n", args...)
}

// utc formats a time as the output shows it.
func utc(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// gatesHeading is the heading of the gates that a pass stands for. They are
// in the owner's records and are shown escaped.
const gatesHeading = "Gates that the pass stands for (your records, shown escaped):"

// gatesOfHeading is gatesHeading for a pass in the records of another account.
const gatesOfHeading = "Gates that the pass stands for (records of the account %d, shown escaped):"

// maxGateBytes cuts the command of a gate in the output.
const maxGateBytes = 400

// gateCommand returns the command of a gate as one line of text. A gate that
// verify made is /bin/sh -c COMMAND, and COMMAND is shown. Any other gate of a
// record is shown as its words with spaces between them.
func gateCommand(g verify.Gate) string {
	if len(g.Argv) == 3 && g.Argv[0] == "/bin/sh" && g.Argv[1] == "-c" {
		return g.Argv[2]
	}
	return strings.Join(g.Argv, " ")
}

// printGates prints the name and the command of each gate, escaped, on
// indented lines. pad is the indent of the lines.
func printGates(p *printer, pad string, gates []verify.Gate) {
	for _, g := range gates {
		p.f("%sgate %s: %s", pad, capLine(g.Name, maxNameBytes), capLine(gateCommand(g), maxGateBytes))
	}
	if len(gates) == 0 {
		p.f("%s(no gates)", pad)
	}
}

// fail prints an error to standard error and returns the exit status for it.
func (e *env) fail(sub string, err error) int {
	code := classify(err)
	prefix := program
	if sub != "" {
		prefix += " " + sub
	}
	fmt.Fprintf(e.stderr, "%s: %s\n", prefix, safeText(err.Error()))
	var ue *usageError
	if errors.As(err, &ue) && sub != "" {
		fmt.Fprintf(e.stderr, "Run '%s %s -h' for the usage.\n", program, sub)
	}
	if hint := hintFor(sub, err); hint != "" {
		fmt.Fprintf(e.stderr, "%s\n", hint)
	}
	return code
}

// classify returns the exit status for an error.
func classify(err error) int {
	var (
		ue  *usageError
		le  *mirror.LimitError
		sg  *intake.SignOffError
		nff *intake.NotFastForwardError
		re  *refusalError
	)
	switch {
	case errors.As(err, &ue):
		return exitUsage
	case errors.As(err, &le), errors.As(err, &sg), errors.As(err, &nff),
		errors.Is(err, mirror.ErrBusy),
		errors.Is(err, mirror.ErrHostileTree),
		errors.Is(err, mirror.ErrRepositoryPath),
		errors.Is(err, mirror.ErrRemotePlan),
		errors.Is(err, mirror.ErrRefused),
		errors.Is(err, mirror.ErrFetchTimeout),
		errors.Is(err, mirror.ErrNotMirror),
		errors.Is(err, mirror.ErrReadOnly),
		errors.Is(err, mirror.ErrNoRef),
		errors.Is(err, mirror.ErrTooManyRefs),
		errors.Is(err, intake.ErrNoRef),
		errors.Is(err, intake.ErrLimit),
		errors.Is(err, intake.ErrCommitEncoding),
		errors.Is(err, intake.ErrCommitFormat),
		errors.Is(err, intake.ErrNotVerified),
		errors.Is(err, intake.ErrCheckFailed),
		errors.Is(err, intake.ErrNotOrdinary),
		errors.Is(err, intake.ErrMoved),
		errors.Is(err, intake.ErrNothingToIntegrate),
		errors.Is(err, sandboxplan.ErrNotConfigured),
		errors.As(err, &re):
		return exitRefused
	}
	return exitFailed
}

// refusalError is an error of this command that the owner can act on. It
// ends in exit status 1.
type refusalError struct{ msg string }

func (e *refusalError) Error() string { return e.msg }

func refusalf(format string, args ...any) error {
	return &refusalError{msg: fmt.Sprintf(format, args...)}
}

// hintFor says what the owner can do about an error, in the command's own
// words.
func hintFor(sub string, err error) string {
	switch {
	case errors.Is(err, mirror.ErrNotMirror):
		return "Run '" + program + " init' first."
	case errors.Is(err, intake.ErrNotVerified):
		return "Run '" + program + " verify' for this branch, and then integrate again. An intake under a policy needs a verify with the same --policy."
	case errors.Is(err, intake.ErrCheckFailed):
		return "The check failed for the files of this tree, and the policy does not repeat it. The lead has to commit a change to the files. A commit with another tree is checked on its own."
	case errors.Is(err, intake.ErrMoved):
		return "Run '" + program + " review' again and sign off the new review."
	case errors.Is(err, mirror.ErrRepositoryPath):
		return "The sandbox template's serve.repository names a path that exists on this host or cannot be checked here. Choose a path that does not exist here. The mirror was not changed."
	case errors.Is(err, intake.ErrCommitEncoding):
		return "A commit of the branch names an encoding other than UTF-8. Nothing was converted. The lead has to commit the branch again in UTF-8."
	case errors.Is(err, intake.ErrCommitFormat):
		return "A commit object of the branch is not in the form this command reads. The lead has to commit the branch again with git."
	case errors.Is(err, sandboxplan.ErrNotConfigured):
		return "The sandbox template has no section for this step. Nothing was run."
	case errors.Is(err, mirror.ErrRemotePlan):
		return "The sandbox template serves a local tree: its serve section names the lead's clone on this host. A remote fetch needs a template whose launcher reaches the serving side. Nothing was run and the mirror was not changed."
	}
	return ""
}
