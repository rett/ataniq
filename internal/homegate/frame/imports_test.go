package frame

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// goList returns the import paths of the package's whole dependency graph, as
// the Linux build sees it.
func goList(t *testing.T) (string, error) {
	t.Helper()
	cmd := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "list", "-deps", "-f", "{{.ImportPath}}", ".")
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOFLAGS=", "GOTOOLCHAIN=local", "GOWORK=off", "GOPROXY=off", "GOSUMDB=off")
	out, err := cmd.Output()
	return string(out), err
}
