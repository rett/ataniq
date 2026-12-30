package launcher

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

// module is this repository's module path.
const module = "ataniq"

// The repository's packages of the closure of the launcher and its command, as
// the offline go list -deps names them, written out. A new package is a
// reviewed change: the launcher's closure is small on purpose, and none of it is
// the daemon's.
var closureRepoDeps = []string{
	"ataniq/cmd/ataniq-launcher",
	"ataniq/internal/activation",             // the managed activation record, its reader and its checks
	"ataniq/internal/assignment",             // the types of a launch record (launchrec)
	"ataniq/internal/assignment/launchrec",   // VerifyForStart, VerifyForStop
	"ataniq/internal/assignment/wire",        // canonical JSON and the home key's reader
	"ataniq/internal/authorityhost/netproof", // the proof of a workload's network limit
	"ataniq/internal/buildtags",              // the build information of an executable
	"ataniq/internal/cgroupsig",              // the cgroup-pinned signal of systemdmgr
	"ataniq/internal/homegate/frame",         // the frame codec of the broker wire
	"ataniq/internal/hostlayout",             // every fixed host path, account and prefix
	"ataniq/internal/launcher",               // this package
	"ataniq/internal/launcher/brokerwire",    // the broker wire
	"ataniq/internal/launcher/client",        // the daemon's client (in the closure of ./internal/launcher/...)
	"ataniq/internal/launchhandoff",          // the ready and handoff messages to the holder
	"ataniq/internal/leadholder/wire",        // the peer file's codec
	"ataniq/internal/leadrole",               // the project names the activation record's scope holds
	"ataniq/internal/leadsandbox/sandboxnet", // the lists of the network policy of a workload
	"ataniq/internal/leadunit",               // Manager, Spec, State, MatchBound
	"ataniq/internal/leadunit/systemdmgr",    // the system-scope manager
	"ataniq/internal/peercred",               // the peer of a connection
	"ataniq/internal/pidfd",                  // the boot identity
	"ataniq/internal/systemd",                // systemdmgr's parser of properties
	"ataniq/internal/unitid",                 // the tuple and the unit names

	"ataniq/internal/launchhandoff/definition", // the approved definition of a managed start
}

// forbiddenUnder are the packages, and everything under them, that the launcher
// never has in its closure.
var forbiddenUnder = []string{
	"internal/leaddaemon", "internal/leadlifecycle", "internal/leadregistry", "internal/leadcontrol", "internal/leadchat",
	"internal/leadcanary", "internal/clientapi", "internal/approval", "internal/deskcontrol", "internal/enrollment",
	"internal/homeserve",
}

// allowedUnder are the packages under a forbidden-by-prefix folder that are
// allowed: of internal/leadholder only the peer file's wire, of internal/homegate
// only the frame codec, of internal/leadsandbox only the network policies, of
// internal/authorityhost only the proof of a unit's address filter.
var allowedUnder = map[string]string{
	"internal/leadholder":    "internal/leadholder/wire",
	"internal/authorityhost": "internal/authorityhost/netproof",
	"internal/homegate":      "internal/homegate/frame",
	"internal/leadsandbox":   "internal/leadsandbox/sandboxnet",
}

// pinnedGo finds the Go executable as scripts/go-tool.sh does: the one on PATH
// when it is the pinned version, else the one the bootstrap recorded.
func pinnedGo(t *testing.T) string {
	t.Helper()
	root := repoRoot(t)
	pin, err := os.ReadFile(filepath.Join(root, ".go-version"))
	if err != nil {
		t.Fatal(err)
	}
	version := strings.TrimSpace(string(pin))
	exact := func(tool string) bool {
		cmd := exec.Command(tool, "version")
		cmd.Env = goEnv()
		out, err := cmd.Output()
		return err == nil && strings.HasPrefix(string(out), "go version go"+version+" ")
	}
	if tool, err := exec.LookPath("go"); err == nil && exact(tool) {
		return tool
	}
	if record, err := os.ReadFile(filepath.Join(root, "build", "go-toolchain")); err == nil {
		lines := strings.Split(strings.TrimRight(string(record), "\n"), "\n")
		if len(lines) == 2 && lines[0] == version && filepath.IsAbs(lines[1]) && strings.HasSuffix(lines[1], "/bin/go") && exact(lines[1]) {
			return lines[1]
		}
	}
	t.Fatalf("no Go %s: run make bootstrap", version)
	return ""
}

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// goEnv is the environment of go list: offline, and no flag of the caller's, so
// that no tag comes in from outside.
func goEnv() []string {
	return append(os.Environ(), "GOENV=off", "GOWORK=off", "GOFLAGS=", "GO111MODULE=on", "GOPRIVATE=", "GONOPROXY=none",
		"GONOSUMDB=none", "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off")
}

// closure returns the import paths of the closure of the packages (go list
// -deps, with the tags), with the folder of each package of this repository.
func closure(t *testing.T, tags string, pkgs ...string) (paths []string, dirs map[string]string) {
	t.Helper()
	args := []string{"list", "-deps", "-f", "{{.ImportPath}}\t{{.Dir}}"}
	if tags != "" {
		args = append(args, "-tags", tags)
	}
	cmd := exec.Command(pinnedGo(t), append(args, pkgs...)...)
	cmd.Dir = repoRoot(t)
	cmd.Env = goEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	dirs = map[string]string{}
	for _, l := range strings.Split(string(out), "\n") {
		path, dir, _ := strings.Cut(strings.TrimSpace(l), "\t")
		if path == module || strings.HasPrefix(path, module+"/") {
			paths = append(paths, path)
			dirs[path] = dir
		}
	}
	sort.Strings(paths)
	return paths, dirs
}

func rel(p string) string { return strings.TrimPrefix(p, module+"/") }

// underFolder reports whether pkg is folder or below it.
func underFolder(pkg, folder string) bool {
	return rel(pkg) == folder || strings.HasPrefix(rel(pkg), folder+"/")
}

var launcherPackages = []string{"./internal/launcher/...", "./cmd/ataniq-launcher/"}

func TestImports(t *testing.T) {
	t.Run("NoDaemonPackages", func(t *testing.T) {
		paths, _ := closure(t, "", launcherPackages...)
		if len(paths) < 10 {
			t.Fatalf("the closure is too short to be one: %v", paths)
		}
		for _, p := range paths {
			for _, f := range forbiddenUnder {
				if underFolder(p, f) {
					t.Errorf("the closure holds %s, which is under %s", p, f)
				}
			}
			for folder, allowed := range allowedUnder {
				if underFolder(p, folder) && rel(p) != allowed {
					t.Errorf("the closure holds %s: of %s only %s is allowed", p, folder, allowed)
				}
			}
		}
		// The repository's packages are exactly the written-out list.
		want := append([]string(nil), closureRepoDeps...)
		sort.Strings(want)
		for _, p := range paths {
			if !slices.Contains(want, p) {
				t.Errorf("the closure holds %s, which is not on the written-out list", p)
			}
		}
		for _, w := range want {
			if !slices.Contains(paths, w) {
				t.Errorf("the written-out list names %s, which is not in the closure", w)
			}
		}
	})

	t.Run("NoTaggedFileInClosure", func(t *testing.T) {
		untagged, _ := closure(t, "", launcherPackages...)
		// The files that may name a tag, and which tags: the dev layout and its
		// release counterpart, the activation package's two profile files, the
		// launcher's waiver-uses store and its release counterpart, the
		// command's dev start check and its release counterpart, and the
		// conflict file that makes the pairings of the dev tag fail to build.
		conflict := "internal/hostlayout/devlaunch_conflict.go"
		devFiles := map[string]bool{
			"internal/hostlayout/layout_devlaunch.go":    true,
			"internal/hostlayout/layout_release.go":      true,
			"internal/activation/profile_devlaunch.go":   true,
			"internal/activation/profile_release.go":     true,
			"internal/launcher/devlaunch_linux.go":       true,
			"internal/launcher/devlaunch_off_linux.go":   true,
			"cmd/ataniq-launcher/devlaunch_linux.go":     true,
			"cmd/ataniq-launcher/devlaunch_off_linux.go": true,
			conflict: true,
		}
		checked := 0
		for _, tags := range []string{"", "ataniq_canary", "ataniq_ownerchannel", "ataniq_canary,ataniq_ownerchannel", "ataniq_devlaunch"} {
			paths, dirs := closure(t, tags, launcherPackages...)
			if !slices.Equal(paths, untagged) {
				t.Errorf("with tags %q the closure is %v, untagged %v", tags, paths, untagged)
			}
			for _, p := range paths {
				ents, err := os.ReadDir(dirs[p])
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range ents {
					name := e.Name()
					if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
						continue
					}
					src, err := os.ReadFile(filepath.Join(dirs[p], name))
					if err != nil {
						t.Fatal(err)
					}
					checked++
					file := rel(p) + "/" + name
					for _, line := range headerLines(string(src)) {
						if !strings.HasPrefix(line, "//go:build") && !strings.HasPrefix(line, "// +build") {
							continue
						}
						if strings.Contains(line, "ataniq_canary") || strings.Contains(line, "ataniq_ownerchannel") {
							if file != conflict {
								t.Errorf("%s names the canary or owner-channel tag: %s", file, line)
							}
						}
						if strings.Contains(line, "ataniq_devlaunch") && !devFiles[file] {
							t.Errorf("%s names the dev launch tag: %s", file, line)
						}
					}
				}
			}
		}
		if checked == 0 {
			t.Fatal("no file was checked")
		}
	})

	t.Run("ClientNeverImportsServer", func(t *testing.T) {
		paths, dirs := closure(t, "", "./internal/launcher/client/")
		for _, p := range paths {
			// The client checks nothing a daemon could vouch for: it never reads
			// the activation record. The network limit of a workload is the
			// launcher's alone: the client neither chooses nor proves it.
			if rel(p) == "internal/launcher" || underFolder(p, "internal/leadunit/systemdmgr") || underFolder(p, "internal/activation") ||
				underFolder(p, "internal/leadsandbox") || underFolder(p, "internal/authorityhost") {
				t.Errorf("the client's closure holds %s", p)
			}
		}
		ents, err := os.ReadDir(dirs[module+"/internal/launcher/client"])
		if err != nil {
			t.Fatal(err)
		}
		checked := 0
		for _, e := range ents {
			if !strings.HasSuffix(e.Name(), ".go") {
				continue
			}
			src, err := os.ReadFile(filepath.Join(dirs[module+"/internal/launcher/client"], e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			checked++
			if strings.Contains(string(src), "SystemScope") {
				t.Errorf("%s names SystemScope", e.Name())
			}
		}
		if checked == 0 {
			t.Fatal("no file was checked")
		}
	})
}

// headerLines returns the lines of a Go file before its package clause.
func headerLines(src string) []string {
	var out []string
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(line, "package ") {
			return out
		}
		out = append(out, strings.TrimSpace(strings.TrimRight(line, "\r")))
	}
	return out
}
