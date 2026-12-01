package leadlifecycle

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"syscall"

	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// The managed stop (N2 5.4), for a managed registry (version 3). The registry's
// header version picks it; no flag does, and the scratch stop (stopOne) never
// runs on a managed registry.
//
// What it acts on is the dispatch index and nothing else: every open entry of
// the role (requested or observed) and both entries of its current launch,
// oldest launch first, a launch's workload before its holder. Each name is
// reached through the handle bound to that entry's own signed record, so a
// name that no entry holds cannot be addressed at all: an ataniq-m2- unit the
// index does not name, and every unit of a legacy name, gets no call. The stop
// never reads a unit's description, epoch, intent or ownership flag (they are
// display text of a managed unit), never asks the home or the witness, and
// never calls Admit.
//
// Per name, by stage:
//
//   - bound: never asked of the launcher; nothing is called.
//   - requested (nothing observed): the launcher is asked whether it consumed
//     the name. A name that was never consumed, or consumed and never sent, is
//     closed never-sent with no fence and no inspection; a name the launcher
//     closed as fenced, never-sent or refused is closed so too. A name that was
//     consumed and sent is fenced: not loaded, it is closed fenced (its go-file
//     is gone, so a request still on its way can never run it); loaded, the
//     launcher's fence has written the first observation, the entry is written
//     observed with that invocation and control group, and only then may a
//     signal follow. Any other answer fails closed.
//   - observed: the unit is inspected. Not loaded, the recorded invocation's
//     control group is asked for emptiness and the entry is written gone.
//     Loaded, it must be the name, with exactly that name, under the recorded
//     invocation; then SIGTERM, a wait of TermWait for emptiness, SIGKILL, and
//     the proof for the proof bound: not loaded, and the recorded invocation's
//     control group empty. Then gone.
//
// A loaded unit that is not the recorded one (another invocation, a name that
// is not alone, a refusal of the launcher as unbound or as an invocation that
// changed) gets no further signal; it is inspected once more, its entry stays
// open (so the launcher's refusal to start while a predecessor is open keeps
// working), and the role is shown unknown with the reason unbound-unit. A
// launcher that does not answer is retried on the poll interval up to the proof
// bound, then the role is unknown with the reason stop-unproven.
//
// The role is stopped only when every target is closed: the proof of an old
// launch's name never marks the role stopped on its own.

// codeUnbound is the reason of a role whose stop met a unit that is not shown
// to be the recorded one.
const codeUnbound = "unbound-unit"

// stopFailure is a name that the stop could not close.
type stopFailure struct {
	code string
	name string
	why  string
	err  error
}

// stopRun is one managed stop of one role.
type stopRun struct {
	c        *Controller
	role     leadrole.Role
	stopping bool
	failures []stopFailure
	// targets are the entries the stop acts on, in order; closed holds each
	// one this stop closed as it was written (an entry of an older launch
	// leaves the registry's memory once it is closed, so the proof is made
	// from these and not from a listing made afterwards).
	targets []leadregistry.DispatchEntry
	closed  map[string]leadregistry.DispatchEntry
}

// stopManaged is stopOne for a managed registry: the sequence of Stop for a
// role whose lock the caller holds.
func (c *Controller) stopManaged(ctx context.Context, role leadrole.Role) (leadregistry.Entry, error) {
	e, err := c.load(role)
	if err != nil {
		return e, err
	}
	if e.Desired != leadregistry.DesiredStopped {
		if e, err = c.reg.SetDesired(role, leadregistry.DesiredStopped); err != nil {
			return e, err
		}
	}
	var notes []string
	switch e.Shown.State {
	case leadregistry.StateStopped, leadregistry.StateEnded, leadregistry.StateDesired:
	default:
		if c.quiet != nil {
			if qerr := c.quiet.Stop(ctx, role, e.Epoch); qerr != nil {
				notes = append(notes, "quiesce failed")
			}
		}
	}
	targets, err := c.stopTargets(role)
	if err != nil {
		return e, err
	}
	if !anyOpen(targets) && restingState(e.Shown.State) {
		// Nothing of the role may be left, and the registry already shows it so.
		return e, nil
	}
	r := &stopRun{c: c, role: role, targets: targets, closed: map[string]leadregistry.DispatchEntry{}}
	for _, ent := range targets {
		if err := r.target(ctx, ent); err != nil {
			e, _ = c.reg.Get(role)
			return e, err
		}
	}
	return r.finish(ctx, notes)
}

func restingState(s leadregistry.State) bool {
	return s == leadregistry.StateStopped || s == leadregistry.StateEnded || s == leadregistry.StateDesired
}

func anyOpen(entries []leadregistry.DispatchEntry) bool {
	return slices.ContainsFunc(entries, leadregistry.DispatchEntry.Open)
}

// stopTargets lists what a stop of the role acts on: the dispatch index's open
// entries and both entries of the current launch, oldest launch first, each
// launch's workload before its holder.
func (c *Controller) stopTargets(role leadrole.Role) ([]leadregistry.DispatchEntry, error) {
	all, err := c.reg.Dispatches(role)
	if err != nil {
		return nil, fmt.Errorf("leadlifecycle: %w", err)
	}
	// The registry lists a launch's holder before its workload, in launch
	// order; a stable sort by purpose within a launch puts the workload first.
	out := slices.Clone(all)
	slices.SortStableFunc(out, func(a, b leadregistry.DispatchEntry) int {
		switch {
		case a.LaunchSeq != b.LaunchSeq:
			if a.LaunchSeq < b.LaunchSeq {
				return -1
			}
			return 1
		case a.Purpose == b.Purpose:
			return 0
		case a.Purpose == unitid.Workload:
			return -1
		}
		return 1
	})
	return out, nil
}

// coordinatorDone is CoordinatorStopped for a coordinator the stop of its lead
// goes through: for a managed registry the coordinator must also hold no open
// entry, since a coordinator shown stopped may still hold one of an older
// launch.
func (c *Controller) coordinatorDone(co leadregistry.Entry) (bool, error) {
	done, err := c.reg.CoordinatorStopped(co.Role, co.Epoch)
	if err != nil || !done || !c.managed {
		return done, err
	}
	open, err := c.reg.OpenDispatches()
	if err != nil {
		return false, err
	}
	return !slices.ContainsFunc(open, func(d leadregistry.DispatchEntry) bool { return d.Role == co.Role }), nil
}

// fail records a name that the stop could not close.
func (r *stopRun) fail(code, name, why string, err error) {
	r.failures = append(r.failures, stopFailure{code: code, name: name, why: why, err: sealed(err)})
}

// sealedError is an error of the launcher or the manager shown as fixed words
// and reachable by errors.Is only as the named kinds the stop classifies by
// (safeKinds). The error itself is not kept reachable: its text and its fields
// (an *os.PathError's Path, say) may carry what a held send held, and neither
// the error a stop returns nor the registry's reason may.
type sealedError struct{ kinds []error }

func (e *sealedError) Error() string { return words(e) }

// Unwrap is the safe kinds the sealed error was of, never the error itself.
func (e *sealedError) Unwrap() []error { return e.kinds }

// safeKinds are the sentinels of the launcher and the manager that a sealed
// error stays matchable as.
var safeKinds = []error{
	context.Canceled, context.DeadlineExceeded,
	leadunit.ErrUnavailable, leadunit.ErrUnbound, leadunit.ErrInvocationChanged,
	leadunit.ErrControlGroupMismatch, leadunit.ErrPartialSignal, leadunit.ErrNotLoaded,
	leadunit.ErrReplyLost, leadunit.ErrUnitExists, leadunit.ErrNoControlGroupID,
}

// sealed is err as a sealedError; nil stays nil.
func sealed(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := err.(*sealedError); ok {
		return err
	}
	var kinds []error
	for _, k := range safeKinds {
		if errors.Is(err, k) {
			kinds = append(kinds, k)
		}
	}
	return &sealedError{kinds: kinds}
}

// words is the fixed text for an error of the launcher or the manager: a name
// for the kind of failure, never the error's own text.
func words(err error) string {
	switch {
	case err == nil:
		return "no error"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "the call was cancelled"
	case errors.Is(err, leadunit.ErrUnavailable):
		return "the launcher is unavailable"
	case errors.Is(err, leadunit.ErrUnbound):
		return "the unit is not shown to be the recorded one"
	case errors.Is(err, leadunit.ErrInvocationChanged):
		return "the invocation changed"
	case errors.Is(err, leadunit.ErrControlGroupMismatch):
		return "the control group differs"
	case errors.Is(err, leadunit.ErrPartialSignal):
		return "a signal reached only part of the unit"
	case errors.Is(err, leadunit.ErrNotLoaded):
		return "the unit is not loaded"
	}
	return "the launcher failed"
}

// refused reports whether err is the launcher's or the handle's refusal of a
// unit that is not shown to be the recorded one.
func refused(err error) bool {
	return errors.Is(err, leadunit.ErrUnbound) || errors.Is(err, leadunit.ErrInvocationChanged) || errors.Is(err, leadunit.ErrControlGroupMismatch)
}

// target stops one entry. A failure to close it is recorded and the next
// entry goes on; only the context's error and the registry's end the stop.
func (r *stopRun) target(ctx context.Context, ent leadregistry.DispatchEntry) error {
	c := r.c
	switch ent.Stage {
	case leadregistry.StageRequested:
		var err error
		if ent, err = r.resolveRequested(ctx, ent); err != nil || ent.Stage != leadregistry.StageObserved {
			return err
		}
	case leadregistry.StageObserved:
	default:
		return nil
	}
	h, err := c.launch.Launch(ent.Binding)
	if err != nil {
		r.fail("stop-unproven", ent.Name, "the launch record cannot be bound: "+words(err), err)
		return nil
	}
	return r.stopObserved(ctx, h, ent)
}

// retry calls f until it does not answer unavailable, waiting the poll interval
// between calls on the injected clock, up to the proof bound. The last answer is
// returned, so an unavailable launcher that lasts is the error of the call.
func retry[T any](ctx context.Context, c *Controller, f func(context.Context) (T, error)) (T, error) {
	deadline := c.clock.Now().Add(c.bound)
	for {
		v, err := f(ctx)
		if err == nil || !errors.Is(err, leadunit.ErrUnavailable) {
			return v, err
		}
		if cerr := ctx.Err(); cerr != nil {
			return v, cerr
		}
		left := deadline.Sub(c.clock.Now())
		if left <= 0 {
			return v, err
		}
		if serr := c.clock.Sleep(ctx, min(c.poll, left)); serr != nil {
			return v, serr
		}
	}
}

// resolveRequested closes or advances an entry the daemon holds as requested:
// nothing of it is observed. It returns the entry as it is afterwards.
func (r *stopRun) resolveRequested(ctx context.Context, ent leadregistry.DispatchEntry) (leadregistry.DispatchEntry, error) {
	c := r.c
	type answer struct {
		consumed, sent bool
		closed         string
	}
	a, err := retry(ctx, c, func(ctx context.Context) (answer, error) {
		consumed, sent, closed, err := c.launch.Consumed(ctx, ent.Name)
		return answer{consumed, sent, closed}, err
	})
	if err != nil {
		if ctx.Err() != nil {
			return ent, sealed(err)
		}
		r.fail("stop-unproven", ent.Name, "the launcher was not asked: "+words(err), err)
		return ent, nil
	}
	if a.closed == "never-sent" && a.sent {
		// The launcher's ledger refuses this record: a reply that says it
		// proves nothing, and the name is not closed here.
		r.fail("stop-unproven", ent.Name, "the launcher's record of the name is sent and closed never-sent", nil)
		return ent, nil
	}
	if a.closed != "" {
		stage, ok := map[string]leadregistry.DispatchStage{
			"fenced": leadregistry.StageFenced, "never-sent": leadregistry.StageNeverSent, "refused": leadregistry.StageRefused,
		}[a.closed]
		if !ok {
			// A name the launcher closed as gone or boot-ended while the
			// daemon holds it requested is not one the daemon observed: it is
			// not closed here.
			r.fail("stop-unproven", ent.Name, fmt.Sprintf("the launcher closed the name as %q while the registry holds it requested", a.closed), nil)
			return ent, nil
		}
		return r.record(ent, leadregistry.DispatchChange{Stage: stage})
	}
	if !a.consumed || !a.sent {
		return r.record(ent, leadregistry.DispatchChange{Stage: leadregistry.StageNeverSent})
	}
	h, err := c.launch.Launch(ent.Binding)
	if err != nil {
		r.fail("stop-unproven", ent.Name, "the launch record cannot be bound: "+words(err), err)
		return ent, nil
	}
	st, err := retry(ctx, c, func(ctx context.Context) (leadunit.State, error) { return h.Fence(ctx, ent.Name) })
	switch {
	case err != nil && ctx.Err() != nil:
		return ent, sealed(err)
	case err != nil && refused(err):
		r.refuse(ctx, h, ent, "the fence was refused", err)
		return ent, nil
	case err != nil:
		r.fail("stop-unproven", ent.Name, "the fence failed: "+words(err), err)
		return ent, nil
	case !st.Loaded:
		return r.record(ent, leadregistry.DispatchChange{Stage: leadregistry.StageFenced})
	}
	if err := checkLoaded(st, ent, false); err != nil {
		r.refuse(ctx, h, ent, "the fenced unit is not the launch's", err)
		return ent, nil
	}
	if st.InvocationID == "" || (st.ControlGroup == "" && st.ControlGroupID == "") {
		r.fail("stop-unproven", ent.Name, "the fenced unit shows no invocation or control group to record", nil)
		return ent, nil
	}
	return r.record(ent, leadregistry.DispatchChange{
		Stage: leadregistry.StageObserved, InvocationID: st.InvocationID, ControlGroupPath: st.ControlGroup, ControlGroupID: st.ControlGroupID,
	})
}

// record writes one move of the entry. The registry's refusal ends the stop.
func (r *stopRun) record(ent leadregistry.DispatchEntry, ch leadregistry.DispatchChange) (leadregistry.DispatchEntry, error) {
	moved, err := r.c.reg.RecordDispatch(r.role, ent.Launch, ent.Purpose, ch)
	if err != nil {
		return ent, fmt.Errorf("leadlifecycle: stop %s: %w", r.role, err)
	}
	if !moved.Open() {
		r.closed[moved.Name] = moved
	}
	return moved, nil
}

// checkLoaded checks that an inspection of a loaded unit is of the entry's name
// and of nothing else; with recorded set it is also of the entry's recorded
// invocation. It reads no description.
func checkLoaded(st leadunit.State, ent leadregistry.DispatchEntry, recorded bool) error {
	switch {
	case st.Unit != ent.Name:
		return fmt.Errorf("%w: the inspection is of %q, not of %q", leadunit.ErrUnbound, st.Unit, ent.Name)
	case len(st.Names) != 1 || st.Names[0] != ent.Name:
		return fmt.Errorf("%w: the unit's names %q are not exactly %q", leadunit.ErrUnbound, st.Names, ent.Name)
	}
	if recorded {
		switch {
		case st.InvocationID != ent.InvocationID:
			return fmt.Errorf("%w: invocation %q is not the recorded %q", leadunit.ErrInvocationChanged, st.InvocationID, ent.InvocationID)
		case st.ControlGroupID != "" && ent.ControlGroupID != "" && st.ControlGroupID != ent.ControlGroupID:
			return fmt.Errorf("%w: the control group is not the recorded one", leadunit.ErrInvocationChanged)
		}
	}
	return nil
}

// recordedState is the manager state that names the invocation the entry
// recorded: what a signal and an emptiness question are asked with.
func recordedState(ent leadregistry.DispatchEntry) leadunit.State {
	return stateOf(ent.Name, leadregistry.UnitEvidence{
		InvocationID: ent.InvocationID, ControlGroupPath: ent.ControlGroupPath,
		ControlGroupID: ent.ControlGroupID, BootID: ent.BootID,
	})
}

// refuse is what a unit that is not shown to be the recorded one gets: no
// further signal, one more inspection to see what is there now, and the entry
// stays open. The role ends unknown with the reason unbound-unit.
func (r *stopRun) refuse(ctx context.Context, h LaunchUnits, ent leadregistry.DispatchEntry, what string, err error) {
	h.Inspect(ctx, ent.Name) //nolint:errcheck // looked at once more; the refusal stands whatever it shows
	r.fail(codeUnbound, ent.Name, what+": "+words(err), err)
}

// stopObserved stops the unit of an observed entry.
func (r *stopRun) stopObserved(ctx context.Context, h LaunchUnits, ent leadregistry.DispatchEntry) error {
	c := r.c
	st, err := retry(ctx, c, func(ctx context.Context) (leadunit.State, error) { return h.Inspect(ctx, ent.Name) })
	switch {
	case err != nil && ctx.Err() != nil:
		return sealed(err)
	case err != nil && refused(err):
		r.refuse(ctx, h, ent, "the inspection was refused", err)
		return nil
	case err != nil:
		r.fail("stop-unproven", ent.Name, "the unit could not be inspected: "+words(err), err)
		return nil
	}
	rec := recordedState(ent)
	if !st.Loaded {
		return r.proveGoneEntry(ctx, h, ent, rec)
	}
	if err := checkLoaded(st, ent, true); err != nil {
		r.refuse(ctx, h, ent, "a loaded unit is not the recorded one", err)
		return nil
	}
	if err := r.markStopping(); err != nil {
		return err
	}
	return r.terminate(ctx, h, ent, rec)
}

// proveGoneEntry closes an observed entry whose unit is not loaded: the
// recorded invocation's control group must be proven empty, polled up to the
// proof bound.
func (r *stopRun) proveGoneEntry(ctx context.Context, h LaunchUnits, ent leadregistry.DispatchEntry, rec leadunit.State) error {
	var last error
	ok, why, err := r.c.pollUntil(ctx, func(ctx context.Context) (bool, string) {
		empty, err := h.Empty(ctx, rec)
		switch {
		case err != nil:
			last = err
			return false, "the control group could not be proven empty: " + words(err)
		case !empty:
			return false, "the control group of invocation " + ent.InvocationID + " is not proven empty"
		}
		return true, ""
	})
	if err != nil {
		return err
	}
	if !ok {
		r.fail("stop-unproven", ent.Name, orNoReason(why), last)
		return nil
	}
	_, err = r.record(ent, leadregistry.DispatchChange{Stage: leadregistry.StageGone, InvocationID: ent.InvocationID})
	return err
}

// markStopping shows the role stopping before the first signal; an unknown
// role stays unknown, which the registry's table requires.
func (r *stopRun) markStopping() error {
	if r.stopping {
		return nil
	}
	r.stopping = true
	e, err := r.c.reg.Get(r.role)
	if err != nil {
		return err
	}
	if e.Shown.State == leadregistry.StateStopping || e.Shown.State == leadregistry.StateUnknown {
		return nil
	}
	_, err = r.c.reg.SetState(r.role, leadregistry.StateChange{
		Epoch: e.Epoch, Expected: leadregistry.NoExpectation(), State: leadregistry.StateStopping, Evidence: leadregistry.EvidenceObservation,
		Reason: leadregistry.Reason{Code: "stop-requested"},
	})
	return err
}

// terminate signals the recorded invocation of a loaded unit that matches and
// waits for the proof, then writes gone. Every signal names the recorded state:
// a signal never carries an invocation the entry did not record.
func (r *stopRun) terminate(ctx context.Context, h LaunchUnits, ent leadregistry.DispatchEntry, rec leadunit.State) error {
	c := r.c
	killAt := c.clock.Now().Add(TermWait)
	var last error
	termSent, emptied := false, false
	for !emptied && c.clock.Now().Before(killAt) {
		if !termSent {
			err := h.Signal(ctx, rec, syscall.SIGTERM)
			switch {
			case err == nil, errors.Is(err, leadunit.ErrNotLoaded):
				termSent = true
			case errors.Is(err, leadunit.ErrPartialSignal):
				termSent = true
				last = err
			case ctx.Err() != nil:
				return sealed(err)
			case refused(err):
				r.refuse(ctx, h, ent, "the signal was refused", err)
				return nil
			default:
				last = err
			}
		}
		empty, err := h.Empty(ctx, rec)
		switch {
		case err == nil && empty:
			emptied = true
			continue
		case err != nil && ctx.Err() != nil:
			return sealed(err)
		case err != nil && refused(err):
			r.refuse(ctx, h, ent, "the emptiness question was refused", err)
			return nil
		case err != nil:
			last = err
		}
		left := killAt.Sub(c.clock.Now())
		if err := c.clock.Sleep(ctx, min(c.poll, left)); err != nil {
			return err
		}
	}

	killSent := emptied
	var refusedErr error
	ok, why, err := c.pollUntil(ctx, func(ctx context.Context) (bool, string) {
		if !killSent {
			err := h.Signal(ctx, rec, syscall.SIGKILL)
			switch {
			case err == nil, errors.Is(err, leadunit.ErrNotLoaded):
				killSent = true
			case refused(err):
				refusedErr = err
				return true, ""
			default:
				last = err
			}
		}
		cur, err := h.Inspect(ctx, ent.Name)
		switch {
		case err != nil && refused(err):
			refusedErr = err
			return true, ""
		case err != nil:
			last = err
			return false, "the unit could not be inspected: " + words(err)
		case cur.Loaded:
			if cerr := checkLoaded(cur, ent, true); cerr != nil {
				refusedErr = cerr
				return true, ""
			}
			return false, "the unit still holds the stopped invocation " + ent.InvocationID
		}
		empty, err := h.Empty(ctx, rec)
		switch {
		case err != nil && refused(err):
			refusedErr = err
			return true, ""
		case err != nil:
			last = err
			return false, "the control group could not be proven empty: " + words(err)
		case !empty:
			return false, "the control group of invocation " + ent.InvocationID + " is not proven empty"
		}
		return true, ""
	})
	if err != nil {
		return err
	}
	if refusedErr != nil {
		r.refuse(ctx, h, ent, "the unit is not the recorded one after the signals", refusedErr)
		return nil
	}
	if !ok {
		why = orNoReason(why)
		if last != nil {
			why += "; last launcher error: " + words(last)
		}
		r.fail("stop-unproven", ent.Name, why, last)
		return nil
	}
	_, err = r.record(ent, leadregistry.DispatchChange{Stage: leadregistry.StageGone, InvocationID: ent.InvocationID})
	return err
}

// finish settles the current launch's intent as far as the index lets it and
// shows the role: stopped when every target is closed, unknown otherwise.
func (r *stopRun) finish(ctx context.Context, notes []string) (leadregistry.Entry, error) {
	c := r.c
	e, err := c.reg.Get(r.role)
	if err != nil {
		return e, err
	}
	entries, err := c.reg.Dispatches(r.role)
	if err != nil {
		return e, fmt.Errorf("leadlifecycle: %w", err)
	}
	if e, err = c.settleIntent(e, entries); err != nil {
		return e, err
	}
	if len(r.failures) == 0 && !anyOpen(entries) {
		if e.Shown.State == leadregistry.StateStopped || e.Shown.State == leadregistry.StateEnded {
			return e, nil
		}
		return c.proven(e, notes, "stopped", r.proof(entries))
	}
	code := "stop-unproven"
	var causes []error
	var texts []string
	for _, f := range r.failures {
		if f.code == codeUnbound {
			code = codeUnbound
		}
		texts = append(texts, f.name+": "+f.why)
		if f.err != nil {
			causes = append(causes, f.err)
		}
	}
	for _, ent := range entries {
		if ent.Open() && !slices.ContainsFunc(r.failures, func(f stopFailure) bool { return f.name == ent.Name }) {
			texts = append(texts, ent.Name+": still open ("+string(ent.Stage)+")")
		}
	}
	why := strings.Join(texts, "; ")
	out := fmt.Errorf("%w: %s", ErrStopUnproven, why)
	if len(causes) > 0 {
		out = fmt.Errorf("%w: %s: %w", ErrStopUnproven, why, errors.Join(causes...))
	}
	detail := why
	for _, n := range notes {
		detail += "; " + n
	}
	e, serr := c.setUnknown(e, code, detail)
	if serr != nil {
		return e, errors.Join(out, serr)
	}
	return e, out
}

// settleIntent resolves the pending intent of the current launch from its
// holder's entry: adopted with the observed identity when the holder was
// observed, abandoned when the holder closed without a unit (with the reason
// never-sent when it was never asked of the launcher or the launcher never sent
// it), and left pending while the holder is still requested with nothing
// observed. The role is not stopped until it is resolved: the registry refuses
// stopped while an intent is pending.
func (c *Controller) settleIntent(e leadregistry.Entry, entries []leadregistry.DispatchEntry) (leadregistry.Entry, error) {
	in := e.Intent
	if in == nil || in.Outcome != leadregistry.OutcomePending {
		return e, nil
	}
	i := slices.IndexFunc(entries, func(d leadregistry.DispatchEntry) bool {
		return d.Launch.Epoch == in.Epoch && d.Launch.Intent == in.ID && d.Purpose == unitid.Holder
	})
	if i < 0 {
		return e, nil
	}
	h := entries[i]
	var (
		outcome leadregistry.Outcome
		ev      leadregistry.UnitEvidence
		opts    leadregistry.OutcomeOptions
	)
	switch {
	case h.InvocationID != "":
		outcome = leadregistry.OutcomeAdopted
		ev = leadregistry.UnitEvidence{
			InvocationID: h.InvocationID, ControlGroupPath: h.ControlGroupPath, ControlGroupID: h.ControlGroupID, BootID: h.BootID,
		}
	case h.Stage == leadregistry.StageBound || h.Stage == leadregistry.StageNeverSent:
		outcome, opts.Reason = leadregistry.OutcomeAbandoned, leadregistry.OutcomeReasonNeverSent
	case !h.Open():
		outcome = leadregistry.OutcomeAbandoned
	default:
		return e, nil
	}
	next, err := c.reg.RecordOutcomeWith(e.Role, in.ID, in.Epoch, outcome, ev, opts)
	if err != nil {
		return e, fmt.Errorf("leadlifecycle: stop %s: %w", e.Role, err)
	}
	return next, nil
}

// proof is the proof text of a role whose targets are all closed: each name
// with how it was closed and, where there was one, the invocation. now is the
// registry's listing after the stop; an entry this stop closed is taken as it
// was written.
func (r *stopRun) proof(now []leadregistry.DispatchEntry) string {
	if len(r.targets) == 0 {
		return "managed stop: the role holds no unit of the dispatch index"
	}
	parts := make([]string, 0, len(r.targets))
	for _, t := range r.targets {
		d := t
		if c, ok := r.closed[t.Name]; ok {
			d = c
		} else if i := slices.IndexFunc(now, func(n leadregistry.DispatchEntry) bool { return n.Name == t.Name }); i >= 0 {
			d = now[i]
		}
		var how string
		switch d.Stage {
		case leadregistry.StageGone:
			how = fmt.Sprintf("invocation %s gone, its control group proven empty", d.InvocationID)
		case leadregistry.StageFenced:
			how = "fenced, nothing loaded and its go-file gone, so it can never run"
		case leadregistry.StageNeverSent:
			how = "never sent"
		case leadregistry.StageRefused:
			how = "refused by the launcher before it was consumed"
		case leadregistry.StageBound:
			how = "never asked of the launcher"
		case leadregistry.StageBootEnded:
			how = "ended with its boot"
		default:
			how = string(d.Stage)
		}
		parts = append(parts, fmt.Sprintf("%s (epoch %d %s) %s", d.Name, d.Launch.Epoch, d.Purpose, how))
	}
	return "managed stop: " + strings.Join(parts, "; ")
}
