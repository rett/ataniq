package controlcard

import (
	"strconv"
	"time"

	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
)

// checker collects the first refusal of a card. Every refusal is
// record-invalid, and its detail names a place in the form and never a byte
// the card brought.
type checker struct{ err *record.Error }

func (c *checker) need(ok bool, detail string) {
	if !ok && c.err == nil {
		c.err = &record.Error{Code: record.CodeRecordInvalid, Detail: detail}
	}
}

func (c *checker) result() error {
	if c.err == nil {
		return nil
	}
	return c.err
}

// check holds the content of a card: the closed words, the grammars, the
// kind's block, and the order of the times.
func check(card *Card) error {
	c := &checker{}
	c.need(card.Schema == Schema, "the schema is not "+Schema)
	c.need(ownerwire.ValidControlCardID(card.ID), "the id is not cc- and 1 to 48 lower-case letters, digits and dashes")
	c.need(ValidCode(card.Code), "the code is not two groups of three Crockford base32 characters")
	c.label(card.Home.Name, "home.name")
	c.hex(card.Home.Gate, 64, "home.gate")
	keyChange := card.Kind == KindKeyRemove || card.Kind == KindKeyAdd
	if keyChange {
		c.need(card.Desk == (Desk{}), "key change has no desk")
	} else {
		c.need(wordIn(card.Desk.Account, 32, '_'), "desk.account is not 1 to 32 lower-case letters, digits, dashes and underscores")
		c.need(wordIn(card.Desk.Principal, 64, ':'), "desk.principal is not 1 to 64 lower-case letters, digits, dashes and colons")
	}
	requested := c.time(card.Requested, "requested")
	c.count(card.SeatKeys, 1, "seat_keys")

	conn := card.Desk.Conn
	if card.Kind == KindUnlock || keyChange {
		c.need(conn == nil, "this card has no connection")
	} else {
		c.need(conn != nil, "the kind needs the desk's connection")
	}
	if conn != nil {
		c.hex(conn.Hash, 64, "desk.conn.hash")
		c.need(record.IsLowerHex(conn.Nonce, len(conn.Nonce)) && len(conn.Nonce) >= 16 && len(conn.Nonce) <= 64,
			"desk.conn.nonce is not 16 to 64 lower-case hexadecimal digits")
		opened := c.time(conn.Opened, "desk.conn.opened")
		c.need(!opened.After(requested), "desk.conn.opened is after the request")
		c.count(conn.Count, 1, "desk.conn.count")
	}

	c.need((card.RemoveKeyID != "") == (card.Kind == KindKeyRemove), "unexpected or missing remove_key_id")
	c.need((card.AddKey != nil) == (card.Kind == KindKeyAdd), "unexpected or missing add_key")
	var want [4]bool // window, renew, start, unlock
	switch card.Kind {
	case KindKeyAdd:
		if card.AddKey != nil {
			c.addKey(card.AddKey, requested)
		}
	case KindKeyRemove:
		c.hex(card.RemoveKeyID, ownerwire.KeyIDLength, "remove_key_id")
	case KindWindow:
		want = [4]bool{true, false, false, false}
	case KindRenew:
		want = [4]bool{true, true, false, false}
	case KindStart:
		want = [4]bool{false, false, true, false}
	case KindUnlock:
		want = [4]bool{false, false, false, true}
	default:
		c.need(false, "unknown control card kind")
		return c.result()
	}
	have := [4]bool{card.Window != nil, card.Renew != nil, card.Start != nil, card.Unlock != nil}
	c.need(have == want, "the card's blocks are not those of its kind")
	if c.err != nil {
		return c.result()
	}
	switch {
	case card.Window != nil:
		c.window(card.Window, requested)
		if card.Renew != nil {
			c.renew(card.Renew, requested)
		}
	case card.Start != nil:
		c.start(card.Start, requested)
	case card.Unlock != nil:
		c.unlock(card.Unlock, requested)
	}
	return c.result()
}

func (c *checker) addKey(k *AddKey, requested time.Time) {
	c.need(k.Principal == "" || record.ValidPrincipalID(k.Principal), "add_key.principal is not a seat principal")
	c.hex(k.ID, ownerwire.KeyIDLength, "add_key.id")
	c.hex(k.CredentialSHA256, 64, "add_key.credential_sha256")
	c.need(len(k.CredentialSHA256) >= ownerwire.KeyIDLength && k.ID == k.CredentialSHA256[:ownerwire.KeyIDLength],
		"add_key.id is not the display id of the credential")
	c.hex(k.KeySHA256, 64, "add_key.key_sha256")
	c.need(k.Kind == "passkey" || k.Kind == "platform-passkey" || k.Kind == "vault-passkey", "add_key.kind is not a passkey kind")
	c.need(ownerwire.ValidPairClaim(k.Words, k.Kind, k.AAGUID, k.BackupEligible, k.BackupState), "add_key has invalid pairing words or claims")
	c.need(c.time(k.Expires, "add_key.expires").Equal(requested.Add(5*time.Minute)), "add_key.expires is not five minutes after the request")
}

func (c *checker) window(w *Window, requested time.Time) {
	c.need(len(w.Targets) >= 1 && len(w.Targets) <= MaxTargets, "window.targets is not 1 to "+strconv.Itoa(MaxTargets)+" targets")
	seen := map[Lead]bool{}
	for _, t := range w.Targets {
		c.lead(t.Lead, "window.targets")
		if t.Launch != nil {
			c.launch(*t.Launch, "window.targets")
		}
		c.need(!seen[t.Lead], "window.targets names a lead twice")
		seen[t.Lead] = true
	}
	order := []string{OpStop, OpStart, OpSend, OpInterrupt}
	next := 0
	c.need(len(w.Ops) >= 1, "window.ops is empty")
	for _, op := range w.Ops {
		found := false
		for next < len(order) && !found {
			found = order[next] == op
			next++
		}
		c.need(found, "window.ops holds an operation twice, out of order or not one of stop, start, send and interrupt")
	}
	c.need(w.IdleSeconds >= 1 && w.IdleSeconds <= w.AbsoluteSeconds && w.AbsoluteSeconds <= MaxWindowSeconds,
		"the window's limits are not 1 <= idle_seconds <= absolute_seconds <= "+strconv.Itoa(MaxWindowSeconds))
	closes := c.time(w.ClosesBy, "window.closes_by")
	c.need(closes.After(requested), "window.closes_by is not after the request")
	if w.LastClosed != nil {
		closed := c.time(w.LastClosed.At, "window.last_closed.at")
		c.need(!closed.After(requested), "window.last_closed.at is after the request")
		c.need(wordIn(w.LastClosed.Reason, 32, 0), "window.last_closed.reason is not a word")
	}
	c.count(w.Held, 0, "window.held")
}

func (c *checker) renew(r *Renew, requested time.Time) {
	c.count(r.Epoch, 1, "renew.epoch")
	opened := c.time(r.Opened, "renew.opened")
	c.need(!opened.After(requested), "renew.opened is after the request")
	c.count(r.Operations, 0, "renew.operations")
	c.need(len(r.Queued) <= MaxTargets, "renew.queued is over "+strconv.Itoa(MaxTargets)+" leads")
	seen := map[Lead]bool{}
	for _, q := range r.Queued {
		c.lead(q.Lead, "renew.queued")
		c.count(q.Count, 1, "renew.queued.count")
		c.need(!seen[q.Lead], "renew.queued names a lead twice")
		seen[q.Lead] = true
	}
}

func (c *checker) start(s *Start, requested time.Time) {
	opened := c.time(s.WindowOpened, "start.window_opened")
	c.need(!opened.After(requested), "start.window_opened is after the request")
	c.count(s.WindowEpoch, 1, "start.window_epoch")
	c.hex(s.Key.Home, 64, "start.key.home")
	c.ident(s.Key.Project, "start.key.project")
	c.ident(s.Key.Role, "start.key.role")
	c.ident(s.Head.BindingID, "start.head.binding_id")
	c.counter(s.Head.Generation, "start.head.generation")
	c.ident(s.Role, "start.role")
	if s.Supersedes != nil {
		c.counter(s.Supersedes.RoleEpoch, "start.supersedes.role_epoch")
		c.hex(s.Supersedes.Intent, 32, "start.supersedes.launch_intent")
		c.need(wordIn(s.Supersedes.Outcome, 32, 0), "start.supersedes.outcome is not a word")
	}
	c.hex(s.ProfileDigest, 64, "start.profile_digest")
	c.counter(s.Definition.Revision, "start.definition.revision")
	c.hex(s.Definition.SHA256, 64, "start.definition.sha256")
	p := s.Provider
	c.need(wordIn(p.Name, 32, 0) && wordIn(p.Class, 32, 0), "start.provider names are not words")
	c.need(modeName(p.PermissionMode), "start.provider.permission_mode is not 1 to 32 letters, digits and dashes")
	c.label(p.Build, "start.provider.build")
	c.need(p.RemoteControlOff && p.WorkspaceHooksOff && p.HookSettingsReadOnly,
		"start.provider does not have remote control off, workspace hooks off and hook settings read-only")
	c.label(s.Sandbox.Profile, "start.sandbox.profile")
	c.counter(s.Sandbox.Revision, "start.sandbox.revision")
	c.label(s.Sandbox.Egress, "start.sandbox.egress")
	c.counter(s.Sandbox.EgressRevision, "start.sandbox.egress_revision")
	c.label(s.Workspace, "start.workspace")
	c.label(s.Budget, "start.budget")
	if sk := s.Skills; sk != nil {
		c.hex(sk.InstructionSHA256, 64, "start.skills.instruction_sha256")
		c.need(sk.Packs != nil && len(sk.Packs) <= MaxSkillRows, "start.skills.packs is invalid")
		c.need(sk.More >= 0 && sk.More <= 256 && (sk.More == 0 || len(sk.Packs) == MaxSkillRows) && len(sk.Packs)+sk.More <= 256, "start.skills.more is invalid")
		prev := ""
		for _, p := range sk.Packs {
			c.need(wordIn(p.Name, 32, 0) && p.Name > prev && p.Name[0] != '-' && p.Name[len(p.Name)-1] != '-', "start.skills pack name is invalid")
			c.hex(p.SHA256, 64, "start.skills.pack.sha256")
			prev = p.Name
		}
	}
}

func (c *checker) unlock(u *Unlock, requested time.Time) {
	locked := c.time(u.LockedAt, "unlock.locked_at")
	c.need(!locked.After(requested), "unlock.locked_at is after the request")
	c.need(u.LockedBy == LockedByConsole || u.LockedBy == LockedBySeat, "unlock.locked_by is neither console nor seat")
	c.count(u.Held, 0, "unlock.held")
	c.need(u.BrakeRestored, "an unlock does not say that the brake comes back")
}

func (c *checker) lead(l Lead, where string) {
	c.hex(l.Authority, 64, where+".lead.authority")
	c.ident(l.Project, where+".lead.project")
	c.ident(l.Role, where+".lead.role")
	c.counter(l.Generation, where+".lead.generation")
	c.ident(l.BindingID, where+".lead.binding_id")
}

func (c *checker) launch(l Launch, where string) {
	c.counter(l.RoleEpoch, where+".launch.role_epoch")
	c.hex(l.Intent, 32, where+".launch.launch_intent")
}

func (c *checker) hex(s string, n int, where string) {
	c.need(record.IsLowerHex(s, n), where+" is not "+strconv.Itoa(n)+" lower-case hexadecimal digits")
}

func (c *checker) time(s, where string) time.Time {
	t, err := record.ParseTime(s)
	c.need(err == nil, where+" is not a time in UTC to the second, ending in Z")
	return t
}

func (c *checker) count(n, min int, where string) {
	c.need(n >= min && n <= MaxCount, where+" is out of range")
}

// counter checks an unsigned decimal that fits 64 bits and has no leading
// zero, as the home writes its counters.
func (c *checker) counter(s, where string) {
	_, err := strconv.ParseUint(s, 10, 64)
	c.need(err == nil && (s == "0" || s[0] != '0'), where+" is not an unsigned decimal")
}

// ident checks a name the home or the registry gives: 1 to 128 bytes of
// printable ASCII with no space.
func (c *checker) ident(s, where string) {
	ok := len(s) >= 1 && len(s) <= 128
	for i := 0; ok && i < len(s); i++ {
		ok = s[i] > ' ' && s[i] < 0x7f
	}
	c.need(ok, where+" is not 1 to 128 printable ASCII characters with no space")
}

// label checks text the daemon writes for the owner to read: 1 to 96 bytes
// of printable ASCII, spaces allowed.
func (c *checker) label(s, where string) {
	ok := len(s) >= 1 && len(s) <= 96
	for i := 0; ok && i < len(s); i++ {
		ok = s[i] >= ' ' && s[i] < 0x7f
	}
	c.need(ok, where+" is not 1 to 96 printable ASCII characters")
}

// wordIn reports whether s is 1 to max bytes of lower-case letters, digits
// and dashes, with the byte extra also allowed when it is not 0.
func wordIn(s string, max int, extra byte) bool {
	if len(s) < 1 || len(s) > max {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '-' || (extra != 0 && b == extra)) {
			return false
		}
	}
	return true
}

// modeName reports whether s is 1 to 32 bytes of ASCII letters, digits and
// dashes. A permission mode is the provider's own name for it, shown as it is
// spelt, so it can have capitals where the other words cannot.
func modeName(s string) bool {
	b := []byte(s)
	for i := range b {
		if b[i] >= 'A' && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
		}
	}
	return wordIn(string(b), 32, 0)
}
