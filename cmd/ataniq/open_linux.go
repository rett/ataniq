package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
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
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/localagent"
)

const (
	lockFile = "open.lock"
	// logFile takes what the holder says. A file is there on every system; the
	// journal of a user is not.
	logFile = "holder.log"

	maxAnswerHead = 4096 // of the network helper: far more than it writes

	// checksLine says what a holder that answers has passed: it gives the agent
	// free only when every check but the tenth is good, and the tenth asks for
	// an audit that nobody has made.
	checksLine = "All 11 checks of the sandbox passed, but nobody outside the project has audited it"
)

var (
	errEnded       = errors.New("it ended before it answered")
	errSilent      = errors.New("it did not answer in time")
	errInterrupted = errors.New("you interrupted it")
	errNoLock      = errors.New("cannot be used")
)

func client(ag localagent.Agent) holderctl.Client {
	return holderctl.Client{State: ag.State, Runtime: ag.Runtime}
}

// form is how an agent is started.
type form struct {
	cols, rows int
	fresh      bool      // with a new conversation, not the last one
	job        *jobStart // nil for an agent on a screen
}

// jobStart is what a start for a job has besides.
type jobStart struct {
	cents uint64 // that it may spend, or 0
	// record is called with the epoch before the agent is started.
	record func(epoch uint64) error
}

// programs finds Ataniq's own programs.
func (a *app) programs(names ...string) (map[string]string, error) {
	progs := map[string]string{}
	for _, p := range names {
		file, err := a.host.Program(p)
		if err != nil {
			return nil, fmt.Errorf("%s, a part of Ataniq itself, is missing: install the package of Ataniq again", p)
		}
		progs[p] = file
	}
	return progs, nil
}

// open shows the agent and starts it first if it does not run. With fresh it starts
// it with a new conversation.
func (a *app) open(ctx context.Context, name string, fresh bool) error {
	ag, err := a.load(name)
	outdated := errors.Is(err, localagent.ErrOutdated)
	if err != nil && !outdated {
		return err
	}
	cols, rows, ok := a.host.Terminal()
	if !ok {
		return errors.New("there is no terminal to show the agent in: run this command in a terminal window, without a pipe")
	}
	progs, err := a.programs(holderProgram, egressProgram, consoleProgram)
	if err != nil {
		return err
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
	// The command that had the lock before can have changed the agent. All of the
	// start comes from this one, and the lock keeps its record as it is.
	ag, err = a.load(name)
	if outdated = errors.Is(err, localagent.ErrOutdated); err != nil && !outdated {
		return err
	}
	goesOn := false
	switch {
	case epoch == 0:
		a.letRecord(ctx, ag)
		if epoch, goesOn, err = a.start(ctx, ag, outdated, progs, form{cols: cols, rows: rows, fresh: fresh}); err != nil {
			return err
		}
	case fresh:
		return fmt.Errorf("the agent %q is running, and only a start can begin a new conversation: stop it with: ataniq stop %s, and then type: %s", ag.Name, ag.Name, openFresh(ag.Name))
	default:
		a.sayRunning(ag)
	}
	err = a.show(ag, epoch, progs[consoleProgram])
	if err != nil && goesOn {
		if running, rerr := a.units.Running(agentUnit(ag.Name)); rerr == nil && !running {
			return fmt.Errorf("the agent %q ended as soon as it had started, so it may not be able to go on with your last conversation. Start it with a new one: %s", ag.Name, openFresh(ag.Name))
		}
	}
	return err
}

func openFresh(name string) string { return "ataniq open " + name + " --fresh" }

// sayRunning says what an agent that runs already may reach, if that is more than its
// provider or another thing than the user wants by now.
func (a *app) sayRunning(ag localagent.Agent) {
	what, has := more(ag.Access), a.runsWith(ag)
	switch {
	case has == hasThis && what != "":
		fmt.Fprintf(a.out, "%q %s.\n", ag.Name, what)
	case has == hasOther, has == notSure && what != "":
		fmt.Fprintf(a.out, "%q %s\n%s:\n%s", ag.Name, reach(ag.Access), has.of(ag), restart(ag.Name))
	}
}

// lock keeps the other commands for the agent out.
func (a *app) lock(ctx context.Context, ag localagent.Agent) (*os.File, error) {
	f, err := holderctl.OpenPrivate(path.Join(ag.State, lockFile), os.O_RDWR, true)
	if err != nil {
		return nil, fmt.Errorf("the lock of the agent %q %w: %w", ag.Name, errNoLock, err)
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

// renew brings an agent up to date that another version of Ataniq made, that
// remembers bubblewrap or Ataniq's probe at another place than today's, or whose
// client is older than the user's own. The caller has the agent's lock, and no
// holder runs.
func (a *app) renew(ag localagent.Agent, outdated bool) (localagent.Agent, error) {
	bwrap, err := a.host.Bwrap()
	if err != nil {
		return ag, errors.New("bubblewrap, the program that makes the sandbox, is missing: install the package \"bubblewrap\" of your system again")
	}
	probe, err := a.host.Program(probeProgram)
	if err != nil {
		return ag, fmt.Errorf("%s, a part of Ataniq itself, is missing: install the package of Ataniq again", probeProgram)
	}
	tools := localagent.Tools{Bwrap: bwrap, Probe: probe}
	moved, had := !outdated && ag.Moved(tools), ag.ClientVersion
	if newer := a.store.HasNewerClient(ag, tools); outdated || moved || newer {
		if ag, err = a.store.Renew(ag.Name, tools); err != nil {
			return ag, err
		}
	}
	switch {
	case outdated:
		fmt.Fprintf(a.out, "%q was made with another version of Ataniq and is up to date now. Its folder and its sign-in are as they were.\n", ag.Name)
	case moved:
		fmt.Fprintf(a.out, "The programs of Ataniq or bubblewrap have moved, and %q uses them from their new place now. Its folder and its sign-in are as they were.\n", ag.Name)
	}
	if ag.ClientVersion != had {
		fmt.Fprintf(a.out, "%q uses version %s of the client now, as you do. Before, it was %s.\n", ag.Name, ag.ClientVersion, had)
		a.untested(ag)
	} else if why := a.store.ClientProblem(); why != nil {
		fmt.Fprintf(a.out, "%q keeps version %s of its client: %s.\n", ag.Name, had, visible(why.Error(), ""))
	}
	return ag, nil
}

// untested says when Ataniq was not tested with the client of the agent. It is for
// the moment when the agent gets the client.
func (a *app) untested(ag localagent.Agent) {
	if !a.store.Tested(ag) {
		fmt.Fprintf(a.out, "Ataniq was not tested with version %s of the client. Its sandbox is checked at every start, as always, so you can go on.\n", ag.ClientVersion)
	}
}

// renewGit fits the agent to a .git that came, went or was made anew, as renew
// does to an update.
func (a *app) renewGit(ag localagent.Agent) (localagent.Agent, error) {
	ag, err := a.store.RenewGit(ag.Name)
	switch {
	case err != nil:
	case ag.Profile.HasGitRows():
		fmt.Fprintln(a.out, "There is a new Git repository in the folder. Run no git command in it yourself: it can run the agent's commands outside the sandbox. To use its commits, make a copy with: git clone --no-local FOLDER COPY")
	default:
		fmt.Fprintln(a.out, "The Git repository in the folder is gone, so Ataniq protects none there any more.")
	}
	return ag, err
}

// start starts the two units and waits for the holder. When it fails it leaves
// neither behind, or its error says so. An agent that does not fit this Ataniq is
// renewed first. Unless f.fresh is set, the client goes on with its last conversation
// if it has one, which goesOn says.
func (a *app) start(ctx context.Context, ag localagent.Agent, outdated bool, progs map[string]string, f form) (epoch uint64, goesOn bool, err error) {
	ch, err := a.build()
	if err == nil {
		err = ch.BeforeLaunch(progs[holderProgram])
	}
	if err != nil {
		return 0, false, fmt.Errorf("the parts of Ataniq on this computer do not belong together (%w): install the package of Ataniq again", err)
	}
	if ag, err = a.renew(ag, outdated); err != nil {
		return 0, false, err
	}
	if ag.GitChanged() {
		if ag, err = a.renewGit(ag); err != nil {
			return 0, false, err
		}
	}
	if err := ag.CheckFolder(); err != nil {
		return 0, false, err
	}
	if err := ag.MakeRuntimeFolders(); err != nil {
		return 0, false, err
	}
	what := more(ag.Access)
	if what != "" {
		what = ", which " + what
	}
	goesOn = !f.fresh && a.store.HasConversation(ag)
	last := ""
	if goesOn {
		last = " It goes on with your last conversation."
	}
	fmt.Fprintf(a.out, "Starting %q%s.%s Its sandbox is checked first, which can take a minute.\n", ag.Name, what, last)

	epoch, err = a.launch(ctx, ag, ch, goesOn, progs, f)
	if err != nil {
		left := "nothing of it is left running"
		if serr := a.units.Stop(agentUnit(ag.Name), egressUnit(ag.Name)); serr != nil {
			left = fmt.Sprintf("it may still be running (%v), so run: ataniq stop %s", serr, ag.Name)
		}
		if f.job != nil {
			return 0, false, fmt.Errorf("%w; %s", err, left)
		}
		again := "ataniq open " + ag.Name
		if f.fresh {
			again = openFresh(ag.Name)
		} else if goesOn && errors.Is(err, errEnded) {
			again += ". If that ends too, start it with a new conversation: " + openFresh(ag.Name)
		}
		return 0, false, fmt.Errorf("the agent %q did not start, because %w; %s. Try again with: %s", ag.Name, err, left, again)
	}
	if f.job != nil {
		return epoch, goesOn, nil
	}
	until, linger := " or you", ""
	if !a.host.Lingers() {
		until, linger = ", you log out, or you", " To let it go on after a logout: loginctl enable-linger"
	}
	fmt.Fprintf(a.out, "%s.\n%q runs until the computer restarts%s type: ataniq stop %s.%s\n", checksLine, ag.Name, until, ag.Name, linger)
	switch {
	case epoch != 1:
	case ag.SignIn == localagent.APIKey:
		fmt.Fprintln(a.out, "It uses its API key, so there is no sign-in on the client's own screen.")
	default:
		fmt.Fprintln(a.out, "The first time, sign in on the client's own screen.")
	}
	if goesOn {
		// The window takes this command's place, so nothing can be said after it.
		fmt.Fprintf(a.out, "If its window closes at once, start it with a new conversation: %s\n", openFresh(ag.Name))
	}
	return epoch, goesOn, nil
}

// launch leaves what it started running when it fails.
func (a *app) launch(ctx context.Context, ag localagent.Agent, ch *buildid.Checker, goesOn bool, progs map[string]string, f form) (uint64, error) {
	helper := egressUnit(ag.Name)
	// One that is left from a crash still has the name.
	if left, err := a.units.Running(helper); err != nil {
		return 0, noSystemd(err)
	} else if left {
		if err := a.units.Stop(helper); err != nil {
			return 0, fmt.Errorf("its old network helper cannot be stopped: %w", err)
		}
	}
	if err := a.units.Start(a.egressService(ag, progs[egressProgram])); err != nil {
		return 0, fmt.Errorf("its network helper cannot be started: %w", err)
	}
	if err := a.awaitSocket(ctx, ag); err != nil {
		return 0, err
	}
	if err := a.askHelper(ctx, ag); err != nil {
		return 0, err
	}

	c := client(ag)
	hold, err := c.NextEpoch()
	if err != nil {
		return 0, fmt.Errorf("its starts cannot be counted: %w", err)
	}
	defer hold.Release()
	var random [16]byte
	rand.Read(random[:]) // which never fails
	intent := hex.EncodeToString(random[:])
	// The unit appends to the file: it opens it anew for ExecStopPost, and
	// emptying it then would lose the reason of a refused start.
	if err := os.Remove(path.Join(ag.State, logFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, also(fmt.Errorf("the last words of its earlier start cannot be removed: %w", err), hold.Undo())
	}
	if f.job != nil {
		if err := f.job.record(hold.N); err != nil {
			return 0, also(fmt.Errorf("its start cannot be recorded: %w", err), hold.Undo())
		}
	}
	if err := a.units.Start(a.agentService(ag, progs[holderProgram], hold.N, intent, goesOn, f)); err != nil {
		return 0, also(fmt.Errorf("systemd cannot run it: %w", err), hold.Undo())
	}
	err = a.await(ctx, ag, hold.N, a.lim.start)
	if f.job != nil && errors.Is(err, errEnded) {
		// A job can be done before the holder was asked. One whose sandbox was
		// refused leaves no record.
		if _, rerr := ag.JobResult(hold.N); rerr == nil {
			err = nil
		}
	}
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

// also joins two errors on one line. The second can be nil.
func also(err, second error) error {
	if second != nil {
		err = fmt.Errorf("%w, and also: %w", err, second)
	}
	return err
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

// outside are places that the network helper must refuse to an agent with this access:
// this computer, its local network and, unless the web is on, a public name that is
// not among the websites.
func outside(access localagent.Access) []string {
	places := []string{"10.0.0.1:443", "localhost:443"}
	for i := 1; access.Web != localagent.WebOn; i++ {
		name := fmt.Sprintf("ataniq-must-refuse-%d.example.com", i)
		if !slices.Contains(access.Sites, name) {
			return append(places, name+":443")
		}
	}
	return places
}

// askHelper refuses a network helper that lets more pass than the agent's access. The
// checks inside the sandbox cannot find one: the name that they ask for is refused at
// every level. A right answer comes before any name is looked up or connected to.
func (a *app) askHelper(ctx context.Context, ag localagent.Agent) error {
	policy, err := sandboxnet.LookupPolicy(ag.Profile.Network)
	if err != nil {
		return err
	}
	limited, cancel := context.WithTimeout(ctx, a.lim.refuse)
	defer cancel()
	why := fmt.Sprintf("(to see why: journalctl --user -n 5 -u %s)", egressUnit(ag.Name))
	for _, place := range outside(ag.Access) {
		head, err := askTunnel(limited, path.Join(ag.Egress, agentegress.SocketName), place)
		switch {
		case ctx.Err() != nil:
			return errInterrupted
		case err != nil:
			return fmt.Errorf("its network helper does not show that it keeps to the agent's access: it gave no answer when it was asked for %s %s", place, why)
		case sandboxnet.CheckSignedAnswer(head, http.StatusForbidden, policy.EgressSignature()) != nil:
			return fmt.Errorf("its network helper does not keep to the agent's access: it did not refuse %s as it must %s", place, why)
		}
	}
	return nil
}

// askTunnel is the head of the helper's answer to a request for place.
func askTunnel(ctx context.Context, socket, place string) ([]byte, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	if _, err := conn.Write(sandboxnet.ProxyRequest(place)); err != nil {
		return nil, err
	}
	return sandboxnet.ReadProxyHead(conn, maxAnswerHead)
}

// egressService is the unit of the network helper. The digest ties it to the access and
// the sign-in of ag: it refuses to serve any other, also when systemd starts it again
// later.
func (a *app) egressService(ag localagent.Agent, program string) unit {
	return unit{
		Name: egressUnit(ag.Name), Description: "Network helper of the Ataniq agent " + ag.Name,
		Properties: []string{
			"Restart=on-failure", "RestartSec=1", "TimeoutStopSec=2", noKeys,
			"MemoryMax=256M", "TasksMax=64",
		},
		// The helper follows no link in its runtime folder, so it gets the real path.
		Env:  a.placesEnv(path.Dir(ag.Profile.Folder.RuntimeDir)),
		Argv: []string{program, ag.Name, ag.HelperDigest()},
	}
}

// noKeys gives a unit a session keyring of its own, without the keys that the
// user's login keeps in the kernel. It alone hides nothing from the agent, which
// could link the user's keyring by its number: the sandbox's filter refuses that.
const noKeys = "KeyringMode=private"

// placesEnv is the environment of both units. They look for the agent by the same
// variables as this command, and the user's systemd can have other values of them
// than the shell. An empty one counts as unset.
func (a *app) placesEnv(runtime string) []string {
	env := []string{"XDG_RUNTIME_DIR=" + runtime}
	for _, name := range []string{"HOME", "XDG_STATE_HOME", "XDG_CONFIG_HOME"} {
		env = append(env, name+"="+a.getenv(name))
	}
	return env
}

// agentService is the holder's unit. The time to stop leaves the holder room to
// end the agent and to write its last record: without that record the end looks
// like a crash.
func (a *app) agentService(ag localagent.Agent, program string, epoch uint64, intent string, goesOn bool, f form) unit {
	argv := append([]string{program}, holderArgs(ag.Name, epoch, intent, f.cols, f.rows)...)
	if goesOn {
		argv = append(argv, "--continue")
	}
	if f.job != nil {
		argv = append(argv, "--job")
		if f.job.cents > 0 {
			argv = append(argv, "--job-cents", strconv.FormatUint(f.job.cents, 10))
		}
	}
	return unit{
		Name: agentUnit(ag.Name), Description: "Ataniq agent " + ag.Name,
		Properties: []string{
			"Restart=no", "TimeoutStopSec=10", noKeys,
			"MemoryMax=50%", "MemorySwapMax=0", "TasksMax=1024", "OOMPolicy=continue",
			"StandardError=append:" + path.Join(ag.State, logFile),
			"ExecStopPost=/usr/bin/systemctl --user --no-block stop " + egressUnit(ag.Name),
		},
		Env:  a.placesEnv(a.getenv("XDG_RUNTIME_DIR")),
		Argv: argv,
	}
}

// holderArgs is what every command line of the holder has in this mode. The
// holder loads the agent by its name and takes everything else from it.
func holderArgs(name string, epoch uint64, intent string, cols, rows int) []string {
	within := func(n, unset, least, most int) string {
		if n == 0 {
			n = unset
		}
		return strconv.Itoa(max(least, min(n, most)))
	}
	return []string{
		"--local", name,
		"--epoch", strconv.FormatUint(epoch, 10),
		"--launch-intent", intent,
		"--cols", within(cols, 100, session.MinCols, session.MaxCols),
		"--rows", within(rows, 30, session.MinRows, session.MaxRows),
	}
}

// show gives the terminal to the console. The first window writes to the agent
// and a second one only looks on. So does each window of an agent that does a job.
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
	works := refusedWith(err, wire.CodeWriterRefused)
	if works || refusedWith(err, wire.CodeBusy) {
		role = wire.RoleViewer
		ticket, err = client(ag).Ticket(epoch, role)
		switch full := refusedWith(err, wire.CodeBusy); {
		case full && works:
			return fmt.Errorf("the agent %q is at work on a job and already open in a window, and there is no room for a second: close that one and try again", ag.Name)
		case full:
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
	argv := []string{console, "--attach", ag.Runtime, "--ticket-file", file, "--agent", ag.Name}
	if role == wire.RoleViewer {
		argv = append(argv, "--viewer")
		why := "is already open in another window. This one"
		if works {
			why = "is at work on a job. This window"
		}
		fmt.Fprintf(a.out, "%q %s shows it, and you cannot type here.\n", ag.Name, why)
	}
	if err := a.host.Handover(argv); err != nil {
		os.Remove(file)
		return fmt.Errorf("the agent %q runs but its window cannot be opened (%w): install the package of Ataniq again", ag.Name, err)
	}
	return nil
}

func refusedWith(err error, code string) bool {
	var no *holderctl.Refusal
	return errors.As(err, &no) && no.Code == code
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
	if errors.Is(loadErr, localagent.ErrOutdated) {
		loadErr = nil // all that a stop needs is known
	}
	// The runner of a job stops the agent itself. It needs the lock for that.
	working, err := a.units.Running(jobUnit(name))
	if err != nil {
		return noSystemd(err)
	}
	if working {
		if err := a.units.Stop(jobUnit(name)); err != nil {
			return fmt.Errorf("the job of the agent %q cannot be stopped (%w): try again, or log out, which ends it", name, err)
		}
	}
	known := &ag
	if loadErr == nil {
		lock, err := a.lock(ctx, ag)
		if err != nil {
			return err
		}
		defer lock.Close()
	} else {
		known = nil // it must still be stoppable
	}
	wasRunning, err := a.halt(ctx, name, known)
	if err != nil {
		return err
	}
	if loadErr != nil { // and ag is empty
		if ag, err = a.store.Places(name); err == nil {
			var lock *os.File
			if lock, err = a.lock(ctx, ag); err == nil {
				defer lock.Close()
			} else if errors.Is(err, errNoLock) {
				err = nil // no other command can have it either
			}
		}
	}
	if err == nil {
		err = a.settleStopped(ctx, ag)
	}
	if err != nil {
		fmt.Fprintf(a.errout, "How the last job of %q ended cannot be recorded: %s\n", name, visible(err.Error(), ""))
	}
	if !wasRunning && !working {
		fmt.Fprintf(a.out, "%q is not running.\n", name)
		return nil
	}
	fmt.Fprintf(a.out, "%q is stopped.\n", name)
	if loadErr == nil {
		fmt.Fprintf(a.out, "Its files are in %s. Treat them like a download.\nStart it again with: ataniq open %s\n", printable(ag.Folder), name)
	}
	return nil
}

// halt ends both units of an agent, and says whether the agent was running. The
// holder is asked first, so that the agent can end in good order, but not when ag is
// nil because the agent cannot be loaded. The caller has the agent's lock.
func (a *app) halt(ctx context.Context, name string, ag *localagent.Agent) (wasRunning bool, err error) {
	wasRunning, err = a.units.Running(agentUnit(name))
	if err != nil {
		return false, noSystemd(err)
	}
	if wasRunning && ag != nil {
		if epoch, err := client(*ag).Epoch(); err == nil && client(*ag).Stop(epoch) == nil {
			running := true
			for end := time.Now().Add(a.lim.stop); running && time.Now().Before(end) && a.pause(ctx); {
				if running, err = a.units.Running(agentUnit(name)); err != nil {
					return wasRunning, noSystemd(err)
				}
			}
		}
	}
	if err := a.units.Stop(agentUnit(name), egressUnit(name)); err != nil {
		return wasRunning, fmt.Errorf("the agent %q cannot be stopped (%w): try again, or log out, which ends it", name, err)
	}
	return wasRunning, nil
}
