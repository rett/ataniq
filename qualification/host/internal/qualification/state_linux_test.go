//go:build linux && amd64

package qualification

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
)

func emptyFixture(t *testing.T) *hostFixture {
	t.Helper()
	x := testHost(t)
	bindFixture(t, x)
	x.a.Empty, x.a.TargetExited, x.a.SliceStopped = true, true, true
	if err := x.c.Save(x.a, "empty", "prior reason"); err != nil {
		t.Fatal(err)
	}
	return x
}

func TestFailedCompletionKeepsPriorPhaseAndStickyRestartFence(t *testing.T) {
	for _, kind := range []string{"size", "random", "attempt-identity", "campaign-identity", "missing-attempt", "linked-attempt", "invalid-id", "invalid-phase", "nil", "file-sync", "rename", "parent-sync"} {
		t.Run(kind, func(t *testing.T) {
			x := emptyFixture(t)
			path := filepath.Join(x.c.Path, x.a.ID)
			before, err := os.ReadFile(filepath.Join(path, "intent.json"))
			if err != nil {
				t.Fatal(err)
			}
			oldID, oldRoot := x.a.ID, x.a.Root
			phase, reason := "complete", "new reason"
			a := x.a
			repair := func() {}
			safeMarker := false
			switch kind {
			case "size":
				reason = strings.Repeat("x", MaxInputBytes+1)
				safeMarker = true
			case "random":
				x.c.updateID = func() (string, error) { return "", errors.New("entropy unavailable") }
				safeMarker = true
			case "attempt-identity":
				x.a.Root.Inode++
			case "campaign-identity", "missing-attempt", "linked-attempt":
				original := path
				if kind == "campaign-identity" {
					original = x.c.Path
				}
				held := filepath.Join(t.TempDir(), "held")
				if err := os.Rename(original, held); err != nil {
					t.Fatal(err)
				}
				if kind == "campaign-identity" {
					err = os.Mkdir(original, 0700)
				} else if kind == "linked-attempt" {
					err = os.Symlink(held, original)
				}
				if err != nil {
					t.Fatal(err)
				}
				repair = func() {
					// Neither a replacement root nor a link may receive a marker.
					if _, err := os.Lstat(filepath.Join(original, "sync-failed")); !os.IsNotExist(err) {
						t.Fatal("marker written under rejected root", err)
					}
					if kind != "missing-attempt" {
						if err := os.Remove(original); err != nil {
							t.Fatal(err)
						}
					}
					if err := os.Rename(held, original); err != nil {
						t.Fatal(err)
					}
				}
			case "invalid-id":
				foreign := filepath.Join(filepath.Dir(x.c.Path), "foreign")
				if err := os.Mkdir(foreign, 0700); err != nil {
					t.Fatal(err)
				}
				x.a.ID = "../foreign"
				repair = func() {
					if _, err := os.Lstat(filepath.Join(foreign, "sync-failed")); !os.IsNotExist(err) {
						t.Fatal("traversing ID wrote a foreign marker", err)
					}
				}
			case "invalid-phase":
				phase = "invented"
			case "nil":
				a = nil
			case "file-sync":
				x.c.syncFile = func(*os.File) error { return errors.New("file sync failed") }
				safeMarker = true
			case "rename":
				x.c.rename = func(int, string, int, string) error { return errors.New("rename failed") }
				safeMarker = true
			case "parent-sync":
				x.c.syncDir = func(*os.File) error { return errors.New("parent sync failed") }
				safeMarker = true
			}
			if x.c.Save(a, phase, reason) == nil {
				t.Fatal("completion failure hidden")
			}
			if x.a.Phase != "empty" || x.a.Reason != "prior reason" || !x.c.Blocked || !x.c.fenced {
				t.Fatal("failed update published phase/reason or lost sticky fence")
			}
			x.a.ID, x.a.Root = oldID, oldRoot
			repair()
			after, err := os.ReadFile(filepath.Join(path, "intent.json"))
			if err != nil || kind != "parent-sync" && !bytes.Equal(before, after) {
				t.Fatal("prior durable unresolved intent replaced on early failure", err)
			}
			_, err = os.Lstat(filepath.Join(path, "sync-failed"))
			if safeMarker && err != nil || !safeMarker && !os.IsNotExist(err) {
				t.Fatal("marker did not respect validated ownership", err)
			}
			// Prove the shared pointer did not make reconcile skip cleanup as complete.
			if x.c.Records[oldID] != x.a || x.c.Records[oldID].Phase == "complete" {
				t.Fatal("shared record completed before durability")
			}
			x.c.syncFile, x.c.syncDir = (*os.File).Sync, (*os.File).Sync
			x.c.rename, x.c.updateID = syscall.Renameat, randomID
			// Even a later successful completion cannot clear the controller fence or
			// erase it on restart, including when the original error had no safe root.
			if err := x.c.Save(x.a, "complete", "later completion"); err != nil {
				t.Fatal(err)
			}
			if !x.c.Blocked || !x.c.fenced {
				t.Fatal("later completion cleared the sticky fence")
			}
			if _, err := x.c.Prepare(x.a.Config); err == nil {
				t.Fatal("new start accepted after failed durability")
			}
			x.c.Close()
			c, err := OpenCampaign(x.c.Path)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if !c.Blocked || !c.fenced {
				t.Fatal("later completion erased restart fence")
			}
			if len(x.calls) != 0 {
				t.Fatal("state tests dispatched a supervisor command")
			}
		})
	}
}

func TestFailedCreateCannotBeClearedByExistingCompletion(t *testing.T) {
	x := emptyFixture(t)
	if err := x.c.Save(x.a, "complete", ""); err != nil {
		t.Fatal(err)
	}
	a, err := x.c.fresh(x.a.Config)
	if err != nil {
		t.Fatal(err)
	}
	x.c.syncDir = func(*os.File) error { return errors.New("create parent sync failed") }
	if x.c.create(a) == nil || !x.c.fenced {
		t.Fatal("failed create did not poison controller")
	}
	x.c.syncDir = (*os.File).Sync
	if err := x.c.Save(x.a, "complete", "later completion"); err != nil || !x.c.Blocked {
		t.Fatal("existing completion cleared create failure", err)
	}
	x.c.Close()
	c, err := OpenCampaign(x.c.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if !c.Blocked {
		t.Fatal("orphaned create lost restart fence")
	}
}

// openOn counts the test process's open files that are the folder h holds.
func openOn(t *testing.T, h *os.File) int {
	t.Helper()
	want, err := h.Stat()
	if err != nil {
		t.Fatal(err)
	}
	names, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, name := range names {
		// The handle that lists /proc/self/fd is gone by now: skip what fails.
		if fi, err := os.Stat(filepath.Join("/proc/self/fd", name.Name())); err == nil && os.SameFile(want, fi) {
			n++
		}
	}
	return n
}

func TestCampaignScan(t *testing.T) {
	// folder makes a folder holding the named empty files and opens it.
	folder := func(t *testing.T, names ...string) (string, *os.File) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "campaign")
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		for _, n := range names {
			if err := os.WriteFile(filepath.Join(path, n), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		h, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { h.Close() })
		return path, h
	}
	// scan runs scanCampaign and checks that it left no handle on the folder.
	scan := func(t *testing.T, h *os.File) ([]string, error) {
		t.Helper()
		before := openOn(t, h)
		entries, err := scanCampaign(h)
		if after := openOn(t, h); after != before {
			t.Errorf("%d open files on the folder after the scan, %d before", after, before)
		}
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		sort.Strings(names)
		return names, err
	}
	t.Run("a handle already read to its end still lists every name", func(t *testing.T) {
		_, h := folder(t, "controller.lock", "a", "b")
		if _, err := h.ReadDir(-1); err != nil {
			t.Fatal(err)
		}
		if _, err := h.ReadDir(1); err != io.EOF {
			t.Fatalf("a handle read to its end gave %v, want io.EOF", err)
		}
		names, err := scan(t, h)
		if err != nil || strings.Join(names, " ") != "a b controller.lock" {
			t.Fatalf("scan = %v, %v", names, err)
		}
	})
	t.Run("a folder without controller.lock is refused", func(t *testing.T) {
		_, h := folder(t, "a", "b")
		if names, err := scan(t, h); err == nil {
			t.Fatalf("scan = %v, want a refusal", names)
		}
	})
	t.Run("an empty folder is refused and is not io.EOF taken for success", func(t *testing.T) {
		_, h := folder(t)
		if names, err := scan(t, h); err == nil {
			t.Fatalf("scan = %v, want a refusal", names)
		}
	})
	t.Run("MaxEntries entries pass and one more is refused", func(t *testing.T) {
		names := []string{"controller.lock"}
		for i := 1; i < MaxEntries; i++ {
			names = append(names, fmt.Sprintf("e%03d", i))
		}
		path, h := folder(t, names...)
		if got, err := scan(t, h); err != nil || len(got) != MaxEntries {
			t.Fatalf("scan of %d entries = %d names, %v", MaxEntries, len(got), err)
		}
		if err := os.WriteFile(filepath.Join(path, "one-more"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := scan(t, h); err == nil {
			t.Fatalf("scan of %d entries = %d names, want a refusal", MaxEntries+1, len(got))
		}
	})
	t.Run("the folder the handle holds is scanned after a rename", func(t *testing.T) {
		path, h := folder(t, "controller.lock", "first")
		if err := os.Rename(path, path+".held"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		for _, n := range []string{"controller.lock", "second"} {
			if err := os.WriteFile(filepath.Join(path, n), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		names, err := scan(t, h)
		if err != nil || strings.Join(names, " ") != "controller.lock first" {
			t.Fatalf("scan = %v, %v; want the folder that was renamed", names, err)
		}
	})
}
