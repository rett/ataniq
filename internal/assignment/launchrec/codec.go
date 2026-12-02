package launchrec

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/wire"
	"ataniq/internal/unitid"
)

// Forms. Each restates the rule of the package that owns it, so that this
// package imports none of them: the instance authority and incarnation
// (internal/instanceid), the boot identity (pidfd.ValidBoot), the control card
// ID (ownerwire.ValidControlCardID) and the decision's time (record.FormatTime).

func lowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// validBoot has the shape of a boot identity: 36 bytes of lower-case hex with
// dashes at 8, 13, 18 and 23.
func validBoot(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
		} else if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// validKeyID has the form of wire.KeyID: "SHA256:" and 43 unpadded standard
// base64 characters of a 32-byte digest.
func validKeyID(s string) bool {
	rest, ok := strings.CutPrefix(s, "SHA256:")
	if !ok || len(rest) != 43 {
		return false
	}
	raw, err := base64.RawStdEncoding.Strict().DecodeString(rest)
	return err == nil && len(raw) == 32
}

// validCardID is "cc-" and 1 to 48 bytes of a-z, 0-9 and hyphen.
func validCardID(s string) bool {
	rest, ok := strings.CutPrefix(s, cardIDPrefix)
	if !ok || len(rest) == 0 || len(rest) > maxCardIDBytes {
		return false
	}
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// validOutcome is 1 to 32 bytes of a-z and hyphen, and not "pending".
func validOutcome(s string) bool {
	if len(s) == 0 || len(s) > maxOutcomeBytes || s == "pending" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !(s[i] >= 'a' && s[i] <= 'z' || s[i] == '-') {
			return false
		}
	}
	return true
}

// validTime is exactly the layout 2006-01-02T15:04:05Z.
func validTime(s string) bool {
	t, err := time.Parse(timeLayout, s)
	return err == nil && t.UTC().Format(timeLayout) == s
}

// validReference holds a key or head string: valid UTF-8, no control byte,
// at most assignment.MaxReferenceBytes. Equality with the row is the home's
// check, not this package's.
func validReference(s string) bool {
	if len(s) > assignment.MaxReferenceBytes || !utf8.ValidString(s) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return false
		}
	}
	return true
}

// validStore is 1 to MaxReferenceBytes bytes of printable ASCII.
func validStore(s string) bool {
	if len(s) == 0 || len(s) > assignment.MaxReferenceBytes {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// validSignatureText bounds the armor before the wire package judges it: UTF-8
// without a control byte other than LF.
func validSignatureText(s string) bool {
	if len(s) == 0 || len(s) > maxSignatureBytes || !utf8.ValidString(s) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if (s[i] < 0x20 && s[i] != '\n') || s[i] == 0x7f {
			return false
		}
	}
	return true
}

// checks accumulates the first failed rule.
type checks struct{ err *Error }

func (c *checks) rule(ok bool, member, rule string) {
	if c.err == nil && !ok {
		c.err = malformed("%s: %s", member, rule)
	}
}

func (c *checks) hex(s string, n int, member string) {
	c.rule(lowerHex(s, n), member, "must be "+strconv.Itoa(n)+" lower-case hex digits")
}

func (c *checks) ref(s, member string) {
	c.rule(validReference(s), member, "must be valid UTF-8 without a control byte, at most "+strconv.Itoa(assignment.MaxReferenceBytes)+" bytes")
}

func (c *checks) min1(n uint64, member string) {
	c.rule(n >= 1, member, "must be at least 1")
}

// validate checks every rule of schema 1 on the values of r, naming the first
// member that fails. It checks shape only: not the signature and not the unit
// derivation. withSignature says whether the signature member is judged; the
// value passed to Seal has none, and SigningBytes drops it.
func (r Record) validate(withSignature bool) *Error {
	var c checks
	c.rule(r.Schema == Schema, "schema", "must be 1")
	c.min1(r.Sequence, "sequence")
	c.hex(r.PreviousHash, 64, "previous_hash")
	c.hex(r.LogID, 32, "log_id")

	c.hex(r.Ledger.Digest, 64, "ledger.digest")
	c.hex(r.Ledger.LedgerID, 32, "ledger.ledger_id")
	c.min1(r.Ledger.Sequence, "ledger.sequence")

	c.ref(r.Key.Home, "key.home")
	c.ref(r.Key.Project, "key.project")
	c.ref(r.Key.Role, "key.role")
	c.ref(r.Head.BindingID, "head.binding_id")
	c.ref(r.Head.TransferID, "head.transfer_id")
	c.ref(r.Head.Key.Home, "head.key.home")
	c.ref(r.Head.Key.Project, "head.key.project")
	c.ref(r.Head.Key.Role, "head.key.role")
	c.rule(r.Head.Key == r.Key, "head.key", "must equal key")
	c.rule(r.Head.Phase == assignment.PhaseConfirmed || r.Head.Phase == assignment.PhaseAborted,
		"head.phase", "must be an open phase, confirmed or aborted")
	c.min1(r.Head.Generation, "head.generation")
	c.min1(r.Head.Revision, "head.revision")
	c.hex(r.PublicDigest, 64, "public_digest")

	c.hex(r.Holder.Authority, unitid.AuthorityLen, "holder.authority")
	c.ref(r.Holder.BindingID, "holder.binding_id")
	c.hex(r.Holder.Incarnation, unitid.IncarnationLen, "holder.incarnation")
	c.rule(r.Holder.Store == DaemonStore, "holder.store", "must be "+DaemonStore)

	kind, kindErr := unitid.ClassifyRole(r.Role)
	c.rule(kindErr == nil, "role", "is not a canonical role")
	c.rule(kindErr != nil || kind == unitid.RoleLead || kind == unitid.RoleCoordinator,
		"role", "must be a lead or a coordinator")
	c.min1(r.RoleEpoch, "role_epoch")
	c.hex(r.LaunchIntent, unitid.IntentLen, "launch_intent")
	if p := r.Parent; p != nil {
		c.min1(p.RoleEpoch, "parent.role_epoch")
		c.hex(p.LaunchIntent, unitid.IntentLen, "parent.launch_intent")
	}
	if c.err == nil {
		// The tuple decides whether the parent is present: if and only if the
		// role is a coordinator.
		if err := r.Tuple().Validate(); err != nil {
			c.err = malformed("parent: %v", err)
		}
	}
	if d := r.Decision; d != nil {
		c.rule(d.Kind == DecisionKindSeatStart, "decision.kind", "must be "+DecisionKindSeatStart)
		c.rule(validCardID(d.CardID), "decision.card_id", "must be cc- and 1 to 48 bytes of a-z, 0-9 and hyphen")
		c.hex(d.CardSHA256, 64, "decision.card_sha256")
		c.rule(validTime(d.DecidedAt), "decision.decided_at", "must have the layout "+timeLayout)
	}

	c.hex(r.Unit.TupleDigest, 64, "unit.tuple_digest")
	_, _, nameErr := unitid.ParseName(r.Unit.Name)
	c.rule(nameErr == nil, "unit.name", "is not a unit name")
	c.hex(r.ProfileDigest, 64, "profile_digest")
	c.rule(validBoot(r.BootID), "boot_id", "is not a boot identity")
	c.min1(r.IssuedBoottimeNS, "issued_boottime_ns")
	c.rule(r.IssuedBoottimeNS <= ^uint64(0)-StartWindowNS && r.NotAfterBoottimeNS == r.IssuedBoottimeNS+StartWindowNS,
		"not_after_boottime_ns", "must be issued_boottime_ns plus 60 seconds")

	if s := r.Supersedes; s != nil {
		c.min1(s.RoleEpoch, "supersedes.role_epoch")
		c.hex(s.LaunchIntent, unitid.IntentLen, "supersedes.launch_intent")
		c.rule(validOutcome(s.Outcome), "supersedes.outcome", "must be 1 to 32 bytes of a-z and hyphen, not pending")
	}

	c.min1(r.Session.Fence, "session.fence")
	c.rule(validKeyID(r.Session.SessionKeyID), "session.session_key_id", "is not a key ID")
	c.min1(r.Session.WitnessRevision, "session.witness_revision")
	c.hex(r.WitnessView.FreshReceiptDigest, 64, "witness_view.fresh_receipt_digest")
	c.min1(r.WitnessView.SentBoottimeNS, "witness_view.sent_boottime_ns")
	c.min1(r.WitnessView.SentRealtimeNS, "witness_view.sent_realtime_ns")

	c.hex(r.ActivationDigest, 64, "activation_digest")
	c.hex(r.RequestID, 32, "request_id")
	c.hex(r.RequestDigest, 64, "request_digest")
	if withSignature {
		c.rule(validSignatureText(r.Signature), "signature", "must be the SSHSIG armor, at most 2048 bytes")
	}
	return c.err
}

// validate checks every rule of schema 1 on the header.
func (h Header) validate() *Error {
	var c checks
	c.hex(h.Authority, unitid.AuthorityLen, "authority")
	c.rule(h.Format == Format, "format", "must be "+Format)
	c.hex(h.Incarnation, unitid.IncarnationLen, "incarnation")
	c.rule(validKeyID(h.KeyID), "key_id", "is not a key ID")
	c.hex(h.LedgerID, 32, "ledger_id")
	c.hex(h.LogID, 32, "log_id")
	c.rule(h.Schema == Schema, "schema", "must be 1")
	c.rule(validStore(h.Store), "store", "must be 1 to "+strconv.Itoa(assignment.MaxReferenceBytes)+" bytes of printable ASCII")
	return c.err
}

// canonical returns the canonical bytes of v, without a final LF, at most
// limit bytes.
func canonical(what string, v any, limit int) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, malformed("%s: does not encode", what)
	}
	out, err := wire.CanonicalizeLimit(raw, 4*limit)
	if err != nil {
		return nil, malformed("%s: does not canonicalize: %v", what, err)
	}
	if len(out) > limit {
		return nil, malformed("%s: longer than %d bytes", what, limit)
	}
	return out, nil
}

// Encode validates r and returns its canonical bytes and one LF: the line of
// the launch log. It does not check the signature or the unit derivation.
func Encode(r Record) ([]byte, error) {
	if err := r.validate(true); err != nil {
		return nil, err
	}
	out, err := canonical("record", r, MaxRecordBytes)
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// EncodeHeader validates h and returns its canonical bytes and one LF.
func EncodeHeader(h Header) ([]byte, error) {
	if err := h.validate(); err != nil {
		return nil, err
	}
	out, err := canonical("header", h, MaxHeaderBytes)
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// Decode reads one record line, with its LF. It is strict: it refuses a line
// longer than MaxRecordBytes (before parsing), without its final LF, with a
// second LF or any CR, whose bytes are not their own RFC 8785 form, with a
// member unknown, missing or of the wrong type at any level, or with a value
// outside its rule. Every refusal is ReasonMalformed with a detail that names
// the member and never shows a value; an unknown member is named by the object
// that holds it, never by the key the file chose, and a duplicate member is
// reported without its key. Decoding then encoding a valid line
// gives the same bytes. It checks shape only, not the signature or the unit.
func Decode(line []byte) (Record, error) {
	var r Record
	if err := strictDecode("record", line, MaxRecordBytes, &r); err != nil {
		return Record{}, err
	}
	if err := r.validate(true); err != nil {
		return Record{}, err
	}
	// The line must be what Encode gives for the value: nothing was lost.
	if again, err := Encode(r); err != nil || !bytes.Equal(again, line) {
		return Record{}, malformed("record: does not encode back to the same bytes")
	}
	return r, nil
}

// DecodeHeader reads the header line, with its LF, as strictly as Decode.
func DecodeHeader(line []byte) (Header, error) {
	var h Header
	if err := strictDecode("header", line, MaxHeaderBytes, &h); err != nil {
		return Header{}, err
	}
	if err := h.validate(); err != nil {
		return Header{}, err
	}
	if again, err := EncodeHeader(h); err != nil || !bytes.Equal(again, line) {
		return Header{}, malformed("header: does not encode back to the same bytes")
	}
	return h, nil
}

func strictDecode(what string, line []byte, limit int, dst any) error {
	n := len(line)
	if n > 0 && line[n-1] == '\n' {
		n--
	}
	if n > limit {
		return malformed("%s: longer than %d bytes", what, limit)
	}
	if len(line) == 0 || line[len(line)-1] != '\n' {
		return malformed("%s: no final LF", what)
	}
	body := line[:len(line)-1]
	if bytes.IndexByte(body, '\n') >= 0 {
		return malformed("%s: a second LF", what)
	}
	if bytes.IndexByte(line, '\r') >= 0 {
		return malformed("%s: a CR", what)
	}
	canon, err := wire.CanonicalizeLimit(body, limit)
	if err != nil {
		return malformed("%s: not canonicalizable JSON (invalid JSON, a duplicate member or an inexact number)", what)
	}
	if !bytes.Equal(canon, body) {
		return malformed("%s: not in canonical form (spacing, order, escaping or number form)", what)
	}
	var v any
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		return malformed("%s: not JSON", what)
	}
	if err := checkShape(what, reflect.TypeOf(dst).Elem(), v); err != nil {
		return err
	}
	d = json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return malformed("%s: a member does not decode", what)
	}
	return nil
}

// checkShape checks that the decoded JSON value v has exactly the members of
// struct type t, at every level, each of the JSON type its Go field takes: a
// string, an integer, or for a uint64 with the string option a canonical
// unsigned decimal string. A pointer is null or the struct.
func checkShape(path string, t reflect.Type, v any) *Error {
	switch t.Kind() {
	case reflect.Pointer:
		if v == nil {
			return nil
		}
		return checkShape(path, t.Elem(), v)
	case reflect.Struct:
		obj, ok := v.(map[string]any)
		if !ok {
			return malformed("%s: must be an object", path)
		}
		seen := 0
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
			member, ok := obj[name]
			if !ok {
				return malformed("%s: missing member", join(path, name))
			}
			seen++
			sub := f.Type
			if sub.Kind() == reflect.Uint64 && opts == "string" {
				s, ok := member.(string)
				if !ok {
					return malformed("%s: must be a decimal string", join(path, name))
				}
				if n, err := strconv.ParseUint(s, 10, 64); err != nil || strconv.FormatUint(n, 10) != s {
					return malformed("%s: must be a canonical unsigned decimal string", join(path, name))
				}
				continue
			}
			if err := checkShape(join(path, name), sub, member); err != nil {
				return err
			}
		}
		if len(obj) != seen {
			// Every member of the schema is present, so a member the schema
			// lacks is the extra: name the object that holds it, never the
			// key the file chose.
			return malformed("%s: unknown member", path)
		}
		return nil
	case reflect.String:
		if _, ok := v.(string); !ok {
			return malformed("%s: must be a string", path)
		}
		return nil
	case reflect.Int:
		n, ok := v.(json.Number)
		if !ok {
			return malformed("%s: must be an integer", path)
		}
		if _, err := strconv.ParseInt(n.String(), 10, 64); err != nil {
			return malformed("%s: must be an integer", path)
		}
		return nil
	}
	return malformed("%s: unsupported type", path)
}

func join(path, name string) string { return path + "." + name }
