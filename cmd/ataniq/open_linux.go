package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/agentegress"
	"ataniq/internal/holderctl"
	"ataniq/internal/leadholder/buildid"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/localagent"
)

const (
	lockFile = "open.lock"
	// logFile takes what the holder says. A file is there on every system; the
	// journal of a user is not.
	logFile = "holder.log"

	// checksLine says what a holder that answers has passed: it gives the agent
	// free only when every check but the tenth is good, and the tenth asks for
	// an audit that nobody has made.
	checksLine = "11 checks passed; 1 not audited: nobody outside has reviewed this sandbox"
)

var (
	errEnded       = errors.New("it ended before it answered")
	errSilent      = errors.New("it did not answer in time")
	errInterrupted = errors.New("you interrupted it")
)

func client(ag localagent.Agent) holderctl.Client {
	return holderctl.Client{State: ag.State, Runtime: ag.Runtime}
}

func (a *app) open(ctx context.Context, name string) error {
	ag, err := a.load(name)
	if err != nil {
		return err
	}
	cols, rows, ok := a.host.Terminal()
	if !ok {
		return errors.New("there is no terminal to show the agent in: run this command in a terminal window, without a pipe")
	}
	progs := map[string]string{}
	for _, p := range []string{holderProgram, egressProgram, consoleProgram} {
		if progs[p], err = a.host.Program(p); err != nil {
			return fmt.Errorf("%s, a part of Ataniq itself, is missing: install the package of Ataniq again", p)
		}
	}
	// The lock ends with this process, or when the console takes its place.
	lock, err := a.lock(ctx, ag)
	if err != nil {
		return err
	}
	defer lock.Close()

	epoch, err := a.find(ctx, ag)
	if err != nil {
		return err
	}
	if epoch == 0 {
		if epoch, err = a.start(ctx, ag, progs, cols, rows); err != nil {
			return err
		}
	}
	return a.show(ag, epoch, progs[consoleProgram])
}

// lock keeps the other open and stop commands for the agent out.
func (a *app) lock(ctx context.Context, ag localagent.Agent) (*os.File, error) {
	f, err := holderctl.OpenPrivate(path.Join(ag.State, lockFile), os.O_RDWR, true)
	if err != nil {
		return nil, fmt.Errorf("the lock of the agent %q cannot be used: %w", ag.Name, err)
	}
	said := false
	for end := time.Now().Add(a.lim.lock); ; {
		err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if err == unix.EWOULDBLOCK && !said {
			said = true
			fmt.Fprintf(a.errout, "Another command is starting or stopping %q. Waiting for it.\n", ag.Name)
		}
		switch {
		case err != unix.EWOULDBLOCK && err != unix.EINTR:
			err = fmt.Errorf("the lock of the agent %q cannot be used: %w", ag.Name, err)
		case time.Now().After(end):
			err = fmt.Errorf("another command is still busy with %q: try again when it is done", ag.Name)
		case !a.pause(ctx):
			err = errInterrupted
		default:
			continue
		}
		f.Close()
		return nil, err
	}
}

// pause waits for one poll. It is false when the user interrupts the command.
func (a *app) pause(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(a.lim.poll):
		return true
	}
}

// find returns the epoch of the running agent, or 0 when none runs.
func (a *app) find(ctx context.Context, ag localagent.Agent) (uint64, error) {
	epoch, err := client(ag).Epoch()
	if err != nil && !errors.Is(err, holderctl.ErrNeverStarted) && !errors.Is(err, holderctl.ErrNoEpoch) {
		return 0, fmt.Errorf("Ataniq's own notes on the agent %q cannot be read (%v): make a new agent", ag.Name, err)
	}
	if err == nil {
		if ok, _ := answers(ag, epoch); ok {
			return epoch, nil
		}
	}
	running, err := a.units.Running(agentUnit(ag.Name))
	if err != nil {
		return 0, noSystemd(err)
	}
	if !running {
		return 0, nil
	}
	// It is stopping, or an open that was killed left it starting.
	err = a.await(ctx, ag, epoch, a.lim.answer)
	switch {
	case err == nil:
		return epoch, nil
	case errors.Is(err, errEnded):
		return 0, nil
	case errors.Is(err, errInterrupted):
		return 0, err
	}
	return 0, fmt.Errorf("the agent %q runs but cannot be shown (%w): stop it with: ataniq stop %s, and open it again", ag.Name, err, ag.Name)
}

func noSystemd(err error) error {
	return fmt.Errorf("the systemd of your login does not answer (%w): log in to this computer in the ordinary way, not through su or sudo, and try again", err)
}

// answers asks the holder once. An error means that asking again does not help.
func answers(ag localagent.Agent, epoch uint64) (bool, error) {
	st, err := client(ag).Status(epoch)
	var no *holderctl.Refusal
	switch {
	case errors.As(err, &no):
		return false, fmt.Errorf("its holder refused the question: %s", printable(no.Text))
	case err != nil:
		return false, nil
	case st.Start != nil && st.Start.Phase == wire.StartRefused:
		return false, fmt.Errorf("its sandbox was refused: %s", st.Start.Reason)
	}
	return st.Start == nil || st.Start.Released(), nil
}

// await waits for the holder's answer.
func (a *app) await(ctx context.Context, ag localagent.Agent, epoch uint64, limit time.Duration) error {
	for end := time.Now().Add(limit); ; {
		if ok, err := answers(ag, epoch); ok || err != nil {
			return err
		}
		running, err := a.units.Running(agentUnit(ag.Name))
		switch {
		case err != nil:
			return err
		case !running:
			return errEnded
		case time.Now().After(end):
			return errSilent
		case !a.pause(ctx):
			return errInterrupted
		}
	}
}

// start starts the two units and waits for the holder. When it fails it leaves
// neither behind.
func (a *app) start(ctx context.Context, ag localagent.Agent, progs map[string]string, cols, rows int) (uint64, error) {
	if err := ag.CheckFolder(); err != nil {
		return 0, err
	}
	ch, err := a.build()
	if err == nil {
		err = ch.BeforeLaunch(progs[holderProgram])
	}
	if err != nil {
		return 0, fmt.Errorf("the parts of Ataniq on this computer do not belong together (%w): install the package of Ataniq again", err)
	}
	if err := ag.MakeRuntimeFolders(); err != nil {
		return 0, err
	}
	fmt.Fprintf(a.out, "Starting %q. Its sandbox is checked first, which can take a minute.\n", ag.Name)

	epoch, err := a.launch(ctx, ag, ch, progs, cols, rows)
	if err != nil {
		left := "nothing of it is left running"
		if serr := a.units.Stop(agentUnit(ag.Name), egressUnit(ag.Name)); serr != nil {
			left = fmt.Sprintf("it may still be running (%v), so run: ataniq stop %s", serr, ag.Name)
		}
		return 0, fmt.Errorf("the agent %q did not start, because %w; %s. Try again with: ataniq open %s", ag.Name, err, left, ag.Name)
	}
	fmt.Fprintf(a.out, "%s.\nClosing this window leaves %q running. Stop it with: ataniq stop %s\n", checksLine, ag.Name, ag.Name)
	if !a.host.Lingers() {
		fmt.Fprintln(a.out, "It ends when you log out. To let it go on then: loginctl enable-linger")
	}
	if epoch == 1 {
		fmt.Fprintln(a.out, "The first time, sign in on the client's own screen.")
	}
	return epoch, nil
}

// launch leaves what it started running when it fails.
func (a *app) launch(ctx context.Context, ag localagent.Agent, ch *buildid.Checker, progs map[string]string, cols, rows int) (uint64, error) {
	helper := egressUnit(ag.Name)
	// One that is left from a crash still has the name.
	if left, err := a.units.Running(helper); err != nil {
		return 0, noSystemd(err)
	} else if left {
		if err := a.units.Stop(helper); err != nil {
			return 0, fmt.Errorf("its old network helper cannot be stopped: %w", err)
		}
	}
	if err := a.units.Start(egressService(ag, progs[egressProgram])); err != nil {
		return 0, fmt.Errorf("its network helper cannot be started: %w", err)
	}
	if err := a.awaitSocket(ctx, ag); err != nil {
		return 0, err
	}

	c := client(ag)
	hold, err := c.NextEpoch()
	if err != nil {
		return 0, fmt.Errorf("its starts cannot be counted: %w", err)
	}
	defer hold.Release()
	intent, err := holderctl.NewCommandID("open")
	if err != nil {
		return 0, errors.Join(err, hold.Undo())
	}
	if err := a.units.Start(agentService(ag, progs[holderProgram], hold.N, intent, cols, rows)); err != nil {
		return 0, errors.Join(fmt.Errorf("systemd cannot run it: %w", err), hold.Undo())
	}
	err = a.await(ctx, ag, hold.N, a.lim.start)
	if errors.Is(err, errEnded) || errors.Is(err, errSilent) {
		if said := holderSaid(ag); said != "" {
			err = fmt.Errorf("%w: %s", err, said)
		}
	}
	if err != nil {
		return 0, err
	}
	// The holder was looked up by its path again after the check above.
	if err := ch.BeforeAttachLaunch(ag.HolderState, hold.N, intent); err != nil {
		return 0, fmt.Errorf("another build of Ataniq answered: %w", err)
	}
	return hold.N, nil
}

func (a *app) awaitSocket(ctx context.Context, ag localagent.Agent) error {
	for end := time.Now().Add(a.lim.egress); ; {
		conn, err := net.Dial("unix", path.Join(ag.Egress, agentegress.SocketName))
		if err == nil {
			return conn.Close()
		}
		running, err := a.units.Running(egressUnit(ag.Name))
		switch {
		case err != nil:
			return noSystemd(err)
		case !running || time.Now().After(end):
			return fmt.Errorf("its network helper did not get ready (to see why: journalctl --user -n 5 -u %s)", egressUnit(ag.Name))
		case !a.pause(ctx):
			return errInterrupted
		}
	}
}

func egressService(ag localagent.Agent, program string) unit {
	return unit{
		Name: egressUnit(ag.Name), Description: "Network helper of the Ataniq agent " + ag.Name,
		Properties: []string{
			"Restart=on-failure", "RestartSec=1", "TimeoutStopSec=2",
			"MemoryMax=256M", "TasksMax=64",
		},
		// The helper follows no link, so it gets the folder's real path.
		Env:  []string{"XDG_RUNTIME_DIR=" + path.Dir(ag.Profile.Folder.RuntimeDir)},
		Argv: []string{program, ag.Name},
	}
}

// agentService is the holder's unit. The time to stop leaves the holder room to
// end the agent and to write its last record: without that record the end looks
// like a crash.
func agentService(ag localagent.Agent, program string, epoch uint64, intent string, cols, rows int) unit {
	return unit{
		Name: agentUnit(ag.Name), Description: "Ataniq agent " + ag.Name,
		Properties: []string{
			"Restart=no", "TimeoutStopSec=10",
			"MemoryMax=50%", "MemorySwapMax=0", "TasksMax=1024", "OOMPolicy=continue",
			"StandardError=truncate:" + path.Join(ag.State, logFile),
			"ExecStopPost=/usr/bin/systemctl --user --no-block stop " + egressUnit(ag.Name),
		},
		Argv: append([]string{program}, holderArgs(ag, epoch, intent, cols, rows)...),
	}
}

// holderArgs is the holder's command line in this mode: the flags that every
// mode has, and the two that inputs.json and the folder of the proxy need. The
// holder adds argv and environment to the inputs.
func holderArgs(ag localagent.Agent, epoch uint64, intent string, cols, rows int) []string {
	within := func(n, unset, least, most int) string {
		if n == 0 {
			n = unset
		}
		return strconv.Itoa(max(least, min(n, most)))
	}
	args := []string{
		"--local",
		"--sandbox-inputs", path.Join(ag.State, "inputs.json"),
		"--egress-dir", ag.Egress,
		"--role", ag.Name + "/lead",
		"--epoch", strconv.FormatUint(epoch, 10),
		"--launch-intent", intent,
		"--runtime", ag.Inputs.Runtime,
		"--runtime-version", ag.ClientVersion,
		"--profile-digest", ag.ProfileDigest,
		"--tree", ag.Folder,
		"--state-dir", ag.HolderState,
		"--runtime-dir", ag.Runtime,
		"--role-lock", path.Join(ag.State, "role.lock"),
		"--daemon-lock", path.Join(ag.State, "daemon.lock"),
		"--cols", within(cols, 100, session.MinCols, session.MaxCols),
		"--rows", within(rows, 30, session.MinRows, session.MaxRows),
	}
	for _, e := range ag.Env {
		args = append(args, "--env", e.Name+"="+e.Value)
	}
	return append(append(args, "--"), ag.Argv...)
}

// show gives the terminal to the console. The first window writes to the agent
// and a second one only looks on.
func (a *app) show(ag localagent.Agent, epoch uint64, console string) error {
	ch, err := a.build()
	if err == nil {
		err = ch.BeforeAttach(ag.HolderState, epoch)
	}
	if err != nil {
		return fmt.Errorf("the agent %q still runs with another version of Ataniq (%w): stop it with: ataniq stop %s, and open it again", ag.Name, err, ag.Name)
	}
	role := wire.RoleWriter
	ticket, err := client(ag).Ticket(epoch, role)
	if busy(err) {
		role = wire.RoleViewer
		if ticket, err = client(ag).Ticket(epoch, role); busy(err) {
			return fmt.Errorf("the agent %q is already open in two windows, and there is no room for a third: close one of them and try again", ag.Name)
		}
	}
	if err != nil {
		return fmt.Errorf("the agent %q runs but cannot be shown (%v): try again, or stop it with: ataniq stop %s", ag.Name, err, ag.Name)
	}
	// There is at most one waiting ticket for each role.
	file := path.Join(ag.Runtime, "ticket-"+string(role))
	if err := writeTicket(file, ticket); err != nil {
		return fmt.Errorf("the agent %q runs but cannot be shown, because a file for its window cannot be written: %w", ag.Name, err)
	}
	argv := []string{console, "--attach", ag.Runtime, "--ticket-file", file}
	if role == wire.RoleViewer {
		argv = append(argv, "--viewer")
		fmt.Fprintf(a.out, "%q is already open in another window. This one shows it, and you cannot type here.\n", ag.Name)
	}
	if err := a.host.Handover(argv); err != nil {
		os.Remove(file)
		return fmt.Errorf("the agent %q runs but its window cannot be opened (%w): install the package of Ataniq again", ag.Name, err)
	}
	return nil
}

func busy(err error) bool {
	var no *holderctl.Refusal
	return errors.As(err, &no) && no.Code == wire.CodeBusy
}

// writeTicket puts the ticket in place whole: the console takes an empty file
// for no ticket.
func writeTicket(file, ticket string) error {
	f, err := os.CreateTemp(filepath.Dir(file), ".ticket-") // mode 0600
	if err != nil {
		return err
	}
	_, err = f.WriteString(ticket)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), file)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// holderSaid is the last line that the holder wrote, for the user. It names no
// path in the agent's own folders, where the login is.
func holderSaid(ag localagent.Agent) string {
	b, err := os.ReadFile(path.Join(ag.State, logFile))
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	last := strings.TrimPrefix(lines[len(lines)-1], holderProgram+": ")
	for _, own := range []string{path.Dir(ag.HolderState), profile.HomeInside} {
		last = regexp.MustCompile(regexp.QuoteMeta(own)+`(/[^\s"',:;)]*)?`).ReplaceAllString(last, "(the agent's own folder)")
	}
	return printable(last)
}

func (a *app) stop(ctx context.Context, name string) error {
	ag, loadErr := a.load(name)
	if errors.Is(loadErr, localagent.ErrNoAgent) || localagent.CheckName(name) != nil {
		return loadErr
	}
	if loadErr == nil {
		lock, err := a.lock(ctx, ag)
		if err != nil {
			return err
		}
		defer lock.Close()
	}
	wasRunning, err := a.units.Running(agentUnit(name))
	if err != nil {
		return noSystemd(err)
	}
	// An agent that can no longer be loaded must still be stoppable.
	if wasRunning && loadErr == nil {
		if epoch, err := client(ag).Epoch(); err == nil && client(ag).Stop(epoch) == nil {
			running := true
			for end := time.Now().Add(a.lim.stop); running && time.Now().Before(end) && a.pause(ctx); {
				if running, err = a.units.Running(agentUnit(name)); err != nil {
					return noSystemd(err)
				}
			}
		}
	}
	if err := a.units.Stop(agentUnit(name), egressUnit(name)); err != nil {
		return fmt.Errorf("the agent %q cannot be stopped (%w): try again, or log out, which ends it", name, err)
	}
	if !wasRunning {
		fmt.Fprintf(a.out, "%q is not running.\n", name)
		return nil
	}
	fmt.Fprintf(a.out, "%q is stopped.\n", name)
	if loadErr == nil {
		fmt.Fprintf(a.out, "Its files are in %s. Treat them like a download.\nStart it again with: ataniq open %s\n", printable(ag.Folder), name)
	}
	return nil
}
