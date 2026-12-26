//go:build linux && ataniq_devlaunch

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/clientapi"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leaddaemon"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
)

// The banner of the dev launch mode. This file, built only with the dev launch
// tag, holds the one place that builds the value a daemon serves in its hello
// and status results (clientapi.DevLaunch) and the loud log line that goes with
// it; a release build has no code that builds the value
// (devlaunch_off_linux.go is its counterpart and holds no more than a stub).

const (
	// devLaunchPrefix is the journal's warning priority: systemd reads a <N>
	// prefix on a line of a unit's standard error.
	devLaunchPrefix = "<4>ataniqd: "
	// devLaunchEvery is how often the banner line is written again.
	devLaunchEvery = 10 * time.Minute
)

// devLaunchBegin is the setter. It builds the banner from the verified dev
// waiver st holds, sets cfg.DevLaunch to it, writes the start line and the
// banner line to cfg.Log and starts a goroutine that writes the banner line
// again every 10 minutes, and after it the line that says which leads the
// daemon can take back. The daemon writes that one first itself, once it is
// ready. The returned stop ends the goroutine and returns only
// after it has ended; it is safe to call more than once, and no line is
// written after it returns.
//
// It refuses, with an error that names the reason and changes nothing (cfg is
// untouched, nothing is written, nothing is started), a state that is not a
// complete Valid one, a nil cfg.Log (the lines must go somewhere), a cfg that
// already has a banner, a clock at or after the waiver's end, a banner that
// does not validate and a log that fails to take either of the two first lines. It reads the state it is given and nothing else: the
// caller reads the waiver once, at the daemon's start, so that a renewal shows
// after a restart; it opens no file or socket and starts no process.
//
// Its caller is devLaunchManaged, the dev build's part of run --managed. That
// refuses the run on its error and returns stop, which run --managed defers
// before it runs the daemon.
func devLaunchBegin(cfg *leaddaemon.Config, st activation.State) (stop func(), err error) {
	if cfg == nil {
		return nil, errors.New("devlaunch-banner: no daemon configuration")
	}
	switch {
	case st.Status == activation.Off:
		return nil, errors.New("devlaunch-waiver: off")
	case st.Status != activation.Valid:
		return nil, errors.New("devlaunch-waiver: invalid " + leaddaemon.SafeText(devLaunchReason(st)))
	case st.Verified == nil:
		return nil, errors.New("devlaunch-waiver: invalid the reader returned no verified waiver")
	case cfg.Log == nil:
		return nil, errors.New("devlaunch-banner: no log to write the lines to")
	case cfg.DevLaunch != nil:
		return nil, errors.New("devlaunch-banner: the configuration already has a banner")
	}
	var clock leadunit.Clock = leadunit.SystemClock{}
	if cfg.Clock != nil {
		clock = cfg.Clock
	}
	banner, reason, err := devLaunchBanner(st.Verified)
	if err != nil {
		return nil, err
	}
	now := clock.Now()
	if !now.Before(banner.NotAfter) {
		return nil, errors.New("devlaunch-waiver: expired")
	}
	if err := banner.Validate(); err != nil {
		return nil, fmt.Errorf("devlaunch-banner: %w", err)
	}

	own := banner.Clone()
	log := cfg.Log
	// The warning must be on record before the daemon serves the banner: a log
	// that cannot take the two lines refuses the run, and cfg stays as it was.
	if _, err := log.Write([]byte(devLaunchPrefix + hostlayout.StartLine() + "\n")); err != nil {
		return nil, errors.New("devlaunch-banner: the log refused the start line")
	}
	if _, err := log.Write([]byte(devLaunchLine(*own, reason, now))); err != nil {
		return nil, errors.New("devlaunch-banner: the log refused the banner line")
	}
	cfg.DevLaunch = banner.Clone()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			if clock.Sleep(ctx, devLaunchEvery) != nil || ctx.Err() != nil {
				return
			}
			log.Write([]byte(devLaunchLine(*own, reason, clock.Now())))
			log.Write([]byte("ataniqd: " + leaddaemon.ManagedHandoverLine() + "\n"))
		}
	}()
	var once sync.Once
	return func() {
		once.Do(cancel)
		<-done
	}, nil
}

// devCommand handles the commands that only the dev launch build has. The one
// there is, lead-handover, prints which leads a daemon of this build can take
// back over a planned restart. It reads no file and no configuration, so that a
// build can be asked before it is installed.
func (a *app) devCommand(args []string) (int, bool) {
	if args[0] != "lead-handover" {
		return 0, false
	}
	if len(args) != 1 {
		fmt.Fprint(a.stderr, usageText())
		return leaddaemon.ExitUsage, true
	}
	fmt.Fprintln(a.stdout, leaddaemon.LeadHandoverLine())
	return leaddaemon.ExitOK, true
}

// devAdmin handles the scratch machine's root-only commands, define and retire.
func (a *app) devAdmin(args []string) (int, bool) {
	if len(args) == 0 || (args[0] != "define" && args[0] != "retire") {
		return 0, false
	}
	verb := args[0]
	fs := flag.NewFlagSet("admin "+verb, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var project, config string
	fs.Func("project", "one project name", func(name string) error {
		if project != "" || !leadrole.ValidProject(name) {
			return errors.New("one project name required")
		}
		project = name
		return nil
	})
	fs.StringVar(&config, "config", "", "managed configuration")
	err := fs.Parse(args[1:])
	_, reserved := leadrole.ReservedOf(project)
	if err != nil || fs.NArg() != 0 || !leadrole.ValidProject(project) || reserved || (config != "" && !managedConfigPath(config)) {
		_, code := a.adminUsageExit("expected %s --project NAME [--config CONFIG]", verb)
		return code, true
	}
	c, code := a.adminClientFor("ataniqd-devlaunch admin "+verb, config, nil)
	if code >= 0 {
		return code, true
	}
	if verb == "retire" {
		return c.retire(project), true
	}
	var result leaddaemon.AdminDefined
	if code := c.call(leaddaemon.AdminDefine, leaddaemon.AdminDefineParams{Project: project}, &result); code >= 0 {
		return code, true
	}
	switch result.Outcome {
	case "defined", "updated", "unchanged":
		fmt.Fprintf(a.stdout, "%s/lead: %s\n", project, result.Outcome)
		return leaddaemon.ExitOK, true
	default:
		fmt.Fprintln(a.stderr, "ataniqd-devlaunch admin define: unknown outcome")
		return leaddaemon.ExitProtocol, true
	}
}

// retire is admin retire. ExitFailure says that launches are left: the daemon
// refused nothing, and the same command looks at them again. It asks the
// launcher for each that is of the running boot and has a line that can be read.
func (c adminClient) retire(project string) int {
	var res leaddaemon.AdminRetired
	if code := c.call(leaddaemon.AdminRetire, leaddaemon.AdminRetireParams{Project: project}, &res); code >= 0 {
		return code
	}
	w := c.a.stdout
	fmt.Fprintf(w, "%s: retired %d\n", project, res.Retired)
	if res.Left > 0 {
		fmt.Fprintf(w, "%s: left %d (%s)\n", project, res.Left, leaddaemon.SafeText(strings.Join(res.Codes, " ")))
	}
	fmt.Fprintf(w, "%s: removed %s\n", project, yesNo(res.Removed))
	if res.Left != 0 {
		return leaddaemon.ExitFailure
	}
	return leaddaemon.ExitOK
}

// devLaunchReason is the reason of a state that is not Valid, the word and
// detail of the refusal that made it.
func devLaunchReason(st activation.State) string {
	if st.Reason == nil {
		return "no reason given"
	}
	if st.Reason.Detail != "" {
		return st.Reason.Detail
	}
	return string(st.Reason.Reason)
}

// devLaunchBanner builds the value from a verified waiver, and returns the
// waiver's reason beside it: the reason is for the log line and is not on the
// wire. It is the one function of the package that reads a waiver member.
func devLaunchBanner(v *activation.Verified) (clientapi.DevLaunch, string, error) {
	words, err := digestWords(v.Digest)
	if err != nil {
		return clientapi.DevLaunch{}, "", fmt.Errorf("devlaunch-banner: %w", err)
	}
	notAfter, err := time.Parse(devLaunchTimeLayout, v.Record.Waiver.NotAfter)
	if err != nil {
		return clientapi.DevLaunch{}, "", errors.New("devlaunch-waiver: invalid not_after")
	}
	projects := make([]string, 0, len(v.Record.Scope))
	for _, s := range v.Record.Scope {
		projects = append(projects, s.Project)
	}
	slices.Sort(projects)
	return clientapi.DevLaunch{
		WaiverSHA256: v.Digest,
		Words:        words,
		NotAfter:     notAfter.UTC(),
		Epoch:        v.Record.ActivationEpoch,
		Projects:     slices.Compact(projects),
	}, v.Record.Waiver.Reason, nil
}

// devLaunchTimeLayout is the waiver's time form, the 20 bytes of the wire.
const devLaunchTimeLayout = "2006-01-02T15:04:05Z"

// devLaunchLine is the banner line for the clock's time now, with its journal
// priority and its LF, in one string for one Write. H is the whole hours to the
// waiver's end, rounded down; once now is at or after it the line says
// expired.
func devLaunchLine(b clientapi.DevLaunch, reason string, now time.Time) string {
	left := "(expired)"
	if rest := b.NotAfter.Sub(now); rest > 0 {
		left = fmt.Sprintf("(%d h left)", int64(rest/time.Hour))
	}
	return fmt.Sprintf("%sDEV LAUNCH MODE: unqualified, no signed go. Waiver %s epoch %d expires %s %s. Reason: %s\n",
		devLaunchPrefix, b.Words, b.Epoch, b.NotAfter.UTC().Format(devLaunchTimeLayout), left, leaddaemon.SafeText(reason))
}

// managedComposes is true: the dev launch build composes run --managed on the
// scratch machine (dev R1, Q6 (a)); no other build does.
const managedComposes = true

// devManagedUsage is the dev launch build's paragraph of the usage.
const devManagedUsage = `
       ataniqd-devlaunch admin define --project NAME [--config CONFIG]
       ataniqd-devlaunch admin retire --project NAME [--config CONFIG]
       ataniqd-devlaunch lead-handover

This dev launch build composes run --managed CONFIG, on the scratch machine
only and never in a release: after the host, sunset and waiver checks it
serves the daemon socket (hello and status), the inherited desk and root
admin sockets and the seat gate, checks the home and settles the launches a
previous run left unsent. It starts no lead.

  lead-handover   print, as one line, the format of the lead handover file and
                  the range of holder versions that a daemon of this build can
                  take back over a planned restart; it reads no file
`

// The host and sunset checks of the dev run, the daemon's own executable and
// the root the host's markers are read under (the only place it is written);
// a test replaces them.
var (
	devManagedSunset = hostlayout.CheckSunset
	devOwnExe        = os.Executable
	devManagedRoot   = "/"
	devManagedHost   = func() error {
		exe, err := devOwnExe()
		if err != nil {
			return errors.New("the daemon's own path cannot be read")
		}
		if !path.IsAbs(exe) || path.Clean(exe) != exe {
			return &hostlayout.Refusal{Code: hostlayout.CodeOutsideTrustRoot, Marker: "own-path", Detail: "not absolute and clean"}
		}
		return devHostCheck(os.DirFS(devManagedRoot), exe)
	}
)

// devHostCheck is the dev daemon's check of the host and of itself, as the
// home's, the launcher's and the witness's: no production marker under root,
// exe one of the dev executables in the dev folder (dev R3: run --managed is
// not one of the two exempt read-only commands), and exe the daemon's.
func devHostCheck(root fs.FS, exe string) error {
	if err := hostlayout.CheckHost(root, exe); err != nil {
		return err
	}
	if err := hostlayout.CheckSelf(exe, "run"); err != nil {
		return err
	}
	if path.Base(exe) != hostlayout.Current().DaemonExe {
		return &hostlayout.Refusal{Code: hostlayout.CodeOutsideTrustRoot, Marker: "own-path", Detail: "not the daemon executable"}
	}
	return nil
}

// devLaunchManaged is the dev launch build's part of run --managed, after the
// config, the instance and the activation record were read and before any
// other file is: the sunset, the host (any production marker refuses), the
// waiver, banner and rechecks at a desk start.
func (a *app) devLaunchManaged(mc *leaddaemon.ManagedConfig, st activation.State) (stop func(), code int) {
	refuse := func(format string, args ...any) (func(), int) {
		fmt.Fprintf(a.stderr, "ataniqd run: "+format+"\n", args...)
		return nil, leaddaemon.ExitConfig
	}
	if err := devManagedSunset(a.wallClock()()); err != nil {
		return refuse("%s: %s", "devlaunch-sunset", leaddaemon.SafeText(err.Error()))
	}
	if err := devManagedHost(); err != nil {
		return refuse("%s: %s", "production-host", leaddaemon.SafeText(err.Error()))
	}
	if st.Status != activation.Valid || st.Verified == nil {
		return refuse("devlaunch-waiver: %s %s", st.Status, leaddaemon.SafeText(devLaunchReason(st)))
	}
	stop, err := devLaunchBegin(&mc.Config, st)
	if err != nil {
		return refuse("%s", leaddaemon.SafeText(err.Error()))
	}
	now := time.Now
	if mc.Clock != nil {
		now = mc.Clock.Now
	}
	banner := mc.DevLaunch.Clone()
	reason := st.Verified.Record.Waiver.Reason
	log := mc.Log
	mc.Expiry = leaddaemon.NewDevExpiry(banner.NotAfter, now, func(event string) {
		fmt.Fprint(log, devLaunchPrefix+event+"\n"+devLaunchLine(*banner, reason, now()))
	})
	// The daemon reads the record again when it stops, to tell a planned
	// restart from any other stop.
	read := a.activationReader()
	mc.Handover = leaddaemon.NewDevHandover(*st.Verified, read)
	// Re-read host and waiver at both sides of the bind. A start rests on the
	// waiver that this daemon started with: after any change of it a start needs
	// a new daemon run and a new seat decision. A lead that runs already needs
	// no new decision if the change is a deploy's or a renewal's, which leave
	// everything but the epoch, the builds and the two times as it is. The next
	// daemon then takes the lead back if it proves to run on unchanged, and
	// still ends it at the end of the waiver that it was started under.
	clock, digest := a.wallClock(), st.Verified.Digest
	mc.DeskRecheck = func(ctx context.Context, g leaddaemon.StartGrant) error {
		now := clock()
		if ctx.Err() != nil || g.Root || devManagedSunset(now) != nil || devManagedHost() != nil {
			return errors.New("dev start: host check failed")
		}
		current := read()
		if current.Status != activation.Valid || current.Verified == nil || digest == "" || current.Verified.Digest != digest {
			return errors.New("dev start: waiver changed or unavailable")
		}
		r := current.Verified.Record
		end, err := time.Parse(devLaunchTimeLayout, r.Waiver.NotAfter)
		if err != nil || !now.Before(end) || r.CheckPhase(activation.OpStart) != nil || r.CheckScope(g.Start.Key.Home, g.Project) != nil {
			return errors.New("dev start: waiver refuses this start")
		}
		return nil
	}
	mc.KeyCheck = func(ids []string) error { return hostlayout.CheckPins(os.DirFS(devManagedRoot), ids) }
	return stop, -1
}

// refusedStart removes the lead handover file that an earlier daemon may have
// left for this one, which refused to start and will not take it. It changes no
// exit code. A start by another user than the daemon's, root among them, is not
// the start that the file waits for: it opens, locks and removes nothing.
func (a *app) refusedStart(c managedConfig) {
	if checkManagedUser(c, a.effectiveUID()()) != nil {
		return
	}
	if err := leaddaemon.RemoveHandover(c.StateDir, c.RuntimeDir, c.DaemonUID); err != nil {
		fmt.Fprintf(a.stderr, "ataniqd run: a lead handover left behind is not removed: %s\n", leaddaemon.SafeText(err.Error()))
	}
}
