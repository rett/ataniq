package localjobs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/leadsandbox/safefile"
)

func newFolder(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "jobs")
	must(t, os.Mkdir(dir, 0o700))
	must(t, os.Chmod(dir, 0o700))
	return dir
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func open(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir)
	must(t, err)
	t.Cleanup(func() { s.Close() })
	return s
}

func newJob(t *testing.T) Job {
	t.Helper()
	j, err := NewJob(Job{Agent: "notes", Time: "every weekday 7:00", Instruction: "write today.md"}, noon)
	must(t, err)
	return j
}

func load(t *testing.T, s *Store) []Entry {
	t.Helper()
	jobs, err := s.Load("notes")
	must(t, err)
	return jobs
}

func TestStore(t *testing.T) {
	dir := newFolder(t)
	s := open(t, dir)
	if jobs := load(t, s); jobs != nil {
		t.Fatalf("no file: %+v", jobs)
	}
	must(t, os.WriteFile(dir+"/notes.new", []byte("{"), 0o600)) // what a loss of power can leave
	first, err := s.Add(newJob(t))
	must(t, err)
	second, err := s.Add(newJob(t))
	must(t, err)
	if len(first.ID) != 8 || first.ID == second.ID {
		t.Fatalf("ids %q and %q", first.ID, second.ID)
	}
	info, err := os.Lstat(dir + "/notes.json")
	must(t, err)
	if info.Mode() != 0o600 {
		t.Errorf("mode %s", info.Mode())
	}
	if _, err := os.Lstat(dir + "/notes.new"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the temporary file stays: %v", err)
	}

	must(t, s.SetPaused("notes", second.ID, true, noon))
	cost := 0
	for i := range 23 {
		must(t, s.AddRun("notes", first.ID, Run{
			Start: noon, End: noon, Outcome: Failed, WaitedMinutes: i,
			Text: "<\u2028\x00\xff" + strings.Repeat("ä", 1500), CostCents: &cost,
		}))
	}
	jobs := load(t, open(t, dir))
	if len(jobs) != 2 || jobs[0].Job != first || !jobs[1].Paused || jobs[1].Last() != (Run{}) {
		t.Fatalf("%+v", jobs)
	}
	last := jobs[0].Last()
	if len(jobs[0].Runs) != 20 || jobs[0].Runs[0].WaitedMinutes != 3 || last.WaitedMinutes != 22 {
		t.Errorf("%d runs from %d to %d", len(jobs[0].Runs), jobs[0].Runs[0].WaitedMinutes, last.WaitedMinutes)
	}
	if len(last.Text) > MaxText || !strings.HasPrefix(last.Text, "<\u2028\x00\ufffdä") || *last.CostCents != 0 {
		t.Errorf("%d bytes, cost %v", len(last.Text), last.CostCents)
	}

	must(t, s.SetPaused("notes", second.ID, false, noon.Add(time.Hour)))
	second.Resumed = noon.Add(time.Hour)
	must(t, s.SetPaused("notes", second.ID, false, noon.Add(2*time.Hour))) // it goes on already
	must(t, s.Remove("notes", first.ID))
	if jobs := load(t, s); len(jobs) != 1 || jobs[0].Job != second {
		t.Errorf("after remove: %+v", jobs)
	}
	for name, err := range map[string]error{
		"remove": s.Remove("notes", first.ID),
		"pause":  s.SetPaused("notes", "", true, noon),
		"run":    s.AddRun("other", second.ID, Run{Start: noon, End: noon, Outcome: Done}),
	} {
		if !errors.Is(err, ErrNoJob) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := s.AddRun("notes", second.ID, Run{Start: noon, End: noon, Outcome: "fine"}); err == nil {
		t.Error("a run that ends in no known way")
	}
	if _, err := s.Add(Job{Agent: "notes"}); err == nil {
		t.Error("an empty job")
	}
	must(t, s.Remove("notes", second.ID))
	if jobs := load(t, s); len(jobs) != 0 {
		t.Errorf("after the last: %+v", jobs)
	}
	for _, name := range []string{"", "..", "a/b", "notes.json"} {
		if _, err := s.Load(name); err == nil {
			t.Errorf("loaded %q", name)
		}
		j := newJob(t)
		j.Agent = name
		if _, err := s.Add(j); err == nil {
			t.Errorf("added to %q", name)
		}
	}
}

// A run that has begun is there until its end, for whoever comes after a crash.
func TestStoreBeginAndEnd(t *testing.T) {
	dir := newFolder(t)
	s := open(t, dir)
	j, err := s.Add(newJob(t))
	must(t, err)
	for name, err := range map[string]error{
		"an epoch": s.SetEpoch("notes", j.ID, 7),
		"an end":   s.End("notes", j.ID, Run{End: noon, Outcome: Done}),
	} {
		if !errors.Is(err, ErrNotBegun) {
			t.Errorf("%s before a beginning: %v", name, err)
		}
	}
	east := noon.In(time.FixedZone("", 3600))
	must(t, s.Begin("notes", j.ID, east))
	if e := load(t, open(t, dir))[0]; e.Begun == nil || *e.Begun != (Begun{Start: noon}) || len(e.Runs) != 0 {
		t.Errorf("begun: %+v", e)
	}
	must(t, s.SetEpoch("notes", j.ID, 7))
	if err := s.Remove("notes", j.ID); !errors.Is(err, ErrBegun) {
		t.Errorf("a removal before the end: %v", err)
	}
	if e := load(t, open(t, dir))[0]; *e.Begun != (Begun{Start: noon, Epoch: 7}) || e.Job != j {
		t.Errorf("with its epoch: %+v", e)
	}
	if err := s.End("notes", j.ID, Run{End: noon, Outcome: "fine"}); err == nil || load(t, s)[0].Begun == nil {
		t.Errorf("an end in no known way: %v", err)
	}
	must(t, s.End("notes", j.ID, Run{End: noon.Add(time.Hour), Outcome: Failed, Text: "a\xff"}))
	want := Run{Start: noon, End: noon.Add(time.Hour), Outcome: Failed, Text: "a\ufffd"}
	if e := load(t, s)[0]; e.Begun != nil || len(e.Runs) != 1 || e.Runs[0] != want {
		t.Errorf("ended: %+v", e)
	}
	if err := s.End("notes", j.ID, Run{End: noon, Outcome: Done}); !errors.Is(err, ErrNotBegun) {
		t.Errorf("a second end: %v", err)
	}
	if err := s.Begin("notes", j.ID, time.Time{}); err == nil {
		t.Error("a beginning without a time")
	}
	if err := s.Begin("notes", "", noon); !errors.Is(err, ErrNoJob) {
		t.Errorf("a beginning of no job: %v", err)
	}
	must(t, s.Remove("notes", j.ID))
}

func TestStoreAgentsAndDrop(t *testing.T) {
	dir := newFolder(t)
	s := open(t, dir)
	agents := func(want string) {
		t.Helper()
		if got, err := s.Agents(); err != nil || strings.Join(got, " ") != want {
			t.Errorf("the agents are %q (%v), want %q", got, err, want)
		}
	}
	agents("")
	for _, name := range []string{"notes", "site", "mail"} {
		j := newJob(t)
		j.Agent = name
		_, err := s.Add(j)
		must(t, err)
	}
	for _, other := range []string{"/x.new", "/Notes.json", "/y"} {
		must(t, os.WriteFile(dir+other, nil, 0o600))
	}
	agents("mail notes site")
	must(t, os.WriteFile(dir+"/mail.json", []byte("{"), 0o600)) // damaged
	must(t, s.Drop("mail"))
	must(t, s.Drop("notes"))
	must(t, s.Drop("notes"))
	agents("site")
	if jobs := load(t, s); jobs != nil {
		t.Errorf("after a drop: %+v", jobs)
	}
	if err := s.Drop("../site"); err == nil {
		t.Error("dropped a path")
	}
}

// Several writers at once lose nothing, and an agent has no more than 20 jobs.
func TestStoreWritersAndTheMost(t *testing.T) {
	dir := newFolder(t)
	var wg sync.WaitGroup
	for range MaxJobs {
		s, j := open(t, dir), newJob(t)
		wg.Go(func() {
			if _, err := s.Add(j); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	s := open(t, dir)
	if jobs := load(t, s); len(jobs) != MaxJobs {
		t.Fatalf("%d jobs", len(jobs))
	}
	if _, err := s.Add(newJob(t)); err == nil {
		t.Error("the 21st job")
	}
}

func TestLargestFile(t *testing.T) {
	j := newJob(t)
	j.Instruction = strings.Repeat("<", MaxInstruction)
	cost := 1 << 60
	r := Run{Start: noon, End: noon, Outcome: NotStarted, Text: strings.Repeat("\x01", MaxText), WaitedMinutes: 1 << 60, CostCents: &cost}
	e := Entry{Job: j}
	for range KeptRuns {
		e.Runs = append(e.Runs, r)
	}
	f := jobFile{Version: fileVersion, Agent: j.Agent}
	for range MaxJobs {
		f.Jobs = append(f.Jobs, e)
	}
	data, err := f.bytes()
	must(t, err)
	if len(data) > maxFileBytes {
		t.Fatalf("%d bytes", len(data))
	}
}

func TestStoreRefusesFiles(t *testing.T) {
	dir := newFolder(t)
	s := open(t, dir)
	added, err := s.Add(newJob(t))
	must(t, err)
	file := dir + "/notes.json"
	good, err := os.ReadFile(file)
	must(t, err)
	change := func(old, new string) func() error {
		return func() error {
			changed := strings.Replace(string(good), old, new, 1)
			if changed == string(good) {
				t.Fatalf("%q is not in the file", old)
			}
			return os.WriteFile(file, []byte(changed), 0o600)
		}
	}
	for name, c := range map[string]struct {
		damage func() error
		says   string
	}{
		"an unknown field":   {change(`"version": 1,`, `"version": 1, "x": 1,`), "not what Ataniq wrote"},
		"an unknown field 2": {change(`"id"`, "\"x\": 1,\n      \"id\""), "not what Ataniq wrote"},
		"a double key":       {change(`"version": 1,`, "\"version\": 1,\n  \"version\": 1,"), "not what Ataniq wrote"},
		"a newer version":    {change(`"version": 1`, `"version": 2`), "has version 2"},
		"no version":         {change(`"version": 1,`, ``), "has version 0"},
		"another agent":      {change(`"agent": "notes"`, `"agent": "other"`), "not what Ataniq wrote"},
		"a job of another":   {change("      \"agent\": \"notes\"", "      \"agent\": \"other\""), "another agent"},
		"a bad id":           {change(added.ID, "../x"), "cannot be the id"},
		"a bad time":         {change("every weekday 7:00", "every weekday 07:00"), "is written"},
		"a bad limit":        {change(`"limit": 7200000000000`, `"limit": 1`), "time limit"},
		"not JSON":           {change("{", ""), "cannot be used"},
		"too large":          {func() error { return os.Truncate(file, maxFileBytes+1) }, "notes.json"},
		"open to others":     {func() error { return os.Chmod(file, 0o640) }, "chmod 0600"},
		"a hard link":        {func() error { return os.Link(file, dir+"/second") }, "notes.json"},
		"a link": {func() error {
			return errors.Join(os.Rename(file, dir+"/moved"), os.Symlink("moved", file))
		}, "symbolic link"},
		"a folder": {func() error { return errors.Join(os.Remove(file), os.Mkdir(file, 0o700)) }, "notes.json"},
	} {
		must(t, errors.Join(os.RemoveAll(file), os.RemoveAll(dir+"/second"), os.RemoveAll(dir+"/moved")))
		must(t, os.WriteFile(file, good, 0o600))
		load(t, s)
		must(t, c.damage())
		jobs, err := s.Load("notes")
		if err == nil || jobs != nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
		// Nor is it written over.
		if err := s.Remove("notes", added.ID); err == nil || errors.Is(err, ErrNoJob) {
			t.Errorf("%s: changed, %v", name, err)
		}
	}
}

func TestStoreRefusesFolders(t *testing.T) {
	dir := newFolder(t)
	must(t, os.Symlink(dir, dir+".link"))
	for _, p := range []string{dir + "/missing", dir + ".link", "jobs"} {
		if s, err := Open(p); err == nil {
			s.Close()
			t.Errorf("opened %s", p)
		}
	}
	must(t, os.Chmod(dir, 0o750))
	if s, err := Open(dir); err == nil {
		s.Close()
		t.Error("opened a folder that others can read")
	}
	// A test cannot give a file away, so the owner is tried here alone.
	other := safefile.Info{UID: uint32(os.Geteuid()) + 1, Mode: fileMode}
	if err := checkOwn("f", other, fileMode); err == nil || !strings.Contains(err.Error(), "another user") {
		t.Errorf("another owner: %v", err)
	}
}
