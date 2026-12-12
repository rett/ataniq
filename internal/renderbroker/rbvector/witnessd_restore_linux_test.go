package rbvector

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbstate"
	"ataniq/internal/renderbroker/witnessd"
)

// The restore tests run the core on the broker's store and the witnessd
// server, as the diskwitness mode does, and restore a folder behind the
// processes' backs between them. The broker reads the folders directly: no
// harness writes its own idea of the domains over a restored one. The case
// is 60d's: a qualification (event 0), a registration (1), a launch that
// ends in a receipt (2), and a later launch (4).
const restoreCase = "60d-absent-witness"

type restoreRig struct {
	t     *testing.T
	h     *witnessHarness
	c     *Case
	f     *Fakes
	b     Broker
	core  *rbstate.Broker
	packs map[string]fs.FS
}

func newRestoreRig(t *testing.T) *restoreRig {
	t.Helper()
	files := catalog(t)
	c := loadCase(t, restoreCase, files[restoreCase])
	r := &restoreRig{t: t, h: newWitnessHarness(t), c: c, packs: map[string]fs.FS{}}
	for _, dir := range c.PackDirs {
		r.packs[dir] = os.DirFS(filepath.Join(vectors, "flux-3-1", dir))
	}
	domains, err := NewDomains(c.Config)
	if err != nil {
		t.Fatal(err)
	}
	r.f = &Fakes{Signer: VectorSigner(), Domains: &domains}
	r.f.Clock.now = c.Events[0].Now
	r.h.reopen()
	if err := r.h.store.SaveStore(domains.Store.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := r.h.client.SaveWitness(domains.Witness.Bytes(), genesisEvidence()); err != nil {
		t.Fatal(err)
	}
	r.process()
	return r
}

// process ends the running processes and starts the next ones on the
// folders as they are.
func (r *restoreRig) process() {
	r.h.reopen()
	r.core = rbstate.New(rbstate.Deps{Store: r.h.store, Witness: r.h.client, Clock: process{r.f}, Signer: r.f.Signer,
		Monotonic: process{r.f}.monotonic, Boundary: process{r.f}, Packs: r.packs, Transport: transport{r.f}})
	r.b = stateBroker{r.core}
}

// event runs event i of the case and requires its answer kind.
func (r *restoreRig) event(i int, want string) Reply {
	r.t.Helper()
	e := r.c.Events[i]
	r.f.begin(e)
	reply := dispatch(r.b, e)
	if reply.Answer != want {
		r.t.Fatalf("event %d %s: answer %s %v, want %s", i, e.Kind, reply.Answer, code(reply), want)
	}
	return reply
}

// restart starts a process up at the time of event 3, the case's restart.
func (r *restoreRig) restart() Reply {
	r.process()
	r.f.begin(r.c.Events[3])
	return r.b.Restart()
}

func code(r Reply) string {
	if r.Code == nil {
		return ""
	}
	return *r.Code
}

// snapshot copies a folder, as a backup would.
func (r *restoreRig) snapshot(dir string) string {
	r.t.Helper()
	r.h.close()
	snap := filepath.Join(r.t.TempDir(), "snap")
	copyFolder(r.t, dir, snap)
	return snap
}

// restore puts the snapshot back in dir's place.
func (r *restoreRig) restore(snap, dir string) {
	r.t.Helper()
	r.h.close()
	if err := os.RemoveAll(dir); err != nil {
		r.t.Fatal(err)
	}
	copyFolder(r.t, snap, dir)
}

// frozen requires that the startup did not repair in silence: the broker is
// down, or it answered QUARANTINED and refuses the next launch.
func (r *restoreRig) frozen(reply Reply) {
	r.t.Helper()
	switch {
	case reply.Answer == "error" && code(reply) == string(rbrecord.BrokerDown):
		if !r.core.Down() {
			r.t.Fatal("BROKER_DOWN from a broker that serves")
		}
		r.event(4, "error")
	case reply.Answer == "recovered" && code(reply) == string(rbrecord.Quarantined):
		if got := r.event(4, "error"); code(got) != string(rbrecord.Quarantined) {
			r.t.Fatalf("launch after the restore: %s", code(got))
		}
	default:
		r.t.Fatalf("startup after the restore: %s %s", reply.Answer, code(reply))
	}
}

// A store restored alone to a copy older than the witness is never taken
// as current: the startup quarantines its envelope.
func TestRestoreWitnessdStoreOnly(t *testing.T) {
	r := newRestoreRig(t)
	r.event(0, "qualified")
	r.event(1, "ack")
	store := filepath.Join(r.h.brokerDir, "store")
	snap := r.snapshot(store)
	r.process()
	r.event(2, "receipt")
	r.restore(snap, store)
	reply := r.restart()
	if code(reply) != string(rbrecord.Quarantined) {
		t.Fatalf("startup on a restored store: %s %s", reply.Answer, code(reply))
	}
	r.frozen(reply)
}

// A witness restored alone is behind the broker's anchor: the broker stays
// down. Without the anchor too, the startup checks still find the store
// ahead of the witness and quarantine the envelope.
func TestRestoreWitnessdWitnessOnly(t *testing.T) {
	for _, anchorLost := range []bool{false, true} {
		name := "anchored"
		if anchorLost {
			name = "anchor lost"
		}
		t.Run(name, func(t *testing.T) {
			r := newRestoreRig(t)
			r.event(0, "qualified")
			r.event(1, "ack")
			snap := r.snapshot(r.h.witnessDir)
			r.process()
			r.event(2, "receipt")
			r.restore(snap, r.h.witnessDir)
			if anchorLost {
				if err := os.Remove(filepath.Join(r.h.brokerDir, witnessd.AnchorName)); err != nil {
					t.Fatal(err)
				}
			}
			reply := r.restart()
			want := string(rbrecord.BrokerDown)
			if anchorLost {
				want = string(rbrecord.Quarantined)
			}
			if code(reply) != want {
				t.Fatalf("startup on a restored witness: %s %s, want %s", reply.Answer, code(reply), want)
			}
			r.frozen(reply)
		})
	}
}

// A witness restored across a startup alone, with no envelope changed,
// would hand out its generation again: the anchor keeps the broker down.
func TestRestoreWitnessdGeneration(t *testing.T) {
	r := newRestoreRig(t)
	r.event(0, "qualified")
	r.event(1, "ack")
	snap := r.snapshot(r.h.witnessDir)
	if reply := r.restart(); reply.Answer != "recovered" || code(reply) != "" {
		t.Fatalf("startup: %s %s", reply.Answer, code(reply))
	}
	generation := r.core.Generation()
	r.restore(snap, r.h.witnessDir)
	reply := r.restart()
	if code(reply) != string(rbrecord.BrokerDown) || r.core.Generation() == generation {
		t.Fatalf("startup on a witness restored behind generation %d: %s %s, generation %d", generation,
			reply.Answer, code(reply), r.core.Generation())
	}
	r.frozen(reply)
}

// The local witness alone accepts matching snapshots of both folders.
// TestRemoteAnchorRestoresAndEnrollment in cmd/ataniq-render checks that
// startup refuses the restore when the authority holds a later mark.
func TestRestoreBothFoldersWithLocalWitnessAlone(t *testing.T) {
	r := newRestoreRig(t)
	r.event(0, "qualified")
	r.event(1, "ack")
	brokerSnap := r.snapshot(r.h.brokerDir)
	witnessSnap := r.snapshot(r.h.witnessDir)
	r.process()
	r.event(2, "receipt")
	r.restore(brokerSnap, r.h.brokerDir)
	r.restore(witnessSnap, r.h.witnessDir)
	if reply := r.restart(); reply.Answer != "recovered" || code(reply) != "" {
		t.Fatalf("local witness startup on matching restored folders: %s %s", reply.Answer, code(reply))
	}
}

// A broker that crashes at either boundary of its three-step write, with
// the witness in witnessd: after the witness prepared (the store never
// committed) or after the store committed (the witness never marked it).
// The journal keeps the prepare mark with no commit after it, and the next
// startup decides from the folders: it rolls the prepared summary back or
// marks it committed, and leaves no summary prepared.
func TestCrashWitnessdBoundaries(t *testing.T) {
	for _, point := range []string{rbstate.AfterPrepare, rbstate.AfterStore} {
		t.Run(point, func(t *testing.T) {
			r := newRestoreRig(t)
			r.event(0, "qualified")
			r.event(1, "ack")
			e := r.c.Events[2]
			r.f.begin(e)
			r.f.Transport.releaseCrash = point
			if reply := dispatch(r.b, e); reply.Answer != "crash" {
				t.Fatalf("launch: %s %s", reply.Answer, code(reply))
			}
			kinds := journalKinds(t, r.h.witnessDir)
			if kinds[len(kinds)-1] != witnessd.MarkPrepare {
				t.Fatalf("journal after the crash: %v", kinds)
			}
			if reply := r.restart(); reply.Answer != "recovered" || code(reply) != "" || r.core.Down() {
				t.Fatalf("startup after the crash: %s %s", reply.Answer, code(reply))
			}
			if after := journalKinds(t, r.h.witnessDir); after[len(kinds)] != witnessd.MarkGeneration {
				t.Fatalf("journal after the startup: %v", after)
			}
			ww, err := r.h.client.LoadWitness()
			if err != nil {
				t.Fatal(err)
			}
			w, err := rbstate.ParseWitness(ww)
			if err != nil {
				t.Fatal(err)
			}
			sw, err := r.h.store.LoadStore()
			if err != nil {
				t.Fatal(err)
			}
			s, err := rbstate.ParseStore(sw)
			if err != nil {
				t.Fatal(err)
			}
			for id, we := range w.Envelopes {
				if we.Current == nil || !we.Current.Committed || we.Quarantine != nil {
					t.Fatalf("envelope %s after the startup: %+v", id, we)
				}
				attempts := len(s.Envelopes[id].Attempts)
				if (point == rbstate.AfterPrepare) != (attempts == 0) {
					t.Fatalf("envelope %s holds %d attempts after a crash %s", id, attempts, point)
				}
			}
		})
	}
}

// copyFolder copies the folder src to dst, keeping modes.
func copyFolder(t *testing.T, src, dst string) {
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
