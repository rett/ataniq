package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/leaddaemon"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadunit"
	"ataniq/internal/leadunit/systemdmgr"
)

// version is what the daemon reports. The repository's VERSION file cannot be
// embedded from this folder (go:embed does not reach a parent folder), so a
// build that wants the real number sets it with -ldflags "-X main.version=N".
var version = leaddaemon.DefaultVersion

var usage = baseUsage + canaryUsage

// usageText is what the daemon's own commands print as their usage: the usage,
// and in the dev launch build its paragraph on run --managed
// (devManagedUsage, empty in every other build).
func usageText() string { return usage + devManagedUsage }

const projectHomeUsage = "ataniqd project-home --state-dir DIR --home self|AUTHORITY [--replace] [--confirm-self] PROJECT"

const baseUsage = `usage: ataniqd run [--state-dir DIR] [--runtime-dir DIR]
       ataniqd run --managed CONFIG
       ataniqd check-legacy-rollback --managed CONFIG
       ataniqd check-key-add-rollback --managed CONFIG
       ataniqd init --managed [--state-dir DIR] [--label TEXT]
       ataniqd init [--state-dir DIR] [--label TEXT | --restored [--leave-old-journal]]
       ` + projectHomeUsage + `
       ` + identityUsage + `
       ataniqd status [--socket PATH] [--json]
       ataniqd version
       ` + activationUsage + `
       ` + adminUsage + `

The ordinary run mode is read-only. With no flags or only the directory flags,
the daemon answers hello and status. It starts, stops and manages no unit and
defines no lead in this mode.
The release build refuses run --managed CONFIG with managed-not-ready (exit
10); builds with trial tags refuse it at exit 2. The dev launch build
composes it on the scratch machine only. Other run flags or an invalid CONFIG
are refused at exit 2.

  check-legacy-rollback   check a stopped managed gate before installing a daemon
                          that predates enrollment checks (0 only for a pristine list).
                          Runs even in builds that refuse managed mode. Requires an
                          existing state folder and daemon lock and writes neither.
  check-key-add-rollback  check the stopped gate as the daemon user. Refuse
                          rollback if key-add.used or a key-add record exists
                          or the sealed control journal cannot be verified. Read only.
  init     initialize the state root and its instance identity
           --managed          initialize sealed control, leaving the registry for first start
           --label TEXT       optional display label on first initialization
           --restored         give a restored key a new incarnation and seal control on a clean root
           --leave-old-journal  acknowledge the old journal will be unusable
  project-home   enroll or correct a project home with the daemon stopped
                 --home self uses this root's authority ID
  identity export  print the daemon's public identity (authority, incarnation,
                   store and public key) as one JSON line, for the home's
                   daemon pin; it reads the state root and prints no private byte
  run      take the daemon lock and the runtime folder lock, open the
           registry, reconcile once and serve until SIGTERM or SIGINT
           --state-dir DIR    default $XDG_STATE_HOME/ataniq, else
                              $HOME/.local/state/ataniq
           --runtime-dir DIR  folder of daemon.sock; default
                              $XDG_RUNTIME_DIR/ataniq, none without
                              XDG_RUNTIME_DIR
           --managed CONFIG   use the roots and mode from CONFIG on the scratch
                              machine (dev launch build only, takes no other flag)
  activation draft  print the unsigned managed activation record of this
                    host (exactly the file bytes) on standard output, and
                    its sha256 and a reminder on standard error; it reads
                    the managed configuration (default the build's fixed
                    path) and hashes the six managed executables plus the
                    render broker and witness when both are present in the
                    build's folder. Run as an unprivileged user. Every input
                    but --config is required: nothing is guessed
  activation check  read and verify the installed activation record and
                    print one line, activation ok epoch N sha256 HEX
                    digest WORDS (exit 0), activation off reason absent
                    (exit 3) or activation invalid reason DETAIL (exit 4)
  admin    root's commands of a managed daemon's admin socket, run as root
           on a managed host (refused in a tagged build): break-glass list
           shows the live desk control connections; break-glass open opens
           a window of 1 to 30 minutes on one of them that allows stop
           only, never start, send or interrupt; pair shows a one-time pairing code only as a
           QR drawing and confirms the first seat credential on a typed yes.
           With --add, yes raises a card and waits for the seat's decision.
           desk unlock and desk brake-off act on the desk with that account.
           Exit codes: 3 refused by the daemon, 10 not root, no managed
           configuration or a refused socket path, 20 no admin socket, 22
           protocol error
  status   ask a running daemon for its status
           --socket PATH      default $XDG_RUNTIME_DIR/ataniq/daemon.sock
           --json             print the status result as JSON
  version  print the version

Exit codes: 0 done; 2 usage; 10-18 start-up refused (10 config or root, 11
state folder, 12 daemon lock held, 13 lock, 14 registry, 15 unit manager,
16 reconcile, 17 socket, also another daemon serving the same runtime folder,
18 server); 19 the server did not stop within the shutdown grace (the registry
and the locks are left to the end of the process);
status: 20 no daemon, 21 unauthorized, 22 protocol error; 1 anything else.
`

// app is the command with its surroundings, so that tests run it in process.
type app struct {
	stdout, stderr io.Writer
	getenv         func(string) string
	// signals delivers the signals that end the daemon.
	signals <-chan os.Signal
	// newManager builds the unit manager of the daemon.
	newManager func(ctx context.Context) (leadunit.Manager, error)

	// The seams of managed mode. Each is nil in production and read through
	// one accessor that falls back to the real function, so a test counts
	// its calls. readManagedConfig reads the managed configuration
	// (managedConfigReader, managed_config_linux.go); the other four are
	// read in activation_cmd_linux.go: loadActivation reads the installed
	// activation record (activationReader), hashExe hashes an executable
	// (exeHasher), now is the clock of a draft (wallClock) and geteuid the
	// effective user (effectiveUID).
	readManagedConfig func(path string) (managedConfig, error)
	loadActivation    func() activation.State
	hashExe           func(path string) (string, error)
	now               func() time.Time
	geteuid           func() int
	// The seams of a build that composes run --managed (managed_run_linux.go):
	// the daemon's run (leaddaemon.RunManaged) and the lookup of an account's
	// or a group's ID (os/user).
	runManaged    func(ctx context.Context, cfg leaddaemon.ManagedConfig) error
	lookupAccount func(group bool, name string) (uint32, error)
}

func main() {
	args := os.Args[1:]
	os.Exit(newApp(args).run(args))
}

// newApp is the command as main runs it: the real surroundings and the
// manager of the systemd user manager. Only the run command takes the
// termination signals (SIGTERM and SIGINT end the daemon); status and version
// keep the default, so that Ctrl-C ends them at once.
func newApp(args []string) *app {
	a := &app{stdout: os.Stdout, stderr: os.Stderr, getenv: os.Getenv}
	a.newManager = a.systemdManager
	if len(args) > 0 && args[0] == "run" {
		ch := make(chan os.Signal, 2)
		signal.Notify(ch, syscall.SIGTERM, syscall.SIGINT)
		a.signals = ch
	}
	return a
}

// systemdManager builds the manager of the systemd user manager. When its
// tools are missing the daemon still runs, with a manager that answers
// nothing, and shows its reconcile as not completed.
func (a *app) systemdManager(context.Context) (leadunit.Manager, error) {
	m, err := systemdmgr.New(systemdmgr.Options{})
	if err != nil {
		return a.unavailable(err), nil
	}
	return m, nil
}

// unavailable is the manager of a daemon that cannot ask systemd: it says so
// on standard error and answers every call with an error. The daemon shows its
// reconcile as not completed for such a manager whatever the registry holds,
// also an empty one, so what the line says is true in every case.
func (a *app) unavailable(cause error) leadunit.Manager {
	fmt.Fprintf(a.stderr, "ataniqd: the systemd tools are unavailable (%s); the reconcile will be shown as not completed\n",
		leaddaemon.SafeText(cause.Error()))
	return leaddaemon.UnavailableManager(cause)
}

func (a *app) run(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(a.stderr, usageText())
		return leaddaemon.ExitUsage
	}
	switch args[0] {
	case "check-legacy-rollback", "check-key-add-rollback":
		if len(args) != 3 || args[1] != "--managed" || !managedConfigPath(args[2]) {
			fmt.Fprint(a.stderr, usageText())
			return leaddaemon.ExitUsage
		}
		return a.checkRollback(args[0], args[2])
	case "init":
		return a.initCmd(args[1:])
	case "project-home":
		return a.projectHomeCmd(args[1:])
	case "identity":
		return a.identityCmd(args[1:])
	case "activation":
		return a.activationCmd(args[1:])
	case "admin":
		return a.adminCmd(args[1:])
	case "run":
		return a.runCmd(args[1:])
	case "status":
		return a.statusCmd(args[1:])
	case "version":
		if len(args) != 1 {
			fmt.Fprint(a.stderr, usageText())
			return leaddaemon.ExitUsage
		}
		fmt.Fprintf(a.stdout, "ataniqd %s\n", version)
		return leaddaemon.ExitOK
	case "-h", "--help":
		fmt.Fprint(a.stdout, usageText())
		return leaddaemon.ExitOK
	}
	// The commands that only the dev launch build has.
	if code, ok := a.devCommand(args); ok {
		return code
	}
	// The command that only a build with the ataniq_ownerchannel tag has.
	if code, ok := a.seatGateCommand(args); ok {
		return code
	}
	// The desk's genesis command, which only a build with the
	// ataniq_ownerchannel tag has too.
	if code, ok := a.genesisCommand(args); ok {
		return code
	}
	// The phone trial's command, which only a build with the
	// ataniq_ownerchannel tag has too.
	if code, ok := a.trialCommand(args); ok {
		return code
	}
	// Commands and options that only a build with the ataniq_canary tag has.
	if code, ok := a.canaryCommand(args); ok {
		return code
	}
	fmt.Fprint(a.stderr, usageText())
	return leaddaemon.ExitUsage
}

// flags parses the arguments of a subcommand, which take no operand. It
// returns the exit code to end with, or -1 to go on.
func (a *app) flags(name string, args []string, define func(*flag.FlagSet)) int {
	fs := flag.NewFlagSet("ataniqd "+name, flag.ContinueOnError)
	fs.SetOutput(a.stderr)
	fs.Usage = func() { fmt.Fprint(a.stderr, usageText()) }
	define(fs)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return leaddaemon.ExitOK
		}
		return leaddaemon.ExitUsage
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(a.stderr, "ataniqd %s: unexpected argument %q\n", name, leaddaemon.SafeText(fs.Arg(0)))
		fs.Usage()
		return leaddaemon.ExitUsage
	}
	return -1
}

func (a *app) runConfig(args []string) (cfg leaddaemon.Config, owner ownerFlags, code int) {
	var stateDir, runtimeDir string
	var canary canaryFlags
	var managed managedFlag
	var parsed *flag.FlagSet
	if code := a.flags("run", args, func(fs *flag.FlagSet) {
		parsed = fs
		fs.StringVar(&stateDir, "state-dir", "", "state folder")
		fs.StringVar(&runtimeDir, "runtime-dir", "", "runtime folder")
		managed.define(fs)
		canary.define(fs)
		owner.define(fs)
	}); code >= 0 {
		return cfg, owner, code
	}
	// --managed is refused before anything else is looked at: no other flag's
	// check, no default folder, no file (managed_flags_linux.go).
	if managed.set {
		return cfg, owner, a.managedParse(parsed, managed.path)
	}
	// Flags that exclude each other are refused before any file is read.
	if code := a.trialCheck(&owner, &canary); code >= 0 {
		return cfg, owner, code
	}
	cfg = leaddaemon.Config{
		NewManager: a.newManager,
		Signals:    a.signals,
		Version:    version,
		Log:        a.stderr,
	}
	// With --canary (a build with the tag only) the roots are the config's.
	applied, code := a.canaryRun(&canary, stateDir, runtimeDir, &cfg)
	if code >= 0 {
		return cfg, owner, code
	}
	var err error
	if !applied {
		if stateDir == "" {
			if stateDir, err = leaddaemon.DefaultStateDir(a.getenv); err != nil {
				fmt.Fprintf(a.stderr, "ataniqd: %s\n", leaddaemon.SafeText(err.Error()))
				return cfg, owner, leaddaemon.ExitConfig
			}
		}
		if runtimeDir == "" {
			if runtimeDir, err = leaddaemon.DefaultRuntimeDir(a.getenv); err != nil {
				fmt.Fprintf(a.stderr, "ataniqd: %s\n", leaddaemon.SafeText(err.Error()))
				return cfg, owner, leaddaemon.ExitConfig
			}
		}
		cfg.StateDir, cfg.RuntimeDir = stateDir, runtimeDir
	}
	return cfg, owner, -1
}

func (a *app) runCmd(args []string) int {
	cfg, owner, code := a.runConfig(args)
	if code >= 0 {
		return code
	}
	// With --owner-channel (a build with the ataniq_ownerchannel tag only) the
	// daemon serves the owner connection.
	if code := a.ownerRun(&owner, &cfg); code >= 0 {
		return code
	}
	err := a.requireInstance(cfg, nil)
	if err == nil {
		err = leaddaemon.Run(context.Background(), cfg)
	}
	if err != nil {
		fmt.Fprintf(a.stderr, "ataniqd: %s\n", leaddaemon.SafeText(startupMessage(err, cfg.StateDir)))
	}
	return leaddaemon.ExitCode(err)
}

func startupMessage(err error, state string) string {
	message := err.Error()
	var start *leaddaemon.StartupError
	if errors.As(err, &start) && start.Step == leaddaemon.StepRegistry {
		message = fmt.Sprintf("registry: %s: %v", journalPath(state), start.Err)
		if errors.Is(err, leadregistry.ErrForeignInstance) {
			message += "; follow the restore procedure in " + restoreGuide
		}
		if errors.Is(err, leadregistry.ErrUnbound) {
			message = fmt.Sprintf("registry: %s has no instance binding; run %s", journalPath(state), initHint(state))
		}
	}
	return message
}

func (a *app) statusCmd(args []string) int {
	var socket string
	var asJSON bool
	if code := a.flags("status", args, func(fs *flag.FlagSet) {
		fs.StringVar(&socket, "socket", "", "socket path")
		fs.BoolVar(&asJSON, "json", false, "print the status result as JSON")
	}); code >= 0 {
		return code
	}
	if socket == "" {
		var err error
		if socket, err = leaddaemon.DefaultSocketPath(a.getenv); err != nil {
			fmt.Fprintf(a.stderr, "ataniqd: %s\n", leaddaemon.SafeText(err.Error()))
			return leaddaemon.ExitUsage
		}
	}
	return leaddaemon.RunStatus(context.Background(), leaddaemon.StatusOptions{Socket: socket, JSON: asJSON}, a.stdout, a.stderr)
}
