package leaddaemon

import (
	"bytes"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadlock"
)

func TestManagedJournalRestart(t *testing.T) {
	for _, damage := range []string{"none", "lost file", "lost folder", "lost pin", "lost both", "partial pin", "foreign pin", "torn", "rollback", "swap", "copy", "orphan marker", "marker survives", "marker missing"} {
		t.Run(damage, func(t *testing.T) {
			r := newMRRig(t)
			m := composeDeskFixture(t, newMRRun(t, r))
			dir := m.cfg.ControlDir
			path := filepath.Join(dir, controljournal.FileName)
			pin := filepath.Join(r.state, controlPin)
			marker := filepath.Join(dir, "key-add.used")
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			read := func(path string) []byte {
				t.Helper()
				b, err := os.ReadFile(path)
				must(err)
				return b
			}
			before := read(path)
			must(m.journal.AppendAdmitted(deskcontrol.AdmittedRecord{
				Principal: r.owner(), Seq: 1, AdmissionID: strings.Repeat("a", 32), CommandID: "brake",
				ConnHash: deskcontrol.HashConn(deskcontrol.ConnID{1}), Target: "alpha", Launch: "one", Op: deskcontrol.OpBrakeStop, PayloadDigest: mrHex("1234"),
			}))
			if damage == "marker survives" || damage == "marker missing" {
				must(m.journal.Event(controljournal.Record{Kind: controljournal.KindKeyAdd, Reason: "raised", CardID: "cc-add-1", CardDigest: mrHex("1"), NewKeyID: strings.Repeat("a", 16), CredentialSHA256: mrHex("a"), KeySHA256: mrHex("b")}))
			}
			closeSweepStores(t, m)
			switch damage {
			case "lost file", "marker survives":
				must(os.Remove(path))
			case "marker missing":
				must(os.Remove(marker))
			case "lost folder":
				must(os.RemoveAll(dir))
			case "lost pin":
				must(os.Remove(pin))
			case "lost both":
				must(os.RemoveAll(dir))
				must(os.Remove(pin))
			case "partial pin":
				must(os.Truncate(pin, 3))
			case "foreign pin":
				must(os.WriteFile(pin, read(filepath.Join(newMRRig(t).state, controlPin)), 0600))
			case "torn":
				must(os.WriteFile(path, append(read(path), '{'), 0600))
			case "rollback":
				must(os.WriteFile(path, before, 0600))
			case "swap", "copy":
				other := mrTemp(t)
				if damage == "swap" {
					j, err := controljournal.Create(other, controljournal.Options{Now: time.Now, Rand: rand.Reader})
					must(err)
					must(j.Close())
				} else {
					must(os.WriteFile(filepath.Join(other, controljournal.FileName), read(path), 0600))
				}
				must(os.Rename(filepath.Join(other, controljournal.FileName), path))
			case "orphan marker":
				must(os.WriteFile(marker, nil, 0600))
			}
			if m.firstManagedStart() {
				t.Fatal("live installation identified as new")
			}
			saved, prior := os.ReadFile(path)
			x := newMRRun(t, r)
			next := composeDeskFixture(t, x)
			if damage == "none" {
				if next.desk == nil {
					t.Fatal(x.log)
				}
				c, ok := next.journal.Lookup(controljournal.Principal(r.owner()), "brake")
				if !ok || c.State != controljournal.StateUncertain {
					t.Fatal(c)
				}
				return
			}
			if next.desk != nil || next.journal != nil || x.desk != nil || next.adminL != nil || x.gate.served != 0 {
				t.Fatal("served damaged state")
			}
			after, err := os.ReadFile(path)
			if !errors.Is(err, os.ErrNotExist) && err != nil || (prior == nil) != (err == nil) || !bytes.Equal(saved, after) {
				t.Fatal("modified journal on refusal")
			}
			if damage == "lost folder" || damage == "lost both" {
				if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("recreated control folder")
				}
			}
			if damage == "marker survives" {
				read(marker)
			}
			if damage == "marker missing" {
				if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("recreated marker")
				}
			}
		})
	}
}

func TestManagedRestartBootstrapEvidence(t *testing.T) {
	state := mrTemp(t)
	m := &managedDaemon{daemon: daemon{Config: Config{StateDir: state}}, cfg: ManagedConfig{GateDir: filepath.Join(state, "gate"), ControlDir: filepath.Join(state, "control")}}
	for _, path := range []string{leadlock.DaemonPath(state), filepath.Join(state, RegistryDirName), m.cfg.GateDir, m.cfg.ControlDir, filepath.Join(state, controlPin)} {
		if !m.firstManagedStart() {
			t.Fatal("empty state refused")
		}
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		if m.firstManagedStart() {
			t.Fatal("ignored", path)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}
