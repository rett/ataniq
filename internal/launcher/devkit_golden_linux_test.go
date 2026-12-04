//go:build linux

package launcher

import (
	"os"
	"strings"
	"testing"

	"ataniq/internal/hostlayout"
)

// The dev configuration kit (qualification/devlaunch/prepare.sh) writes the
// launcher's instance file and projects file. This test holds their goldens,
// the files the kit renders from the sample identities, to this package's own
// readers, under a layout whose prefixes are the dev names file's.

const devKitGoldenDir = "../../qualification/devlaunch/prepare-self-test/golden/full/"

// devKitGoldenName is the value of a name of the dev names file the kit takes
// every path from.
func devKitGoldenName(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("../../deploy/ai-host/names/dev.names")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == name {
			return f[1]
		}
	}
	t.Fatalf("dev.names has no %s", name)
	return ""
}

// devKitGoldenLayout is the part of the layout the readers use, with the
// prefixes of deploy/ai-host/names/dev.names.
func devKitGoldenLayout(t *testing.T) hostlayout.Layout {
	t.Helper()
	return hostlayout.Layout{
		HolderUserPrefix:   devKitGoldenName(t, "HOLDER_PREFIX"),
		WorkloadUserPrefix: devKitGoldenName(t, "WORKLOAD_PREFIX"),
		SlicePrefix:        devKitGoldenName(t, "SLICE_PREFIX"),
	}
}

func devKitGoldenRead(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(devKitGoldenDir + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestDevKitGolden(t *testing.T) {
	const inst16 = "0123456789abcdef"
	t.Run("InstanceFileParses", func(t *testing.T) {
		lay := devKitGoldenLayout(t)
		c, err := parseInstance(inst16, devKitGoldenRead(t, inst16+".conf"), lay)
		if err != nil {
			t.Fatalf("the golden instance file is refused: %v", err)
		}
		if c.Inst16 != inst16 || !strings.HasPrefix(c.Authority, inst16) {
			t.Errorf("the instance is %q with authority %q", c.Inst16, c.Authority)
		}
		if want := "/system.slice/" + devKitGoldenName(t, "DAEMON_UNIT"); c.DaemonCgroup != want {
			t.Errorf("DaemonCgroup = %q, want %q", c.DaemonCgroup, want)
		}
		if c.DaemonUID != 901 || c.DaemonGID != 901 {
			t.Errorf("the daemon is %d:%d, want the sample's 901:901", c.DaemonUID, c.DaemonGID)
		}
	})
	t.Run("ProjectsFileParses", func(t *testing.T) {
		lay := devKitGoldenLayout(t)
		ps, err := parseProjects(devKitGoldenRead(t, "projects"), lay)
		if err != nil {
			t.Fatalf("the golden projects file is refused: %v", err)
		}
		if len(ps) != 2 || ps["alpha"] == nil || ps["beta"] == nil {
			t.Fatalf("the projects are %v, want alpha and beta", ps)
		}
		if p := ps["beta"]; p.Limits.SwapMax != 1073741824 || p.HolderUser != lay.HolderUserPrefix+"02" {
			t.Errorf("beta = %+v", p)
		}
	})
	t.Run("IDsDistinct", func(t *testing.T) {
		lay := devKitGoldenLayout(t)
		c, err := parseInstance(inst16, devKitGoldenRead(t, inst16+".conf"), lay)
		if err != nil {
			t.Fatal(err)
		}
		ps, err := parseProjects(devKitGoldenRead(t, "projects"), lay)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkIDs(map[string]*instanceConf{inst16: c}, ps); err != nil {
			t.Errorf("the daemon, holder and workload ids of the goldens share an id: %v", err)
		}
	})
}
