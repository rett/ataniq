package witnessd

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbstate"
)

// The kinds of journal mark.
const (
	// MarkGenesis records the first document of an empty witness.
	MarkGenesis = "genesis"
	// MarkPrepare records a change: the prepared summaries of a write, or a
	// change that names no envelope.
	MarkPrepare = "prepare"
	// MarkCommit marks prepared summaries committed, and changes nothing
	// else.
	MarkCommit = "commit"
	// MarkGeneration raises the instance generation by one.
	MarkGeneration = "generation"
	// MarkAbandon records, at an open, that the last change never reached
	// the document, and names the document as it is.
	MarkAbandon = "abandon"
	// MarkAmend records an owner's offline replacement of the document
	// (Amend).
	MarkAmend = "amend"
)

var markKinds = map[string]bool{MarkGenesis: true, MarkPrepare: true, MarkCommit: true, MarkGeneration: true,
	MarkAbandon: true, MarkAmend: true}

// ErrHistory refuses a change that would rewrite the witness's history.
// Nothing is written.
var ErrHistory = errors.New("witnessd: the change would rewrite the witness's history")

func history(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrHistory, fmt.Sprintf(format, a...))
}

// digest is the sha256 of a document's bytes, "" for none.
func digest(wire []byte) string {
	if wire == nil {
		return ""
	}
	return rbjson.ByteDigest(wire)
}

// parse reads a witness document, which must be canonical.
func parse(wire []byte) (*rbstate.WitnessDoc, error) {
	w, err := rbstate.ParseWitness(wire)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMalformed, err)
	}
	return w, nil
}

// checkGenesis accepts only a new broker's witness: generation 1, no clock
// floor, audit 0 and no envelope.
func checkGenesis(next *rbstate.WitnessDoc) error {
	switch {
	case next.Generation != 1:
		return history("a first document has generation %d, not 1", next.Generation)
	case next.LastTime != nil:
		return history("a first document has a clock floor")
	case next.Audit != 0:
		return history("a first document has audit sequence %d", next.Audit)
	case len(next.Envelopes) != 0:
		return history("a first document holds %d envelopes", len(next.Envelopes))
	}
	return nil
}

// checkChange refuses a change from cur to next that would rewrite history.
// The generation is compared by the caller: a prepare and a commit keep it,
// an amendment never lowers it. Beyond the clock floor and the audit
// sequence, every witnessed envelope is held to the rules of checkEntry and
// every envelope the change witnesses for the first time to those of
// checkNew, and every successor the change binds to those of checkBindings.
// The rules are those of rbstate's writes (the package comment
// lists them with the write each allowed change comes from).
func checkChange(cur, next *rbstate.WitnessDoc, proof receiptProof) error {
	if cur.LastTime != nil && (next.LastTime == nil || rbstate.Behind(cur, *next.LastTime)) {
		return history("the clock floor would go back")
	}
	if next.Audit < cur.Audit {
		return history("the audit sequence would go back from %d to %d", cur.Audit, next.Audit)
	}
	for _, id := range slices.Sorted(maps.Keys(cur.Envelopes)) {
		cwe, nwe := cur.Envelopes[id], next.Envelopes[id]
		switch {
		case nwe == nil:
			return history("envelope %s would be removed", id)
		case sameJSON(cwe, nwe):
			continue
		}
		if err := checkEntry(cur, next, id, cwe, nwe, proof); err != nil {
			return err
		}
	}
	for _, id := range slices.Sorted(maps.Keys(next.Envelopes)) {
		if _, ok := cur.Envelopes[id]; ok {
			continue
		}
		entry := next.Envelopes[id]
		if entry == nil {
			return history("envelope %s has no entry", id)
		}
		if err := checkNew(next, id, entry); err != nil {
			return err
		}
		if entry.Current != nil {
			if err := proof.successor(id, nil, entry.Current); err != nil {
				return history("envelope %s: %v", id, err)
			}
		}
	}
	if len(proof.receipts) != 0 || len(proof.unusedOwners) != 0 {
		return history("evidence outside a receipt extension")
	}
	return proof.ownerRefusal(checkBindings(cur, next), rbrecord.StoreStale)
}

// checkEntry holds the witnessed envelope id, cwe in cur, to the changes
// rbstate makes of it in next (nwe):
//
//   - the last committed summary (lastCommitted) is kept byte for byte, or
//     replaced by a later one, which holds as a successor of it
//     (successor), in one of two ways only: the prepared current summary
//     marked committed, unchanged otherwise (the commit of the three-step
//     write, rbstate write.go and commitStartup, and the startup's step 4,
//     which marks committed a prepared summary the store holds, startup.go
//     check); or the final summary of the pending release, committed (the
//     release's phase 3, release.go commitRelease, and a startup that finds
//     the release completed, recover_release.go resolvePending). A summary
//     marked committed any other way, a committed summary dropped and one
//     replaced at the same receipt or with less spent are refused;
//   - a prepared current summary has the last committed summary, or none
//     when there is none, as its previous one, and a new one holds as its
//     successor (CommitEnvelope and the startup's recovery,
//     recover_attempt.go recoverAttempts, keep the summary before it as
//     previous). A committed current summary keeps as previous the one it
//     had, the current one before it (the release's phase 3 and
//     resolvePending) or none (the startup's roll-back of a prepared
//     summary to the committed one before it, startup.go check);
//   - a quarantine stays as it is, except when the change completes the
//     pending release (phase 3 clears it, and a startup that completes it
//     may then quarantine anew). A new quarantine, which only freezes, is
//     the startup's (startup.go quarantine);
//   - a pending release is recorded only on a quarantined envelope with its
//     summaries unchanged and a final summary that holds as a successor of
//     the current one, has a new receipt (its OWNER_RELEASED) and records
//     the release's plan under its owner record, which no witnessed summary
//     has planned (the release's phase 1, releasePlanned); it is then
//     cleared, completed or dropped (resolvePending), and never replaced;
//   - a retirement is kept (checkRetirement), and a new one binds a
//     successor as commitSuccessor does (checkBindings).
func checkEntry(cur, next *rbstate.WitnessDoc, id string, cwe, nwe *rbstate.WitnessEntry, proof receiptProof) error {
	refuse := func(format string, a ...any) error {
		return history("envelope %s: %s", id, fmt.Sprintf(format, a...))
	}
	if !sameJSON(cwe.OwnerPin, nwe.OwnerPin) {
		return refuse("its accepting owner pin would change")
	}
	last, now := lastCommitted(cwe), lastCommitted(nwe)
	completed := false
	switch {
	case sameJSON(now, last):
		// The committed summary is kept.
	case now == nil:
		return refuse("its committed summary at %s would be dropped", headName(last))
	case cwe.Current != nil && !cwe.Current.Committed && sameAside(now, cwe.Current):
		// The prepared summary marked committed: the commit of the
		// three-step write, or the startup's step 4.
		if err := successor(last, now); err != nil {
			return refuse("the summary marked committed: %v", err)
		}
	case cwe.PendingRelease != nil && nwe.PendingRelease == nil && releaseFinal(cwe.PendingRelease, now):
		// The pending release's final summary: its phase 3, or a startup
		// that finds it completed. Its phase 1 held it as a successor of
		// the current summary; it is held again here.
		completed = true
		if err := successor(last, now); err != nil {
			return refuse("the release's final summary: %v", err)
		}
		if err := successor(cwe.Current, now); err != nil {
			return refuse("the release's final summary: %v", err)
		}
	case last != nil:
		return refuse("its committed summary at %s would be replaced by one at %s that is neither its prepared summary nor its release's final summary",
			headName(last), headName(now))
	default:
		return refuse("a summary would be marked committed without its prepare")
	}

	switch {
	case nwe.Current == nil:
		if nwe.Previous != nil {
			return refuse("a previous summary would stand with no current one")
		}
	case !nwe.Current.Committed:
		if nwe.Previous != nil && !nwe.Previous.Committed {
			return refuse("its prepared summary would have a previous summary that is not committed")
		}
		// The previous summary is now the last committed one, which the
		// switch above allowed; a new prepared summary must follow it.
		if !sameJSON(nwe.Current, cwe.Current) {
			if err := proof.successor(id, now, nwe.Current); err != nil {
				return refuse("its prepared summary: %v", err)
			}
		}
	default:
		if nwe.Previous != nil && !sameJSON(nwe.Previous, cwe.Previous) &&
			!sameJSON(nwe.Previous, cwe.Current) {
			return refuse("its previous summary would be replaced")
		}
	}

	if cwe.Quarantine != nil && !completed && (nwe.Quarantine == nil || *nwe.Quarantine != *cwe.Quarantine) {
		return refuse("its quarantine %s would be lifted or changed outside a completed release", *cwe.Quarantine)
	}

	switch {
	case cwe.PendingRelease == nil && nwe.PendingRelease != nil:
		// The release's phase 1: the quarantine stays in force and the
		// summaries are as the release read them.
		switch {
		case cwe.Quarantine == nil:
			return refuse("a release would be pending on an envelope the witness does not quarantine")
		case cwe.Current == nil || !sameJSON(nwe.Current, cwe.Current) || !sameJSON(nwe.Previous, cwe.Previous):
			return refuse("a release would be recorded with other summaries than the witnessed ones")
		}
		final, err := pendingFinal(nwe.PendingRelease)
		if err != nil {
			return refuse("the pending release's final state does not read: %v", err)
		}
		if err := releasePlanned(cwe.Current, last, nwe.PendingRelease, &final.Summary); err != nil {
			return refuse("the pending release's final summary: %v", err)
		}
		raw := proof.receipts[id]
		if err := proof.successor(id, last, &final.Summary); err != nil {
			return refuse("the pending release's final summary: %v", err)
		}
		// The supplied suffix starts at the last committed head. If the
		// release was planned over a prepared current summary, it must
		// also extend that head and keep its stop transitions.
		if cwe.Current != last {
			count := final.Summary.Head.Sequence - headSequence(cwe.Current)
			if count < 1 || count > int64(len(raw)) {
				return refuse("missing receipts after the prepared head")
			}
			if err := proof.checkExtension(id, cwe.Current, &final.Summary, raw[int64(len(raw))-count:]); err != nil {
				return refuse("the pending release's prepared base: %v", err)
			}
		}
	case cwe.PendingRelease != nil && nwe.PendingRelease != nil && !sameJSON(cwe.PendingRelease, nwe.PendingRelease):
		return refuse("its pending release would be replaced")
	}

	return proof.ownerRefusal(checkRetirement(cur, next, id, cwe.Retired, nwe.Retired), rbrecord.StoreStale)
}

// Only a prepare carrying owner evidence can receive a non-halting refusal.
// The same disagreement on an ordinary write is a history failure.
func (p receiptProof) ownerRefusal(err error, code rbrecord.Code) error {
	if err == nil || !p.hasOwnerEvidence {
		return err
	}
	return fmt.Errorf("%w: %w", err, rbstate.WitnessRefusal(code))
}

// checkNew holds an envelope id the change witnesses for the first time to
// the entries rbstate creates: a prepared summary with no previous one (a
// registration, CommitEnvelope), a quarantine alone (a startup that
// quarantines a store entry the witness does not hold, startup.go
// quarantine) or a committed summary with no previous one for a successor
// the change binds as such (commitSuccessor retires its predecessor, and
// the stranded successor it replaces, by it). A new entry is never retired
// and holds no pending release.
func checkNew(next *rbstate.WitnessDoc, id string, nwe *rbstate.WitnessEntry) error {
	switch {
	case nwe.Retired != nil:
		return history("envelope %s would be witnessed retired from the start", id)
	case nwe.PendingRelease != nil:
		return history("envelope %s would be witnessed with a pending release from the start", id)
	case nwe.Previous != nil:
		return history("envelope %s would be witnessed with a previous summary from the start", id)
	case nwe.Current != nil && nwe.Current.Committed && !bindsSuccessor(next, id):
		return history("envelope %s: a summary would be marked committed without its prepare", id)
	}
	return nil
}

// bindsSuccessor tells whether next retires an envelope by id.
func bindsSuccessor(next *rbstate.WitnessDoc, id string) bool {
	for _, we := range next.Envelopes {
		if we.Retired != nil && *we.Retired == id {
			return true
		}
	}
	return false
}

// checkRetirement holds the retirement of envelope id, was in cur and now
// in next, to the one write that sets one, commitSuccessor (rbstate
// successor.go): a retirement is never lifted; a new one names a successor
// the change witnesses for the first time, with its committed summary; and
// it moves only when that successor replaces a stranded one (successor
// check 2, vector 66i): the old successor is stranded in cur (stranded) and
// next retires it by the new one, as commitSuccessor does. The witness
// cannot see the store, so the store side of stranded (no store entry for
// the old successor) is the broker's to check.
func checkRetirement(cur, next *rbstate.WitnessDoc, id string, was, now *string) error {
	switch {
	case was == nil && now == nil:
		return nil
	case now == nil:
		return history("envelope %s: its retirement by %s would be lifted", id, *was)
	case was != nil && *was == *now:
		return nil
	}
	by := *now
	if _, before := cur.Envelopes[by]; before {
		return history("envelope %s: it would be retired by %s, which the witness already holds", id, by)
	}
	if sw := next.Envelopes[by]; sw == nil || sw.Current == nil || !sw.Current.Committed {
		return history("envelope %s: it would be retired by %s, which the change does not witness as a committed successor", id, by)
	}
	if was == nil {
		return nil
	}
	old := *was
	if !stranded(cur, old) {
		return history("envelope %s: its successor %s would be replaced by %s while it is live", id, old, by)
	}
	if ow := next.Envelopes[old]; ow == nil || ow.Retired == nil || *ow.Retired != by {
		return history("envelope %s: its successor %s would be replaced by %s without being retired by it", id, old, by)
	}
	return nil
}

// checkBindings holds each successor the change binds, an id that a
// retirement names anew, to the one write that binds one, commitSuccessor
// after rbstate's checkSuccessor (successor.go): it retires exactly one
// predecessor, which the witness holds with a summary, quarantines and
// holds no pending release for, before and after the change; and besides
// it at most one envelope, the stranded successor the predecessor was bound
// to, which it replaces (vector 66i). An envelope that is stranded in cur
// and was the binding of another envelope the successor retires is that
// replaced successor; every other envelope it retires is a predecessor.
func checkBindings(cur, next *rbstate.WitnessDoc) error {
	retires := map[string][]string{}
	for _, id := range slices.Sorted(maps.Keys(next.Envelopes)) {
		now := next.Envelopes[id].Retired
		if now == nil {
			continue
		}
		if cwe := cur.Envelopes[id]; cwe != nil && cwe.Retired != nil && *cwe.Retired == *now {
			continue
		}
		retires[*now] = append(retires[*now], id)
	}
	for _, by := range slices.Sorted(maps.Keys(retires)) {
		ids := retires[by]
		replaced := func(id string) bool {
			if !stranded(cur, id) {
				return false
			}
			for _, other := range ids {
				if cwe := cur.Envelopes[other]; cwe != nil && cwe.Retired != nil && *cwe.Retired == id {
					return true
				}
			}
			return false
		}
		var predecessors []string
		for _, id := range ids {
			if !replaced(id) {
				predecessors = append(predecessors, id)
			}
		}
		if len(predecessors) != 1 {
			return history("successor %s would retire %d predecessors (%v), not one", by, len(predecessors), predecessors)
		}
		pid := predecessors[0]
		cwe, nwe := cur.Envelopes[pid], next.Envelopes[pid]
		switch {
		case cwe == nil || cwe.Current == nil:
			return history("envelope %s: it would be retired by %s with no witnessed summary", pid, by)
		case cwe.Quarantine == nil || nwe.Quarantine == nil:
			return history("envelope %s: it would be retired by %s while the witness does not quarantine it", pid, by)
		case cwe.PendingRelease != nil || nwe.PendingRelease != nil:
			return history("envelope %s: it would be retired by %s while a release is pending on it", pid, by)
		}
		if len(ids) > 2 {
			return history("successor %s would retire %d envelopes: a predecessor and at most its stranded successor", by, len(ids))
		}
	}
	return nil
}

// stranded is the witness's side of rbstate's stranded: the successor sid is
// witnessed, neither retired nor pending a release, and its last committed
// summary has no receipt head and zero counters.
func stranded(w *rbstate.WitnessDoc, sid string) bool {
	sw := w.Envelopes[sid]
	if sw == nil || sw.Quarantine == nil || sw.Retired != nil || sw.PendingRelease != nil {
		return false
	}
	last := lastCommitted(sw)
	return last != nil && last.Head == nil && last.Counters == rbrecord.Counters{}
}

// successor tells why next is not a summary rbstate can commit after base,
// nil when it is (or when there is no base). rbstate's writes change a
// summary only so:
//   - the envelope record it binds (Digest) never changes;
//   - the receipt head never goes back or goes away, and a head at the same
//     sequence is the same receipt;
//   - calls and settled units never decrease;
//   - without a new receipt, settled units stay as they are, the open
//     reservation never decreases (an admission raises both calls and the
//     reservation with no receipt; every settlement, refusal, release and
//     reconciliation appends one) and no stop is lifted (a reconciliation
//     or a release lifts one with its receipt);
//   - stop notices and release plans are only added: each one witnessed
//     stays with its value.
//
// Previously prepared summaries have already supplied their receipts.
func successor(base, next *rbstate.Summary) error {
	if base == nil {
		return nil
	}
	switch {
	case next.Digest != base.Digest:
		return errors.New("it binds another envelope record")
	case base.Head != nil && next.Head == nil:
		return fmt.Errorf("its receipt head %d would be dropped", base.Head.Sequence)
	case base.Head != nil && next.Head.Sequence < base.Head.Sequence:
		return fmt.Errorf("its receipt head would go back from %d to %d", base.Head.Sequence, next.Head.Sequence)
	case base.Head != nil && next.Head.Sequence == base.Head.Sequence && next.Head.SHA256 != base.Head.SHA256:
		return fmt.Errorf("another receipt would stand at the witnessed head %d", base.Head.Sequence)
	}
	rises := next.Head != nil && (base.Head == nil || next.Head.Sequence > base.Head.Sequence)
	b, n := base.Counters, next.Counters
	switch {
	case n.Calls < b.Calls:
		return fmt.Errorf("its calls would go back from %d to %d", b.Calls, n.Calls)
	case n.Settled < b.Settled:
		return fmt.Errorf("its settled units would go back from %d to %d", b.Settled, n.Settled)
	case !rises && n.Settled != b.Settled:
		return errors.New("its settled units would change with no new receipt")
	case !rises && n.ReservedOpen < b.ReservedOpen:
		return errors.New("its open reservation would be released with no new receipt")
	}
	if !rises {
		kept := map[rbstate.Pair]bool{}
		for _, p := range next.Stops {
			kept[p] = true
		}
		for _, p := range base.Stops {
			if !kept[p] {
				return fmt.Errorf("its stop %s at %d would be lifted with no new receipt", p.Value, p.Sequence)
			}
		}
	}
	for k, v := range base.Notices {
		if w, ok := next.Notices[k]; !ok || w != v {
			return fmt.Errorf("its stop notice %s would be dropped or changed", k)
		}
	}
	for k, v := range base.Plans {
		if w, ok := next.Plans[k]; !ok || w != v {
			return fmt.Errorf("its release plan %s would be dropped or changed", k)
		}
	}
	return nil
}

// receiptProof consumes the evidence only when a prepare first proposes a head.
type receiptProof struct {
	hasOwnerEvidence bool
	key              ed25519.PublicKey
	receipts         map[string][]json.RawMessage
	owners           map[string]json.RawMessage
	unusedOwners     map[string]json.RawMessage
}

func newProof(key ed25519.PublicKey, ev rbstate.Evidence) receiptProof {
	return receiptProof{
		hasOwnerEvidence: ev.Registration != nil || len(ev.OwnerRecords) != 0,
		key:              key,
		receipts:         maps.Clone(ev.Receipts),
		owners:           ev.OwnerRecords,
		unusedOwners:     maps.Clone(ev.OwnerRecords),
	}
}

func (p receiptProof) successor(id string, base, next *rbstate.Summary) error {
	if err := p.checkExtension(id, base, next, p.receipts[id]); err != nil {
		return err
	}
	if next.Head != nil && next.Head.Sequence > headSequence(base) {
		delete(p.receipts, id)
	}
	return nil
}

func headSequence(s *rbstate.Summary) int64 {
	if s == nil || s.Head == nil {
		return 0
	}
	return s.Head.Sequence
}

func (p receiptProof) checkExtension(id string, base, next *rbstate.Summary, raw []json.RawMessage) error {
	if err := successor(base, next); err != nil {
		return err
	}
	var head *rbstate.Head
	var stops []rbstate.Stop
	seq := headSequence(base)
	if base != nil {
		head = base.Head
	}
	if next.Head == nil || (head != nil && next.Head.Sequence == seq) {
		return nil
	}
	if next.Head.Sequence <= seq || int64(len(raw)) != next.Head.Sequence-seq {
		return errors.New("receipt count does not match the head advance")
	}
	if base != nil {
		for _, pair := range base.Stops {
			stops = append(stops, rbstate.Stop{Sequence: pair.Sequence, Code: pair.Value})
		}
	}
	entry := rbstate.Entry{Receipts: raw, OwnerRecords: p.owners}
	end, cumulative, stops, err := rbstate.ExtendChain(id, next.Digest, head, stops, &entry, p.verify)
	if err != nil {
		return err
	}
	if *end != *next.Head || cumulative != next.Counters {
		return errors.New("receipt head or cumulative counters disagree with the summary")
	}
	if len(stops) != len(next.Stops) {
		return errors.New("unresolved stops disagree with the summary")
	}
	for i, stop := range stops {
		if (rbstate.Pair{Sequence: stop.Sequence, Value: stop.Code}) != next.Stops[i] {
			return errors.New("unresolved stops disagree with the summary")
		}
	}
	return nil
}

func (p receiptProof) verify(raw json.RawMessage, receipt *rbrecord.Receipt) error {
	if err := receipt.VerifySignature(p.key, raw); err != nil {
		return err
	}
	if name := receipt.OwnerRecordSHA256; name != nil {
		digest, err := rbjson.RecordDigest(p.owners[string(*name)])
		if err != nil || digest != string(*name) {
			return errors.New("missing or mismatched owner record")
		}
		delete(p.unusedOwners, string(*name))
	}
	return nil
}

// lastCommitted is the entry's last committed summary, as rbstate reads it
// (successor.go lastCommitted): the current one when committed, otherwise
// the previous one when that is committed, or nil.
func lastCommitted(we *rbstate.WitnessEntry) *rbstate.Summary {
	switch {
	case we == nil || we.Current == nil:
		return nil
	case we.Current.Committed:
		return we.Current
	case we.Previous != nil && we.Previous.Committed:
		return we.Previous
	}
	return nil
}

// headName names a summary's receipt head for a refusal.
func headName(s *rbstate.Summary) string {
	switch {
	case s == nil:
		return "none"
	case s.Head == nil:
		return "no receipt"
	}
	return fmt.Sprintf("receipt %d", s.Head.Sequence)
}

// releasePlanned tells why final, the final summary of the pending release
// pr recorded over the current summary current and the last committed one
// last, is not one rbstate's release plans, nil when it is: the release
// appends its OWNER_RELEASED receipt, so the head rises past both, and it
// records Plans[owner_record] = plan_digest, under an owner record neither
// summary has planned (a record whose plan is witnessed replays and writes
// nothing).
func releasePlanned(current, last *rbstate.Summary, pr *rbstate.PendingRelease, final *rbstate.Summary) error {
	for _, base := range []*rbstate.Summary{current, last} {
		if base == nil {
			continue
		}
		if final.Head == nil || (base.Head != nil && final.Head.Sequence <= base.Head.Sequence) {
			return errors.New("it has no new receipt: a release appends its OWNER_RELEASED receipt")
		}
		if _, ok := base.Plans[pr.OwnerRecord]; ok {
			return fmt.Errorf("the owner record %s already has a witnessed plan", pr.OwnerRecord)
		}
	}
	if plan, ok := final.Plans[pr.OwnerRecord]; !ok || plan != pr.PlanDigest {
		return fmt.Errorf("it does not record the plan %s under the owner record %s", pr.PlanDigest, pr.OwnerRecord)
	}
	return nil
}

// pendingFinal reads the final state a pending release commits to.
func pendingFinal(pr *rbstate.PendingRelease) (*rbstate.ReleaseState, error) {
	var st rbstate.ReleaseState
	d := json.NewDecoder(bytes.NewReader(pr.Final))
	d.DisallowUnknownFields()
	if err := d.Decode(&st); err != nil {
		return nil, err
	}
	if d.More() {
		return nil, errors.New("trailing data")
	}
	return &st, nil
}

// releaseFinal tells whether s is the final summary of the pending release
// pr, committed.
func releaseFinal(pr *rbstate.PendingRelease, s *rbstate.Summary) bool {
	final, err := pendingFinal(pr)
	return err == nil && s.Committed && sameAside(s, &final.Summary)
}

// sameJSON compares two values by their canonical JSON; a value that does
// not encode equals nothing.
func sameJSON(a, b any) bool {
	x, err1 := canonicalJSON(a)
	y, err2 := canonicalJSON(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

func canonicalJSON(v any) ([]byte, error) {
	raw, err := json.Marshal(map[string]any{"v": v})
	if err != nil {
		return nil, err
	}
	return rbjson.Canonicalize(raw)
}

// sameAside compares two summaries with the committed mark aside.
func sameAside(a, b *rbstate.Summary) bool {
	if a == nil || b == nil {
		return a == b
	}
	x, y := *a, *b
	x.Committed, y.Committed = false, false
	return sameJSON(x, y)
}

// isCommit tells whether next is cur with at least one prepared current
// summary marked committed and nothing else changed.
func isCommit(curWire []byte, cur, next *rbstate.WitnessDoc) bool {
	back, err := next.Clone()
	if err != nil {
		return false
	}
	flipped := 0
	for id, nwe := range back.Envelopes {
		cwe := cur.Envelopes[id]
		if cwe == nil || cwe.Current == nil || cwe.Current.Committed || nwe.Current == nil || !nwe.Current.Committed {
			continue
		}
		nwe.Current.Committed = false
		flipped++
	}
	if flipped == 0 {
		return false
	}
	wire, err := back.Encode()
	return err == nil && bytes.Equal(wire, curWire)
}

// raised is cur with the generation raised by one.
func raised(cur *rbstate.WitnessDoc) ([]byte, *rbstate.WitnessDoc, error) {
	next, err := cur.Clone()
	if err != nil {
		return nil, nil, err
	}
	next.Generation++
	wire, err := next.Encode()
	if err != nil {
		return nil, nil, err
	}
	return wire, next, nil
}

// isGeneration tells whether next is cur with only the generation raised by
// one.
func isGeneration(curWire []byte, cur, next *rbstate.WitnessDoc, nextWire []byte) bool {
	if next.Generation != cur.Generation+1 {
		return false
	}
	want, _, err := raised(cur)
	return err == nil && bytes.Equal(want, nextWire)
}

// classify names the request that turns the witness cur into next: genesis
// on an empty witness, generation, commit or prepare.
func classify(curWire []byte, cur *rbstate.WitnessDoc, nextWire []byte, next *rbstate.WitnessDoc) string {
	switch {
	case curWire == nil:
		return MarkGenesis
	case isGeneration(curWire, cur, next, nextWire):
		return MarkGeneration
	case isCommit(curWire, cur, next):
		return MarkCommit
	}
	return MarkPrepare
}
