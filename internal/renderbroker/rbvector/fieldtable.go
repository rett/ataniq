package rbvector

import "strings"

// The durable-field table of formats.md section 1, encoded as data. Every row
// of the vendored table is a row here, in the same order, and TestFieldTable
// parses the vendored table and compares it with this one, so the two cannot
// drift. The after-event checks (checks.go) build the witnessed summary, the
// entry digest, the policy and the derived copies from these rows.

type (
	domainName string
	fieldClass string
)

const (
	inStore   domainName = "store"
	inWitness domainName = "witness"

	// witnessed: the witness holds it, or commits to it through current.entry.
	witnessed fieldClass = "witnessed"
	// derived: recomputed from witnessed data.
	derived fieldClass = "derived"
	// auditOnly: never decides an outcome.
	auditOnly fieldClass = "audit-only"
	// authority: the witness's own fields.
	authority fieldClass = "authority"
)

// A durableField is one row. A path is dotted from the domain's root: "*"
// stands for any key of a dictionary and "[]" for any element of an array.
type durableField struct {
	path   string
	domain domainName
	class  fieldClass
	// through lists the witness keys a witnessed field is committed through,
	// as the table's "Witnessed as" column names them: a global witness key
	// ("policy", "envelopes") or a summary key ("current.entry").
	through []string
	// from lists the fields a derived field is recomputed from, each as
	// "domain:path" naming another row.
	from []string
}

func via(keys ...string) []string { return keys }

// viaEntry is the column value of every field committed only through entry.
var viaEntry = via("current.entry")

var durableFields = []durableField{
	{"config", inStore, witnessed, via("policy"), nil},
	{"qualifications", inStore, witnessed, via("policy"), nil},
	{"last_time", inStore, auditOnly, nil, nil},
	{"fenced", inStore, derived, nil, []string{"witness:envelopes", "store:envelopes"}},
	{"audit", inStore, auditOnly, nil, nil},
	{"envelopes", inStore, witnessed, via("envelopes"), nil},
	{"envelopes.*.envelope", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.owner_pin", inStore, witnessed, via("current.entry", "owner_pin"), nil},
	{"envelopes.*.digest", inStore, witnessed, via("current.digest", "current.entry"), nil},
	{"envelopes.*.registered_at", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.receipts", inStore, witnessed, via("current.head", "current.entry"), nil},
	{"envelopes.*.stopped", inStore, witnessed, via("current.stops"), nil},
	{"envelopes.*.stopped[].code", inStore, witnessed, via("current.stops"), nil},
	{"envelopes.*.stopped[].sequence", inStore, witnessed, via("current.stops"), nil},
	{"envelopes.*.stopped[].by", inStore, derived, nil, []string{"store:envelopes.*.receipts"}},
	{"envelopes.*.counters", inStore, witnessed, via("current.counters"), nil},
	{"envelopes.*.stop_notices", inStore, witnessed, via("current.notices", "current.entry"), nil},
	{"envelopes.*.release_plans", inStore, witnessed, via("current.plans", "current.entry"), nil},
	{"envelopes.*.release_plans.*.owner_record", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.release_plans.*.attempts", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.release_plans.*.release", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.release_plans.*.receipts", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.release_plans.*.digest", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.owner_records", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.reconciles", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.conflicts", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.intents", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.terminal", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.owner_slot_used", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.evidence_bytes", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.output_bytes", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.bucket", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.quarantined", inStore, derived, nil, []string{"witness:envelopes.*.quarantine"}},
	{"envelopes.*.retired", inStore, derived, nil, []string{"witness:envelopes.*.retired"}},
	{"envelopes.*.attempts.*.attempt_id", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.intent_id", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.launch_sha256", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.request", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.packs", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.model", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.slots", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.slot_types", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.declared", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.derived", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.reserved", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.called", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.origin", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.body_b64", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.shape", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.qualification", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.snapshot", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.epoch", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.phase", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.rev", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.job_id", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.http_status", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.ready_at", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.result_urls", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.readings", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.evidence_exhausted", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.outputs", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.outputs.*.sha256", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.outputs.*.media_type", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.outputs.*.size", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.outputs.*.body_b64", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.receipts", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.slots_left", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.pub_pending", inStore, witnessed, viaEntry, nil},
	{"envelopes.*.attempts.*.repeat_intent", inStore, witnessed, viaEntry, nil},
	{"version", inWitness, authority, nil, nil},
	{"generation", inWitness, authority, nil, nil},
	{"last_time", inWitness, authority, nil, nil},
	{"audit", inWitness, authority, nil, nil},
	{"policy", inWitness, authority, nil, nil},
	{"policy.config", inWitness, authority, nil, nil},
	{"policy.qualifications", inWitness, authority, nil, nil},
	{"envelopes", inWitness, authority, nil, nil},
	{"envelopes.*.current", inWitness, authority, nil, nil},
	{"envelopes.*.current.digest", inWitness, authority, nil, nil},
	{"envelopes.*.current.head", inWitness, authority, nil, nil},
	{"envelopes.*.current.counters", inWitness, authority, nil, nil},
	{"envelopes.*.current.stops", inWitness, authority, nil, nil},
	{"envelopes.*.current.notices", inWitness, authority, nil, nil},
	{"envelopes.*.current.plans", inWitness, authority, nil, nil},
	{"envelopes.*.current.entry", inWitness, authority, nil, nil},
	{"envelopes.*.current.committed", inWitness, authority, nil, nil},
	{"envelopes.*.previous", inWitness, authority, nil, nil},
	{"envelopes.*.previous.digest", inWitness, authority, nil, nil},
	{"envelopes.*.previous.head", inWitness, authority, nil, nil},
	{"envelopes.*.previous.counters", inWitness, authority, nil, nil},
	{"envelopes.*.previous.stops", inWitness, authority, nil, nil},
	{"envelopes.*.previous.notices", inWitness, authority, nil, nil},
	{"envelopes.*.previous.plans", inWitness, authority, nil, nil},
	{"envelopes.*.previous.entry", inWitness, authority, nil, nil},
	{"envelopes.*.previous.committed", inWitness, authority, nil, nil},
	{"envelopes.*.quarantine", inWitness, authority, nil, nil},
	{"envelopes.*.pending_release", inWitness, authority, nil, nil},
	{"envelopes.*.pending_release.owner_record", inWitness, authority, nil, nil},
	{"envelopes.*.pending_release.plan_digest", inWitness, authority, nil, nil},
	{"envelopes.*.pending_release.final", inWitness, authority, nil, nil},
	{"envelopes.*.pending_release.frozen", inWitness, authority, nil, nil},
	{"envelopes.*.retired", inWitness, authority, nil, nil},
	{"envelopes.*.owner_pin", inWitness, authority, nil, nil},
}

// childFields returns the rows of one domain directly below parent ("" for
// the domain's root), keyed by member name.
func childFields(domain domainName, parent string) map[string]durableField {
	rows := map[string]durableField{}
	for _, f := range durableFields {
		if f.domain != domain {
			continue
		}
		p, name := "", f.path
		if i := strings.LastIndex(f.path, "."); i >= 0 {
			p, name = f.path[:i], f.path[i+1:]
		}
		if p == parent && !strings.Contains(name, "[]") {
			rows[name] = f
		}
	}
	return rows
}

// copyMembers are the store entry's copies of the witness: the derived rows
// recomputed from a witness field.
func copyMembers() map[string]durableField {
	copies := map[string]durableField{}
	for name, f := range childFields(inStore, "envelopes.*") {
		if f.class == derived && len(f.from) == 1 && strings.HasPrefix(f.from[0], "witness:envelopes.*.") {
			copies[name] = f
		}
	}
	return copies
}
