package witnessd

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"ataniq/internal/assignment/wire"
	"ataniq/internal/peercred"
	"ataniq/internal/renderbroker/ipc"
	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
	"ataniq/internal/renderbroker/rbstate"
)

// newState makes a private state folder in a temporary folder.
func newState(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func openWitness(t *testing.T, dir string) *Witness {
	t.Helper()
	w, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	return w
}

func hash(s string) string { return rbjson.ByteDigest([]byte(s)) }

type receiptSigner struct{ key ed25519.PrivateKey }

var fixtureKey = receiptSigner{ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))}

func (s receiptSigner) public() ed25519.PublicKey                { return s.key.Public().(ed25519.PublicKey) }
func (s receiptSigner) KeyID() string                            { id, _ := rbsig.KeyID(s.public()); return id }
func (s receiptSigner) Sign(b []byte) (rbsig.EdSignature, error) { return rbsig.SignEd25519(s.key, b) }

// ownerKey is independent of the broker key used to sign receipts.
var ownerKey = newOwnerKey()

func newOwnerKey() receiptSigner {
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		panic(err)
	}
	return receiptSigner{key}
}

func pinFor(key receiptSigner) *rbsig.OwnerPin {
	return &rbsig.OwnerPin{Principal: "sample-owner", KeyID: key.KeyID()}
}

func signOwner(t *testing.T, record rbrecord.Record, key receiptSigner) json.RawMessage {
	t.Helper()
	raw, err := rbrecord.Encode(record)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := rbjson.RecordBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	fields, err := rbjson.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	ns := strings.TrimSuffix(fields["format"].(string), "/1")
	sig, err := wire.SignNamespace(key.key, ns, msg)
	if err != nil {
		t.Fatal(err)
	}
	fields["signature"] = rbsig.SSHSignature{Alg: "sshsig", Namespace: ns, Principal: pinFor(key).Principal, KeyID: key.KeyID(), Value: sig}
	raw, err = json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = rbjson.Canonicalize(raw)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func wireHead(h *rbstate.Head) *rbrecord.Head {
	if h == nil {
		return nil
	}
	return &rbrecord.Head{Sequence: rbrecord.Positive(h.Sequence), SHA256: rbrecord.Digest(h.SHA256)}
}

// receiptFor builds a release with the owner's signature and the signed base meter.
func receiptFor(t *testing.T, id string, previous *rbstate.Head, s *rbstate.Summary) (rbrecord.Receipt, json.RawMessage) {
	t.Helper()
	r := receiptBase(id, previous, s)
	record := rbrecord.Release{Format: "render-release/1", Envelope: r.Envelope, IssuedAt: r.Time,
		Head: wireHead(previous), Counters: s.Counters,
		Evidence: rbrecord.Evidence{Kind: "owner-review", Reference: "test", SHA256: rbrecord.Digest(hash("review"))}}
	owner := signOwner(t, record, ownerKey)
	name, _ := rbjson.RecordDigest(owner)
	r.Kind, r.Code, r.OwnerRecordSHA256 = "release", ptr(rbrecord.OwnerReleased), ptr(rbrecord.Digest(name))
	return r, owner
}

func receiptBase(id string, previous *rbstate.Head, s *rbstate.Summary) rbrecord.Receipt {
	r := rbrecord.Receipt{Envelope: rbrecord.EnvelopeRef{ID: rbrecord.Identifier(id), SHA256: rbrecord.Digest(s.Digest)},
		Sequence: rbrecord.Positive(s.Head.Sequence), Cumulative: s.Counters, EnvelopeState: "open", Time: "2026-12-09T10:00:00Z",
		OutputSlots: []rbrecord.Identifier{}, Outputs: []rbrecord.PublishedOutput{}, Usage: rbrecord.Usage{Source: "none", Readings: []rbrecord.Reading{}}}
	if previous != nil {
		r.PreviousSHA256 = ptr(rbrecord.Digest(previous.SHA256))
	}
	if len(s.Stops) > 0 {
		r.EnvelopeState = "stopped"
	}
	return r
}

// signEvidence fills in the summary's head digest from the signed receipt.
func signEvidence(t *testing.T, id string, s *rbstate.Summary, r rbrecord.Receipt, key receiptSigner, owner json.RawMessage) rbstate.Evidence {
	t.Helper()
	raw, err := rbrecord.NewReceipt(key, "0.0.0", r)
	if err != nil {
		t.Fatal(err)
	}
	s.Head.SHA256, err = rbjson.RecordDigest(raw)
	if err != nil {
		t.Fatal(err)
	}
	ev := rbstate.Evidence{Receipts: map[string][]json.RawMessage{id: {raw}}}
	if owner != nil {
		ev.OwnerRecords = map[string]json.RawMessage{string(*r.OwnerRecordSHA256): owner}
	}
	return ev
}

func summaryEvidence(t *testing.T, id string, previous *rbstate.Head, s *rbstate.Summary) rbstate.Evidence {
	t.Helper()
	r := receiptBase(id, previous, s)
	d := rbrecord.Digest(hash("request"))
	r.Kind, r.Status, r.Code = "attempt", ptr("refused"), ptr(rbrecord.StaleRequest)
	r.AttemptID, r.IntentID, r.Model = ptr(rbrecord.Identifier("attempt")), ptr(rbrecord.Identifier("intent")), ptr("model")
	r.Request = &rbrecord.ReceiptRequest{SHA256: d, DeclaredSHA256: d, LaunchSHA256: d}
	r.Packs = &rbrecord.ReceiptPacks{Generator: rbrecord.PackRef{Name: "generator", SHA256: d}, Medium: rbrecord.Medium{Name: "medium", SHA256: d, SpecSHA256: d}}
	r.Units = &rbrecord.Units{}
	return signEvidence(t, id, s, r, fixtureKey, nil)
}

func marked(s *rbstate.Summary) *rbstate.Summary {
	return changed(s, func(next *rbstate.Summary) { next.Committed = true })
}

// summary is a summary whose head is at seq (none for seq 0).
func summary(seq int64, committed bool) *rbstate.Summary {
	s := &rbstate.Summary{Digest: hash("envelope"), Stops: []rbstate.Pair{}, Notices: map[string]int64{},
		Plans: map[string]string{}, Entry: hash("entry"), Committed: committed}
	if seq > 0 {
		s.Head = &rbstate.Head{Sequence: seq, SHA256: hash(strings.Repeat("r", int(seq)))}
	}
	return s
}

// counted is s with the counters calls, reserved_open and settled.
func counted(s *rbstate.Summary, calls, reserved, settled int64) *rbstate.Summary {
	c := *s
	c.Counters = rbrecord.Counters{Calls: rbrecord.Count(calls), ReservedOpen: rbrecord.Count(reserved),
		Settled: rbrecord.Count(settled)}
	return &c
}

// changed is a copy of s that change edits.
func changed(s *rbstate.Summary, change func(*rbstate.Summary)) *rbstate.Summary {
	c := *s
	c.Stops = slices.Clone(s.Stops)
	c.Notices, c.Plans = maps.Clone(s.Notices), maps.Clone(s.Plans)
	if s.Head != nil {
		h := *s.Head
		c.Head = &h
	}
	change(&c)
	return &c
}

// planned is a copy of s that records pendingOf's plan under its owner
// record, as a release's final summary does.
func planned(s *rbstate.Summary) *rbstate.Summary {
	return changed(s, func(s *rbstate.Summary) { s.Plans[hash("owner record")] = hash("plan") })
}

// releaseEvidence binds the planned receipt and summary to the same owner record.
func releaseEvidence(t *testing.T, id string, previous *rbstate.Head, final *rbstate.Summary) rbstate.Evidence {
	t.Helper()
	r, owner := receiptFor(t, id, previous, final)
	final.Plans = map[string]string{string(*r.OwnerRecordSHA256): hash("plan")}
	return signEvidence(t, id, final, r, fixtureKey, owner)
}

// pendingOf is a pending release whose planned final summary is final.
func pendingOf(t *testing.T, final *rbstate.Summary) *rbstate.PendingRelease {
	t.Helper()
	state, err := json.Marshal(rbstate.ReleaseState{Summary: *final, Attempts: map[string]rbstate.ReleaseAttempt{}})
	if err != nil {
		t.Fatal(err)
	}
	owner := hash("owner record")
	if len(final.Plans) == 1 {
		for name := range final.Plans {
			owner = name
		}
	}
	return &rbstate.PendingRelease{OwnerRecord: owner, PlanDigest: hash("plan"), Final: state,
		Frozen: state}
}

// seeded is a witness that holds d, written as the owner's amendment of a
// new broker's genesis: the journal holds a genesis and an amend mark.
func seeded(t *testing.T, d docOf) (string, *Witness) {
	t.Helper()
	dir := newState(t)
	w, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Genesis(0, genesis().wire(t), fixtureKey.public()); err != nil {
		t.Fatal(err)
	}
	w.Close()
	if err := Amend(dir, d.wire(t)); err != nil {
		t.Fatal(err)
	}
	return dir, openWitness(t, dir)
}

// docOf is a witness document: generation, clock floor, audit and entries.
type docOf struct {
	gen       int64
	last      string
	audit     int64
	envelopes map[string]*rbstate.WitnessEntry
}

func fixtureConfig() rbstate.Config {
	return rbstate.Config{OwnerPin: *pinFor(ownerKey), KeyEntries: map[string]rbstate.KeyEntry{}, InstalledPacks: map[string]string{}}
}

func registrationEvidence(t *testing.T, id string, sum *rbstate.Summary, pred string, previous *rbstate.Summary) rbstate.Evidence {
	t.Helper()
	data, err := os.ReadFile("../testdata/render-broker/vectors/flux-3-1/01-valid-request.json")
	if err != nil {
		t.Fatal(err)
	}
	var input struct {
		Inputs struct {
			Events []struct{ Record json.RawMessage }
		}
	}
	if err := json.Unmarshal(data, &input); err != nil {
		t.Fatal(err)
	}
	env, _, err := rbstate.ParseEnvelope(input.Inputs.Events[1].Record)
	if err != nil {
		t.Fatal(err)
	}
	env.ID = rbrecord.Identifier(id)
	if previous != nil {
		env.Predecessor = &rbrecord.Predecessor{ID: rbrecord.Identifier(pred), SHA256: rbrecord.Digest(previous.Digest), Spent: previous.Counters}
	}
	raw := signOwner(t, *env, ownerKey)
	sum.Digest, err = rbjson.RecordDigest(raw)
	if err != nil {
		t.Fatal(err)
	}
	return rbstate.Evidence{Registration: &rbstate.RegistrationEvidence{Config: fixtureConfig(), Envelope: raw}}
}

func (d docOf) doc() *rbstate.WitnessDoc {
	policy, err := rbstate.PolicyOf(&rbstate.StoreDoc{Config: fixtureConfig(), Qualifications: map[string]json.RawMessage{}})
	if err != nil {
		panic(err)
	}
	w := &rbstate.WitnessDoc{Version: rbstate.WitnessVersion, Generation: d.gen, Audit: d.audit,
		Policy:    policy,
		Envelopes: map[string]*rbstate.WitnessEntry{}}
	if d.last != "" {
		last := d.last
		w.LastTime = &last
	}
	for id, we := range d.envelopes {
		c := *we
		if c.Current != nil && c.OwnerPin == nil {
			c.OwnerPin = pinFor(ownerKey)
		}
		w.Envelopes[id] = &c
	}
	return w
}

func (d docOf) wire(t *testing.T) []byte {
	t.Helper()
	b, err := d.doc().Encode()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// with returns d with the entry of id replaced.
func (d docOf) with(id string, we *rbstate.WitnessEntry) docOf {
	d.envelopes = maps.Clone(d.envelopes)
	if d.envelopes == nil {
		d.envelopes = map[string]*rbstate.WitnessEntry{}
	}
	d.envelopes[id] = we
	return d
}

func genesis() docOf { return docOf{gen: 1} }

func ptr[T any](v T) *T { return &v }

// marks reads the kinds of the journal's marks.
func marks(t *testing.T, dir string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, JournalName))
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if line == "" {
			continue
		}
		o, err := rbjson.Parse([]byte(line))
		if err != nil {
			t.Fatalf("journal line %q: %v", line, err)
		}
		kinds = append(kinds, o["kind"].(string))
	}
	return kinds
}

func equalKinds(t *testing.T, dir string, want ...string) {
	t.Helper()
	got := marks(t, dir)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("journal marks %v, want %v", got, want)
	}
}

// copyTree copies the folder src to dst, keeping modes.
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.Mkdir(target, info.Mode().Perm())
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
	if err != nil {
		t.Fatal(err)
	}
}

// replaceTree puts a copy of src in dst's place.
func replaceTree(t *testing.T, src, dst string) {
	t.Helper()
	if err := os.RemoveAll(dst); err != nil {
		t.Fatal(err)
	}
	copyTree(t, src, dst)
}

// served is a server on a temporary socket.
type served struct {
	t      *testing.T
	dir    string
	socket string
	w      *Witness
	cancel context.CancelFunc
	done   sync.WaitGroup
	logs   []string
	mu     sync.Mutex
}

// serve runs a server for the witness in dir on a new socket. cfg's
// Witness and, when zero, BrokerUID are filled in.
func serve(t *testing.T, dir string, cfg Config) *served {
	t.Helper()
	run := shortDir(t)
	s := &served{t: t, dir: dir, socket: filepath.Join(run, SocketName)}
	s.start(cfg)
	t.Cleanup(s.stop)
	return s
}

func (s *served) start(cfg Config) {
	s.t.Helper()
	l, err := ipc.Listen(s.socket, 0o600)
	if err != nil {
		s.t.Fatal(err)
	}
	if s.w, err = Open(s.dir); err != nil {
		l.Close()
		s.t.Fatal(err)
	}
	cfg.Witness = s.w
	if cfg.BrokerUID == 0 {
		cfg.BrokerUID = uint32(os.Geteuid())
	}
	cfg.Log = func(format string, a ...any) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.logs = append(s.logs, format)
	}
	srv, err := NewServer(cfg)
	if err != nil {
		l.Close()
		s.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.done.Add(1)
	go func() {
		defer s.done.Done()
		srv.Serve(ctx, l)
	}()
}

func (s *served) stop() {
	if s.cancel == nil {
		return
	}
	s.cancel()
	s.done.Wait()
	s.w.Close()
	s.cancel = nil
}

func (s *served) restart(cfg Config) {
	s.t.Helper()
	s.stop()
	s.start(cfg)
}

// client is a client of s with an anchor in its own broker folder.
func (s *served) client(t *testing.T, anchorDir string) *Client {
	t.Helper()
	a, err := OpenAnchor(anchorDir)
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewClient(ClientConfig{Socket: s.socket, WitnessUID: uint32(os.Geteuid()), Anchor: a})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// dialRaw connects with no client logic and reads the hello.
func dialRaw(t *testing.T, socket string) net.Conn {
	t.Helper()
	d := net.Dialer{Control: peercred.PassCredControl}
	c, err := d.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// shortDir is a private folder with a short name: a Unix socket address
// holds 107 bytes, and t.TempDir's names carry the test's.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ws")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}
