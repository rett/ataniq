//go:build linux

package main

import (
	"os"
	"strings"
	"testing"
)

// The dev configuration kit (qualification/devlaunch/prepare.sh) writes the
// desk's configuration file. This test holds its golden, the file the kit
// renders from the sample identities, to this package's own reader.

const devKitGoldenDir = "../../qualification/devlaunch/prepare-self-test/golden/"

func devKitGoldenRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// devKitGoldenName is the value of a name of the dev names file the kit takes
// every path from.
func devKitGoldenName(t *testing.T, name string) string {
	t.Helper()
	for _, line := range strings.Split(devKitGoldenRead(t, "../../deploy/ai-host/names/dev.names"), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == name {
			return f[1]
		}
	}
	t.Fatalf("dev.names has no %s", name)
	return ""
}

func TestDevKitGolden(t *testing.T) {
	t.Run("DeskConfParses", func(t *testing.T) {
		c, err := parseConf(devKitGoldenRead(t, devKitGoldenDir+"full/desk.conf"))
		if err != nil {
			t.Fatalf("the golden desk.conf is refused: %v", err)
		}
		if want := devKitGoldenName(t, "INSTANCE_RUN") + "/0123456789abcdef/desk/desk.sock"; c.socket != want {
			t.Errorf("socket = %q, want %q", c.socket, want)
		}
		daemon := devKitGoldenName(t, "DAEMON_USER")
		var uid string
		for _, line := range strings.Split(devKitGoldenRead(t, devKitGoldenDir+"../full/passwd"), "\n") {
			if f := strings.Split(line, ":"); len(f) > 2 && f[0] == daemon {
				uid = f[2]
			}
		}
		if uid != "901" || c.uid != 901 {
			t.Errorf("uid = %d, the sample daemon's is %q, want 901", c.uid, uid)
		}
	})
}
