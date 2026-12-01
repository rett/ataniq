package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/enrollment"
)

// managedHolder is the binding a project row must name for the rig's daemon.
func (r *homeRig) managedHolder(project string) assignment.Binding {
	return assignment.Binding{Authority: r.authority, Conversation: "managed/" + project, ID: "ataniqd-" + testIncarnation[:16],
		Incarnation: testIncarnation, Kind: "managed", Store: "ataniqd"}
}

func (r *homeRig) projectKey(project string) assignment.Key {
	return assignment.Key{Home: r.authority, Project: project, Role: "lead"}
}

func TestProjectCommands(t *testing.T) {
	t.Run("SeedConfirmOpen", func(t *testing.T) {
		r := newHomeRig(t)
		for i, step := range []string{"seed", "confirm", "open"} {
			out, diag := r.run(0, r.projectArgs(step, "alpha")...)
			// Each claim after the first follows a yield: the witness holds
			// the advance until the owner acknowledges, and the command waits.
			waits := 0
			for _, c := range r.recorded() {
				if c == "hold-wait" {
					waits++
				}
			}
			if held := i > 0; (waits == 1) != held || strings.Contains(diag, "slot-reclaim-ack") != held {
				t.Fatalf("%s: %d waits for the hold, stderr %q", step, waits, diag)
			}
			row, ok := r.ledger.Row(r.projectKey("alpha"))
			if !ok {
				t.Fatalf("%s: no row", step)
			}
			want := fmt.Sprintf("project alpha %s done generation 1 revision %d\n", step, row.Head.Revision)
			if out != want || row.Head.Generation != 1 || r.ledger.Checkpoint().Sequence != uint64(i+1) {
				t.Fatalf("%s: %q, want %q; head %+v at sequence %d", step, out, want, row.Head, r.ledger.Checkpoint().Sequence)
			}
		}
		row, _ := r.ledger.Row(r.projectKey("alpha"))
		if row.Head.Phase != assignment.PhaseConfirmed || row.Holder != r.managedHolder("alpha") {
			t.Fatalf("the row: phase %s, holder %+v", row.Head.Phase, row.Holder)
		}
		if row.Holder.LaunchIntent != "" || row.Holder.RoleEpoch != 0 {
			t.Fatal("the holder carries launch members")
		}
	})
	t.Run("RepeatIsApplied", func(t *testing.T) {
		r := newHomeRig(t)
		r.enrollProject("alpha")
		at := r.ledger.Checkpoint()
		for _, step := range []string{"seed", "confirm", "open"} {
			out, _ := r.run(0, r.projectArgs(step, "alpha")...)
			if out != "project alpha "+step+" already applied\n" || r.ledger.Checkpoint() != at {
				t.Fatalf("%s again: %q, checkpoint %+v, was %+v", step, out, r.ledger.Checkpoint(), at)
			}
		}
	})
	t.Run("RefusesWithoutDaemonPin", func(t *testing.T) {
		r := newHomeRig(t)
		must(t, os.Remove(r.pinPath()))
		before := r.witness()
		_, diag := r.run(1, r.projectArgs("seed", "alpha")...)
		if !strings.Contains(diag, "client enroll") {
			t.Fatalf("refusal %q", diag)
		}
		r.expectCalls()
		if r.witness() != before {
			t.Fatal("the witness saw a call")
		}
	})
	t.Run("RefusesBadProject", func(t *testing.T) {
		r := newHomeRig(t)
		r.enrollProject("alpha")
		at := r.ledger.Checkpoint()
		r.recorded()
		for _, name := range []string{"Bad", "-a", strings.Repeat("p", 64), "mirror-1", "alpha/coord"} {
			_, diag := r.run(1, r.projectArgs("seed", name)...)
			if !strings.Contains(diag, "project") {
				t.Errorf("%q: %q", name, diag)
			}
			if r.ledger.Checkpoint() != at {
				t.Fatalf("%q appended", name)
			}
		}
		// Only mirror-1 is a project name; the store refuses it.
		r.expectCalls("link-listen", "witness-connect", "store-start", "store-shutdown", "link-closed")
	})
	t.Run("BusyWhileServing", func(t *testing.T) {
		r := newHomeRig(t)
		s := r.startServe()
		ledger, err := s.store().Ledger()
		must(t, err)
		r.recorded()
		before := r.witness()
		_, diag := r.run(1, r.projectArgs("seed", "alpha")...)
		if !strings.Contains(diag, "busy") || r.witness() != before {
			t.Fatalf("refusal %q", diag)
		}
		r.expectCalls()
		after, err := s.store().Ledger()
		must(t, err)
		if after.Checkpoint() != ledger.Checkpoint() {
			t.Fatal("a refused step appended")
		}
		s.stop()
	})
	t.Run("YieldsAtEnd", func(t *testing.T) {
		r := newHomeRig(t)
		r.run(0, r.projectArgs("seed", "alpha")...)
		r.yielded()
		r.expectCalls("link-listen", "witness-connect", "store-start", "store-shutdown", "link-closed")
		s := r.startServe()
		r.ordinaryClaim()
		if code, out, _ := s.stop(); code != 0 || !strings.HasSuffix(out, "yielded=true\n") {
			t.Fatalf("serve --managed after a project step: exit %d, %q", code, out)
		}
		r.yielded()
	})
}

func TestPins(t *testing.T) {
	pinsLines := regexp.MustCompile(`^home_tls_pin=[0-9a-f]{64}\nhome_public_key=[0-9a-f]{64}\n$`)
	t.Run("IdentityOnlyUnchanged", func(t *testing.T) {
		path, m := fixture(t)
		call(t, path, "identity-init")
		if out := call(t, path, "pins"); !pinsLines.MatchString(out) {
			t.Fatalf("pins without a binding: %q", out)
		}
		m["binding"] = filepath.Join(filepath.Dir(path), "binding")
		writeConfig(t, path, m)
		if out := call(t, path, "pins"); !pinsLines.MatchString(out) {
			t.Fatalf("pins with an absent binding: %q", out)
		}
	})
	t.Run("LedgerPinsWithBinding", func(t *testing.T) {
		m := newManagedPilot(t)
		out := call(t, m.path, "pins")
		h := m.b.Header
		want := fmt.Sprintf("home_key_id=%s\nledger_authority=%s\nledger_store=%s\nledger_incarnation=%s\nledger_id=%s\nlog_id=absent\n",
			h.KeyID, h.Authority, h.Store, h.Incarnation, h.LedgerID)
		lines := strings.SplitAfterN(out, "\n", 3)
		if len(lines) != 3 || !pinsLines.MatchString(lines[0]+lines[1]) || lines[2] != want {
			t.Fatalf("pins %q, want the identity and %q", out, want)
		}
		if h.Authority != m.authority {
			t.Fatal("the ledger authority is not the daemon's")
		}
	})
	t.Run("LogIDAfterFirstManagedOpen", func(t *testing.T) {
		r := newHomeRig(t)
		r.run(0, r.projectArgs("seed", "alpha")...)
		if !strings.HasSuffix(call(t, r.path, "pins"), "\nlog_id="+r.head.LogID+"\n") || r.head.LogID == "" {
			t.Fatalf("pins does not print the store's log_id %q", r.head.LogID)
		}
		head, found, err := enrollment.ReadLaunchHead(r.bindingDir)
		must(t, err)
		if !found || head != r.head {
			t.Fatal("launches.head is not the store's head")
		}
		path := filepath.Join(r.bindingDir, "launches.head")
		must(t, os.WriteFile(path, []byte(head.LogID+" 01 "+head.ChainHash+"\n"), 0600))
		refused(t, r.path, "pins", "launches.head")
	})
}
