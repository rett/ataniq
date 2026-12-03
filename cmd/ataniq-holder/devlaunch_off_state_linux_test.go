//go:build linux && !ataniq_devlaunch

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/serve"
)

// TestDevHolderState holds that a build without the dev launch tag writes
// neither dev launch member, in the state file or in the event log: the
// members are absent (not null, not empty), and the managed holder's state
// file has exactly the members it had before them. The dev launch build's side
// is devlaunch_state_linux_test.go.
func TestDevHolderState(t *testing.T) {
	t.Run("AbsentInOtherBuilds", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		r := newSRig(t, f)
		r.serving()
		r.open(serve.ProvenAgreement)
		r.endedWith(exitRefuse, codeStartRefused, "gate-silent")
		b, err := os.ReadFile(filepath.Join(f.stateDir, StateFileName))
		if err != nil {
			t.Fatal(err)
		}
		var st map[string]json.RawMessage
		if err := json.Unmarshal(b, &st); err != nil {
			t.Fatal(err)
		}
		for k := range st {
			if _, ok := managedStateKeys[k]; !ok {
				t.Errorf("holder.json has the member %q, which the managed holder did not write before", k)
			}
		}
		for k := range managedStateKeys {
			if _, ok := st[k]; !ok {
				t.Errorf("holder.json lacks the member %q", k)
			}
		}
		for _, k := range []string{"dev_launch", "waiver_digest"} {
			if bytes.Contains(b, []byte(k)) {
				t.Errorf("holder.json names %s: %s", k, b)
			}
		}
		raw, err := os.ReadFile(filepath.Join(f.stateDir, eventlog.FileName))
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) == 0 {
			t.Fatal("the event log is empty")
		}
		for _, k := range []string{"dev_launch", "waiver_digest"} {
			if bytes.Contains(raw, []byte(k)) {
				t.Errorf("the event log names %s: %s", k, raw)
			}
		}
		// A zero state file, the other writers' (scratch and canary), says
		// neither member either.
		zero, err := json.Marshal(stateFile{})
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"dev_launch", "waiver_digest"} {
			if bytes.Contains(zero, []byte(k)) {
				t.Errorf("an empty state file names %s: %s", k, zero)
			}
		}
	})
}
