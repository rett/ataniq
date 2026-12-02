package launcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"time"
)

// settleTimeout bounds the whole of a settle.
const settleTimeout = 5 * time.Minute

var (
	// ErrNotRoot is returned by [Settle] when the effective user is not root.
	ErrNotRoot = errors.New("launcher: settle is for root")
	// ErrNotTrusted is returned by [Settle] when the consumed record is not
	// trusted (its chain or its run anchor disagree): the degraded mode.
	ErrNotTrusted = errors.New("launcher: the consumed record is not trusted")
	// ErrLeftOpen is returned by [Settle] when a name was left open: a unit is
	// still loaded, or the manager did not answer.
	ErrLeftOpen = errors.New("launcher: a name was left open")
)

// Settle is root's ceremony (N2 3.7) for the names of an old incarnation or an
// old home log. After a daemon restore or a home re-enrollment the instance file
// no longer names them, the daemon cannot fence them (VerifyForStop refuses
// their records) and they would keep the role's next start refused for good.
//
// It refuses unless the effective user is root, before it reads anything. It
// takes the consumed record's lock, so it is busy while the launcher serves:
// root stops the launcher's socket and service first. It replays the record as
// [New] does and refuses in the degraded mode. For each open name of the
// instance whose incarnation or log ID differs from the instance file's it
// removes the go-file and inspects the unit. A unit that is not loaded is
// closed fenced; a unit that is loaded is reported and left open, and root stops
// it and settles again. Settle never signals and never starts: it writes one
// line to out for each name it acts on. It returns nil when nothing was left
// open, and [ErrLeftOpen] otherwise.
func Settle(cfg Config, inst16 string, out io.Writer) error {
	if geteuid() != 0 {
		return ErrNotRoot
	}
	if err := cfg.check(); err != nil {
		return err
	}
	if cfg.Units == nil {
		return fmt.Errorf("%w: Units is required", ErrConfig)
	}
	if !isLowerHex(inst16, 16) {
		return fmt.Errorf("%w: the instance is not 16 lower-case hex digits", ErrConfig)
	}
	rel, err := relOf(path.Join(cfg.Layout.LauncherInstances, inst16+".conf"))
	if err != nil {
		return err
	}
	b, err := readTrusted(cfg.Root, rel)
	if err != nil {
		return err
	}
	inst, err := parseInstance(inst16, b, cfg.Layout)
	if err != nil {
		return &trustError{rel, err.Error()}
	}
	store, err := openConsumed(&cfg)
	if err != nil {
		return err
	}
	defer store.Close()
	if store.degraded {
		return fmt.Errorf("%w: %s", ErrNotTrusted, store.why)
	}
	goFiles := cfg.GoFiles
	if goFiles == nil {
		goFiles = newDiskGoFiles(&cfg)
	}
	ctx, cancel := context.WithTimeout(context.Background(), settleTimeout)
	defer cancel()
	left := 0
	for _, n := range store.st.openNames() {
		l := n.launch
		if l.inst16 != inst16 || (l.incarnation == inst.Incarnation && l.logID == inst.LogID) {
			continue
		}
		if err := goFiles.Remove(n.name); err != nil {
			fmt.Fprintf(out, "unavailable %s: the go-file cannot be removed\n", n.name)
			left++
			continue
		}
		st, err := cfg.Units.Inspect(ctx, n.name)
		switch {
		case err != nil:
			fmt.Fprintf(out, "unavailable %s: the unit cannot be inspected\n", n.name)
			left++
		case st.Loaded:
			fmt.Fprintf(out, "loaded %s: stop the unit, then settle again\n", n.name)
			left++
		default:
			if err := store.appendRec(&fencedRec{Name: n.name}, true); err != nil {
				return err
			}
			fmt.Fprintf(out, "fenced %s\n", n.name)
		}
	}
	if left > 0 {
		return fmt.Errorf("%w: %d", ErrLeftOpen, left)
	}
	return nil
}
