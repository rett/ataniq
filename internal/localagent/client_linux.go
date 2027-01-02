package localagent

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
)

const (
	// maxClientBytes bounds the client's program, as the start does.
	maxClientBytes = 512 << 20
	// clientMode is the mode of the client's copy and of its folders.
	clientMode = 0o555
	// newCopy is where a copy is built and taken apart, beside its place.
	newCopy = "new"

	versionSlot = "@VERSION@"
	siteSlot    = "@SITE@"
	// loopbackSlot is the address of the network helper as the sandbox sees it.
	loopbackSlot = "@LOOPBACK@"
	// promptSlot and folderSlot are the fixed prompt of a job and the folder that
	// has its file.
	promptSlot = "@PROMPT@"
	folderSlot = "@FOLDER@"
	// markerName is the settings' variable whose value the probe looks for.
	markerName = "ATANIQ_SETTINGS"
)

// client.json is the provider's data in core. The boundary rule (TestBoundaryWords)
// wants a provider's words in packs/, but it reads Go files only and does not see
// this one. The data is here because a pack describes its client for the leads of
// a project, through a registry. This mode has no registry: it has one client and
// needs a few words of it. With a second client the file belongs into the packs.
//
//go:embed client.json
var clientJSON []byte

// client is what client.json says.
type client struct {
	// Program is the program's name on PATH, and the profile's name of the
	// runtime.
	Program string `json:"program"`
	// Places are the files where the client itself can be when the one on PATH
	// only starts it. "~" stands for the home, and a last name @VERSION@ for every
	// file there that has a version for its name.
	Places []string `json:"places"`
	// Settings are those of an agent that may not use the web: they deny every
	// tool for it. Their one hook hands each question of the client to the network
	// helper, for as long as the user has to answer. Where nothing answers it, the
	// client goes on as without a hook.
	Settings json.RawMessage `json:"settings"`
	// Web has the rules that each level of the web but [WebOff] allows, and Site
	// the rule for one website, named by @SITE@.
	Web  map[string][]string `json:"web"`
	Site string              `json:"site"`
	// Continue has the word on the command line with which the client goes on with
	// its last conversation, and the pattern of the files that it stores them in,
	// below its config folder. With the word and no such file it ends at once.
	Continue struct {
		Word   string `json:"word"`
		Stored string `json:"stored"`
	} `json:"continue"`
	// Key has the host that a user's API key is for, and the settings that an agent
	// with one has besides: they send the client's requests to the network helper,
	// with a placeholder for the key.
	Key struct {
		Host     string                     `json:"host"`
		Settings map[string]json.RawMessage `json:"settings"`
		Env      map[string]string          `json:"env"`
	} `json:"key"`
	// Job has the arguments for a run without a screen. They let the client read the
	// folder of the job, which is not the one that it works in, without a question.
	// Limit is the word before the most US dollars that it may spend.
	Job struct {
		Arguments []string    `json:"arguments"`
		Limit     string      `json:"limit"`
		Answer    answerWords `json:"answer"`
	} `json:"job"`
}

// answerWords are the client's words in the JSON object that it writes at the end of a
// job. Final is the value of the member Type in that object, and Success and OverLimit
// are two values of the member Kind. The others are names of members.
type answerWords struct {
	Type      string `json:"type"`
	Final     string `json:"final"`
	Kind      string `json:"kind"`
	Success   string `json:"success"`
	OverLimit string `json:"overLimit"`
	Failed    string `json:"failed"`
	Text      string `json:"text"`
	Errors    string `json:"errors"`
	Cost      string `json:"cost"`
}

func theClient() client {
	var c client
	if err := json.Unmarshal(clientJSON, &c); err != nil {
		panic(err) // a built-in file
	}
	return c
}

// settings is the managed-settings file for one version of the client.
func (c client) settings(version string) []byte {
	var b bytes.Buffer
	if err := json.Indent(&b, c.Settings, "", "  "); err != nil {
		panic(err)
	}
	b.WriteByte('\n')
	return []byte(strings.NewReplacer(versionSlot, version, loopbackSlot, loopback()).Replace(b.String()))
}

// settingsFor is settings with what the access allows. To the client a denied tool
// is denied in every use, so a tool of which a rule allows a part is not denied.
func (c client) settingsFor(version string, a Access) []byte {
	out := c.settings(version)
	allow := slices.Clone(c.Web[a.Web])
	for _, site := range a.Sites {
		allow = append(allow, strings.ReplaceAll(c.Site, siteSlot, site))
	}
	if len(allow) == 0 {
		return out
	}
	var all, rules map[string]json.RawMessage
	var deny []string
	read(out, &all)
	read(all["permissions"], &rules)
	read(rules["deny"], &deny)
	deny = slices.DeleteFunc(deny, func(tool string) bool {
		return slices.ContainsFunc(allow, func(rule string) bool { return rule == tool || strings.HasPrefix(rule, tool+"(") })
	})
	rules["allow"], rules["deny"] = write(allow), write(deny)
	all["permissions"] = write(rules)
	return write(all)
}

// withKey is the settings with those of an agent that has an API key.
func (c client) withKey(settings []byte) []byte {
	var all map[string]json.RawMessage
	read(settings, &all)
	maps.Copy(all, c.Key.Settings)
	all["env"] = write(c.variables(APIKey))
	return write(all)
}

// read and write are for the built-in file and what is made of it.
func read(data []byte, to any) {
	if err := json.Unmarshal(data, to); err != nil {
		panic(err)
	}
}

func write(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	if err := e.Encode(v); err != nil {
		panic(err)
	}
	return b.Bytes()
}

// loopback is the address at which the sandbox reaches the network helper.
func loopback() string {
	policy, err := sandboxnet.LookupPolicy(network)
	if err != nil {
		panic(err) // a built-in policy
	}
	return policy.ProxyURL()
}

// variables are the variables in the settings.
func (c client) variables(s SignIn) map[string]string {
	var is struct {
		Env map[string]string `json:"env"`
	}
	read(c.Settings, &is)
	if s == APIKey {
		for name, value := range c.Key.Env {
			is.Env[name] = strings.ReplaceAll(value, loopbackSlot, loopback())
		}
	}
	return is.Env
}

func (c client) env() []profile.EnvVar { return c.envWith(Subscription) }

// envWith is the settings' variables, sorted by name. The client gets them with its
// start too, because it does things before it has read its settings.
func (c client) envWith(s SignIn) []profile.EnvVar {
	var out []profile.EnvVar
	for name, value := range c.variables(s) {
		out = append(out, profile.EnvVar{Name: name, Value: value})
	}
	slices.SortFunc(out, func(a, b profile.EnvVar) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func (c client) marker() string {
	env := c.env()
	return env[slices.IndexFunc(env, func(v profile.EnvVar) bool { return v.Name == markerName })].Value
}

// dir is the folder of the client's versions, below the state root.
func (c client) dir() string { return "clients/" + c.Program }

// errElsewhere is behind the refusal of a PATH without the client itself, which
// can still be at one of its usual places.
var errElsewhere = errors.New("the client itself is not in the PATH")

// errBarred is behind the refusal of a client that an agent could have changed.
var errBarred = errors.New("an agent could have changed the client")

// barred is a folder that no client is taken from, because an agent can write in
// it, or change what its links lead to.
type barred struct{ dir, words string }

// barred gives the folder of every agent, and Ataniq's own ones, which hold the
// homes of the agents.
func (s *Store) barred(t *tree) ([]barred, error) {
	all, err := s.list(t)
	if err != nil {
		return nil, err
	}
	const own = "among Ataniq's own files, where the agents have their homes"
	out := []barred{{path.Dir(s.state), own}, {s.runtime, own}}
	for _, e := range all {
		if e.Problem != nil {
			return nil, refuse(errors.Join(errBarred, e.Problem), "Ataniq cannot tell which folder the agent %q works in, and so not whether that agent could have changed your client: %v", e.Name, e.Problem)
		}
		out = append(out, barred{e.Folder, fmt.Sprintf("in the folder of the agent %q, which could have changed it", e.Name)})
	}
	return out, nil
}

// clash refuses the user's client when an agent has another program of the same
// version: there is one place for the copy of a version.
func (s *Store) clash(t *tree, own *found) error {
	all, err := s.list(t)
	if err != nil {
		return err
	}
	for _, e := range all {
		r, err := s.readRecord(t, e.Name)
		if err != nil {
			return err
		}
		if r.ClientVersion == own.version && r.ClientSHA256 != own.sha256 {
			return refuse(nil, "your client %s is version %s, and so is that of the agent %q, but they are two different programs, so one of them was changed. The SHA-256 of yours is %s, and that of the agent's is %s. Install a newer version from the provider and try again", own.name, own.version, e.Name, own.sha256, r.ClientSHA256)
		}
	}
	return nil
}

// errChanged is behind the refusal of a client that is not what it was when it was
// judged.
var errChanged = errors.New("the client changed")

// found is the user's own client.
type found struct {
	pin
	file *os.File
	name string // the file in words for the user
}

// findClient opens the client for an agent, and refuses all that no agent may run.
// It looks at the one that the user's shell would start. When that is a script,
// or when there is none, it looks at the client's usual places. It does not read a
// script to learn what it starts. Nothing in one of the folders no is read or run.
func (s *Store) findClient(no []barred, tools Tools, m *memory) (*found, error) {
	own, err := s.openClient(s.client.onPath(s.pathList), no, tools, m)
	if !errors.Is(err, errElsewhere) {
		return own, err
	}
	var others []string
	for _, p := range s.usualPlaces() {
		if !isProgram(p) {
			continue
		}
		if own, err := s.openClient(p, no, tools, m); err == nil {
			return own, nil
		}
		others = append(others, p)
	}
	if len(others) > 0 {
		err = refuse(err, "%v. Ataniq also looked at %s, and cannot use that either", err, strings.Join(others, " and at "))
	}
	return nil, err
}

// usualPlaces are the files of the client's places, the newest version first.
func (s *Store) usualPlaces() []string {
	var out []string
	for _, p := range s.client.Places {
		if rest, ok := strings.CutPrefix(p, "~/"); ok {
			p = path.Join(s.home, rest)
		}
		dir, ok := strings.CutSuffix(p, "/"+versionSlot)
		if !ok {
			out = append(out, p)
			continue
		}
		var versions []string
		entries, _ := os.ReadDir(dir) // no folder, no client in it
		for _, e := range entries {
			if versionName.MatchString(e.Name()) {
				versions = append(versions, e.Name())
			}
		}
		slices.SortFunc(versions, func(a, b string) int { return compareVersions(b, a) })
		for _, v := range versions {
			out = append(out, dir+"/"+v)
		}
	}
	return out
}

// onPath is the first program with the client's name in the folders of PATH, or
// "".
func (c client) onPath(pathList string) string {
	for _, dir := range filepath.SplitList(pathList) {
		if p := path.Join(dir, c.Program); path.IsAbs(p) && isProgram(p) {
			return p
		}
	}
	return ""
}

func isProgram(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0
}

// openClient opens the program p, or refuses it when no agent may run it.
func (s *Store) openClient(p string, no []barred, tools Tools, m *memory) (*found, error) {
	if p == "" {
		return nil, refuse(errElsewhere, "there is no program %q in your PATH: install version %s or newer of it from its provider and try again", s.client.Program, oldestVersion)
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return nil, fmt.Errorf("localagent: %s: %w", p, err)
	}
	name := p
	if real != p {
		name += " (a link to " + real + ")"
	}
	at, err := realPath(path.Dir(p))
	if err != nil {
		return nil, wrap(p, err)
	}
	for _, b := range no {
		if strings.HasPrefix(at+"/", b.dir+"/") || strings.HasPrefix(real, b.dir+"/") {
			return nil, refuse(errBarred, "your client %s lies %s. Put it into another folder, put that one first in your PATH, and try again", name, b.words)
		}
	}
	f, err := os.OpenFile(real, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, refuse(err, "%s cannot be read: %v", name, err)
	}
	is, err := s.judge(f, name, real, tools, m)
	if err != nil {
		f.Close()
		return nil, err
	}
	return &found{is, f, name}, nil
}

// CheckClient refuses when it is clear that New will not take the user's client.
// It runs nothing and looks at no agent, so it can miss one that does not say its
// version, or that an agent could have changed.
func (s *Store) CheckClient() error {
	own, err := s.findClient(nil, Tools{}, &memory{})
	if errors.Is(err, errNotAsked) {
		return nil
	}
	if err != nil {
		return err
	}
	return own.file.Close()
}

// ClientFrom says in words for the user which file the last New took for the
// client.
func (s *Store) ClientFrom() string { return s.clientFrom }

// judge learns which build of the client f is, and says in words why an agent
// cannot run it. real is the file's real path. The provider's installer makes the
// version its last name.
func (s *Store) judge(f *os.File, name, real string, tools Tools, m *memory) (pin, error) {
	todo := fmt.Sprintf("Install version %s or newer from the provider, put the folder that holds the program itself, named %s, first in your PATH, and try again", oldestVersion, s.client.Program)
	head := make([]byte, 80)
	n, err := f.ReadAt(head, 0)
	if err != nil && err != io.EOF {
		return pin{}, refuse(err, "%s cannot be read: %v", name, err)
	}
	line, _, _ := bytes.Cut(head[:n], []byte("\n"))
	if bytes.HasPrefix(line, []byte("#!")) {
		return pin{}, refuse(errElsewhere, "%s is a script that starts something else (its first line is %q), not the client itself. Ataniq cannot tell what a script starts. %s", name, line, todo)
	}
	if !bytes.HasPrefix(line, []byte("\x7fELF")) {
		return pin{}, refuse(nil, "%s is not a program for Linux, so it is not the client itself. %s", name, todo)
	}
	silent := noAnswer{"it did not say it before", true}
	is, err := m.learn(f, real, func() (pin, error) {
		sum, err := digest(f)
		if err != nil {
			return pin{}, err
		}
		is := s.known(pin{path.Base(real), sum})
		if versionName.MatchString(is.version) {
			return is, nil
		}
		is.version, err = s.ask(f, tools)
		if errors.As(err, &silent) && silent.sure {
			err = nil
		}
		return is, err
	})
	switch {
	case errors.As(err, &silent), err == nil && is.version == "":
		return pin{}, refuse(err, "%s does not say which version of the client it is, so it may be another program: asked with --version in a closed sandbox, %v. %s", name, silent, todo)
	case errors.Is(err, errNotAsked):
		return pin{}, refuse(err, "%s does not say in its name which version of the client it is, and there is no bubblewrap to ask it in", name)
	case err != nil:
		return pin{}, err
	}
	is = s.known(is)
	if compareVersions(is.version, oldestVersion) < 0 {
		return pin{}, refuse(nil, "%s is version %s of the client, and Ataniq needs version %s or newer. %s", name, is.version, oldestVersion, todo)
	}
	if want := s.expected(is.version); want != "" && want != is.sha256 {
		return pin{}, refuse(nil, "%s is not version %s of the client, although it says so. It is the starter of another tool or a changed file: its SHA-256 is %s, not %s. %s", name, is.version, is.sha256, want, todo)
	}
	return is, nil
}

// digest is the SHA-256 of the whole file.
func digest(f *os.File) (string, error) {
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() || st.Size() > maxClientBytes {
		return "", refuse(nil, "%s is too large for a client, or not a regular file", f.Name())
	}
	return copyDigest(io.Discard, f)
}

// copyDigest copies f from its start to w and returns the SHA-256 of what it
// copied.
func copyDigest(w io.Writer, f *os.File) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(w, h), io.NewSectionReader(f, 0, maxClientBytes+1)); err != nil {
		return "", fmt.Errorf("localagent: reading %s: %w", f.Name(), err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// install copies the user's client into its place, unless a copy is there. In
// both cases it checks the copy. The caller holds the lock.
func (c client) install(t *tree, own *found) error {
	want := own.pin
	r, err := t.SubRoot(c.dir())
	if err != nil {
		return wrap(t.abs(c.dir()), err)
	}
	dir := &tree{r, t.abs(c.dir())}
	defer dir.Close()
	switch _, err := dir.Lstat(want.version); {
	case err == nil:
		return c.check(t, want)
	case !errors.Is(err, fs.ErrNotExist):
		return wrap(dir.abs(want.version), err)
	}
	// An interrupted copy or deletion can have left it.
	if err := dir.removeAll(newCopy); err != nil {
		return err
	}
	if err := c.copyTo(dir, own.file, want); err != nil {
		return errors.Join(err, dir.removeAll(newCopy))
	}
	return c.check(t, want)
}

func (c client) copyTo(dir *tree, src *os.File, want pin) error {
	const bin = newCopy + "/bin"
	if err := dir.MkdirAll(bin, dirMode); err != nil {
		return wrap(dir.abs(bin), err)
	}
	out, err := dir.open(bin+"/"+c.Program, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL)
	if err != nil {
		return err
	}
	defer out.Close()
	sum, err := copyDigest(out, src)
	if err != nil {
		return err
	}
	if sum != want.sha256 {
		return refuse(errChanged, "%s changed while Ataniq copied it: try again", src.Name())
	}
	if err := errors.Join(out.Chmod(clientMode), out.Sync()); err != nil {
		return err
	}
	for _, d := range []string{bin, newCopy} {
		if err := dir.chmodDir(d, clientMode); err != nil {
			return err
		}
	}
	if err := dir.RenameNoReplace(newCopy, want.version); err != nil {
		return wrap(dir.abs(want.version), err)
	}
	return dir.sync(".")
}

// check reads the whole copy and compares it with want. The folder is bound
// into the sandbox as a whole, so it must hold nothing else.
func (c client) check(t *tree, want pin) error {
	top := c.dir() + "/" + want.version
	if err := c.checkCopy(t, top, want); err != nil {
		return refuse(err, "Ataniq's copy of the client is not as it was made: %v. Remove it (chmod -R u+w %s, then rm -r of the same folder). The next new agent brings it back for all agents, if your own client is version %s then", err, t.abs(top), want.version)
	}
	return nil
}

func (c client) checkCopy(t *tree, top string, want pin) error {
	bin := top + "/bin"
	exe := bin + "/" + c.Program
	for _, p := range []struct{ rel, only string }{{top, "bin"}, {bin, c.Program}, {exe, ""}} {
		info, err := t.Lstat(p.rel)
		if errors.Is(err, fs.ErrNotExist) {
			return refuse(err, "%s is gone", t.abs(p.rel))
		}
		if err != nil {
			return wrap(t.abs(p.rel), err)
		}
		if err := checkOwn(t.abs(p.rel), info, clientMode, p.only != ""); err != nil {
			return err
		}
		if p.only != "" {
			if err := t.only(p.rel, p.only); err != nil {
				return err
			}
		}
	}
	f, err := t.open(exe, unix.O_RDONLY)
	if err != nil {
		return err
	}
	defer f.Close()
	sum, err := digest(f)
	if err != nil {
		return err
	}
	if sum != want.sha256 {
		return fmt.Errorf("the SHA-256 of %s is %s, not %s", t.abs(exe), sum, want.sha256)
	}
	return nil
}
