package noaicheck

import (
	"slices"
	"testing"
)

// A glob matches a name that starts with a '.' only when its pattern starts
// with an explicit '.': the rule of the invoking shell and of systemd's
// glob. An ordinary wildcard, a bracket and a '?' never match such a name.
func TestGlobMatchLeadingDot(t *testing.T) {
	for _, tc := range []struct {
		pattern, name string
		want          bool
	}{
		{".*.conf", ".p.conf", true},
		{".p.conf", ".p.conf", true},
		{`\.p.conf`, ".p.conf", true},
		{".*", ".p", true},
		{"*.conf", ".p.conf", false},
		{"*", ".p", false},
		{"?p.conf", ".p.conf", false},
		{"[.]p.conf", ".p.conf", false},
		{"*.conf", "p.conf", true},
		{".*.conf", "p.conf", false},
		{"*.conf", "p.sh", false},
	} {
		if got := globMatch(tc.pattern, tc.name); got != tc.want {
			t.Errorf("globMatch(%q, %q) = %v, want %v", tc.pattern, tc.name, got, tc.want)
		}
	}
}

// A profile that sources a glob reads the dot files an explicit dot pattern
// matches, and a provider assignment in one is a finding; the same files are
// not read by an ordinary wildcard, as the shell does not read them.
func TestSourcedGlobAppliesTheLeadingDotRule(t *testing.T) {
	const dotConf = "export SEAT_API_KEY=x\n"
	for name, tc := range map[string]struct {
		pattern string
		want    []Hit
	}{
		"an explicit dot pattern": {".*.conf", []Hit{{Kind: KindEnv, Path: "/etc/extra.d/.p.conf", Detail: "SEAT_API_KEY"}}},
		"an ordinary wildcard":    {"*.conf", nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := cleanFixture(t)
			f.file("etc/extra.d/.p.conf", dotConf)
			f.file("etc/extra.d/q.conf", "export LANG=C\n")
			f.file("etc/profile.d/x.sh", ". /etc/extra.d/"+tc.pattern+"\n")
			c := f.checker(testLists())
			within(t, c.CheckEnv)
			got := c.Report().Hits
			if len(got) != len(tc.want) || (len(got) == 1 && got[0] != tc.want[0]) {
				t.Errorf("hits %v, want %v", got, tc.want)
			}
		})
	}
}

// An EnvironmentFile= glob follows the same rule.
func TestEnvironmentFileGlobAppliesTheLeadingDotRule(t *testing.T) {
	for name, tc := range map[string]struct {
		pattern string
		want    []Hit
	}{
		"an explicit dot pattern": {".*.env", []Hit{{Kind: KindEnv, Path: "/etc/app.d/.p.env", Detail: "SEAT_API_KEY"}}},
		"an ordinary wildcard":    {"*.env", nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := cleanFixture(t)
			f.file("etc/app.d/.p.env", "SEAT_API_KEY=x\n")
			f.file("etc/app.d/q.env", "LANG=C\n")
			f.file("etc/systemd/system/app.service", "[Service]\nEnvironmentFile=-/etc/app.d/"+tc.pattern+"\n")
			f.link("etc/systemd/system/multi-user.target.wants/app.service", "../app.service")
			c := f.checker(testLists())
			within(t, c.CheckEnv)
			var got []Hit
			for _, h := range c.Report().Hits {
				if h.Kind == KindEnv {
					got = append(got, h)
				}
			}
			if len(got) != len(tc.want) || (len(got) == 1 && got[0] != tc.want[0]) {
				t.Errorf("hits %v, want %v", got, tc.want)
			}
		})
	}
}

// A profile that changes what a glob matches, runs eval, gives set -o or an
// exporting declaration a name that is an expansion, or sets ZDOTDIR, is not
// read as the shell would run it: the check reports "incomplete env-syntax"
// for it, and a provider assignment in a file such a glob reads, in what eval
// runs, under such a name or in zsh's other startup files, which the check
// does not see, cannot pass as read.
func TestProfileThatChangesAGlobIsIncomplete(t *testing.T) {
	for name, tc := range map[string]struct {
		profile string
		want    bool
	}{
		"shopt dotglob":             {"shopt -s dotglob\n. ~/d/*\n", true},
		"shopt extglob":             {"shopt -s extglob\n. ~/d/!(x)\n", true},
		"shopt nocaseglob":          {"shopt -s nocaseglob\n. ~/e/*.sh\n", true},
		"shopt with an expansion":   {"shopt -s $opt\n. ~/d/*\n", true},
		"GLOBIGNORE":                {"GLOBIGNORE=x\n. ~/d/*\n", true},
		"exported GLOBIGNORE":       {"export GLOBIGNORE=x\n. ~/d/*\n", true},
		"zsh setopt globdots":       {"setopt globdots\n. ~/d/*\n", true},
		"zsh setopt GLOB_DOTS":      {"setopt GLOB_DOTS\n. ~/d/*\n", true},
		"zsh set -o globdots":       {"set -o globdots\n. ~/d/*\n", true},
		"zsh extendedglob":          {"setopt extendedglob\n. ~/d/^x\n", true},
		"zsh glob qualifier":        {". ~/d/*(D)\n", true},
		"eval of a literal":         {"eval 'export SEAT_API_KEY=x'\n", true},
		"eval of a substitution":    {"eval \"$(cmd)\"\n", true},
		"eval with no argument":     {"eval\n", false},
		"a word that names eval":    {"echo eval x\n", false},
		"shopt nullglob":            {"shopt -s nullglob\n. ~/d/*\n", false},
		"setopt nullglob":           {"setopt nullglob\n. ~/d/*\n", false},
		"another shell option":      {"shopt -s histappend\nset -e\nset -- \"$@\"\n. ~/d/*\n", false},
		"a plain glob":              {". ~/d/*\n", false},
		"another variable":          {"GLOBAL=x\n. ~/d/*\n", false},
		"a parenthesis after a gap": {". ~/d/* (echo x)\n", false},

		"set -o of an expansion":              {"set -o $opt\n. ~/d/*\n", true},
		"set +o of a quoted expansion":        {"set +o \"$opt\"\n. ~/d/*\n", true},
		"set -o in a group":                   {"set -eo $opt\n. ~/d/*\n", true},
		"set -o after another -o":             {"set -o pipefail -o $opt\n. ~/d/*\n", true},
		"set -o after an expansion":           {"set $x -o $opt\n. ~/d/*\n", true},
		"set of the positional parameters":    {"set -- \"$@\"\n", false},
		"set of an expansion":                 {"set \"$x\"\n", false},
		"set -o of a literal":                 {"set -o pipefail \"$x\"\n", false},
		"set with an -o after --":             {"set -- -o \"$x\"\n", false},
		"set with an -o after a parameter":    {"set a -o \"$x\"\n", false},
		"set -o alone, then another set":      {"set -o\nset \"$x\"\n", false},
		"declare -x of an expansion":          {"declare -x \"$n=v\"\n", true},
		"declare -x of a name built from one": {"declare -x \"A_$n=v\"\n", true},
		"typeset -gx of an expansion":         {"typeset -gx \"$n\"\n", true},
		"readonly -x of an expansion":         {"readonly -x \"$n=v\"\n", true},
		"a function's local -x":               {"f() { local -x \"$n=v\"; }\n", true},
		"a function's declare -gx":            {"f() { declare -gx \"$n=v\"; }\n", true},
		"declare of an expansion":             {"declare \"$n=v\"\n", false},
		"declare +x of an expansion":          {"declare +x \"$n\"\n", false},
		"declare -x of a literal name":        {"declare -x N=\"$v\"\ndeclare \"$n=v\"\n", false},
		"a function's plain local":            {"f() { local -r \"$n=v\"; }\n", false},
		"a function's declare +x":             {"f() { declare +x \"$n\"; }\n", false},
		"a function's declare -g":             {"f() { declare -g \"$n=v\"; }\n", false},

		"ZDOTDIR":              {"ZDOTDIR=~/z\n", true},
		"exported ZDOTDIR":     {"export ZDOTDIR=~/z\n", true},
		"unset of ZDOTDIR":     {"unset ZDOTDIR\n", false},
		"a use of ZDOTDIR":     {"echo \"$ZDOTDIR\" \"${ZDOTDIR:-$HOME}\"\n", false},
		"a name like ZDOTDIR":  {"export OLD_ZDOTDIR=x\n", false},
		"a quoted source path": {". \"$HOME/d/x\"\n", false},

		"builtin set -o":                 {"builtin set -o $opt\n. ~/d/*\n", true},
		"command set -o":                 {"command set -o $opt\n. ~/d/*\n", true},
		"command -p set -o":              {"command -p set -o $opt\n. ~/d/*\n", true},
		"command -- set -o":              {"command -- set -o $opt\n. ~/d/*\n", true},
		"builtin -- shopt":               {"builtin -- shopt -s dotglob\n. ~/d/*\n", true},
		"builtin declare -x":             {"builtin declare -x \"$n=v\"\n", true},
		"builtin typeset -gx":            {"builtin typeset -gx \"$n\"\n", true},
		"a function's builtin local -x":  {"f() { builtin local -x \"$n=v\"; }\n", true},
		"command builtin eval":           {"command builtin eval \"$x\"\n", true},
		"command after a redirection":    {"command >/dev/null set -o $opt\n. ~/d/*\n", true},
		"builtin declare":                {"builtin declare \"$n=v\"\n", false},
		"builtin set of an expansion":    {"builtin set -- \"$@\"\n", false},
		"command -v of export":           {"command -v export \"$n\" SEAT_API_KEY=x\n", false},
		"command -V of eval":             {"command -V eval \"$n\" >/dev/null && echo x\n", false},
		"command -pv of eval":            {"command -pv eval \"$n\"\n", false},
		"command of a plain program":     {"command ls -v eval \"$n\"\n", false},
		"a name in a command -v's list":  {"command -v set\nset -- \"$@\"\n", false},
		"functions of the same names":    {"command() { local \"$n=v\"; }\nbuiltin() { declare \"$n=v\"; }\n", false},
		"a declaration after command -v": {"command -v x && declare -x \"$n=v\"\n", true},

		"ZDOTDIR by :=":                   {": \"${ZDOTDIR:=$HOME/.config/zsh}\"\n", true},
		"ZDOTDIR by a bare :=":            {": ${ZDOTDIR:=/z}\n", true},
		"ZDOTDIR by =":                    {"echo ${ZDOTDIR=/z}\n", true},
		"ZDOTDIR by a quoted =":           {"echo \"${ZDOTDIR=/z}\"\n", true},
		"ZDOTDIR by zsh's ::=":            {": ${ZDOTDIR::=/z}\n", true},
		"ZDOTDIR by a quoted ::=":         {": \"${ZDOTDIR::=/z}\"\n", true},
		"ZDOTDIR by := in a value":        {"D=${ZDOTDIR:=/z}\n", true},
		"ZDOTDIR by := in a quoted value": {"export D=\"x ${ZDOTDIR:=/z}\"\n", true},
		"ZDOTDIR by a nested :=":          {": ${X:-${ZDOTDIR:=/z}}\n", true},
		"ZDOTDIR by a quoted nested :=":   {": \"${X:-\"${ZDOTDIR:=/z}\"}\"\n", true},
		"ZDOTDIR by := in a conditional":  {"[[ -n ${ZDOTDIR:=/z} ]]\n", true},
		":= of a longer name":             {": \"${ZDOTDIR2:=/z}\" ${OLD_ZDOTDIR:=/z}\n", false},
		"other expansions of ZDOTDIR":     {": ${ZDOTDIR} ${ZDOTDIR:-x} ${ZDOTDIR:+x} ${ZDOTDIR-a=b} ${#ZDOTDIR}\n", false},
		"other quoted ones":               {": \"${ZDOTDIR}\" \"${ZDOTDIR:-x}\" \"${ZDOTDIR:+x}\" \"${#ZDOTDIR}\"\n", false},
		":= of ZDOTDIR in single quotes":  {"echo '${ZDOTDIR:=/z}'\n", false},
		":= of ZDOTDIR with an escaped $": {"echo \"\\${ZDOTDIR:=/z}\"\n", false},
		":= of ZDOTDIR in a comment":      {"echo a # ${ZDOTDIR:=/z}\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			f := cleanFixture(t)
			f.file("home/user/.bashrc", tc.profile)
			f.file("home/user/d/.k", "export SEAT_API_KEY=x\n")
			f.file("home/user/e/l.SH", "export SEAT_API_KEY=x\n")
			c := f.checker(testLists())
			within(t, c.CheckEnv)
			r := c.Report()
			want := Hit{Kind: KindIncomplete, Path: PathEnvSyntax, Detail: "/home/user/.bashrc"}
			if got := slices.Contains(r.Hits, want); got != tc.want {
				t.Errorf("hit %+v present %v, want %v: %v", want, got, tc.want, r.Hits)
			}
			if tc.want && r.ExitStatus() != ExitAIFinding {
				t.Errorf("exit %d, hits %v", r.ExitStatus(), r.Hits)
			}
			if !tc.want && len(r.Hits) != 0 {
				t.Errorf("hits %v", r.Hits)
			}
		})
	}
}

// In each syntax a file that sets ZDOTDIR is "incomplete env-syntax": zsh then
// reads its startup files from a folder the check does not look in. (The
// forms of a shell file are in TestProfileThatChangesAGlobIsIncomplete.)
func TestZDOTDIRIsIncomplete(t *testing.T) {
	for name, tc := range map[string]struct{ file, text string }{
		"/etc/environment":      {"etc/environment", "ZDOTDIR=/srv/z\n"},
		".pam_environment":      {"home/user/.pam_environment", "ZDOTDIR DEFAULT=/srv/z\n"},
		"a fish file":           {"home/user/.config/fish/config.fish", "set -gx ZDOTDIR /srv/z\n"},
		"a csh setenv":          {"etc/profile.d/z.csh", "setenv ZDOTDIR /srv/z\n"},
		"a unit":                {"etc/systemd/system/app.service", "[Service]\nEnvironment=ZDOTDIR=/srv/z\n"},
		"a unit that passes it": {"etc/systemd/system/app.service", "[Service]\nPassEnvironment=ZDOTDIR\n"},
	} {
		t.Run(name, func(t *testing.T) {
			f := cleanFixture(t)
			f.file(tc.file, tc.text)
			f.file("srv/z/.zshenv", "export SEAT_API_KEY=x\n")
			c := f.checker(testLists())
			within(t, c.CheckEnv)
			r := c.Report()
			want := []Hit{{Kind: KindIncomplete, Path: PathEnvSyntax, Detail: "/" + tc.file}}
			if !slices.Equal(r.Hits, want) || r.ExitStatus() != ExitAIFinding {
				t.Errorf("hits %v exit %d, want %v exit %d", r.Hits, r.ExitStatus(), want, ExitAIFinding)
			}
		})
	}
}

// A sourced path the shell reads otherwise than the check, by a bracket of
// its glob or a brace list, is "incomplete env-source" for the profile that
// names it, as the word of a source and as a word of the loop that sources it.
func TestSourcedNameTheShellReadsOtherwise(t *testing.T) {
	for word, want := range map[string]bool{
		"~/d/[!a]*":               true,
		"~/d/[^a]*":               true,
		"~/d/[[:alpha:]]*":        true,
		"~/d/[0[:alpha:]]*":       true,
		"~/d/[[.b.]]*":            true,
		"~/d/[[=b=]]*":            true,
		"~/d/[a[.b.]]*":           true,
		"~/d/{a,b}.sh":            true,
		"~/d/x{1..3}":             true,
		"~/{d,e}/b.sh":            true,
		"~/d/{a{b}c,b}.sh":        true,
		"$HOME/d/{a,b}.sh":        true,
		"/etc/extra.d/{a,b}.sh":   true,
		"'/etc/extra.d/{a,b}.sh'": true, // literal in the shell: the safe side
		"~/d/[ab]*":               false,
		"~/d/[ab][.]sh":           false,
		"~/d/{b}.sh":              false,
		"~/d/a,b..c":              false,
		"\"${HOME}/d/b.sh\"":      false,
		"\"${XDG_CONFIG_HOME:-$HOME/.config}/x\"": false,
	} {
		for form, profile := range map[string]string{
			"source": ". " + word + "\n",
			"loop":   "for f in " + word + "; do . \"$f\"; done\n",
		} {
			t.Run(form+" "+word, func(t *testing.T) {
				f := cleanFixture(t)
				f.file("home/user/.bashrc", profile)
				f.file("home/user/d/b.sh", "export LANG=C\n")
				c := f.checker(testLists())
				within(t, c.CheckEnv)
				r := c.Report()
				var hits []Hit
				exit := ExitClean
				if want {
					hits = []Hit{{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/home/user/.bashrc"}}
					exit = ExitAIFinding
				}
				if !slices.Equal(r.Hits, hits) || r.ExitStatus() != exit {
					t.Errorf("hits %v exit %d, want %v exit %d", r.Hits, r.ExitStatus(), hits, exit)
				}
			})
		}
	}
}

// An EnvironmentFile= glob with a bracket the check does not match as systemd
// does is "incomplete env-syntax" for the unit.
func TestEnvironmentFileGlobTheCheckCannotMatch(t *testing.T) {
	f := cleanFixture(t)
	f.file("etc/app/b.env", "SEAT_API_KEY=x\n")
	f.file("etc/systemd/system/app.service", "[Service]\nEnvironmentFile=-/etc/app/[!a]*.env\n")
	c := f.checker(testLists())
	within(t, c.CheckEnv)
	r := c.Report()
	want := []Hit{{Kind: KindIncomplete, Path: PathEnvSyntax, Detail: "/etc/systemd/system/app.service"}}
	if !slices.Equal(r.Hits, want) || r.ExitStatus() != ExitAIFinding {
		t.Errorf("hits %v exit %d, want %v exit %d", r.Hits, r.ExitStatus(), want, ExitAIFinding)
	}
}
