package noaicheck

import (
	"regexp"
	"strings"
)

// envSyntax is the syntax a file that sets variables is read in.
type envSyntax int

const (
	syntaxShell   envSyntax = iota // a shell profile (sh, bash, zsh; csh setenv; fish set in a .fish file)
	syntaxEnvFile                  // KEY=VALUE lines: /etc/environment, environment.d, an EnvironmentFile=
	syntaxPam                      // ~/.pam_environment: NAME [DEFAULT=...] [OVERRIDE=...]
	syntaxSystemd                  // a unit file, drop-in or manager configuration
)

// maxNameLen bounds a variable name the check reports.
const maxNameLen = 128

// validName reports whether n is a variable name the check may report: a
// shell identifier of at most maxNameLen bytes. Nothing else of a file ever
// reaches a report.
func validName(n string) bool {
	if n == "" || len(n) > maxNameLen || !identStart(n[0]) {
		return false
	}
	for i := 1; i < len(n); i++ {
		if !ident(n[i]) {
			return false
		}
	}
	return true
}

func identStart(b byte) bool { return b == '_' || (b|0x20 >= 'a' && b|0x20 <= 'z') }

func ident(b byte) bool { return identStart(b) || (b >= '0' && b <= '9') }

// envParse is what a file sets: the provider-key names (validated, once
// each), the EnvironmentFile= paths it names (absolute; the last component
// may be a glob), the path words of the files a shell profile sources, and
// whether some of it could not be parsed.
type envParse struct {
	names   []string
	files   []envRef
	sourced []srcWord
	paths   []srcWord // the elements PATH settings add (see parseShell)
	xdg     []srcWord // the values given to XDG_CONFIG_HOME, as words (see addXDG)
	reset   bool      // an empty EnvironmentFile= drops the files named before it (files holds those after the last)
	bad     bool
	seen    map[string]bool
}

// addPath records the elements of a value given to PATH, split on the
// colons outside an expansion. An element that only refers to PATH itself
// ($PATH, ${PATH}, ${PATH:+$PATH:}) adds nothing and is dropped from it.
// In a function (fn not ""), an element that is a positional parameter
// ($1, "$@") makes the function one that adds its argument to PATH: it is
// recorded in funcs, and a later call's argument is an element (see
// parseShell). exp says the value holds an expansion.
func (r *envParse) addPath(value string, exp bool, fn string, funcs map[string]bool) {
	for _, e := range splitPath(value) {
		if exp {
			e = dropPathRefs(e)
		}
		switch {
		case e == "":
		case exp && fn != "" && positional(e):
			if funcs != nil {
				funcs[fn] = true
			}
		default:
			r.paths = append(r.paths, srcWord{lit: e, exp: exp && strings.ContainsAny(e, "$`")})
		}
	}
}

// xdgName is the variable whose value says where a home's configuration
// files are: its value is kept, for the files the check reads there.
const xdgName = "XDG_CONFIG_HOME"

// addXDG records the value v given to XDG_CONFIG_HOME (exp: it holds an
// expansion). A value the parser cannot know (an append, fish's set) is
// recorded as a word that cannot be resolved.
func (r *envParse) addXDG(v string, exp bool) {
	r.xdg = append(r.xdg, srcWord{lit: v, exp: exp && strings.ContainsAny(v, "$`")})
}

// unknownXDG is a value of XDG_CONFIG_HOME the check cannot resolve.
var unknownXDG = srcWord{lit: "", exp: true}

// splitPath splits a PATH value on the colons outside ${...}, $(...) and
// `...`.
func splitPath(v string) []string {
	var out []string
	depth, start := 0, 0
	tick := false
	for i := 0; i < len(v); i++ {
		switch c := v[i]; {
		case c == '\\':
			i++
		case c == '`':
			tick = !tick
		case c == '$' && i+1 < len(v) && (v[i+1] == '{' || v[i+1] == '('):
			depth++
			i++
		case (c == '(' || c == '{') && depth > 0:
			depth++
		case (c == '}' || c == ')') && depth > 0:
			depth--
		case c == ':' && depth == 0 && !tick:
			out = append(out, v[start:i])
			start = i + 1
		}
	}
	return append(out, v[start:])
}

// dropPathRefs removes from a PATH element every reference to PATH itself:
// $PATH and every ${PATH...} expansion.
func dropPathRefs(e string) string {
	var b strings.Builder
	for i := 0; i < len(e); i++ {
		if e[i] != '$' {
			b.WriteByte(e[i])
			continue
		}
		rest := e[i+1:]
		switch {
		case strings.HasPrefix(rest, "PATH") && (len(rest) == 4 || !ident(rest[4])):
			i += 4
		case strings.HasPrefix(rest, "{PATH") && len(rest) > 5 && !ident(rest[5]):
			depth := 0
			j := i + 1
			for ; j < len(e); j++ {
				if e[j] == '{' {
					depth++
				} else if e[j] == '}' {
					depth--
					if depth == 0 {
						break
					}
				}
			}
			i = j
		default:
			b.WriteByte(e[i])
		}
	}
	return b.String()
}

// positional reports whether e is a positional parameter ($1 to $9, ${1},
// $@, $*).
func positional(e string) bool {
	e = strings.TrimSuffix(strings.TrimPrefix(e, "${"), "}")
	e = strings.TrimPrefix(e, "$")
	return len(e) == 1 && (e[0] >= '1' && e[0] <= '9' || e[0] == '@' || e[0] == '*')
}

// envRef is a path an EnvironmentFile= line names, as written (it may hold
// %h, %t or %%, and a glob in its last component), and whether it is
// optional (written with a leading '-'): systemd refuses to start a unit
// whose required file is missing.
type envRef struct {
	path     string
	optional bool
}

// cost is the memory a parse's result holds: what the caller charges to
// the run's budget to keep it.
func (r *envParse) cost() int64 {
	n := int64(64)
	for _, w := range r.sourced {
		n += int64(len(w.lit)) + 48
	}
	for _, w := range r.paths {
		n += int64(len(w.lit)) + 48
	}
	for _, w := range r.xdg {
		n += int64(len(w.lit)) + 48
	}
	for _, f := range r.files {
		n += int64(len(f.path)) + 48
	}
	for _, s := range r.names {
		n += int64(len(s)) + 48
	}
	return n
}

// parseMeter charges the shell parser's work to the run's budget before it
// is done: each source reference it keeps (a loop's words copied once for
// every source of the loop's variable included) and each loop word, held
// while the parse runs, and the nesting of expansions and brace groups
// against maxNesting. Once a limit is reached (or the run's time is spent)
// over is set and the parser stops at once; the run ends with
// "incomplete budget <limit>". Without a budget (b nil, a test of the
// parser alone) only the nesting is bounded, and a parse stopped by it is
// syntax the check cannot parse.
type parseMeter struct {
	b    *budget
	held int64
	over bool
}

// charge holds n bytes for the parse; false, and over, when they do not
// fit or the run's time is spent.
func (m *parseMeter) charge(n int64) bool {
	switch {
	case m.over:
		return false
	case m.b == nil:
		return true
	case m.b.out() || !m.b.hold(n):
		m.over = true
		return false
	}
	m.held += n
	return true
}

// nest reports whether depth is within maxNesting; past it the parse is
// over and the run's budget spent ("nesting").
func (m *parseMeter) nest(depth int) bool {
	if depth <= maxNesting && !m.over {
		return true
	}
	if !m.over && m.b != nil {
		m.b.exceed(budgetNesting)
	}
	m.over = true
	return false
}

// tick checks the run's time every so often; false, and over, once it is
// spent.
func (m *parseMeter) tick(n int) bool {
	if m.over {
		return false
	}
	if m.b != nil && n%1024 == 0 && m.b.out() {
		m.over = true
	}
	return !m.over
}

// done releases what the parse held: the caller holds what it keeps
// (see envParse.cost).
func (m *parseMeter) done() {
	if m.b != nil {
		m.b.release(m.held)
	}
	m.held = 0
}

// wordsCost is the memory a list of source words holds.
func wordsCost(ws []srcWord) int64 {
	n := int64(0)
	for _, w := range ws {
		n += int64(len(w.lit)) + 48
	}
	return n
}

// add records the variable n, which the file sets or passes on: a
// provider-key name is kept. ZDOTDIR makes the file bad, since zsh then
// reads its startup files from a folder the check does not look in, and so
// does GLOBIGNORE, since bash then matches dot files, and not the ones it
// names. It is given the names of environment files, .pam_environment and
// units, and in a shell file those of an assignment, export and the
// declarations, env, setenv, fish's set, a NAME=value among the words of any
// other command and an assigning expansion (${NAME:=...}). What "read NAME"
// and "printf -v NAME" set is not found.
func (r *envParse) add(n string) {
	r.bad = r.bad || n == "ZDOTDIR" || n == "GLOBIGNORE"
	if !validName(n) || !ProviderKeyName(n) {
		return
	}
	if r.seen == nil {
		r.seen = map[string]bool{}
	}
	if !r.seen[n] {
		r.seen[n] = true
		r.names = append(r.names, n)
	}
}

// parseEnv reads data in the syntax s. fish says a shell file is fish's.
func parseEnv(s envSyntax, data string, fish bool) envParse {
	return parseEnvFuncs(s, data, fish, nil, nil)
}

// parseEnvFuncs is parseEnv with the functions known to add their argument
// to PATH (see parseShell; those the file defines are added to funcs) and
// the run's budget b (nil for none), which a shell file's parse is charged
// to as it goes (see parseMeter).
func parseEnvFuncs(s envSyntax, data string, fish bool, funcs map[string]bool, b *budget) envParse {
	var r envParse
	switch s {
	case syntaxShell:
		m := &parseMeter{b: b}
		if parseShell(&r, data, fish, funcs, m, likeBash) {
			// Which shell reads the file is not known: what it sets in
			// any reading counts, and none is the whole answer.
			r.bad = true
			parseShell(&r, data, fish, funcs, m, likeDash)
			parseShell(&r, data, fish, funcs, m, likeZsh)
		}
		m.done()
	case syntaxEnvFile:
		parseEnvFile(&r, data)
	case syntaxPam:
		parsePam(&r, data)
	case syntaxSystemd:
		parseSystemd(&r, data)
	}
	return r
}

// ---- KEY=VALUE files ----

// parseEnvFile reads KEY=VALUE lines as pam_env and systemd read them:
// blank lines and lines starting with '#' or ';' are skipped, an optional
// "export " comes first, the value may be in double or single quotes (across
// lines) and a backslash escapes the next byte. Only the key is kept, and
// the value of PATH, for its elements. A line that is not of this form is
// syntax the check cannot parse.
func parseEnvFile(r *envParse, data string) {
	i := 0
	for i < len(data) {
		for i < len(data) && (data[i] == ' ' || data[i] == '\t' || data[i] == '\r' || data[i] == '\n') {
			i++
		}
		if i >= len(data) {
			return
		}
		if data[i] == '#' || data[i] == ';' {
			i = lineEnd(data, i)
			continue
		}
		if strings.HasPrefix(data[i:], "export") && i+6 < len(data) && (data[i+6] == ' ' || data[i+6] == '\t') {
			i += 6
			for i < len(data) && (data[i] == ' ' || data[i] == '\t') {
				i++
			}
		}
		j := i
		for j < len(data) && ident(data[j]) {
			j++
		}
		name := data[i:j]
		k := j
		for k < len(data) && (data[k] == ' ' || data[k] == '\t') {
			k++
		}
		if !validName(name) || k >= len(data) || data[k] != '=' {
			r.bad = true
			i = lineEnd(data, i)
			continue
		}
		r.add(name)
		i = k + 1
		start := i
		// The value: to the end of the line, quotes and escapes honoured.
	value:
		for i < len(data) {
			switch data[i] {
			case '\n':
				break value
			case '\\':
				i += 2
			case '"', '\'':
				q := data[i]
				i++
				for i < len(data) && data[i] != q {
					if data[i] == '\\' && q == '"' {
						i++
					}
					i++
				}
				if i >= len(data) {
					r.bad = true
					return
				}
				i++
			default:
				i++
			}
		}
		if name == "PATH" || name == xdgName {
			v := unquote(strings.TrimRight(data[start:min(i, len(data))], " \t\r"))
			if name == "PATH" {
				r.addPath(v, strings.ContainsAny(v, "$`"), "", nil)
			} else {
				r.addXDG(v, true)
			}
		}
	}
}

// unquote removes the quotes and backslashes of a KEY=VALUE value.
func unquote(v string) string {
	var b strings.Builder
	var q byte
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case c == '\\' && q != '\'' && i+1 < len(v):
			i++
			b.WriteByte(v[i])
		case q == 0 && (c == '"' || c == '\''):
			q = c
		case c == q:
			q = 0
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func lineEnd(data string, i int) int {
	if j := strings.IndexByte(data[i:], '\n'); j >= 0 {
		return i + j + 1
	}
	return len(data)
}

// parsePam reads ~/.pam_environment: the first word of a line (up to a
// blank or '=') is the variable, the rest is its settings.
func parsePam(r *envParse, data string) {
	for _, line := range pamLines(data) {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		name := line
		if i := strings.IndexAny(line, " \t="); i >= 0 {
			name = line[:i]
		}
		if !validName(name) {
			r.bad = true
			continue
		}
		r.add(name)
		if name == xdgName {
			r.xdg = append(r.xdg, unknownXDG)
		}
	}
}

// pamLines joins continuations in ~/.pam_environment.
func pamLines(data string) []string {
	var out []string
	var cur strings.Builder
	cont := false
	for _, line := range strings.Split(data, "\n") {
		line = strings.TrimSuffix(line, "\r")
		t := strings.TrimSpace(line)
		if cont && (strings.HasPrefix(t, "#") || strings.HasPrefix(t, ";")) {
			continue
		}
		if strings.HasSuffix(line, "\\") {
			cur.WriteString(line[:len(line)-1])
			cur.WriteByte(' ')
			cont = true
			continue
		}
		cur.WriteString(line)
		out = append(out, cur.String())
		cur.Reset()
		cont = false
	}
	if cont {
		out = append(out, cur.String())
	}
	return out
}

// ---- systemd ----

// JoinUnitContinuations joins a systemd line ending in an odd number of
// backslashes to the next line, replacing the final backslash and line ending
// with one space. A final continuation at EOF joins with nothing. Systemd
// skips full-line comments (# or ;) between pieces of a directive. A
// backslash at the end of a comment does not consume the following line.
func JoinUnitContinuations(text string) string {
	if !strings.Contains(text, "\\") {
		return text
	}
	var joined strings.Builder
	joined.Grow(len(text))
	continued := false
	for raw := range strings.Lines(text) {
		line := unitLineText(raw)
		content := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(content, "#") || strings.HasPrefix(content, ";") {
			if !continued {
				joined.WriteString(raw)
			}
			continue
		}
		backslashes := len(line) - len(strings.TrimRight(line, "\\"))
		continued = backslashes%2 == 1
		if continued {
			joined.WriteString(line[:len(line)-1])
			joined.WriteByte(' ')
		} else {
			joined.WriteString(raw)
		}
	}
	return joined.String()
}

// parseSystemd reads a unit file, drop-in or manager configuration:
// Environment=, DefaultEnvironment= and ManagerEnvironment= (words split
// with systemd's quoting, each NAME=VALUE; only NAME is kept),
// PassEnvironment= (names) and EnvironmentFile= (one path, a '-' first
// when it is optional, quoted or not, absolute or starting with %h or %t; a glob in its
// last component; no specifier but %h, %t and %%; an empty one drops the
// paths named before it and sets reset, see envParse). Comments
// ('#', ';'), section headers and other keys are passed over. A word that
// is not NAME=VALUE, an unclosed quote or a path with a specifier is
// syntax the check cannot parse.
func parseSystemd(r *envParse, data string) {
	for line := range strings.Lines(JoinUnitContinuations(data)) {
		line = TrimUnitSpace(line)
		if line == "" || line[0] == '#' || line[0] == ';' || line[0] == '[' {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		value = TrimUnitSpace(value)
		switch TrimUnitSpace(key) {
		case "Environment", "DefaultEnvironment", "ManagerEnvironment":
			words, ok := splitSystemd(value)
			if !ok {
				r.bad = true
				continue
			}
			for _, w := range words {
				name, _, ok := strings.Cut(w, "=")
				if !ok || !validName(name) {
					r.bad = true
					continue
				}
				r.add(name)
			}
		case "PassEnvironment":
			words, ok := splitSystemd(value)
			if !ok {
				r.bad = true
				continue
			}
			for _, w := range words {
				if !validName(w) {
					r.bad = true
					continue
				}
				r.add(w)
			}
		case "EnvironmentFile":
			if value == "" {
				// Resets the list: the files named so far, here or in a
				// file read before this one, are not read by systemd.
				r.files, r.reset = r.files[:0], true
				continue
			}
			p := strings.TrimPrefix(value, "-")
			optional := p != value
			if words, ok := splitSystemd(p); ok && len(words) == 1 {
				p = words[0]
				if strings.HasPrefix(p, "-") {
					p, optional = p[1:], true
				}
			} else {
				r.bad = true
				continue
			}
			if !(strings.HasPrefix(p, "/") || strings.HasPrefix(p, "%h/") || strings.HasPrefix(p, "%t/")) || !knownSpecifiers(p) {
				r.bad = true
				continue
			}
			r.files = append(r.files, envRef{path: p, optional: optional})
		}
	}
}

// knownSpecifiers reports whether every specifier in p is one the check
// resolves: %h (the home), %t (the runtime folder) or %% (a percent sign).
func knownSpecifiers(p string) bool {
	for i := 0; i < len(p); i++ {
		if p[i] != '%' {
			continue
		}
		if i+1 >= len(p) || strings.IndexByte("ht%", p[i+1]) < 0 {
			return false
		}
		i++
	}
	return true
}

// splitSystemd splits a value into words as systemd does: blanks separate
// words, double and single quotes quote, a backslash escapes the next
// byte. It fails on an unclosed quote.
func splitSystemd(v string) ([]string, bool) {
	var words []string
	var w strings.Builder
	in := false
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case c == ' ' || c == '\t':
			if in {
				words = append(words, w.String())
				w.Reset()
				in = false
			}
		case c == '\\':
			in = true
			if i+1 < len(v) {
				i++
				w.WriteByte(v[i])
			}
		case c == '"' || c == '\'':
			in = true
			j := i + 1
			for j < len(v) && v[j] != c {
				if v[j] == '\\' && j+1 < len(v) {
					j++
				}
				w.WriteByte(v[j])
				j++
			}
			if j >= len(v) {
				return nil, false
			}
			i = j
		default:
			in = true
			w.WriteByte(c)
		}
	}
	if in {
		words = append(words, w.String())
	}
	return words, true
}

// ---- shell ----

// shWord is one shell word: lit is its text with quotes removed and
// escapes applied, expansions kept as written; exp says it holds an
// expansion ($..., `...`, <(...)) outside single quotes, at expAt in lit;
// eq is where its first '=' outside an expansion is in lit, -1 for none;
// quoted says that a quote or a backslash is in it (a here-document with such
// a delimiter is not expanded); assign is NAME when the word is an assignment
// NAME=... or NAME+=... written plainly (no quote or expansion before the '=').
type shWord struct {
	lit    string
	exp    bool
	expAt  int
	eq     int
	at     int // where it starts in the file
	quoted bool
	assign string
}

// name is the variable an argument of a command that sets variables names:
// the text before its first '=', after quote removal and without a
// subscript (N of N[0]=v), and whether the check knows it. It does not when
// the text holds an expansion, a character the shell may expand to another
// text (A{B,C}=v sets AB and AC), or is longer than any name the check
// reports: where a written name would be a hit, such a word makes the file
// bad. A known text that is no valid name names no variable in any shell (the
// function of export -f my-func, the 2 of typeset -F 2 x).
func (w shWord) name() (string, bool) {
	n := w.lit
	if w.eq >= 0 {
		n = n[:w.eq]
	}
	n = strings.TrimSuffix(n, "+")
	if i := strings.IndexByte(n, '['); i >= 0 && strings.HasSuffix(n, "]") {
		n = n[:i]
	}
	return n, (!w.exp || w.expAt >= len(n)) && !strings.ContainsAny(n, "{[*?~") && len(n) <= maxNameLen
}

// element reports whether the word, raw as it is written, assigns an element of
// the array n: n[...]=value, with no quote before the [ or at the =.
func element(raw, n string) bool {
	raw = strings.ReplaceAll(raw, "\\\n", "")
	return strings.HasPrefix(raw, n+"[") && (strings.Contains(raw, "]=") || strings.Contains(raw, "]+="))
}

// mayBeOption reports whether the word, where a command takes its options,
// may be any of them: it starts with an expansion, or with a - or a + and
// holds one.
func (w shWord) mayBeOption() bool {
	return w.exp && (w.expAt == 0 || w.lit[0] == '-' || w.lit[0] == '+')
}

type shLexer struct {
	s        string
	i        int
	bad      bool
	heredocs []heredoc
	m        *parseMeter  // never nil
	depth    int          // the expansions open (see group)
	fish     bool         // the file is fish's: \' and \\ are escapes in '...'
	dq       bool         // in a double-quoted text, but not in a $(...) of it: see group
	cond     bool         // in a [[ ... ]] conditional (see parseShell)
	delim    bool         // the next word is a here-document's delimiter: no descriptor
	dropped  bool         // next passed over a descriptor that is a word in dash
	assigned func(string) // called with the name each assigning expansion sets (see assigningName)
}

type heredoc struct {
	delim  string
	strip  bool
	quoted bool // its delimiter is: the shell expands nothing in it
}

const shOpChars = ";&|()<>"

var shOps = []string{"<<<", "<<-", ";;&", "&&", "||", ";;", ";&", "<<", ">>", "<&", ">&", "<>", ">|", "&>", "|&", ";", "&", "|", "(", ")", "<", ">"}

// next returns the next operator (op != "") or word; at the end both are
// empty and eof is true. A newline is the operator "\n"; the bodies of the
// here-documents started on its line are skipped after it. The descriptor of
// a redirection (see descriptor) is dropped, since it is no word of the
// command; dropped then says that it is one in dash, which knows descriptors of
// one digit only. A "<(" or ">(" starts a word (see word).
func (l *shLexer) next() (op string, w shWord, eof bool) {
	delim := l.delim
	l.delim, l.dropped = false, false
	for l.i < len(l.s) {
		c := l.s[l.i]
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			l.i++
		case c == '\\' && l.i+1 < len(l.s) && l.s[l.i+1] == '\n':
			l.i += 2
		case c == '#':
			for l.i < len(l.s) && l.s[l.i] != '\n' {
				l.i++
			}
		case c == '\n':
			l.i++
			l.bodies()
			return "\n", shWord{}, false
		case strings.IndexByte(shOpChars, c) >= 0 && !l.procSubst():
			for _, op := range shOps {
				if strings.HasPrefix(l.s[l.i:], op) {
					l.i += len(op)
					l.delim = op == "<<" || op == "<<-"
					return op, shWord{}, false
				}
			}
		default:
			start := l.i
			w := l.word()
			w.at = start
			if !delim && l.i < len(l.s) && (l.s[l.i] == '<' || l.s[l.i] == '>') && descriptor(l.s[start:l.i]) {
				l.dropped = l.dropped || len(w.lit) > 1
				continue
			}
			return "", w, false
		}
	}
	if len(l.heredocs) > 0 {
		l.bad = true // a here-document never ended
	}
	return "", shWord{}, true
}

// lineEnds reports whether nothing but blanks is left on the line.
func (l *shLexer) lineEnds() bool {
	rest := strings.TrimLeft(l.s[l.i:], " \t\r")
	return rest == "" || rest[0] == '\n'
}

// descriptor reports whether raw, the text of a word as it is written with a
// '<' or '>' right after it, is the descriptor of that redirection: digits
// only (2>x), or {NAME} ({fd}>x). The text is judged with its quotes, since
// "2">x and a2>x are a word and then a redirection. A word of this form behind
// another redirection is the target of that one where a shell takes the text at
// all (bash the 1 of >&1>x, dash the 10 of >10>x). It is dropped too: the next
// word is then the target of both. The delimiter of a here-document is not (the
// 10 of <<10>x, for dash), since the lines up to it are no commands.
func descriptor(raw string) bool {
	raw = strings.ReplaceAll(raw, "\\\n", "")
	if strings.HasPrefix(raw, "{") && strings.HasSuffix(raw, "}") {
		return validName(raw[1 : len(raw)-1])
	}
	return raw != "" && strings.Trim(raw, "0123456789") == ""
}

// procSubst reports whether a process substitution, "<(" or ">(", starts at
// the lexer's position. fish has none: there the target of the redirection is
// what a command prints. Nor is one taken in a conditional once the file is bad:
// there the < and the ( are passed over, so that a conditional with many a "<("
// that is not closed (see word) is not searched to its end for each.
func (l *shLexer) procSubst() bool {
	return !l.fish && !(l.cond && l.bad) && (strings.HasPrefix(l.s[l.i:], "<(") || strings.HasPrefix(l.s[l.i:], ">("))
}

// condEnd matches a ]] that may be the word that ends a conditional, also one
// with a continued line in it.
var condEnd = regexp.MustCompile(`[\s;&|()<>]\](\\\n)*\]([\s;&|()<>\\]|$)`)

// clobber returns the position after a |, &| or &! at the lexer's position, over
// continued lines, or -1. Behind a redirection's operator it is a part of it for
// zsh (>>|, >&|, &>|, >>&|, >>&!), which then writes over a file, or makes it, in
// spite of its noclobber option.
func (l *shLexer) clobber() int {
	skip := func(i int) int {
		for strings.HasPrefix(l.s[i:], "\\\n") {
			i += 2
		}
		return i
	}
	i := skip(l.i)
	if strings.HasPrefix(l.s[i:], "|") {
		return i + 1
	}
	if strings.HasPrefix(l.s[i:], "&") {
		if i = skip(i + 1); strings.HasPrefix(l.s[i:], "|") || strings.HasPrefix(l.s[i:], "!") {
			return i + 1
		}
	}
	return -1
}

// bodies skips the here-documents whose operator was on the line just
// ended. The shell expands one whose delimiter is not quoted: an assigning
// expansion in it counts (see scan).
func (l *shLexer) bodies() {
	for _, h := range l.heredocs {
		start, end := l.i, -1 // of the body
		for end < 0 && l.i < len(l.s) {
			from := l.i
			l.i = lineEnd(l.s, from)
			line := strings.TrimSuffix(strings.TrimSuffix(l.s[from:l.i], "\n"), "\r")
			if h.strip {
				line = strings.TrimLeft(line, "\t")
			}
			if line == h.delim {
				end = from
			}
		}
		if end < 0 {
			l.bad, end = true, len(l.s)
		}
		if !h.quoted {
			l.scan(l.s[start:end])
		}
	}
	l.heredocs = nil
}

// scan looks through s, a text the lexer skips but the shell expands (the
// body of a here-document, a command in backquotes), for the variables its
// assigning expansions set (see assigns). A backslash keeps the byte after it
// from starting one. Nothing else in s counts, quotes mean nothing to it, and
// it need not be well formed.
func (l *shLexer) scan(s string) {
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\\':
			i++
		case strings.HasPrefix(s[i:], "${"):
			l.assigns(s[i+2:])
		}
	}
}

// quoteEnd returns the position of the ' that closes the quoted text that
// starts at i, or -1. escapes says that a backslash escapes the byte after
// it, as in $'...' and in fish.
func (l *shLexer) quoteEnd(i int, escapes bool) int {
	for ; i < len(l.s); i++ {
		switch {
		case l.s[i] == '\'':
			return i
		case l.s[i] == '\\' && escapes:
			i++
		}
	}
	return -1
}

// inBackquotes takes out the backslashes that `...` does: \$ is a $ in it.
var inBackquotes = strings.NewReplacer(`\\`, `\`, `\$`, `$`, "\\`", "`")

// inFishQuotes takes out those of fish's '...'.
var inFishQuotes = strings.NewReplacer(`\\`, `\`, `\'`, `'`)

// word reads the word that starts at the lexer's position. A process
// substitution is an expansion in it, skipped as $(...) is: what it stands
// for is no file the check can read. In a conditional, one that is not closed
// before a ]] (or not at all) would hide the lines up to its ")": the file is
// bad, and the reading goes on right after the "<(".
func (l *shLexer) word() shWord {
	var lit strings.Builder
	w := shWord{expAt: -1, eq: -1}
	plain := true
	text := 0 // where the text after the last expansion starts in lit
	findEq := func() {
		if w.eq < 0 {
			if j := strings.IndexByte(lit.String()[text:], '='); j >= 0 {
				w.eq = text + j
			}
		}
	}
	// mark notes the expansion whose n bytes are written to lit next.
	mark := func(n int) {
		findEq()
		if !w.exp {
			w.exp, w.expAt = true, lit.Len()
		}
		text = lit.Len() + n
	}
	for l.i < len(l.s) {
		c := l.s[l.i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || strings.IndexByte(shOpChars, c) >= 0 {
			// NAME=(...) is an array assignment, one word (but not in fish,
			// where it is a command substitution: see parseShell).
			if c == '(' && !l.fish && w.assign != "" && strings.HasSuffix(lit.String(), "=") {
				start := l.i
				l.i = l.group(l.i, '(', ')')
				lit.WriteString(l.s[start:l.i])
				continue
			}
			if l.procSubst() {
				plain = false
				start := l.i
				l.i = l.group(l.i+1, '(', ')')
				if l.cond && (l.bad || condEnd.MatchString(l.s[start:l.i])) {
					l.bad, l.i = true, start+2
					break
				}
				mark(l.i - start)
				lit.WriteString(l.s[start:l.i])
				continue
			}
			break
		}
		switch c {
		case '\\':
			if l.i+1 < len(l.s) {
				if l.s[l.i+1] != '\n' { // else the word goes on, as if on one line
					plain, w.quoted = false, true
					lit.WriteByte(l.s[l.i+1])
				}
				l.i += 2
			} else {
				l.i++
			}
		case '\'':
			plain, w.quoted = false, true
			j := l.quoteEnd(l.i+1, l.fish)
			if j < 0 {
				l.bad = true
				l.i = len(l.s)
				break
			}
			q := l.s[l.i+1 : j]
			if l.fish {
				q = inFishQuotes.Replace(q)
			}
			lit.WriteString(q)
			l.i = j + 1
		case '"':
			plain, w.quoted = false, true
			l.i = l.dquote(l.i+1, &lit, mark)
		case '$', '`':
			plain = false
			start := l.i
			l.i = l.expansion(l.i)
			mark(l.i - start)
			lit.WriteString(l.s[start:l.i])
		case '=':
			if plain && w.assign == "" {
				n := strings.TrimSuffix(lit.String(), "+")
				if validName(n) {
					w.assign = n
				}
			}
			plain = false
			lit.WriteByte(c)
			l.i++
		default:
			lit.WriteByte(c)
			l.i++
		}
	}
	findEq()
	w.lit = lit.String()
	return w
}

// dquote reads a double-quoted string from i (after the quote) into lit
// and returns the position after the closing quote. mark is called before
// each expansion is written, with its length.
func (l *shLexer) dquote(i int, lit *strings.Builder, mark func(n int)) int {
	defer func(dq bool) { l.dq = dq }(l.dq)
	l.dq = true
	for i < len(l.s) {
		switch c := l.s[i]; c {
		case '"':
			return i + 1
		case '\\':
			if i+1 < len(l.s) {
				switch n := l.s[i+1]; n {
				case '$', '`', '"', '\\':
					lit.WriteByte(n)
				case '\n':
				default:
					lit.WriteByte('\\')
					lit.WriteByte(n)
				}
				i += 2
			} else {
				i++
			}
		case '$', '`':
			start := i
			i = l.expansion(i)
			mark(i - start)
			lit.WriteString(l.s[start:i])
		default:
			lit.WriteByte(c)
			i++
		}
	}
	l.bad = true
	return len(l.s)
}

// expansion skips the expansion at i ($NAME, ${...}, $(...), $((...)),
// $'...', `...`) and returns the position after it. A variable it sets, or
// one in backquotes, is recorded (see assigns). In a double-quoted text $'
// starts no quoted text.
func (l *shLexer) expansion(i int) int {
	if l.s[i] == '`' {
		for j := i + 1; j < len(l.s); j++ {
			switch l.s[j] {
			case '\\':
				j++
			case '`':
				l.scan(inBackquotes.Replace(l.s[i+1 : j]))
				return j + 1
			}
		}
		l.bad = true
		return len(l.s)
	}
	if i+1 >= len(l.s) {
		return i + 1
	}
	switch l.s[i+1] {
	case '(':
		return l.group(i+1, '(', ')')
	case '{':
		l.assigns(l.s[i+2:])
		return l.group(i+1, '{', '}')
	case '\'':
		if l.dq {
			break
		}
		if j := l.quoteEnd(i+2, true); j >= 0 {
			return j + 1
		}
		l.bad = true
		return len(l.s)
	}
	return i + 1
}

// assigns records the variable an expansion sets, given the text after its
// "${"; one it sets under a name the check cannot know makes the file bad.
func (l *shLexer) assigns(s string) {
	switch n, unknown := assigningName(s); {
	case unknown:
		l.bad = true
	case n != "":
		l.assigned(n)
	}
}

// assigningName returns the variable an expansion sets, given the text after
// its "${": NAME of ${NAME=...}, ${NAME:=...} and zsh's ${NAME::=...}, also
// with a subscript (${NAME[0]:=...}) and behind zsh's =, ^ and ~
// (${=NAME:=...}); "" for any other expansion. unknown says that it sets one
// the check cannot know: behind a ! (${!n:=...}) or zsh's flags
// (${(P)n::=...}) another variable may hold the name.
//
// The end of the flags or of a subscript is looked for in the next
// maxNameLen bytes only, so that a text of many "${a[" is read in linear
// time. Without it the expansion counts as one that sets: a subscript's as one
// of NAME, which is a finding only when the name is one, and the flags' as
// one of an unknown name (no shell expands flags without an end). So a
// subscript with no end behind a ! or flags makes the file incomplete.
func assigningName(s string) (name string, unknown bool) {
	j := 0
	switch {
	case strings.HasPrefix(s, "!"):
		j, unknown = 1, true
	case strings.HasPrefix(s, "("):
		end := strings.IndexByte(s[:min(len(s), maxNameLen)], ')')
		if end < 0 {
			return "", true
		}
		j, unknown = end+1, true
	}
	for j < len(s) && strings.IndexByte("=^~", s[j]) >= 0 {
		j++
	}
	start := j
	for j < len(s) && ident(s[j]) {
		j++
	}
	if name = s[start:j]; name == "" {
		return "", false
	}
	sets := false
	if j < len(s) && s[j] == '[' {
		n := subscript(s[j:min(len(s), j+maxNameLen)])
		j, sets = j+n, n == 0
	}
	for _, op := range []string{"=", ":=", "::="} {
		sets = sets || strings.HasPrefix(s[j:], op)
	}
	switch {
	case !sets:
		return "", false
	case unknown:
		return "", true
	}
	return name, false
}

// subscript returns the length of the subscript [...] s starts with, over
// the brackets in it (but not an escaped one), or 0 when its end is not in s.
func subscript(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '[':
			depth++
		case ']':
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return 0
}

// group skips from the opening byte at i to its matching close, over
// quotes and nested expansions, and returns the position after it. A bare
// "{" inside a ${...} does not nest.
//
// In a ${...} inside double quotes shells differ on a ': in "${X:-it's}" it
// is a plain character for some and starts a quoted text for others, which
// hides what follows up to the next one. Where the two readings end at
// different places, since the text up to the next ' holds a character that
// means something to one of them only, the file is bad and the reading goes
// on right after the first '. Any other such text ("${v//$'\n'/ }") is
// skipped, as both do. A $(...) in it starts afresh.
//
// Between parentheses a comment is passed over (see commentAt), so a ' in it
// opens nothing. A here-document is not known there: its body is read as
// words, and a lone ' in it opens a quoted text. In a process substitution
// one makes the file bad.
func (l *shLexer) group(i int, open, close byte) int {
	l.depth++
	defer func(dq bool) { l.depth, l.dq = l.depth-1, dq }(l.dq)
	l.dq = l.dq && open != '('
	if !l.m.nest(l.depth) {
		return len(l.s)
	}
	proc := open == '(' && i > 0 && (l.s[i-1] == '<' || l.s[i-1] == '>')
	// Arithmetic has no comments.
	comments := open == '(' && !strings.HasPrefix(l.s[max(i-1, 0):], "$((")
	word := -1 // where a word may start
	depth := 0
	for i < len(l.s) {
		c := l.s[i]
		switch {
		case c == '\\':
			i += 2
			continue
		case c == '#' && comments && i == word && l.commentAt(i):
			for i < len(l.s) && l.s[i] != '\n' {
				i++
			}
			continue
		case proc && strings.HasPrefix(l.s[i:], "<<<"):
			i += 3
			continue
		case proc && strings.HasPrefix(l.s[i:], "<<"):
			l.bad = true
			i += 2
			continue
		case c == '\'':
			j := l.quoteEnd(i+1, l.fish)
			if l.dq && (j < 0 || strings.ContainsAny(l.s[i+1:j], "}\"`$") || l.s[j-1] == '\\') {
				l.bad = true
				i++
				continue
			}
			if j < 0 {
				l.bad = true
				return len(l.s)
			}
			i = j + 1
			continue
		case c == '"':
			var sink strings.Builder
			i = l.dquote(i+1, &sink, func(int) {})
			continue
		case c == '`' || (c == '$' && i+1 < len(l.s) && strings.IndexByte("({'", l.s[i+1]) >= 0):
			i = l.expansion(i)
			continue
		case c == open && (open == '(' || depth == 0):
			// Parentheses nest; inside ${...} only a nested ${ does, as
			// in bash ("${x:-{a}}" ends at the first "}").
			depth++
		case c == close:
			depth--
			if depth == 0 {
				return i + 1
			}
		}
		i++
		if strings.IndexByte(" \t\n(;&|", c) >= 0 {
			word = i
		}
	}
	l.bad = true
	return len(l.s)
}

// commentAt reports whether the # at i, where a word may start, starts a
// comment. One right after a "(" does not when it is a flag of a zsh pattern,
// as in *(#qN): a ")" follows before any blank, quote or other "(".
func (l *shLexer) commentAt(i int) bool {
	if l.s[i-1] != '(' {
		return true
	}
	j := strings.IndexAny(l.s[i:], " \t\n'\"()")
	return j < 0 || l.s[i+j] != ')'
}

// shReserved are the words after which a command starts again.
var shReserved = map[string]bool{
	"if": true, "then": true, "else": true, "elif": true, "fi": true, "do": true, "done": true,
	"while": true, "until": true, "esac": true, "{": true, "}": true, "!": true,
}

// shPrefixes are the words before a command that run it: time and zsh's
// precommand modifiers, a closed list. They are passed over with their
// options. The NAME of exec -a NAME is then read as the command, and the
// command after it as its argument, in which a NAME=value counts too.
var shPrefixes = map[string]bool{
	"builtin": true, "command": true, "exec": true, "noglob": true, "nocorrect": true, "-": true, "time": true,
}

// fishReserved are fish's own words of that kind: "set -q X; or set -gx X v"
// sets X.
var fishReserved = map[string]bool{"and": true, "or": true, "not": true, "begin": true}

// fishSetsNothing reports whether the flag of fish's set makes it a query or
// an erasure: --query, --erase, or a q or e among short flags (-gq).
func fishSetsNothing(flag string) bool {
	if strings.HasPrefix(flag, "--") {
		return flag == "--query" || flag == "--erase"
	}
	return strings.ContainsAny(flag, "qe")
}

// envTakesValue reports whether the option s of env has its value in the next
// word: -u NAME, -C DIR, -S STRING, -a NAME (also at the end of a group, -iu)
// and their long forms.
func envTakesValue(s string) bool {
	switch s {
	case "--unset", "--chdir", "--split-string", "--argv0":
		return true
	}
	switch strings.TrimLeft(s, "-i0v") {
	case "u", "C", "S", "a":
		return !strings.HasPrefix(s, "--")
	}
	return false
}

// srcWord is the path word of a "." or "source" command: its text with
// quotes removed and expansions kept as written, and whether it holds an
// expansion (a word without one is a literal path, "$" and all; a process
// substitution, <(cmd), is one, so no file stands for it). A command
// in a function body is read like any other: the function may be called by
// the login.
type srcWord struct {
	lit string
	exp bool
}

// forList is what a for loop's variable takes: the words of its list, or,
// when there is no list ("for x; do", the positional parameters), none it
// can name (ok false).
type forList struct {
	words []srcWord
	ok    bool
}

// shReading is the shell a file that is not fish's is read as, where shells
// differ on a redirection (see parseShell).
type shReading int

const (
	likeBash shReading = iota
	likeDash
	likeZsh // and csh
)

// parseShell reads a shell profile as a token stream (quotes may span
// lines; comments start at a word; a here-document is looked through for
// assigning expansions only, see bodies). It keeps the names of the
// assignments at the start of a command (NAME=value cmd ... included), the
// names that export, declare, typeset, readonly and env set, the first
// argument of setenv (csh) and, in a fish file, of set (not of a query or an
// erasure, set -q and set -e, which set nothing), and the names an assigning
// expansion sets (${NAME:=...}, wherever it is expanded). A value is not read
// for names otherwise. A word of shPrefixes ("builtin", "command", "exec" ...)
// is passed over with its flags, and the command after it is read as if it
// stood alone; "command -v" and "command -V" run none.
//
// An argument NAME=value of any other command counts as well, whatever the
// command is, also one named by an expansion: it may set the variable
// (integer NAME=v) or run a command that does (nohup env NAME=v cmd). So an
// echo NAME=v is a hit. A name the check cannot know is passed over there,
// since echo "$a=$b" is common in clean files. An alias defines no variable,
// and the words of sh's set, of a for list and after a sourced path are
// parameters or values.
//
// A function body (NAME() { ... }, function NAME { ... }) is followed by
// its braces: local, declare and typeset in it declare the function's own
// variables, not the login environment's, and are passed over unless a
// flag makes them global or exported (-g, -x, -gx: bash's declare -gx
// sets the login's variable, and an exported one reaches every program the
// function starts); then each name they assign is kept. readonly in a
// function sets a global, so each name it assigns is kept too. A local
// outside a function (an error in bash) is passed over. An unclosed quote or
// substitution, or a here-document that never ends, is syntax the check
// cannot parse.
//
// Where a written name would be kept, a name the check cannot know (see
// shWord.name) is syntax it cannot parse too: one that export, setenv, fish's
// set, env (before a '=' and the command it runs) or a declaration sets, the last in a function only
// when it is global or exported. A declare outside a function needs no -x for
// it, since a written declare NAME=v is kept without one. After the options
// -f, -F and -p, which show something or name a function, a word with no '='
// is passed over; but bash ignores the -p of readonly and export when a name
// follows, and sets the name. A word that may be any option (see
// mayBeOption) of set, or of a declaration in a function, is such syntax as
// well, but not local's: what that sets ends with the function, and packaged
// completion functions use local "$1" "$2".
//
// A command that changes what a glob matches (shopt, setopt, unsetopt and
// set -o or +o with an option of changesGlob), or may, because the option it
// names is an expansion, is syntax the check cannot parse too, and so are an
// eval with an argument and a setting of ZDOTDIR or GLOBIGNORE (see add).
//
// The value given to PATH (PATH=..., PATH+=..., export PATH=..., csh's
// setenv PATH ...) is returned split into its elements (paths, see
// addPath). A function that adds its positional parameter to PATH (as
// /etc/profile's append_path does) is recorded in funcs, which holds such
// functions across files, and the argument of a call of one is an
// element too.
//
// The path word of every "." and "source" command is returned (sourced),
// to be resolved by the caller (see Checker.sourcePaths), also when the
// command is in a function body; a word that is exactly the
// variable of an earlier "for NAME in WORDS" loop stands for each of those
// words (". "$profile"" in a loop over /etc/profile.d/*.sh). In a fish file
// a source with no such word is syntax the check cannot parse. The value
// given to XDG_CONFIG_HOME is returned too (xdg, see addXDG).
//
// A [[ ... ]] conditional is one expression up to its closing ]]: a
// parenthesis or operator in it (a regular expression's) does not start a
// command. One may follow it at once (zsh's "if [[ ... ]] cmd"), and so may
// the } of a function's body.
//
// Shells differ on some redirections, and as says which one's reading is asked
// for:
//   - a word behind the ! of a >!, >>!, >&!, &>!, &>>! or <>! with no space in
//     it is the target for zsh and csh (but for <>!). For bash and dash the
//     target is a file named !, and the word is one of the command (dash refuses
//     >&!);
//   - >>|, >&|, &>|, >>&| and >>&! are operators of zsh's, the last of csh's too
//     (see clobber). dash reads &>| as a & and a >|, and bash and dash refuse
//     the others;
//   - &> and &>> send both outputs to a file for bash and zsh, and the command
//     goes on behind the target. For dash the & ends the command, and a > or >>
//     starts another one.
//
// The result says that the file, read as bash does, has one of these, of the last
// kind only with a word of the command behind the target: with none, as in
// "cmd &>/dev/null", the shells set the same. parseEnvFuncs then makes the file
// bad and has it read in each way.
//
// The parse is charged to the run's budget as it goes (see parseMeter):
// a profile whose source references or loop words do not fit, or whose
// expansions or brace groups nest deeper than maxNesting, stops the parse
// at once and ends the run with "incomplete budget".
func parseShell(r *envParse, data string, fish bool, funcs map[string]bool, m *parseMeter, as shReading) (differs bool) {
	if m == nil {
		m = &parseMeter{}
	}
	l := &shLexer{s: data, fish: fish, m: m, assigned: r.add}
	const (
		argNone = iota // words that set nothing
		argWord        // a command with no reading of its own: a NAME=value counts
		argExport
		argDeclare
		argIgnore
		argEnv
		argFirst
		argSource
		argFunc
		argForName
		argForIn
		argForList
		argSetenv
		argSetenvPath
		argSetenvXDG
		argPathCall
		argFuncDecl
		argEval    // eval: what it runs is not read
		argGlobOpt // shopt, setopt, unsetopt: an option that changes a glob
		argSetOpt  // set (not fish's): the same, an expansion bad only where an option or its name may stand (see setAt)
	)
	const (
		setOption = iota // the next word of set may be an option
		setName          // it is the name of the option an -o or +o sets
		setRest          // it is a positional parameter, and so are the ones after it
	)
	cmdPos, args, redirect, here, strip := true, argNone, false, false, false
	begun := false    // a word of the command is read, or a redirection, though cmdPos holds: no {, [[ or function behind it is a reserved word
	decl := ""        // the command of an argExport, argDeclare or argFuncDecl
	declFlag := false // a function's declaration is global or exported (argFuncDecl)
	declX := false    // a declaration has -x (argDeclare, argFuncDecl)
	declShow := false // it has an option that shows something or names a function
	optEnd := false   // its options are over
	valueEnd := -1    // where the last NAME=value of an export, or before a command, ends
	// parens is the stack of fish's open command substitutions: what is read
	// of the command around each, which goes on after it.
	type outer struct {
		cmdPos bool
		args   int
		value  bool // it is a part of a value, which may go on after it
	}
	var parens []outer
	force := -1        // where a ! after a redirection's operator may be a part of it
	banged := false    // the word before is that !
	both := false      // a &> is behind the command, or the part of it read
	envValue := false  // the next word is the value of an option of env (argEnv)
	setAt := setOption // what the next word of a set is (argSetOpt)
	prefix := ""       // the word of shPrefixes read before the command word
	// set records the name n a word assigns or exports, and the value it
	// gives PATH or XDG_CONFIG_HOME. In a fish file a "(" right after the word
	// goes on with what a command prints, which cannot be resolved.
	set := func(n string, w shWord, fn string) {
		r.add(n)
		if w.eq < 0 {
			return
		}
		if fish && l.i < len(l.s) && l.s[l.i] == '(' {
			switch n {
			case "PATH":
				r.paths = append(r.paths, srcWord{exp: true})
			case xdgName:
				r.xdg = append(r.xdg, unknownXDG)
				return
			}
		}
		v := w.lit[w.eq+1:]
		switch {
		case n == "PATH":
			r.addPath(v, w.exp, fn, funcs)
		case n == xdgName && strings.HasSuffix(w.lit[:w.eq], "+"):
			r.xdg = append(r.xdg, unknownXDG)
		case n == xdgName:
			r.addXDG(v, w.exp)
		}
	}
	// Function bodies: braces is the stack of open { } groups, each the
	// function's name for a function's body and "" otherwise; hdr follows
	// NAME ( ) (1 after NAME, 2 after its "("), and pending says the next {
	// opens the body of the function name.
	var braces []string
	hdr, pending, name := 0, false, ""
	fn := func() string {
		for i := len(braces) - 1; i >= 0; i-- {
			if braces[i] != "" {
				return braces[i]
			}
		}
		return ""
	}
	loops := map[string]forList{}
	var forVar string
	var forWords []srcWord
	endFor := func(ok bool) {
		if args == argForIn || args == argForList {
			loops[forVar] = forList{words: forWords, ok: ok && args == argForList}
		}
	}
loop:
	for n := 1; ; n++ {
		if !m.tick(n) {
			break loop
		}
		op, w, eof := l.next()
		if l.dropped && args == argSource && !redirect {
			r.bad = true // for dash it is the file: . 10>x
		}
		if fish && args == argSource && (eof || (op != "" && !strings.ContainsAny(op, "<>"))) {
			// A source that names no file reads its input (cmd | source).
			// Only in fish: elsewhere "source)" is a pattern of a case.
			r.bad, args = true, argNone
		}
		if eof || m.over {
			r.bad = r.bad || len(parens) > 0 // a command substitution never ended
			break loop
		}
		if l.cond {
			// Inside [[ ... ]]: its operators, parentheses and words are
			// one conditional expression, up to the closing ]]. A
			// newline, ';' or '&' (which cannot be in one) ends it too,
			// and is read as usual.
			if op == "" && !w.exp && w.lit == "]]" {
				l.cond, cmdPos, args = false, true, argNone
				continue
			}
			if op != "\n" && op != ";" && op != "&" {
				continue
			}
			l.cond = false
		}
		if op == "&>" && as == likeDash && !fish {
			op = "&"
			l.i-- // the > is read next
		}
		if op != "" {
			banged = false // the ! of >! was the file's name
			if !strings.ContainsAny(op, "<>") {
				prefix, both, begun = "", false, false // any operator but a redirection ends the command
				// csh's >>& is a > and a &, and so is the | of zsh's >>|
				// where it is not read as zsh does.
				if op != "&" && (op != "|" || fish) {
					redirect = false
				}
			}
			switch op {
			case "<<", "<<-":
				here, strip = true, op == "<<-"
			case "<", ">", ">>", "<&", ">&", "<>", ">|", "&>", "<<<":
				redirect, force = true, -1
				both = both || op == "&>" && !fish
				if !fish && (op[len(op)-1] == '>' || op == ">&") {
					force = l.i
					if end := l.clobber(); end >= 0 {
						differs = true
						if as == likeZsh {
							l.i, force = end, -1
						}
					}
				}
			case "(":
				if hdr == 1 && !fish { // fish has no NAME ( )
					hdr = 2
					continue
				}
				hdr, pending = 0, false
				endFor(false)
				if fish {
					// A command substitution: what it prints is a word, or a
					// part of one.
					after, value := args, l.i-1 == valueEnd
					switch args {
					case argFirst, argSetenv, argEval:
						r.bad = true // it gives the name, or what is run
						after = argNone
					case argExport:
						r.bad = r.bad || !value // it gives the name
					case argForName, argForIn, argForList:
						after = argNone // endFor gave the loop up
					}
					if !m.nest(len(parens) + 1) {
						break loop
					}
					parens = append(parens, outer{cmdPos, after, value})
					redirect = false // it is the target of the one before it
				}
				cmdPos, args = true, argNone
			case ")":
				if hdr == 2 {
					hdr, pending = 0, true
					continue
				}
				hdr, pending = 0, false
				endFor(false)
				cmdPos, args = true, argNone
				if n := len(parens); n > 0 {
					cmdPos, args = parens[n-1].cmdPos, parens[n-1].args
					if parens[n-1].value {
						valueEnd = l.i
					}
					parens = parens[:n-1]
				}
			case "\n":
				hdr = 0
				endFor(true)
				cmdPos, args = true, argNone
			default:
				hdr, pending = 0, false
				endFor(true)
				cmdPos, args = true, argNone
			}
			continue
		}
		hdr = 0
		target := banged && as == likeZsh
		differs, banged = differs || banged, false
		if both && !target && !here && !redirect && (w.lit != "}" || w.quoted) {
			differs = true
		}
		switch {
		case target:
			continue // the file of zsh's and csh's >!
		case here:
			l.heredocs = append(l.heredocs, heredoc{delim: w.lit, strip: strip, quoted: w.quoted})
			here, begun = false, true
			continue
		case redirect:
			redirect, begun = false, true
			banged = force >= 0 && strings.ReplaceAll(l.s[force:l.i], "\\\n", "") == "!"
			continue
		case !w.exp && !w.quoted && w.lit == "{" && (cmdPos || pending || args != argExport && args != argDeclare && args != argFuncDecl && args != argEnv && (args != argEval || l.lineEnds())):
			// Where it opens no group, zsh may still take it for one (function a
			// b {): what is behind it is read as a command all the same. An eval
			// of a { alone runs nothing, of a { and more what that says.
			begun = !pending && (!cmdPos || begun)
			if !begun {
				f := ""
				if pending {
					f = name
				}
				if !m.nest(len(braces) + 1) {
					break loop
				}
				braces = append(braces, f)
			}
			pending = false
			cmdPos, args = true, argNone
			continue
		case !w.exp && w.lit == "}":
			if cmdPos && len(braces) > 0 {
				braces = braces[:len(braces)-1]
			}
			begun = begun || !cmdPos
			pending = false
			cmdPos, args = true, argNone
			continue
		}
		pending = false
		if fish && w.at == valueEnd {
			valueEnd = l.i // the rest of A=x(cmd)y
			continue
		}
		if cmdPos {
			if w.assign != "" {
				set(w.assign, w, fn())
				valueEnd, begun = l.i, true
				continue
			}
			if w.exp && w.expAt == 0 && (strings.HasPrefix(w.lit, "<(") || strings.HasPrefix(w.lit, ">(")) {
				// An empty one is no word for bash, and the next is the command.
				r.bad, begun = true, true
				continue
			}
			if !w.exp && (shReserved[w.lit] || (fish && fishReserved[w.lit])) {
				begun = begun || w.quoted
				continue
			}
			if !w.exp && !w.quoted && !begun && w.lit == "[[" {
				l.cond = true
				continue
			}
			if n, known := w.name(); known && w.eq >= 0 && validName(n) {
				if element(data[w.at:l.i], n) {
					set(n, w, fn()) // NAME[0]=value, before a command too
					begun = true
					continue
				}
				r.add(n) // 'NAME=value' is the command's name
			}
			cmdPos, args = false, argWord
			decl, declFlag, declX, declShow, optEnd = w.lit, false, false, false, false
			setAt = setOption
			if w.exp {
				continue
			}
			if prefix != "" && strings.HasPrefix(w.lit, "-") {
				// The command word is still to come, but for command -v and
				// -V, which only look one up. Behind one -p of time it may be
				// a reserved word.
				begun = begun || w.quoted || prefix != "time" || w.lit != "-p"
				if prefix == "time" {
					prefix = "time -p"
				}
				cmdPos = prefix != "command" || !strings.ContainsAny(w.lit, "vV")
				if !cmdPos {
					args = argNone
				}
				continue
			}
			hdr, name = 1, w.lit // NAME of NAME ( ) { ... }, when "(" follows
			if shPrefixes[w.lit] {
				prefix, cmdPos = w.lit, true
				begun = begun || w.quoted || w.lit != "time"
				continue
			}
			prefix = ""
			reserved := !begun && !w.quoted
			begun = false
			if funcs[w.lit] {
				args = argPathCall
			}
			switch w.lit {
			case "export":
				args = argExport
			case "declare", "typeset":
				args = argDeclare
				if fn() != "" {
					args = argFuncDecl
				}
			case "readonly":
				args = argDeclare
				if fn() != "" {
					args, declFlag = argFuncDecl, true
				}
			case "local":
				args = argIgnore
				if fn() != "" {
					args = argFuncDecl
				}
			case "env":
				args, envValue = argEnv, false
			case "setenv":
				args = argSetenv
			case "set":
				args = argSetOpt
				if fish {
					args = argFirst
				}
			case "eval":
				args = argEval
			case "shopt", "setopt", "unsetopt":
				args = argGlobOpt
			case ".", "source":
				args = argSource
			case "function":
				if reserved {
					args = argFunc
				}
			case "for":
				args = argForName
			case "alias":
				args = argNone
			}
			continue
		}
		switch args {
		case argWord:
			if !w.exp && !w.quoted && w.lit == "]]" {
				// zsh knows a [[ behind a redirection: if >x [[ a ]] cmd.
				cmdPos, begun = true, true
				continue
			}
			if n, known := w.name(); known && w.eq >= 0 {
				r.add(n)
			}
		case argExport, argDeclare, argFuncDecl:
			if !w.exp && (strings.HasPrefix(w.lit, "-") || strings.HasPrefix(w.lit, "+")) {
				// +x takes a flag away: only a - gives one.
				if w.lit[0] == '-' {
					declX = declX || strings.Contains(w.lit, "x")
					declFlag = declFlag || strings.ContainsAny(w.lit, "gx")
				}
				if w.lit[0] == '-' && !optEnd {
					switch decl {
					case "declare", "typeset":
						declShow = declShow || strings.ContainsAny(w.lit, "fFp")
					case "readonly":
						declShow = declShow || strings.ContainsAny(w.lit, "fF")
					}
				}
				optEnd = optEnd || w.lit == "--"
				continue
			}
			option := !optEnd && w.mayBeOption()
			optEnd = !option
			shows := declShow && !declX && w.eq < 0
			n, known := w.name()
			inFunc := args == argFuncDecl
			switch {
			case shows:
			case known && (!inFunc || (declFlag && w.eq >= 0)):
				set(n, w, fn())
			case !known && (!inFunc || declFlag), option && w.eq < 0 && decl != "local":
				r.bad = true
			}
			if w.eq >= 0 {
				valueEnd = l.i
			}
		case argEnv:
			if w.eq < 0 {
				// The first word that is no option and no value of one is the
				// command env runs. An expansion may be anything.
				if strings.HasPrefix(w.lit, "-") {
					envValue = envTakesValue(w.lit)
				} else if envValue {
					envValue = false
				} else if !w.exp {
					args = argWord
				}
				continue
			}
			envValue = false
			if n, known := w.name(); known {
				r.add(n)
			} else {
				r.bad = true
			}
		case argFirst, argSetenv:
			if !w.exp && strings.HasPrefix(w.lit, "-") {
				if args == argFirst && fishSetsNothing(w.lit) {
					args = argNone
				}
				continue
			}
			if n, known := w.name(); known {
				r.add(n)
			} else {
				r.bad = true
			}
			if fish && l.i < len(l.s) && l.s[l.i] == '(' {
				r.bad = true // the name goes on with what a command prints
			}
			if args == argSetenv && !w.exp && w.lit == "PATH" {
				args = argSetenvPath
				continue
			}
			if args == argSetenv && !w.exp && w.lit == xdgName {
				args = argSetenvXDG
				continue
			}
			if args == argFirst && !w.exp && w.lit == xdgName {
				r.xdg = append(r.xdg, unknownXDG) // fish's set: its value is not read
			}
			args = argNone
		case argSetenvPath:
			r.addPath(w.lit, w.exp, fn(), funcs)
			args = argNone
		case argSetenvXDG:
			r.addXDG(w.lit, w.exp)
			args = argNone
		case argPathCall:
			r.addPath(w.lit, w.exp, fn(), funcs)
			args = argNone
		case argEval:
			r.bad = true // a command the check does not read, which can set anything
			args = argNone
		case argGlobOpt, argSetOpt:
			option := setAt == setOption && w.mayBeOption()
			if (w.exp && (args == argGlobOpt || setAt == setName)) || option || changesGlob(w.lit) {
				r.bad = true
			}
			// Where a set is in its words: its options come first, up to a
			// "--" or a word that is none.
			flag := !w.exp && len(w.lit) > 1 && (w.lit[0] == '-' || w.lit[0] == '+')
			switch {
			case setAt == setRest || w.lit == "--":
				setAt = setRest
			case flag && strings.Contains(w.lit, "o"):
				setAt = setName
			case flag || option || setAt == setName:
				setAt = setOption
			default:
				setAt = setRest
			}
		case argSource:
			// A '(' right after the word is a glob qualifier (zsh) or an
			// extended pattern (bash): the check matches neither.
			if l.i < len(l.s) && l.s[l.i] == '(' {
				r.bad = true
			}
			if n, ok := plainRef(w); ok {
				if fl, found := loops[n]; found && fl.ok {
					if !m.charge(wordsCost(fl.words)) {
						break loop
					}
					r.sourced = append(r.sourced, fl.words...)
					args = argNone
					continue
				}
			}
			if !m.charge(int64(len(w.lit)) + 48) {
				break loop
			}
			r.sourced = append(r.sourced, srcWord{lit: w.lit, exp: w.exp})
			args = argNone
		case argFunc:
			// function NAME [()] { ... }
			hdr, pending, name, args = 1, true, w.lit, argNone
		case argForName:
			forVar, forWords, args = w.lit, nil, argNone
			if !w.exp && validName(w.lit) {
				args = argForIn
			}
		case argForIn:
			if !w.exp && w.lit == "in" {
				args = argForList
				continue
			}
			endFor(false)
			args = argNone
		case argForList:
			if !m.charge(int64(len(w.lit)) + 48) {
				break loop
			}
			forWords = append(forWords, srcWord{lit: w.lit, exp: w.exp})
		}
	}
	if l.bad || (m.over && m.b == nil) {
		r.bad = true
	}
	return differs
}

// changesGlob reports whether the shell option named by s (a word of shopt,
// setopt, unsetopt or set -o: bash's case is exact, zsh's ignores case and
// underscores) changes what a glob matches: dotglob, globdots, extglob,
// extendedglob, nocaseglob and the like. Only an option that changes what
// happens when nothing matches (nullglob, failglob) does not.
func changesGlob(s string) bool {
	n := strings.ToLower(strings.ReplaceAll(s, "_", ""))
	return strings.Contains(n, "glob") && !strings.Contains(n, "nullglob") && !strings.Contains(n, "failglob")
}

// plainRef returns NAME when the word is exactly $NAME or ${NAME}.
func plainRef(w shWord) (string, bool) {
	if !w.exp || w.expAt != 0 {
		return "", false
	}
	s := w.lit
	switch {
	case strings.HasPrefix(s, "${") && strings.HasSuffix(s, "}"):
		s = s[2 : len(s)-1]
	case strings.HasPrefix(s, "$"):
		s = s[1:]
	default:
		return "", false
	}
	return s, validName(s)
}
