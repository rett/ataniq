package localagent

import (
	"bytes"
	"errors"
	"io/fs"
	"path"
	"strings"

	"ataniq/internal/leadholder/sandboxstart"
)

// Load reads an agent and checks all that Ataniq wrote for it, with every byte of
// the client's copy. It does not look at the user's folder: [Agent.CheckFolder]
// does.
//
// An agent that another version of Ataniq wrote is refused: [ErrOutdated] comes
// with the places of the agent, and [Store.Renew] helps, and [ErrNewer] with
// nothing.
func (s *Store) Load(name string) (Agent, error) {
	return s.load(name, s.client.check)
}

// Loader returns a Load for a command that looks at many agents. It reads each
// copy of the client, which they share, only once.
func (s *Store) Loader() func(name string) (Agent, error) {
	results := map[pin]error{}
	once := func(t *tree, want pin) error {
		result, done := results[want]
		if !done {
			result = s.client.check(t, want)
			results[want] = result
		}
		return result
	}
	return func(name string) (Agent, error) { return s.load(name, once) }
}

func (s *Store) load(name string, checkCopy func(*tree, pin) error) (Agent, error) {
	a, err := s.loadFiles(name, checkCopy)
	if err != nil || a.SignIn != APIKey {
		return a, err
	}
	t, err := s.openState(openTree)
	if err != nil {
		return Agent{}, err
	}
	defer t.Close()
	if err := t.hasKey(name); err != nil {
		return Agent{}, err
	}
	return a, nil
}

// loadFiles is load for an agent whose API key can be missing.
func (s *Store) loadFiles(name string, checkCopy func(*tree, pin) error) (Agent, error) {
	if err := CheckName(name); err != nil {
		return Agent{}, err
	}
	t, err := s.openState(openTree)
	if errors.Is(err, fs.ErrNotExist) {
		return Agent{}, refuse(ErrNoAgent, "there is no agent %q", name)
	}
	if err != nil {
		return Agent{}, err
	}
	defer t.Close()
	r, err := s.readRecord(t, name)
	if err != nil {
		return Agent{}, err
	}
	const renews = "it is brought up to date when it is opened"
	if r.Revision < s.revision || r.unfinished() {
		return s.places(r), refuse(ErrOutdated, "the agent %q was made with another version of Ataniq: %s", name, renews)
	}
	if err := s.unfit(r.client()); err != nil {
		return s.places(r), refuse(ErrOutdated, "the agent %q can no longer use its copy of the client, because %v: %s", name, err, renews)
	}
	files, err := s.given(r)
	if err != nil {
		return Agent{}, err
	}
	// Only inputs.json knows the paths of the tools. checkInputs compares the
	// rest of it.
	in, err := sandboxstart.ReadInputs(path.Join(s.state, "agents", name, inputsFile))
	if err != nil {
		return Agent{}, refuse(err, "the start inputs of the agent %q cannot be used: %v", name, err)
	}
	a, err := s.agent(r, files, Tools{Bwrap: in.Executables.Bwrap, Probe: in.Executables.Probe})
	if err != nil {
		return Agent{}, refuse(err, "the agent %q cannot be used: %v", name, placeErr(r.Folder, err))
	}
	if a.ProfileDigest != r.ProfileDigest {
		return s.places(r), refuse(ErrOutdated, "the agent %q was made for another sandbox than the one this Ataniq builds: %s", name, renews)
	}
	if err := a.checkInputs(); err != nil {
		return Agent{}, err
	}
	for rel, want := range files {
		p := path.Join("agents", name, rel)
		got, err := t.readOwn(p, int64(len(want)))
		if err == nil && !bytes.Equal(got, want) {
			err = errors.New("it is not what Ataniq wrote")
		}
		if err != nil {
			return Agent{}, refuse(err, "the file %s of the agent %q cannot be used: %v", t.abs(p), name, err)
		}
	}
	if err := checkSeal(t, r); err != nil {
		return Agent{}, err
	}
	if err := checkCopy(t, r.client()); err != nil {
		return Agent{}, err
	}
	return a, nil
}

// MakeRuntimeFolders makes the folders of the sockets, which are gone after a
// reboot. Call it before every start.
func (a Agent) MakeRuntimeFolders() error {
	ataniq := a.Profile.Folder.RuntimeDir
	base := path.Dir(ataniq)
	t, err := openTree(base)
	if err != nil {
		return err
	}
	defer t.Close()
	if err := t.private("."); err != nil {
		return err
	}
	for _, leaf := range []string{a.Runtime, a.Egress} {
		rel := ""
		for _, n := range strings.Split(strings.TrimPrefix(leaf, base+"/"), "/") {
			rel = path.Join(rel, n)
			if err := t.mkdir(rel); err != nil {
				return err
			}
		}
	}
	return nil
}
