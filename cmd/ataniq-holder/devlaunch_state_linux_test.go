//go:build linux && ataniq_devlaunch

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

// devStateRun runs the managed holder of the dev launch build to the end of a
// refused start, which is past the writing of its state file and of its first
// event lines, and returns the fixture and the rig.
func devStateRun(t *testing.T) (*mfix, *srig) {
	t.Helper()
	f := newMFix(t)
	r := newSRig(t, f)
	r.serving()
	r.open(serve.ProvenAgreement)
	r.endedWith(exitRefuse, codeStartRefused, "gate-silent")
	return f, r
}

// TestDevHolderState holds what the dev launch build adds to the holder's
// state file and event log: the dev launch flag and the digest of the waiver
// the launch runs under, and nothing else. TestDevHolderState/AbsentInOtherBuilds
// of devlaunch_off_state_linux_test.go holds that no other build writes either.
func TestDevHolderState(t *testing.T) {
	t.Run("StateCarriesDevLaunch", func(t *testing.T) {
		f, _ := devStateRun(t)
		b, err := os.ReadFile(filepath.Join(f.stateDir, StateFileName))
		if err != nil {
			t.Fatal(err)
		}
		var st map[string]any
		if err := json.Unmarshal(b, &st); err != nil {
			t.Fatal(err)
		}
		if st["dev_launch"] != true || st["waiver_digest"] != f.digest || f.digest == "" {
			t.Errorf("holder.json has dev_launch %v and waiver_digest %v, want true and %q: %s", st["dev_launch"], st["waiver_digest"], f.digest, b)
		}
		// The two members are the only change: the managed holder's file has
		// the members it has in every build, and no other.
		for k := range st {
			if _, ok := managedStateKeys[k]; !ok && k != "dev_launch" && k != "waiver_digest" {
				t.Errorf("holder.json has the member %q, which no build wrote before", k)
			}
		}
	})
	t.Run("EventLogCarriesWaiverDigest", func(t *testing.T) {
		f, r := devStateRun(t)
		evs := r.events()
		if len(evs) < 2 {
			t.Fatalf("the event log has %d events, want the start and a state change at least", len(evs))
		}
		names := map[eventlog.EventName]bool{}
		for _, e := range evs {
			names[e.Event] = true
			if !e.DevLaunchMode || e.WaiverSHA256 != f.digest {
				t.Errorf("event %d (%s) has dev_launch %v and waiver_digest %q, want true and %q", e.Seq, e.Event, e.DevLaunchMode, e.WaiverSHA256, f.digest)
			}
		}
		if !names[eventlog.EventStart] {
			t.Errorf("the event log has no start event: %v", names)
		}
		// The raw lines too: every line of the file names both members.
		raw, err := os.ReadFile(filepath.Join(f.stateDir, eventlog.FileName))
		if err != nil {
			t.Fatal(err)
		}
		lines := bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n"))
		if len(lines) != len(evs) {
			t.Fatalf("%d lines in the file, %d events read", len(lines), len(evs))
		}
		for i, line := range lines {
			if !bytes.Contains(line, []byte(`"dev_launch":true`)) || !bytes.Contains(line, []byte(`"waiver_digest":"`+f.digest+`"`)) {
				t.Errorf("line %d lacks the dev launch members: %s", i+1, line)
			}
		}
	})
}
