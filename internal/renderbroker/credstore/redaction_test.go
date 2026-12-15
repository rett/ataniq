package credstore

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/renderbroker/ipc"
	"ataniq/internal/renderbroker/packfs"
	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbstate"
	"ataniq/internal/renderbroker/rbvector"
	"ataniq/internal/renderbroker/transport"
)

const vectors = "../testdata/render-broker/vectors"

// redaction runs vector cases through the real rbstate core with the keys
// in a real credential store and the installed packs loaded by packfs, the
// way the broker composes them. The provider is the vectors' fake
// transport, reached through an adapter that does what the real transport
// does with a key: it asks the store for the key of the request's label
// whenever the request carries the key header. Every answer, its IPC reply
// frame, every byte the core saved, every file of the state folder but the
// key files, and every log line must then be free of the keys.
type redaction struct {
	t        *testing.T
	state    string
	store    *Store
	keys     map[string]string // label: the planted key
	packs    map[string]fs.FS
	answers  []rbstate.Answer
	saved    [][]byte
	keyed    int // requests that carried a key
	requests int
}

// persist writes a saved domain to the state folder, as the broker's disk
// domains would, and keeps every version.
func (h *redaction) persist(name string, wire []byte) {
	h.saved = append(h.saved, bytes.Clone(wire))
	if err := os.WriteFile(filepath.Join(h.state, name), wire, 0o600); err != nil {
		h.t.Errorf("persist %s: %v", name, err)
	}
}

type storeDomain struct {
	h *redaction
	f *rbvector.Fakes
}

func (d storeDomain) LoadStore() ([]byte, error) { return d.f.Domains.Store.Bytes(), nil }

func (d storeDomain) SaveStore(wire []byte) error {
	s, err := rbvector.ParseStore(wire)
	if err != nil {
		return err
	}
	d.f.Domains.Store = s
	d.h.persist("store.json", wire)
	return nil
}

func (d storeDomain) LoadWitness() ([]byte, error) { return d.f.Domains.Witness.Bytes(), nil }

func (d storeDomain) SaveWitness(wire []byte, ev rbstate.Evidence) error {
	w, err := rbvector.ParseWitness(wire)
	if err != nil {
		return err
	}
	d.f.Domains.Witness = w
	d.h.persist("witness.json", wire)
	for _, receipts := range ev.Receipts {
		for _, raw := range receipts {
			d.h.saved = append(d.h.saved, raw)
		}
	}
	for _, raw := range ev.OwnerRecords {
		d.h.saved = append(d.h.saved, raw)
	}
	return nil
}

func (d storeDomain) Now() string             { return d.f.Clock.Now() }
func (d storeDomain) Checkpoint(point string) { d.f.Transport.Checkpoint(point) }

// keyedTransport stands where the real transport stands: it reads the key
// from the store under the request's label, as transport.Send does for the
// key header, and then hands the request to the vectors' fake provider.
type keyedTransport struct {
	h *redaction
	f *rbvector.Fakes
}

func (k keyedTransport) Send(r rbstate.Request) (rbstate.Response, error) {
	h := k.h
	h.requests++
	if r.AuthHeader != nil {
		var creds transport.Credentials = h.store
		key, ok := creds.Key(r.KeyLabel)
		if !ok || key != h.keys[r.KeyLabel] {
			h.t.Errorf("%s: no planted key under label %q", r.Op, r.KeyLabel)
			return rbstate.Response{}, transport.ErrNoCredential
		}
		h.keyed++
	}
	for _, key := range h.keys {
		if strings.Contains(r.URL, key) || bytes.Contains(r.Body, []byte(key)) {
			h.t.Errorf("%s: the request's address or body holds a key", r.Op)
		}
	}
	step, event, err := k.f.Transport.Send(rbvector.Request{Op: r.Op, Method: r.Method, URL: r.URL,
		AuthHeader: r.AuthHeader, ContentType: r.ContentType, Body: r.Body})
	switch {
	case err != nil:
		return rbstate.Response{}, err
	case event == "wall-clock-exceeded":
		return rbstate.Response{}, rbstate.ErrWallClock
	case event == "connection-lost-after-send":
		return rbstate.Response{}, rbstate.ErrConnectionLost
	}
	status, _ := step["status"].(int64)
	resp := rbstate.Response{Status: int(status)}
	if r.Op == "fetch" {
		resp.MediaType, _ = step["media_type"].(string)
		b64, _ := step["body_b64"].(string)
		if resp.Body, err = base64.StdEncoding.DecodeString(b64); err != nil {
			return rbstate.Response{}, err
		}
		return resp, nil
	}
	text, _ := step["body_text"].(string)
	resp.Body = []byte(text)
	return resp, nil
}

func (k keyedTransport) SuspendBeforeFetch() bool { return k.f.Transport.SuspendBeforeFetch() }

// factory is the rbvector.Factory of the composed broker.
func (h *redaction) factory(_ rbvector.Object, packDirs []string, f *rbvector.Fakes) rbvector.Broker {
	packs := map[string]fs.FS{}
	for _, dir := range packDirs {
		fsys, ok := h.packs[dir]
		if !ok {
			h.t.Fatalf("pack %s is not installed", dir)
		}
		packs[dir] = fsys
	}
	d := storeDomain{h, f}
	return broker{h, rbstate.New(rbstate.Deps{Store: d, Witness: d, Clock: d, Signer: f.Signer, Boundary: d,
		Packs: packs, Transport: keyedTransport{h, f}})}
}

type broker struct {
	h *redaction
	b *rbstate.Broker
}

func (b broker) reply(a rbstate.Answer) rbvector.Reply {
	b.h.answers = append(b.h.answers, a)
	r := rbvector.Reply{Answer: a.Kind, Handle: a.Handle, EnvelopeState: a.EnvelopeState, NextSequence: a.NextSequence,
		Ack: object(a.Ack), Output: object(a.Output), Lookup: object(a.Lookup), Receipts: objects(a.Receipts),
		Returned: append([]int64{}, a.Returned...)}
	if a.Code != nil {
		code := string(*a.Code)
		r.Code = &code
	}
	if a.History != nil {
		r.History = objects(a.History)
	}
	return r
}

func object(raw json.RawMessage) rbvector.Object {
	if len(raw) == 0 {
		return nil
	}
	o, err := rbjson.Parse(raw)
	if err != nil {
		return rbvector.Object{"unreadable": err.Error()}
	}
	return o
}

func objects(raws []json.RawMessage) []rbvector.Object {
	out := make([]rbvector.Object, 0, len(raws))
	for _, r := range raws {
		out = append(out, object(r))
	}
	return out
}

func wire(o rbvector.Object) []byte {
	b, err := json.Marshal(o)
	if err != nil {
		panic(err)
	}
	return b
}

func (b broker) Qualify(r rbvector.Object) rbvector.Reply  { return b.reply(b.b.Qualify(wire(r))) }
func (b broker) Register(r rbvector.Object) rbvector.Reply { return b.reply(b.b.Register(wire(r))) }
func (b broker) Launch(r rbvector.Object, deferred bool) rbvector.Reply {
	return b.reply(b.b.Launch(wire(r), deferred))
}
func (b broker) Execute(envelopeID, attemptID string) rbvector.Reply {
	return b.reply(b.b.Execute(envelopeID, attemptID))
}
func (b broker) Status(r rbvector.Object, deferred bool) rbvector.Reply {
	return b.reply(b.b.Status(wire(r), deferred))
}
func (b broker) Complete(opID string) rbvector.Reply        { return b.reply(b.b.Complete(opID)) }
func (b broker) Receipts(r rbvector.Object) rbvector.Reply  { return b.reply(b.b.Receipts(wire(r))) }
func (b broker) Output(r rbvector.Object) rbvector.Reply    { return b.reply(b.b.Output(wire(r))) }
func (b broker) Stop(r rbvector.Object) rbvector.Reply      { return b.reply(b.b.Stop(wire(r))) }
func (b broker) Reconcile(r rbvector.Object) rbvector.Reply { return b.reply(b.b.Reconcile(wire(r))) }
func (b broker) Lookup(r rbvector.Object) rbvector.Reply    { return b.reply(b.b.JobLookup(wire(r))) }
func (b broker) Operator(c rbvector.Object) rbvector.Reply  { return b.reply(b.b.Operator(wire(c))) }
func (b broker) Restart() rbvector.Reply                    { return b.reply(b.b.Restart()) }
func (b broker) Release(r rbvector.Object) rbvector.Reply   { return b.reply(b.b.Release(wire(r))) }
func (b broker) Crash()                                     { b.b.Crash() }
func (b broker) Import(envelopeID string, receipts []rbvector.Object) rbvector.Reply {
	raws := make([][]byte, 0, len(receipts))
	for _, r := range receipts {
		raws = append(raws, wire(r))
	}
	return b.reply(b.b.Import(envelopeID, raws))
}

// installPacks copies the vectors' pack directories into a packs folder of
// their own, outside the state folder as hostlayout RenderPacksDir is, at
// modes 0644 and 0755 and loads them through packfs, owned by the test's uid.
func installPacks(t *testing.T) map[string]fs.FS {
	t.Helper()
	folder := filepath.Join(t.TempDir(), "render-packs")
	src := filepath.Join(vectors, "flux-3-1")
	dirs, err := filepath.Glob(filepath.Join(src, "pack-*"))
	if err != nil || len(dirs) == 0 {
		t.Fatalf("pack directories: %v", err)
	}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(src, path)
			target := filepath.Join(folder, rel)
			if d.IsDir() {
				if err := os.MkdirAll(target, 0o755); err != nil {
					return err
				}
				return os.Chmod(target, 0o755)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if err := os.WriteFile(target, data, 0o644); err != nil {
				return err
			}
			return os.Chmod(target, 0o644)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	must(t, os.Chmod(folder, 0o755))
	// The broker loads root's packs; the test's are its own uid's.
	r, err := packfs.Options{Owner: uint32(os.Getuid())}.LoadRegistry(folder)
	if err != nil {
		t.Fatal(err)
	}
	return r.FS()
}

// captureLog sends the standard logger (and through it slog's default
// handler) to a buffer for the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prevOut, prevFlags, prevPrefix := log.Writer(), log.Flags(), log.Prefix()
	log.SetOutput(&buf)
	t.Cleanup(func() {
		log.SetOutput(prevOut)
		log.SetFlags(prevFlags)
		log.SetPrefix(prevPrefix)
	})
	return &buf
}

// The planted-key redaction test: a launch to settlement and the owner's job
// lookups (vector 61) and a plain launch (vector 01) run through the real
// core with the keys in a real store; no key reaches anything but the
// request header.
func TestPlantedKeyRedaction(t *testing.T) {
	for _, name := range []string{"61-owner-job-lookup", "01-valid-request"} {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(vectors, "flux-3-1", name+".json"))
			must(t, err)
			c, err := rbvector.Parse(raw)
			must(t, err)
			logs := captureLog(t)

			state := stateDir(t)
			h := &redaction{t: t, state: state, keys: map[string]string{}}
			h.store = openStore(t, state)
			entries, _ := c.Config["key_entries"].(rbvector.Object)
			if len(entries) == 0 {
				t.Fatal("the case declares no key entry")
			}
			for label := range entries {
				key := plantedKey + "-" + label
				h.keys[label] = key
				must(t, h.store.Enter(label, []byte(key)))
			}
			h.packs = installPacks(t)

			if err := rbvector.RunBroker(c, h.factory); err != nil {
				t.Fatalf("the composed broker does not pass the case: %v", err)
			}
			if h.keyed < 3 || len(h.answers) != len(c.Events) || len(h.saved) == 0 {
				t.Fatalf("keyed requests %d of %d, answers %d of %d events, saves %d",
					h.keyed, h.requests, len(h.answers), len(c.Events), len(h.saved))
			}
			settled, lookups := false, 0
			for _, a := range h.answers {
				settled = settled || (a.Kind == "receipt" && len(a.Receipts) > 0)
				if a.Kind == "lookup" && a.Lookup != nil {
					lookups++
				}
			}
			if !settled || (name == "61-owner-job-lookup" && lookups == 0) {
				t.Fatalf("settled %v, lookups %d", settled, lookups)
			}

			var seen []string
			check := func(where string, data []byte) {
				t.Helper()
				for label, key := range h.keys {
					if bytes.Contains(data, []byte(key)) {
						t.Errorf("%s holds the key of %s", where, label)
					}
				}
				seen = append(seen, where)
			}
			for i, a := range h.answers {
				where := fmt.Sprintf("answer %d", i)
				for _, s := range []*string{a.Handle, a.EnvelopeState} {
					if s != nil {
						check(where, []byte(*s))
					}
				}
				if a.Code != nil {
					check(where+" code", []byte(*a.Code))
				}
				check(where+" kind", []byte(a.Kind))
				check(where+" ack", a.Ack)
				check(where+" output", a.Output)
				check(where+" lookup", a.Lookup)
				for j, r := range a.Receipts {
					check(fmt.Sprintf("%s receipt %d", where, j), r)
				}
				for j, r := range a.History {
					check(fmt.Sprintf("%s history %d", where, j), r)
				}
				if a.Err != nil {
					check(where+" error", []byte(a.Err.Error()))
				}
				frame, err := ipc.EncodeAnswer(a)
				must(t, err)
				check(where+" reply frame", frame)
			}
			for i, b := range h.saved {
				check(fmt.Sprintf("saved domain %d", i), b)
			}
			keyFiles := 0
			err = filepath.WalkDir(state, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				check("the name "+path, []byte(path))
				if d.IsDir() {
					return nil
				}
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				if filepath.Dir(path) == filepath.Join(state, DirName) {
					// The key files are the one place a key is kept; the
					// grep must find it there.
					if key, ok := h.keys[d.Name()]; !ok || string(data) != key {
						t.Errorf("key file %s does not hold its key", d.Name())
					}
					keyFiles++
					return nil
				}
				check("the file "+path, data)
				return nil
			})
			must(t, err)
			check("the log", logs.Bytes())
			if keyFiles != len(h.keys) || !slices.ContainsFunc(seen, func(s string) bool { return strings.HasSuffix(s, "store.json") }) {
				t.Fatalf("key files %d of %d; checked %d places", keyFiles, len(h.keys), len(seen))
			}
		})
	}
}
