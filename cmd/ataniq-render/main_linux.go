// Command ataniq-render serves the render broker (formats.md, the render
// broker specification): it holds the paid generator API keys and enforces
// the owner-signed budget envelopes for qargi's gate. Its other commands are
// root's operator commands and the gate's receipts read
// (operate_linux.go, keys_linux.go).
//
// Usage:
//
//	ataniq-render anchor-relay
//	ataniq-render egress
//	ataniq-render serve
//	ataniq-render key enter LABEL
//	ataniq-render key list
//	ataniq-render operator FILE
//	ataniq-render register FILE
//	ataniq-render reconcile FILE
//	ataniq-render release FILE
//	ataniq-render lookup FILE
//	ataniq-render receipts PROJECT ROLE REQUEST...
//
// The serve command takes every name from internal/hostlayout and assembles
// the broker from its parts, in this order, refusing to start at the first
// failure with the reason on standard error (the journal):
//
//  0. a dev launch build first prints the dev mark line and refuses a host
//     with a production marker, an executable that is not the dev render
//     broker in the dev folder and a start past the dev sunset
//     (devlaunch_linux.go); the release build has no such check;
//  1. it verifies its running image against the activation record, then refuses to run as root or as any account but RenderUser;
//  2. it checks the authority mark against the local witness before opening
//     the store in RenderStateDir (diskstore). Per-operation reads use the witness
//     client on the witness's socket in RenderWitnessSocketDir, anchored in
//     RenderStateDir (witnessd);
//  3. it loads the instance key from RenderStateDir (hostkey). It makes the
//     key, and then prints the pin text once, only for a new broker, an
//     empty store on an empty witness; with no key file beside a store or a
//     witness that holds state it refuses, and the owner restores the key.
//     It loads the owner pin from RenderSignersPath. For a new broker the
//     witness's first document and then the first store are saved, with the
//     owner pin and the initial limits of section 9. The store's owner_pin
//     must be the pin of the signers file (Pin.Check);
//  4. it loads the packs from RenderPacksDir (packfs) and opens the
//     credential store in RenderStateDir (credstore), which must pass its
//     checks, every key file on it included; the transport is the real one
//     once a key is on file and one that sends nothing otherwise
//     (transport.Select). A dev launch build
//     whose stand-in switch is on sends to the stand-in provider instead
//     (devlaunch_linux.go); the release build has no switch;
//  5. it reads the gate peers file RenderGatePeersPath (gatepeers_linux.go)
//     and takes the inherited gate socket, render.sock in RenderSocketDir,
//     in the folder of RenderGateGroup, and, when the system manager passed
//     one in, root's operator socket, operator.sock in
//     RenderOperatorSocketDir, checked by its path;
//  6. it runs the broker's startup (rbstate Restart), which must leave the
//     broker up, anchors the generation before applying recovery writes
//     when configured, and serves the gate socket and the operator socket when it
//     has one (internal/renderbroker/ipc).
//
// On SIGTERM or SIGINT it stops accepting, lets the exchanges in flight run
// on for a grace period, closes their connections after it, waits for every
// broker operation to end, and closes the store and the credential store.
//
// The egress command serves the managed leads' CONNECT proxy
// (internal/egressproxy) on its one inherited socket (egress_linux.go). It
// holds no key and no credential. It serves only the managed network
// policy's list, and refuses to serve while that policy has no egress proxy.
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/activation/selfcheck"
	"ataniq/internal/checkpoint/anchor"
	"ataniq/internal/hostlayout"
	"ataniq/internal/peeradmit"
	"ataniq/internal/renderbroker/credstore"
	"ataniq/internal/renderbroker/diskstore"
	"ataniq/internal/renderbroker/hostkey"
	"ataniq/internal/renderbroker/ipc"
	"ataniq/internal/renderbroker/packfs"
	"ataniq/internal/renderbroker/rbstate"
	"ataniq/internal/renderbroker/transport"
	"ataniq/internal/renderbroker/witnessd"
)

const usage = `usage: ataniq-render serve
       ataniq-render anchor-relay
       ataniq-render egress
       ataniq-render key enter LABEL       (read one key from a pipe or a regular file)
       ataniq-render key list
       ataniq-render operator FILE
       ataniq-render register FILE
       ataniq-render reconcile FILE
       ataniq-render release FILE
       ataniq-render lookup FILE
       ataniq-render receipts PROJECT ROLE REQUEST...`

// version is the broker version a new store's configuration names, which
// every receipt carries. A build that wants the real number sets it with
// -ldflags "-X main.version=N".
var version = "0.0.0-dev"

// gateSocketName is the gate socket's name in RenderSocketDir, the
// ListenStream= of the broker's socket unit.
const gateSocketName = "render.sock"

// operatorSocketName is the operator socket's name in
// RenderOperatorSocketDir, the ListenStream= of the operator socket unit.
const operatorSocketName = "operator.sock"

// defaultGrace is how long the exchanges in flight at a stop may run on
// before their connections are closed.
const defaultGrace = 5 * time.Second

// timeLayout is the section 2.5 spelling of a time.
const timeLayout = "2006-01-02T15:04:05Z"

// initialLimits are the operator limits of a new store: the initial values
// of formats.md section 9 (owner decision Q11). The operator changes them
// with an operator change.
var initialLimits = rbstate.Limits{
	DecisionBurst:              10,
	DecisionsPerMinute:         60,
	EvidenceBytesPerEnvelope:   1 << 20,
	FutureSkewSeconds:          60,
	HistoryPage:                100,
	LaunchFreshnessSeconds:     300,
	MaxEnvelopeLifetimeSeconds: 7 * 24 * 3600,
	MaxReceiptsPerEnvelope:     4096,
	OutputBytesPerEnvelope:     256 << 20,
	ReceiptReserve:             64,
	TrialMaxCalls:              4,
	TrialMaxUnits:              4,
}

// host is what the command reads of the system; a test replaces it.
type host interface {
	selfcheck.Source
	anchorPins(hostlayout.Layout) (anchorPins, error)
	anchorPeer(anchorPins, brokerAnchorKey, time.Duration) (witnessd.AnchorPeer, error)
	Geteuid() int
	// LookupUser answers an account's user and primary group.
	LookupUser(name string) (uid, gid uint32, err error)
	// LookupGroup answers a group's number.
	LookupGroup(name string) (gid uint32, err error)
	// Gate takes the inherited gate socket (ipc.InheritedGate).
	Gate(socketPath string, gateGID uint32) (net.Listener, error)
	// Operator takes root's inherited operator socket, bound to socketPath
	// (ipc.InheritedOperator), or answers nil when none was passed in.
	Operator(socketPath string) (net.Listener, error)
	// Unsetenv drops the activation variables once the sockets are taken.
	Unsetenv(key string) error
	// LoadPin reads the owner pin, the render-signers file.
	LoadPin(path string) (hostkey.Pin, error)
	// LoadPacks loads the installed packs.
	LoadPacks(dir string) (*packfs.Registry, error)
	// LoadGatePeers reads the gate peers file.
	LoadGatePeers(path string) ([]gatePeer, error)
	// Evidence reads a gate peer's process for its admission walk.
	Evidence() peeradmit.Reader
	// Now is the wall clock.
	Now() time.Time
}

type realHost struct{ selfcheck.System }

func (realHost) Geteuid() int { return os.Geteuid() }

func (realHost) LookupUser(name string) (uint32, uint32, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, 0, err
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return 0, 0, fmt.Errorf("user %s: uid %q", name, u.Uid)
	}
	gid, err := strconv.ParseUint(u.Gid, 10, 32)
	if err != nil {
		return 0, 0, fmt.Errorf("user %s: gid %q", name, u.Gid)
	}
	return uint32(uid), uint32(gid), nil
}

func (realHost) LookupGroup(name string) (uint32, error) {
	g, err := user.LookupGroup(name)
	if err != nil {
		return 0, err
	}
	gid, err := strconv.ParseUint(g.Gid, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("group %s: gid %q", name, g.Gid)
	}
	return uint32(gid), nil
}

func (realHost) Gate(socketPath string, gateGID uint32) (net.Listener, error) {
	return ipc.InheritedGate(socketPath, gateGID)
}

// Operator takes the operator socket when the activation names one
// (ipc.OperatorFDName in LISTEN_FDNAMES): ipc checks the descriptor, the
// socket at socketPath and the folders above it, and any failure refuses
// the start. With none passed in it answers nil.
func (realHost) Operator(socketPath string) (net.Listener, error) {
	names, _ := os.LookupEnv("LISTEN_FDNAMES")
	if !slices.Contains(strings.Split(names, ":"), ipc.OperatorFDName) {
		return nil, nil
	}
	return ipc.InheritedOperator(socketPath)
}

func (realHost) Unsetenv(key string) error                      { return os.Unsetenv(key) }
func (realHost) LoadPin(path string) (hostkey.Pin, error)       { return hostkey.LoadSigners(path) }
func (realHost) LoadPacks(dir string) (*packfs.Registry, error) { return packfs.LoadRegistry(dir) }
func (realHost) LoadGatePeers(path string) ([]gatePeer, error)  { return loadGatePeers(path, 0) }
func (realHost) Evidence() peeradmit.Reader                     { return peeradmit.Kernel{} }
func (realHost) Now() time.Time                                 { return time.Now() }

// options are the settings a test changes.
type options struct {
	anchorBound time.Duration
	openWitness func(witnessd.ClientConfig) (localWitness, error)
	// Grace is how long the exchanges in flight at a stop may run on;
	// zero takes defaultGrace.
	Grace time.Duration
	// WitnessTimeout bounds one exchange with the witness; zero takes the
	// client's default.
	WitnessTimeout time.Duration
	// Ready is called once the broker serves.
	Ready func()
	// selfWitness lets the witness run as the broker's own account, which
	// a test's witness does: its hello carries the test's user.
	selfWitness bool
	// egress holds the egress command's parts a test replaces.
	egress egressOptions
}

func main() {
	ctx := context.Background()
	// A blocked pipe read uses the normal signal action for key entry.
	if len(os.Args) >= 3 && os.Args[1] == "key" && os.Args[2] == "enter" {
		os.Exit(entry(ctx, "/", os.Args[1:], os.Stderr))
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	code := entry(ctx, "/", os.Args[1:], os.Stderr)
	stop()
	os.Exit(code)
}

// entry is what main runs: the start check of a dev launch build (devStart;
// none in any other build), then the command on the real host and this
// build's layout: an operator command (operate) or serve (run). main is its only caller, so every test that calls run runs
// the command without the dev check. hostRoot is the root of the host's
// files, "/" for main. A refused dev start answers 1.
func entry(ctx context.Context, hostRoot string, args []string, stderr io.Writer) int {
	if err := devStart(hostRoot, args, stderr); err != nil {
		return 1
	}
	if len(args) > 0 && slices.Contains(operatorCommands, args[0]) {
		return operate(ctx, args, streams{stdin: os.Stdin, stdout: os.Stdout, stderr: stderr}, realHost{}, hostlayout.Current(), cliOptions{})
	}
	return run(ctx, args, stderr, realHost{}, hostlayout.Current(), options{})
}

// run serves until ctx ends. It answers 2 for a wrong use, 1 for a refusal
// or a failure and 0 after a clean stop.
func run(ctx context.Context, args []string, stderr io.Writer, h host, layout hostlayout.Layout, o options) int {
	if len(args) == 1 && args[0] == "anchor-relay" {
		if err := serveAnchorRelay(ctx, stderr, h, layout); err != nil {
			fmt.Fprintln(stderr, "ataniq-render:", err)
			return 1
		}
		return 0
	}
	if len(args) == 1 && args[0] == "egress" {
		if err := serveEgress(ctx, stderr, h, layout, o.egress); err != nil {
			fmt.Fprintln(stderr, "ataniq-render:", err)
			return 1
		}
		return 0
	}
	if len(args) != 1 || args[0] != "serve" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	out := &lockedWriter{w: stderr}
	logf := func(format string, a ...any) { fmt.Fprintf(out, "ataniq-render: "+format+"\n", a...) }
	if err := serve(ctx, out, logf, h, layout, o); err != nil {
		logf("%v", err)
		return 1
	}
	return 0
}

// lockedWriter serializes the lines of the goroutines that log.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// accounts are the numbers of the broker's accounts and group.
type accounts struct {
	broker, witness uint32
	gateGID         uint32
}

// checkAccounts refuses root and every account but the broker's, and a
// witness account that is root or the broker's own (unless selfWitness).
func checkAccounts(h host, l hostlayout.Layout, selfWitness bool) (accounts, error) {
	self := h.Geteuid()
	if self == 0 {
		return accounts{}, errors.New("refused: the render broker never runs as root")
	}
	brokerUID, _, err := h.LookupUser(l.RenderUser)
	if err != nil {
		return accounts{}, fmt.Errorf("the broker's account %s: %w", l.RenderUser, err)
	}
	if int(brokerUID) != self {
		return accounts{}, fmt.Errorf("refused: running as user %d, not the broker's account %s", self, l.RenderUser)
	}
	witnessUID, _, err := h.LookupUser(l.RenderWitnessUser)
	if err != nil {
		return accounts{}, fmt.Errorf("the witness's account %s: %w", l.RenderWitnessUser, err)
	}
	if witnessUID == 0 || (witnessUID == brokerUID && !selfWitness) {
		return accounts{}, fmt.Errorf("refused: the witness's account %s is root or the broker's own", l.RenderWitnessUser)
	}
	gateGID, err := h.LookupGroup(l.RenderGateGroup)
	if err != nil {
		return accounts{}, fmt.Errorf("the gate group %s: %w", l.RenderGateGroup, err)
	}
	return accounts{broker: brokerUID, witness: witnessUID, gateGID: gateGID}, nil
}

func serve(ctx context.Context, stderr io.Writer, logf func(string, ...any), h host, l hostlayout.Layout, o options) error {
	if err := selfcheck.Check(h, stderr, activation.ExeRender); err != nil {
		return err
	}
	// 1. The account.
	acct, err := checkAccounts(h, l, o.selfWitness)
	if err != nil {
		return err
	}

	// The remote check precedes even opening the store: an open can create
	// directories and clean an interrupted write.
	pins, err := brokerPins(h, l, logf)
	if err != nil {
		return err
	}
	fileAnchor, err := witnessd.OpenAnchor(l.RenderStateDir)
	if err != nil {
		return fmt.Errorf("the witness anchor in %s: %w", l.RenderStateDir, err)
	}
	openWitness := o.openWitness
	if openWitness == nil {
		openWitness = func(c witnessd.ClientConfig) (localWitness, error) { return witnessd.NewClient(c) }
	}
	cfg := witnessd.ClientConfig{Socket: witnessd.SocketPath(l.RenderWitnessSocketDir),
		WitnessUID: acct.witness, Anchor: fileAnchor, Timeout: o.WitnessTimeout}
	var tip journalTip
	if pins != nil {
		tip.changed = make(chan struct{}, 1)
		cfg.OnSave = tip.save
	}
	witness, err := openWitness(cfg)
	if err != nil {
		return err
	}
	var remote *witnessd.RemoteAnchor
	var held *anchor.Mark
	var checkedID string
	startCtx := ctx
	if pins != nil {
		bound := o.anchorBound
		if bound == 0 {
			bound = anchorStartBound
		}
		var cancel context.CancelFunc
		startCtx, cancel = context.WithTimeout(ctx, bound)
		defer cancel()
		held, checkedID, err = checkRemote(startCtx, stderr, h, *pins, l.RenderStateDir, witness)
		if err != nil {
			return err
		}
	}

	// 2. The store.
	// Genesis saves the anchor before the first store root can commit.
	missingAnchor := errors.New("refused: the witness anchor is missing while the store holds state; the owner decides what follows")
	store, err := diskstore.OpenStoreChecked(l.RenderStateDir, func() error {
		_, err := os.Lstat(filepath.Join(l.RenderStateDir, witnessd.AnchorName))
		if errors.Is(err, fs.ErrNotExist) {
			return missingAnchor
		}
		return err
	})
	if err == missingAnchor {
		return err
	}
	if err != nil {
		return fmt.Errorf("the store in %s: %w", l.RenderStateDir, err)
	}
	defer closeLogged(logf, "the store", store.Close)

	// 3. The instance key, the owner pin and the domains.
	key, err := instanceKey(stderr, l.RenderStateDir, store, witness)
	if err != nil {
		return err
	}
	if pins != nil {
		if checkedID == "" {
			held, err = readSlot(startCtx, h, *pins, key, witness)
			if err != nil {
				return err
			}
		} else if checkedID != key.KeyID() {
			return errors.New("refused: broker key changed during anchor read")
		}
		remote = remoteAnchor(h, *pins, key, held)
	}
	pin, err := h.LoadPin(l.RenderSignersPath)
	if err != nil {
		return fmt.Errorf("the owner pin %s: %w", l.RenderSignersPath, err)
	}
	config, err := openDomains(store, witness, key.Public(), pin, logf)
	if err != nil {
		return err
	}
	if err := pin.Check(config.OwnerPin); err != nil {
		return fmt.Errorf("refused: the operator configuration's owner_pin is not the pin of %s: %w", l.RenderSignersPath, err)
	}

	// 4. The packs, the credentials and the transport.
	registry, err := h.LoadPacks(l.RenderPacksDir)
	if err != nil {
		return fmt.Errorf("the packs in %s: %w", l.RenderPacksDir, err)
	}
	creds, err := credstore.Open(l.RenderStateDir)
	if err != nil {
		return fmt.Errorf("refused: the credential store in %s: %w", l.RenderStateDir, err)
	}
	defer closeLogged(logf, "the credential store", creds.Close)
	if err := checkCredentials(creds); err != nil {
		return fmt.Errorf("refused: the credential store in %s: %w", l.RenderStateDir, err)
	}

	// 5. The gate peers and the sockets.
	peers, err := gatePeers(h, l.RenderGatePeersPath)
	if err != nil {
		return err
	}
	gate, err := h.Gate(l.RenderSocketDir+"/"+gateSocketName, acct.gateGID)
	if err != nil {
		return fmt.Errorf("the gate socket: %w", err)
	}
	defer gate.Close()
	operator, err := h.Operator(l.RenderOperatorSocketDir + "/" + operatorSocketName)
	if err != nil {
		return fmt.Errorf("the operator socket: %w", err)
	}
	if operator != nil {
		defer operator.Close()
	}
	for _, k := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
		if err := h.Unsetenv(k); err != nil {
			return err
		}
	}

	// 6. The broker and its startup.
	via := &lateTransport{}
	deps := rbstate.Deps{Store: store, Witness: witness, Clock: clock{h.Now}, Signer: key, Packs: registry.FS(), Transport: via}
	var recovery *restartDomains
	if remote != nil {
		recovery = &restartDomains{Store: store, Witness: witness, deferRecovery: true}
		deps.Store, deps.Witness = recovery, recovery
	}
	b := rbstate.New(deps)
	var endpoint ipc.Broker = b
	var worker *anchorWorker
	if remote != nil {
		worker = &anchorWorker{remote: remote, tip: &tip, requests: make(chan chan bool), done: make(chan struct{}), halt: b.Crash, logf: logf}
		endpoint = anchoredBroker{b, worker}
	}
	// The server checks the gate peers before the startup takes a
	// generation.
	srv, err := ipc.New(ipc.Config{Broker: endpoint, Keys: creds, GatePeers: peers, Evidence: h.Evidence(), Log: logf})
	if err != nil {
		return fmt.Errorf("the gate peers file %s: %w", l.RenderGatePeersPath, err)
	}
	if via.t, err = devTransport(l, registry, logf); err != nil {
		return err
	}
	if via.t == nil {
		if via.t, err = selectTransport(b, registry, creds, logf); err != nil {
			return err
		}
	}
	a := b.Restart()
	if b.Down() {
		return fmt.Errorf("the broker is down after its startup: %s", describe(a))
	}
	if worker != nil {
		r := *tip.record.Load()
		if err := awaitAnchor(startCtx, func(d time.Duration) error {
			_, err := remote.Advance(r, time.Now(), d)
			return err
		}); err != nil {
			return fmt.Errorf("anchor generation: %w", err)
		}
		worker.last = time.Now()
		if err := recovery.recover(); err != nil {
			return fmt.Errorf("broker recovery: %w", err)
		}
		runCtx, stop := context.WithCancel(ctx)
		go worker.run(runCtx)
		defer func() { stop(); <-worker.done }()
	}
	logf("started at generation %d: %s", b.Generation(), describe(a))
	return serveSockets(ctx, logf, srv, gate, operator, o)
}

// closeLogged runs close and logs its failure.
func closeLogged(logf func(string, ...any), what string, close func() error) {
	if err := close(); err != nil {
		logf("%s did not close: %v", what, err)
	}
}

// instanceKey loads the broker's instance key from dir, and makes it only for
// a new broker: one whose store and witness are both empty. A broker whose
// store or witness holds state and whose key file is missing is refused, so
// it never starts under a new identity that Qargi has not pinned; the owner
// restores the key. A key file that is there is loaded and checked by
// hostkey whatever the domains hold. The store's lock, which the caller
// holds, keeps another start from making a key meanwhile. On creation it
// prints the pin text once to stderr.
func instanceKey(stderr io.Writer, dir string, store *diskstore.Store, witness rbstate.Witness) (*hostkey.Key, error) {
	_, err := os.Lstat(filepath.Join(dir, hostkey.KeyFile))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := checkNewBroker(store, witness); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, fmt.Errorf("the instance key in %s: %w", dir, err)
	}
	key, created, err := hostkey.LoadOrCreate(dir)
	if err != nil {
		return nil, fmt.Errorf("the instance key in %s: %w", dir, err)
	}
	if created {
		fmt.Fprintf(stderr, "ataniq-render: made the broker's instance key; pin it on qargi's side as broker_key_id:\n%s", key.PinText())
	}
	return key, nil
}

// checkNewBroker answers nil when the store and the witness are both empty,
// a new broker's, and the refusal otherwise. The witness is asked only when
// the store is empty.
func checkNewBroker(store *diskstore.Store, witness rbstate.Witness) error {
	_, err := store.LoadStore()
	switch {
	case err == nil:
		return errors.New("refused: the instance key is missing while the store holds state; the owner restores it")
	case !errors.Is(err, diskstore.ErrEmpty):
		return fmt.Errorf("the store: %w", err)
	}
	_, err = witness.LoadWitness()
	switch {
	case err == nil:
		return errors.New("refused: the instance key is missing while the witness holds state; the owner restores it")
	case !errors.Is(err, witnessd.ErrEmpty):
		return fmt.Errorf("the witness: %w", err)
	}
	return nil
}

// openDomains returns the store's configuration. An empty store is a new
// broker's: when the witness is empty too, its first document is saved and
// then the first store, both from rbstate.NewDomains with the owner pin, this
// version, no pack, no key entry and the initial limits. A witness that
// already holds exactly that first document is a first start that stopped
// between the two saves, and only the store is saved. A witness that holds
// anything else beside an empty store is refused: the store was lost or
// moved, and only the owner decides what follows.
func openDomains(store *diskstore.Store, witness rbstate.Witness, brokerKey ed25519.PublicKey, pin hostkey.Pin, logf func(string, ...any)) (rbstate.Config, error) {
	wire, err := store.LoadStore()
	switch {
	case err == nil:
		s, err := rbstate.ParseStore(wire)
		if err != nil {
			return rbstate.Config{}, fmt.Errorf("the store does not read as a store: %w", err)
		}
		return s.Config, nil
	case !errors.Is(err, diskstore.ErrEmpty):
		return rbstate.Config{}, fmt.Errorf("the store: %w", err)
	}
	config := rbstate.Config{OwnerPin: pin.Owner, Version: version, InstalledPacks: map[string]string{},
		KeyEntries: map[string]rbstate.KeyEntry{}, Limits: initialLimits}
	s, w, err := rbstate.NewDomains(config)
	if err != nil {
		return rbstate.Config{}, fmt.Errorf("the first store: %w", err)
	}
	storeWire, err := s.Encode()
	if err != nil {
		return rbstate.Config{}, fmt.Errorf("the first store: %w", err)
	}
	witnessWire, err := w.Encode()
	if err != nil {
		return rbstate.Config{}, fmt.Errorf("the witness's first document: %w", err)
	}
	held, err := witness.LoadWitness()
	switch {
	case errors.Is(err, witnessd.ErrEmpty):
		if err := witness.SaveWitness(witnessWire, rbstate.Evidence{BrokerKey: brokerKey}); err != nil {
			return rbstate.Config{}, fmt.Errorf("the witness's first document: %w", err)
		}
	case err != nil:
		return rbstate.Config{}, fmt.Errorf("the witness: %w", err)
	case !bytes.Equal(held, witnessWire):
		return rbstate.Config{}, errors.New("refused: the store is empty but the witness holds a broker's state: the store was lost or moved, and the owner decides what follows")
	}
	if err := store.SaveStore(storeWire); err != nil {
		return rbstate.Config{}, fmt.Errorf("the first store: %w", err)
	}
	logf("made the first store, owner pin %s %s", pin.Owner.Principal, pin.Owner.KeyID)
	return config, nil
}

// checkCredentials checks every key file of the credential store as a send
// would read it (credstore Check): its type, owner, mode, link count, size
// and content. transport.Select asks only whether a usable key is on file
// (Entered), which passes over a key file that fails its checks, so without
// this check such a file would start the broker on the transport that sends
// nothing and log that no key is on file. The store's no-key answer, a key
// file removed since the listing, is no failure. The error names the label,
// never a key byte.
func checkCredentials(creds *credstore.Store) error {
	labels, err := creds.Labels()
	if err != nil {
		return err
	}
	for _, label := range labels {
		if err := creds.Check(label); err != nil && !errors.Is(err, credstore.ErrNoKey) {
			return fmt.Errorf("the key under %s: %w", label, err)
		}
	}
	return nil
}

// gatePeers reads the gate peers file and resolves each peer's user.
func gatePeers(h host, path string) ([]ipc.GatePeer, error) {
	entries, err := h.LoadGatePeers(path)
	if err != nil {
		return nil, err
	}
	peers := make([]ipc.GatePeer, 0, len(entries))
	for i, e := range entries {
		uid, _, err := h.LookupUser(e.User)
		if err != nil {
			return nil, fmt.Errorf("the gate peers file %s: peer %d: the account %s: %w", path, i+1, e.User, err)
		}
		peers = append(peers, ipc.GatePeer{Project: e.Project, Role: e.Role, UID: uid, Cgroup: e.Cgroup, Below: e.Below})
	}
	return peers, nil
}

// selectTransport answers the transport the broker sends through: the real
// one once an owner-entered key is on file, and noCredential otherwise. The
// hosts are those of the supported packs the registry holds, for both the
// environment allowlist and the pack lists (the layout holds no separate
// allowlist). A real transport that cannot be made refuses the start.
func selectTransport(b *rbstate.Broker, registry *packfs.Registry, creds transport.Credentials, logf func(string, ...any)) (rbstate.Transport, error) {
	var packs []*rbstate.Pack
	for _, digest := range registry.Digests() {
		p, code := b.LoadedPack(digest)
		if code != "" {
			logf("the pack %s is not used for hosts: %s", digest, code)
			continue
		}
		packs = append(packs, p)
	}
	hosts, download := transport.PackHosts(packs...)
	allow := slices.Clone(hosts)
	for _, d := range download {
		if !slices.Contains(allow, d) {
			allow = append(allow, d)
		}
	}
	t, err := transport.Select(noCredential{}, transport.Options{Allow: allow, Hosts: hosts, DownloadHosts: download, Credentials: creds})
	if err != nil {
		return nil, fmt.Errorf("refused: the provider transport: %w", err)
	}
	if _, ok := t.(noCredential); ok {
		logf("no provider key is on file: the broker sends no provider request")
	}
	return t, nil
}

// noCredential is the transport while no owner-entered key is on file: it
// sends nothing, answers as the real transport does for a label with no
// key, and holds no key, so admission and the send-time recheck refuse
// CREDENTIAL_POLICY (rbstate.KeyHolder).
type noCredential struct{}

func (noCredential) Send(rbstate.Request) (rbstate.Response, error) {
	return rbstate.Response{}, transport.ErrNoCredential
}

// HoldsKey answers false: no key is on file.
func (noCredential) HoldsKey(string) bool { return false }

// lateTransport is the broker's transport, set once the broker can name its
// packs' hosts and before its startup, which may poll. It is a
// rbstate.KeyHolder whatever it holds, so that the core asks it about every
// key: it forwards the question to the transport it holds, holds no key while
// it holds none, and holds every key for a transport that is not a KeyHolder
// (one that uses no key, as the core treats it).
type lateTransport struct{ t rbstate.Transport }

var _ rbstate.KeyHolder = (*lateTransport)(nil)

func (l *lateTransport) Send(r rbstate.Request) (rbstate.Response, error) {
	if l.t == nil {
		return rbstate.Response{}, errNoTransport
	}
	return l.t.Send(r)
}

// HoldsKey tells whether the transport held holds a key under label.
func (l *lateTransport) HoldsKey(label string) bool {
	if l.t == nil {
		return false
	}
	h, ok := l.t.(rbstate.KeyHolder)
	return !ok || h.HoldsKey(label)
}

// errNoTransport is a request before the broker's transport was set:
// nothing is sent.
var errNoTransport = fmt.Errorf("%w: the broker's transport is not set yet", rbstate.ErrNotSent)

// clock is the broker's clock, in UTC seconds.
type clock struct{ now func() time.Time }

func (c clock) Now() string { return c.now().UTC().Format(timeLayout) }

// describe is one line for a startup answer.
func describe(a rbstate.Answer) string {
	s := a.Kind
	if a.Code != nil {
		s += " " + string(*a.Code)
	}
	if n := len(a.Receipts); n > 0 {
		s += fmt.Sprintf(", %d recovery receipts", n)
	}
	if a.Err != nil {
		s += ": " + a.Err.Error()
	}
	return s
}

// serveSockets serves the gate and, when one was passed in, the operator
// socket until ctx ends or a socket fails. It then stops accepting, lets the
// exchanges in flight run on for the grace period, closes their connections
// after it and waits until every one has ended, so no broker operation runs
// once it returns.
func serveSockets(ctx context.Context, logf func(string, ...any), srv *ipc.Server, gate, operator net.Listener, o options) error {
	grace := o.Grace
	if grace <= 0 {
		grace = defaultGrace
	}
	conns, closeConns := context.WithCancel(context.Background())
	defer closeConns()
	type ended struct {
		socket ipc.Socket
		err    error
	}
	done := make(chan ended, 2)
	listeners := map[ipc.Socket]net.Listener{ipc.Gate: gate}
	if operator != nil {
		listeners[ipc.Operator] = operator
	} else {
		logf("the operator socket is absent: serving the gate socket only")
	}
	for socket, ln := range listeners {
		go func() { done <- ended{socket, srv.Serve(conns, ln, socket)} }()
	}
	if o.Ready != nil {
		o.Ready()
	}
	var failure error
	running := len(listeners)
	select {
	case <-ctx.Done():
		logf("stopping")
	case e := <-done:
		running--
		failure = fmt.Errorf("the %s socket stopped: %v", e.socket, e.err)
	}
	for _, ln := range listeners {
		ln.Close()
	}
	timer := time.AfterFunc(grace, closeConns)
	defer timer.Stop()
	for ; running > 0; running-- {
		<-done
	}
	return failure
}
