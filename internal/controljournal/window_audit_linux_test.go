package controljournal

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"strings"
	"testing"
)

func init() {
	n4("MalformedExtendedTargetRefused", func(t *testing.T) {
		long := strings.Repeat("x", 260)
		encoded := func(s string) string { return "base64 " + base64.RawURLEncoding.EncodeToString([]byte(s)) }
		for _, target := range []string{
			"lead2/" + long,
			"lead2/1:a1:b1:c1:1259:" + long,
			encoded("lead2/missing fields "),
			encoded("lead2/1:a1:b1:c1:102: x"),
		} {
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
