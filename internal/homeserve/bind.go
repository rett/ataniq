package homeserve

import (
	"context"

	"ataniq/internal/activation"
	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/enrollment"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/leadrole"
)

// BindLaunch serves bind-launch. It asks the store to bind: the store answers
// a known request ID from its log first, whatever has changed since, and only
// for a new ID calls the issue function, under its lock, which reads the
// activation record once and judges the conditions of N1 section 1.3 in
// order. The reply is the stored line without its LF.
func (b *Backend) BindLaunch(ctx context.Context, s homegate.Session, req homegate.BindLaunchBody) (homegate.Raw, error) {
	if b.isFenced() {
		return nil, refusedFenced()
	}
	body, err := frame.Marshal(req, frame.MaxFrame)
	if err != nil {
		return nil, refusal(homegate.CodeMalformed, "bind-launch: the request does not encode", false, 0)
	}
	// The record is read under the store lock, after the lookup of the
	// request ID: a record removed, or a waiver expired, while the bind waited
	// for the lock answers this very bind.
	issue := func(v enrollment.IssueView) (launchrec.Record, error) { return b.issue(v, req, b.activation()) }
	line, err := b.cfg.Store.BindLaunch(ctx, enrollment.LaunchRequest{ID: req.RequestID, Body: body}, issue)
	if err != nil {
		return nil, b.refuse(err)
	}
	b.Changed()
	return homegate.Raw(trimLF(line)), nil
}

// request is a bind-launch body decoded and checked for its form.
type request struct {
	key        assignment.Key
	head       assignment.Head
	role       leadrole.Role
	parent     *launchrec.Parent
	decision   *launchrec.Decision
	supersedes *launchrec.Supersedes
}

func malformed(detail string) *homegate.Refusal {
	return refusal(homegate.CodeMalformed, detail, false, 0)
}

// decodeNullable decodes a member that is null or a value; an absent member
// is null.
func decodeNullable[T any](raw homegate.Raw) (*T, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, true
	}
	v := new(T)
	if frame.Unmarshal(raw, v, frame.MaxFrame) != nil {
		return nil, false
	}
	return v, true
}

// form checks the form of the request (step a).
func (b *Backend) form(req homegate.BindLaunchBody) (request, *homegate.Refusal) {
	var q request
	if string(req.Unit) != "null" {
		return q, malformed("unit: must be null, the home derives it")
	}
	if frame.Unmarshal(req.Key, &q.key, frame.MaxFrame) != nil {
		return q, malformed("key: not a key")
	}
	if frame.Unmarshal(req.Head, &q.head, frame.MaxFrame) != nil {
		return q, malformed("head: not a head")
	}
	var ok bool
	if q.parent, ok = decodeNullable[launchrec.Parent](req.Parent); !ok {
		return q, malformed("parent: not null or a launch")
	}
	if q.decision, ok = decodeNullable[launchrec.Decision](req.Decision); !ok {
		return q, malformed("decision: not null or a seat decision")
	}
	if q.decision != nil && q.decision.Kind != launchrec.DecisionKindSeatStart {
		return q, malformed("decision.kind: must be " + launchrec.DecisionKindSeatStart)
	}
	if q.supersedes, ok = decodeNullable[launchrec.Supersedes](req.Supersedes); !ok {
		return q, malformed("supersedes: not null or a launch")
	}
	// The home signs only an outcome the registry records, so the home client
	// can write it back when it recovers a lost outcome (N1 section 1.4).
	if q.supersedes != nil && !launchrec.SupersededOutcome(q.supersedes.Outcome) {
		return q, malformed("supersedes.outcome: not an outcome the registry records")
	}
	role, err := leadrole.Parse(req.Role)
	if err != nil || role.String() != req.Role {
		return q, malformed("role: not a canonical role")
	}
	if role.Kind() != leadrole.KindLead && role.Kind() != leadrole.KindCoordinator {
		return q, malformed("role: must be a lead or a coordinator")
	}
	if role.Project() != q.key.Project {
		return q, malformed("role: its project is not the key's")
	}
	q.role = role
	if (q.parent != nil) != (role.Kind() == leadrole.KindCoordinator) {
		return q, malformed("parent: present if and only if the role is a coordinator")
	}
	if req.BootID != b.cfg.BootID {
		return q, malformed("boot_id: not this host's boot")
	}
	if !lowerHex64(req.ProfileDigest) {
		return q, malformed("profile_digest: expected 64 lower-case hex digits")
	}
	return q, nil
}

// issue judges a new request against the view the store gives it, under the
// store lock, and returns the draft. The first failing check decides.
func (b *Backend) issue(v enrollment.IssueView, req homegate.BindLaunchBody, st activation.State) (launchrec.Record, error) {
	// A bind that waited for the store lock while a refresh learned the
	// session lost issues nothing: the store's view may still look fresh.
	if b.isFenced() {
		return launchrec.Record{}, refusedFenced()
	}
	q, refused := b.form(req)
	if refused != nil {
		return launchrec.Record{}, refused
	}
	// Condition 1: the daemon holds the row.
	row, ok := b.row(v.Ledger, q.key)
	pin := b.cfg.Daemon
	if !ok || row.Holder.Authority != pin.Authority || row.Holder.Store != pin.Store || row.Holder.Incarnation != pin.Incarnation {
		return launchrec.Record{}, refusal(homegate.CodeNotHolder, "the daemon is not the row's holder", false, 0)
	}
	// Condition 2: the head, its phase and the public digest.
	if row.Head != q.head {
		return launchrec.Record{}, refusal(homegate.CodeHeadChanged, "head: differs from the row's", false, 0)
	}
	if !row.Permits(q.head) {
		switch q.head.Phase {
		case assignment.PhaseFrozen, assignment.PhaseInventoried, assignment.PhaseBeliefVerified,
			assignment.PhaseReserved, assignment.PhasePartiallyFenced, assignment.PhaseFenced:
			return launchrec.Record{}, refusal(homegate.CodeFreezePending, "head.phase: a freeze is in progress", false, 0)
		}
		return launchrec.Record{}, refusal(homegate.CodePhaseClosed, "head.phase: does not admit a launch", false, 0)
	}
	if req.PublicDigest != row.PublicDigest {
		return launchrec.Record{}, refusal(homegate.CodeDigestMismatch, "public_digest: differs from the row's", false, 0)
	}
	// Condition 3: a managed holder without launch members. Condition 4 holds
	// through condition 2: stage 1 never freezes a managed row.
	if row.Holder.Kind != "managed" || row.Holder.RoleEpoch != 0 || row.Holder.LaunchIntent != "" {
		return launchrec.Record{}, refusal(homegate.CodeNotHolder, "holder: not a managed binding without launch members", false, 0)
	}
	// Condition 5: the activation record, with the key's scope.
	rec, seen, refused := b.judgeActivation(st, &q.key)
	if refused != nil {
		return launchrec.Record{}, refused
	}
	// Condition 6: the installed view is fresh and equals the ledger.
	if why := b.stale(v.Witness, v.Ledger.Checkpoint()); why != "" {
		return launchrec.Record{}, refusal(homegate.CodeWitnessStale, why, true, 0)
	}
	// Condition 7: the predecessor is the role's latest launch, and the
	// registry holds every record of the log.
	latest, has := v.Launches.Latest(q.key, req.Role)
	switch {
	case (q.supersedes != nil) != has:
		return launchrec.Record{}, refusal(homegate.CodePredecessorOpen, "supersedes: not the role's latest launch", false, 0)
	case has && (q.supersedes.RoleEpoch != latest.RoleEpoch || q.supersedes.LaunchIntent != latest.LaunchIntent):
		return launchrec.Record{}, refusal(homegate.CodePredecessorOpen, "supersedes: not the role's latest launch", false, 0)
	}
	if uint64(req.RegistryLaunchSeq) != v.Launches.Head().Sequence {
		return launchrec.Record{}, refusal(homegate.CodeRegistryBehind, "registry_launch_seq: not the log's head", false, 0)
	}
	// Condition 9: a lead rests on a seat decision; a coordinator lives under
	// its lead's latest launch.
	switch q.role.Kind() {
	case leadrole.KindLead:
		if q.decision == nil {
			return launchrec.Record{}, refusal(homegate.CodeDecisionMissing, "decision: a lead launch needs a seat decision", false, 0)
		}
	case leadrole.KindCoordinator:
		lead, ok := v.Launches.Latest(q.key, q.role.Parent().String())
		if !ok || q.parent.RoleEpoch != lead.RoleEpoch || q.parent.LaunchIntent != lead.LaunchIntent {
			return launchrec.Record{}, refusal(homegate.CodeDecisionMissing, "parent: not the lead's latest launch", false, 0)
		}
	}
	// Every condition holds: keep the record's epoch, then draft.
	if refused := b.acceptEpoch(rec, seen); refused != nil {
		return launchrec.Record{}, refused
	}
	return launchrec.Record{
		Key:          q.key,
		Head:         q.head,
		PublicDigest: req.PublicDigest,
		Holder: launchrec.Holder{
			Authority:   row.Holder.Authority,
			BindingID:   row.Holder.ID,
			Incarnation: row.Holder.Incarnation,
			Store:       row.Holder.Store,
		},
		Role:             req.Role,
		Parent:           q.parent,
		Decision:         q.decision,
		ProfileDigest:    req.ProfileDigest,
		BootID:           req.BootID,
		Supersedes:       q.supersedes,
		ActivationDigest: rec.Digest,
	}, nil
}

func lowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
