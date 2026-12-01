package brokerwire

import (
	"bytes"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/homegate/frame"
)

const (
	testInv = "0123456789abcdef0123456789abcdef"
	testCg  = "/system.slice/x.service"
)

func sampleRequests() map[byte]Request {
	line := `{"role":"p/lead"}`
	name := "ataniq-m2-0123456789abcdef0123456789abcdef-holder.service"
	return map[byte]Request{
		KindStartHolder:   &StartRequest{Seq: 1, Line: line},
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
	if err := WriteRequest(&buf, 77, &StartRequest{Seq: 1, Line: "x"}); !errors.Is(err, ErrUnknownKind) {
		t.Errorf("unknown kind: %v", err)
	}
	if buf.Len() != 0 {
		t.Error("something was written")
	}
	bad := map[string]Request{
		"empty line":    &StartRequest{Seq: 1},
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
			if p == "ataniq/internal/homegate/frame" {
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
