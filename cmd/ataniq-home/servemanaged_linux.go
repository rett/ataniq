package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	cp "ataniq/internal/checkpoint"
	"ataniq/internal/homegate"
	"ataniq/internal/homeserve"
)

// errFenced is the exit of a home that lost its witness session.
var errFenced = errors.New("witness-fenced: the witness shows another session or a higher fence for this home; it issued nothing more and did not yield\n" +
	"owner action: read slot-status at the witness; stop and fence any other process or copy of this home's files that holds the slot, then start the home again")

// serveManaged is serve --managed: the shared installation lock, as serve
// holds it, and the managed preflight, then the managed serving.
func serveManaged(env *managedEnv, c config, out, diag io.Writer) error {
	s, err := managedPreflight(c, "serve --managed", false)
	if err != nil {
		return err
	}
	defer s.close()
	// Before any listener, witness call or store: the keys the home signs
	// and trusts with are not production's (a dev launch build only).
	if env.checkKeys != nil {
		home := s.pairing.home.key.Public().(ed25519.PublicKey)
		if err := env.checkKeys(keyIDs(home, s.binding.WitnessPin, s.pin.PublicKey)); err != nil {
			return err
		}
	}
	ctx, cancel := signal.NotifyContext(env.ctx, os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return runManaged(ctx, env, c, s, out, diag)
}

// keyIDs are the OpenSSH fingerprints of the keys, in order. A key that has
// none gives the empty string, which no check accepts as a fingerprint, so a
// key is never skipped.
func keyIDs(keys ...ed25519.PublicKey) []string {
	ids := make([]string, len(keys))
	for i, k := range keys {
		ids[i], _ = cp.KeyID(k)
	}
	return ids
}

// runManaged serves the witness link, opens the store, starts the backend and
// its refresh, and only then opens the gate. It serves until ctx ends (SIGTERM
// or an interrupt), the witness shows the session lost, or the gate or the
// refresh fails.
func runManaged(ctx context.Context, env *managedEnv, c config, s *managedSetup, out, diag io.Writer) error {
	m, err := openManaged(ctx, env, c, s)
	if err != nil {
		return err
	}
	head, err := m.store.LaunchHead()
	if err != nil {
		_, yieldErr := m.shutdown()
		return errors.Join(managedRefusal(err), yieldErr)
	}
	be, err := homeserve.New(homeserve.Config{Store: m.store, Binding: s.binding, Daemon: s.pin.DaemonPin,
		BootID: m.bootID, Clock: env.clock, Activation: env.activation,
		Epochs: &seenFile{dir: filepath.Dir(c.Binding)}, Ticks: env.ticks})
	if err != nil {
		_, yieldErr := m.shutdown()
		return errors.Join(err, yieldErr)
	}
	runDone := make(chan error, 1)
	go func() { runDone <- be.Run(context.Background()) }()
	stopBackend := func() error {
		be.Close()
		return <-runDone
	}
	gl, err := env.listenGate(gateSocketPath())
	if err == nil {
		var srv *homegate.Server
		h := s.binding.Header
		srv, err = homegate.NewServer(homegate.ServerConfig{Peers: env.peers, Cgroup: s.pin.Cgroup, Daemon: s.pin.DaemonPin,
			Ledger: homegate.Ledger{Authority: h.Authority, Store: h.Store, Incarnation: h.Incarnation, LedgerID: h.LedgerID},
			LogID:  head.LogID, HomeKey: s.pairing.home.key.Public().(ed25519.PublicKey),
			HomeSigner: homegate.KeySigner(s.pairing.home.key), Backend: be})
		if err == nil {
			return serveGate(ctx, env, m, be, runDone, srv, gl, head.Sequence, head.LogID, out, diag)
		}
		err = errors.Join(err, gl.Close())
	}
	runErr := stopBackend()
	if errors.Is(runErr, homeserve.ErrFenced) {
		return errors.Join(err, errFenced, m.abandon())
	}
	_, yieldErr := m.shutdown()
	return errors.Join(fmt.Errorf("gate: %w", err), yieldErr)
}

// serveGate prints the start, serves the gate and stops in the order of path
// Y: the gate (Serve returns once every connection ended), the backend and its
// refresh, the yield while the link is still served, then the link. A fenced
// home closes its store without a yield and exits non-zero.
func serveGate(ctx context.Context, env *managedEnv, m *managedHome, be *homeserve.Backend, runDone chan error,
	srv *homegate.Server, gl homegate.Listener, sequence uint64, logID string, out, diag io.Writer) error {
	line, _ := activationLine(env.activation())
	_, printErr := fmt.Fprintf(out, "home serve managed started log_id=%s sequence=%d\n%s\n", logID, sequence, line)
	gateCtx, stopGate := context.WithCancel(context.Background())
	defer stopGate()
	serveDone := make(chan error, 1)
	go func() { serveDone <- env.serveGate(gateCtx, srv, gl) }()

	var runErr, serveErr error
	runEnded, serveEnded, fenced := false, false, false
	if printErr == nil {
		select {
		case <-ctx.Done():
		case runErr = <-runDone:
			runEnded = true
		case serveErr = <-serveDone:
			serveEnded = true
		case <-be.Fenced():
			fenced = true
		}
	}
	// 1. The gate: no new request, and Serve waits for every connection.
	stopGate()
	if !serveEnded {
		serveErr = <-serveDone
	}
	if errors.Is(serveErr, context.Canceled) && !serveEnded {
		serveErr = nil
	}
	// 2. The backend and its refresh.
	be.Close()
	if !runEnded {
		runErr = <-runDone
	}
	if fenced || errors.Is(runErr, homeserve.ErrFenced) {
		return errors.Join(errFenced, m.abandon())
	}
	// 3. The yield, with the link still served; 4. the link.
	yielded, yieldErr := m.shutdown()
	if _, err := fmt.Fprintf(out, "home serve managed stopped yielded=%t\n", yielded); err != nil {
		printErr = errors.Join(printErr, err)
	}
	if yieldErr != nil {
		fmt.Fprintln(diag, yieldFailure(yieldErr))
	}
	if serveEnded && serveErr == nil {
		serveErr = errors.New("the gate stopped serving")
	}
	if runEnded && runErr == nil {
		runErr = errors.New("the witness refresh stopped")
	}
	return errors.Join(printErr, prefix("gate", serveErr), prefix("witness refresh", runErr))
}

func prefix(what string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", what, err)
}
