// Command ataniq-push-request checks one request of a managed lead and then
// sends the collected commit that it names to GitHub.
//
// A managed lead works in a sandbox and cannot reach GitHub. ataniq-intake
// collects its commits into a bare mirror outside, and this program is the one
// way on from there. It trusts git and GitHub and never the lead's word. The
// account of the coordinating lead runs it, outside every sandbox. See
// docs/push-request.md, and package pushrequest for the checks.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"

	"ataniq/internal/exchange/boundedexec"
	"ataniq/internal/exchange/gitenv"
	"ataniq/internal/exchange/leadtext"
	"ataniq/internal/exchange/mailboxwire"
	"ataniq/internal/intake/policy"
	"ataniq/internal/pushrequest"
)

const usage = `usage: ataniq-push-request --settings FILE [--results DIR] COMMAND

  check              make the checks that need this machine only
  push [NONCE]       make all checks, then the push. With NONCE only when the
                     newest request has this nonce
  push again COMMIT  start the test workflow again for a pushed commit whose
                     run gave no verdict
  verdict [COMMIT]   ask GitHub how the noted pushes, deletions and runs stand
  status [COMMIT]    show what the journal holds

FILE is an absolute path. COMMIT is a full commit id. NONCE is the one of a
request, 32 lower-case hex digits. Each outcome is one line
of JSON. With --results, for push, push again and verdict only, the program also
writes a file for the mailbox of the lead for each outcome of a request. DIR is
the absolute path of a folder of your own with mode 0700. The exit status is 0
when every outcome is a success or branch-kept, 1 when one is not, 2 for a wrong
call, settings file or DIR, 3 when the program had to stop or could not write a
result.
`

// The exit statuses.
const (
	exitOK      = 0
	exitRefused = 1
	exitUsage   = 2
	exitStopped = 3
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), boundedexec.StopSignals()...)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

// run is main with its streams as arguments.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return runWith(ctx, args, stdout, stderr, nil)
}

// runWith is run with another way to read the intake policy, for tests only.
// With nil it is a file of root.
func runWith(ctx context.Context, args []string, stdout, stderr io.Writer, load func(string) (*policy.Policy, error)) int {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprint(stdout, usage)
		return exitOK
	}
	if len(args) < 3 || args[0] != "--settings" {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	words, results := args[2:], ""
	withResults := words[0] == "--results"
	if withResults {
		if len(words) < 3 || !givesResults(words[2]) {
			fmt.Fprint(stderr, usage)
			return exitUsage
		}
		results, words = words[1], words[2:]
	}
	command := parse(words)
	if command == nil {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	// An error can name a file or a key of a file. It is escaped like all text
	// that this program did not write itself.
	complain := func(err error) {
		text, _ := leadtext.Line(err.Error(), 2000)
		fmt.Fprintln(stderr, "ataniq-push-request: "+text)
	}
	settings, err := pushrequest.LoadSettings(args[1])
	if err != nil {
		complain(err)
		return exitUsage
	}
	status := exitOK
	program, err := pushrequest.New(settings, func(o pushrequest.Outcome) error {
		if !o.OK() {
			status = exitRefused
		}
		return json.NewEncoder(stdout).Encode(o)
	})
	if err == nil {
		program.LoadPolicy = load
		if withResults {
			if err := program.WriteResults(results); err != nil {
				complain(err)
				return exitUsage
			}
		}
		err = command(ctx, program)
	}
	if err != nil {
		complain(err)
		status = exitStopped
	}
	if program != nil {
		if err := program.ResultsErr(); err != nil {
			complain(err)
			status = exitStopped
		}
	}
	return status
}

// givesResults reports whether the command with this first word has outcomes
// for the lead. check and status only show the operator something.
func givesResults(name string) bool { return name == "push" || name == "verdict" }

// parse returns the command that the words name, or nil. The words are fixed,
// and the only other things a command takes are a full commit id and the nonce
// of a request.
func parse(words []string) func(context.Context, *pushrequest.Program) error {
	if len(words) == 2 && words[0] == "push" && mailboxwire.ValidNonce(words[1]) {
		return func(ctx context.Context, p *pushrequest.Program) error { return p.Push(ctx, words[1]) }
	}
	commit, name := "", words[0]
	again := name == "push" && len(words) == 3 && words[1] == "again"
	if again {
		words = words[1:]
	}
	switch {
	case len(words) == 2 && len(words[1]) == 40 && gitenv.IsObjectID(words[1]):
		commit = words[1]
	case len(words) != 1:
		return nil
	}
	switch {
	case name == "check" && commit == "":
		return func(ctx context.Context, p *pushrequest.Program) error { return p.Check(ctx) }
	case name == "push" && commit == "":
		return func(ctx context.Context, p *pushrequest.Program) error { return p.Push(ctx, "") }
	case again && commit != "":
		return func(ctx context.Context, p *pushrequest.Program) error { return p.Again(ctx, commit) }
	case name == "verdict":
		return func(ctx context.Context, p *pushrequest.Program) error { return p.Verdict(ctx, commit) }
	case name == "status":
		return func(_ context.Context, p *pushrequest.Program) error { return p.Status(commit) }
	}
	return nil
}
