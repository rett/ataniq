package rbvector

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"ataniq/internal/renderbroker/diskstore"
	"ataniq/internal/renderbroker/rbstate"
)

// The disk mode runs every broker case with the core on diskstore's real
// files in a temporary state folder. The files are the durable disk:
//
//   - every save the core makes goes to the files, and is read back from
//     them before the harness takes it as the domain (Fakes.Domains);
//   - every load the core makes reads the files, which must hold exactly
//     the domain the harness holds;
//   - a crash, a restart and a rebuild end the process: the store and the
//     witness are closed, which drops their locks, and the next process
//     opens the folder again and reads what the files hold;
//   - damage, and a restart's restored snapshot, change the harness's
//     domains between operations; the next load writes them to the files
//     first, through the store's own commit, so the broker finds them on
//     the disk.
//
// TestVectorsDisk/disk/CASE runs one case: go test -run 'Vectors/disk'.
func TestVectorsDisk(t *testing.T) {
	files := catalog(t)
	fail := inventory(t, "expected_fail.txt", 1, files)
	t.Run("disk", func(t *testing.T) {
		ran := 0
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
				t.Parallel()
				h := newDiskHarness(t)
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
					t.Fatalf("the case opened the folder %d times and wrote it %d times", h.opens, h.writes)
				}
			})
		}
		if ran == 0 {
			t.Fatal("no broker case")
		}
	})
}

// diskHarness is the disk of one case: a state folder that outlives every
// simulated process, and the store and witness of the process running now.
type diskHarness struct {
	t       *testing.T
	dir     string
	store   *diskstore.Store
	witness *diskstore.Witness
	// disk holds the bytes the files hold, as this harness last wrote or
	// read them; nil before the first write.
	disk struct{ store, witness []byte }
	// err is the first disk fault, reported after the case.
	err           error
	opens, writes int
}

func newDiskHarness(t *testing.T) *diskHarness {
	h := &diskHarness{t: t, dir: filepath.Join(t.TempDir(), "state")}
	if err := os.Mkdir(h.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.close)
	return h
}

func (h *diskHarness) fault(err error) error {
	if h.err == nil {
		h.err = err
	}
	h.t.Error(err)
	return err
}

func (h *diskHarness) close() {
	if h.store != nil {
		h.store.Close()
		h.witness.Close()
		h.store, h.witness = nil, nil
	}
}

// reopen ends the process's hold on the folder and starts the next one's.
func (h *diskHarness) reopen() {
	h.close()
	var err error
	if h.store, err = diskstore.OpenStore(h.dir); err != nil {
		h.t.Fatal(err)
	}
	if h.witness, err = diskstore.OpenWitness(h.dir); err != nil {
		h.t.Fatal(err)
	}
	h.opens++
}

// factory is the Factory of the disk mode: a new process on the folder.
func (h *diskHarness) factory(_ Object, packDirs []string, f *Fakes) Broker {
	h.reopen()
	packs := map[string]fs.FS{}
	for _, dir := range packDirs {
		packs[dir] = os.DirFS(filepath.Join(vectors, "flux-3-1", dir))
	}
	return diskBroker{stateBroker{rbstate.New(rbstate.Deps{
		Store: diskStore{h, f}, Witness: diskWitness{h, f}, Clock: process{f}, Signer: f.Signer,
		Monotonic: process{f}.monotonic, Boundary: vectorBoundary(f), Packs: packs, Transport: transport{f},
	})}, h}
}

// diskBroker is the core on the disk. A crash or a restart is a new
// process, which opens the folder again.
type diskBroker struct {
	stateBroker
	h *diskHarness
}

func (b diskBroker) Crash() {
	b.stateBroker.Crash()
	b.h.reopen()
}

func (b diskBroker) Restart() Reply {
	b.h.reopen()
	return b.stateBroker.Restart()
}

// sync writes the harness's domains to the files where they differ from
// what the files hold: the first domains, damage and a restored snapshot.
// It first checks that nothing else changed the files.
func (h *diskHarness) sync(f *Fakes) error {
	if h.disk.store != nil {
		if err := h.check(); err != nil {
			return err
		}
	}
	if w := f.Domains.Witness.Bytes(); !bytes.Equal(w, h.disk.witness) {
		if err := h.saveWitness(w, rbstate.Evidence{}); err != nil {
			return h.fault(fmt.Errorf("disk: write the harness's witness: %w", err))
		}
	}
	if s := f.Domains.Store.Bytes(); !bytes.Equal(s, h.disk.store) {
		if err := h.saveStore(s); err != nil {
			return h.fault(fmt.Errorf("disk: write the harness's store: %w", err))
		}
	}
	return nil
}

// check reads both domains from the files and compares them with what the
// harness last wrote there.
func (h *diskHarness) check() error {
	s, err := h.store.LoadStore()
	if err != nil {
		return h.fault(fmt.Errorf("disk: read the store: %w", err))
	}
	w, err := h.witness.LoadWitness()
	if err != nil {
		return h.fault(fmt.Errorf("disk: read the witness: %w", err))
	}
	if !bytes.Equal(s, h.disk.store) || !bytes.Equal(w, h.disk.witness) {
		return h.fault(errors.New("disk: the files do not hold the domains last written"))
	}
	return nil
}

func (h *diskHarness) saveStore(wire []byte) error {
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

func (h *diskHarness) saveWitness(wire []byte, ev rbstate.Evidence) error {
	if err := h.witness.SaveWitness(wire, ev); err != nil {
		return err
	}
	h.writes++
	back, err := h.witness.LoadWitness()
	if err != nil {
		return err
	}
	if !bytes.Equal(back, wire) {
		return errors.New("the witness does not read back from the files")
	}
	h.disk.witness = back
	return nil
}

// diskStore and diskWitness are the core's domains on the files. A save
// must read back in the harness's closed schema, as in the memory mode.
type diskStore struct {
	h *diskHarness
	f *Fakes
}

func (d diskStore) LoadStore() ([]byte, error) {
	if err := d.h.sync(d.f); err != nil {
		return nil, err
	}
	return d.h.store.LoadStore()
}

func (d diskStore) SaveStore(wire []byte) error {
	s, err := ParseStore(wire)
	if err != nil {
		return err
	}
	if err := d.h.saveStore(wire); err != nil {
		return d.h.fault(fmt.Errorf("disk: save the store: %w", err))
	}
	d.f.Domains.Store = s
	return nil
}

type diskWitness struct {
	h *diskHarness
	f *Fakes
}

func (d diskWitness) LoadWitness() ([]byte, error) {
	if err := d.h.sync(d.f); err != nil {
		return nil, err
	}
	return d.h.witness.LoadWitness()
}

func (d diskWitness) SaveWitness(wire []byte, ev rbstate.Evidence) error {
	if ev.Registration != nil || len(ev.OwnerRecords) != 0 {
		d.f.witnessJudged = true
	}

	if err := judgePrepare(d.f.Domains.Witness.Bytes(), wire, ev); err != nil {
		return err
	}
	w, err := ParseWitness(wire)
	if err != nil {
		return err
	}
	if err := d.h.saveWitness(wire, ev); err != nil {
		return d.h.fault(fmt.Errorf("disk: save the witness: %w", err))
	}
	d.f.Domains.Witness = w
	return nil
}
