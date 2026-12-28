package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"ataniq/internal/exchange/exchangeconnect"
	"ataniq/internal/exchange/gitenv"
	"ataniq/internal/exchange/mailboxconnect"
	"ataniq/internal/exchange/sandboxplan"
	"ataniq/internal/intake"
	"ataniq/internal/intake/policy"
	"ataniq/internal/intake/verify"
)

// The exit statuses of the command.
const (
	exitOK      = 0
	exitRefused = 1 // a refusal that the owner can act on
	exitUsage   = 2
	exitFailed  = 3 // any other failure
)

// program is the name in messages.
const program = "ataniq-intake"

// deps is what run needs from the outside. Tests give fakes.
type deps struct {
	// Git is the git executable. A zero Git means none was found.
	Git gitenv.Git
	// LoadPlanner reads the sandbox template at a path and returns the
	// planner it describes and the bytes it parsed, whose SHA-256 a policy
	// names.
	LoadPlanner func(path string) (sandboxplan.Planner, []byte, error)
	// LoadPolicy reads the policy file at a path. Nil means policy.Load,
	// which wants the file and its folder owned by root. Tests only give
	// one, to read a policy from a folder the test user owns; main leaves
	// it nil.
	LoadPolicy func(path string) (*policy.Policy, error)
	// Runner starts the verification command. Nil means verify.ExecRunner.
	Runner verify.Runner
	// Now gives the time of an intake record. Nil means time.Now.
	Now func() time.Time
	// Integrate moves the upstream branch. Nil means intake.Integrate. Tests
	// give a wrapper that adds the warnings and errors that the real call
	// returns only when something fails that a test cannot make fail.
	Integrate func(context.Context, intake.Source, intake.IntegrateRequest) (intake.IntakeRecord, error)
	// PutVerification stores a verification record. Nil means
	// (*intake.Store).PutVerification. Tests use it as Integrate.
	PutVerification func(*intake.Store, string, verify.Result, []verify.Gate) (intake.VerificationRecord, error)
	// Chmod sets the mode of the mirrors folder that init made. Nil means
	// os.Chmod. Tests give one that fails, or that loses the setgid bit as
	// the kernel does for a caller outside the folder's group.
	Chmod func(string, os.FileMode) error
	// ConnectTestFields, when set, is called with the configuration that
	// connect built from its flags, before the call of exchangeconnect.Run,
	// so that a test can set the fields of exchangeconnect.Config that only
	// tests set. main leaves it nil, and nothing else reaches those fields.
	ConnectTestFields func(*exchangeconnect.Config)
	// DeliverTestFields is the same for deliver and mailboxconnect.Config.
	DeliverTestFields func(*mailboxconnect.Config)
}

// loadPolicy reads a policy file through the dependencies.
func (d deps) loadPolicy(path string) (*policy.Policy, error) {
	if d.LoadPolicy != nil {
		return d.LoadPolicy(path)
	}
	return policy.Load(path)
}

// integrate calls the integration of the dependencies.
func (d deps) integrate(ctx context.Context, src intake.Source, req intake.IntegrateRequest) (intake.IntakeRecord, error) {
	if d.Integrate != nil {
		return d.Integrate(ctx, src, req)
	}
	return intake.Integrate(ctx, src, req)
}

// putVerification stores a verification record through the dependencies.
func (d deps) putVerification(st *intake.Store, project string, res verify.Result, gates []verify.Gate) (intake.VerificationRecord, error) {
	if d.PutVerification != nil {
		return d.PutVerification(st, project, res, gates)
	}
	return st.PutVerification(project, res, gates)
}

// chmod sets a mode through the dependencies.
func (d deps) chmod(path string, mode os.FileMode) error {
	if d.Chmod != nil {
		return d.Chmod(path, mode)
	}
	return os.Chmod(path, mode)
}

// env is what one call of run works with.
type env struct {
	ctx    context.Context
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
	deps   deps
}

// usageError is an error in the arguments. It ends in exit status 2.
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error {
	return &usageError{msg: fmt.Sprintf(format, args...)}
}

// run is the whole command. Only connect, serve, mail-serve and classify read
// stdin. The first two are the halves of a remote fetch, and their standard
// streams carry git's stream; those of mail-serve are the connection of a
// mailbox delivery; classify reads the records of a merge that git wrote to a
// file. The other subcommands never read it: the command is not
// interactive and the sign-off is what the owner types as arguments.
func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, d deps) int {
	e := &env{ctx: ctx, stdin: stdin, stdout: stdout, stderr: stderr, deps: d}
	if len(args) == 0 {
		fmt.Fprint(stdout, usageText)
		return exitOK
	}
	name, rest := args[0], args[1:]
	switch name {
	case "help", "-h", "-help", "--help":
		return e.help(rest)
	}
	cmd, ok := commands[name]
	if !ok {
		fmt.Fprintf(stderr, "%s: unknown subcommand %s\nRun '%s help' for the usage.\n", program, quote(name), program)
		return exitUsage
	}
	return cmd(e, args[1:])
}

// commands maps a subcommand to its function.
var commands = map[string]func(e *env, args []string) int{
	"init":       (*env).cmdInit,
	"fetch":      (*env).cmdFetch,
	"branches":   (*env).cmdBranches,
	"review":     (*env).cmdReview,
	"verify":     (*env).cmdVerify,
	"integrate":  (*env).cmdIntegrate,
	"connect":    (*env).cmdConnect,
	"serve":      (*env).cmdServe,
	"classify":   (*env).cmdClassify,
	"deliver":    (*env).cmdDeliver,
	"mail-serve": (*env).cmdMailServe,
}

// help prints the usage of the command or of one subcommand.
func (e *env) help(args []string) int {
	switch len(args) {
	case 0:
		fmt.Fprint(e.stdout, usageText)
		return exitOK
	case 1:
		if u, ok := subUsage[args[0]]; ok {
			fmt.Fprint(e.stdout, u)
			return exitOK
		}
	}
	fmt.Fprintf(e.stderr, "%s: help: no such subcommand\nRun '%s help' for the usage.\n", program, program)
	return exitUsage
}

// listFlag is a flag that may be repeated.
type listFlag []string

func (l *listFlag) String() string     { return "" }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

// flagSet makes the flag set of a subcommand. The flag package prints
// nothing: this file prints every diagnostic itself.
func flagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(program+" "+name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	return fs
}

// common holds the two flags that every subcommand with a state root has, and
// what a subcommand's own flags ask of the state root.
type common struct {
	state, project string
	// readers is init --readers: the state root must have exactly the mode
	// that root prepares for it, readersMode.
	readers bool
	// owner is --state-owner, which only the subcommands that read have: the
	// state root and the mirror belong to that account and are read only.
	owner accountFlag
}

func (c *common) bind(fs *flag.FlagSet) {
	fs.StringVar(&c.state, "state", "", "")
	fs.StringVar(&c.project, "project", "", "")
}

// bindOwner adds --state-owner. A subcommand that writes into the state must
// not call it: there the flag is unknown.
func (c *common) bindOwner(fs *flag.FlagSet) { fs.Var(&c.owner, "state-owner", "") }

// parse parses the arguments of a subcommand. When done is true the caller
// returns code at once: for -h the usage is printed and the code is 0, for an
// error in the flags the diagnostic is printed and the code is 2.
func (e *env) parse(name string, fs *flag.FlagSet, args []string) (code int, done bool) {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(e.stdout, subUsage[name])
			return exitOK, true
		}
		return e.fail(name, usagef("%s", err.Error())), true
	}
	if fs.NArg() > 0 {
		return e.fail(name, usagef("unexpected argument %s", quote(fs.Arg(0)))), true
	}
	return 0, false
}

// need returns a usage error that names the flags that are required and
// empty. The pairs are a flag name and its value.
func need(pairs ...string) error {
	var missing []string
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] == "" {
			missing = append(missing, "--"+pairs[i])
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return usagef("missing required flags: %s", joinWords(missing))
}

func joinWords(w []string) string {
	out := ""
	for i, s := range w {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}
