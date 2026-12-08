package brokerwire

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/homegate/frame"
	"ataniq/internal/launchhandoff/definition"
)

const (
	testInv = "0123456789abcdef0123456789abcdef"
	testCg  = "/system.slice/x.service"
)

func sampleRequests() map[byte]Request {
	line := `{"role":"p/lead"}`
	name := "ataniq-m2-0123456789abcdef0123456789abcdef-holder.service"
	return map[byte]Request{
		KindStartHolder:   &StartHolderRequest{Seq: 1, Line: line, HolderSecret: testSecret(), Definition: testDefinition()},
		KindStartWorkload: &StartRequest{Seq: 2, Line: line},
		KindRetire:        &StartRequest{Seq: 3, Line: line},
		KindInspect:       &NameRequest{Seq: 4, Line: line, Name: name},
		KindObserve:       &NameRequest{Seq: 5, Line: line, Name: name},
		KindFence:         &NameRequest{Seq: 6, Line: line, Name: name},
		KindSignal:        &SignalRequest{Seq: 7, Line: line, Name: name, Signal: SIGTERM, InvocationID: testInv, ControlGroup: testCg, ControlGroupID: "1:2:0"},
		KindEmpty:         &EmptyRequest{Seq: 8, Line: line, Name: name, InvocationID: testInv, ControlGroup: testCg, ControlGroupID: "1:2:0"},
		KindConsumed:      &ConsumedRequest{Seq: 9, Name: name},
	}
}

func TestBrokerwireRequestsRoundTrip(t *testing.T) {
	for kind, req := range sampleRequests() {
		var buf bytes.Buffer
		if err := WriteRequest(&buf, kind, req); err != nil {
			t.Fatalf("kind %d: %v", kind, err)
		}
		f, err := frame.Read(&buf, frame.MaxFrame)
		if err != nil {
			t.Fatal(err)
		}
		if f.Kind != kind {
			t.Fatalf("kind %d written as %d", kind, f.Kind)
		}
		got, err := DecodeRequest(f.Kind, f.Body)
		if err != nil {
			t.Fatalf("kind %d: %v", kind, err)
		}
		again, err := frame.Marshal(got, frame.MaxFrame)
		if err != nil || !bytes.Equal(again, f.Body) {
			t.Fatalf("kind %d: does not round trip: %v", kind, err)
		}
	}
}

func TestBrokerwireRefusesWrongShapes(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteRequest(&buf, KindSignal, &StartRequest{Seq: 1, Line: "x"}); err == nil {
		t.Error("a start body written under the signal kind")
	}
	if err := WriteRequest(&buf, KindStartHolder, &StartRequest{Seq: 1, Line: "x"}); err == nil {
		t.Error("a start-holder written without its secret")
	}
	if err := WriteRequest(&buf, KindStartWorkload, &StartHolderRequest{Seq: 1, Line: "x", HolderSecret: testSecret(), Definition: testDefinition()}); err == nil {
		t.Error("a secret written under the start-workload kind")
	}
	if err := WriteRequest(&buf, 77, &StartRequest{Seq: 1, Line: "x"}); !errors.Is(err, ErrUnknownKind) {
		t.Errorf("unknown kind: %v", err)
	}
	if buf.Len() != 0 {
		t.Error("something was written")
	}
	bad := map[string]Request{
		"empty line":    &StartRequest{Seq: 1},
		"zero secret":   &StartHolderRequest{Seq: 1, Line: "x", Definition: testDefinition()},
		"holder line":   &StartHolderRequest{Seq: 1, HolderSecret: testSecret(), Definition: testDefinition()},
		"LF in line":    &StartRequest{Seq: 1, Line: "a\nb"},
		"long line":     &StartRequest{Seq: 1, Line: strings.Repeat("x", MaxLine+1)},
		"empty name":    &NameRequest{Seq: 1, Line: "x"},
		"space in name": &NameRequest{Seq: 1, Line: "x", Name: "a b"},
		"signal":        &SignalRequest{Seq: 1, Line: "x", Name: "a", Signal: "SIGHUP", InvocationID: testInv, ControlGroup: testCg, ControlGroupID: "1"},
		"invocation":    &SignalRequest{Seq: 1, Line: "x", Name: "a", Signal: SIGKILL, InvocationID: "XYZ", ControlGroup: testCg, ControlGroupID: "1"},
		"relative cg":   &EmptyRequest{Seq: 1, Line: "x", Name: "a", InvocationID: testInv, ControlGroup: "x", ControlGroupID: "1"},
		"consumed":      &ConsumedRequest{Seq: 1},
	}
	for what, r := range bad {
		if err := r.Validate(); !errors.Is(err, frame.ErrMalformed) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

func testDefinition() []byte {
	digest := "123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0"
	card := `{"kind":"start","schema":"ataniq.control-card/1","start":{"definition":{"sha256":"` + digest + `"}}}`
	approval, err := definition.Encode(digest, card)
	if err != nil {
		panic(err)
	}
	return approval
}

// testSecret is the marker secret: 32 obvious test bytes.
func testSecret() HolderSecret { return HolderSecret(bytes.Repeat([]byte{0x5a}, 32)) }

// secretForms are the ways the marker could be written.
func secretForms() []string {
	m := bytes.Repeat([]byte{0x5a}, 32)
	h := hex.EncodeToString(m)
	return []string{string(m), h, strings.ToUpper(h), base64.StdEncoding.EncodeToString(m), base64.URLEncoding.EncodeToString(m),
		base64.RawStdEncoding.EncodeToString(m), base64.RawURLEncoding.EncodeToString(m)}
}

func TestBrokerwireHolderSecret(t *testing.T) {
	t.Run("FormatsRedacted", func(t *testing.T) {
		s := testSecret()
		req := &StartHolderRequest{Seq: 1, Line: "x", HolderSecret: testSecret(), Definition: testDefinition()}
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%x", "%X", "%q", "%d"} {
			for what, v := range map[string]any{"secret": s, "pointer": &s, "request": req, "request value": *req} {
				out := fmt.Sprintf(verb, v)
				if !strings.Contains(out, "redacted") {
					t.Errorf("%s of the %s: %q does not say redacted", verb, what, out)
				}
				for _, f := range secretForms() {
					if strings.Contains(out, f) {
						t.Errorf("%s of the %s holds the marker: %q", verb, what, out)
					}
				}
			}
		}
		if s.String() != "redacted" {
			t.Errorf("String: %q", s.String())
		}
		body, err := frame.Marshal(req, frame.MaxFrame)
		if err != nil {
			t.Fatal(err)
		}
		if want := `"holder_secret":"` + hex.EncodeToString(s[:]) + `"`; !strings.Contains(string(body), want) {
			t.Errorf("the body %s does not hold the 64 digits", body)
		}
		if s.IsZero() || !(&HolderSecret{}).IsZero() {
			t.Error("IsZero")
		}
	})

	t.Run("StrictHexOnly", func(t *testing.T) {
		good := hex.EncodeToString(bytes.Repeat([]byte{0x5a}, 32))
		member := func(v string) []byte {
			return []byte(`{"definition":"` + base64.StdEncoding.EncodeToString(testDefinition()) + `","holder_secret":` + v + `,"line":"x","seq":"1"}`)
		}
		for what, v := range map[string]string{
			"63 digits":       `"` + good[:63] + `"`,
			"65 digits":       `"` + good + `5"`,
			"upper-case":      `"` + strings.ToUpper(good) + `"`,
			"a non-hex digit": `"` + good[:63] + `g"`,
			"null":            `null`,
			"a number":        `5`,
			"empty":           `""`,
		} {
			_, err := DecodeRequest(KindStartHolder, member(v))
			if !errors.Is(err, frame.ErrMalformed) {
				t.Errorf("%s: %v", what, err)
				continue
			}
			var s HolderSecret
			uerr := s.UnmarshalJSON([]byte(v))
			if !errors.Is(uerr, frame.ErrMalformed) {
				t.Errorf("%s: UnmarshalJSON %v", what, uerr)
			}
			for _, e := range []error{err, uerr} {
				if strings.ContainsAny(e.Error(), "0123456789") || strings.Contains(e.Error(), "5a5a") {
					t.Errorf("%s: the error holds a digit of the input: %q", what, e.Error())
				}
			}
		}
		zeros := member(`"` + strings.Repeat("0", 64) + `"`)
		var r StartHolderRequest
		if err := frame.Unmarshal(zeros, &r, frame.MaxFrame); err != nil {
			t.Fatalf("64 zeros do not decode: %v", err)
		}
		if err := r.Validate(); !errors.Is(err, frame.ErrMalformed) {
			t.Errorf("64 zeros validate: %v", err)
		}
		if _, err := DecodeRequest(KindStartHolder, zeros); !errors.Is(err, frame.ErrMalformed) {
			t.Errorf("64 zeros decode as a request: %v", err)
		}
		if got, err := DecodeRequest(KindStartHolder, member(`"`+good+`"`)); err != nil || got.(*StartHolderRequest).HolderSecret != testSecret() {
			t.Errorf("the marker does not decode: %v", err)
		}
		// The other two start kinds refuse the member as unknown.
		for _, kind := range []byte{KindStartWorkload, KindRetire} {
			if _, err := DecodeRequest(kind, member(`"`+good+`"`)); !errors.Is(err, frame.ErrMalformed) {
				t.Errorf("kind %d took the secret: %v", kind, err)
			}
		}
	})
}

func TestBrokerwireApprovedDefinition(t *testing.T) {
	req := sampleRequests()[KindStartHolder].(*StartHolderRequest)
	req.Line = "x"
	var buf bytes.Buffer
	if err := WriteRequest(&buf, KindStartHolder, req); err != nil {
		t.Fatal(err)
	}
	f, err := frame.Read(&buf, frame.MaxFrame)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"definition":"AhI0VniavN7wEjRWeJq83vASNFZ4mrze8BI0VniavN7weyJraW5kIjoic3RhcnQiLCJzY2hlbWEiOiJhdGFuaXEuY29udHJvbC1jYXJkLzEiLCJzdGFydCI6eyJkZWZpbml0aW9uIjp7InNoYTI1NiI6IjEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWYwMTIzNDU2Nzg5YWJjZGVmMDEyMzQ1Njc4OWFiY2RlZjAifX19","holder_secret":"5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a","line":"x","seq":"1"}`
	if f.Kind != 11 || string(f.Body) != want {
		t.Fatalf("start request %d %s", f.Kind, f.Body)
	}
	if _, err := DecodeRequest(1, f.Body); !errors.Is(err, ErrUnknownKind) {
		t.Fatal("accepted the retired start kind")
	}
	old := []byte(`{"holder_secret":"` + strings.Repeat("5a", 32) + `","line":"x","seq":"1"}`)
	if _, err := DecodeRequest(KindStartHolder, old); !errors.Is(err, frame.ErrMalformed) {
		t.Fatal("accepted a missing definition")
	}
	for name, mutate := range map[string]func([]byte) []byte{
		"absent":       func([]byte) []byte { return nil },
		"v1":           func(b []byte) []byte { b[0] = 1; return b },
		"zero":         func(b []byte) []byte { clear(b[1:33]); return b },
		"short":        func(b []byte) []byte { return b[:32] },
		"mismatch":     func(b []byte) []byte { b[1] ^= 1; return b },
		"missing card": func(b []byte) []byte { return b[:33] },
	} {
		req.Definition = mutate(testDefinition())
		body, err := frame.Marshal(req, frame.MaxFrame)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := DecodeRequest(KindStartHolder, body); !errors.Is(err, frame.ErrMalformed) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// JSON whitespace keeps the same start card parseable at both lengths.
	for _, size := range []int{definition.MaxSize, definition.MaxSize + 1} {
		b := testDefinition()
		req.Definition = append(b, bytes.Repeat([]byte(" "), size-len(b))...)
		body, err := frame.Marshal(req, frame.MaxFrame)
		if err != nil {
			t.Fatal(err)
		}
		_, err = DecodeRequest(KindStartHolder, body)
		if size == definition.MaxSize && err != nil {
			t.Errorf("definition at the limit: %v", err)
		}
		if size > definition.MaxSize && !errors.Is(err, frame.ErrMalformed) {
			t.Errorf("definition one byte over the limit: %v", err)
		}
	}
}

func TestBrokerwireReplies(t *testing.T) {
	yes := true
	st := &StateBody{Unit: "u.service", Loaded: true, Active: "active", InvocationID: testInv, ControlGroup: testCg, ControlGroupID: "1:2:0", MainPID: 5, Names: []string{"u.service"}, Transient: true, Slice: "s.slice", User: "x"}
	for what, o := range map[string]OK{
		"nothing":  {Seq: 1},
		"state":    {Seq: 2, State: st},
		"empty":    {Seq: 3, Empty: &yes},
		"consumed": {Seq: 4, Consumed: &ConsumedBody{Consumed: true, Sent: true, Closed: StageGone}},
	} {
		var buf bytes.Buffer
		if err := WriteOK(&buf, o); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		f, err := frame.Read(&buf, frame.MaxFrame)
		if err != nil {
			t.Fatal(err)
		}
		got, ref, err := DecodeReply(f)
		if err != nil || ref != nil || got == nil || got.Seq != o.Seq {
			t.Fatalf("%s: %+v %+v %v", what, got, ref, err)
		}
		if what == "state" && (got.State.DropInPaths == nil || len(got.State.Names) != 1) {
			t.Errorf("state lists: %+v", got.State)
		}
	}
	if err := WriteOK(&bytes.Buffer{}, OK{Seq: 1, State: st, Empty: &yes}); err == nil {
		t.Error("two answers in one reply")
	}
	if err := WriteOK(&bytes.Buffer{}, OK{Seq: 1, Consumed: &ConsumedBody{Closed: StageGone}}); err == nil {
		t.Error("a closed name that was not consumed")
	}

	var buf bytes.Buffer
	if err := WriteRefused(&buf, Refused{Seq: 5, Code: CodeNameUsed, Detail: "caf\xc3\xa9\n" + strings.Repeat("x", 300)}); err != nil {
		t.Fatal(err)
	}
	f, _ := frame.Read(&buf, frame.MaxFrame)
	_, ref, err := DecodeReply(f)
	if err != nil || ref == nil || len(ref.Detail) != 200 || strings.ContainsAny(ref.Detail, "\n\xc3") {
		t.Fatalf("%+v %v", ref, err)
	}
	if err := WriteRefused(&bytes.Buffer{}, Refused{Seq: 1, Code: "not-a-code"}); err == nil {
		t.Error("a code outside the list")
	}
	if _, _, err := DecodeReply(frame.Frame{Kind: 3}); !errors.Is(err, ErrUnknownKind) {
		t.Errorf("reply kind: %v", err)
	}
}

func TestBrokerwireCodes(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range Codes() {
		if seen[c] || !ValidCode(c) || c != strings.ToLower(c) || strings.ContainsAny(c, " _") {
			t.Errorf("code %q", c)
		}
		seen[c] = true
	}
	if ValidCode("") || ValidCode("Malformed") {
		t.Error("an invalid code is valid")
	}
}

// TestBrokerwireImports holds the package pure: the standard library and
// internal/homegate/frame, and no build constraint.
func TestBrokerwireImports(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var checked int
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		checked++
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(src), "\n") {
			if l := strings.TrimSpace(line); strings.HasPrefix(l, "//go:build") || strings.HasPrefix(l, "// +build") {
				t.Errorf("%s carries a build constraint: %s", name, l)
			}
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			first, _, _ := strings.Cut(p, "/")
			if p == "ataniq/internal/homegate/frame" || p == "ataniq/internal/launchhandoff/definition" {
				continue
			}
			if p == "C" || p == "unsafe" || strings.Contains(first, ".") || first == "ataniq" {
				t.Errorf("%s imports %q", name, p)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no source file was checked")
	}
}
