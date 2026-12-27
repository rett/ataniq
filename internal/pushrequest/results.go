package pushrequest

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"ataniq/internal/exchange/mailboxwire"
)

// A result file is what the mailbox of the lead takes of an outcome
// (mailboxwire.Result). It is written into the folder of the results, and
// nothing here delivers it.

// reading is a commit that GitHub's develop was seen at, and when. Both are ""
// when it was not read or is not there.
type reading struct{ id, at string }

// results is the folder of the results.
type results struct {
	dir string
	// write writes a file. Only the tests of this package set another one.
	write func(*os.File, []byte) (int, error)
	err   error
}

// WriteResults makes the program write one result file into the folder dir for
// each outcome that the mailbox of the lead takes. The folder must be an
// absolute path of a real folder of the running user with mode 0700. Call it
// before the command.
func (p *Program) WriteResults(dir string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return errors.New("the results folder is not an absolute and clean path")
	}
	if err := checkResults(dir); err != nil {
		return err
	}
	p.results = &results{dir: dir, write: (*os.File).Write}
	return nil
}

// ResultsErr returns what kept a result from being written, or nil. Such an
// error has changed nothing else.
func (p *Program) ResultsErr() error {
	if p.results == nil {
		return nil
	}
	return p.results.err
}

// add writes the result of an outcome, if it has one.
func (r *results) add(o Outcome, seen reading) {
	name, body, err := o.result(seen)
	if err == nil && name != "" {
		err = r.put(name, body)
	}
	if err != nil {
		r.err = errors.Join(r.err, fmt.Errorf("the result of %s was not written: %w", o.Word, err))
	}
}

// result returns the file of the outcome's result. The name is empty when the
// outcome has none: its word is about the program alone, or it belongs to no
// request with a well-formed nonce.
//
// What the journal holds of the outcome is taken from there, so that a repeated
// start gives the same bytes. seen is for an outcome without a line.
func (o Outcome) result(seen reading) (name string, body []byte, err error) {
	word, asked := mailboxwire.Word(o.Word), o.Nonce
	if asked == "" {
		asked = o.asked
	}
	if !slices.Contains(mailboxwire.Words(), word) || !nonceForm.MatchString(asked) {
		return "", nil, nil
	}
	r := mailboxwire.Result{
		V: mailboxwire.ResultVersion, Nonce: strings.Repeat("0", 32), Word: word, Detail: o.Detail,
		Branch: o.Branch, New: o.New, Origin: o.Origin,
		Develop: seen.id, DevelopReadAt: seen.at, At: o.Time,
	}
	if o.line != nil {
		r.Develop, r.DevelopReadAt, r.At = o.line.Develop, o.line.DevelopReadAt, o.line.Time
	}
	if r.Origin == noneID {
		r.Origin = ""
	}
	// A request may have a longer branch name than a result.
	if len(strings.TrimPrefix(r.Branch, "feature/")) > mailboxwire.MaxFeatureName {
		r.Branch = ""
	}
	// A repeated pushed knows the runs that came later. They have results of
	// their own, and the one of pushed stays as it was.
	if o.Word != Pushed {
		r.Runs = newestRuns(o.Runs)
	}
	if o.Word == RunFailed || o.Word == RunBroken {
		r.Failed = o.failed
	}
	if body, err = mailboxwire.FormatResult(r); err != nil {
		return "", nil, err
	}
	sum := sha256.Sum256(append([]byte(asked+"\n"), body...))
	r.Nonce = hex.EncodeToString(sum[:16])
	body, err = mailboxwire.FormatResult(r)
	return r.Nonce + ".json", body, err
}

// newestRuns returns the newest ids that a result has room for, ascending.
func newestRuns(ids []int64) []int64 {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	return ids[max(len(ids)-mailboxwire.MaxRuns, 0):]
}

// fitJobs writes names of jobs in the form of a result: lower case, a hyphen
// for every other byte, cut at the most bytes, none twice, and no more than a
// result has room for. The names come from the workflow file, which the lead
// may have written, so they leave this package in this form only.
func fitJobs(names []string) []string {
	var fit []string
	for _, name := range names {
		b := []byte(name)
		b = b[:min(len(b), mailboxwire.MaxJobName)]
		for i, c := range b {
			switch {
			case 'A' <= c && c <= 'Z':
				b[i] = c + 'a' - 'A'
			case 'a' <= c && c <= 'z', '0' <= c && c <= '9':
			default:
				b[i] = '-'
			}
		}
		if s := string(b); s != "" && !slices.Contains(fit, s) && len(fit) < mailboxwire.MaxFailed {
			fit = append(fit, s)
		}
	}
	return fit
}
