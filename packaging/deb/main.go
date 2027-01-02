// Command deb writes the Debian package of the one-machine mode from the
// programs that make local-package has built in build/local. It runs in the
// root of the checkout, takes no arguments, needs no root and no Debian tool,
// and writes build/local/ataniq_VERSION_amd64.deb.
//
// The package has no maintainer script: installing it starts, enables and
// changes nothing, and removing it leaves the agents and files of every user.
package main

import (
	"crypto/sha256"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
)

const (
	buildDir = "build/local"
	docDir   = "usr/share/doc/ataniq/"

	unitSource = "packaging/systemd"
	unitDir    = "usr/lib/systemd/user/"

	maintainerName = "The Ataniq project"
	// maintainerAddress is the mail address for the Maintainer field. The
	// project has published none: fill it in here when there is one.
	maintainerAddress = ""
	homepage          = "https://github.com/rett/ataniq"
)

// depends is what a start needs of the system. The programs are static, so no
// library is in it.
var depends = []string{
	// The first with --bind-fd (MinBwrapBindFD of package sandboxstart).
	"bubblewrap (>= 0.10.0)",
	// The first with systemd-run --expand-environment (minSystemd of
	// cmd/ataniq).
	"systemd (>= 254)",
	// Starts the user's own systemd at the login.
	"libpam-systemd",
	// The user's bus, which systemd-run --user speaks on.
	"dbus-user-session",
}

// guides are the pages for users. They link to each other, so they stand in one folder.
var guides = []string{"docs/one-machine.md", "docs/working-alone.md"}

// programs are the programs of the one-machine mode and their folders.
// cmd/ataniq finds the others in ../libexec/ataniq-local. They are not in
// /usr/lib/ataniq, which is the folder of the managed installation.
var programs = []struct{ name, dir string }{
	{"ataniq", "usr/bin/"},
	{"ataniq-console", "usr/libexec/ataniq-local/"},
	{"ataniq-egress", "usr/libexec/ataniq-local/"},
	{"ataniq-holder", "usr/libexec/ataniq-local/"},
	{"ataniq-phone", "usr/libexec/ataniq-local/"},
	{"ataniq-probe", "usr/libexec/ataniq-local/"},
}

// units are for the systemd of each user. The package enables none of them: the
// command ataniq does, when the user asks for what they are for.
var units = []string{"ataniq-jobs.service", "ataniq-jobs.timer", "ataniq-phone.service"}

// notices is the folder with the notices of each module that a program has in
// it. A module that is not here is refused.
var notices = map[string]string{
	"charm.land/bubbletea/v2":                "third_party/terminal-console/bubbletea",
	"github.com/charmbracelet/colorprofile":  "third_party/terminal-console/colorprofile",
	"github.com/charmbracelet/ultraviolet":   "third_party/terminal-console/ultraviolet",
	"github.com/charmbracelet/x/ansi":        "third_party/patched/x-ansi",
	"github.com/charmbracelet/x/exp/ordered": "third_party/terminal-console/x-exp-ordered",
	"github.com/charmbracelet/x/term":        "third_party/terminal-console/x-term",
	"github.com/charmbracelet/x/termios":     "third_party/terminal-console/x-termios",
	"github.com/charmbracelet/x/vt":          "third_party/patched/x-vt",
	"github.com/charmbracelet/x/windows":     "third_party/terminal-console/x-windows",
	"github.com/clipperhouse/displaywidth":   "third_party/terminal-console/displaywidth",
	"github.com/clipperhouse/uax29/v2":       "third_party/terminal-console/uax29",
	"github.com/lucasb-eyer/go-colorful":     "third_party/terminal-console/go-colorful",
	"github.com/mattn/go-runewidth":          "third_party/terminal-console/go-runewidth",
	"github.com/muesli/cancelreader":         "third_party/terminal-console/cancelreader",
	"github.com/rivo/uniseg":                 "third_party/terminal-console/uniseg",
	"github.com/xo/terminfo":                 "third_party/terminal-console/terminfo",
	"golang.org/x/sync":                      "third_party/terminal-console/x-sync",
	"golang.org/x/sys":                       "third_party/modernc-sqlite/x-sys",
	goItself:                                 "third_party/modernc-sqlite/x-sys",
}

// goItself stands for Go's runtime and standard library, which are in every
// program. Their licence and patent texts are those of golang.org/x/sys.
const goItself = "go"

func main() {
	if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "deb: it takes no arguments; run make local-package")
		os.Exit(2)
	}
	if err := run(".", os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "deb: no package was written: %v\n", err)
		os.Exit(1)
	}
}

func run(root string, out io.Writer) error {
	infos := map[string]*debug.BuildInfo{}
	for _, p := range programs {
		bi, err := buildinfo.ReadFile(filepath.Join(root, buildDir, p.name))
		if err != nil {
			return err
		}
		infos[p.name] = bi
	}
	modules, changed, err := checkPrograms(infos)
	if err != nil {
		return err
	}
	name, deb, err := makePackage(root, modules)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, buildDir, name), deb, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s\n%d bytes\nSHA-256 %x\n", path.Join(buildDir, name), len(deb), sha256.Sum256(deb))
	if changed {
		fmt.Fprintln(out, "Not for a release: the checkout had changes that are in no commit.")
	}
	return nil
}

// checkPrograms holds the programs to one build: static, for every amd64
// machine, without a build tag and all from one commit. Programs of different
// commits, or of none, refuse each other at every start (package buildid). It
// returns the modules in them, and whether the checkout had changes.
func checkPrograms(infos map[string]*debug.BuildInfo) (modules []string, changed bool, err error) {
	modules = []string{goItself}
	var first map[string]string
	for _, p := range programs {
		bi := infos[p.name]
		if bi.Path != "ataniq/cmd/"+p.name {
			return nil, false, fmt.Errorf("%s is built from %q", p.name, bi.Path)
		}
		set := map[string]string{}
		for _, s := range bi.Settings {
			set[s.Key] = s.Value
		}
		for _, want := range [][2]string{
			{"GOOS", "linux"}, {"GOARCH", "amd64"}, {"GOAMD64", "v1"}, {"CGO_ENABLED", "0"}, {"-trimpath", "true"}, {"-tags", ""},
		} {
			if got := set[want[0]]; got != want[1] {
				return nil, false, fmt.Errorf("%s is built with %s=%q, and the package needs %q", p.name, want[0], got, want[1])
			}
		}
		set["go"] = bi.GoVersion
		if first == nil {
			first = set
		}
		if set["vcs.revision"] == "" {
			return nil, false, fmt.Errorf("%s does not say its commit, and Ataniq starts no agent with such programs: build in a Git checkout", p.name)
		}
		for _, key := range []string{"vcs.revision", "vcs.modified", "go"} {
			if set[key] != first[key] {
				return nil, false, fmt.Errorf("%s and %s are of different builds (%s): run make local-package again", programs[0].name, p.name, key)
			}
		}
		for _, dep := range bi.Deps {
			modules = append(modules, dep.Path)
		}
	}
	slices.Sort(modules)
	return slices.Compact(modules), first["vcs.modified"] != "false", nil
}

var versionForm = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// makePackage returns the name and the bytes of the package of a checkout.
func makePackage(root string, modules []string) (name string, deb []byte, err error) {
	b, err := readSource(filepath.Join(root, "VERSION"))
	if err != nil {
		return "", nil, err
	}
	version := strings.TrimSpace(string(b))
	if !versionForm.MatchString(version) {
		return "", nil, fmt.Errorf("the VERSION file holds %q, which is no version", version)
	}
	files, err := contents(root, modules)
	if err != nil {
		return "", nil, err
	}
	deb, err = buildDeb(files, func(size int64) string { return controlText(version, size) })
	return "ataniq_" + version + "_amd64.deb", deb, err
}

// contents lists the files of the package.
func contents(root string, modules []string) ([]file, error) {
	var files []file
	add := func(to, from string, mode int64) {
		files = append(files, file{path: to, from: filepath.Join(root, from), mode: mode})
	}
	for _, p := range programs {
		add(p.dir+p.name, path.Join(buildDir, p.name), 0o755)
	}
	for _, u := range units {
		add(unitDir+u, path.Join(unitSource, u), 0o644)
	}
	// Debian's place for a package's licence.
	add(docDir+"copyright", "LICENSE", 0o644)
	for _, guide := range guides {
		switch _, err := os.Lstat(filepath.Join(root, guide)); {
		case err == nil:
			add(docDir+path.Base(guide), guide, 0o644)
		case !errors.Is(err, fs.ErrNotExist):
			return nil, err
		}
	}
	for _, module := range modules {
		dir, ok := notices[module]
		if !ok {
			return nil, fmt.Errorf("the module %s is in a program, and its notices are not in the package's list", module)
		}
		entries, err := os.ReadDir(filepath.Join(root, dir))
		if err != nil {
			return nil, err
		}
		licence := false
		for _, e := range entries {
			kind, _, _ := strings.Cut(e.Name(), ".")
			if kind != "LICENSE" && kind != "PATENTS" && kind != "NOTICE" {
				continue
			}
			licence = licence || kind == "LICENSE"
			add(docDir+"notices/"+module+"/"+e.Name(), path.Join(dir, e.Name()), 0o644)
		}
		if !licence {
			return nil, fmt.Errorf("%s has no licence of the module %s", dir, module)
		}
	}
	return files, nil
}

func controlText(version string, size int64) string {
	maintainer := maintainerName
	if maintainerAddress != "" {
		maintainer += " <" + maintainerAddress + ">"
	}
	return fmt.Sprintf(`Package: ataniq
Version: %s
Architecture: amd64
Maintainer: %s
Installed-Size: %d
Depends: %s
Section: utils
Priority: optional
Homepage: %s
Description: run an AI agent locked into one folder
 Ataniq runs the client of an AI provider in a sandbox on this computer. The
 agent sees one folder and none of your other files. On the network it reaches
 only its provider, unless you allow it the web. It runs under your own account,
 without root.
 .
 You install the client yourself. Then begin with: ataniq new notes
 .
 Nobody outside the project has audited the sandbox. Ataniq is not made by the
 provider of the client.
`, version, maintainer, size, strings.Join(depends, ", "), homepage)
}
