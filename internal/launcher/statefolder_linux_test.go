package launcher

import (
	"ataniq/internal/launchhandoff/definition"
	"os"
	"path/filepath"
	"testing"

	holderwire "ataniq/internal/leadholder/wire"
)

func init() {
	addCase("policy", "StateFolderIsTheHoldersAlone", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		launch, _ := rg.folders(l.rec)
		state := filepath.Join(launch, holderStateFolderName)
		st, err := os.Lstat(state)
		if err != nil {
			t.Fatal(err)
		}
		if m := st.Mode(); !m.IsDir() || m.Perm() != 0o700 || m&(os.ModeSetgid|os.ModeSetuid|os.ModeSticky) != 0 {
			t.Errorf("state/ %v, want a folder of mode 0700 exactly", m)
		}
		if ents, err := os.ReadDir(state); err != nil || len(ents) != 0 {
			t.Errorf("state/ holds %d entries (%v)", len(ents), err)
		}
		if m := mustMode(t, launch); !m.IsDir() || m.Perm() != 0o755 {
			t.Errorf("the launch folder %v", m)
		}
		// The chowns of the launch's folders, in order: state/ is the
		// holder's user and group, after ctl/ and before the hook folder.
		stem := filepath.Base(launch)
		want := []chownCall{
			{stem, os.Geteuid(), -1}, {recordFileName, os.Geteuid(), tHolderUID}, {definition.FileName, os.Geteuid(), tHolderUID}, {holderwire.PeerFileName, os.Geteuid(), tHolderUID},
			{holderwire.ControlFolderName, tHolderUID, tDaemonGID}, {holderStateFolderName, tHolderUID, tHolderUID},
			{stem, tHolderUID, tWorkloadUID},
		}
		rg.mu.Lock()
		got := append([]chownCall(nil), rg.chowns...)
		rg.mu.Unlock()
		if len(got) < len(want) {
			t.Fatalf("chowns %v", got)
		}
		for i, w := range want {
			if g := got[i]; filepath.Base(g.name) != w.name || g.uid != w.uid || g.gid != w.gid {
				t.Errorf("chown %d is %v, want %v", i, g, w)
			}
		}
	})

	addCase("policy", "RetireRemovesTheStateFolder", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		launch, hook := rg.folders(l.rec)
		mkChain(t, filepath.Join(launch, holderStateFolderName), 64, 1, 7, 33, 64)
		for _, n := range []string{l.holder, l.workload} {
			ok, ref := rg.fence(l.line, n)
			if n == l.holder {
				rg.fake.Crash(l.holder)
				ok, ref = rg.fence(l.line, n)
			}
			rg.mustOK(ok, ref)
		}
		rg.mustOK(rg.retire(l.line))
		gone(t, launch, hook)
		if len(rg.srv.slaves) != 0 {
			t.Error("the slave was not given up")
		}
	})
}

func mustMode(t testing.TB, p string) os.FileMode {
	t.Helper()
	st, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return st.Mode()
}
