// Command ataniq-home serves witness polls and provisions the home ledger. A
// build with the dev launch tag checks its host and its own place before
// anything else and refuses a production host.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"

	"ataniq/internal/enrollment"
)

const usage = `usage: ataniq-home identity-init|pins|check|status|retire --config FILE
       ataniq-home observe --config FILE [--events N] [--archive FILE]
       ataniq-home serve --config FILE [--check | --managed]
       ataniq-home enroll prepare|resume --config FILE --out FILE
       ataniq-home enroll finalize --config FILE --prepared FILE --receipt FILE
       ataniq-home client enroll --config FILE --daemon-pin FILE --uid N --cgroup PATH [--replace]
       ataniq-home project enroll --config FILE --project NAME --actor WORD --authorization WORD
       ataniq-home activation show --config FILE`

func main() {
	os.Exit(entry("/", os.Args[1:], os.Stdout, os.Stderr, os.Geteuid()))
}

// entry is what main runs: the start check of a dev launch build (devStart;
// none in any other build), then the command with the key check of a dev
// launch build (devKeyCheck; nil in any other build). main is its only caller,
// and the dev checks are composed only here, so every test that calls run or
// runEnv runs the command without them. hostRoot is the root of the host's files, "/"
// for main.
func entry(hostRoot string, args []string, out, diag io.Writer, uid int) int {
	if err := devStart(hostRoot, args, diag); err != nil {
		return 1
	}
	env := productionEnv()
	env.checkKeys = devKeyCheck(hostRoot)
	return runEnv(env, args, out, diag, uid)
}

type command struct {
	op, configPath, output, prepared, receipt string
	check, managed, replace                   bool
	events                                    int
	archive                                   string
	// The daemon's pin file, its user ID and its unit's control group, of
	// client enroll.
	daemonPin, uid, cgroup string
	// The project and the owner's words of a project command.
	project, actor, authorization string
}

func parseCommand(args []string) (command, bool) {
	c := command{events: 3}
	var count string
	if len(args) == 0 {
		return c, false
	}
	c.op, args = args[0], args[1:]
	files := map[string]*string{"--config": &c.configPath}
	// The flags without a value. Each is optional and given at most once.
	flags := map[string]*bool{}
	switch c.op {
	case "identity-init", "pins", "check", "status", "retire":
	case "serve":
		flags["--check"], flags["--managed"] = &c.check, &c.managed
	case "client":
		if len(args) == 0 || args[0] != "enroll" {
			return c, false
		}
		c.op, args = "client-enroll", args[1:]
		files["--daemon-pin"], files["--uid"], files["--cgroup"] = &c.daemonPin, &c.uid, &c.cgroup
		flags["--replace"] = &c.replace
	case "project":
		if len(args) == 0 || args[0] != "enroll" {
			return c, false
		}
		args = args[1:]
		files["--project"], files["--actor"], files["--authorization"] = &c.project, &c.actor, &c.authorization
	case "activation":
		if len(args) == 0 || args[0] != "show" {
			return c, false
		}
		c.op, args = "activation-show", args[1:]
	case "observe":
		files["--events"], files["--archive"] = &count, &c.archive
	case "enroll":
		if len(args) == 0 {
			return c, false
		}
		switch args[0] {
		case "prepare", "resume":
			files["--out"] = &c.output
		case "finalize":
			files["--prepared"], files["--receipt"] = &c.prepared, &c.receipt
		default:
			return c, false
		}
		c.op, args = args[0], args[1:]
	default:
		return c, false
	}
	for len(args) > 0 {
		name := args[0]
		args = args[1:]
		if flag := flags[name]; flag != nil {
			*flag = true
			delete(flags, name)
			continue
		}
		dest := files[name]
		if dest == nil || len(args) == 0 || args[0] == "" || strings.HasPrefix(args[0], "--") {
			return c, false
		}
		*dest, args = args[0], args[1:]
		delete(files, name)
	}
	delete(files, "--events")
	delete(files, "--archive")
	if count != "" {
		n, err := strconv.Atoi(count)
		if err != nil || strconv.Itoa(n) != count || n < 0 || n > 16 {
			return c, false
		}
		c.events = n
	}
	if c.op == "check" {
		c.op, c.check = "serve", true
	}
	return c, len(files) == 0 && !(c.check && c.managed)
}

func run(args []string, out, diag io.Writer, uid int) int {
	return runEnv(nil, args, out, diag, uid)
}

// runEnv is run with the seams of the managed commands; nil is the
// production environment.
func runEnv(env *managedEnv, args []string, out, diag io.Writer, uid int) int {
	if len(args) == 1 && (args[0] == "help" || args[0] == "--help") {
		fmt.Fprintln(out, usage)
		return 0
	}
	cmd, ok := parseCommand(args)
	if !ok {
		fmt.Fprintln(diag, usage)
		return 2
	}
	if env == nil {
		env = productionEnv()
	}
	err := execute(env, cmd, out, diag, uid)
	var status exitStatus
	if errors.As(err, &status) {
		return int(status)
	}
	if err != nil {
		fmt.Fprintln(diag, err)
		return 1
	}
	return 0
}

// exitStatus is an exit code other than 1 whose output the command printed
// itself.
type exitStatus int

func (s exitStatus) Error() string { return "exit status " + strconv.Itoa(int(s)) }

// commandName is how the usage names the command.
func commandName(cmd command) string {
	switch cmd.op {
	case "client-enroll":
		return "client enroll"
	case "project":
		return "project enroll"
	case "serve":
		if cmd.managed {
			return "serve --managed"
		}
	}
	return cmd.op
}

func execute(env *managedEnv, cmd command, out, diag io.Writer, uid int) error {
	if uid == 0 {
		switch cmd.op {
		case "identity-init":
			return errors.New("home_key: identity-init requires the unprivileged home account (refusing root)")
		case "client-enroll", "project":
			return fmt.Errorf("%s requires the unprivileged home account (refusing root)", commandName(cmd))
		case "serve":
			if cmd.managed {
				return fmt.Errorf("%s requires the unprivileged home account (refusing root)", commandName(cmd))
			}
		}
	}
	if cmd.op == "project" {
		// Check the words before any file is read.
		if err := projectArguments(cmd); err != nil {
			return err
		}
		c, err := loadConfig(cmd.configPath, fullPhase)
		if err != nil {
			return err
		}
		return projectCommand(env, cmd, c, out, diag)
	}
	if cmd.op == "activation-show" {
		c, err := loadConfig(cmd.configPath, identityPhase)
		if err != nil {
			return err
		}
		return activationShow(env, c, out)
	}
	if cmd.op == "serve" && cmd.managed {
		c, err := loadConfig(cmd.configPath, fullPhase)
		if err != nil {
			return err
		}
		return serveManaged(env, c, out, diag)
	}
	if cmd.op == "client-enroll" {
		// Check the arguments before any file is read.
		pin, err := enrollArguments(cmd)
		if err != nil {
			return err
		}
		c, err := loadConfig(cmd.configPath, fullPhase)
		if err != nil {
			return err
		}
		return clientEnroll(cmd, c, pin, out)
	}
	level := fullPhase
	switch cmd.op {
	case "identity-init", "pins", "status", "retire":
		level = identityPhase
	}
	c, err := loadConfig(cmd.configPath, level)
	if err != nil {
		return err
	}
	switch cmd.op {
	case "identity-init":
		return identityInit(c)
	case "pins":
		return printPins(c, out)
	case "status":
		return status(c, out)
	case "retire":
		return retire(c, out)
	}
	// Only an external binding directory can carry an installation marker.
	// Existing pre-enrollment preflights can run without a usable binding.
	if bindingOutsideState(c) {
		dir, err := lockInstallation(c.Binding, false)
		if err != nil {
			return err
		}
		defer dir.Close()
	}
	retired, err := isRetired(c)
	if err != nil {
		return err
	}
	if retired {
		if cmd.op == "observe" {
			return recordObserveError(c.State, errRetired)
		}
		return errRetired
	}
	pair, err := loadPairing(c)
	if err != nil {
		return err
	}
	defer clear(pair.home.key)
	switch cmd.op {
	case "prepare", "resume", "finalize":
		err := enroll(context.Background(), cmd, c, pair, out)
		// The other refusals of a ceremony can come from the wrong transfer
		// file, which the steps for an enrolled store do not fit.
		var e *enrollment.Error
		if errors.As(err, &e) && e.Reason == enrollment.EnrollmentFailed {
			return storeAction(err)
		}
		return err
	}
	ep, err := homeEndpoint(c, pair)
	if err != nil {
		return err
	}
	if cmd.check {
		if err := checkBinding(c, pair); err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, "home check ok")
		return err
	}
	if cmd.op == "observe" {
		return observeCommand(cmd, c, pair, ep, out)
	}
	return listenAndServe(c.Listen, ep, out, net.Listen)
}
