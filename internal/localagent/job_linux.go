package localagent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"ataniq/internal/leadsandbox/profile"
)

// A job is a run without a screen: the client gets one prompt, does what it says
// and ends.
const (
	// jobFile lies in the agent's folder for assignments, which the sandbox has
	// read-only at the same place for every agent.
	jobFile   = "job.md"
	jobInside = profile.AssignmentInside + "/" + jobFile
	maxJob    = 64 << 10

	// jobPrompt is all that a command line says of a job.
	jobPrompt = "Your job is in the file " + jobInside + ". Read the whole file first, then do what it says. Nobody is at the screen, so do not wait for an answer."

	// JobCols and JobRows are the size of the terminal of a job, the largest that a
	// holder takes. The client's answer is one line, and JobResult finds it only
	// when it fits on the screen.
	JobCols = 500
	JobRows = 200

	// finalFile is the holder's record of an agent that ended: session.FinalName. A
	// test compares the two.
	finalFile = "final.json"
	maxFinal  = 2 << 20
)

// JobCommandLine is what runs in the sandbox for a job. The client may spend cents
// of a US dollar on it, or with 0 any amount.
func (a Agent) JobCommandLine(goOn bool, cents uint64) []string {
	c := theClient()
	out := slices.Clone(a.Argv)
	for _, arg := range c.Job.Arguments {
		switch arg {
		case promptSlot:
			arg = jobPrompt
		case folderSlot:
			arg = profile.AssignmentInside
		}
		out = append(out, arg)
	}
	if cents > 0 {
		out = append(out, c.Job.Limit, fmt.Sprintf("%d.%02d", cents/100, cents%100))
	}
	if goOn {
		out = append(out, a.Continue)
	}
	return out
}

func jobPath(name string) string { return path.Join("agents", name, "assignment", jobFile) }

// WriteJob gives the agent the text of its next job, in the place of the one
// before. The caller keeps the agent from running: a client at work would see the
// new text. No error holds a part of it.
func (s *Store) WriteJob(name, text string) error {
	switch {
	case strings.TrimSpace(text) == "":
		return refuse(nil, "the job is empty")
	case len(text) > maxJob:
		return refuse(nil, "the job has %d bytes, and a job has at most %d", len(text), maxJob)
	case !utf8.ValidString(text) || strings.ContainsRune(text, 0):
		return refuse(nil, "the job is not text")
	}
	if _, err := s.sealedRecord(name); err != nil {
		return err
	}
	t, unlock, err := s.change(name)
	if err != nil {
		return err
	}
	defer unlock()
	return s.replace(t, jobPath(name), []byte(text))
}

// CheckJob refuses an agent that has no job to do.
func (a Agent) CheckJob() error {
	t, err := openTree(a.State)
	if err != nil {
		return err
	}
	defer t.Close()
	_, err = t.readOwn("assignment/"+jobFile, maxJob)
	if errors.Is(err, fs.ErrNotExist) {
		return refuse(err, "the agent %q has no job", a.Name)
	}
	if err != nil {
		return refuse(err, "the job of the agent %q cannot be read: %v", a.Name, err)
	}
	return nil
}

// JobResult is how a job ended.
type JobResult struct {
	// Exit is the exit status of the sandbox, which is the client's: 128 and the
	// number of the signal that ended it, or -1 when it is not known.
	Exit int
	// Answer is the JSON object with which the client ended, or nil when it is not
	// on the last screen. The agent can have written it itself: show it as the
	// agent's words, and decide nothing by it.
	Answer json.RawMessage
}

// JobAnswer is what the client says in JobResult.Answer.
type JobAnswer struct {
	// Failed says that the job did not come to a good end, and OverLimit that it
	// reached the limit of what it may spend.
	Failed, OverLimit bool
	Text              string
	Errors            []string
	Cost              *float64 // in US dollars, or nil
}

// Said reads the answer. It is false when there is none, or one that cannot be read.
func (r JobResult) Said() (JobAnswer, bool) {
	var object map[string]json.RawMessage
	if r.Answer == nil || json.Unmarshal(r.Answer, &object) != nil {
		return JobAnswer{}, false
	}
	words := theClient().Job.Answer
	var said JobAnswer
	kind := ""
	for name, to := range map[string]any{
		words.Kind: &kind, words.Failed: &said.Failed, words.Text: &said.Text, words.Errors: &said.Errors, words.Cost: &said.Cost,
	} {
		if value, ok := object[name]; ok && json.Unmarshal(value, to) != nil {
			return JobAnswer{}, false
		}
	}
	said.Failed = said.Failed || kind != "" && kind != words.Success
	said.OverLimit = kind == words.OverLimit
	return said, true
}

// JobResult reads how the start with the epoch ended, once its holder has ended. It
// takes that from the holder's final record, which the sandbox does not have.
func (a Agent) JobResult(epoch uint64) (JobResult, error) {
	t, err := openTree(a.HolderState)
	if err != nil {
		return JobResult{}, err
	}
	defer t.Close()
	data, err := t.readOwn(finalFile, maxFinal)
	if errors.Is(err, fs.ErrNotExist) {
		return JobResult{}, refuse(err, "nothing says how the job of the agent %q ended", a.Name)
	}
	if err != nil {
		return JobResult{}, refuse(err, "the record of how the job of the agent %q ended cannot be read: %v", a.Name, err)
	}
	var is struct {
		Epoch string `json:"epoch"`
		Facts struct {
			Status *struct {
				Status int `json:"status"`
			} `json:"status"`
		} `json:"facts"`
		Screen struct {
			Cols int    `json:"cols"`
			Text string `json:"text"`
		} `json:"screen"`
	}
	if err := json.Unmarshal(data, &is); err != nil {
		return JobResult{}, refuse(err, "the record of how the job of the agent %q ended is damaged", a.Name)
	}
	if is.Epoch != strconv.FormatUint(epoch, 10) {
		return JobResult{}, refuse(nil, "the last record of the agent %q is of another start", a.Name)
	}
	out := JobResult{Exit: -1, Answer: theClient().answer(is.Screen.Text, is.Screen.Cols)}
	if is.Facts.Status != nil {
		out.Exit = is.Facts.Status.Status
	}
	return out, nil
}

// answer finds the last answer of a job on a screen, or gives nil. The screen has a
// long line as several rows and does not say where they were one. Blanks at the end
// of a row are lost: a row of ASCII gets them back, and in another one a blank in
// the answer's text can be missing.
func (c client) answer(screen string, cols int) json.RawMessage {
	rows := strings.Split(screen, "\n")
	if cols < 1 || cols > JobCols || len(rows) > JobRows {
		return nil // no holder has such a screen, and the search would take long
	}
	for i, row := range rows {
		if len(row) < cols && !strings.ContainsFunc(row, func(r rune) bool { return r >= utf8.RuneSelf }) {
			rows[i] = row + strings.Repeat(" ", cols-len(row))
		}
	}
	for i, row := range slices.Backward(rows) {
		if !strings.HasPrefix(row, "{") {
			continue
		}
		var object json.RawMessage
		var members map[string]json.RawMessage
		kind := ""
		if json.NewDecoder(strings.NewReader(strings.Join(rows[i:], ""))).Decode(&object) == nil &&
			json.Unmarshal(object, &members) == nil &&
			json.Unmarshal(members[c.Job.Answer.Type], &kind) == nil && kind == c.Job.Answer.Final {
			return object
		}
	}
	return nil
}
