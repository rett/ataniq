//go:build linux

package sandboxstart

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/plan"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/startwire"
	"ataniq/internal/managedprovision"
)

const (
	sampleInfoDir = "/etc/ataniq-devlaunch/sandbox-inputs/sample/lead.d/git-info"
	sampleExclude = "/.tools/\n"
)

func hexSum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// withGitInfo is an edit of the rig's managed file that names the folder dir
// and the digest of its exclude file.
func withGitInfo(t *testing.T, dir, sum string) func(*wRig, *managedprovision.Managed) {
	return func(_ *wRig, m *managedprovision.Managed) {
		*m = editInner(t, *m, func(o map[string]any) {
			o["identity"] = "user"
			sub(o, "sources")["git_info_dir"], sub(o, "sources")["git_exclude_sha256"] = dir, sum
		})
	}
}

// The values are refused by the file alone, by the profile or by the judge of a
// managed start.
func TestGitInfoFieldRefusals(t *testing.T) {
	sum := hexSum(sampleExclude)
	for _, c := range []struct{ name, dir, sum, field string }{
		{"no digest", "/srv/info", "", "sources.git_exclude_sha256"},
		{"no folder", "", sum, "sources.git_info_dir"},
		{"a short digest", "/srv/info", sum[1:], "sources.git_exclude_sha256"},
		{"an upper-case digest", "/srv/info", strings.Repeat("A", 64), "sources.git_exclude_sha256"},
		{"a relative folder", "srv/info", sum, "sources.git_info_dir"},
		{"an unclean folder", "/srv/info/", sum, "sources.git_info_dir"},
	} {
		in := sampleInputs(realpath(t, t.TempDir()))
		in.Identity, in.Sources.GitInfoDir, in.Sources.GitExcludeSHA256 = "user", c.dir, c.sum
		if err := in.checkFields(); err == nil || !strings.Contains(err.Error(), c.field) {
			t.Errorf("%s: checkFields gave %v, want a refusal of %s", c.name, err, c.field)
		}
	}

	gm, _ := goldenManaged(t)
	tup := sampleTuple(gm.Project)
	for name, c := range map[string]struct {
		dir, identity string
		ok            bool
	}{
		"root's folder":              {sampleInfoDir, "user", true},
		"the root identity":          {sampleInfoDir, "root", false},
		"a folder in the workspace":  {gm.Workspace + "/git-info", "user", false},
		"the workspace":              {gm.Workspace, "user", false},
		"a folder in the state root": {gm.Workspace + "/state/git-info", "user", false},
	} {
		m := editInner(t, gm, func(o map[string]any) {
			o["identity"] = c.identity
			sub(o, "sources")["git_info_dir"], sub(o, "sources")["git_exclude_sha256"] = c.dir, sum
		})
		mi, err := JudgeManaged(m, encodeManaged(t, m), tup)
		if err == nil {
			_, err = managedPin(mi.Inputs)
		}
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Both halves bind the tree's .git/info read-only from the folder and from
// nowhere else.
func TestGitInfoBothHalves(t *testing.T) {
	h := newHRigWith(t, withGitInfo(t, sampleInfoDir, hexSum(sampleExclude)))
	var plans []*plan.Plan
	record := func(mp managedPlanInput) (*plan.Plan, plan.Options, error) {
		p, o, err := buildManagedPlan(mp)
		plans = append(plans, p)
		return p, o, err
	}
	h.hcfg.build, h.cfg.build = record, record
	h.released(h.run())
	h.onReady = func(c net.Conn, _ startwire.Ready) bool { c.Close(); return true }
	h.wRig.run()
	if len(plans) != 2 || plans[0] == nil || plans[1] == nil {
		t.Fatalf("%d plans, want the holder's and the starter's", len(plans))
	}
	if !slices.Equal(plans[0].Argv, plans[1].Argv) || plans[0].Digest != plans[1].Digest {
		t.Error("the two halves build two plans")
	}
	var got []plan.Mount
	for _, m := range plans[0].Mounts {
		if strings.HasSuffix(m.Inside, "/.git/info") {
			got = append(got, m)
		}
	}
	if len(got) != 1 || got[0].Source != sampleInfoDir || got[0].Kind != profile.KindRoBind || got[0].FD == 0 {
		t.Errorf("the rows at .git/info: %+v", got)
	}
}

// gitInfoFaults are the states of the folder that neither half accepts; dir is
// where the folder is.
var gitInfoFaults = map[string]func(t *testing.T, dir string){
	"another content": func(t *testing.T, dir string) { writeFile(t, dir+"/exclude", []byte("/.other/\n"), 0o644) },
	"no file":         func(t *testing.T, dir string) { os.Remove(dir + "/exclude") },
	"a file others can write": func(t *testing.T, dir string) {
		if err := os.Chmod(dir+"/exclude", 0o666); err != nil {
			t.Fatal(err)
		}
	},
	"a link": func(t *testing.T, dir string) {
		os.Remove(dir + "/exclude")
		writeFile(t, dir+"/../real", []byte(sampleExclude), 0o644)
		if err := os.Symlink("../real", dir+"/exclude"); err != nil {
			t.Fatal(err)
		}
	},
	"no folder": func(t *testing.T, dir string) { os.RemoveAll(dir) },
}

func TestGitInfoHolderChecks(t *testing.T) {
	tree := func(t *testing.T, content string) (ManagedInputs, HolderHost, string) {
		mi, rule, root := hostTree(t)
		s := &mi.Inputs.Sources
		s.GitInfoDir, s.GitExcludeSHA256 = sampleInfoDir, hexSum(content)
		mkdir(t, root+sampleInfoDir, 0o755)
		writeFile(t, root+sampleInfoDir+"/exclude", []byte(content), 0o644)
		return mi, NewHolderHost(rule), root + sampleInfoDir
	}
	mi, h, _ := tree(t, sampleExclude)
	if _, err := h.CheckSources(mi.Inputs, mi.AgentHostPath, mi.AgentSHA256); err != nil {
		t.Fatal(err)
	}
	faults := map[string]func(*testing.T, string){
		"a folder others can write": func(t *testing.T, dir string) {
			if err := os.Chmod(dir, 0o777); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, f := range gitInfoFaults {
		faults[name] = f
	}
	for name, fault := range faults {
		mi, h, dir := tree(t, sampleExclude)
		fault(t, dir)
		var ie *InputsError
		if _, err := h.CheckSources(mi.Inputs, mi.AgentHostPath, mi.AgentSHA256); !errors.As(err, &ie) || !strings.HasPrefix(ie.Field, "sources.git_") {
			t.Errorf("%s: %v", name, err)
		}
	}
	mi, h, _ = tree(t, strings.Repeat("/a\n", maxExcludeBytes))
	if _, err := h.CheckSources(mi.Inputs, mi.AgentHostPath, mi.AgentSHA256); err == nil {
		t.Error("a file over the bound was taken")
	}
}

func TestGitInfoStarterChecks(t *testing.T) {
	world := func(t *testing.T) (*world, string) {
		w := checkHostWorld(t)
		dir := w.base + "/owned/git-info"
		mkdir(t, dir, 0o755)
		writeFile(t, dir+"/exclude", []byte(sampleExclude), 0o644)
		w.in.Sources.GitInfoDir, w.in.Sources.GitExcludeSHA256 = dir, hexSum(sampleExclude)
		return w, dir
	}
	s := realSys(t)
	w, _ := world(t)
	if _, err := s.CheckHost(w.in); err != nil {
		t.Fatal(err)
	}
	faults := map[string]func(*testing.T, string){
		"another entry": func(t *testing.T, dir string) { writeFile(t, dir+"/attributes", nil, 0o644) },
	}
	for name, f := range gitInfoFaults {
		faults[name] = f
	}
	for name, fault := range faults {
		w, dir := world(t)
		fault(t, dir)
		var ie *InputsError
		if _, err := s.CheckHost(w.in); !errors.As(err, &ie) || !strings.HasPrefix(ie.Field, "sources.git_") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
