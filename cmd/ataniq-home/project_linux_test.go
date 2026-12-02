package main

import (
	"bytes"
	"context"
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

func TestProjectEnroll(t *testing.T) {
	count := func(calls []string, call string) (n int) {
		for _, c := range calls {
			if c == call {
				n++
			}
		}
		return n
	}
	session := []string{"link-listen", "witness-connect", "store-start", "store-shutdown", "link-closed"}
	waiting := []string{"link-listen", "witness-connect", "store-start", "hold-wait", "store-shutdown", "link-closed"}
	// done checks the three lines of a project's enrollment, whose revisions
	// rise strictly, the last the row's head.
	done := func(t *testing.T, r *homeRig, out, project string) {
		t.Helper()
		lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
		if len(lines) != 3 {
			t.Fatalf("stdout %q: want three lines", out)
		}
		prev := uint64(0)
		for i, step := range []string{"seed", "confirm", "open"} {
			var revision uint64
			if n, err := fmt.Sscanf(lines[i], "project "+project+" "+step+" done generation 1 revision %d", &revision); n != 1 || err != nil ||
				lines[i] != fmt.Sprintf("project %s %s done generation 1 revision %d", project, step, revision) || revision <= prev {
				t.Fatalf("stdout line %d %q after revision %d", i, lines[i], prev)
			}
			prev = revision
		}
		row, ok := r.ledger.Row(r.projectKey(project))
		if !ok || row.Head.Revision != prev || row.Head.Phase != assignment.PhaseConfirmed {
			t.Fatalf("stdout %q; row %+v, found %t", out, row.Head, ok)
		}
	}
	// finished checks the lines of a run that found only seed applied.
	finished := func(t *testing.T, out string) {
		t.Helper()
		first, rest, _ := strings.Cut(out, "\n")
		if first != "project alpha seed already applied" || !strings.HasPrefix(rest, "project alpha confirm done generation 1 revision ") ||
			!strings.Contains(rest, "\nproject alpha open done generation 1 revision ") || strings.Count(out, "\n") != 3 {
			t.Fatalf("stdout %q", out)
		}
	}
	t.Run("OneSessionThreeSteps", func(t *testing.T) {
		r := newHomeRig(t)
		out, diag := r.run(0, r.projectArgs("alpha")...)
		done(t, r, out, "alpha")
		row, _ := r.ledger.Row(r.projectKey("alpha"))
		if row.Holder != r.managedHolder("alpha") || row.Holder.LaunchIntent != "" || row.Holder.RoleEpoch != 0 {
			t.Fatalf("the holder %+v", row.Holder)
		}
		if r.ledger.Checkpoint().Sequence != 3 || strings.Contains(diag, "slot-reclaim-ack") {
			t.Fatalf("sequence %d, stderr %q", r.ledger.Checkpoint().Sequence, diag)
		}
		r.expectCalls(session...)
		r.yielded()
	})
	t.Run("OneAcknowledgementAfterAYield", func(t *testing.T) {
		r := newHomeRig(t)
		r.enrollProject("alpha")
		r.recorded()
		out, diag := r.run(0, r.projectArgs("beta")...)
		done(t, r, out, "beta")
		if !strings.Contains(diag, "project beta seed waiting") || strings.Count(diag, "slot-reclaim-ack") != 1 {
			t.Fatalf("stderr %q", diag)
		}
		r.expectCalls(waiting...)
		if r.ledger.Checkpoint().Sequence != 6 {
			t.Fatalf("sequence %d", r.ledger.Checkpoint().Sequence)
		}
		r.yielded()
	})
	t.Run("OneAcknowledgementAfterServe", func(t *testing.T) {
		r := newHomeRig(t)
		r.enrollProject("alpha")
		s := r.startServe()
		if code, out, _ := s.stop(); code != 0 || !strings.HasSuffix(out, "yielded=true\n") {
			t.Fatalf("serve --managed: exit %d, %q", code, out)
		}
		r.recorded()
		out, diag := r.run(0, r.projectArgs("beta")...)
		done(t, r, out, "beta")
		if !strings.Contains(diag, "project beta seed waiting") {
			t.Fatalf("stderr %q", diag)
		}
		r.expectCalls(waiting...)
		r.yielded()
	})
	t.Run("RepeatIsApplied", func(t *testing.T) {
		r := newHomeRig(t)
		r.enrollProject("alpha")
		at := r.ledger.Checkpoint()
		r.recorded()
		out, _ := r.run(0, r.projectArgs("alpha")...)
		want := "project alpha seed already applied\nproject alpha confirm already applied\nproject alpha open already applied\n"
		if out != want || r.ledger.Checkpoint() != at {
			t.Fatalf("again: %q, checkpoint %+v, was %+v", out, r.ledger.Checkpoint(), at)
		}
		r.expectCalls(session...)
		r.yielded()
	})
	t.Run("ResumesAfterAPartialRun", func(t *testing.T) {
		r := newHomeRig(t)
		r.enrollSteps("alpha", "seed")
		r.recorded()
		out, diag := r.run(0, r.projectArgs("alpha")...)
		finished(t, out)
		r.expectCalls(waiting...)
		if !strings.Contains(diag, "project alpha confirm waiting") || r.ledger.Checkpoint().Sequence != 3 {
			t.Fatalf("stderr %q, sequence %d", diag, r.ledger.Checkpoint().Sequence)
		}
	})
	t.Run("StoppedWhileHeldStopsTheRest", func(t *testing.T) {
		r := newHomeRig(t)
		r.enrollSteps("alpha", "seed")
		r.recorded()
		e := r.env()
		e.awaitHold = func(context.Context) error {
			r.record("hold-wait")
			return context.Canceled
		}
		var out, diag bytes.Buffer
		if code := runEnv(e, r.projectArgs("alpha"), &out, &diag, 1000); code != 1 {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), diag.String())
		}
		if out.String() != "project alpha seed already applied\n" ||
			!strings.Contains(diag.String(), "project alpha confirm: stopped while the witness held the advance") {
			t.Fatalf("stdout %q, stderr %q", out.String(), diag.String())
		}
		if row, _ := r.ledger.Row(r.projectKey("alpha")); r.ledger.Checkpoint().Sequence != 1 || row.Head.Phase == assignment.PhaseConfirmed {
			t.Fatalf("sequence %d, phase %s: a later step ran", r.ledger.Checkpoint().Sequence, row.Head.Phase)
		}
		r.expectCalls(waiting...)
		r.yielded()
		out2, _ := r.run(0, r.projectArgs("alpha")...)
		finished(t, out2)
		if got := r.recorded(); count(got, "hold-wait") != 1 || r.ledger.Checkpoint().Sequence != 3 {
			t.Fatalf("calls %s, sequence %d", strings.Join(got, " "), r.ledger.Checkpoint().Sequence)
		}
	})
	t.Run("RefusedStepStopsTheRest", func(t *testing.T) {
		r := newHomeRig(t)
		r.enrollProject("alpha")
		at := r.ledger.Checkpoint()
		r.recorded()
		out, diag := r.run(1, r.projectArgs("mirror-1")...)
		if out != "" || !strings.Contains(diag, "project mirror-1 seed:") || strings.Contains(diag, "confirm") || strings.Contains(diag, "open") {
			t.Fatalf("stdout %q, stderr %q", out, diag)
		}
		r.expectCalls(session...)
		if r.ledger.Checkpoint() != at {
			t.Fatal("a refused step appended")
		}
		r.yielded()
	})
	t.Run("RefusesWithoutDaemonPin", func(t *testing.T) {
		r := newHomeRig(t)
		must(t, os.Remove(r.pinPath()))
		before := r.witness()
		_, diag := r.run(1, r.projectArgs("alpha")...)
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
		before := r.witness()
		r.recorded()
		for _, name := range []string{"Bad", "-a", strings.Repeat("p", 64), "alpha/coord"} {
			_, diag := r.run(1, r.projectArgs(name)...)
			if !strings.Contains(diag, "project") {
				t.Errorf("%q: %q", name, diag)
			}
		}
		r.expectCalls()
		if r.ledger.Checkpoint() != at || r.witness() != before {
			t.Fatal("a refused name reached the ledger or the witness")
		}
	})
	t.Run("BusyWhileServing", func(t *testing.T) {
		r := newHomeRig(t)
		s := r.startServe()
		ledger, err := s.store().Ledger()
		must(t, err)
		r.recorded()
		before := r.witness()
		_, diag := r.run(1, r.projectArgs("alpha")...)
		if !strings.Contains(diag, "busy") || r.witness() != before {
			t.Fatalf("refusal %q", diag)
		}
		r.expectCalls()
		after, err := s.store().Ledger()
		must(t, err)
		if after.Checkpoint() != ledger.Checkpoint() {
			t.Fatal("a refused command appended")
		}
		s.stop()
	})
	t.Run("StepVerbsRefused", func(t *testing.T) {
		r := newHomeRig(t)
		r.enrollProject("alpha")
		at := r.ledger.Checkpoint()
		r.recorded()
		flags := r.projectArgs("alpha")[2:]
		cases := [][]string{append([]string{"project"}, flags...), append([]string{"project", "enroll", "enroll"}, flags...)}
		for _, verb := range []string{"seed", "confirm", "open"} {
			cases = append(cases, append([]string{"project", verb}, flags...))
		}
		for _, c := range cases {
			var out, diag bytes.Buffer
			if code := run(c, &out, &diag, 1000); code != 2 || out.Len() != 0 || diag.String() != usage+"\n" {
				t.Errorf("%q: exit %d, stdout %q, stderr %q", c, code, out.String(), diag.String())
			}
		}
		r.expectCalls()
		if r.ledger.Checkpoint() != at {
			t.Fatal("a refused verb appended")
		}
	})
	t.Run("YieldsAtEnd", func(t *testing.T) {
		r := newHomeRig(t)
		r.enrollProject("alpha")
		r.yielded()
		r.expectCalls(session...)
		s := r.startServe()
		r.ordinaryClaim()
		if code, out, _ := s.stop(); code != 0 || !strings.HasSuffix(out, "yielded=true\n") {
			t.Fatalf("serve --managed after project enroll: exit %d, %q", code, out)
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
		r.enrollProject("alpha")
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
