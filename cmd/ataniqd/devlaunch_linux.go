//go:build linux && ataniq_devlaunch

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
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

// devLaunchManaged is the dev launch build's part of run --managed. No build
// composes run --managed yet, so it does nothing.
func (a *app) devLaunchManaged(*leaddaemon.ManagedConfig, activation.State) (stop func(), code int) {
	return func() {}, -1
}
