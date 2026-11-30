package switcher

import "fmt"

// MaxCounterStep is the largest step above the highest counter ever
// attempted that a release's counter may take without the owner naming it:
// a counter is used for good, and a release's counter is normally one above
// the last. A larger step needs --counter-jump with that very counter.
const MaxCounterStep = 8

// counterAllowed is the counter rule of a forward switch to id, and of the
// stage of id: its counter must be above highest, the highest counter ever
// attempted (0 on a host that never switched), and above ev, every counter
// this host shows (see counterEvidence); and a counter more than
// MaxCounterStep above highest is allowed only when jump, what
// --counter-jump gave (0: not given), names exactly that counter. A jump
// that names another counter is refused whatever the step. It returns the
// line that says why the counter is allowed, or the refusal. It reads and
// changes nothing.
func counterAllowed(id ReleaseID, highest uint64, ev evidence, jump uint64) (string, error) {
	switch {
	case jump != 0 && jump != id.Counter:
		return "", failf(CodeCounterJump, "--counter-jump %d does not name the counter %d of %s", jump, id.Counter, id.Name)
	case id.Counter <= highest:
		return "", failf(CodeCounterNotAbove, "counter %d is not above the highest ever attempted, %d", id.Counter, highest)
	case id.Counter <= ev.counter:
		return "", failf(CodeCounterNotAbove, "counter %d is not above %d, the counter of %s; build a release with a higher counter", id.Counter, ev.counter, ev.source)
	}
	line := fmt.Sprintf("counter %d is above the highest ever attempted, %d, and above every counter this host shows", id.Counter, highest)
	if id.Counter-highest > MaxCounterStep {
		if jump != id.Counter {
			return "", failf(CodeCounterJump, "counter %d jumps from %d, the highest ever attempted, by more than %d; a counter is used for good, and a release's counter is normally one above the last: if the jump is meant, run again with --counter-jump %d", id.Counter, highest, MaxCounterStep, id.Counter)
		}
		line += fmt.Sprintf("; the jump from %d is named by --counter-jump %d", highest, id.Counter)
	}
	return line, nil
}

// checkCounterJump refuses, as a usage error before anything is done, a
// --counter-jump that cannot apply to the release named id: one that names
// another counter. It returns the message, or "".
func checkCounterJump(jump uint64, id ReleaseID) string {
	if jump != 0 && jump != id.Counter {
		return fmt.Sprintf("--counter-jump %d does not name the counter %d of %s", jump, id.Counter, id.Name)
	}
	return ""
}
