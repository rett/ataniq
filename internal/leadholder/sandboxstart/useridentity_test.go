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
	if spec.Identity != profile.IdentityUser {
		t.Errorf("the starter's spec names the identity %q", spec.Identity)
	}
	if len(h.host.bounds) != 1 {
		t.Fatalf("%d bound folders", len(h.host.bounds))
	}
	wantUserFiles(t, h.host.bounds[0].passwd, h.host.bounds[0].group)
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
		h.ready = r.honestReady(startwire.Start{HolderFacts: startwire.HolderFacts{Canary: startwire.Canary{TCP: canary.TCP, Abstract: canary.Abstract}}})
		if err := h.checkReady(); err != nil {
			t.Fatalf("the honest pair: %v", err)
		}
		editSpec(t, func(s *assert.Spec) { s.Identity = c.id })(&h.ready)
		var re *refusal
		if err := h.checkReady(); !errors.As(err, &re) || re.reason != wire.StartSpecRefused {
			t.Errorf("a pin of %q and a spec of %q: %v", pin.Identity, c.id, err)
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
}

// A scratch start in the user mode writes the two files too, and a file that
// cannot be written ends it before the launch.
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
	if uid, gid := w.sys.IDs(); st.ProfileDigest == "" || !slices.Contains(st.Plan.Bwrap, "1000") {
		t.Errorf("the plan for the caller %d:%d", uid, gid)
	}

	w = newWorld(t)
	if _, err := w.run_(); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(w.sys.callList(), "WriteUserFiles") {
		t.Error("a start of the root identity wrote a passwd file")
	}

	w = newWorld(t)
	w.in.Identity = string(profile.IdentityUser)
	w.sys.fail["WriteUserFiles"] = errors.New("no space")
	var se *StepError
	if _, err := w.run_(); !errors.As(err, &se) || se.Step != StepResolv {
		t.Errorf("error %v, want a refusal at %s", err, StepResolv)
	}
}

// The real bound folder makes the two files read-only for everyone, removes
// them, and clears what a killed start left.
func TestRealBoundUserFiles(t *testing.T) {
	w := newWorld(t)
	s := realSys(t)
	dir := boundFolder(w.run, sampleRole)
	if boundPasswd(w.run, sampleRole) != dir+"/passwd" || boundGroup(w.run, sampleRole) != dir+"/group" {
		t.Error("the profile's places are not the bound folder's")
	}
	for _, leave := range []bool{true, false} {
		b, err := s.MakeBound(w.run, sampleRole)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeUserFiles(b, profile.IdentityUser); err != nil {
			t.Fatal(err)
		}
		passwd, _ := os.ReadFile(dir + "/passwd")
		group, _ := os.ReadFile(dir + "/group")
		wantUserFiles(t, passwd, group)
		for _, p := range []string{"/passwd", "/group"} {
			if st := statOf(t, dir+p); st.Mode&0o7777 != 0o444 {
				t.Errorf("%s has mode %o", p, st.Mode&0o7777)
			}
		}
		if err := writeUserFiles(b, profile.IdentityUser); err == nil {
			t.Error("the files were written twice")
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
