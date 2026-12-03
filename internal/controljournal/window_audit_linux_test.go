package controljournal

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

func init() {
	n4("MalformedExtendedTargetRefused", func(t *testing.T) {
		long := strings.Repeat("x", 260)
		encoded := func(s string) string { return "base64 " + base64.RawURLEncoding.EncodeToString([]byte(s)) }
		targets := []string{
			"lead2/" + long,
			"lead2/1:a1:b1:c1:1259:" + long,
			encoded("lead2/missing fields "),
			encoded("lead2/1:a1:b1:c1:102: x"),
		}
		// Exercise the same identities as short, long and encoded targets.
		for _, tuple := range []string{
			"0:1:p1:r1:1%s", "1:a0:1:r1:1%s", "1:a1:p0:1:1%s",
			"1:a1:p1:r1:0%s", "%s1:p1:r1:10:",
		} {
			framed := func(value string) string {
				field := fmt.Sprintf("%d:%s", len(value), value)
				return "lead2/" + fmt.Sprintf(tuple, field)
			}
			targets = append(targets, framed("x"), framed(long), encoded(framed(long+" ")))
		}
		for _, target := range targets {
			for _, kind := range []Kind{KindAdmitted, KindRequested, KindBreakGlass} {
				rec := sample(kind, 3)
				if kind == KindAdmitted {
					rec.Target = target
				} else {
					rec.Targets[0].Target = target
				}
				if _, err := Encode(rec); !errors.Is(err, ErrInvalid) {
					t.Errorf("%s encoded malformed target %q: %v", kind, target, err)
				}
			}
			dir := newDir(t)
			j := mustCreate(t, dir, testOpts())
			mustAdmit(t, j, "stop", 1)
			if err := j.Close(); err != nil {
				t.Fatal(err)
			}
			b := bytes.Replace(fileBytes(t, dir), []byte(`"target":"lead-a"`), []byte(`"target":"`+target+`"`), 1)
			end := len(b) - 1 // the admission is the final newline-terminated line
			start := bytes.LastIndexByte(b[:end], '\n') + 1
			if _, err := Decode(b[start:]); !errors.Is(err, ErrCorrupt) {
				t.Errorf("decode accepted malformed target: %v", err)
			}
			writeFile(t, dir, b)
			reopened, err := Open(dir, testOpts())
			if reopened != nil {
				reopened.Close()
			}
			if !errors.Is(err, ErrCorrupt) {
				t.Errorf("reopen accepted malformed target: %v", err)
			}
		}
	})
	n4("LegacyShortDirectoryPrefixReplays", func(t *testing.T) {
		old, err := os.ReadFile("testdata/window-v1.jsonl")
		if err != nil {
			t.Fatal(err)
		}
		dir := newDir(t)
		old = bytes.Replace(old, []byte(`"target":"lead-a"`), []byte(`"target":"lead2/opaque"`), 1)
		writeFile(t, dir, old)
		j := mustOpen(t, dir, testOpts())
		defer j.Close()
		if commands := j.Uncertain(); len(commands) != 1 || commands[0].Target != "lead2/opaque" {
			t.Fatalf("legacy target: %+v", commands)
		}
	})
	n4("LegacyExtendedDirectoryReplay", func(t *testing.T) {
		old, err := os.ReadFile("testdata/window-v1.jsonl")
		if err != nil {
			t.Fatal(err)
		}
		for name, target := range map[string]string{
			"long":    "lead2/" + strings.Repeat("x", 251),
			"encoded": "base64 " + base64.RawURLEncoding.EncodeToString([]byte("lead2/opaque binding")),
		} {
			t.Run(name, func(t *testing.T) {
				dir := newDir(t)
				writeFile(t, dir, bytes.Replace(old, []byte(`"target":"lead-a"`), []byte(`"target":"`+target+`"`), 1))
				j, err := Open(dir, testOpts())
				if j != nil {
					j.Close()
				}
				if !errors.Is(err, ErrCorrupt) {
					t.Fatalf("format 1 replay of malformed extended target = %v, want ErrCorrupt", err)
				}
			})
		}
	})
	n4("OldJournalStillReplays", func(t *testing.T) {
		old, err := os.ReadFile("testdata/window-v1.jsonl")
		if err != nil {
			t.Fatal(err)
		}
		dir := newDir(t)
		writeFile(t, dir, old)
		j := mustOpen(t, dir, testOpts())
		if commands := j.Uncertain(); len(commands) != 1 || commands[0].CommandID != "cmd-1" {
			t.Fatalf("legacy admission: %+v", commands)
		}
		mixed := fileBytes(t, dir)
		if !bytes.HasPrefix(mixed, old) || !bytes.Contains(mixed[len(old):], []byte(`"format":"ataniq.control-journal/2"`)) {
			t.Fatal("open did not preserve v1 bytes and append the v2 transition")
		}
		if err := j.Event(event(KindRequested, 1)); err != nil {
			t.Fatal(err)
		}
		if err := j.Close(); err != nil {
			t.Fatal(err)
		}
		j = mustOpen(t, dir, testOpts())
		if err := j.Close(); err != nil {
			t.Fatal(err)
		}

		// A v1 event past the upgrade would erase required audit fields.
		sparse := []byte("{\"n\":7,\"kind\":\"opened\",\"at\":\"2026-11-30T01:02:04.000000000Z\",\"desk_seq\":2}\n")
		writeFile(t, dir, append(mixed, sparse...))
		if _, err := Open(dir, testOpts()); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("v1 event after transition: %v", err)
		}
	})
}

func TestLargeLineAllowanceIsOnlyForV2Requests(t *testing.T) {
	dir := newDir(t)
	j := mustCreate(t, dir, testOpts())
	rec := event(KindBreakGlass, 1)
	rec.Targets = nil
	for i := range 16 {
		rec.Targets = append(rec.Targets, TargetLaunch{Target: strings.Repeat(string(rune('a'+i)), 256), LaunchID: "L1"})
	}
	if err := j.Event(rec); !errors.Is(err, ErrInvalid) {
		t.Fatalf("overlong break-glass append: %v", err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	rec.N, rec.At = 3, testAt
	line, err := Encode(rec)
	if err != nil || len(line) <= DefaultMaxLine {
		t.Fatalf("fixture length %d: %v", len(line), err)
	}
	file := fileBytes(t, dir)
	for _, tail := range [][]byte{line, line[:len(line)-1]} {
		writeFile(t, dir, append(file, tail...))
		if j, err := Open(dir, testOpts()); !errors.Is(err, ErrCorrupt) {
			if j != nil {
				j.Close()
			}
			t.Fatalf("overlong break-glass replay: %v", err)
		}
	}
}
