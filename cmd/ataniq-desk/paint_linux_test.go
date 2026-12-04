package main

import (
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"golang.org/x/sys/unix"
)

// Advance only the terminal's elapsed clock. The PTY and its poller stay real.
func fakePromptClock(terminal *deskTerminal) func(time.Duration) {
	base := time.Now()
	var elapsed atomic.Int64
	terminal.now = func() time.Time { return base.Add(time.Duration(elapsed.Load())) }
	return func(d time.Duration) { elapsed.Add(int64(d)) }
}

func lockScreen() *deskScreen {
	s := new(deskScreen)
	s.caps = clientapi.TargetCapabilities{"directory": {clientapi.OpDirectoryList, clientapi.OpDeskLock}}
	s.confirm.Op = clientapi.OpDeskLock
	s.generation = new(confirmationGeneration)
	return s
}

func TestDeskUnreadPromptDwell(t *testing.T) {
	master, tty := openPty(t)
	restore, err := makeRaw(tty)
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	if err := unix.IoctlSetWinsize(int(tty.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 8, Col: 80}); err != nil {
		t.Fatal(err)
	}
	var terminal deskTerminal
	advance := fakePromptClock(&terminal)
	terminal.keyboard(tty)
	queued := terminal.queued
	terminal.queued = func() (int, error) {
		advance(time.Second) // would exhaust a dwell started before the flush
		return queued()
	}
	updates := make(chan *deskScreen)
	sigs := make(chan os.Signal)
	end := make(chan error)
	done := make(chan error, 1)
	go func() { done <- terminal.loop(tty, sigs, nil, updates, nil, end) }()
	defer func() { close(end); <-done }()
	prompt := lockScreen()
	updates <- prompt
	sigs <- syscall.SIGWINCH
	// No reader at the master: the write has returned, but the operator
	// has not received even the first frame.
	read := func(s string) ([]byte, error) {
		t.Helper()
		if _, err := master.WriteString(s); err != nil {
			t.Fatal(err)
		}
		return terminal.readKey(terminal.painted.Load(), make([]byte, 256))
	}
	advance(599 * time.Millisecond)
	for _, input := range []string{"y", "n", "q", "\x1b[200~"} {
		if key, err := read(input); err != unix.EAGAIN || key != nil || !prompt.promptLive() {
			t.Fatalf("input %q at 599ms: key %q, error %v, prompt live %v", input, key, err, prompt.promptLive())
		}
	}
	advance(time.Millisecond)
	if key, _ := read("y"); key != nil || prompt.promptLive() {
		t.Fatal("paste spanning the dwell acted as a confirmation or failed to cancel")
	}
	updates <- lockScreen()
	sigs <- syscall.SIGWINCH
	if _, err := read("\x1b[201~"); err != unix.EAGAIN {
		t.Fatal("paste terminator acted during dwell")
	}
	advance(600 * time.Millisecond)
	if key, err := read("y"); string(key) != "y" || err != nil {
		t.Fatalf("fresh confirmation = %q, %v", key, err)
	}
}

func TestDeskPaintDrainsPastSnapshot(t *testing.T) {
	master, tty := openPty(t)
	restore, err := makeRaw(tty)
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	var terminal deskTerminal
	advance := fakePromptClock(&terminal)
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
	advance(promptDwell)
	write("y")
	key, err := terminal.readKey(terminal.painted.Load(), make([]byte, 256))
	if err != nil || string(key) != "y" {
		t.Fatalf("fresh confirmation = %q, %v", key, err)
	}
}
