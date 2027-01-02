package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"ataniq/internal/localjobs"
)

// unitState is how far a unit is.
type unitState int

const (
	ended  unitState = iota // or never there
	active                  // it runs or starts
	stopping
)

// units is the user's systemd. Tests give a fake.
type units interface {
	States(ctx context.Context, names []string) (map[string]unitState, error)
	// Active says of each unit whether it has not ended: it runs, starts or stops.
	Active(ctx context.Context, names []string) (map[string]bool, error)
	// Stop stops a unit and waits for its end. A unit that is not there is no
	// error. When ctx ends first, the error is that of ctx, and systemd goes on
	// stopping the unit.
	Stop(ctx context.Context, name string) error
}

func agentUnit(name string) string  { return "ataniq-agent-" + name + ".service" }
func egressUnit(name string) string { return "ataniq-egress-" + name + ".service" }
func jobUnit(name string) string    { return "ataniq-job-" + name + ".service" }

// systemd is the real one, over the program systemctl.
type systemd struct {
	run func(ctx context.Context, argv ...string) (result, error)
}

type result struct {
	code        int
	out, errout string
}

// runProgram runs a program of the PATH, with no shell. The error is for one that
// could not be run.
func runProgram(ctx context.Context, argv ...string) (result, error) {
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	var out, errout bytes.Buffer
	c.Stdout, c.Stderr = &out, &errout
	err := c.Run()
	r := result{c.ProcessState.ExitCode(), out.String(), errout.String()}
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return r, fmt.Errorf("%s did not end in time: %w", argv[0], ctx.Err())
	case errors.As(err, &exit):
		return r, nil
	}
	return r, err
}

// notLoaded is the exit status of systemctl for a unit that is not there.
const notLoaded = 5

func (s systemd) Stop(ctx context.Context, name string) error {
	r, err := s.run(ctx, "systemctl", "--user", "stop", name)
	if err == nil && r.code != 0 && r.code != notLoaded {
		err = said(r)
	}
	return err
}

func (s systemd) Active(ctx context.Context, names []string) (map[string]bool, error) {
	states, err := s.States(ctx, names)
	if err != nil {
		return nil, err
	}
	is := map[string]bool{}
	for n, state := range states {
		is[n] = state != ended
	}
	return is, nil
}

func (s systemd) States(ctx context.Context, names []string) (map[string]unitState, error) {
	r, err := s.run(ctx, append([]string{"systemctl", "--user", "show", "--property=Id,ActiveState"}, names...)...)
	if err != nil {
		return nil, err
	}
	if r.code != 0 {
		return nil, said(r)
	}
	// A block for each unit, in any order of its lines.
	states := map[string]unitState{}
	for block := range strings.SplitSeq(strings.TrimSpace(r.out), "\n\n") {
		var id, state string
		for line := range strings.Lines(block) {
			line = strings.TrimSpace(line)
			if v, ok := strings.CutPrefix(line, "Id="); ok {
				id = v
			} else if v, ok := strings.CutPrefix(line, "ActiveState="); ok {
				state = v
			}
		}
		switch state {
		case "":
		case "inactive", "failed":
			states[id] = ended
		case "deactivating":
			states[id] = stopping
		default:
			states[id] = active
		}
	}
	for _, n := range names {
		if _, ok := states[n]; !ok {
			return nil, fmt.Errorf("systemctl does not say whether %s runs", n)
		}
	}
	return states, nil
}

func said(r result) error {
	line, _, _ := strings.Cut(strings.TrimSpace(r.errout), "\n")
	return fmt.Errorf("systemctl ended with status %d: %s", r.code, localjobs.Printable(line))
}
