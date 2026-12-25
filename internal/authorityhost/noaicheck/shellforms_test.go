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
// env-source" for the file, "xdg" is "incomplete env-xdg" for it, "d/k.sh" is the name set in the file of that name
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
				case "xdg":
					h = Hit{Kind: KindIncomplete, Path: PathEnvXDG, Detail: "/" + file}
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

// A comment between parentheses opens no quoted text, so what follows the
// parentheses is read; a here-document in a process substitution, whose body
// the check does not know, makes the file incomplete.
func TestShellCommentBetweenParentheses(t *testing.T) {
	var forms []shellForm
	for _, b := range []struct{ name, open, close string }{
		{"a process substitution", "while read -r a; do :; done < <(\n", ")\n"},
		{"a command substitution", "x=$(\n", ")\n"},
		{"a quoted command substitution", "x=\"$(\n", ")\"\n"},
		{"an array", "x=(\n", ")\n"},
	} {
		block := b.open + "  # don't sort\n  cat ~/.a\n" + b.close
		forms = append(forms,
			shellForm{"between two of " + b.name, block + "export SEAT_API_KEY=v\n" + block, "SEAT_API_KEY"},
			shellForm{"one of " + b.name, block, ""})
	}
	checkShellForms(t, bashFile, append(forms, []shellForm{
		{"right after the parenthesis", "x=$(# it's\ncmd)\nexport SEAT_API_KEY=v\nx=$(# it's\ncmd)\n", "SEAT_API_KEY"},
		{"after an operator", "x=$(a;# it's\nb|# it's\nc)\nexport SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"with a parenthesis in it", "x=$(a # b)\n)\nexport SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"none after an escaped blank", "x=$(echo \\ #x)\nexport SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"after an escaped backslash", "x=$(echo \\\\ # it's\n)\nexport SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"none in a word", "x=$(echo a#b $# ${#a})\nexport SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"none in arithmetic", "x=$(( #a + 16#ff ))\nexport SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"none in zsh's pattern flags", "x=(~/d/*(#qN) (#i)a*)\nexport SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"a here-document in a process substitution", "cat <(cat <<E\nit's\nE\n)\n", "bad"},
		{"a here-string in a process substitution", "cat <(cat <<<a)\n", ""},
		{"a here-document in a comment", "cat <(cat # <<E\n)\n", ""},
	}...))
}

// The descriptor and the target of a redirection are no words of a command,
// so the command behind them is read as if they were not there, and a process
// substitution is one word. Whether a word behind a >! is the target (zsh, csh)
// or a word of the command (bash, dash, sh, for which the ! is the target)
// depends on the shell: the file is incomplete, and what it sets in either
// reading is found.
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

		{"a source behind bash's file named ! of >!", ". >! ~/d/k.sh\n", "bad d/k.sh"},
		{"the same of >>!", ". >>! ~/d/k.sh\n", "bad d/k.sh"},
		{"the same of >&!", ". >&! ~/d/k.sh\n", "bad d/k.sh"},
		{"the same with a continued line after the !", ". >!\\\n ~/d/k.sh\n", "bad d/k.sh"},
		{"the same with a continued line before the !", ". >\\\n! ~/d/k.sh\n", "bad d/k.sh"},
		{"an eval that is bash's command behind >!", ">! eval x\n", "bad"},
		{"a source that is bash's command behind >!", ">! . ~/d/k.sh\n", "bad d/k.sh"},
		{"a built name for bash's export behind >!", "export >! \"$n=v\"\n", "bad"},
		{"a name for bash's export behind >!", "export >! SEAT_API_KEY=v\n", "SEAT_API_KEY bad"},
		{"a group that is bash's command behind >!", ">! { export SEAT_API_KEY; }\n", "SEAT_API_KEY bad"},
		{"zsh's and csh's >!, whose file is bash's command", ">! ~/f export SEAT_API_KEY\n", "SEAT_API_KEY bad"},
		{"zsh's and csh's >>!, whose file is bash's command", ">>! ~/f export SEAT_API_KEY\n", "SEAT_API_KEY bad"},
		{"zsh's >&!, whose file is bash's command", ">&! ~/f export SEAT_API_KEY\n", "SEAT_API_KEY bad"},
		{"zsh's source behind >! and a file, which bash sources", ". >! ~/f ~/d/k.sh\n", "bad d/k.sh"},
		{"a word behind <>!", ". <>! ~/d/k.sh\n", "bad d/k.sh"},
		{"an argument after >!, which is zsh's file", "echo x >! eval\n", "bad"},
		{"an argument after >! and a file, which is bash's argument", "echo x >! ~/f eval\n", "bad"},
		{"a file named !", "> ! export SEAT_API_KEY\n", "SEAT_API_KEY"},
		{"a file with a ! first", ">!f export SEAT_API_KEY\n", "SEAT_API_KEY"},
		{"a quoted !", ">'!' export SEAT_API_KEY\n", "SEAT_API_KEY"},

		{"a file named !, then a newline", "echo x >!\nexport SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"a file named !, then a ;", "echo x >!; eval x\n", "bad"},
		{"a file named !, then a &", "echo x >!& export SEAT_API_KEY\n", "SEAT_API_KEY"},
		{"a file named !, then a redirection", ">! 2>/x export SEAT_API_KEY\n", "SEAT_API_KEY"},
		{"csh's >>&", "x >>& f; eval x\n", "bad"},
		{"an argument after a file named !", "echo x > ! eval\necho x >!f eval\necho x >'!' eval\n", ""},
		{"a word that ends in a digit", "echo a2>x eval y\n", ""},
		{"a quoted digit", "\"2\">x eval x\n", ""},
		{"process substitutions", "diff <(a) <(b)\n", ""},
		{"a process substitution as a target", "exec > >(tee x)\n", ""},
	})
}

// zsh has operators that end in |, or in ! behind >>&, and no other shell reads
// them so: dash reads &>| as a & and a >|, and bash and dash refuse the rest. A
// file with one is incomplete. The command behind its file is read, but not
// behind >>&!, where every shell that knows it reads words of the first command.
func TestShellZshRedirectionOperators(t *testing.T) {
	var forms []shellForm
	for _, op := range []string{"&>|", ">>|", ">&|", ">>&|", ">>&!", "&>\\\n|", ">>&\\\n|"} {
		source, export := "bad d/k.sh", "SEAT_API_KEY bad"
		if op == ">>&!" {
			source, export = "bad", "bad"
		}
		forms = append(forms,
			shellForm{"a source behind " + op, "true " + op + " ~/f . ~/d/k.sh\n", source},
			shellForm{"an eval behind " + op, "true " + op + " ~/f eval x\n", "bad"},
			shellForm{"an export behind " + op, "true " + op + " ~/f export SEAT_API_KEY\n", export},
			shellForm{"a source around " + op, ". " + op + " ~/f ~/d/k.sh\n", "bad d/k.sh"})
	}
	checkShellForms(t, bashFile, append(forms, []shellForm{
		{"a pipe behind a redirection's file", "echo x >/x | cat\necho x &>/x | cat\necho x >&2 | cat\n", ""},
		{"a pipe behind a file named !", "echo x >! | export SEAT_API_KEY\n", "SEAT_API_KEY"},
		{"a >| of every shell", "echo x >| ~/f eval\n", ""},
	}...))
}

// dash ends the command at the & of a &> or &>>, and the words behind the file
// are another command; bash and zsh read them as words of the first one. Such a
// file is incomplete, and what it sets in either reading is found. With no word
// behind the file the shells set the same.
func TestShellBothOutputsToAFile(t *testing.T) {
	var forms []shellForm
	for _, op := range []string{"&>", "&>>"} {
		forms = append(forms,
			shellForm{"a source that is dash's command behind " + op, "true " + op + "/x . ~/d/k.sh\n", "bad d/k.sh"},
			shellForm{"an eval that is dash's command behind " + op, "true " + op + "/x eval x\n", "bad"},
			shellForm{"an export that is dash's command behind " + op, "true " + op + "/x export SEAT_API_KEY\n", "SEAT_API_KEY bad"},
			shellForm{"a source of bash's around " + op, ". " + op + "/x ~/d/k.sh\n", "bad d/k.sh"},
			shellForm{"an export of bash's around " + op, "export " + op + "/x SEAT_API_KEY\n", "SEAT_API_KEY bad"},
			shellForm{"a command of bash's that starts with " + op, op + "/x export SEAT_API_KEY\n", "SEAT_API_KEY bad"},
			shellForm{"a word behind " + op + " and another redirection", "true " + op + "/x 2>/y . ~/d/k.sh\n", "bad d/k.sh"},
			shellForm{"a word behind " + op + "!", "true " + op + "! ~/f eval x\n", "bad"},
			shellForm{"zsh's source around " + op + "!", ". " + op + "! ~/f ~/d/k.sh\n", "bad d/k.sh"},

			shellForm{"the end of the line behind " + op, "cmd a " + op + "/dev/null\n{ cmd; } " + op + " /x\nexec " + op + " >(tee x)\n", ""},
			shellForm{"the end of the file behind " + op, "cmd a " + op + "/dev/null", ""},
			shellForm{"an operator behind " + op, "cmd " + op + "/x; cmd " + op + "/x && cmd " + op + "/x || cmd " + op + "/x | cmd " + op + "/x &\n", ""},
			shellForm{"the end of a group behind " + op, "(cmd " + op + "/x)\nf() { cmd " + op + "/x }\n", ""},
			shellForm{"a condition with " + op, "if cmd a " + op + "/dev/null; then x; fi\n", ""},
			shellForm{"another redirection behind " + op, "cmd " + op + "/x </y 2>&1\ncat " + op + "/x <<E\na b\nE\n", ""},
			shellForm{"a command on the next line of " + op, "cmd " + op + "/x\nexport SEAT_API_KEY\n", "SEAT_API_KEY"})
	}
	checkShellForms(t, bashFile, forms)
	checkShellForms(t, fishFile, []shellForm{{"fish's &>", "cmd &>/x eval\n", ""}})
}

// Digits or a {NAME} with a redirection right behind them are a descriptor for
// bash, but not where they are the delimiter of a here-document. dash knows
// descriptors of one digit only: for it 10 and {k} are words, and so the file of
// a source.
func TestShellDescriptorThatIsAWord(t *testing.T) {
	forms := []shellForm{
		{"a delimiter like a named descriptor", "cat <<{E}>f\nb\n{E}\n. ~/d/k.sh\nf\n", "d/k.sh"},
		{"a delimiter of digits", "cat <<10>f\nb\n10\nexport SEAT_API_KEY=v\nf\n", "SEAT_API_KEY"},
		{"a delimiter of digits behind <<-", "cat <<-10>f\nb\n\t10\nexport SEAT_API_KEY=v\nf\n", "SEAT_API_KEY"},
		{"a delimiter of digits before an input", "cat <<10<f\nb\n10\nexport SEAT_API_KEY=v\nf\n", "SEAT_API_KEY"},
		{"dash's source of a file 10", ". 10>f\n", "bad"},
		{"dash's source of a file {k}", ". {k}>f\n", "bad"},
		{"dash's source of a file 10 and bash's of another", ". 10>f ~/d/k.sh\n", "bad d/k.sh"},

		{"a source with a descriptor of one digit", ". 1>f ~/d/k.sh\n", "d/k.sh"},
		{"a source behind dash's target 10", ". >10>f ~/d/k.sh\n", "d/k.sh"},
		{"a named descriptor of another command", "exec {fd}>/x\ncmd {fd}>/x 10>/y\n", ""},
	}
	for _, op := range []string{">", ">>", "<", "<>", ">|", ">&", "<&", "<<<"} {
		for _, w := range []string{"1", "10", "{k}"} {
			forms = append(forms, shellForm{"an export behind " + op + w + " and another redirection", op + w + ">/x export SEAT_API_KEY\n", "SEAT_API_KEY"})
		}
	}
	checkShellForms(t, bashFile, forms)
}

// A { opens a group only as the first word of a command. Behind an assignment,
// a word that looks like one or a word that runs a command it is a word, and a
// function it seems to belong to ends at the next }.
func TestShellBraceThatOpensNoGroup(t *testing.T) {
	var forms []shellForm
	for _, w := range []string{"'A=1'", `\A=1`, `"A=1"`, "'A[0]=1'", "A[0]'=1'", "A=1", "A[0]=1", "A[0]+=1", "command", "exec", "builtin", "noglob", "A=1 {", "x {", "x }", "x", "exec time", "'time'", "'!'"} {
		forms = append(forms, shellForm{"behind " + w, "f() { " + w + " {\n}\ndeclare SEAT_API_KEY=v\n", "SEAT_API_KEY"})
	}
	checkShellForms(t, bashFile, append(forms, []shellForm{
		{"a quoted {", "f() { '{'\n}\ndeclare SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"an escaped {", "f() { \\{\n}\ndeclare SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"a { that is an argument of export", "export { SEAT_API_KEY\n", "SEAT_API_KEY bad"},
		{"a function that is an argument", "'A=1' function g {\ndeclare SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"a function behind an assignment", "A=1 function g {\ndeclare SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"a function behind a word that runs a command", "command function g {\ndeclare SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"a quoted function", "'function' g {\ndeclare SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"a quoted assignment is a command's name", "'A=1' eval x\n", ""},
		{"an eval of a brace alone", "eval {\n", ""},
		{"an eval of a brace and more", "eval { \"export SEAT_API_KEY=v; }\"\n", "bad"},
		{"a quoted assignment of a key", "'SEAT_API_KEY=v' x\n", "SEAT_API_KEY"},

		{"a group behind time and !", "f() { time { declare SEAT_API_KEY=v; }; ! { declare SEAT_API_KEY=v; }; declare SEAT_API_KEY=v; }\n", ""},
		{"a function's own variable", "function g { declare SEAT_API_KEY=v; }\ntime function h { declare SEAT_API_KEY=v; }\n", ""},
		{"zsh's function of two names", "function g h { export SEAT_API_KEY=v }\n", "SEAT_API_KEY"},
		{"a group behind an assignment's end", "f() { A=1; { declare SEAT_API_KEY=v; }; declare SEAT_API_KEY=v; }\n", ""},
	}...))
}

// Nor does a [[ start a conditional there, and behind a redirection no word is a
// reserved one: what follows a || is a command.
func TestShellReservedWordThatIsNone(t *testing.T) {
	var forms []shellForm
	for _, w := range []string{"A[0]=1 [[", "A=1 [[", "2>f [[", ">f [[", ">f 2>&1 [[", "command [[", "'[['", `\[[`, "A=1 2>f [["} {
		forms = append(forms,
			shellForm{"a source behind " + w, w + " x || . ~/d/k.sh\n", "d/k.sh"},
			shellForm{"an eval behind " + w, w + " x || eval EV=1\n", "bad"},
			shellForm{"an export behind " + w, w + " x || export SEAT_API_KEY=v\n", "SEAT_API_KEY"})
	}
	for _, w := range []string{"2>f {", ">f {", "2>f function g {", "<<E {\nE", "2>f ! {", "time -p# {", "time -p -p {", "time '-p' {", "time -p 2>f {"} {
		forms = append(forms, shellForm{"a function's end behind " + w, "f() {\n" + w + "\n}\ndeclare SEAT_API_KEY=v\n", "SEAT_API_KEY"})
	}
	checkShellForms(t, bashFile, append(forms, []shellForm{
		{"a source behind a here-document and [[", "<<E [[ x || . ~/d/k.sh\nE\n", "d/k.sh"},
		{"a function behind a redirection", "2>f function g {\ndeclare SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"zsh's conditional behind a redirection", "if >f [[ a ]] export SEAT_API_KEY=v\n", "SEAT_API_KEY"},

		{"a conditional and a redirection", "[[ a && b ]] >f\n[[ a || eval ]] 2>f\n", ""},
		{"a conditional behind if", "if [[ a || eval ]]; then x; fi\n", ""},
		{"a conditional behind !", "! [[ a || eval ]]\n", ""},
		{"a conditional behind time", "time [[ a || eval ]]\ntime -p [[ a || eval ]]\n", ""},
		{"a conditional on the line behind a redirection", "x 2>f\n[[ a || eval ]]; >f\n[[ a || eval ]]\n", ""},
		{"a function with a redirection", "f() { declare SEAT_API_KEY=v; } 2>f\ng() { { x; } 2>f; declare SEAT_API_KEY=v; }\n", ""},
		{"a group behind time -p", "f() { time -p { x; }; declare SEAT_API_KEY=v; }\n", ""},
	}...))
}

// A backslash at the end of a line quotes nothing: the word goes on.
func TestShellAssignmentOverTwoLines(t *testing.T) {
	checkShellForms(t, bashFile, []shellForm{
		{"before a source", "A\\\n=1 . ~/d/k.sh\n", "d/k.sh"},
		{"before an eval", "A\\\nB=1 eval EV=1\n", "bad"},
		{"an addition", "A\\\n+=1 . ~/d/k.sh\n", "d/k.sh"},
		{"split behind the =", "A=\\\n1 . ~/d/k.sh\n", "d/k.sh"},
		{"of a key", "SEAT_API\\\n_KEY=v\n", "SEAT_API_KEY"},
		{"a quoted name", "\\A\\\n=1 eval x\n", ""},
	})
}

// An empty process substitution is no word for bash, so the word behind it is
// the command.
func TestShellProcessSubstitutionAsACommand(t *testing.T) {
	checkShellForms(t, bashFile, []shellForm{
		{"before a source", "<( ) . ~/d/k.sh\n", "bad d/k.sh"},
		{"before a command that runs a source", "<( ) command . ~/d/k.sh\n", "bad d/k.sh"},
		{"a >( ) before a source", ">( ) . ~/d/k.sh\n", "bad d/k.sh"},
		{"behind an assignment", "A=1 <( ) . ~/d/k.sh\n", "bad d/k.sh"},
		{"behind a word that runs a command", "command <( ) . ~/d/k.sh\n", "bad d/k.sh"},
	})
}

// Where a written name is a finding, one the check cannot know makes the file
// incomplete, and so does an option that may be any; near forms that set
// nothing, or nothing that outlives a function, are clean.
func TestShellNameTheCheckCannotKnow(t *testing.T) {
	checkShellForms(t, bashFile, []shellForm{
		{"export of a brace list", "export A{B,C}=v\n", "bad"},
		{"export of a built name", "export A_$n=v\n", "bad"},
		{"export of an expansion with a = in it", "export \"${n:-a=b}\"\n", "bad"},
		{"export of a name that is too long", "export " + strings.Repeat("A", maxNameLen+1) + "=v\n", "bad"},
		{"export of a subscript", "export SEAT_API_KEY[0]=v\n", "SEAT_API_KEY"},
		{"export of a computed subscript", "export SEAT_API_KEY[$i]=v\n", "SEAT_API_KEY"},
		{"declare of an expansion", "declare \"$n=v\"\n", "bad"},
		{"typeset of an expansion", "typeset \"$n\"\n", "bad"},
		{"readonly of an expansion", "readonly \"$n=v\"\n", "bad"},
		{"readonly -p of an expansion", "readonly -p \"$n=v\"\n", "bad"},
		{"export -p of an expansion", "export -p \"$n=v\"\n", "bad"},
		{"declare -p with a value", "declare -p \"$n=v\"\n", "bad"},
		{"declare -p of a known name with a value", "declare -p SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"declare -px of a known name", "declare -px SEAT_API_KEY\n", "SEAT_API_KEY"},
		{"readonly -p of a known name", "readonly -p SEAT_API_KEY\n", "SEAT_API_KEY"},
		{"declare -fx of an expansion", "declare -fx \"$n\"\n", "bad"},
		{"declare -f after the options", "declare a -f \"$n\"\n", "bad"},
		{"declare of an option that is an expansion", "declare -$x \"$n\"\n", "bad"},
		{"a function's declare -g", "f() { declare -g \"$n\"; }\n", "bad"},
		{"a function's local -g", "f() { local -g \"$n=v\"; }\n", "bad"},
		{"a function's local -x", "f() { local -x \"$n\"; }\n", "bad"},
		{"a function's readonly", "f() { readonly \"$n\"; }\n", "bad"},
		{"a function's readonly -p", "f() { readonly -p \"$n\"; }\n", "bad"},
		{"a function's declare of an option", "f() { declare $x SEAT_API_KEY=v; }\n", "bad"},
		{"a function's declare of a quoted option", "f() { declare \"$x\" SEAT_API_KEY=v; }\n", "bad"},
		{"a function's declare of a built option", "f() { declare -$x SEAT_API_KEY=v; }\n", "bad"},
		{"a function's typeset of a built option", "f() { typeset +$x A=v; }\n", "bad"},
		{"a function's option with a = in the expansion", "f() { declare ${x:-a=b} SEAT_API_KEY=v; }\n", "bad"},
		{"set of a built -o", "set -o$opt\n", "bad"},
		{"set of a built option", "set -$x\n", "bad"},
		{"set of a built +option", "set +$x\n", "bad"},
		{"set of an expansion", "set $x\n", "bad"},
		{"set of a quoted expansion", "set \"$x\"\n", "bad"},
		{"set of an expansion after an option", "set -e $x\n", "bad"},
		{"env of a built name", "env \"$n=v\" cmd\n", "bad"},
		{"env of a built name after a known one", "env A=1 \"$n\"=v cmd\n", "bad"},
		{"env of a quoted name", "env \"SEAT_API_KEY=v\" cmd\n", "SEAT_API_KEY"},
		{"an assignment to the variable another one names", ": \"${!n:=v}\"\n", "bad"},
		{"the same by =", ": ${!n=v}\n", "bad"},
		{"the same with a subscript", ": ${!n[0]:=v}\n", "bad"},
		{"the same by a zsh flag", ": ${(P)n::=v}\n", "bad"},
		{"zsh flags with no end", ": ${(j:" + strings.Repeat("x", maxNameLen) + ":)n::=v}\n", "bad"},
		{"an assigning expansion with a subscript", ": ${SEAT_API_KEY[0]:=v}\n", "SEAT_API_KEY"},
		{"one with an escaped bracket in its subscript", ": ${SEAT_API_KEY[\\]]:=v}\n", "SEAT_API_KEY"},
		{"an indirect one with a subscript that is too long", ": ${!n[" + strings.Repeat("1", maxNameLen) + "]}\n", "bad"},
		{"one with a nested subscript", ": ${SEAT_API_KEY[${a[0]}]:=v}\n", "SEAT_API_KEY"},
		{"one with a subscript that is too long", ": ${SEAT_API_KEY[" + strings.Repeat("1", maxNameLen) + "]:=v}\n", "SEAT_API_KEY"},
		{"zsh's splitting before the name", ": ${=SEAT_API_KEY:=v}\n", "SEAT_API_KEY"},
		{"zsh's ^ and ~ before the name", ": ${^SEAT_API_KEY:=v} ${~~SEAT_AUTH_TOKEN::=v}\n", "SEAT_API_KEY SEAT_AUTH_TOKEN"},

		{"env of the arguments", "env \"$@\"\n", ""},
		{"env of a built name after an option's value", "env -u A -iC /x --unset B \"$n=v\" cmd\n", "bad"},
		{"env of a built name after an expansion", "env $x \"$n=v\" cmd\n", "bad"},
		{"a name for a command that env runs", "env A=b nohup SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"the arguments of a command that env runs", "env LC_ALL=C awk '{ n=NR } END { print n }' /etc/x\n", ""},
		{"the arguments of a command after an option's value", "env -u A awk '{ n=NR }' \"$n=v\"\n", ""},
		{"env of an option with a value", "env --chdir=$d A=$x cmd\n", ""},
		{"export of a function", "export -f my-func\n", ""},
		{"export -p", "export -p\n", ""},
		{"zsh's typeset -T", "typeset -T A a :\n", ""},
		{"zsh's typeset -F", "typeset -F 2 x\n", ""},
		{"an indirect use", "echo ${!n:-x} ${!a[@]} ${!p*}\n", ""},
		{"zsh flags of a use", "echo ${(j.:.)path} ${(%):-%N}\n", ""},
		{"an escaped bracket in a subscript", "echo ${(k)m[(R)\\[*]} ${!m[\\[]}\n", ""},
		{"a subscript of a use", "echo ${a[0]} ${a[0]:-b=c} ${a[$i]}\n", ""},
		{"a function's local", "f() { local \"$1\" \"$2\"; local $x; }\n", ""},
		{"a function's declare", "f() { declare -a \"$n=v\"; }\n", ""},
		{"a function's declare after --", "f() { declare -- \"$n\"; }\n", ""},
		{"a function's declare after a name", "f() { declare a \"$n\"; }\n", ""},
		{"a function's declare -F and -p", "f() { declare -F \"$1\"; declare -p $x; typeset -gf \"$1\"; }\n", ""},
		{"declare -F", "declare -F \"$1\"\n", ""},
		{"typeset -f", "typeset -f $x\n", ""},
		{"readonly -f", "readonly -f \"$x\"\n", ""},
		{"declare -p", "declare -p \"$x\"\n", ""},
		{"declare -p of a known name", "declare -p SEAT_API_KEY\ntypeset -p ZDOTDIR\n", ""},
		{"declare -f of a known name", "declare -f SEAT_API_KEY\nreadonly -f SEAT_API_KEY\n", ""},
		{"declare of a subscript", "declare -a arr[3]\n", ""},
		{"set of parameters after --", "set -- $x\n", ""},
		{"set of a word and an expansion", "set a $x\n", ""},
		{"set of a word that holds an expansion", "set a$x -o \"$y\"\n", ""},
	})
	checkShellForms(t, cshFile, []shellForm{
		{"csh setenv of an expansion", "setenv $n v\n", "bad"},
		{"csh setenv of a built name", "setenv A_${n} v\n", "bad"},
		{"csh setenv of a value", "setenv PATH ${PATH}:/x\n", ""},
		{"csh set of a command's output", "set X=`cmd`\n", ""},
	})
	checkShellForms(t, fishFile, []shellForm{
		{"fish set of an expansion", "set $n v\n", "bad"},
		{"fish set -gx of a built name", "set -gx A_$n v\n", "bad"},
		{"fish set of a command's output", "set (cmd) v\n", "bad"},
		{"fish set -gx of a command's output", "set -gx (cmd)\n", "bad"},
		{"fish set of a name that a command ends", "set -gx A_(cmd) v\n", "bad"},
		{"fish export of an expansion", "export $n\n", "bad"},
		{"fish export of a command's output", "export (cmd)\n", "bad"},
		{"fish export of a name that a command ends", "export A_(cmd)=v\n", "bad"},
		{"fish set of an element", "set -gx SEAT_API_KEY[1] v\n", "SEAT_API_KEY"},
		{"fish set in a command substitution", "echo (set -gx SEAT_API_KEY v)\n", "SEAT_API_KEY"},

		{"fish set -q of an expansion", "set -q $n\nset -q (cmd)\n", ""},
		{"fish set -e of an expansion", "set -e $n\nset -e PATH[(cmd)]\n", ""},
		{"fish set of a value", "set PATH $PATH $d\n", ""},
		{"fish set of a command's output as a value", "set A (cmd)\nset A x(cmd)\n", ""},
		{"fish export of a command's output as a value", "export A=(cmd)\nexport A=x(cmd)/y\n", ""},
	})
}

// A NAME=value among the words of any command counts, whatever the command
// is, and a command behind a word that runs it is read as if it stood alone.
func TestShellArgumentThatSetsAName(t *testing.T) {
	checkShellForms(t, bashFile, []shellForm{
		{"exec env", "exec env SEAT_API_KEY=v cmd\n", "SEAT_API_KEY"},
		{"nohup env", "nohup env \"SEAT_API_KEY=v\" cmd\n", "SEAT_API_KEY"},
		{"a command named by an expansion", "$cmd SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"a command named by a quoted expansion", "\"${cmd}\" SEAT_API_KEY=\"$v\"\n", "SEAT_API_KEY"},
		{"zsh's integer", "integer SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"an argument with a subscript", "integer SEAT_API_KEY[0]=v\n", "SEAT_API_KEY"},
		{"echo", "echo \"SEAT_API_KEY=v\"\n", "SEAT_API_KEY"},
		{"ZDOTDIR for another command", "nohup env ZDOTDIR=/z zsh\n", "bad"},
		{"an assignment to an element", "SEAT_API_KEY[0]=v\n", "SEAT_API_KEY"},
		{"an assignment to a computed element", "SEAT_API_KEY[$i]=v\n", "SEAT_API_KEY"},
		{"a command behind an assignment to an element", "a[0]=v eval x\n", "bad"},
		{"exec -a", "exec -a x env SEAT_API_KEY=v cmd\n", "SEAT_API_KEY"},
		{"exec of an export", "exec export \"$n\"\n", "bad"},
		{"nocorrect export", "nocorrect export \"$n\"\n", "bad"},
		{"noglob eval", "noglob eval x\n", "bad"},
		{"zsh's - before eval", "- eval x\n", "bad"},
		{"time -p eval", "time -p eval x\n", "bad"},
		{"time and a group", "time { export SEAT_API_KEY=v; }\n", "SEAT_API_KEY"},
		{"time and a subshell", "time (eval x)\n", "bad"},
		{"two prefixes", "noglob command -p eval x\n", "bad"},
		{"a source behind exec", "exec . ~/d/k.sh\n", "d/k.sh"},

		{"alias", "alias SEAT_API_KEY=v\n", ""},
		{"command -v", "command -v export SEAT_API_KEY=v\n", ""},
		{"command -V", "command -V export SEAT_API_KEY=v\n", ""},
		{"a name with no value", "echo SEAT_API_KEY\n", ""},
		{"a name in a value", "echo a=SEAT_API_KEY=v\n", ""},
		{"a name in an option", "cmd --SEAT_API_KEY=v\n", ""},
		{"a built name", "echo \"$a=$b\" \"${a}[0]=$b\"\n", ""},
		{"a command named by an expansion alone", "\"$BROWSER\" /x\n", ""},
	})
}

// An assigning expansion counts wherever the shell expands it, and not where
// a quoted delimiter or a backslash keeps it literal; a quote that shells
// read differently, or that is escaped, hides nothing after it.
func TestShellAssigningExpansionWhereverItIsExpanded(t *testing.T) {
	const (
		export = "export SEAT_API_KEY=v\n"
		assign = "${SEAT_API_KEY:=v}"
	)
	checkShellForms(t, bashFile, []shellForm{
		{"a here-document", "cat <<E\na " + assign + "\nE\n", "SEAT_API_KEY"},
		{"a here-document with tabs", "cat <<-E\n\t" + assign + "\n\tE\n", "SEAT_API_KEY"},
		{"the second of two here-documents", "cat <<'E' <<F\n${ZDOTDIR:=x}\nE\n" + assign + "\nF\n", "SEAT_API_KEY"},
		{"a here-document after an escaped backslash", "cat <<E\n\\\\" + assign + "\nE\n", "SEAT_API_KEY"},
		{"a here-document with odd quotes", "cat <<E\nit's \" ` $( ${ ${x\nE\n" + export, "SEAT_API_KEY"},
		{"an indirect one in a here-document", "cat <<E\n${!n:=v}\nE\n", "bad"},
		{"ZDOTDIR in a here-document", "cat <<E\n${ZDOTDIR:=/z}\nE\n", "bad"},
		{"backquotes", "X=`echo " + assign + "`\n", "SEAT_API_KEY"},
		{"backquotes in double quotes", "echo \"`echo \"" + assign + "\"`\"\n", "SEAT_API_KEY"},
		{"an escaped $ in backquotes", "X=`echo \\" + assign + "`\n", "SEAT_API_KEY"},
		{"nested backquotes", "X=`echo \\`echo " + assign + "\\``\n", "SEAT_API_KEY"},
		{"an indirect one in backquotes", "X=`echo ${!n:=v}`\n", "bad"},
		{"ZDOTDIR", ": ${ZDOTDIR:=/z}\n", "bad"},
		{"GLOBIGNORE", ": ${GLOBIGNORE:=x}\n", "bad"},
		{"GLOBIGNORE for another command", "env GLOBIGNORE=x bash\n", "bad"},
		{"GLOBIGNORE in a function's declare -g", "f() { declare -g GLOBIGNORE=x; }\n", "bad"},
		{"in single quotes in a quoted expansion", ": \"${X:-'" + assign + "'}\"\n", "SEAT_API_KEY bad"},
		{"after a lone quote in a quoted expansion", ": \"${X:-it's}\"\n" + export + "echo 'a'\n", "SEAT_API_KEY bad"},
		{"after the only quote of the file", ": \"${X:-it's}\"\n" + export, "SEAT_API_KEY bad"},
		{"after a lone quote behind a substitution in the same quotes", ": \"$(a)${X:-it's}\"\n" + export + "echo 'a'\n", "SEAT_API_KEY bad"},
		{"after a lone quote behind quotes in the same expansion", ": \"${X:-\"a\"it's}\"\n" + export + "echo 'a'\n", "SEAT_API_KEY bad"},
		{"after an escaped quote in a quoted expansion", ": \"${v//$'\\''/x}\"\n" + export, "SEAT_API_KEY bad"},
		{"between two $' in double quotes", "echo \"$'\"\n" + export + "echo \"$'\"\n", "SEAT_API_KEY"},
		{"between two escaped quotes in $'...'", "echo ${v//$'\\''/x}\n" + export + "echo ${v//$'\\''/x}\n", "SEAT_API_KEY"},

		{"a here-document with a delimiter in single quotes", "cat <<'E'\n" + assign + "\nE\n", ""},
		{"a here-document with a delimiter in double quotes", "cat <<\"E\"\n" + assign + "\nE\n", ""},
		{"a here-document with an escaped delimiter", "cat <<\\E\n" + assign + " ${!n:=v}\nE\n", ""},
		{"an escaped $ in a here-document", "cat <<E\n\\" + assign + "\nE\n", ""},
		{"a twice escaped $ in backquotes", "X=`echo \\\\\\" + assign + "`\n", ""},
		{"a setting in a here-document", "cat <<E\nexport SEAT_API_KEY=v\nE\n", ""},
		{"a newline replaced in a quoted expansion", "x=\"${v//$'\\n'/ }\"\n", ""},
		{"a quoted text in a quoted expansion", "x=\"${X:-'a b'}\"\n", ""},
		{"a quoted } in an expansion after a quoted text", "echo \"x\"\nx=${X:-'}'}\n", ""},
		{"a quoted } in an expansion", "x=${X:-'}'}\n", ""},
		{"a quoted program in a quoted substitution", "x=\"$(awk '{ print $1 }' f)\"\n", ""},
		{"a quoted program in a substitution of a quoted expansion", "x=\"${X:-$(awk '{ print $1 }' f)}\"\n", ""},
		{"unset of GLOBIGNORE", "unset GLOBIGNORE\n", ""},
		{"a use of GLOBIGNORE", "echo ${GLOBIGNORE:-x}\n", ""},
		{"a function's local GLOBIGNORE", "f() { local GLOBIGNORE=x; }\n", ""},
		{"a long text of open subscripts", "cat <<E\n" + strings.Repeat("${a[", 1<<18) + "\nE\n", ""},
	})
	checkShellForms(t, fishFile, []shellForm{
		{"between two escaped quotes", "echo 'it\\'s'\n" + "set -gx SEAT_API_KEY v\n" + "echo 'it\\'s'\n", "SEAT_API_KEY"},
		{"between two escaped quotes in a value", "export A=(echo 'it\\'s')\n" + "set -gx SEAT_API_KEY v\n" + "echo 'it\\'s'\n", "SEAT_API_KEY"},
		{"after an escaped backslash", "echo 'a\\\\'\n" + "set -gx SEAT_API_KEY v\n" + "echo 'a'\n", "SEAT_API_KEY"},
		{"GLOBIGNORE", "set -gx GLOBIGNORE x\n", "bad"},
	})
	checkShellForms(t, "etc/environment", []shellForm{{"GLOBIGNORE in an environment file", "GLOBIGNORE=x\n", "bad"}})
	checkShellForms(t, "etc/systemd/system/app.service", []shellForm{{"GLOBIGNORE in a unit", "[Service]\nEnvironment=GLOBIGNORE=x\n", "bad"}})
}

// In a fish file "(cmd)" is a part of a command: what it runs is read as a
// command, and the words after it are still those of the command around it.
func TestShellFishCommandSubstitution(t *testing.T) {
	checkShellForms(t, fishFile, []shellForm{
		{"eval", "eval (cmd)\n", "bad"},
		{"eval of a part", "eval x (cmd)\n", "bad"},
		{"source", "source (cmd | psub)\n", "bad"},
		{"a setting in it", "echo a (set -gx SEAT_API_KEY v)\n", "SEAT_API_KEY"},
		{"env after one", "env (cmd) SEAT_API_KEY=v cmd\n", "SEAT_API_KEY"},
		{"an argument after one", "cmd (cmd) SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"export after a value of one", "export A=x(cmd) SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"a command after one", "echo (cmd); set -gx SEAT_API_KEY v\n", "SEAT_API_KEY"},
		{"a setting in the target of a redirection", "echo x >(true; set -gx SEAT_API_KEY v; echo /tmp/f)\n", "SEAT_API_KEY"},
		{"a setting as the target of a redirection", "cmd <(set -gx SEAT_API_KEY v)\n", "SEAT_API_KEY"},
		{"a command after the target of a redirection", "echo x 2>(cmd); set -gx SEAT_API_KEY v\n", "SEAT_API_KEY"},
		{"a setting in the value of an export", "export A=(set -gx SEAT_API_KEY v)\n", "SEAT_API_KEY"},
		{"a file named !", ">! eval x\n", "bad"},
		{"a name after a value of one", "export A=(cmd) SEAT_API_KEY\n", "SEAT_API_KEY"},
		{"a built name after a value of one", "export A=(cmd)/x \"$n=v\"\n", "bad"},
		{"eval after a value of one", "A=(cmd)/x eval y\n", "bad"},
		{"one that never ends", "export A=(cmd\n", "bad"},
		{"values of more than one", "export A=x(cmd)/y(cmd)z B=(cmd)(cmd)\n", ""},
		{"a setting in an assignment", "A=(set -gx SEAT_API_KEY v) cmd\n", "SEAT_API_KEY"},
		{"a value of XDG_CONFIG_HOME", "export XDG_CONFIG_HOME=(cmd)\n", "xdg"},
		{"a loop over one", "for f in /etc/x (cmd)\nsource $f\nend\n", "source"},

		{"words that are commands after one", "echo (cmd) eval x\necho (cmd) set $n\necho a (cmd (cmd)) eval x\n", ""},
	})
}

// A folder that a command prints cannot be looked into, in fish's PATH too.
func TestFishPathOfACommand(t *testing.T) {
	inc := []Hit{{Kind: KindIncomplete, Path: PathPATH, Detail: "/" + fishFile}}
	ai := testLists().AINames[0]
	runCases(t, []checkCase{
		{"the whole value", func(f *fixture) { f.file(fishFile, "export PATH=(cmd)\n") }, inc},
		{"the end of the value", func(f *fixture) { f.file(fishFile, "export PATH=/usr/bin:(cmd)\n") }, inc},
		{"before a command", func(f *fixture) { f.file(fishFile, "PATH=(cmd) ls\n") }, inc},
		{"a folder before it", func(f *fixture) {
			f.file(fishFile, "export PATH=/srv/x:(cmd)\n")
			f.file("srv/x/"+ai, "x")
		}, append(slices.Clone(inc), Hit{Kind: KindBinary, Path: "/srv/x/" + ai})},
		{"after another value", func(f *fixture) { f.file(fishFile, "export A=(cmd) PATH=$X/a\n") }, inc},
		{"another variable", func(f *fixture) { f.file(fishFile, "export A=(cmd)\n") }, nil},
	}, (*Checker).CheckBinaries)
}

// A command may follow the ]] of a conditional with nothing between them.
func TestShellCommandAfterAConditional(t *testing.T) {
	checkShellForms(t, bashFile, []shellForm{
		{"an export", "if [[ -z $FOO ]] export SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"an eval", "if [[ -r x ]] eval \"$(cat x)\"\n", "bad"},
		{"a group", "if [[ -r x ]] { export SEAT_API_KEY=v }\n", "SEAT_API_KEY"},
		{"the end of a function", "f() { [[ -n $1 ]] }\ndeclare SEAT_API_KEY=v\n", "SEAT_API_KEY"},
		{"a list", "[[ -r x ]] && [[ -n $1 ]] || echo x\nif [[ a == b ]]; then echo; fi\n", ""},
		{"a function's own variable after one", "f() { [[ -n $1 ]] && local SEAT_API_KEY=v; }\n", ""},
	})
}

// A "<(" in a conditional that is not closed before the ]] hides nothing: the
// file is incomplete and the lines after it are read.
func TestShellProcessSubstitutionInAConditional(t *testing.T) {
	const after = "\nexport SEAT_API_KEY=v\ncase x in x) ;; esac\n" // its ) would close the "<("
	checkShellForms(t, bashFile, []shellForm{
		{"not closed before the ]]", "[[ a == [<(] ]]" + after, "SEAT_API_KEY bad"},
		{"a >( not closed before the ]]", "[[ a == [>(] ]]" + after, "SEAT_API_KEY bad"},
		{"not closed, right before the ]]", "[[ a == <( ]]" + after, "SEAT_API_KEY bad"},
		{"not closed, before a ]] and an operator", "[[ a == <( b ]]&& x" + after, "SEAT_API_KEY bad"},
		{"not closed before a ]] on two lines", "[[ a == [<(] ]\\\n]" + after, "SEAT_API_KEY bad"},
		{"with a ]] in it", "[[ -r <([[ a ]] && b) ]]\nexport SEAT_API_KEY=v\n", "SEAT_API_KEY bad"},
		{"not closed at all", "[[ a == <( b ]]\nexport SEAT_API_KEY=v\n", "SEAT_API_KEY bad"},
		{"not closed, in a second conditional", "[[ a == <( b ]]\n[[ a == <( b ]]" + after, "SEAT_API_KEY bad"},
		{"many that are not closed", strings.Repeat("[[ a == <( <( b ]]\n", 1<<15) + "export SEAT_API_KEY=v\n", "SEAT_API_KEY bad"},

		{"a command", "[[ -r <(cmd) ]] && x\n", ""},
		{"a list of commands", "[[ -r <(a; eval b\neval c) && -n $(<(d)) ]] && x\n", ""},
		{"a command with a class in a pattern", "[[ -s <(grep '[[:digit:]]' f) ]] && x\n", ""},
		{"a name after a command", "[[ -r <(a; b) ]]\nexport SEAT_API_KEY=v\n", "SEAT_API_KEY"},
	})
}

// What a command prints or a descriptor holds is no file of the host: a
// source of it cannot be resolved, and one that names nothing cannot be read.
func TestShellSourceOfNoFile(t *testing.T) {
	checkShellForms(t, bashFile, []shellForm{
		{"a process substitution", ". <(cmd)\n", "source"},
		{"the input of a pipe", "cmd | . /dev/stdin\n", "source"},
		{"a descriptor in /dev", ". /dev/fd/3\n", "source"},
		{"a descriptor in /proc", ". /proc/self/fd/0\n", "source"},
		{"an unclean path to one", ". /etc/..//dev/./stdin\n", "source"},
		{"a glob in /dev", ". /dev/fd/*\n", "source"},
		{"in a loop", "for f in ~/d/k.sh /dev/stdin; do . \"$f\"; done\n", "source d/k.sh"},

		{"a pattern of a case", "case $1 in .) ;; source) ;; esac\n", ""},
		{"a name like /dev", ". /devel/x\n. ~/dev/x\n", ""},
	})
	checkShellForms(t, fishFile, []shellForm{
		{"fish's source of a pipe", "cmd | source\n", "bad"},
		{"fish's source of a pipe at the end of the file", "cmd | source", "bad"},
		{"fish's source of a command's output", "source (cmd | psub)\n", "bad"},
		{"fish's source of a pipe, then a command", "cmd | source; and echo x\n", "bad"},
		{"fish's source with a redirection only", "cmd | source 2>/dev/null\n", "bad"},

		{"fish's source of a file, then a redirection", "source ~/d/x.fish 2>/dev/null\n", ""},
		{"fish's source of a file after a redirection", "source 2>/dev/null ~/d/x.fish\n", ""},
		{"a . after a command substitution", "cp (cmd) .\n", ""},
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
