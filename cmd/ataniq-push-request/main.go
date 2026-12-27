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
	"ataniq/internal/pushrequest"
)

const usage = `usage: ataniq-push-request --settings FILE COMMAND

  check              make the checks that need this machine only
  push               make all checks, then the push
  push again COMMIT  start the test workflow again for a pushed commit whose
                     run gave no verdict
  verdict [COMMIT]   ask GitHub how the noted pushes and runs stand
  status [COMMIT]    show what the journal holds

FILE is an absolute path. COMMIT is a full commit id. Each outcome is one line
of JSON. The exit status is 0 when every outcome is a success, 1 when one is
not, 2 for a wrong call or settings file, 3 when the program had to stop.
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
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprint(stdout, usage)
		return exitOK
	}
	if len(args) < 3 || args[0] != "--settings" {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	command := parse(args[2:])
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
		err = command(ctx, program)
	}
	if err != nil {
		complain(err)
		return exitStopped
	}
	return status
}

// parse returns the command that the words name, or nil. The words are fixed,
// and the only other thing a command takes is a full commit id.
func parse(words []string) func(context.Context, *pushrequest.Program) error {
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
		return func(ctx context.Context, p *pushrequest.Program) error { return p.Push(ctx) }
	case again && commit != "":
		return func(ctx context.Context, p *pushrequest.Program) error { return p.Again(ctx, commit) }
	case name == "verdict":
		return func(ctx context.Context, p *pushrequest.Program) error { return p.Verdict(ctx, commit) }
	case name == "status":
		return func(_ context.Context, p *pushrequest.Program) error { return p.Status(commit) }
	}
	return nil
}
