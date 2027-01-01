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
// it with every change of the settings, the filter, the profile, the inputs or
// another file: TestRevision or TestAccessGolden fails until that is done. It
// tells an older agent from one of a newer Ataniq. The revision 2 writes the same
// files as 1, but for any version of the client, and an Ataniq of revision 1 must
// not take such an agent back to the one that it knows. The revision 3 writes the
// same files as 2 for an agent without access to the web, which is all that 2
// knows. The revision 4 never mounts the folder of the keys, and knows the sign-in
// with one. It also has the hook for the client's questions.
//
// It is a variable for the tests of the command.
var revision = 4

// maxOwnFile bounds a file that Ataniq wrote for an agent.
const maxOwnFile = 1 << 20

// Renew writes Ataniq's own files of an agent anew when another version of
// Ataniq wrote them ([ErrOutdated]), when they name the programs of a start at
// other places than tools ([Agent.Moved]), or when the user's own client is newer
// than the agent's ([Store.HasNewerClient]). The name, the folder, the epoch and
// the agent's own folders, with its login, stay as they are. The caller knows that
// the agent does not run, and keeps it from being started.
//
// It works only on an agent whose files are byte for byte those that the record
// names, and mends no other. The agent never gets an older client than it has. It
// keeps its copy when the user's client cannot be used: see
// [Store.ClientProblem].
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
	outdated := errors.Is(err, ErrOutdated)
	if err != nil && !outdated {
		return a, err
	}
	old, err := s.readRecord(t, name)
	if err != nil {
		return Agent{}, err
	}
	if outdated { // Load has read the files of every other agent
		if err := s.untouched(t, old); err != nil {
			return Agent{}, refuse(err, "the agent %q was made with another version of Ataniq and cannot be brought up to date: %v. Ataniq mends no such file: make a new agent", name, err)
		}
	}
	client, why := s.bring(t, old.client(), tools)
	if !outdated && !a.Moved(tools) && client == old.client() {
		return a, nil
	}
	if err := s.unfit(client); err != nil {
		return Agent{}, refuse(err, "the agent %q can no longer use its copy of the client, because %v, and your own client cannot take its place: %v", name, err, why)
	}
	// The rest stays, also which .git Ataniq's protected copy is of.
	r := old
	r.ClientVersion, r.ClientSHA256 = client.version, client.sha256
	_, r, files, err := s.write(r, tools)
	if err != nil {
		s.dropClients(t) // one that was copied just now
		return Agent{}, refuse(err, "the agent %q cannot be brought up to date: %v", name, placeErr(old.Folder, err))
	}
	if err := s.step("client"); err != nil {
		return Agent{}, err
	}
	if err := s.rewrite(t, old, r, files); err != nil {
		return Agent{}, err
	}
	return s.Load(name)
}

// rewrite puts the record r and its files in the place of old and its files. When
// it is ended before its last step, the record has r's access and sign-in with the
// digests of both, and the next Renew, SetAccess or SetKey goes on from there.
func (s *Store) rewrite(t *tree, old, r record, files map[string][]byte) error {
	under := old
	under.Access, under.SignIn = r.Access, r.SignIn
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
	if err := s.replace(t, recordFile(r.Name), under.sealed().bytes()); err != nil {
		return err
	}
	for _, rel := range slices.Sorted(maps.Keys(files)) {
		if slices.Equal(old.Files[rel], r.Files[rel]) {
			continue
		}
		if err := s.replace(t, path.Join("agents", r.Name, rel), files[rel]); err != nil {
			return err
		}
	}
	if err := s.replace(t, recordFile(r.Name), r.bytes()); err != nil {
		return err
	}
	s.dropClients(t)
	return nil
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
	with := func(git bool) record {
		r := chosen(name, old.Folder, git, old.client(), old.Access)
		r.SignIn = old.SignIn
		return r
	}
	a, r, _, err := s.write(with(git), tools)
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
		_, without, _, err := s.write(with(false), tools)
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
	return s.client.checkCopy(t, s.client.dir()+"/"+r.ClientVersion, r.client())
}

// HasNewerClient says that the user's own client is newer than that of the agent,
// and good for it: [Store.Renew] then brings the agent to its version. It reads
// the user's client only when that is not the file that it was at the last look.
func (s *Store) HasNewerClient(a Agent, tools Tools) bool {
	t, unlock, err := s.change(a.Name)
	if err != nil {
		s.clientProblem = err
		return false
	}
	defer unlock()
	own, _ := s.newer(t, a.client(), tools)
	if own == nil {
		return false
	}
	own.file.Close()
	return true
}

// ClientProblem says why the agent of the last HasNewerClient or Renew kept its
// client although the user's own may be newer, or is nil. A file that cannot be
// used is told once, and again only after it has changed. What can pass without a
// change of the file is told each time.
func (s *Store) ClientProblem() error { return s.clientProblem }

// newer opens the user's client if it is newer than have and no other agent stands
// against it. Otherwise it says why not. The caller holds the lock.
func (s *Store) newer(t *tree, have pin, tools Tools) (*found, error) {
	no, err := s.barred(t)
	if err != nil {
		s.clientProblem = err
		return nil, err
	}
	m := s.recall(t)
	own, err := s.findClient(no, tools, m)
	s.keep(t, m)
	if err != nil {
		if m.news || errors.Is(err, errBarred) {
			s.clientProblem = err
		}
		return nil, err
	}
	if compareVersions(own.version, have.version) <= 0 {
		err = refuse(nil, "it is version %s, which is not newer than the agent's. Install a newer version from the provider and try again", own.version)
	} else if err = s.clash(t, own); err != nil {
		s.clientProblem = err
	}
	if err != nil {
		own.file.Close()
		return nil, err
	}
	return own, nil
}

// bring makes the copy of the user's client if it is newer than have, and returns
// the client that the agent is to have. When that is still have, the error says
// why.
func (s *Store) bring(t *tree, have pin, tools Tools) (pin, error) {
	own, err := s.newer(t, have, tools)
	if err != nil {
		return have, err
	}
	defer own.file.Close()
	if err := s.client.install(t, own); err != nil {
		if errors.Is(err, errChanged) {
			s.forget(t)
		}
		s.clientProblem = err
		return have, err
	}
	return own.pin, nil
}

// replace puts data in the place of the file rel, in one step that is seen whole
// or not at all.
func (s *Store) replace(t *tree, rel string, data []byte) error {
	return s.swap(t, "agents/"+newFile, rel, data)
}

// swap is replace by way of the file tmp, which it first removes.
func (s *Store) swap(t *tree, tmp, rel string, data []byte) error {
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
