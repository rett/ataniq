package frame

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

type inner struct {
	X string `json:"x"`
}

type sample struct {
	A string   `json:"a"`
	B Counter  `json:"b"`
	C *string  `json:"c"`
	D []string `json:"d"`
	E *inner   `json:"e,omitempty"`
}

func TestFrameRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	body := []byte(`{"a":"x"}`)
	if err := Write(&buf, 7, body, MaxFrame); err != nil {
		t.Fatal(err)
	}
	want := append([]byte{0, 0, 0, byte(2 + len(body)), Version, 7}, body...)
	if !bytes.Equal(buf.Bytes(), want) {
		t.Fatalf("wire bytes %x, want %x", buf.Bytes(), want)
	}
	got, err := Read(&buf, MaxFrame)
	if err != nil || got.Kind != 7 || !bytes.Equal(got.Body, body) {
		t.Fatalf("read: %+v, %v", got, err)
	}
	if _, err := Read(&buf, MaxFrame); err != io.EOF {
		t.Fatalf("empty stream: %v", err)
	}
	// An empty body is a frame of exactly the two prefix bytes.
	buf.Reset()
	if err := Write(&buf, 1, nil, MaxFrame); err != nil {
		t.Fatal(err)
	}
	if got, err := Read(&buf, MaxFrame); err != nil || len(got.Body) != 0 {
		t.Fatalf("empty body: %+v, %v", got, err)
	}
}

func TestFrameRefusals(t *testing.T) {
	header := func(n uint32, rest ...byte) []byte {
		return append(binary.BigEndian.AppendUint32(nil, n), rest...)
	}
	t.Run("OversizeBeforeAllocation", func(t *testing.T) {
		// Only the four length bytes exist; a reader that tried to take the
		// payload would get an unexpected EOF, not ErrTooLarge.
		r := bytes.NewReader(header(1 << 30))
		if _, err := Read(r, MaxFrame); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("1 GiB: %v", err)
		}
		if r.Len() != 0 {
			t.Fatalf("%d bytes left", r.Len())
		}
		if _, err := Read(bytes.NewReader(header(MaxFrame+1)), MaxFrame); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("one over: %v", err)
		}
		if _, err := Read(bytes.NewReader(append(header(MaxFrame), Version, 1)), MaxFrame); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("exactly the limit but cut: %v", err)
		}
		// The large limit is a separate argument, not a different default.
		if _, err := Read(bytes.NewReader(header(MaxFrame+1)), MaxLarge); errors.Is(err, ErrTooLarge) {
			t.Fatalf("the large limit refused 64 KiB + 1: %v", err)
		}
		if err := Write(io.Discard, 1, make([]byte, MaxFrame-1), MaxFrame); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("write over the limit: %v", err)
		}
		if err := Write(io.Discard, 1, make([]byte, MaxFrame-2), MaxFrame); err != nil {
			t.Fatalf("write at the limit: %v", err)
		}
	})
	t.Run("Malformed", func(t *testing.T) {
		for name, tc := range map[string]struct {
			in   []byte
			want error
		}{
			"zero length":     {header(0), ErrMalformed},
			"one byte":        {header(1, Version), ErrMalformed},
			"version 0":       {header(2, 0, 1), ErrVersion},
			"version 2":       {header(2, 2, 1), ErrVersion},
			"cut header":      {[]byte{0, 0}, io.ErrUnexpectedEOF},
			"cut payload":     {header(10, Version, 1, 'x'), io.ErrUnexpectedEOF},
			"no bytes at all": {nil, io.EOF},
		} {
			if _, err := Read(bytes.NewReader(tc.in), MaxFrame); !errors.Is(err, tc.want) {
				t.Errorf("%s: %v, want %v", name, err, tc.want)
			}
		}
	})
}

func TestReadConnDeadlines(t *testing.T) {
	t.Run("IdleThenStarted", func(t *testing.T) {
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		_, err := ReadConn(a, MaxFrame, 30*time.Millisecond, time.Second)
		var ne net.Error
		if !errors.As(err, &ne) || !ne.Timeout() {
			t.Fatalf("idle: %v", err)
		}
		// One byte starts the frame; the rest must come within started.
		go b.Write([]byte{0})
		start := time.Now()
		_, err = ReadConn(a, MaxFrame, time.Second, 40*time.Millisecond)
		if !errors.As(err, &ne) || !ne.Timeout() || time.Since(start) > 700*time.Millisecond {
			t.Fatalf("started: %v after %v", err, time.Since(start))
		}
	})
	t.Run("NoLimitWhenZero", func(t *testing.T) {
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		go func() {
			time.Sleep(60 * time.Millisecond)
			Write(b, 3, []byte(`{}`), MaxFrame)
		}()
		f, err := ReadConn(a, MaxFrame, 0, 0)
		if err != nil || f.Kind != 3 {
			t.Fatalf("%+v, %v", f, err)
		}
	})
}

func str(s string) *string { return &s }

func TestStrictDecoding(t *testing.T) {
	good := sample{A: "x", B: 5, C: str("y"), D: []string{"p", "q"}}
	raw, err := Marshal(good, MaxFrame)
	if err != nil {
		t.Fatal(err)
	}
	const canon = `{"a":"x","b":"5","c":"y","d":["p","q"]}`
	if string(raw) != canon {
		t.Fatalf("canonical bytes %s", raw)
	}
	var back sample
	if err := Unmarshal(raw, &back, MaxFrame); err != nil || back.A != "x" || back.B != 5 || *back.C != "y" || len(back.D) != 2 {
		t.Fatalf("round trip: %+v, %v", back, err)
	}
	// A nil pointer and an absent optional member both round-trip.
	nulled, _ := Marshal(sample{D: []string{}}, MaxFrame)
	if string(nulled) != `{"a":"","b":"0","c":null,"d":[]}` {
		t.Fatalf("zero value: %s", nulled)
	}
	if err := Unmarshal(nulled, &back, MaxFrame); err != nil {
		t.Fatal(err)
	}

	refused := map[string]string{
		"unknown member":        `{"a":"x","b":"5","c":"y","d":[],"z":"1"}`,
		"missing member":        `{"a":"x","b":"5","d":[]}`,
		"missing counter":       `{"a":"x","c":"y","d":[]}`,
		"duplicate member":      `{"a":"x","a":"x","b":"5","c":"y","d":[]}`,
		"member in other case":  `{"A":"x","b":"5","c":"y","d":[]}`,
		"unsorted members":      `{"b":"5","a":"x","c":"y","d":[]}`,
		"white space":           `{"a":"x", "b":"5","c":"y","d":[]}`,
		"trailing bytes":        `{"a":"x","b":"5","c":"y","d":[]}x`,
		"two documents":         `{"a":"x","b":"5","c":"y","d":[]}{}`,
		"trailing newline":      "{\"a\":\"x\",\"b\":\"5\",\"c\":\"y\",\"d\":[]}\n",
		"escaped letter":        `{"a":"\u0078","b":"5","c":"y","d":[]}`,
		"counter as number":     `{"a":"x","b":5,"c":"y","d":[]}`,
		"counter leading zero":  `{"a":"x","b":"05","c":"y","d":[]}`,
		"counter with sign":     `{"a":"x","b":"+5","c":"y","d":[]}`,
		"counter negative":      `{"a":"x","b":"-5","c":"y","d":[]}`,
		"counter with space":    `{"a":"x","b":" 5","c":"y","d":[]}`,
		"counter empty":         `{"a":"x","b":"","c":"y","d":[]}`,
		"counter overflow":      `{"a":"x","b":"18446744073709551616","c":"y","d":[]}`,
		"counter hex":           `{"a":"x","b":"0x5","c":"y","d":[]}`,
		"counter float":         `{"a":"x","b":"5.0","c":"y","d":[]}`,
		"optional present zero": `{"a":"x","b":"5","c":"y","d":[],"e":null}`,
		"optional unknown":      `{"a":"x","b":"5","c":"y","d":[],"e":{"x":"1","y":"2"}}`,
		"empty body":            ``,
		"not an object":         `[]`,
		"wrong type":            `{"a":1,"b":"5","c":"y","d":[]}`,
		"invalid utf-8":         "{\"a\":\"\xff\",\"b\":\"5\",\"c\":\"y\",\"d\":[]}",
		"lone surrogate":        `{"a":"\ud800","b":"5","c":"y","d":[]}`,
	}
	for name, in := range refused {
		var s sample
		err := Unmarshal([]byte(in), &s, MaxFrame)
		if !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v, want a malformed refusal", name, err)
		}
	}
	// The same canonical value with its optional member present is fine.
	var with sample
	if err := Unmarshal([]byte(`{"a":"x","b":"5","c":null,"d":[],"e":{"x":"1"}}`), &with, MaxFrame); err != nil || with.E == nil {
		t.Fatalf("optional member: %+v, %v", with, err)
	}
	// Max bounds the body for both directions.
	if err := Unmarshal(raw, &back, 10); !errors.Is(err, ErrTooLarge) {
		t.Errorf("body over max: %v", err)
	}
	if _, err := Marshal(sample{A: strings.Repeat("a", 100)}, 50); !errors.Is(err, ErrTooLarge) {
		t.Errorf("marshal over max: %v", err)
	}
	if _, err := Marshal(map[string]any{"f": 1.5}, MaxFrame); err == nil {
		t.Error("a fraction was marshalled")
	}
}

func TestCounter(t *testing.T) {
	for _, n := range []uint64{0, 1, 9, 10, 1<<53 + 1, 1<<64 - 1} {
		b, err := Counter(n).MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		var c Counter
		if err := c.UnmarshalJSON(b); err != nil || uint64(c) != n {
			t.Errorf("%d: %s -> %d, %v", n, b, c, err)
		}
	}
}

func TestWriteValue(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteValue(&buf, 9, sample{A: "x", D: []string{}}, MaxFrame); err != nil {
		t.Fatal(err)
	}
	f, err := Read(&buf, MaxFrame)
	if err != nil || f.Kind != 9 {
		t.Fatalf("%+v, %v", f, err)
	}
	var s sample
	if err := Unmarshal(f.Body, &s, MaxFrame); err != nil || s.A != "x" {
		t.Fatalf("%+v, %v", s, err)
	}
	if err := WriteValue(io.Discard, 9, sample{A: strings.Repeat("a", 100)}, 50); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over the frame limit: %v", err)
	}
}

// The codec imports the standard library and the assignment wire package
// only, so the admin socket can take it without taking a lead package.
func TestImports(t *testing.T) {
	t.Run("NoLeadPackages", func(t *testing.T) {
		out, err := goList(t)
		if err != nil {
			t.Fatal(err)
		}
		for _, dep := range strings.Fields(out) {
			if strings.HasPrefix(dep, "ataniq/") && dep != "ataniq/internal/assignment" &&
				dep != "ataniq/internal/assignment/wire" && dep != "ataniq/internal/homegate/frame" {
				t.Errorf("frame depends on %s", dep)
			}
		}
	})
}
