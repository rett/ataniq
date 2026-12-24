package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/record"
	"ataniq/internal/seatapp"
)

func checkMarker(t *testing.T, dir string) {
	t.Helper()
	fi, err := os.Lstat(filepath.Join(dir, "key-add.used"))
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != 0 || fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected an empty private marker, got %v (%v)", fi, err)
	}
}

func TestKeyAddMarkerBeforeRelay(t *testing.T) {
	const target = "1234567890abcdef"
	req := seatapp.ControlActRequest{Act: seatapp.ControlActKeyRemove, Credential: testKeyID, RemoveKeyID: target}
	for _, call := range []string{"add", "remove", "request"} {
		t.Run(call, func(t *testing.T) {
			r := newRig(t)
			marker := filepath.Join(r.dir, "key-add.used")
			if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("a new journal already has a marker")
			}
			var syncs string
			r.j.syncMarker = func(f *os.File) error {
				if f == r.j.dir {
					syncs += "dir"
				} else {
					syncs += "file"
				}
				return f.Sync()
			}
			relay := func() {
				checkMarker(t, r.dir)
				if syncs != "filedir" {
					t.Errorf("marker syncs at relay: %q", syncs)
				}
				syncs = ""
			}
			r.inner.onDecide, r.inner.onAct = relay, relay
			send := func(approve bool) error {
				if call == "request" {
					r.inner.actRes.Card = "cc-remove"
					_, err := r.g.ControlAct(t.Context(), req)
					return err
				}
				g := golden(t, controlcard.KindKeyAdd)
				if call == "remove" {
					g = removalCard(t, target)
				}
				_, err := r.decide(g, approve)
				return err
			}
			if err := send(true); err != nil {
				t.Fatal(err)
			}
			if err := send(false); err != nil {
				t.Fatal(err)
			}
			_, sent, _ := r.inner.counts()
			if sent+len(r.inner.acts) != 2 {
				t.Fatal("missing relay")
			}
			// A previous success cannot excuse a later failure.
			if err := os.Remove(marker); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("missing", marker); err != nil {
				t.Fatal(err)
			}
			before := r.size()
			wantInhibited(t, call, send(false), codeJournalFailed)
			_, sent, dropped := r.inner.counts()
			if sent+len(r.inner.acts) != 2 || r.size() != before || (call != "request" && len(dropped) != 1) {
				t.Fatal("marker failure relayed, journaled or retained a decision")
			}
		})
	}
	r := newRig(t)
	r.attach(nil, r.gate)
	_, err := r.g.ControlAct(t.Context(), req)
	wantInhibited(t, "removal with no journal", err, codeJournalOff)
	if len(r.inner.acts) != 0 {
		t.Fatal("relayed a removal without a journal")
	}
}

func TestKeyAddMarkerSyncFailure(t *testing.T) {
	for _, folder := range []bool{false, true} {
		r := newRig(t)
		r.j.syncMarker = func(f *os.File) error {
			if (f == r.j.dir) == folder {
				return errors.New("sync failed")
			}
			return f.Sync()
		}
		_, err := r.decide(golden(t, controlcard.KindKeyAdd), true)
		wantInhibited(t, "marker sync failed", err, codeJournalFailed)
		if _, sent, dropped := r.inner.counts(); sent != 0 || len(dropped) != 1 || len(r.records()) != 1 {
			t.Fatal("marker sync failure did not stop the decision")
		}
	}
}

func TestKeyAddMarkerOnOtherCards(t *testing.T) {
	for _, code := range []string{"key-probation", "clock-back"} {
		for _, act := range []bool{false, true} {
			dir := journalDir(t)
			j := mustOpen(t, dir, journalOptions{})
			var e entry
			if act {
				e = &jAct{Kind: jkAct, Gate: goldenGate(t), Act: "lock", Principal: "desk:owner", Result: jrRefused, Code: code}
			} else {
				ref := mustAppend(t, j, decisionEntry(golden(t, controlcard.KindWindow), "approve"))
				e = &jOutcome{Kind: jkOutcome, Ref: ref, Result: jrRefused, Code: code}
			}
			before := readJournal(t, dir)
			j.syncMarker = func(f *os.File) error {
				if !bytes.Equal(before, readJournal(t, dir)) {
					t.Fatal("refusal reached the journal before the marker synced")
				}
				return f.Sync()
			}
			mustAppend(t, j, e)
			checkMarker(t, dir)
			j.Close()
		}
	}
}

func TestJournalRollbackPinnedFolder(t *testing.T) {
	dir := goodFile(t)
	// Even a dangling marker must refuse rollback.
	if err := os.Symlink("missing", filepath.Join(dir, keyAddMarker)); err != nil {
		t.Fatal(err)
	}
	res, reader, err := readJournalOnly(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	moved := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var out, errout bytes.Buffer
	if code := reader.checkRollback(res, &out, &errout); code != 1 || out.Len() != 0 ||
		errout.String() != "refused: legacy-rollback the seat journal holds key-add words\n" {
		t.Fatalf("rollback after folder replacement: %d %q %q", code, out.String(), errout.String())
	}
}

func TestJournalRollback(t *testing.T) {
	const (
		usage      = "ataniq-seat check-journal-rollback --seat-journal DIR"
		refused    = "refused: legacy-rollback the seat journal holds key-add words\n"
		unreadable = "ataniq-seat check-journal-rollback: the journal cannot be read in full\n"
	)
	run := func(t *testing.T, code int, stdout, stderr string, args ...string) {
		t.Helper()
		var out, errout bytes.Buffer
		got := dispatch(t.Context(), append([]string{"check-journal-rollback"}, args...), &out, &errout)
		if got != code || out.String() != stdout || errout.String() != stderr {
			t.Fatalf("got %d %q %q, want %d %q %q", got, out.String(), errout.String(), code, stdout, stderr)
		}
	}
	var help bytes.Buffer
	if dispatch(t.Context(), []string{"--help"}, &bytes.Buffer{}, &help) != 2 || !strings.Contains(help.String(), usage+"\n") {
		t.Fatalf("usage missing from help: %q", help.String())
	}
	run(t, 2, "", "Usage: "+usage+"\n", "--seat-journal", "relative")
	run(t, 1, "", unreadable, "--seat-journal", journalDir(t))
	run(t, 1, "", unreadable, "--seat-journal", writeFile(t, []byte("bad\n")))
	run(t, 1, "", unreadable, "--seat-journal", writeFile(t, []byte("torn")))
	dir := goodFile(t)
	writer := mustOpen(t, dir, journalOptions{})
	run(t, 1, "", "ataniq-seat check-journal-rollback: another writer holds the journal\n", "--seat-journal", dir)
	if journalCheck([]string{"--seat-journal", dir}, &bytes.Buffer{}, &bytes.Buffer{}) != 0 {
		t.Fatal("ordinary journal-check must still work while the writer is live")
	}
	writer.Close()
	run(t, 0, "journal rollback check passed: no key-add marker or words\n", "", "--seat-journal", dir)
	if err := os.WriteFile(filepath.Join(dir, "key-add.used"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, 1, "", refused, "--seat-journal", dir)

	for _, what := range []string{"key-add", "key-probation", "clock-back", "act"} {
		t.Run(what, func(t *testing.T) {
			r := newRig(t)
			switch what {
			case "key-add":
				if _, err := r.decide(golden(t, controlcard.KindKeyAdd), false); err != nil {
					t.Fatal(err)
				}
			case "act":
				r.inner.actErr = seatapp.ErrKeyProbation
				_, err := r.g.ControlAct(t.Context(), seatapp.ControlActRequest{
					Act: seatapp.ControlActKeyRemove, Credential: testKeyID, RemoveKeyID: "1234567890abcdef"})
				if err != seatapp.ErrKeyProbation || r.records()[1]["code"] != "key-probation" {
					t.Fatalf("act refusal: %v", err)
				}
			default:
				r.inner.decideErr = map[string]error{"key-probation": seatapp.ErrKeyProbation, "clock-back": seatapp.ErrClockBack}[what]
				if _, err := r.decide(removalCard(t, "1234567890abcdef"), true); err != r.inner.decideErr || r.records()[2]["code"] != what {
					t.Fatalf("decision refusal: %v", err)
				}
			}
			r.j.Close()
			path := filepath.Join(r.dir, "key-add.used")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			before := readJournal(t, r.dir)
			run(t, 1, "", refused, "--seat-journal", r.dir)
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("rollback check created the marker")
			}
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			openRefused(t, r.dir, journalOptions{})
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			mustOpen(t, r.dir, journalOptions{}).Close()
			checkMarker(t, r.dir)
			if !bytes.Equal(before, readJournal(t, r.dir)) {
				t.Fatal("rollback check or replay changed the records")
			}
		})
	}
}

// startCard is the golden start card after change.
func startCard(t *testing.T, change func(*controlcard.Start)) goldenCard {
	t.Helper()
	g := golden(t, controlcard.KindStart)
	change(g.card.Start)
	b, err := controlcard.Encode(g.card)
	if err != nil {
		t.Fatal(err)
	}
	return goldenCard{kind: g.kind, card: g.card, bytes: b, sha: record.Digest(b)}
}

func folderNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestJournalRollbackPermissionMode(t *testing.T) {
	const (
		passed     = "journal rollback check passed: no key-add marker or words\n"
		keyAdd     = "refused: legacy-rollback the seat journal holds key-add words\n"
		newer      = "refused: legacy-rollback the seat journal holds a start card with a permission mode an older seat cannot read\n"
		unreadable = "ataniq-seat check-journal-rollback: the journal cannot be read in full\n"
	)
	capital := startCard(t, func(s *controlcard.Start) { s.Provider.PermissionMode = "acceptEdits" })
	// The capitals of this card are all outside the mode.
	lower := startCard(t, func(s *controlcard.Start) {
		s.Provider.PermissionMode = "accept-edits"
		s.Provider.Build = "Build acceptEdits"
	})
	add := golden(t, controlcard.KindKeyAdd)
	for _, c := range []struct {
		name           string
		cards          []goldenCard
		decision, tail string
		code           int
		stdout, stderr string
	}{
		{"approved", []goldenCard{capital}, record.DecisionApprove, "", 1, "", newer},
		{"denied", []goldenCard{capital}, record.DecisionDeny, "", 1, "", newer},
		{"a later lower-case card does not clear it", []goldenCard{capital, lower}, record.DecisionApprove, "", 1, "", newer},
		{"lower-case mode", []goldenCard{golden(t, controlcard.KindStart)}, record.DecisionApprove, "", 0, passed, ""},
		{"capital elsewhere", []goldenCard{lower}, record.DecisionApprove, "", 0, passed, ""},
		{"both reasons", []goldenCard{capital, add}, record.DecisionApprove, "", 1, "", keyAdd + newer},
		{"torn tail", []goldenCard{capital}, record.DecisionApprove, "torn", 1, "", unreadable},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := journalDir(t)
			j := mustOpen(t, dir, journalOptions{})
			for _, g := range c.cards {
				mustAppend(t, j, outcomeEntry(mustAppend(t, j, decisionEntry(g, c.decision))))
			}
			j.Close()
			// The key-add words must be found in the journal too, so the
			// marker that they made goes.
			if err := os.Remove(filepath.Join(dir, keyAddMarker)); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			before := append(readJournal(t, dir), c.tail...)
			if err := os.WriteFile(journalPath(dir), before, 0o600); err != nil {
				t.Fatal(err)
			}
			var out, errout bytes.Buffer
			code := dispatch(t.Context(), []string{"check-journal-rollback", "--seat-journal", dir}, &out, &errout)
			if code != c.code || out.String() != c.stdout || errout.String() != c.stderr {
				t.Errorf("got %d %q %q, want %d %q %q", code, out.String(), errout.String(), c.code, c.stdout, c.stderr)
			}
			if !bytes.Equal(before, readJournal(t, dir)) {
				t.Error("the check changed the journal")
			}
			if names := folderNames(t, dir); !slices.Equal(names, []string{journalFileName}) {
				t.Errorf("the check left %q in the folder", names)
			}
		})
	}
	t.Run("a marker that cannot be checked comes first", func(t *testing.T) {
		dir := journalDir(t)
		j := mustOpen(t, dir, journalOptions{})
		mustAppend(t, j, decisionEntry(capital, record.DecisionApprove))
		j.Close()
		res, reader, err := readJournalOnly(dir, true)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		// Nothing can be looked up in a closed folder.
		reader.dir.Close()
		var out, errout bytes.Buffer
		if code := reader.checkRollback(res, &out, &errout); code != 1 || out.Len() != 0 || !res.newerMode ||
			errout.String() != "ataniq-seat check-journal-rollback: the marker cannot be checked\n" {
			t.Errorf("got %d %q %q, newer mode %v", code, out.String(), errout.String(), res.newerMode)
		}
	})
	t.Run("the writer makes no marker", func(t *testing.T) {
		dir := journalDir(t)
		for range 2 {
			j := mustOpen(t, dir, journalOptions{})
			mustAppend(t, j, outcomeEntry(mustAppend(t, j, decisionEntry(capital, record.DecisionApprove))))
			j.Close()
		}
		if names := folderNames(t, dir); !slices.Equal(names, []string{journalFileName}) {
			t.Errorf("the writer left %q in the folder", names)
		}
	})
}
