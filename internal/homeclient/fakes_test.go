package homeclient

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/assignment/wire"
	"ataniq/internal/homegate"
)

// The cases of TestHomeClient are registered by the files of the package, so
// that each slice of the work brings its own cases and the one test name stays.
type hcCase struct {
	name string
	run  func(*testing.T)
}

var hcCases []hcCase

func hc(name string, run func(*testing.T)) { hcCases = append(hcCases, hcCase{name, run}) }

func TestHomeClient(t *testing.T) {
	for _, c := range hcCases {
		t.Run(c.name, c.run)
	}
}

// The made-up values of the fixture: no host, user, path or secret.
var (
	tAuthority         = strings.Repeat("8f3a1c5e", 8)
	tIncarnation       = strings.Repeat("2b6094e1", 4)
	tLedgerID          = strings.Repeat("e1a7c35f", 4)
	tLogID             = strings.Repeat("d462b91e", 4)
	tBoot              = "0f8e7d6c-5b4a-4938-8271-605f4e3d2c1b"
	tOtherBoot         = "1a2b3c4d-5e6f-4a8b-9c0d-1e2f3a4b5c6d"
	tStore             = "home-ledger"
	tLedgerIncarnation = hex32("c3d4e5f6")
	tCgroup            = "/system.slice/test-daemon.service"
)

const (
	tHomeUID   = 2001
	tDaemonUID = 2002
	tStart     = uint64(1_000_000_000_000)
)

func seedOf(n byte) []byte { return bytes.Repeat([]byte{n}, ed25519.SeedSize) }

func keyOf(n byte) ed25519.PrivateKey { return ed25519.NewKeyFromSeed(seedOf(n)) }

func pubOf(k ed25519.PrivateKey) ed25519.PublicKey { return k.Public().(ed25519.PublicKey) }

var (
	tHomeKey   = keyOf(1)
	tDaemonKey = keyOf(2)
	tOtherKey  = keyOf(3)
)

// sessionID is the key ID of the witness session n.
func sessionID(n byte) string { return wire.KeyID(pubOf(keyOf(100 + n))) }

func hex32(seed string) string { return strings.Repeat(seed, 32/len(seed)) }

func hex64(seed string) string { return strings.Repeat(seed, 64/len(seed)) }

// leadKey and its role text.
func leadKey(project string) assignment.Key {
	return assignment.Key{Home: tAuthority, Project: project, Role: "lead"}
}

func leadRole(project string) string { return project + "/lead" }

func headOf(k assignment.Key) assignment.Head {
	return assignment.Head{BindingID: "bind-" + k.Project, Generation: 4, Key: k,
		Phase: assignment.PhaseConfirmed, Revision: 9}
}

var tDecision = launchrec.Decision{CardID: "cc-20261128-0001", CardSHA256: hex64("5c1d9e07"),
	DecidedAt: "2026-11-28T10:45:01Z", Kind: launchrec.DecisionKindSeatStart}

// recSpec is a launch record of the fixture, before it is chained and signed.
type recSpec struct {
	Key        assignment.Key
	Role       string
	Parent     *launchrec.Parent
	Decision   *launchrec.Decision
	Supersedes *launchrec.Supersedes
	Epoch      uint64
	Seq        uint64
	Prev       string
	RequestID  string
	Boot       string
	Issued     uint64
	Session    launchrec.Session
	Edit       func(*launchrec.Record)
}

func intentOf(requestID string) string {
	sum := sha256.Sum256([]byte("intent:" + requestID))
	return hex.EncodeToString(sum[:16])
}

func requestIDOf(name string) string {
	sum := sha256.Sum256([]byte("request:" + name))
	return hex.EncodeToString(sum[:16])
}

// build returns the unsigned record of s, with its unit derived.
func (s recSpec) build() launchrec.Record {
	if s.Role == "" {
		s.Role = leadRole(s.Key.Project)
	}
	if s.Epoch == 0 {
		s.Epoch = 1
	}
	if s.Seq == 0 {
		s.Seq = 1
	}
	if s.Prev == "" {
		s.Prev = hex64("00112233")
	}
	if s.Boot == "" {
		s.Boot = tBoot
	}
	if s.Issued == 0 {
		s.Issued = tStart
	}
	if s.Session.Fence == 0 {
		s.Session = launchrec.Session{Fence: 7, SessionKeyID: sessionID(1), WitnessRevision: 12}
	}
	if s.RequestID == "" {
		s.RequestID = requestIDOf(s.Key.Project + s.Role + string(rune('a'+s.Seq)))
	}
	if s.Decision == nil && s.Parent == nil {
		d := tDecision
		s.Decision = &d
	}
	r := launchrec.Record{
		Schema: launchrec.Schema, Sequence: s.Seq, PreviousHash: s.Prev, LogID: tLogID,
		Ledger:       launchrec.LedgerRef{Digest: hex64("9a8b7c6d"), LedgerID: tLedgerID, Sequence: 5},
		Key:          s.Key,
		Head:         headOf(s.Key),
		PublicDigest: hex64("1d2c3b4a"),
		Holder: launchrec.Holder{Authority: tAuthority, BindingID: "bind-" + s.Key.Project,
			Incarnation: tIncarnation, Store: launchrec.DaemonStore},
		Role: s.Role, RoleEpoch: s.Epoch, LaunchIntent: intentOf(s.RequestID),
		Parent: s.Parent, Decision: s.Decision,
		ProfileDigest: hex64("b0b1b2b3"), BootID: s.Boot,
		IssuedBoottimeNS: s.Issued, NotAfterBoottimeNS: s.Issued + launchrec.StartWindowNS,
		Supersedes: s.Supersedes, Session: s.Session,
		WitnessView:      launchrec.WitnessView{FreshReceiptDigest: hex64("0e1f2a3b"), SentBoottimeNS: s.Issued - 1, SentRealtimeNS: 1_795_000_000_000_000_000},
		ActivationDigest: hex64("44556677"),
		RequestID:        s.RequestID, RequestDigest: hex64("f1e2d3c4"),
	}
	if s.Edit != nil {
		s.Edit(&r)
	}
	return withUnit(r)
}

// withUnit sets the unit of r to what its tuple derives.
func withUnit(r launchrec.Record) launchrec.Record {
	u, err := launchrec.DeriveUnit(r)
	if err != nil {
		panic(err)
	}
	r.Unit = u
	return r
}

// seal signs r with key, as the home does.
func seal(t testing.TB, key ed25519.PrivateKey, r launchrec.Record) []byte {
	t.Helper()
	line, err := launchrec.Seal(key, r)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	return line
}

// signRaw signs r as Seal would but without Seal's checks, so a test can make
// a validly signed record that Seal refuses (a unit that does not derive).
func signRaw(t testing.TB, key ed25519.PrivateKey, r launchrec.Record) []byte {
	t.Helper()
	r.Signature = ""
	msg, err := launchrec.SigningBytes(r)
	if err != nil {
		t.Fatal(err)
	}
	if r.Signature, err = wire.SignNamespace(key, launchrec.Namespace, msg); err != nil {
		t.Fatal(err)
	}
	line, err := launchrec.Encode(r)
	if err != nil {
		t.Fatal(err)
	}
	return line
}

// chain seals specs as one chain from sequence first, each previous_hash the
// hash of the line before it; prev is the first's previous_hash.
func chain(t testing.TB, key ed25519.PrivateKey, first uint64, prev string, specs ...recSpec) [][]byte {
	t.Helper()
	var lines [][]byte
	for i, s := range specs {
		s.Seq, s.Prev = first+uint64(i), prev
		line := seal(t, key, s.build())
		prev = launchrec.ChainHash(line)
		lines = append(lines, line)
	}
	return lines
}

// fakeClock is CLOCK_BOOTTIME that a test moves.
type fakeClock struct {
	mu sync.Mutex
	ns uint64
}

func newClock() *fakeClock { return &fakeClock{ns: tStart + 1_000_000_000} }

func (c *fakeClock) BoottimeNS() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ns
}

func (c *fakeClock) set(ns uint64) {
	c.mu.Lock()
	c.ns = ns
	c.mu.Unlock()
}

func (c *fakeClock) advance(ns uint64) {
	c.mu.Lock()
	c.ns += ns
	c.mu.Unlock()
}

// fakeRegistry is the version 3 registry in memory.
type fakeRegistry struct {
	mu       sync.Mutex
	hdr      RegistryHeader
	launches []RecordedLaunch
	recs     []launchrec.Record // the decoded records, by index
	inh      []Inhibition
	ops      []string

	headerCalls, launchCalls, inhibitionCalls int
	errHeader, errLaunches, errInhibitions    error
	errBegin, errOutcome, errInhibit          error
	// failBeginFrom, when set, refuses the launch-begin of that sequence and
	// every later one, as a disk that fills part way.
	failBeginFrom uint64
	// onLaunches, when set, runs once at the next read of the launches,
	// before it reads, outside the registry's lock.
	onLaunches func()
}

// errFakeLaunchPending is the fake registry's refusal of a launch-begin while
// the role's launch is pending.
var errFakeLaunchPending = errors.New("fake registry: the role's launch is pending")

func newRegistry() *fakeRegistry {
	return &fakeRegistry{hdr: RegistryHeader{Version: 3, Authority: tAuthority, Incarnation: tIncarnation,
		HomeKeyID: homegate.KeyID(pubOf(tHomeKey)), LedgerID: tLedgerID, LaunchLogID: tLogID}}
}

func (r *fakeRegistry) Header() (RegistryHeader, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.headerCalls++
	return r.hdr, r.errHeader
}

func (r *fakeRegistry) Launches() ([]RecordedLaunch, error) {
	r.mu.Lock()
	hook := r.onLaunches
	r.onLaunches = nil
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.launchCalls++
	if r.errLaunches != nil {
		return nil, r.errLaunches
	}
	out := make([]RecordedLaunch, len(r.launches))
	for i, l := range r.launches {
		out[i] = RecordedLaunch{Line: bytes.Clone(l.Line), Outcome: l.Outcome, Reason: l.Reason}
	}
	return out, nil
}

func (r *fakeRegistry) BeginLaunchBound(line []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.errBegin != nil {
		return r.errBegin
	}
	rec, err := launchrec.Decode(line)
	if err != nil {
		return err
	}
	if r.failBeginFrom != 0 && rec.Sequence >= r.failBeginFrom {
		return errors.New("fake registry: disk full")
	}
	// As registry v3 does, refuse a launch of a role whose current launch is
	// pending (leadregistry.ErrLaunchPending), writing nothing.
	for i := len(r.launches) - 1; i >= 0; i-- {
		if r.recs[i].Key == rec.Key && r.recs[i].Role == rec.Role {
			if r.launches[i].Outcome == "" {
				r.ops = append(r.ops, "refused:"+itoa(rec.Sequence)+":launch-pending")
				return errFakeLaunchPending
			}
			break
		}
	}
	r.launches = append(r.launches, RecordedLaunch{Line: bytes.Clone(line)})
	r.recs = append(r.recs, rec)
	r.ops = append(r.ops, "begin:"+itoa(rec.Sequence))
	return nil
}

func (r *fakeRegistry) RecordOutcome(o Outcome) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.errOutcome != nil {
		return r.errOutcome
	}
	for i := range r.launches {
		rec := r.recs[i]
		if rec.Key == o.Key && rec.Role == o.Role && rec.LaunchID() == o.Launch {
			r.launches[i].Outcome, r.launches[i].Reason = o.Outcome, o.Reason
			tag := "outcome:" + itoa(rec.Sequence) + ":" + o.Outcome
			if o.Reason != "" {
				tag += ":" + o.Reason
			}
			if o.RecoveredFromLog {
				tag += ":recovered"
			}
			r.ops = append(r.ops, tag)
			return nil
		}
	}
	return errors.New("fake registry: no such launch")
}

func (r *fakeRegistry) Inhibit(in Inhibition) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.errInhibit != nil {
		return r.errInhibit
	}
	r.inh = append(r.inh, in)
	r.ops = append(r.ops, "inhibit:"+in.Key.Project+":"+in.Reason)
	return nil
}

func (r *fakeRegistry) Inhibitions() ([]Inhibition, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.inhibitionCalls++
	return append([]Inhibition(nil), r.inh...), r.errInhibitions
}

// beforeNextLaunches sets the hook the next read of the launches runs.
func (r *fakeRegistry) beforeNextLaunches(f func()) {
	r.mu.Lock()
	r.onLaunches = f
	r.mu.Unlock()
}

// add puts lines in the registry with no outcome.
func (r *fakeRegistry) add(lines ...[]byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range lines {
		rec, err := launchrec.Decode(l)
		if err != nil {
			rec = launchrec.Record{} // a line a test made bad on purpose
		}
		r.launches = append(r.launches, RecordedLaunch{Line: bytes.Clone(l)})
		r.recs = append(r.recs, rec)
	}
}

// truncate keeps the first n launches, as a registry put back would.
func (r *fakeRegistry) truncate(n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.launches, r.recs = r.launches[:n], r.recs[:n]
}

// setOutcome gives the launch at index i an outcome, as the daemon would.
func (r *fakeRegistry) setOutcome(i int, outcome string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.launches[i].Outcome = outcome
}

func (r *fakeRegistry) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.launches)
}

func (r *fakeRegistry) lines() [][]byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out [][]byte
	for _, l := range r.launches {
		out = append(out, bytes.Clone(l.Line))
	}
	return out
}

func (r *fakeRegistry) outcomeAt(i int) (string, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.launches[i].Outcome, r.launches[i].Reason
}

func (r *fakeRegistry) opLog() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.ops...)
}

func (r *fakeRegistry) inhibitions() []Inhibition {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Inhibition(nil), r.inh...)
}

func (r *fakeRegistry) reads() (header, launches int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.headerCalls, r.launchCalls
}

// fakeUnits is the unit inspector. lines holds the record line of each call.
type fakeUnits struct {
	mu      sync.Mutex
	present map[string]bool
	err     error
	calls   []string
	lines   [][]byte
}

func (u *fakeUnits) Present(ctx context.Context, line []byte, name string) (bool, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.calls = append(u.calls, name)
	u.lines = append(u.lines, bytes.Clone(line))
	return u.present[name], u.err
}

// fakeConsumed is the launcher's consumed-name record.
type fakeConsumed struct {
	mu    sync.Mutex
	used  map[string]bool
	err   error
	calls []string
}

func (c *fakeConsumed) Consumed(ctx context.Context, name string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, name)
	return c.used[name], c.err
}

// witnessCall is one call of the witness port.
type witnessCall struct {
	view      homegate.WitnessView
	challenge *[32]byte
}

// fakeWitness is the witness port: it accepts a view and names the session
// that session() returns, unless err or override is set.
type fakeWitness struct {
	mu       sync.Mutex
	session  func() WitnessSession
	err      error
	override *WitnessSession
	calls    []witnessCall
}

func (w *fakeWitness) Verify(view homegate.WitnessView, challenge *[32]byte) (WitnessSession, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	call := witnessCall{view: view}
	if challenge != nil {
		ch := *challenge
		call.challenge = &ch
	}
	w.calls = append(w.calls, call)
	if w.err != nil {
		return WitnessSession{}, w.err
	}
	if w.override != nil {
		return *w.override, nil
	}
	return w.session(), nil
}

func (w *fakeWitness) callList() []witnessCall {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]witnessCall(nil), w.calls...)
}

// fakeNotices records the owner notices.
type fakeNotices struct {
	mu   sync.Mutex
	list []Disposition
}

func (n *fakeNotices) Raise(d Disposition) {
	n.mu.Lock()
	n.list = append(n.list, d)
	n.mu.Unlock()
}

func (n *fakeNotices) all() []Disposition {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]Disposition(nil), n.list...)
}

func (n *fakeNotices) kind(kind string) []Disposition {
	var out []Disposition
	for _, d := range n.all() {
		if d.Kind == kind {
			out = append(out, d)
		}
	}
	return out
}
