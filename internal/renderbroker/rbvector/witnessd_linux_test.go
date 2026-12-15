package rbvector

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"ataniq/internal/renderbroker/diskstore"
	"ataniq/internal/renderbroker/ipc"
	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbstate"
	"ataniq/internal/renderbroker/witnessd"
)

// The diskwitness mode runs every broker case with the core's store on
// diskstore's files and its witness in a witnessd server, reached through
// witnessd's client over a Unix socket in a temporary folder, as the broker
// reaches the witness process:
//
//   - the broker's state folder holds the store and the client's anchor;
//     the witness's state folder holds the witness and its journal;
//   - every save the core makes goes to the files or through the socket,
//     and is read back from there before the harness takes it as the domain;
//   - a crash, a restart and a rebuild end the processes: the store is
//     closed, the witness server stopped and started again on its folder,
//     and the next broker process opens a new client with the anchor;
//   - the harness's own first witness goes to the server as the broker's
//     genesis; damage to the witness (drop_witness) is written as the
//     owner's offline amendment, with the server stopped, so it lands in the
//     journal as an amend mark beyond the anchor; damage to the
//     store and a restored store snapshot are written to the store's files.
//
// At the end of each case the witness's folder must open, its journal
// holding together. TestVectorsWitnessd/diskwitness/CASE runs one case: go
// test -run 'Vectors/diskwitness'.
func TestVectorsWitnessd(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Fatal("run the tests as an ordinary user")
	}
	files := catalog(t)
	fail := inventory(t, "expected_fail.txt", 1, files)
	t.Run("diskwitness", func(t *testing.T) {
		ran, inside := 0, 0
		seen := map[string]bool{}
		for _, name := range slices.Sorted(maps.Keys(files)) {
			c := loadCase(t, name, files[name])
			if c.Side != "broker" {
				t.Run(name, func(t *testing.T) {
					if err := RunQargi(c, qargiCheck); err != nil {
						t.Fatal(err)
					}
				})
				continue
			}
			ran++
			t.Run(name, func(t *testing.T) {
				inside++
				h := newWitnessHarness(t)
				err := RunBroker(c, h.factory)
				if err == nil {
					err = h.err
				}
				if err == nil {
					_, err = qargiCompose(c.Events, c.Answers, qvBrokerKey(t))
				}
				_, listed := fail[name]
				switch {
				case errors.Is(err, ErrHarness):
					t.Fatal(err)
				case err == nil && listed:
					t.Fatal("case now passes: remove it from expected_fail.txt")
				case err != nil && !listed:
					t.Fatal(err)
				case err != nil:
					t.Logf("expected failure: %v", err)
				}
				if h.opens < 1 || h.writes < 1 {
					t.Fatalf("the case opened the folders %d times and wrote them %d times", h.opens, h.writes)
				}
				h.close()
				w, err := witnessd.Open(h.witnessDir)
				if h.refusedEdit {
					if !errors.Is(err, witnessd.ErrDamaged) {
						t.Fatalf("reopening the edited document: %v", err)
					}
					h.checkEditedWitness()
				} else if err != nil {
					t.Fatalf("the witness's folder after the case: %v", err)
				} else {
					w.Close()
				}
				for _, kind := range journalKinds(t, h.witnessDir) {
					seen[kind] = true
				}
			})
		}
		if ran == 0 {
			t.Fatal("no broker case")
		}
		// The cases reach every kind of change but the abandon mark, which
		// only a witness that fails during its own write leaves. A run of
		// some cases (-run) is not held to it.
		for _, kind := range []string{witnessd.MarkGenesis, witnessd.MarkPrepare, witnessd.MarkCommit,
			witnessd.MarkGeneration, witnessd.MarkAmend} {
			if inside == ran && !seen[kind] {
				t.Errorf("no case left a %s mark", kind)
			}
		}
	})
}

// witnessHarness is the disk of one case: the broker's state folder, the
// witness's state folder and the socket folder, which outlive every
// simulated process, and the store, client and server running now.
type witnessHarness struct {
	t          *testing.T
	brokerDir  string
	witnessDir string
	socket     string

	store  *diskstore.Store
	client *witnessd.Client
	server struct {
		w      *witnessd.Witness
		cancel context.CancelFunc
		done   sync.WaitGroup
	}
	// disk holds the bytes the store's files and the witness hold, as this
	// harness last wrote or read them; nil before the first write.
	disk struct{ store, witness []byte }
	// f is the process environment of the running broker.
	f                 *Fakes
	refusedEdit       bool
	journalBeforeEdit []byte
	// err is the first fault, reported after the case.
	err                   error
	opens, writes, amends int
}

func newWitnessHarness(t *testing.T) *witnessHarness {
	root := t.TempDir()
	// The socket's folder has a short name of its own: a Unix socket
	// address holds 107 bytes, and t.TempDir's names carry the case's.
	run, err := os.MkdirTemp("", "ws")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	h := &witnessHarness{t: t, brokerDir: filepath.Join(root, "broker"), witnessDir: filepath.Join(root, "witness"),
		socket: filepath.Join(run, witnessd.SocketName)}
	for _, dir := range []string{h.brokerDir, h.witnessDir} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(h.close)
	return h
}

func (h *witnessHarness) fault(err error) error {
	if h.err == nil {
		h.err = err
	}
	h.t.Error(err)
	return err
}

// startServer serves the witness's folder on the socket, to this user.
func (h *witnessHarness) startServer() {
	l, err := ipc.Listen(h.socket, 0o600)
	if err != nil {
		h.t.Fatal(err)
	}
	if h.server.w, err = witnessd.Open(h.witnessDir); err != nil {
		l.Close()
		if h.f != nil && h.f.Domains.Witness.edited && errors.Is(err, witnessd.ErrDamaged) {
			h.refusedEdit = true
			return
		}
		h.t.Fatal(err)
	}
	h.refusedEdit = false
	srv, err := witnessd.NewServer(witnessd.Config{Witness: h.server.w, BrokerUID: uint32(os.Geteuid()),
		Log: h.t.Logf})
	if err != nil {
		l.Close()
		h.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.server.cancel = cancel
	h.server.done.Add(1)
	go func() {
		defer h.server.done.Done()
		srv.Serve(ctx, l)
	}()
}

func (h *witnessHarness) stopServer() {
	if h.server.cancel == nil {
		return
	}
	h.server.cancel()
	h.server.done.Wait()
	h.server.w.Close()
	h.server.cancel = nil
}

func (h *witnessHarness) close() {
	if h.store != nil {
		h.store.Close()
		h.store, h.client = nil, nil
	}
	h.stopServer()
}

// reopen ends the processes and starts the next ones: the witness server on
// its folder, and the broker's store and client.
func (h *witnessHarness) reopen() {
	h.close()
	h.startServer()
	var err error
	if h.store, err = diskstore.OpenStore(h.brokerDir); err != nil {
		h.t.Fatal(err)
	}
	anchor, err := witnessd.OpenAnchor(h.brokerDir)
	if err != nil {
		h.t.Fatal(err)
	}
	h.client, err = witnessd.NewClient(witnessd.ClientConfig{Socket: h.socket, WitnessUID: uint32(os.Geteuid()),
		Anchor: anchor, Timeout: 30 * time.Second})
	if err != nil {
		h.t.Fatal(err)
	}
	h.opens++
}

// factory is the Factory of the diskwitness mode: a new process on the
// folders.
func (h *witnessHarness) factory(_ Object, packDirs []string, f *Fakes) Broker {
	h.f = f
	if w := f.Domains.Witness; w.edited && !bytes.Equal(w.Bytes(), h.disk.witness) {
		h.close()
		h.journalBeforeEdit = read(h.t, filepath.Join(h.witnessDir, witnessd.JournalName))
		doc, err := diskstore.OpenWitness(h.witnessDir)
		if err != nil {
			h.t.Fatal(err)
		}
		err = doc.SaveWitness(w.Bytes(), rbstate.Evidence{})
		doc.Close()
		if err != nil {
			h.t.Fatal(err)
		}
		h.disk.witness = w.Bytes()
	}
	h.reopen()
	packs := map[string]fs.FS{}
	for _, dir := range packDirs {
		packs[dir] = os.DirFS(filepath.Join(vectors, "flux-3-1", dir))
	}
	return witnessBroker{stateBroker{rbstate.New(rbstate.Deps{
		Store: witnessStore{h, f}, Witness: witnessClient{h, f}, Clock: process{f}, Signer: f.Signer,
		Monotonic: process{f}.monotonic, Boundary: vectorBoundary(f), Packs: packs, Transport: transport{f},
	})}, h}
}

// witnessBroker is the core on the folders. A crash or a restart is a new
// process, which opens them again.
type witnessBroker struct {
	stateBroker
	h *witnessHarness
}

func (b witnessBroker) Crash() {
	b.stateBroker.Crash()
	b.h.reopen()
}

func (b witnessBroker) Restart() Reply {
	b.h.reopen()
	return b.stateBroker.Restart()
}

// sync writes the harness's domains where they differ from what the folders
// hold: the first domains, damage and a restored snapshot. It first checks
// that nothing else changed them.
func (h *witnessHarness) sync(f *Fakes) error {
	if h.disk.store != nil {
		if err := h.check(); err != nil {
			return err
		}
	}
	if w := f.Domains.Witness.Bytes(); !bytes.Equal(w, h.disk.witness) {
		var err error
		if h.disk.witness == nil {
			err = h.saveWitness(w, genesisEvidence())
		} else {
			err = h.amend(w)
		}
		if err != nil {
			return h.fault(fmt.Errorf("witness: write the harness's witness: %w", err))
		}
	}
	if s := f.Domains.Store.Bytes(); !bytes.Equal(s, h.disk.store) {
		if err := h.saveStore(s); err != nil {
			return h.fault(fmt.Errorf("witness: write the harness's store: %w", err))
		}
	}
	return nil
}

func genesisEvidence() rbstate.Evidence {
	return rbstate.Evidence{BrokerKey: VectorSigner().(signer).key.Public().(ed25519.PublicKey)}
}

// amend writes damage to the witness as the owner's offline amendment.
func (h *witnessHarness) amend(wire []byte) error {
	h.stopServer()
	err := witnessd.Amend(h.witnessDir, wire)
	h.startServer()
	if err != nil {
		return err
	}
	h.amends++
	// The restart fixture specifies the witness the broker last trusted.
	// Install its matching anchor along with that witness. Independent
	// restore tests keep the old anchor and require a refusal.
	state, err := h.server.w.Read(0)
	if err != nil {
		return err
	}
	if !bytes.Equal(state.Witness, wire) {
		return errors.New("the amended document does not read back from the witness")
	}
	anchor, err := witnessd.OpenAnchor(h.brokerDir)
	if err != nil {
		return err
	}
	if err := anchor.Save(witnessd.Mark{Seq: state.Seq, Head: state.Head}); err != nil {
		return err
	}
	h.reopen()
	h.disk.witness = state.Witness
	return nil
}

// check reads both domains back and compares them with what the harness
// last wrote.
func (h *witnessHarness) check() error {
	s, err := h.store.LoadStore()
	if err != nil {
		return h.fault(fmt.Errorf("witness: read the store: %w", err))
	}
	if !bytes.Equal(s, h.disk.store) {
		return h.fault(errors.New("witness: the folder does not hold the store last written"))
	}
	if h.refusedEdit {
		h.checkEditedWitness()
		return nil
	}
	w, err := h.server.w.Read(0)
	if err != nil {
		return h.fault(fmt.Errorf("witness: read the witness: %w", err))
	}
	if !bytes.Equal(w.Witness, h.disk.witness) {
		return h.fault(errors.New("witness: the folders do not hold the domains last written"))
	}
	return nil
}

// An offline edit changes only the serialized witness. If the actual
// witness cannot open it, no server is listening, and each startup must
// leave both the edited bytes and the journal intact.
func (h *witnessHarness) checkEditedWitness() {
	h.t.Helper()
	doc, err := diskstore.OpenWitness(h.witnessDir)
	if err != nil {
		h.t.Fatal(err)
	}
	w, err := doc.LoadWitness()
	doc.Close()
	if err != nil || !bytes.Equal(w, h.disk.witness) {
		h.t.Fatalf("edited witness did not survive refused startup: %v", err)
	}
	if j := read(h.t, filepath.Join(h.witnessDir, witnessd.JournalName)); !bytes.Equal(j, h.journalBeforeEdit) {
		h.t.Fatal("refused startup changed the witness journal")
	}
}

func (h *witnessHarness) saveStore(wire []byte) error {
	if err := h.store.SaveStore(wire); err != nil {
		return err
	}
	h.writes++
	back, err := h.store.LoadStore()
	if err != nil {
		return err
	}
	if !bytes.Equal(back, wire) {
		return errors.New("the store does not read back from the files")
	}
	h.disk.store = back
	return nil
}

func (h *witnessHarness) saveWitness(wire []byte, ev rbstate.Evidence) error {
	if err := h.client.SaveWitness(wire, ev); err != nil {
		return err
	}
	h.writes++
	return h.readBack(wire)
}

func (h *witnessHarness) readBack(wire []byte) error {
	back, err := h.client.LoadWitness()
	if err != nil {
		return err
	}
	if !bytes.Equal(back, wire) {
		return errors.New("the witness does not read back from the server")
	}
	h.disk.witness = back
	return nil
}

// witnessStore and witnessClient are the core's domains on the folders. A
// save must read back in the harness's closed schema, as in the memory
// mode. A save the witness refuses is a fault: every change the core makes
// must pass the witness's rules.
type witnessStore struct {
	h *witnessHarness
	f *Fakes
}

func (d witnessStore) LoadStore() ([]byte, error) {
	if err := d.h.sync(d.f); err != nil {
		return nil, err
	}
	return d.h.store.LoadStore()
}

func (d witnessStore) SaveStore(wire []byte) error {
	s, err := ParseStore(wire)
	if err != nil {
		return err
	}
	if err := d.h.saveStore(wire); err != nil {
		return d.h.fault(fmt.Errorf("witness: save the store: %w", err))
	}
	d.f.Domains.Store = s
	return nil
}

type witnessClient struct {
	h *witnessHarness
	f *Fakes
}

func (d witnessClient) LoadWitness() ([]byte, error) {
	if err := d.h.sync(d.f); err != nil {
		return nil, err
	}
	return d.h.client.LoadWitness()
}

func (d witnessClient) SaveWitness(wire []byte, ev rbstate.Evidence) error {
	ownerPrepare := ev.Registration != nil || len(ev.OwnerRecords) != 0
	w, err := ParseWitness(wire)
	if err != nil {
		return err
	}
	if err := d.h.saveWitness(wire, ev); err != nil {
		if _, refused := rbstate.WitnessRefusalCode(err); refused {
			d.f.witnessJudged = d.f.witnessJudged || ownerPrepare
			return err
		}
		return d.h.fault(fmt.Errorf("witness: save the witness: %w", err))
	}
	d.f.witnessJudged = d.f.witnessJudged || ownerPrepare
	d.f.Domains.Witness = w
	return nil
}

// journalKinds reads the kinds of the marks in the witness's journal.
func journalKinds(t *testing.T, dir string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, witnessd.JournalName))
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, line := range bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n")) {
		o, err := rbjson.Parse(line)
		if err != nil {
			t.Fatalf("journal line %q: %v", line, err)
		}
		kind, _ := o["kind"].(string)
		kinds = append(kinds, kind)
	}
	return kinds
}
