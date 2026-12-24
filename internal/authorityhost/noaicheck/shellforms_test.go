package noaicheck

import (
	"slices"
	"strings"
	"testing"
)

// The files the forms below are written in: a home's bash profile, a csh
// profile of the system and a home's fish configuration.
const (
	bashFile = "home/user/.bashrc"
	cshFile  = "etc/profile.d/x.csh"
	fishFile = "home/user/.config/fish/config.fish"
)

// shellForm is a shell file and every hit the check must have for it, in
// their order: "bad" is "incomplete env-syntax" and "source" is "incomplete
// env-source" for the file, "d/k.sh" is the name set in the file of that name
// that every fixture has in the home, and any other word is a name the file
// sets. An empty want is a file with no hit of any kind.
type shellForm struct {
	name, text, want string
}

func checkShellForms(t *testing.T, file string, forms []shellForm) {
	t.Helper()
	for _, tc := range forms {
		t.Run(tc.name, func(t *testing.T) {
			f := cleanFixture(t)
			f.file("home/user/d/k.sh", "export SEAT_API_KEY=x\n")
			f.file("home/user/d/x.fish", "set -gx LANG C\n")
			f.file(file, tc.text)
			c := f.checker(testLists())
			within(t, c.CheckEnv)
			r := c.Report()
			var want []Hit
			for _, w := range strings.Fields(tc.want) {
				h := Hit{Kind: KindEnv, Path: "/" + file, Detail: w}
				switch w {
				case "bad":
					h = Hit{Kind: KindIncomplete, Path: PathEnvSyntax, Detail: "/" + file}
				case "source":
					h = Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/" + file}
				case "d/k.sh":
					h = Hit{Kind: KindEnv, Path: "/home/user/d/k.sh", Detail: "SEAT_API_KEY"}
				}
				want = append(want, h)
			}
			exit := ExitClean
			if want != nil {
				exit = ExitAIFinding
			}
			if !slices.Equal(r.Hits, want) || r.ExitStatus() != exit {
				t.Errorf("hits %v exit %d, want %v exit %d", r.Hits, r.ExitStatus(), want, exit)
			}
		})
	}
}

// The descriptor and the target of a redirection are no words of a command,
// so the command behind them is read as if they were not there, and a process
// substitution is one word.
func TestShellCommandBehindARedirection(t *testing.T) {
	checkShellForms(t, bashFile, []shellForm{
		{"a numbered redirection first", "2>/dev/null export SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"a copied descriptor first", ">&2 export SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"a named descriptor first", "{fd}>/x SEAT_API_KEY=v cmd\n", "SEAT_API_KEY"},
		{"two redirections first", ">&2 2>/x export SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"two redirections with no space", ">&1>/x export SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"a descriptor on a continued line", "2\\\n>/x export SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"an input redirection first", "0</x export SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"after a group with a redirection", "{ true; } 2>/dev/null\nexport SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"an eval behind a redirection", "2>/dev/null eval x\n", "bad"},
		{"a source behind a redirection", ". 2>/dev/null ~/d/k.sh\n", "d/k.sh"},
		{"after a loop that reads a command", "while read -r x; do :; done < <(cmd)\nexport SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"after a loop that reads a command, on its line", "while read -r x; do :; done < <(cmd); export SEAT_API_KEY=v\n", "SEAT_API_KEY"},

		{"a word that ends in a digit", "echo a2>x eval y\n", ""},
		{"a quoted digit", "\"2\">x eval x\n", ""},
		{"process substitutions", "diff <(a) <(b)\n", ""},
		{"a process substitution as a target", "exec > >(tee x)\n", ""},
	})
}

// What a command prints is no file of the host: a source of it cannot be
// resolved.
func TestShellSourceOfNoFile(t *testing.T) {
	checkShellForms(t, bashFile, []shellForm{
		{"a process substitution", ". <(cmd)\n", "source"},
	})
}

// stockBash, stockCsh and stockFish are in the style of what a distribution's
// packages put in /etc/profile.d and in a home. They set no provider key.
const (
	stockBash = `# terminal integration
__osc_escape() {
    # keep the text on one line
    builtin local s="$1"
    s="${s//\\/\\x5c}"
    printf '%s' "${s//;/\\x3b}"
}
__osc_start() {
    builtin local status_="$?" sig
    if [ "$status_" -gt 128 ] && sig=$(kill -l "$status_" 2>&-); then
        printf ';signal=%s' "$sig"
    fi
    builtin read -r __osc_boot </proc/sys/kernel/random/boot_id
    __osc_id="$(</etc/machine-id)"
    __osc_id="${__osc_id//$'\n'/ }"
}
if [[ -n "${BASH_VERSION:-}" ]] && [[ "${TERM:-}" != dumb ]]; then
    [[ "$(declare -p PROMPT_COMMAND 2>/dev/null)" =~ "declare -a" ]] || PROMPT_COMMAND=(${PROMPT_COMMAND:+"$PROMPT_COMMAND"})
    PROMPT_COMMAND+=(__osc_start)
    PROMPT_COMMAND+=('printf "\033]0;%s@%s:%s\007" "${USER}" "${HOSTNAME%%.*}" "${PWD/#$HOME/\~}"')
    PS0='$(__osc_start)'"${PS0:-}"
    PS1='${chroot:+($chroot)}\u@\h:\w\$ '
fi
# search paths
_path_prepend () {
    [ $# -eq 0 ] && PATH_X=` + "`" + `gawk 'BEGIN {print ENVIRON["PATH_X"]; exit 1}'` + "`" + `
    export PATH_X=` + "`" + `gawk 'BEGIN { print "a:" ENVIRON["PATH_X"] }' "$*"` + "`" + `
}
if [ -z "$DEBUG_URLS" ]; then
    DEBUG_URLS=$(find /etc/debug -name '*.urls' -print0 2>/dev/null | xargs -0 cat 2>/dev/null | tr '\n' ' ' || :)
    [ -n "$DEBUG_URLS" ] && export DEBUG_URLS || unset DEBUG_URLS
fi
case $(/usr/bin/tty) in
    /dev/tty[0-9]*) [ -n "$(pidof -s gpm)" ] && /usr/bin/helper >&2 ;;
esac
shopt -s histappend checkwinsize
set -o vi
[ -x /usr/bin/lesspipe ] && export LESSOPEN="|/usr/bin/lesspipe %s"
alias ls='ls --color=auto' grep='grep --color=auto'
complete -F _path_prepend -o nospace x
`
	stockCsh = `# search paths, for csh
alias xpath_prepend 'if (! $?XPATH) setenv XPATH ""; if ($XPATH == "") setenv XPATH ` + "`" + `gawk "BEGIN {print 1}"` + "`" + `; setenv XPATH ` + "`" + `echo \!*` + "`" + `'
set prefix="/usr"
if (! $?DEBUG_URLS) then
    set DEBUG_URLS=` + "`" + `sh -c 'cat "$0"/*.urls 2>/dev/null; :' "$prefix/debug" | tr '\n' ' '` + "`" + `
    if ( "$DEBUG_URLS" != "" ) then
        setenv DEBUG_URLS "$DEBUG_URLS"
    else
        unset DEBUG_URLS
    endif
endif
unset prefix
if (! $?MANPATH) setenv MANPATH /usr/share/man
[ -d /usr/bin/extra ] && setenv PATH ${PATH}:/usr/bin/extra
`
	stockFish = `# a fish configuration
if status is-interactive
    set -g fish_greeting
    abbr -a gs 'git status'
end
for dir in ~/.local/bin /usr/local/bin
    if test -d $dir; and not contains -- $dir $PATH
        set PATH $PATH $dir
    end
end
if not set -q EDITOR
    set -gx EDITOR vim
end
function fish_prompt --description 'the prompt'
    set -l last $status
    printf '%s@%s %s> ' $USER (prompt_hostname) (prompt_pwd)
    set -e last
end
cmd --version 2>/dev/null | read -l version
`
)

// A profile as a distribution's packages write it has no hit of any kind.
func TestStockProfilesStayClean(t *testing.T) {
	for file, text := range map[string]string{bashFile: stockBash, cshFile: stockCsh, fishFile: stockFish} {
		checkShellForms(t, file, []shellForm{{"/" + file, text, ""}})
	}
}
