package witnessd

import (
	"bytes"
	"encoding/json"
	"errors"

	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/renderbroker/diskstore"
	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbstate"
)

// The three-step write of rbstate leaves a prepare mark, then a commit
// mark; the generation request raises the generation; a reopen reads the
// same witness back and checks the whole chain.
func TestWitnessJournalChain(t *testing.T) {
	dir := newState(t)
	w := openWitness(t, dir)
	s, err := w.Read(0)
	if err != nil || s.Seq != 0 || s.Witness != nil || s.Head != "" {
		t.Fatalf("empty witness: %+v %v", s, err)
	}
	g := genesis()
	if s, err = w.Genesis(0, g.wire(t), fixtureKey.public()); err != nil || s.Seq != 1 || s.Generation != 1 {
		t.Fatalf("genesis: %+v %v", s, err)
	}
	first := summary(0, false)
	ev := registrationEvidence(t, "renv-a", first, "", nil)
	prepared := g.with("renv-a", &rbstate.WitnessEntry{Current: first})
	prepared.last = "2026-12-09T10:00:00Z"
	if s, err = w.Prepare(1, prepared.wire(t), ev); err != nil || s.Seq != 2 {
		t.Fatalf("prepare: %+v %v", s, err)
	}
	committed := prepared.with("renv-a", &rbstate.WitnessEntry{Current: marked(first)})
	if s, err = w.Commit(2, committed.wire(t)); err != nil || s.Seq != 3 {
		t.Fatalf("commit: %+v %v", s, err)
	}
	if s, err = w.NextGeneration(3); err != nil || s.Seq != 4 || s.Generation != 2 {
		t.Fatalf("generation: %+v %v", s, err)
	}
	raisedDoc := committed
	raisedDoc.gen = 2
	head := s.Head
	if s.Digest != digest(raisedDoc.wire(t)) {
		t.Fatal("the generation request did not write the raised document")
	}
	w.Close()

	w = openWitness(t, dir)
	s, err = w.Read(2)
	if err != nil || s.Seq != 4 || s.Head != head || !bytes.Equal(s.Witness, raisedDoc.wire(t)) || s.At == "" {
		t.Fatalf("reopened: %+v %v", s, err)
	}
	equalKinds(t, dir, MarkGenesis, MarkPrepare, MarkCommit, MarkGeneration)
	if info, err := os.Stat(filepath.Join(dir, JournalName)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("journal mode: %v %v", info.Mode(), err)
	}
}

// A change that would rewrite history is refused, with nothing written.
// The witness under test is seeded through the owner's amendment, which the
// rules do not bind.
func TestWitnessRefusesHistory(t *testing.T) {
	base := genesis().with("renv-a", &rbstate.WitnessEntry{Current: summary(3, true), Previous: summary(2, true)}).
		with("renv-r", &rbstate.WitnessEntry{Current: summary(1, true), Quarantine: ptr("STORE_STALE"), Retired: ptr("renv-s")}).
		with("renv-s", &rbstate.WitnessEntry{Quarantine: ptr(rbstate.StoreMissingEnvelope), Current: summary(0, true)}).
		with("renv-q", &rbstate.WitnessEntry{Current: summary(1, true), Quarantine: ptr("STORE_STALE")})
	base.last, base.audit = "2026-12-09T10:00:00Z", 4
	raise := func(d docOf) docOf { d.gen++; return d }
	cases := []struct {
		name string
		next docOf
		want error
	}{
		{"lower generation", func() docOf { d := base; d.gen = 0; return d }(), ErrHistory},
		{"raised generation in a prepare", raise(base), ErrHistory},
		{"clock floor back", func() docOf { d := base; d.last = "2026-12-09T09:59:59Z"; return d }(), ErrHistory},
		{"clock floor dropped", func() docOf { d := base; d.last = ""; return d }(), ErrHistory},
		{"audit back", func() docOf { d := base; d.audit = 3; return d }(), ErrHistory},
		{"envelope removed", func() docOf {
			d := base.with("renv-a", nil)
			delete(d.envelopes, "renv-a")
			return d
		}(), ErrHistory},
		{"retirement lifted", base.with("renv-r", &rbstate.WitnessEntry{Current: summary(1, true), Quarantine: ptr("STORE_STALE")}), ErrHistory},
		{"retirement moved to a new id not witnessed", base.with("renv-r", &rbstate.WitnessEntry{Current: summary(1, true), Quarantine: ptr("STORE_STALE"), Retired: ptr("renv-t")}), ErrHistory},
		{"retirement moved to a witnessed envelope", base.with("renv-r", &rbstate.WitnessEntry{Current: summary(1, true), Quarantine: ptr("STORE_STALE"), Retired: ptr("renv-a")}), ErrHistory},
		{"committed head back", base.with("renv-a", &rbstate.WitnessEntry{Current: summary(2, true)}), ErrHistory},
		{"committed summary dropped", base.with("renv-a", &rbstate.WitnessEntry{Current: summary(4, false)}), ErrHistory},
		{"quarantine lifted outside a release", base.with("renv-q", &rbstate.WitnessEntry{Current: summary(1, true)}), ErrHistory},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir, w := seeded(t, base)
			journal, _ := os.ReadFile(filepath.Join(dir, JournalName))
			_, err := w.Prepare(2, c.next.wire(t), rbstate.Evidence{})
			if !errors.Is(err, c.want) {
				t.Fatalf("prepare: %v, want %v", err, c.want)
			}
			if _, err := w.Commit(2, c.next.wire(t)); err == nil {
				t.Fatal("a commit passed the same change")
			}
			after, _ := os.ReadFile(filepath.Join(dir, JournalName))
			s, err := w.Read(0)
			if err != nil || s.Seq != 2 || !bytes.Equal(s.Witness, base.wire(t)) || !bytes.Equal(journal, after) {
				t.Fatalf("a refused change wrote: %+v %v", s, err)
			}
		})
	}

	// Each change rbstate makes, in the order its writes make them.
	t.Run("allowed", func(t *testing.T) {
		_, w := seeded(t, base)
		step4, step5, step6 := summary(4, false), summary(5, false), summary(6, false)
		proofs := map[int64]rbstate.Evidence{
			2: summaryEvidence(t, "renv-a", summary(3, true).Head, step4),
			4: summaryEvidence(t, "renv-a", step4.Head, step5),
			7: summaryEvidence(t, "renv-a", step5.Head, step6),
		}
		final := summary(6, false)
		proofs[10] = releaseEvidence(t, "renv-a", step5.Head, final)
		succ, fresh := summary(0, true), summary(0, false)
		proofs[12] = registrationEvidence(t, "renv-u", succ, "renv-r", base.envelopes["renv-r"].Current)
		proofs[13] = registrationEvidence(t, "renv-v", fresh, "", nil)
		steps := []struct {
			name string
			kind string
			next docOf
		}{
			{"a write prepares its summary", MarkPrepare,
				base.with("renv-a", &rbstate.WitnessEntry{Current: step4, Previous: summary(3, true)})},
			{"and commits it", MarkCommit,
				base.with("renv-a", &rbstate.WitnessEntry{Current: marked(step4), Previous: summary(3, true)})},
			{"a write crashes after its prepare", MarkPrepare,
				base.with("renv-a", &rbstate.WitnessEntry{Current: step5, Previous: marked(step4)})},
			{"a startup takes its generation", MarkGeneration, docOf{}},
			{"and marks the prepared summary its store holds committed", MarkCommit,
				base.with("renv-a", &rbstate.WitnessEntry{Current: marked(step5), Previous: marked(step4)})},
			{"another write crashes after its prepare", MarkPrepare,
				base.with("renv-a", &rbstate.WitnessEntry{Current: step6, Previous: marked(step5)})},
			{"a startup rolls it back and quarantines a store entry the witness does not hold", MarkPrepare,
				base.with("renv-a", &rbstate.WitnessEntry{Current: marked(step5)}).
					with("renv-n", &rbstate.WitnessEntry{Quarantine: ptr("STORE_UNWITNESSED")})},
			{"a startup quarantines an envelope", MarkPrepare,
				base.with("renv-a", &rbstate.WitnessEntry{Current: marked(step5), Quarantine: ptr("STORE_STALE")}).
					with("renv-n", &rbstate.WitnessEntry{Quarantine: ptr("STORE_UNWITNESSED")})},
			{"a release records its pending release", MarkPrepare,
				base.with("renv-a", &rbstate.WitnessEntry{Current: marked(step5), Quarantine: ptr("STORE_STALE"),
					PendingRelease: pendingOf(t, final)}).
					with("renv-n", &rbstate.WitnessEntry{Quarantine: ptr("STORE_UNWITNESSED")})},
			{"and its final summary, clearing the quarantine", MarkPrepare,
				base.with("renv-a", &rbstate.WitnessEntry{Current: marked(final), Previous: marked(step5)}).
					with("renv-n", &rbstate.WitnessEntry{Quarantine: ptr("STORE_UNWITNESSED")})},
			{"a successor that replaces a stranded one retires both", MarkPrepare,
				base.with("renv-a", &rbstate.WitnessEntry{Current: marked(final), Previous: marked(step5)}).
					with("renv-n", &rbstate.WitnessEntry{Quarantine: ptr("STORE_UNWITNESSED")}).
					with("renv-r", &rbstate.WitnessEntry{Current: summary(1, true), Quarantine: ptr("STORE_STALE"), Retired: ptr("renv-u")}).
					with("renv-s", &rbstate.WitnessEntry{Quarantine: ptr(rbstate.StoreMissingEnvelope), Current: summary(0, true), Retired: ptr("renv-u")}).
					with("renv-u", &rbstate.WitnessEntry{Current: succ})},
			{"a registration prepares a new envelope", MarkPrepare,
				base.with("renv-a", &rbstate.WitnessEntry{Current: marked(final), Previous: marked(step5)}).
					with("renv-n", &rbstate.WitnessEntry{Quarantine: ptr("STORE_UNWITNESSED")}).
					with("renv-r", &rbstate.WitnessEntry{Current: summary(1, true), Quarantine: ptr("STORE_STALE"), Retired: ptr("renv-u")}).
					with("renv-s", &rbstate.WitnessEntry{Quarantine: ptr(rbstate.StoreMissingEnvelope), Current: summary(0, true), Retired: ptr("renv-u")}).
					with("renv-u", &rbstate.WitnessEntry{Current: succ}).
					with("renv-v", &rbstate.WitnessEntry{Current: fresh})},
		}
		seq, gen := int64(2), base.gen
		for _, step := range steps {
			var err error
			step.next.gen = gen
			switch step.kind {
			case MarkPrepare:
				_, err = w.Prepare(seq, step.next.wire(t), proofs[seq])
			case MarkCommit:
				_, err = w.Commit(seq, step.next.wire(t))
			case MarkGeneration:
				_, err = w.NextGeneration(seq)
				gen++
			}
			if err != nil {
				t.Fatalf("%s: %v", step.name, err)
			}
			seq++
		}
	})
}

// The other refusals: a genesis where a document is held or of another
// broker, a change of an empty witness, a stale sequence, bytes that are
// not a document and a commit that changes more than its marks.
func TestWitnessRefusals(t *testing.T) {
	dir := newState(t)
	w := openWitness(t, dir)
	if _, err := w.Prepare(0, genesis().wire(t), rbstate.Evidence{}); !errors.Is(err, ErrBrokerKey) {
		t.Fatalf("prepare on empty: %v", err)
	}
	if _, err := w.NextGeneration(0); !errors.Is(err, ErrEmpty) {
		t.Fatalf("generation on empty: %v", err)
	}
	for _, d := range []docOf{{gen: 2}, {gen: 1, last: "2026-12-09T10:00:00Z"}, {gen: 1, audit: 1},
		genesis().with("renv-a", &rbstate.WitnessEntry{Current: summary(1, true)})} {
		if _, err := w.Genesis(0, d.wire(t), fixtureKey.public()); !errors.Is(err, ErrHistory) {
			t.Fatalf("genesis %+v: %v", d, err)
		}
	}
	if _, err := w.Genesis(0, []byte(`{"generation":1}`), fixtureKey.public()); !errors.Is(err, ErrMalformed) {
		t.Fatalf("not a document: %v", err)
	}
	if _, err := w.Genesis(0, genesis().wire(t), fixtureKey.public()); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Genesis(1, genesis().wire(t), fixtureKey.public()); !errors.Is(err, ErrExists) {
		t.Fatalf("second genesis: %v", err)
	}
	first := summary(0, false)
	ev := registrationEvidence(t, "renv-a", first, "", nil)
	prepared := genesis().with("renv-a", &rbstate.WitnessEntry{Current: first})
	if _, err := w.Prepare(0, prepared.wire(t), rbstate.Evidence{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale sequence: %v", err)
	}
	if _, err := w.Prepare(2, prepared.wire(t), rbstate.Evidence{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("future sequence: %v", err)
	}
	if _, err := w.Prepare(1, prepared.wire(t), ev); err != nil {
		t.Fatal(err)
	}
	more := prepared.with("renv-a", &rbstate.WitnessEntry{Current: marked(first)})
	more.audit = 1
	for _, d := range []docOf{prepared, more,
		prepared.with("renv-a", &rbstate.WitnessEntry{Current: summary(2, true)})} {
		if _, err := w.Commit(2, d.wire(t)); !errors.Is(err, ErrNotCommit) {
			t.Fatalf("commit of %+v: %v", d, err)
		}
	}
	equalKinds(t, dir, MarkGenesis, MarkPrepare)
}

// A write that fails at any of its steps breaks the witness until it is
// opened again; the reopened witness holds either the old document, with an
// abandon mark when the change's mark reached the journal, or the new one.
func TestCrashWitnessWrite(t *testing.T) {
	old := genesis()
	first := summary(0, false)
	ev := registrationEvidence(t, "renv-a", first, "", nil)
	next := old.with("renv-a", &rbstate.WitnessEntry{Current: first})
	for _, c := range []struct {
		point string
		want  docOf
		kinds []string
	}{
		{"journal write", old, []string{MarkGenesis}},
		{"journal sync", old, []string{MarkGenesis, MarkPrepare, MarkAbandon}},
		{"document", old, []string{MarkGenesis, MarkPrepare, MarkAbandon}},
		{"answer", next, []string{MarkGenesis, MarkPrepare}},
	} {
		t.Run(c.point, func(t *testing.T) {
			dir := newState(t)
			w := openWitness(t, dir)
			if _, err := w.Genesis(0, old.wire(t), fixtureKey.public()); err != nil {
				t.Fatal(err)
			}
			w.step = func(p string) error {
				if p == c.point {
					return errors.New("injected crash")
				}
				return nil
			}
			if _, err := w.Prepare(1, next.wire(t), ev); !errors.Is(err, ErrBroken) {
				t.Fatalf("prepare: %v", err)
			}
			if _, err := w.Read(0); !errors.Is(err, ErrBroken) {
				t.Fatalf("read after a failed write: %v", err)
			}
			w.Close()
			w = openWitness(t, dir)
			s, err := w.Read(0)
			if err != nil || !bytes.Equal(s.Witness, c.want.wire(t)) {
				t.Fatalf("reopened: %+v %v", s, err)
			}
			equalKinds(t, dir, c.kinds...)
			// The witness serves on: the next change follows the last mark.
			second := summary(0, false)
			more := registrationEvidence(t, "renv-b", second, "", nil)
			if _, err := w.Prepare(s.Seq, c.want.with("renv-b", &rbstate.WitnessEntry{Current: second}).wire(t), more); err != nil {
				t.Fatal(err)
			}
		})
	}

	t.Run("genesis", func(t *testing.T) {
		dir := newState(t)
		w := openWitness(t, dir)
		w.step = func(p string) error {
			if p == "document" {
				return errors.New("injected crash")
			}
			return nil
		}
		if _, err := w.Genesis(0, old.wire(t), fixtureKey.public()); !errors.Is(err, ErrBroken) {
			t.Fatal(err)
		}
		w.Close()
		w = openWitness(t, dir)
		s, err := w.Read(0)
		if err != nil || s.Witness != nil || s.Seq != 2 {
			t.Fatalf("reopened: %+v %v", s, err)
		}
		if _, err := w.Genesis(2, old.wire(t), fixtureKey.public()); err != nil {
			t.Fatal(err)
		}
		equalKinds(t, dir, MarkGenesis, MarkAbandon, MarkGenesis)
	})
}

// A last line cut short by a crash is dropped at the next open: its change
// never reached the document.
func TestCrashTornJournalLine(t *testing.T) {
	dir := newState(t)
	w := openWitness(t, dir)
	if _, err := w.Genesis(0, genesis().wire(t), fixtureKey.public()); err != nil {
		t.Fatal(err)
	}
	w.Close()
	path := filepath.Join(dir, JournalName)
	whole, _ := os.ReadFile(path)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"format":"render-witness-journal/1","gene`)
	f.Close()
	w = openWitness(t, dir)
	if s, err := w.Read(0); err != nil || s.Seq != 1 {
		t.Fatalf("reopened: %+v %v", s, err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, whole) {
		t.Fatalf("the cut line stayed: %q", got)
	}
}

// A journal or document that does not hold together is never served.
func TestWitnessDamaged(t *testing.T) {
	build := func(t *testing.T) (string, string) {
		dir := newState(t)
		w := openWitness(t, dir)
		if _, err := w.Genesis(0, genesis().wire(t), fixtureKey.public()); err != nil {
			t.Fatal(err)
		}
		snap := filepath.Join(t.TempDir(), "snap")
		copyTree(t, dir, snap)
		first := summary(0, false)
		ev := registrationEvidence(t, "renv-a", first, "", nil)
		next := genesis().with("renv-a", &rbstate.WitnessEntry{Current: first})
		if _, err := w.Prepare(1, next.wire(t), ev); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Commit(2, next.with("renv-a", &rbstate.WitnessEntry{Current: marked(first)}).wire(t)); err != nil {
			t.Fatal(err)
		}
		w.Close()
		return dir, snap
	}
	cases := map[string]func(t *testing.T, dir, snap string){
		"document restored alone": func(t *testing.T, dir, snap string) {
			replaceTree(t, filepath.Join(snap, "witness"), filepath.Join(dir, "witness"))
		},
		"journal restored alone": func(t *testing.T, dir, snap string) {
			os.Remove(filepath.Join(dir, JournalName))
			data, _ := os.ReadFile(filepath.Join(snap, JournalName))
			os.WriteFile(filepath.Join(dir, JournalName), data, 0o600)
		},
		"journal removed": func(t *testing.T, dir, snap string) {
			os.Remove(filepath.Join(dir, JournalName))
		},
		"mark changed": func(t *testing.T, dir, snap string) {
			// The mark after it names the hash of the mark as written.
			path := filepath.Join(dir, JournalName)
			data, _ := os.ReadFile(path)
			os.WriteFile(path, bytes.Replace(data, []byte(`"kind":"prepare"`), []byte(`"kind":"amend"`), 1), 0o600)
		},
		"mark dropped": func(t *testing.T, dir, snap string) {
			path := filepath.Join(dir, JournalName)
			data, _ := os.ReadFile(path)
			lines := strings.SplitAfter(string(data), "\n")
			os.WriteFile(path, []byte(lines[0]+lines[2]), 0o600)
		},
		"journal open to others": func(t *testing.T, dir, snap string) {
			os.Chmod(filepath.Join(dir, JournalName), 0o644)
		},
	}
	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			dir, snap := build(t)
			damage(t, dir, snap)
			if w, err := Open(dir); err == nil {
				w.Close()
				t.Fatal("a damaged witness opened")
			} else if !errors.Is(err, ErrDamaged) && !errors.Is(err, ErrNotPrivate) {
				t.Fatalf("open: %v", err)
			}
		})
	}
}

// Amend is the owner's offline replacement: refused while the witness is
// open, recorded as a mark, and never lowers the generation.
func TestWitnessAmend(t *testing.T) {
	dir := newState(t)
	w := openWitness(t, dir)
	first := summary(0, false)
	ev := registrationEvidence(t, "renv-a", first, "", nil)
	g := genesis().with("renv-a", &rbstate.WitnessEntry{Current: first})
	if _, err := w.Genesis(0, genesis().wire(t), fixtureKey.public()); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Prepare(1, g.wire(t), ev); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Commit(2, g.with("renv-a", &rbstate.WitnessEntry{Current: marked(first)}).wire(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.NextGeneration(3); err != nil {
		t.Fatal(err)
	}
	if err := Amend(dir, genesis().wire(t)); !errors.Is(err, diskstore.ErrLocked) {
		t.Fatalf("amend while open: %v", err)
	}
	w.Close()
	if err := Amend(dir, genesis().wire(t)); !errors.Is(err, ErrHistory) {
		t.Fatalf("amend to a lower generation: %v", err)
	}
	dropped := genesis()
	dropped.gen = 2
	if err := Amend(dir, dropped.wire(t)); err != nil {
		t.Fatal(err)
	}
	w = openWitness(t, dir)
	if s, err := w.Read(0); err != nil || !bytes.Equal(s.Witness, dropped.wire(t)) || s.Seq != 5 {
		t.Fatalf("amended: %+v %v", s, err)
	}
	equalKinds(t, dir, MarkGenesis, MarkPrepare, MarkCommit, MarkGeneration, MarkAmend)
}

// The legacy digest covered the pin but retained no way to recover it.
// Install a journal-matching old document, as left by the old witness.
func TestLegacyWitnessDocumentRequiresRegistration(t *testing.T) {
	current := genesis().with("sample", &rbstate.WitnessEntry{Current: summary(0, true)}).wire(t)
	for _, version := range []string{"version 1", "unversioned without pin"} {
		t.Run(version, func(t *testing.T) {
			obj, err := rbjson.Parse(current)
			if err != nil {
				t.Fatal(err)
			}
			if version == "version 1" {
				obj["version"] = 1
			} else {
				delete(obj, "version")
				entry := obj["envelopes"].(map[string]any)["sample"].(map[string]any)
				delete(entry, "owner_pin")
			}
			raw, err := json.Marshal(obj)
			if err != nil {
				t.Fatal(err)
			}
			legacy, err := rbjson.Canonicalize(raw)
			if err != nil {
				t.Fatal(err)
			}
			requireLegacyOpenFailure(t, legacy)
		})
	}
}

func requireLegacyOpenFailure(t *testing.T, legacy []byte) {
	t.Helper()
	dir := newState(t)
	w := openWitness(t, dir)
	if _, err := w.Genesis(0, genesis().wire(t), fixtureKey.public()); err != nil {
		t.Fatal(err)
	}
	if _, err := w.write(w.journal.next(MarkPrepare, 1, digest(legacy)), legacy, nil); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := Open(dir); !errors.Is(err, ErrDamaged) || !errors.Is(err, ErrMalformed) {
		if got != nil {
			got.Close()
		}
		t.Fatalf("open legacy witness: %v", err)
	}
}
func TestQuarantineEntryRequiresExplicitNullPin(t *testing.T) {
	wire := genesis().with("renv-a", &rbstate.WitnessEntry{Quarantine: ptr("STORE_STALE")}).wire(t)
	for _, tc := range []struct {
		name  string
		pin   string
		valid bool
	}{
		{"absent", "", false},
		{"null", `"owner_pin":null,`, true},
		{"malformed", `"owner_pin":{},`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := bytes.Replace(wire, []byte(`"owner_pin":null,`), []byte(tc.pin), 1)
			_, err := parse(input)
			if tc.valid && err != nil || !tc.valid && !errors.Is(err, ErrMalformed) {
				t.Fatalf("decode: %v", err)
			}
		})
	}
}
