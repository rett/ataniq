//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sync"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/controljournal"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// This file decides whether a managed lead that was left running over a
// planned restart is taken back. The daemon's start calls it once (reattach),
// between the composition and Ready.
//
// After a restart the restart pass puts every open launch in the closing set,
// and the closer's loop ends them. A lead of the handover leaves the set only
// if every check below passes and the last step then finds nothing changed. So
// the safe outcome needs no action: any error, any answer that is not
// understood, any check that is not reached and any time that runs out is a
// "no", and the lead is closed like every other.
//
// It works in two parts, which reattach calls for the leads of the handover:
//   - check asks everything and writes nothing. It may run for all leads at
//     once;
//   - takeBack is the one step that changes something. It holds the role's
//     lifecycle lock, reads the registry again, puts the secret into the table
//     and takes the role out of the set.
//
// A "no" is a code and never a value that was read. The handover's record
// stays the caller's, who wipes it in every case.

// ReattachAuth is the range of launch-auth versions of which a holder must
// prove one to be taken back. It is the only place that states it: whoever
// reports or plans a restart reads it here. A version that is added to the
// protocol must not raise Min, or the leads that run under the older version
// are closed by the next restart. The daemon's client must then go on speaking
// every version of the range; a stored exchange with a holder of version 3
// guards that (internal/leadholder/wire/testdata/holder-auth3). Only tests
// assign the range.
var ReattachAuth = wire.VersionRange{Min: 3, Max: wire.LaunchAuthVersion}

// reattachesAuth reports whether a holder of this launch-auth version can be
// taken back. The number is as a handover file has it, and may be any.
func reattachesAuth(version int) bool {
	return version >= int(ReattachAuth.Min) && version <= int(ReattachAuth.Max)
}

const (
	// reattachLeadBound is the time that the checks of one lead have together,
	// and reattachAllBound the time that the start waits for the checks of all
	// leads.
	reattachLeadBound = 3 * time.Second
	reattachAllBound  = 5 * time.Second
	// reattachStepBound is how long the last step of one lead may wait for the
	// lock of its role. Only a stop that is under way can hold it so long, and
	// then the lead is not taken back anyway.
	reattachStepBound = time.Second
	// reattachMaxLife is the longest time that a waiver may last. No lead's
	// end is later than this from now.
	reattachMaxLife = 7 * 24 * time.Hour
)

// restartPassLine is the log line of the restart pass. The pass runs before the
// leads of a handover are looked at.
const restartPassLine = "restart: %d managed launch(es) may still hold a unit or an open name; each is closed (%s) unless it is taken back before the daemon is ready, and its role refuses a start until then"

// The codes of a lead that is not taken back, in the order of the checks.
// codeHolderPeer and codeDriveHolderUnreachable are the dial's own.
const (
	// reattachPtrace: the kernel's ptrace floor is below the one that a start
	// needs, or it cannot be read. Then no lead is taken back.
	reattachPtrace = "ptrace-floor"
	// reattachPin: the control journal is not open, or it was not sealed by
	// the daemon that wrote the handover.
	reattachPin = "handover-pin"
	// reattachCut: the registry lost its last line when it was opened.
	reattachCut = "registry-cut"
	// reattachLaunch: the registry does not record exactly this launch as the
	// role's current one, with both units observed, or the end that the
	// handover gives the launch's waiver cannot be right.
	reattachLaunch = "launch-differs"
	// reattachStopOrdered: the role is not wanted running.
	reattachStopOrdered = "stop-ordered"
	// reattachStopUncertain: a stop of this launch has no known outcome.
	reattachStopUncertain = "stop-uncertain"
	// reattachScope: this daemon's waiver does not cover the project.
	reattachScope = "scope"
	// reattachWaiverEnded: the waiver that the launch started under has ended.
	reattachWaiverEnded = "waiver-ended"
	// reattachUnits: a unit is gone or is not the recorded one.
	reattachUnits = "unit-differs"
	// reattachLauncher: the launcher did not say how the units are.
	reattachLauncher = "launcher-unavailable"
	// reattachProof: the holder and the daemon did not prove to each other
	// that they know the launch's secret.
	reattachProof = "holder-proof"
	// reattachPhase: the holder does not say that this launch is released.
	reattachPhase = "not-released"
	// reattachEnded: the holder says that the lead's terminal, program or
	// process tree has ended.
	reattachEnded = "ended"
	// reattachNotTaken: the checks did not end in the time that all leads have
	// together, or they passed and the last step was not made: the start was
	// ended, the role's lock was held, the closing set does not hold exactly
	// this launch any more, or the table has a secret for the holder already.
	reattachNotTaken = "not-taken"
)

// reattachLife is what the checks need of the lifecycle controller.
type reattachLife interface {
	RecordedUnits(ctx context.Context, role leadrole.Role, launch assignment.LaunchID) error
	WithRole(ctx context.Context, role leadrole.Role, f func() error) error
}

// reattacher takes the leads of one handover back. Make one with newReattacher.
type reattacher struct {
	// pin and boot are the handover's: the digest that the old daemon sealed
	// its control journal with, and the boot it ran in.
	pin, boot string

	journal  *managedJournal
	reg      *leadregistry.Registry
	life     reattachLife
	closer   *launchCloser
	secrets  *launchSecrets
	projects []string // the projects that this daemon's waiver covers
	clock    leadunit.Clock
	current  *DevExpiry
	dial     func(ctx context.Context, holder, cgroup string) (holderDialer, error)
	nonce    io.Reader // nil is crypto/rand
}

// newReattacher joins the handover that the daemon took to the daemon's own
// parts. It returns nil if the daemon lacks one of them, and then no lead can
// be taken back.
func (m *managedDaemon) newReattacher(h *leadHandover) *reattacher {
	if h == nil || m.banner == nil || m.cfg.Expiry == nil || m.journal == nil || m.reg == nil || m.ctl == nil || m.drive == nil || m.drive.closer == nil {
		return nil
	}
	secrets, ok := m.drive.secrets.(*launchSecrets)
	if !ok || secrets == nil {
		return nil
	}
	return &reattacher{
		pin: h.ControlPinSHA256, boot: h.BootID,
		journal: m.journal, reg: m.reg, life: m.ctl, closer: m.drive.closer, secrets: secrets,
		projects: m.banner.Projects, clock: m.Clock, current: m.cfg.Expiry, dial: m.drive.openDial,
	}
}

// provenLead is a lead that passed every check, ready for takeBack. Only check
// makes one.
type provenLead struct {
	r    *reattacher
	lead handoverLead
}

// Format prints that there is a lead and nothing of it.
func (provenLead) Format(f fmt.State, _ rune) { io.WriteString(f, handoverRedacted) }

// check asks whether the lead may be taken back. It returns the lead for
// takeBack if every check passes, and otherwise nil and the code of the first
// that does not. It writes nothing, tries nothing twice and ends within
// reattachLeadBound, or earlier with ctx. It may run for several leads at once.
func (r *reattacher) check(ctx context.Context, lead handoverLead) (*provenLead, string) {
	ctx, stop := clockBound(ctx, r.clock, reattachLeadBound)
	defer stop()
	holder, code := r.checkRecords(lead)
	if code == "" {
		code = r.checkUnits(ctx, lead)
	}
	if code == "" {
		code = r.checkHolder(ctx, lead, holder)
	}
	if code != "" {
		return nil, code
	}
	return &provenLead{r: r, lead: lead}, ""
}

// clockBound ends the context once d has passed on the clock. The caller calls
// the function it returns.
func clockBound(ctx context.Context, clock leadunit.Clock, d time.Duration) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if clock.Sleep(ctx, d) == nil {
			cancel()
		}
	}()
	return ctx, func() { cancel(); <-done }
}

// checkRecords holds the lead against what this daemon has on record, and
// returns the registry's entry of the holder.
func (r *reattacher) checkRecords(lead handoverLead) (leadregistry.DispatchEntry, string) {
	no := func(code string) (leadregistry.DispatchEntry, string) { return leadregistry.DispatchEntry{}, code }
	// acceptedSeal is empty if no seal was accepted, and an empty digest is no
	// match for anything.
	if seal := r.journal.acceptedSeal; seal == "" || seal != r.pin || !r.journal.Available() {
		return no(reattachPin)
	}
	if r.reg.Recovery().Cut() {
		return no(reattachCut)
	}
	holder, code := r.checkLaunch(lead)
	if code != "" {
		return no(code)
	}
	if uncertain, ok := r.journal.stopUncertain(launchOf(lead)); !ok || uncertain {
		return no(reattachStopUncertain)
	}
	if !slices.Contains(r.projects, lead.Role.Project()) {
		return no(reattachScope)
	}
	if r.waiverEnded(lead) {
		return no(reattachWaiverEnded)
	}
	return holder, ""
}

func launchOf(lead handoverLead) assignment.LaunchID {
	return assignment.LaunchID{Epoch: lead.LaunchEpoch, Intent: lead.LaunchIntent}
}

func (r *reattacher) waiverEnded(lead handoverLead) bool {
	ns := r.current.boot()
	return ns == 0 || ns >= lead.Waiver.BootLimitNS || !r.clock.Now().Before(lead.Waiver.NotAfter) || r.current.expired()
}

// checkLaunch reads the registry: it must have exactly the handover's launch
// as the role's current one, with both units open and observed as the handover
// names them, and want the role running. It returns the holder's entry.
func (r *reattacher) checkLaunch(lead handoverLead) (holder leadregistry.DispatchEntry, code string) {
	launch := launchOf(lead)
	e, err := r.reg.Get(lead.Role)
	if err != nil || e.Manager != leadregistry.ManagerAtaniq || e.Intent == nil ||
		(assignment.LaunchID{Epoch: e.Intent.Epoch, Intent: e.Intent.ID}) != launch {
		return holder, reattachLaunch
	}
	entries, err := r.reg.Dispatches(lead.Role)
	if err != nil {
		return holder, reattachLaunch
	}
	found := map[unitid.Purpose]int{}
	for _, d := range entries {
		if d.Launch != launch {
			continue
		}
		want := lead.Workload
		if d.Purpose == unitid.Holder {
			want, holder = lead.Holder, d
		}
		if !r.sameUnit(d, want, lead) {
			return holder, reattachLaunch
		}
		found[d.Purpose]++
	}
	if len(found) != 2 || found[unitid.Holder] != 1 || found[unitid.Workload] != 1 {
		return holder, reattachLaunch
	}
	if e.Desired != leadregistry.DesiredRunning {
		return holder, reattachStopOrdered
	}
	return holder, ""
}

// sameUnit reports whether an entry of the registry is the unit that the
// handover names, observed in the handover's boot, and whether the launch
// record in it names the waiver that the handover gives the lead. The last one
// matters because the lead is ended by the handover's date: the date of another
// waiver could be a later one.
func (r *reattacher) sameUnit(d leadregistry.DispatchEntry, want handoverUnit, lead handoverLead) bool {
	if d.Stage != leadregistry.StageObserved || d.Name != want.Unit || d.InvocationID != want.Invocation ||
		d.ControlGroupPath != want.ControlGroup || d.BootID != r.boot {
		return false
	}
	rec, err := launchrec.Decode(d.Binding)
	return err == nil && rec.LaunchID() == launchOf(lead) && rec.Role == lead.Role.String() &&
		rec.ActivationDigest == lead.Waiver.Digest
}

// stopUncertain reports whether the journal has a stop of the launch, or a
// stop by the brake, that may or may not have been done. ok is false if the
// journal cannot say.
func (j *managedJournal) stopUncertain(launch assignment.LaunchID) (uncertain, ok bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !j.active || !j.log.Available() {
		return false, false
	}
	id := string(deskLaunchOf(launch.Epoch, launch.Intent))
	return slices.ContainsFunc(j.log.Uncertain(), func(c controljournal.Command) bool {
		return c.LaunchID == id && (c.Op == controljournal.OpStop || c.Op == controljournal.OpBrakeStop)
	}), true
}

// checkUnits asks the launcher whether both units still run as recorded.
func (r *reattacher) checkUnits(ctx context.Context, lead handoverLead) string {
	err := r.life.RecordedUnits(ctx, lead.Role, launchOf(lead))
	switch {
	case ctx.Err() != nil:
		return reattachLauncher
	case errors.Is(err, leadlifecycle.ErrUnitDiffers):
		return reattachUnits
	case err != nil:
		return reattachLauncher
	}
	return ""
}

// checkHolder dials the holder once and asks for its status over the
// authenticated exchange. That is a proof for both sides. The dial checks the
// folders, the socket and the peer's user and control group, and the holder's
// hello must carry a proof over a nonce that was drawn for this call: this is
// the launch's holder. The holder answers only after it has checked the
// daemon's proof over a nonce of its own: an answer shows that it takes this
// daemon for its own.
func (r *reattacher) checkHolder(ctx context.Context, lead handoverLead, ent leadregistry.DispatchEntry) string {
	if !reattachesAuth(lead.Auth) {
		return reattachProof
	}
	binding, err := bindingOf(ent.Binding)
	if err != nil {
		return reattachProof
	}
	ctx = withSingleTry(ctx)
	d, err := r.dial(ctx, ent.Name, ent.ControlGroupPath)
	if err != nil {
		return dialCode(err)
	}
	defer d.Close()
	// The bound of the checks ends the exchange. The timeout is a second end
	// for it, on the kernel's clock.
	holder, err := pk4NewHolder(pk4Config{
		Dial: d.Dial, Binding: binding, Secret: lead.Secret.bytes(), Nonce: r.nonce,
		Local: wire.VersionRange{Min: wire.ControlVersion, Max: wire.LaunchAuthVersion}, Timeout: managedControlTimeout,
	})
	if err != nil {
		return reattachProof
	}
	defer clear(holder.secret)
	st, _, _, err := holder.pk4Status(ctx)
	switch {
	case ctx.Err() != nil:
		return codeDriveHolderUnreachable
	case err != nil:
		return exchangeCode(err)
	case st.Start == nil || !st.Start.Released():
		return reattachPhase
	case st.Facts.StreamEnded == wire.FactYes || st.Facts.TUIExited == wire.FactYes || st.Facts.TreeGone == wire.FactYes:
		return reattachEnded
	}
	return ""
}

// exchangeCode is the code of a failed status call. It only chooses the word:
// every error is a "no".
func exchangeCode(err error) string {
	var (
		dial    *dialError
		network net.Error
		refusal *pk4RefusalError
		proto   *pk4ProtocolError
	)
	switch {
	case errors.As(err, &dial):
		return dial.code
	case errors.As(err, &refusal):
		switch refusal.Code {
		case wire.CodeWrongEpoch:
			return reattachPhase
		case wire.CodeBusy:
			return codeDriveHolderUnreachable
		}
		return reattachProof
	case !errors.As(err, &proto):
		// The hello does not verify, the holder cannot authenticate, or it
		// refused the exchange or the daemon's proof.
		return reattachProof
	case errors.As(err, &network), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.ErrClosedPipe):
		return codeDriveHolderUnreachable
	case proto.Step == "hello":
		return reattachProof
	case proto.Step == "response":
		// An answer after both proofs that is no status of this launch.
		return reattachPhase
	}
	return codeDriveHolderUnreachable
}

// takeBack makes the lead this daemon's: its secret goes into the table as
// released and its role leaves the closing set. It returns "" if it did, and
// otherwise a code, with the lead still in the set and no secret in the table.
//
// It is one step under the role's lifecycle lock, because the daemon already
// answers its gate when the leads are taken back: a stop may have been ordered
// since the checks. So the registry is read once more under the lock, and a
// stop that comes later finds a lead that is this daemon's. A ctx that has
// ended takes nothing back. The lead's secret in the handover is zeroed in
// every case.
func (p *provenLead) takeBack(ctx context.Context) string {
	defer p.lead.Secret.wipe()
	r, code := p.r, reattachNotTaken
	err := r.life.WithRole(ctx, p.lead.Role, func() error {
		if _, changed := r.checkLaunch(p.lead); changed != "" {
			code = changed
			return nil
		}
		if r.waiverEnded(p.lead) {
			code = reattachWaiverEnded
			return nil
		}
		if ctx.Err() != nil || p.lead.restoreSecret(r.secrets) != nil {
			return nil
		}
		if !r.closer.takeOut(p.lead.Role, launchOf(p.lead)) {
			r.secrets.forget(p.lead.Holder.Unit)
			return nil
		}
		code = ""
		return nil
	})
	if err != nil {
		return reattachNotTaken
	}
	return code
}

// checkAll runs the checks of all leads at once and waits for them for
// reattachAllBound at most. For each lead it returns the proven lead or a code.
// A check that ends later is dropped: nothing can take its lead back any more.
// Each check has its own copy of the secret, because a late one may still read
// it after the handover was wiped.
func (r *reattacher) checkAll(ctx context.Context, leads []handoverLead) ([]*provenLead, []string) {
	ctx, stop := clockBound(ctx, r.clock, reattachAllBound)
	defer stop()
	proven, codes := make([]*provenLead, len(leads)), make([]string, len(leads))
	var (
		mu   sync.Mutex
		over bool // the start waits no longer: proven and codes are its own
		wg   sync.WaitGroup
	)
	for i, lead := range leads {
		codes[i] = reattachNotTaken
		lead.Secret = lead.Secret.clone()
		wg.Go(func() {
			p, code := r.check(ctx, lead)
			mu.Lock()
			defer mu.Unlock()
			if p == nil || over {
				lead.Secret.wipe()
			}
			if !over {
				proven[i], codes[i] = p, code
			}
		})
	}
	all := make(chan struct{})
	go func() { wg.Wait(); close(all) }()
	select {
	case <-all:
	case <-ctx.Done():
	}
	mu.Lock()
	defer mu.Unlock()
	over = true
	return proven, codes
}

// keptLead is a lead of an earlier daemon that this one took back, with the
// waiver that it was started under. That waiver ends it, not this daemon's
// (watchDevExpiry), and is handed over with it again (handoverLeads). So is
// auth, the launch-auth version of its holder, which stays the one that the
// holder was started with.
type keptLead struct {
	role   leadrole.Role
	launch assignment.LaunchID
	holder string
	waiver handoverOwnWaiver
	auth   int
	end    *DevExpiry
}

type keptLeads []keptLead

// find returns the kept lead of exactly this launch.
func (k keptLeads) find(role leadrole.Role, launch assignment.LaunchID) (keptLead, bool) {
	for _, l := range k {
		if l.role == role && l.launch == launch {
			return l, true
		}
	}
	return keptLead{}, false
}

// reattach takes back the leads of the handover that pass the checks. All
// others stay in the closing set, which the closer empties once it runs. It
// logs one line for each lead and one with the numbers, also when there is
// neither a handover nor a lead. It wipes the handover.
func (m *managedDaemon) reattach(ctx context.Context, taken takenHandover) {
	defer taken.wipe()
	// A lead that no usable file names is closed for the file's code.
	var leads []handoverLead
	code := taken.code
	if taken.h != nil {
		leads, code = taken.h.Leads, handoverNone
	}
	type roleLaunch struct {
		role   leadrole.Role
		launch assignment.LaunchID
	}
	said, back := map[roleLaunch]bool{}, 0
	say := func(l roleLaunch, code string) {
		said[l] = true
		what := "reattached"
		if code != "" {
			what = "closed " + code
		}
		m.logf("managed reattach of %s, launch %d/%s: %s", l.role, l.launch.Epoch, l.launch.Intent, what)
	}
	for i, code := range m.takeLeadsBack(ctx, taken.h) {
		if code == "" {
			back++
		}
		say(roleLaunch{leads[i].Role, launchOf(leads[i])}, code)
	}
	closed := map[roleLaunch]bool{}
	if m.drive != nil {
		open, err := m.reg.OpenDispatches()
		if err != nil {
			m.logf("managed reattach: the open launches cannot be read: %s", SafeText(err.Error()))
		}
		for _, d := range open {
			l := roleLaunch{d.Role, d.Launch}
			if closed[l] || !m.drive.closer.holds(d.Role) {
				continue
			}
			closed[l] = true
			if !said[l] {
				say(l, code)
			}
		}
	}
	m.logf("managed-leads handed=%d reattached=%d closed=%d", len(leads), back, len(closed))
}

// takeLeadsBack returns for each lead of the handover "" if it was taken back,
// and otherwise the code. A start that was ended takes nothing back: takeBack
// refuses then.
func (m *managedDaemon) takeLeadsBack(ctx context.Context, h *leadHandover) []string {
	if h == nil {
		return nil
	}
	r := m.newReattacher(h)
	if r == nil {
		code := reattachNotTaken
		if m.journal == nil {
			code = reattachPin
		}
		return slices.Repeat([]string{code}, len(h.Leads))
	}
	// The floor is the host's and the same for every lead, so it is read once,
	// before any check gets a secret.
	if b, err := m.drive.ptrace(); err != nil || !ptraceFloorOK(b) {
		return slices.Repeat([]string{reattachPtrace}, len(h.Leads))
	}
	proven, codes := r.checkAll(ctx, h.Leads)
	for i, p := range proven {
		if p != nil {
			codes[i] = m.keep(ctx, p)
		}
	}
	return codes
}

// keep takes a proven lead back and notes its own end. It returns "" or a code.
func (m *managedDaemon) keep(ctx context.Context, p *provenLead) string {
	defer p.lead.Secret.wipe()
	if !m.plausibleEnd(p.lead.Waiver) {
		return reattachLaunch
	}
	ctx, stop := clockBound(ctx, m.Clock, reattachStepBound)
	defer stop()
	if code := p.takeBack(ctx); code != "" {
		return code
	}
	// Recomputing from today's wall clock could give the lead extra time.
	w := p.lead.Waiver
	end := &DevExpiry{end: w.NotAfter, now: m.Clock.Now, boot: p.r.current.boot, limit: w.BootLimitNS}
	m.kept = append(m.kept, keptLead{role: p.lead.Role, launch: launchOf(p.lead), holder: p.lead.Holder.Unit,
		waiver: w, auth: p.lead.Auth, end: end})
	return ""
}

// plausibleEnd reports whether the end that the handover gives a lead's waiver
// can be one: no waiver ends later than reattachMaxLife from now. The daemon can
// hold the date against nothing else. The registry has the waiver's digest and
// no date, so the date is the file's word. The launcher is the judge: it has the
// end of each waiver on its own record, and ends the lead at the real end.
func (m *managedDaemon) plausibleEnd(w handoverOwnWaiver) bool {
	return !w.NotAfter.After(m.Clock.Now().Add(reattachMaxLife))
}
