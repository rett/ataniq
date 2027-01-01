package phonesetup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"ataniq/internal/localjobs"
	"ataniq/internal/phonectl"
)

const (
	// maxOutput is what is read of each output of a program.
	maxOutput = 1 << 20
	// programTime is longer than the service may take to stop.
	programTime = 45 * time.Second
)

// Result is how a program ended and what it printed.
type Result struct {
	Code        int
	Out, Errout string
}

// RunProgram runs a program of the PATH, with no shell and no input. The error is
// for one that could not be run, took too long or printed too much. For a program
// that is not there it is exec.ErrNotFound.
func RunProgram(ctx context.Context, argv ...string) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, programTime)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	var out, errout output
	cmd.Stdout, cmd.Stderr = &out, &errout
	// Ctrl-C is for ataniq, which ends the program itself. WaitDelay is for a child
	// of the program that holds its output open.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	r := Result{cmd.ProcessState.ExitCode(), out.kept.String(), errout.kept.String()}
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return r, fmt.Errorf("%s did not end in time", argv[0])
	case out.over || errout.over:
		return r, fmt.Errorf("%s printed more than Ataniq reads", argv[0])
	case errors.As(err, &exit):
		return r, nil
	}
	return r, err
}

// output keeps the first maxOutput bytes and takes the rest without keeping it.
type output struct {
	kept bytes.Buffer // not embedded: its ReadFrom would go round the limit
	over bool
}

func (o *output) Write(b []byte) (int, error) {
	most := min(len(b), maxOutput-o.kept.Len())
	o.over = o.over || most < len(b)
	o.kept.Write(b[:most])
	return len(b), nil
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return localjobs.Printable(s)
}

// unit is the service, as the package installs it.
const unit = "ataniq-phone.service"

func (c *command) systemctl(ctx context.Context, words ...string) error {
	r, err := c.Run(ctx, append([]string{"systemctl", "--user"}, words...)...)
	switch {
	case err != nil:
		return fmt.Errorf("systemctl cannot be used: %w", err)
	case r.Code != 0 && firstLine(r.Errout) != "":
		return fmt.Errorf("systemctl says: %s", firstLine(r.Errout))
	case r.Code != 0:
		return fmt.Errorf("systemctl ended with status %d", r.Code)
	}
	return nil
}

// serves says that the service runs with these settings. It does not say its
// port, which setup changes only while it does not run.
func serves(st phonectl.State, s phonectl.Settings) bool {
	return st.Origin == s.Origin && st.Notices == s.Notices
}

// start turns the service on and waits until it answers with the settings s, which
// are written. It restarts one that runs only if it has others.
func (c *command) start(ctx context.Context, s phonectl.Settings) (phonectl.State, error) {
	st, err := c.link.State(ctx)
	again := err == nil && !serves(st, s) || err != nil && !errors.Is(err, phonectl.ErrNotRunning)
	if ctx.Err() != nil {
		return st, ctx.Err()
	}
	// Without this, one that failed too often would not start. It fails for a unit
	// that systemd has not seen yet.
	_ = c.systemctl(ctx, "reset-failed", unit)
	if err := c.systemctl(ctx, "enable", "--now", unit); err != nil {
		return st, err
	}
	if again {
		if st.Open > 0 {
			c.say("The phone service starts again. Questions that go back to the agents without an answer: %d", st.Open)
		}
		if err := c.systemctl(ctx, "restart", unit); err != nil {
			return st, err
		}
	}
	wait, cancel := c.within(ctx, startTime)
	defer cancel()
	trouble := "it does not run"
	for {
		st, err := c.link.State(wait)
		switch {
		case err == nil && serves(st, s):
			return st, nil
		case wait.Err() != nil:
		case err == nil:
			trouble = "it runs with other settings"
		case !errors.Is(err, phonectl.ErrNotRunning):
			trouble = localjobs.Printable(err.Error())
		}
		select {
		case <-wait.Done():
			if ctx.Err() != nil {
				return st, ctx.Err()
			}
			return st, fmt.Errorf("the phone service did not start as it should: %s. Its log says why: journalctl --user -n 20 -u %s", trouble, unit)
		case <-c.After(poll):
		}
	}
}

// lingers says that the user's services run without a login. What it cannot find
// out is a no, because then the user gets the advice.
func (c *command) lingers(ctx context.Context) bool {
	r, err := c.Run(ctx, "loginctl", "show-user", strconv.Itoa(os.Geteuid()), "--property=Linger", "--value")
	return err == nil && r.Code == 0 && strings.TrimSpace(r.Out) == "yes"
}

// noTailscale is why Tailscale gives no address, and what to do about it. An empty
// one means that it is not installed.
type noTailscale string

func (e noTailscale) Error() string { return string(e) }

// tailscaleOrigin is the address that Tailscale gives this computer. Without
// --peers=false the other devices of the user would be in the output.
func (c *command) tailscaleOrigin(ctx context.Context) (string, error) {
	r, err := c.Run(ctx, "tailscale", "status", "--json", "--peers=false")
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case errors.Is(err, exec.ErrNotFound):
		return "", noTailscale("")
	case err != nil:
		return "", noTailscale("Tailscale is installed, but does not answer: " + localjobs.Printable(err.Error()))
	case r.Code != 0:
		return "", noTailscale("Tailscale is installed, but does not answer: " + firstLine(r.Errout) +
			"\nIts service may not run. Start it with: sudo systemctl enable --now tailscaled")
	case len(r.Out) > maxOutput:
		return "", noTailscale("Tailscale is installed, but says more than Ataniq reads.")
	}
	var status struct {
		BackendState string
		CertDomains  []string
		Self         *struct{ DNSName string }
	}
	if err := json.Unmarshal([]byte(r.Out), &status); err != nil {
		return "", noTailscale("Tailscale is installed, but its state cannot be read.")
	}
	switch status.BackendState {
	case "Running":
	case "NeedsLogin", "NoState":
		return "", noTailscale("Tailscale is installed, but not signed in. Sign in with: sudo tailscale up")
	case "Stopped":
		return "", noTailscale("Tailscale is installed, but turned off. Turn it on with: sudo tailscale up")
	case "NeedsMachineAuth":
		return "", noTailscale("Tailscale is signed in, but your network has not let this computer in yet.\nAllow it at https://login.tailscale.com/admin/machines")
	default:
		return "", noTailscale("Tailscale is installed, but not connected: its state is " + strconv.Quote(localjobs.Printable(status.BackendState)))
	}
	if len(status.CertDomains) == 0 {
		return "", noTailscale("Tailscale runs, but HTTPS certificates are off in your network.\nTurn on MagicDNS and HTTPS Certificates at https://login.tailscale.com/admin/dns")
	}
	if status.Self == nil {
		return "", noTailscale("Tailscale runs, but does not say the name of this computer.")
	}
	name := strings.TrimSuffix(status.Self.DNSName, ".")
	origin, err := phonectl.CheckOrigin("https://" + name)
	if err != nil || !slices.Contains(status.CertDomains, name) {
		return "", noTailscale("Tailscale runs, but gives this computer no name that a phone can use.")
	}
	return origin, nil
}
