package rbstate

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
)

// The qualification and operator tests sign their own owner records with
// test keys, so a test can pin any key and build any record.

const vectorPacks = "../testdata/render-broker/vectors/flux-3-1"

// owner is a test owner key and the pin that names it.
type owner struct {
	key ed25519.PrivateKey
	pin rbsig.OwnerPin
}

func newOwner(t *testing.T, seed byte) owner {
	t.Helper()
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
	id, err := rbsig.KeyID(key.Public().(ed25519.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	return owner{key, rbsig.OwnerPin{Principal: "owner@test.invalid", KeyID: id}}
}

func sshString(b, data []byte) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(data)))
	return append(b, data...)
}

// sign returns the record's wire bytes with an SSHSIG in namespace, over
// its preimage hashed with hash ("sha512" or "sha256"), as ssh-keygen -Y
// sign makes it.
func (o owner) sign(t *testing.T, record map[string]any, namespace, hash string) []byte {
	t.Helper()
	delete(record, "signature")
	wire, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	message, err := rbjson.RecordBytes(wire)
	if err != nil {
		t.Fatal(err)
	}
	var digest []byte
	if hash == "sha256" {
		sum := sha256.Sum256(message)
		digest = sum[:]
	} else {
		sum := sha512.Sum512(message)
		digest = sum[:]
	}
	signed := sshString(sshString(sshString(sshString([]byte("SSHSIG"), []byte(namespace)), nil), []byte(hash)), digest)
	public := sshString(sshString(nil, []byte("ssh-ed25519")), o.key.Public().(ed25519.PublicKey))
	sig := sshString(sshString(nil, []byte("ssh-ed25519")), ed25519.Sign(o.key, signed))
	blob := sshString(sshString(sshString(sshString(sshString(
		[]byte("SSHSIG\x00\x00\x00\x01"), public), []byte(namespace)), nil), []byte(hash)), sig)
	record["signature"] = map[string]any{
		"alg": "sshsig", "namespace": namespace, "principal": o.pin.Principal, "key_id": o.pin.KeyID,
		"value": "-----BEGIN SSH SIGNATURE-----\n" + base64.StdEncoding.EncodeToString(blob) + "\n-----END SSH SIGNATURE-----\n",
	}
	if wire, err = json.Marshal(record); err != nil {
		t.Fatal(err)
	}
	return wire
}

// qualification is an unsigned render-qualify/1 record for pack and digest
// that lies within the fixture pack.
func qualification(pack, digest string) map[string]any {
	return map[string]any{
		"format": "render-qualify/1",
		"pack":   map[string]any{"name": pack, "sha256": digest},
		"model":  "flux-3.1-quality",
		"origins": map[string]any{"submit": []any{"api.bfl.ai"}, "poll": []any{"api-eu.test.invalid", "api.bfl.ai"},
			"download": []any{"download-2.test.invalid"}},
		"terms": map[string]any{"url": "https://terms.test.invalid", "plan_tier": "prepaid-credits", "declared_on": "2026-12-08"},
		"facts": []any{"model-id", "request-schema", "billing-rule", "references-billing", "tiers", "response-mapping",
			"zero-charge-outcomes", "recovery-non-billable", "origins"},
		"evidence": []any{map[string]any{"kind": "trial-receipt", "reference": "FIXTURE trial 1",
			"sha256": "sha256:" + strings.Repeat("ab", 32), "dated": "2026-12-08"}},
		"issued_at": "2026-12-08T08:00:00Z",
	}
}

// policyEnv is a broker over the fixture packs: flux-3-1 (supported),
// flux-3-1-next (unsupported) and flux-3-1-alt (a supported copy of the
// fixture under another name), with every pack installed and K1 pinned.
type policyEnv struct {
	m                *memory
	b                *Broker
	k1, k2           owner
	fixture, next    string // pack digests
	alt              string
	config           Config
	packs            map[string]fs.FS
	fixtureGenerator []byte
}

func newPolicyEnv(t *testing.T) *policyEnv {
	t.Helper()
	generator, err := os.ReadFile(filepath.Join(vectorPacks, "pack-fixture", "generator.json"))
	if err != nil {
		t.Fatal(err)
	}
	alt := bytes.Replace(generator, []byte(`"name": "flux-3-1",`), []byte(`"name": "flux-3-1-alt",`), 1)
	if bytes.Equal(alt, generator) {
		t.Fatal("fixture generator.json: no name to replace")
	}
	e := &policyEnv{k1: newOwner(t, 1), k2: newOwner(t, 2), fixtureGenerator: generator, packs: map[string]fs.FS{
		"pack-fixture":     os.DirFS(filepath.Join(vectorPacks, "pack-fixture")),
		"pack-unsupported": os.DirFS(filepath.Join(vectorPacks, "pack-unsupported")),
		"pack-alt":         fstest.MapFS{"generator.json": {Data: alt, Mode: 0o644}},
	}}
	e.fixture = e.digest(t, "pack-fixture")
	e.next = e.digest(t, "pack-unsupported")
	e.alt = e.digest(t, "pack-alt")
	e.config = testConfig()
	e.config.OwnerPin = e.k1.pin
	e.config.InstalledPacks = map[string]string{"flux-3-1": e.fixture, "flux-3-1-next": e.next, "flux-3-1-alt": e.alt}
	s, w, err := NewDomains(e.config)
	if err != nil {
		t.Fatal(err)
	}
	e.m = &memory{now: "2026-12-09T10:00:00Z"}
	e.m.transport = &scripted{m: e.m}
	e.m.set(t, s, w)
	e.b = e.restart(t)
	return e
}

func (e *policyEnv) digest(t *testing.T, dir string) string {
	t.Helper()
	d, err := ManifestDigest(dir, e.packs[dir])
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// restart starts a new process on the domains as they are.
func (e *policyEnv) restart(t *testing.T) *Broker {
	t.Helper()
	deps := e.m.deps()
	deps.Packs = e.packs
	return New(deps)
}

// record signs the fixture-pack qualification, changed by edit.
func (e *policyEnv) record(t *testing.T, o owner, edit func(map[string]any)) []byte {
	t.Helper()
	r := qualification("flux-3-1", e.fixture)
	if edit != nil {
		edit(r)
	}
	return o.sign(t, r, "render-qualify", "sha512")
}

func (e *policyEnv) domains() []byte { return bytes.Join([][]byte{e.m.store, e.m.witness}, []byte{0}) }

func (e *policyEnv) tick(now string) { e.m.now = now }

func recordDigest(t *testing.T, wire []byte) string {
	t.Helper()
	d, err := rbjson.RecordDigest(wire)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func canonicalWire(t *testing.T, wire []byte) []byte {
	t.Helper()
	c, err := rbjson.Canonicalize(wire)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func want(t *testing.T, a Answer, kind string, c rbrecord.Code) {
	t.Helper()
	if a.Kind != kind || code(a) != c {
		t.Fatalf("answer %s %q (%v), want %s %q", a.Kind, code(a), a.Err, kind, c)
	}
	if a.Receipts == nil || a.Returned == nil || len(a.Receipts)+len(a.Returned) > 0 {
		t.Fatalf("answer %s carries receipts", a.Kind)
	}
}

// refusedUnchanged requires an unsigned refusal with code that leaves both
// domains byte-identical.
func (e *policyEnv) refusedUnchanged(t *testing.T, c rbrecord.Code, op func() Answer) {
	t.Helper()
	before := e.domains()
	want(t, op(), "error", c)
	if !bytes.Equal(before, e.domains()) {
		t.Fatalf("refused %s, but the domains changed", c)
	}
}

// qualifications are the store's and the witness's stored records.
func (e *policyEnv) qualifications(t *testing.T) (store, witness map[string]json.RawMessage) {
	t.Helper()
	s, w := e.m.docs(t)
	return s.Qualifications, w.Policy.Qualifications
}

func (e *policyEnv) agrees(t *testing.T) bool {
	t.Helper()
	s, w := e.m.docs(t)
	return PolicyAgrees(s, w)
}

// stale restores the store to an earlier copy and restarts: the policy
// disagrees and the startup defers its per-envelope checks.
func (e *policyEnv) stale(t *testing.T, store []byte) {
	t.Helper()
	e.m.store = bytes.Clone(store)
	e.b = e.restart(t)
	a := e.b.Restart()
	if a.Kind != "recovered" || code(a) != rbrecord.StoreStale || !e.b.Deferred() {
		t.Fatalf("restart on a restored store: %+v", a)
	}
}

func TestQualify(t *testing.T) {
	t.Run("pack digests", func(t *testing.T) {
		e := newPolicyEnv(t)
		// The vectors install the fixture packs under these digests.
		if e.fixture != "sha256:956a59c4c5634bbfae86637966da7872f9a87f703a8132563e58a37c0e121326" ||
			e.next != "sha256:a5a0c59ba8ed4572040bf98e018254b0505fd43cb7a79c0134d4c8da27a4efa0" {
			t.Fatalf("fixture digests %s %s", e.fixture, e.next)
		}
		for name, fsys := range map[string]fs.FS{
			"link":    fstest.MapFS{"generator.json": {Data: e.fixtureGenerator}, "l": {Mode: fs.ModeSymlink}},
			"special": fstest.MapFS{"generator.json": {Data: e.fixtureGenerator}, "p": {Mode: fs.ModeNamedPipe}},
			"empty":   fstest.MapFS{"d": {Mode: fs.ModeDir}},
		} {
			if d, err := ManifestDigest("pack", fsys); err == nil {
				t.Errorf("%s: digest %s", name, d)
			}
		}
	})

	t.Run("stores and witnesses", func(t *testing.T) {
		e := newPolicyEnv(t)
		wire := e.record(t, e.k1, nil)
		e.tick("2026-12-09T10:01:00Z")
		want(t, e.b.Qualify(wire), "qualified", "")
		store, witness := e.qualifications(t)
		digest := recordDigest(t, wire)
		if len(store) != 1 || !bytes.Equal(store[digest], canonicalWire(t, wire)) || !e.agrees(t) || len(witness) != 1 {
			t.Fatalf("stored %v, witnessed %v", slices.Sorted(maps.Keys(store)), slices.Sorted(maps.Keys(witness)))
		}
		if _, w := e.m.docs(t); w.LastTime == nil || *w.LastTime != e.m.now {
			t.Fatal("the qualification did not raise the clock floor")
		}
		// Storing it again is idempotent.
		e.tick("2026-12-09T10:02:00Z")
		want(t, e.b.Qualify(wire), "qualified", "")
		if again, _ := e.qualifications(t); len(again) != 1 || !bytes.Equal(again[digest], store[digest]) {
			t.Fatal("storing a record again changed the stored records")
		}
	})

	t.Run("refusal order", func(t *testing.T) {
		e := newPolicyEnv(t)
		e.tick("2026-12-09T10:05:00Z")
		want(t, e.b.Qualify(e.record(t, e.k1, nil)), "qualified", "")
		sign := func(o owner, namespace string, edit func(map[string]any)) []byte {
			r := qualification("flux-3-1", e.fixture)
			if edit != nil {
				edit(r)
			}
			return o.sign(t, r, namespace, "sha512")
		}
		set := func(k string, v any) func(map[string]any) { return func(r map[string]any) { r[k] = v } }
		origins := func(k string, v ...any) func(map[string]any) {
			return func(r map[string]any) { r["origins"].(map[string]any)[k] = v }
		}
		pack := func(name, digest string) func(map[string]any) {
			return set("pack", map[string]any{"name": name, "sha256": digest})
		}
		resign := func(wire []byte, edit func(sig map[string]any)) []byte {
			o, err := rbjson.Parse(wire)
			if err != nil {
				t.Fatal(err)
			}
			edit(o["signature"].(map[string]any))
			out, _ := json.Marshal(o)
			return out
		}
		good := e.record(t, e.k1, nil)
		for _, c := range []struct {
			name   string
			record []byte
			code   rbrecord.Code
		}{
			{"no record", nil, rbrecord.Malformed},
			{"not JSON", []byte("{"), rbrecord.Malformed},
			{"another format", sign(e.k1, "render-qualify", set("format", "render-release/1")), rbrecord.Malformed},
			{"unknown member", sign(e.k1, "render-qualify", set("extra", true)), rbrecord.Malformed},
			{"unknown fact", sign(e.k1, "render-qualify", set("facts", []any{"price"})), rbrecord.Malformed},
			{"no evidence", sign(e.k1, "render-qualify", set("evidence", []any{})), rbrecord.Malformed},
			{"unsigned", func() []byte { r := qualification("flux-3-1", e.fixture); w, _ := json.Marshal(r); return w }(), rbrecord.Malformed},
			{"alg", resign(good, func(s map[string]any) { s["alg"] = "ed25519" }), rbrecord.OwnerSignature},
			{"namespace", sign(e.k1, "render-envelope", nil), rbrecord.OwnerNamespace},
			{"principal", resign(good, func(s map[string]any) { s["principal"] = "other@test.invalid" }), rbrecord.OwnerPrincipal},
			{"key", e.record(t, e.k2, nil), rbrecord.OwnerKey},
			{"forged value", resign(good, func(s map[string]any) {
				// A byte of the signature itself, near the armour's end.
				v := s["value"].(string)
				i := len(v) - len("\n-----END SSH SIGNATURE-----\n") - 12
				flip := "A"
				if v[i] == 'A' {
					flip = "B"
				}
				s["value"] = v[:i] + flip + v[i+1:]
			}), rbrecord.OwnerSignature},
			{"changed after signing", func() []byte {
				o, _ := rbjson.Parse(good)
				o["model"] = "flux-3.1-other"
				w, _ := json.Marshal(o)
				return w
			}(), rbrecord.OwnerSignature},
			// The owner checks come before the pack checks.
			{"key before pack", e.record(t, e.k2, pack("flux-unknown", e.fixture)), rbrecord.OwnerKey},
			{"pack name not installed", e.record(t, e.k1, pack("flux-unknown", e.fixture)), rbrecord.PackNotInstalled},
			{"pack digest not installed", e.record(t, e.k1, pack("flux-3-1", e.next)), rbrecord.PackNotInstalled},
			// Installation comes before support.
			{"unsupported, other name", e.record(t, e.k1, pack("flux-3-1-alt", e.next)), rbrecord.PackNotInstalled},
			{"unsupported", e.record(t, e.k1, pack("flux-3-1-next", e.next)), rbrecord.PackUnsupported},
			// Support comes before the pack's model and origins.
			{"unsupported before model", e.record(t, e.k1, func(r map[string]any) {
				pack("flux-3-1-next", e.next)(r)
				r["model"] = "flux-unknown"
			}), rbrecord.PackUnsupported},
			{"model", e.record(t, e.k1, set("model", "flux-unknown")), rbrecord.QualificationExceedsPack},
			{"submit origin", e.record(t, e.k1, origins("submit", "api.bfl.ai", "elsewhere.test.invalid")), rbrecord.QualificationExceedsPack},
			{"poll origin", e.record(t, e.k1, origins("poll", "download-1.test.invalid")), rbrecord.QualificationExceedsPack},
			{"download origin", e.record(t, e.k1, origins("download", "api.bfl.ai")), rbrecord.QualificationExceedsPack},
		} {
			t.Run(c.name, func(t *testing.T) {
				e.refusedUnchanged(t, c.code, func() Answer { return e.b.Qualify(c.record) })
			})
		}

		t.Run("pack installed without its directory", func(t *testing.T) {
			alt := e.packs["pack-alt"]
			delete(e.packs, "pack-alt")
			defer func() { e.packs["pack-alt"] = alt }()
			e.refusedUnchanged(t, rbrecord.PackNotInstalled, func() Answer {
				return e.b.Qualify(e.record(t, e.k1, pack("flux-3-1-alt", e.alt)))
			})
		})

		// The clock check comes right after the schema, before the owner
		// checks: every path that writes refuses a clock behind the floor.
		t.Run("clock before owner", func(t *testing.T) {
			e.tick("2026-12-09T10:04:59Z")
			defer e.tick("2026-12-09T10:05:00Z")
			e.refusedUnchanged(t, rbrecord.ClockRollback, func() Answer { return e.b.Qualify(sign(e.k1, "render-envelope", nil)) })
			e.refusedUnchanged(t, rbrecord.Malformed, func() Answer { return e.b.Qualify(nil) })
		})

		t.Run("down", func(t *testing.T) {
			e.b.Crash()
			e.refusedUnchanged(t, rbrecord.BrokerDown, func() Answer { return e.b.Qualify(nil) })
		})
	})

	// While the policy disagrees, only the witnessed bytes are accepted, on
	// their bytes and schema alone, and the witnessed policy never changes.
	t.Run("in-set exit", func(t *testing.T) {
		e := newPolicyEnv(t)
		empty := bytes.Clone(e.m.store)
		a := e.record(t, e.k1, nil)
		b := e.record(t, e.k1, func(r map[string]any) { r["terms"].(map[string]any)["plan_tier"] = "second-plan" })
		e.tick("2026-12-09T10:01:00Z")
		want(t, e.b.Qualify(a), "qualified", "")
		want(t, e.b.Qualify(b), "qualified", "")
		_, witnessed := e.qualifications(t)
		_, w := e.m.docs(t)
		policy := w.Policy

		// The restore lost both records, and the pin rotated in the restored
		// configuration, so it would judge both records OWNER_KEY.
		s, err := ParseStore(empty)
		if err != nil {
			t.Fatal(err)
		}
		s.Config.OwnerPin = e.k2.pin
		restored, _ := s.Encode()
		e.tick("2026-12-09T10:02:00Z")
		e.stale(t, restored)

		resigned := e.k1.sign(t, qualification("flux-3-1", e.fixture), "render-qualify", "sha256")
		if recordDigest(t, resigned) != recordDigest(t, a) || bytes.Equal(canonicalWire(t, resigned), canonicalWire(t, a)) {
			t.Fatal("the re-signed record must share the digest and differ in bytes")
		}
		e.tick("2026-12-09T10:03:00Z")
		for name, record := range map[string][]byte{
			"same digest, other signature": resigned,
			"outside the set":              e.record(t, e.k1, func(r map[string]any) { r["issued_at"] = "2026-12-08T09:00:00Z" }),
			"outside the set, new pin":     e.record(t, e.k2, func(r map[string]any) { r["issued_at"] = "2026-12-08T09:00:00Z" }),
			"in the set's digest, new pin": e.record(t, e.k2, nil),
		} {
			t.Run(name, func(t *testing.T) {
				e.refusedUnchanged(t, rbrecord.StoreStale, func() Answer { return e.b.Qualify(record) })
			})
		}
		e.refusedUnchanged(t, rbrecord.Malformed, func() Answer { return e.b.Qualify(append([]byte(" "), a[:len(a)-1]...)) })
		e.tick("2026-12-09T10:00:59Z")
		e.refusedUnchanged(t, rbrecord.ClockRollback, func() Answer { return e.b.Qualify(a) })

		// The exact bytes are accepted although the restored pin would
		// refuse them. The configuration still disagrees, so the policy
		// stays stale, the startup stays deferred and the witnessed policy
		// is unchanged.
		e.tick("2026-12-09T10:04:00Z")
		want(t, e.b.Qualify(a), "qualified", "")
		store, _ := e.qualifications(t)
		if len(store) != 1 || !bytes.Equal(store[recordDigest(t, a)], witnessed[recordDigest(t, a)]) {
			t.Fatalf("store %v after the in-set step", slices.Sorted(maps.Keys(store)))
		}
		_, w = e.m.docs(t)
		if !samePolicy(w.Policy, policy) || *w.LastTime != e.m.now || e.agrees(t) || !e.b.Deferred() {
			t.Fatal("an in-set step must raise the floor, leave the witnessed policy and keep the startup deferred")
		}
		e.refusedUnchanged(t, rbrecord.StoreStale, func() Answer { return e.b.Qualify(e.record(t, e.k2, nil)) })
	})

	t.Run("in-set exit restores agreement", func(t *testing.T) {
		e := newPolicyEnv(t)
		empty := bytes.Clone(e.m.store)
		a := e.record(t, e.k1, nil)
		e.tick("2026-12-09T10:01:00Z")
		want(t, e.b.Qualify(a), "qualified", "")
		e.tick("2026-12-09T10:02:00Z")
		e.stale(t, empty)

		// The step restores agreement: the deferred startup runs in the
		// same operation and finishes, with no envelope to check.
		e.tick("2026-12-09T10:03:00Z")
		want(t, e.b.Qualify(a), "qualified", "")
		if !e.agrees(t) || e.b.Deferred() || e.b.Down() {
			t.Fatalf("agrees %v, deferred %v, down %v", e.agrees(t), e.b.Deferred(), e.b.Down())
		}
		// Agreement again: the ordinary checks judge.
		e.refusedUnchanged(t, rbrecord.OwnerKey, func() Answer { return e.b.Qualify(e.record(t, e.k2, nil)) })
	})

	t.Run("in-set exit runs the deferred startup checks", func(t *testing.T) {
		e := newPolicyEnv(t)
		empty := bytes.Clone(e.m.store)
		a := e.record(t, e.k1, nil)
		e.tick("2026-12-09T10:01:00Z")
		want(t, e.b.Qualify(a), "qualified", "")
		register(t, e.b, "renv-a")
		s, err := ParseStore(empty)
		if err != nil {
			t.Fatal(err)
		}
		s.Envelopes["renv-a"] = testEntry("renv-a")
		restored, _ := s.Encode()
		e.tick("2026-12-09T10:02:00Z")
		e.stale(t, restored)

		// The step restores agreement, and the deferred checks run in the
		// same operation: the test entry's stored envelope is no record, so
		// step 1 freezes it, in the witness and in the store's copy.
		e.tick("2026-12-09T10:03:00Z")
		want(t, e.b.Qualify(a), "qualified", "")
		if e.b.Down() || e.b.Deferred() {
			t.Fatalf("down %v, deferred %v", e.b.Down(), e.b.Deferred())
		}
		s, w := e.m.docs(t)
		if q := w.Envelopes["renv-a"].Quarantine; q == nil || *q != BindingInvalid || !CopiesAgree(s.Envelopes["renv-a"], w.Envelopes["renv-a"]) {
			t.Fatalf("quarantine %v, copy %v", q, s.Envelopes["renv-a"].Quarantined)
		}
	})
}
