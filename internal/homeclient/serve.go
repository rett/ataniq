package homeclient

import (
	"bytes"
	"context"
	"errors"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homegate"
)

// The outcome words the registry writes. "" is a pending launch.
var recordedOutcomes = map[string]bool{
	"": true, "launched": true, "adopted": true, "failed": true, "abandoned": true, "expired-unsent": true,
}

// verifyLine checks one embedded binding as a stop would: the signature under
// the pinned key, the log, the daemon's instance and the unit derivation, with
// the record's own boot identity (a stop record from an earlier boot is still a
// record; the launcher checks the boot at the stop). It keeps the result.
func (c *Client) verifyLine(line []byte) (launchrec.Verified, error) {
	key := string(line)
	c.mu.Lock()
	v, ok := c.cache[key]
	c.mu.Unlock()
	if ok {
		return v, nil
	}
	r, err := launchrec.Decode(line)
	if err != nil {
		return launchrec.Verified{}, err
	}
	e := c.expect
	e.BootID = r.BootID
	v, err = launchrec.VerifyForStop(line, e)
	if err != nil {
		return launchrec.Verified{}, err
	}
	c.mu.Lock()
	c.cache[key] = v
	c.mu.Unlock()
	return v, nil
}

// reasonOf names the launchrec reason of err, or "invalid".
func reasonOf(err error) string {
	var le *launchrec.Error
	if errors.As(err, &le) {
		return string(le.Reason)
	}
	return "invalid"
}

// verifyLaunches verifies the registry's launches in order and returns the
// verified prefix, with the first failure.
func (c *Client) verifyLaunches(ls []RecordedLaunch) ([]entry, *ServeError) {
	out := make([]entry, 0, len(ls))
	for i, rl := range ls {
		n := i + 1
		v, err := c.verifyLine(rl.Line)
		if err != nil {
			return out, serveFail("launch %d of the registry: %s", n, reasonOf(err))
		}
		if !recordedOutcomes[rl.Outcome] {
			return out, serveFail("launch %d of the registry: outcome is not a word the registry writes", n)
		}
		if k := len(out); k > 0 {
			prev := out[k-1].v
			if v.Sequence != prev.Sequence+1 {
				return out, serveFail("launch %d of the registry: sequence is not the previous one's plus 1", n)
			}
			if v.PreviousHash != launchrec.ChainHash(prev.Line) {
				return out, serveFail("launch %d of the registry: previous_hash does not chain from the previous line", n)
			}
		}
		out = append(out, entry{v: v, outcome: rl.Outcome, reason: rl.Reason})
	}
	return out, nil
}

// ServeCheck is the serve check (N1 section 2.8): it replays the registry's
// launches against the pins, and needs no home, no witness, no launcher and no
// unit. It calls only Header, Launches and Inhibitions of the registry. Its
// failure, a [*ServeError] that matches [ErrServeCheck], is the only start-up
// refusal.
func (c *Client) ServeCheck(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	fail := func(e *ServeError) error {
		c.mu.Lock()
		c.serving, c.serveErr = false, e
		c.mu.Unlock()
		return e
	}
	hdr, err := c.cfg.Registry.Header()
	if err != nil {
		return fail(serveFail("the registry's header is unreadable"))
	}
	if m := headerMismatch(hdr, c.cfg); m != "" {
		return fail(serveFail("%s", m))
	}
	ls, err := c.cfg.Registry.Launches()
	if err != nil {
		return fail(serveFail("the registry's launches are unreadable"))
	}
	if _, err := c.cfg.Registry.Inhibitions(); err != nil {
		return fail(serveFail("the registry's inhibitions are unreadable"))
	}
	entries, serr := c.verifyLaunches(ls)
	if serr != nil {
		return fail(serr)
	}
	c.mu.Lock()
	c.entries = entries
	c.serving, c.serveErr = true, nil
	c.mu.Unlock()
	return nil
}

// loadEntries reads the registry and verifies what it holds. On a read error it
// returns the last verified view with the error. A launch that fails to verify
// after the serve check passed stops serving: the client keeps the failure as
// the reason every start is refused, until a serve check passes again, and
// returns the verified prefix with that [*ServeError]. Stops and the view may
// use the prefix; anything that writes or starts must refuse on the error.
func (c *Client) loadEntries() ([]entry, error) {
	ls, err := c.cfg.Registry.Launches()
	if err != nil {
		c.mu.Lock()
		cached := append([]entry(nil), c.entries...)
		c.mu.Unlock()
		return cached, err
	}
	entries, serr := c.verifyLaunches(ls)
	c.mu.Lock()
	defer c.mu.Unlock()
	if serr != nil {
		c.serving, c.serveErr = false, serr
		return entries, serr
	}
	c.entries = entries
	return entries, nil
}

// registryRefusal is the refusal of a start, a catch-up or a bind whose
// registry read failed: serve-check, naming the check that failed.
func registryRefusal(err error) *Error {
	var se *ServeError
	if errors.As(err, &se) {
		return fail(ReasonServeCheck, "the registry no longer verifies: %s", se.Detail)
	}
	return fail(ReasonServeCheck, "the registry's launches are unreadable")
}

// StopRecord returns the verified binding of the exact launch of a role, from
// the registry's verified launches only. It never dials, needs no snapshot and
// no fresh view, and works with the home down, the view stale, the registry
// ahead of the log or the key inhibited: a stop is authorized by the
// registry's record and, at the launcher, by VerifyForStop.
func (c *Client) StopRecord(key assignment.Key, role string, id assignment.LaunchID) (launchrec.Verified, error) {
	entries, _ := c.loadEntries()
	for i := len(entries) - 1; i >= 0; i-- {
		if sameLaunch(entries[i].v, key, role, id) {
			return cloneVerified(entries[i].v), nil
		}
	}
	return launchrec.Verified{}, ErrNoRecord
}

// Launch is one launch of the registry, as the view shows it.
type Launch struct {
	Key          assignment.Key
	Role         string
	LaunchID     assignment.LaunchID
	TupleDigest  string
	HolderUnit   string
	WorkloadUnit string
	// Outcome is "" while the launch is pending.
	Outcome string
}

// View is what the directory shows: the registry's launches and the last
// verified snapshot of the home.
type View struct {
	Launches []Launch
	// Snapshot is the last verified snapshot, nil if there is none.
	Snapshot *homegate.SnapshotBody
	// Stale is true with no verified snapshot, with a connection that ended
	// and with a witness view that is not fresh. Reason is then the launch
	// check's refusal.
	Stale  bool
	Reason string
}

// View returns the registry's verified launches and a copy of the last
// snapshot, which shares nothing with the snapshot starts are admitted
// against. It needs no home.
func (c *Client) View() View {
	entries, _ := c.loadEntries()
	v := View{Launches: make([]Launch, 0, len(entries))}
	for _, e := range entries {
		v.Launches = append(v.Launches, Launch{
			Key: e.v.Key, Role: e.v.Role, LaunchID: e.v.LaunchID, TupleDigest: e.v.TupleDigest,
			HolderUnit: e.v.HolderUnit, WorkloadUnit: e.v.WorkloadUnit, Outcome: e.outcome,
		})
	}
	now := c.cfg.Clock.BoottimeNS()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.snap != nil {
		v.Snapshot = cloneSnapshot(c.snap)
	}
	switch {
	case c.serveErr != nil:
		v.Stale, v.Reason = true, ReasonServeCheck
	case c.gate == nil:
		v.Stale, v.Reason = true, ReasonPinIncomplete
	case c.snap == nil:
		v.Stale, v.Reason = true, c.lastRefusalLocked()
	case c.conn == nil || ended(c.conn):
		v.Stale, v.Reason = true, ReasonUnreachable
	case c.witnessLocked(now) != nil:
		v.Stale, v.Reason = true, ReasonWitnessStale
	}
	return v
}

// cloneSnapshot returns a copy of s that shares no slice, map or byte with
// it: the snapshot is the admission cache, and a view's reader may write to
// what it gets.
func cloneSnapshot(s *homegate.SnapshotBody) *homegate.SnapshotBody {
	out := *s
	if s.Rows != nil {
		out.Rows = make([]homegate.SnapshotRow, len(s.Rows))
		for i, r := range s.Rows {
			r.Head, r.Holder = bytes.Clone(r.Head), bytes.Clone(r.Holder)
			out.Rows[i] = r
		}
	}
	if s.LatestLaunch != nil {
		out.LatestLaunch = make(map[string]homegate.Raw, len(s.LatestLaunch))
		for k, raw := range s.LatestLaunch {
			out.LatestLaunch[k] = bytes.Clone(raw)
		}
	}
	return &out
}

// lastRefusalLocked is the reason of the launch check's last refusal, for a
// view with no snapshot.
func (c *Client) lastRefusalLocked() string {
	if c.failed != nil {
		return c.failed.Reason
	}
	if c.ahead {
		return ReasonRegistryAhead
	}
	return ReasonRegistryBehind
}

// witnessLocked judges the witness view of the current snapshot against the
// clock: the receipt and session checks of the launch check, then the age. It
// is re-judged on every call, so a view that ages past the bound refuses with
// no new snapshot.
func (c *Client) witnessLocked(now uint64) *Error {
	if !c.viewOK {
		return fail(ReasonWitnessStale, "%s", c.viewWhy)
	}
	switch sent := c.viewSentNS; {
	case sent > now:
		return fail(ReasonWitnessStale, "the view was sent after now")
	case now-sent > uint64(c.cfg.FreshFor):
		return fail(ReasonWitnessStale, "the view is older than %s", c.cfg.FreshFor)
	}
	return nil
}
