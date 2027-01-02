// Command ataniq runs agents of the user on the user's own machine, each locked
// into a sandbox with one folder. It keeps no process of its own: an agent runs
// as two units of the user's systemd, and every call talks to them and ends.
//
//	ataniq-egress-NAME  the agent's one way to the network
//	ataniq-agent-NAME   the holder, which starts the sandbox with the agent
//
// A third unit, ataniq-job-NAME, is there while the agent does a job. It runs this
// command, which starts the other two, watches them and records how the job ended.
// While an agent has a job, the timer ataniq-jobs.timer of the package calls this
// command each minute, and that starts the jobs that are due.
//
// Both take what the agent may reach from its record when they start. So a change
// by "ataniq access" holds the lock that a start holds, stops nothing, and counts
// from the next start. The same goes for "ataniq key", but the helper reads the key
// itself anew for each request.
//
// "ataniq phone" is package phonesetup: it sets up the service with which the user
// answers the agents, and no agent.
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
	"strings"
	"syscall"
	"time"

	"ataniq/internal/leadholder/buildid"
	"ataniq/internal/localagent"
	"ataniq/internal/phonesetup"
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

  ataniq new NAME [FOLDER]   make an agent for FOLDER, or a new ~/ataniq/NAME
  ataniq open NAME [--fresh]   start or show the agent [in a new conversation]
  ataniq access NAME         show what the agent may reach on the web
  ataniq access NAME web off|search|on   let it search, or open every website
  ataniq access NAME add|remove SITE     let it open one website, or no longer
  ataniq key NAME [set|remove]   say if it has an API key, set one or delete it
  ataniq schedule NAME       let it work at set times: ataniq schedule --help
  ataniq phone               answer agents on your phone: ataniq phone --help
  ataniq stop NAME           stop the agent; its files stay
  ataniq remove NAME         delete the agent and its sign-in, not its FOLDER
  ataniq list                show your agents and what each is doing
  ataniq version             show the version of Ataniq

Example:  ataniq new notes      then      ataniq open notes
NAME is up to 31 of the characters a-z, 0-9 and -, and begins with a letter.
Closing the window leaves the agent running. Without an API key, sign in there.

The agent sees its folder and none of your other files. It reaches only its
provider's servers, unless you allow more: see above, or new --web search|on.
Treat its files like a download, and run no git command in its folder. Nobody
outside the project has audited the sandbox. The provider did not make Ataniq.
`

// limits are the waits of the command. Tests shorten them.
type limits struct {
	lock   time.Duration // for another command on the same agent: longer than a whole start
	egress time.Duration // for the socket of the network helper
	refuse time.Duration // for all that the network helper is asked before a start
	start  time.Duration // for the holder: longer than the time limit of the sandbox's checks
	answer time.Duration // for a holder that runs and does not answer
	stop   time.Duration // for a holder that was asked to stop
	watch  time.Duration // between two looks at a job that runs
	poll   time.Duration
}

var realLimits = limits{
	lock: 150 * time.Second, egress: 10 * time.Second, refuse: 5 * time.Second, start: 90 * time.Second,
	answer: 10 * time.Second, stop: 15 * time.Second, poll: 100 * time.Millisecond, watch: time.Second,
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
	now         func() time.Time // the time of the day, in the time zone of the computer
	tool        runTool
	lim         limits

	store *localagent.Store
}

// runTool runs a program for "ataniq phone".
type runTool func(ctx context.Context, argv ...string) (phonesetup.Result, error)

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
		tool: phonesetup.RunProgram,
		// Without Go's own clock, which stands still while the computer sleeps. The
		// network helper counts the time of the questions in the same way.
		now: func() time.Time { return time.Now().Round(0) },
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
		fmt.Fprintf(a.errout, "ataniq: %s\n\n%s", usage, helpOf(args))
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

// helpOf is the help for a command line.
func helpOf(args []string) string {
	if len(args) > 0 && args[0] == "help" {
		args = args[1:]
	}
	if len(args) > 0 {
		switch args[0] {
		case "schedule":
			return scheduleText
		case "phone":
			return phonesetup.Usage
		}
	}
	return usageText
}

func (a *app) dispatch(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return usageError("say what to do")
	}
	verb, rest := args[0], args[1:]
	for _, arg := range args {
		if arg == "--help" || arg == "-h" || verb == "help" {
			fmt.Fprint(a.out, helpOf(args))
			return nil
		}
	}
	least, most, wrong := 1, 1, usageError(`"`+verb+`" needs one agent's name`)
	web, fresh := localagent.WebOff, false
	var c change
	what := "" // of "key"
	var p plan
	var err error
	switch verb {
	case "new":
		if rest, web, err = newOptions(rest); err != nil {
			return err
		}
		most, wrong = 2, `"new" needs a name for the agent and, if you like, one folder`
	case "access":
		if len(rest) > 0 {
			if c, err = accessChange(rest[1:]); err != nil {
				return err
			}
			most = len(rest)
		}
	case "key":
		if len(rest) > 0 {
			if what, err = keyChange(rest[1:]); err != nil {
				return err
			}
			most = len(rest)
		}
	case "schedule":
		if len(rest) > 0 {
			if p, err = schedulePlan(rest[1:]); err != nil {
				return err
			}
			most = len(rest)
		}
	case "open":
		if rest, fresh, err = openOptions(rest); err != nil {
			return err
		}
	case "phone":
		least, most = 0, len(rest) // phonesetup reads them
	// The next two are for units, and not in the usage text.
	case "run-due":
		least, most, wrong = 0, 0, `"run-due" takes nothing after it`
	case "run-job":
		least, most, wrong = 2, 2, `"run-job" needs an agent's name and a job's id`
	case "stop", "remove":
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
	if verb == "phone" {
		return a.phone(ctx, rest)
	}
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
		return a.newAgent(ctx, rest[0], folder, web)
	case "access":
		return a.access(ctx, rest[0], c)
	case "key":
		return a.key(ctx, rest[0], what)
	case "schedule":
		return a.schedule(rest[0], p)
	case "open":
		return a.open(ctx, rest[0], fresh)
	case "run-due":
		return a.startDue(ctx)
	case "run-job":
		return a.runJob(ctx, rest[0], rest[1])
	case "stop":
		return a.stop(ctx, rest[0])
	case "remove":
		return a.remove(ctx, rest[0])
	}
	return a.list()
}

// phone does what the words after "phone" say. It needs no agent.
func (a *app) phone(ctx context.Context, words []string) error {
	err := phonesetup.Run(ctx, words, phonesetup.World{
		In: a.in, Out: a.out, Terminal: a.host.Terminal, Getenv: a.getenv, Run: a.tool, Now: a.now, After: time.After,
	})
	var usage phonesetup.UsageError
	if errors.As(err, &usage) {
		return usageError(usage)
	}
	return err
}

// openOptions takes the option out of the words after "open".
func openOptions(words []string) (names []string, fresh bool, err error) {
	for _, word := range words {
		switch {
		case !strings.HasPrefix(word, "-"):
			names = append(names, word)
		case word != "--fresh":
			return nil, false, usageError(`"open" has no option but --fresh`)
		case fresh:
			return nil, false, usageError("--fresh is there twice")
		default:
			fresh = true
		}
	}
	return names, fresh, nil
}

// newOptions takes the options out of the words after "new".
func newOptions(words []string) (names []string, web string, err error) {
	given := false
	for i := 0; i < len(words); i++ {
		option, level, joined := strings.Cut(words[i], "=")
		switch {
		case !strings.HasPrefix(option, "-"):
			names = append(names, words[i])
			continue
		case option != "--web":
			return nil, "", usageError(`"new" has no option but --web. Put ./ before a folder whose name begins with -`)
		case given:
			return nil, "", usageError("--web is there twice")
		case !joined && i+1 < len(words):
			i++
			level = words[i]
		}
		if web, given = webLevel(level); !given {
			return nil, "", usageError("--web needs one of the words search and on")
		}
	}
	return names, web, nil
}

// noAgent adds the next step to a refusal of a name that no agent has, or of an agent
// whose API key is gone.
func noAgent(err error, name string) error {
	switch {
	case errors.Is(err, localagent.ErrNoAgent):
		err = fmt.Errorf("%w. See yours with: ataniq list. Make this one with: ataniq new %s", err, name)
	case errors.Is(err, localagent.ErrNoKey):
		err = fmt.Errorf("%w. For the one: ataniq key %s set. For the other: ataniq key %s remove", err, name, name)
	}
	return err
}

// load is the store's Load, with the next step of noAgent.
func (a *app) load(name string) (localagent.Agent, error) {
	ag, err := a.store.Load(name)
	return ag, noAgent(err, name)
}
