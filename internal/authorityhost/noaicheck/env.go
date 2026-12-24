package noaicheck

import (
	"errors"
	"io/fs"
	"path"
	"regexp"
	"strconv"
	"strings"
	"syscall"
)

// maxEnvFile bounds an environment file, profile or unit file; a larger one
// is a hit of kind "unreadable".
const maxEnvFile = 4 << 20

// PathEnvSyntax is the name of the incomplete hit for a file whose syntax
// the check cannot parse: "HIT incomplete env-syntax <file>".
const PathEnvSyntax = "env-syntax"

// PathEnvSource is the name of the incomplete hit for a profile that
// sources a file by a path the check cannot resolve:
// "HIT incomplete env-source <file>".
const PathEnvSource = "env-source"

// PathEnvXDG is the name of the incomplete hit for a profile that sets
// XDG_CONFIG_HOME to a value the check cannot use (one it cannot resolve,
// one with a glob character or white space in it, which a source below it could not be
// matched in, or one given by a file reached only by sourcing, after the
// sources were resolved): "HIT incomplete env-xdg <file>", on the file that
// gives the value, never on a file that sources below it.
const PathEnvXDG = "env-xdg"

// envFile is a file that sets variables, and the syntax it is read in. For a
// shell file, fish says the invoking shell is fish: the dialect is the
// startup entry's, and every file it sources is read in it, whatever the
// file is called (a fish config that links to a file without the .fish
// suffix sets variables with set -x, and nothing else does). It is part of
// the key of a parse (see parseKey).
type envFile struct {
	rel    string
	syntax envSyntax
	fish   bool
}

// envFiles are the system files that set variables for every login or
// service.
var envFiles = []envFile{
	{"etc/environment", syntaxEnvFile, false},
	{"etc/profile", syntaxShell, false}, {"etc/bash.bashrc", syntaxShell, false},
	{"etc/zsh/zshenv", syntaxShell, false}, {"etc/zsh/zprofile", syntaxShell, false},
	{"etc/zsh/zshrc", syntaxShell, false}, {"etc/zsh/zlogin", syntaxShell, false},
	{"etc/systemd/system.conf", syntaxSystemd, false}, {"etc/systemd/user.conf", syntaxSystemd, false},
}

// envDirs are folders whose regular files set variables, one level deep.
var envDirs = []envFile{
	{"etc/profile.d", syntaxShell, false},
	{"etc/environment.d", syntaxEnvFile, false},
	{"usr/lib/environment.d", syntaxEnvFile, false},
	{"etc/systemd/system.conf.d", syntaxSystemd, false},
	{"etc/systemd/user.conf.d", syntaxSystemd, false},
}

// homeEnvFiles are a home's shell profiles and environment files, and
// homeEnvDirs its folders of them.
var (
	homeEnvFiles = []envFile{
		{".profile", syntaxShell, false}, {".bash_profile", syntaxShell, false}, {".bash_login", syntaxShell, false},
		{".bashrc", syntaxShell, false}, {".zshenv", syntaxShell, false}, {".zprofile", syntaxShell, false},
		{".zshrc", syntaxShell, false}, {".zlogin", syntaxShell, false}, {".pam_environment", syntaxPam, false},
		{".config/fish/config.fish", syntaxShell, true},
	}
	homeEnvDirs = []envFile{
		{".config/environment.d", syntaxEnvFile, false},
		{".config/fish/conf.d", syntaxShell, true},
	}
)

// ProviderKeyName reports whether name is named like a provider key:
// *_API_KEY, *_AUTH_TOKEN, ANTHROPIC_*, OPENAI_*, GEMINI_*, CLAUDE_* or
// CODEX_*, in any case.
func ProviderKeyName(name string) bool {
	n := strings.ToUpper(name)
	if strings.HasSuffix(n, "_API_KEY") || strings.HasSuffix(n, "_AUTH_TOKEN") {
		return true
	}
	for _, p := range []string{"ANTHROPIC_", "OPENAI_", "GEMINI_", "CLAUDE_", "CODEX_"} {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}

// PathEnvFile is the name of the incomplete hit for a required
// EnvironmentFile= (one without a leading '-') that is not there, or a
// required glob that matches nothing: "HIT incomplete env-file <path>".
// systemd would not start the unit, and the check cannot know what the
// file would set once it is there.
const PathEnvFile = "env-file"

// CheckEnv is check 4: an environment file, shell profile, systemd manager
// configuration or unit file that sets or passes a variable named like a
// provider key (see ProviderKeyName) is a hit of kind "env", with the
// variable's name as its detail; the value is never read into the report.
// The files are those of /etc/environment, /etc/profile and the shells'
// system profiles, /etc/profile.d, the environment.d folders, the systemd
// manager configuration, every unit file and drop-in a manager loads (see
// scanUnitFiles: each manager's effective unit view, links into the
// release followed within the root), every home's profiles, each file an
// EnvironmentFile= line of those units names (its %h, %t and %% those of
// the manager that loads the unit; a glob in its last component matched
// within the root; the lines of a unit and its drop-ins evaluated in
// systemd's order first, an empty EnvironmentFile= dropping those before
// it) and each file a profile sources (see startup and sourcePaths: a
// literal absolute path, or one that starts with $HOME, ~ or
// $XDG_CONFIG_HOME, resolved in each home; a path the check cannot resolve
// is the hit "incomplete env-source <file>", never passed over, one in a
// function body included). A
// required EnvironmentFile= that is not there is the hit
// "incomplete env-file <path>"; an optional one ('-') is passed over.
//
// Each file is read in its own syntax (see parseEnv): a profile as shell
// words, so a comment or a quoted value is never taken for a setting; a
// unit by its Environment=, PassEnvironment= and EnvironmentFile= keys; an
// environment file as KEY=VALUE lines. Each file is read and parsed once,
// its EnvironmentFile= lines resolved once per manager. Only a valid
// identifier is ever reported. A file whose syntax the check cannot parse
// is the hit "incomplete env-syntax <file>".
func (c *Checker) CheckEnv() {
	c.reportStartup()
	s := c.newEnvScan()
	for _, f := range envFiles {
		if f.syntax == syntaxSystemd {
			s.scan(f.rel, f.syntax)
		}
	}
	for _, d := range envDirs {
		if d.syntax != syntaxSystemd {
			continue
		}
		c.walk(d.rel, 1, func(e *wentry) bool {
			if e.isRegular() || e.isLink() {
				s.scan(e.rel, d.syntax)
			}
			return false
		})
	}
	c.scanUnitFiles(s.unit)
	s.drain()
}

// envScan reads the systemd manager configuration, the units and the
// environment files they name: each once (per manager, for a unit),
// following the files they name through a queue. The startup files and
// what they source are read by the startup scan (see startup).
type envScan struct {
	c     *Checker
	done  map[string]bool
	queue []envFile
}

func (c *Checker) newEnvScan() *envScan { return &envScan{c: c, done: map[string]bool{}} }

// push queues a file. Each queued file counts as an entry and holds its
// memory until it is read, as a walk's names do; once the budget is spent
// no more is queued and the report ends with "incomplete budget".
func (s *envScan) push(rel string, syn envSyntax) {
	if s.c.t.b.entry() && s.c.t.b.hold(queueCost(rel)) {
		s.queue = append(s.queue, envFile{rel: rel, syntax: syn})
	}
}

// drain reads the queued files, and those they queue; done ends a cycle.
func (s *envScan) drain() {
	for len(s.queue) > 0 {
		f := s.queue[0]
		s.queue = s.queue[1:]
		s.scan(f.rel, f.syntax)
		s.c.t.b.release(queueCost(f.rel))
	}
}

// scan reads the file rel of the root in the syntax syn (see parse),
// and queues the files its EnvironmentFile= lines name in the system
// manager's context (a manager configuration file); once per file.
func (s *envScan) scan(rel string, syn envSyntax) {
	p, r := s.parse(rel, syn)
	// A file is queued from once per syntax: the same file read in another
	// syntax is another parse, with its own EnvironmentFile= lines.
	if r == nil || s.done[parseKey(syn, false, p)] {
		return
	}
	s.done[parseKey(syn, false, p)] = true
	s.envFiles(show(rel), r.files, manager{})
}

// unit reads the files systemd reads for one unit in the manager m, in
// its order (the unit file, then its drop-ins; see scanUnitFiles), once
// per manager and set of files. Each file's names are reported as it is
// read; then its EnvironmentFile= lines are evaluated in order before any
// of the files they name is opened: an empty EnvironmentFile= drops every
// one before it, in its own file or an earlier one, as systemd does, and
// only those left are queued.
func (s *envScan) unit(files []string, m manager) {
	key := m.key() + "\x00" + strings.Join(files, "\x00")
	if s.done[key] || !s.c.t.b.hold(int64(len(key))+32) {
		return
	}
	s.done[key] = true
	var refs []unitRef
	for _, f := range files {
		_, r := s.parse(f, syntaxSystemd)
		if r == nil {
			continue
		}
		refs = appendUnitRefs(refs, show(f), r)
	}
	for _, x := range refs {
		s.envFiles(x.unit, []envRef{x.envRef}, m)
	}
}

// unitRef is an EnvironmentFile= line of a unit, with the file that names
// it as shown.
type unitRef struct {
	envRef
	unit string
}

// appendUnitRefs adds to refs, the EnvironmentFile= lines of a unit's
// files read so far in systemd's order, those of its next file r (shown as
// shown): an empty EnvironmentFile= in r drops every one before it, in r
// or an earlier file.
func appendUnitRefs(refs []unitRef, shown string, r *envParse) []unitRef {
	if r.reset {
		refs = refs[:0]
	}
	for _, x := range r.files {
		refs = append(refs, unitRef{x, shown})
	}
	return refs
}

// parseKey is the key of what the file at the resolved path p sets in the
// syntax syn, in the run's parse cache and the marks of what was scanned. A
// file is a different parse in each syntax (a profile reached as an
// EnvironmentFile=, a unit linked as a startup file) and, as a shell file, in
// each dialect (fish, or the POSIX family, by the shell that reaches it: see
// envFile): a mark or a cache entry of one never stands for another,
// whichever scan reads the file first.
func parseKey(syn envSyntax, fish bool, p string) string {
	d := "0"
	if fish && syn == syntaxShell {
		d = "1" // the dialect only means something to a shell file
	}
	return strconv.Itoa(int(syn)) + d + "\x00" + p
}

// parse resolves the file rel of the root and returns its resolved path
// and what it sets in the syntax syn, read and parsed once per run: its
// provider-key names are reported, and its syntax trouble too, on the first
// read. The hits name the path the file was reached by (rel as spelled, see
// rooted and join). A file that cannot be read is reported and nil; so is a
// masked file (a link to /dev/null), which is empty.
func (s *envScan) parse(rel string, syn envSyntax) (string, *envParse) {
	c := s.c
	p, err := c.t.resolve(rel)
	if err != nil {
		c.unreadable(rel, err)
		return "", nil
	}
	if p == "dev/null" {
		return p, nil
	}
	at := show(rel)
	// Both scans key their parses with parseKey, so that a parse is never shared across syntaxes.
	key := parseKey(syn, false, p)
	if r := c.parsed[key]; r != nil {
		return p, r
	}
	_, data, err := c.t.readFile(p, maxEnvFile)
	if err != nil {
		c.unreadable(rel, err)
		return p, nil
	}
	r := &envParse{}
	text := string(data)
	if syn == syntaxSystemd && !HostUnitTextSafe(text) {
		c.hit(KindUnit, at, UnitSyntax)
	} else {
		*r = parseEnv(syn, text, false)
	}
	if c.t.b.hold(int64(len(key)) + r.cost()) {
		c.parsed[key] = r
	}
	for _, n := range r.names {
		c.hit(KindEnv, at, n)
	}
	if r.bad {
		c.hit(KindIncomplete, PathEnvSyntax, at)
	}
	return p, r
}

// envFiles queues the files a unit's EnvironmentFile= lines name, in the
// manager m (the unit shown as unit): each path's specifiers replaced in
// m's context and a glob in its last component matched within the root. A
// path that cannot be resolved is "incomplete env-syntax <unit>", a
// required file that is not there "incomplete env-file <path>".
func (s *envScan) envFiles(unit string, files []envRef, m manager) {
	c := s.c
	for _, ref := range files {
		f, held, err := c.expand(ref.path, m)
		switch {
		case errors.Is(err, errBudget):
			return
		case err != nil:
			c.hit(KindIncomplete, PathEnvSyntax, unit)
			continue
		}
		n := 0
		globbed := c.envFileGlob(rooted(f), func(rel string) { n++; s.push(rel, syntaxEnvFile) })
		switch {
		case !globbed:
			c.hit(KindIncomplete, PathEnvSyntax, unit)
		case !ref.optional && (n == 0 || c.missing(f)):
			c.hit(KindIncomplete, PathEnvFile, show(rooted(f)))
		}
		c.t.b.release(held)
	}
}

// queueCost is the memory a queued file holds.
func queueCost(rel string) int64 { return int64(len(rel)) + 48 }

// errSpecifier is returned by expand for a specifier it cannot resolve.
var errSpecifier = errors.New("specifier not resolved")

// missing reports whether the path p (a file an EnvironmentFile= names,
// not a glob) is not there within the root.
func (c *Checker) missing(p string) bool {
	if strings.ContainsAny(path.Base(p), "*?[") {
		return false
	}
	_, err := c.t.resolve(p)
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// expand returns the path an EnvironmentFile= path stands for in the
// manager m: each specifier replaced by its value in m's context (see
// manager.spec, one value per specifier, the same table for every unit of
// the manager), so a path is never multiplied out. The length of the
// result is reckoned and held against the run's memory budget before it is
// built; the caller releases held once it is done with the path. A
// specifier m cannot resolve is errSpecifier, a budget spent errBudget.
func (c *Checker) expand(p string, m manager) (string, int64, error) {
	if !strings.Contains(p, "%") {
		return p, 0, nil
	}
	n := int64(0)
	for i := 0; i < len(p); i++ {
		if p[i] != '%' {
			n++
			continue
		}
		if i+1 >= len(p) {
			return "", 0, errSpecifier
		}
		v, ok := m.spec(p[i+1])
		if !ok {
			return "", 0, errSpecifier
		}
		n += int64(len(v))
		i++
	}
	if c.t.b.out() || !c.t.b.hold(n) {
		return "", 0, errBudget
	}
	var b strings.Builder
	b.Grow(int(n))
	for i := 0; i < len(p); i++ {
		if p[i] != '%' {
			b.WriteByte(p[i])
			continue
		}
		v, _ := m.spec(p[i+1])
		b.WriteString(v)
		i++
	}
	return b.String(), n, nil
}

// envFileGlob passes the path rel (relative to the root, as spelled: see
// rooted) of a file a unit, a profile or a Caddyfile names to found, or, when
// its last component is a glob, every entry of its folder that matches, each
// named from the folder's spelling (see join). A glob in a folder's name, a
// pattern that is not valid, or one with a bracket the shell and path.Match
// may read differently (see oddBracket) cannot be resolved: false.
func (c *Checker) envFileGlob(rel string, found func(rel string)) bool {
	dir, base := dirOf(rel), rel
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		base = rel[i+1:]
	}
	if isGlob(dir) {
		return false
	}
	if !isGlob(base) {
		found(rel)
		return true
	}
	if _, err := path.Match(base, ""); err != nil || oddBracket.MatchString(base) {
		return false
	}
	c.walk(dir, 1, func(e *wentry) bool {
		if globMatch(base, e.name) {
			found(e.rel)
		}
		return false
	})
	return true
}

// oddBracket matches a bracket of a glob that path.Match does not read as
// every shell does: a negated one ([!a], which path.Match reads literally,
// and [^a], which some shells do), and one with a class, a collating symbol
// or an equivalence class ([[:alpha:]], [[.a.]], [[=a=]]). It does not tell
// a quoted or escaped character of a profile's glob from a plain one, since
// srcWord keeps no quoting: [0\]b]* is read as [0]b]*, another pattern.
var oddBracket = regexp.MustCompile(`\[[!^:]|\[[^]]*\[[:.=]`)

// isGlob reports whether s holds a character of a glob pattern.
func isGlob(s string) bool { return strings.ContainsAny(s, "*?[") }

// unusableFolder reports whether a folder a user gave a variable cannot be
// read as one word of a source below it: it holds a glob character (see
// envFileGlob) or an IFS character, which an unquoted $VAR splits at.
func unusableFolder(s string) bool { return isGlob(s) || strings.ContainsAny(s, " \t\n") }

// globMatch reports whether the entry name matches the glob pattern as the
// shell and systemd match it: a name that starts with a '.' matches only a
// pattern that starts with an explicit '.', never a wildcard or a bracket.
func globMatch(pattern, name string) bool {
	if strings.HasPrefix(name, ".") && !strings.HasPrefix(pattern, ".") && !strings.HasPrefix(pattern, `\.`) {
		return false
	}
	ok, _ := path.Match(pattern, name)
	return ok
}

// homeOf returns the home folder (as configured) whose spelling the path rel,
// as spelled, starts with (the longest of them), or "" when it is in none: a
// file a home's profile sources from that home is resolved for that home
// alone, any other for every home.
func (c *Checker) homeOf(rel string) string {
	best := ""
	for _, h := range c.homeFolders() {
		if (rel == h || strings.HasPrefix(rel, h+"/")) && len(h) > len(best) {
			best = h
		}
	}
	return best
}

// homeForms are the spellings of a home-relative path a sourced word may
// start with, longest first, and the folder below the home each stands
// for: $HOME, ${HOME}, and $XDG_CONFIG_HOME in its usual forms (its
// default, the home's .config, and every folder a startup file gives it
// for the home, see startup).
var homeForms = []struct{ form, sub string }{
	{"${XDG_CONFIG_HOME:-$HOME/.config}", ".config"},
	{"${XDG_CONFIG_HOME-$HOME/.config}", ".config"},
	{"${XDG_CONFIG_HOME:-${HOME}/.config}", ".config"},
	{"${XDG_CONFIG_HOME-${HOME}/.config}", ".config"},
	{"${XDG_CONFIG_HOME}", ".config"},
	{"$XDG_CONFIG_HOME", ".config"},
	{"${HOME}", ""},
	{"$HOME", ""},
}

// sourcePaths passes to yield, one at a time, the paths, as spelled and
// relative to the root (see rooted and join), that the path word w of a "." or "source" command
// (or a PATH element, or a value of XDG_CONFIG_HOME) stands for, and
// returns whether it could resolve it. The paths are streamed, never
// gathered: each is charged against the run's budget (an entry) before it
// is built, and none is built once a budget is spent or yield returns
// false, so a word that stands for many folders in many homes costs no
// more than the budget allows. A word
// without an expansion must be an absolute path or start with "~/". A
// word with an expansion must start with one of homeForms and hold no
// other: it is resolved in home, or in every home when home is "", a
// $XDG_CONFIG_HOME in the home's .config and in each folder the startup
// files give it (see startup). Anything else (a relative path, another
// variable, a command substitution, "~user") cannot be resolved. The last
// component may be a glob, matched by the caller.
func (c *Checker) sourcePaths(w srcWord, home string, yield func(rel string) bool) bool {
	lit := w.lit
	sub, rest, relative := "", lit, false
	switch {
	case strings.HasPrefix(lit, "~/") || lit == "~":
		rest, relative = lit[1:], true
	case w.exp:
		for _, f := range homeForms {
			if strings.HasPrefix(lit, f.form) {
				next := lit[len(f.form):]
				if f.form[len(f.form)-1] != '}' && next != "" && ident(next[0]) {
					continue // $HOMEX is another variable
				}
				sub, rest, relative = f.sub, next, true
				break
			}
		}
		if !relative {
			return false
		}
	}
	b := c.t.b
	if !relative {
		if !strings.HasPrefix(lit, "/") {
			return false
		}
		if b.entry() {
			yield(rooted(lit))
		}
		return true
	}
	if (rest != "" && rest[0] != '/') || (w.exp && strings.ContainsAny(rest, "$`")) {
		return false
	}
	homes := []string{home}
	if home == "" {
		homes = c.homeFolders()
	}
	for _, h := range homes {
		dir := h
		if sub != "" {
			dir = join(h, sub)
		}
		if !b.entry() || !yield(dir+rest) {
			return true
		}
		if sub == ".config" && c.su != nil && c.su.ready {
			for _, d := range c.su.xdg[h] {
				if !b.entry() || !yield(d+rest) {
					return true
				}
			}
		}
	}
	return true
}
