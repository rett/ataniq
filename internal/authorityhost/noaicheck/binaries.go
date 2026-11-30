package noaicheck

import (
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"syscall"
)

// BinDirs are the fixed system folders of every user's PATH, looked into one
// level deep (a folder inside one is not on a PATH). The check uses this
// fixed list and the PATH settings of the startup files (see pathDirs),
// not the PATH of whoever runs it.
var BinDirs = []string{"usr/bin", "usr/sbin", "bin", "sbin", "usr/local/bin", "usr/local/sbin"}

// BinParents are the system bin folders whose every immediate subfolder is
// looked into too, as a folder a profile may put on PATH (Arch's perl
// folders /usr/bin/core_perl, /usr/bin/vendor_perl, ...).
var BinParents = []string{"usr/bin", "usr/local/bin", "usr/local/sbin"}

// PathPATH is the name of the incomplete hit for a PATH setting whose
// folder the check cannot resolve: "HIT incomplete path <file>".
const PathPATH = "path"

// WholeTrees are the folders looked through completely, at every depth:
// whatever is installed by hand lands in them.
var WholeTrees = []string{"usr/local", "opt"}

// treeDepth is the most levels a walk that must be complete goes down. A
// folder deeper than that is not entered and the run is incomplete; no
// ordinary tree comes near it.
const treeDepth = 40

// homeBinDepth is how deep below a home a folder named "bin" is a bin
// folder (1: the home's own bin/). A regular executable file named like an
// agent tool is a hit at any depth of a home's walk.
const homeBinDepth = 3

// homeBinDirs are the bin folders of a home that are looked into even when
// they are links to elsewhere: the home's walk does not follow a link.
var homeBinDirs = []string{"bin", ".local/bin", ".cargo/bin", "go/bin", ".deno/bin", ".bun/bin"}

// homeInstallDirs are the trees in which mise, npm, pnpm, volta, nvm, uv
// and pipx keep each installed tool: an entry named like a tool or an
// installer anywhere in them is a hit.
var homeInstallDirs = []string{
	".local/share/mise", ".npm-global", ".local/lib/node_modules", ".local/share/pnpm", ".volta",
	".nvm", ".local/share/uv", ".local/pipx", ".local/share/pipx",
}

// nodeModuleRoots are the global module folders searched for
// node_modules/.bin, besides the homes and the whole trees.
var nodeModuleRoots = []string{"usr/lib/node_modules"}

// ToolNames are the installers and runtimes of agent tools that the host
// never needs: present as a binary in the places the binaries check looks
// into, each is a hit of kind "tool".
var ToolNames = []string{"mise", "npm", "npx", "node", "nodejs", "uv", "uvx", "pipx", "pnpm", "yarn", "bun", "deno"}

// inNodeBin reports whether rel is an entry of a node_modules/.bin folder.
func inNodeBin(rel string) bool {
	dir := path.Dir(rel)
	return path.Base(dir) == ".bin" && path.Base(path.Dir(dir)) == "node_modules"
}

// binMatcher keeps the paths of the entries named like an agent tool or an
// installer, not the entries themselves.
type binMatcher struct{ c *Checker }

func (m binMatcher) keep(dst *[]string, rel string) {
	if m.c.t.b.hold(int64(len(rel)) + 32) {
		*dst = append(*dst, rel)
	}
}

func (m binMatcher) match(e *wentry) {
	if slices.Contains(m.c.lists.AINames, e.name) {
		m.keep(&m.c.binHits, e.rel)
	}
	if slices.Contains(ToolNames, e.name) {
		m.keep(&m.c.toolHits, e.rel)
	}
}

// scanDirectBinaries looks, once per run, for an agent tool or an installer
// in the places where one is put to be run, which are few and known: every
// folder of the PATH inventory (see pathDirs, which holds the fixed system
// bin folders, BinDirs) and each home's bin folders. It is a bounded lookup:
// in each folder it asks for each executable name of ai-names.list and each
// of ToolNames by name (an lstat of the entry, so a file, a link or a folder
// of that name is a hit) and never lists the folder, so a folder planted
// with a million entries costs nothing here and cannot hide a name from it.
// These are direct AI tests and run before any open-ended walk (see RunPhase
// and scanOpenBinaries). A folder it cannot look into is "unreadable".
func (c *Checker) scanDirectBinaries() {
	if c.binScanned {
		return
	}
	c.binScanned = true
	for _, dir := range c.pathDirs() {
		c.lookup(dir)
	}
	for _, home := range c.homeFolders() {
		for _, d := range homeBinDirs {
			c.lookup(join(home, d))
		}
	}
}

// lookup asks the folder dir (a link is followed; a hit names the entry by
// dir as spelled) for each name the check knows (see scanDirectBinaries), with one lstat each, charged to the run's
// entries. A folder that is not there or not a folder has nothing in it; one
// that cannot be searched is the hit "unreadable", once.
func (c *Checker) lookup(dir string) {
	p, err := c.t.resolve(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return
	case err != nil:
		c.unreadable(dir, err)
		return
	}
	m := binMatcher{c}
	for _, set := range []struct {
		names []string
		dst   *[]string
	}{{c.lists.AINames, &c.binHits}, {ToolNames, &c.toolHits}} {
		for _, name := range set.names {
			if !c.t.b.entry() {
				return
			}
			switch _, err := c.t.r.Lstat(path.Join(p, name)); {
			case err == nil:
				m.keep(set.dst, join(dir, name))
			case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
			default:
				c.unreadable(dir, err)
				return
			}
		}
	}
}

// scanOpenBinaries looks, once per run and after every direct test, through
// the open-ended places: the folders searched completely, at every depth
// (WholeTrees, the node_modules/.bin folders of the global module folder),
// the immediate subfolders of the system's bin folders (BinParents), and in
// each home the install folders of the tool managers (a link to elsewhere is
// followed) and the home as a whole, where a regular executable named like
// an agent tool is a hit at any depth and a folder named "bin" is one up to
// homeBinDepth levels down. Whatever it cannot finish is an incomplete
// hit, not a reason for a direct test to be skipped.
func (c *Checker) scanOpenBinaries() {
	if c.binWalked {
		return
	}
	c.binWalked = true
	if testHookOpenWalks != nil {
		testHookOpenWalks(c)
	}
	m := binMatcher{c}
	all := func(e *wentry) bool { m.match(e); return true }
	nodeBins := func(e *wentry) bool {
		if inNodeBin(e.rel) {
			m.match(e)
		}
		return true
	}
	for _, dir := range WholeTrees {
		c.walk(dir, treeDepth, all)
	}
	for _, dir := range nodeModuleRoots {
		c.walk(dir, treeDepth, nodeBins)
	}
	for _, dir := range BinParents {
		c.walk(dir, 2, func(e *wentry) bool {
			if e.depth == 2 {
				m.match(e)
				return false
			}
			return e.isDir()
		})
	}
	for _, home := range c.homeFolders() {
		// The whole-home walk below does not follow a link: an install
		// folder that is one is walked where it leads, and one that is
		// not is walked once, there (see walkLinked).
		for _, d := range homeInstallDirs {
			c.walkLinked(join(home, d), treeDepth, all)
		}
		var installs []string
		for _, d := range homeInstallDirs {
			installs = append(installs, join(home, d)+"/")
		}
		c.walk(home, treeDepth, func(e *wentry) bool {
			parent := path.Dir(e.rel)
			switch {
			case path.Base(parent) == "bin" && e.depth-1 <= homeBinDepth,
				inNodeBin(e.rel),
				slices.ContainsFunc(installs, func(p string) bool { return strings.HasPrefix(e.rel, p) }):
				m.match(e)
			case e.isRegular() && slices.Contains(c.lists.AINames, e.name):
				if st, err := statAt(e.dirfd, e.name); err == nil && st.Type() == 0 && st&0o111 != 0 {
					m.keep(&c.binHits, e.rel)
				}
			}
			return true
		})
	}
}

// walkLinked walks rel when a link is on its way (it resolves elsewhere)
// or it cannot be resolved for another reason than not being there; a
// folder reached without a link is covered by the walk it is in.
func (c *Checker) walkLinked(rel string, maxDepth int, visit func(e *wentry) bool) {
	p, err := c.t.resolve(rel)
	if err == nil && p == clean(rel) {
		return
	}
	c.walk(rel, maxDepth, visit)
}

// testHookOpenWalks, set by a test only, runs when the open-ended walks
// begin, where a test spends the run's time.
var testHookOpenWalks func(c *Checker)

// scanBinaries is the direct places and then the open-ended ones.
func (c *Checker) scanBinaries() {
	c.scanDirectBinaries()
	c.scanOpenBinaries()
}

// reportBinaries records the hits of the entries the scans kept so far.
func (c *Checker) reportBinaries() {
	for _, rel := range c.binHits {
		c.hit(KindBinary, show(rel), "")
	}
	for _, rel := range c.toolHits {
		c.hit(KindTool, show(rel), "")
	}
}

// pathDirs is the PATH inventory: the folders of BinDirs and every folder a
// PATH setting adds in a startup file (see startup: the system's and every
// home's shell profiles and environment files, and transitively every file
// they source, the same scan the environment check reads), read with the
// environment parsers (PATH=..., export PATH=..., PATH+=..., csh's
// setenv PATH ..., and the argument of a function that adds its argument
// to PATH, such as /etc/profile's append_path). A literal absolute folder
// is taken as it is; one that starts with ~/, $HOME or $XDG_CONFIG_HOME is
// resolved in the home of the file, or in every home for a system file (see
// sourcePaths). An element that only refers to PATH itself adds nothing.
// Any other element (a relative folder, another variable, a command
// substitution) is the hit "incomplete path <file>". Each folder is
// resolved within the root and listed once, under the first spelling it was
// reached by.
func (c *Checker) pathDirs() []string {
	var dirs []string
	seen := map[string]bool{}
	add := func(rel string) {
		p, err := c.t.resolve(rel)
		switch {
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
			return
		case err != nil:
			c.unreadable(rel, err)
			return
		}
		if !seen[p] && c.t.b.hold(int64(len(rel))+32) {
			seen[p] = true
			dirs = append(dirs, rel)
		}
	}
	for _, d := range BinDirs {
		add(d)
	}
	b := c.t.b
	for _, f := range c.startup() {
		if b.out() {
			break
		}
		if f.r == nil {
			if f.err != nil {
				c.unreadable(f.rel, f.err)
			}
			continue
		}
		home := c.homeOf(f.rel)
		for _, e := range f.r.paths {
			ok := c.sourcePaths(e, home, func(d string) bool {
				add(d)
				return !b.out()
			})
			if !ok {
				c.hit(KindIncomplete, PathPATH, f.at)
			}
			if b.out() {
				break
			}
		}
	}
	return dirs
}

// CheckBinaries is check 1: a file, link or folder named exactly like an
// executable name of ai-names.list is a hit of kind "binary" when it is
//
//   - an entry of a folder of the PATH inventory (see pathDirs: the fixed
//     system bin folders, BinDirs, and every folder the startup files and
//     the files they source put on PATH), or of an immediate subfolder
//     of /usr/bin, /usr/local/bin or /usr/local/sbin (BinParents);
//   - anywhere in /usr/local or /opt (WholeTrees), at any depth;
//   - an entry of any node_modules/.bin there, in /usr/lib/node_modules or
//     in a home;
//   - in a home: an entry of a folder named "bin" at most three levels
//     below it (bin, .local/bin, .cargo/bin, go/bin, ~/tools/x/bin ...),
//     anywhere in a tool manager's install folder (mise, npm, pnpm, volta,
//     nvm, uv, pipx), or a regular executable file anywhere in it.
//
// The homes are those of /etc/passwd, /root and every folder in /home. A
// walk stopped by its depth limit (treeDepth) is "incomplete <folder>
// depth", never a silent skip.
func (c *Checker) CheckBinaries() {
	c.scanBinaries()
	for _, rel := range c.binHits {
		c.hit(KindBinary, show(rel), "")
	}
}

// CheckTools is check 2: one of ToolNames in the same places (except as a
// plain executable file elsewhere in a home) is a hit of kind "tool".
func (c *Checker) CheckTools() {
	c.scanBinaries()
	for _, rel := range c.toolHits {
		c.hit(KindTool, show(rel), "")
	}
}
