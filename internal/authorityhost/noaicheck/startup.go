package noaicheck

import (
	"slices"
	"strings"
)

// startupFile is a shell or environment startup file the startup scan
// reached, and what reading it gave.
type startupFile struct {
	rel        string    // the path it was reached by
	at         string    // the name its hits give it: the path it was reached by, not its resolved path
	r          *envParse // what it sets; nil when it could not be read (err)
	err        error
	unresolved bool // it sources a file by a path the check cannot resolve, in a function body or not
	xdgBad     bool // it sets XDG_CONFIG_HOME to a value the check cannot use (see startup)
}

// startupScan is the result of the startup scan, kept for the run.
type startupScan struct {
	files []*startupFile
	xdg   map[string][]string // the configured XDG_CONFIG_HOME folders of each home
	ready bool                // xdg is complete: sourcePaths uses it
}

// startupFiles are the system's startup files (see envFiles), and
// startupDirs its folders of them, read by the startup scan; the systemd
// manager configuration is not a startup file and is read by CheckEnv.
func startupFiles() (files, dirs []envFile) {
	keep := func(f envFile) bool { return f.syntax == syntaxSystemd }
	return slices.DeleteFunc(slices.Clone(envFiles), keep), slices.DeleteFunc(slices.Clone(envDirs), keep)
}

// xdgHomeFiles are a home's startup files below its configuration folder
// (by default .config), and xdgHomeDirs its folders of them: read again
// below every folder a startup file gives XDG_CONFIG_HOME for the home.
var (
	xdgHomeFiles = []envFile{{"fish/config.fish", syntaxShell, true}}
	xdgHomeDirs  = []envFile{{"environment.d", syntaxEnvFile, false}, {"fish/conf.d", syntaxShell, true}}
)

// startup reads, once per run, the startup files of every login: the
// system's (/etc/environment, /etc/profile, /etc/bash.bashrc, the zsh
// system files, /etc/profile.d, the environment.d folders) and each
// home's (.profile, .bash_profile, .bash_login, .bashrc, .zshenv,
// .zprofile, .zshrc, .zlogin, .pam_environment, its fish and
// environment.d files), and, transitively, every file one of them sources
// (see sourcePaths), in that order, each once. A home-relative source is
// resolved in the home of the file that sources it, or in every home for
// a system file. A source whose path holds a brace list (see braceList) or
// lies in one of the kernel's own trees (see kernelTree) is one the check
// cannot resolve. The environment check reports what they
// set (CheckEnv) and the binary check what they put on PATH (pathDirs),
// from this one scan.
//
// XDG_CONFIG_HOME is read first: the value each of these files (not a
// sourced one) gives it is resolved like a source's path, in the file's
// home or in every home, and a $XDG_CONFIG_HOME of a source or a PATH
// element then stands for that folder as well as the home's .config, and
// the home's fish and environment.d files are read below it too. A value
// the check cannot resolve (a command substitution, another variable) or
// cannot match a source below (a folder name with a glob character or white space), and
// any value given by a file reached only by sourcing, after the
// sources were resolved, is "incomplete env-xdg <file>" for the file that
// gives it.
func (c *Checker) startup() []*startupFile {
	if c.su != nil {
		return c.su.files
	}
	c.su = &startupScan{xdg: map[string][]string{}}
	b := c.t.b
	sysFiles, sysDirs := startupFiles()
	var fixed []envFile
	listDir := func(rel string, syn envSyntax, fish bool) {
		c.walk(rel, 1, func(e *wentry) bool {
			if (e.isRegular() || e.isLink()) && b.hold(queueCost(e.rel)) {
				fixed = append(fixed, envFile{e.rel, syn, fish})
			}
			return false
		})
	}
	fixed = append(fixed, sysFiles...)
	for _, d := range sysDirs {
		listDir(d.rel, d.syntax, d.fish)
	}
	for _, home := range c.homeFolders() {
		for _, f := range homeEnvFiles {
			fixed = append(fixed, envFile{join(home, f.rel), f.syntax, f.fish})
		}
		for _, d := range homeEnvDirs {
			listDir(join(home, d.rel), d.syntax, d.fish)
		}
	}

	// XDG_CONFIG_HOME first, from the files above. Every loop of the scan
	// stops as soon as a budget is spent: the report says so, and nothing
	// more is built.
	xdgBad := map[string]bool{}
	xdgSeen := map[string]bool{}
xdg:
	for _, f := range fixed {
		if b.out() {
			break
		}
		p, r, _ := c.loadStartup(f)
		if r == nil {
			continue
		}
		home := c.homeOf(f.rel)
		homes := []string{home}
		if home == "" {
			homes = c.homeFolders()
		}
		for _, w := range r.xdg {
			for _, h := range homes {
				unusable := false
				ok := c.sourcePaths(w, h, func(d string) bool {
					// A folder the glob matcher cannot read (see envFileGlob),
					// or one the shell would split in a source, is not kept: it is the incomplete
					// result of the file that gave the value.
					if unusableFolder(d) {
						unusable = true
						return !b.out()
					}
					key := h + "\x00" + d
					if d != join(h, ".config") && !xdgSeen[key] && b.hold(int64(len(key))+64) {
						xdgSeen[key] = true
						c.su.xdg[h] = append(c.su.xdg[h], d)
					}
					return !b.out()
				})
				if !ok || unusable {
					xdgBad[parseKey(f.syntax, f.fish, p)] = true
				}
				if b.out() {
					break xdg
				}
			}
		}
	}
	c.su.ready = true
more:
	for _, home := range c.homeFolders() {
		for _, d := range c.su.xdg[home] {
			if b.out() {
				break more
			}
			for _, f := range xdgHomeFiles {
				if b.hold(queueCost(f.rel) + int64(len(d))) {
					fixed = append(fixed, envFile{join(d, f.rel), f.syntax, f.fish})
				}
			}
			for _, sub := range xdgHomeDirs {
				listDir(join(d, sub.rel), sub.syntax, sub.fish)
			}
		}
	}

	// first is the file read under a resolved path, per parse (see
	// parseKey) and per home its name is in: a file reached by another name
	// in the same home is not read, queued or sourced again. One reached
	// through the other spelling of a home is read again, its sources named
	// from that spelling.
	first := map[string]*startupFile{}
	var queue []envFile
	read := func(f envFile, sourced bool) {
		p, r, err := c.loadStartup(f)
		at := show(f.rel)
		// A file is read once per syntax and dialect (see parseKey): the same
		// file reached as another kind of file, or by another shell, is
		// another parse.
		key, home := "", c.homeOf(f.rel)
		if p != "" {
			key = parseKey(f.syntax, f.fish, p) + "\x00" + home
			if first[key] != nil {
				return
			}
		}
		if !b.hold(int64(len(f.rel)+len(p)) + 96) {
			return
		}
		sf := &startupFile{rel: f.rel, at: at, r: r, err: err, xdgBad: xdgBad[parseKey(f.syntax, f.fish, p)]}
		if p != "" {
			first[key] = sf
		}
		c.su.files = append(c.su.files, sf)
		if r == nil {
			return
		}
		if sourced && len(r.xdg) > 0 {
			sf.xdgBad = true // too late: the sources were resolved without it
		}
		for _, w := range r.sourced {
			if b.out() {
				return
			}
			globbed := true
			ok := c.sourcePaths(w, home, func(s string) bool {
				if kernelTree(clean(s)) {
					// /dev/stdin, /proc/self/fd/0: what it holds depends on
					// who runs the file, not on the host.
					sf.unresolved = true
					return !b.out()
				}
				globbed = c.envFileGlob(s, func(m string) {
					if b.entry() && b.hold(queueCost(m)) {
						queue = append(queue, envFile{m, syntaxShell, f.fish})
					}
				}) && globbed
				if braceList(s) {
					sf.unresolved = true
				}
				return !b.out()
			})
			if !ok || !globbed {
				sf.unresolved = true
			}
		}
	}
	for _, f := range fixed {
		if b.out() {
			break
		}
		read(f, false)
	}
	for len(queue) > 0 && !b.out() {
		f := queue[0]
		queue = queue[1:]
		read(f, true)
		b.release(queueCost(f.rel))
	}
	return c.su.files
}

// braceList reports whether the path s of a source, as sourcePaths yields it
// (its $HOME or ${XDG_CONFIG_HOME:-...} already replaced), may hold a brace
// list the shell expands to several paths ({a,b}, x{1..3}): a '{' with a ','
// or ".." between it and a later '}'. The check expands none. Quotes are gone
// from s, so a quoted list, which the shell reads literally, counts too: that
// is the safe side.
func braceList(s string) bool {
	i, j := strings.IndexByte(s, '{'), strings.LastIndexByte(s, '}')
	return i >= 0 && i < j && (strings.Contains(s[i:j], ",") || strings.Contains(s[i:j], ".."))
}

// loadStartup resolves the startup file f and returns its resolved path
// and what it sets in its syntax and dialect, read and parsed once per run
// (a shell file with the run's functions that add their argument to PATH,
// see parseShell); the error of a file that cannot be resolved or read.
func (c *Checker) loadStartup(f envFile) (string, *envParse, error) {
	p, err := c.t.resolve(f.rel)
	if err != nil {
		return "", nil, err
	}
	// Both scans key their parses with parseKey, so that a parse is never
	// shared across syntaxes or dialects.
	key := parseKey(f.syntax, f.fish, p)
	if r := c.parsed[key]; r != nil {
		return p, r, nil
	}
	_, data, err := c.t.readFile(p, maxEnvFile)
	if err != nil {
		return p, nil, err
	}
	if c.funcs == nil {
		c.funcs = map[string]bool{}
	}
	r := &envParse{}
	*r = parseEnvFuncs(f.syntax, string(data), f.fish, c.funcs, c.t.b)
	if c.t.b.hold(int64(len(key)) + r.cost()) {
		c.parsed[key] = r
	}
	return p, r, nil
}

// reportStartup reports what the startup files set (see CheckEnv): a file
// that cannot be read, each provider-key name, syntax the check cannot
// parse, and a source or an XDG_CONFIG_HOME it cannot resolve, a source in
// a function body included.
func (c *Checker) reportStartup() {
	for _, f := range c.startup() {
		if f.r == nil {
			if f.err != nil {
				c.unreadable(f.rel, f.err)
			}
			continue
		}
		at := f.at
		for _, n := range f.r.names {
			c.hit(KindEnv, at, n)
		}
		if f.r.bad {
			c.hit(KindIncomplete, PathEnvSyntax, at)
		}
		if f.unresolved {
			c.hit(KindIncomplete, PathEnvSource, at)
		}
		if f.xdgBad {
			c.hit(KindIncomplete, PathEnvXDG, at)
		}
	}
}
