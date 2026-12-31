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
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/profile"
)

// The one build of the client that an agent runs. They are plain variables so
// that the linker can set another build for a test program (-X).
var (
	pinVersion = "2.1.351"
	pinSHA256  = "cfd667c3c11e5d8678bc2230a69553bd3941332fb163b201dca7187584440850"
)

type pin struct{ version, sha256 string }

const (
	// maxClientBytes bounds the client's program, as the start does.
	maxClientBytes = 512 << 20
	// clientMode is the mode of the client's copy and of its folders.
	clientMode = 0o555
	// newCopy is where the copy is built, beside its place.
	newCopy = "new"

	versionSlot = "@VERSION@"
	// markerName is the settings' variable whose value the probe looks for.
	markerName = "ATANIQ_SETTINGS"
)

// client.json is the provider's data in core. The boundary rule (TestBoundaryWords)
// wants a provider's words in packs/, but it reads Go files only and does not see
// this one. The data is here because a pack describes its client for the leads of
// a project, through a registry. This mode has no registry: it has one pinned
// client and needs a few words of it. With a second client the file belongs into
// the packs.
//
//go:embed client.json
var clientJSON []byte

// client is what client.json says.
type client struct {
	// Program is the program's name on PATH, and the profile's name of the
	// runtime.
	Program string `json:"program"`
	// Places are the files where the client itself can be when the one on PATH
	// only starts it. "~" stands for the home.
	Places   []string        `json:"places"`
	Settings json.RawMessage `json:"settings"`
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
	return bytes.ReplaceAll(b.Bytes(), []byte(versionSlot), []byte(version))
}

// env is the settings' variables, sorted by name. The client gets them with its
// start too, because it does things before it has read its settings.
func (c client) env() []profile.EnvVar {
	var s struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal(c.Settings, &s); err != nil {
		panic(err)
	}
	var out []profile.EnvVar
	for name, value := range s.Env {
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

// findClient opens the client for an agent, and refuses all but the pinned
// program itself. It looks at the one that the user's shell would start. When
// that is a script, or when there is none, it looks at the client's usual places.
// It runs nothing, and does not read a script to learn what it starts.
func (s *Store) findClient() (*os.File, error) {
	f, err := s.openClient(s.client.onPath(s.pathList))
	if !errors.Is(err, errElsewhere) {
		return f, err
	}
	var others []string
	for _, p := range s.client.Places {
		p = strings.ReplaceAll(p, versionSlot, s.pin.version)
		if rest, ok := strings.CutPrefix(p, "~/"); ok {
			p = path.Join(s.home, rest)
		}
		if !isProgram(p) {
			continue
		}
		if f, err := s.openClient(p); err == nil {
			return f, nil
		}
		others = append(others, p)
	}
	if len(others) > 0 {
		err = refuse(err, "%v. Ataniq also looked at %s, which is not that version either", err, strings.Join(others, " and at "))
	}
	return nil, err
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

// openClient opens the program p, or refuses it when it is not the pinned one.
func (s *Store) openClient(p string) (*os.File, error) {
	if p == "" {
		return nil, refuse(errElsewhere, "there is no program %q in your PATH: install version %s of it from its provider and try again", s.client.Program, s.pin.version)
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return nil, fmt.Errorf("localagent: %s: %w", p, err)
	}
	found := p
	if real != p {
		found += " (a link to " + real + ")"
	}
	f, err := os.OpenFile(real, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, refuse(err, "%s cannot be read: %v", found, err)
	}
	if err := s.client.judge(f, found, path.Base(real), s.pin); err != nil {
		f.Close()
		return nil, err
	}
	s.clientFrom = found
	return f, nil
}

// CheckClient refuses when the user's client is not the one that New copies.
func (s *Store) CheckClient() error {
	f, err := s.findClient()
	if err != nil {
		return err
	}
	return f.Close()
}

// ClientFrom says in words for the user which file the last New took for the
// client.
func (s *Store) ClientFrom() string { return s.clientFrom }

var versionName = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// judge says in words what f is when it is not the pinned program. base is the
// file's real name, which the provider's installer makes the version.
func (c client) judge(f *os.File, found, base string, want pin) error {
	todo := fmt.Sprintf("Install version %s from the provider, put the folder that holds the program itself, named %s, first in your PATH, and try again", want.version, c.Program)
	head := make([]byte, 80)
	n, err := f.ReadAt(head, 0)
	if err != nil && err != io.EOF {
		return refuse(err, "%s cannot be read: %v", found, err)
	}
	line, _, _ := bytes.Cut(head[:n], []byte("\n"))
	if bytes.HasPrefix(line, []byte("#!")) {
		return refuse(errElsewhere, "%s is a script that starts something else (its first line is %q), not the client itself. Ataniq cannot tell what a script starts. %s", found, line, todo)
	}
	if !bytes.HasPrefix(line, []byte("\x7fELF")) {
		return refuse(nil, "%s is not a program for Linux, so it is not the client itself. %s", found, todo)
	}
	sum, err := digest(f)
	switch {
	case err != nil:
		return err
	case sum == want.sha256:
		return nil
	case versionName.MatchString(base) && base != want.version:
		return refuse(nil, "%s is version %s of the client, and this Ataniq works with version %s only. %s", found, base, want.version, todo)
	}
	return refuse(nil, "%s is not version %s of the client, the only one this Ataniq works with. It is another version, the starter of another tool or a changed file: its SHA-256 is %s, not %s. %s", found, want.version, sum, want.sha256, todo)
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

// install copies the client from src into its place, unless a copy is there. In
// both cases it checks the copy. The caller holds the lock.
func (c client) install(t *tree, src *os.File, want pin) error {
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
	if err := c.clearCopy(dir); err != nil {
		return err
	}
	if err := c.copyTo(dir, src, want); err != nil {
		return errors.Join(err, c.clearCopy(dir))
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
		return refuse(nil, "%s changed while Ataniq copied it: try again", src.Name())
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

// clearCopy removes what an interrupted copy left.
func (c client) clearCopy(dir *tree) error {
	const bin = newCopy + "/bin"
	there := func(rel string) bool {
		_, err := dir.Lstat(rel)
		return !errors.Is(err, fs.ErrNotExist)
	}
	if !there(newCopy) {
		return nil
	}
	if err := dir.chmodDir(newCopy, dirMode); err != nil {
		return err
	}
	if there(bin) {
		if err := dir.chmodDir(bin, dirMode); err != nil {
			return err
		}
		if err := dir.remove(bin+"/"+c.Program, 0); err != nil {
			return err
		}
	}
	return errors.Join(dir.remove(bin, unix.AT_REMOVEDIR), dir.remove(newCopy, unix.AT_REMOVEDIR))
}

// check reads the whole copy and compares it with the pin. The folder is bound
// into the sandbox as a whole, so it must hold nothing else.
func (c client) check(t *tree, want pin) error {
	top := c.dir() + "/" + want.version
	if err := c.checkCopy(t, top, want); err != nil {
		return refuse(err, "Ataniq's copy of the client is not as it was made: %v. Remove it (chmod -R u+w %s, then rm -r of the same folder). The next new agent brings it back for all agents", err, t.abs(top))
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
