package launcher

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launchhandoff/definition"
	holderwire "ataniq/internal/leadholder/wire"
)

// folderRig is a host and the folders of one launch of its fixture project.
func folderRig(t *testing.T) (*tree, *launchFolders, *[]chownCall) {
	t.Helper()
	tr := newTree(t)
	trust, err := loadTrust(tr.root, tr.lay)
	if err != nil {
		t.Fatal(err)
	}
	var calls []chownCall
	cfg := tr.config(newClock())
	cfg.Chown = func(f *os.File, uid, gid int) error {
		calls = append(calls, chownCall{f.Name(), uid, gid})
		return nil
	}
	_, rec := testRecord(t, recOpts{})
	lf, err := newLaunchFolders(cfg, trust.instances[tInst16], trust.projects[tProject], rec.Unit.Name)
	if err != nil {
		t.Fatal(err)
	}
	return tr, lf, &calls
}

func TestLaunchFolders(t *testing.T) {
	tr, lf, calls := folderRig(t)
	if ref := lf.checkParents(); ref != nil {
		t.Fatal(ref)
	}
	if ref := lf.checkAbsent(); ref != nil {
		t.Fatal(ref)
	}
	line := []byte("a signed line\n")
	if err := lf.make(line, rigDefinition()); err != nil {
		t.Fatal(err)
	}
	mode := func(p string) os.FileMode {
		t.Helper()
		st, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		return st.Mode()
	}
	if m := mode(lf.launch); !m.IsDir() || m.Perm() != 0o755 || m&os.ModeSetgid != 0 {
		t.Errorf("launch folder %v", m)
	}
	for _, d := range []string{filepath.Join(lf.launch, holderwire.ControlFolderName), lf.hook} {
		if m := mode(d); !m.IsDir() || m.Perm() != 0o750 || m&os.ModeSetgid == 0 {
			t.Errorf("%s %v", d, m)
		}
	}
	if m := mode(filepath.Join(lf.launch, holderStateFolderName)); !m.IsDir() || m.Perm() != 0o700 || m&os.ModeSetgid != 0 {
		t.Errorf("state folder %v", m)
	}
	for _, f := range []string{recordFileName, definition.FileName, holderwire.PeerFileName} {
		if m := mode(filepath.Join(lf.launch, f)); !m.IsRegular() || m.Perm() != 0o440 {
			t.Errorf("%s %v", f, m)
		}
	}
	if got := readFile(t, filepath.Join(lf.launch, recordFileName)); got != string(line) {
		t.Errorf("record copy %q", got)
	}
	if got := readFile(t, filepath.Join(lf.launch, definition.FileName)); got != string(rigDefinition()) {
		t.Error("launcher changed the approved definition")
	}
	peer, err := holderwire.DecodeEnrolledPeer([]byte(readFile(t, filepath.Join(lf.launch, holderwire.PeerFileName))))
	want := holderwire.EnrolledPeer{Version: 1, UID: tDaemonUID, GID: tDaemonGID, Cgroup: tDaemonCgroup}
	if err != nil || peer != want {
		t.Errorf("peer file %+v %v", peer, err)
	}
	root := os.Geteuid()
	var got [][2]int
	var names []string
	for _, c := range *calls {
		got = append(got, [2]int{c.uid, c.gid})
		names = append(names, filepath.Base(c.name))
	}
	if exp := [][2]int{{root, -1}, {root, tHolderUID}, {root, tHolderUID}, {root, tHolderUID}, {tHolderUID, tDaemonGID}, {tHolderUID, tHolderUID}, {tHolderUID, tWorkloadUID}}; !reflect.DeepEqual(got, exp) {
		t.Errorf("owners %v, want %v", got, exp)
	}
	if exp := []string{filepath.Base(lf.launch), recordFileName, definition.FileName, holderwire.PeerFileName, holderwire.ControlFolderName, holderStateFolderName, filepath.Base(lf.hook)}; !reflect.DeepEqual(names, exp) {
		t.Errorf("chowned %v, want %v", names, exp)
	}

	// Both exist now.
	if ref := lf.checkAbsent(); ref == nil || ref.Code != brokerwire.CodeFolderExists {
		t.Errorf("checkAbsent after make: %v", ref)
	}
	if err := lf.make(line, rigDefinition()); err == nil {
		t.Error("a second make over the folders")
	}
	// The failed second make removed nothing that was there before.
	for _, p := range []string{lf.launch, lf.hook} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("a failed make removed %s: %v", p, err)
		}
	}

	// Remove goes through what the holder put in ctl, and never follows a link.
	outside := filepath.Join(tr.root, "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(outside, "keep"), []byte("x"), 0o644)
	ctl := filepath.Join(lf.launch, holderwire.ControlFolderName)
	os.WriteFile(filepath.Join(ctl, "control.sock"), nil, 0o600)
	os.Symlink(outside, filepath.Join(ctl, "link"))
	os.Mkdir(filepath.Join(ctl, "sub"), 0o700)
	os.WriteFile(filepath.Join(ctl, "sub", "x"), nil, 0o600)
	if err := lf.remove(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{lf.launch, lf.hook} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "keep")); err != nil {
		t.Errorf("a link was followed: %v", err)
	}
	if err := lf.remove(); err != nil {
		t.Errorf("remove of nothing: %v", err)
	}
}

func TestLaunchFoldersRefusals(t *testing.T) {
	t.Run("parents", func(t *testing.T) {
		for name, change := range map[string]func(tr *tree){
			"holder missing":      func(tr *tree) { os.Remove(tr.abs(tr.instRun(tInst16, "holder"))) },
			"hook missing":        func(tr *tree) { os.Remove(tr.abs(tr.instRun(tInst16, "hook"))) },
			"instance missing":    func(tr *tree) { os.RemoveAll(tr.abs(tr.instRun(tInst16))) },
			"holder mode 0700":    func(tr *tree) { os.Chmod(tr.abs(tr.instRun(tInst16, "holder")), 0o700) },
			"hook mode 0775":      func(tr *tree) { os.Chmod(tr.abs(tr.instRun(tInst16, "hook")), 0o775) },
			"run folder mode 700": func(tr *tree) { os.Chmod(tr.abs(tr.lay.InstanceRun), 0o700) },
		} {
			t.Run(name, func(t *testing.T) {
				tr, lf, _ := folderRig(t)
				change(tr)
				if ref := lf.checkParents(); ref == nil || ref.Code != brokerwire.CodeTrustRoot {
					t.Errorf("%v", ref)
				}
			})
		}
	})

	t.Run("exists", func(t *testing.T) {
		for _, which := range []string{"launch", "hook"} {
			_, lf, _ := folderRig(t)
			p := lf.launch
			if which == "hook" {
				p = lf.hook
			}
			if err := os.Mkdir(p, 0o755); err != nil {
				t.Fatal(err)
			}
			if ref := lf.checkAbsent(); ref == nil || ref.Code != brokerwire.CodeFolderExists {
				t.Errorf("%s: %v", which, ref)
			}
		}
		// A link where a folder would be exists too.
		_, lf, _ := folderRig(t)
		os.Symlink("/nonexistent", lf.hook)
		if ref := lf.checkAbsent(); ref == nil || ref.Code != brokerwire.CodeFolderExists {
			t.Errorf("link: %v", ref)
		}
	})

	t.Run("a failed make leaves nothing", func(t *testing.T) {
		tr, lf, _ := folderRig(t)
		os.Mkdir(lf.hook, 0o755) // the second folder cannot be made
		if err := lf.make([]byte("line\n"), rigDefinition()); err == nil {
			t.Fatal("make over an existing hook folder")
		}
		if _, err := os.Lstat(lf.launch); !os.IsNotExist(err) {
			t.Errorf("the launch folder stayed: %v", err)
		}
		_ = tr
	})
}
