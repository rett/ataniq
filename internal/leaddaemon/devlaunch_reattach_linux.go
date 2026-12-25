//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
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
// planned restart is taken back. Nothing calls it yet.
//
// After a restart the restart pass puts every open launch in the closing set,
// and the closer's loop ends them. A lead of the handover leaves the set only
// if every check below passes and the last step then finds nothing changed. So
// the safe outcome needs no action: any error, any answer that is not
// understood, any check that is not reached and any time that runs out is a
// "no", and the lead is closed like every other.
//
// It works in two parts:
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
// are closed by the next restart.
var ReattachAuth = wire.VersionRange{Min: 3, Max: wire.LaunchAuthVersion}

// reattachLeadBound is the time that the checks of one lead have together.
const reattachLeadBound = 3 * time.Second

// The codes of a lead that is not taken back, in the order of the checks.
// codeHolderPeer and codeDriveHolderUnreachable are the dial's own.
const (
	// reattachPin: the control journal is not open, or it was not sealed by
	// the daemon that wrote the handover.
	reattachPin = "handover-pin"
	// reattachCut: the registry lost its last line when it was opened.
	reattachCut = "registry-cut"
	// reattachLaunch: the registry does not record exactly this launch as the
	// role's current one, with both units observed.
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
	// reattachNotTaken: the checks passed and the last step was not made: the
	// start was ended, the closing set does not hold exactly this launch any
	// more, or the table has a secret for the holder already.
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
	dial     func(ctx context.Context, holder, cgroup string) (holderDialer, error)
	nonce    io.Reader // nil is crypto/rand
}

// newReattacher joins the handover that the daemon took to the daemon's own
// parts. It returns nil if the daemon lacks one of them, and then no lead can
// be taken back.
func (m *managedDaemon) newReattacher(h *leadHandover) *reattacher {
	if h == nil || m.banner == nil || m.journal == nil || m.reg == nil || m.ctl == nil || m.drive == nil || m.drive.closer == nil {
		return nil
	}
	secrets, ok := m.drive.secrets.(*launchSecrets)
	if !ok || secrets == nil {
		return nil
	}
	return &reattacher{
		pin: h.ControlPinSHA256, boot: h.BootID,
		journal: m.journal, reg: m.reg, life: m.ctl, closer: m.drive.closer, secrets: secrets,
		projects: m.banner.Projects, clock: m.Clock, dial: m.drive.openDial,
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
	ctx, stop := r.bound(ctx)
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

// bound ends the context once reattachLeadBound has passed on the clock. The
// caller calls the function it returns.
func (r *reattacher) bound(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if r.clock.Sleep(ctx, reattachLeadBound) == nil {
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
	return !r.clock.Now().Before(lead.Waiver.NotAfter)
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
	if v := uint16(lead.Auth); int(v) != lead.Auth || v < ReattachAuth.Min || v > ReattachAuth.Max {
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
