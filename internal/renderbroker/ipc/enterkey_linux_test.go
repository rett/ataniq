package ipc

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"

	"ataniq/internal/peercred"
	"ataniq/internal/renderbroker/credstore"
	"ataniq/internal/renderbroker/rbjson"
)

// plantedKey is the key the tests enter and then look for everywhere it must
// not be.
const plantedKey = "bfl-PLANTED-ipc-" + "4f2a9c71e0d3b5a8c6e1f7d2a9b0c3e4"

// logLines collects every line the server logs, as it would print them.
type logLines struct {
	mu    sync.Mutex
	lines []string
}

func (l *logLines) log(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, a...))
}

func (l *logLines) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

// keyStore is a fake KeyStore: it records each call with a copy of the key
// and answers err.
type keyStore struct {
	mu    sync.Mutex
	calls []struct{ label, key string }
	err   error
}

func (k *keyStore) Enter(label string, key []byte) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.calls = append(k.calls, struct{ label, key string }{label, string(key)})
	return k.err
}

func (k *keyStore) count() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.calls)
}

// leaks returns the forms of the planted key that no reply, error or log line
// may hold: the key, its base64 (the form records travel in) and its JSON
// string.
func leaks(key string) [][]byte {
	j, _ := json.Marshal(key)
	return [][]byte{[]byte(key), []byte(base64.StdEncoding.EncodeToString([]byte(key))), j[1 : len(j)-1]}
}

func noKey(t *testing.T, where string, data []byte, key string) {
	t.Helper()
	for _, form := range leaks(key) {
		if bytes.Contains(data, form) {
			t.Errorf("%s holds the key: %q", where, data)
		}
	}
}

func TestSplitterRejectsNonStringKey(t *testing.T) {
	for _, value := range []any{[]string{"fixture"}, map[string]string{"nested": "fixture"}, 123, true, nil} {
		body := keyRequest(t, map[string]any{"key": value, "label": "sample"})
		if _, err := DecodeRequest(bytes.Clone(body), Operator); !errors.Is(err, ErrMalformed) {
			t.Fatalf("%T key: decode returned %v", value, err)
		}
		meta, key, err := splitKey(body)
		if !errors.Is(err, ErrMalformed) || meta != nil || key != nil || !bytes.Equal(body, make([]byte, len(body))) {
			t.Errorf("%T key reached metadata or survived splitter refusal", value)
		}
	}
}

func TestSplitterRejectsNestedKey(t *testing.T) {
	for _, frame := range []string{
		`{"label":{"key":null}}`,
		`{"label":[{"child":{"key":"fixture"}}]}`,
		`{"key":"fixture","label":{"key":"another"}}`,
		`{"label":{"k\u0065y":"fixture"}}`,
		`[{"\u006bey":"fixture"}]`,
	} {
		body := []byte(frame)
		meta, key, err := splitKey(body)
		if !errors.Is(err, ErrMalformed) || meta != nil || key != nil || !bytes.Equal(body, make([]byte, len(body))) {
			t.Error("splitter retained a nested credential or forwarded it to the decoder")
		}
	}
	// A string value can still name the label "key".
	body := keyRequest(t, map[string]any{"key": "fixture", "label": "key"})
	if req, err := DecodeRequest(body, Operator); err != nil || req.Label != "key" {
		t.Errorf("valid key label: %v", err)
	}
}

func TestKeyWireCanonicalBytes(t *testing.T) {
	key := make(Secret, 0, 256)
	for c := range 128 {
		key = append(key, byte(c))
	}
	key = append(key, "é𐐀"...)
	body, err := EncodeRequest(Request{Kind: KindEnterKey, Label: "sample", Key: key}, Operator)
	if err != nil {
		t.Fatal(err)
	}
	want := keyRequest(t, map[string]any{"key": string(key), "label": "sample"})
	if !bytes.Equal(body, want) {
		t.Fatal("key frame differs from canonical encoding")
	}
	meta, decoded, err := splitKey(body)
	if err != nil || !bytes.Equal(decoded, key) || !bytes.Equal(meta, keyRequest(t, map[string]any{"key": "", "label": "sample"})) {
		t.Fatal("credential did not split from the canonical metadata")
	}
	req, err := DecodeRequest(body, Operator)
	if err != nil || !bytes.Equal(req.Key, key) {
		t.Fatal("credential did not round trip")
	}
	for _, change := range [][2]string{{`\t`, `\u0009`}, {`/`, `\/`}, {`"key":`, `"k\u0065y":`}, {`"key":`, `"key":"","key":`}} {
		bad := bytes.Replace(body, []byte(change[0]), []byte(change[1]), 1)
		if _, err := DecodeRequest(bad, Operator); !errors.Is(err, ErrMalformed) {
			t.Error("accepted a noncanonical or duplicate key")
		}
	}
}

// rawExchange sends body on a new connection to the operator socket and
// returns the bytes of every frame the server wrote, the hello first.
func rawExchange(t *testing.T, path string, body []byte) [][]byte {
	t.Helper()
	c := dial(t, path)
	send(t, c, body)
	var frames [][]byte
	for {
		f, err := readFrame(c, defaultMaxReply, nil)
		// A server that closes with a request unread makes Linux report a
		// reset once the frames written before it have been read.
		if errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) {
			return frames
		}
		if err != nil {
			t.Fatalf("reading a frame: %v", err)
		}
		frames = append(frames, f)
	}
}

// keyRequest is the canonical body of an enter_key request with members
// obj (format and kind added).
func keyRequest(t *testing.T, obj map[string]any) []byte {
	t.Helper()
	obj["format"], obj["kind"] = Format, string(KindEnterKey)
	body, err := canonical(obj)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// operatorConfig serves fake to root on the operator socket, with keys.
func operatorConfig(keys KeyStore, log *logLines) Config {
	return Config{Broker: newFake(), Keys: keys, Peer: &peercred.Fake{Cred: peercred.Cred{UID: 0, PID: 1}},
		Evidence: evidence(gateCred()), GatePeers: []GatePeer{gatePeer()}, Log: log.log}
}

// The planted key enters through the operator socket into a real credential
// store, and every variant of the request, well formed, malformed, refused
// or on the wrong socket, is answered without the key: no reply frame, no
// hello, no log line and no decoder error holds it, in any of its forms. A
// refused request reaches neither the store nor the broker.
func TestEnterKey(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(state, 0o700))
	store, err := credstore.Open(state)
	must(err)
	t.Cleanup(func() { store.Close() })
	var log logLines
	cfg := operatorConfig(store, &log)
	fake := cfg.Broker.(*fakeBroker)
	operator := serve(t, cfg, Operator)

	var checked int
	exchange := func(name string, body []byte) Reply {
		t.Helper()
		frames := rawExchange(t, operator, body)
		if len(frames) != 2 {
			t.Fatalf("%s: %d frames, want the hello and one reply", name, len(frames))
		}
		for i, f := range frames {
			noKey(t, fmt.Sprintf("%s: frame %d", name, i), f, plantedKey)
		}
		r, err := DecodeReply(frames[1])
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		checked++
		return r
	}

	// Entered: the answer is ok and the store holds the key under the label.
	r := exchange("entered", keyRequest(t, map[string]any{"label": "flux", "key": plantedKey}))
	if r.Refused || r.Answer.Kind != AnswerKeyEntered || r.Answer.Code != nil {
		t.Fatalf("entered: reply %+v", r)
	}
	if got, ok := store.Key("flux"); !ok || got != plantedKey {
		t.Fatalf("the store holds %v under flux, want the planted key", ok)
	}

	long := strings.Repeat(plantedKey, maxKeyBytes/len(plantedKey)+1)
	refused := []struct {
		name string
		obj  map[string]any
		code string
	}{
		{"label not an identifier", map[string]any{"label": "Flux Label", "key": plantedKey}, RefusedKeyLabel},
		{"empty label", map[string]any{"label": "", "key": plantedKey}, RefusedKeyLabel},
		{"the key as the label", map[string]any{"label": plantedKey, "key": "flux"}, RefusedKeyLabel},
		{"the key in both", map[string]any{"label": plantedKey, "key": plantedKey}, RefusedKeyLabel},
		{"a blank in the key", map[string]any{"label": "flux", "key": plantedKey + " x"}, RefusedKeyInvalid},
		{"a control byte in the key", map[string]any{"label": "flux", "key": plantedKey + "\n"}, RefusedKeyInvalid},
		{"a non-ASCII key", map[string]any{"label": "flux", "key": plantedKey + "é"}, RefusedKeyInvalid},
		{"an empty key", map[string]any{"label": "flux", "key": ""}, RefusedKeyInvalid},
		{"a key over the limit", map[string]any{"label": "flux", "key": long}, RefusedKeyInvalid},
		{"missing label", map[string]any{"key": plantedKey}, RefusedMalformed},
		{"missing key", map[string]any{"label": "flux"}, RefusedMalformed},
		{"an unknown member", map[string]any{"label": "flux", "key": plantedKey, "echo": plantedKey}, RefusedMalformed},
		{"a project binding", map[string]any{"label": "flux", "key": plantedKey, "project": "alpha", "role": "gate"}, RefusedMalformed},
		{"the key not a string", map[string]any{"label": "flux", "key": []string{plantedKey}}, RefusedMalformed},
		{"the label not a string", map[string]any{"label": 7, "key": plantedKey}, RefusedMalformed},
	}
	for _, c := range refused {
		body := keyRequest(t, c.obj)
		if _, err := DecodeRequest(body, Operator); err != nil {
			noKey(t, c.name+": the decoder's error", []byte(err.Error()), plantedKey)
		}
		refusedWith(t, exchange(c.name, body), c.code)
	}
	// Frames the strict decoder refuses before it reads a member.
	good := keyRequest(t, map[string]any{"label": "flux", "key": plantedKey})
	for name, body := range map[string][]byte{
		"not canonical": bytes.Replace(good, []byte(`{"format"`), []byte(`{"kind":"enter_key","format"`), 1),
		"white space":   append([]byte(" "), good...),
		"bad format":    bytes.Replace(good, []byte(Format), []byte("render-ipc/2"), 1),
		"not json":      good[:len(good)-1],
	} {
		if bytes.Equal(body, good) {
			t.Fatalf("%s: the case did not change the request", name)
		}
		if _, err := DecodeRequest(body, Operator); err == nil {
			t.Fatalf("%s: decoded", name)
		} else {
			noKey(t, name+": the decoder's error", []byte(err.Error()), plantedKey)
		}
		refusedWith(t, exchange(name, body), RefusedMalformed)
	}
	// A frame over the limit is refused after its length bytes; the key it
	// carries is never read.
	small := operatorConfig(store, &log)
	small.Limits.MaxRequest = 64
	smallPath := serve(t, small, Operator)
	frames := rawExchange(t, smallPath, good)
	if len(frames) != 2 {
		t.Fatalf("oversize: %d frames", len(frames))
	}
	for _, f := range frames {
		noKey(t, "oversize", f, plantedKey)
	}
	if r, err := DecodeReply(frames[1]); err != nil || !r.Refused || r.Code != RefusedTooLarge {
		t.Fatalf("oversize: %+v %v", r, err)
	}

	// Only the first request entered a key, and the broker saw none.
	if labels, err := store.Labels(); err != nil || len(labels) != 1 || labels[0] != "flux" {
		t.Fatalf("labels %v %v", labels, err)
	}
	if n := len(fake.got()); n != 0 {
		t.Fatalf("the broker was called %d times", n)
	}
	lines := log.all()
	if len(lines) < checked {
		t.Fatalf("%d log lines for %d requests", len(lines), checked)
	}
	entered := 0
	for _, l := range lines {
		noKey(t, "the log line "+l, []byte(l), plantedKey)
		if strings.Contains(l, "flux") {
			t.Errorf("the log names the label: %q", l)
		}
		if strings.Contains(l, "a key was entered") {
			entered++
		}
	}
	if entered != 1 {
		t.Fatalf("%d lines say a key was entered, want 1: %q", entered, lines)
	}
}

// The gate socket refuses enter_key before any member is read, whatever it
// carries; the encoder will not make one for it; a peer that is not root is
// closed on the operator socket with nothing written. No store is called.
func TestEnterKeyNotOnTheGate(t *testing.T) {
	keys := &keyStore{}
	var log logLines
	cfg := gateConfig(newFake(), gateCred())
	cfg.Keys, cfg.Log = keys, log.log
	gate := serve(t, cfg, Gate)
	for _, obj := range []map[string]any{
		{"label": "flux", "key": plantedKey},
		{"label": "flux", "key": plantedKey, "project": "alpha", "role": "gate"},
	} {
		body := keyRequest(t, obj)
		c := dial(t, gate)
		hello(t, c, Gate)
		send(t, c, body)
		raw, err := readFrame(c, defaultMaxReply, nil)
		if err != nil {
			t.Fatal(err)
		}
		noKey(t, "the gate's reply", raw, plantedKey)
		r, err := DecodeReply(raw)
		if err != nil {
			t.Fatal(err)
		}
		refusedWith(t, r, RefusedNotHere)
	}
	if _, err := EncodeRequest(Request{Kind: KindEnterKey, Label: "flux", Key: Secret(plantedKey)}, Gate); !errors.Is(err, ErrNotHere) {
		t.Fatalf("EncodeRequest(enter_key, gate) = %v", err)
	}

	notRoot := Config{Broker: newFake(), Keys: keys, Peer: &peercred.Fake{Cred: gateCred()}, Log: log.log}
	c := dial(t, serve(t, notRoot, Operator))
	offer(c, keyRequest(t, map[string]any{"label": "flux", "key": plantedKey}))
	closedSilently(t, c)

	if n := keys.count(); n != 0 {
		t.Fatalf("the store was called %d times", n)
	}
	for _, l := range log.all() {
		noKey(t, "the log line "+l, []byte(l), plantedKey)
	}
}

// A store that refuses the key is answered KEY_STORE with its reason in the
// log, unless the reason holds the key: then the reason is withheld. A
// server without a store answers KEY_NO_STORE. The store gets the label and
// the key as sent, and the server clears its copy of the key afterwards.
func TestEnterKeyStoreRefusals(t *testing.T) {
	for _, c := range []struct {
		name     string
		keys     *keyStore
		code     string
		reason   string
		withheld bool
	}{
		{"store refuses", &keyStore{err: credstore.ErrUntrusted}, RefusedKeyStore, credstore.ErrUntrusted.Error(), false},
		{"careless store", &keyStore{err: errors.New("cannot keep " + plantedKey)}, RefusedKeyStore, "withheld", true},
		{"no store", nil, RefusedKeyNoStore, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var log logLines
			cfg := operatorConfig(nil, &log)
			if c.keys != nil {
				cfg.Keys = c.keys
			}
			path := serve(t, cfg, Operator)
			frames := rawExchange(t, path, keyRequest(t, map[string]any{"label": "flux", "key": plantedKey}))
			if len(frames) != 2 {
				t.Fatalf("%d frames", len(frames))
			}
			for _, f := range frames {
				noKey(t, "a frame", f, plantedKey)
			}
			r, err := DecodeReply(frames[1])
			if err != nil {
				t.Fatal(err)
			}
			refusedWith(t, r, c.code)
			if c.keys != nil {
				c.keys.mu.Lock()
				calls := append([]struct{ label, key string }(nil), c.keys.calls...)
				c.keys.mu.Unlock()
				if len(calls) != 1 || calls[0].label != "flux" || calls[0].key != plantedKey {
					t.Fatalf("the store got %d calls", len(calls))
				}
			}
			joined := strings.Join(log.all(), "\n")
			noKey(t, "the log", []byte(joined), plantedKey)
			if c.reason != "" && !strings.Contains(joined, c.reason) {
				t.Fatalf("the log does not say %q: %q", c.reason, joined)
			}
		})
	}
}

// A request holding a key shows no key when it is printed with any verb,
// encoded as JSON or logged through log/slog; the client's encoding and the
// server's decoding carry the key unchanged, escapes included.
func TestSecretWithheld(t *testing.T) {
	key := plantedKey + `"\<>&`
	if !validKey([]byte(key)) {
		t.Fatal("the test key is not of the store's form")
	}
	body, err := EncodeRequest(Request{Kind: KindEnterKey, Label: "flux", Key: Secret(key)}, Operator)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rbjson.Canonicalize(body); err != nil {
		t.Fatal(err)
	}
	req, err := DecodeRequest(body, Operator)
	if err != nil || req.Kind != KindEnterKey || req.Label != "flux" || string(req.Key) != key {
		t.Fatalf("decoded %v: %v", req, err)
	}
	var out bytes.Buffer
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d"} {
		fmt.Fprintf(&out, verb+"\n", req)
		fmt.Fprintf(&out, verb+"\n", req.Key)
	}
	fmt.Fprintln(&out, req, req.Key)
	j, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	out.Write(j)
	slog.New(slog.NewTextHandler(&out, nil)).Info("request", "req", req, "key", req.Key)
	slog.New(slog.NewJSONHandler(&out, nil)).Info("request", "req", req, "key", req.Key)
	noKey(t, "the printed request", out.Bytes(), plantedKey)
	if !strings.Contains(out.String(), withheld) {
		t.Fatalf("nothing printed %s: %s", withheld, out.String())
	}
}

// The key rule is the credential store's, and so is its bound.
func TestKeyRuleIsTheStores(t *testing.T) {
	if maxKeyBytes != credstore.MaxKeyBytes {
		t.Fatalf("maxKeyBytes %d, the store's %d", maxKeyBytes, credstore.MaxKeyBytes)
	}
	state := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := credstore.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var keys [][]byte
	for c := 0; c < 256; c++ {
		keys = append(keys, []byte{'k', byte(c)})
	}
	keys = append(keys, nil, bytes.Repeat([]byte("k"), maxKeyBytes), bytes.Repeat([]byte("k"), maxKeyBytes+1))
	for _, key := range keys {
		err := store.Enter("rule", key)
		if (err == nil) != validKey(key) {
			t.Fatalf("key %q: the store says %v, the server %v", key, err, validKey(key))
		}
		if err != nil && !errors.Is(err, credstore.ErrKey) {
			t.Fatalf("key %q: %v", key, err)
		}
	}
}
