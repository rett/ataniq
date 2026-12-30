package enrollment

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/checkpoint"
)

// The restart path of Start. A home that crashed leaves its witness session
// occupied. With the owner's per-slot policy on, the restarted process
// finishes the staged advance the old process left, with the proof that
// process signed, and then takes the session over once the old one has been
// silent for the witness's lease. Nothing here goes round the witness: every
// step is a witness mutation the witness itself accepts or refuses.

const (
	// defaultFreshness is F: the age at which the home stops issuing on a view.
	defaultFreshness = 5 * time.Minute
	// bindingLife is how long a launch binding stays usable after it is issued.
	bindingLife = time.Minute
	// leaseMargin and clockSkew widen the bound for the two clocks that
	// measure F and L at different hosts.
	leaseMargin = 30 * time.Second
	clockSkew   = 0.01
	// reclaimSpacing is the least time between two reclaims of one process,
	// and the longest single wait for a live lease.
	reclaimSpacing = time.Minute
	// leaseWaitLimit is how long a live lease may keep the restart waiting
	// before the owner is asked to look: another process is renewing it.
	leaseWaitLimit = 15 * time.Minute
	// maxIdentifier is the length bound of every identifier the home sends.
	maxIdentifier = 128
)

// Restart carries what a restarting home vouches for in a reclaim and in the
// claim it makes in the same startup. Pass it to StartRestart. A Start without
// it never takes an occupied session over.
type Restart struct {
	// BootID is the host's boot identifier. Process names this process:
	// the supervisor's invocation identifier, the PID and the start time in
	// Unix seconds. Launch is the head of the home's launch log.
	BootID  string
	Process checkpoint.Process
	Launch  checkpoint.LaunchHead
	// Freshness is F. Zero means five minutes. The home refuses to start
	// when the witness's lease L does not cover it.
	Freshness time.Duration
	// Sleep waits d or returns the context's error. Zero waits on a timer.
	Sleep func(ctx context.Context, d time.Duration) error
}

// Restarted reports what the startup did beyond an ordinary claim, for status
// and for the owner's notice: the staged advance this process submitted with
// the old process's proof, if any, and the receipt of the reclaim, if any.
type Restarted struct {
	Resumed *AdvanceReceipt
	Reclaim *checkpoint.Receipt
}

// stagedSubmitter is the link client's StagedSubmitter. The witness client of
// a restarting home offers it when it can submit a stored proof.
type stagedSubmitter interface {
	SubmitAdvance(ctx context.Context, q checkpoint.Advance, sessionProof []byte) (checkpoint.Receipt, error)
}

// StartRestart is Start with the restart path. With the witness's session
// free it makes an ordinary claim, and records the boot and the launch head
// in it. With the session occupied it first resumes a staged advance (the
// stage's session must still be the current one), then reclaims. It refuses
// and names the owner's action (see Action) when the policy is off, the cap is
// reached, the witness's launch head is ahead of the home's, or the stage
// belongs to another session. The client must be a checkpoint.SessionClient.
func StartRestart(ctx context.Context, root LedgerStore, b Binding, client checkpoint.Client, session ed25519.PrivateKey, fault Fault, r Restart) (*Store, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	return start(ctx, root, b, client, session, fault, &r, nil)
}

// Restarted returns what the startup did. It is zero after an ordinary claim.
func (s *Store) Restarted() Restarted {
	s.lock()
	defer s.unlock()
	return Restarted{Resumed: s.resumed.clone(), Reclaim: s.reclaimed}
}

func identifierOK(v string) bool {
	if v == "" || len(v) > maxIdentifier {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] <= ' ' || v[i] > '~' {
			return false
		}
	}
	return true
}

func lowerHex64(v string) bool {
	if len(v) != 64 {
		return false
	}
	for i := 0; i < len(v); i++ {
		if c := v[i]; c < '0' || c > '9' && c < 'a' || c > 'f' {
			return false
		}
	}
	return true
}

func launchOK(h checkpoint.LaunchHead) bool {
	return identifierOK(h.LogID) && lowerHex64(h.ChainHash)
}

// validate applies the witness's identifier grammar before anything is sent
// or locked: 1 to 128 bytes of printable ASCII without a space, so nothing
// the home chooses can end a line the owner reads or start an escape sequence.
func (r Restart) validate() error { return r.validateFor(false) }

// validateFor is validate for a home that keeps a launch log. A zero Launch is
// then allowed, and means the log's head, which the store fills in.
func (r Restart) validateFor(launchLog bool) error {
	bad := func(what string) error { return refuse(InvalidRestart, errors.New(what)) }
	switch {
	case !identifierOK(r.BootID):
		return bad("boot identifier")
	case !identifierOK(r.Process.InvocationID):
		return bad("invocation identifier")
	case r.Process.PID == 0:
		return bad("process ID")
	case !launchOK(r.Launch) && !(launchLog && r.Launch == checkpoint.LaunchHead{}):
		return bad("launch log head")
	case r.Freshness < 0:
		return bad("freshness bound")
	}
	return nil
}

func (r *Restart) freshness() time.Duration {
	if r.Freshness == 0 {
		return defaultFreshness
	}
	return r.Freshness
}

func (r *Restart) sleep(ctx context.Context, d time.Duration) error {
	if r.Sleep != nil {
		return r.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// leaseCovers reports whether L outlasts the last view the old process could
// still issue on: F, a binding issued at its edge, a one percent rate error
// on each side's clock, and a margin.
func leaseCovers(lease, f time.Duration) bool {
	need := (f+bindingLife).Seconds()*(1+clockSkew)/(1-clockSkew) + leaseMargin.Seconds()
	return lease.Seconds() >= need
}

// rootDigest is the digest of the pinned root identity that a reclaim names.
// The label names the version of the pin, so that an owner who compares two
// reclaims does not read digests of different kinds as different roots.
func rootDigest(i Identity) string {
	label := "ataniq.enrollment.root-identity.v2\x00"
	members := []uint64{i.RootFilesystem, i.RootInode, i.LedgerFilesystem, i.LedgerInode}
	if i.version1 {
		label = "ataniq.enrollment.root-identity.v1\x00"
		members = []uint64{i.device.RootDevice, i.device.RootInode, i.device.LedgerDevice, i.device.LedgerInode}
	}
	h := sha256.New()
	h.Write([]byte(label))
	for _, v := range members {
		h.Write(binary.BigEndian.AppendUint64(nil, v))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// sessionInfo makes a challenged session read with this process's session key.
// It renews nothing unless that key is the current session, and reports L, the
// remaining lease, the policy and the hold from the witness's signed view.
func (s *Store) sessionInfo(ctx context.Context) (checkpoint.SlotInfo, checkpoint.View, error) {
	return s.sessionRead(ctx, checkpoint.ReadRequest{Slot: s.b.Slot, Challenge: id()})
}

// sessionRead is sessionInfo for a challenge the caller chose.
func (s *Store) sessionRead(ctx context.Context, q checkpoint.ReadRequest) (checkpoint.SlotInfo, checkpoint.View, error) {
	if err := s.needLane(); err != nil {
		return checkpoint.SlotInfo{}, checkpoint.View{}, err
	}
	sc, ok := s.client.(checkpoint.SessionClient)
	if !ok {
		return checkpoint.SlotInfo{}, checkpoint.View{}, refuse(Unknown, errors.New("witness client cannot read the session lease"))
	}
	v, err := sc.SessionRead(ctx, q)
	if err != nil {
		return checkpoint.SlotInfo{}, v, sessionReadError(ctx, err)
	}
	info, err := checkpoint.VerifySlotView(s.b.WitnessPin, checkpoint.OpSessionRead, q, v)
	if err != nil {
		return checkpoint.SlotInfo{}, v, sessionReadError(ctx, err)
	}
	if err := s.identity(v); err != nil {
		return checkpoint.SlotInfo{}, v, err
	}
	return info, v, nil
}

// sessionReadError classifies a failed session read. A call that fails because
// the caller's context ended is a witness that could not be reached, whatever
// the client made of the empty reply.
func sessionReadError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return refuse(Unreachable, err)
	}
	return witnessError(err)
}

// leaseInfo is sessionInfo that also refuses a witness whose lease is too
// short for the home's freshness bound.
func (s *Store) leaseInfo(ctx context.Context) (checkpoint.SlotInfo, error) {
	info, _, err := s.sessionInfo(ctx)
	if err != nil {
		return info, err
	}
	if f := s.restart.freshness(); !leaseCovers(info.Lease, f) {
		return info, refuse(LeaseTooShort, fmt.Errorf("lease %v, freshness bound %v", info.Lease, f))
	}
	return info, nil
}

// resume submits the staged advance of the old session. The stage's
// predecessor must still be the witness's exact state: then the old session is
// still the current one and its stored proof verifies at the witness. Nothing
// else makes the stage safe to submit, so any other state is the owner's.
func (s *Store) resume(ctx context.Context, p staged, q checkpoint.Advance, v checkpoint.View) error {
	if err := s.needLane(); err != nil {
		return err
	}
	if v.Current != q.Expected {
		return refuse(StageOtherSession, checkpoint.ErrStale)
	}
	sub, ok := s.client.(stagedSubmitter)
	if !ok {
		return refuse(Occupied, checkpoint.ErrStale)
	}
	r, err := sub.SubmitAdvance(ctx, q, p.Proof)
	if err != nil {
		return witnessError(err)
	}
	if err := checkpoint.MatchReceipt(s.b.WitnessPin, s.b.Epoch, "advance", p.Intent, r); err != nil {
		return refuse(Unknown, err)
	}
	if err := after(s.fault, "start.resumed"); err != nil {
		return refuse(Interrupted, err)
	}
	s.resumed = &AdvanceReceipt{ID: q.ID, Receipt: r}
	return nil
}

// claim takes a free session. A restarting home also records its boot and its
// launch head in the claim.
func (s *Store) claim(ctx context.Context, v checkpoint.View) (checkpoint.State, error) {
	if err := s.needLane(); err != nil {
		return checkpoint.State{}, err
	}
	q := checkpoint.Claim{Mutation: checkpoint.Mutation{ID: id(), Expected: v.Current}, NewSessionPublicKey: s.session.Public().(ed25519.PublicKey)}
	if s.restart != nil {
		head := s.restart.Launch
		q.BootID, q.Launch = s.restart.BootID, &head
	}
	rct, err := s.client.Claim(ctx, q)
	if err != nil {
		return checkpoint.State{}, witnessError(err)
	}
	if err := after(s.fault, "start.claimed"); err != nil {
		return checkpoint.State{}, refuse(ClaimUncertain, err)
	}
	return s.confirm(ctx, "claim", q, rct)
}

// reclaim takes over a session that has been silent for the witness's lease.
// It never asks while the lease is live, waits for it in steps of at most a
// minute, sends at most one reclaim a minute and gives the owner the case after
// fifteen minutes: another process is renewing, so suspect a copy.
func (s *Store) reclaim(ctx context.Context, head assignment.Checkpoint) (checkpoint.State, error) {
	if err := s.needLane(); err != nil {
		return checkpoint.State{}, err
	}
	sc, ok := s.client.(checkpoint.SessionClient)
	if !ok {
		return checkpoint.State{}, refuse(Unknown, errors.New("witness client cannot reclaim"))
	}
	var waited time.Duration
	wait := func(d time.Duration) error {
		waited += d
		if waited > leaseWaitLimit {
			return refuse(LeaseLive, errors.New("the session is still renewing after fifteen minutes"))
		}
		if err := s.restart.sleep(ctx, d); err != nil {
			return refuse(Unreachable, err)
		}
		return nil
	}
	for {
		info, err := s.leaseInfo(ctx)
		if err != nil {
			return checkpoint.State{}, err
		}
		if !info.AutoReclaim {
			return checkpoint.State{}, refuse(PolicyOff, nil)
		}
		if info.Remaining > 0 {
			if err := wait(min(info.Remaining, reclaimSpacing)); err != nil {
				return checkpoint.State{}, err
			}
			continue
		}
		v, err := s.read(ctx, checkpoint.ID{})
		if err != nil {
			return checkpoint.State{}, err
		}
		if err := compare(head, v.Current, s.retainedPosition); err != nil {
			return checkpoint.State{}, err
		}
		if v.Current.SessionKeyID == "" {
			// The session ended while we waited. An ordinary claim applies.
			return s.claim(ctx, v)
		}
		q := s.reclaimRequest(v.Current, info)
		rct, err := sc.Reclaim(ctx, q)
		if err != nil {
			err = witnessError(err)
			var e *Error
			if errors.As(err, &e) && e.Reason == LeaseLive {
				// Another process renewed between the read and the reclaim.
				if err := wait(reclaimSpacing); err != nil {
					return checkpoint.State{}, err
				}
				continue
			}
			return checkpoint.State{}, err
		}
		if err := after(s.fault, "start.reclaimed"); err != nil {
			return checkpoint.State{}, refuse(ClaimUncertain, err)
		}
		state, err := s.confirm(ctx, "reclaim", q, rct)
		if err != nil {
			return checkpoint.State{}, err
		}
		s.reclaimed = &rct
		return state, nil
	}
}

func (s *Store) reclaimRequest(current checkpoint.State, info checkpoint.SlotInfo) checkpoint.Reclaim {
	r := s.restart
	class, stage := checkpoint.ClassReboot, checkpoint.StageNone
	if info.BootID == r.BootID {
		class = checkpoint.ClassRestart
	}
	if s.resumed != nil {
		stage = checkpoint.StageResumed
	}
	return checkpoint.Reclaim{
		Mutation:            checkpoint.Mutation{ID: id(), Expected: current},
		NewSessionPublicKey: s.session.Public().(ed25519.PublicKey),
		Counter:             info.Reclaims + 1,
		BootID:              r.BootID, Class: class, Process: r.Process,
		Local: checkpoint.Local{RootDigest: rootDigest(s.b.Identity), Stage: stage, Launch: r.Launch},
	}
}

// actions are what the owner does at the authority host for each refusal that
// stops a restarting home. The home stays down and prints the action.
var actions = map[Reason]string{
	PolicyOff:          "automatic reclaim is off for this slot: turn it on with slot-policy, or fence the old writer and release its session with slot-release",
	CapReached:         "the reclaim cap is reached: read slot-status, then acknowledge the earlier reclaims with slot-reclaim-ack",
	LeaseLive:          "the previous session is still renewing, which a crashed home would not do: suspect a copy of this home, and read slot-status",
	ClassMismatch:      "the witness disagrees about the boot the home runs on: read slot-status before turning on automatic reclaim again",
	LaunchHeadBehind:   "the launch log is behind what the witness has seen: a backup was restored; keep the old root as evidence and read slot-status",
	StageOtherSession:  "a staged advance belongs to a session that is not the witness's current one: keep both journals and reconcile with the owner record, or release the session with slot-release",
	LeaseTooShort:      "the witness's session lease does not cover the home's freshness bound: lower the bound or raise the witness's lease before starting",
	HoldUnacknowledged: "the slot is under an advance hold: read slot-status, then acknowledge with slot-reclaim-ack",
	NoticeNotReady:     "the witness's notice path is not ready: restore it before reclaims are allowed",
	ReclaimsChanged:    "a reclaim landed since the owner read the status: read slot-status again",
	ClaimUncertain:     "the claim or reclaim reply was lost: read slot-status and compare before starting again",
	HomeBehind:         "the home is behind the witness: keep the old root as evidence and reconcile with the owner record",
	HomeAhead:          "the home is ahead of the witness: keep the old root as evidence and reconcile with the owner record",
	Fork:               "the home and the witness have forked: keep the old root as evidence and reconcile with the owner record",
	IdentityMismatch:   "the root is not the enrolled one, or a key, the ledger header, the launch log or the witness's slot does not match the binding. The root may be a plain copy, a btrfs snapshot or another filesystem at the path; keep it as evidence. Retirement cannot be undone, so make the check for your binding first. A version 2 binding on ext4 or btrfs holds no number that a reboot changes: do not retire a version 2 home for this refusal there, or when you are not sure which filesystem holds the root; keep the root as evidence and reconcile. On some filesystems the identifier follows the block device number, for example xfs, vfat and f2fs. A version 2 binding on one of them also refuses when a reboot changed that number, and a block-level copy on another device: make the check in docs/home.md. A version 1 binding also refuses when a reboot changed the device number, as on btrfs, and a block-level copy on another device: compare stat -c %d and stat -c %i of the state root and of its ledger file with RootDevice, RootInode, LedgerDevice and LedgerInode in the binding. If either inode differs, or a device is the same, do not retire; keep the root as evidence and reconcile. If both inodes match, only the devices differ and the path holds the original, not a snapshot or a block-level copy, retire that home and enroll a new empty root at the next epoch",
	Retired:            "this identity is retired: enroll afresh in a new empty root",

	// The launch log's refusals are all the owner's. Keep the state root, the
	// binding directory and the registry as they are, compare launches.head with
	// the log and the registry, and reconcile; never edit either file by hand.
	LaunchLogCorrupt:  launchOwnerStep("the launch log does not replay"),
	LaunchLogBehind:   launchOwnerStep("the launch log is behind its head file: a backup of the state root was restored"),
	LaunchLogAhead:    launchOwnerStep("the launch log is ahead of its head file by more than one record"),
	LaunchLogFork:     launchOwnerStep("the launch log and its head file name different histories"),
	LaunchHeadMissing: launchOwnerStep("the head file is absent from the binding directory, though the log holds records"),
	LaunchLogMissing:  launchOwnerStep("the head file is present and the launch log is absent from the state root"),
}

// oldCeremonyAction is the step for an unfinished version 1 ceremony, and
// oldBindingAction the step for a finished one whose binding file is absent
// from the configured path. Only a repeated finalize reaches it, so the file
// may have been moved or may never have been written.
// Other failures with the reason EnrollmentFailed can be recoverable and carry
// no step.
const (
	oldCeremonyAction = "keep this root as evidence and start the ceremony again in a new empty root; if the witness already registered the request, retire that registration first and enroll at the next epoch"
	oldBindingAction  = "this home is already enrolled and only its binding file is missing: check that the configured binding path is right and that the file was not moved, and restore that file from its backup. The file may also never have been written, if finalize stopped after the enrollment finished and before it wrote the binding. Only if it is truly lost or was never written, keep this root as evidence, retire the home and its registration, and start the ceremony again in a new empty root at the next epoch"
)

func launchOwnerStep(what string) string {
	return what + ": keep the state root, the binding directory and the registry as evidence, compare launches.head with the launch log and the registry, and reconcile; never edit either file by hand"
}

// Action is the owner's next step for a refusal that keeps the home down, or ""
// for a failure that needs none. It reads the same for a wrapped error.
func Action(err error) string {
	if errors.Is(err, errOldCeremony) {
		return oldCeremonyAction
	}
	if errors.Is(err, errOldBinding) {
		return oldBindingAction
	}
	var e *Error
	if errors.As(err, &e) {
		return actions[e.Reason]
	}
	return ""
}
