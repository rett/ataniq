package main

import (
	"strings"
	"testing"
)

func TestDeskPaintDrainsPastSnapshot(t *testing.T) {
	master, tty := openPty(t)
	restore, err := makeRaw(tty)
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	var terminal deskTerminal
	terminal.keyboard(tty)
	write := func(s string) {
		t.Helper()
		if n, err := master.WriteString(s); n != len(s) || err != nil {
			t.Fatalf("wrote %d of %d bytes: %v", n, len(s), err)
		}
	}
	queued := terminal.queued
	write(strings.Repeat("a", 4095) + "y")
	waitFor(t, "first tty buffer", func() bool { n, _ := queued(); return n == 4095 })

	// After the first empty observation make another byte readable before
	// the check returns. Publication must restart its empty-check count.
	var checks []int
	injected := false
	terminal.queued = func() (int, error) {
		n, err := queued()
		checks = append(checks, n)
		if err == nil && n == 0 && !injected {
			injected = true
			write("n")
			waitFor(t, "input after empty observation", func() bool { n, _ := queued(); return n > 0 })
		}
		return n, err
	}
	if err := terminal.publishPaint(inputPrompt{new(confirmationGeneration), true}); err != nil {
		t.Fatal(err)
	}
	n, err := queued()
	if err != nil || n != 0 || len(checks) < 4 || checks[len(checks)-2] != 0 || checks[len(checks)-1] != 0 {
		t.Fatalf("4096 bytes accepted, queue checks %v, residual %d (%v)", checks, n, err)
	}
	write("y")
	key, err := terminal.readKey(terminal.painted.Load(), make([]byte, 256))
	if err != nil || string(key) != "y" {
		t.Fatalf("fresh confirmation = %q, %v", key, err)
	}
}
