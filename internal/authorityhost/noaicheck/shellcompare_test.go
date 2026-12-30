package noaicheck

import (
	"context"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// shellScript makes a small script of the forms whose words a shell and the
// check may tell apart differently: redirections with a descriptor or a target
// like one, here-documents with such a delimiter, assignments that are quoted,
// braces, conditionals, and words that run a command. Its last command sets
// SEAT_API_KEY or sources a file that does. Most are no valid script for a shell.
//
// A [[ that is not closed comes only where it is no reserved word for bash. dash
// knows no [[ at all, and the check reads a file as bash does there.
func shellScript(r *rand.Rand) string {
	pick := func(s ...string) string { return s[r.IntN(len(s))] }
	var b strings.Builder
	var delims []string
	begun := false // the command, for bash too: a [[ is a word
	target := func() string { return pick("f", "f", " f", "10", "{k}", "1") }
	redir := func() string {
		begun = true
		return pick(">", ">>", "<", "<>", ">|", ">&", "<&", "&>", "&>>") + target()
	}
	end := func(sep string) {
		b.WriteString(sep)
		begun = false
		if sep != "\n" {
			return
		}
		for _, d := range delims {
			b.WriteString(pick("b\n", "}\n", "x {\n", "") + d + "\n")
		}
		delims = nil
	}
	word := func() {
		switch r.IntN(9) {
		case 0, 1:
			b.WriteString(pick("", "", "1", "2", "10", "{k}") + redir())
			if r.IntN(4) == 0 {
				b.WriteString(redir())
			}
		case 2:
			d := pick("E", "10", "{E}", "1")
			delims = append(delims, d)
			begun = true
			b.WriteString(pick("<<", "<<-") + pick(d, d, "'"+d+"'"))
			if r.IntN(2) == 0 {
				b.WriteString(redir())
			}
		case 3, 4:
			b.WriteString(pick("'A=1'", `\A=1`, `"A=1"`, "A=1", "A[0]=1", "'A[0]=1'", "A[0]'=1'", "A\\\n=1"))
			begun = true
		case 5:
			b.WriteString("{")
		case 6:
			if begun {
				b.WriteString(pick("[[", "[[ x ||", "[[ x ||", "[[ a && b ]]"))
			} else {
				b.WriteString(pick("'[[' x ||", "[[ a && b ]]"))
			}
			begun = false
		default:
			w := pick(":", "command", "exec", "eval", "time", "!", "}", "<( )", ">( )", "function g", "g()", ".", "export",
				"'{'", `\{`, "'}'", "'time'", "'!'", "'function' g", "then", "x", "time -p", "time -p#")
			begun = begun || w == ":" || w == "command" || w == "x"
			b.WriteString(w)
		}
	}
	if r.IntN(2) == 0 {
		b.WriteString("f() { ")
	}
	for range 1 + r.IntN(5) {
		word()
		switch r.IntN(6) {
		case 0, 1:
			end("\n")
		case 2:
			end("; ")
		default:
			b.WriteString(" ")
		}
	}
	if r.IntN(2) == 0 {
		end(pick("\n", "\n", "\n}\n"))
		for len(delims) > 0 { // behind "\n}\n"
			end("\n")
		}
	}
	b.WriteString(pick("export SEAT_API_KEY=v", "declare SEAT_API_KEY=v", ". ./k.sh", "command . ./k.sh", "eval SEAT_API_KEY=v"))
	end("\n")
	b.WriteString(pick("", "", "f\n", "10\n", "}\n"))
	return b.String()
}

// Where bash or dash runs a generated script so far that the key is set, the
// check reports the key or the source, or that the file is incomplete. The
// shells run nothing but these scripts, in a temporary folder and with a PATH
// that names an empty one.
func TestShellReadsAsTheShellsDo(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	var scripts []string
	seen := map[string]bool{}
	for range 1500 {
		if s := shellScript(r); !seen[s] {
			seen[s] = true
			scripts = append(scripts, s)
		}
	}
	ran := false
	for _, shell := range []string{"bash", "dash"} {
		sh, err := exec.LookPath(shell)
		if err != nil {
			continue
		}
		ran = true
		t.Run(shell, func(t *testing.T) {
			t.Parallel()
			set := shellsThatSet(t, sh, scripts)
			if len(set) < 100 {
				t.Errorf("%d of %d scripts set the key: too few to compare", len(set), len(scripts))
			}
			missed := 0
			for _, i := range set {
				p := parseEnv(syntaxShell, scripts[i], false)
				if p.bad || slices.Contains(p.names, "SEAT_API_KEY") || slices.ContainsFunc(p.sourced, func(w srcWord) bool { return w.lit == "./k.sh" }) {
					continue
				}
				if missed++; missed <= 10 {
					t.Errorf("%s sets the key and the check reports nothing:\n%s", shell, scripts[i])
				}
			}
			t.Logf("%d scripts, %d set the key, %d missed", len(scripts), len(set), missed)
		})
	}
	if !ran {
		t.Skip("neither bash nor dash is here")
	}
}

// shellsThatSet runs each script in a subshell of the shell sh and returns the
// numbers of those that leave SEAT_API_KEY set.
func shellsThatSet(t *testing.T, sh string, scripts []string) []int {
	t.Helper()
	dir := t.TempDir()
	write := func(name, text string, mode fs.FileMode) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	empty := filepath.Join(dir, "empty")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	write("f", "", 0o644)
	write("k.sh", "SEAT_API_KEY=v\n", 0o444)
	var numbers strings.Builder
	for i, s := range scripts {
		write(fmt.Sprintf("s%d", i), s, 0o444)
		fmt.Fprintf(&numbers, " %d", i)
	}
	write("run", "for i in"+numbers.String()+"\ndo ( . ./s$i; [ -n \"$SEAT_API_KEY\" ] && : >set$i )\ndone\n", 0o444)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, sh, "./run")
	cmd.Dir, cmd.Env = dir, []string{"PATH=" + empty}
	cmd.WaitDelay = time.Second
	_ = cmd.Run() // its status is that of the last script
	if ctx.Err() != nil {
		t.Fatalf("%s did not end: %v", sh, ctx.Err())
	}
	var set []int
	for i := range scripts {
		if _, err := os.Stat(filepath.Join(dir, fmt.Sprintf("set%d", i))); err == nil {
			set = append(set, i)
		}
	}
	return set
}
