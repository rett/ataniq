//go:build linux && amd64

package harness_test

import (
	"errors"
	"os"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/qualification/leadsandbox/internal/harness"
	"ataniq/qualification/leadsandbox/internal/harnesstest"
)

// The user identity needs no name: a run writes the two fixed files into its
// own folder, binds them, and the spec asks the probe to compare them.
func TestUserIdentityWritesAndBindsItsOwnFiles(t *testing.T) {
	f := harnesstest.New(t, profile.Runtimes()[0])
	approved(f)
	f.Config.Identity = "user"
	r := execute(t, f, okProbe(assert.StatusOK, 0, 0), nil)
	mustNoErr(t, r)
	if r.out.StepFailed {
		t.Fatalf("a step failed: %+v", r.out.Summary.Steps)
	}
	passwd, group, ok := profile.IdentityUser.UserFiles()
	if !ok {
		t.Fatal("the user mode has no files")
	}
	for name, want := range map[string]string{"passwd": passwd, "group": group} {
		p := r.out.Dir + "/bound/" + name
		got, err := os.ReadFile(p)
		if err != nil || string(got) != want {
			t.Errorf("%s holds %q (%v), want the fixed content", name, got, err)
		}
		if st, err := os.Lstat(p); err != nil || st.Mode() != 0o444 {
			t.Errorf("%s: %v, %v, want mode 0444", name, st, err)
		}
		bound := false
		for _, m := range r.out.Plan.Mounts {
			bound = bound || m.Inside == "/etc/"+name && m.Source == p && m.Kind == string(profile.KindRoBind)
		}
		if !bound {
			t.Errorf("/etc/%s is not the read-only bind of %s", name, p)
		}
	}
	instruction, skills, ok := profile.ManagedPlaces(profile.Runtimes()[0], profile.IdentityUser)
	if !ok {
		t.Fatal("the runtime has no managed places")
	}
	for inside, source := range map[string]string{
		instruction: f.Config.Sources.InstructionFile,
		skills:      f.Config.Sources.LeadSkills,
		profile.InstructionInside(profile.Runtimes()[0]): r.out.Dir + "/bound/empty-instructions",
		profile.SkillsInside(profile.Runtimes()[0]):      r.out.Dir + "/bound/empty-skills",
	} {
		n := 0
		for _, m := range r.out.Plan.Mounts {
			if m.Inside == inside && m.Source == source && m.Kind == string(profile.KindRoBind) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%s is %d times the read-only bind of %s", inside, n, source)
		}
	}
	if st, err := os.Lstat(r.out.Dir + "/bound/empty-instructions"); err != nil || st.Mode() != 0o444 || st.Size() != 0 {
		t.Errorf("the empty instruction file: %v, %v", st, err)
	}
	if st, err := os.Lstat(r.out.Dir + "/bound/empty-skills"); err != nil || st.Mode() != os.ModeDir|0o555 {
		t.Errorf("the empty skills folder: %v, %v", st, err)
	}
	if e, err := os.ReadDir(r.out.Dir + "/bound/empty-skills"); err != nil || len(e) != 0 {
		t.Errorf("the empty skills folder holds %v (%v)", e, err)
	}
	id, err := profile.LeadMachineID([]byte(harnesstest.HostMachineID), f.Config.State.Project, f.Config.State.Role, f.Config.State.Root)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(r.out.Dir + "/bound/machine-id"); err != nil || string(got) != id+"\n" {
		t.Errorf("the machine id file is not the lead's (%v)", err)
	}
	if e, err := os.ReadDir(r.out.Dir + "/bound/empty-mnt"); err != nil || len(e) != 0 {
		t.Errorf("the folder for /mnt holds %v (%v)", e, err)
	}
	for inside, source := range map[string]string{"/etc/machine-id": "/bound/machine-id", "/mnt": "/bound/empty-mnt", "/var/tmp": "", "/run/lock": ""} {
		kind := profile.KindTmpfs
		if source != "" {
			source, kind = r.out.Dir+source, profile.KindRoBind
		}
		found := false
		for _, m := range r.out.Plan.Mounts {
			found = found || m.Inside == inside && m.Source == source && m.Kind == string(kind)
		}
		if !found {
			t.Errorf("%s is not the %s of %q", inside, kind, source)
		}
	}
	if argv := strings.Join(r.out.Plan.Argv, " "); !strings.Contains(argv, "--uid 1000 --gid 1000") {
		t.Errorf("the plan does not set the fixed ids: %s", argv)
	}
	spec, err := os.ReadFile(r.out.Dir + "/spec.json")
	if err != nil || !strings.Contains(string(spec), `"identity"`) || !strings.Contains(string(spec), `"managed_instructions"`) || !strings.Contains(string(spec), id) {
		t.Errorf("the spec does not name the identity, the managed places and the machine id (%v)", err)
	}
	if strings.Contains(string(spec), harnesstest.HostMachineID) {
		t.Error("the spec holds the host's machine id")
	}
}

// A host without a usable machine id refuses the run of the user identity in
// its first step, and only that one.
func TestUserIdentityNeedsAHostMachineID(t *testing.T) {
	for _, identity := range []string{"user", "root"} {
		f := harnesstest.New(t, profile.Runtimes()[0])
		approved(f)
		f.Config.Identity = identity
		f.HostMachineID = "uninitialized\n"
		r := execute(t, f, okProbe(assert.StatusOK, 0, 0), nil)
		if got := errors.Is(r.err, profile.ErrHostMachineID); got != (identity == "user") {
			t.Errorf("%s: error %v", identity, r.err)
		}
	}
}

func TestIdentityValuesOfTheConfiguration(t *testing.T) {
	f := harnesstest.New(t, profile.Runtimes()[0])
	f.Config.Identity = "user"
	if _, err := harness.LoadConfig(f.WriteConfig()); err != nil {
		t.Errorf("user identity: %v", err)
	}
	f.Config.OwnerUser = "someone"
	refused(t, f, mutate(t, f, func(m map[string]any) {}), "owner_user")
	f.Config.OwnerUser = ""
	f.Config.Identity = "lead"
	refused(t, f, mutate(t, f, func(m map[string]any) {}), "identity")
}
