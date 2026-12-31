package localagent

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/mountpoints"
)

// revision counts the versions of what this package writes for an agent. Raise
// it with every change of the client's pin, the settings, the filter, the
// profile, the inputs or another file: TestRevision fails until that is done. It
// tells an older agent from one of a newer Ataniq.
const revision = 1

// maxOwnFile bounds a file that Ataniq wrote for an agent.
const maxOwnFile = 1 << 20

// Renew writes Ataniq's own files of an agent anew when another version of
// Ataniq wrote them ([ErrOutdated]), or when they name the programs of a start at
// other places than tools ([Agent.Moved]). The name, the folder, the epoch and the
// agent's own folders, with its login, stay as they are. The caller knows that
// the agent does not run, and keeps it from being started.
//
// It works only on an agent whose files are byte for byte those that the record
// names, and mends no other. The client comes from the user's PATH, as in New,
// unless Ataniq has a copy of the right one.
//
// It can be ended at any point. Until the first file changes, the record is the
// old one. From then on the record names the old and the new digest of each
// file, so that the next Renew, of this version or a later one, still knows
// every file and goes on.
func (s *Store) Renew(name string, tools Tools) (Agent, error) {
	t, unlock, err := s.change(name)
	if err != nil {
		return Agent{}, err
	}
	defer unlock()
	a, err := s.Load(name)
	if err != nil && !errors.Is(err, ErrOutdated) || err == nil && !a.Moved(tools) {
		return a, err
	}
	old, err := s.readRecord(t, name)
	if err != nil {
		return Agent{}, err
	}
	if err := s.untouched(t, old); err != nil {
		return Agent{}, refuse(err, "the agent %q was made with another version of Ataniq and cannot be brought up to date: %v. Ataniq mends no such file: make a new agent", name, err)
	}
	_, r, files, err := s.compose(name, old.Folder, old.Git, tools)
	if err != nil {
		return Agent{}, refuse(err, "the agent %q cannot be brought up to date: %v", name, placeErr(old.Folder, err))
	}
	// Ataniq's protected copy is still of the .git that the old record knows.
	r.GitID = old.GitID
	r = r.sealed()
	if err := s.haveClient(t); err != nil {
		return Agent{}, err
	}
	if err := s.step("client"); err != nil {
		return Agent{}, err
	}

	under := old
	under.Revision, under.Files = r.Revision, maps.Clone(old.Files)
	for rel, now := range r.Files {
		before, ok := old.Files[rel]
		if !ok {
			before = []string{notThere}
		}
		if !slices.Contains(before, now[0]) {
			before = append(slices.Clone(before), now[0])
		}
		under.Files[rel] = before
	}
	if err := s.replace(t, recordFile(name), under.sealed().bytes()); err != nil {
		return Agent{}, err
	}
	for _, rel := range slices.Sorted(maps.Keys(files)) {
		if slices.Equal(old.Files[rel], r.Files[rel]) {
			continue
		}
		if err := s.replace(t, path.Join("agents", name, rel), files[rel]); err != nil {
			return Agent{}, err
		}
	}
	if err := s.replace(t, recordFile(name), r.bytes()); err != nil {
		return Agent{}, err
	}
	return s.Load(name)
}

// Moved says that the programs of a start are at other places than when the
// agent's files were written. [Store.Renew] helps. Without tools nothing is known
// to have moved.
func (a Agent) Moved(tools Tools) bool {
	return tools != Tools{} && tools != a.tools()
}

func (a Agent) tools() Tools {
	return Tools{Bwrap: a.Inputs.Executables.Bwrap, Probe: a.Inputs.Executables.Probe}
}

// RenewGit fits the agent to a .git that came into its folder or went from it.
// For one that came it makes Ataniq's protected copy of the repository's
// settings, by the rules of a first start, and refuses what they refuse. The copy
// of one that is gone is set aside and never used again. One that was made anew is
// one that went and one that came. The caller knows that the agent does not run,
// and keeps it from being started.
//
// It can be ended at any point: the record changes in one step, and a copy that
// the record does not know is never used.
func (s *Store) RenewGit(name string) (Agent, error) {
	t, unlock, err := s.change(name)
	if err != nil {
		return Agent{}, err
	}
	defer unlock()
	old, err := s.Load(name)
	if err != nil || !old.GitChanged() {
		return old, err
	}
	git := hasGit(old.Folder)
	tools := old.tools()
	a, r, _, err := s.compose(name, old.Folder, git, tools)
	if err != nil {
		return Agent{}, placeErr(old.Folder, err)
	}
	// A folder that is gone as a whole has no .git either.
	if err := a.CheckFolder(); err != nil {
		return Agent{}, err
	}
	if git && old.Profile.HasGitRows() {
		if err := mountpoints.LookPlainFolder(a.Profile); err != nil {
			return Agent{}, a.gitErr(err)
		}
		// First the record forgets the old one. It would else fit again if the
		// user put that one back after an interruption, with the new one's copy.
		_, without, _, err := s.compose(name, old.Folder, false, tools)
		if err != nil {
			return Agent{}, placeErr(old.Folder, err)
		}
		if err := s.replace(t, recordFile(name), without.bytes()); err != nil {
			return Agent{}, err
		}
	}
	if git {
		if err := mountpoints.AddGitMeta(a.Profile); err != nil {
			return Agent{}, a.gitErr(err)
		}
		if err := s.step("git"); err != nil {
			return Agent{}, err
		}
		if a.GitChanged() {
			return Agent{}, refuse(nil, "%s/.git changed while Ataniq copied its settings: try again", a.Folder)
		}
	}
	if err := s.replace(t, recordFile(name), r.bytes()); err != nil {
		return Agent{}, err
	}
	if !git {
		if err := mountpoints.SetGitMetaAside(a.Profile); err != nil {
			return Agent{}, a.gitErr(err)
		}
	}
	return a, nil
}

func (a Agent) gitErr(err error) error {
	var p *mountpoints.Problem
	if errors.As(err, &p) {
		return a.words(p)
	}
	return placeErr(a.Folder, err)
}

// change opens the state root for a change of an agent, and keeps every other
// change out until unlock.
func (s *Store) change(name string) (t *tree, unlock func(), err error) {
	if t, err = s.openState(openTree); errors.Is(err, fs.ErrNotExist) {
		return nil, nil, refuse(ErrNoAgent, "there is no agent %q", name)
	}
	if err != nil {
		return nil, nil, err
	}
	lock, err := s.lock(t)
	if err != nil {
		t.Close()
		return nil, nil, err
	}
	return t, func() { lock.Close(); t.Close() }, nil
}

// untouched refuses unless every file of the agent, the client's copy too, is
// one that Ataniq wrote by the record's own word.
func (s *Store) untouched(t *tree, r record) error {
	if r.Files == nil {
		return errors.New("its record does not say what Ataniq wrote, so a changed file cannot be told from a good one")
	}
	if r.sealed().Seal != r.Seal {
		return fmt.Errorf("%s is not what Ataniq wrote", t.abs(recordFile(r.Name)))
	}
	for _, rel := range slices.Sorted(maps.Keys(r.Files)) {
		p := path.Join("agents", r.Name, rel)
		data, err := t.readOwn(p, maxOwnFile)
		is := sum(data)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			is = notThere
		case err != nil:
			return fmt.Errorf("%s: %w", t.abs(p), err)
		}
		if slices.Contains(r.Files[rel], is) {
			continue
		}
		if is == notThere {
			return fmt.Errorf("%s is gone", t.abs(p))
		}
		return fmt.Errorf("%s is not what Ataniq wrote", t.abs(p))
	}
	return s.client.checkCopy(t, s.client.dir()+"/"+r.ClientVersion, pin{r.ClientVersion, r.ClientSHA256})
}

// haveClient makes the copy of the pinned client unless it is there.
func (s *Store) haveClient(t *tree) error {
	switch _, err := t.Lstat(s.client.dir() + "/" + s.pin.version); {
	case err == nil:
		return s.checkCopy(t)
	case !errors.Is(err, fs.ErrNotExist):
		return wrap(t.abs(s.client.dir()), err)
	}
	src, err := s.client.find(s.pathList, s.pin)
	if err != nil {
		return err
	}
	defer src.Close()
	return s.client.install(t, src, s.pin)
}

// replace puts data in the place of the file rel, in one step that is seen whole
// or not at all.
func (s *Store) replace(t *tree, rel string, data []byte) error {
	const tmp = "agents/" + newFile
	if err := t.remove(tmp, 0); err != nil {
		return err
	}
	if err := t.write(tmp, data); err != nil {
		return err
	}
	if err := s.step("written"); err != nil {
		return err
	}
	err := t.in(tmp, func(from int, old string) error {
		return t.in(rel, func(to int, name string) error { return unix.Renameat(from, old, to, name) })
	})
	if err != nil {
		return err
	}
	if err := t.sync(path.Dir(rel)); err != nil {
		return err
	}
	return s.step("replaced")
}
