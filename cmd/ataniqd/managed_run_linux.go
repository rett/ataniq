package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/checkpoint"
	"ataniq/internal/clientapi"
	"ataniq/internal/homeclient"
	"ataniq/internal/homegate"
	"ataniq/internal/homewitness"
	"ataniq/internal/hostlayout"
	"ataniq/internal/instanceid"
	"ataniq/internal/launcher/client"
	"ataniq/internal/leaddaemon"
	"ataniq/internal/leadregistry"
	"ataniq/internal/peercred"
)

// This file is run --managed CONFIG of a build that composes the managed
// daemon: S1 to the call of leaddaemon.RunManaged. It is reached only through
// managedComposes, which only the dev launch build sets (devlaunch_linux.go);
// in every other build managedParse refuses with managed-not-ready before
// this file is called. It reads the configuration, checks the user, reads the
// instance and the activation record, calls the dev hook, and builds the
// daemon's configuration from the config's values and the build's layout:
// every fixed path is the layout's (dev R2), none is written here. It passes
// folders and values only: the seat's key list, the gate's identity and the
// seat's authentication are opened by the daemon, and nothing here imports
// internal/approval.

// managedControlDirName is the control journal's folder in the state folder.
const managedControlDirName = "control"

// errManagedGroup is the refusal of a host without one of the layout's three
// groups: the daemon's own, the launch group or the desk group.
var errManagedGroup = errors.New("managed: a group of the layout does not exist")

// errAccountMissing is a lookup that found no such account or group, told
// from a lookup that failed and decided nothing.
var errAccountMissing = errors.New("managed: no such account")

// deskOffAccounts is the desk's fixed reason to stay off when the service
// accounts could not all be read; it names no account.
const deskOffAccounts = "the service accounts could not all be read"

// managedRun is run --managed CONFIG in a build that composes. It returns the
// exit code.
func (a *app) managedRun(path string) int {
	refuse := func(code int, format string, args ...any) int {
		fmt.Fprintf(a.stderr, "ataniqd run: "+format+"\n", args...)
		return code
	}
	c, err := a.managedConfigReader()(path)
	if err != nil {
		return refuse(leaddaemon.ExitConfig, "%s", leaddaemon.SafeText(err.Error()))
	}
	// Every return from here on but the last is a refused start, or a run that
	// ended in an error, which leaves nothing for the next daemon. Only a start
	// by another user leaves everything as it is.
	ended := false
	defer func() {
		if !ended {
			a.refusedStart(c)
		}
	}()
	if err := checkManagedUser(c, a.effectiveUID()()); err != nil {
		return refuse(leaddaemon.ExitConfig, "%s", leaddaemon.SafeText(err.Error()))
	}
	// Decision of the lead: no placeholder pin. The registry is pinned to the
	// home's launch log, so a run without it would pin a value the home's log
	// is not.
	if c.Home.LogID == "" {
		return refuse(leaddaemon.ExitConfig, "home-log-pending: the managed configuration has no home.log_id; the home makes its launch log after the first activation record, and run --managed waits for it; nothing was opened")
	}
	cfg := leaddaemon.Config{StateDir: c.StateDir, RuntimeDir: c.RuntimeDir, Signals: a.signals, Version: version, Log: a.stderr}
	err = a.requireManagedInstance(cfg, c.Instance)
	if err != nil {
		fmt.Fprintf(a.stderr, "ataniqd: %s\n", leaddaemon.SafeText(err.Error()))
		return leaddaemon.ExitCode(err)
	}
	// S4: the daemon's own reading of the activation record, once, logged
	// and never a refusal here.
	act := a.activationReader()()
	local := localActivation(act)
	fmt.Fprintf(a.stderr, "ataniqd: activation %s\n", local.State)

	mc := leaddaemon.ManagedConfig{Config: cfg}
	mc.Instance.Authority, mc.Instance.Incarnation = c.Instance.Authority, c.Instance.Incarnation
	stop, code := a.devLaunchManaged(&mc, act)
	if code >= 0 {
		return code
	}
	defer stop()

	root, err := instanceid.OpenRoot(c.StateDir, false)
	if err != nil {
		return refuse(leaddaemon.ExitState, "%s", leaddaemon.SafeText(err.Error()))
	}
	defer root.Close()
	if err := a.buildManaged(&mc, c, root, local); err != nil {
		return refuse(leaddaemon.ExitConfig, "%s", leaddaemon.SafeText(err.Error()))
	}
	run := a.runManaged
	if run == nil {
		run = leaddaemon.RunManaged
	}
	if err := run(context.Background(), mc); err != nil {
		fmt.Fprintf(a.stderr, "ataniqd: %s\n", leaddaemon.SafeText(err.Error()))
		return leaddaemon.ExitCode(err)
	}
	ended = true
	return leaddaemon.ExitOK
}

// localActivation is the daemon's local reading (S4): absent, valid with its
// digest, or invalid.
func localActivation(st activation.State) homeclient.LocalActivation {
	switch {
	case st.Status == activation.Valid && st.Verified != nil:
		return homeclient.LocalActivation{State: homeclient.ActivationValid, Digest: st.Verified.Digest}
	case st.Status == activation.Off:
		return homeclient.LocalActivation{State: homeclient.ActivationAbsent}
	}
	return homeclient.LocalActivation{State: homeclient.ActivationInvalid}
}

// buildManaged fills the daemon's configuration from the config, the
// instance's root (its public key and its signer) and the build's layout.
func (a *app) buildManaged(mc *leaddaemon.ManagedConfig, c managedConfig, root *os.File, local homeclient.LocalActivation) error {
	l := hostlayout.Current()
	inst16 := c.Instance.Authority[:16]
	view, err := instanceid.LoadPublicRoot(root)
	if err != nil {
		return err
	}
	// The dev build's key check: no production key is the home's, the
	// witness's or this instance's (dev 4.2).
	if mc.KeyCheck != nil {
		ids := []string{homegate.KeyID(c.Home.PublicKey), homegate.KeyID(c.Witness.PublicKey), homegate.KeyID(view.PublicKey)}
		if err := mc.KeyCheck(ids); err != nil {
			return fmt.Errorf("managed: a key of the run: %w", err)
		}
	}
	// The witness verifier of the config's pins: a pin it refuses (its error
	// names the member, never the value) refuses the run.
	witness, err := homewitness.New(homewitness.Pin{Key: c.Witness.PublicKey,
		Slot:      checkpoint.Slot{Witness: c.Witness.Slot.Witness, Authority: c.Witness.Slot.Authority, Store: c.Witness.Slot.Store},
		SlotEpoch: c.Witness.SlotEpoch, Ledger: c.Home.Ledger, HomeKey: c.Home.PublicKey})
	if err != nil {
		return fmt.Errorf("managed: the witness pin: %w", err)
	}
	desk, err := l.DeskSocket(inst16)
	if err != nil {
		return err
	}
	admin, err := l.AdminSocket(inst16)
	if err != nil {
		return err
	}
	// The three groups: the daemon's own (its primary group, named after the
	// layout's daemon account: the desk map's and ctl/'s group), the launch
	// group (the daemon reaches the broker through it) and the desk group
	// (the desk socket's).
	daemonGID, err := a.accountID(true, l.DaemonUser)
	if err != nil {
		return err
	}
	if _, err := a.accountID(true, l.LaunchGroup); err != nil {
		return err
	}
	deskGID, err := a.accountID(true, l.DeskGroup)
	if err != nil {
		return err
	}
	mc.Instance = view.Identity
	mc.Pins = leadregistry.HomePins{Key: c.Home.PublicKey, LedgerID: c.Home.Ledger.LedgerID, LaunchLogID: c.Home.LogID}
	mc.Home = homeclient.Config{
		Gate: homegate.ClientConfig{
			Identity: homegate.Identity{Authority: c.Instance.Authority, Incarnation: c.Instance.Incarnation,
				Store: launchrec.DaemonStore, PublicKey: view.PublicKey},
			Signer: homegate.InstanceSigner(root),
			Home:   c.Home,
		},
		HomeUID:      c.HomeUID,
		WitnessKeyID: homegate.KeyID(c.Witness.PublicKey),
		Witness:      witness,
		Peers:        peercred.New(),
		Clock:        homeclient.SystemClock{},
		Activation:   local,
	}
	broker := l.BrokerSocket()
	mc.Launcher = client.Config{Peers: peercred.New(), Dial: func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", broker)
	}}
	services, err := a.serviceUIDs(l, c)
	if err != nil {
		// A lookup that decided nothing never drops a service account from
		// the exclusion map: the desk ingress stays off for the run.
		mc.DeskOff = deskOffAccounts
	}
	mc.Desk = clientapi.DeskOptions{Authority: c.Instance.Authority, MapPath: l.Desks, DaemonGID: daemonGID,
		SocketPath: desk, DeskGID: deskGID, ServiceUIDs: services}
	mc.AdminSocket = admin
	// The drive dials a holder below the layout's instance run folder,
	// through ctl/ of the daemon's own group.
	mc.InstanceRun, mc.DaemonGID = l.InstanceRun, int(daemonGID)
	mc.Seat, mc.SeatPins, mc.RosterAnchor = managedSeat(c, l)
	mc.GateDir = filepath.Join(c.StateDir, leaddaemon.SeatGateDirName)
	mc.ControlDir = filepath.Join(c.StateDir, managedControlDirName)
	mc.HomeName = "home-" + inst16
	// SandboxInputs: l.SandboxInputs, the layout's folder of root's inputs
	// files, which the daemon's start planner reads (dev R2: no literal path).
	// No planner is set here: the daemon makes its own over this folder.
	mc.SandboxInputs = l.SandboxInputs
	return nil
}

// serviceUIDs are the accounts of the managed layout that are never a desk:
// the home (the config's home_uid) and every holder and workload account of
// the layout's prefixes that exists, numbers 1 to 99. The daemon's own user is
// added by the listener. A missing account is skipped; a lookup that fails
// otherwise stops it with an error: the accounts are not all known.
func (a *app) serviceUIDs(l hostlayout.Layout, c managedConfig) (map[uint32]string, error) {
	out := map[uint32]string{c.HomeUID: clientapi.ServiceHome}
	for n := 1; n <= 99; n++ {
		for _, acct := range []struct {
			name func(int) (string, error)
			role string
		}{{l.HolderUser, clientapi.ServiceHolder}, {l.WorkloadUser, clientapi.ServiceWorkload}} {
			name, err := acct.name(n)
			if err != nil {
				continue
			}
			uid, err := a.accountID(false, name)
			switch {
			case err == nil:
				out[uid] = acct.role
			case !errors.Is(err, errAccountMissing):
				return nil, errors.New("managed: the service accounts are not all known")
			}
		}
	}
	return out, nil
}

// accountID looks up a group's or a user's numeric ID: the seam of app, or
// os/user. A user.UnknownUserError or user.UnknownGroupError is a missing
// account and wraps errAccountMissing; any other error is returned as it is,
// a lookup that decided nothing.
func (a *app) accountID(group bool, name string) (uint32, error) {
	n, err := a.lookupID(group, name)
	var unknownUser user.UnknownUserError
	var unknownGroup user.UnknownGroupError
	if errors.As(err, &unknownUser) || errors.As(err, &unknownGroup) {
		err = fmt.Errorf("%w: %s", errAccountMissing, name)
	}
	if err != nil && group {
		return 0, fmt.Errorf("%w: %w", errManagedGroup, err)
	}
	return n, err
}

func (a *app) lookupID(group bool, name string) (uint32, error) {
	if a.lookupAccount != nil {
		return a.lookupAccount(group, name)
	}
	var id string
	if group {
		g, err := user.LookupGroup(name)
		if err != nil {
			return 0, err
		}
		id = g.Gid
	} else {
		u, err := user.Lookup(name)
		if err != nil {
			return 0, err
		}
		id = u.Uid
	}
	n, err := strconv.ParseUint(id, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("managed: the id of %s is not a number", name)
	}
	return uint32(n), nil
}

func (a *app) requireManagedInstance(cfg leaddaemon.Config, instance activation.Instance) error {
	return a.requireInstance(cfg, func(_ *os.File, b instanceid.Binding) error {
		if b.Authority != instance.Authority || b.Incarnation != instance.Incarnation {
			return errors.New("the state folder's instance is not the managed configuration's")
		}
		return nil
	})
}

// Both rollback checks must inspect the configured instance as its daemon user.
func (a *app) checkRollback(command, path string) int {
	c, err := a.managedConfigReader()(path)
	if err == nil {
		err = checkManagedUser(c, a.effectiveUID()())
	}
	if err == nil {
		err = a.requireManagedInstance(leaddaemon.Config{StateDir: c.StateDir, RuntimeDir: c.RuntimeDir}, c.Instance)
		if errors.Is(err, instanceid.ErrMissing) {
			err = fmt.Errorf("%s: %w. Keep the installed daemon and verify the configured state directory before rollback", c.StateDir, instanceid.ErrMissing)
		}
	}
	success := "legacy rollback check passed: seat enrollment is pristine"
	if err == nil {
		if command == "check-key-add-rollback" {
			var used bool
			used, err = leaddaemon.VerifyStoppedControl(c.StateDir, c.DaemonUID, instanceid.Binding(c.Instance))
			if err != nil {
				err = fmt.Errorf("rollback refused: cannot verify whether the control journal holds key-add records: %w", err)
			} else if used {
				err = errors.New("rollback refused: the control journal holds key-add records")
			}
			success = "key-add rollback check passed: no marker or key-add records"
		} else {
			err = leaddaemon.CheckLegacyRollback(c.StateDir)
		}
	}
	if err != nil {
		fmt.Fprintf(a.stderr, "ataniqd %s: %s\n", command, leaddaemon.SafeText(err.Error()))
		return leaddaemon.ExitConfig
	}
	fmt.Fprintln(a.stdout, success)
	return leaddaemon.ExitOK
}
