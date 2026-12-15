package devstandin

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"ataniq/internal/renderbroker/diskstore"
	"ataniq/internal/renderbroker/packfs"
	"ataniq/internal/renderbroker/rbstate"
	"ataniq/internal/renderbroker/rbvector"
)

// The tests drive the broker's core in process: the store and the witness
// in private temporary folders (diskstore), the pack from a temporary packs
// folder (packfs), the vector signer and a fixed clock. The records are the
// signed qualification, envelope and launch of the vendored vector
// flux-3-1/01-valid-request; the stand-in answers in place of its scripted
// provider. Nothing reaches a network, a resolver or a service.

const vector = "../testdata/render-broker/vectors/flux-3-1/01-valid-request.json"

const fixturePack = "../testdata/render-broker/vectors/flux-3-1/pack-fixture/generator.json"

// clock is the broker's clock, set per event.
type clock struct{ now string }

func (c *clock) Now() string { return c.now }

// recorder counts the requests the broker sends through the stand-in.
type recorder struct {
	t    *Transport
	sent []rbstate.Request
}

func (r *recorder) Send(req rbstate.Request) (rbstate.Response, error) {
	r.sent = append(r.sent, req)
	return r.t.Send(req)
}

type vectorCase struct {
	Inputs struct {
		Broker json.RawMessage `json:"broker"`
		Events []struct {
			Kind   string          `json:"kind"`
			Now    string          `json:"now"`
			Record json.RawMessage `json:"record"`
		} `json:"events"`
	} `json:"inputs"`
}

// privateDir is a new folder of mode 0700.
func privateDir(t *testing.T, parent, name string) string {
	t.Helper()
	dir := filepath.Join(parent, name)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// packs installs the fixture pack in a temporary packs folder and loads it
// as the service does, owned by the test's user.
func packs(t *testing.T) map[string]fs.FS {
	t.Helper()
	data, err := os.ReadFile(fixturePack)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	dir := filepath.Join(root, "packs")
	pack := filepath.Join(dir, "pack-fixture")
	for _, d := range []string{dir, pack} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(pack, "generator.json")
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := packfs.Options{Owner: uint32(os.Geteuid())}.LoadRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r.FS()
}

// TestLaunchSettles runs the vector's qualification, registration and
// launch with the stand-in as the provider: one submit, a pending poll, a
// ready poll and one fetch, and a settled receipt with complete delivery,
// provider-reported usage that agrees with the derived unit, and the
// fetched output published.
func TestLaunchSettles(t *testing.T) {
	raw, err := os.ReadFile(vector)
	if err != nil {
		t.Fatal(err)
	}
	var c vectorCase
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	var config rbstate.Config
	if err := json.Unmarshal(c.Inputs.Broker, &config); err != nil {
		t.Fatal(err)
	}

	state := privateDir(t, t.TempDir(), "state")
	store, err := diskstore.OpenStore(state)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	witness, err := diskstore.OpenWitness(privateDir(t, t.TempDir(), "witness"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { witness.Close() })
	s, w, err := rbstate.NewDomains(config)
	if err != nil {
		t.Fatal(err)
	}
	sw, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	ww, err := w.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := witness.SaveWitness(ww, rbstate.Evidence{}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveStore(sw); err != nil {
		t.Fatal(err)
	}

	fsys := packs(t)
	standIn, err := New(fsys, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := standIn.Packs(); len(got) != 1 || got[0] != "pack-fixture" {
		t.Fatalf("the stand-in answers for %v, want the fixture pack", got)
	}
	via := &recorder{t: standIn}
	now := &clock{now: c.Inputs.Events[0].Now}
	b := rbstate.New(rbstate.Deps{Store: store, Witness: witness, Clock: now, Signer: rbvector.VectorSigner(),
		Packs: fsys, Transport: via})
	if a := b.Restart(); b.Down() {
		t.Fatalf("the broker is down after its startup: %+v", a)
	}

	var last rbstate.Answer
	for _, e := range c.Inputs.Events {
		now.now = e.Now
		switch e.Kind {
		case "qualify":
			last = b.Qualify(e.Record)
		case "register":
			last = b.Register(e.Record)
		case "launch":
			last = b.Launch(e.Record, false)
		default:
			t.Fatalf("the vector has an event %q", e.Kind)
		}
		if last.Code != nil || last.Err != nil {
			t.Fatalf("%s answered %s, code %s: %v", e.Kind, last.Kind, codeText(last), last.Err)
		}
	}

	var ops []string
	for _, r := range via.sent {
		ops = append(ops, r.Op)
	}
	if got := strings.Join(ops, " "); got != "submit poll poll fetch" {
		t.Fatalf("the broker sent %q, want a submit, a pending and a ready poll and a fetch", got)
	}
	if last.Kind != "receipt" || len(last.Receipts) != 1 {
		t.Fatalf("the launch answered %s with %d receipts, want one receipt", last.Kind, len(last.Receipts))
	}
	var receipt struct {
		Status   string `json:"status"`
		Code     any    `json:"code"`
		Delivery string `json:"delivery"`
		Cost     struct {
			Value string `json:"value"`
			Valid bool   `json:"valid"`
		} `json:"cost"`
		Units struct {
			Derived, Settled, Overrun, Reserved int64
		} `json:"units"`
		Usage struct {
			Source string `json:"source"`
		} `json:"usage"`
		Outputs []struct {
			MediaType string `json:"media_type"`
			Size      int64  `json:"size"`
		} `json:"outputs"`
	}
	if err := json.Unmarshal(last.Receipts[0], &receipt); err != nil {
		t.Fatal(err)
	}
	switch {
	case receipt.Status != "settled" || receipt.Code != nil || receipt.Delivery != "complete":
		t.Fatalf("receipt %s, code %v, delivery %s; want settled, no code, complete", receipt.Status, receipt.Code, receipt.Delivery)
	case receipt.Usage.Source != "provider-reported" || receipt.Cost.Value != "3" || !receipt.Cost.Valid:
		t.Fatalf("usage %s with cost %+v, want the provider's cost of 3 credits", receipt.Usage.Source, receipt.Cost)
	case receipt.Units.Derived != 1 || receipt.Units.Settled != 1 || receipt.Units.Overrun != 0 || receipt.Units.Reserved != 0:
		t.Fatalf("units %+v, want one derived and settled, none over or reserved", receipt.Units)
	case len(receipt.Outputs) != 1 || receipt.Outputs[0].MediaType != "image/png" || receipt.Outputs[0].Size == 0:
		t.Fatalf("outputs %+v, want one image/png", receipt.Outputs)
	}
}

// exchange is the fixture pack's exchange as the core sends it.
var (
	xKey  = "x-key"
	jsonT = "application/json"
)

func fixtureStandIn(t *testing.T, o Options) *Transport {
	t.Helper()
	data, err := os.ReadFile(fixturePack)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(map[string]fs.FS{
		"flux": fstest.MapFS{"generator.json": {Data: data}},
		"junk": fstest.MapFS{"generator.json": {Data: []byte(`{"rules": "generator-rules/0"}`)}},
		"none": fstest.MapFS{},
	}, o)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Packs(); len(got) != 1 || got[0] != "flux" {
		t.Fatalf("the stand-in answers for %v, want only the supported pack", got)
	}
	return s
}

func submit(t *testing.T, s *Transport, body string) (id, poll string) {
	t.Helper()
	resp, err := s.Send(rbstate.Request{Op: "submit", Method: "POST", URL: "https://api.bfl.ai/v1/flux-3.1-quality",
		AuthHeader: &xKey, ContentType: &jsonT, Body: []byte(body)})
	if err != nil || resp.Status != 200 {
		t.Fatalf("submit answered %d %s: %v", resp.Status, resp.Body, err)
	}
	var out struct {
		ID         string `json:"id"`
		PollingURL string `json:"polling_url"`
	}
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		t.Fatal(err)
	}
	return out.ID, out.PollingURL
}

func pollOnce(t *testing.T, s *Transport, address string) map[string]json.RawMessage {
	t.Helper()
	resp, err := s.Send(rbstate.Request{Op: "poll", Method: "GET", URL: address, AuthHeader: &xKey})
	if err != nil || resp.Status != 200 {
		t.Fatalf("poll answered %d %s: %v", resp.Status, resp.Body, err)
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// Two pending polls when asked, then ready with one address per image on
// the chosen download host, and the usage of two tier-2 images; each
// address fetches a body of the format's type.
func TestPendingThenReady(t *testing.T) {
	s := fixtureStandIn(t, Options{PendingPolls: 2, DownloadHost: "download-2.test.invalid"})
	id, poll := submit(t, s, `{"prompt":"p","num_images":2,"width":1536,"height":1024,"output_format":"jpeg"}`)
	if want := "https://api.bfl.ai/v1/get_result?id=" + id; poll != want {
		t.Fatalf("polling_url %s, want %s", poll, want)
	}
	for i := 0; i < 2; i++ {
		if got := string(pollOnce(t, s, poll)["status"]); got != `"Pending"` {
			t.Fatalf("poll %d status %s, want Pending", i+1, got)
		}
	}
	ready := pollOnce(t, s, poll)
	if string(ready["status"]) != `"Ready"` || string(ready["cost"]) != "12" || string(ready["output_mp"]) != "3.15" {
		t.Fatalf("ready answer %v, want Ready, cost 12 (2 images of tier 2 at 3 credits) and 3.15 megapixels", ready)
	}
	var result struct{ Samples []string }
	if err := json.Unmarshal(ready["result"], &result); err != nil || len(result.Samples) != 2 {
		t.Fatalf("result %s: %v", ready["result"], err)
	}
	for _, address := range result.Samples {
		if !strings.HasPrefix(address, "https://download-2.test.invalid/stand-in/") {
			t.Fatalf("result address %s is not on the chosen download host", address)
		}
		resp, err := s.Send(rbstate.Request{Op: "fetch", Method: "GET", URL: address})
		if err != nil || resp.Status != 200 || resp.MediaType != "image/jpeg" || !strings.HasPrefix(string(resp.Body), "\xff\xd8\xff") {
			t.Fatalf("fetch of %s answered %d %s: %v", address, resp.Status, resp.MediaType, err)
		}
	}
}

// A job of an earlier process, which a restarted broker polls, is ready at
// once; one this process does not know the shape of is not found.
func TestEarlierProcessJob(t *testing.T) {
	first := fixtureStandIn(t, Options{})
	_, poll := submit(t, first, `{"prompt":"p","num_images":1,"width":1024,"height":1024,"output_format":"png"}`)
	second := fixtureStandIn(t, Options{})
	if got := string(pollOnce(t, second, poll)["status"]); got != `"Ready"` {
		t.Fatalf("an earlier process's job answered %s, want Ready", got)
	}
	for _, address := range []string{
		"https://api.bfl.ai/v1/get_result?id=job-0001",
		"https://api.bfl.ai/v1/get_result?id=standin-000000000000-01-1x1024x1024-png",
		"https://api.bfl.ai/v1/get_result?id=standin-000000000000-1-1x1024x1024-gif",
	} {
		resp, err := second.Send(rbstate.Request{Op: "poll", Method: "GET", URL: address, AuthHeader: &xKey})
		if err != nil || resp.Status != 404 {
			t.Errorf("poll of %s answered %d: %v, want 404", address, resp.Status, err)
		}
	}
}

// What the stand-in does not take: a credential on a fetch, no key header
// on a submit, a wrong method, an address that is not plain https; and an
// endpoint or body it does not know.
func TestRefusals(t *testing.T) {
	s := fixtureStandIn(t, Options{})
	other := "authorization"
	for name, r := range map[string]rbstate.Request{
		"fetch with a key":   {Op: "fetch", Method: "GET", URL: "https://download-1.test.invalid/stand-in/x/1", AuthHeader: &xKey},
		"submit without key": {Op: "submit", Method: "POST", URL: "https://api.bfl.ai/v1/flux-3.1-quality", Body: []byte(`{}`)},
		"submit, other key":  {Op: "submit", Method: "POST", URL: "https://api.bfl.ai/v1/flux-3.1-quality", AuthHeader: &other, Body: []byte(`{}`)},
		"poll by POST":       {Op: "poll", Method: "POST", URL: "https://api.bfl.ai/v1/get_result?id=x", AuthHeader: &xKey},
		"plain http":         {Op: "submit", Method: "POST", URL: "http://api.bfl.ai/v1/flux-3.1-quality", AuthHeader: &xKey},
		"a port":             {Op: "submit", Method: "POST", URL: "https://api.bfl.ai:8443/v1/flux-3.1-quality", AuthHeader: &xKey},
		"an unknown step":    {Op: "delete", Method: "GET", URL: "https://api.bfl.ai/v1/get_result?id=x"},
	} {
		if _, err := s.Send(r); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: err %v, want ErrRefused", name, err)
		}
	}
	for name, c := range map[string]struct {
		r    rbstate.Request
		want int
	}{
		"unknown host":      {rbstate.Request{Op: "submit", Method: "POST", URL: "https://elsewhere.test.invalid/v1/flux-3.1-quality", AuthHeader: &xKey}, 404},
		"unknown path":      {rbstate.Request{Op: "submit", Method: "POST", URL: "https://api.bfl.ai/v2/other", AuthHeader: &xKey}, 404},
		"unreadable body":   {rbstate.Request{Op: "submit", Method: "POST", URL: "https://api.bfl.ai/v1/flux-3.1-quality", AuthHeader: &xKey, Body: []byte(`[1]`)}, 422},
		"unknown format":    {rbstate.Request{Op: "submit", Method: "POST", URL: "https://api.bfl.ai/v1/flux-3.1-quality", AuthHeader: &xKey, Body: []byte(`{"num_images":1,"width":64,"height":64,"output_format":"gif"}`)}, 422},
		"unknown result":    {rbstate.Request{Op: "fetch", Method: "GET", URL: "https://download-1.test.invalid/stand-in/nothing/1"}, 404},
		"other result host": {rbstate.Request{Op: "fetch", Method: "GET", URL: "https://download-2.test.invalid/stand-in/standin-000000000000-1-1x64x64-png/1"}, 404},
	} {
		resp, err := s.Send(c.r)
		if err != nil || resp.Status != c.want {
			t.Errorf("%s: answered %d: %v, want %d", name, resp.Status, err, c.want)
		}
	}
	if _, err := New(nil, Options{DownloadHost: "Not A Host"}); err == nil {
		t.Error("New took a download host that is not a host name")
	}
}

func codeText(a rbstate.Answer) string {
	if a.Code == nil {
		return "none"
	}
	return string(*a.Code)
}
