package switcher

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"

	"ataniq/internal/authorityhost/noaicheck"
)

// The unit environment check.
//
// A release's service unit may take part of its command line from the
// environment: ExecStart=... $SEAT_GATE_ARGS, with the variable set by an
// Environment= line or by a file named by EnvironmentFile=. systemd expands
// a variable nothing sets to the empty word and starts the program all the
// same, so a host whose environment file predates the unit (the unit asks
// for SEAT_GATE_ARGS, the file still holds SEAT_GATE) fails only when the
// program exits with a usage error, after the switch stopped the services. A
// unit whose required environment file does not exist is not started at all.
// The check reads the new release's units and the files they name, as the
// switch will leave them on the host (see hostView), before anything is
// stopped, and refuses the switch for a variable nothing sets and for a
// required environment file that does not exist. After a package
// step, which may have changed those files, it runs again before a link moves:
// a refusal there comes with the decision services stopped and decisions
// inhibited (see checkUnitEnv).
//
// Which variable is "set":
//
//   - A variable the unit's Environment= lines, PassEnvironment= names or
//     EnvironmentFile= files give a non-empty value is set. Files are read
//     in order and a later setting overrides an earlier one; a file's
//     setting overrides Environment=, which overrides PassEnvironment=, as
//     systemd does. An empty Environment= line drops what the Environment=
//     lines before it gave and an empty PassEnvironment= line what the
//     PassEnvironment= lines gave; neither touches the other's list.
//   - A variable given an empty value (NAME= or NAME="") is defined but
//     empty. A required variable that is empty is refused, as one that is
//     missing is: the program would get nothing, as it would without the
//     line. A variable the unit declares optional may be empty and may be
//     missing, since systemd expands both to nothing.
//   - A unit declares a variable optional with a comment line of its
//     own, which systemd ignores:
//
//     # ah-switch-optional-env: NAME [NAME ...]
//
//   - The environment of the manager (DefaultEnvironment= of system.conf
//     and its drop-ins, systemctl set-environment) is not read: it is state
//     of the running manager, not a file the check could see before the
//     switch. A variable only it gives is refused, and the refusal says the
//     manager's environment was not read.
//   - The variables systemd itself sets for a service ($MAINPID, $HOME and
//     the like, see systemdVariables) need no source.
//   - An EnvironmentFile= whose path begins with "-" is optional: when it is
//     missing, or cannot be resolved or read for any reason (a folder, a
//     relative path, a link that leaves the root, a permission), it sets
//     nothing and is not itself refused, as systemd ignores it.
//   - A required file that does not exist, or a required glob that matches
//     no file, is refused by itself, also in a unit whose command lines refer
//     to no variable: systemd would not start the unit. It sets nothing, so
//     the check names it among the reasons of a variable nothing sets too.
//   - A required file that exists but cannot be read is refused by itself
//     too. The variables of that unit are judged once it can be read; the
//     other units are judged all the same.
//   - The path of a required file must be absolute. A relative one is
//     refused by itself, and nothing is looked for.
//   - A file the check cannot resolve (a specifier other than %%, or a glob
//     that path.Match does not read as systemd does, see oddGlob) cannot
//     be read, and the check says so. The file may set any variable that is
//     missing or empty before it, so none of those is refused; one that a
//     file read after it sets empty is. Of a required file the check says so
//     in every unit.
//
// The check reads names and whether a value is empty; it never prints or
// keeps a value. The drop-ins read are those of every folder of the host that
// systemd reads for the unit (see hostDropinDirs). systemd does not look beside
// the target of a unit's link, so a drop-in the release ships counts only as the
// drop-in of the host whose link leads to it. One that no link leads to is
// neither applied nor refused; the check names it among the reasons when it
// would set a variable that is missing or empty. Host paths are resolved below the switch's root, so
// in the test mode of --root the files are those of the sandbox root.

// OptionalEnvComment is the key of the comment line with which a unit
// declares variables it takes optionally.
const OptionalEnvComment = "ah-switch-optional-env:"

// maxEnvSource bounds a unit file, drop-in or environment file read by the
// check.
const maxEnvSource = 1 << 20

// maxEnvProblems bounds the problems one refusal lists.
const maxEnvProblems = 6

// execKeys are the unit keys whose command lines the check reads.
var execKeys = map[string]bool{
	"ExecCondition": true, "ExecStartPre": true, "ExecStart": true, "ExecStartPost": true,
	"ExecReload": true, "ExecStop": true, "ExecStopPost": true,
}

// systemdVariables are the names systemd sets itself for a service's
// commands, or documents for them (systemd.exec(5), systemd.service(5)).
var systemdVariables = map[string]bool{
	"HOME": true, "USER": true, "LOGNAME": true, "SHELL": true, "PATH": true,
	"LANG": true, "TERM": true, "XDG_RUNTIME_DIR": true, "INVOCATION_ID": true,
	"MAINPID": true, "MANAGERPID": true, "NOTIFY_SOCKET": true, "PIDFILE": true,
	"LISTEN_PID": true, "LISTEN_FDS": true, "LISTEN_FDNAMES": true, "LISTEN_PIDFDID": true,
	"WATCHDOG_PID": true, "WATCHDOG_USEC": true, "REMOTE_ADDR": true, "REMOTE_PORT": true,
	"FDSTORE": true, "JOURNAL_STREAM": true, "SYSTEMD_EXEC_PID": true,
	"EXIT_CODE": true, "EXIT_STATUS": true, "SERVICE_RESULT": true,
	"RUNTIME_DIRECTORY": true, "STATE_DIRECTORY": true, "CACHE_DIRECTORY": true,
	"LOGS_DIRECTORY": true, "CONFIGURATION_DIRECTORY": true, "CREDENTIALS_DIRECTORY": true,
	"DEBUG_INVOCATION": true, "TRIGGER_UNIT": true, "TRIGGER_PATH": true, "TRIGGER_TIMER_REALTIME_USEC": true,
	"TRIGGER_TIMER_MONOTONIC_USEC": true, "MEMORY_PRESSURE_WATCH": true, "MEMORY_PRESSURE_WRITE": true,
}

func systemdVariable(name string) bool {
	return systemdVariables[name] || strings.HasPrefix(name, "MONITOR_")
}

// envName reports whether s is a variable name: letters, digits and
// underscores, not starting with a digit.
func envName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '_' || c|0x20 >= 'a' && c|0x20 <= 'z':
		case c >= '0' && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// envRefs returns the variables an Exec line refers to, as systemd expands
// them (replace_env_argv in its env-util.c):
//
//   - The line is split into words first, quotes removed.
//   - A word that is exactly $NAME is replaced by the variable; $NAME inside
//     a longer word (--opt=$NAME) is not expanded, and neither is anything
//     in a word that begins with $ but not $$ or ${.
//   - ${NAME} is expanded anywhere in any other word, and $$ is a literal
//     dollar sign.
//   - A line whose executable carries the prefix ":" is not expanded at all.
//
// A command run through a shell (sh -c 'exec app $A') is one word of the
// line: the shell expands what is in it, with its own defaults, so it is not
// counted.
func envRefs(line string) []string {
	rest := strings.TrimLeft(line, " \t")
	for len(rest) > 0 && strings.IndexByte("@-:+!", rest[0]) >= 0 {
		if rest[0] == ':' {
			return nil
		}
		rest = rest[1:]
	}
	var names []string
	for _, w := range splitWords(rest) {
		names = append(names, wordRefs(w)...)
	}
	return names
}

// wordRefs returns the variables one word of an Exec line refers to.
func wordRefs(w string) []string {
	if len(w) > 1 && w[0] == '$' && w[1] != '{' && w[1] != '$' {
		if envName(w[1:]) {
			return []string{w[1:]}
		}
		return nil
	}
	var names []string
	for i := 0; i < len(w); i++ {
		if w[i] != '$' {
			continue
		}
		i++
		if i >= len(w) {
			break
		}
		switch w[i] {
		case '$':
		case '{':
			end := strings.IndexByte(w[i:], '}')
			if end < 0 {
				return names
			}
			if n := w[i+1 : i+end]; envName(n) {
				names = append(names, n)
			}
			i += end
		}
	}
	return names
}

// splitWords splits a value into words as systemd does: blanks separate
// words, quotes quote, a backslash escapes the next byte. An unclosed quote
// ends the word at the end of the value.
func splitWords(v string) []string {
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
			i = j
		default:
			in = true
			w.WriteByte(c)
		}
	}
	if in {
		words = append(words, w.String())
	}
	return words
}

// envAssign is one assignment of an environment source: the variable and
// whether its value is empty. Values are never kept.
type envAssign struct {
	name  string
	empty bool
}

// parseEnvFileAssigns reads the assignments of an environment file as
// systemd does: blank lines and lines starting with # or ; are skipped, a
// line is NAME=VALUE, the value may be quoted (across lines) when the quote
// stands at its start or right after a closing quote (a quote further in is
// a plain byte) and a backslash escapes the next byte or joins the next line. A line of another form is
// ignored.
func parseEnvFileAssigns(data string) []envAssign {
	var out []envAssign
	i := 0
	for i < len(data) {
		for i < len(data) && strings.IndexByte(" \t\r\n", data[i]) >= 0 {
			i++
		}
		if i >= len(data) {
			break
		}
		if data[i] == '#' || data[i] == ';' {
			i = skipLine(data, i)
			continue
		}
		j := i
		for j < len(data) && (envName(data[j:j+1]) || data[j] >= '0' && data[j] <= '9') {
			j++
		}
		name := data[i:j]
		k := j
		for k < len(data) && (data[k] == ' ' || data[k] == '\t') {
			k++
		}
		if !envName(name) || k >= len(data) || data[k] != '=' {
			i = skipLine(data, i)
			continue
		}
		i = k + 1
		var v strings.Builder
		quoted := false
		// A quote opens only where systemd's parser is before a value
		// (PRE_VALUE: at the start, and after a closing quote); anywhere else
		// in the value it is an ordinary byte, so NOTE=owner's host does not
		// swallow the lines below it.
		atStart := true
	value:
		for i < len(data) {
			switch c := data[i]; {
			case c == '\n':
				break value
			case atStart && (c == ' ' || c == '\t' || c == '\r'):
				i++
			case c == '\\':
				atStart = false
				if i+1 < len(data) && data[i+1] != '\n' {
					v.WriteByte(data[i+1])
				}
				i += 2
			case atStart && (c == '"' || c == '\''):
				quoted = true
				i++
				for i < len(data) && data[i] != c {
					if data[i] == '\\' && c == '"' && i+1 < len(data) {
						i++
					}
					v.WriteByte(data[i])
					i++
				}
				i++
				atStart = true
			default:
				atStart = false
				v.WriteByte(c)
				i++
			}
		}
		val := v.String()
		out = append(out, envAssign{name: name, empty: val == "" || !quoted && strings.TrimSpace(val) == ""})
	}
	return out
}

func skipLine(data string, i int) int {
	if j := strings.IndexByte(data[i:], '\n'); j >= 0 {
		return i + j + 1
	}
	return len(data)
}

// envOrigin is a file the check read or looked for, for a message.
type envOrigin struct {
	path string // as written: a path of the host, or one inside the release
	host bool
	// place is where a path of the host leads after the switch when that is
	// in BaseDir (see hostView.place), and empty otherwise.
	place string
	// link is the link of the host by which path leads there, path itself or
	// a folder on its way (see hostView.linkIn), and linkTo where it leads.
	link, linkTo string
	// shipped is set for a drop-in of the host that is, by a link, a drop-in
	// the release ships for the unit. The release means it to apply.
	shipped bool
}

// hostOrigin is the envOrigin of the path p of the host.
func (v *hostView) hostOrigin(p string) envOrigin {
	o := envOrigin{path: p, host: true}
	if path.IsAbs(p) {
		o.place = v.place(p)
	}
	if o.place != "" {
		o.link = v.linkIn(p)
		o.linkTo = v.place(o.link)
	}
	return o
}

// inRelease reports whether o is no file for the owner to change: a file of
// the release, or one of the host that leads into BaseDir.
func (o envOrigin) inRelease() bool { return !o.host || o.place != "" }

// String names o in a message: a file of the release with those words, and one
// of the host that leads into BaseDir with the place it leads to. The live
// release may hold another file at that path today.
func (o envOrigin) String() string {
	switch {
	case !o.host:
		return q(o.path) + " of the release"
	case o.place != "" && o.place != o.path:
		return fmt.Sprintf("%s (after the switch %s)", q(o.path), q(o.place))
	}
	return q(o.path)
}

// removable reports whether o is a drop-in of the host that the owner may be
// told to change or remove.
func (o envOrigin) removable() bool { return o.host && !o.shipped }

// removal says what the owner does with the removable drop-in o. In a folder
// that is linked into BaseDir path is a file of the live release today, so the
// link is named and never what is behind it.
func (o envOrigin) removal() string {
	if o.place != "" {
		return fmt.Sprintf("remove the link that leads from %s to %s", q(o.link), q(o.linkTo))
	}
	return "change or remove " + q(o.path)
}

// readError is the text of err, an error of reading a file or folder of the
// host. Its path is quoted by itself: a long one never cuts the reason off.
func readError(err error) string {
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		return fmt.Sprintf("%s %s: %s", pe.Op, q(pe.Path), q(pe.Err.Error()))
	}
	return q(err.Error())
}

// envSource is where a variable was set, for a message.
type envSource struct {
	origin envOrigin
	empty  bool
	file   bool // by an environment file, which overrides every drop-in
}

// envDrop is an empty Environment=, PassEnvironment= or EnvironmentFile= line
// that dropped what came before it.
type envDrop struct {
	key    string
	origin envOrigin
}

// envFileRef is one EnvironmentFile= line.
type envFileRef struct {
	path     string
	optional bool
	origin   envOrigin // the unit file or drop-in of the line
}

// unitModel is what the check reads of one unit.
type unitModel struct {
	name     string
	env      map[string]envSource // Environment=
	pass     map[string]envSource // PassEnvironment=, a list of its own
	files    []envFileRef
	byKey    map[string][]string // Exec key -> its command lines
	optional map[string]bool
	// dropped is, for a variable an empty line took a value from and no later
	// line named again, that line; filesDropped is the last empty
	// EnvironmentFile= line that dropped a file. namedBy is the files with an
	// Environment= or PassEnvironment= line that names a variable.
	dropped      map[string]envDrop
	filesDropped *envDrop
	namedBy      map[string][]envOrigin
}

func newUnitModel(name string) *unitModel {
	return &unitModel{name: name, env: map[string]envSource{}, pass: map[string]envSource{}, byKey: map[string][]string{}, optional: map[string]bool{},
		dropped: map[string]envDrop{}, namedBy: map[string][]envOrigin{}}
}

// set records in list, which is u.env or u.pass, where the variable name was
// set.
func (u *unitModel) set(list map[string]envSource, name string, src envSource) {
	list[name] = src
	delete(u.dropped, name)
	u.namedBy[name] = append(u.namedBy[name], src.origin)
}

// drop empties list, which is u.env or u.pass, for the empty line by.
func (u *unitModel) drop(list map[string]envSource, by envDrop) {
	for name, src := range list {
		if !src.empty {
			u.dropped[name] = by
		}
	}
	clear(list)
}

// environment returns where each variable was set, in the order of systemd's
// environment: the names PassEnvironment= takes, then Environment=.
func (u *unitModel) environment() map[string]envSource {
	vars := maps.Clone(u.pass)
	maps.Copy(vars, u.env)
	return vars
}

// apply reads the text of the unit file or drop-in from origin into the
// model, in systemd's order: a later line overrides or, when empty, resets.
func (u *unitModel) apply(origin envOrigin, text string) {
	text = noaicheck.JoinUnitContinuations(text)
	section := ""
	for raw := range strings.Lines(text) {
		line := noaicheck.TrimUnitSpace(raw)
		switch {
		case line == "":
			continue
		case line[0] == '#' || line[0] == ';':
			if rest, ok := strings.CutPrefix(strings.TrimLeft(line[1:], " \t"), OptionalEnvComment); ok {
				for _, n := range strings.Fields(rest) {
					if envName(n) {
						u.optional[n] = true
					}
				}
			}
			continue
		case line[0] == '[':
			section = line
			continue
		}
		if section != "[Service]" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key, value = noaicheck.TrimUnitSpace(key), noaicheck.TrimUnitSpace(value)
		switch {
		case key == "Environment":
			if value == "" {
				u.drop(u.env, envDrop{key: key, origin: origin})
				continue
			}
			for _, w := range splitWords(value) {
				name, val, ok := strings.Cut(w, "=")
				if ok && envName(name) {
					u.set(u.env, name, envSource{origin: origin, empty: val == ""})
				}
			}
		case key == "PassEnvironment":
			// A list of its own: an empty line resets it alone, and an empty
			// Environment= does not reset it.
			if value == "" {
				u.drop(u.pass, envDrop{key: key, origin: origin})
				continue
			}
			for _, w := range splitWords(value) {
				if envName(w) {
					u.set(u.pass, w, envSource{origin: origin})
				}
			}
		case key == "EnvironmentFile":
			if value == "" {
				if len(u.files) > 0 {
					u.filesDropped = &envDrop{key: key, origin: origin}
				}
				u.files = nil
				continue
			}
			words := splitWords(value)
			if len(words) != 1 {
				continue
			}
			p, optional := words[0], false
			if rest, ok := strings.CutPrefix(p, "-"); ok {
				p, optional = rest, true
			}
			u.files = append(u.files, envFileRef{path: p, optional: optional, origin: origin})
		case execKeys[key]:
			if value == "" {
				u.byKey[key] = nil
				continue
			}
			u.byKey[key] = append(u.byKey[key], value)
		}
	}
}

// references returns the variables the Exec lines refer to, each with the
// first key that does, in name order.
func (u *unitModel) references() ([]string, map[string]string) {
	by := map[string]string{}
	keys := make([]string, 0, len(u.byKey))
	for k := range u.byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var names []string
	for _, k := range keys {
		for _, line := range u.byKey[k] {
			for _, n := range envRefs(line) {
				if _, seen := by[n]; !seen {
					by[n] = k
					names = append(names, n)
				}
			}
		}
	}
	sort.Strings(names)
	return names, by
}

// hostFile reads the regular file abs of the host, as the view v shows it, of
// at most maxEnvSource bytes. A link on the way is followed as systemd
// follows it (see resolveHost); a path that ends at /dev/null reads as an
// empty file.
func hostFile(v *hostView, abs string) ([]byte, error) {
	rel, err := resolveHost(v, abs)
	if err != nil {
		return nil, err
	}
	if rel == devNull {
		return nil, nil
	}
	f, err := v.open(rel, false)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxEnvSource+1))
	if err != nil {
		return nil, hostErr(rel, err)
	}
	if len(data) > maxEnvSource {
		return nil, errors.New("too large")
	}
	return data, nil
}

// expandPath resolves the specifier %% of an EnvironmentFile= path; any
// other specifier reports false.
func expandPath(p string) (string, bool) {
	if !strings.Contains(p, "%") {
		return p, true
	}
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		if p[i] != '%' {
			b.WriteByte(p[i])
			continue
		}
		if i+1 >= len(p) || p[i+1] != '%' {
			return p, false
		}
		b.WriteByte('%')
		i++
	}
	return b.String(), true
}

// oddBracket matches a bracket of a glob that path.Match does not read as
// glob(3) does: a negated one ([!a], which path.Match reads literally, and
// [^a]), and one with a class, a collating symbol or an equivalence class
// ([[:alpha:]], [[.a.]], [[=a=]]). It is the rule of the no-AI check, which
// reads the same lines in step 4 (oddBracket in noaicheck, private to it).
var oddBracket = regexp.MustCompile(`\[[!^:]|\[[^]]*\[[:.=]`)

// oddGlob reports whether a component of the path p is a glob that path.Match
// refuses, such as one with an unclosed "[", or may read otherwise than
// systemd (see oddBracket). What it names is not known then.
func oddGlob(p string) bool {
	return slices.ContainsFunc(strings.Split(path.Clean(p), "/"), func(c string) bool {
		if !strings.ContainsAny(c, "*?[") {
			return false
		}
		_, err := path.Match(c, "")
		return err != nil || oddBracket.MatchString(c)
	})
}

// dropinRoots are the folders of the host in which systemd looks for the
// units and drop-ins of the system manager, in the order of their priority:
// a drop-in of one hides one of the same name in a later one. (Folders
// systemd makes at run time, such as system.control and generator, are not
// read.)
var dropinRoots = []string{
	"etc/systemd/system", "run/systemd/system",
	"usr/local/lib/systemd/system", "usr/lib/systemd/system", "lib/systemd/system",
}

// hostDropinDirs returns the drop-in folders of the host that apply to
// the unit name, most specific first: NAME.d, then the prefix folders
// (ataniq-seat.service reads ataniq-.service.d, a-b-c.service reads
// a-b-.service.d and then a-.service.d), then the one of the whole type
// (service.d), each in every root of dropinRoots. systemd reads the
// files of all of them in the order of their names; a name found in an
// earlier folder here hides the same name in a later one.
func hostDropinDirs(name string) []string {
	suffix := path.Ext(name)
	base := strings.TrimSuffix(name, suffix)
	kinds := []string{name + ".d"}
	for i := len(base) - 1; i >= 0; i-- {
		if base[i] == '-' {
			kinds = append(kinds, base[:i+1]+suffix+".d")
		}
	}
	kinds = append(kinds, strings.TrimPrefix(suffix, ".")+".d")
	var dirs []string
	for _, k := range kinds {
		for _, root := range dropinRoots {
			dirs = append(dirs, path.Join(root, k))
		}
	}
	return dirs
}

// unitText is the text of a unit file or drop-in and where it was read.
type unitText struct {
	origin envOrigin
	text   string
}

// unlinkedDropin is a drop-in the release ships for a unit to which no drop-in
// of the host leads: systemd does not read it.
type unlinkedDropin struct {
	unitText
	why  string // why systemd does not read it, for a message
	link string // what to do so that it does; "" when no link would do
	// What read finds: the variables it sets, whether it names environment
	// files, and the variables that have a value once it is linked.
	sets       map[string]envSource
	namesFiles bool
	gives      map[string]bool
}

// read parses the drop-in d, once by itself and, when it gives a variable a
// value, once more as linked under its own name beside texts, the texts of the
// unit in systemd's order: a later drop-in may drop the variable again.
func (d *unlinkedDropin) read(texts []unitText) {
	own := newUnitModel("")
	own.apply(d.origin, d.text)
	d.sets, d.namesFiles, d.gives = own.environment(), len(own.files) > 0, map[string]bool{}
	valued := false
	for _, src := range d.sets {
		valued = valued || !src.empty
	}
	if !valued {
		return
	}
	name := path.Base(d.origin.path)
	at := slices.IndexFunc(texts, func(t unitText) bool { return t.origin.host && path.Base(t.origin.path) > name })
	if at < 0 {
		at = len(texts)
	}
	m := newUnitModel("")
	for _, t := range slices.Insert(slices.Clone(texts), at, d.unitText) {
		m.apply(t.origin, t.text)
	}
	linked := m.environment()
	for n := range d.sets {
		if src, set := linked[n]; set && !src.empty {
			d.gives[n] = true
		}
	}
}

// unitTexts returns the texts systemd reads for the unit name, in its order:
// the release's unit files, then the drop-ins of the host as the view v shows
// it, by file name. The release's own drop-ins are among them only where a link
// of the host leads to one; the others are returned in unlinked.
func (s *Switcher) unitTexts(rel *release, v *hostView, name string) (texts []unitText, unlinked []unlinkedDropin, err error) {
	var shipped []unitText // the release's drop-ins
	for _, p := range rel.unitFiles[name] {
		data, err := readFileIn(rel.root, p, maxEnvSource)
		if err != nil {
			return nil, nil, err
		}
		text := unitText{origin: envOrigin{path: p}, text: string(data)}
		if strings.HasSuffix(p, ".conf") {
			shipped = append(shipped, text)
			continue
		}
		texts = append(texts, text)
	}
	// The drop-ins of the host by file name: one of the same name in an
	// earlier folder hides the later ones.
	host := map[string]unitText{}
	// The first dangling link of each name (see checkDangling).
	dangling := map[string]envOrigin{}
	for _, dir := range hostDropinDirs(name) {
		// A folder that is not there holds no drop-in. One that cannot be
		// read may hold one that changes the unit.
		ents, err := listHostDir(v, dir)
		if err != nil {
			origin, remedy := v.hostOrigin(hostAbs(dir)), "correct or remove it"
			if origin.inRelease() {
				remedy = origin.removal()
			}
			return nil, nil, failf(CodeUnitEnv, "unit %s: drop-in folder %s cannot be read: %s; %s", q(name), origin, readError(err), remedy)
		}
		for _, e := range ents {
			if !strings.HasSuffix(e.name, ".conf") || e.typ.IsDir() {
				continue
			}
			if _, hidden := host[e.name]; hidden {
				continue
			}
			origin := v.hostOrigin(hostAbs(path.Join(dir, e.name)))
			data, err := hostFile(v, origin.path)
			if isDangling(e.typ, err) {
				if _, seen := dangling[e.name]; !seen {
					dangling[e.name] = origin
				}
				continue
			}
			if err != nil {
				return nil, nil, failf(CodeUnitEnv, "unit %s: drop-in %s cannot be read: %s", q(name), origin, readError(err))
			}
			origin.shipped = slices.ContainsFunc(shipped, func(d unitText) bool { return origin.place == v.shippedAt(d) })
			host[e.name] = unitText{origin: origin, text: string(data)}
		}
	}
	if err := checkDangling(name, dangling, host); err != nil {
		return nil, nil, err
	}
	for _, n := range slices.Sorted(maps.Keys(host)) {
		texts = append(texts, host[n])
	}
	for _, d := range shipped {
		if !slices.ContainsFunc(texts, func(t unitText) bool { return t.origin.place == v.shippedAt(d) }) {
			unlinked = append(unlinked, v.unlinked(name, d, host, dangling))
		}
	}
	return texts, unlinked, nil
}

// shippedAt returns the path of the host at which the file d of the release
// lies after the switch: the place of a link that leads to it.
func (v *hostView) shippedAt(d unitText) string { return hostAbs(path.Join(v.dir, d.origin.path)) }

// unlinked describes d, a drop-in the release ships for unit to which none of
// the drop-ins host of the host leads. links are the host's dangling links, by
// name; one in a folder of a prefix or of the type is not offered, since other
// units read it too. The owner makes no link in a folder that is one of the
// release.
func (v *hostView) unlinked(unit string, d unitText, host map[string]unitText, links map[string]envOrigin) unlinkedDropin {
	name := path.Base(d.origin.path)
	if h, ok := host[name]; ok {
		return unlinkedDropin{unitText: d, why: fmt.Sprintf("%s of the host has its name", h.origin)}
	}
	u := unlinkedDropin{unitText: d, why: "no link of the host leads to it, so systemd does not read it"}
	target := q(hostAbs(path.Join(BaseDir, "current", d.origin.path)))
	dir := hostAbs(path.Join(dropinRoots[0], unit+".d"))
	if l, ok := links[name]; ok && path.Base(path.Dir(l.path)) == unit+".d" {
		u.link = fmt.Sprintf("make the link %s lead to %s", q(l.path), target)
	} else if v.place(dir) == "" {
		u.link = fmt.Sprintf("link %s to %s", q(path.Join(dir, name)), target)
	}
	return u
}

// isDangling reports whether err, the error of reading a folder's entry of
// type typ, says that the entry is a link to nothing. A regular file that
// does not exist vanished after the folder was listed, and is no such link.
func isDangling(typ fs.FileMode, err error) bool {
	return typ&fs.ModeSymlink != 0 && errors.Is(err, fs.ErrNotExist)
}

// checkDangling refuses a drop-in link of the host to a target that does not
// exist, unless it cannot matter. links holds the first such link of each file
// name and host the drop-ins of the host. systemd may pass over the link and
// use the next drop-in of that name, or let the link hide it, and the switch
// cannot say which. Both readings give the same text when the host has no such
// drop-in or it is empty; only then is the link passed over. A drop-in of that
// name in the release does not matter: no link leads to it, so systemd reads
// it in neither case. A link that leads into BaseDir follows the same rule: the
// view shows that folder as the switch leaves it, so what is missing there is
// missing after the switch too.
func checkDangling(unit string, links map[string]envOrigin, host map[string]unitText) error {
	for _, n := range slices.Sorted(maps.Keys(links)) {
		if other := host[n]; other.text != "" {
			missing, remedy := "does not exist", "remove the link or restore its target"
			if links[n].inRelease() {
				missing, remedy = "does not exist after the switch", "remove the link"
			}
			return failf(CodeUnitEnv, "unit %s: the target of the drop-in link %s %s, and the switch cannot say which of the two systemd uses, the link or the drop-in %s of the host; %s", q(unit), links[n], missing, other.origin, remedy)
		}
	}
	return nil
}

// envProblems is what the check refuses, a line each. It holds the first max
// lines, all of them when max is 0, and counts the others in more: their text
// is never made.
type envProblems struct {
	max   int
	lines []string
	more  int
}

func (p *envProblems) add(line func() string) {
	if p.max > 0 && len(p.lines) >= p.max {
		p.more++
		return
	}
	p.lines = append(p.lines, line())
}

// unitEnvProblems reads every unit of rel and returns, per problem, a line
// naming the unit, the variable or the required file that does not exist or
// cannot be read, and what to correct; and the number of variables that were checked. notes are
// what could not be checked. No more than max problems get their line, and with
// 0 all do.
func (s *Switcher) unitEnvProblems(rel *release, max int) (problems envProblems, notes []string, checked int, err error) {
	problems.max = max
	v, err := newHostView(s.cfg.Root, rel)
	if err != nil {
		return envProblems{}, nil, 0, err
	}
	defer v.Close()
	for _, name := range rel.units {
		texts, unlinked, err := s.unitTexts(rel, v, name)
		if err != nil {
			return envProblems{}, nil, 0, err
		}
		u := newUnitModel(name)
		for _, t := range texts {
			u.apply(t.origin, t.text)
		}
		refs, key := u.references()
		vars := u.environment() // and then the files, which come last
		var look envLook
		dropinHint := "set it in a drop-in of the host or take a release that sets it"
		if v.linksDropins(name) {
			dropinHint = "take a release that sets it"
		}
		unresolved := false
		unread := false            // what a required file sets is not known
		named := map[string]bool{} // the required paths a problem names
		refuse := func(p string, line func() string) {
			if c := path.Clean(p); !named[c] {
				named[c] = true
				problems.add(func() string { return fmt.Sprintf("unit %s: %s", q(name), line()) })
			}
		}
		for _, ref := range u.files {
			if ref.optional && len(refs) == 0 {
				continue // nothing depends on it
			}
			p, ok := expandPath(ref.path)
			odd := "a specifier the switch does not resolve"
			if ok && path.IsAbs(p) && oddGlob(p) {
				ok, odd = false, "a pattern the switch does not read as systemd does"
			}
			if !ok {
				unresolved = true
				// It may give those a value; one read later has the last word.
				maps.DeleteFunc(vars, func(_ string, src envSource) bool { return src.empty })
				unchecked := "whether it exists and the variables it may set"
				if ref.optional {
					unchecked = "the variables it may set"
				}
				notes = append(notes, fmt.Sprintf("unit %s: EnvironmentFile= %s uses %s; %s are not checked", q(name), q(ref.path), odd, unchecked))
				continue
			}
			if !ref.optional && !path.IsAbs(p) {
				unread = true
				refuse(p, func() string {
					remedy := "take a release that names an absolute path"
					if v.owned(ref.origin) {
						remedy = "correct the line"
					}
					return fmt.Sprintf("%s, which EnvironmentFile= of %s names, is not absolute, and the path must be absolute: %s", q(p), ref.origin, remedy)
				})
				continue
			}
			files, err := globHost(v, p)
			if err != nil {
				// systemd ignores every error of a "-" file: it sets nothing.
				if ref.optional {
					look.optUnread = append(look.optUnread, v.hostOrigin(p))
					continue
				}
				unread = true
				refuse(p, func() string { return fmt.Sprintf("%s cannot be read: %s", v.hostOrigin(p), readError(err)) })
				continue
			}
			if len(files) == 0 {
				if ref.optional {
					look.optMissing = append(look.optMissing, v.hostOrigin(p))
					continue
				}
				look.missing = append(look.missing, v.hostOrigin(p))
				refuse(p, func() string { return missingFile(v, p, ref.origin) })
				continue
			}
			for _, f := range files {
				origin := v.hostOrigin(f)
				data, err := hostFile(v, f)
				if err != nil {
					if ref.optional {
						look.optUnread = append(look.optUnread, origin)
						continue
					}
					unread = true
					refuse(f, func() string { return fmt.Sprintf("%s cannot be read: %s", origin, readError(err)) })
					continue
				}
				look.read = append(look.read, origin)
				for _, a := range parseEnvFileAssigns(string(data)) {
					vars[a.name] = envSource{origin: origin, empty: a.empty, file: true}
				}
			}
		}
		if unread {
			continue // it may set or empty any of them
		}
		var lacking []string // the variables without a value
		for _, n := range refs {
			if systemdVariable(n) || u.optional[n] {
				continue
			}
			src, set := vars[n]
			if !set && unresolved {
				continue // the note says that it is not checked
			}
			checked++
			if src.empty || !set {
				lacking = append(lacking, n)
			}
		}
		if len(lacking) > 0 {
			for i := range unlinked {
				unlinked[i].read(texts)
			}
		}
		for _, n := range lacking {
			problems.add(func() string {
				refers := fmt.Sprintf("unit %s: %s refers to $%s, which ", q(name), key[n], n)
				src, set := vars[n]
				if !set {
					return refers + "nothing sets: " + whereLooked(n, u, texts, unlinked, look, dropinHint)
				}
				remedy := "give it a value"
				if src.origin.inRelease() {
					remedy = "take a release that gives it a value"
				}
				parts := []string{fmt.Sprintf("%s sets empty", src.origin)}
				link := ""
				for _, d := range unlinked {
					if src.file || !d.gives[n] {
						continue // its link would not help
					}
					parts = append(parts, fmt.Sprintf("%s sets it, but %s", d.origin, d.why))
					link = cmp.Or(link, d.link)
				}
				return refers + strings.Join(parts, ", and ") + "; " + cmp.Or(link, remedy)
			})
		}
	}
	return problems, notes, checked, nil
}

// missingFile says, for a message, that the path p, which a required
// EnvironmentFile= line of origin names, names no file of the host, and what to
// do. That depends on the place of p, for a glob on that of the folder before
// its first wildcard: the owner creates a file outside BaseDir only, another
// release can ship one that the new release lacks, and none brings a file
// elsewhere in BaseDir. A link outside BaseDir that leads there, and a line in
// a drop-in of the host that is in no release, are the owner's to correct.
func missingFile(v *hostView, p string, origin envOrigin) string {
	named, fault := path.Clean(p), "does not exist"
	if i := strings.IndexAny(named, "*?["); i >= 0 {
		named, fault = path.Dir(named[:i]+"*"), "matches no file"
	}
	at := v.hostOrigin(named)
	owned := v.owned(origin)
	var ways []string
	if at.place == "" {
		ways = append(ways, "create it")
		if owned {
			ways = append(ways, "take the line out of that drop-in")
		}
	} else {
		if !inBase(hostClean(at.link)) {
			ways = append(ways, "correct the link that leads there")
		}
		if strings.HasPrefix(at.place+"/", hostAbs(v.dir)+"/") {
			ways = append(ways, "take a release that ships it")
		}
		if owned {
			ways = append(ways, "correct the line")
		}
		if len(ways) == 0 {
			ways = append(ways, "take a release that names another path")
		}
	}
	return fmt.Sprintf("%s, which EnvironmentFile= of %s requires, %s, so systemd would not start the unit: %s", v.hostOrigin(p), origin, fault, strings.Join(ways, " or "))
}

// owned reports whether o is a drop-in of the host that lies in no release, so
// that its lines are the owner's to correct.
func (v *hostView) owned(o envOrigin) bool {
	return o.host && !strings.HasPrefix(o.place, hostAbs(path.Dir(v.dir))+"/")
}

// linksDropins reports whether a drop-in folder of the host for the unit name
// leads into BaseDir. A drop-in the owner adds there would be written into the
// live release.
func (v *hostView) linksDropins(name string) bool {
	return slices.ContainsFunc(hostDropinDirs(name), func(dir string) bool { return v.place(dir) != "" })
}

// envLook is the environment files the check looked for, for one unit.
type envLook struct {
	read       []envOrigin
	missing    []envOrigin // required files that do not exist
	optMissing []envOrigin
	optUnread  []envOrigin
}

// whereLooked says, for a message, why nothing sets the variable n and what
// to do: no Environment= line gives it or an empty one dropped it, each
// environment file the unit names either lacks its line or does not exist,
// and the manager's own environment is not read. A drop-in of the host that
// leads into BaseDir is named too, since the live release may hold one there
// that sets the variable, and so is a drop-in of the release that systemd does
// not read, when it sets the variable or names environment files. texts is what
// u was read from, unlinked those drop-ins (each after its read), and otherwise
// what to do when no file of the host is at fault.
func whereLooked(n string, u *unitModel, texts []unitText, unlinked []unlinkedDropin, look envLook, otherwise string) string {
	parts := []string{"no Environment= line of the unit gives it"}
	named := slices.Clone(u.namedBy[n])
	drop, dropped := u.dropped[n]
	if dropped {
		parts[0] = fmt.Sprintf("an empty %s= line of %s drops it", drop.key, drop.origin)
		named = append(named, drop.origin)
	}
	if d := u.filesDropped; d != nil {
		parts = append(parts, fmt.Sprintf("an empty %s= line of %s drops the files named before it", d.key, d.origin))
		named = append(named, d.origin)
	}
	for _, t := range texts {
		if o := t.origin; o.host && o.place != "" && !slices.Contains(named, o) {
			parts = append(parts, fmt.Sprintf("the drop-in %s does not set it", o))
		}
	}
	link := "" // the link that makes systemd read a drop-in that sets n
	for _, d := range unlinked {
		does := ""
		if _, sets := d.sets[n]; sets {
			does = "sets it"
		} else if d.namesFiles {
			does = "names environment files"
		} else {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s %s, but %s", d.origin, does, d.why))
		if link == "" && d.gives[n] {
			link = d.link
		}
	}
	for _, f := range look.read {
		parts = append(parts, fmt.Sprintf("%s has no %s line", f, n))
	}
	for _, f := range look.missing {
		parts = append(parts, fmt.Sprintf("%s, which the unit requires, does not exist", f))
	}
	for _, f := range look.optMissing {
		parts = append(parts, fmt.Sprintf("%s, which the unit reads if it exists, does not exist", f))
	}
	for _, f := range look.optUnread {
		parts = append(parts, fmt.Sprintf("%s, which the unit reads if it can, cannot be read", f))
	}
	// systemd's own environment is a source the check does not read: say so,
	// so that an owner who set the variable there knows where to look.
	parts = append(parts, "the environment of the manager (DefaultEnvironment=, systemctl set-environment) is not read")

	// The hint never sends the owner to a file of a release.
	lacks := slices.DeleteFunc(slices.Clone(look.read), envOrigin.inRelease)
	missing := slices.DeleteFunc(slices.Clone(look.missing), envOrigin.inRelease)
	hint := otherwise
	switch d := u.filesDropped; {
	case dropped && drop.origin.removable():
		hint = drop.origin.removal()
	case d != nil && len(u.files) == 0 && d.origin.removable():
		hint = d.origin.removal()
	case link != "":
		hint = link
	case len(lacks) > 0:
		hint = fmt.Sprintf("add %s=... to %s", n, lacks[len(lacks)-1])
	case len(missing) > 0:
		hint = fmt.Sprintf("create %s with the line %s=...", missing[0], n)
	}
	return strings.Join(parts, ", and ") + "; " + hint
}

func quoteAll(ss []string) string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = q(s)
	}
	return strings.Join(out, ", ")
}

// openHostDir opens the folder abs of the host (a path with or without its
// leading slash), following the links on the way as resolveHost does, and
// returns the path that gave too. What is no folder is ENOTDIR.
func openHostDir(v *hostView, abs string) (*os.File, string, error) {
	rel, err := resolveHost(v, abs)
	if err != nil {
		return nil, "", err
	}
	if rel == devNull {
		return nil, "", hostErr(rel, syscall.ENOTDIR)
	}
	f, err := v.open(rel, true)
	return f, rel, err
}

// globHost returns the files of the host an EnvironmentFile= path names: the
// file itself, or the regular files a glob matches. Every component of the
// path may hold a glob (* ? [), as systemd's does: a wildcard does not match
// a name that begins with a dot unless the pattern does. The caller has asked
// oddGlob, so that path.Match reads each of them. A missing file or
// folder is no file; a literal path that is a folder is an error.
func globHost(v *hostView, p string) ([]string, error) {
	if !path.IsAbs(p) {
		return nil, errors.New("not an absolute path")
	}
	cands := []string{"/"}
	globbed := false
	for _, c := range strings.Split(path.Clean(p), "/") {
		if c == "" {
			continue
		}
		if !strings.ContainsAny(c, "*?[") {
			for i := range cands {
				cands[i] = path.Join(cands[i], c)
			}
			continue
		}
		globbed = true
		var next []string
		for _, dir := range cands {
			ents, err := listHostDir(v, dir)
			if err != nil {
				return nil, err
			}
			for _, e := range ents {
				if strings.HasPrefix(e.name, ".") && !strings.HasPrefix(c, ".") {
					continue
				}
				if ok, _ := path.Match(c, e.name); ok {
					next = append(next, path.Join(dir, e.name))
				}
			}
		}
		cands = next
	}
	var out []string
	for _, f := range cands {
		rel, err := resolveHost(v, f)
		if err == nil && rel != devNull {
			var info fs.FileInfo
			if info, err = v.lstat(rel); err == nil && info.IsDir() {
				if globbed {
					continue
				}
				return nil, errors.New("is a folder")
			}
		}
		switch {
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
			continue
		case err != nil:
			return nil, err
		}
		out = append(out, f)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// readHostDir reads the entries of an open folder of the host; a variable so
// that a test can make the listing break off.
var readHostDir = func(f *os.File) ([]fs.DirEntry, error) { return f.ReadDir(-1) }

// listHostDir returns the entries of the folder abs of the host, with those
// the switch makes there and without those it removes. A folder that does not exist, or is none, has no
// entries.
func listHostDir(v *hostView, abs string) ([]hostEntry, error) {
	f, rel, err := openHostDir(v, abs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	dir, err := readHostDir(f)
	if err != nil {
		return nil, hostErr(rel, err)
	}
	var ents []hostEntry
	for _, e := range dir {
		if !v.removes(path.Join(rel, e.Name())) {
			ents = append(ents, hostEntry{name: e.Name(), typ: e.Type()})
		}
	}
	for _, m := range v.madeIn(rel) {
		if !slices.ContainsFunc(ents, func(e hostEntry) bool { return e.name == m.name }) {
			ents = append(ents, m)
		}
	}
	return ents, nil
}

// checkUnitEnv is the unit environment check of a forward switch to rel: it
// refuses a release one of whose units refers to a variable nothing sets, or
// requires an environment file that does not exist or cannot be read. It runs
// in step 1, before anything is stopped or changed, and in step 3 after a
// package step, whose packages may have changed what the units read. That
// second call, which it knows by a.t, comes when the transaction has begun:
// its refusal stops the decision services and says what the owner does next.
// On a rollback the old release is going back to a host that may have moved
// on, and an unset variable or a missing file only makes the health check say
// so: it prints what it found as a warning and goes on, in both steps. What it
// could not check (a note: an EnvironmentFile= whose specifier or glob it does
// not resolve, so neither the file nor the variables are checked) a switch prints
// and goes on with, and a stage refuses with CodeUnitEnv.
func (s *Switcher) checkUnitEnv(a *attempt, rel *release) error {
	n, end := 1, "nothing was stopped or changed: correct what is named here and switch again"
	if a.t != nil {
		n, end = 3, "current was not moved, but the packages were changed: correct what is named here, acknowledge the outcome owed and switch again without --from"
	}
	shown := maxEnvProblems
	if a.rec.Rollback {
		shown = 0 // a warning for each
	}
	problems, notes, checked, err := s.unitEnvProblems(rel, shown)
	if err != nil {
		if a.rec.Rollback {
			s.step(n, "unit environment: not checked: %s", describe(err))
			return nil
		}
		if a.t != nil {
			code, detail := codeOf(err)
			return failf(code, "%s; %s", detail, end)
		}
		return err
	}
	for _, note := range notes {
		s.step(n, "unit environment: %s", note)
	}
	if len(problems.lines) == 0 {
		if s.staging && len(notes) > 0 {
			// A stage comes before the owner's signature, and a step that
			// is incomplete stops before it: a check the stage could not
			// finish fails it. A switch prints the note and goes on.
			return failf(CodeUnitEnv, "the unit environment could not be checked whole: %s; nothing is kept or signed: give every EnvironmentFile= of the units a path the switch resolves, and stage again", boundedList(notes, 0))
		}
		if checked > 0 {
			s.step(n, "unit environment: %d variable(s) of the units' command lines are set", checked)
		}
		return nil
	}
	if a.rec.Rollback {
		for _, p := range problems.lines {
			s.step(n, "unit environment: WARNING: %s", p)
		}
		return nil
	}
	return failf(CodeUnitEnv, "%s; %s", boundedList(problems.lines, problems.more), end)
}

// boundedList joins the lines of a refusal with "; ", at most maxEnvProblems
// of them, and says how many more there are: those left out and the more that
// have no line.
func boundedList(lines []string, more int) string {
	if len(lines) > maxEnvProblems {
		more += len(lines) - maxEnvProblems
		lines = lines[:maxEnvProblems]
	}
	list := strings.Join(lines, "; ")
	if more > 0 {
		list += fmt.Sprintf("; and %d more", more)
	}
	return list
}
