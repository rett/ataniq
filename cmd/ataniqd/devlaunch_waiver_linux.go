//go:build linux && ataniq_devlaunch

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"reflect"

	"ataniq/internal/activation"
	"ataniq/internal/leaddaemon"
)

// activation set-builds is the one command of the dev launch build that
// rewrites a dev waiver, and it is a filter: the waiver comes in on standard
// input and the new waiver goes out on standard output. It replaces the six
// hashes of the waiver's builds member with the six it is given and raises
// activation_epoch by exactly one, so the launcher's rollback rule (the same
// epoch with a new digest is refused) holds after a deploy. Every other member
// is kept. It reads no file, writes no file and names no path: the deploy
// kit's root helper runs it as the lead's own user on the hashes it has just
// installed, checks the output itself and does the write. It never installs a
// waiver; that stays the owner's act.

const devSetBuildsUsage = `ataniqd activation set-builds --ataniqd HEX --ataniq-holder HEX --ataniq-launcher HEX
           --ataniq-probe HEX --ataniq-hook HEX --ataniq-home HEX`

// devSetBuildsInput is the standard input of the command: the seam of the tests.
var devSetBuildsInput io.Reader = os.Stdin

// devSetBuildsHashes are the six hashes the flags carry, in the order of the
// usage line.
type devSetBuildsHashes struct {
	ataniqd, holder, launcher, probe, hook, home string
	given                                        [6]bool
}

// devSetBuildsHex reports whether s is 64 lower hex.
func devSetBuildsHex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// define adds the six flags: each is required, given once, and 64 lower hex.
func (h *devSetBuildsHashes) define(fs *flag.FlagSet) {
	for i, f := range []struct {
		name string
		dst  *string
	}{
		{"ataniqd", &h.ataniqd}, {"ataniq-holder", &h.holder}, {"ataniq-launcher", &h.launcher},
		{"ataniq-probe", &h.probe}, {"ataniq-hook", &h.hook}, {"ataniq-home", &h.home},
	} {
		fs.Func(f.name, "the SHA-256 of the installed executable, 64 lower hex", func(s string) error {
			if h.given[i] {
				return fmt.Errorf("--%s is given more than once", f.name)
			}
			if !devSetBuildsHex(s) {
				return fmt.Errorf("--%s must be 64 lower hex", f.name)
			}
			h.given[i], *f.dst = true, s
			return nil
		})
	}
}

// missing names the first flag that was not given, or "".
func (h *devSetBuildsHashes) missing() string {
	for i, name := range []string{"--ataniqd", "--ataniq-holder", "--ataniq-launcher", "--ataniq-probe", "--ataniq-hook", "--ataniq-home"} {
		if !h.given[i] {
			return name
		}
	}
	return ""
}

// activationSetBuilds runs "ataniqd activation set-builds".
func (a *app) activationSetBuilds(args []string) int {
	var h devSetBuildsHashes
	fs := flag.NewFlagSet("ataniqd activation set-builds", flag.ContinueOnError)
	fs.SetOutput(a.stderr)
	fs.Usage = func() { fmt.Fprintln(a.stderr, "usage:", devSetBuildsUsage) }
	h.define(fs)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return leaddaemon.ExitOK
		}
		return leaddaemon.ExitUsage
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(a.stderr, "ataniqd activation set-builds: unexpected argument %q\n", leaddaemon.SafeText(fs.Arg(0)))
		fs.Usage()
		return leaddaemon.ExitUsage
	}
	if name := h.missing(); name != "" {
		fmt.Fprintf(a.stderr, "ataniqd activation set-builds: %s is required\n", name)
		fs.Usage()
		return leaddaemon.ExitUsage
	}
	if a.effectiveUID()() == 0 {
		fmt.Fprintln(a.stderr, "ataniqd activation set-builds: refusing to run as root; the deploy helper runs it as the lead's user")
		return leaddaemon.ExitConfig
	}
	in, err := io.ReadAll(io.LimitReader(devSetBuildsInput, activation.MaxRecordBytes+1))
	if err != nil {
		fmt.Fprintln(a.stderr, "ataniqd activation set-builds: input: not readable")
		return leaddaemon.ExitConfig
	}
	if len(in) > activation.MaxRecordBytes {
		fmt.Fprintf(a.stderr, "ataniqd activation set-builds: input: over %d bytes\n", activation.MaxRecordBytes)
		return leaddaemon.ExitConfig
	}
	rec, err := activation.Decode(in)
	if err != nil {
		fmt.Fprintf(a.stderr, "ataniqd activation set-builds: %s\n", leaddaemon.SafeText(err.Error()))
		return leaddaemon.ExitConfig
	}
	if rec.ActivationEpoch == ^uint64(0) {
		fmt.Fprintln(a.stderr, "ataniqd activation set-builds: activation_epoch: at its maximum, cannot be raised")
		return leaddaemon.ExitConfig
	}
	next := rec
	next.ActivationEpoch = rec.ActivationEpoch + 1
	next.Builds.Ataniqd, next.Builds.Holder, next.Builds.Launcher = h.ataniqd, h.holder, h.launcher
	next.Builds.Probe, next.Builds.Hook, next.Builds.Home = h.probe, h.hook, h.home
	out, err := activation.Encode(next)
	if err != nil {
		fmt.Fprintf(a.stderr, "ataniqd activation set-builds: %s\n", leaddaemon.SafeText(err.Error()))
		return leaddaemon.ExitConfig
	}
	back, err := activation.Decode(out)
	if err != nil || !reflect.DeepEqual(back, next) {
		fmt.Fprintln(a.stderr, "ataniqd activation set-builds: the output did not decode to the new record")
		return leaddaemon.ExitFailure
	}
	if _, err := a.stdout.Write(out); err != nil {
		fmt.Fprintln(a.stderr, "ataniqd activation set-builds: output: not written")
		return leaddaemon.ExitFailure
	}
	return leaddaemon.ExitOK
}
