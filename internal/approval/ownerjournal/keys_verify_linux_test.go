package ownerjournal

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// The refusals of VerifyKeys are tested in package seatkeys, where the check
// lives. This runs it through the journal's name for it.

// folderState is every name in the folder of a list with its mode, its
// inode, its times and its bytes, and the folder's own mode and times, so
// that any write, creation, rename or repair is seen.
func folderState(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		st := info.Sys().(*syscall.Stat_t)
		v := fmt.Sprint(info.Mode(), " ", st.Ino, " ", st.Nlink, " ", st.Mtim.Nano(), " ", st.Ctim.Nano())
		if info.Mode().IsRegular() {
			v += " " + string(fileBytes(t, p))
		}
		out[p] = v
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sameFolderState(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// aList makes a list of two credentials and a raised counter, closed.
func aList(t *testing.T) string {
	t.Helper()
	path := newKeyPath(t)
	k := mustOpenKeys(t, path)
	a := mustAdd(t, k, 1)
	mustAdd(t, k, 2)
	if err := k.RaiseCounter(a.ID, 4, base); err != nil {
		t.Fatal(err)
	}
	mustClose2(t, k)
	return path
}

// A list and its head that the journal opens are what VerifyKeys passes: it
// returns the file's bytes and its number of records, and the folder is as
// it was, to the inode and the time. An empty list with its head passes
// too.
func TestVerifyKeysPassesTheListTheJournalOpens(t *testing.T) {
	path := aList(t)
	before := folderState(t, filepath.Dir(path))
	got, err := VerifyKeys(path)
	if err != nil {
		t.Fatalf("VerifyKeys: %v", err)
	}
	if !bytes.Equal(got.Data, fileBytes(t, path)) || got.Records != 3 {
		t.Errorf("the snapshot: %d bytes, %d records", len(got.Data), got.Records)
	}
	if !bytes.Equal(got.Head, fileBytes(t, headPathOf(path))) {
		t.Errorf("the snapshot's head %q is not the head file's", got.Head)
	}
	if !sameFolderState(before, folderState(t, filepath.Dir(path))) {
		t.Error("VerifyKeys changed the folder")
	}
	empty := newKeyPath(t)
	mustClose2(t, mustOpenKeys(t, empty))
	if got, err := VerifyKeys(empty); err != nil || got.Records != 0 {
		t.Errorf("an empty list with its head: %+v, %v", got, err)
	}
	for _, bad := range []string{"relative/keys.log", path + "/", filepath.Dir(path) + "/./" + KeysFileName} {
		if _, err := VerifyKeys(bad); err == nil {
			t.Errorf("the path %q was taken", bad)
		}
	}
}
