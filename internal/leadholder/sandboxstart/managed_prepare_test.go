//go:build linux

package sandboxstart

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/mountpoints"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/startwire"
	"ataniq/internal/managedprovision"
)

// recHost is the real host with its calls recorded; onCheck runs at the first
// check after the making.
type recHost struct {
	WorkloadHost
	calls   []string
	onCheck func()
}

func (h *recHost) ToolVersions(ctx context.Context, tp ToolPaths) ToolVersions {
	h.calls = append(h.calls, "ToolVersions")
	return ToolVersions{}
}

func (h *recHost) CheckOwnClone(in profile.Inputs, uid uint32) (mountpoints.Report, error) {
	h.calls = append(h.calls, "CheckOwnClone")
	if h.onCheck != nil {
		h.onCheck()
	}
	return h.WorkloadHost.CheckOwnClone(in, uid)
}

func (h *recHost) CheckMountPoints(in profile.Inputs) (mountpoints.Report, error) {
	h.calls = append(h.calls, "CheckMountPoints")
	return h.WorkloadHost.CheckMountPoints(in)
}

// newPRig is the starter's rig without a stamp, with the lead's own clone made
// as folders and files (never by git), and a prepare config over the real host.
func newPRig(t *testing.T, clone bool) (*wRig, PrepareConfig, *recHost) {
	r := newWRig(t, nil)
	if err := os.Remove(r.root + "/sbx/sample/lead.provisioned"); err != nil {
		t.Fatal(err)
	}
	if clone {
		git := r.ws + "/state/leads/lead/tree/.git"
		for _, d := range []string{"objects", "refs", "hooks", "info"} {
			mkdir(t, git+"/"+d, 0o700)
		}
		for _, d := range []string{r.ws + "/state/leads", r.ws + "/state/leads/lead", r.ws + "/state/leads/lead/tree", git} {
			mkdir(t, d, 0o700)
		}
		writeFile(t, git+"/HEAD", []byte("ref: refs/heads/main\n"), 0o600)
		writeFile(t, git+"/config", []byte("[core]\n\tbare = false\n"), 0o600)
	}
	h := &recHost{WorkloadHost: NewWorkloadHost()}
	return r, PrepareConfig{InputsPath: rigInputs, WorkDir: r.cfg.WorkDir, Self: r.cfg.Self, UID: uint32(os.Geteuid()), GID: r.cfg.GID, Rule: r.cfg.Rule, Host: h}, h
}

func prepareRefused(t *testing.T, cfg PrepareConfig, want string) {
	t.Helper()
	code, err := PrepareWorkspace(cfg)
	if code != want || err == nil || strings.Contains(err.Error(), "/") {
		t.Fatalf("PrepareWorkspace gave %q, %v; want %s", code, err, want)
	}
}

func TestManagedPrepare(t *testing.T) {
	t.Run("MakesFoldersAndMountPoints", func(t *testing.T) {
		r, cfg, h := newPRig(t, true)
		if code, err := PrepareWorkspace(cfg); code != "" || err != nil {
			t.Fatalf("%q %v", code, err)
		}
		pin, err := r.pin()
		if err != nil {
			t.Fatal(err)
		}
		mi, _ := JudgeManaged(r.m, r.raw, r.tup)
		rels, err := managedprovisionFolders(r.ws, mi.Inputs, pin)
		if err != nil || len(rels) != 10 {
			t.Fatalf("folders %q %v", rels, err)
		}
		for _, rel := range rels {
			if fi, err := os.Lstat(r.ws + "/" + rel); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
				t.Errorf("%s: %v", rel, err)
			}
		}
		if rep, err := mountpoints.Check(pin); err != nil || !rep.OK() {
			t.Errorf("the mount points: %v %v", rep.Err(), err)
		}
		if !slices.Equal(h.calls, []string{"CheckOwnClone", "CheckMountPoints"}) {
			t.Errorf("calls %v", h.calls)
		}
	})
	t.Run("ChecksOnlyAfterTheMaking", func(t *testing.T) {
		r, cfg, h := newPRig(t, true)
		made := false
		h.onCheck = func() {
			made = dirExists(r.ws+"/run/leads/lead") && dirExists(r.ws+"/state/leads/lead/home") && dirExists(r.ws+"/state/leads/lead/gitmeta")
		}
		if code, err := PrepareWorkspace(cfg); code != "" || err != nil || !made {
			t.Fatalf("%q %v, made before the check %v", code, err, made)
		}
	})
	t.Run("MissingCloneRefused", func(t *testing.T) {
		r, cfg, _ := newPRig(t, false)
		mkdir(t, r.ws+"/state/leads/lead/tree", 0o700)
		prepareRefused(t, cfg, startwire.CodeWorkspaceRefused)
	})
	t.Run("StampPresentRefused", func(t *testing.T) {
		r, cfg, _ := newPRig(t, true)
		writeFile(t, r.root+"/sbx/sample/lead.provisioned", nil, 0o644)
		before := tree(t, r.ws)
		prepareRefused(t, cfg, startwire.CodeInputsRefused)
		if !slices.Equal(before, tree(t, r.ws)) {
			t.Error("something was made")
		}
	})
	t.Run("LockHeldRefused", func(t *testing.T) {
		_, cfg, _ := newPRig(t, true)
		other, err := managedprovision.OpenLock(cfg.Rule, "/sbx/sample/lead.lock", cfg.GID)
		if err != nil || other.Take() != nil {
			t.Fatal(err)
		}
		defer other.Close()
		prepareRefused(t, cfg, startwire.CodeWorkspaceBusy)
	})
	t.Run("KeyNotThePathRefused", func(t *testing.T) {
		r, cfg, _ := newPRig(t, true)
		writeFile(t, r.root+"/sbx/other/lead.json", r.raw, 0o644)
		cfg.InputsPath = "/sbx/other/lead.json"
		prepareRefused(t, cfg, startwire.CodeInputsRefused)
	})
	t.Run("WorkspaceNotOwnFolderRefused", func(t *testing.T) {
		r, cfg, _ := newPRig(t, true)
		cfg.WorkDir = identityOf(t, r.base)
		prepareRefused(t, cfg, startwire.CodeInputsRefused)
		_, cfg, _ = newPRig(t, true)
		cfg.UID++
		prepareRefused(t, cfg, startwire.CodeInputsRefused)
	})
	t.Run("EntryInTheWayRefusedAndNothingReplaced", func(t *testing.T) {
		r, cfg, _ := newPRig(t, true)
		writeFile(t, r.ws+"/state/leads/lead/home", []byte("in the way\n"), 0o600)
		before := tree(t, r.ws)
		prepareRefused(t, cfg, startwire.CodeWorkspaceRefused)
		if !slices.Equal(before, tree(t, r.ws)) {
			t.Error("the workspace changed")
		}
	})
	t.Run("SecondRunMakesNothingAndPasses", func(t *testing.T) {
		r, cfg, _ := newPRig(t, true)
		if code, err := PrepareWorkspace(cfg); code != "" || err != nil {
			t.Fatalf("first run %q %v", code, err)
		}
		before := tree(t, r.ws)
		if code, err := PrepareWorkspace(cfg); code != "" || err != nil {
			t.Fatalf("second run %q %v", code, err)
		}
		if !slices.Equal(before, tree(t, r.ws)) {
			t.Error("the second run made something")
		}
	})
	t.Run("StartsNoProcess", func(t *testing.T) {
		_, cfg, h := newPRig(t, true)
		if code, err := PrepareWorkspace(cfg); code != "" || err != nil || slices.Contains(h.calls, "ToolVersions") {
			t.Fatalf("%q %v, calls %v", code, err, h.calls)
		}
		src, err := os.ReadFile("managed_prepare.go")
		if err != nil {
			t.Fatal(err)
		}
		for _, call := range []string{"os/exec", "StartProcess", "ForkExec", "syscall.Exec", "Versions(", "Launch("} {
			if strings.Contains(string(src), call) {
				t.Errorf("the prepare names %s", call)
			}
		}
	})
}

func dirExists(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.IsDir()
}
