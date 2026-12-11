package ipc

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"ataniq/internal/renderbroker/rbstate"
)

// An answer without its optional members encodes them as null, an empty
// history stays distinct from none, and the reply is canonical.
func TestAnswerRoundTrip(t *testing.T) {
	for _, a := range []rbstate.Answer{
		rbstate.Refuse("BROKER_DOWN"),
		{Kind: "history", Receipts: []json.RawMessage{}, Returned: []int64{}, History: []json.RawMessage{}},
		{Kind: "ok"},
	} {
		body, err := EncodeAnswer(a)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parseBody(body); err != nil {
			t.Fatalf("%s is not canonical: %v", body, err)
		}
		r, err := DecodeReply(body)
		if err != nil {
			t.Fatal(err)
		}
		if (r.Answer.History == nil) != (a.History == nil) {
			t.Fatalf("history %v, want %v", r.Answer.History, a.History)
		}
		if r.Answer.Kind != a.Kind || (a.Code == nil) != (r.Answer.Code == nil) || len(r.Answer.Receipts) != 0 {
			t.Fatalf("answer = %+v, want %+v", r.Answer, a)
		}
	}
}

func TestDecodeReplyRefuses(t *testing.T) {
	good, err := EncodeAnswer(rbstate.Refuse("BROKER_DOWN"))
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string][]byte{
		"unknown kind":   bytes.Replace(good, []byte(`"kind":"answer"`), []byte(`"kind":"other"`), 1),
		"missing member": bytes.Replace(good, []byte(`"ack":null,`), nil, 1),
		"bad receipts":   bytes.Replace(good, []byte(`"receipts":[]`), []byte(`"receipts":[1]`), 1),
		"bad returned":   bytes.Replace(good, []byte(`"returned":[]`), []byte(`"returned":["1"]`), 1),
	} {
		if bytes.Equal(body, good) {
			t.Fatalf("%s: the case did not change the reply", name)
		}
		if _, err := DecodeReply(body); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

type interruptedBody struct {
	dst []byte
	err error
}

func (r *interruptedBody) Read(p []byte) (int, error) {
	r.dst = p
	return copy(p, "sample"), r.err
}

func TestFrameClearsPartialBody(t *testing.T) {
	for _, cause := range []error{io.EOF, io.ErrClosedPipe} {
		r := &interruptedBody{err: cause}
		wire := io.MultiReader(bytes.NewReader([]byte{0, 0, 0, 32}), r)
		body, err := readFrame(wire, 32, nil)
		want := cause
		if cause == io.EOF {
			want = io.ErrUnexpectedEOF
		}
		if body != nil || err != want {
			t.Fatalf("partial read returned %d bytes and %v, want nil and %v", len(body), err, want)
		}
		if !bytes.Equal(r.dst, make([]byte, 32)) {
			t.Errorf("partial body was not cleared after %v", cause)
		}
	}
}

func TestFrames(t *testing.T) {
	var b bytes.Buffer
	if err := WriteFrame(&b, []byte("{}"), 2); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b.Bytes(), []byte{0, 0, 0, 2, '{', '}'}) {
		t.Fatalf("frame = %v", b.Bytes())
	}
	if err := WriteFrame(&b, []byte("{}"), 1); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over the limit: %v", err)
	}
	if err := WriteFrame(&b, nil, 1); !errors.Is(err, ErrMalformed) {
		t.Fatalf("empty: %v", err)
	}
	if _, err := readFrame(bytes.NewReader([]byte{0, 0}), 10, nil); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("short header: %v", err)
	}
	if _, err := readFrame(bytes.NewReader([]byte{0, 0, 0, 3, '{'}), 10, nil); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("short body: %v", err)
	}
	if _, err := readFrame(bytes.NewReader(nil), 10, nil); !errors.Is(err, io.EOF) {
		t.Fatalf("nothing: %v", err)
	}
	if _, err := readFrame(bytes.NewReader([]byte{0xff, 0xff, 0xff, 0xff}), 10, nil); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("huge: %v", err)
	}
}

// A request decodes to what was encoded, with every record's bytes as they
// were.
func TestRequestRoundTrip(t *testing.T) {
	r := Request{Kind: KindImport, Project: "alpha", Role: "gate", EnvelopeID: "env", Receipts: [][]byte{[]byte(" {} "), []byte("\x00")}}
	body, err := EncodeRequest(r, Gate)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeRequest(body, Gate)
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != r.Kind || got.Project != r.Project || got.Role != r.Role || got.EnvelopeID != r.EnvelopeID ||
		len(got.Receipts) != 2 || !bytes.Equal(got.Receipts[0], r.Receipts[0]) || !bytes.Equal(got.Receipts[1], r.Receipts[1]) {
		t.Fatalf("decoded %+v, want %+v", got, r)
	}
	// The operator socket carries no binding: a gate body is malformed there.
	if _, err := DecodeRequest(body, Operator); !errors.Is(err, ErrMalformed) {
		t.Fatalf("a bound request on the operator socket: %v", err)
	}
}

// ReadFrameBy holds one deadline for the whole frame: a first byte that
// comes in time does not start a new wait for the rest.
func TestReadFrameByOneDeadline(t *testing.T) {
	c, peer := net.Pipe()
	defer c.Close()
	defer peer.Close()
	go func() {
		peer.Write([]byte{0})
		time.Sleep(400 * time.Millisecond)
		peer.Write([]byte{0, 0, 2, '{', '}'})
	}()
	start := time.Now()
	_, err := ReadFrameBy(c, 64, start.Add(200*time.Millisecond))
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("a frame whose rest comes after the deadline: %v", err)
	}
	if d := time.Since(start); d >= 400*time.Millisecond {
		t.Fatalf("the read waited %v, past its deadline", d)
	}
}
