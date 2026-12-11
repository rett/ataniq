//go:build linux && ataniq_devlaunch

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"ataniq/internal/hostlayout"
	"ataniq/internal/renderbroker/devstandin"
	"ataniq/internal/renderbroker/packfs"
	"ataniq/internal/renderbroker/rbstate"
)

const optionalAnchor = true

// devOwnExe reads the path of the running executable, and devNow is the
// clock of the sunset check. Only tests replace them.
var (
	devOwnExe = func() (string, error) { return os.Readlink("/proc/self/exe") }
	devNow    = time.Now
)

// devStart is the start check of a dev launch build, run by entry before
// anything else. It writes the mark line to diag, the journal, on every
// invocation, a wrong use included. Then, in this order, and stopping at the
// first refusal:
//
//  1. the executable's own path is read, and must be absolute and clean;
//  2. no production marker is present under hostRoot, and the executable does
//     not lie under the production folder (hostlayout.CheckHost);
//  3. the executable is a dev executable in the dev folder (hostlayout.CheckSelf);
//  4. its name is the render broker's (hostlayout.Current().RenderExe);
//  5. the dev build's sunset has not passed (hostlayout.CheckSunset): the
//     broker sends paid provider requests, and a dev build past its date
//     starts none.
//
// On a refusal it writes the refusal's text, whose parts are fixed codes, fixed
// marker names and fixed details, as one more line to diag and returns it. It
// opens no state, key, store, credential, pack, switch or socket and starts
// nothing.
func devStart(hostRoot string, args []string, diag io.Writer) error {
	fmt.Fprintln(diag, hostlayout.StartLine())
	op := ""
	if len(args) > 0 {
		op = args[0]
	}
	err := devCheck(hostRoot, op)
	if err != nil {
		fmt.Fprintln(diag, err)
	}
	return err
}

func devCheck(hostRoot, op string) error {
	exe, err := devOwnExe()
	if err != nil {
		return &hostlayout.Refusal{Code: hostlayout.CodeOutsideTrustRoot, Marker: "own-path", Detail: "unreadable"}
	}
	if !path.IsAbs(exe) || path.Clean(exe) != exe {
		return &hostlayout.Refusal{Code: hostlayout.CodeOutsideTrustRoot, Marker: "own-path", Detail: "not absolute and clean"}
	}
	if err := hostlayout.CheckHost(os.DirFS(hostRoot), exe); err != nil {
		return err
	}
	if err := hostlayout.CheckSelf(exe, op); err != nil {
		return err
	}
	if path.Base(exe) != hostlayout.Current().RenderExe {
		return &hostlayout.Refusal{Code: hostlayout.CodeOutsideTrustRoot, Marker: "own-path", Detail: "not the render broker executable"}
	}
	return hostlayout.CheckSunset(devNow())
}

// standInName is the dev switch of the stand-in provider, a file in the
// layout's ConfigDir that root writes. A dev broker whose switch holds "on"
// sends every provider request to the stand-in (internal/renderbroker/
// devstandin), which answers in process: no request leaves the machine and
// no key is used, whatever keys are on file. An absent switch or one that
// holds "off" leaves the broker as the release build is. Anything else, or a
// switch that is not root's plain file, refuses the start. Only the build
// with the dev launch tag reads it; the release build has no switch
// (devlaunch_off_linux.go).
const standInName = "render-standin"

// maxStandInBytes bounds the switch a start reads.
const maxStandInBytes = 64

// standInOwner is the account that must own the switch: root, or the test's
// own user in a test.
var standInOwner uint32 = 0

// devTransport answers the stand-in when the dev switch is on, and nil when
// the broker sends through the transport selectTransport chooses.
func devTransport(l hostlayout.Layout, registry *packfs.Registry, logf func(string, ...any)) (rbstate.Transport, error) {
	path := filepath.Join(l.ConfigDir, standInName)
	on, err := readStandIn(path, standInOwner)
	if err != nil {
		return nil, fmt.Errorf("refused: the stand-in switch %s: %w", path, err)
	}
	if !on {
		return nil, nil
	}
	t, err := devstandin.New(registry.FS(), devstandin.Options{})
	if err != nil {
		return nil, fmt.Errorf("refused: the stand-in provider: %w", err)
	}
	packs := "no pack"
	if names := t.Packs(); len(names) > 0 {
		packs = "the packs " + strings.Join(names, ", ")
	}
	logf("DEV LAUNCH: the stand-in switch %s is on: the stand-in provider answers every provider request for %s; nothing is sent and no key is used", path, packs)
	return t, nil
}

// readStandIn reads the switch at path: false when it is absent or holds
// "off", true when it holds "on" (each with or without one newline). The
// switch must be a plain file of owner with one link, not a symbolic link,
// with no group or world write bit and no setuid, setgid or sticky bit.
func readStandIn(path string, owner uint32) (bool, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	switch {
	case errors.Is(err, syscall.ENOENT):
		return false, nil
	case errors.Is(err, syscall.ELOOP):
		return false, errors.New("a symbolic link")
	case err != nil:
		return false, err
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return false, err
	}
	switch {
	case st.Mode&syscall.S_IFMT != syscall.S_IFREG:
		return false, errors.New("not a regular file")
	case st.Nlink != 1:
		return false, fmt.Errorf("a regular file with %d links, not one", st.Nlink)
	case st.Uid != owner:
		return false, fmt.Errorf("owned by user %d, not %d", st.Uid, owner)
	case st.Mode&0o022 != 0:
		return false, errors.New("writable by its group or others")
	case st.Mode&0o7000 != 0:
		return false, errors.New("carries a setuid, setgid or sticky bit")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxStandInBytes+1))
	if err != nil {
		return false, err
	}
	switch strings.TrimSuffix(string(data), "\n") {
	case "on":
		return true, nil
	case "off":
		return false, nil
	}
	return false, errors.New(`holds neither "on" nor "off"`)
}
