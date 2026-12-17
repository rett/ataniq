package main

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ataniq/internal/controljournal"
	"ataniq/internal/leaddaemon"
	"ataniq/internal/leadlock"
)

func TestKeyAddUsage(t *testing.T) {
	a := newTestApp(t, nil)
	if rc := a.run([]string{"--help"}); rc != 0 {
		t.Fatal(rc)
	}
	for _, line := range []string{
		"ataniqd admin pair --add [--replace] [--config CONFIG]",
		"ataniqd check-key-add-rollback --managed CONFIG",
	} {
		if !strings.Contains(a.out.String(), "       "+line+"\n") {
			t.Errorf("missing usage line %q", line)
		}
	}
}

func TestAdminKeyAddRefusals(t *testing.T) {
	admSkipTagged(t)
	for _, tc := range []struct {
		args                 []string
		word, advice, params string
	}{
		{[]string{"pair"}, "seat-confirm-needed", "admin pair --add", `{"replace":false}`},
		{[]string{"pair", "--add"}, "not-enrolled", "admin pair without --add", `{"add":true,"replace":false}`},
	} {
		w := admSetup(t)
		w.daemon.reply[leaddaemon.AdminPairCode] = admRefuse(tc.word)
		rc, out, diag := w.run(t, tc.args...)
		if rc != exitAdminRefused || out != "" || !strings.Contains(diag, "refused: "+tc.word+"\n") || !strings.Contains(diag, tc.advice) {
			t.Fatalf("%v: %d %q %q", tc.args, rc, out, diag)
		}
		reqs := w.daemon.requests()
		if len(reqs) != 1 || reqs[0].op != leaddaemon.AdminPairCode || string(reqs[0].raw[1:]) != tc.params {
			t.Fatalf("%v: requests %q", tc.args, reqs)
		}
	}
}

const testAddCard = "cc-0123456789abcdef0123456789abcdef"
const testAddID = "0123456789abcdef"

func addJournalWithHistory(t *testing.T, state string, legacy bool) *controljournal.Journal {
	t.Helper()
	dir := filepath.Join(state, managedControlDirName)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	open := controljournal.Create
	if legacy {
		old, err := os.ReadFile("../../internal/controljournal/testdata/window-v1.jsonl")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, controljournal.FileName), old, 0600); err != nil {
			t.Fatal(err)
		}
		open = controljournal.Open // writes the upgrade run
	}
	j, err := open(dir, controljournal.Options{Now: time.Now, Rand: rand.Reader})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	return j
}

func addTestEvent(t *testing.T, j *controljournal.Journal, card, reason string) {
	t.Helper()
	digest := strings.Repeat(testAddID, 4)
	r := controljournal.Record{Kind: controljournal.KindKeyAdd, CardID: card, Reason: reason}
	switch reason {
	case "raised":
		r.Principal, r.NewKeyID = "seat-owner", testAddID
		r.CardDigest, r.CredentialSHA256, r.KeySHA256 = digest, digest, digest
	case "approved", "denied":
		r.SeatKeyID, r.DecisionDigest, r.AssertionDigest = "fedcba9876543210", digest, digest
	}
	if err := j.Event(r); err != nil {
		t.Fatal(err)
	}
}

func TestAdminKeyAddWait(t *testing.T) {
	admSkipTagged(t)
	for _, name := range []string{"applied", "legacy-applied", "denied", "expired", "withdrawn", "void", "approved"} {
		t.Run(name, func(t *testing.T) {
			end, legacy := strings.CutPrefix(name, "legacy-")
			w := admSetup(t)
			w.cfg.StateDir = t.TempDir()
			w.cfg.DaemonUID = uint32(os.Geteuid())
			w.helloUID = w.cfg.DaemonUID
			j := addJournalWithHistory(t, w.cfg.StateDir, legacy)
			addTestEvent(t, j, testAddCard, "raised")
			w.input = "yes\n"
			admPairing(w)
			const guid = "00112233-4455-6677-8899-aabbccddeeff"
			n := 0
			w.daemon.reply[leaddaemon.AdminPairStatus] = func() (byte, any) {
				n++
				switch n {
				case 1:
					return leaddaemon.AdminKindOK, leaddaemon.AdminPairState{Phase: leaddaemon.AdminPhasePending,
						PendingID: "00112233445566778899aabbccddeeff", Words: admWords, Kind: "passkey", AAGUID: guid, BackupEligible: true}
				case 2:
					return leaddaemon.AdminKindOK, leaddaemon.AdminPairState{Phase: leaddaemon.AdminPhaseCard}
				}
				return leaddaemon.AdminKindOK, leaddaemon.AdminPairState{Phase: leaddaemon.AdminPhaseNone}
			}
			w.daemon.reply[leaddaemon.AdminPairConfirm] = admOK(leaddaemon.AdminPaired{
				ID: testAddID, Words: strings.Join(admWords, " "), Kind: "passkey", Card: testAddCard, Code: "K7Q-4MZ",
			})
			adminSleep = func(time.Duration) {
				w.sleeps++
				if end == "applied" || end == "void" {
					addTestEvent(t, j, testAddCard, "approved")
				}
				addTestEvent(t, j, testAddCard, end)
				// A different card's success cannot settle this one.
				for _, reason := range []string{"raised", "approved", "applied"} {
					addTestEvent(t, j, "cc-other", reason)
				}
			}
			rc, out, diag := w.run(t, "pair", "--add", "--replace")
			if reqs := w.daemon.requests(); len(reqs) != 5 || string(reqs[0].raw[1:]) != `{"add":true,"replace":true}` ||
				reqs[2].op != leaddaemon.AdminPairConfirm || w.sleeps != 1 {
				t.Fatalf("calls %q, sleeps %d", reqs, w.sleeps)
			}
			before, after, ok := strings.Cut(out, "Type yes")
			if !ok || !strings.Contains(before, "8. harbor\nClaimed, not proven: passkey\nAAGUID: "+guid+"\nbackup eligible: yes\nbacked up: no\n") ||
				!strings.Contains(after, "key-add card: K7Q-4MZ\n") || strings.Contains(out+diag, admCode) {
				t.Fatalf("comparison: %q %q", out, diag)
			}
			if end == "applied" {
				if rc != 0 || diag != "" || !strings.HasSuffix(after, "key-add: applied\npaired: "+testAddID+"\nwords: "+strings.Join(admWords, " ")+"\nkind: passkey\n") {
					t.Fatalf("applied: %d %q %q", rc, after, diag)
				}
			} else if rc != leaddaemon.ExitFailure || strings.Contains(after, "paired:") ||
				(end == "approved" && !strings.Contains(diag, "uncertain")) ||
				(end != "approved" && !strings.Contains(after, "key-add: "+end+"\n")) {
				t.Fatalf("%s: %d %q %q", end, rc, after, diag)
			}
		})
	}
}

func TestAdminKeyAddRequiresCard(t *testing.T) {
	admSkipTagged(t)
	w := admSetup(t)
	admPairing(w)
	w.input = "yes\n"
	rc, out, diag := w.run(t, "pair", "--add")
	if rc != leaddaemon.ExitProtocol || strings.Contains(out, "paired:") || !strings.Contains(diag, "outcome unknown") {
		t.Fatalf("confirmation without a card: %d %q %q", rc, out, diag)
	}
}

func TestManagedKeyAddRollback(t *testing.T) {
	args := []string{"check-key-add-rollback", "--managed", "/managed.conf"}
	for _, name := range []string{"clean", "legacy-clean", "legacy-record", "marker", "record", "unreadable", "missing", "torn", "running", "no-lock", "linked-marker", "linked-journal"} {
		t.Run(name, func(t *testing.T) {
			tc, legacy := strings.CutPrefix(name, "legacy-")
			var r *runRig
			var j *controljournal.Journal
			if legacy {
				r = unsealedRunRig(t)
				j = addJournalWithHistory(t, r.cfg.StateDir, true)
			} else {
				r = newRunRig(t)
			}
			dir := filepath.Join(r.cfg.StateDir, managedControlDirName)
			if tc == "record" {
				if j == nil {
					var err error
					j, err = controljournal.Open(dir, controljournal.Options{Now: time.Now, Rand: rand.Reader})
					if err != nil {
						t.Fatal(err)
					}
				}
				addTestEvent(t, j, testAddCard, "raised")
				addTestEvent(t, j, testAddCard, "withdrawn")
			}
			if j != nil {
				if err := j.Close(); err != nil {
					t.Fatal(err)
				}
			}
			lock := leadlock.DaemonPath(r.cfg.StateDir)
			if tc == "no-lock" {
				if err := os.Remove(lock); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(lock, []byte("42\n"), 0600); err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(dir, "key-add.used")
			file := filepath.Join(dir, controljournal.FileName)
			before, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			switch tc {
			case "marker":
				err = os.WriteFile(marker, nil, 0600)
			case "linked-marker":
				err = os.Symlink("absent", marker)
			case "linked-journal":
				if err = os.Rename(file, file+".old"); err == nil {
					err = os.Symlink(file+".old", file)
				}
			case "record":
				err = os.Remove(marker)
			case "unreadable":
				err = os.Chmod(dir, 0)
				defer os.Chmod(dir, 0700)
			case "missing":
				err = os.Remove(file)
			case "torn":
				before = append(before, '{')
				err = os.WriteFile(file, before, 0600)
			case "running":
				held, e := leadlock.Acquire(lock)
				if e != nil {
					t.Fatal(e)
				}
				defer held.Release()
			}
			if err != nil {
				t.Fatal(err)
			}
			want := leaddaemon.ExitConfig
			if tc == "clean" && !legacy {
				want = leaddaemon.ExitOK
			}
			if rc := r.run(args); rc != want {
				t.Fatalf("exit %d, want %d: %s", rc, want, r.err.String())
			}
			if tc != "unreadable" && tc != "missing" {
				if got, err := os.ReadFile(file); err != nil || string(got) != string(before) {
					t.Fatalf("journal changed: %v", err)
				}
			}
			if tc == "record" {
				if _, err := os.Lstat(marker); !os.IsNotExist(err) || !strings.Contains(r.err.String(), "holds key-add records") {
					t.Fatalf("marker: %v, diagnostic: %s", err, r.err.String())
				}
			}
			if tc == "no-lock" {
				if _, err := os.Lstat(lock); !os.IsNotExist(err) {
					t.Fatalf("lock created: %v", err)
				}
			}
		})
	}
}
