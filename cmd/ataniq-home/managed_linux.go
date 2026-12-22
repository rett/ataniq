package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"ataniq/internal/activation"
	cp "ataniq/internal/checkpoint"
	"ataniq/internal/checkpoint/link"
	"ataniq/internal/enrollment"
	"ataniq/internal/homegate"
	"ataniq/internal/homeserve"
	"ataniq/internal/peercred"
	"ataniq/internal/pidfd"
)

// loadActivation reads the host's managed activation record. It is the one
// place the command names the reader; its paths are the build's layout, fixed
// in code, and no configuration member or flag names them.
var loadActivation = activation.Load

// managedEnv carries every seam of the managed commands: client enroll needs
// none, the project commands and serve --managed read the host and open
// listeners only through these. Tests replace each of them.
type managedEnv struct {
	// activation reads the activation record (activation.Load).
	activation func() activation.State
	// clock stamps the launch records and the witness views, for the store
	// and the backend alike.
	clock enrollment.Clock
	// bootID reads the kernel's boot identity.
	bootID func() (string, error)
	// invocationID, pid and start name this process in a claim: the
	// supervisor's invocation ID, the process ID and its start in Unix
	// seconds.
	invocationID string
	pid, start   uint64
	// listenLink opens the witness link's listener on the configured address.
	listenLink func(network, address string) (net.Listener, error)
	// connect makes the home's signed grant check through the link.
	connect func(ctx context.Context, ep *link.Endpoint, slot cp.Slot, home, session ed25519.PrivateKey) (cp.Client, error)
	// startStore opens the admitted store with its launch log.
	startStore func(ctx context.Context, root enrollment.LedgerStore, b enrollment.Binding, client cp.Client,
		session ed25519.PrivateKey, restart *enrollment.Restart, l enrollment.LaunchLog) (*enrollment.Store, error)
	// shutdown is the clean stop of the store: stop issuing, yield, close.
	shutdown func(ctx context.Context, s *enrollment.Store) (bool, error)
	// awaitHold waits before a project step retries an advance the
	// witness held, or returns the context's error.
	awaitHold func(ctx context.Context) error

	// ctx is the parent of the context a command stops on: SIGTERM and an
	// interrupt end it, and so does a test.
	ctx context.Context
	// peers reads a gate peer's user ID and control group before any byte.
	peers peercred.Reader
	// ticks drives the backend's witness refresh; nil is a ticker.
	ticks func(time.Duration) (<-chan time.Time, func())
	// listenGate checks the gate folder and listens on the gate socket.
	listenGate func(path string) (homegate.Listener, error)
	// serveGate serves the gate until ctx ends and every connection ended.
	serveGate func(ctx context.Context, srv *homegate.Server, l homegate.Listener) error
	// checkKeys refuses every command that opens the managed witness session
	// (serve --managed and project enroll) when a key the home signs or
	// trusts with is a production key: openManaged calls it first, with the
	// OpenSSH fingerprints of the home's key, the witness key the binding
	// pins and the daemon's key, in that order. nil means no check. Only entry sets it, to devKeyCheck, which
	// is nil in every build without the dev launch tag.
	checkKeys func(keyIDs []string) error
}

// holdRetry is how often a project step retries an advance under the
// witness's advance hold: a challenged read each time, far below the link's
// allowance.
const holdRetry = 10 * time.Second

// productionEnv is the environment of the installed command.
func productionEnv() *managedEnv {
	invocation := os.Getenv("INVOCATION_ID")
	if invocation == "" {
		invocation = "manual-" + strconv.Itoa(os.Getpid())
	}
	return &managedEnv{
		activation:   loadActivation,
		clock:        homeserve.KernelClock(),
		bootID:       pidfd.BootID,
		invocationID: invocation,
		pid:          uint64(os.Getpid()),
		start:        uint64(time.Now().Unix()),
		listenLink:   net.Listen,
		connect: func(ctx context.Context, ep *link.Endpoint, slot cp.Slot, home, session ed25519.PrivateKey) (cp.Client, error) {
			return ep.Connect(ctx, slot, home, session)
		},
		startStore: func(ctx context.Context, root enrollment.LedgerStore, b enrollment.Binding, client cp.Client,
			session ed25519.PrivateKey, restart *enrollment.Restart, l enrollment.LaunchLog) (*enrollment.Store, error) {
			return enrollment.StartWithLaunchLog(ctx, root, b, client, session, nil, restart, l)
		},
		shutdown: func(ctx context.Context, s *enrollment.Store) (bool, error) {
			return s.Shutdown(ctx, cp.LaunchHead{})
		},
		ctx:        context.Background(),
		peers:      peercred.New(),
		listenGate: listenGate,
		serveGate: func(ctx context.Context, srv *homegate.Server, l homegate.Listener) error {
			return srv.Serve(ctx, l)
		},
		awaitHold: func(ctx context.Context) error {
			t := time.NewTimer(holdRetry)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		},
	}
}

// managedSetup is what the managed commands check before any listener or
// witness call: the installation lock, the pairing, the binding and the
// daemon's pin.
type managedSetup struct {
	lock    *os.File
	pairing pairing
	binding enrollment.Binding
	pin     daemonPin
}

func (s *managedSetup) close() {
	clear(s.pairing.home.key)
	s.lock.Close()
}

// managedPreflight refuses a binding that is unset or inside the state root
// before it locks, then takes the installation lock (exclusive for a command
// that changes the ledger, shared for serve), refuses a retired home, loads
// the pairing and refuses a binding that is absent or differs from the
// configuration and a missing daemon pin. It calls no witness and opens no
// listener.
func managedPreflight(c config, name string, exclusive bool) (*managedSetup, error) {
	if !bindingOutsideState(c) {
		return nil, fmt.Errorf("binding: %s requires the installation binding outside the state root", name)
	}
	lock, err := lockInstallation(c.Binding, exclusive)
	if err != nil {
		return nil, err
	}
	s := &managedSetup{lock: lock}
	fail := func(err error) (*managedSetup, error) {
		s.close()
		return nil, err
	}
	retired, err := isRetired(c)
	if err != nil {
		return fail(err)
	}
	if retired {
		return fail(errRetired)
	}
	if s.pairing, err = loadPairing(c); err != nil {
		return fail(err)
	}
	_, b, err := bindingStatus(c, s.pairing.home.key.Public().(ed25519.PublicKey))
	if err != nil {
		return fail(storeAction(err))
	}
	if b == nil {
		return fail(fmt.Errorf("binding: %s requires a finalized enrollment", name))
	}
	s.binding = *b
	if s.pin, err = readDaemonPin(lock, b.Header.Authority); err != nil {
		return fail(err)
	}
	return s, nil
}

// managedHome is an open managed store and the witness link it is served
// over.
type managedHome struct {
	env     *managedEnv
	bootID  string
	store   *enrollment.Store
	session ed25519.PrivateKey
	stop    context.CancelFunc
	done    chan error
}

// storeAction adds the owner's step that the store names for its refusal, if
// it names one.
func storeAction(err error) error {
	if action := enrollment.Action(err); action != "" {
		return fmt.Errorf("%w\nowner action: %s", err, action)
	}
	return err
}

// managedRefusal adds the owner's step to a refusal that keeps the home down.
func managedRefusal(err error) error {
	if enrollment.Action(err) != "" {
		return storeAction(err)
	}
	return ownerAction(err)
}

// openManaged opens the witness link's listener and serves the link, connects
// and opens the store with its launch log, which the first managed open
// creates. A start refusal comes back with the owner's step. The first step is
// the dev launch key check (env.checkKeys, when set), before any listener,
// witness call, claim, signature or append, so every command that opens the
// managed witness session is checked, and its refusal comes back as it is.
func openManaged(ctx context.Context, env *managedEnv, c config, s *managedSetup) (_ *managedHome, err error) {
	if env.checkKeys != nil {
		home := s.pairing.home.key.Public().(ed25519.PublicKey)
		if err := env.checkKeys(keyIDs(home, s.binding.WitnessPin, s.pin.PublicKey)); err != nil {
			return nil, err
		}
	}
	ep, err := homeEndpoint(c, s.pairing)
	if err != nil {
		return nil, err
	}
	bootID, err := env.bootID()
	if err != nil {
		return nil, fmt.Errorf("boot identity: %w", err)
	}
	l, err := env.listenLink("tcp", c.Listen)
	if err != nil {
		return nil, fmt.Errorf("listen: %w", err)
	}
	linkCtx, stop := context.WithCancel(context.Background())
	m := &managedHome{env: env, bootID: bootID, stop: stop, done: make(chan error, 1)}
	go func() { m.done <- serve(linkCtx, ep, l, io.Discard) }()
	defer func() {
		if err != nil {
			err = errors.Join(err, m.closeLink())
			clear(m.session)
		}
	}()
	if _, m.session, err = ed25519.GenerateKey(nil); err != nil {
		return nil, err
	}
	client, err := env.connect(ctx, ep, c.Slot, s.pairing.home.key, m.session)
	if errors.Is(err, cp.ErrUnavailable) {
		err = &enrollment.Error{Reason: enrollment.Unreachable, Err: err}
	}
	if err != nil {
		return nil, managedRefusal(err)
	}
	restart := &enrollment.Restart{BootID: bootID,
		Process: cp.Process{InvocationID: env.invocationID, PID: env.pid, Start: env.start}}
	m.store, err = env.startStore(ctx, enrollment.FileRoot{Path: c.State}, s.binding, client, m.session, restart,
		enrollment.LaunchLog{BindingDir: filepath.Dir(c.Binding), HomeKey: s.pairing.home.key, Clock: env.clock})
	if err != nil {
		return nil, managedRefusal(err)
	}
	return m, nil
}

// closeLink stops serving the link and waits for its listener to close.
func (m *managedHome) closeLink() error {
	m.stop()
	return <-m.done
}

// shutdown yields the witness session while the link is still served, then
// closes the link, so the next command or start makes an ordinary claim.
func (m *managedHome) shutdown() (bool, error) {
	yielded, err := m.env.shutdown(context.Background(), m.store)
	clear(m.session)
	return yielded, errors.Join(err, m.closeLink())
}

// abandon closes the store without a yield (a lost session must not be
// yielded) and closes the link.
func (m *managedHome) abandon() error {
	err := m.store.Close()
	clear(m.session)
	return errors.Join(err, m.closeLink())
}

// yieldFailure is what a failed yield prints: the store is closed and the
// next start reclaims.
func yieldFailure(err error) string {
	return "home yield failed: " + managedRefusal(err).Error() +
		"\nthe store is closed; the next start reclaims the session after the witness lease"
}
