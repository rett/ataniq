package checkpoint

import (
	"crypto/ed25519"
	"time"
)

// The yield and reclaim operations let a home hand its witness session back
// after a clean stop, or take it back after a crash, without the owner. They
// are additive: the read, claim and advance records of an older home keep
// their exact bytes and the older witness refuses the new operation names.

// SessionLease is L: a session is lapsed once the witness has seen nothing
// signed by it for this long. The home refuses to start when L does not cover
// its freshness bound plus the binding expiry, so L is part of the protocol.
const SessionLease = 7 * time.Minute

// ReclaimCap is the number of reclaims accepted before the owner acknowledges.
const ReclaimCap = 3

// Reclaim classes. The home states one; the witness compares it with the boot
// identifier it recorded at the last claim or reclaim.
const (
	ClassReboot     = "reboot"
	ClassRestart    = "restart"
	ClassUnverified = "unverified" // recorded, never sent: no boot identifier was on record
)

// Stage values of a reclaim: whether the restarting home resumed a staged advance.
const (
	StageNone    = "none"
	StageResumed = "resumed"
)

// maxNote bounds each identifier a home adds to a signed record, keeping the
// records inside the frame budget that sixteen reference-sized identifiers set.
const maxNote = 128

// noteOK is the grammar of the identifiers a request carries: 1 to maxNote bytes of
// printable ASCII without a space. The home chooses them, the witness signs
// them into its views and the owner reads them on a terminal, so nothing that
// could end a line or start an escape sequence is accepted.
func noteOK(s string) bool {
	if s == "" || len(s) > maxNote {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

// LaunchHead is the head of the home's launch log: its identity, the last
// sequence and the chain hash at that sequence. The witness keeps the highest
// sequence it saw for each log and refuses a statement behind it.
type LaunchHead struct {
	LogID     string
	Sequence  uint64
	ChainHash string
}

func (h LaunchHead) valid() bool { return noteOK(h.LogID) && digestOK(h.ChainHash) }

type launchRecord struct {
	LogID     string `json:"log_id"`
	Sequence  uint64 `json:"sequence,string"`
	ChainHash string `json:"chain_hash"`
}

func (h LaunchHead) record() *launchRecord {
	return &launchRecord{h.LogID, h.Sequence, h.ChainHash}
}
func (r launchRecord) head() LaunchHead { return LaunchHead{r.LogID, r.Sequence, r.ChainHash} }

// Process identifies the restarting process: the supervisor's invocation
// identifier, the process ID and its start time in Unix seconds.
type Process struct {
	InvocationID string
	PID, Start   uint64
}

// Local is what the restarting home vouches for about its own files: the
// digest of the pinned root identity, whether it resumed a staged advance and
// its launch-log head.
type Local struct {
	RootDigest string
	Stage      string
	Launch     LaunchHead
}

type processRecord struct {
	InvocationID string `json:"invocation_id"`
	PID          uint64 `json:"pid,string"`
	Start        uint64 `json:"start,string"`
}
type localRecord struct {
	RootDigest string       `json:"root_digest"`
	Stage      string       `json:"stage"`
	Launch     launchRecord `json:"launch_head"`
}
type reclaimRecord struct {
	Counter uint64        `json:"counter,string"`
	BootID  string        `json:"boot_id_now"`
	Class   string        `json:"class"`
	Process processRecord `json:"process"`
	Local   localRecord   `json:"local"`
}

// Yield ends the current session at the home's own request. Expected is the
// exact current state; it is signed by the home key and the current session key.
type Yield struct {
	Mutation
	Launch LaunchHead
}

// Reclaim takes a lapsed session over. It carries the same two signatures as a
// claim (the home key and the new session key). Counter is the slot's
// recorded reclaim count plus one.
type Reclaim struct {
	Mutation
	NewSessionPublicKey []byte
	Counter             uint64
	BootID, Class       string
	Process             Process
	Local               Local
}

// ControlPosition is where the owner's reclaim controls stand on a slot: the
// control revision and the digest of the latest control receipt. It is the
// owner's compare-and-swap proof and is separate from State on purpose. A
// running home proves its place with State (Revision and LastReceiptDigest), so
// an owner operation that moved State would make the home's next advance a lost
// fence. The controls have their own revision and their own receipt chain, which
// start at zero and the empty digest on a slot the owner never used them on.
type ControlPosition struct {
	Slot              Slot
	Revision          uint64
	LastReceiptDigest string
}

func (p ControlPosition) valid() bool {
	return p.Slot.valid() && (p.Revision == 0 && p.LastReceiptDigest == "" || p.Revision != 0 && digestOK(p.LastReceiptDigest))
}

// ControlMutation is an owner control operation: a request ID and the control
// position the owner read.
type ControlMutation struct {
	ID       ID
	Expected ControlPosition
}

// PolicySet is the owner's per-slot switch for automatic reclaim. It leaves the
// slot's State as it is.
type PolicySet struct {
	ControlMutation
	AutoReclaim bool
}

// ReclaimsSeen is what the owner read in a challenged slot status about the
// reclaims: the count since the last acknowledgement and the digest of the
// receipt of the latest reclaim or claim after a yield ("" before the first).
// A reclaim does not move the control position, so this is what ties an
// acknowledgement to the reclaims the owner actually saw.
type ReclaimsSeen struct {
	Count  uint64
	Digest string
}

func (s ReclaimsSeen) valid() bool {
	return (s.Digest == "" || digestOK(s.Digest)) && (s.Count == 0 || s.Digest != "")
}

// ReclaimAck is the owner's acknowledgement of the reclaims and
// claims-after-yield it saw. It lifts the advance hold and leaves the slot's
// State as it is. Seen binds it to those reclaims: the witness refuses the
// acknowledgement when a reclaim or a claim after a yield has landed since, and
// signs Seen into the receipt as what the acknowledgement covered.
type ReclaimAck struct {
	ControlMutation
	Seen ReclaimsSeen
}

func (c Claim) newForm() bool { return c.BootID != "" || c.Launch != nil }

func (q Yield) Body(_ string) ([]byte, error) {
	return mutationBodyX("yield", q.Expected.HomeKeyID, q.Mutation, nil, nil, "", extras{launch: &q.Launch})
}
func (q Reclaim) Body(_ string) ([]byte, error) {
	return mutationBodyX("reclaim", q.Expected.HomeKeyID, q.Mutation, q.NewSessionPublicKey, nil, "", extras{reclaim: &q})
}
func (q PolicySet) Body(witnessKeyID string) ([]byte, error) {
	return controlBody("policy-set", witnessKeyID, q.ControlMutation, &q.AutoReclaim, nil)
}
func (q ReclaimAck) Body(witnessKeyID string) ([]byte, error) {
	return controlBody("reclaim-ack", witnessKeyID, q.ControlMutation, nil, &q.Seen)
}

// extras are the optional signed members of the additive operations.
type extras struct {
	boot    string
	launch  *LaunchHead
	reclaim *Reclaim
}

func (x extras) check(op string, session []byte) error {
	bad := &Reason{Kind: InvalidRequest}
	switch op {
	case "claim":
		if x.reclaim != nil || (x.boot != "") != (x.launch != nil) {
			return bad
		}
		if x.launch != nil && (!noteOK(x.boot) || !x.launch.valid()) {
			return bad
		}
	case "yield":
		if x.boot != "" || x.reclaim != nil || x.launch == nil || !x.launch.valid() {
			return bad
		}
	case "reclaim":
		q := x.reclaim
		if x.boot != "" || x.launch != nil || q == nil || len(session) != ed25519.PublicKeySize {
			return bad
		}
		if q.Counter == 0 || !noteOK(q.BootID) || (q.Class != ClassReboot && q.Class != ClassRestart) ||
			!noteOK(q.Process.InvocationID) || q.Process.PID == 0 ||
			!digestOK(q.Local.RootDigest) || (q.Local.Stage != StageNone && q.Local.Stage != StageResumed) || !q.Local.Launch.valid() {
			return bad
		}
	default:
		if x.boot != "" || x.launch != nil || x.reclaim != nil {
			return bad
		}
	}
	return nil
}

// Control is the witness-side bookkeeping that sits beside State. Neither
// backend puts it in State, so every record an older home reads is unchanged.
// A durable witness rebuilds it by replaying its journal. Seen, the one value
// that is not journaled, lives on the witness's own clock only.
type Control struct {
	Rev                uint64 // the owner's control revision; zero until a control operation
	Digest             string // the latest control receipt, "" until a control operation
	AutoReclaim        bool
	Reclaims, SinceAck uint64 // all reclaims on the slot, and those since the owner's acknowledgement
	Hold, HoldNext     bool   // advance hold; and a yield that makes the next claim take it
	BootID, PrevBoot   string
	LastClass          string
	LastDigest         string // receipt of the latest reclaim or claim after a yield
	Heads              map[string]LaunchHead
	Last               LaunchHead // the most recent launch-log head, for status
	Seen               time.Time  // zero until a session-signed operation; then the witness's clock
}

// Clone copies the journaled part. Seen is not copied: a restarted witness
// restarts every lease.
func (c *Control) Clone() *Control {
	n := *c
	n.Seen = time.Time{}
	n.Heads = make(map[string]LaunchHead, len(c.Heads))
	for k, v := range c.Heads {
		n.Heads[k] = v
	}
	return &n
}

// Remaining is how long the session stays live. started is the witness's start
// time, used while no session-signed operation has been seen this run.
func (c *Control) Remaining(now, started time.Time) time.Duration {
	seen := c.Seen
	if seen.IsZero() {
		seen = started
	}
	left := SessionLease - now.Sub(seen)
	return max(left, 0)
}

// Touch records a session-signed operation.
func (c *Control) Touch(now time.Time) { c.Seen = now }

// checkHead refuses a launch-log head below the one on record.
func (c *Control) checkHead(h LaunchHead) error {
	if known, ok := c.Heads[h.LogID]; ok && h.Sequence < known.Sequence {
		return &Reason{Kind: LaunchHeadBehind}
	}
	return nil
}
func (c *Control) noteHead(h LaunchHead) {
	if c.Heads == nil {
		c.Heads = make(map[string]LaunchHead)
	}
	if known, ok := c.Heads[h.LogID]; !ok || h.Sequence >= known.Sequence {
		c.Heads[h.LogID] = h
	}
	c.Last = h
}

// CheckClaim applies the launch-head rule to the new claim form.
func (c *Control) CheckClaim(q Claim) error {
	if q.Launch != nil {
		return c.checkHead(*q.Launch)
	}
	return nil
}

// AfterClaim records a committed claim. A claim that follows a yield takes the hold.
func (c *Control) AfterClaim(q Claim, receiptDigest string) {
	if c.HoldNext {
		c.HoldNext, c.Hold, c.LastDigest = false, true, receiptDigest
	}
	if q.newForm() {
		c.recordBoot(q.BootID, "")
		c.noteHead(*q.Launch)
	} else {
		c.recordBoot("", "") // the older form records nothing, so the next class is unverified
	}
}

func (c *Control) recordBoot(boot, class string) {
	if c.BootID != boot {
		c.PrevBoot = c.BootID
	}
	c.BootID = boot
	if class != "" {
		c.LastClass = class
	}
}

// CheckYield applies the launch-head rule to a yield.
func (c *Control) CheckYield(q Yield) error { return c.checkHead(q.Launch) }

// AfterYield records a committed yield. The hold stays: it is on the slot.
func (c *Control) AfterYield(q Yield) {
	c.HoldNext = true
	c.noteHead(q.Launch)
}

// CheckReclaim applies the witness's acceptance rules that belong to the
// bookkeeping, in the design's order: policy, lapse, counter, class, cap, the
// new key, then the launch head. The caller has already checked the state and
// that a session exists; keyUsed says the new key was claimed before. A nil
// remaining skips the lapse rule, for replay of a journal whose clock is gone;
// every other rule is deterministic.
func (c *Control) CheckReclaim(q Reclaim, remaining *time.Duration, keyUsed bool) error {
	if !c.AutoReclaim {
		return &Reason{Kind: PolicyOff}
	}
	if remaining != nil && *remaining > 0 {
		return &Reason{Kind: LeaseLive, RetryAfter: *remaining}
	}
	if q.Counter != c.Reclaims+1 {
		return &Reason{Kind: PredecessorMismatch}
	}
	if c.BootID != "" {
		want := ClassRestart
		if q.BootID != c.BootID {
			want = ClassReboot
		}
		if q.Class != want {
			return &Reason{Kind: ClassMismatch}
		}
	}
	if c.SinceAck >= ReclaimCap {
		return &Reason{Kind: CapReached}
	}
	if keyUsed {
		return &Reason{Kind: SessionConflict}
	}
	return c.checkHead(q.Local.Launch)
}

// AfterReclaim records a committed reclaim and puts the slot under the hold.
func (c *Control) AfterReclaim(q Reclaim, receiptDigest string) {
	class := q.Class
	if c.BootID == "" {
		class = ClassUnverified
	}
	c.Reclaims++
	c.SinceAck++
	c.Hold, c.LastDigest = true, receiptDigest
	c.recordBoot(q.BootID, class)
	c.noteHead(q.Local.Launch)
}

// CheckAdvance refuses an advance while the hold is unacknowledged.
func (c *Control) CheckAdvance() error {
	if c.Hold {
		return &Reason{Kind: HoldUnacknowledged}
	}
	return nil
}

// Acknowledge lifts the hold and restarts the cap. A pending hold for the
// next claim after a yield stays. It is the effect of an acknowledgement
// without the control receipt that records it.
func (c *Control) Acknowledge() { c.Hold, c.SinceAck = false, 0 }
