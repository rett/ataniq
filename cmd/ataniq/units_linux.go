package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// units is the user's systemd. It is the only way in which the command starts
// or stops anything that goes on after it. Tests give a fake.
type units interface {
	// Version is the version of the user's service manager, which must answer.
	Version() (int, error)
	// Start starts a unit and returns once its program runs.
	Start(unit) error
	// Stop stops units and waits for their end. A unit that is not there is no
	// error.
	Stop(names ...string) error
	// Running says that a unit has not ended: it runs, starts or stops.
	Running(name string) (bool, error)
	// Enable turns an installed timer on, now and at each login. The error is
	// errNotInstalled when it is not there.
	Enable(timer string) error
	// Disable turns a timer off. One that is not there is no error.
	Disable(timer string) error
	// Getenv is a variable that the services of the user get, or "".
	Getenv(name string) (string, error)
}

// unit is a transient service. Its name makes a second one fail.
type unit struct {
	Name, Description string
	Properties        []string // NAME=VALUE
	Env               []string // NAME=VALUE
	Argv              []string // Argv[0] is an absolute path
	// AskOne sends the signal of a stop to the program alone, and not to those that
	// it runs: it needs them to end in good order.
	AskOne bool
}

func agentUnit(name string) string  { return "ataniq-agent-" + name + ".service" }
func egressUnit(name string) string { return "ataniq-egress-" + name + ".service" }
func jobUnit(name string) string    { return "ataniq-job-" + name + ".service" }

// minSystemd is the first version with --expand-environment.
const minSystemd = 254

// systemdRun is the command line that starts u. Without --expand-environment=no
// the manager would replace $NAME in the arguments, and a folder's name can hold
// one. Type=exec makes a program that cannot be run an error of the start.
func systemdRun(u unit) []string {
	kill := "control-group"
	if u.AskOne {
		kill = "mixed"
	}
	argv := []string{
		"systemd-run", "--user", "--quiet", "--collect", "--expand-environment=no",
		"--unit=" + u.Name, "--description=" + u.Description,
		"--property=Type=exec", "--property=KillMode=" + kill, "--property=NoNewPrivileges=yes",
	}
	for _, p := range u.Properties {
		argv = append(argv, "--property="+p)
	}
	for _, e := range u.Env {
		argv = append(argv, "--setenv="+e)
	}
	return append(append(argv, "--"), u.Argv...)
}

// systemd is the real one, over the programs systemd-run and systemctl.
type systemd struct {
	run func(argv ...string) (result, error)
}

type result struct {
	code        int
	out, errout string
}

// runLimit is longer than a unit may take to stop.
const runLimit = 30 * time.Second

// runProgram runs a program of the PATH, with no shell. The error is for one
// that could not be run.
func runProgram(argv ...string) (result, error) {
	ctx, cancel := context.WithTimeout(context.Background(), runLimit)
	defer cancel()
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	var out, errout bytes.Buffer
	c.Stdout, c.Stderr = &out, &errout
	// Ctrl-C is for ataniq, which then stops what it started. It must not end
	// the program that does this.
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err := c.Run()
	r := result{c.ProcessState.ExitCode(), out.String(), errout.String()}
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return r, fmt.Errorf("%s did not end within %s", argv[0], runLimit)
	case errors.As(err, &exit):
		return r, nil
	}
	return r, err
}

func (s systemd) call(argv ...string) (string, error) {
	r, err := s.run(argv...)
	if err != nil {
		return "", err
	}
	if r.code != 0 {
		return "", &callError{argv[0], r.code, printable(firstLine(r.errout))}
	}
	return strings.TrimSpace(r.out), nil
}

type callError struct {
	program string
	code    int
	text    string
}

func (e *callError) Error() string {
	if e.text == "" {
		return fmt.Sprintf("%s ended with status %d", e.program, e.code)
	}
	return e.program + " says: " + e.text
}

func (s systemd) Version() (int, error) {
	out, err := s.call("systemctl", "--user", "show", "--property=Version", "--value")
	if err != nil {
		return 0, err
	}
	digits := strings.TrimLeft(out, "v")
	if i := strings.IndexFunc(digits, func(r rune) bool { return r < '0' || r > '9' }); i >= 0 {
		digits = digits[:i]
	}
	n, err := strconv.Atoi(digits)
	if err != nil {
		return 0, fmt.Errorf("its version %q has no number", printable(out))
	}
	return n, nil
}

func (s systemd) Start(u unit) error {
	_, err := s.call(systemdRun(u)...)
	return err
}

// notLoaded is the exit status of systemctl for a unit that is not there.
const notLoaded = 5

func (s systemd) Stop(names ...string) error {
	_, err := s.call(append([]string{"systemctl", "--user", "stop"}, names...)...)
	var ce *callError
	if errors.As(err, &ce) && ce.code == notLoaded {
		return nil
	}
	return err
}

func (s systemd) Running(name string) (bool, error) {
	state, err := s.call("systemctl", "--user", "show", "--property=ActiveState", "--value", name)
	switch {
	case err != nil:
		return false, err
	case state == "":
		return false, errors.New("systemctl does not say whether the agent runs")
	}
	return state != "inactive" && state != "failed", nil
}

func (s systemd) Enable(timer string) error {
	there, err := s.installed(timer)
	if err == nil && !there {
		err = errNotInstalled
	}
	if err == nil {
		_, err = s.call("systemctl", "--user", "enable", "--now", "--quiet", timer)
	}
	return err
}

func (s systemd) Disable(timer string) error {
	there, err := s.installed(timer)
	if err == nil && there {
		_, err = s.call("systemctl", "--user", "disable", "--now", "--quiet", timer)
	}
	return err
}

func (s systemd) installed(name string) (bool, error) {
	state, err := s.call("systemctl", "--user", "show", "--property=LoadState", "--value", name)
	return state != "not-found", err
}

func (s systemd) Getenv(name string) (string, error) {
	all, err := s.call("systemctl", "--user", "show-environment")
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(all) {
		if value, ok := strings.CutPrefix(strings.TrimRight(line, "\n"), name+"="); ok {
			if strings.HasPrefix(value, "$'") {
				return "", errors.New("systemctl writes the value in a form of its own")
			}
			return value, nil
		}
	}
	return "", nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

// printable makes a text of another program fit for the terminal: one line, not
// too long, without control characters.
func printable(s string) string {
	const most = 400
	r := []rune(s)
	if len(r) > most {
		r = append(r[:most], []rune("...")...)
	}
	return visible(string(r), "")
}

// visible is s with a ? for every character that could do something to the
// terminal, but for those of keep. An agent can choose the names in its folder, and
// they come into Ataniq's messages.
func visible(s, keep string) string {
	return strings.Map(func(c rune) rune {
		if strconv.IsPrint(c) || strings.ContainsRune(keep, c) {
			return c
		}
		return '?'
	}, s)
}
