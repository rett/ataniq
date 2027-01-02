package localjobs

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/safefile"
)

const (
	fileVersion = 1
	// maxFileBytes holds every job with the longest instruction and texts, also
	// when each byte of them takes six in JSON.
	maxFileBytes = 8 << 20
	maxNames     = 4096 // in the folder
	dirMode      = 0o700
	fileMode     = 0o600
)

var (
	// ErrNoJob is an id that no job of the agent has.
	ErrNoJob = errors.New("no such job")
	// ErrNotBegun is the end of a run that has not begun, or has its end already.
	ErrNotBegun = errors.New("no run of the job has begun")
	// ErrBegun is the removal of a job whose run has begun and has no end.
	ErrBegun = errors.New("a run of the job has begun and has no end yet")
)

// Entry is a job with its runs, the newest last.
type Entry struct {
	Job
	Begun *Begun `json:"begun,omitempty"`
	Runs  []Run  `json:"runs,omitempty"`
}

// Last is the newest run, or the zero Run.
func (e Entry) Last() Run {
	if len(e.Runs) == 0 {
		return Run{}
	}
	return e.Runs[len(e.Runs)-1]
}

// jobFile is NAME.json, the jobs of one agent.
type jobFile struct {
	Version int     `json:"version"`
	Agent   string  `json:"agent"`
	Jobs    []Entry `json:"jobs"`
}

// Store is the jobs of the user's agents, a file for each agent in one folder.
type Store struct {
	path string
	dir  *safefile.Root
}

// Open opens the folder at path, which the caller has made. It must be this
// user's own with mode 0700, with no symbolic link on its path.
func Open(path string) (*Store, error) {
	dir, err := safefile.OpenRootNoLinks(path)
	if err != nil {
		return nil, fmt.Errorf("localjobs: %s: %w", path, err)
	}
	info, err := dir.Lstat(".")
	if err == nil {
		err = checkOwn(path, info, dirMode)
	}
	if err != nil {
		dir.Close()
		return nil, err
	}
	return &Store{path, dir}, nil
}

// Close closes the folder.
func (s *Store) Close() error { return s.dir.Close() }

// checkOwn refuses what is not this user's or not of the mode.
func checkOwn(path string, info safefile.Info, mode fs.FileMode) error {
	const bits = fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky
	switch {
	case info.UID != uint32(os.Geteuid()):
		return fmt.Errorf("localjobs: %s belongs to another user", path)
	case info.Mode&bits != mode:
		return fmt.Errorf("localjobs: %s has other permissions than Ataniq gave it: chmod %04o %s", path, mode, path)
	}
	return nil
}

// Load reads the jobs of agent in the order in which they were added. An agent
// without a file has none.
func (s *Store) Load(agent string) ([]Entry, error) {
	if err := CheckName(agent); err != nil {
		return nil, err
	}
	name := agent + ".json"
	path := s.path + "/" + name
	res, err := s.dir.ReadFileInfo(name, maxFileBytes, safefile.RefuseHardLinks())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("localjobs: %s: %w", path, err)
	}
	if err := checkOwn(path, res.Info, fileMode); err != nil {
		return nil, err
	}
	// The version first and alone, because another one can have another form.
	var by struct{ Version int }
	if json.Unmarshal(res.Data, &by) == nil && by.Version != fileVersion {
		return nil, fmt.Errorf("localjobs: %s has version %d, and this Ataniq reads version %d", path, by.Version, fileVersion)
	}
	var f jobFile
	err = json.Unmarshal(res.Data, &f)
	// Written again it must give the same bytes. That refuses an unknown, a
	// missing and a double key.
	if err == nil {
		var again []byte
		if again, err = f.bytes(); err == nil && (f.Agent != agent || !bytes.Equal(again, res.Data)) {
			err = errors.New("it is not what Ataniq wrote")
		}
	}
	if err == nil {
		err = f.check()
	}
	if err != nil {
		return nil, fmt.Errorf("localjobs: %s cannot be used: %w", path, err)
	}
	return f.Jobs, nil
}

func (f jobFile) bytes() ([]byte, error) {
	b, err := json.MarshalIndent(f, "", "  ")
	return append(b, '\n'), err
}

func (f jobFile) check() error {
	if len(f.Jobs) > MaxJobs {
		return fmt.Errorf("an agent has at most %d jobs", MaxJobs)
	}
	seen := map[string]bool{}
	for _, e := range f.Jobs {
		if id, err := hex.DecodeString(e.ID); err != nil || len(id) != 4 || seen[e.ID] {
			return fmt.Errorf("%q cannot be the id of a job", e.ID)
		}
		seen[e.ID] = true
		if e.Agent != f.Agent {
			return fmt.Errorf("the job %s is of another agent", e.ID)
		}
		if err := e.check(); err != nil {
			return err
		}
		if e.Begun != nil && e.Begun.Start.IsZero() {
			return fmt.Errorf("a run of the job %s has no start", e.ID)
		}
		if len(e.Runs) > KeptRuns {
			return fmt.Errorf("the job %s has more than %d runs", e.ID, KeptRuns)
		}
		for _, r := range e.Runs {
			if err := r.check(); err != nil {
				return err
			}
		}
	}
	return nil
}

// locked calls do with a handle of the folder while no other change of it runs.
func (s *Store) locked(do func(dir int) error) error {
	h, err := s.dir.OpenDirHandle(".")
	if err != nil {
		return fmt.Errorf("localjobs: %s: %w", s.path, err)
	}
	defer h.Close()
	at, err := h.Fd()
	if err != nil {
		return fmt.Errorf("localjobs: %s: %w", s.path, err)
	}
	// A descriptor that can be locked, unlike the handle's.
	dir, err := unix.Openat(at, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("localjobs: %s: %w", s.path, err)
	}
	defer unix.Close(dir)
	for err = unix.EINTR; err == unix.EINTR; {
		err = unix.Flock(dir, unix.LOCK_EX)
	}
	if err != nil {
		return fmt.Errorf("localjobs: lock %s: %w", s.path, err)
	}
	return do(dir)
}

// change reads the jobs of agent, lets edit alter them and writes them. The new file
// takes the old one's place in one step.
func (s *Store) change(agent string, edit func([]Entry) ([]Entry, error)) error {
	if err := CheckName(agent); err != nil {
		return err
	}
	return s.locked(func(dir int) error { return s.rewrite(dir, agent, edit) })
}

func (s *Store) rewrite(dir int, agent string, edit func([]Entry) ([]Entry, error)) error {
	jobs, err := s.Load(agent)
	if err != nil {
		return err
	}
	f := jobFile{Version: fileVersion, Agent: agent}
	if f.Jobs, err = edit(jobs); err != nil {
		return err
	}
	if err := f.check(); err != nil {
		return err
	}
	data, err := f.bytes()
	if err == nil && len(data) > maxFileBytes {
		err = errors.New("the jobs are too large for their file")
	}
	// An agent's name has no dot, so this is no agent's file. One can be left
	// over from a loss of power.
	tmp := agent + ".new"
	if err == nil {
		if err = unix.Unlinkat(dir, tmp, 0); err == unix.ENOENT {
			err = nil
		}
	}
	if err == nil {
		err = s.dir.WriteFileExclusive(tmp, data, fileMode)
	}
	if err == nil {
		err = s.dir.Sync(tmp)
	}
	if err == nil {
		err = unix.Renameat(dir, tmp, dir, agent+".json")
	}
	if err == nil {
		err = unix.Fsync(dir)
	}
	if err != nil {
		return fmt.Errorf("localjobs: write the jobs of %s in %s: %w", agent, s.path, err)
	}
	return nil
}

// job changes the one job id of agent with edit.
func (s *Store) job(agent, id string, edit func(jobs []Entry, i int) []Entry) error {
	return s.change(agent, func(jobs []Entry) ([]Entry, error) {
		i := slices.IndexFunc(jobs, func(e Entry) bool { return e.ID == id })
		if i < 0 {
			return nil, fmt.Errorf("%w of %s: %q", ErrNoJob, agent, id)
		}
		return edit(jobs, i), nil
	})
}

// Add stores a job that [NewJob] made, and gives it back with its id.
func (s *Store) Add(j Job) (Job, error) {
	j.Made = j.Made.UTC()
	err := s.change(j.Agent, func(jobs []Entry) ([]Entry, error) {
		if len(jobs) >= MaxJobs {
			return nil, fmt.Errorf("%s has %d jobs, and no agent has more: remove one first", j.Agent, len(jobs))
		}
		for taken := true; taken; {
			var id [4]byte
			rand.Read(id[:]) // never fails
			j.ID = hex.EncodeToString(id[:])
			taken = slices.ContainsFunc(jobs, func(e Entry) bool { return e.ID == j.ID })
		}
		return append(jobs, Entry{Job: j}), nil
	})
	if err != nil {
		return Job{}, err
	}
	return j, nil
}

// Remove deletes a job and its runs. One whose run has begun stays, and the error is
// [ErrBegun]: without that record nobody would end an agent whose runner has died.
func (s *Store) Remove(agent, id string) error {
	begun := false
	err := s.job(agent, id, func(jobs []Entry, i int) []Entry {
		if begun = jobs[i].Begun != nil; begun {
			return jobs
		}
		return slices.Delete(jobs, i, i+1)
	})
	if err == nil && begun {
		err = fmt.Errorf("%w: %q of %s", ErrBegun, id, agent)
	}
	return err
}

// SetPaused pauses a job or lets it go on from now.
func (s *Store) SetPaused(agent, id string, paused bool, now time.Time) error {
	return s.job(agent, id, func(jobs []Entry, i int) []Entry {
		if jobs[i].Paused && !paused {
			jobs[i].Resumed = now.UTC()
		}
		jobs[i].Paused = paused
		return jobs
	})
}

// Begin records that a run of a job begins. The caller sees to it that no other job
// of the agent runs.
func (s *Store) Begin(agent, id string, start time.Time) error {
	return s.job(agent, id, func(jobs []Entry, i int) []Entry {
		jobs[i].Begun = &Begun{Start: start.UTC()}
		return jobs
	})
}

// SetEpoch records which start of the agent is the run that has begun.
func (s *Store) SetEpoch(agent, id string, epoch uint64) error {
	return s.begun(agent, id, func(e *Entry) { e.Begun.Epoch = epoch })
}

// End records the end of the run that has begun, as [Store.AddRun] does. The start
// of r is that of its beginning.
func (s *Store) End(agent, id string, r Run) error {
	return s.begun(agent, id, func(e *Entry) {
		r.Start, e.Begun = e.Begun.Start, nil
		e.add(r)
	})
}

// begun changes a job whose run has begun.
func (s *Store) begun(agent, id string, edit func(*Entry)) error {
	has := false
	err := s.job(agent, id, func(jobs []Entry, i int) []Entry {
		if has = jobs[i].Begun != nil; has {
			edit(&jobs[i])
		}
		return jobs
	})
	if err == nil && !has {
		err = fmt.Errorf("%w: %q of %s", ErrNotBegun, id, agent)
	}
	return err
}

// Agents names the agents that have a file here, sorted, also one without a job in
// it. It reads none of the files.
func (s *Store) Agents() ([]string, error) {
	names, err := s.dir.ReadDirNames(".", maxNames)
	if err != nil {
		return nil, fmt.Errorf("localjobs: %s: %w", s.path, err)
	}
	var out []string
	for _, n := range names {
		if name, ok := strings.CutSuffix(n, ".json"); ok && CheckName(name) == nil {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out, nil
}

// Drop deletes the file of agent with all its jobs, also one that cannot be read.
func (s *Store) Drop(agent string) error {
	if err := CheckName(agent); err != nil {
		return err
	}
	return s.locked(func(dir int) error {
		for _, name := range []string{agent + ".new", agent + ".json"} {
			if err := unix.Unlinkat(dir, name, 0); err != nil && err != unix.ENOENT {
				return fmt.Errorf("localjobs: remove %s/%s: %w", s.path, name, err)
			}
		}
		if err := unix.Fsync(dir); err != nil {
			return fmt.Errorf("localjobs: %s: %w", s.path, err)
		}
		return nil
	})
}

// AddRun records a run that has ended, with its text cut to [MaxText], and drops
// the oldest beyond [KeptRuns].
func (s *Store) AddRun(agent, id string, r Run) error {
	return s.job(agent, id, func(jobs []Entry, i int) []Entry {
		jobs[i].add(r)
		return jobs
	})
}

func (e *Entry) add(r Run) {
	runs := append(e.Runs, r.kept())
	e.Runs = runs[max(0, len(runs)-KeptRuns):]
}
