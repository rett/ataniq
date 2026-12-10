package rbvector

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"ataniq/internal/renderbroker/rbjson"
)

type boundaryBroker struct {
	nullBroker
	f     *Fakes
	trace []string
}

func (b *boundaryBroker) write() {
	b.trace = append(b.trace, "prepare")
	b.f.Transport.Checkpoint("after-prepare")
	b.trace = append(b.trace, "store")
	b.f.Transport.Checkpoint("after-store")
}

func (b *boundaryBroker) Launch(Object, bool) Reply {
	b.write()
	if b.f.Transport.SuspendBeforeFetch() {
		return emptyReply("polling")
	}
	_, _, err := b.f.Transport.Send(Request{Op: "submit"})
	if err != nil {
		return refused()
	}
	b.trace = append(b.trace, "record")
	b.f.Transport.Checkpoint("after-record")
	return emptyReply("receipt")
}

func (b *boundaryBroker) Release(Object) Reply { b.write(); return emptyReply("receipt") }
func (b *boundaryBroker) Crash()               { b.trace = append(b.trace, "crash") }

func TestVectorParseCrashBoundaries(t *testing.T) {
	for _, tt := range []struct {
		name    string
		steps   []Step
		release string
		trace   []string
		answer  string
		sends   int
	}{
		{"before-send", []Step{{Op: "crash"}}, "", []string{"prepare", "store", "crash"}, "crash", 0},
		{"after-send", []Step{{Op: "submit", Crash: "after-send"}}, "", []string{"prepare", "store", "crash"}, "crash", 1},
		{"after-record", []Step{{Op: "submit", Crash: "after-record"}}, "", []string{"prepare", "store", "record", "crash"}, "crash", 1},
		{"prepare", []Step{{Op: "crash", At: "prepare"}}, "", []string{"prepare", "crash"}, "crash", 0},
		{"after-store", []Step{{Op: "crash", At: "after-store"}}, "", []string{"prepare", "store", "crash"}, "crash", 0},
		{"suspend", []Step{{Op: "suspend"}}, "", []string{"prepare", "store"}, "polling", 0},
		{"release-prepare", nil, "after-prepare", []string{"prepare", "crash"}, "crash", 0},
		{"release-store", nil, "after-store", []string{"prepare", "store", "crash"}, "crash", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := Event{Kind: "launch", Provider: tt.steps, ReleaseCrash: tt.release}
			if tt.release != "" {
				e.Kind = "release"
			}
			b := &boundaryBroker{f: &Fakes{}}
			b.f.begin(e)
			r := dispatch(b, e)
			if r.Answer != tt.answer || len(b.f.Transport.outbound) != tt.sends || !slices.Equal(b.trace, tt.trace) {
				t.Fatalf("got answer %s, %d sends, trace %v", r.Answer, len(b.f.Transport.outbound), b.trace)
			}
		})
	}
}

func TestVectorParseTransport(t *testing.T) {
	transport := Transport{steps: []Step{
		{Op: "submit", Event: "connection-lost-after-send"},
		{Op: "poll", Event: "wall-clock-exceeded"},
		{Op: "poll", Response: Object{"status": int64(200)}},
	}}
	auth, ct := "x-key", "application/json"
	req := Request{Op: "submit", Method: "POST", URL: "https://example.invalid/jobs", AuthHeader: &auth, ContentType: &ct, Body: []byte("{}")}
	if _, ev, err := transport.Send(req); err != nil || ev != "connection-lost-after-send" {
		t.Fatalf("submit: %s, %v", ev, err)
	}
	auth = "changed"
	if _, ev, err := transport.Send(Request{Op: "poll"}); err != nil || ev != "wall-clock-exceeded" {
		t.Fatalf("deadline: %s, %v", ev, err)
	}
	if res, _, err := transport.Send(Request{Op: "poll"}); err != nil || res["status"] != int64(200) {
		t.Fatalf("poll: %v, %v", res, err)
	}
	if len(transport.outbound) != 2 {
		t.Fatalf("%d sends", len(transport.outbound))
	}
	want := Object{"op": "submit", "method": "POST", "url": "https://example.invalid/jobs", "auth_header": "x-key", "content_type": "application/json", "body_sha256": rbjson.ByteDigest([]byte("{}"))}
	if err := compareObjects(want, transport.outbound[0]); err != nil {
		t.Fatal(err)
	}
	if _, _, err := transport.Send(req); err == nil {
		t.Fatal("accepted an extra send")
	}
	transport = Transport{steps: []Step{{Op: "poll"}}}
	if _, _, err := transport.Send(req); err == nil {
		t.Fatal("accepted out-of-order submit")
	}
}

type clockBroker struct {
	nullBroker
	f     *Fakes
	times []string
}

func (b *clockBroker) Operator(Object) Reply {
	b.times = append(b.times, b.f.Clock.Now())
	return emptyReply("ok")
}

func TestVectorParseDrive(t *testing.T) {
	c := loadCase(t, "01-valid-request", filepath.Join(vectors, "flux-3-1/01-valid-request.json"))
	ack := c.Answers[1]["ack"].(Object)
	wire, err := json.Marshal(ack)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := rbjson.RecordBytes(wire)
	if err != nil {
		t.Fatal(err)
	}
	signer := VectorSigner()
	sig, err := signer.Sign(msg)
	if err != nil || signer.KeyID() != ack["broker_key_id"] {
		t.Fatalf("vector key: %s, %v", signer.KeyID(), err)
	}
	if err := compareObjects(ack["signature"].(Object), sig); err != nil {
		t.Fatal(err)
	}

	// A passing unsigned case exercises the same driver as expected failures,
	// including two independent observations of a clock moving backwards.
	want := c.Answers[0]
	want["answer"] = "ok"
	now := []string{c.Events[1].Now, c.Events[0].Now}
	c.Events = nil
	c.Answers = nil
	for _, ts := range now {
		c.Events = append(c.Events, Event{Kind: "operator", Now: ts, Params: Object{"key_entries": Object{}}})
		c.Answers = append(c.Answers, want)
	}
	var b clockBroker
	err = RunBroker(c, func(_ Object, _ []string, f *Fakes) Broker { b.f = f; return &b })
	if err != nil || !slices.Equal(b.times, now) {
		t.Fatalf("drive: %v, times %v", err, b.times)
	}
}
