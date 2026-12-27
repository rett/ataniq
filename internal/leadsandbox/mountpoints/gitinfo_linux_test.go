//go:build linux

package mountpoints

import (
	"os"
	"testing"

	"ataniq/internal/leadsandbox/profile"
)

// The mount point of .git/info is one of the three git points whichever folder
// its row is bound from. Prepare still makes the whole of Ataniq's copy, and
// Check still wants the copy and the mount point.
func TestGitInfoFolder(t *testing.T) {
	f := newFixture(t, profile.Runtimes()[0])
	own := f.owned + "/user"
	f.in.Identity = profile.IdentityUser
	f.in.PasswdFile, f.in.GroupFile, f.in.MachineIDFile = own+"/passwd", own+"/group", own+"/machine-id"
	f.in.EmptyInstruction, f.in.EmptySkills, f.in.EmptyMnt = own+"/no-instructions", own+"/no-skills", own+"/no-mnt"
	f.in.ExtraPlaceholders = nil
	f.in.GitInfoDir = f.owned + "/git-info"

	n := 0
	for _, p := range f.list() {
		if p.Git {
			n++
		}
	}
	if n != 3 {
		t.Fatalf("%d git points, want 3", n)
	}
	if err := Prepare(f.in, PrepareOptions{NoLeadHasRun: true}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(f.gitMeta + "/info"); err != nil || !fi.IsDir() {
		t.Fatalf("the copy has no info folder: %v", err)
	}
	if rep, err := Check(f.in); err != nil || !rep.OK() {
		t.Fatalf("Check: %v %v", rep.Err(), err)
	}
	f.remove(f.tree + "/.git/info")
	f.symlink(f.out, f.tree+"/.git/info")
	if rep, err := Check(f.in); err != nil || rep.OK() {
		t.Errorf("a link at the mount point passes: %v", err)
	}
	f.remove(f.tree + "/.git/info")
	f.mkdir(f.tree+"/.git/info", 0o755)
	f.remove(f.gitMeta + "/info")
	if rep, err := Check(f.in); err != nil || rep.OK() {
		t.Errorf("a copy without its info folder passes: %v", err)
	}
}
