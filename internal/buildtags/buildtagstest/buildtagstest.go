package buildtagstest

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"ataniq/internal/buildtags"
)

// The variants [Fixtures] builds.
const (
	Untagged   = "untagged"
	Canary     = "ataniq_canary"
	Owner      = "ataniq_ownerchannel"
	DevLaunch  = "ataniq_devlaunch"
	MarkOnly   = "mark"
	Unreadable = "unreadable"
)

// Variants lists every variant, in the order the tests take them.
func Variants() []string {
	return []string{Canary, Owner, DevLaunch, MarkOnly, Unreadable, Untagged}
}

var (
	once    sync.Once
	dir     string
	built   map[string]string
	builtOK error
)

// Fixtures maps each variant to the path of an executable. It builds them on
// the first call of the test process: from the fixture program, with the Go
// of runtime.GOROOT, offline, with no flag from the environment, for Linux,
// without cgo. The variants are untagged; one for each refused tag, built
// with that tag alone; the dev launch tag together with the mark (which the
// build sets with -ldflags=-X); the mark alone; and a copy of the untagged
// one with the magic of the Go build information overwritten. A build that
// fails fails the test.
func Fixtures(tb testing.TB) map[string]string {
	tb.Helper()
	once.Do(func() { built, builtOK = build() })
	if builtOK != nil {
		tb.Fatalf("buildtagstest: %v", builtOK)
	}
	return built
}

// Cleanup removes the folder of the built variants. A test package that calls
// [Fixtures] calls it from its TestMain after m.Run.
func Cleanup() {
	if dir != "" {
		os.RemoveAll(dir)
	}
}

// buildinfoMagic starts the Go build information in an executable.
const buildinfoMagic = "\xff Go buildinf:"

func build() (map[string]string, error) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return nil, fmt.Errorf("the source folder is unknown")
	}
	pkg := filepath.Dir(filepath.Dir(file)) // internal/buildtags
	module := filepath.Dir(filepath.Dir(pkg))
	source := "./" + filepath.ToSlash(filepath.Join("internal", "buildtags", "testdata", "fixture"))
	var err error
	if dir, err = os.MkdirTemp("", "buildtags-fixtures-"); err != nil {
		return nil, err
	}
	goTool := filepath.Join(runtime.GOROOT(), "bin", "go")
	env := append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOENV=off", "GOWORK=off", "GOFLAGS=",
		"GO111MODULE=on", "GOPRIVATE=", "GONOPROXY=none", "GONOSUMDB=none", "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off")
	compile := func(name string, args ...string) (string, error) {
		out := filepath.Join(dir, name)
		cmd := exec.Command(goTool, append(append([]string{"build", "-trimpath", "-buildvcs=false"}, args...), "-o", out, source)...)
		cmd.Dir = module
		cmd.Env = env
		if text, err := cmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("build %s: %v\n%s", name, err, text)
		}
		return out, nil
	}
	setMark := "-ldflags=-X main.mark=" + buildtags.Mark()
	built := map[string]string{}
	for name, args := range map[string][]string{
		Untagged:  nil,
		Canary:    {"-tags", Canary},
		Owner:     {"-tags", Owner},
		DevLaunch: {"-tags", DevLaunch, setMark},
		MarkOnly:  {setMark},
	} {
		if built[name], err = compile(name, args...); err != nil {
			return nil, err
		}
	}
	data, err := os.ReadFile(built[Untagged])
	if err != nil {
		return nil, err
	}
	i := bytes.Index(data, []byte(buildinfoMagic))
	if i < 0 {
		return nil, fmt.Errorf("the magic of the build information is not in the untagged fixture")
	}
	copy(data[i:], bytes.Repeat([]byte{'X'}, len(buildinfoMagic)))
	built[Unreadable] = filepath.Join(dir, Unreadable)
	if err := os.WriteFile(built[Unreadable], data, 0o755); err != nil {
		return nil, err
	}
	return built, nil
}
