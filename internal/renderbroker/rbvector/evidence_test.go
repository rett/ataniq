package rbvector

import (
	"bytes"
	"encoding/json"
	"maps"
	"testing"

	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbstate"
)

// Two attempts each hold a unit. A settlement of the first must leave the
// second one's reservation alone, even if the broker proposes otherwise.
func TestWitnessSettlementEvidence(t *testing.T) {
	const name = "74i-reconcile-settled-again"
	c := loadCase(t, name, catalog(t)[name])
	checked := 0
	err := RunBroker(c, func(_ Object, dirs []string, f *Fakes) Broker {
		deps := stateDeps(dirs, f)
		base := witnessDomain{f}
		deps.Witness = settlementWitness{base, func(next []byte, ev rbstate.Evidence) {
			for id, prior := range ev.Prior {
				if len(prior) < 2 {
					t.Fatal("the claimed receipt has no chain to the witnessed head")
				}
				require := func(proposal []byte, proof rbstate.Evidence, want rbrecord.Code) {
					err := judgePrepare(f.Domains.Witness.Bytes(), proposal, proof)
					if got, refused := rbstate.WitnessRefusalCode(err); !refused || got != want {
						t.Fatalf("witness answered %v, want %s", err, want)
					}
				}
				short := ev
				short.Prior = map[string][]json.RawMessage{id: prior[1:]}
				require(next, short, rbrecord.StoreStale)
				candidate, err := rbstate.ParseWitness(next)
				if err != nil {
					t.Fatal(err)
				}
				sum := candidate.Envelopes[id].Current
				if sum.Counters.ReservedOpen > 0 {
					sum.Counters.ReservedOpen--
					forged, err := candidate.Encode()
					if err != nil {
						t.Fatal(err)
					}
					require(forged, ev, rbrecord.OwnerSignature)
					checked++
				}
			}
		}}
		return stateBroker{rbstate.New(deps)}
	})
	if err != nil || checked != 1 {
		t.Fatalf("checked %d attempts to free the other reservation: %v", checked, err)
	}
}

type settlementWitness struct {
	witnessDomain
	check func([]byte, rbstate.Evidence)
}

func (w settlementWitness) SaveWitness(next []byte, ev rbstate.Evidence) error {
	w.check(next, ev)
	return w.witnessDomain.SaveWitness(next, ev)
}

func TestVectorWitnessEvidence(t *testing.T) {
	for name, path := range catalog(t) {
		c := loadCase(t, name, path)
		if c.Side != "broker" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			err := RunBroker(c, func(_ Object, dirs []string, f *Fakes) Broker {
				deps := stateDeps(dirs, f)
				r := &evidenceRecorder{t: t, storeDomain: storeDomain{f}, witnessDomain: witnessDomain{f}}
				boundary := vectorBoundary(f)
				boundary.CheckpointFunc = r.Checkpoint
				deps.Store, deps.Witness, deps.Boundary = r, r, boundary
				return stateBroker{rbstate.New(deps)}
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

type evidenceRecorder struct {
	storeDomain
	witnessDomain
	t            *testing.T
	ev           rbstate.Evidence
	spans        map[string][2]int64 // exclusive old sequence, inclusive new sequence
	afterPrepare bool
}

// For a crash after prepare, inspect the candidate store bytes at the
// entrance to SaveStore, then deliver the crash before saving any of them.
func (r *evidenceRecorder) Checkpoint(point string) {
	if point == rbstate.AfterPrepare {
		r.afterPrepare = true
		return
	}
	r.storeDomain.f.Transport.Checkpoint(point)
}

// witnessHead reads the head proposed by the document, including a release's
// final summary while its current summary is still frozen.
func witnessHead(entry Object) Object {
	summary, _ := entry["current"].(Object)
	if pending, ok := entry["pending_release"].(Object); ok {
		final, _ := pending["final"].(Object)
		if planned, ok := final["summary"].(Object); ok {
			summary = planned
		}
	}
	head, _ := summary["head"].(Object)
	return head
}

func (r *evidenceRecorder) SaveWitness(wire []byte, ev rbstate.Evidence) error {
	r.t.Helper()
	before := r.witnessDomain.f.Domains.Witness
	if err := r.witnessDomain.SaveWitness(wire, ev); err != nil {
		return err
	}
	after := r.witnessDomain.f.Domains.Witness
	r.ev, r.spans = ev, make(map[string][2]int64)
	for _, id := range after.EnvelopeIDs() {
		old, _ := before.Entry(id)
		next, _ := after.Entry(id)
		from, _ := witnessHead(old)["sequence"].(int64)
		to, _ := witnessHead(next)["sequence"].(int64)
		if to > from {
			r.spans[id] = [2]int64{from, to}
			if got := int64(len(ev.Receipts[id])); got != to-from {
				r.t.Fatalf("%s: head %d to %d, got %d receipts", id, from, to, got)
			}
		}
	}
	if len(ev.Receipts) != len(r.spans) || len(r.spans) == 0 && len(ev.OwnerRecords) != 0 {
		r.t.Fatalf("head changes %v, got evidence for %d envelopes and %d owner records", r.spans, len(ev.Receipts), len(ev.OwnerRecords))
	}
	return nil
}

func (r *evidenceRecorder) SaveStore(wire []byte) error {
	r.t.Helper()
	if len(r.spans) > 0 {
		s, err := rbstate.ParseStore(wire)
		if err != nil {
			return err
		}
		owners := make(map[string]json.RawMessage)
		for id, span := range r.spans {
			e := s.Envelopes[id]
			if e == nil || int64(len(e.Receipts)) < span[1] {
				r.t.Fatalf("%s: candidate store does not contain receipts through %d", id, span[1])
			}
			for i, raw := range e.Receipts[span[0]:span[1]] {
				if !bytes.Equal(raw, r.ev.Receipts[id][i]) {
					r.t.Fatalf("%s: evidence differs from stored receipt %d", id, span[0]+int64(i)+1)
				}
				var ref struct {
					Digest string `json:"owner_record_sha256"`
				}
				if err := json.Unmarshal(raw, &ref); err != nil {
					return err
				}
				if ref.Digest != "" {
					owner := e.OwnerRecords[ref.Digest]
					if len(owner) == 0 {
						r.t.Fatalf("%s: missing stored owner record %s", id, ref.Digest)
					}
					owners[ref.Digest] = owner
				}
			}
		}
		if !maps.EqualFunc(owners, r.ev.OwnerRecords, func(a, b json.RawMessage) bool { return bytes.Equal(a, b) }) {
			r.t.Fatal("owner evidence differs from the owner records named by the stored receipts")
		}
	}
	if r.afterPrepare {
		r.afterPrepare = false
		r.storeDomain.f.Transport.Checkpoint(rbstate.AfterPrepare)
	}
	return r.storeDomain.SaveStore(wire)
}
