package homegate

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// goList returns the import paths of the whole dependency graph of dir's
// package, tests included, for linux.
func goList(t *testing.T, dir string) []string {
	t.Helper()
	cmd := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "list", "-deps", "-test", "-f", "{{.ImportPath}}", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOFLAGS=", "GOTOOLCHAIN=local", "GOWORK=off", "GOPROXY=off", "GOSUMDB=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	return strings.Fields(string(out))
}

func forbidden(paths []string) []string {
	var bad []string
	for _, path := range paths {
		for _, p := range []string{"ataniq/internal/leadregistry", "ataniq/internal/leaddaemon", "ataniq/internal/leadunit"} {
			if path == p || strings.HasPrefix(path, p+"/") {
				bad = append(bad, path)
			}
		}
	}
	return bad
}

func TestImports(t *testing.T) {
	// The gate reaches no lead package, directly or through another package,
	// in its code or its tests, so the home process can import it without
	// taking on the lead control plane.
	t.Run("NoLeadPackages", func(t *testing.T) {
		paths := goList(t, ".")
		if bad := forbidden(paths); len(bad) != 0 {
			t.Errorf("homegate depends on lead packages: %v", bad)
		}
		// The check read the package: it sees the packages the gate builds on.
		for _, want := range []string{"ataniq/internal/peercred", "ataniq/internal/instanceid", "ataniq/internal/assignment/wire", "ataniq/internal/homegate/frame"} {
			found := false
			for _, p := range paths {
				found = found || p == want
			}
			if !found {
				t.Errorf("the dependency list lacks %s: the check did not read the package", want)
			}
		}
	})

	// The check would see a lead package behind an intermediate package.
	t.Run("DetectsTransitiveLeadPackage", func(t *testing.T) {
		dir := t.TempDir()
		for name, src := range map[string]string{
			"go.mod":                   "module ataniq\n",
			"gate/gate.go":             "package gate\nimport _ \"ataniq/internal/helper\"\n",
			"internal/helper/h.go":     "package helper\nimport _ \"ataniq/internal/leaddaemon\"\n",
			"internal/leaddaemon/l.go": "package leaddaemon\n",
		} {
			path := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(src), 0600); err != nil {
				t.Fatal(err)
			}
		}
		bad := forbidden(goList(t, filepath.Join(dir, "gate")))
		if len(bad) != 1 || bad[0] != "ataniq/internal/leaddaemon" {
			t.Fatalf("missed the transitive lead package: %v", bad)
		}
	})
}
