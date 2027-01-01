// Command ataniq runs agents of the user on the user's own machine, each locked
// into a sandbox with one folder. It keeps no process of its own: an agent runs
// as two units of the user's systemd, and every call talks to them and ends.
//
//	ataniq-egress-NAME  the agent's one way to the network
//	ataniq-agent-NAME   the holder, which starts the sandbox with the agent
//
// Package localagent has all that is on the disk, and package holderctl the
// conversation with the holder.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"syscall"
	"time"

	"ataniq/internal/leadholder/buildid"
	"ataniq/internal/localagent"
)

const (
	exitOK    = 0
	exitFail  = 1
	exitUsage = 2
)

// version is what "ataniq version" reports. A build that wants the real number
// sets it with -ldflags "-X main.version=N".
var version = "0.0.0-dev"

const usageText = `Ataniq runs an AI agent on this computer, locked into one folder.

  ataniq new NAME [FOLDER]   make an agent that may work in FOLDER, which must
                             exist (without FOLDER: in a new one, ~/ataniq/NAME)
  ataniq open NAME           start the agent if it is not running, and show it
  ataniq stop NAME           stop the agent; its files stay
  ataniq remove NAME         delete the agent and its sign-in, not its FOLDER
  ataniq list                show your agents and what each is doing
  ataniq version             show the version of Ataniq

Example:  ataniq new notes      then      ataniq open notes

NAME is up to 31 of the characters a-z, 0-9 and -, and begins with a letter.
Closing the window leaves the agent running. The first time, you sign in to
the agent's client on its own screen.

The agent sees its folder and none of your other files, and reaches only its
provider's servers. Treat the files it leaves like a download, and run no git
command in its folder. Nobody outside the project has audited the sandbox.
Ataniq is not made by the provider of the client.
`

// limits are the waits of the command. Tests shorten them.
type limits struct {
	lock   time.Duration // for another command on the same agent: longer than a whole start
	egress time.Duration // for the socket of the network helper
	refuse time.Duration // for all that the network helper is asked before a start
	start  time.Duration // for the holder: longer than the time limit of the sandbox's checks
	answer time.Duration // for a holder that runs and does not answer
	stop   time.Duration // for a holder that was asked to stop
	poll   time.Duration
}

var realLimits = limits{
	lock: 150 * time.Second, egress: 10 * time.Second, refuse: 5 * time.Second, start: 90 * time.Second,
	answer: 10 * time.Second, stop: 15 * time.Second, poll: 100 * time.Millisecond,
}

// app is the command with what it needs from outside.
type app struct {
	in          io.Reader
	out, errout io.Writer
	getenv      func(string) string
	uid         int
	units       units
	host        host
	build       func() (*buildid.Checker, error)
	lim         limits

	store *localagent.Store
}

// usageError is a command line that means nothing. It never repeats an argument.
type usageError string

func (e usageError) Error() string { return string(e) }

// ignoreQuit drops the signal of Ctrl+\, the key that a window of an agent begins
// its commands with. Pressed before the window is there, it would end this
// program with a trace of its goroutines. The console gets the usual signals
// back, as every program that is started or takes this one's place.
func ignoreQuit() { signal.Notify(make(chan os.Signal, 1), syscall.SIGQUIT) }

func main() {
	ignoreQuit()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	a := &app{
		in: os.Stdin, out: os.Stdout, errout: os.Stderr, getenv: os.Getenv, uid: os.Geteuid(),
		units: systemd{runProgram}, host: realHost{}, build: buildid.NewChecker, lim: realLimits,
	}
	code := a.run(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}

func (a *app) run(ctx context.Context, args []string) int {
	err := a.dispatch(ctx, args)
	var usage usageError
	switch {
	case err == nil:
		return exitOK
	case errors.As(err, &usage):
		fmt.Fprintf(a.errout, "ataniq: %s\n\n%s", usage, usageText)
		return exitUsage
	}
	keep := ""
	var list notReady
	if errors.As(err, &list) {
		keep = "\n"
	}
	fmt.Fprintf(a.errout, "ataniq: %s\n", visible(err.Error(), keep))
	return exitFail
}

func (a *app) dispatch(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return usageError("say what to do")
	}
	verb, rest := args[0], args[1:]
	for _, arg := range args {
		if arg == "--help" || arg == "-h" || verb == "help" {
			fmt.Fprint(a.out, usageText)
			return nil
		}
	}
	least, most, wrong := 1, 1, usageError(`"`+verb+`" needs one agent's name`)
	switch verb {
	case "new":
		most, wrong = 2, `"new" needs a name for the agent and, if you like, one folder`
	case "open", "stop", "remove":
	case "list", "version", "--version":
		least, most, wrong = 0, 0, `"list" and "version" take nothing after them`
	default:
		return usageError("there is no such command")
	}
	if len(rest) < least || len(rest) > most {
		return wrong
	}
	if verb == "version" || verb == "--version" {
		fmt.Fprintf(a.out, "ataniq %s\n", version)
		return nil
	}
	if a.uid == 0 {
		return errors.New("Ataniq does not run as root: use it from your own account, without sudo")
	}
	var err error
	if a.store, err = localagent.Open(a.getenv); err != nil {
		return err
	}
	switch verb {
	case "new":
		folder := ""
		if len(rest) == 2 {
			// An empty word is most often an unset variable. The store would
			// take it for the default folder.
			if folder = rest[1]; folder == "" {
				return usageError("the folder's name is empty")
			}
			if !path.IsAbs(folder) {
				here, err := os.Getwd()
				if err != nil {
					return fmt.Errorf("the folder you are in cannot be found (%v): name the agent's folder by its whole path", err)
				}
				folder = path.Join(here, folder)
			}
		}
		return a.newAgent(rest[0], folder)
	case "open":
		return a.open(ctx, rest[0])
	case "stop":
		return a.stop(ctx, rest[0])
	case "remove":
		return a.remove(ctx, rest[0])
	}
	return a.list()
}

// load is the store's Load, with the next step for a name that no agent has.
func (a *app) load(name string) (localagent.Agent, error) {
	ag, err := a.store.Load(name)
	if errors.Is(err, localagent.ErrNoAgent) {
		err = fmt.Errorf("%w. See yours with: ataniq list. Make this one with: ataniq new %s", err, name)
	}
	return ag, err
}
