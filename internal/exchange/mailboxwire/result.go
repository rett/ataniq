package mailboxwire

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"ataniq/internal/exchange/sandboxplan"
)

// ResultVersion is the value of the key "v".
const ResultVersion = 1

// Word is what the push program says of a request: how far it came, or which
// check refused it. The list is closed.
type Word string

// The words of a result. The guide says of each what the lead does next.
const (
	WordPushed       Word = "pushed"
	WordRunStarted   Word = "run-started"
	WordRunPassed    Word = "run-passed"
	WordMalformed    Word = "malformed"
	WordNotSupported Word = "not-supported"
	WordTipMoved     Word = "tip-moved"
	WordShape        Word = "shape"
	WordNotForward   Word = "not-forward"
	WordScan         Word = "scan"
	WordOriginMoved  Word = "origin-moved"
	WordOwnerFirst   Word = "owner-first"
	WordNoRun        Word = "no-run"
	WordRunFailed    Word = "run-failed"
	WordRunBroken    Word = "run-broken"
	WordRunWaits     Word = "run-waits"
	WordReviewOpen   Word = "review-open"
	WordDevelopOpen  Word = "develop-open"
	WordUnclear      Word = "unclear"
	WordNotRead      Word = "not-read"
	WordStopped      Word = "stopped"
	// These two are about the branch of a feature whose merge was pushed.
	WordBranchDeleted Word = "branch-deleted"
	WordBranchKept    Word = "branch-kept"
)

var words = []Word{
	WordPushed, WordRunStarted, WordRunPassed, WordMalformed, WordNotSupported, WordTipMoved, WordShape,
	WordNotForward, WordScan, WordOriginMoved, WordOwnerFirst, WordNoRun, WordRunFailed, WordRunBroken,
	WordRunWaits, WordReviewOpen, WordDevelopOpen, WordUnclear, WordNotRead, WordStopped,
	WordBranchDeleted, WordBranchKept,
}

// Words returns the closed list of the words of a result.
func Words() []Word { return slices.Clone(words) }

// The limits of the keys "detail", "branch", "runs" and "failed".
const (
	MaxDetail      = 32
	MaxFeatureName = 63
	MaxRuns        = 8
	MaxFailed      = 8
	MaxJobName     = 40
)

// maxRun is the highest number of a run: the highest whole number that every
// JSON reader keeps exact.
const maxRun = 1<<53 - 1

// timeForm is the one form of a time: UTC, whole seconds.
const timeForm = "2006-01-02T15:04:05Z"

// Result is the body of a delivery of the kind "result". Every key is always
// there. A value that does not exist is the empty string or the empty list.
type Result struct {
	// V is [ResultVersion].
	V int `json:"v"`
	// Nonce is the nonce of the delivery.
	Nonce string `json:"nonce"`
	// Project and Role name the lead whose request this is, as
	// [sandboxplan.ValidName] has it. The delivering side takes no other one.
	Project string `json:"project"`
	Role    string `json:"role"`
	// Request is the nonce of the lead's request that the result answers, in
	// the same form, or empty when it answers none. The lead finds its answer
	// by it.
	Request string `json:"request"`
	// Word says how far the request came or which check refused it.
	Word Word `json:"word"`
	// Detail is empty or one fixed word that says more, [a-z][a-z-]{0,31}. The
	// program that makes the result chooses it. It is never a sentence.
	Detail string `json:"detail"`
	// Branch is empty, "develop" or "feature/NAME".
	Branch string `json:"branch"`
	// New is the commit that was pushed or meant to be. [WordPushed],
	// [WordRunStarted] and [WordRunPassed] have one. With [WordBranchDeleted] and
	// [WordBranchKept] it is the commit that the branch was pushed at.
	New string `json:"new"`
	// Origin is the commit that the branch was at on the origin. With
	// [WordOriginMoved] an empty one says that the branch is gone.
	Origin string `json:"origin"`
	// Runs are the numbers of the runs of the checks, at most [MaxRuns],
	// ascending.
	Runs []int64 `json:"runs"`
	// Failed names the jobs that did not pass, at most [MaxFailed] names of
	// [a-z0-9-], each of at most [MaxJobName] bytes. Only [WordRunFailed] and
	// [WordRunBroken] have any.
	Failed []string `json:"failed"`
	// Develop is the commit that develop was at, and DevelopReadAt when that
	// was read. Both are there or neither.
	Develop       string `json:"develop"`
	DevelopReadAt string `json:"develop_read_at"`
	// At is when the result was made.
	At string `json:"at"`
}

// ErrResult is the error for a result outside the one form.
var ErrResult = errors.New("mailboxwire: not a result in the one form")

// ResultTime writes a time as a result holds it.
func ResultTime(t time.Time) string { return t.UTC().Format(timeForm) }

func (r Result) valid() bool {
	switch {
	case r.V != ResultVersion, !ValidNonce(r.Nonce), r.Request != "" && !ValidNonce(r.Request),
		!sandboxplan.ValidName(r.Project), !sandboxplan.ValidName(r.Role),
		!slices.Contains(words, r.Word),
		r.Detail != "" && !isDetail(r.Detail), r.Branch != "" && !isBranch(r.Branch),
		r.New != "" && !isCommit(r.New), r.Origin != "" && !isCommit(r.Origin),
		r.New == "" && slices.Contains([]Word{WordPushed, WordRunStarted, WordRunPassed}, r.Word),
		!areRuns(r.Runs), len(r.Failed) > MaxFailed,
		len(r.Failed) > 0 && r.Word != WordRunFailed && r.Word != WordRunBroken,
		(r.Develop == "") != (r.DevelopReadAt == ""),
		r.Develop != "" && (!isCommit(r.Develop) || !isTime(r.DevelopReadAt)),
		!isTime(r.At):
		return false
	}
	return !slices.ContainsFunc(r.Failed, func(s string) bool { return !isJobName(s) })
}

// FormatResult returns the one form of r: a JSON object on one line, the keys
// in the order of [Result], and a newline. It refuses a value outside the
// grammar with [ErrResult].
func FormatResult(r Result) ([]byte, error) {
	if !r.valid() {
		return nil, ErrResult
	}
	if r.Runs == nil {
		r.Runs = []int64{}
	}
	if r.Failed == nil {
		r.Failed = []string{}
	}
	b, err := json.Marshal(r)
	if err != nil || len(b)+1 > MaxBody(KindResult) {
		return nil, ErrResult
	}
	return append(b, '\n'), nil
}

// ParseResult reads a result. It accepts exactly the bytes that
// [FormatResult] writes and refuses everything else with [ErrResult].
func ParseResult(body []byte) (Result, error) {
	if len(body) > MaxBody(KindResult) {
		return Result{}, ErrResult
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var r Result
	if dec.Decode(&r) != nil {
		return Result{}, ErrResult
	}
	// The decoder lets through what the comparison does not: a doubled or a
	// missing key, one in other letters, null, other spacing, an escaped
	// character and bytes after the object.
	want, err := FormatResult(r)
	if err != nil || !bytes.Equal(want, body) {
		return Result{}, ErrResult
	}
	return r, nil
}

func isCommit(s string) bool { return lowerHex(s, 40) || lowerHex(s, 64) }

func isTime(s string) bool {
	t, err := time.Parse(timeForm, s)
	return err == nil && t.Format(timeForm) == s
}

func isJobName(s string) bool {
	return s != "" && len(s) <= MaxJobName && only(s, "abcdefghijklmnopqrstuvwxyz0123456789-")
}

// isDetail reports whether s is [a-z][a-z-]{0,31}.
func isDetail(s string) bool {
	return s != "" && len(s) <= MaxDetail && s[0] != '-' && only(s, "abcdefghijklmnopqrstuvwxyz-")
}

// isBranch reports whether s is a branch that a result may name: develop, or a
// feature branch whose name is also one that git takes.
func isBranch(s string) bool {
	if s == "develop" {
		return true
	}
	name, ok := strings.CutPrefix(s, "feature/")
	return ok && name != "" && len(name) <= MaxFeatureName && only(name, "abcdefghijklmnopqrstuvwxyz0123456789.-_") &&
		!strings.ContainsAny(name[:1], ".-_") && !strings.Contains(name, "..") &&
		!strings.HasSuffix(name, ".lock") && !strings.HasSuffix(name, ".")
}

// areRuns reports whether the numbers are at most [MaxRuns] numbers of runs,
// each higher than the one before.
func areRuns(runs []int64) bool {
	last := int64(0)
	for _, n := range runs {
		if n <= last || n > maxRun {
			return false
		}
		last = n
	}
	return len(runs) <= MaxRuns
}

// only reports whether every byte of s is one of the ASCII set.
func only(s, set string) bool {
	for i := 0; i < len(s); i++ {
		if strings.IndexByte(set, s[i]) < 0 {
			return false
		}
	}
	return true
}
