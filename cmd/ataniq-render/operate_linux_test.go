package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"ataniq/internal/hostlayout"
	"ataniq/internal/peeradmit"
	"ataniq/internal/peercred"
	"ataniq/internal/renderbroker/credstore"
	"ataniq/internal/renderbroker/ipc"
	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbstate"
)

// The operator commands run against package ipc's server on temporary
// sockets in the layout's socket folders, with a fake broker and a fake key
// store: the operator socket admits the test's process through a peercred
// fake naming root, the gate socket through peeradmit's fake. The server's
// hello carries this process's credentials, so the fake host names the
// test's user as the broker's account, and root where a command checks for
// it. Nothing reaches a real broker, systemd or root, and no command runs
// sudo.

// planted values: a key in the shapes keys come in, and addresses. None may
// reach a command's output. plantedHex and plantedUUID are lowercase and so
// of the identifier grammar: a job id shows them, and an identifier field
// shows a value of that grammar by design, so the planted values of the
// other fields are their upper-case forms, which no identifier is.
const (
	plantedKey      = "sk-planted-Zq81Lr0Xw2Kd93Hs7Pq4Vn6Ty5Mb"
	plantedHex      = "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6"
	plantedUUID     = "3f2a9c1e-7b4d-4e8a-9f6c-2d1b0a9e8c7f"
	plantedHexUpper = "A1B2C3D4E5F6A7B8C9D0E1F2A3B4C5D6"
	plantedUUIDUp   = "3F2A9C1E-7B4D-4E8A-9F6C-2D1B0A9E8C7F"
	plantedURL      = "https://planted.example/v1/result?sig=Zq81"
	plantedPoll     = "http://10.9.8.7:8080/poll/a1b2c3"
	plantedHost     = "api.planted.example"
	// plantedJobID is the plain job id of a planted lookup: the one provider
	// value a lookup shows.
	plantedJobID = "job-77f1"
)

// leakMarks are the text whose presence in any output is a leak.
var leakMarks = []string{plantedKey, "Zq81", plantedHexUpper, plantedUUIDUp, "planted.example", "://", "10.9.8.7", "a1b2c3"}

// plantedValues are the strings planted in every string member of an answer.
var plantedValues = []string{plantedURL, plantedPoll, plantedHost, plantedKey, plantedHexUpper, plantedUUIDUp,
	plantedURL + " " + plantedKey, "key " + plantedKey, "Planted_Key_" + plantedHex, strings.Repeat("a", 65)}

func noLeak(t *testing.T, what string, outputs ...string) {
	t.Helper()
	for _, out := range outputs {
		for _, mark := range leakMarks {
			if strings.Contains(out, mark) {
				t.Errorf("%s: %q reached the output:\n%s", what, mark, out)
			}
		}
	}
}

// answerBroker answers every operation with what answer makes of it, and
// records the records it was given.
type answerBroker struct {
	mu      sync.Mutex
	ops     []string
	records [][]byte
	answer  func(op string, record []byte) rbstate.Answer
}

func (b *answerBroker) do(op string, record []byte) rbstate.Answer {
	b.mu.Lock()
	b.ops = append(b.ops, op)
	b.records = append(b.records, bytes.Clone(record))
	answer := b.answer
	b.mu.Unlock()
	if answer == nil {
		return rbstate.Answer{Kind: "ack", Receipts: []json.RawMessage{}, Returned: []int64{}}
	}
	return answer(op, record)
}

func (b *answerBroker) got() ([]string, [][]byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.ops), slices.Clone(b.records)
}

func (b *answerBroker) Launch(r []byte, _ bool) rbstate.Answer { return b.do("Launch", r) }
func (b *answerBroker) Execute(_, _ string) rbstate.Answer     { return b.do("Execute", nil) }
func (b *answerBroker) Status(r []byte, _ bool) rbstate.Answer { return b.do("Status", r) }
func (b *answerBroker) Complete(string) rbstate.Answer         { return b.do("Complete", nil) }
func (b *answerBroker) Receipts(r []byte) rbstate.Answer       { return b.do("Receipts", r) }
func (b *answerBroker) Output(r []byte) rbstate.Answer         { return b.do("Output", r) }
func (b *answerBroker) Stop(r []byte) rbstate.Answer           { return b.do("Stop", r) }
func (b *answerBroker) Register(r []byte) rbstate.Answer       { return b.do("Register", r) }
func (b *answerBroker) Reconcile(r []byte) rbstate.Answer      { return b.do("Reconcile", r) }
func (b *answerBroker) JobLookup(r []byte) rbstate.Answer      { return b.do("JobLookup", r) }
func (b *answerBroker) Release(r []byte) rbstate.Answer        { return b.do("Release", r) }
func (b *answerBroker) Import(string, [][]byte) rbstate.Answer { return b.do("Import", nil) }
func (b *answerBroker) Qualify(r []byte) rbstate.Answer        { return b.do("Qualify", r) }
func (b *answerBroker) Operator(c []byte) rbstate.Answer       { return b.do("Operator", c) }

// keyStore keeps the keys it is given, or fails with err.
type keyStore struct {
	mu   sync.Mutex
	keys map[string]string
	err  error
}

func (k *keyStore) Enter(label string, key []byte) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.err != nil {
		return k.err
	}
	if k.keys == nil {
		k.keys = map[string]string{}
	}
	k.keys[label] = string(key)
	return nil
}

func (k *keyStore) held() map[string]string {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := map[string]string{}
	for label, key := range k.keys {
		out[label] = key
	}
	return out
}

// cli is a layout whose operator and gate sockets are served by a fake
// broker and key store, and a fake host.
type cli struct {
	t      *testing.T
	l      hostlayout.Layout
	h      *fakeHost
	broker *answerBroker
	keys   *keyStore
}

const cliProject, cliRole = "alpha", "gate"

func newCLI(t *testing.T) *cli {
	t.Helper()
	l := hostlayout.Current()
	l.RenderOperatorSocketDir = shortDir(t, "ro")
	l.RenderSocketDir = shortDir(t, "rg")
	l.RenderStateDir = filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(l.RenderStateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	c := &cli{t: t, l: l, broker: &answerBroker{}, keys: &keyStore{},
		h: &fakeHost{t: t, euid: 0, users: map[string]uint32{l.RenderUser: self()}}}
	cfg := ipc.Config{Broker: c.broker, Keys: c.keys,
		GatePeers: []ipc.GatePeer{{Project: cliProject, Role: cliRole, UID: gateUID, Cgroup: gateGroup}},
		Peer:      &peercred.Fake{Cred: peercred.Cred{UID: 0, PID: 1}},
		Evidence:  peeradmit.NewFake(gateUID, 77, 2, gateGroup)}
	srv, err := ipc.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for socket, path := range map[ipc.Socket]string{
		ipc.Operator: filepath.Join(l.RenderOperatorSocketDir, operatorSocketName),
		ipc.Gate:     filepath.Join(l.RenderSocketDir, gateSocketName),
	} {
		ln, err := ipc.Listen(path, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := srv.Serve(ctx, ln, socket); err != nil {
				t.Errorf("Serve %s: %v", socket, err)
			}
		}()
	}
	t.Cleanup(func() { cancel(); wg.Wait() })
	return c
}

// answer makes every operation answer a.
func (c *cli) answer(a rbstate.Answer) {
	c.broker.mu.Lock()
	defer c.broker.mu.Unlock()
	c.broker.answer = func(string, []byte) rbstate.Answer { return a }
}

// run runs the command line args with stdin and answers the exit code and
// the standard output and error.
func (c *cli) run(stdin io.Reader, args ...string) (int, string, string) {
	c.t.Helper()
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	var out, errs bytes.Buffer
	code := operate(c.t.Context(), args, streams{stdin: stdin, stdout: &out, stderr: &errs}, c.h, c.l, cliOptions{timeout: 10 * time.Second})
	return code, out.String(), errs.String()
}

// file writes data to a new file and answers its path.
func (c *cli) file(name string, data []byte) string {
	c.t.Helper()
	p := filepath.Join(c.t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		c.t.Fatal(err)
	}
	return p
}

func answerOf(kind string) rbstate.Answer {
	return rbstate.Answer{Kind: kind, Receipts: []json.RawMessage{}, Returned: []int64{}}
}

func ptr[T any](v T) *T { return &v }

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// plantedReceipt is a receipt whose every string member is v, terms URL and
// key label included.
func plantedReceipt(t *testing.T, sequence int64, v string) json.RawMessage {
	return mustJSON(t, map[string]any{
		"format": v, "kind": v, "envelope": map[string]any{"id": v, "sha256": v},
		"attempt_id": v, "intent_id": v, "sequence": sequence, "previous_sha256": v,
		"request": map[string]any{"sha256": v, "declared_sha256": v, "launch_sha256": v},
		"packs":   map[string]any{"generator": map[string]any{"name": v, "sha256": v}, "medium": map[string]any{"name": v, "sha256": v, "spec_sha256": v}},
		"model":   v, "output_slots": []string{v}, "status": v, "code": v,
		"stop_detail":         map[string]any{"by": v, "code": v, "at_sequence": 1, "evidence_sha256": v, "conflict": nil},
		"owner_record_sha256": v, "envelope_state": v,
		"provider": map[string]any{"job_ref": v, "http_status": 200},
		"units":    map[string]any{"unit": v, "declared": 1, "derived": 1, "reserved": 0, "settled": 1, "overrun": 0},
		"usage":    map[string]any{"source": v, "readings": []any{map[string]any{"path": v, "unit": v, "value": v, "valid": true, "phase": v}}},
		"cost":     map[string]any{"path": v, "value": v}, "delivery": v,
		"cumulative": map[string]any{"calls": 1, "reserved_open": 0, "settled": 1},
		"outputs":    []any{map[string]any{"slot": v, "sha256": v, "media_type": v, "size": 1}},
		"terms":      map[string]any{"url": v, "plan_tier": v, "source": v, "declared_on": v},
		"key_label":  v, "broker_version": v, "time": v,
		"signature": map[string]any{"alg": v, "key_id": v, "value": v},
	})
}

// plantedAnswer is an answer of kind whose every string is v: its code,
// state and handle, the acknowledgement, the receipts, the history, the
// output and the lookup, whose job id alone is the plain plantedJobID.
func plantedAnswer(t *testing.T, kind, v string) rbstate.Answer {
	code := rbrecord.Code(v)
	a := answerOf(kind)
	a.Code, a.EnvelopeState, a.Handle = &code, ptr(v), ptr(v)
	a.Ack = mustJSON(t, map[string]any{"format": v, "envelope": map[string]any{"id": v, "sha256": v},
		"owner": map[string]any{"principal": v, "key_id": v}, "broker_key_id": v, "pack": map[string]any{"name": v, "sha256": v},
		"head": map[string]any{"sequence": 3, "sha256": v}, "envelope_state": v, "registered_at": v, "time": v,
		"signature": map[string]any{"alg": v, "key_id": v, "value": v}})
	a.Receipts = []json.RawMessage{plantedReceipt(t, 1, v), plantedReceipt(t, 2, v)}
	a.History = []json.RawMessage{plantedReceipt(t, 1, v), plantedReceipt(t, 2, v)}
	a.Returned = []int64{1, 2}
	a.Output = json.RawMessage(v)
	a.Lookup = mustJSON(t, map[string]any{"envelope_sha256": v, "attempt_id": v, "job_ref": v, "job_id": plantedJobID,
		"recorded": true, "vendor": v, "key_label": v,
		"terms":          map[string]any{"url": v, "plan_tier": v, "source": v, "declared_on": v},
		"audit_sequence": 4})
	return a
}

// pageRequestFile is a render-receipts/1 request from sequence from; the
// fake broker reads nothing else of it, and nothing signs it.
func pageRequestFile(from int64) []byte {
	return fmt.Appendf(nil, `{"format":"render-receipts/1","envelope":{"id":"renv-a","sha256":"sha256:00"},"from_sequence":%d,"issued_at":"2026-01-01T00:00:00Z","signature":{}}`, from)
}

// Every command, against answers whose every string member holds a planted
// key or a planted address, prints neither, on its success path and on its
// refusal path. The key a key enter sends never reaches an output, an error
// or the arguments.
func TestNoURLNoCredential(t *testing.T) {
	c := newCLI(t)
	record := c.file("record.json", []byte(`{"format":"render-release/1"}`))
	page := c.file("page.json", pageRequestFile(1))
	type command struct {
		args    []string
		success []string
		euid    int
	}
	commands := []command{
		{[]string{"operator", record}, []string{"ok"}, 0},
		{[]string{"register", record}, []string{"ack"}, 0},
		{[]string{"reconcile", record}, []string{"receipt", "stored"}, 0},
		{[]string{"release", record}, []string{"receipt", "stored"}, 0},
		{[]string{"lookup", record}, []string{"lookup"}, 0},
		{[]string{"receipts", cliProject, cliRole, page}, []string{"history"}, gateUID},
	}
	for _, v := range plantedValues {
		for _, cmd := range commands {
			c.h.euid = cmd.euid
			for _, kind := range []string{cmd.success[0], "error", "stored", "ack", v} {
				c.answer(plantedAnswer(t, kind, v))
				code, out, errs := c.run(nil, cmd.args...)
				what := fmt.Sprintf("%s answered %q with %q", cmd.args[0], kind, v)
				noLeak(t, what, out, errs)
				if cmd.args[0] == "lookup" && kind == "lookup" && !strings.Contains(out, "job id: "+plantedJobID+"\n") {
					t.Errorf("%s: the job id is not shown:\n%s", what, out)
				}
				if !slices.Contains(cmd.success, kind) && code != 1 {
					t.Errorf("%s: exit %d, want 1", what, code)
				}
				if out == "" && errs == "" {
					t.Errorf("%s: nothing printed", what)
				}
			}
		}
	}

	// key enter: the key typed, and a store whose error holds it.
	c.h.euid = 0
	for _, storeErr := range []error{nil, fmt.Errorf("the disk is full writing %s", plantedKey)} {
		c.keys.err = storeErr
		args := []string{"key", "enter", "image-prepaid"}
		code, out, errs := c.run(strings.NewReader(plantedKey+"\n"), args...)
		noLeak(t, fmt.Sprintf("key enter (store error %v)", storeErr != nil), out, errs, strings.Join(args, " "))
		if want := map[bool]int{true: 0, false: 1}[storeErr == nil]; code != want {
			t.Errorf("key enter: exit %d, want %d:\n%s%s", code, want, out, errs)
		}
	}
	c.keys.err = nil
	if got := c.keys.held()["image-prepaid"]; got != plantedKey {
		t.Fatalf("the store holds %q", got)
	}

	// key list never opens a key file.
	creds := filepath.Join(c.l.RenderStateDir, credstore.DirName)
	if err := os.Mkdir(creds, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(creds, "image-prepaid"), []byte(plantedKey), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errs := c.run(nil, "key", "list")
	noLeak(t, "key list", out, errs)
	if code != 0 || out != "image-prepaid\n" {
		t.Fatalf("key list: exit %d, %q %q", code, out, errs)
	}
}

// shown (the free text of a vendor and a plan tier) shows plain text, with
// or without a space, and a value of the identifier grammar; it withholds
// addresses, credential shapes and a value the credential store would accept
// as a key that is not of the identifier grammar.
func TestShown(t *testing.T) {
	for _, s := range []string{"Image Vendor", "tier 2", "Vendor Labs (EU)", "Prepaid credits",
		"sample-value", "prepaid-credits", "enterprise-new", "image-prepaid", "a-1", "x", strings.Repeat("a", 64),
		"k-123456", "abcdefghijklmnopqrstu", "abc123def456"} {
		if shown(s) != s {
			t.Errorf("%q withheld", s)
		}
	}
	// The second-model review: a value of no credential shape the rules
	// knew, such as these, passed, and the store would take any of them as
	// a key. A key-shaped value is mixed case, holds an underscore or a
	// mark, or is longer than the grammar's 64.
	for _, s := range append(slices.Clone(plantedValues), "", " x", "x ", "a/b", "a:b", "x@y", "vendor.example", "Vendor.io",
		strings.Repeat("a", 65), "tab\there", "nul\x00", "\u00fcml",
		"Pro_2", "Sample_Value", "Mixed-Case-Key", "under_score", "a1B2", "-lead", strings.Repeat("a", 100)) {
		if shown(s) != withheld {
			t.Errorf("%q shown", s)
		}
	}
}

// identifier shows exactly the identifier grammar of section 2.5,
// [a-z0-9][a-z0-9-]{0,63}, which the core's validator names, and nothing else:
// a key shape (mixed case, an underscore, a mark, over 64 bytes) is withheld.
func TestIdentifierShown(t *testing.T) {
	for _, s := range []string{"renv-a", "a-1", "x", "0", "image-prepaid", "attempt-0001", plantedHex, plantedUUID,
		strings.Repeat("a", 64)} {
		if !rbjson.ValidIdentifier(s) || identifier(s) != s {
			t.Errorf("%q withheld", s)
		}
	}
	for _, s := range []string{"", "-a", "Renv-a", "renv_a", "renv.a", "renv a", "a/b", "a:b", "renv-a\n", "\u00fc",
		strings.Repeat("a", 65), plantedKey, plantedHexUpper, plantedUUIDUp, "key " + plantedKey} {
		if identifier(s) != withheld {
			t.Errorf("%q shown", s)
		}
	}
}

// printAnswer shows no value of an answer that is a key shape (not of the
// identifier grammar, and one the credential store would accept as a key),
// and no kind or code the specification does not name.
func TestPrintAnswerVocabulary(t *testing.T) {
	const sample = "Sample_Value_Key"
	for _, kind := range []string{"receipt", "stored", "ack", "error", "unrecognized"} {
		var out bytes.Buffer
		printAnswer(&out, plantedAnswer(t, kind, sample), "")
		if strings.Contains(out.String(), sample) {
			t.Errorf("%s: a key-shaped value was printed:\n%s", kind, out.String())
		}
		if kind == "unrecognized" && strings.Contains(out.String(), kind) {
			t.Errorf("an unknown kind was printed:\n%s", out.String())
		}
	}
	var out bytes.Buffer
	a := answerOf("error")
	unknown := rbrecord.Code("UNRECOGNIZED")
	a.Code = &unknown
	printAnswer(&out, a, "")
	if out.String() != "answer: error\ncode: [withheld]\n" {
		t.Errorf("an unknown code: %q", out.String())
	}
}

// The root commands refuse an account that is not root, and receipts refuses
// root, before any connection.
func TestOperatorCommandsRefuseAccounts(t *testing.T) {
	c := newCLI(t)
	record := c.file("record.json", []byte(`{}`))
	page := c.file("page.json", pageRequestFile(1))
	c.h.euid = 1000
	for _, args := range [][]string{{"key", "enter", "image-prepaid"}, {"key", "list"}, {"operator", record},
		{"register", record}, {"reconcile", record}, {"release", record}, {"lookup", record}} {
		code, out, errs := c.run(strings.NewReader(plantedKey+"\n"), args...)
		if code != 1 || out != "" || !strings.Contains(errs, "refused: ") || !strings.Contains(errs, "is root's") {
			t.Errorf("%v as user 1000: exit %d, %q %q", args, code, out, errs)
		}
	}
	c.h.euid = 0
	if code, _, errs := c.run(nil, "receipts", cliProject, cliRole, page); code != 1 || !strings.Contains(errs, "never admits root") {
		t.Errorf("receipts as root: exit %d, %q", code, errs)
	}
	if ops, _ := c.broker.got(); len(ops) != 0 {
		t.Fatalf("the broker ran %v", ops)
	}
	if held := c.keys.held(); len(held) != 0 {
		t.Fatalf("the store holds %d keys", len(held))
	}
}

// A wrong use prints the usage and sends nothing; a key given as an argument
// is never printed.
func TestOperatorWrongUse(t *testing.T) {
	c := newCLI(t)
	for _, args := range [][]string{{"key"}, {"key", "enter"}, {"key", "enter", "image-prepaid", plantedKey},
		{"key", "list", "x"}, {"key", "show", "x"}, {"register"}, {"register", "a", "b"}, {"lookup"},
		{"receipts", cliProject, cliRole}, {"operator"}} {
		code, out, errs := c.run(strings.NewReader(plantedKey+"\n"), args...)
		if code != 2 || out != "" || errs != usage+"\n" {
			t.Errorf("%v: exit %d, %q %q", args, code, out, errs)
		}
	}
	// A key typed in place of the label is refused without being printed.
	if code, out, errs := c.run(strings.NewReader("x\n"), "key", "enter", plantedKey); code != 1 || out != "" ||
		strings.Contains(errs, plantedKey) || !strings.Contains(errs, "never from an argument") {
		t.Errorf("a key as the label: exit %d, %q %q", code, out, errs)
	}
	if ops, _ := c.broker.got(); len(ops) != 0 {
		t.Fatalf("the broker ran %v", ops)
	}
	if held := c.keys.held(); len(held) != 0 {
		t.Fatalf("the store holds %d keys", len(held))
	}
}

// Each record command sends its file's exact bytes and prints the answer:
// exit 0 for the operation's success, 1 with the code for a refusal.
func TestRecordCommands(t *testing.T) {
	c := newCLI(t)
	data := []byte("{ \"format\" :\"render-release/1\",\n\t\"x\":\"a\\u0031\" }\n")
	record := c.file("record.json", data)
	for _, tc := range []struct {
		cmd, op, success string
	}{
		{"operator", "Operator", "ok"},
		{"register", "Register", "ack"},
		{"reconcile", "Reconcile", "receipt"},
		{"release", "Release", "receipt"},
	} {
		c2 := newCLI(t)
		c2.answer(answerOf(tc.success))
		code, out, errs := c2.run(nil, tc.cmd, record)
		ops, records := c2.broker.got()
		if code != 0 || !strings.HasPrefix(out, "answer: "+tc.success+"\n") || errs != "" {
			t.Errorf("%s: exit %d, %q %q", tc.cmd, code, out, errs)
		}
		if !slices.Equal(ops, []string{tc.op}) || !bytes.Equal(records[0], data) {
			t.Errorf("%s: the broker got %v %q", tc.cmd, ops, records)
		}
		c2.answer(rbstate.Refuse(rbrecord.OwnerSignature))
		if code, out, _ := c2.run(nil, tc.cmd, record); code != 1 || out != "refused: OWNER_SIGNATURE\n" {
			t.Errorf("%s refused: exit %d, %q", tc.cmd, code, out)
		}
	}

	// A registration conflict is not a registration.
	stop := rbrecord.RegistrationConflict
	a := answerOf("receipt")
	a.Code, a.EnvelopeState = &stop, ptr("stopped")
	a.Receipts = []json.RawMessage{mustJSON(t, map[string]any{"format": "render-receipt/1", "kind": "stop", "sequence": 4,
		"attempt_id": nil, "status": nil, "code": "REGISTRATION_CONFLICT", "envelope_state": "stopped",
		"cumulative": map[string]any{"calls": 2, "reserved_open": 0, "settled": 3}})}
	c.answer(a)
	code, out, _ := c.run(nil, "register", record)
	want := "answer: receipt\ncode: REGISTRATION_CONFLICT\nenvelope state: stopped\n" +
		"receipt 4: stop, code REGISTRATION_CONFLICT, envelope stopped, calls 2, reserved 0, settled 3\n" +
		"not done: the broker answered receipt, code REGISTRATION_CONFLICT\n"
	if code != 1 || out != want {
		t.Fatalf("conflict: exit %d:\n%s", code, out)
	}

	// An acknowledgement names the envelope and its ledger head. The
	// envelope id is shown when it is of the identifier grammar.
	ack := answerOf("ack")
	ack.EnvelopeState = ptr("open")
	ack.Ack = json.RawMessage(`{"envelope":{"id":"renv-a","sha256":"sha256:00"},"head":{"sequence":1,"sha256":"sha256:00"}}`)
	c.answer(ack)
	if code, out, _ := c.run(nil, "register", record); code != 0 || out != "answer: ack\nenvelope state: open\nregistration: envelope renv-a, ledger head sequence 1\n" {
		t.Fatalf("ack: exit %d:\n%s", code, out)
	}
	// The envelope of the operator's own record is shown in preference to the
	// broker's, and the broker's id is shown when the record names none (a
	// file that is not an envelope, as above) or an id that is not one.
	own := c.file("envelope.json", []byte(`{"format":"render-envelope/1","id":"renv-own"}`))
	if code, out, _ := c.run(nil, "register", own); code != 0 || !strings.Contains(out, "registration: envelope renv-own, ledger head") {
		t.Fatalf("own envelope: exit %d:\n%s", code, out)
	}
	bad := c.file("bad-envelope.json", []byte(`{"format":"render-envelope/1","id":"Renv_Own"}`))
	if code, out, _ := c.run(nil, "register", bad); code != 0 || !strings.Contains(out, "registration: envelope renv-a, ledger head") {
		t.Fatalf("own envelope not an identifier: exit %d:\n%s", code, out)
	}
	// A key-shaped id the broker answers is withheld.
	ack.Ack = json.RawMessage(`{"envelope":{"id":"` + plantedKey + `","sha256":"sha256:00"},"head":null}`)
	c.answer(ack)
	if code, out, _ := c.run(nil, "register", record); code != 0 || !strings.Contains(out, "registration: envelope [withheld], ledger head none\n") ||
		strings.Contains(out, plantedKey) {
		t.Fatalf("key-shaped envelope: exit %d:\n%s", code, out)
	}

	// A file that is missing or a link is not sent.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(record, link); err != nil {
		t.Fatal(err)
	}
	before, _ := c.broker.got()
	for _, path := range []string{link, filepath.Join(t.TempDir(), "none")} {
		if code, out, errs := c.run(nil, "release", path); code != 1 || out != "" || errs == "" {
			t.Errorf("%s: exit %d, %q %q", path, code, out, errs)
		}
	}
	if after, _ := c.broker.got(); len(after) != len(before) {
		t.Fatalf("a bad file was sent")
	}
}

// A lookup shows the plain provider job id, the vendor, the key label, the
// terms without their URL and the audit sequence, and nothing else of the
// answer: not the job reference, the envelope digest or the terms URL. The
// attempt, the key label and the plan tier are shown by their forms: the
// attempt the operator's record names in preference to the broker's, and a
// value of a key shape (mixed case, an underscore, over 64 bytes) withheld.
func TestLookupShows(t *testing.T) {
	c := newCLI(t)
	a := answerOf("lookup")
	a.EnvelopeState = ptr("open")
	a.Lookup = mustJSON(t, map[string]any{"envelope_sha256": "sha256:00", "attempt_id": "a-1", "job_ref": "sha256:11",
		"job_id": "job-77f1", "recorded": true, "vendor": "Image Vendor", "key_label": "image-prepaid",
		"terms":          map[string]any{"url": "https://terms.example/t", "plan_tier": "prepaid-credits", "source": "owner-declared", "declared_on": "2026-01-02"},
		"audit_sequence": 7})
	c.answer(a)
	record := c.file("lookup.json", []byte(`{"format":"render-job-lookup/1"}`))
	code, out, errs := c.run(nil, "lookup", record)
	want := "answer: lookup\nenvelope state: open\nattempt: a-1\njob id: job-77f1\nvendor: Image Vendor\n" +
		"key label: image-prepaid\nterms: plan tier prepaid-credits, owner-declared on 2026-01-02\naudit sequence: 7\n"
	if code != 0 || out != want || errs != "" {
		t.Fatalf("exit %d:\n%s%s", code, out, errs)
	}
	if strings.Contains(out, "terms.example") || strings.Contains(out, "sha256:") {
		t.Fatal("a URL, a job reference or a digest was printed")
	}
	if ops, _ := c.broker.got(); !slices.Equal(ops, []string{"JobLookup"}) {
		t.Fatalf("the broker ran %v", ops)
	}
	// The attempt of the operator's own record is shown in preference to the
	// broker's, whatever the broker answers; one that is not an identifier
	// leaves the broker's.
	own := c.file("own.json", []byte(`{"format":"render-job-lookup/1","attempt_id":"attempt-own"}`))
	if code, out, _ := c.run(nil, "lookup", own); code != 0 || !strings.Contains(out, "attempt: attempt-own\njob id: ") {
		t.Fatalf("own attempt: exit %d:\n%s", code, out)
	}
	bad := c.file("bad.json", []byte(`{"format":"render-job-lookup/1","attempt_id":"Attempt_Own"}`))
	if code, out, _ := c.run(nil, "lookup", bad); code != 0 || !strings.Contains(out, "attempt: a-1\njob id: ") {
		t.Fatalf("own attempt not an identifier: exit %d:\n%s", code, out)
	}
	// A value of a key shape in any field the command shows is withheld,
	// whatever the field.
	for _, keyShaped := range []string{plantedKey, "Mixed-Case-Id", "under_score_id", strings.Repeat("a", 65)} {
		a.Lookup = mustJSON(t, map[string]any{"envelope_sha256": "sha256:00", "attempt_id": keyShaped, "job_ref": "sha256:11",
			"job_id": "job-77f1", "recorded": true, "vendor": keyShaped, "key_label": keyShaped,
			"terms":          map[string]any{"url": "https://terms.example/t", "plan_tier": keyShaped, "source": "owner-declared", "declared_on": "2026-01-02"},
			"audit_sequence": 7})
		c.answer(a)
		want := "attempt: [withheld]\njob id: job-77f1\nvendor: [withheld]\nkey label: [withheld]\n" +
			"terms: plan tier [withheld], owner-declared on 2026-01-02\n"
		if code, out, _ := c.run(nil, "lookup", record); code != 0 || !strings.Contains(out, want) {
			t.Errorf("%q: exit %d:\n%s", keyShaped, code, out)
		}
	}
	// A lookup of another form is not printed.
	a.Lookup = json.RawMessage(`{"vendor":"x"}`)
	c.answer(a)
	if code, out, errs := c.run(nil, "lookup", record); code != 1 || strings.Contains(out, "vendor") || !strings.Contains(errs, "not of its form") {
		t.Fatalf("a bad lookup: exit %d, %q %q", code, out, errs)
	}
}

// The job id a lookup prints is the plain one: a UUID, a hex string or an id
// with marks is shown as it is, whatever a credential-shaped text would be
// elsewhere; one that is not plain (a URL, a space or control byte, a byte
// outside ASCII, too long) is withheld, and no job id is "none recorded". The
// planted keys and URLs of the other members never reach the output.
func TestLookupJobID(t *testing.T) {
	c := newCLI(t)
	record := c.file("lookup.json", []byte(`{"format":"render-job-lookup/1"}`))
	lookupOf := func(recorded bool, jobID any) {
		a := answerOf("lookup")
		a.EnvelopeState = ptr("open")
		a.Lookup = mustJSON(t, map[string]any{"envelope_sha256": plantedHex, "attempt_id": "a-1", "job_ref": plantedKey,
			"job_id": jobID, "recorded": recorded, "vendor": "Image Vendor", "key_label": "image-prepaid",
			"terms":          map[string]any{"url": plantedURL, "plan_tier": "prepaid-credits", "source": "owner-declared", "declared_on": "2026-01-02"},
			"audit_sequence": 7})
		c.answer(a)
	}
	for _, tc := range []struct {
		name     string
		recorded bool
		id       any
		want     string
	}{
		{"a uuid", true, plantedUUID, plantedUUID},
		{"a hex string", true, plantedHex, plantedHex},
		{"an id with marks", true, "img_01.J-8/x=+", "img_01.J-8/x=+"},
		{"the longest", true, strings.Repeat("a", 256), strings.Repeat("a", 256)},
		{"none recorded", false, nil, "none recorded"},
		{"recorded with no id", true, nil, withheld},
		{"a url", true, plantedURL, withheld},
		{"a url in the middle", true, "job-" + plantedPoll, withheld},
		{"too long", true, strings.Repeat("a", 257), withheld},
		{"empty", true, "", withheld},
		{"a space", true, "job 1", withheld},
		{"a newline", true, "job-1\nanswer: ok", withheld},
		{"an escape", true, "job-1\x1b[2J", withheld},
		{"a byte outside ASCII", true, "job-\u00fc", withheld},
	} {
		lookupOf(tc.recorded, tc.id)
		code, out, errs := c.run(nil, "lookup", record)
		wantLine := "job id: " + tc.want + "\n"
		if code != 0 || errs != "" || !strings.Contains(out, "attempt: a-1\n"+wantLine+"vendor: Image Vendor\n") {
			t.Errorf("%s: exit %d, want %q:\n%s%s", tc.name, code, wantLine, out, errs)
		}
		if tc.want != plantedUUID && tc.want != plantedHex {
			noLeak(t, tc.name, out, errs)
		}
		for _, hidden := range []string{plantedKey, plantedURL, "planted.example"} {
			if strings.Contains(out, hidden) {
				t.Errorf("%s: %q reached the output:\n%s", tc.name, hidden, out)
			}
		}
	}
}

// receiptsLedger answers render-receipts/1 requests over a ledger of n
// receipts in pages of 100, as the broker does.
func receiptsLedger(t *testing.T, n int64) func(string, []byte) rbstate.Answer {
	return func(op string, record []byte) rbstate.Answer {
		obj, err := rbjson.Parse(record)
		if op != "Receipts" || err != nil {
			return rbstate.Refuse(rbrecord.Malformed)
		}
		from := obj["from_sequence"].(int64)
		a := answerOf("history")
		a.EnvelopeState = ptr("open")
		a.History = []json.RawMessage{}
		for s := from; s <= n && s < from+100; s++ {
			a.Returned = append(a.Returned, s)
			a.History = append(a.History, mustJSON(t, map[string]any{"format": "render-receipt/1", "kind": "attempt",
				"sequence": s, "attempt_id": "a-1", "status": "settled", "code": nil, "envelope_state": "open",
				"terms":      map[string]any{"url": plantedURL},
				"cumulative": map[string]any{"calls": s, "reserved_open": 0, "settled": s}}))
		}
		if last := from + int64(len(a.Returned)); last <= n {
			a.NextSequence = &last
		}
		return a
	}
}

// receipts pages over the ledger with one request file per page, and stops
// when the files end before the ledger does.
func TestReceiptsCommand(t *testing.T) {
	c := newCLI(t)
	c.h.euid = gateUID
	c.broker.answer = receiptsLedger(t, 250)
	files := []string{c.file("p1.json", pageRequestFile(1)), c.file("p2.json", pageRequestFile(101)), c.file("p3.json", pageRequestFile(201))}
	code, out, errs := c.run(nil, append([]string{"receipts", cliProject, cliRole}, files...)...)
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if code != 0 || errs != "" || len(lines) != 252 || lines[0] != "receipt 1: attempt, attempt a-1, settled, envelope open, calls 1, reserved 0, settled 1" ||
		lines[250] != "envelope state: open" || lines[251] != "receipts: 250 from sequence 1" {
		t.Fatalf("exit %d, %d lines, %q ... %q, %q", code, len(lines), lines[0], lines[len(lines)-1], errs)
	}
	noLeak(t, "receipts", out, errs)
	ops, records := c.broker.got()
	if len(ops) != 3 {
		t.Fatalf("the broker ran %v", ops)
	}
	for i, r := range records {
		if want, _ := os.ReadFile(files[i]); !bytes.Equal(r, want) {
			t.Fatalf("page %d: the broker got %q", i+1, r)
		}
	}

	code, out, errs = c.run(nil, "receipts", cliProject, cliRole, files[0])
	if code != 1 || !strings.Contains(out, "receipts: 100 from sequence 1\n") || !strings.Contains(errs, "the ledger goes on at sequence 101 and no request file is left") {
		t.Fatalf("one file: exit %d, %q", code, errs)
	}
	code, _, errs = c.run(nil, "receipts", cliProject, cliRole, files[0], files[2])
	if code != 1 || !strings.Contains(errs, "asks from sequence 201, and the ledger goes on at sequence 101") {
		t.Fatalf("a file out of order: exit %d, %q", code, errs)
	}
	code, _, errs = c.run(nil, "receipts", cliProject, cliRole, files[2], files[0])
	if code != 0 || !strings.Contains(errs, "1 request files were not sent") {
		t.Fatalf("a file left over: exit %d, %q", code, errs)
	}
	if code, _, errs = c.run(nil, "receipts", "Alpha", cliRole, files[0]); code != 1 || !strings.Contains(errs, "not identifiers") {
		t.Fatalf("a bad project: exit %d, %q", code, errs)
	}
	c.broker.answer = func(string, []byte) rbstate.Answer { return rbstate.Refuse(rbrecord.StoreStale) }
	if code, out, _ = c.run(nil, "receipts", cliProject, cliRole, files[0]); code != 1 || !strings.HasSuffix(out, "refused: STORE_STALE\n") {
		t.Fatalf("refused: exit %d, %q", code, out)
	}
}

// A receipt line shows the attempt when it is of the identifier grammar and
// withholds a key-shaped one, a code only when the specification names it.
func TestReceiptLineIdentifier(t *testing.T) {
	line := func(attempt string) string {
		return receiptLine(mustJSON(t, map[string]any{"kind": "attempt", "sequence": 3, "attempt_id": attempt,
			"status": "settled", "code": nil, "envelope_state": "open",
			"cumulative": map[string]any{"calls": 1, "reserved_open": 0, "settled": 1}}))
	}
	const rest = ", settled, envelope open, calls 1, reserved 0, settled 1"
	for attempt, want := range map[string]string{
		"attempt-0001": "attempt-0001", plantedHex: plantedHex, "Attempt_1": withheld, plantedKey: withheld,
		strings.Repeat("a", 65): withheld, "": withheld,
	} {
		if got, wantLine := line(attempt), "receipt 3: attempt, attempt "+want+rest; got != wantLine {
			t.Errorf("%q: %q, want %q", attempt, got, wantLine)
		}
	}
}

// The second-model review: a file that did not open was named by the value
// given in its place, which may be a pasted signed URL. The diagnostic names
// the argument's position instead.
func TestFileArgumentNamedByPosition(t *testing.T) {
	const pasted = "https://redaction.invalid/result?sig=sample"
	c := newCLI(t)
	for _, cmd := range []string{"register", "lookup", "release"} {
		code, out, errs := c.run(nil, cmd, pasted)
		if code != 1 || out != "" || !strings.Contains(errs, "argument 2: ") || strings.Contains(errs, "redaction.invalid") {
			t.Errorf("%s: exit %d, %q %q", cmd, code, out, errs)
		}
	}
	c.h.euid = gateUID
	c.broker.answer = receiptsLedger(t, 250)
	first, bad := c.file("p1.json", pageRequestFile(1)), c.file("bad.json", []byte(`{}`))
	for _, tc := range []struct {
		files []string
		want  string
	}{
		{[]string{pasted}, "argument 4: "},
		{[]string{first, pasted}, "argument 5: "},
		{[]string{bad}, "argument 4: the request file is not"},
		{[]string{first, first, bad}, "argument 5: the request file asks from sequence 1"},
	} {
		code, out, errs := c.run(nil, append([]string{"receipts", cliProject, cliRole}, tc.files...)...)
		if code != 1 || !strings.Contains(errs, tc.want) || strings.Contains(out+errs, "redaction.invalid") ||
			strings.Contains(errs, filepath.Dir(first)) || strings.Contains(errs, filepath.Dir(bad)) {
			t.Errorf("%d files: exit %d, %q %q", len(tc.files), code, out, errs)
		}
	}
	if ops, _ := c.broker.got(); slices.Contains(ops, "Register") || slices.Contains(ops, "Release") {
		t.Fatalf("the broker ran %v", ops)
	}
}

// key enter reads the key from standard input, sends it, and prints the
// store's answer; a key not of the store's form is refused before sending.
func TestKeyEnter(t *testing.T) {
	c := newCLI(t)
	for _, input := range []string{plantedKey, plantedKey + "\n", plantedKey + "\r\n", plantedKey + "\nmore\n"} {
		code, out, errs := c.run(strings.NewReader(input), "key", "enter", "image-prepaid")
		if code != 0 || out != "ok: the key under image-prepaid is on file; restart the broker for it to take effect\n" || errs != "" {
			t.Fatalf("%q: exit %d, %q %q", input, code, out, errs)
		}
		if got := c.keys.held()["image-prepaid"]; got != plantedKey {
			t.Fatalf("%q: the store holds %q", input, got)
		}
	}
	for name, input := range map[string]string{
		"empty":      "",
		"blank line": "\n",
		"space":      "sk planted\n",
		"control":    "sk\x01x\n",
		"too long":   strings.Repeat("k", credstore.MaxKeyBytes+1) + "\n",
		"far longer": strings.Repeat("k", 3*credstore.MaxKeyBytes),
	} {
		c2 := newCLI(t)
		code, out, errs := c2.run(strings.NewReader(input), "key", "enter", "image-prepaid")
		if code != 1 || out != "" || !strings.Contains(errs, "refused: ") || strings.Contains(errs, "planted") {
			t.Errorf("%s: exit %d, %q %q", name, code, out, errs)
		}
		if held := c2.keys.held(); len(held) != 0 {
			t.Errorf("%s: sent", name)
		}
	}
	c.keys.err = fmt.Errorf("refused %s", plantedKey)
	if code, out, errs := c.run(strings.NewReader(plantedKey), "key", "enter", "image-prepaid"); code != 1 || out != "refused by the socket: KEY_STORE\n" || errs != "" {
		t.Fatalf("store failure: exit %d, %q %q", code, out, errs)
	}
}

// ioctl runs one ioctl with a pointer argument.
func ioctl(fd uintptr, req uintptr, arg unsafe.Pointer) error {
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg)); errno != 0 {
		return errno
	}
	return nil
}

// openPTY opens a pseudo-terminal pair: the master stays in the runtime's
// poller, so its reads take deadlines.
func openPTY(t *testing.T) (master, terminal *os.File) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	t.Cleanup(func() { m.Close() })
	rc, err := m.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var n uint32
	var ierr error
	if err := rc.Control(func(fd uintptr) {
		var unlock int32
		if ierr = ioctl(fd, syscall.TIOCSPTLCK, unsafe.Pointer(&unlock)); ierr == nil {
			ierr = ioctl(fd, syscall.TIOCGPTN, unsafe.Pointer(&n))
		}
	}); err != nil || ierr != nil {
		t.Fatalf("pseudo-terminal: %v %v", err, ierr)
	}
	s, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return m, s
}

// On a terminal, key enter turns the echo off while it reads the key and
// back on after it: the key typed is not echoed.
func TestKeyEnterTerminal(t *testing.T) {
	c := newCLI(t)
	master, terminal := openPTY(t)
	fd := int(terminal.Fd())
	saved, err := termios(fd)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Lflag&syscall.ECHO == 0 {
		t.Fatal("the new terminal does not echo")
	}
	type result struct {
		code      int
		out, errs string
	}
	done := make(chan result, 1)
	go func() {
		var out, errs bytes.Buffer
		code := operate(t.Context(), []string{"key", "enter", "image-prepaid"}, streams{stdin: terminal, stdout: &out, stderr: &errs},
			c.h, c.l, cliOptions{timeout: 10 * time.Second})
		done <- result{code, out.String(), errs.String()}
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		now, err := termios(fd)
		if err != nil {
			t.Fatal(err)
		}
		if now.Lflag&syscall.ECHO == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the echo was never turned off")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := master.Write([]byte(plantedKey + "\n")); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r.code != 0 || !strings.HasPrefix(r.out, "ok: ") || !strings.Contains(r.errs, "(not shown)") {
		t.Fatalf("exit %d, %q %q", r.code, r.out, r.errs)
	}
	noLeak(t, "key enter on a terminal", r.out, r.errs)
	if got := c.keys.held()["image-prepaid"]; got != plantedKey {
		t.Fatalf("the store holds %q", got)
	}
	after, err := termios(fd)
	if err != nil || after.Lflag != saved.Lflag {
		t.Fatalf("the terminal's local modes are %#o, were %#o (%v)", after.Lflag, saved.Lflag, err)
	}
	master.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	echoed, _ := io.ReadAll(master)
	if bytes.Contains(echoed, []byte("Zq81")) {
		t.Fatalf("the terminal echoed the key: %q", echoed)
	}
}

// An interruption ends the read at once and leaves the terminal as it was.
func TestKeyEnterInterrupted(t *testing.T) {
	c := newCLI(t)
	_, terminal := openPTY(t)
	fd := int(terminal.Fd())
	saved, err := termios(fd)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, cancel)
	var out, errs bytes.Buffer
	code := operate(ctx, []string{"key", "enter", "image-prepaid"}, streams{stdin: terminal, stdout: &out, stderr: &errs}, c.h, c.l, cliOptions{})
	if code != 1 || !strings.Contains(errs.String(), "interrupted: nothing was sent") {
		t.Fatalf("exit %d, %q", code, errs.String())
	}
	if after, err := termios(fd); err != nil || after.Lflag != saved.Lflag {
		t.Fatalf("the terminal's local modes are %#o, were %#o (%v)", after.Lflag, saved.Lflag, err)
	}
	if held := c.keys.held(); len(held) != 0 {
		t.Fatal("a key was sent")
	}
}

// The third review: an interrupted key enter returned while its reader was
// still blocked on standard input, so the reader took the next line typed,
// and the echo was turned back on while it still read. The key is now read
// on the calling goroutine: once keyFrom returns, nothing reads the input,
// and a line typed after the interruption stays for whoever reads next.
func TestKeyEnterInterruptedReadsNothingAfter(t *testing.T) {
	const later = "typed later\n"
	pending := func(t *testing.T, f *os.File) int {
		t.Helper()
		var n int32
		if err := ioctl(f.Fd(), syscall.TIOCINQ, unsafe.Pointer(&n)); err != nil {
			t.Fatal(err)
		}
		return int(n)
	}
	interrupted := func(t *testing.T, in *os.File) {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(100*time.Millisecond, cancel)
		key, err := keyFrom(ctx, in, io.Discard, "sample")
		if key != nil || err == nil || err.Error() != "interrupted: nothing was sent" {
			t.Fatalf("keyFrom answered %d bytes and %v, want the interruption", len(key), err)
		}
	}

	t.Run("a terminal", func(t *testing.T) {
		master, terminal := openPTY(t)
		fd := int(terminal.Fd())
		saved, err := termios(fd)
		if err != nil {
			t.Fatal(err)
		}
		interrupted(t, terminal)
		if after, err := termios(fd); err != nil || after.Lflag != saved.Lflag {
			t.Fatalf("the terminal's local modes are %#o, were %#o (%v)", after.Lflag, saved.Lflag, err)
		}
		if _, err := master.Write([]byte(later)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
		if n := pending(t, terminal); n != len(later) {
			t.Fatalf("%d bytes of the line typed after the interruption wait to be read, want %d", n, len(later))
		}
	})

	t.Run("a pipe", func(t *testing.T) {
		in, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { in.Close(); w.Close() })
		interrupted(t, in)
		if _, err := w.WriteString(later); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
		if n := pending(t, in); n != len(later) {
			t.Fatalf("%d bytes written after the interruption wait to be read, want %d", n, len(later))
		}
	})
}

// readingContext signals when the key reader first checks for cancellation.
type readingContext struct {
	context.Context
	once    sync.Once
	started chan struct{}
}

func (c *readingContext) Err() error {
	c.once.Do(func() { close(c.started) })
	return c.Context.Err()
}

func TestKeyReadersKeepSharedPipeFlags(t *testing.T) {
	in, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	defer w.Close()
	fd := int(in.Fd())
	original, err := fcntl(fd, syscall.F_GETFL, 0)
	if err != nil || original&syscall.O_NONBLOCK != 0 {
		t.Fatalf("blocking pipe flags %#x: %v", original, err)
	}
	check := func() {
		t.Helper()
		if got, err := fcntl(fd, syscall.F_GETFL, 0); err != nil || got != original {
			t.Errorf("shared flags %#x, want %#x: %v", got, original, err)
		}
	}
	start := func() func() {
		ctx, cancel := context.WithCancel(t.Context())
		watch := &readingContext{Context: ctx, started: make(chan struct{})}
		done := make(chan error, 1)
		go func() {
			_, err := keyFrom(watch, in, io.Discard, "sample")
			done <- err
		}()
		select {
		case <-watch.started:
		case err := <-done:
			cancel()
			t.Fatalf("entry failed before the first read: %v", err)
		}
		return func() {
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, errInterrupted) {
					t.Errorf("cancelled read: %v", err)
				}
			case <-time.After(5 * pollSlice):
				w.Close()
				t.Fatal("reader still waiting after cancellation")
			}
		}
	}
	first := start()
	check()
	second := start()
	check()
	first()
	check()
	second()
	check()
}

func TestKeyFileKeepsPosition(t *testing.T) {
	in, err := os.CreateTemp(t.TempDir(), "lines")
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if _, err := in.WriteString("first\nsecond\nthird\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := in.Seek(6, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	key, err := keyFrom(t.Context(), in, io.Discard, "sample")
	if err != nil || string(key) != "second" {
		t.Fatalf("file entry: %q, %v", key, err)
	}
	rest, err := io.ReadAll(in)
	if err != nil || string(rest) != "third\n" {
		t.Fatalf("remaining input: %q, %v", rest, err)
	}
}

func TestKeyEntryRefusesWriteOnlyInput(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if _, err := w.WriteString("sample\n"); err != nil {
		t.Fatal(err)
	}
	key, err := keyFrom(t.Context(), w, io.Discard, "sample")
	if err == nil || !strings.Contains(err.Error(), "private non-blocking standard input") || len(key) != 0 {
		t.Fatalf("entry on write end returned %d bytes, %v", len(key), err)
	}
}

// takenAfterReady is a context whose second look at the interruption,
// fileReader's look once ppoll reported input, lets another reader take
// that input and the interruption come before it answers: it answers what
// it found before them, not interrupted.
type takenAfterReady struct {
	context.Context
	looks        int
	ready, taken chan struct{}
}

func (c *takenAfterReady) Err() error {
	err := c.Context.Err()
	if c.looks++; c.looks == 2 {
		close(c.ready)
		<-c.taken
	}
	return err
}

// Item 4 of the third review: after ppoll reported input, fileReader read
// with a blocking read. When another reader of the same input took the byte
// first, the read waited for the next one past the interruption, until more
// input came or the writer closed. Its reads are now non-blocking: such a
// read answers EAGAIN, and the interruption is seen within one poll slice.
func TestKeyEnterInterruptedAfterInputWasTaken(t *testing.T) {
	in, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); w.Close() })
	if _, err := w.WriteString("x"); err != nil {
		t.Fatal(err)
	}
	fd := int(in.Fd())
	base, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx := &takenAfterReady{Context: base, ready: make(chan struct{}), taken: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		_, err := keyFrom(ctx, in, io.Discard, "sample")
		done <- err
	}()
	<-ctx.ready
	var b [1]byte
	if _, err := syscall.Read(fd, b[:]); err != nil {
		t.Fatalf("the other reader could not take the byte: %v", err)
	}
	cancel()
	close(ctx.taken)
	select {
	case err := <-done:
		if !errors.Is(err, errInterrupted) {
			t.Fatalf("keyFrom answered %v, want the interruption", err)
		}
	case <-time.After(20 * pollSlice):
		w.Close()
		<-done
		t.Fatal("the interrupted key entry stayed blocked in its read until the writer closed")
	}
	flags, err := fcntl(fd, syscall.F_GETFL, 0)
	if err != nil || flags&syscall.O_NONBLOCK != 0 {
		t.Fatalf("standard input was left non-blocking (flags %#o, %v)", flags, err)
	}
}

// The second-model review: a standard input whose terminal settings could
// not be read was read as a file is, so a terminal whose query failed took
// the key with its echo on. key enter now reads such an input only when it
// is clearly not a terminal (ENOTTY on a pipe, a socket or a regular file);
// otherwise it reads nothing and sends nothing.
func TestKeyEnterUnknownTerminal(t *testing.T) {
	pipe := func(t *testing.T) *os.File {
		t.Helper()
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { r.Close() })
		if _, err := w.WriteString(plantedKey + "\n"); err != nil {
			t.Fatal(err)
		}
		w.Close()
		return r
	}
	enter := func(t *testing.T, in *os.File) (*cli, int, string, string) {
		t.Helper()
		c := newCLI(t)
		var out, errs bytes.Buffer
		code := operate(t.Context(), []string{"key", "enter", "image-prepaid"}, streams{stdin: in, stdout: &out, stderr: &errs},
			c.h, c.l, cliOptions{})
		noLeak(t, "key enter", out.String(), errs.String())
		return c, code, out.String(), errs.String()
	}

	t.Run("a pipe is read", func(t *testing.T) {
		c, code, _, errs := enter(t, pipe(t))
		if code != 0 || c.keys.held()["image-prepaid"] != plantedKey {
			t.Fatalf("exit %d, %q", code, errs)
		}
	})
	for name, open := range map[string]func(t *testing.T) *os.File{
		"a query that fails otherwise": func(t *testing.T) *os.File {
			getTermios = func(int) (syscall.Termios, error) { return syscall.Termios{}, syscall.EIO }
			t.Cleanup(func() { getTermios = termios })
			return pipe(t)
		},
		"a character device": func(t *testing.T) *os.File {
			f, err := os.Open(os.DevNull)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { f.Close() })
			return f
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, code, out, errs := enter(t, open(t))
			if code != 1 || out != "" || !strings.Contains(errs, "refused: standard input may be a terminal") {
				t.Fatalf("exit %d, %q %q", code, out, errs)
			}
			if held := c.keys.held(); len(held) != 0 {
				t.Fatal("a key was sent")
			}
		})
	}
}

// The third review: key enter set the terminal's settings with the echo off
// and read the key without looking whether the change took. It now reads the
// settings back: a terminal still echoing is put back as it was, and nothing
// is read or sent.
func TestKeyEnterEchoStillOn(t *testing.T) {
	in, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close() })
	if _, err := w.WriteString(plantedKey + "\n"); err != nil {
		t.Fatal(err)
	}
	w.Close()
	// A terminal that takes every change and keeps echoing.
	echoing := syscall.Termios{Lflag: syscall.ECHO | syscall.ICANON}
	var set []syscall.Termios
	getTermios = func(int) (syscall.Termios, error) { return echoing, nil }
	putTermios = func(_ int, t *syscall.Termios) error {
		set = append(set, *t)
		return nil
	}
	t.Cleanup(func() { getTermios, putTermios = termios, setTermios })
	c := newCLI(t)
	var out, errs bytes.Buffer
	code := operate(t.Context(), []string{"key", "enter", "image-prepaid"}, streams{stdin: in, stdout: &out, stderr: &errs},
		c.h, c.l, cliOptions{})
	noLeak(t, "key enter", out.String(), errs.String())
	if code != 1 || out.Len() != 0 || !strings.Contains(errs.String(), "refused: the terminal's echo is still on") ||
		strings.Contains(errs.String(), "(not shown)") {
		t.Fatalf("exit %d, %q %q", code, out.String(), errs.String())
	}
	if held := c.keys.held(); len(held) != 0 {
		t.Fatal("a key was sent")
	}
	if len(set) != 2 || set[0].Lflag&syscall.ECHO != 0 || set[1] != echoing {
		t.Fatalf("the settings set were %+v, want the echo off and then the terminal as it was", set)
	}
	rest, err := io.ReadAll(in)
	if err != nil || string(rest) != plantedKey+"\n" {
		t.Fatal("the input was read")
	}
}

// Item 6 of the third review: key entry turned the echo back on by putting
// back the whole of the settings it found, so a change another program made
// to the terminal while the key was read was undone. It now reads the
// settings as they are and turns back on only the echo bits it cleared.
func TestKeyEnterRestoresOnlyTheEcho(t *testing.T) {
	in, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); w.Close() })
	if _, err := w.WriteString(plantedKey + "\n"); err != nil {
		t.Fatal(err)
	}
	// The terminal echoes, but not the kill character; while the key is
	// read, another program turns on input translation and turns off
	// canonical mode.
	current := syscall.Termios{Lflag: syscall.ECHO | syscall.ECHOE | syscall.ICANON}
	puts := 0
	getTermios = func(int) (syscall.Termios, error) { return current, nil }
	putTermios = func(_ int, t *syscall.Termios) error {
		current = *t
		if puts++; puts == 1 {
			current.Iflag |= syscall.ICRNL
			current.Lflag &^= syscall.ICANON
		}
		return nil
	}
	t.Cleanup(func() { getTermios, putTermios = termios, setTermios })
	key, err := keyFrom(t.Context(), in, io.Discard, "sample")
	if err != nil || string(key) != plantedKey {
		t.Fatalf("keyFrom answered %d bytes and %v", len(key), err)
	}
	if puts != 2 {
		t.Fatalf("the settings were set %d times, want twice", puts)
	}
	if want := uint32(syscall.ECHO | syscall.ECHOE); current.Lflag&(syscall.ECHO|syscall.ECHOE|syscall.ECHOK|syscall.ECHONL) != want {
		t.Fatalf("the echo bits after the entry are %#o, want %#o, as before it", current.Lflag, want)
	}
	if current.Iflag&syscall.ICRNL == 0 || current.Lflag&syscall.ICANON != 0 {
		t.Fatalf("the other program's change was undone: input modes %#o, local modes %#o", current.Iflag, current.Lflag)
	}
}

func TestRestoreEchoInterruptedQuery(t *testing.T) {
	saved := syscall.Termios{Lflag: syscall.ICANON | syscall.ECHOE}
	changed := syscall.Termios{Iflag: syscall.ICRNL, Lflag: syscall.ECHOK}
	for _, persistent := range []bool{false, true} {
		t.Run(fmt.Sprintf("persistent=%t", persistent), func(t *testing.T) {
			queries := 0
			getTermios = func(int) (syscall.Termios, error) {
				queries++
				if queries > 10 {
					t.Fatal("cleanup did not bound its retries")
				}
				if persistent || queries == 1 {
					return syscall.Termios{}, syscall.EINTR
				}
				return changed, nil
			}
			var restored syscall.Termios
			putTermios = func(_ int, attrs *syscall.Termios) error {
				restored = *attrs
				return nil
			}
			t.Cleanup(func() { getTermios, putTermios = termios, setTermios })
			restoreEcho(-1, saved)
			want := changed
			want.Lflag |= saved.Lflag & echoBits
			if persistent {
				want = saved
			}
			if queries < 2 || restored != want {
				t.Fatalf("after %d queries restored %+v, want %+v", queries, restored, want)
			}
		})
	}
}

func TestKeyEnterRefusesNewlineEcho(t *testing.T) {
	in, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	defer w.Close()
	if _, err := w.WriteString("sample\n"); err != nil {
		t.Fatal(err)
	}
	saved := syscall.Termios{Lflag: syscall.ECHO | syscall.ECHONL | syscall.ICANON}
	current := saved
	getTermios = func(int) (syscall.Termios, error) { return current, nil }
	putTermios = func(_ int, attrs *syscall.Termios) error {
		current = *attrs
		current.Lflag |= syscall.ECHONL // This terminal keeps echoing newlines.
		return nil
	}
	t.Cleanup(func() { getTermios, putTermios = termios, setTermios })
	var prompt bytes.Buffer
	key, err := keyFrom(t.Context(), in, &prompt, "sample")
	if err == nil || len(key) != 0 || prompt.Len() != 0 || current != saved {
		t.Fatalf("newline echo: key length %d, error %v, prompt length %d, flags %#x",
			len(key), err, prompt.Len(), current.Lflag)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if rest, err := io.ReadAll(in); err != nil || string(rest) != "sample\n" {
		t.Fatalf("refusal left %d input bytes, error %v", len(rest), err)
	}
}

// key list prints the labels on file, a folder of the broker's account
// only, and refuses a folder that is not.
func TestKeyList(t *testing.T) {
	c := newCLI(t)
	if code, out, errs := c.run(nil, "key", "list"); code != 0 || out != "no key is on file\n" || errs != "" {
		t.Fatalf("no folder: exit %d, %q %q", code, out, errs)
	}
	if _, err := os.Stat(filepath.Join(c.l.RenderStateDir, credstore.DirName)); !os.IsNotExist(err) {
		t.Fatalf("key list made the credentials folder: %v", err)
	}
	creds := filepath.Join(c.l.RenderStateDir, credstore.DirName)
	if err := os.Mkdir(creds, 0o700); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := c.run(nil, "key", "list"); code != 0 || out != "no key is on file\n" {
		t.Fatalf("an empty folder: exit %d, %q", code, out)
	}
	for _, name := range []string{"video-prepaid", "image-prepaid", "image-prepaid.new"} {
		// A key file the command may not read: it never opens one.
		if err := os.WriteFile(filepath.Join(creds, name), []byte(plantedKey), 0o000); err != nil {
			t.Fatal(err)
		}
	}
	if code, out, errs := c.run(nil, "key", "list"); code != 0 || out != "image-prepaid\nvideo-prepaid\n" || errs != "" {
		t.Fatalf("labels: exit %d, %q %q", code, out, errs)
	}

	refused := func(what, want string) {
		t.Helper()
		code, out, errs := c.run(nil, "key", "list")
		if code != 1 || out != "" || !strings.Contains(errs, want) {
			t.Errorf("%s: exit %d, %q %q", what, code, out, errs)
		}
	}
	c.h.users[c.l.RenderUser] = self() + 1
	refused("another account's folder", "not the broker's account")
	c.h.users[c.l.RenderUser] = self()
	os.Chmod(creds, 0o750)
	refused("a credentials folder others may enter", "mode 0750")
	os.Chmod(creds, 0o700)
	os.Chmod(c.l.RenderStateDir, 0o750)
	refused("a state folder others may enter", "mode 0750")
	os.Chmod(c.l.RenderStateDir, 0o700)
	if err := os.WriteFile(filepath.Join(creds, "Not.A.Label"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	refused("a name that is not a label", "not a label")
	os.Remove(filepath.Join(creds, "Not.A.Label"))
	link := filepath.Join(t.TempDir(), "state-link")
	if err := os.Symlink(c.l.RenderStateDir, link); err != nil {
		t.Fatal(err)
	}
	c.l.RenderStateDir = link
	refused("a linked state folder", "a link")
}
