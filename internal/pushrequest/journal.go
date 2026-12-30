package pushrequest

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"ataniq/internal/intake/strictjson"
)

// The journal is a file of one JSON object for each line, only ever added to.
// A line that announces an effect is written and synced before the effect, and
// a line that says how it ended after it, so a start after a crash knows what
// may have happened. The lock is held for the whole of a push or a verdict.

// The events of the journal.
const (
	evRefused    = "refused"        // a check did not pass
	evPushIntent = "push-intent"    // a push is about to be made
	evPushed     = "pushed"         // GitHub was read back and holds the commit
	evUnclear    = "push-unclear"   // the push was tried and not read back
	evNotPushed  = "push-not-made"  // GitHub was read again and still holds old
	evSame       = "pushed-before"  // an earlier request pushed this very commit
	evStart      = "start-intent"   // the test workflow is about to be started
	evStartNot   = "start-refused"  // GitHub answered that it did not start it
	evRun        = "run"            // the run of the commit was found
	evStartMany  = "start-unknown"  // more than one run can be the one started
	evOther      = "other-runs"     // runs of the commit that belong to no start
	evSeen       = "runs-seen"      // runs that GitHub named, before anything is made of them
	evHold       = "pass-held"      // a previous pass cannot be confirmed
	evClear      = "pass-confirmed" // all runs were read again and none is pending
	evVerdict    = "verdict"        // GitHub gave a final state of a run
	evDrop       = "delete-intent"  // the branch of a merged feature is about to be deleted
	evDropped    = "deleted"        // GitHub was read and the branch is gone
	evKept       = "not-deleted"    // the branch stays, for the reason in detail

	evWritten = "result-written" // the result file of a line before it is whole on the disk
)

// seenRun is a run as GitHub named it, under the commit that it ran.
type seenRun struct {
	ID      int64  `json:"id"`
	Attempt int    `json:"attempt"`
	Commit  string `json:"commit"`
	Branch  string `json:"branch"`
	Event   string `json:"event"`
}

// with returns the run with what a later answer adds: a newer attempt, or a
// field that an incomplete answer left out.
func (r seenRun) with(run seenRun) seenRun {
	r.Attempt = max(r.Attempt, run.Attempt)
	r.Branch = cmp.Or(r.Branch, run.Branch)
	r.Event = cmp.Or(r.Event, run.Event)
	return r
}

// whole reports whether the run can be told from those of a start.
func (r seenRun) whole() bool { return r.Branch != "" && r.Event != "" }

// entry is one line of the journal. Each event uses some of the fields.
type entry struct {
	Version int    `json:"v"`
	Project string `json:"project"`
	Role    string `json:"role"`
	Remote  string `json:"remote"`
	Time    string `json:"time"`
	Event   string `json:"event"`
	Nonce   string `json:"nonce"`
	// Blob is the id of the request file, so that a nonce stands for one text.
	Blob    string   `json:"blob,omitempty"`
	Kind    string   `json:"kind,omitempty"`
	Branch  string   `json:"branch,omitempty"`
	Old     string   `json:"old,omitempty"`
	New     string   `json:"new,omitempty"`
	Head    string   `json:"head,omitempty"`
	Feature string   `json:"feature,omitempty"`
	Members []string `json:"members,omitempty"`
	Word    Word     `json:"word,omitempty"`
	Detail  string   `json:"detail,omitempty"`
	Origin  string   `json:"origin,omitempty"`
	Paths   []string `json:"paths,omitempty"`
	Closed  bool     `json:"closed,omitempty"`
	// Earlier is the nonce of the request that pushed the commit before.
	Earlier string `json:"earlier,omitempty"`
	// After is the highest run id that was there before a start.
	After int64 `json:"after,omitempty"`
	// Start is the number of the start that a run belongs to, from 0.
	Start int     `json:"start,omitempty"`
	Runs  []int64 `json:"runs,omitempty"`
	// Seen are the runs of evSeen about which an answer said something new.
	Seen []seenRun `json:"seen,omitempty"`
	// Failed, Develop and DevelopReadAt are noted only by a start that writes
	// results, so that a later start can write the same result again. Failed
	// are the fitted names of the jobs that did not pass, Develop is GitHub's
	// develop as that start last read it.
	Failed        []string `json:"failed,omitempty"`
	Develop       string   `json:"develop,omitempty"`
	DevelopReadAt string   `json:"develop_read_at,omitempty"`
	// For is the nonce of the request that a result of this line answers. It is
	// there only when the start writes results, which is how a later start knows
	// that one is wanted. Result, of evWritten, is the nonce of the delivery.
	For    string `json:"result_for,omitempty"`
	Result string `json:"result,omitempty"`

	// all are the runs of the request as this line left them. They follow from
	// the lines before it and are not written.
	all []int64
}

const (
	journalName = "journal.jsonl"
	lockName    = "lock"
	maxJournal  = 64 << 20
	// spareJournal is left free under maxJournal by a command with an effect, so
	// that what follows the effect does not meet that limit. It keeps no room on
	// the disk: a disk can still be full, and then a line fails and the command
	// stops.
	spareJournal = 1 << 20
	maxLine      = 64 << 10
	// maxSeen runs fit in one line, whatever their branches are called.
	maxSeen = 32
)

var entryShape = strictjson.Shape{
	Keys: map[string][]string{"": {"v", "project", "role", "remote", "time", "event", "nonce", "blob?", "kind?", "branch?", "old?", "new?", "head?",
		"feature?", "members?", "word?", "detail?", "origin?", "paths?", "closed?", "earlier?", "after?", "start?", "runs?",
		"failed?", "develop?", "develop_read_at?", "result_for?", "result?", "seen?"},
		"seen[]": {"id", "attempt", "commit", "branch", "event"}},
	MaxDepth: 3,
}

// journal is the journal folder, with what its lines say.
type journal struct {
	dir                   string
	project, role, remote string
	now                   func() time.Time
	writable              bool
	// seen is set when this start writes results.
	seen  *reading
	state state
	// size is the length of the file when it was read.
	size int
}

// errFull keeps the journal where it is: without it a push could be made twice.
var errFull = errors.New("the journal is full; keep it, stop pushing, and settle what is open first")

// room refuses a command with an effect when the journal has no spare room. What
// only reads, or finds out how something ended, goes on.
func (j *journal) room() error {
	if j.size > maxJournal-spareJournal {
		return errFull
	}
	return nil
}

// checkFolder refuses a journal folder that anybody but the running user can
// open.
func checkFolder(dir string) error { return checkOwnFolder("the journal folder", dir) }

// checkOwnFolder refuses anything but a real folder of the running user with
// mode 0700. what names it in the error.
func checkOwnFolder(what, dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if uid, ok := ownerUID(fi); !ok || uid != uint32(os.Geteuid()) || fi.Mode() != fs.ModeDir|0o700 {
		return fmt.Errorf("%s is not a real folder of the running user with mode 0700", what)
	}
	return nil
}

// openJournal reads the journal. With writable set the caller holds the lock,
// and a line that a crash cut off is removed: its write was never synced, so
// nothing was done on the strength of it. Without it such a line is left out.
func openJournal(s Settings, writable bool, now func() time.Time) (*journal, error) {
	dir := s.Journal
	j := &journal{dir: dir, project: s.Project, role: s.Role, remote: s.readURL(), now: now, writable: writable, state: newState()}
	if err := checkFolder(dir); err != nil {
		return nil, err
	}
	data, err := readOwn(filepath.Join(dir, journalName), maxJournal)
	if errors.Is(err, fs.ErrNotExist) {
		return j, nil
	}
	if err != nil {
		return nil, fmt.Errorf("the journal: %w", err)
	}
	whole := bytes.LastIndexByte(data, '\n') + 1
	if len(data) > 0 && whole == 0 && !firstLinePrefix(s, data) {
		return nil, errors.New("the journal has no whole line to identify it")
	}
	j.size = whole
	n := -1
	for line := range bytes.Lines(data[:whole]) {
		n++
		var e entry
		if err := entryShape.Decode(line, &e); err != nil {
			return nil, fmt.Errorf("the journal, line %d: %w", n+1, err)
		}
		if e.Project != s.Project || e.Role != s.Role || e.Remote != s.readURL() {
			return nil, fmt.Errorf("the journal, line %d: different project, role or repository", n+1)
		}
		if e.Version != 1 {
			return nil, fmt.Errorf("the journal, line %d: version is not 1", n+1)
		}
		if err := j.state.add(e); err != nil {
			return nil, fmt.Errorf("the journal, line %d: %w", n+1, err)
		}
	}
	if writable && whole != len(data) {
		if err := os.Truncate(filepath.Join(dir, journalName), int64(whole)); err != nil {
			return nil, fmt.Errorf("the journal: %w", err)
		}
	}
	return j, nil
}

// firstLinePrefix reports whether data, which has no whole line, is the first
// line of the journal for these settings, cut off by a crash. Nothing was done
// on the strength of such a line. It must name the project, role and remote of
// the settings as far as it goes.
func firstLinePrefix(s Settings, data []byte) bool {
	line, err := json.Marshal(entry{Version: 1, Project: s.Project, Role: s.Role, Remote: s.readURL()})
	if err != nil {
		return false
	}
	head, _, _ := bytes.Cut(line, []byte(`"",`)) // the empty time follows the names
	return len(data) < maxLine && (bytes.HasPrefix(data, head) || bytes.HasPrefix(head, data))
}

// note adds one line and returns when it is on the disk. After an error the
// caller must stop: what follows the line must not happen.
func (j *journal) note(e entry) error {
	if !j.writable {
		return errors.New("the journal is open for reading only")
	}
	if !nonceForm.MatchString(e.Nonce) {
		return fmt.Errorf("the journal: %w", errBadNonce)
	}
	e.Project, e.Role, e.Remote = j.project, j.role, j.remote
	e.Version, e.Time = 1, stamp(j.now())
	switch {
	case j.seen == nil:
		e.Failed, e.For = nil, ""
	case e.Event != evWritten:
		e.Develop, e.DevelopReadAt = j.seen.id, j.seen.at
	}
	line, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("the journal: %w", err)
	}
	line = append(line, '\n')
	if len(line) > maxLine {
		return errors.New("the journal: a line is too long")
	}
	// The line must be readable again, or every later start would stop.
	if err := entryShape.Check(line); err != nil {
		return fmt.Errorf("the journal: %w", err)
	}
	path := filepath.Join(j.dir, journalName)
	created := false
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|oNoFollow, 0)
	if errors.Is(err, fs.ErrNotExist) {
		created = true
		f, err = os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|os.O_EXCL|oNoFollow, 0o600)
	}
	if err != nil {
		return fmt.Errorf("the journal: %w", err)
	}
	// A journal over the limit could not be read any more.
	fi, err := f.Stat()
	if err == nil && fi.Size()+int64(len(line)) > maxJournal {
		err = errFull
	}
	if err == nil {
		_, err = f.Write(line)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && (created || fi.Size() == 0) {
		err = syncDir(j.dir)
	}
	if err != nil {
		// Half a line may be in the file now. The next start removes it.
		j.writable = false
		return fmt.Errorf("the journal: %w", err)
	}
	return j.state.add(e)
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// request is what the journal knows of one nonce.
type request struct {
	Request
	blob string
	// last is the newest line that says how the request stands.
	last entry
	// open: a push was announced and its end is not known.
	open bool
	// pushed: GitHub was seen to hold the commit.
	pushed bool
	starts []*start
	// other holds the runs of the commit that belonged to no start when the
	// line was written, such as one that somebody started by hand, or is nil.
	// The oldest request that is known to have pushed the commit keeps them.
	// They can hold a pass or fail the commit, and never pass it.
	other *start
	// same is the earlier request that pushed what this one asks for, or nil.
	// This one then has no push and no run of its own.
	same *request
	// answer is the nonce that the outcomes about the push and its runs name:
	// the one of the newest request that asked for the commit.
	answer string
	// drop is the newest line about the deletion of the branch whose merge this
	// request pushed, or nil.
	drop *entry
}

// about returns an outcome with the fields of the request, for the one that
// asked last.
func (r *request) about() Outcome {
	o := about(r.Request)
	o.Nonce = r.answer
	return o
}

// lastLine returns a copy of the line last.
func (r *request) lastLine() *entry { e := r.last; return &e }

// start is one start of the test workflow for a feature, or the search for the
// run that a push to develop starts.
type start struct {
	prev    *start
	request *request
	index   int
	after   int64
	at      string // the time of the line
	// refused: GitHub said that it did not start it.
	refused bool
	runs    []int64
	many    bool
	// word is the final word of the run, or empty.
	word Word
	// line is the newest line about what became of the start, or nil.
	line *entry
}

// found reports whether the start is known to have one run.
func (s *start) found() bool { return !s.many && len(s.runs) == 1 }

// state is the journal read as a whole.
type state struct {
	byNonce map[string]*request
	order   []*request
	// tips holds for each branch the commit that was pushed to it last.
	tips map[string]string
	// held suppresses older passes until all starts have been judged together.
	held   map[string]bool
	latest map[string]*start
	// seen holds every run that a line named, with its newest attempt.
	seen map[int64]seenRun
	// due are the outcomes with a final word that a result was wanted for, each
	// as it was when its line was written. written holds the delivery nonces of
	// the results that were written, these or others.
	due     []Outcome
	written map[string]bool
}

func newState() state {
	return state{seen: map[int64]seenRun{}, latest: map[string]*start{}, held: map[string]bool{}, byNonce: map[string]*request{}, tips: map[string]string{}, written: map[string]bool{}}
}

var errBadNonce = errors.New("a nonce that is not 32 lower-case hex digits")

func (s *state) add(e entry) error {
	if !nonceForm.MatchString(e.Nonce) || (e.For != "" && !nonceForm.MatchString(e.For)) {
		return errBadNonce
	}
	r := s.byNonce[e.Nonce]
	switch e.Event {
	case evRefused, evPushIntent, evSame:
		if r == nil {
			r = &request{blob: e.Blob, answer: e.Nonce, Request: Request{Nonce: e.Nonce, Kind: e.Kind, Branch: e.Branch, Old: e.Old,
				New: e.New, Head: e.Head, Feature: e.Feature, Members: e.Members}}
			s.byNonce[e.Nonce] = r
			s.order = append(s.order, r)
		}
		if r.blob != e.Blob {
			return errors.New("a nonce with two requests")
		}
	default:
		if r == nil {
			return errors.New("an event of a request that is not known")
		}
	}
	switch e.Event {
	case evRefused:
		r.last = e
	case evPushIntent, evUnclear:
		r.open, r.last = true, e
	case evNotPushed:
		r.open, r.last = false, e
	case evPushed:
		r.open, r.pushed, r.last = false, true, e
		s.tips[r.Branch] = r.New
		if r.Kind == KindDevelop {
			s.held[r.New] = true
		}
	case evDrop, evDropped, evKept:
		if r.Kind != KindDevelop || !r.pushed {
			return errors.New("a deletion without a pushed merge")
		}
		r.drop = &e
	case evSame:
		first := s.byNonce[e.Earlier]
		if r.open || r.pushed || first == nil || !first.pushed || first.Kind != r.Kind || first.Branch != r.Branch || first.New != r.New {
			return errors.New("a repeat of a push that is not known")
		}
		r.same, r.last, first.answer = first, e, r.Nonce
	case evSeen:
		for _, run := range e.Seen {
			if run.ID <= 0 || !isCommitID(run.Commit) {
				return errors.New("a run without an id or a commit")
			}
			if known, ok := s.seen[run.ID]; ok {
				run = known.with(run)
			}
			s.seen[run.ID] = run
			s.held[run.Commit] = true
			// A second candidate holds the commit of the start it counts
			// against, before a line gives it to that start.
			if st := s.latest[run.Branch].owner(run); run.Event == eventStart && st != nil && !slices.Contains(st.runs, run.ID) {
				s.held[st.request.New] = true
			}
		}
	case evHold:
		s.held[r.New] = true
	case evClear:
		delete(s.held, r.New)
	case evStart:
		s.held[r.New] = true
		st := &start{after: e.After, at: e.Time, request: r, index: len(r.starts), prev: s.latest[r.Branch]}
		s.latest[r.Branch] = st
		r.starts = append(r.starts, st)
	case evStartNot:
		if len(r.starts) == 0 {
			return errors.New("the end of a start that is not known")
		}
		st := r.starts[len(r.starts)-1]
		st.refused, st.line = true, &e
	case evRun, evStartMany:
		if len(r.starts) == 0 && r.Kind == KindDevelop {
			// The run of a push to develop has no start of ours before it.
			r.starts = append(r.starts, &start{at: e.Time})
		}
		if e.Start < 0 || e.Start >= len(r.starts) || len(e.Runs) == 0 {
			return errors.New("a run of a start that is not known")
		}
		st := r.starts[e.Start]
		// More candidates revoke a verdict based on one run. A failure
		// remains final even if a later listing is ambiguous.
		if st.word == RunFailed {
			return errors.New("a new listing after a failed verdict")
		}
		s.held[r.New] = true
		st.word = ""
		st.many, st.runs, st.line = e.Event == evStartMany, e.Runs, &e
	case evOther:
		if !r.pushed || len(e.Runs) == 0 || r.failed() {
			return errors.New("other runs of a commit that was not pushed or that has failed")
		}
		s.held[r.New] = true
		r.other = &start{request: r, at: e.Time, runs: e.Runs, line: &e}
	case evVerdict:
		for _, st := range r.allStarts() {
			if len(e.Runs) == 1 && slices.Contains(st.runs, e.Runs[0]) {
				st.word, st.line = e.Word, &e
				if e.Word == RunPassed {
					delete(s.held, r.New)
				}
			}
		}
	case evWritten:
		if !nonceForm.MatchString(e.Result) {
			return errBadNonce
		}
		s.written[e.Result] = true
	default:
		return errors.New("an unknown event")
	}
	e.all = r.runIDs()
	if e.For != "" {
		s.due = append(s.due, s.finals(r, &e)...)
	}
	return nil
}

// finals returns the results owed at this line, both when recording it
// and when reading the journal after a crash.
func (s *state) finals(r *request, e *entry) []Outcome {
	var out []Outcome
	by := r
	if e.Event == evSame {
		by = r.same
	}
	switch e.Event {
	case evPushed, evRefused, evSame:
		if o, ok := r.noted(); ok {
			out = append(out, o)
		}
	}
	if (e.Event == evDropped || e.Event == evSame) && by.drop != nil && by.drop.Event == evDropped {
		out = append(out, by.dropOutcome(true))
	}
	if e.Event == evVerdict || e.Event == evSame {
		if failed := s.failure(by.New); failed != nil {
			// A failure answers every push of the commit at once. A
			// later repeat asks only for its own copy.
			if e.Event == evVerdict {
				for _, pushed := range s.pushedCommit(by.New) {
					o := pushed.about()
					if pushed == by {
						o.Nonce = e.For
					}
					failed.into(&o)
					out = append(out, o)
				}
				return out
			}
			o := by.about()
			failed.into(&o)
			out = append(out, o)
		} else if by.final() {
			out = append(out, by.runOutcome(by.knownRun()))
		}
	}
	for i := range out {
		out[i].Nonce = e.For
	}
	return out
}

// pushedAs returns the newest request of the kind that pushed the commit id to
// the branch, or to any when branch is empty, or nil.
func (s *state) pushedAs(kind, branch, id string) *request {
	for _, r := range slices.Backward(s.order) {
		if r.Kind == kind && r.pushed && r.New == id && (branch == "" || r.Branch == branch) {
			return r
		}
	}
	return nil
}

// pushedCommit returns every request that pushed the commit id, to whatever
// branch.
func (s *state) pushedCommit(id string) []*request {
	var rs []*request
	for _, r := range s.order {
		if r.pushed && r.New == id {
			rs = append(rs, r)
		}
	}
	return rs
}

// waits reports whether the push is asked for and neither made nor closed.
func (r *request) waits() bool { return !r.pushed && r.same == nil && !r.last.Closed }

// openDevelop returns the commits of the develop pushes that are asked for and
// neither made nor closed.
func (s *state) openDevelop() []string {
	var ids []string
	for _, r := range s.order {
		if r.Kind == KindDevelop && r.waits() {
			ids = append(ids, r.New)
		}
	}
	return ids
}

// allStarts returns the starts and, last, what holds the other runs.
func (r *request) allStarts() []*start {
	if r.other == nil {
		return r.starts
	}
	return append(slices.Clone(r.starts), r.other)
}

// runIDs returns the ids of all runs of the request, the oldest first.
func (r *request) runIDs() []int64 {
	var ids []int64
	for _, st := range r.allStarts() {
		ids = append(ids, st.runs...)
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}
