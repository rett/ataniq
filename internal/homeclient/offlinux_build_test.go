package homeclient

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// The home client, its gate and the witness package stay buildable off Linux,
// as the rest of the module's portable packages are: the bind write itself is
// Linux's (homegate.WriteChecked) and refuses elsewhere.
func TestBuildsOffLinux(t *testing.T) {
	for _, goos := range []string{"darwin"} {
		t.Run(goos, func(t *testing.T) {
			cmd := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", ".", "../homegate", "../homewitness")
			cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH=amd64", "CGO_ENABLED=0", "GOFLAGS=", "GOTOOLCHAIN=local",
				"GOWORK=off", "GOPROXY=off", "GOSUMDB=off")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("GOOS=%s go build: %v\n%s", goos, err, out)
			}
		})
	}
}
