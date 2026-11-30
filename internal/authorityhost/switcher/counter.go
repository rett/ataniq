package switcher

import "fmt"

// counterAllowed is the counter rule of a forward switch to id: its counter
// must be above highest, the highest counter ever attempted (0 on a host
// that never switched), and above ev, every counter this host shows (see
// counterEvidence). It returns the line that says why the counter is
// allowed, or the refusal. It reads and changes nothing.
func counterAllowed(id ReleaseID, highest uint64, ev evidence) (string, error) {
	switch {
	case id.Counter <= highest:
		return "", failf(CodeCounterNotAbove, "counter %d is not above the highest ever attempted, %d", id.Counter, highest)
	case id.Counter <= ev.counter:
		return "", failf(CodeCounterNotAbove, "counter %d is not above %d, the counter of %s; build a release with a higher counter", id.Counter, ev.counter, ev.source)
	}
	return fmt.Sprintf("counter %d is above the highest ever attempted, %d, and above every counter this host shows", id.Counter, highest), nil
}
