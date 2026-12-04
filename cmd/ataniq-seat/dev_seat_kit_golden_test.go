package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Use the release parser without opening a listener or contacting a gate.
// Only the two files parse reads are redirected into the sample folder.
func TestDevSeatKitGolden(t *testing.T) {
	b, err := os.ReadFile("../../qualification/devlaunch/seat-kit-self-test/golden/ataniq-dev-seat.service")
	if err != nil {
		t.Fatal(err)
	}
	var args []string
	for _, line := range strings.Split(string(b), "\n") {
		if command, ok := strings.CutPrefix(line, "ExecStart="); ok {
			if args != nil {
				t.Fatal("more than one ExecStart")
			}
			args = strings.Fields(command)
		}
	}
	if len(args) == 0 || args[0] != "/usr/lib/ataniq-devlaunch/ataniq-seat" {
		t.Fatalf("ExecStart: %q", args)
	}
	dir := t.TempDir()
	pin := strings.Repeat("ab", 32)
	for _, input := range []struct{ flag, name, value string }{
		{"--origin-file", "origin", "https://NAME"},
		{"--gate-pin-file", "gate.pin", pin},
	} {
		i := slices.Index(args, input.flag)
		if i < 0 || i+1 == len(args) || args[i+1] != "/etc/ataniq-devlaunch-seat/"+input.name {
			t.Fatalf("unexpected path for %s in the unit", input.flag)
		}
		path := filepath.Join(dir, input.name)
		if err := os.WriteFile(path, []byte(input.value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		args[i+1] = path
	}
	var diagnostic bytes.Buffer
	o, code, ok := parse(args[1:], &diagnostic)
	if !ok || code != 0 {
		t.Fatalf("golden ExecStart: %s", &diagnostic)
	}
	if o.origin != "https://NAME" || o.gatePin != pin || o.gate != "127.0.0.1:7443" ||
		o.identity != "/var/lib/ataniq-devlaunch-seat/identity" || o.seatJournal != "/var/lib/ataniq-devlaunch-seat/journal" ||
		o.guardDir != "/var/lib/ataniq-devlaunch-seat-guard" || o.socket != "/run/ataniq-devlaunch-seat/http.sock" ||
		o.socketMode != 0660 || o.clientAddrHeader != "X-Forwarded-For" || o.notifySocket != "" {
		t.Errorf("unexpected seat options: %+v", o)
	}
}
