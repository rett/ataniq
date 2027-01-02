package phoneapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/localask"
	"ataniq/internal/localjobs"
)

func has(t *testing.T, page string, words ...string) {
	t.Helper()
	for _, s := range words {
		if !strings.Contains(page, s) {
			t.Errorf("the page does not have %q:\n%s", s, page)
		}
	}
}

func hasNot(t *testing.T, page string, words ...string) {
	t.Helper()
	for _, s := range words {
		if strings.Contains(page, s) {
			t.Errorf("the page has %q:\n%s", s, page)
		}
	}
}

func TestHome(t *testing.T) {
	w := newWorld(t, nil)
	b, _ := w.signedIn()
	has(t, b.get("/").Body.String(), "No question waits.", "No job has run yet.", "working on a job", "Read inbox/ and write today.md", "Stop site")
	hasNot(t, b.get("/").Body.String(), "Stop books", `id="notices"`)

	w.ask("notes", "Bash", `{"command":"echo `+strings.Repeat("long ", 100)+`THE-END"}`)
	w.agents.results = []Result{
		{"notes", localjobs.Run{End: w.now, Outcome: localjobs.Done, Text: "First <b>line</b>.\nSecond \u202eline."}},
		{"site", localjobs.Run{End: w.now.Add(-48 * time.Hour), Outcome: localjobs.TimeLimit}},
	}
	page := b.get("/").Body.String()
	has(t, page, "12 h left", "echo long", "…", "First &lt;b&gt;line&lt;/b&gt;.", `<mark>\u{202E}</mark>`, `class="bad">time limit`)
	hasNot(t, page, "THE-END", "<b>", "\u202e")
	if q, a, r := strings.Index(page, "Questions"), strings.Index(page, ">Agents"), strings.Index(page, "Last results"); q > a || a > r {
		t.Error("the questions are not first")
	}
	w.pass(11*time.Hour + 30*time.Minute)
	has(t, b.get("/").Body.String(), "30 min left")

	w.agents.err = errors.New("no answer")
	has(t, b.get("/").Body.String(), "The agents cannot be read now.", "The results cannot be read now.")
}

// An open page is told when something changed, and only then.
func TestState(t *testing.T) {
	local := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = local })
	w := newWorld(t, nil)
	w.pass(16*time.Hour + 30*time.Minute) // so that the hour below goes over midnight
	b, _ := w.signedIn()
	shown := regexp.MustCompile(`data-state="([0-9a-f]{64})"`)
	state := func(path string) string {
		r := request(http.MethodGet, path, "")
		r.Header.Set("X-State", "1")
		return b.send(r).Body.String()
	}
	if got := shown.FindStringSubmatch(b.get("/?done=stopped").Body.String()); got == nil || got[1] != state("/") {
		t.Errorf("the page says %v, the state is %s", got, state("/"))
	}
	// Otherwise the page would load itself again and again, under the finger on Allow.
	agree := func(when, path string) {
		t.Helper()
		if got := shown.FindStringSubmatch(b.get(path).Body.String()); got == nil || got[1] != state(path) {
			t.Errorf("%s: the page %s says %v, its state is %s", when, path, got, state(path))
		}
	}
	old := state("/")
	p, end, result := w.ask("notes", "Bash", `{"command":"true"}`)
	if state("/") == old {
		t.Error("a new question did not change the state")
	}
	old = state("/question/" + p.ID)
	agree("open", "/question/"+p.ID)
	w.pass(time.Hour)
	w.ask("site", "Bash", `{"command":"true"}`)
	if state("/question/"+p.ID) != old {
		t.Error("the open question changed without a reason")
	}
	end()
	<-result
	if state("/question/"+p.ID) == old {
		t.Error("the end of the question did not change its page")
	}
	agree("ended", "/question/"+p.ID)
}

func TestQuestionPage(t *testing.T) {
	w := newWorld(t, nil)
	b, _ := w.signedIn()
	p, _, _ := w.ask("notes", "Bash", `{"command":"echo \"<script>alert(1)</script>\"\nrm \u202e-rf  x\u200b","note":"</div><form action=//evil.test>"}`)
	page := b.get("/question/" + p.ID).Body.String()
	has(t, page, "notes asks", "This comes from the agent", "/work/notes", "It waits until", p.Digest,
		"&lt;script&gt;alert(1)&lt;/script&gt;", `<li class="line" value="2">rm `, `<mark>\u{202E}</mark>`, `<mark>\u{200B}</mark>`, "-rf  x",
		"Some characters were replaced", `id="allow"`, "disabled")
	hasNot(t, page, "<script>alert", "\u202e", "\u200b", "<form action=//evil", "not shown", "only say no", `<mark>\n</mark>`)
	if strings.Index(page, "This comes from the agent") > strings.Index(page, "/work/notes") {
		t.Error("the agent's text stands above its label")
	}

	p, _, _ = w.ask("notes", "Write", `{"file_path":"/work/a","content":"`+strings.Repeat("y", 70000)+`"}`)
	page = b.get("/question/" + p.ID).Body.String()
	has(t, page, "<mark>70000 bytes are not shown here</mark>", "Something is not shown because it is too long, so you can only say no.", `value="no"`)
	hasNot(t, page, `id="allow"`, `id="hint"`)

	p, _, _ = w.ask("notes", "Bash", `{"command":"`+strings.Repeat("z", 70000)+`"}`)
	page = b.get("/question/" + p.ID).Body.String()
	has(t, page, "you can only say no", "<mark>The rest is not shown</mark>", `value="no"`)
	hasNot(t, page, `id="allow"`)
}

// A text of the greatest length is shown to its end, in a page that a phone can
// still load. The looks at its state do not make it again.
func TestLongestQuestion(t *testing.T) {
	w := newWorld(t, nil)
	b, _ := w.signedIn()
	room := localask.MaxShown - len("Write"+"/work/notes"+"file_path"+"/work/a"+"content")
	for name, text := range map[string]string{
		"lines of code": strings.Repeat("if err != nil { return err }\n", room/29-1) + "THE-END",
		// No other text has more rows.
		"short lines": strings.Repeat("x\n\n\n", room/4-2) + "THE-END",
		"one line":    strings.Repeat("x", room-len("THE-END")) + "THE-END",
	} {
		quoted, _ := json.Marshal(text)
		p, end, result := w.ask("notes", "Write", `{"file_path":"/work/a","content":`+string(quoted)+`}`)
		page := b.get("/question/" + p.ID).Body.String()
		_, after, ok := strings.Cut(page, "THE-END</")
		if !ok || !strings.Contains(after, `id="end"`) || !strings.Contains(after, `id="allow"`) || strings.Contains(page, "not shown") {
			t.Errorf("%s: the page is not whole", name)
		}
		if n, lines := strings.Count(page, `<li class="line"`), strings.Count(text, "\n"); lines > 0 && n != lines+1 {
			t.Errorf("%s: %d lines, want %d", name, n, lines+1)
		}
		for list := range strings.SplitSeq(page, "<ol ") {
			if n := strings.Count(list, "<li "); n > 200 {
				t.Errorf("%s: a list has %d rows, which takes a browser too long", name, n)
			}
		}
		if len(page) > 2<<20 {
			t.Errorf("%s: the page has %d bytes", name, len(page))
		}
		r := request(http.MethodGet, "/question/"+p.ID, "")
		r.Header.Set("X-State", "1")
		if n := testing.AllocsPerRun(1, func() { b.send(r.Clone(t.Context())) }); n > 5000 {
			t.Errorf("%s: a look at the state makes the page: %v allocations", name, n)
		}
		end()
		<-result
	}
}

// line and gap are a line of the agent and a note of the app, as a page has them.
func line(n int, text string) string {
	return fmt.Sprintf(`<li class="line" value="%d">%s</li>`, n, text)
}

func gap(n, empty int) string {
	return fmt.Sprintf(`<li class="gap" value="%d">%d empty lines</li>`, n, empty)
}

// A command of several lines is no reason for a warning, and each of its lines
// has a number that a wrapped one does not get. One line alone has none.
func TestLinesOnThePage(t *testing.T) {
	w := newWorld(t, nil)
	b, _ := w.signedIn()
	page := func(command string) (localask.Pending, string) {
		quoted, _ := json.Marshal(command)
		p, end, result := w.ask("notes", "Bash", `{"command":`+string(quoted)+`}`)
		body := b.get("/question/" + p.ID).Body.String()
		end()
		<-result
		return p, body
	}
	list := func(class string, items ...string) string {
		return `<ol class="lines` + class + `">` + strings.Join(items, "") + `</ol>`
	}

	p, body := page("cd build\nrm -rf x\n")
	has(t, body, list("", line(1, "cd build"), line(2, "rm -rf x"), line(3, "")), p.Digest, `id="end"`, `id="allow"`, "disabled")
	hasNot(t, body, "replaced", "<mark>", `class="gap"`)
	// With a carriage return the same two lines do something else.
	_, body = page("cd build\r\nrm -rf x")
	has(t, body, list("", line(1, `cd build<mark>\r</mark>`), line(2, "rm -rf x")), "Some characters were replaced")

	_, body = page("rm -rf x")
	has(t, body, `<div class="line">rm -rf x</div>`)
	hasNot(t, body, "<ol", "<li class")

	// One or two empty lines stand as they are, more of them are counted.
	_, body = page("a\n\n\nb" + strings.Repeat("\n", 21) + "rm -rf ~")
	has(t, body, list("", line(1, "a"), line(2, ""), line(3, ""), line(4, "b"), gap(5, 20), line(25, "rm -rf ~")))
	_, body = page("ls" + strings.Repeat("\n", 120))
	has(t, body, list("", line(1, "ls"), gap(2, 120)))
	_, body = page(strings.Repeat("x\n", 99) + "x")
	has(t, body, `<ol class="lines wide">`, line(100, "x"))
	// A line of blanks is not an empty one.
	_, body = page("a\n \n \n \nb")
	has(t, body, line(3, `<mark>\x20</mark>`), line(5, "b"), "Some characters were replaced")
	hasNot(t, body, `class="gap"`)

	// What looks like a number or a note of the page is a line like any other.
	_, body = page("echo\n20 empty lines\n7. ls\n</li><li class=\"gap\" value=\"9\">9 empty lines\\n")
	has(t, body, list("", line(1, "echo"), line(2, "20 empty lines"), line(3, "7. ls"),
		line(4, `&lt;/li&gt;&lt;li class=&#34;gap&#34; value=&#34;9&#34;&gt;9 empty lines<mark>\\</mark>n`)))
	hasNot(t, body, `<li class="gap"`)

	for _, command := range []string{"a\rb", "a\tb\nc", "a \nb", "a\x1b[1Kb"} {
		_, body = page(command)
		has(t, body, "Some characters were replaced", "<mark>")
	}
}

// The style of agent text turns ligatures off, and no font shorthand for such
// text comes later in the sheet and turns them on again.
func TestNoLigatures(t *testing.T) {
	sheet, err := files.ReadFile("assets/app.css")
	if err != nil {
		t.Fatal(err)
	}
	_, after, ok := strings.Cut(string(sheet), "\n.agent, .agent * { font-variant-ligatures: none; }\n")
	if !ok {
		t.Fatal("agent text has no rule against ligatures")
	}
	// The note of the page is not agent text, and no button or field is.
	for rule := range strings.SplitSeq(after, "}") {
		if strings.Contains(rule, "font:") && !strings.Contains(rule, ".lines .gap") &&
			!strings.Contains(rule, "button") && !strings.Contains(rule, "input") {
			t.Errorf("a font shorthand after the rule: %s", rule)
		}
	}
}

// The list shows where the first lines of a question end, too.
func TestLinesInTheList(t *testing.T) {
	w := newWorld(t, nil)
	b, _ := w.signedIn()
	list := func(command string) string {
		quoted, _ := json.Marshal(command)
		_, end, result := w.ask("notes", "Bash", `{"command":`+string(quoted)+`}`)
		body := b.get("/").Body.String()
		end()
		<-result
		_, card, _ := strings.Cut(body, `<span class="raw">Bash</span>`)
		card, _, _ = strings.Cut(card, "</a>")
		return strings.TrimSpace(card)
	}
	more := `<li class="gap">More lines</li>`
	long := strings.Repeat("y", maxStart)
	for command, want := range map[string]string{
		"":                  "</div>",
		"one two":           `<div class="line">one two</div>`,
		"one\ntwo":          line(1, "one") + line(2, "two"),
		"a\nb\nc":           line(1, "a") + line(2, "b") + line(3, "c"),
		"a\nb\nc\nTHE-END":  line(1, "a") + line(2, "b") + line(3, "c") + more,
		"\n\n\n\nrm":        gap(1, 4) + line(5, "rm"),
		long + "THE-END":    `<div class="line">` + long + "…</div>",
		long + "\nTHE-END":  line(1, long) + more,
		long + "y\nTHE-END": line(1, long+"…") + more,
	} {
		switch {
		case strings.Contains(command, "\n"):
			want = `<ol class="lines">` + want + "</ol></div>"
		case command != "":
			want += "</div>"
		}
		if got := list(command); got != want {
			t.Errorf("%q: the list has %s", command, got)
		}
	}
}

// The plain words stand above the agent's own names and never in place of them.
func TestPlainWords(t *testing.T) {
	w := newWorld(t, nil)
	b, _ := w.signedIn()
	head := func(words, raw string) string {
		return `<h3 class="want">` + words + `</h3><div class="raw">` + raw + `</div>`
	}
	field := func(words, raw string) string { return `<h3>` + words + `<span class="raw">` + raw + `</span></h3>` }
	for _, c := range []struct {
		tool, input, words string
		fields             []string
	}{
		{"Bash", `{"command":"ls","description":"Look"}`, "Run a command", []string{field("Command ", "command"), field("What it says it is for ", "description")}},
		{"Write", `{"file_path":"/work/a","content":"x"}`, "Write a file", []string{field("File ", "file_path"), field("Content ", "content")}},
		{"Edit", `{"file_path":"/work/a","new_string":"x"}`, "Change a file", []string{field("File ", "file_path"), field("", "new_string")}},
		{"MultiEdit", `{"file_path":"/work/a"}`, "Change a file", nil},
		{"NotebookEdit", `{"notebook_path":"/work/a"}`, "Change a file", []string{field("", "notebook_path")}},
		{"Read", `{"file_path":"/work/a"}`, "Read a file", nil},
		{"WebFetch", `{"url":"https://example.test/"}`, "Open a website", []string{field("Address ", "url")}},
		{"WebSearch", `{"query":"x"}`, "Search the web", []string{field("", "query")}},
		{"mcp__mail__send", `{"to":"x"}`, "Use a tool", []string{field("", "to")}},
		// Nobody gets the words of the app by a name that only looks like one.
		{"bash", `{"command":"ls"}`, "Use a tool", nil},
		{"Read ", `{"Command":"ls","command ":"rm"}`, "Use a tool", []string{field("", "Command"), field("", `command<mark>\x20</mark>`)}},
	} {
		p, end, result := w.ask("notes", c.tool, c.input)
		raw := strings.ReplaceAll(c.tool, "Read ", `Read<mark>\x20</mark>`)
		has(t, b.get("/question/"+p.ID).Body.String(), append(c.fields, head(c.words, raw))...)
		has(t, b.get("/").Body.String(), `<strong>`+c.words+`</strong> <span class="raw">`+raw+`</span>`)
		end()
		<-result
	}
}

// Taking the marks off a page gives the shown text, nothing more and nothing less.
func TestPartsKeepTheText(t *testing.T) {
	for _, s := range []string{"", "plain", `\\n`, `a\u{202E}b\x20\n`, `\"`, `\`, `c:\\dir\\x41`, `\u{}`, "ü\\tü"} {
		var all strings.Builder
		for _, p := range parts(s) {
			all.WriteString(p.Text)
		}
		if all.String() != s {
			t.Errorf("parts(%q) are %q", s, all.String())
		}
	}
	want := []part{{`c:`, false}, {`\\`, true}, {`x41`, false}, {`\x20`, true}}
	if got := parts(`c:\\x41\x20`); !slices.Equal(got, want) {
		t.Errorf("the parts are %v", got)
	}
}

func TestAnswer(t *testing.T) {
	w := newWorld(t, nil)
	b, _ := w.signedIn()
	for word, want := range map[string]localask.Result{"allow": localask.Allowed, "no": localask.Refused} {
		p, _, result := w.ask("notes", "Bash", `{"command":"true"}`)
		b.get("/question/" + p.ID)
		rec := b.post("/answer", "id", p.ID, "digest", p.Digest, "answer", word)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/?done="+word {
			t.Errorf("%s: %d %s", word, rec.Code, rec.Header().Get("Location"))
		}
		if got := <-result; got != want {
			t.Errorf("%s: the agent got %v", word, got)
		}
		has(t, b.get("/question/"+p.ID).Body.String(), "on the phone", "Nothing to answer")
		// The same answer once more changes nothing.
		rec = b.post("/answer", "id", p.ID, "digest", p.Digest, "answer", "allow")
		if got := rec.Header().Get("Location"); got != "/question/"+p.ID+"?done=not-taken" {
			t.Errorf("a second answer: %s", got)
		}
	}
	has(t, b.get("/?done=allow").Body.String(), `<p class="said" role="status">Allowed.</p>`)
	hasNot(t, b.get("/?done=%3Cb%3Ehello").Body.String(), "said", "hello")
}

func TestAnswerRefusals(t *testing.T) {
	w := newWorld(t, nil)
	b, _ := w.signedIn()
	p, _, _ := w.ask("notes", "Bash", `{"command":"true"}`)
	other, _, _ := w.ask("notes", "Bash", `{"command":"false"}`)
	cut, _, _ := w.ask("notes", "Bash", `{"command":"`+strings.Repeat("z", 70000)+`"}`)
	for name, f := range map[string][3]string{
		"the digest of another question": {p.ID, other.Digest, "allow"},
		"no digest":                      {p.ID, "", "allow"},
		"no with a wrong digest":         {p.ID, "00", "no"},
		"a text that is not whole":       {cut.ID, cut.Digest, "allow"},
		"no such question":               {strings.Repeat("0", 32), p.Digest, "allow"},
		"another word":                   {p.ID, p.Digest, "yes"},
		"no word":                        {p.ID, p.Digest, ""},
		"a line in the id":               {p.ID + "\r\nSet-Cookie: a=b", p.Digest, "allow"},
		"a path as the id":               {"/evil.test", p.Digest, "allow"},
	} {
		rec := b.post("/answer", "id", f[0], "digest", f[1], "answer", f[2])
		if rec.Code != http.StatusBadRequest && rec.Header().Get("Location") != "/question/"+f[0]+"?done=not-taken" {
			t.Errorf("%s: %d %q", name, rec.Code, rec.Header().Get("Location"))
		}
	}
	if n := len(w.queue.List()); n != 3 {
		t.Errorf("%d questions wait, want 3", n)
	}
	if rec := b.post("/answer", "id", cut.ID, "digest", cut.Digest, "answer", "no"); rec.Header().Get("Location") != "/?done=no" {
		t.Errorf("no to a text that is not whole: %d", rec.Code)
	}
}

func TestEndedQuestion(t *testing.T) {
	w := newWorld(t, nil)
	b, _ := w.signedIn()
	page := func(id string) string { return html.UnescapeString(b.get("/question/" + id).Body.String()) }

	p, _, result := w.ask("notes", "Bash", `{"command":"true"}`)
	_ = w.queue.Answer(p.ID, p.Digest, true, "terminal")
	<-result
	has(t, page(p.ID), "This was allowed on the computer.", "Back to the list")

	p, _, result = w.ask("notes", "Bash", `{"command":"true"}`)
	_ = w.queue.Answer(p.ID, p.Digest, false, "terminal")
	<-result
	has(t, page(p.ID), "The answer was no, given on the computer.")

	p, end, result := w.ask("notes", "Bash", `{"command":"true"}`)
	end()
	<-result
	has(t, page(p.ID), "The agent took it back")

	p, _, _ = w.ask("notes", "Bash", `{"command":"true"}`)
	w.pass(localask.Wait)
	b, _ = w.signedIn()
	has(t, page(p.ID), "Nobody answered in time. That counts as no.")
	hasNot(t, page(p.ID), `id="answer"`)
}

func TestStop(t *testing.T) {
	w := newWorld(t, nil)
	b, _ := w.signedIn()
	w.agents.list = append(w.agents.list, Agent{Name: "stuck", State: Running})
	has(t, b.get("/stop?agent=site").Body.String(), "Stop site?", `action="/stop"`)
	if len(w.agents.stopped) != 0 {
		t.Fatal("the question alone stopped it")
	}
	for name, to := range map[string]string{
		"books": "/", "nobody": "/", "": "/", "../site": "/", "stuck": "/?done=not-stopped", "site": "/?done=stopped",
	} {
		if rec := b.post("/stop", "agent", name); rec.Header().Get("Location") != to {
			t.Errorf("stop %q: %d %s", name, rec.Code, rec.Header().Get("Location"))
		}
	}
	if !slices.Equal(w.agents.stopped, []string{"site"}) {
		t.Errorf("stopped are %v", w.agents.stopped)
	}
	if rec := b.get("/stop?agent=%3Cscript%3E"); rec.Code != http.StatusSeeOther {
		t.Errorf("a made-up agent: %d", rec.Code)
	}
}

// A stop that takes longer than the app waits is no failure, and the list shows it
// until the end.
func TestStopThatTakesLong(t *testing.T) {
	w := newWorld(t, nil)
	b, _ := w.signedIn()
	w.agents.list = []Agent{{Name: "slow", State: Working}}
	to := b.post("/stop", "agent", "slow").Header().Get("Location")
	if to != "/?done=stopping" {
		t.Errorf("it goes to %q", to)
	}
	page := b.get(to).Body.String()
	has(t, page, "It is being stopped.", "<br>being stopped</div>")
	hasNot(t, page, "could not be stopped", "Stop slow")
	if rec := b.post("/stop", "agent", "slow"); rec.Header().Get("Location") != "/" {
		t.Errorf("a second stop: %d %s", rec.Code, rec.Header().Get("Location"))
	}
}

// Nothing that an agent writes gets into a header or into the log.
func TestAgentTextStaysInThePage(t *testing.T) {
	w := newWorld(t, nil)
	b, _ := w.signedIn()
	p, _, _ := w.ask("notes", "Canary7", `{"canary8":"canary9"}`)
	w.agents.results = []Result{{"notes", localjobs.Run{End: w.now, Outcome: localjobs.Done, Text: "canary5"}}}
	for _, path := range []string{"/", "/question/" + p.ID} {
		rec := b.get(path)
		for name, values := range rec.Header() {
			if strings.Contains(strings.ToLower(strings.Join(values, " ")), "canary") {
				t.Errorf("%s: %s has agent text", path, name)
			}
		}
		if m := regexp.MustCompile(`(?i)<[^>]*canary`).FindString(rec.Body.String()); m != "" {
			t.Errorf("%s: agent text in a tag: %s", path, m)
		}
	}
	rec := b.post("/answer", "id", p.ID, "digest", p.Digest, "answer", "no")
	if strings.Contains(strings.ToLower(rec.Header().Get("Location")+w.logText()), "canary") {
		t.Error("agent text in an address or in the log")
	}
}

func TestRunWithoutNotices(t *testing.T) {
	w := newWorld(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.app.Run(ctx); close(done) }()
	w.ask("notes", "Bash", `{"command":"true"}`)
	cancel()
	<-done
	b, _ := w.signedIn()
	if rec := b.post("/notices/on", "endpoint", "x"); rec.Code != http.StatusBadRequest {
		t.Errorf("notices on without notices: %d", rec.Code)
	}
}
