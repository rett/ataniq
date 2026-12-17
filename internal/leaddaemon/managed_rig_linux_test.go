package leaddaemon

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/assignment/wire"
	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homeclient"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/instanceid"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launcher/client"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/peercred"
	"ataniq/internal/seatgate"
	"ataniq/internal/testsocket"
)

// The rig of the managed composition's tests: a state root with an instance,
// the real version 3 registry pinned to a fixture home, and the home's signed
// launch records, chained as the home's log chains them. Every value is made
// up: no host, user, path or secret.

var (
	mrSeed   = []byte("managed rig fixture home key....")
	mrLedger = strings.Repeat("5e7a01b2", 4)
	mrLog    = strings.Repeat("6c1d9e04", 4)
)

const mrBoot = "1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"

func mrHomeKey() ed25519.PrivateKey { return ed25519.NewKeyFromSeed(mrSeed) }

func mrHomePub() ed25519.PublicKey { return mrHomeKey().Public().(ed25519.PublicKey) }

func mrHex(seed string) string { return strings.Repeat(seed, 64/len(seed)) }

// mrRig is a managed state root and its registry.
type mrRig struct {
	t     *testing.T
	state string // the state folder, short enough for a Unix socket below it
	id    instanceid.Identity
	pins  leadregistry.HomePins
	reg   *leadregistry.Registry

	mu   sync.Mutex
	seq  uint64 // the home's last launch sequence
	prev []byte // the home's last record line
}

// mrTemp makes a short temporary folder, mode 0700, under TMPDIR.
func mrTemp(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "mr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// newMRRig makes a state root with a new instance and opens its managed
// registry.
func newMRRig(t *testing.T) *mrRig {
	t.Helper()
	state := filepath.Join(mrTemp(t), "s")
	f, err := instanceid.OpenRoot(state, true)
	if err != nil {
		t.Fatal(err)
	}
	id, err := instanceid.InitAt(f, "")
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	r := &mrRig{t: t, state: state, id: id,
		pins: leadregistry.HomePins{Key: mrHomePub(), LedgerID: mrLedger, LaunchLogID: mrLog, BootID: mrBoot}}
	// Tests prepopulate the registry. Provision its control store while
	// the instance is still fresh, as a first managed start would.
	m := &managedDaemon{daemon: daemon{Config: Config{StateDir: state, Clock: newMRSleeper()}},
		cfg: ManagedConfig{Instance: id, Rand: rand.Reader, GateDir: filepath.Join(state, SeatGateDirName), ControlDir: filepath.Join(state, "control")}}
	m.freshControl = m.firstManagedStart()
	j, err := m.openJournal()
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	r.open()
	return r
}

func (r *mrRig) regDir() string { return filepath.Join(r.state, RegistryDirName) }

func (r *mrRig) open() {
	r.t.Helper()
	reg, err := leadregistry.OpenManaged(r.regDir(), leadregistry.Options{}, r.pins)
	if err != nil {
		r.t.Fatalf("OpenManaged: %v", err)
	}
	r.reg = reg
	r.t.Cleanup(func() { reg.Close() })
}

// reopen closes the registry and replays its journal.
func (r *mrRig) reopen() {
	r.t.Helper()
	r.reg.Close()
	r.open()
}

// port is the home client's registry port over the rig's registry.
func (r *mrRig) port() *managedRegistry { return newManagedRegistry(r.reg, r.id.Binding, r.pins) }

func (r *mrRig) key(project string) assignment.Key {
	return assignment.Key{Home: r.id.Authority, Project: project, Role: "lead"}
}

func (r *mrRig) head(project string) assignment.Head {
	return assignment.Head{BindingID: "bind-" + project, Generation: 1, Key: r.key(project),
		Phase: assignment.PhaseConfirmed, Revision: 1}
}

func mrProfile() leadregistry.Requested {
	return leadregistry.Requested{Provider: leadregistry.ProviderClaude, Version: "2.1.0", Model: "model-a",
		Effort: "high", PermissionMode: "default", AccessMode: "workspace"}
}

func mrRole(t *testing.T, project string) leadrole.Role {
	t.Helper()
	role, err := leadrole.Lead(project)
	if err != nil {
		t.Fatal(err)
	}
	return role
}

// define defines the lead of project, run by ataniq, with its home row.
func (r *mrRig) define(project string) leadrole.Role {
	r.t.Helper()
	role := mrRole(r.t, project)
	a := leadregistry.Assignment{Head: r.head(project), PublicDigest: mrHex("1d2c3b4a"),
		Ledger: leadregistry.LedgerRef{Digest: mrHex("9a8b7c6d"), LedgerID: mrLedger, Sequence: 5}}
	if _, err := r.reg.DefineBound(role, leadregistry.ManagerAtaniq, mrProfile(), a); err != nil {
		r.t.Fatalf("DefineBound(%s): %v", role, err)
	}
	return role
}

// record is the home's next signed record of the lead of project: the next
// sequence, chained from the home's last line, the role's next epoch and the
// supersedes of its current launch. It does not reach the registry.
func (r *mrRig) record(project string, mods ...func(*launchrec.Record)) []byte {
	r.t.Helper()
	role := mrRole(r.t, project)
	r.mu.Lock()
	defer r.mu.Unlock()
	seq, prevHash := r.seq+1, mrHex("00112233")
	if r.prev != nil {
		prevHash = launchrec.ChainHash(r.prev)
	}
	epoch := uint64(1)
	var sup *launchrec.Supersedes
	if e, err := r.reg.Get(role); err == nil {
		epoch = e.Epoch + 1
		if in := e.Intent; in != nil {
			sup = &launchrec.Supersedes{RoleEpoch: in.Epoch, LaunchIntent: in.ID, Outcome: string(in.Outcome)}
		}
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s#%d", role, epoch)))
	req := sha256.Sum256([]byte(fmt.Sprintf("%s#request#%d", role, epoch)))
	rec := launchrec.Record{
		Schema:       launchrec.Schema,
		Sequence:     seq,
		PreviousHash: prevHash,
		LogID:        mrLog,
		Ledger:       launchrec.LedgerRef{Digest: mrHex("9a8b7c6d"), LedgerID: mrLedger, Sequence: 5},
		Key:          r.key(project),
		Head:         r.head(project),
		PublicDigest: mrHex("1d2c3b4a"),
		Holder: launchrec.Holder{Authority: r.id.Authority, BindingID: "bind-" + project,
			Incarnation: r.id.Incarnation, Store: launchrec.DaemonStore},
		Role:               role.String(),
		RoleEpoch:          epoch,
		LaunchIntent:       hex.EncodeToString(sum[:16]),
		ProfileDigest:      mrProfile().Digest(),
		BootID:             mrBoot,
		IssuedBoottimeNS:   1_000_000_000_000 + seq*1_000_000,
		NotAfterBoottimeNS: 1_000_000_000_000 + seq*1_000_000 + launchrec.StartWindowNS,
		Supersedes:         sup,
		Session: launchrec.Session{Fence: 7, WitnessRevision: 12,
			SessionKeyID: wire.KeyID(ed25519.NewKeyFromSeed([]byte("managed rig fixture session.....")).Public().(ed25519.PublicKey))},
		WitnessView:      launchrec.WitnessView{FreshReceiptDigest: mrHex("0e1f2a3b"), SentBoottimeNS: 999_000_000_000, SentRealtimeNS: 1_795_000_000_000_000_000},
		ActivationDigest: mrHex("44556677"),
		RequestID:        hex.EncodeToString(req[:16]),
		RequestDigest:    mrHex("f1e2d3c4"),
	}
	for _, m := range mods {
		m(&rec)
	}
	u, err := launchrec.DeriveUnit(rec)
	if err != nil {
		r.t.Fatalf("DeriveUnit: %v", err)
	}
	rec.Unit = u
	line, err := launchrec.Seal(mrHomeKey(), rec)
	if err != nil {
		r.t.Fatalf("Seal: %v", err)
	}
	r.seq, r.prev = seq, line
	return line
}

// launch records the home's next record of project in the registry and
// returns the line and its intent.
func (r *mrRig) launch(project string, mods ...func(*launchrec.Record)) ([]byte, leadregistry.Intent) {
	r.t.Helper()
	line := r.record(project, mods...)
	in, err := r.reg.BeginLaunchBound(mrRole(r.t, project), line)
	if err != nil {
		r.t.Fatalf("BeginLaunchBound(%s): %v", project, err)
	}
	return line, in
}

// outcome closes the launch with the outcome and reason.
func (r *mrRig) outcome(project string, in leadregistry.Intent, o leadregistry.Outcome, reason leadregistry.OutcomeReason) {
	r.t.Helper()
	if _, err := r.reg.RecordOutcomeWith(mrRole(r.t, project), in.ID, in.Epoch, o, leadregistry.UnitEvidence{},
		leadregistry.OutcomeOptions{Reason: reason}); err != nil {
		r.t.Fatalf("RecordOutcomeWith(%s): %v", project, err)
	}
}

// units are the holder and workload unit names of a record line.
func mrUnits(t *testing.T, line []byte) (holder, workload string) {
	t.Helper()
	rec, err := launchrec.Decode(line)
	if err != nil {
		t.Fatal(err)
	}
	workload, err = rec.WorkloadName()
	if err != nil {
		t.Fatal(err)
	}
	return rec.Unit.Name, workload
}

// mrClock is a fixed CLOCK_BOOTTIME for the home client.
type mrClock struct{ ns uint64 }

func (c mrClock) BoottimeNS() uint64 { return c.ns }

// mrNoticeLog records the dispositions a home client raised.
type mrNoticeLog struct {
	mu  sync.Mutex
	got []homeclient.Disposition
}

func (n *mrNoticeLog) Raise(d homeclient.Disposition) {
	n.mu.Lock()
	n.got = append(n.got, d)
	n.mu.Unlock()
}

// homeConfig is the home client's configuration of the rig, minus the ports
// the composition fills: the daemon's identity and signer, the home's pins,
// a peer reader and a clock. A dial is never made unless a test sets one.
func (r *mrRig) homeConfig() homeclient.Config {
	r.t.Helper()
	root, err := instanceid.OpenRoot(r.state, false)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { root.Close() })
	view, err := instanceid.LoadPublicRoot(root)
	if err != nil {
		r.t.Fatal(err)
	}
	return homeclient.Config{
		Gate: homegate.ClientConfig{
			Identity: homegate.Identity{Authority: r.id.Authority, Incarnation: r.id.Incarnation,
				Store: launchrec.DaemonStore, PublicKey: view.PublicKey},
			Signer: homegate.InstanceSigner(root),
			Home: homegate.HomePin{PublicKey: mrHomePub(), LogID: mrLog,
				Ledger: homegate.Ledger{Authority: mrHex("7a"), Store: "ataniq-home", Incarnation: strings.Repeat("3c", 16), LedgerID: mrLedger}},
		},
		HomeUID: 4242,
		BootID:  mrBoot,
		Peers:   &peercred.Fake{Cred: peercred.Cred{UID: 4242}},
		Clock:   mrClock{ns: 1_000_000_000_000},
	}
}

// mrBroker is a fake root launcher behind net.Pipe: it answers the
// consumed-name question from its set, an inspect of a name of its absent set
// not loaded, and refuses every other request with unavailable, and counts the
// requests by kind. down makes every dial fail.
type mrBroker struct {
	holderRefusal string // optional preflight refusal detail
	mu            sync.Mutex
	consumed      map[string]bool
	absent        map[string]bool
	down          bool
	kinds         map[byte]int
	asked         []string
	definition    []byte // the envelope received in the last holder start
}

func newMRBroker() *mrBroker {
	return &mrBroker{consumed: map[string]bool{}, absent: map[string]bool{}, kinds: map[byte]int{}}
}

// notLoaded makes the inspect of each name answer not loaded.
func (b *mrBroker) notLoaded(names ...string) {
	b.mu.Lock()
	for _, n := range names {
		b.absent[n] = true
	}
	b.mu.Unlock()
}

func (b *mrBroker) setDown(down bool) {
	b.mu.Lock()
	b.down = down
	b.mu.Unlock()
}

func (b *mrBroker) consume(names ...string) {
	b.mu.Lock()
	for _, n := range names {
		b.consumed[n] = true
	}
	b.mu.Unlock()
}

var errMRBrokerDown = errors.New("the fake launcher is down")

func (b *mrBroker) dial(context.Context) (net.Conn, error) {
	b.mu.Lock()
	down := b.down
	b.mu.Unlock()
	if down {
		return nil, errMRBrokerDown
	}
	c, s := net.Pipe()
	go b.serve(s)
	return c, nil
}

func (b *mrBroker) serve(s net.Conn) {
	defer s.Close()
	f, err := brokerwire.ReadFrame(s, 5*time.Second, 5*time.Second)
	if err != nil {
		return
	}
	b.mu.Lock()
	b.kinds[f.Kind]++
	b.mu.Unlock()
	req, err := brokerwire.DecodeRequest(f.Kind, f.Body)
	if err != nil {
		return
	}
	seq := frame.Counter(req.RequestSeq())
	if h, ok := req.(*brokerwire.StartHolderRequest); ok {
		b.mu.Lock()
		b.definition = bytes.Clone(h.Definition)
		detail := b.holderRefusal
		b.mu.Unlock()
		if detail != "" {
			brokerwire.WriteRefused(s, brokerwire.Refused{Seq: seq, Code: brokerwire.CodeHolderRefused, Detail: detail})
			return
		}
	}
	if cr, ok := req.(*brokerwire.ConsumedRequest); ok {
		b.mu.Lock()
		b.asked = append(b.asked, cr.Name)
		consumed := b.consumed[cr.Name]
		b.mu.Unlock()
		brokerwire.WriteOK(s, brokerwire.OK{Seq: seq, Consumed: &brokerwire.ConsumedBody{Consumed: consumed, Sent: consumed}})
		return
	}
	if nr, ok := req.(*brokerwire.NameRequest); ok && f.Kind == brokerwire.KindInspect && b.isAbsent(nr.Name) {
		brokerwire.WriteOK(s, brokerwire.OK{Seq: seq, State: &brokerwire.StateBody{Unit: nr.Name, Loaded: false,
			Active: "inactive", Names: []string{}, DropInPaths: []string{}}})
		return
	}
	brokerwire.WriteRefused(s, brokerwire.Refused{Seq: seq, Code: brokerwire.CodeUnavailable})
}

func (b *mrBroker) isAbsent(name string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.absent[name]
}

// counts are the requests by kind, and the names asked.
func (b *mrBroker) counts() (map[byte]int, []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	kinds := map[byte]int{}
	for k, n := range b.kinds {
		kinds[k] = n
	}
	return kinds, append([]string(nil), b.asked...)
}

// starts is how many start-holder and start-workload requests reached it.
func (b *mrBroker) starts() int {
	kinds, _ := b.counts()
	return kinds[brokerwire.KindStartHolder] + kinds[brokerwire.KindStartWorkload]
}

// mrPeers is the peer reader of the launcher's socket: root, as the client
// demands.
func mrPeers() *peercred.Fake { return &peercred.Fake{Cred: peercred.Cred{UID: 0}} }

// client is the real launcher client over the fake.
func (b *mrBroker) client(t *testing.T) *client.Client {
	t.Helper()
	c, err := client.New(client.Config{Dial: b.dial, Peers: mrPeers(), Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// mrDirectory is the desk's directory port: a target and its launch per
// principal.
type mrDirectory struct {
	mu sync.Mutex
	m  map[deskcontrol.Target]deskcontrol.LaunchID
}

func (d *mrDirectory) Launch(_ deskcontrol.Principal, t deskcontrol.Target) (deskcontrol.LaunchID, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	l, ok := d.m[t]
	return l, ok
}

func (d *mrDirectory) set(t deskcontrol.Target, l deskcontrol.LaunchID) {
	d.mu.Lock()
	d.m[t] = l
	d.mu.Unlock()
}

// mrHomeView is the desk's home port: one session, a fresh view.
type mrHomeView struct{}

func (mrHomeView) Current() deskcontrol.HomeView {
	return deskcontrol.HomeView{Session: "7:session", ViewFresh: true}
}

type mrAdmissions struct{}

func (mrAdmissions) AppendAdmitted(deskcontrol.AdmittedRecord) error { return nil }

// mrOwner is the desk principal of the rig.
func (r *mrRig) owner() deskcontrol.Principal {
	return deskcontrol.Principal{Issuer: r.id.Authority, ClientID: "desk:owner"}
}

// target is the directory target of the lead of project.
func (r *mrRig) target(project string) deskcontrol.Target {
	return deskcontrol.Target(clientapi.DirectoryTarget{Authority: r.id.Authority, ProjectID: project,
		LeadRole: project + "/lead", Generation: 1, BindingID: "bind-" + project}.ID())
}

// mrDesk is a real desk over the rig's directory, with one control
// connection of the owner served over net.Pipe.
type mrDesk struct {
	t    *testing.T
	desk *deskcontrol.Desk
	dir  *mrDirectory
	srv  *clientapi.ManagedServer
}

func newMRDesk(t *testing.T) *mrDesk {
	t.Helper()
	d := &mrDesk{t: t, dir: &mrDirectory{m: map[deskcontrol.Target]deskcontrol.LaunchID{}}}
	desk, err := deskcontrol.New(deskcontrol.Config{Now: time.Now, Rand: rand.Reader, Directory: d.dir, Home: mrHomeView{},
		Admissions: mrAdmissions{}, EndConn: func(deskcontrol.Principal, deskcontrol.ConnID) {}})
	if err != nil {
		t.Fatal(err)
	}
	d.desk = desk
	d.srv = clientapi.NewManagedServer(mrNoOps{}, clientapi.ManagedOptions{
		ResolvePrincipal: func(_ context.Context, c net.Conn) (clientapi.Principal, error) { return c.(mrConn).p, nil },
		Gate:             desk, OnClose: desk.OnClose, LivenessInterval: time.Hour,
	})
	return d
}

// mrNoOps is a managed handler that offers nothing.
type mrNoOps struct{}

func (mrNoOps) Capabilities(context.Context) (clientapi.TargetCapabilities, error) {
	return clientapi.TargetCapabilities{}, nil
}

func (mrNoOps) HandleManaged(context.Context, string, string, json.RawMessage) (any, *clientapi.ErrorBody) {
	return nil, &clientapi.ErrorBody{Code: clientapi.CodeForbidden}
}

// mrConn is the server's end of a desk stream with its principal.
type mrConn struct {
	net.Conn
	p clientapi.Principal
}

// connect opens the control connection of p and returns its id and a close
// that ends it.
func (d *mrDesk) connect(p deskcontrol.Principal) (deskcontrol.ConnID, func()) {
	d.t.Helper()
	srv, cli := net.Pipe()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		d.srv.ServeConn(context.Background(), mrConn{srv, p})
	}()
	end := func() { cli.Close(); <-ended }
	d.t.Cleanup(end)
	cli.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := cli.Write([]byte(`{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"control"}` + "\n")); err != nil {
		d.t.Fatal(err)
	}
	if _, err := bufio.NewReader(cli).ReadBytes('\n'); err != nil {
		d.t.Fatalf("no answer to the open frame: %v", err)
	}
	cli.SetDeadline(time.Time{})
	st := d.desk.State(p)
	if !st.HasConn {
		d.t.Fatal("the desk did not take the connection")
	}
	return st.Conn, end
}

// window opens a window of p on conn that allows start of the target at the
// launch, and returns its epoch.
func (d *mrDesk) window(p deskcontrol.Principal, conn deskcontrol.ConnID, ref deskcontrol.TargetRef) uint64 {
	d.t.Helper()
	info, err := d.desk.Request(p, conn, deskcontrol.WindowRequest{Targets: []deskcontrol.TargetRef{ref},
		Ops: []deskcontrol.Op{deskcontrol.OpStart}, Nonce: strings.Repeat("ab", 16)})
	if err != nil {
		d.t.Fatalf("Request: %v", err)
	}
	out, err := d.desk.Decide(info.ID, true)
	if err != nil || out.Window == nil {
		d.t.Fatalf("Decide: %+v %v", out, err)
	}
	return out.Window.Epoch
}

// ---- the composed daemon ----

// mrDLog is the daemon's log.
type mrDLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *mrDLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *mrDLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// mrSleeper is the daemon's clock: real time, and a Sleep that reports its
// duration and returns only when the test wakes it (or the context ends), so
// a test steps the launch check loop round by round.
type mrSleeper struct {
	asleep chan time.Duration
	wake   chan struct{}
}

func newMRSleeper() *mrSleeper {
	return &mrSleeper{asleep: make(chan time.Duration, 256), wake: make(chan struct{})}
}

func (c *mrSleeper) Now() time.Time                         { return time.Now() }
func (c *mrSleeper) After(d time.Duration) <-chan time.Time { return time.After(d) }

func (c *mrSleeper) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.asleep <- d
	select {
	case <-c.wake:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// next waits for the next Sleep and returns its duration.
func (c *mrSleeper) next(t *testing.T) time.Duration {
	t.Helper()
	select {
	case d := <-c.asleep:
		return d
	case <-time.After(30 * time.Second):
		t.Fatal("the daemon did not sleep")
		return 0
	}
}

// mrHomeGate is a fake home behind the real home gate server: a witness
// session, a snapshot whose launch log head is the registry's own, the
// activation it is given, no record to look up, and no bind.
type mrHomeGate struct {
	snapshots atomic.Int64
	binds     atomic.Int64
	t         *testing.T
	r         *mrRig
	srv       *homegate.Server
	ctx       context.Context
	mu        sync.Mutex
	down      bool
	act       homegate.Activation
	dial      chan struct{}
	n         int
	// rows are the ledger rows of the snapshot.
	rows []homegate.SnapshotRow
	// lines are the records lookup-launch serves, from sequence 1.
	lines [][]byte
	// bindBodies are the bind requests the fake refused.
	ledger     *homegate.LedgerHead // optional checkpoint of the fixture rows
	bindBodies []homegate.BindLaunchBody
	bindReply  func(homegate.BindLaunchBody) (homegate.Raw, error)
}

const (
	mrDaemonUID = 4100
	mrCgroup    = "/system.slice/ataniqd-fixture.service"
)

func (r *mrRig) homeGate(t *testing.T, hc homeclient.Config) *mrHomeGate {
	t.Helper()
	h := &mrHomeGate{t: t, r: r, act: homegate.Activation{Present: true, Digest: mrHex("44556677")}, dial: make(chan struct{}, 256)}
	srv, err := homegate.NewServer(homegate.ServerConfig{
		Peers: &peercred.Fake{Cred: peercred.Cred{UID: mrDaemonUID, Cgroup: mrCgroup}}, Cgroup: mrCgroup,
		Daemon: homegate.DaemonPin{UID: mrDaemonUID, Authority: r.id.Authority, Incarnation: r.id.Incarnation,
			Store: launchrec.DaemonStore, PublicKey: hc.Gate.Identity.PublicKey},
		Ledger: hc.Gate.Home.Ledger, LogID: mrLog, HomeKey: mrHomePub(), HomeSigner: homegate.KeySigner(mrHomeKey()),
		Backend: h, HandshakeTimeout: 5 * time.Second, FrameTimeout: 5 * time.Second, BindTimeout: 5 * time.Second,
		KeepaliveEvery: time.Hour, MaxConns: 64,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.srv = srv
	ctx, cancel := context.WithCancel(context.Background())
	h.ctx = ctx
	t.Cleanup(cancel)
	return h
}

func (h *mrHomeGate) setDown(down bool) {
	h.mu.Lock()
	h.down = down
	h.mu.Unlock()
}

func (h *mrHomeGate) setActivation(a homegate.Activation) {
	h.mu.Lock()
	h.act = a
	h.mu.Unlock()
}

func (h *mrHomeGate) dials() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.n
}

var errMRHomeDown = errors.New("the fake home is down")

func (h *mrHomeGate) dialHome(context.Context) (net.Conn, error) {
	h.mu.Lock()
	h.n++
	down := h.down
	h.mu.Unlock()
	h.dial <- struct{}{}
	if down {
		return nil, errMRHomeDown
	}
	c, s, err := testsocket.Pair()
	if err != nil {
		return nil, err
	}
	go h.srv.ServeConn(h.ctx, s)
	return c, nil
}

func (h *mrHomeGate) session() (string, uint64) {
	return wire.KeyID(ed25519.NewKeyFromSeed([]byte("managed rig fixture witness.....")).Public().(ed25519.PublicKey)), 7
}

func (h *mrHomeGate) view(bound bool) homegate.WitnessView {
	return homegate.WitnessView{State: "active", FreshReceipt: "receipt", SentBoottimeNS: frame.Counter(999_000_000_000),
		BootID: mrBoot, NonceBound: bound}
}

// head is the registry's last launch, which the fake's log head always is.
func (h *mrHomeGate) head() homegate.LaunchHead {
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	if h.r.prev == nil {
		return homegate.LaunchHead{Sequence: 0, ChainHash: mrHex("ab12cd34")}
	}
	return homegate.LaunchHead{Sequence: frame.Counter(h.r.seq), ChainHash: launchrec.ChainHash(h.r.prev)}
}

func (h *mrHomeGate) Ready(context.Context, homegate.Session) (homegate.ReadyBody, error) {
	id, fence := h.session()
	return homegate.ReadyBody{SessionKeyID: id, Fence: frame.Counter(fence), Witness: h.view(false)}, nil
}

func (h *mrHomeGate) Snapshot(_ context.Context, _ homegate.Session, req homegate.SnapshotRequest) (homegate.SnapshotBody, error) {
	h.snapshots.Add(1)
	h.mu.Lock()
	act, rows := h.act, h.rows
	ledger := homegate.LedgerHead{Sequence: 5, Digest: mrHex("9a8b7c6d")}
	if h.ledger != nil {
		ledger = *h.ledger
	}
	h.mu.Unlock()
	return homegate.SnapshotBody{Ledger: ledger, Rows: rows,
		LaunchLog: h.head(), Witness: h.view(req.Nonce != ""), Activation: act}, nil
}

func (h *mrHomeGate) LookupLaunch(_ context.Context, _ homegate.Session, req homegate.LookupLaunchRequest) (homegate.LookupLaunchBody, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var recs []homegate.Raw
	for i, line := range h.lines {
		if req.Since != nil && uint64(i+1) > uint64(*req.Since) {
			recs = append(recs, homegate.Raw(bytes.TrimSuffix(line, []byte("\n"))))
		}
	}
	return homegate.LookupLaunchBody{Records: recs, Head: h.head()}, nil
}

func (h *mrHomeGate) Watch(context.Context, homegate.Session, homegate.WatchRequest) (<-chan homegate.Change, error) {
	return nil, &homegate.Refusal{Code: homegate.CodeMalformed}
}

func (h *mrHomeGate) BindLaunch(_ context.Context, _ homegate.Session, body homegate.BindLaunchBody) (homegate.Raw, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.bindBodies = append(h.bindBodies, body)
	h.binds.Add(1)
	if h.bindReply != nil {
		return h.bindReply(body)
	}
	return nil, &homegate.Refusal{Code: homegate.CodeMalformed}
}

// mrDeskServer is the desk listener's fake: the desk map of one owner desk
// and a managed server over the handler and options the composition gave,
// which a test opens streams on.
type mrDeskServer struct {
	m      clientapi.DeskMap
	h      clientapi.ManagedHandler
	srv    *clientapi.ManagedServer
	served chan struct{}
	mu     sync.Mutex
	closed int
}

const mrDeskMap = "4001 ataniq-desk-owner desk:owner owner\n"

func (d *mrDeskServer) Map() clientapi.DeskMap { return d.m }

func (d *mrDeskServer) Serve(ctx context.Context) error {
	close(d.served)
	<-ctx.Done()
	return nil
}

func (d *mrDeskServer) End(id clientapi.ConnID) bool { return d.srv.End(id) }

func (d *mrDeskServer) Close() error {
	d.mu.Lock()
	d.closed++
	d.mu.Unlock()
	return nil
}

// mrListener is the admin socket's fake: it hands out the connections a
// test makes.
type mrListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newMRListener() *mrListener {
	return &mrListener{conns: make(chan net.Conn), closed: make(chan struct{})}
}

func (l *mrListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *mrListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *mrListener) Addr() net.Addr { return &net.UnixAddr{Name: "admin", Net: "unix"} }

// mrGate records the seat gate the composition serves.
type mrGate struct {
	mu      sync.Mutex
	served  int
	l       *SeatGateListener
	h       seatgate.Handler
	caps    []string
	stopped int
}

func (g *mrGate) serve(l *SeatGateListener, h seatgate.Handler, caps []string, _ string) (func(), error) {
	if err := l.Check(); err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.served++
	g.l, g.h, g.caps = l, h, append([]string(nil), caps...)
	return func() {
		g.mu.Lock()
		g.stopped++
		g.mu.Unlock()
	}, nil
}

// mrSeatPin is the fingerprint of the fixture seat's key.
var mrSeatPin = mrHex("5eed0f1e")

// mrRun is one composed daemon over the rig, every port a fake.
type mrRun struct {
	t      *testing.T
	r      *mrRig
	cfg    ManagedConfig
	log    *mrDLog
	broker *mrBroker
	tmp    string
	clock  *mrSleeper
	home   *mrHomeGate
	desk   *mrDeskServer
	admin  *mrListener
	gate   *mrGate

	mu       sync.Mutex
	traces   []string
	steps    []Step
	stops    []string
	opens    int
	m        *managedDaemon
	ready    chan string
	done     chan error
	cancel   context.CancelFunc
	onReady  []func()
	readyAt  int
	pinsRead []string
}

// newMRRun is the composed daemon's configuration over the rig: the launcher
// answering, the home up with the activation valid, a desk, the admin socket,
// the seat's pins and no roster anchor.
func newMRRun(t *testing.T, r *mrRig) *mrRun {
	t.Helper()
	x := &mrRun{t: t, r: r, log: &mrDLog{}, broker: newMRBroker(), tmp: mrTemp(t), ready: make(chan string, 1), done: make(chan error, 1)}
	pins := r.pins
	pins.BootID = ""
	hc := r.homeConfig()
	hc.Gate.RequestDeadline, hc.Gate.KeepaliveTimeout = 5*time.Second, time.Minute
	hc.Activation = homeclient.LocalActivation{State: homeclient.ActivationValid, Digest: mrHex("44556677")}
	x.cfg = ManagedConfig{
		Config: Config{StateDir: r.state, RuntimeDir: filepath.Join(x.tmp, "r"), Log: x.log,
			BootID: func() (string, error) { return mrBoot, nil }, ShutdownGrace: 10 * time.Second,
			Observe: func(s Step) { x.mu.Lock(); x.steps = append(x.steps, s); x.mu.Unlock() },
			Ready: func(s string) {
				x.mu.Lock()
				for _, f := range x.onReady {
					f()
				}
				x.mu.Unlock()
				x.ready <- s
			},
		},
		Instance: r.id, Pins: pins, Home: hc,
		Launcher: client.Config{Dial: x.broker.dial, Peers: mrPeers(), Timeout: 5 * time.Second},
		OpenRegistry: func(dir string, o leadregistry.Options, p leadregistry.HomePins) (*leadregistry.Registry, error) {
			x.mu.Lock()
			x.opens++
			x.mu.Unlock()
			return leadregistry.OpenManaged(dir, o, p)
		},
	}
	x.cfg.trace = func(s string) { x.mu.Lock(); x.traces = append(x.traces, s); x.mu.Unlock() }
	x.cfg.stopped = func(s string) { x.mu.Lock(); x.stops = append(x.stops, s); x.mu.Unlock() }
	x.cfg.composed = func(m *managedDaemon) { x.mu.Lock(); x.m = m; x.mu.Unlock() }
	x.withHome()
	x.withControl()
	return x
}

// withHome gives the daemon the fake home and the stepped clock.
func (x *mrRun) withHome() {
	x.clock = newMRSleeper()
	x.cfg.Clock = x.clock
	x.home = x.r.homeGate(x.t, x.cfg.Home)
	x.cfg.Home.Dial = x.home.dialHome
	x.onReady = append(x.onReady, func() { x.readyAt = x.home.dials() })
}

// firstSleep waits until the launch check loop's first round has ended in a
// wait, so that nothing else runs in the daemon.
func (x *mrRun) firstSleep() time.Duration {
	x.t.Helper()
	return x.clock.next(x.t)
}

// withControl gives the daemon a desk, the admin socket and the seat gate.
func (x *mrRun) withControl() {
	x.admin, x.gate = newMRListener(), &mrGate{}
	c := &x.cfg
	c.Desk = clientapi.DeskOptions{Authority: x.r.id.Authority, MapPath: filepath.Join(x.tmp, "desks"), DaemonGID: 4100,
		SocketPath: filepath.Join(x.tmp, "desk.sock"), DeskGID: 4200}
	c.AdminSocket = filepath.Join(x.tmp, "admin.sock")
	c.Seat = &ManagedSeat{Addr: netip.MustParseAddrPort("192.0.2.10:7443"), Origin: "https://seat.example.test"}
	c.SeatPins, c.RosterAnchor = filepath.Join(x.tmp, "seat-pins"), filepath.Join(x.tmp, "roster-anchor")
	c.GateDir, c.ControlDir = filepath.Join(x.r.state, SeatGateDirName), filepath.Join(x.r.state, "control")
	c.HomeName = "fixture home"
	c.TakeDesk = func(h clientapi.ManagedHandler, mo clientapi.ManagedOptions, _ clientapi.DeskOptions) (DeskServer, error) {
		dm, err := clientapi.ParseDeskMap([]byte(mrDeskMap))
		if err != nil {
			return nil, err
		}
		mo.ResolvePrincipal = func(_ context.Context, c net.Conn) (clientapi.Principal, error) { return c.(mrConn).p, nil }
		mo.LivenessInterval = time.Hour
		x.desk = &mrDeskServer{m: dm, h: h, srv: clientapi.NewManagedServer(h, mo), served: make(chan struct{})}
		return x.desk, nil
	}
	c.TakeAdmin = func(string) (net.Listener, error) { return x.admin, nil }
	c.ReadSeatPins = func(path string) ([]string, error) {
		x.mu.Lock()
		x.pinsRead = append(x.pinsRead, path)
		x.mu.Unlock()
		return []string{mrSeatPin}, nil
	}
	c.ServeGate = x.gate.serve
	c.AdminPeer = &peercred.Fake{Cred: peercred.Cred{UID: 0}}
	c.AdminGreet = func(conn net.Conn, b []byte) error { _, err := conn.Write(b); return err }
}

// launch starts the daemon (the rig's registry is closed first: the daemon
// opens it) and returns once it is ready, or with the error it ended with.
func (x *mrRun) launch() error {
	x.t.Helper()
	x.r.reg.Close()
	ctx, cancel := context.WithCancel(context.Background())
	x.cancel = cancel
	go func() { x.done <- RunManaged(ctx, x.cfg) }()
	select {
	case <-x.ready:
		x.t.Cleanup(func() { x.stop() })
		return nil
	case err := <-x.done:
		cancel()
		return err
	case <-time.After(60 * time.Second):
		x.t.Fatal("the daemon did not become ready")
		return nil
	}
}

// start is launch for a daemon that must be ready.
func (x *mrRun) start() *managedDaemon {
	x.t.Helper()
	if err := x.launch(); err != nil {
		x.t.Fatalf("RunManaged: %v\nlog:\n%s", err, x.log)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.m
}

// stop ends the daemon and returns what RunManaged returned; it may be
// called more than once.
func (x *mrRun) stop() error {
	x.cancel()
	select {
	case err := <-x.done:
		x.done <- err
		return err
	case <-time.After(60 * time.Second):
		x.t.Fatal("the daemon did not stop")
		return nil
	}
}

func (x *mrRun) traceList() []string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return append([]string(nil), x.traces...)
}

func (x *mrRun) stopList() []string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return append([]string(nil), x.stops...)
}
