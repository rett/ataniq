package assert

import (
	"errors"
	"fmt"
	"slices"
)

// maxDescriptors is the most open descriptors that are looked at. More than
// that is a failure: the probe holds a handful.
const maxDescriptors = 256

// The bounds of [Spec].OpenDescriptors. 0 to 2 are the lead's terminal, which
// is always open and never listed.
const (
	MaxOpenDescriptors = 16
	minListedFD        = 3
	maxListedFD        = 1023
)

// Descriptor is one open descriptor of the calling process.
type Descriptor struct {
	Number int
	// CloseOnExec says that an execve closes it. One that came in over an
	// execve does not have the flag until the process sets it.
	CloseOnExec bool
	// Target is what /proc shows for it: a path, or "kind:[number]".
	Target string
}

// ofRuntime says the descriptor is one the Go runtime made for its poller: made
// in this process, since it is close-on-exec, and of one of the poller's kinds.
func (d Descriptor) ofRuntime() bool {
	return d.CloseOnExec && (d.Target == "anon_inode:[eventpoll]" || d.Target == "anon_inode:[eventfd]")
}

// openDescriptors is the part of assertion 1 about what the probe was started
// with. A descriptor of the holder, or of whoever started it, shows what no path
// and no mount inside shows, and the seccomp filter does not see its use. So
// every open one is the terminal's, one of the spec's or the Go runtime's own.
func (c *checker) openDescriptors(t *tally) string {
	ss, ok := c.sys.(SocketSystem)
	if !ok {
		t.skip("the system cannot list the open descriptors")
		return ""
	}
	open, err := ss.Descriptors(maxDescriptors)
	switch {
	case errors.Is(err, ErrTooLarge):
		t.fail("more than %d descriptors are open", maxDescriptors)
		return ""
	case err != nil:
		t.skip("the open descriptors cannot be listed: %v", err)
		return ""
	}
	for _, d := range open {
		if d.Number < minListedFD || slices.Contains(c.spec.OpenDescriptors, d.Number) || d.ofRuntime() {
			continue
		}
		t.fail("descriptor %d is open and is not one of the listed %v: %q", d.Number, c.spec.OpenDescriptors, clipPath(d.Target))
	}
	return fmt.Sprintf("; no descriptor above 2 is open but the listed %v", c.spec.OpenDescriptors)
}

// checkOpenDescriptors checks the form of the list, which only a policy without
// a network device has.
func (s Spec) checkOpenDescriptors() error {
	const field = "open_descriptors"
	switch {
	case !s.noDevice() && len(s.OpenDescriptors) != 0:
		return refuse(field, "must be left out for the policy %s, which does not look at them", s.NetworkPolicy)
	case !s.noDevice():
		return nil
	case len(s.OpenDescriptors) == 0:
		return refuse(field, "is empty: the report descriptor is always open")
	case len(s.OpenDescriptors) > MaxOpenDescriptors:
		return refuse(field, "more than %d entries", MaxOpenDescriptors)
	}
	for i, n := range s.OpenDescriptors {
		switch at := fmt.Sprintf("%s[%d]", field, i); {
		case n < minListedFD || n > maxListedFD:
			return refuse(at, "must be %d to %d", minListedFD, maxListedFD)
		case i > 0 && n <= s.OpenDescriptors[i-1]:
			return refuse(at, "must be above the one before it")
		}
	}
	return nil
}
