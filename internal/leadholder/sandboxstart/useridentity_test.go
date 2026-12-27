//go:build linux

package sandboxstart

import (
	"errors"
	"net"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/mountpoints"
	"ataniq/internal/leadsandbox/plan"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/startwire"
	"ataniq/internal/managedprovision"
)

// asUser gives the managed file the identity "user".
func asUser(t *testing.T) func(*wRig, *managedprovision.Managed) {
	return func(_ *wRig, m *managedprovision.Managed) {
		*m = editInner(t, *m, func(o map[string]any) { o["identity"] = "user" })
	}
}

func wantUserFiles(t *testing.T, passwd, group []byte) {
	t.Helper()
	p, g, _ := profile.IdentityUser.UserFiles()
	if string(passwd) != p || string(group) != g || p == "" || g == "" {
		t.Errorf("the start wrote the passwd file %q and the group file %q", passwd, group)
	}
}

// Both halves of a managed start judge the identity "user", build one plan with
// the fixed ids and the sandbox's own files, and the starter writes those.
func TestManagedUserIdentityBothHalves(t *testing.T) {
	h := newHRigWith(t, asUser(t))
	var plans []*plan.Plan
	record := func(mp managedPlanInput) (*plan.Plan, plan.Options, error) {
		p, o, err := buildManagedPlan(mp)
		plans = append(plans, p)
		return p, o, err
	}
	h.hcfg.build, h.cfg.build = record, record
	h.released(h.run())
	var spec assert.Spec
	h.onReady = func(c net.Conn, r startwire.Ready) bool {
		var err error
		if spec, err = assert.DecodeSpecBytes(r.Spec); err != nil {
			t.Error(err)
		}
		c.Close()
		return true
	}
	h.wRig.run()
	if len(plans) != 2 || plans[0] == nil || plans[1] == nil {
		t.Fatalf("%d plans, want the holder's and the starter's", len(plans))
	}
	if !slices.Equal(plans[0].Argv, plans[1].Argv) || plans[0].Digest != plans[1].Digest || plans[0].Digest != h.m.ProfileDigest {
		t.Error("the two halves build two plans")
	}
	i := slices.Index(plans[0].Bwrap, "--uid")
	if i < 0 || !slices.Equal(plans[0].Bwrap[i:i+4], []string{"--uid", "1000", "--gid", "1000"}) {
		t.Errorf("the plan's ids: %q", plans[0].Bwrap)
	}
	bound := boundFolder(h.ws+"/run", "lead")
	for _, inside := range []string{"/etc/passwd", "/etc/group"} {
		if !slices.ContainsFunc(plans[0].Mounts, func(m plan.Mount) bool {
			return m.Inside == inside && m.Kind == profile.KindRoBind && m.FD != 0 && m.Source == bound+strings.TrimPrefix(inside, "/etc")
		}) {
			t.Errorf("%s is not bound read-only by descriptor from the bound folder", inside)
		}
	}
	pin, err := h.pin()
	if err != nil {
		t.Fatal(err)
	}
	instruction, skills, ok := profile.ManagedPlaces(pin.Runtime, pin.Identity)
	if !ok {
		t.Fatal("the runtime has no managed places")
	}
	for inside, source := range map[string]string{
		instruction:                            pin.InstructionFile,
		skills:                                 pin.LeadSkills,
		profile.InstructionInside(pin.Runtime): bound + "/empty-instructions",
		profile.SkillsInside(pin.Runtime):      bound + "/empty-skills",
	} {
		if !slices.ContainsFunc(plans[0].Mounts, func(m plan.Mount) bool {
			return m.Inside == inside && m.Kind == profile.KindRoBind && m.FD != 0 && m.Source == source
		}) {
			t.Errorf("%s is not bound read-only by descriptor from %s", inside, source)
		}
	}
	if spec.Identity != profile.IdentityUser || spec.ManagedInstructions != instruction || spec.ManagedSkills != skills {
		t.Errorf("the starter's spec names the identity %q and the places %q and %q", spec.Identity, spec.ManagedInstructions, spec.ManagedSkills)
	}
	if len(h.host.bounds) != 1 {
		t.Fatalf("%d bound folders", len(h.host.bounds))
	}
	wantUserFiles(t, h.host.bounds[0].passwd, h.host.bounds[0].group)
	if h.host.bounds[0].covers != 1 {
		t.Errorf("the starter made the empty covers %d times", h.host.bounds[0].covers)
	}
	for inside, source := range map[string]string{"/etc/machine-id": bound + "/machine-id", "/mnt": bound + "/empty-mnt"} {
		if !slices.ContainsFunc(plans[0].Mounts, func(m plan.Mount) bool {
			return m.Inside == inside && m.Kind == profile.KindRoBind && m.FD != 0 && m.Source == source
		}) {
			t.Errorf("%s is not bound read-only by descriptor from %s", inside, source)
		}
	}
	if id := h.machineID(); spec.MachineID != id || string(h.host.bounds[0].machineID) != id+"\n" {
		t.Error("the starter's spec or its file does not hold the lead's machine id")
	}
}

// The profile inputs of the identity "user" hold nothing of the caller's ids:
// the holder and the workload account, which differ, get one digest.
func TestUserIdentityIgnoresTheCallersIDs(t *testing.T) {
	r := newWRig(t, asUser(t))
	mi, err := JudgeManaged(r.m, r.raw, r.tup)
	if err != nil {
		t.Fatal(err)
	}
	want, err := mi.Inputs.profileInputs(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, ids := range [][2]uint32{{0, 0}, {990, 991}, {1000, 1000}, {4242, 4343}} {
		pin, err := mi.Inputs.profileInputs(ids[0], ids[1])
		if err != nil || !reflect.DeepEqual(pin, want) {
			t.Errorf("%v: other profile inputs (%v)", ids, err)
		}
		if d, err := ProfileDigest(mi.Inputs, ids[0], ids[1]); err != nil || d != r.m.ProfileDigest {
			t.Errorf("%v: digest %s, want %s (%v)", ids, d, r.m.ProfileDigest, err)
		}
	}
}

func TestJudgeManagedIdentity(t *testing.T) {
	gm, _ := goldenManaged(t)
	tup := sampleTuple(gm.Project)
	digests := map[string]string{}
	for _, id := range []string{"", "root", "user"} {
		m := editInner(t, gm, func(o map[string]any) {
			delete(o, "identity")
			if id != "" {
				o["identity"] = id
			}
		})
		mi, err := JudgeManaged(m, encodeManaged(t, m), tup)
		if err != nil {
			t.Fatalf("%q: %v", id, err)
		}
		if digests[id], err = ProfileDigest(mi.Inputs, 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	if digests[""] != digests["root"] || digests["user"] == digests["root"] {
		t.Errorf("digests by identity: %v", digests)
	}
	for id, owner := range map[string]string{"owner": "someone", "user": "someone", "root": "someone", "wheel": ""} {
		m := editInner(t, gm, func(o map[string]any) {
			o["identity"] = id
			if owner != "" {
				o["owner_user"] = owner
			}
		})
		if _, err := JudgeManaged(m, encodeManaged(t, m), tup); !errors.Is(err, ErrManagedInputs) {
			t.Errorf("%q with the owner name %q: %v, want a refusal", id, owner, err)
		}
	}
}

// The holder refuses a starter whose spec does not ask the probe about the
// fixed ids, and one that asks although the holder's pin does not.
func TestCheckReadyHoldsTheIdentity(t *testing.T) {
	for _, c := range []struct {
		edit func(*wRig, *managedprovision.Managed)
		id   profile.IdentityMode
	}{{asUser(t), ""}, {nil, profile.IdentityUser}} {
		r := newHRigWith(t, c.edit)
		pin, err := r.pin()
		if err != nil {
			t.Fatal(err)
		}
		canary := &assert.Canary{TCP: "127.0.0.1:40123", Abstract: "sample"}
		h := &holder{cfg: r.hcfg, pin: pin, pl: r.expected(), canary: canary, holderPaths: managedHolderPaths(r.hcfg.LaunchFolder, r.hook, "", pin)}
		if pin.Identity.UserPlaces() {
			h.machineID = r.machineID()
		}
		h.ready = r.honestReady(startwire.Start{HolderFacts: startwire.HolderFacts{Canary: startwire.Canary{TCP: canary.TCP, Abstract: canary.Abstract}}})
		if err := h.checkReady(); err != nil {
			t.Fatalf("the honest pair: %v", err)
		}
		// A spec that is valid for the other identity, so that the holder's own
		// comparison is what refuses it.
		editSpec(t, func(s *assert.Spec) {
			s.Identity = c.id
			s.ManagedInstructions, s.ManagedSkills, _ = profile.ManagedPlaces(s.Runtime, c.id)
			if s.MachineID = ""; c.id.UserPlaces() {
				s.MachineID = r.machineID()
			}
			if s.QargiRecords = ""; c.id.UserPlaces() {
				s.QargiRecords = pin.QargiRecordsInside
			}
		})(&h.ready)
		var re *refusal
		if err := h.checkReady(); !errors.As(err, &re) || re.reason != wire.StartSpecRefused {
			t.Errorf("a pin of %q and a spec of %q: %v", pin.Identity, c.id, err)
		}
	}
}

// The holder refuses a starter whose spec does not ask the probe about the
// managed instruction file and skills, or names another place for one.
func TestCheckReadyHoldsTheManagedPlaces(t *testing.T) {
	for name, edit := range map[string]func(*assert.Spec){
		"no instruction file":  func(s *assert.Spec) { s.ManagedInstructions = "" },
		"no skills":            func(s *assert.Spec) { s.ManagedSkills = "" },
		"neither":              func(s *assert.Spec) { s.ManagedInstructions, s.ManagedSkills = "", "" },
		"the config folder":    func(s *assert.Spec) { s.ManagedInstructions = profile.InstructionInside(s.Runtime) },
		"the skills elsewhere": func(s *assert.Spec) { s.ManagedSkills = profile.SkillsInside(s.Runtime) },
	} {
		r := newHRigWith(t, asUser(t))
		pin, err := r.pin()
		if err != nil {
			t.Fatal(err)
		}
		canary := &assert.Canary{TCP: "127.0.0.1:40123", Abstract: "sample"}
		h := &holder{cfg: r.hcfg, pin: pin, pl: r.expected(), canary: canary, holderPaths: managedHolderPaths(r.hcfg.LaunchFolder, r.hook, "", pin)}
		h.machineID = r.machineID()
		h.ready = r.honestReady(startwire.Start{HolderFacts: startwire.HolderFacts{Canary: startwire.Canary{TCP: canary.TCP, Abstract: canary.Abstract}}})
		if err := h.checkReady(); err != nil {
			t.Fatalf("the honest pair: %v", err)
		}
		editSpecUnchecked(t, edit)(&h.ready)
		var re *refusal
		if err := h.checkReady(); !errors.As(err, &re) || re.reason != wire.StartSpecRefused {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPrepareTakesTheUserIdentity(t *testing.T) {
	r, cfg, _ := newPRig(t, true)
	r.m = editInner(t, r.m, func(o map[string]any) { o["identity"] = "user" })
	writeFile(t, r.root+rigInputs, encodeManaged(t, r.m), 0o644)
	if code, err := PrepareWorkspace(cfg); code != "" || err != nil {
		t.Fatalf("%q %v", code, err)
	}
	// The mount points in the config folder are the same: the empty covers go
	// where the lead's own went.
	pin, err := r.pin()
	if err != nil {
		t.Fatal(err)
	}
	if pin.EmptyInstruction == "" || pin.EmptySkills == "" {
		t.Error("the user identity has no empty covers")
	}
	if rep, err := mountpoints.Check(pin); err != nil || !rep.OK() {
		t.Errorf("the mount points: %v %v", rep.Err(), err)
	}
	config := r.ws + "/state/leads/lead/config/" + string(pin.Runtime)
	if fi, err := os.Lstat(config + "/" + pin.Runtime.InstructionFileName()); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("the mount point of the instruction file: %v", err)
	}
	if fi, err := os.Lstat(config + "/skills"); err != nil || !fi.IsDir() {
		t.Errorf("the mount point of the skills: %v", err)
	}
}

// A scratch start in the user mode writes the two files and the empty covers
// too, and one that cannot be made ends it before the launch.
func TestRunUserIdentity(t *testing.T) {
	w := newWorld(t)
	w.in.Identity = string(profile.IdentityUser)
	st, err := w.run_()
	if err != nil {
		t.Fatal(err)
	}
	if len(w.sys.bounds) != 1 {
		t.Fatalf("%d bound folders", len(w.sys.bounds))
	}
	wantUserFiles(t, w.sys.bounds[0].passwd, w.sys.bounds[0].group)
	if w.sys.bounds[0].covers != 1 {
		t.Errorf("the start made the empty covers %d times", w.sys.bounds[0].covers)
	}
	id, err := profile.LeadMachineID([]byte(fakeHostID), w.in.Project, w.in.LayoutRole, w.in.StateRoot)
	if err != nil {
		t.Fatal(err)
	}
	if string(w.sys.bounds[0].machineID) != id+"\n" || !strings.Contains(string(w.sys.bounds[0].spec), `"machine_id": "`+id+`"`) {
		t.Error("the file or the spec does not hold the lead's machine id")
	}
	if uid, gid := w.sys.IDs(); st.ProfileDigest == "" || !slices.Contains(st.Plan.Bwrap, "1000") {
		t.Errorf("the plan for the caller %d:%d", uid, gid)
	}

	w = newWorld(t)
	if _, err := w.run_(); err != nil {
		t.Fatal(err)
	}
	if calls := w.sys.callList(); slices.Contains(calls, "WriteUserFiles") || slices.Contains(calls, "MakeEmptyCovers") || slices.Contains(calls, "MakeUserPlaces") {
		t.Error("a start of the root identity wrote a passwd file, a machine id or made an empty cover")
	}

	for _, call := range []string{"WriteUserFiles", "MakeEmptyCovers", "MakeUserPlaces"} {
		w = newWorld(t)
		w.in.Identity = string(profile.IdentityUser)
		w.sys.fail[call] = errors.New("no space")
		var se *StepError
		if _, err := w.run_(); !errors.As(err, &se) || se.Step != StepResolv {
			t.Errorf("%s: error %v, want a refusal at %s", call, err, StepResolv)
		}
	}
}

// The real bound folder makes the two files and the empty covers read-only for
// everyone, removes them, and clears what a killed start left.
func TestRealBoundUserFiles(t *testing.T) {
	w := newWorld(t)
	s := realSys(t)
	dir := boundFolder(w.run, sampleRole)
	if boundPasswd(w.run, sampleRole) != dir+"/passwd" || boundGroup(w.run, sampleRole) != dir+"/group" {
		t.Error("the profile's places are not the bound folder's")
	}
	if boundMachineID(w.run, sampleRole) != dir+"/machine-id" || boundEmptyMnt(w.run, sampleRole) != dir+"/empty-mnt" {
		t.Error("the profile's machine id and empty folder are not the bound folder's")
	}
	if boundEmptyInstruction(w.run, sampleRole) != dir+"/empty-instructions" || boundEmptySkills(w.run, sampleRole) != dir+"/empty-skills" {
		t.Error("the profile's empty covers are not the bound folder's")
	}
	pin := profile.Inputs{Runtime: profile.Runtimes()[0], Identity: profile.IdentityUser}
	for _, leave := range []bool{true, false} {
		b, err := s.MakeBound(w.run, sampleRole)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeIdentityFiles(b, pin, trialMachineID); err != nil {
			t.Fatal(err)
		}
		passwd, _ := os.ReadFile(dir + "/passwd")
		group, _ := os.ReadFile(dir + "/group")
		wantUserFiles(t, passwd, group)
		for p, mode := range map[string]uint32{"/passwd": 0o444, "/group": 0o444, "/empty-instructions": 0o444, "/empty-skills": 0o555, "/machine-id": 0o444, "/empty-mnt": 0o555} {
			if st := statOf(t, dir+p); uint32(st.Mode)&0o7777 != mode {
				t.Errorf("%s has mode %o", p, st.Mode&0o7777)
			}
		}
		if data, err := os.ReadFile(dir + "/empty-instructions"); err != nil || len(data) != 0 {
			t.Errorf("the cover of the instruction file holds %q (%v)", data, err)
		}
		if e, err := os.ReadDir(dir + "/empty-skills"); err != nil || len(e) != 0 {
			t.Errorf("the cover of the skills holds %v (%v)", e, err)
		}
		if data, err := os.ReadFile(dir + "/machine-id"); err != nil || string(data) != trialMachineID+"\n" {
			t.Errorf("the machine id file is not the lead's (%v)", err)
		}
		if e, err := os.ReadDir(dir + "/empty-mnt"); err != nil || len(e) != 0 {
			t.Errorf("the folder for /mnt holds %v (%v)", e, err)
		}
		if err := writeIdentityFiles(b, pin, trialMachineID); err == nil {
			t.Error("the files were written twice")
		}
		if err := b.MakeEmptyCovers(); err == nil {
			t.Error("the covers were made twice")
		}
		if err := b.MakeUserPlaces(nil); err == nil {
			t.Error("the machine id was written twice")
		}
		if leave {
			continue // as a holder that was killed
		}
		if err := b.Close(); err != nil {
			t.Fatal(err)
		}
		gone(t, dir)
	}
}

// A runtime without managed places gets the two files, the machine id and the
// folder for /mnt but no cover, the root
// identity gets neither, and a leftover cover that holds something is not the
// start's own: the next start refuses it.
func TestRealBoundEmptyCovers(t *testing.T) {
	w := newWorld(t)
	s := realSys(t)
	dir := boundFolder(w.run, sampleRole)
	for _, c := range []struct {
		pin  profile.Inputs
		want []string
	}{
		{profile.Inputs{Runtime: profile.Runtimes()[0], Identity: profile.IdentityUser}, []string{"empty-instructions", "empty-mnt", "empty-skills", "group", "machine-id", "passwd", "spec"}},
		{profile.Inputs{Runtime: profile.Runtimes()[1], Identity: profile.IdentityUser}, []string{"empty-mnt", "group", "machine-id", "passwd", "spec"}},
		{profile.Inputs{Runtime: profile.Runtimes()[0], Identity: profile.IdentityRoot}, []string{"spec"}},
	} {
		b, err := s.MakeBound(w.run, sampleRole)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeIdentityFiles(b, c.pin, trialMachineID); err != nil {
			t.Fatal(err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		if !slices.Equal(names, c.want) {
			t.Errorf("%s %s: the bound folder holds %q, want %q", c.pin.Runtime, c.pin.Identity, names, c.want)
		}
		if err := b.Close(); err != nil {
			t.Fatal(err)
		}
		if err := b.MakeEmptyCovers(); err == nil {
			t.Error("a closed bound folder made the covers")
		}
		gone(t, dir)
	}

	mkdir(t, dir+"/empty-skills", 0o700)
	mkdir(t, dir, 0o700)
	writeFile(t, dir+"/empty-skills/own", []byte("x"), 0o600)
	if b, err := s.MakeBound(w.run, sampleRole); err == nil {
		b.Close()
		t.Error("a leftover cover with content was taken")
	}
	if _, err := os.Lstat(dir + "/empty-skills/own"); err != nil {
		t.Errorf("the refused leftover was changed: %v", err)
	}
}
