package pushrequest

import (
	"errors"
	"fmt"
	"slices"
)

// Word is the fixed word of an outcome. The lead's side reads it, so a word
// never changes its meaning. docs/push-request.md says what each one means.
type Word string

// The words of an outcome.
const (
	// Ready: check found nothing that this machine alone can refuse.
	Ready Word = "ready"
	// Pushed: GitHub was read back and holds the commit.
	Pushed Word = "pushed"
	// RunStarted: the run for the pushed commit was found.
	RunStarted Word = "run-started"
	// RunPassed: the run passed, all named jobs included.
	RunPassed Word = "run-passed"

	// The refusals of the checks.
	Malformed    Word = "malformed"
	NotSupported Word = "not-supported"
	TipMoved     Word = "tip-moved"
	ShapeWrong   Word = "shape"
	NotForward   Word = "not-forward"
	ScanRefused  Word = "scan"
	OriginMoved  Word = "origin-moved"
	OwnerFirst   Word = "owner-first"
	NoRun        Word = "no-run"
	RunFailed    Word = "run-failed"
	RunBroken    Word = "run-broken"
	RunWaits     Word = "run-waits"
	ReviewOpen   Word = "review-open"
	DevelopOpen  Word = "develop-open"
	// Unclear: a push was tried and GitHub does not show its result.
	Unclear Word = "unclear"

	// The words about the branch of a feature whose merge was pushed. Neither
	// says anything about that push, which stays pushed.
	BranchDeleted Word = "branch-deleted"
	BranchKept    Word = "branch-kept"

	// The words about the program itself. They say nothing about the commit.
	// NoRequest: there is no request, or the newest is not the one asked for.
	NoRequest Word = "no-request"
	Busy      Word = "busy"
	NotRead   Word = "not-read"
	Stopped   Word = "stopped"
)

// Outcome is one result, printed as one line of JSON. It holds fixed words,
// commit ids, numbers, times, the checked branch name and, for owner-first and
// for the reviewer, paths as showPath writes them. Nothing else that a lead
// wrote is in it.
type Outcome struct {
	Word Word `json:"word"`
	// Detail is a second fixed word that says which rule it was.
	Detail string `json:"detail,omitempty"`
	Kind   string `json:"kind,omitempty"`
	Nonce  string `json:"nonce,omitempty"`
	Branch string `json:"branch,omitempty"`
	Old    string `json:"old,omitempty"`
	New    string `json:"new,omitempty"`
	Head   string `json:"head,omitempty"`
	// Origin is the commit that GitHub's branch holds, or "none".
	Origin string `json:"origin,omitempty"`
	// Runs are the ids of the runs on GitHub, the oldest first.
	Runs []int64 `json:"runs,omitempty"`
	// Paths are the paths of owner-first as showPath writes them, at most
	// maxShownPaths of PathCount.
	Paths     []string `json:"paths,omitempty"`
	PathCount int      `json:"path_count,omitempty"`
	// ForReview is in the first outcome after a start has compared the files. It
	// refuses nothing and is in no result.
	ForReview *Files `json:"for_review,omitempty"`
	// Noted says that the outcome is an earlier one, read from the journal.
	Noted bool   `json:"noted,omitempty"`
	Time  string `json:"time"`

	// What follows is never printed. Only the result file uses it.

	// asked is the nonce in the name of a request file whose content was not
	// taken as a request.
	asked string
	// failed names the jobs that did not pass, as fitJobs writes them.
	failed []string
	// line is the journal line that the outcome comes from, or nil.
	line *entry
}

// maxShownPaths and maxShownPath bound what an outcome shows of paths.
const (
	maxShownPaths = 20
	maxShownPath  = 120
)

// showPath writes a path that the lead chose in one plain form, because the
// reader can be an agent: a path must not look like a sentence. Printable ASCII
// stands as it is, but for a backslash, which is doubled. Every other byte, a
// blank too, is \xNN. The result is cut at maxShownPath bytes, never inside of
// an escape.
func showPath(path string) string {
	shown, _ := fitPath(path)
	return shown
}

// fitPath is showPath, and reports whether the path is there to its end.
func fitPath(path string) (string, bool) {
	var shown []byte
	for _, c := range []byte(path) {
		unit := []byte{c}
		switch {
		case c == '\\':
			unit = []byte(`\\`)
		case c <= ' ' || c > '~':
			unit = fmt.Appendf(nil, `\x%02x`, c)
		}
		if len(shown)+len(unit) > maxShownPath {
			return string(shown), false
		}
		shown = append(shown, unit...)
	}
	return string(shown), true
}

// OK reports whether the outcome is one of success. A merged branch that stays
// is no failure of anything that was asked for.
func (o Outcome) OK() bool {
	return slices.Contains([]Word{Ready, Pushed, RunStarted, RunPassed, BranchDeleted, BranchKept}, o.Word)
}

// refusal is the error of a check that did not pass.
type refusal struct {
	word   Word
	detail string
	origin string
	paths  []string
	runs   []int64
	// failed and line are what Outcome has of the same names.
	failed []string
	line   *entry
}

func (r *refusal) Error() string { return fmt.Sprintf("refused: %s (%s)", r.word, r.detail) }

func refuse(word Word, detail string) *refusal { return &refusal{word: word, detail: detail} }

// The details of a scan refusal. A found secret or name and a text that cannot
// be scanned are the request's fault; the others are about the scanner or the
// size of what is new.
const (
	scanSecret      = "secret-found"
	scanName        = "name-found"
	scanEncoding    = "encoding"
	scanTooMuch     = "too-much"
	scanSecretBroke = "secret-scanner"
	scanNameBroke   = "name-scanner"
)

// closes reports whether the refusal ends its request: a repeat gives the
// noted outcome, and the lead must make a new request. The others wait for
// somebody outside (the owner, a reviewer, a run, a scanner that works), so the
// same request can be tried again, with every check made anew.
func (r *refusal) closes() bool {
	switch r.word {
	case TipMoved, ShapeWrong, NotForward, OriginMoved, RunFailed:
		return true
	case ScanRefused:
		return r.detail == scanSecret || r.detail == scanName || r.detail == scanEncoding
	}
	return false
}

// into fills the fields of the refusal into o.
func (r *refusal) into(o *Outcome) {
	o.Word, o.Detail, o.Origin, o.Runs = r.word, r.detail, r.origin, r.runs
	o.failed, o.line = r.failed, r.line
	o.PathCount = len(r.paths)
	for _, p := range r.paths[:min(len(r.paths), maxShownPaths)] {
		o.Paths = append(o.Paths, showPath(p))
	}
}

// errBusy means that another start of the program holds the lock.
var errBusy = errors.New("pushrequest: another start of the program is at work")

// noneID stands for "no such branch" in a request and in an outcome.
const noneID = "none"
