package rbvector

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// After-event checks that close conformance backlog rows of formats.md
// section 14 (R12-Low-6, R14-4, R14-11 and R14-12). They run after the
// checks of checks.go, under their own names, on the same transitions:
// CheckAfter calls backlogChecks once per event.
//
//   - startup-agreement (R12-Low-6): a successful startup, or the step that
//     restores the policy and runs the deferred startup checks, leaves every
//     envelope it does not freeze agreeing with the witness, with no
//     exception for an envelope it left untouched.
//   - bucket-bound (R14-4): the rate-bucket bound of checks.go applied to
//     the answers it leaves out: answers with receipts, startups and
//     crashes.
//   - unnamed-envelope (R14-11): an answer that appends no receipt leaves
//     every envelope the event does not name byte-identical, store entry and
//     witness entry.
//   - poll-whitelist (R14-12): a polling answer to a status poll, a
//     completion or an execution changes only the polled attempt's phase,
//     revision, status, readings, job id, ready time and result addresses
//     (and the clock floor and the witnessed summary that commit them).
var r14Checks = []afterCheck{
	{"startup-agreement", checkStartupAgreement},
	{"bucket-bound", checkBucketBound},
	{"unnamed-envelope", checkUnnamedEnvelope},
	{"poll-whitelist", checkPollWhitelist},
}

// backlogChecks runs the backlog checks on one decoded event and names each
// failure after its check, as CheckAfter does for its own.
func backlogChecks(x *transition) []error {
	var errs []error
	for _, c := range r14Checks {
		if err := c.check(x); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", c.name, err))
		}
	}
	return errs
}

// policyAgrees tells whether a view's store policy equals its witnessed one.
func (v view) policyAgrees() bool {
	want, err := policyOf(v.store)
	return err == nil && same(want, v.witness["policy"])
}

// The startup agreement rule (backlog R12-Low-6). A startup that comes up
// has compared every envelope with the witness and frozen each one that
// disagrees (section 7.4), so every envelope it leaves unfrozen agrees,
// whether or not the startup wrote it: the field table's exception for an
// untouched disagreement covers run-time events, not the comparison a
// startup exists to make. While the policy disagrees the per-envelope
// checks are deferred (section 1); the step that restores agreement, a
// qualification or an operator change, runs them, and the rule holds after
// it (vectors 69d, 70c).
func checkStartupAgreement(x *transition) error {
	restores := (x.Event.Kind == "qualify" || x.Event.Kind == "operator") && x.Answer.Answer != "error" &&
		!x.before.policyAgrees()
	if !(x.startup() || restores) || !x.Up() || !x.after.policyAgrees() {
		return nil
	}
	var errs []error
	for _, id := range ids(x.after.store) {
		we := x.after.witnessEntry(id)
		if frozen(we) {
			continue
		}
		if err := summaryAgrees(id, x.after.storeEntry(id), we); err != nil {
			errs = append(errs, fmt.Errorf("envelope %s: %w", id, err))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("the startup checks left an unfrozen envelope disagreeing with the witness: %w", err)
	}
	return nil
}

// The bucket bound on every answer (backlog R14-4). checkRateBucket asserts
// tokens after <= min(burst, tokens before + refill) - decisions, with the
// bucket time moving forward only and never past the event, on answers that
// append no receipt. This check asserts the same bound on the other answers
// of the broker: answers with receipts, startups and crashes. A launch that
// writes a bucket took exactly one decision; no other event takes one.
func checkBucketBound(x *transition) error {
	if x.effects() || (x.startup() && !x.Up()) {
		return nil
	}
	return bucketBound(x, func(string) int64 {
		if x.Event.Kind == "launch" {
			return 1
		}
		return 0
	})
}

// bucketBound asserts the rate-bucket bound for each envelope whose bucket
// the event changed; decisions tells how many decisions an envelope took.
func bucketBound(x *transition, decisions func(id string) int64) error {
	limits := asObject(asObject(x.before.store["config"])["limits"])
	burst, _ := limits["decision_burst"].(int64)
	perMinute, _ := limits["decisions_per_minute"].(int64)
	now, ok := parseTime(x.Event.Now)
	if !ok {
		return fmt.Errorf("event time %q", x.Event.Now)
	}
	var errs []error
	for _, id := range ids(x.before.store) {
		before, after := x.before.storeEntry(id), x.after.storeEntry(id)
		if after == nil {
			continue
		}
		b, a := asObject(before["bucket"]), asObject(after["bucket"])
		if same(b, a) {
			continue
		}
		bt, ok1 := parseTime(b["time"])
		bk, ok2 := b["tokens"].(int64)
		if !ok1 || !ok2 {
			continue // a bucket as damage left it
		}
		at, ok1 := parseTime(a["time"])
		ak, ok2 := a["tokens"].(int64)
		used := decisions(id)
		switch {
		case !ok1 || !ok2:
			errs = append(errs, fmt.Errorf("envelope %s: bucket %v is not {time, tokens}", id, a))
		case at.Before(bt) || at.After(now):
			errs = append(errs, fmt.Errorf("envelope %s: bucket time moved from %v to %v at %s", id, b["time"], a["time"], x.Event.Now))
		default:
			elapsed := max(0, int64(now.Sub(bt)/time.Second))
			if gained := ak + used - bk; gained > 0 && (ak+used > burst || 60*gained > elapsed*perMinute) {
				errs = append(errs, fmt.Errorf("envelope %s: answer %s took the bucket from %d to %d tokens, consuming %d, in %ds",
					id, x.answered(), bk, ak, used, elapsed))
			}
		}
	}
	return errors.Join(errs...)
}

// namedEnvelopes are the envelope ids an event names: its record's
// envelope binding (or a registration's own id), its envelope_id parameter,
// and, last, the predecessor a successor's registration names. It is empty
// for an event that names no envelope.
func namedEnvelopes(e Event) []string {
	var named []string
	if id := recordEnvelopeID(e); id != "" {
		named = append(named, id)
	}
	if id, ok := e.Params["envelope_id"].(string); ok {
		named = append(named, id)
	}
	if e.Kind == "register" {
		if id, ok := asObject(asObject(e.Params["record"])["predecessor"])["id"].(string); ok {
			named = append(named, id)
		}
	}
	return named
}

// The unnamed-envelope rule (backlog R14-11). An answer that appends no
// receipt writes at most the envelopes its event names: every other
// envelope's store entry and witness entry stay byte-identical. A successor's
// registration names its predecessor, which it retires. When the
// predecessor is already bound to a successor that was lost unused, the new
// successor takes the binding over (section 7.5, vectors 66f and 66m): of
// that lost successor it writes the witnessed retirement alone. An event
// that names no envelope (qualify, operator, complete) is left to the other
// rules.
func checkUnnamedEnvelope(x *transition) error {
	named := namedEnvelopes(x.Event)
	if !x.effects() || len(named) == 0 {
		return nil
	}
	replaced := ""
	if x.Event.Kind == "register" && len(named) == 2 {
		replaced, _ = x.before.witnessEntry(named[1])["retired"].(string)
	}
	all := slices.Concat(ids(x.before.store), ids(x.after.store), ids(x.before.witness), ids(x.after.witness))
	slices.Sort(all)
	var bad []string
	for _, id := range slices.Compact(all) {
		if slices.Contains(named, id) {
			continue
		}
		bad = changes("store/envelopes/"+id+"/", x.before.storeEntry(id), x.after.storeEntry(id), bad)
		bw, aw := x.before.witnessEntry(id), x.after.witnessEntry(id)
		if id == replaced && bw != nil && aw != nil {
			bw, aw = without(bw, "retired"), without(aw, "retired")
		}
		bad = changes("witness/envelopes/"+id+"/", bw, aw, bad)
	}
	if len(bad) > 0 {
		return fmt.Errorf("answer %s naming %s changed another envelope: %s", x.answered(), strings.Join(named, ", "), listed(bad))
	}
	return nil
}

// pollFields are the attempt members a polling answer may change.
var pollFields = []string{"phase", "rev", "http_status", "readings", "job_id", "ready_at", "result_urls"}

// The polling whitelist (backlog R14-12). A polling answer to a status poll,
// a completion or the execution of a deferred admission changes, in the
// store, only the clock floor's copy and the pollFields of one attempt, the
// one the event names when it names one; in the witness, only the clock
// floor and that envelope's summaries. Recording a reading charges the
// evidence budget (section 8): when the attempt's readings change, the
// envelope's evidence_bytes and the attempt's evidence_exhausted latch may
// change with them (vector 24e), and the monotone rule keeps both from going
// back. A launch answered polling admitted its attempt in the same event
// (vectors 59l, 67b, 68), so the whitelist does not apply to it.
func checkPollWhitelist(x *transition) error {
	if x.Answer.Answer != "polling" || (x.Event.Kind != "status" && x.Event.Kind != "complete" && x.Event.Kind != "execute") {
		return nil
	}
	named := namedEnvelopes(x.Event)
	envelope, attempt := "", ""
	if len(named) > 0 {
		envelope = named[0]
	}
	attempt, _ = asObject(x.Event.Params["record"])["attempt_id"].(string)
	if id, ok := x.Event.Params["attempt_id"].(string); ok {
		attempt = id
	}
	// bind fixes the one envelope and attempt the answer may write.
	bind := func(e, a string) bool {
		if (envelope != "" && e != envelope) || (a != "" && attempt != "" && a != attempt) {
			return false
		}
		envelope = e
		if a != "" {
			attempt = a
		}
		return true
	}
	var bad, evidence []string
	read := false
	for _, p := range x.changes() {
		parts := strings.Split(p, "/")
		switch {
		case p == "store/last_time" || p == "witness/last_time":
			continue
		case len(parts) >= 4 && parts[0] == "witness" && parts[1] == "envelopes" &&
			(parts[3] == "current" || parts[3] == "previous") && bind(parts[2], ""):
			continue
		case len(parts) >= 6 && parts[0] == "store" && parts[1] == "envelopes" && parts[3] == "attempts" &&
			slices.Contains(pollFields, parts[5]) && bind(parts[2], parts[4]):
			read = read || parts[5] == "readings"
			continue
		case len(parts) == 4 && parts[0] == "store" && parts[1] == "envelopes" && parts[3] == "evidence_bytes",
			len(parts) == 6 && parts[0] == "store" && parts[1] == "envelopes" && parts[3] == "attempts" && parts[5] == "evidence_exhausted":
			evidence = append(evidence, p)
			continue
		}
		bad = append(bad, p)
	}
	for _, p := range evidence {
		parts := strings.Split(p, "/")
		a := ""
		if len(parts) == 6 {
			a = parts[4]
		}
		if !read || !bind(parts[2], a) {
			bad = append(bad, p)
		}
	}
	if len(bad) > 0 {
		slices.Sort(bad)
		return fmt.Errorf("polling answer changed more than the polled attempt's poll fields: %s", listed(bad))
	}
	return nil
}
