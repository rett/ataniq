package localagent

import (
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/safefile"
)

// maxSocketPath is the longest path a Unix socket can have.
const maxSocketPath = 107

// New makes an agent that may work in folder, or in a new folder ~/ataniq/NAME
// when folder is empty. It starts nothing. A folder that the user names must be
// there, and New writes nothing in it.
func (s *Store) New(name, folder string, tools Tools) (Agent, error) {
	if err := CheckName(name); err != nil {
		return Agent{}, err
	}
	makeFolder := folder == ""
	if makeFolder {
		folder = path.Join(s.home, "ataniq", name)
	}
	folder = s.throughHome(folder)
	if !path.IsAbs(folder) {
		return Agent{}, refuse(nil, "the folder %q must be named by its whole path", folder)
	}
	if !utf8.ValidString(folder) { // it would change in the record
		return Agent{}, refuse(nil, "the name of the folder %q is not valid UTF-8 text: rename it", folder)
	}
	// CheckFolder says the same later on. This comes before anything is made,
	// and with the folder above the state root, where Ataniq's other modes have
	// their state.
	if err := s.place(folder).CheckPlace(path.Dir(s.state)); err != nil {
		if name := s.hidden(folder); name != "" {
			return Agent{}, refuse(err, "the folder %s is hidden or lies in a hidden one, because the name %q begins with a dot. Such folders hold settings and sign-ins: choose another folder", folder, name)
		}
		return Agent{}, placeErr(folder, err)
	}
	// The client is looked for last, because that takes time. What is needed of the
	// agent before is the same with every client.
	a, _, _, err := s.compose(name, folder, hasGit(folder), s.tested[0], tools)
	if err != nil {
		return Agent{}, err
	}
	for _, p := range []string{a.Runtime + "/control.sock", a.Egress + "/egress.sock"} {
		if len(p) > maxSocketPath {
			return Agent{}, refuse(nil, "the path %s is too long for a socket (%d bytes, at most %d): choose a shorter name for the agent, or a shorter XDG_RUNTIME_DIR", p, len(p), maxSocketPath)
		}
	}
	if !makeFolder {
		if err := a.lookFolder(); err != nil {
			return Agent{}, err
		}
	}
	t, err := s.openState(makeTree)
	if err != nil {
		return Agent{}, err
	}
	defer t.Close()
	lock, err := s.lock(t)
	if err != nil {
		return Agent{}, err
	}
	defer lock.Close()
	if err := s.free(t, name, folder); err != nil {
		return Agent{}, err
	}
	m := &memory{}
	no, err := s.barred(t)
	if err != nil {
		return Agent{}, err
	}
	own, err := s.findClient(no, tools, m)
	if err != nil {
		return Agent{}, err
	}
	defer own.file.Close()
	if err := s.clash(t, own); err != nil {
		return Agent{}, err
	}
	s.clientFrom = own.name
	a, r, files, err := s.compose(name, folder, hasGit(folder), own.pin, tools)
	if err != nil {
		return Agent{}, err
	}
	if makeFolder {
		if err := makeEmpty(folder); err != nil {
			return Agent{}, err
		}
	}

	if err := s.makeFolders(t, name, files); err != nil {
		return Agent{}, err
	}
	if err := s.step("folders"); err != nil {
		return Agent{}, err
	}
	if err := a.CheckFolder(); err != nil {
		return Agent{}, err
	}
	if err := s.client.install(t, own); err != nil {
		return Agent{}, err
	}
	if err := s.step("client"); err != nil {
		return Agent{}, err
	}
	for rel, data := range files {
		if err := t.write(path.Join("agents", name, rel), data); err != nil {
			return Agent{}, err
		}
		if err := s.step("file"); err != nil {
			return Agent{}, err
		}
	}
	if err := a.checkInputs(); err != nil {
		return Agent{}, err
	}
	if err := s.commit(t, r); err != nil {
		return Agent{}, err
	}
	s.keep(t, m)
	return a, nil
}

// throughHome names a folder in the home by the home's real path, for a machine
// whose /home is a link.
func (s *Store) throughHome(folder string) string {
	folder = path.Clean(folder)
	if rest, ok := strings.CutPrefix(folder, s.rawHome+"/"); ok {
		return s.home + "/" + rest
	}
	return folder
}

// hidden is the first name with a dot before it on the way to the folder, below the
// home if the folder lies there, or "". The home and what is above it are refused
// for that.
func (s *Store) hidden(folder string) string {
	if strings.HasPrefix(s.home+"/", folder+"/") {
		return ""
	}
	way, _ := strings.CutPrefix(folder, s.home+"/")
	for _, name := range strings.Split(way, "/") {
		if strings.HasPrefix(name, ".") {
			return name
		}
	}
	return ""
}

// free refuses a name that is taken. It refuses a folder that is another agent's,
// holds it or lies in it, because one agent could then change the other's work,
// or the way to its folder.
func (s *Store) free(t *tree, name, folder string) error {
	all, err := s.list(t)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(all, func(e Entry) bool { return e.Name == name }) {
		return refuse(ErrExists, "there is already an agent %q", name)
	}
	for _, e := range all {
		switch {
		case e.Problem != nil:
			return refuse(e.Problem, "Ataniq cannot tell which folder the agent %q works in, so it gives out no other: %v", e.Name, e.Problem)
		case e.Folder == folder:
			return refuse(nil, "the agent %q already works in %s", e.Name, folder)
		case strings.HasPrefix(folder, e.Folder+"/"), strings.HasPrefix(e.Folder, folder+"/"):
			return refuse(nil, "the folder %s and the folder %s of the agent %q lie one in the other, and two agents share no files", folder, e.Folder, e.Name)
		}
	}
	return nil
}

// makeEmpty makes the default folder. An empty one may be from an interrupted
// New. Any other is the user's, who has to name it.
func makeEmpty(folder string) error {
	w, err := makeTree(folder)
	if err != nil {
		return err
	}
	defer w.Close()
	names, err := w.ReadDirNames(".", 1)
	if err != nil && !errors.Is(err, safefile.ErrTooLarge) {
		return wrap(folder, err)
	}
	if err != nil || len(names) > 0 {
		return refuse(nil, "%s is there and is not empty: name it as the folder if the agent is to work in it, or choose another name for the agent", folder)
	}
	return nil
}

// makeFolders makes the agent's folders below the state root. It removes the
// files, by their names in files, that an interrupted New wrote. It refuses a
// folder that holds anything else, which may be the login of an agent whose
// record is lost.
func (s *Store) makeFolders(t *tree, name string, files map[string][]byte) error {
	l := layout(s.state, name)
	config, err := l.ConfigDir(profile.Runtime(s.client.Program))
	if err != nil {
		return err
	}
	below := func(abs string) string { return strings.TrimPrefix(abs, s.state+"/") }
	for _, d := range []string{
		"agents", "leads", "clients", s.client.dir(),
		below(l.MirrorsDir()), below(l.MailboxesDir()), below(l.PublishedDir()),
	} {
		if err := t.mkdir(d); err != nil {
			return err
		}
	}
	own := "agents/" + name
	dirs := []string{
		own, own + "/git", own + "/skills", own + "/qargi", own + "/assignment", own + "/projection",
		below(l.LeadDir()), below(l.Holder()), below(l.Home()), below(l.ConfigRoot()), below(config),
		below(l.QargiRecords()), below(l.Requests()), below(l.Mail()),
		below(l.Mirror()), below(l.Mailbox()), below(l.Published()),
	}
	var old []string
	for _, d := range dirs {
		if err := t.mkdir(d); err != nil {
			return err
		}
		names, err := t.ReadDirNames(d, maxNames)
		if err != nil {
			return wrap(t.abs(d), err)
		}
		for _, n := range names {
			p := d + "/" + n
			if slices.Contains(dirs, p) {
				continue
			}
			if _, ok := files[strings.TrimPrefix(p, own+"/")]; !ok {
				return refuse(nil, "there is no agent %q, but %s is there and does not come from an interrupted command. It may be from an agent whose record is lost: move %s and %s away, or choose another name",
					name, t.abs(p), t.abs(own), l.LeadDir())
			}
			info, err := t.Lstat(p)
			if err != nil {
				return wrap(t.abs(p), err)
			}
			if err := checkOwn(t.abs(p), info, fileMode, false); err != nil {
				return err
			}
			old = append(old, p)
		}
	}
	for _, p := range old {
		if err := t.remove(p, 0); err != nil {
			return err
		}
	}
	return t.sync(dirs...)
}

// commit writes the record, and with it there is an agent.
func (s *Store) commit(t *tree, r record) error {
	sub, err := t.SubRoot("agents")
	if err != nil {
		return wrap(t.abs("agents"), err)
	}
	dir := &tree{sub, t.abs("agents")}
	defer dir.Close()
	if err := dir.remove(newFile, 0); err != nil {
		return err
	}
	if err := dir.write(newFile, r.bytes()); err != nil {
		return err
	}
	if err := s.step("record"); err != nil {
		return err
	}
	if err := dir.RenameNoReplace(newFile, path.Base(recordFile(r.Name))); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return refuse(ErrExists, "there is already an agent %q", r.Name)
		}
		return wrap(dir.path, err)
	}
	return dir.sync(".")
}
