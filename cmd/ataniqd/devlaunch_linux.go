//go:build linux && ataniq_devlaunch

package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"sync"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/clientapi"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leaddaemon"
	"ataniq/internal/leadlifecycle"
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
// again every 10 minutes. The returned stop ends the goroutine and returns only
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
// It has no caller yet: the dev build's run --managed calls it before
// leaddaemon.Run, refuses the run on its error and defers stop.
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
		}
	}()
	var once sync.Once
	return func() {
		once.Do(cancel)
		<-done
	}, nil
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

// devLaunchUsage is the usage of the command of the dev launch build.
const devLaunchUsage = "usage: ataniqd devlaunch request-start PROJECT ROLE [--config CONFIG]\n"

// devLaunchName is the command's name in its messages.
const devLaunchName = "ataniqd devlaunch"

// devLaunchCommand is ataniqd devlaunch, which only a build with the dev launch
// tag has (devlaunch_off_linux.go is the stub of every other build). It reports
// ok for the word devlaunch and nothing else.
func (a *app) devLaunchCommand(args []string) (int, bool) {
	if len(args) == 0 || args[0] != "devlaunch" {
		return 0, false
	}
	if len(args) < 2 || args[1] != "request-start" {
		fmt.Fprint(a.stderr, devLaunchUsage)
		return leaddaemon.ExitUsage, true
	}
	return a.requestStartCmd(args[2:]), true
}

// requestStartCmd is ataniqd devlaunch request-start PROJECT ROLE: root asks
// the dev daemon, over the root admin socket, to raise the seat's start card for
// one lead, and the command prints the card and its short code. It starts
// nothing: the owner decides on the seat. The command line is checked first
// (and reads nothing), then root, then the configuration, as the admin commands
// do.
func (a *app) requestStartCmd(args []string) int {
	fs := flag.NewFlagSet(devLaunchName, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var config string
	fs.StringVar(&config, "config", "", "managed configuration")
	var names []string
	for rest := args; ; {
		if err := fs.Parse(rest); err != nil {
			fmt.Fprint(a.stderr, devLaunchUsage)
			return leaddaemon.ExitUsage
		}
		if fs.NArg() == 0 {
			break
		}
		names, rest = append(names, fs.Arg(0)), fs.Args()[1:]
	}
	if len(names) != 2 || !leadrole.ValidProject(names[0]) || !leadrole.ValidProject(names[1]) ||
		config != "" && !managedConfigPath(config) {
		fmt.Fprint(a.stderr, devLaunchUsage)
		return leaddaemon.ExitUsage
	}
	c, code := a.adminClientFor(devLaunchName, config, nil)
	if code >= 0 {
		return code
	}
	var out leaddaemon.AdminDevRequested
	if code := c.call(leaddaemon.AdminDevRequestStart, leaddaemon.AdminDevRequestParams{Project: names[0], Role: names[1]}, &out); code >= 0 {
		return code
	}
	w := a.stdout
	fmt.Fprintf(w, "card: %s\n", leaddaemon.SafeText(out.Card))
	fmt.Fprintf(w, "code: %s\n", leaddaemon.SafeText(out.Code))
	fmt.Fprintf(w, "expires_at: %s\n", leaddaemon.SafeText(out.ExpiresAt))
	fmt.Fprintf(w, "lead: %s/%s (target %s)\n", leaddaemon.SafeText(out.Project), leaddaemon.SafeText(out.Role), leaddaemon.SafeText(out.Target))
	if out.Supersedes == "" {
		fmt.Fprintln(w, "launch after: (the role's first launch)")
	} else {
		fmt.Fprintf(w, "launch after: %s\n", leaddaemon.SafeText(out.Supersedes))
	}
	fmt.Fprintf(w, "waiver: sha256 %s, ends %s\n", leaddaemon.SafeText(out.WaiverSHA256), leaddaemon.SafeText(out.WaiverNotAfter))
	fmt.Fprintln(w, "Approve on the seat only the start card that shows this code.")
	return leaddaemon.ExitOK
}

// devAdminExplain is the fixed explanation of each refusal word of the dev
// request, or "" for a word that is not one.
func devAdminExplain(word string) string {
	return devAdminExplanations[word]
}

var devAdminExplanations = map[string]string{
	leaddaemon.AdminDevWaiverOff:         "no dev waiver is installed; the owner installs one first",
	leaddaemon.AdminDevWaiverInvalid:     "the dev waiver is damaged or not trusted; the daemon's log says more",
	leaddaemon.AdminDevWaiverExpired:     "the dev waiver has ended; the owner renews it first",
	leaddaemon.AdminDevWaiverNotYetValid: "the dev waiver does not begin yet; check the clock",
	leaddaemon.AdminDevMachineMismatch:   "the dev waiver is for another machine, or this machine cannot be told",
	leaddaemon.AdminDevProductionPins:    "the production pins file the dev waiver names is missing or is not that file",
	leaddaemon.AdminDevSunset:            "this dev build is past its sunset date; it starts nothing now",
	leaddaemon.AdminDevProductionHost:    "this host shows a production marker; a dev start never runs here",
	leaddaemon.AdminDevOutOfScope:        "the dev waiver does not list this project at this home",
	leaddaemon.AdminDevPhase:             "the phase of the dev waiver does not allow a start",
	leaddaemon.AdminDevLeadUnknown:       "no lead of that project and role is known to the daemon",
	leaddaemon.AdminDevLeadRunning:       "that lead is running; stop it first",
	leaddaemon.AdminDevLaunchGate:        "the launch gate refuses a start of that lead now",
	leaddaemon.AdminDevPlanInvalid:       "the start plan is not valid; the daemon's log says more",
	leaddaemon.AdminDevPlanChanged:       "the start plan changed since the card was raised; ask again",
	leaddaemon.AdminDevRequestWaiting:    "a start card already waits; decide it on the seat or wait until it ends",
	leaddaemon.AdminDevSeatUnreachable:   "no seat is connected; nothing was queued",
	leaddaemon.AdminDevCardsFull:         "the seat already lists as many cards as it can; decide some first",
}

// managedComposes is true: the dev launch build composes run --managed on the
// scratch machine (dev R1, Q6 (a)); no other build does.
const managedComposes = true

// devManagedUsage is the dev launch build's paragraph of the usage.
const devManagedUsage = `
This dev launch build composes run --managed CONFIG, on the scratch machine
only and never in a release: after the host, sunset and waiver checks it
serves the daemon socket (hello and status), the inherited desk and root
admin sockets and the seat gate, checks the home and settles the launches a
previous run left unsent. It starts no lead.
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
// waiver (it must be valid), the banner (devLaunchBegin, whose stop the caller
// defers until the daemon returns), and the dev request on the root admin
// socket, composed as its service says (the root desk's wrapper given to the
// control cards only). Each refusal is exit 10, naming its reason. It returns
// -1 to go on.
func (a *app) devLaunchManaged(mc *leaddaemon.ManagedConfig, st activation.State) (stop func(), code int) {
	refuse := func(format string, args ...any) (func(), int) {
		fmt.Fprintf(a.stderr, "ataniqd run: "+format+"\n", args...)
		return nil, leaddaemon.ExitConfig
	}
	if err := devManagedSunset(a.wallClock()()); err != nil {
		return refuse("%s: %s", leaddaemon.AdminDevSunset, leaddaemon.SafeText(err.Error()))
	}
	if err := devManagedHost(); err != nil {
		return refuse("%s: %s", leaddaemon.AdminDevProductionHost, leaddaemon.SafeText(err.Error()))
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
	port := &leaddaemon.StartPort{}
	starter := &devStarter{port: port}
	dev, err := leaddaemon.NewDevRequests(leaddaemon.DevRequestsConfig{
		Issuer: mc.Instance.Authority, Activation: a.activationReader(), Host: devManagedHost,
		Planner: devPlanner{port}, Starter: starter, Expiry: mc.Expiry, Now: now, Rand: rand.Reader,
		Log: func(format string, args ...any) { fmt.Fprintf(a.stderr, "ataniqd: "+format+"\n", args...) },
	})
	if err != nil {
		stop()
		return refuse("%s", leaddaemon.SafeText(err.Error()))
	}
	starter.root = dev.DeskName().Principal
	mc.Starts = port
	// No key of the run may be listed in the production pins file (dev 4.2).
	mc.KeyCheck = func(ids []string) error { return hostlayout.CheckPins(os.DirFS(devManagedRoot), ids) }
	// The drive's recheck (a) and (b) of the root desk's grant is the
	// request's recheck again, of the plan the grant carries.
	mc.RootRecheck = func(_ context.Context, g leaddaemon.StartGrant) error {
		plan := leaddaemon.DevStartPlan{Project: g.Project, Role: g.Role, Target: g.Target, Launch: g.Launch, Start: g.Start}
		if word := dev.RecheckPlan(plan); word != "" {
			fmt.Fprintf(a.stderr, "ataniqd: devlaunch: the start of %s/%s is void at its recheck: %s\n", leaddaemon.SafeText(g.Project), leaddaemon.SafeText(g.Role), word)
			return leadlifecycle.RecheckFailure{}
		}
		return nil
	}
	mc.Cards = func(desk leaddaemon.ControlDesk, desks []leaddaemon.ControlDeskName) (leaddaemon.ControlDesk, []leaddaemon.ControlDeskName, func(*leaddaemon.ControlCards, *leaddaemon.Admin) error) {
		return dev.Desk(desk), append(desks, dev.DeskName()), func(cards *leaddaemon.ControlCards, admin *leaddaemon.Admin) error {
			if err := dev.AttachCards(cards); err != nil {
				return err
			}
			if admin == nil {
				return errors.New("no admin service: the dev request is not served")
			}
			return admin.AttachDevRequests(dev)
		}
	}
	return stop, -1
}

// devPlanner adapts the composed planner to the dev request's planner port:
// the plan's members, and the planner's three words as the request's (any other
// error is the request's plan-invalid). It holds no other logic.
type devPlanner struct{ port *leaddaemon.StartPort }

func (p devPlanner) PlanStart(project, role string) (leaddaemon.DevStartPlan, error) {
	plan, err := p.port.PlanStart(project, role)
	switch {
	case errors.Is(err, leaddaemon.ErrPlanLeadUnknown):
		err = leaddaemon.ErrDevLeadUnknown
	case errors.Is(err, leaddaemon.ErrPlanLeadRunning):
		err = leaddaemon.ErrDevLeadRunning
	case errors.Is(err, leaddaemon.ErrPlanLaunchGate):
		err = leaddaemon.ErrDevLaunchGate
	}
	if err != nil {
		return leaddaemon.DevStartPlan{}, err
	}
	return leaddaemon.DevStartPlan{Project: plan.Project, Role: plan.Role, Target: plan.Target, Launch: plan.Launch, Start: plan.Start}, nil
}

// devStarter adapts the composed starter to the dev request's start port: an
// approval of the root desk's start card becomes a grant of the root desk,
// whose window is the request (the card's epoch). It holds no logic.
type devStarter struct {
	port *leaddaemon.StartPort
	root clientapi.Principal
}

func (s *devStarter) BeginStart(plan leaddaemon.DevStartPlan, d leaddaemon.StartDecision) error {
	return s.port.Begin(leaddaemon.StartGrant{
		Principal: s.root, Root: true, Epoch: uint64(plan.Start.WindowEpoch),
		Target: plan.Target, Launch: plan.Launch, Project: plan.Project, Role: plan.Role, Start: plan.Start,
		Approve: true, Decision: d,
	})
}
