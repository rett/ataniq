package localagent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/holderctl"
	"ataniq/internal/leadsandbox/profile"
)

const (
	recordVersion  = 1
	newFile        = "record.new" // in agents: a file that is not in its place yet
	maxRecordBytes = 64 << 10     // room for the longest folder and the most websites
	maxNameLen     = 31
	// lockWait is how long a New waits for another one, which may be copying
	// the client.
	lockWait = 2 * time.Minute
)

// Store is the agents of one user.
type Store struct {
	home     string // the user's home; this and the next three are real paths
	state    string // the state root
	runtime  string // ataniq in the user's runtime folder
	config   string // ataniq in the user's settings folder
	rawHome  string // the home as the environment names it
	pathList string
	client   client
	tested   []pin
	revision int
	askLimit time.Duration
	// clientFrom is the file that New took for the client, in words.
	clientFrom string
	// clientProblem: see ClientProblem.
	clientProblem error
	// step is called after each step of a change, and an error ends it there.
	// Only a test sets it.
	step func(string) error
}

// Open finds the user's places in the environment. It makes nothing.
func Open(getenv func(string) string) (*Store, error) {
	s := &Store{
		rawHome: path.Clean(getenv("HOME")), pathList: getenv("PATH"),
		client: theClient(), tested: testedClients(), revision: revision, askLimit: askLimit,
		step: func(string) error { return nil },
	}
	if !path.IsAbs(s.rawHome) {
		return nil, refuse(nil, "HOME does not name your home folder")
	}
	if !path.IsAbs(getenv("XDG_RUNTIME_DIR")) {
		return nil, refuse(nil, "XDG_RUNTIME_DIR does not name your runtime folder: Ataniq needs an ordinary login of your own, not one through su or sudo")
	}
	for _, p := range []struct {
		to                 *string
		name, unset, below string
	}{
		{&s.home, "HOME", "", ""},
		{&s.runtime, "XDG_RUNTIME_DIR", "", "ataniq"},
		{&s.state, "XDG_STATE_HOME", s.rawHome + "/.local/state", "ataniq/local"},
		{&s.config, "XDG_CONFIG_HOME", s.rawHome + "/.config", "ataniq"},
	} {
		base := getenv(p.name)
		if !path.IsAbs(base) { // which the XDG rules treat as unset
			base = p.unset
		}
		real, err := realPath(path.Clean(base))
		if err != nil {
			return nil, refuse(err, "the folder %s cannot be used: %v", base, err)
		}
		*p.to = path.Join(real, p.below)
	}
	if s.home == profile.HomeInside {
		return nil, refuse(nil, "your home folder is %s, which is also the name of an agent's own home inside the sandbox: Ataniq cannot tell the two apart", s.home)
	}
	var st unix.Stat_t
	if err := unix.Stat(s.home, &st); err != nil || st.Uid != uint32(os.Geteuid()) {
		return nil, refuse(err, "the home folder %s is not this user's own: run Ataniq as yourself and not through sudo", s.home)
	}
	return s, nil
}

// CheckName refuses a name that no agent can have. The holder knows the agent as
// the role NAME/lead, so a name must be a project's name too.
func CheckName(name string) error {
	ok := name != "" && len(name) <= maxNameLen && name[0] >= 'a' && name[0] <= 'z' && !strings.HasSuffix(name, "-")
	for _, r := range name {
		ok = ok && (r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-')
	}
	if !ok {
		return refuse(nil, "%q cannot be the name of an agent: use 1 to %d of the characters a-z, 0-9 and -. It must begin with a letter and must not end with -", name, maxNameLen)
	}
	return nil
}

// openState opens the state root with open.
func (s *Store) openState(open func(string) (*tree, error)) (*tree, error) {
	t, err := open(s.state)
	if err != nil {
		return nil, err
	}
	if err := t.private("."); err != nil {
		t.Close()
		return nil, err
	}
	return t, nil
}

// lock keeps every other New out until the file is closed.
func (s *Store) lock(t *tree) (*os.File, error) {
	f, err := holderctl.OpenPrivate(t.abs("lock"), os.O_RDWR, true)
	if err != nil {
		return nil, fmt.Errorf("localagent: the lock in %s: %w", t.path, err)
	}
	for end := time.Now().Add(lockWait); ; time.Sleep(10 * time.Millisecond) {
		err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if err != unix.EWOULDBLOCK && err != unix.EINTR {
			f.Close()
			return nil, fmt.Errorf("localagent: %s: %w", f.Name(), err)
		}
		if time.Now().After(end) {
			f.Close()
			return nil, refuse(err, "another ataniq command is still at work on the agents: try again when it is done")
		}
	}
}

// record is agents/NAME.json.
type record struct {
	Version       int    `json:"version"`
	Name          string `json:"name"`
	Folder        string `json:"folder"`
	Git           bool   `json:"git"`              // the folder had a .git
	GitID         string `json:"git_id,omitempty"` // which one: see gitID
	ClientVersion string `json:"client_version"`
	ClientSHA256  string `json:"client_sha256"`
	ProfileDigest string `json:"profile_digest"`
	Access        Access `json:"access,omitzero"`
	SignIn        SignIn `json:"sign_in,omitempty"`

	// Revision is the revision of the Ataniq that wrote the files, and Files the
	// SHA-256 of each file by its path below the agent's State. A file has more
	// than one while a Renew or a SetAccess is under way.
	Revision int                 `json:"revision,omitempty"`
	Files    map[string][]string `json:"files,omitempty"`
	// Seal is the SHA-256 of the record without it. It finds damage, and does not
	// hold off a program that wants to change the record.
	Seal string `json:"seal,omitempty"`
}

func (r record) client() pin { return pin{r.ClientVersion, r.ClientSHA256} }

// notThere stands in Files for a file that may be missing.
const notThere = ""

// sealed is r with its right seal.
func (r record) sealed() record {
	r.Seal = ""
	r.Seal = sum(r.bytes())
	return r
}

func checkSeal(t *tree, r record) error {
	if r.sealed().Seal != r.Seal {
		return refuse(nil, "the record %s of the agent %q cannot be used: it is not what Ataniq wrote", t.abs(recordFile(r.Name)), r.Name)
	}
	return nil
}

// unfinished says that a Renew or a SetAccess was ended before its last step.
func (r record) unfinished() bool {
	for _, digests := range r.Files {
		if len(digests) > 1 {
			return true
		}
	}
	return false
}

func (r record) bytes() []byte {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		panic(err) // text, numbers and a bool
	}
	return append(b, '\n')
}

func recordFile(name string) string { return "agents/" + name + ".json" }

func (s *Store) readRecord(t *tree, name string) (record, error) {
	data, err := t.readOwn(recordFile(name), maxRecordBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return record{}, refuse(ErrNoAgent, "there is no agent %q", name)
	}
	var r record
	if err == nil {
		// First alone, because a newer record can have another form.
		var by struct{ Version, Revision int }
		if json.Unmarshal(data, &by) == nil && (by.Version > recordVersion || by.Revision > s.revision) {
			return record{}, refuse(ErrNewer, "the agent %q was made or last opened with a newer Ataniq than this one, and an older Ataniq cannot run it: install the newer one again", name)
		}
		err = json.Unmarshal(data, &r)
	}
	// Written again it must give the same bytes. That refuses an unknown, a
	// missing and a double key.
	if err == nil && (r.Version != recordVersion || r.Name != name || !bytes.Equal(r.bytes(), data)) {
		err = errors.New("it is not what Ataniq wrote")
	}
	if err == nil {
		err = errors.Join(r.Access.Check(), checkSignIn(r.SignIn))
	}
	if err != nil {
		return record{}, refuse(err, "the record %s of the agent %q cannot be used: %v", t.abs(recordFile(name)), name, err)
	}
	return r, nil
}

// Entry is one agent in a list. When Problem is set, only the Name is known.
type Entry struct {
	Name, Folder, ClientVersion string
	Access                      Access
	SignIn                      SignIn
	Problem                     error
}

// List names every agent, sorted. It reads the records only, so [Store.Load] can
// still refuse an agent that has no Problem here.
func (s *Store) List() ([]Entry, error) {
	t, err := s.openState(openTree)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer t.Close()
	return s.list(t)
}

func (s *Store) list(t *tree) ([]Entry, error) {
	names, err := t.ReadDirNames("agents", maxNames)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, wrap(t.abs("agents"), err)
	}
	var out []Entry
	for _, n := range names {
		name, ok := strings.CutSuffix(n, ".json")
		if !ok || CheckName(name) != nil {
			continue
		}
		r, err := s.readRecord(t, name)
		if errors.Is(err, ErrNoAgent) {
			continue // it went away after the names were read
		}
		out = append(out, Entry{Name: name, Folder: r.Folder, ClientVersion: r.ClientVersion, Access: r.Access, SignIn: r.SignIn, Problem: err})
	}
	return out, nil
}
