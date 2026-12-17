package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/leaddaemon"
	"ataniq/internal/leadlock"
)

func TestManagedLegacyRollback(t *testing.T) {
	r := unsealedRunRig(t)
	args := []string{"check-legacy-rollback", "--managed", "/managed.conf"}
	dir := filepath.Join(r.cfg.StateDir, leaddaemon.SeatGateDirName)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const header = "ataniq-ownerkeys 1"
	head := fmt.Sprintf("ataniq-ownerkeys-head 1 0 %x\n", sha256.Sum256([]byte(header)))
	for file, data := range map[string]string{"keys.log": header + "\n", "keys.head": head} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	lockPath := leadlock.DaemonPath(r.cfg.StateDir)
	if code := r.run(args); code == 0 || !strings.Contains(r.err.String(), "requires the existing daemon lock") {
		t.Fatalf("missing lock: %d, %s", code, r.err.String())
	}
	if _, err := os.Lstat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("check created the lock: %v", err)
	}
	const hint = "12345\n"
	if err := os.WriteFile(lockPath, []byte(hint), 0600); err != nil {
		t.Fatal(err)
	}
	if code := r.run(args); code != 0 {
		t.Fatalf("pristine rollback: %d, %s", code, r.err.String())
	}

	if got, err := os.ReadFile(lockPath); err != nil || string(got) != hint {
		t.Fatalf("check changed the lock: %q, %v", got, err)
	}

	lock, err := leadlock.Acquire(leadlock.DaemonPath(r.cfg.StateDir))
	if err != nil {
		t.Fatal(err)
	}
	if code := r.run(args); code == 0 {
		t.Fatal("passed with daemon running")
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}

	// An interrupted marker-first writer left the original empty list and head.
	marker := `{"at":"2026-01-01T00:00:00Z","enrollment_id":"` + strings.Repeat("a", 64) + `","seq":1,"type":"enrolled"}`
	if err := os.WriteFile(filepath.Join(dir, "keys.enrolled"), []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	r.err.Reset()
	if code := r.run(args); code == 0 || !strings.Contains(r.err.String(), "owner-recovery-needed") {
		t.Fatalf("marker-only rollback: %d, %s", code, r.err.String())
	}

	r.cfg.StateDir = filepath.Join(r.base, "absent")
	checkMissing := func() {
		t.Helper()
		r.err.Reset()
		code := r.run(args)
		if code != leaddaemon.ExitConfig || !strings.Contains(r.err.String(), "Keep the installed daemon") || strings.Contains(r.err.String(), "ataniqd init") {
			t.Fatalf("missing rollback state: exit %d, %s", code, r.err.String())
		}
	}
	checkMissing()
	if _, err := os.Lstat(r.cfg.StateDir); !os.IsNotExist(err) {
		t.Fatalf("check created the state folder: %v", err)
	}
	if err := os.Mkdir(r.cfg.StateDir, 0700); err != nil {
		t.Fatal(err)
	}
	checkMissing()
}
