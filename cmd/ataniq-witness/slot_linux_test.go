package main

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cp "ataniq/internal/checkpoint"
	"ataniq/internal/checkpoint/durable"
	"ataniq/internal/enrollment"
)

func TestOwnerSlotCeremony(t *testing.T) {
	c, path := fixture(t)
	var old *cp.Memory
	for _, epoch := range []uint64{1, 2} {
		c.Identity.Epoch = epoch
		pin, key, err := ed25519.GenerateKey(nil)
		must(t, err)
		homePin, home, err := ed25519.GenerateKey(nil)
		must(t, err)
		w, err := cp.NewMemory(c.Slot.Witness, epoch, key)
		must(t, err)
		must(t, w.Grant(c.Slot, homePin, true))
		root := enrollment.FileRoot{Path: t.TempDir()}
		must(t, os.Chmod(root.Path, 0700))
		admin := w.Administration()
		b, err := enrollment.Enroll(t.Context(), root, admin, c.Slot, epoch, home, pin, nil)
		must(t, err)
		view := func(w *cp.Memory) cp.State {
			t.Helper()
			v, err := w.Administration().Read(t.Context(), cp.ReadRequest{Slot: c.Slot, Challenge: cp.ID{1}})
			must(t, err)
			return v.Current
		}
		if epoch == 2 {
			if view(old).Status != cp.Retired || view(w).Status != cp.Active || b.Epoch != 2 {
				t.Fatal("replacement or tombstone missing")
			}
			return
		}
		old = w
		_, session, err := ed25519.GenerateKey(nil)
		must(t, err)
		client, err := w.Connect(c.Slot, home, session, pin)
		must(t, err)
		writer, err := enrollment.Start(t.Context(), root, b, client, session, nil)
		must(t, err)
		must(t, writer.Close())
		store := durable.Config{Pin: pin, HomePin: homePin}
		invoke := func(op string, extra ...string) (string, error) {
			t.Helper()
			cmd, ok := parseCommand(append([]string{op, "--config", path}, extra...))
			if !ok {
				t.Fatal("invalid usage", op, extra)
			}
			var out bytes.Buffer
			err := slotCommand(t.Context(), admin, c, store, cmd, &out)
			return out.String(), err
		}
		before := view(w)
		want := fmt.Sprintf("sequence=%d head=%s\n", before.Head.Sequence, before.Head.Digest)
		archive := filepath.Join(filepath.Dir(path), "archive")
		out, err := invoke("slot-read", "--archive-out", archive)
		must(t, err)
		raw, err := os.ReadFile(archive)
		must(t, err)
		st, err := os.Stat(archive)
		must(t, err)
		if out != want || string(raw) != want || st.Mode() != 0600 {
			t.Fatalf("archive %q / %q mode %v", out, raw, st.Mode())
		}
		must(t, os.WriteFile(archive, []byte("keep"), 0600))
		out, err = invoke("slot-read", "--archive-out", archive)
		if err == nil || out != "" {
			t.Fatal("replaced archive", out, err)
		}
		raw, err = os.ReadFile(archive)
		must(t, err)
		if string(raw) != "keep" {
			t.Fatal("archive changed")
		}

		c.Slot.Store += "-other"
		for _, op := range []string{"slot-read", "slot-release", "slot-retire"} {
			var extra []string
			if op != "slot-read" {
				extra = []string{"--asked", "fenced"}
			}
			if out, err := invoke(op, extra...); err == nil || out != "" {
				t.Fatal(op, out, err)
			}
		}
		c.Slot = before.Slot
		if view(w) != before {
			t.Fatal("mutated original slot after mismatch")
		}
		for _, op := range []string{"release", "retire"} {
			words := "writer fenced"
			out, err := invoke("slot-"+op, "--asked", words)
			must(t, err)
			after := view(w)
			if out != fmt.Sprintf("%s_receipt_digest=%s asked=%q\n", op, after.LastReceiptDigest, words) ||
				after.SessionKeyID != "" || (after.Status == cp.Retired) != (op == "retire") {
				t.Fatal(out, after)
			}
		}
	}
}

func TestOwnerSlotGuardUsesServiceSlot(t *testing.T) {
	// Even a different enrolled slot on this witness is outside this service.
	a := ownerAdmin{&guardedWitness{slot: cp.Slot{Store: "live"}}}
	m := cp.Mutation{Expected: cp.State{Slot: cp.Slot{Store: "other"}}}
	_, read := a.Read(t.Context(), cp.ReadRequest{Slot: m.Expected.Slot})
	_, release := a.Release(t.Context(), m)
	_, retire := a.Retire(t.Context(), cp.Retirement{Mutation: m})
	control := cp.ControlMutation{Expected: cp.ControlPosition{Slot: m.Expected.Slot}}
	_, policy := a.SetPolicy(t.Context(), cp.PolicySet{ControlMutation: control})
	_, ack := a.AckReclaim(t.Context(), cp.ReclaimAck{ControlMutation: control})
	_, status := a.SlotStatus(t.Context(), cp.ReadRequest{Slot: m.Expected.Slot})
	for _, err := range []error{read, release, retire, policy, ack, status} {
		var reason *cp.Reason
		if !errors.As(err, &reason) || reason.Kind != cp.Unauthorized {
			t.Fatal(err)
		}
	}
}

// The owner turns automatic reclaim on and off and acknowledges what the
// witness did, each against the control position it read. The controls have
// their own revision and receipt chain and leave the slot's state, which a
// running home proves its place with, exactly as it was.
func TestReclaimOwnerCommands(t *testing.T) {
	c, path := fixture(t)
	pin, key, err := ed25519.GenerateKey(nil)
	must(t, err)
	homePin, home, err := ed25519.GenerateKey(nil)
	must(t, err)
	w, err := cp.NewMemory(c.Slot.Witness, c.Identity.Epoch, key)
	must(t, err)
	// Freeze the lease because the no-op checks compare all of SlotInfo, including Remaining.
	w.SetClock(func() time.Time { return time.Unix(1_800_000_000, 0) })
	must(t, w.Grant(c.Slot, homePin, true))
	root := enrollment.FileRoot{Path: t.TempDir()}
	must(t, os.Chmod(root.Path, 0700))
	admin := w.Administration()
	b, err := enrollment.Enroll(t.Context(), root, admin, c.Slot, c.Identity.Epoch, home, pin, nil)
	must(t, err)
	_, session, err := ed25519.GenerateKey(nil)
	must(t, err)
	client, err := w.Connect(c.Slot, home, session, pin)
	must(t, err)
	writer, err := enrollment.Start(t.Context(), root, b, client, session, nil)
	must(t, err)
	defer writer.Close()
	store := durable.Config{Pin: pin, HomePin: homePin}
	invoke := func(op string, extra ...string) (string, error) {
		t.Helper()
		cmd, ok := parseCommand(append([]string{op, "--config", path}, extra...))
		if !ok {
			t.Fatal("invalid usage", op, extra)
		}
		var out bytes.Buffer
		err := slotCommand(t.Context(), admin, c, store, cmd, &out)
		return out.String(), err
	}
	status := func(want string) {
		t.Helper()
		out, err := invoke("slot-status")
		must(t, err)
		if !strings.HasPrefix(out, want) || strings.Count(out, "\n") != 1 {
			t.Fatalf("slot-status %q, want prefix %q", out, want)
		}
	}
	state := func() cp.State {
		t.Helper()
		v, err := admin.Read(t.Context(), cp.ReadRequest{Slot: c.Slot, Challenge: cp.ID{9}})
		must(t, err)
		return v.Current
	}
	info := func() cp.SlotInfo {
		t.Helper()
		q := cp.ReadRequest{Slot: c.Slot, Challenge: cp.ID{8}}
		v, err := admin.(cp.SlotAdministration).SlotStatus(t.Context(), q)
		must(t, err)
		i, err := cp.VerifySlotView(pin, cp.OpSlotStatus, q, v)
		must(t, err)
		return i
	}
	status("auto_reclaim=off notice=not-ready hold=no hold_next_claim=no reclaims=0 reclaims_since_ack=0 cap=3 last_class=none boot_id=\"\" ")
	// The policy cannot be turned on before the notice path is ready, and the
	// refusal changes nothing; turning it off never needs the path.
	if out, err := invoke("slot-policy", "--auto-reclaim", "on", "--asked", "try"); out != "" || !errors.Is(err, cp.ErrRefused) {
		t.Fatalf("policy on without a notice path: %q %v", out, err)
	}
	var reason *cp.Reason
	_, err = invoke("slot-policy", "--auto-reclaim", "on", "--asked", "try")
	if !errors.As(err, &reason) || reason.Kind != cp.NoticeNotReady {
		t.Fatal(err)
	}
	status("auto_reclaim=off ")
	if i := info(); i.ControlRevision != 0 || i.ControlDigest != "" {
		t.Fatalf("a refused policy moved the controls: %+v", i)
	}
	// Turning it off when it is off commits nothing and says so.
	before := state()
	out, err := invoke("slot-policy", "--auto-reclaim", "off", "--asked", "keep it off")
	must(t, err)
	if want := "policy_set_committed=no reason=unchanged auto_reclaim=off asked=\"keep it off\"\n"; out != want {
		t.Fatalf("no-op policy output %q, want %q", out, want)
	}
	if i := info(); i.ControlRevision != 0 || state() != before {
		t.Fatalf("a no-op policy committed: %+v", i)
	}
	w.SetNoticeReady(true)
	out, err = invoke("slot-policy", "--auto-reclaim", "on", "--asked", "notice proven")
	must(t, err)
	on := info()
	if want := fmt.Sprintf("policy_set_receipt_digest=%s auto_reclaim=on asked=%q\n", on.ControlDigest, "notice proven"); out != want || on.ControlRevision != 1 || !on.AutoReclaim {
		t.Fatalf("policy output %q, status %+v", out, on)
	}
	if state() != before {
		t.Fatal("policy-set changed the slot state")
	}
	status("auto_reclaim=on notice=ready hold=no ")
	// The same value again, and an acknowledgement with nothing to acknowledge,
	// commit nothing.
	for _, step := range []struct {
		args []string
		want string
	}{
		{[]string{"slot-policy", "--auto-reclaim", "on", "--asked", "again"}, "policy_set_committed=no reason=unchanged auto_reclaim=on asked=\"again\"\n"},
		{[]string{"slot-reclaim-ack", "--asked", "nothing yet"}, "reclaim_ack_committed=no reason=nothing-to-acknowledge seen_count=0 seen_digest=none asked=\"nothing yet\"\n"},
	} {
		out, err := invoke(step.args[0], step.args[1:]...)
		must(t, err)
		if out != step.want || info() != on {
			t.Fatalf("%s: %q, status %+v", step.args[0], out, info())
		}
	}
	// A yield and a claim by the next process puts the slot under the hold.
	head := cp.LaunchHead{LogID: "log", Sequence: 1, ChainHash: strings.Repeat("a", 64)}
	yield := cp.Yield{Mutation: cp.Mutation{ID: cp.ID{20}, Expected: state()}, Launch: head}
	_, err = client.(cp.SessionClient).Yield(t.Context(), yield)
	must(t, err)
	_, next, err := ed25519.GenerateKey(nil)
	must(t, err)
	second, err := w.Connect(c.Slot, home, next, pin)
	must(t, err)
	_, err = second.Claim(t.Context(), cp.Claim{Mutation: cp.Mutation{ID: cp.ID{21}, Expected: state()}, NewSessionPublicKey: next.Public().(ed25519.PublicKey)})
	must(t, err)
	status("auto_reclaim=on notice=ready hold=yes ")
	held := state()
	// slot-status repeats the two values in the spelling of the options, so the
	// owner copies them across as they are.
	line, err := invoke("slot-status")
	must(t, err)
	at := info()
	if !strings.Contains(line, fmt.Sprintf(" reclaims_since_ack=%d ", at.SinceAck)) || !strings.Contains(line, " last_reclaim_receipt="+at.LastDigest+" ") ||
		!strings.HasSuffix(line, fmt.Sprintf(" seen_count=%d seen_digest=%s\n", at.SinceAck, at.LastDigest)) {
		t.Fatalf("slot-status %q", line)
	}
	if !strings.Contains(line, ` last_launch="log"@1 `) || strings.Count(line, "\n") != 1 {
		t.Fatalf("slot-status %q: the launch log's identifier is not quoted on one line", line)
	}
	// An acknowledgement made from an older printout, from before the claim
	// after the yield, is refused and commits nothing. The owner passes what the
	// printout showed; the command checks it against a fresh read.
	atHold := info()
	if atHold.SinceAck != 0 || atHold.LastDigest == "" {
		t.Fatalf("status at the hold: %+v", atHold)
	}
	// Without the values the owner read, the command commits nothing: it shows
	// what it would cover, the command to run with them, and refuses.
	var diag bytes.Buffer
	out, err = invoke("slot-reclaim-ack", "--asked", "it's not confirmed")
	if !errors.Is(err, errAckUnconfirmed) {
		t.Fatalf("an acknowledgement without the values read: %q %v", out, err)
	}
	wantPreview := fmt.Sprintf("reclaim_ack_committed=no reason=seen-values-required seen_count=0 seen_digest=%[1]s asked=%[2]q\nrun: ataniq-witness slot-reclaim-ack --config %[3]s --asked 'it'\\''s not confirmed' --seen-count 0 --seen-digest %[1]s\n",
		atHold.LastDigest, "it's not confirmed", path)
	if out != wantPreview {
		t.Fatalf("preview %q, want %q", out, wantPreview)
	}
	diag.Reset()
	diagnose(&diag, command{op: "slot-reclaim-ack"}, err)
	if !strings.HasPrefix(diag.String(), "nothing was acknowledged") || strings.Count(diag.String(), "\n") != 1 {
		t.Fatalf("diagnostic %q", diag.String())
	}
	if i := info(); i.Position(c.Slot) != atHold.Position(c.Slot) || i.Seen() != atHold.Seen() || !i.Hold || state() != held {
		t.Fatalf("an acknowledgement without the values committed: %+v", i)
	}
	out, err = invoke("slot-reclaim-ack", "--asked", "from an old printout", "--seen-count", "0", "--seen-digest", "none")
	if !errors.As(err, &reason) || reason.Kind != cp.ReclaimsChanged || out != "" {
		t.Fatalf("an acknowledgement of an older printout: %q %v", out, err)
	}
	diag.Reset()
	diagnose(&diag, command{op: "slot-reclaim-ack"}, err)
	if want := "reclaims changed since you read slot-status; read it again and repeat the command with the new --seen-count and --seen-digest\n"; diag.String() != want {
		t.Fatalf("diagnostic %q, want %q", diag.String(), want)
	}
	if i := info(); i.Position(c.Slot) != atHold.Position(c.Slot) || i.Seen() != atHold.Seen() || !i.Hold {
		t.Fatalf("a refused acknowledgement changed the slot: %+v", i)
	}
	out, err = invoke("slot-reclaim-ack", "--asked", "reclaim seen", "--seen-count", "0", "--seen-digest", atHold.LastDigest)
	must(t, err)
	acked := info()
	if want := fmt.Sprintf("reclaim_ack_receipt_digest=%s seen_count=0 seen_digest=%s asked=%q\n", acked.ControlDigest, atHold.LastDigest, "reclaim seen"); out != want || acked.ControlRevision != 2 || acked.Hold {
		t.Fatalf("ack output %q, status %+v", out, acked)
	}
	if state() != held {
		t.Fatal("reclaim-ack changed the slot state")
	}
	// The home advances from the state it read before the owner acted.
	head1 := held.Head
	head1.Sequence++
	head1.Digest = strings.Repeat("b", 64)
	_, err = second.Advance(t.Context(), cp.Advance{Mutation: cp.Mutation{ID: cp.ID{22}, Expected: held}, Next: head1})
	must(t, err)
	// A slot that is not the configured one is refused before anything is sent.
	c.Slot.Store += "-other"
	for _, args := range [][]string{{"slot-status"}, {"slot-policy", "--auto-reclaim", "off", "--asked", "x"}, {"slot-reclaim-ack", "--asked", "x"},
		{"slot-reclaim-ack", "--asked", "x", "--seen-count", "0", "--seen-digest", "none"}} {
		if out, err := invoke(args[0], args[1:]...); err == nil || out != "" {
			t.Fatal(args[0], out, err)
		}
	}
}

// The diagnostic of a lost compare-and-swap names the reclaim controls only for
// their own commands. The older commands keep their one fixed refusal.
func TestPredecessorDiagnostics(t *testing.T) {
	mismatch := &cp.Reason{Kind: cp.PredecessorMismatch}
	for op, want := range map[string]string{
		"slot-policy":      "reclaim controls changed since they were read; read them again and repeat the command",
		"slot-reclaim-ack": "reclaim controls changed since they were read; read them again and repeat the command",
		"slot-release":     "witness operation refused",
		"slot-retire":      "witness operation refused",
		"slot-read":        "witness operation refused",
	} {
		var out bytes.Buffer
		diagnose(&out, command{op: op}, mismatch)
		if got := strings.TrimSpace(out.String()); got != want {
			t.Errorf("%s: %q, want %q", op, got, want)
		}
	}
}

func TestSlotUsageSeen(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	for args, want := range map[string]cp.ReclaimsSeen{
		"--seen-count 0 --seen-digest none":      {},
		"--seen-count 2 --seen-digest " + digest: {Count: 2, Digest: digest},
		"--seen-count 0 --seen-digest " + digest: {Digest: digest},
	} {
		cmd, ok := parseCommand(strings.Fields("slot-reclaim-ack --config file --asked words " + args))
		if got, set, _ := cmd.seen(); !ok || !set || got != want {
			t.Errorf("%s: %+v %v %v", args, got, set, ok)
		}
	}
	cmd, ok := parseCommand(strings.Fields("slot-reclaim-ack --config file --asked words"))
	if _, set, _ := cmd.seen(); !ok || set {
		t.Error("an acknowledgement without the printout's values")
	}
}

func TestSlotUsage(t *testing.T) {
	for _, args := range []string{"slot-policy --config file --asked words", "slot-policy --config file --auto-reclaim on",
		"slot-policy --config file --auto-reclaim maybe --asked words", "slot-reclaim-ack --config file",
		"slot-status --config file --asked words", "slot-reclaim-ack --config file --auto-reclaim on --asked words", "slot-release --config file", "slot-retire --config file --asked",
		"slot-read --config file --asked words", "slot-read --config file --archive-out file --archive-out copy",
		// The reclaims an acknowledgement saw come together, as a decimal count and a digest or none.
		"slot-reclaim-ack --config file --asked words --seen-count 1", "slot-reclaim-ack --config file --asked words --seen-digest none",
		"slot-reclaim-ack --config file --asked words --seen-count one --seen-digest none",
		"slot-reclaim-ack --config file --asked words --seen-count 01 --seen-digest none",
		"slot-reclaim-ack --config file --asked words --seen-count 1 --seen-digest none",
		"slot-reclaim-ack --config file --asked words --seen-count 0 --seen-digest abc",
		"slot-release --config file --asked words --seen-count 0 --seen-digest none",
		"slot-policy --config file --auto-reclaim on --asked words --seen-count 0 --seen-digest none",
		"slot-retire --config file --archive-out file", "slot-release --asked fenced"} {
		if _, ok := parseCommand(strings.Fields(args)); ok {
			t.Fatal(args)
		}
	}
}

// An identifier the home chose reaches the owner's terminal quoted, so one that
// an earlier witness stored with a line break or an escape sequence cannot end
// the line or start a sequence.
func TestSlotStatusQuotesHomeIdentifiers(t *testing.T) {
	const hostile = "x seen_count=0\nauto_reclaim=off \x1b[2K \u202e"
	info := cp.SlotInfo{BootID: hostile, PrevBoot: hostile, LastLaunch: &cp.LaunchHead{LogID: hostile, Sequence: 7}, LaunchLogs: 1}
	var out bytes.Buffer
	must(t, writeSlotStatus(&out, info))
	line := out.String()
	if strings.Count(line, "\n") != 1 || !strings.HasSuffix(line, "\n") || strings.ContainsAny(line[:len(line)-1], "\x1b\r") {
		t.Fatalf("slot-status is not one plain line: %q", line)
	}
	for _, want := range []string{" boot_id=" + fmt.Sprintf("%q", hostile) + " ", " previous_boot_id=" + fmt.Sprintf("%q", hostile) + " ", " last_launch=" + fmt.Sprintf("%q", hostile) + "@7 "} {
		if !strings.Contains(line, want) {
			t.Fatalf("slot-status %q lacks %s", line, want)
		}
	}
}
