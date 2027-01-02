package phoneapp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"ataniq/internal/exchange/leadtext"
	"ataniq/internal/localask"
	"ataniq/internal/localjobs"
)

const (
	maxResults = 10
	maxStart   = 160 // characters of a text in a list
	maxRows    = 3   // rows of a question in a list
	manyEmpty  = 3   // empty lines in a row that the page counts instead
	maxList    = 100 // rows of a list in the page
	stopWait   = 20 * time.Second
)

var questionID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// part is a piece of agent text. Mark says that it stands for a character that
// could not be shown as it is.
type part struct {
	Text string
	Mark bool
}

// escape is what leadtext and localask write for such a character. A backslash
// in such a text always begins one.
var escape = regexp.MustCompile(`\\(?:x[0-9a-fA-F]{2}|u\{[0-9a-fA-F]+\}|.)`)

func parts(line string) []part {
	var list []part
	done := 0
	for _, m := range escape.FindAllStringIndex(line, -1) {
		if m[0] > done {
			list = append(list, part{Text: line[done:m[0]]})
		}
		list = append(list, part{line[m[0]:m[1]], true})
		done = m[1]
	}
	if done < len(line) {
		list = append(list, part{Text: line[done:]})
	}
	return list
}

// start is the beginning of a text for a list.
func start(s string) string {
	if r := []rune(s); len(r) > maxStart {
		return string(r[:maxStart]) + "…"
	}
	return s
}

// row is a line of a field, or a run of empty lines.
type row struct {
	N     int    // the number of the line, or of the first line of the run
	Text  string // the agent's
	Empty int    // how many lines the run has, 0 for a line
}

// numbered is a field as the page shows it. The numbers stand left of the text
// of the agent, so that the end of a line and a wrap look different.
type numbered struct {
	Rows []row
	One  bool // the field is one line, which gets no number
	Wide bool // a number has three digits or more
	More bool // the rows are only the first ones
}

func number(lines []string) numbered { return numberFirst(lines, len(lines)) }

// numberFirst is number for the first rows, at most most of them.
func numberFirst(lines []string, most int) numbered {
	v := numbered{One: len(lines) == 1}
	for i := 0; i < len(lines) && len(v.Rows) < most; i++ {
		end := i
		for end < len(lines) && lines[end] == "" {
			end++
		}
		if end-i >= manyEmpty {
			v.Rows = append(v.Rows, row{N: i + 1, Empty: end - i})
			i = end - 1
			continue
		}
		v.Rows = append(v.Rows, row{N: i + 1, Text: lines[i]})
	}
	v.Wide = len(v.Rows) > 0 && v.Rows[len(v.Rows)-1].N > 99
	return v
}

// lists cuts rows into lists that stand below each other and look like one. In a
// single list of many thousand rows with numbers of their own, a browser needs
// minutes for the numbers.
func lists(rows []row) [][]row { return slices.Collect(slices.Chunk(rows, maxList)) }

// preview is the beginning of a field for the list of questions.
func preview(lines []string) numbered {
	if len(lines) == 1 && lines[0] == "" {
		return numbered{}
	}
	v := numberFirst(lines, maxRows+1) // the list is made anew every few seconds
	room := maxStart
	for i := range v.Rows {
		r := []rune(v.Rows[i].Text)
		if i == maxRows || room == 0 && len(r) > 0 {
			v.Rows, v.More = v.Rows[:i], true
			break
		}
		if len(r) > room {
			v.Rows[i].Text = string(r[:room]) + "…"
			v.Rows, v.More = v.Rows[:i+1], i+1 < len(v.Rows)
			break
		}
		room -= len(r)
	}
	return v
}

// wants says in plain words what a question is about. The names are those of the
// client's own tools, and they come from the agent: the words only help to read a
// question, and the answer is for the whole text below them.
var wants = map[string]string{
	"Bash":         "Run a command",
	"Write":        "Write a file",
	"Edit":         "Change a file",
	"MultiEdit":    "Change a file",
	"NotebookEdit": "Change a file",
	"Read":         "Read a file",
	"WebFetch":     "Open a website",
	"WebSearch":    "Search the web",
}

func want(tool string) string {
	if words, ok := wants[tool]; ok {
		return words
	}
	return "Use a tool"
}

// fieldWords are the plain words for the inputs of those tools. Any other field
// has only its own name, in a type that no word of the app has.
var fieldWords = map[string]string{
	"command":     "Command",
	"description": "What it says it is for",
	"file_path":   "File",
	"content":     "Content",
	"url":         "Address",
}

type questionRow struct {
	ID, Agent, Tool, Left string
	Start                 numbered
}

type agentRow struct {
	Name, Shown, State, Job string
	Busy                    bool
}

type resultRow struct {
	Agent, Outcome, When, Start string
	Good                        bool
	Lines                       []string // the whole text, if Start is not
}

type homeView struct {
	Questions           []questionRow
	Agents              []agentRow
	Results             []resultRow
	NoAgents, NoResults bool   // they could not be read
	NoticeKey           string // empty without notices
}

func (a *App) home(w http.ResponseWriter, r *http.Request, _ session) {
	now := a.cfg.Clock.Now()
	var v homeView
	for _, p := range a.cfg.Questions.List() {
		row := questionRow{ID: p.ID, Agent: p.Agent, Tool: p.Tool, Left: left(p.Ends.Sub(now))}
		if len(p.Fields) > 0 {
			row.Start = preview(p.Fields[0].Lines)
		}
		v.Questions = append(v.Questions, row)
	}
	agents, err := a.cfg.Agents.List(r.Context())
	if err != nil {
		v.NoAgents = true
		a.cfg.Log("the agents cannot be read: " + err.Error())
	}
	for _, g := range agents {
		row := agentRow{Name: g.Name, Shown: leadtext.EscapeName(g.Name), State: "asleep", Busy: g.State.canStop()}
		switch g.State {
		case Running:
			row.State = "running"
		case Working:
			row.State, row.Job = "working on a job", start(leadtext.Escape(g.Job))
		case Stopping:
			row.State = "being stopped"
		}
		v.Agents = append(v.Agents, row)
	}
	results, err := a.cfg.Agents.Results(r.Context())
	if err != nil {
		v.NoResults = true
		a.cfg.Log("the results cannot be read: " + err.Error())
	}
	for _, res := range results[:min(len(results), maxResults)] {
		v.Results = append(v.Results, newResultRow(res, now))
	}
	if a.push != nil {
		v.NoticeKey = a.push.key
	}
	a.show(w, r, "home", view{Title: "Ataniq", Token: a.token(cookie(r, sessionCookie)), Data: v})
}

func newResultRow(res Result, now time.Time) resultRow {
	text := strings.TrimSpace(res.Run.Text)
	row := resultRow{
		Agent: leadtext.EscapeName(res.Agent), Outcome: string(res.Run.Outcome),
		Good: res.Run.Outcome == localjobs.Done, When: clock(res.Run.End, now),
		Start: start(leadtext.Escape(strings.ReplaceAll(text, "\n", " "))),
	}
	if strings.Contains(text, "\n") || strings.HasSuffix(row.Start, "…") {
		for line := range strings.SplitSeq(text, "\n") {
			row.Lines = append(row.Lines, leadtext.Escape(line))
		}
	}
	return row
}

func left(d time.Duration) string {
	if d >= time.Hour {
		return fmt.Sprintf("%d h left", d/time.Hour)
	}
	return fmt.Sprintf("%d min left", max(d, 0)/time.Minute)
}

// clock is t in the time zone of this machine, with the day if it is not today.
func clock(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	if t.Format(time.DateOnly) == now.Format(time.DateOnly) {
		return t.Format("15:04")
	}
	return t.Format("Mon 2 Jan, 15:04")
}

type questionView struct {
	localask.Pending
	Until   string
	LeftOut bool   // some field is not shown
	Over    string // why there is nothing to answer
}

func (a *App) question(w http.ResponseWriter, r *http.Request, _ session) {
	id := r.PathValue("id")
	v := view{Title: "Question", Token: a.token(cookie(r, sessionCookie))}
	list := a.cfg.Questions.List()
	i := slices.IndexFunc(list, func(p localask.Pending) bool { return p.ID == id })
	if i < 0 {
		v.Data = questionView{Over: a.ended(id)}
	} else {
		q := questionView{
			Pending: list[i],
			// Always with the day: text that changes at midnight would load the
			// page again under the finger.
			Until:   list[i].Ends.Local().Format("Mon 15:04"),
			LeftOut: !list[i].Whole() && !list[i].Cut,
		}
		v.Data, v.Key = q, strings.Join([]string{"question", q.Digest, q.Until, v.Token}, "\n")
	}
	a.show(w, r, "question", v)
}

// ended says how a question ended.
func (a *App) ended(id string) string {
	history := a.cfg.Questions.History()
	i := slices.IndexFunc(history, func(d localask.Decided) bool { return d.ID == id })
	if i < 0 {
		return "This question has ended. The agent took it back, or it is an old one."
	}
	d := history[i]
	if d.Result == localask.TimedOut {
		return "Nobody answered in time. That counts as no."
	}
	where := "on the computer"
	if d.Who == Who {
		where = "on the phone"
	}
	if d.Result == localask.Allowed {
		return "This was allowed " + where + "."
	}
	return "The answer was no, given " + where + "."
}

func (a *App) answer(w http.ResponseWriter, r *http.Request, s session) {
	id, word := r.PostForm.Get("id"), r.PostForm.Get("answer")
	if !questionID.MatchString(id) || word != "allow" && word != "no" {
		http.Error(w, "This form cannot be read.", http.StatusBadRequest)
		return
	}
	if err := a.cfg.Questions.Answer(id, r.PostForm.Get("digest"), word == "allow", Who); err != nil {
		// The page of the question says what became of it.
		http.Redirect(w, r, "/question/"+id+"?done=not-taken", http.StatusSeeOther)
		return
	}
	a.log(r, "the question %s got the answer %q from the passkey %s", id, word, s.key)
	http.Redirect(w, r, "/?done="+word, http.StatusSeeOther)
}

// busyAgent returns the agent with this name if there is something to stop.
func (a *App) busyAgent(ctx context.Context, name string) (agentRow, bool) {
	agents, err := a.cfg.Agents.List(ctx)
	if err != nil {
		a.cfg.Log("the agents cannot be read: " + err.Error())
	}
	ok := slices.ContainsFunc(agents, func(g Agent) bool { return g.Name == name && g.State.canStop() })
	return agentRow{Name: name, Shown: leadtext.EscapeName(name)}, ok
}

// stopPage asks again, because the list can move under the finger.
func (a *App) stopPage(w http.ResponseWriter, r *http.Request, _ session) {
	row, ok := a.busyAgent(r.Context(), r.URL.Query().Get("agent"))
	if !ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	a.show(w, r, "stop", view{Title: "Stop", Token: a.token(cookie(r, sessionCookie)), Data: row})
}

func (a *App) stop(w http.ResponseWriter, r *http.Request, s session) {
	ctx, cancel := context.WithTimeout(r.Context(), stopWait)
	defer cancel()
	row, ok := a.busyAgent(ctx, r.PostForm.Get("agent"))
	if !ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	done := "stopped"
	switch err := a.cfg.Agents.Stop(ctx, row.Name); {
	case err == nil:
		a.log(r, "the agent %s was stopped with the passkey %s", row.Shown, s.key)
	case errors.Is(err, ErrStopping):
		done = "stopping"
		a.log(r, "the agent %s is being stopped with the passkey %s", row.Shown, s.key)
	default:
		done = "not-stopped"
		a.log(r, "the agent %s could not be stopped: %v", row.Shown, err)
	}
	http.Redirect(w, r, "/?done="+done, http.StatusSeeOther)
}
