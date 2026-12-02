package homeclient

import (
	"ataniq/internal/assignment"
)

// activationLocked judges the snapshot's activation against the local one (N6
// L2).
func (c *Client) activationLocked() *Error {
	if c.snap == nil || !c.snap.Activation.Present {
		return fail(ReasonActivationOff, "the home has no managed activation record")
	}
	switch c.activation.State {
	case "", ActivationAbsent:
		return fail(ReasonActivationOff, "the daemon has no activation record")
	case ActivationValid:
		if c.activation.Digest != c.snap.Activation.Digest {
			return fail(ReasonActivationMiss, "the daemon's activation digest is not the home's")
		}
		return nil
	}
	return fail(ReasonActivationInvalid, "the daemon's activation record does not verify")
}

// pendingHeldLocked clears the pending bind once the registry holds its
// sequence and reports whether it is still open.
func (c *Client) pendingHeldLocked(entries []entry) bool {
	if c.pending == nil {
		return false
	}
	if last, _ := lastOf(entries); last >= c.pending.seq {
		c.pending = nil
		return false
	}
	return true
}

// StartAllowed says whether a managed start of key may go on. The first
// refusal of this order is the answer: serve-check, home-pin-incomplete,
// home-unreachable or home-unauthenticated, registry-ahead, registry-behind,
// launch-pending, activation-off, activation-invalid, activation-mismatch,
// inhibited and witness-stale. The inhibitions are read on every call, so one
// survives a restart of the daemon, and the witness view's age is judged on
// every call against the clock. A stop never asks.
func (c *Client) StartAllowed(key assignment.Key) error {
	entries, err := c.loadEntries()
	if err != nil {
		// What the registry holds cannot be read or no longer verifies:
		// nothing starts on a guess.
		return registryRefusal(err)
	}
	inh, inhErr := c.cfg.Registry.Inhibitions()
	now := c.cfg.Clock.BoottimeNS()
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.refusalLocked(entries, now, &key, inh, inhErr); e != nil {
		return e
	}
	return nil
}

// refusalLocked is the order of StartAllowed. A nil key skips the inhibition.
func (c *Client) refusalLocked(entries []entry, now uint64, key *assignment.Key, inh []Inhibition, inhErr error) *Error {
	switch {
	case !c.serving && c.serveErr != nil:
		return fail(ReasonServeCheck, "%s", c.serveErr.Detail)
	case !c.serving:
		return fail(ReasonServeCheck, "the serve check has not passed")
	case c.gate == nil:
		return fail(ReasonPinIncomplete, "the home has not made its launch log yet")
	}
	if f := c.failed; f != nil && (f.Reason == ReasonUnreachable || f.Reason == ReasonUnauthenticated) {
		return &Error{Reason: f.Reason, Detail: f.Detail, Retry: f.Retry}
	}
	switch {
	case c.conn != nil && ended(c.conn):
		return fail(ReasonUnreachable, "the connection to the home ended")
	case c.ahead:
		return fail(ReasonRegistryAhead, "%s", c.aheadNote)
	}
	if f := c.failed; f != nil {
		return &Error{Reason: f.Reason, Detail: f.Detail, Retry: f.Retry, Code: f.Code}
	}
	switch {
	case !c.caughtUp || c.conn == nil:
		return fail(ReasonRegistryBehind, "the catch-up has not completed on this connection")
	case c.pendingHeldLocked(entries):
		return fail(ReasonLaunchPending, "a bound launch record is not in the registry yet")
	}
	if e := c.activationLocked(); e != nil {
		return e
	}
	if key != nil {
		if inhErr != nil {
			return fail(ReasonInhibited, "the registry's inhibitions are unreadable")
		}
		for _, in := range inh {
			if in.Key == *key {
				return fail(ReasonInhibited, "%s", in.Reason)
			}
		}
	}
	if e := c.witnessLocked(now); e != nil {
		return e
	}
	return nil
}
