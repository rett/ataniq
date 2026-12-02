package launcher

import (
	"os"
	"path"
	"strings"
	"testing"

	"ataniq/internal/launcher/brokerwire"
)

func init() {
	addCase("policy", "TrustRootRefused", func(t *testing.T) {
		tr := newTree(t)
		if _, err := loadTrust(tr.root, tr.lay); err != nil {
			t.Fatalf("a good tree: %v", err)
		}
		other := "11" + tInst16[2:]
		cases := []struct {
			name   string
			mutate func(tr *tree)
			path   string // the path the refusal names, relative to the root
		}{
			{"symlinked digests", func(tr *tree) {
				tr.write("/elsewhere", "x\n", 0o644)
				os.Remove(tr.abs(tr.lay.LauncherDigests))
				os.Symlink(tr.abs("/elsewhere"), tr.abs(tr.lay.LauncherDigests))
			}, "etc/ataniq/launcher/digests"},
			{"symlinked projects folder part", func(tr *tree) {
				os.Rename(tr.abs(path.Dir(tr.lay.LauncherProjects)), tr.abs("/moved"))
				os.Symlink(tr.abs("/moved"), tr.abs(path.Dir(tr.lay.LauncherProjects)))
			}, "etc/ataniq/launcher"},
			{"group-writable digests", func(tr *tree) { os.Chmod(tr.abs(tr.lay.LauncherDigests), 0o664) }, "etc/ataniq/launcher/digests"},
			{"other-writable instance", func(tr *tree) { os.Chmod(tr.abs(tr.instancePath()), 0o646) }, "etc/ataniq/launcher/instances/" + tInst16 + ".conf"},
			{"executable instance file", func(tr *tree) { os.Chmod(tr.abs(tr.instancePath()), 0o755) }, "etc/ataniq/launcher/instances/" + tInst16 + ".conf"},
			{"setuid projects", func(tr *tree) { os.Chmod(tr.abs(tr.lay.LauncherProjects), os.ModeSetuid|0o644) }, "etc/ataniq/launcher/projects"},
			{"group-writable ancestor", func(tr *tree) { os.Chmod(tr.abs(tr.lay.ConfigDir), 0o775) }, "etc/ataniq"},
			{"other-writable instances folder", func(tr *tree) { os.Chmod(tr.abs(tr.lay.LauncherInstances), 0o757) }, "etc/ataniq/launcher/instances"},
			{"oversize projects", func(tr *tree) { tr.write(tr.lay.LauncherProjects, "# "+strings.Repeat("x", 70<<10)+"\n", 0o644) }, "etc/ataniq/launcher/projects"},
			{"wrong owner", func(tr *tree) { rootUID = os.Geteuid() + 1 }, "."},
			{"instance named otherwise", func(tr *tree) {
				os.Rename(tr.abs(tr.instancePath()), tr.abs(path.Join(tr.lay.LauncherInstances, other+".conf")))
			}, "etc/ataniq/launcher/instances/" + other + ".conf"},
			{"stray file in instances", func(tr *tree) { tr.write(path.Join(tr.lay.LauncherInstances, "README"), "x\n", 0o644) }, "etc/ataniq/launcher/instances/README"},
			{"second instance, same daemon uid", func(tr *tree) {
				auth := other + tAuthority[16:]
				text := strings.Replace(tr.instanceText(), tAuthority, auth, 1)
				tr.write(path.Join(tr.lay.LauncherInstances, other+".conf"), text, 0o644)
			}, "etc/ataniq/launcher/projects"},
			{"unknown instance key", func(tr *tree) { tr.writeInstance(tr.instanceText() + "extra value\n") }, "etc/ataniq/launcher/instances/" + tInst16 + ".conf"},
			{"doubled instance key", func(tr *tree) { tr.writeInstance(tr.instanceText() + "log-id " + tLogID + "\n") }, "etc/ataniq/launcher/instances/" + tInst16 + ".conf"},
			{"missing instance key", func(tr *tree) {
				tr.writeInstance(strings.Replace(tr.instanceText(), "log-id "+tLogID+"\n", "", 1))
			}, "etc/ataniq/launcher/instances/" + tInst16 + ".conf"},
			{"authority of another name", func(tr *tree) { tr.writeInstance(tr.instanceWith("authority", other+tAuthority[16:])) }, "etc/ataniq/launcher/instances/" + tInst16 + ".conf"},
			{"daemon uid in the dynamic range", func(tr *tree) { tr.writeInstance(tr.instanceWith("daemon-uid", "61184")) }, "etc/ataniq/launcher/instances/" + tInst16 + ".conf"},
			{"daemon uid with a leading zero", func(tr *tree) { tr.writeInstance(tr.instanceWith("daemon-uid", "02001")) }, "etc/ataniq/launcher/instances/" + tInst16 + ".conf"},
			{"daemon cgroup that is not a service", func(tr *tree) { tr.writeInstance(tr.instanceWith("daemon-cgroup", "/system.slice")) }, "etc/ataniq/launcher/instances/" + tInst16 + ".conf"},
			{"home key that is not a key", func(tr *tree) { tr.writeInstance(tr.instanceWith("home-key", "ssh-ed25519 AAAA")) }, "etc/ataniq/launcher/instances/" + tInst16 + ".conf"},
			{"double blank", func(tr *tree) { tr.writeInstance(tr.instanceWith("log-id", " "+tLogID)) }, "etc/ataniq/launcher/instances/" + tInst16 + ".conf"},
			{"project out of order", func(tr *tree) {
				tr.writeProjects("project=p workload=ataniq-w01:2201:2201 holder=ataniq-h01:2101:2101 workspace=/work/p memory=1073741824 swap=0 tasks=512\n")
			}, "etc/ataniq/launcher/projects"},
			{"project named twice", func(tr *tree) { tr.writeProjects(tr.projectsText() + tr.projectsText()) }, "etc/ataniq/launcher/projects"},
			{"holder and workload number differ", func(tr *tree) {
				tr.writeProjects("project=p holder=ataniq-h01:2101:2101 workload=ataniq-w02:2201:2201 workspace=/work/p memory=1073741824 swap=0 tasks=512\n")
			}, "etc/ataniq/launcher/projects"},
			{"holder uid is the daemon's", func(tr *tree) {
				tr.writeProjects("project=p holder=ataniq-h01:2001:2101 workload=ataniq-w01:2201:2201 workspace=/work/p memory=1073741824 swap=0 tasks=512\n")
			}, "etc/ataniq/launcher/projects"},
			{"relative workspace", func(tr *tree) {
				tr.writeProjects("project=p holder=ataniq-h01:2101:2101 workload=ataniq-w01:2201:2201 workspace=work/p memory=1073741824 swap=0 tasks=512\n")
			}, "etc/ataniq/launcher/projects"},
			{"limits below the floor", func(tr *tree) {
				tr.writeProjects("project=p holder=ataniq-h01:2101:2101 workload=ataniq-w01:2201:2201 workspace=/work/p memory=1 swap=0 tasks=512\n")
			}, "etc/ataniq/launcher/projects"},
			{"project name is not a name", func(tr *tree) {
				tr.writeProjects("project=P holder=ataniq-h01:2101:2101 workload=ataniq-w01:2201:2201 workspace=/work/p memory=1073741824 swap=0 tasks=512\n")
			}, "etc/ataniq/launcher/projects"},
			{"digest line twice", func(tr *tree) {
				b, _ := os.ReadFile(tr.abs(tr.lay.LauncherDigests))
				tr.write(tr.lay.LauncherDigests, string(b)+string(b), 0o644)
			}, "etc/ataniq/launcher/digests"},
			{"digest with one blank", func(tr *tree) {
				tr.write(tr.lay.LauncherDigests, strings.Repeat("a", 64)+" "+tr.lay.HolderExe+"\n", 0o644)
			}, "etc/ataniq/launcher/digests"},
			{"digest comment line", func(tr *tree) {
				b, _ := os.ReadFile(tr.abs(tr.lay.LauncherDigests))
				tr.write(tr.lay.LauncherDigests, "# pins\n"+string(b), 0o644)
			}, "etc/ataniq/launcher/digests"},
			{"digest name with a slash", func(tr *tree) {
				tr.write(tr.lay.LauncherDigests, strings.Repeat("a", 64)+"  sub/"+tr.lay.HolderExe+"\n", 0o644)
			}, "etc/ataniq/launcher/digests"},
			{"digest for another name only", func(tr *tree) {
				tr.write(tr.lay.LauncherDigests, strings.Repeat("a", 64)+"  other\n", 0o644)
			}, "etc/ataniq/launcher/digests"},
			{"no instance at all", func(tr *tree) { os.Remove(tr.abs(tr.instancePath())) }, "etc/ataniq/launcher/instances"},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				tr := newTree(t)
				c.mutate(tr)
				_, err := loadTrust(tr.root, tr.lay)
				if err == nil {
					t.Fatal("the trust root loaded")
				}
				te, ok := err.(*trustError)
				if !ok {
					t.Fatalf("not a trust error: %v", err)
				}
				if want := strings.Replace(c.path, "etc/ataniq", strings.TrimPrefix(tr.lay.ConfigDir, "/"), 1); te.path != want {
					t.Errorf("path %q, want %q (rule %q)", te.path, want, te.rule)
				}
				if r := trustRefusal(err); r.Code != brokerwire.CodeTrustRoot || r.Detail == "" {
					t.Errorf("refusal %+v", r)
				}
				// The detail never holds a value the file held.
				if strings.Contains(te.rule, tLogID) || strings.Contains(te.rule, tAuthority) {
					t.Errorf("the rule shows content: %q", te.rule)
				}
			})
		}
	})
}

func TestParseTrustFiles(t *testing.T) {
	tr := newTree(t)
	good := tr.instanceText()
	c, err := parseInstance(tInst16, []byte(good), tr.lay)
	if err != nil {
		t.Fatal(err)
	}
	if c.Authority != tAuthority || c.DaemonUID != tDaemonUID || c.Slice != profileNames().slicePrefix+tInst16+".slice" || c.DaemonCgroup != tDaemonCgroup {
		t.Errorf("%+v", c)
	}
	for _, bad := range []string{"", good[:len(good)-1], strings.ReplaceAll(good, "\n", "\r\n"), good + "\n", "\n" + good} {
		if _, err := parseInstance(tInst16, []byte(bad), tr.lay); err == nil {
			t.Errorf("instance text accepted: %q", bad)
		}
	}
	ps, err := parseProjects([]byte(tr.projectsText()+"\n"), tr.lay)
	if err != nil || len(ps) != 1 || ps[tProject].HolderUID != tHolderUID || ps[tProject].Workspace != tWorkspace || ps[tProject].Limits.TasksMax != 512 {
		t.Fatalf("%+v %v", ps, err)
	}
	for _, bad := range []string{
		"project=p  holder=ataniq-h01:2101:2101 workload=ataniq-w01:2201:2201 workspace=/w memory=1073741824 swap=0 tasks=512\n",
		" project=p holder=ataniq-h01:2101:2101 workload=ataniq-w01:2201:2201 workspace=/w memory=1073741824 swap=0 tasks=512\n",
		"project=p holder=ataniq-h1:2101:2101 workload=ataniq-w1:2201:2201 workspace=/w memory=1073741824 swap=0 tasks=512\n",
		"project=p holder=ataniq-h00:2101:2101 workload=ataniq-w00:2201:2201 workspace=/w memory=1073741824 swap=0 tasks=512\n",
		"project=p holder=ataniq-h01:2101:2101 workload=ataniq-w01:2201:2201 workspace=/w/../x memory=1073741824 swap=0 tasks=512\n",
		"project=p holder=ataniq-h01:2101:2101 workload=ataniq-w01:2201:2201 workspace=/w memory=1073741824 swap=0\n",
		"project=p holder=ataniq-h01:2101:2101 workload=ataniq-w01:2201:2201 workspace=/w memory=1073741824 swap=0 tasks=512 extra=1\n",
	} {
		if _, err := parseProjects([]byte(tr.names(bad)), tr.lay); err == nil {
			t.Errorf("projects text accepted: %q", bad)
		}
	}
	line := strings.Repeat("a", 64) + "  " + tr.lay.HolderExe + "\n"
	if d, err := parseDigests([]byte(line)); err != nil || d[tr.lay.HolderExe] != strings.Repeat("a", 64) {
		t.Errorf("%v %v", d, err)
	}
	if _, err := parseDigests([]byte(strings.ToUpper(line))); err == nil {
		t.Error("upper-case digest accepted")
	}
}
