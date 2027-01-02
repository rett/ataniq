package localagent

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadsandbox/profile"
)

// No word of the user is on the command line, and the job's file is where the
// prompt says.
func TestJobCommandLine(t *testing.T) {
	f := newFixture(t)
	a := f.new("notes", "")
	if err := f.open().WriteJob("notes", "Sort the letters by date."); err != nil {
		t.Fatal(err)
	}
	start := []string{profile.AgentInside + "/bin/" + theClient().Program, "-p",
		"Your job is in the file /ataniq/assignment/job.md. Read the whole file first, then do what it says. Nobody is at the screen, so do not wait for an answer.",
		"--add-dir", "/ataniq/assignment", "--output-format", "json"}
	for _, c := range []struct {
		goOn  bool
		cents uint64
		more  []string
	}{
		{false, 0, nil},
		{true, 0, []string{"--continue"}},
		{false, 5, []string{"--max-budget-usd", "0.05"}},
		{true, 1250, []string{"--max-budget-usd", "12.50", "--continue"}},
	} {
		if got, want := a.JobCommandLine(c.goOn, c.cents), slices.Concat(start, c.more); !slices.Equal(got, want) {
			t.Errorf("%v, %d cents: %q, want %q", c.goOn, c.cents, got, want)
		}
	}
	if len(a.Argv) != 1 {
		t.Errorf("the agent's own command line became %q", a.Argv)
	}
	binds, err := a.Profile.Binds()
	if err != nil {
		t.Fatal(err)
	}
	var found []profile.Bind
	for _, b := range binds {
		if b.Inside == path.Dir(jobInside) || strings.HasPrefix(b.Inside, path.Dir(jobInside)+"/") {
			found = append(found, b)
		}
		if b.Kind == profile.KindRwBind && strings.HasPrefix(a.State+"/assignment/", b.Source+"/") {
			t.Errorf("the sandbox can write the job by %+v", b)
		}
	}
	if len(found) != 1 || found[0].Kind != profile.KindRoBind || found[0].Source != a.State+"/assignment" {
		t.Errorf("the folder of the job is mounted as %+v", found)
	}
}

func TestWriteJob(t *testing.T) {
	f := newFixture(t)
	a := f.new("notes", "")
	s := f.open()
	file := a.State + "/assignment/job.md"
	refused(t, a.CheckJob(), `the agent "notes" has no job`)
	const secret = "TELL-NOBODY"
	for name, c := range map[string]struct{ text, want string }{
		"empty":     {"", "empty"},
		"blanks":    {" \n\t", "empty"},
		"too long":  {secret + strings.Repeat("x", maxJob), "at most 65536"},
		"no text":   {secret + "\xff", "not text"},
		"a 0 in it": {secret + "\x00", "not text"},
	} {
		err := s.WriteJob("notes", c.text)
		refused(t, err, c.want)
		if strings.Contains(err.Error(), secret) {
			t.Errorf("%s: the refusal repeats the job: %v", name, err)
		}
	}
	if err := s.WriteJob("other", "x"); !errors.Is(err, ErrNoAgent) {
		t.Errorf("a job for no agent: %v", err)
	}
	if _, err := os.Lstat(file); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused job left a file: %v", err)
	}

	for _, text := range []string{strings.Repeat("x", maxJob), "--continue; $(id)\nSecond line: ä\n"} {
		if err := s.WriteJob("notes", text); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(file)
		st, serr := os.Lstat(file)
		if err != nil || serr != nil || string(got) != text || st.Mode() != 0o600 {
			t.Errorf("the job's file: %d bytes, %v %v %v", len(got), st.Mode(), err, serr)
		}
		if err := a.CheckJob(); err != nil {
			t.Error(err)
		}
	}
	// A job changes nothing of the agent, and goes with it.
	if got, err := s.Load("notes"); err != nil || !reflect.DeepEqual(got, a) {
		t.Errorf("the agent with a job: %v", err)
	}
	if _, err := s.SetAccess("notes", Access{Web: WebOn}); err != nil {
		t.Error(err)
	}
	if err := a.CheckJob(); err != nil {
		t.Errorf("after a change of the agent: %v", err)
	}
	if err := s.Remove("notes"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(a.State); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("after Remove: %v", err)
	}
	f.new("notes", "")
}

// A link in the place of the job's file is replaced and never written through, and
// no such file counts as a job.
func TestJobBehindALink(t *testing.T) {
	f := newFixture(t)
	a := f.new("notes", "")
	file, aim := a.State+"/assignment/job.md", f.home+"/letter"
	f.write(aim, "mine", 0o600)
	f.link(aim, file)
	refused(t, a.CheckJob(), "cannot be read")
	if err := f.open().WriteJob("notes", "a job"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(aim); string(b) != "mine" {
		t.Errorf("the file behind the link has %q", b)
	}
	if err := a.CheckJob(); err != nil {
		t.Error(err)
	}
	if err := os.Link(file, f.home+"/second"); err != nil {
		t.Fatal(err)
	}
	refused(t, a.CheckJob(), "cannot be read")
	f.remove(f.home + "/second")
	f.chmod(file, 0o644)
	refused(t, a.CheckJob(), "cannot be read")

	f.remove(path.Dir(file))
	f.mkdir(f.home + "/elsewhere")
	f.link(f.home+"/elsewhere", path.Dir(file))
	refused(t, f.open().WriteJob("notes", "a job"), "symbolic link")
	if left, _ := os.ReadDir(f.home + "/elsewhere"); len(left) > 0 {
		t.Errorf("a job was written through a link: %v", left)
	}
}

// screen is the text that a holder records of a line on a terminal of cols columns.
func screen(line string, cols int) string {
	var rows []string
	for ; len(line) > cols; line = line[cols:] {
		rows = append(rows, strings.TrimRight(line[:cols], " "))
	}
	return strings.Join(append(rows, strings.TrimRight(line, " ")), "\n")
}

func TestJobResult(t *testing.T) {
	if finalFile != session.FinalName {
		t.Errorf("the holder's record is %s", session.FinalName)
	}
	// In JSON no byte takes more than six.
	if maxFinal < 6*session.MaxFinalScreenBytes+64<<10 {
		t.Error("a full screen does not fit into the bound")
	}
	a := newFixture(t).new("notes", "")
	put := func(rec session.FinalRecord) {
		t.Helper()
		b, err := json.Marshal(rec)
		if err == nil {
			err = os.WriteFile(a.HolderState+"/final.json", b, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := a.JobResult(7)
	refused(t, err, "nothing says how the job")

	words := strings.Repeat("a few words  ", 200)
	long, err := json.Marshal(map[string]any{"type": "result", "result": words, "usage": map[string]int{"n": 1}})
	if err != nil {
		t.Fatal(err)
	}
	inner := `{"type":"result","result":"{\"type\":\"result\",\"result\":\"no\"}","usage":{"type":"other"}}`
	for name, c := range map[string]struct {
		text   string
		cols   int
		status *session.ExitStatus
		exit   int
		answer string
	}{
		"an answer":          {`{"type":"result","n":1}`, 80, &session.ExitStatus{How: "exit"}, 0, `{"type":"result","n":1}`},
		"a failed job":       {`{"type":"result","is_error":true}`, 80, &session.ExitStatus{How: "exit", Status: 1}, 1, `{"type":"result","is_error":true}`},
		"stopped":            {"", 80, &session.ExitStatus{How: "signal", Status: 143}, 143, ""},
		"no status":          {"", 80, nil, -1, ""},
		"a long line":        {screen(string(long), 80), 80, nil, -1, string(long)},
		"words around it":    {"a warning\n{}\n" + `{"type":"result"}` + "\nbye {", 80, nil, -1, `{"type":"result"}`},
		"the last of two":    {`{"type":"result","n":1}` + "\n" + `{"type":"result","n":2}`, 80, nil, -1, `{"type":"result","n":2}`},
		"an object in it":    {screen(inner, 27), 27, nil, -1, inner},
		"the first row lost": {strings.SplitN(screen(string(long), 80), "\n", 2)[1], 80, nil, -1, ""},
		"half a line":        {`{"type":"result","resu`, 80, nil, -1, ""},
		"another type":       {`{"type":"assistant"}`, 80, nil, -1, ""},
		"a number for type":  {`{"type":1}`, 80, nil, -1, ""},
		"no object":          {"[1]\nnull", 80, nil, -1, ""},
		"no width":           {`{"type":"result"}`, 0, nil, -1, ""},
		"a mad width":        {`{"type":"result"}`, 1 << 40, nil, -1, ""},
		"deep":               {strings.Repeat(`{"a":`, 20000), JobCols, nil, -1, ""},
		"many starts":        {strings.Repeat("{\n", JobRows-1), JobCols, nil, -1, ""},
		"too many rows":      {strings.Repeat("{\n", 100000) + `{"type":"result"}`, JobCols, nil, -1, ""},
	} {
		t.Run(name, func(t *testing.T) {
			put(session.FinalRecord{Epoch: "7", Facts: session.Facts{Status: c.status}, Screen: session.FinalScreen{Cols: c.cols, Text: c.text}})
			got, err := a.JobResult(7)
			if err != nil || got.Exit != c.exit || string(got.Answer) != c.answer {
				t.Errorf("exit %d, answer %q, %v; want %d, %q", got.Exit, got.Answer, err, c.exit, c.answer)
			}
		})
	}

	_, err = a.JobResult(8)
	refused(t, err, "of another start")
	file := a.HolderState + "/final.json"
	for name, c := range map[string]struct {
		data string
		mode fs.FileMode
		want string
	}{
		"damaged":     {`{"epoch":"7"`, 0o600, "is damaged"},
		"too large":   {`{"epoch":"7"}` + strings.Repeat(" ", maxFinal), 0o600, "cannot be read"},
		"other modes": {`{"epoch":"7"}`, 0o644, "cannot be read"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := errors.Join(os.Remove(file), os.WriteFile(file, []byte(c.data), c.mode), os.Chmod(file, c.mode)); err != nil {
				t.Fatal(err)
			}
			_, err := a.JobResult(7)
			refused(t, err, c.want)
		})
	}
}
