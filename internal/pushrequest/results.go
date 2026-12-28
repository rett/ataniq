package pushrequest

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"ataniq/internal/exchange/mailboxwire"
	"ataniq/internal/inject/command"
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
	// behind are the requests with a result that is missing in the folder.
	behind map[string]bool
	// held names the exact pass line holding up each request. Only that
	// line precedes the results that wait for it.
	held map[string]*entry
	// waits holds later results in journal order until a noted word about
	// the runs confirms the pass or rules it out.
	waits map[string][]Outcome
	// missing is set while the missing results are written. What is found then
	// must wait for its place in the journal's order, so record writes nothing.
	missing bool
	err     error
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
	p.results = &results{dir: dir, write: (*os.File).Write, behind: map[string]bool{}, held: map[string]*entry{}, waits: map[string][]Outcome{}}
	return nil
}

// ResultsErr returns what kept a result from being written or from being noted as
// written, or nil. A result that was not written has changed nothing else. When the
// note failed, the journal takes no more lines in this start, so no effect follows.
func (p *Program) ResultsErr() error {
	if p.results == nil {
		return nil
	}
	err := p.results.err
	for _, waits := range p.results.waits {
		for _, o := range waits {
			err = errors.Join(err, notWritten(o, errEarlier))
		}
	}
	return err
}

var errEarlier = errors.New("an earlier result of the request is missing")

func notWritten(o Outcome, err error) error {
	return fmt.Errorf("the result of %s was not written: %w", o.Word, err)
}

// writeResult writes the result of an outcome, if it has one. One that comes from
// a line of the journal always is the same file. It is noted as written after it
// is, and then never written again: somebody may have taken it away for its
// delivery. While a result of a request is missing, no newer one of that request
// is written: the lead takes the file that comes last for the newest.
func (p *Program) writeResult(o Outcome) {
	r := p.results
	name, body, err := o.result(p.s.Project, p.s.Role, p.seen)
	asked := cmp.Or(o.Nonce, o.asked)
	held := r.held[asked]
	delivery := strings.TrimSuffix(name, ".json")
	switch {
	case err != nil:
	case name == "" || (o.line != nil && p.journal.state.written[delivery]):
		return
	case held != nil && o.line != nil:
		all := r.waits[asked]
		switch {
		case o.line == held:
			all = slices.Insert(all, 0, o)
		case o.Word == RunPassed || o.Word == RunFailed || o.Word == RunBroken || o.Word == RunStarted:
			// A new run line replaces the held pass, even for another pass.
			all = append(all, o)
		default:
			if !slices.ContainsFunc(all, func(w Outcome) bool { return w.line == o.line && w.Word == o.Word }) {
				r.waits[asked] = append(all, o)
			}
			return
		}
		delete(r.held, asked)
		delete(r.behind, asked)
		delete(r.waits, asked)
		for _, o := range all {
			p.writeResult(o)
		}
		return
	case r.behind[asked]:
		err = errEarlier
	default:
		err = r.put(name, body)
		r.behind[asked] = err != nil && o.line != nil
	}
	if err != nil {
		r.err = errors.Join(r.err, notWritten(o, err))
		return
	}
	p.step("result-written")
	if o.line == nil {
		return
	}
	if err := p.journal.note(entry{Event: evWritten, Nonce: o.line.Nonce, Result: delivery}); err != nil {
		r.err = errors.Join(r.err, fmt.Errorf("the result of %s was written and not noted: %w", o.Word, err))
	}
}

// writeMissing writes the results of final words that an earlier start noted for
// one and did not note as written. The commands that look for something to do
// pass over a request with such a word, so nothing else would.
func (s *session) writeMissing(ctx context.Context) error {
	if s.p.results == nil {
		return nil
	}
	// Checking a pass again can give a final word to another request. It joins the
	// end of the list, so that all results come in the order of the journal.
	s.p.results.missing = true
	defer func() { s.p.results.missing = false }()
	for i := 0; i < len(s.j.state.due); i++ {
		o := s.j.state.due[i]
		if o.Word == RunPassed {
			// Recovery must not revive a pass from an obsolete listing.
			name, _, err := o.result(s.p.s.Project, s.p.s.Role, s.p.seen)
			if err == nil && s.j.state.written[strings.TrimSuffix(name, ".json")] {
				continue
			}
			r := s.j.state.byNonce[o.line.Nonce]
			v, err := s.verdictOf(ctx, o.New, r)
			if loginFailed(err) {
				return err
			}
			if err != nil || v.word != RunPassed || v.line != o.line {
				// A pass that is only held is still owed, and comes first.
				if r.final() && !r.failed() && r.knownRun().line == o.line && s.j.state.failure(o.New) == nil {
					res := s.p.results
					if !res.behind[o.Nonce] {
						res.held[o.Nonce] = o.line
					}
					res.behind[o.Nonce] = true
				}
				continue
			}
		}
		s.p.writeResult(o)
	}
	return nil
}

// result returns the file of the outcome's result. The name is empty when the
// outcome has none: its word is about the program alone, or it belongs to no
// request with a well-formed nonce.
//
// What the journal holds of the outcome is taken from there, so that a repeated
// start gives the same bytes. seen is for an outcome without a line. project and
// role are the ones of the settings: they say whose result it is.
func (o Outcome) result(project, role string, seen reading) (name string, body []byte, err error) {
	word, asked := mailboxwire.Word(o.Word), o.Nonce
	if asked == "" {
		asked = o.asked
	}
	if !slices.Contains(mailboxwire.Words(), word) || !nonceForm.MatchString(asked) {
		return "", nil, nil
	}
	r := mailboxwire.Result{
		V: mailboxwire.ResultVersion, Nonce: strings.Repeat("0", 32), Project: project, Role: role, Request: asked, Word: word, Detail: o.Detail,
		Branch: o.Branch, New: o.New, Origin: o.Origin,
		Develop: seen.id, DevelopReadAt: seen.at, At: o.Time,
	}
	if o.line != nil {
		r.Develop, r.DevelopReadAt, r.At = o.line.Develop, o.line.DevelopReadAt, o.line.Time
	}
	if r.Origin == noneID {
		r.Origin = ""
	}
	// A repeated pushed knows the runs that came later. They have results of
	// their own, and the one of pushed stays as it was. So does the one of a word
	// about a run: it has the runs that were known at its line.
	if o.Word != Pushed {
		r.Runs = newestRuns(o.Runs)
		if o.line != nil && len(o.Runs) > 0 && len(o.line.all) > 0 {
			r.Runs = newestRuns(o.line.all)
		}
	}
	if o.Word == RunFailed || o.Word == RunBroken {
		r.Failed = o.failed
	}
	if body, err = mailboxwire.FormatResult(r); err != nil {
		return "", nil, err
	}
	sum := sha256.Sum256(body)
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

func mailText(text string) bool {
	reason, _ := command.CheckBody(text)
	return reason == ""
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
			// The mailbox folds away punctuation, including the separators
			// between two names in the result.
			if mailText(strings.Join(fit, "") + s) {
				fit = append(fit, s)
			}
		}
	}
	return fit
}
