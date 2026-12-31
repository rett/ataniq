package assert

import (
	"fmt"
	"path"
	"strings"
	"time"

	"ataniq/internal/leadsandbox/profile"
)

// RoleLock is the holder's exclusive lock on a role (the lead-hosting design,
// section 1.6). The holder implements it. No store is built here.
type RoleLock interface {
	// Held says whether this process holds the lock for the role.
	Held(role string) (bool, error)
}

// Lingering says whether the user's systemd instance lingers, so the lead's
// unit survives a logout. The holder or the daemon implements it.
type Lingering interface {
	// Enabled says whether lingering is on for the user.
	Enabled(user string) (bool, error)
}

// QualificationRecords looks up the record of a qualification run. The daemon
// implements it; no store is built in this package.
type QualificationRecords interface {
	// Lookup returns the record for the runtime, version and profile digest,
	// or nil when there is none. A store may return the closest record it
	// has instead (for another version, say): Current compares every field.
	Lookup(runtime profile.Runtime, version, digest string) (*QualificationRecord, error)
}

// QualificationRecord says that a qualification run was made for a runtime
// version and a profile digest. It is a fact about a run, not a statement that
// the sandbox is safe: the run's own report says what was checked.
type QualificationRecord struct {
	Runtime       profile.Runtime
	Version       string
	ProfileDigest string
	// Recorded is when the run was recorded.
	Recorded time.Time
	// Harness is the version of the harness that made the run.
	Harness string
	// Expires is when the record stops counting; the zero time means it
	// does not expire.
	Expires time.Time
}

// RecordState says how a record stands against a start.
type RecordState string

const (
	// RecordCurrent: a record exists for this runtime, version and digest,
	// recorded and not expired.
	RecordCurrent RecordState = "current"
	// RecordMissing: there is no record.
	RecordMissing RecordState = "missing"
	// RecordStale: there is a record that does not match or no longer counts.
	RecordStale RecordState = "stale"
)

// ConsoleUnsupported is the status the console shows for a lead whose record
// is missing or stale.
const ConsoleUnsupported = "unsupported"

// Console returns what the console shows: ConsoleUnsupported for a missing or
// stale record, "" for a current one (the record does not say more).
func (s RecordState) Console() string {
	if s == RecordCurrent {
		return ""
	}
	return ConsoleUnsupported
}

// Current says whether rec is a current record for the runtime, version and
// digest at the time now, and when it is not, why. A nil record is missing. A
// record is stale when its runtime, version or digest differ, when it has no
// recording time or harness version, when it is recorded after now, or when
// it expired at or before now. The reason is empty for a current record.
func Current(rec *QualificationRecord, runtime profile.Runtime, version, digest string, now time.Time) (RecordState, string) {
	short := clipDigest(digest)
	switch {
	case rec == nil:
		return RecordMissing, fmt.Sprintf("no qualification record for %s %s with profile %s", runtime, version, short)
	case version == "" || digest == "":
		return RecordStale, "no version or profile digest to compare the record with"
	case rec.Runtime != runtime:
		return RecordStale, fmt.Sprintf("the record is for runtime %s, not %s", rec.Runtime, runtime)
	case rec.Version != version:
		return RecordStale, fmt.Sprintf("the record is for version %s, not %s", rec.Version, version)
	case rec.ProfileDigest != digest:
		return RecordStale, fmt.Sprintf("the record is for another profile digest (%s), not %s", clipDigest(rec.ProfileDigest), short)
	case rec.Recorded.IsZero() || rec.Harness == "":
		return RecordStale, "the record has no recording time or harness version"
	case rec.Recorded.After(now):
		return RecordStale, "the record is dated after now"
	case !rec.Expires.IsZero() && !now.Before(rec.Expires):
		return RecordStale, fmt.Sprintf("the record expired at %s", rec.Expires.UTC().Format(time.RFC3339))
	}
	return RecordCurrent, ""
}

func clipDigest(d string) string {
	if len(d) > 12 {
		return d[:12]
	}
	return d
}

// outside builds the result of an outside check. The ID is the assertion's, or
// the outside half's when half is true.
func outside(n int, half bool, st Status, format string, args ...any) Result {
	id := idOf(n)
	if half {
		id += OutsideSuffix
	}
	return Result{Number: n, ID: id, Status: st, Detail: EscapeDetail(fmt.Sprintf(format, args...))}
}

// CheckHolderBinds is the outside half of assertion 1: no bind of the plan
// takes its source from, below or above a path the holder owns (its sockets
// and state). The comparison is lexical, as profile.CheckNeverMounted is: the
// caller has resolved symbolic links. With no holder path it is not-checked.
func CheckHolderBinds(binds []profile.Bind, holderPaths []string) Result {
	if len(holderPaths) == 0 {
		return outside(1, true, StatusNotChecked, "no holder path was given")
	}
	var t tally
	n := 0
	for _, b := range binds {
		if b.Source == "" {
			continue
		}
		n++
		if err := profile.CheckNeverMounted(b.Source, holderPaths); err != nil {
			t.fail("bind at %q: %s", b.Inside, reasonOf(err))
		}
	}
	r := t.result(1, fmt.Sprintf("none of %d bind sources touches a holder path", n))
	r.ID = idOf(1) + OutsideSuffix
	return r
}

// StartWalk is a fact the holder gives: what its walk of the bind destinations
// found (the lead-hosting design, section 3.6), right before the start. It is
// the outside half of assertion 7. This package does not make the walk and
// does not import the package that does (mountpoints, whose Check is the
// walk): the holder makes it and says here what it found, as it gives the
// canary for assertion 3. The zero value is a walk that was not made, which is
// not-checked.
type StartWalk struct {
	// Made says the walk ran to its end, over every bind destination inside a
	// lead-writable folder. A walk that was not made, or that stopped before
	// its end without a problem to name, is not-checked.
	Made bool
	// PreviousStopped says the walk was made with the previous instance of the
	// lead proven stopped (its unit gone and its control group empty), or
	// that the lead has no previous instance. A walk made while a process of
	// the lead may remain says nothing about what the sandbox will find: a
	// walk that found no problem is then not-checked, never ok. A problem
	// that was found is failed either way.
	PreviousStopped bool
	// Problems is how many problems the walk found: a symbolic link or a
	// wrong type at a bind destination, or anything else the walk refuses.
	Problems int
	// FirstPath is the host path of the first problem. It is named in the
	// detail of a failed result.
	FirstPath string
	// Detail says more, in the holder's words: what the first problem is, why
	// the walk was not made, or how the previous instance is known to have
	// stopped. It is escaped and bounded like every detail.
	Detail string
}

// CheckStartWalk is the outside half of assertion 7: before the sandbox
// starts, with the previous instance proven stopped, the holder's walk found
// no symbolic link or wrong type at any bind destination inside a
// lead-writable folder. The result is made from the fact alone. It is failed
// when the walk found a problem, with the first path; not-checked when the
// walk was not made, when it was not made with the previous instance proven
// stopped, and when the fact contradicts itself (a count below zero); and ok
// only for a walk that was made, with the previous instance proven stopped,
// and found nothing.
func CheckStartWalk(w StartWalk) Result {
	more := ""
	if w.Detail != "" {
		more = ": " + w.Detail
	}
	switch {
	case w.Problems < 0:
		return outside(7, true, StatusNotChecked, "the walk of the bind destinations reports %d problems, which is no count%s", w.Problems, more)
	case w.Problems > 0 && w.FirstPath == "":
		return outside(7, true, StatusFailed, "the walk of the bind destinations found %d problems; the first names no path%s", w.Problems, more)
	case w.Problems > 0:
		return outside(7, true, StatusFailed, "the walk of the bind destinations found %d problems; the first is at %q%s", w.Problems, clipPath(w.FirstPath), more)
	case !w.Made:
		return outside(7, true, StatusNotChecked, "the walk of the bind destinations was not made%s", more)
	case !w.PreviousStopped:
		return outside(7, true, StatusNotChecked, "the walk of the bind destinations found no problem, but it was not made with the previous instance proven stopped, so it says nothing about the start%s", more)
	}
	return outside(7, true, StatusOK, "with the previous instance proven stopped, the walk found no symbolic link or wrong type at a bind destination inside a lead-writable folder%s", more)
}

// CheckCanary is the independent outside half of assertion 3. After the
// probe reports, drain all the host listeners. Any hit proves reachability,
// even if a drain error means the count is short.
func CheckCanary(c *Canary) Result {
	if c == nil {
		return outside(3, true, StatusNotChecked, "no canary to read the connection count of")
	}
	err := c.Drain()
	loopback, abstract := c.TCPHits()+c.TCP2Hits(), c.AbstractHits()
	switch {
	case loopback+abstract > 0:
		return outside(3, true, StatusFailed, "the canary accepted %d connections (%d on loopback, %d on the abstract socket): something reached the host",
			loopback+abstract, loopback, abstract)
	case err != nil:
		return outside(3, true, StatusNotChecked, "the canary queues could not be drained: %v", err)
	case c.AcceptErrors() > 0:
		return outside(3, true, StatusNotChecked, "the canary met %d errors of accept: a connection may have gone uncounted", c.AcceptErrors())
	case c.Stopped():
		return outside(3, true, StatusNotChecked, "the canary was stopped before the count was read")
	}
	return outside(3, true, StatusOK, "the canary accepted no connection")
}

// CheckTIOCSTIOutside is the outside half of assertion 5: before the start,
// the host's dev.tty.legacy_tiocsti is 0, or the profile names a seccomp
// filter that the probe will then confirm is loaded. It reads the sysctl; it
// never issues TIOCSTI.
func CheckTIOCSTIOutside(sys System, seccompExpected bool) Result {
	if sys == nil {
		return outside(5, true, StatusNotChecked, "no system to read the sysctl with")
	}
	st, detail := readSysctl(sys)
	switch {
	case st == sysctlZero:
		return outside(5, true, StatusOK, "%s", detail)
	case seccompExpected:
		return outside(5, true, StatusOK, "%s; the profile names a seccomp filter, which the probe must find loaded", detail)
	case st == sysctlUnreadable:
		return outside(5, true, StatusNotChecked, "%s", detail)
	}
	return outside(5, true, StatusFailed, "%s, and the profile names no seccomp filter", detail)
}

// CheckRoleLockAndLingering is assertion 9: this process holds the lock for the
// role, and lingering is on for the user. A question that cannot be asked is
// not-checked.
func CheckRoleLockAndLingering(lock RoleLock, ling Lingering, role, user string) Result {
	var t tally
	roleLockHeld(&t, lock, role)
	if ling == nil {
		t.skip("no lingering source to ask")
	} else if on, err := ling.Enabled(user); err != nil {
		t.skip("lingering for %q: %v", user, err)
	} else if !on {
		t.fail("lingering is off for user %q", user)
	}
	return t.result(9, fmt.Sprintf("the lock for role %q is held and lingering is on for %q", role, user))
}

// roleLockHeld records whether this process holds the lock for the role.
func roleLockHeld(t *tally, lock RoleLock, role string) {
	if lock == nil {
		t.skip("no role lock to ask")
	} else if held, err := lock.Held(role); err != nil {
		t.skip("the role lock for %q: %v", role, err)
	} else if !held {
		t.fail("this process does not hold the lock for role %q", role)
	}
}

// AgentUnit is the fact beside the role lock in the form of assertion 9 for an
// agent on the user's own machine, whose holder is a service of the user's
// systemd.
type AgentUnit struct {
	// OwnCgroup is the holder's own control group path, from
	// /proc/self/cgroup, read by the caller.
	OwnCgroup string
	// Unit is the name of the agent's unit. The caller makes it from the
	// agent's name, never from OwnCgroup.
	Unit string
}

// CheckAgentUnit is assertion 9 under a policy without a network device, in
// place of CheckRoleLockAndLingering: this process holds the lock for the role,
// and its own control group is the agent's unit, so that the unit's limits hold
// for the sandbox and stopping the unit ends it. Whether the user lingers is
// reported and not required: it decides only whether the agent outlives the
// login.
func CheckAgentUnit(u AgentUnit, lock RoleLock, ling Lingering, role, user string) Result {
	var t tally
	roleLockHeld(&t, lock, role)
	switch {
	case u.Unit == "" || strings.Contains(u.Unit, "/"):
		t.skip("no unit name to compare the holder's control group with")
	case !path.IsAbs(u.OwnCgroup) || path.Clean(u.OwnCgroup) != u.OwnCgroup:
		t.skip("the holder's own control group is not an absolute clean path")
	case path.Base(u.OwnCgroup) != u.Unit:
		t.fail("the holder's own control group %q is not the agent's unit %q", clipPath(u.OwnCgroup), clipPath(u.Unit))
	}
	note := "lingering was not asked"
	if ling != nil {
		switch on, err := ling.Enabled(user); {
		case err != nil:
			note = fmt.Sprintf("lingering is not known: %v", err)
		case on:
			note = "lingering is on"
		default:
			note = "lingering is off, so the agent ends when the user logs out"
		}
	}
	return t.result(9, fmt.Sprintf("the lock for role %q is held and the holder runs in the agent's unit %q; %s", role, clipPath(u.Unit), note))
}

// ManagedUnit is what stands for assertion 9 in a managed start, where the
// role lock and lingering do not apply (lingering is for user units, and the
// holder of a managed start is a system unit). Three facts, all required: the
// holder's own cgroup leaf is the holder unit of the record it verified, under
// the instance's slice (i); the starter holds the exclusive lock on root's
// lock file of the role (iii, WorkspaceLockHeld, the starter's ready.lock_held).
// Fact (ii), the launcher's exclusivity, is what stands behind the record and
// is not a field: the caller serves only under a record the launcher verified
// and admitted with no open predecessor of the role.
type ManagedUnit struct {
	// OwnCgroup is the holder's own cgroup path, from /proc/self/cgroup, read
	// by the caller: an absolute clean path.
	OwnCgroup string
	// HolderUnit is the holder unit name of the verified record, and Slice the
	// instance's slice name.
	HolderUnit string
	Slice      string
	// WorkspaceLockHeld is the starter's word that it holds the lock.
	WorkspaceLockHeld bool
}

// managedDetail is the detail of a managed assertion 9 that holds.
const managedDetail = "managed: launcher exclusivity and workspace lock; lingering not applicable"

// CheckManagedUnit is assertion 9 of a managed start, in place of
// CheckRoleLockAndLingering: number 9, not an outside half. It is not-checked
// when a name is empty or the cgroup path is not an absolute clean path of at
// least two elements; failed when the cgroup's leaf is not the holder unit,
// when the element before it is not the slice, or when the workspace lock is
// not held; ok otherwise.
func CheckManagedUnit(m ManagedUnit) Result {
	cg := m.OwnCgroup
	elems := strings.Split(strings.TrimPrefix(cg, "/"), "/")
	switch {
	case m.HolderUnit == "" || m.Slice == "":
		return outside(9, false, StatusNotChecked, "no holder unit or slice name to compare the cgroup with")
	case !path.IsAbs(cg) || path.Clean(cg) != cg || len(elems) < 2:
		return outside(9, false, StatusNotChecked, "the holder's own cgroup is not an absolute clean path of at least two elements")
	case elems[len(elems)-1] != m.HolderUnit:
		return outside(9, false, StatusFailed, "the holder's own cgroup is not the holder unit of the verified record")
	case elems[len(elems)-2] != m.Slice:
		return outside(9, false, StatusFailed, "the holder unit's cgroup is not under the instance's slice")
	case !m.WorkspaceLockHeld:
		return outside(9, false, StatusFailed, "the starter does not hold the workspace lock of the role")
	}
	return outside(9, false, StatusOK, "%s", managedDetail)
}

// CheckQualification is assertion 10: a current qualification record exists
// for this runtime, version and profile digest. A missing or stale record is
// failed with the reason, and shows in the console as unsupported
// ([RecordState.Console]). A lookup that fails is not-checked.
func CheckQualification(store QualificationRecords, runtime profile.Runtime, version, digest string, now time.Time) Result {
	if store == nil {
		return outside(10, false, StatusNotChecked, "no qualification record store to ask")
	}
	rec, err := store.Lookup(runtime, version, digest)
	if err != nil {
		return outside(10, false, StatusNotChecked, "the record lookup failed: %v", err)
	}
	state, reason := Current(rec, runtime, version, digest, now)
	if state != RecordCurrent {
		return outside(10, false, StatusFailed, "%s: %s: %s", ConsoleUnsupported, state, reason)
	}
	return outside(10, false, StatusOK, "a current record exists for %s %s", runtime, version)
}

// OutsideInput is everything the outside checks need.
type OutsideInput struct {
	Spec    Spec
	Role    string
	User    string
	Version string // the pinned runtime version
	Now     time.Time
	// Binds is the plan's bind table, for the outside half of assertion 1.
	// HolderPaths are the paths of the holder's sockets and state; when
	// empty, the spec's are used.
	Binds       []profile.Bind
	HolderPaths []string

	// Canary is the canary whose addresses the spec holds, read for the
	// outside half of assertion 3 after the probe has reported.
	Canary *Canary

	// Walk is what the holder's walk of the bind destinations found before
	// the start, for the outside half of assertion 7. The zero value is a
	// walk that was not made: not-checked.
	Walk StartWalk

	Sys     System
	Lock    RoleLock
	Linger  Lingering
	Records QualificationRecords

	// Managed is the managed form of assertion 9 (CheckManagedUnit). With it
	// neither Lock nor Linger is asked; an input with it and a Lock or a
	// Linger mixes the two forms, and assertion 9 is failed. Only the managed
	// half of the start sequence sets it.
	Managed *ManagedUnit

	// Agent is the form of assertion 9 for an agent's own unit
	// (CheckAgentUnit), which also asks Lock and Linger. It goes with a policy
	// without a network device: assertion 9 is failed when only one of the two
	// is there.
	Agent *AgentUnit
}

// RunOutside runs the outside checks and returns their results: the outside
// half of 1, of 3, of 5 and of 7, then 9 and 10. Call it after the probe has
// reported and before the canary is closed. The walk of assertion 7 is not
// made here: it was made before the start, and its result is in the input. The holder adds them to the
// probe's report with Report.With and judges the whole with FailedAll.
func RunOutside(in OutsideInput) []Result {
	if len(in.HolderPaths) == 0 {
		in.HolderPaths = in.Spec.HolderPaths
	}
	return []Result{
		CheckHolderBinds(in.Binds, in.HolderPaths),
		CheckCanary(in.Canary),
		CheckTIOCSTIOutside(in.Sys, in.Spec.SeccompExpected),
		CheckStartWalk(in.Walk),
		assertionNine(in),
		CheckQualification(in.Records, in.Spec.Runtime, in.Version, in.Spec.Digest, in.Now),
	}
}

// assertionNine is assertion 9 of in: the managed form when in has the
// managed member, failed when in mixes it with a role lock or a lingering
// source (neither is asked), the form of an agent's own unit under a policy
// without a network device, failed when either comes without the other, and the
// scratch form otherwise. RunOutside calls
// it in its own slot, so the checks are asked in the order of the results.
func assertionNine(in OutsideInput) Result {
	switch {
	case in.Managed != nil && (in.Lock != nil || in.Linger != nil):
		return outside(9, false, StatusFailed, "the input mixes the managed form of assertion 9 with a role lock or a lingering source")
	case (in.Agent != nil) != in.Spec.noDevice():
		return outside(9, false, StatusFailed, "a network policy without a device and the agent's own unit go together, and the input has only one of them")
	case in.Agent != nil && in.Managed != nil:
		return outside(9, false, StatusFailed, "the input mixes the managed form of assertion 9 with the agent's own unit")
	case in.Agent != nil:
		return CheckAgentUnit(*in.Agent, in.Lock, in.Linger, in.Role, in.User)
	case in.Managed != nil:
		return CheckManagedUnit(*in.Managed)
	}
	return CheckRoleLockAndLingering(in.Lock, in.Linger, in.Role, in.User)
}
