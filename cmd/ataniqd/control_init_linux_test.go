package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ataniq/internal/controljournal"
	"ataniq/internal/instanceid"
	"ataniq/internal/leaddaemon"
	"ataniq/internal/leadlock"
	"ataniq/internal/leadregistry"
)

func initControlCLI(t *testing.T, state string, want int, flags ...string) string {
	t.Helper()
	a := newTestApp(t, nil)
	args := append([]string{"init", "--state-dir", state}, flags...)
	if rc := a.run(args); rc != want || want != 0 && a.out.Len() != 0 {
		t.Fatalf("%v: exit %d, want %d, stdout %q, stderr %q", flags, rc, want, a.out.String(), a.err.String())
	}
	return a.out.String()
}

func checkControlRollback(t *testing.T, r *runRig, want int) {
	t.Helper()
	r.out.Reset()
	r.err.Reset()
	if rc := r.run([]string{"check-key-add-rollback", "--managed", "/managed.conf"}); rc != want || want != 0 && r.out.Len() != 0 {
		t.Fatalf("rollback: exit %d, want %d, stdout %q, stderr %q", rc, want, r.out.String(), r.err.String())
	}
}

func controlFiles(t *testing.T, state string) map[string][32]byte {
	t.Helper()
	files := make(map[string][32]byte)
	err := filepath.WalkDir(state, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			files[path] = [32]byte{}
			return nil
		}
		b, err := os.ReadFile(path)
		files[path] = sha256.Sum256(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestManagedControlInitClock(t *testing.T) {
	// The command and its managed daemon use the wall clock, independently
	// of the fake unit manager's clock in the test app.
	before := time.Now()
	r := newRunRig(t)
	after := time.Now()
	f, err := os.Open(filepath.Join(r.cfg.StateDir, managedControlDirName, controljournal.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var kinds []controljournal.Kind
	err = controljournal.Replay(f, func(rec controljournal.Record) error {
		kinds = append(kinds, rec.Kind)
		if rec.At.Before(before) || rec.At.After(after) {
			t.Errorf("%s timestamp %v outside managed init [%v, %v]", rec.Kind, rec.At, before, after)
		}
		return nil
	})
	if err != nil || len(kinds) != 2 || kinds[0] != controljournal.KindHeader || kinds[1] != controljournal.KindRun {
		t.Fatalf("initial control records %v, error %v", kinds, err)
	}
}

func TestManagedControlInitRetry(t *testing.T) {
	r := newRunRig(t)
	state := r.cfg.StateDir
	if _, err := os.Lstat(filepath.Dir(journalPath(state))); !os.IsNotExist(err) {
		t.Fatal("managed init created a registry", err)
	}
	// A first start can fail after taking the lock or during registry setup.
	for _, stage := range []string{"new", "directory", "empty", "bound"} {
		want := "journal=none"
		switch stage {
		case "directory":
			if err := os.Mkdir(filepath.Dir(journalPath(state)), 0700); err != nil {
				t.Fatal(err)
			}
		case "empty":
			if err := os.WriteFile(journalPath(state), nil, 0600); err != nil {
				t.Fatal(err)
			}
			want = "journal=existing"
		case "bound":
			reg, err := leadregistry.OpenManaged(filepath.Dir(journalPath(state)), leadregistry.Options{}, leadregistry.HomePins{
				Key: runHomeKey, LedgerID: runLedgerID, LaunchLogID: runLogID, BootID: "00112233-4455-6677-8899-aabbccddeeff",
			})
			if err != nil {
				t.Fatal(err)
			}
			initControlCLI(t, state, leaddaemon.ExitState, "--managed")
			if err := reg.Close(); err != nil {
				t.Fatal(err)
			}
			want = "journal=existing"
		}
		if err := os.WriteFile(leadlock.DaemonPath(state), []byte("42\n"), 0600); err != nil {
			t.Fatal(err)
		}
		before := controlFiles(t, state)
		if got := initControlCLI(t, state, 0, "--managed"); !strings.Contains(got, want+"\n") {
			t.Fatalf("%s: %q", stage, got)
		}
		checkControlRollback(t, r, 0)
		if !maps.Equal(before, controlFiles(t, state)) {
			t.Fatalf("%s: verification changed state", stage)
		}
	}
}

func TestManagedControlInitRestore(t *testing.T) {
	r := newRunRig(t)
	key, err := os.ReadFile(filepath.Join(r.cfg.StateDir, instanceid.FileName))
	if err != nil {
		t.Fatal(err)
	}
	base := shortDir(t)
	state := filepath.Join(base, "s")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, instanceid.FileName), key, 0600); err != nil {
		t.Fatal(err)
	}
	lock, err := leadlock.Acquire(leadlock.DaemonPath(state))
	if err != nil {
		t.Fatal(err)
	}
	before := controlFiles(t, state)
	initControlCLI(t, state, leaddaemon.ExitState, "--restored")
	if !maps.Equal(before, controlFiles(t, state)) {
		t.Fatal("restore changed locked state")
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	initControlCLI(t, state, 0, "--restored")
	restored := runRigAt(t, base)
	if restored.cfg.Instance.Authority != r.cfg.Instance.Authority || restored.cfg.Instance.Incarnation == r.cfg.Instance.Incarnation {
		t.Fatal("restore did not retain authority with a new incarnation")
	}
	before = controlFiles(t, state)
	initControlCLI(t, state, 0, "--managed")
	checkControlRollback(t, restored, 0)
	initControlCLI(t, state, leaddaemon.ExitState, "--restored", "--leave-old-journal")
	if !maps.Equal(before, controlFiles(t, state)) {
		t.Fatal("changed sealed restore")
	}
}

func TestControlInitRollbackBinding(t *testing.T) {
	r := newRunRig(t)
	before := controlFiles(t, r.cfg.StateDir)
	configured := r.cfg
	r.cfg.Instance.Incarnation = strings.Repeat("0", 32)
	checkControlRollback(t, r, leaddaemon.ExitConfig)
	if !strings.Contains(r.err.String(), "managed configuration") {
		t.Fatalf("missing instance check: %s", r.err.String())
	}
	r.cfg = configured
	r.cfg.DaemonUID++
	checkControlRollback(t, r, leaddaemon.ExitConfig)
	if !strings.Contains(r.err.String(), "daemon_uid") {
		t.Fatalf("missing caller check: %s", r.err.String())
	}
	// Simulate the configured user passing the caller check. The files
	// still belong to the original UID, so verification must refuse.
	r.geteuid = func() int { return int(r.cfg.DaemonUID) }
	checkControlRollback(t, r, leaddaemon.ExitConfig)
	if !strings.Contains(r.err.String(), "rollback refused") {
		t.Fatalf("missing ownership check: %s", r.err.String())
	}
	if !maps.Equal(before, controlFiles(t, r.cfg.StateDir)) {
		t.Fatal("changed state on configuration mismatch")
	}
}

func TestManagedControlInitRefusals(t *testing.T) {
	for _, damage := range []string{"identity only", "lost journal", "lost pin", "lost stores", "copy", "unsealed", "valid extra run", "missing lock", "running"} {
		t.Run(damage, func(t *testing.T) {
			var r *runRig
			if damage == "identity only" {
				r = unsealedRunRig(t)
			} else {
				r = newRunRig(t)
			}
			state := r.cfg.StateDir
			dir := filepath.Join(state, managedControlDirName)
			file := filepath.Join(dir, controljournal.FileName)
			pin := filepath.Join(state, "control.pin")
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			switch damage {
			case "lost journal":
				must(os.Remove(file))
			case "lost pin":
				must(os.Remove(pin))
			case "lost stores":
				must(os.RemoveAll(dir))
				must(os.Remove(pin))
				must(os.Remove(filepath.Join(state, leaddaemon.SeatGateDirName)))
			case "copy":
				b, err := os.ReadFile(file)
				must(err)
				must(os.WriteFile(file+".copy", b, 0600))
				must(os.Rename(file+".copy", file))
			case "unsealed":
				b, err := os.ReadFile(pin)
				must(err)
				must(os.WriteFile(pin, b[:bytes.IndexByte(b, '\n')+1], 0600))
			case "valid extra run":
				// Complete, canonical history with no key-add or marker,
				// but the stopped pin attests to a different history.
				j, err := controljournal.Open(dir, controljournal.Options{Now: time.Now, Rand: rand.Reader})
				must(err)
				must(j.Close())
			case "missing lock":
				must(os.Remove(leadlock.DaemonPath(state)))
			case "running":
				lock, err := leadlock.Acquire(leadlock.DaemonPath(state))
				must(err)
				defer lock.Release()
			}
			before := controlFiles(t, state)
			initControlCLI(t, state, leaddaemon.ExitState, "--managed")
			checkControlRollback(t, r, leaddaemon.ExitConfig)
			if !maps.Equal(before, controlFiles(t, state)) {
				t.Fatal("refusal changed state")
			}
		})
	}
}

func TestControlInitUnsafeRoot(t *testing.T) {
	for _, flag := range []string{"--managed", "--restored"} {
		for _, problem := range []string{"intermediate symlink", "setgid", "search only"} {
			t.Run(flag+"/"+problem, func(t *testing.T) {
				var state string
				if flag == "--restored" {
					state = unsealedRunRig(t).cfg.StateDir
					// Detect a rewritten PID as well as a replaced incarnation.
					if err := os.WriteFile(leadlock.DaemonPath(state), []byte("42\n"), 0600); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(filepath.Join(state, ".registry-check-123"), 0700); err != nil {
						t.Fatal(err)
					}
				} else {
					state = filepath.Join(shortDir(t), "s")
					if err := os.Mkdir(state, 0700); err != nil {
						t.Fatal(err)
					}
				}
				parent := filepath.Dir(state)
				path := state
				switch problem {
				case "intermediate symlink":
					link := filepath.Join(shortDir(t), "link")
					if err := os.Symlink(parent, link); err != nil {
						t.Fatal(err)
					}
					path = filepath.Join(link, filepath.Base(state))
				case "setgid":
					if err := os.Chmod(state, os.ModeSetgid|0700); err != nil {
						t.Fatal(err)
					}
				case "search only":
					if err := os.Chmod(parent, 0100); err != nil {
						t.Fatal(err)
					}
					defer os.Chmod(parent, 0700)
				}
				before := controlFiles(t, state)
				initControlCLI(t, path, leaddaemon.ExitState, flag)
				if !maps.Equal(before, controlFiles(t, state)) {
					t.Fatal("unsafe root refusal changed state")
				}
			})
		}
	}
}

func TestControlInitMissingRoot(t *testing.T) {
	parent := shortDir(t)
	link := filepath.Join(shortDir(t), "link")
	if err := os.Symlink(parent, link); err != nil {
		t.Fatal(err)
	}
	before := controlFiles(t, parent)
	initControlCLI(t, filepath.Join(link, "missing", "state"), leaddaemon.ExitState, "--managed")
	if !maps.Equal(before, controlFiles(t, parent)) {
		t.Fatal("created directories through a symlink")
	}
	if err := os.Chmod(parent, os.ModeSetgid|0700); err != nil {
		t.Fatal(err)
	}
	initControlCLI(t, filepath.Join(parent, "missing", "state"), leaddaemon.ExitState, "--managed")
	if !maps.Equal(before, controlFiles(t, parent)) {
		t.Fatal("created directories that inherit setgid")
	}
}

func TestControlInitReplacedRoot(t *testing.T) {
	state := filepath.Join(shortDir(t), "s")
	root, err := instanceid.OpenRoot(state, true)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.Rename(state, state+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	if err := checkPinnedControlRoot(root); err == nil {
		t.Fatal("accepted a different directory at the pinned root's path")
	}
}

func TestControlInitBeforeIdentity(t *testing.T) {
	for _, name := range []string{"daemon.lock", "linked lock", "control", "control.pin", "control.pin.tmp", "gate", "registry"} {
		t.Run(name, func(t *testing.T) {
			state := shortDir(t)
			var lock *leadlock.Lock
			var err error
			switch name {
			case "daemon.lock":
				lock, err = leadlock.Acquire(leadlock.DaemonPath(state))
			case "linked lock":
				other := filepath.Join(state, "evidence")
				if err = os.WriteFile(other, []byte("keep"), 0600); err == nil {
					err = os.Link(other, leadlock.DaemonPath(state))
				}
			default:
				err = os.Mkdir(filepath.Join(state, name), 0700)
			}
			if err != nil {
				t.Fatal(err)
			}
			before := controlFiles(t, state)
			initControlCLI(t, state, leaddaemon.ExitState, "--managed")
			if !maps.Equal(before, controlFiles(t, state)) {
				t.Fatal("published state on refusal")
			}
			if lock != nil {
				if err := lock.Release(); err != nil {
					t.Fatal(err)
				}
				initControlCLI(t, state, 0, "--managed")
			}
		})
	}
}
