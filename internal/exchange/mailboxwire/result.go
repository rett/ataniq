package mailboxwire

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

// ResultVersion is the value of the key "v".
const ResultVersion = 1

// Outcome is what became of the push itself.
type Outcome string

// The outcomes of a push.
const (
	// Pushed: the branch is at the new commit.
	Pushed Outcome = "pushed"
	// Refused: a check refused before anything was pushed.
	Refused Outcome = "refused"
	// Failed: the push was tried and the branch did not move.
	Failed Outcome = "failed"
	// Unclear: nobody can tell whether the branch moved.
	Unclear Outcome = "unclear"
)

// RunOutcome is what became of the run of the checks on the new commit.
type RunOutcome string

// The outcomes of a run.
const (
	// RunNone: there is no run, or none was found.
	RunNone RunOutcome = "none"
	// RunRunning: the run has not ended.
	RunRunning   RunOutcome = "running"
	RunSuccess   RunOutcome = "success"
	RunFailure   RunOutcome = "failure"
	RunCancelled RunOutcome = "cancelled"
	RunTimedOut  RunOutcome = "timed-out"
)

// The limits of the key "failed".
const (
	MaxFailed  = 8
	MaxJobName = 40
)

// maxRun is the highest number of a run: the highest whole number that every
// JSON reader keeps exact.
const maxRun = 1<<53 - 1

// timeForm is the one form of a time: UTC, whole seconds.
const timeForm = "2006-01-02T15:04:05Z"

// Result is the body of a delivery of the kind "result". Every key is always
// there. A value that does not exist is the empty string (New, Develop,
// DevelopReadAt), 0 (Run), "none" (RunOutcome) or the empty list (Failed).
type Result struct {
	// V is [ResultVersion].
	V int `json:"v"`
	// Nonce is the nonce of the delivery.
	Nonce string `json:"nonce"`
	// Outcome is what became of the push.
	Outcome Outcome `json:"outcome"`
	// New is the commit that was pushed or meant to be; a pushed result has
	// one.
	New string `json:"new"`
	// Run is the number of the run on New, and RunOutcome what became of it.
	// The number is 0 exactly when the outcome is "none".
	Run        int64      `json:"run"`
	RunOutcome RunOutcome `json:"run_outcome"`
	// Failed names the jobs that did not pass, at most [MaxFailed] names of
	// [a-z0-9-], each of at most [MaxJobName] bytes. Only a run that ended
	// without success has any.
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

var (
	outcomes    = []Outcome{Pushed, Refused, Failed, Unclear}
	runOutcomes = []RunOutcome{RunNone, RunRunning, RunSuccess, RunFailure, RunCancelled, RunTimedOut}
	runNotWell  = []RunOutcome{RunFailure, RunCancelled, RunTimedOut}
)

func (r Result) valid() bool {
	switch {
	case r.V != ResultVersion, !ValidNonce(r.Nonce), !slices.Contains(outcomes, r.Outcome),
		r.New != "" && !isCommit(r.New), r.Outcome == Pushed && r.New == "",
		r.Run < 0, r.Run > maxRun, !slices.Contains(runOutcomes, r.RunOutcome),
		(r.Run == 0) != (r.RunOutcome == RunNone),
		len(r.Failed) > MaxFailed, len(r.Failed) > 0 && !slices.Contains(runNotWell, r.RunOutcome),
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
	if s == "" || len(s) > MaxJobName {
		return false
	}
	for i := 0; i < len(s); i++ {
		if (s[i] < 'a' || s[i] > 'z') && (s[i] < '0' || s[i] > '9') && s[i] != '-' {
			return false
		}
	}
	return true
}
