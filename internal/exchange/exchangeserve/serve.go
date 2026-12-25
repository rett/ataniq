package exchangeserve

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"time"

	"ataniq/internal/exchange/clonecheck"
	"ataniq/internal/exchange/exchangewire"
	"ataniq/internal/exchange/safefs"
	"ataniq/internal/exchange/sandboxplan"
)

// MaxSourceEntries is the most entries of the clone's object folder.
const MaxSourceEntries = 2_000_000

// sizeWalks is how many walks of the object folder are tried when a walk
// fails for another reason than a limit or an entry that is not plain.
const sizeWalks = 3

// helloTimeout is how long the caller has for its hello.
const helloTimeout = 5 * time.Second

// uploadPack is the program of the final step.
const uploadPack = "/usr/bin/git-upload-pack"

// viewNames are the entries of the view's root folder.
var viewNames = []string{"ataniq", "bin", "dev", "lib", "lib64", "usr"}

// Config is the configuration of one connection. Project, Role, Clone and
// MaxSource are the command's; the other exported fields are for tests only
// (see the package documentation), and their zero value is the real fact.
type Config struct {
	// Project and Role are the lead's names; the hello must name both.
	Project, Role string
	// Clone is the clone's folder inside the view. It must be
	// ROOT/ataniq/clone/PROJECT, where ROOT is the view's root folder
	// ("/" unless ViewRoot is set); anything else is a usage fault.
	Clone string
	// MaxSource is the most allocated bytes of the clone's .git/objects.
	// It must be greater than zero.
	MaxSource int64

	// ViewRoot is the view's root folder. Test only; zero means "/".
	ViewRoot string
	// ReadOnly reports whether the mount of a folder has the read-only
	// flag. Test only; nil means statfs.
	ReadOnly func(path string) (bool, error)
	// Interfaces lists the network interfaces. Test only; nil means
	// net.Interfaces.
	Interfaces func() ([]net.Interface, error)
	// Geteuid returns the effective user id. Test only; nil means
	// os.Geteuid.
	Geteuid func() int
	// CheckSocket checks that in is a connected Unix stream socket and out
	// is the same socket. Test only; nil means the real test.
	CheckSocket func(in, out *os.File) error
	// HelloTimeout is how long the caller has for its hello. Test only;
	// zero means 5 seconds.
	HelloTimeout time.Duration
	// CanExec checks that the program of the final step is there and may be
	// executed. Test only; nil means access(2) with X_OK.
	CanExec func(path string) error
	// Exec is the final step: it gets the argument vector (whose first
	// element is the program), the whole environment and the socket. Test
	// only; nil means the real step, which replaces the process and returns
	// only on failure. When a test's Exec returns nil, Run returns 0.
	Exec func(argv, env []string, socket *os.File) error

	// trace, when set, is called with the name of each step as it starts.
	trace func(step string)
	// beforeWalk, when set, is called before each walk of the object folder
	// with the walk's number, from 1.
	beforeWalk func(n int)
}

// Run serves one connection: in and out are the connection, errw the error
// stream. It returns 0 when a measure was answered or the final step
// returned without an error (in a test), 1 on a refusal and 2 for a Config
// that is not valid. See the package documentation for the order of the
// checks.
//
// The final step runs /usr/bin/git-upload-pack with exactly the arguments
// "--strict", "--timeout=60" and CLONE/.git and exactly this environment:
// PATH=/usr/bin:/bin, HOME=/nonexistent, LC_ALL=C, GIT_CONFIG_NOSYSTEM=1,
// GIT_CONFIG_GLOBAL=/dev/null, GIT_PROTOCOL=version=2, GIT_NO_LAZY_FETCH=1,
// GIT_NO_REPLACE_OBJECTS=1, GIT_OPTIONAL_LOCKS=0, and through
// GIT_CONFIG_COUNT the settings of [packSettings].
func Run(cfg Config, in, out *os.File, errw io.Writer) int {
	if errw == nil {
		errw = io.Discard
	}
	s := &server{cfg: cfg, in: in, out: out, errw: errw}
	if !cfg.valid() {
		s.refuse(exchangewire.CodeInternal)
		return 2
	}
	hello, code := s.checks()
	if code != "" {
		s.refuse(code)
		return 1
	}
	s.step("answer")
	if hello.Mode == exchangewire.Measure {
		if !s.answer(exchangewire.Answer{Kind: exchangewire.KindSize, Size: s.size}) {
			fmt.Fprintf(errw, "refused %s\n", exchangewire.CodeInternal)
			return 1
		}
		return 0
	}
	if !s.answer(exchangewire.Answer{Kind: exchangewire.KindOK}) {
		fmt.Fprintf(errw, "refused %s\n", exchangewire.CodeInternal)
		return 1
	}
	fmt.Fprintf(errw, "served pack project=%s role=%s source=%d\n", cfg.Project, cfg.Role, s.size)
	s.step("exec")
	exec := cfg.Exec
	if exec == nil {
		exec = execFinal
	}
	if err := exec(packArgv(cfg.Clone), packEnv(), in); err != nil {
		// After the ok line only git writes to the socket.
		fmt.Fprintf(errw, "refused %s\n", exchangewire.CodeGit)
		return 1
	}
	return 0
}

// server is the state of one Run.
type server struct {
	cfg     Config
	in, out *os.File
	errw    io.Writer
	size    int64
}

func (s *server) step(name string) {
	if s.cfg.trace != nil {
		s.cfg.trace(name)
	}
}

// checks runs the checks in order and returns the hello, or the code of the
// first check that refused.
func (s *server) checks() (exchangewire.Hello, exchangewire.Code) {
	cfg := s.cfg
	s.step(string(exchangewire.CodeAccount))
	if !s.account() {
		return exchangewire.Hello{}, exchangewire.CodeAccount
	}
	s.step(string(exchangewire.CodeListener))
	check := cfg.CheckSocket
	if check == nil {
		check = checkSocket
	}
	if s.in == nil || s.out == nil || check(s.in, s.out) != nil {
		return exchangewire.Hello{}, exchangewire.CodeListener
	}
	s.step(string(exchangewire.CodeHello))
	hello, code := s.hello()
	if code != "" {
		return exchangewire.Hello{}, code
	}
	s.step(string(exchangewire.CodeView))
	readOnly := cfg.ReadOnly
	if readOnly == nil {
		readOnly = mountReadOnly
	}
	if checkView(cfg.viewRoot(), cfg.Project, readOnly) != nil {
		return exchangewire.Hello{}, exchangewire.CodeView
	}
	s.step(string(exchangewire.CodeNetwork))
	list := cfg.Interfaces
	if list == nil {
		list = net.Interfaces
	}
	if checkNetwork(list) != nil {
		return exchangewire.Hello{}, exchangewire.CodeNetwork
	}
	s.step(string(exchangewire.CodeHostileTree))
	root, err := safefs.OpenRoot(cfg.Clone)
	if err != nil {
		return exchangewire.Hello{}, exchangewire.CodeHostileTree
	}
	defer root.Close()
	if clonecheck.Check(root, ".") != nil {
		return exchangewire.Hello{}, exchangewire.CodeHostileTree
	}
	s.step(string(exchangewire.CodeSourceSize))
	size, code := measure(root, cfg.MaxSource, cfg.beforeWalk)
	if code != "" {
		return exchangewire.Hello{}, code
	}
	s.size = size
	s.step(string(exchangewire.CodeGit))
	canExec := cfg.CanExec
	if canExec == nil {
		canExec = executable
	}
	if canExec(uploadPack) != nil {
		return exchangewire.Hello{}, exchangewire.CodeGit
	}
	return hello, ""
}

// measure walks the clone's object folder from the held root, and that one
// walk both counts the size and refuses every entry that is not a regular
// file or a real folder (a symlink, which git would follow out of the measured
// tree, a FIFO, a socket or a device). A limit is source-size and an entry
// that is not plain is hostile-tree, both at once; a tree with both faults
// gives the code of the one the walk meets first. clonecheck has seen the
// object folder as a real folder; a regular file put in its place since then
// passes as a tree of one file, in which git finds no object. The walk holds
// for the moment it ran: see "What it does not check" in the package
// documentation.
//
// A walk that fails for another reason (a running lead that writes an object
// renames files during the walk) is tried again, [sizeWalks] walks in all; when
// the last fails too the code is hostile-tree. A folder that is swapped for a
// link between the look at it and its opening is such a failure
// ([safefs.ErrEscape]): the next walk sees the link itself and refuses it, and
// three such walks give the same code. The error's text is never written: it
// holds names from the clone.
//
// beforeWalk, when it is not nil, is called before each walk with its number
// from 1.
func measure(root *safefs.Root, maxSource int64, beforeWalk func(n int)) (int64, exchangewire.Code) {
	lim := safefs.SizeLimits{MaxBytes: maxSource, MaxEntries: MaxSourceEntries}
	for n := range sizeWalks {
		if beforeWalk != nil {
			beforeWalk(n + 1)
		}
		size, err := root.PlainTreeSize(".git/objects", lim)
		switch {
		case err == nil:
			return size.Bytes, ""
		case errors.Is(err, safefs.ErrNotPlain):
			return 0, exchangewire.CodeHostileTree
		case errors.Is(err, safefs.ErrLimit):
			return 0, exchangewire.CodeSourceSize
		}
	}
	return 0, exchangewire.CodeHostileTree
}

// account checks the effective user id against the owner of the clone.
func (s *server) account() bool {
	geteuid := s.cfg.Geteuid
	if geteuid == nil {
		geteuid = os.Geteuid
	}
	euid := geteuid()
	if euid <= 0 {
		return false
	}
	fi, err := os.Lstat(s.cfg.Clone)
	if err != nil || !fi.IsDir() {
		return false
	}
	owner, ok := ownerUID(fi)
	return ok && int64(owner) == int64(euid)
}

// hello reads and checks the caller's line. The descriptor arrives from the
// unit in blocking mode, which takes no deadline: the reader polls with the
// time left before each one-byte read.
func (s *server) hello() (exchangewire.Hello, exchangewire.Code) {
	d := s.cfg.HelloTimeout
	if d <= 0 {
		d = helloTimeout
	}
	line, err := exchangewire.ReadLine(newHelloReader(s.in, time.Now().Add(d)))
	if err != nil {
		return exchangewire.Hello{}, exchangewire.CodeHello
	}
	h, err := exchangewire.ParseHello(line)
	switch {
	case errors.Is(err, exchangewire.ErrVersion):
		return exchangewire.Hello{}, exchangewire.CodeVersion
	case err != nil:
		return exchangewire.Hello{}, exchangewire.CodeHello
	case h.Project != s.cfg.Project || h.Role != s.cfg.Role:
		return exchangewire.Hello{}, exchangewire.CodeProject
	}
	return h, ""
}

// answer writes one answer line to the connection.
func (s *server) answer(a exchangewire.Answer) bool {
	line, err := exchangewire.FormatAnswer(a)
	if err != nil || s.out == nil {
		return false
	}
	_, err = s.out.Write(line)
	return err == nil
}

// refuse writes the refused answer to the connection and the refused line
// to the error stream.
func (s *server) refuse(code exchangewire.Code) {
	s.answer(exchangewire.Answer{Kind: exchangewire.KindRefused, Code: code})
	fmt.Fprintf(s.errw, "refused %s\n", code)
}

func (cfg Config) valid() bool {
	abs := func(p string) bool { return filepath.IsAbs(p) && filepath.Clean(p) == p }
	return sandboxplan.ValidName(cfg.Project) && sandboxplan.ValidName(cfg.Role) &&
		cfg.MaxSource > 0 && (cfg.ViewRoot == "" || abs(cfg.ViewRoot)) && cfg.HelloTimeout >= 0 &&
		cfg.Clone == filepath.Join(cfg.viewRoot(), "ataniq", "clone", cfg.Project)
}

func (cfg Config) viewRoot() string {
	if cfg.ViewRoot == "" {
		return "/"
	}
	return cfg.ViewRoot
}

// errView is the refusal of the view check.
var errView = errors.New("exchangeserve: the view is not the expected one")

// checkView checks the view below root: the entries of the root folder, of
// ataniq and of ataniq/clone, and that the project's folder there is a real
// folder on a mount with the read-only flag.
func checkView(root, project string, readOnly func(string) (bool, error)) error {
	clone := filepath.Join(root, "ataniq", "clone")
	for _, f := range []struct {
		dir   string
		names []string
	}{
		{root, viewNames},
		{filepath.Join(root, "ataniq"), []string{"clone"}},
		{clone, []string{project}},
	} {
		if !holdsExactly(f.dir, f.names) {
			return errView
		}
	}
	clone = filepath.Join(clone, project)
	fi, err := os.Lstat(clone)
	if err != nil || !fi.IsDir() {
		return errView
	}
	if ro, err := readOnly(clone); err != nil || !ro {
		return errView
	}
	return nil
}

// holdsExactly reports whether the folder dir, which must be a real folder,
// holds exactly the entries names (sorted).
func holdsExactly(dir string, names []string) bool {
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() {
		return false
	}
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	// One more than expected is enough to refuse.
	got, err := f.Readdirnames(len(names) + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	slices.Sort(got)
	return slices.Equal(got, names)
}

// errNetwork is the refusal of the network check.
var errNetwork = errors.New("exchangeserve: a network interface that is not loopback")

// checkNetwork checks that every interface of the list is a loopback device.
func checkNetwork(list func() ([]net.Interface, error)) error {
	ifs, err := list()
	if err != nil {
		return errNetwork
	}
	for _, i := range ifs {
		if i.Flags&net.FlagLoopback == 0 {
			return errNetwork
		}
	}
	return nil
}

// packArgv is the argument vector of the final step.
func packArgv(clone string) []string {
	return []string{uploadPack, "--strict", "--timeout=60", clone + "/.git"}
}

// packSettings are the settings of the final step, given through
// GIT_CONFIG_COUNT, which git reads as command-line settings: they win over
// the clone's own config. They allow no filter and no want of a ref by its
// name, start no fsmonitor and no command for the refs of an alternate, and
// bound the work of the pack.
//
// They do not limit a want to what is advertised. Under protocol version 2,
// which [packEnv] sets, git-upload-pack takes a want of any object that the
// repository holds, also of one that no ref reaches, from a caller that knows
// its id (tried with git 2.56.1). uploadpack.allowAnySHA1InWant=false refuses
// such a want under versions 0 and 1 only. What bounds the caller is that this
// is the one repository in the view.
var packSettings = [][2]string{
	{"uploadpack.allowFilter", "false"},
	{"uploadpack.allowAnySHA1InWant", "false"},
	{"uploadpack.allowRefInWant", "false"},
	{"core.fsmonitor", "false"},
	{"core.alternateRefsCommand", ""},
	{"pack.threads", "1"},
	{"pack.windowMemory", "256m"},
}

// packEnv is the whole environment of the final step.
func packEnv() []string {
	env := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/nonexistent",
		"LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_PROTOCOL=version=2",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
		fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(packSettings)),
	}
	for i, kv := range packSettings {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, kv[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, kv[1]))
	}
	return env
}
