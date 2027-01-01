// Command ataniq-phone is the service with which the user answers the questions of
// the agents on their own phone. It is one process of the user, never root, and
// runs until a signal ends it. It has three doors:
//
//   - the web app of package phoneapp, in plain HTTP on 127.0.0.1. A proxy of the
//     user's choice brings TLS and must keep the Host header. Every program and
//     every user of this machine can reach that port, and gets no further there
//     than a stranger who knows the address: to the page "Sign in".
//   - the socket of package asklink, where the agents' network helpers ask.
//   - the socket of package phonectl, where the command on the computer pairs a
//     phone. Nothing there answers a question.
//
// The questions are only in memory. When the service ends, every open question
// goes back to its agent's client without a decision.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/asklink"
	"ataniq/internal/localagent"
	"ataniq/internal/localask"
	"ataniq/internal/localjobs"
	"ataniq/internal/phoneapp"
	"ataniq/internal/phonectl"
)

const (
	exitOK    = 0
	exitFail  = 1
	exitUsage = 2

	// subscriptions is the file of the phones' addresses for notices.
	subscriptions = "notices.json"

	// endTime is for the requests that are open at the end. A stop of an agent is
	// the longest of them.
	endTime = 20 * time.Second
)

// version is what --version reports. A build that wants the real number sets it
// with -ldflags "-X main.version=N".
var version = "0.0.0-dev"

const usageText = `Usage:
  ataniq-phone
  ataniq-phone --help
  ataniq-phone --version

ataniq-phone lets you answer the questions of your agents on your phone, see what
the agents do and stop them. The command "ataniq phone" sets it up, and systemd
starts it. It has no options: the settings are in the folder ataniq/phone of your
state folder (XDG_STATE_HOME, or ~/.local/state).

It serves plain HTTP on 127.0.0.1 only. A phone needs HTTPS, so a proxy of your
choice must stand in front, under the address in the settings.

SIGTERM or SIGINT ends it. Questions that are open then go back to the agents
without an answer. It does not run as root. The log on standard error never has a
question, a pairing code or the address of a phone for notices.

Exit status: 0 ended by a signal, 1 refused or failed, 2 wrong usage.
`

// process is what the command takes from outside, so that a test can give it
// something else.
type process struct {
	getenv      func(string) string
	uid         int
	out, errout io.Writer
	units       units
	lim         limits
	listen      func(network, address string) (net.Listener, error)
	push        *http.Client // for the notices
}

func main() {
	// Without this a log that nobody reads any more would end the service.
	signal.Ignore(syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	code := run(ctx, os.Args[1:], process{
		getenv: os.Getenv, uid: os.Geteuid(), out: os.Stdout, errout: os.Stderr,
		units: systemd{runProgram}, lim: realLimits, listen: net.Listen, push: pushClient(),
	})
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, p process) int {
	switch {
	case slices.Equal(args, []string{"--help"}):
		fmt.Fprint(p.out, usageText)
		return exitOK
	case slices.Equal(args, []string{"--version"}):
		fmt.Fprintf(p.out, "ataniq-phone %s\n", version)
		return exitOK
	case len(args) != 0:
		fmt.Fprintf(p.errout, "ataniq-phone: it takes nothing but --help or --version\n\n%s", usageText)
		return exitUsage
	}
	log := logger(p.errout)
	if err := serve(ctx, p, log); err != nil {
		log(err.Error())
		return exitFail
	}
	return exitOK
}

// logger writes each text as one line that can do nothing to a terminal.
func logger(w io.Writer) func(string) {
	var mu sync.Mutex
	return func(text string) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintf(w, "ataniq-phone: %s\n", localjobs.Printable(text))
	}
}

// pushClient goes to the push services only, and by no proxy of the environment.
func pushClient() *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		IdleConnTimeout:       30 * time.Second,
		DisableCompression:    true,
	}}
}

func serve(ctx context.Context, p process, log func(string)) (err error) {
	if p.uid == 0 {
		return errors.New("refused: it does not run as root; start it as the user whose agents it serves")
	}
	places, err := phonectl.FindPlaces(p.getenv)
	if err != nil {
		return fmt.Errorf("refused: %w", err)
	}
	settings, err := phonectl.ReadSettings(places.State)
	if errors.Is(err, phonectl.ErrNotSetUp) {
		return fmt.Errorf("refused: %w: type: ataniq phone setup", err)
	}
	if err != nil {
		return fmt.Errorf("refused: %w", err)
	}
	agentStore, err := localagent.Open(p.getenv)
	if err != nil {
		return fmt.Errorf("refused: %w", err)
	}
	if err := keepApart(agentStore, places.State); err != nil {
		return fmt.Errorf("refused: %w", err)
	}
	if err := places.Make(); err != nil {
		return fmt.Errorf("refused: %w", err)
	}

	queue := localask.NewQueue(localask.Clock{Now: time.Now, After: time.After})
	defer queue.Close()
	ctl := &control{queue: queue, settings: settings, log: log}
	// This socket comes first: its folder is the lock that keeps a second service
	// out. It answers only once all the rest is there.
	link, err := phonectl.Listen(places.Control, ctl)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return errors.New("refused: another ataniq-phone already runs")
	}
	if err != nil {
		return fmt.Errorf("refused: %w", err)
	}
	defer link.Close()
	asks, err := asklink.Listen(places.Ask, queue.Ask)
	if err != nil {
		return fmt.Errorf("refused: %w", err)
	}
	defer asks.Close()

	keys, err := seatkeys.OpenKeys(filepath.Join(places.State, seatkeys.KeysFileName))
	if err != nil {
		return fmt.Errorf("refused: the list of the phones cannot be used: %w", err)
	}
	defer func() { err = errors.Join(err, keys.Close()) }()
	ctl.keys = keys

	cfg := phoneapp.Config{
		Origin: settings.Origin, RPID: settings.Host(), Questions: queue, Keys: keys, Log: log,
		Agents: &agents{store: agentStore, units: p.units, jobs: filepath.Join(filepath.Dir(places.State), "local", "jobs"), lim: p.lim},
		Clock:  localask.Clock{Now: time.Now, After: time.After},
	}
	says := "off"
	if settings.Notices {
		says = "on"
		key, err := phonectl.NoticeKey(places.State)
		if err != nil {
			return fmt.Errorf("refused: %w", err)
		}
		// The push services want to know whom they can turn to, and the address of
		// the app is all that is known of the user.
		cfg.Notices = &phoneapp.Notices{File: filepath.Join(places.State, subscriptions), Key: key, Subject: settings.Origin, Client: p.push}
	}
	if ctl.app, err = phoneapp.New(cfg); err != nil {
		return fmt.Errorf("refused: %w", err)
	}

	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(settings.Port))
	listener, err := p.listen("tcp4", address)
	if errors.Is(err, unix.EADDRINUSE) {
		return fmt.Errorf("refused: another program already uses the port %d: choose another one with: ataniq phone setup", settings.Port)
	}
	if err != nil {
		return fmt.Errorf("refused: %w", err)
	}
	log(fmt.Sprintf("serving %s on %s, notices %s", settings.Origin, address, says))
	err = together(ctx,
		func(ctx context.Context) error { return serveHTTP(ctx, listener, ctl.app, log) },
		asks.Serve,
		link.Serve,
		func(ctx context.Context) error { ctl.app.Run(ctx); return nil },
	)
	if err == nil {
		log("ended")
	}
	return err
}

// keepApart refuses an agent whose folder would show it the files of the service.
func keepApart(s store, state string) error {
	entries, err := s.List()
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Folder != "" && (within(e.Folder, state) || within(state, e.Folder)) {
			return fmt.Errorf("the agent %q works in %s, where the phone's keys are: remove the agent, and make it anew for another folder", e.Name, e.Folder)
		}
	}
	return nil
}

func within(p, folder string) bool {
	return p == folder || strings.HasPrefix(p, strings.TrimSuffix(folder, "/")+"/")
}

// together runs the parts until ctx ends or one of them does, and waits for all.
func together(ctx context.Context, parts ...func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errs := make([]error, len(parts))
	var wg sync.WaitGroup
	for i, part := range parts {
		wg.Go(func() {
			defer cancel()
			errs[i] = part(ctx)
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

// webTrouble takes the place of what the web server itself logs. That can hold
// the panic of a page, and a page has text of agents.
type webTrouble func(string)

func (w webTrouble) Write(b []byte) (int, error) {
	w("the web server had trouble with a request")
	return len(b), nil
}

func serveHTTP(ctx context.Context, l net.Listener, app http.Handler, trouble func(string)) error {
	srv := &http.Server{
		Handler:           app,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      40 * time.Second, // longer than a stop of an agent takes
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          log.New(webTrouble(trouble), "", 0),
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(l) }()
	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	last, cancel := context.WithTimeout(context.Background(), endTime)
	defer cancel()
	if err := srv.Shutdown(last); err != nil {
		srv.Close()
	}
	<-served
	return nil
}
