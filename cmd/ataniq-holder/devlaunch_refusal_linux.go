//go:build linux && ataniq_devlaunch

package main

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"sync"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/startwire"
)

// The workload's stderr shares the terminal with stdout. Observe its single
// reader from the handoff, since the line may precede even the first dial.
// The reporter runs after session.Close has drained and joined the reader.
type startRefusal struct{ *refusalLine }

type refusalLine struct {
	mu         sync.Mutex // serializes the reader with the release decision
	stopped    bool
	buf        [240]byte
	n          int
	line       string
	beforeDial bool
}

func (c *startRefusal) install(cfg *session.Config) {
	c.refusalLine = new(refusalLine)
	cfg.ObserveOutputPrefix = c.feed
}

func (c *refusalLine) feed(chunk []byte) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return false
	}
	chunk = chunk[:min(len(chunk), len(c.buf)-c.n)]
	end := bytes.IndexAny(chunk, "\r\n")
	if end >= 0 {
		chunk = chunk[:end]
	}
	c.n += copy(c.buf[c.n:], chunk)
	if end < 0 && c.n < len(c.buf) {
		return true
	}
	c.line, c.beforeDial = devProbeLine(string(c.buf[:c.n]))
	clear(c.buf[:c.n])
	c.n = 0
	return false
}

// stop runs before the release decision returns to the gate writer. A PTY
// read already in progress must see the cutoff before inspecting its bytes.
func (c *refusalLine) stop() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopped = true
	clear(c.buf[:c.n])
	c.n, c.line, c.beforeDial = 0, "", false
}

func (c *refusalLine) report(out holderOut, reason wire.StartReason) {
	if reason == "" {
		return
	}
	if c.n != 0 {
		c.line, c.beforeDial = devProbeLine(string(c.buf[:c.n]))
	}
	if c.line != "" && (c.beforeDial || reason == wire.StartStarterRefused || reason == wire.StartWorkloadSilent) {
		out.tryDevJournalLine(c.line)
	}
}

// The managed holder inherits the journal stream on stderr. Attempt the
// optional line once, without waiting for socket space during teardown.
func (out holderOut) tryDevJournalLine(line string) {
	f, ok := out.w.(*os.File)
	if !ok {
		return
	}
	raw, err := f.SyscallConn()
	if err != nil {
		return
	}
	msg := []byte("ataniq-holder: dev: the workload said: " + line + "\n")
	_ = raw.Control(func(fd uintptr) {
		_ = unix.Sendmsg(int(fd), msg, nil, nil, unix.MSG_DONTWAIT|unix.MSG_NOSIGNAL)
	})
}

// Reconstruct a diagnostic from the probe's vocabulary. A PTY prefix,
// printable characters and a valid code alone do not establish that the
// remaining text is safe: a path, an encoded secret or another writer's
// bytes can follow them. An unknown detail is cut back to the known code.
func devProbeLine(line string) (text string, beforeDial bool) {
	const prefix = "ataniq-probe: managed-start: "
	line = strings.Map(func(r rune) rune {
		if r < ' ' || r > '~' {
			return -1
		}
		return r
	}, line)
	if strings.HasPrefix(line, "ataniq-probe: usage: managed-start: ") {
		return "ataniq-probe: usage: managed-start", true
	}
	body, ok := strings.CutPrefix(line, prefix)
	if !ok {
		return "", false
	}
	if body == "a code outside the list" {
		return prefix + body, false
	}
	if code, detail, ok := strings.Cut(body, ": "); ok {
		switch code {
		case startwire.CodeStartPeer, startwire.CodeStartLaunch, startwire.CodeCheckFailed:
			return prefix + code + devProbeReason(detail), true
		}
	}
	code, step, ok := strings.Cut(body, " (step ")
	if !ok || !startwire.ValidCode(code) {
		return "", false
	}
	step, ok = strings.CutSuffix(step, ")")
	if ok && (slices.Contains(sandboxstart.StepNames(), step) ||
		slices.Contains([]string{"hello", "start", "workspace-lock", "ready", "wait", "no-exit"}, step)) {
		return prefix + code + " (step " + step + ")", false
	}
	return prefix + code, false
}

// The pre-connection reasons of runManagedStart and dialStart. Strip the
// quoted hook path. An errno suffix is reproduced only on an exact match
// with the kernel error's printable name.
func devProbeReason(detail string) string {
	if strings.HasPrefix(detail, "the hook folder \"") {
		i := strings.LastIndex(detail, "\" ")
		if i < len("the hook folder ") {
			return ": the hook folder"
		}
		detail = "the hook folder " + detail[i+2:]
	}
	switch detail {
	case "its own control group cannot be read",
		"the control group text is not the one line of cgroup version 2",
		"the control group is not a clean path of a live group",
		"the unit is not the workload unit of the hook folder's launch",
		"the unit's control group does not hold this process and no other",
		"cannot dial the start socket",
		"the hook folder is reached through a symbolic link, or is one: a link is never followed",
		"the hook folder does not exist",
		"the hook folder is not a folder, or a component of its path is not one",
		"the hook folder is not a folder",
		"the hook folder belongs to the probe's own user",
		"the hook folder is not of the probe's group",
		"the hook folder's mode is not 2750",
		"there is no start socket in the hook folder",
		"the start socket is a symbolic link (not followed)",
		"the start socket is not a socket",
		"nothing listens on the start socket",
		"the start socket's queue is full",
		"the listener's user and control group cannot be read",
		"the listener is not the hook folder's owner",
		"the listener is not in the holder unit of this launch":
		return ": " + detail
	}
	reason, suffix, _ := strings.Cut(detail, ": ")
	switch reason {
	case "cannot make the process not dumpable",
		"cannot make the descriptors above 2 close-on-exec",
		"cannot identify the working folder or the program",
		"cannot use the connection",
		"the hook folder cannot be opened by handle",
		"the hook folder cannot be opened without following links",
		"the hook folder cannot be inspected",
		"cannot pin or connect the start socket":
		const unavailable = "openat2 is not available here"
		if reason == "the hook folder cannot be opened by handle" && strings.HasPrefix(suffix, unavailable+" (") {
			return ": " + reason + ": " + unavailable
		}
		for e := unix.Errno(1); e <= unix.EHWPOISON; e++ {
			if suffix == e.Error() {
				return ": " + reason + ": " + suffix
			}
		}
		return ": " + reason
	}
	return ""
}
