package controljournal

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// FileName is the journal's file in the daemon's state root.
const FileName = "control.v1.jsonl"

// Format is the header's format word.
const Format = "ataniq.control-journal/2"
const legacyFormat = "ataniq.control-journal/1"

// Size limits of a line and of the file.
const (
	DefaultMaxLine = 4096
	DefaultMaxSize = 256 << 20

	maxIDLen     = 256
	maxReasonLen = 64
	// MaxRootReason is the longest root_reason, in bytes.
	MaxRootReason = 256
	maxTargets    = 64
	atLayout      = "2006-01-02T15:04:05.000000000Z"
	reasonRestart = "daemon-restart"
)

// Sentinel errors. Use errors.Is.
var (
	// ErrInvalid means an argument or a record is outside its rule. Nothing
	// was written.
	ErrInvalid = errors.New("controljournal: invalid argument")
	// ErrCorrupt means the file cannot be trusted. It is not repaired.
	ErrCorrupt = errors.New("controljournal: corrupt journal")
)

// Kind is the kind of a record.
type Kind string

// The kinds of record.
const (
	KindHeader Kind = "header"
	KindRun    Kind = "run"

	// The 14 events of the control desk, in the words of its Event kinds.
	KindRequested     Kind = "requested"
	KindWithdrawn     Kind = "withdrawn"
	KindDenied        Kind = "denied"
	KindVoid          Kind = "void"
	KindOpened        Kind = "opened"
	KindRenewed       Kind = "renewed"
	KindClosed        Kind = "closed"
	KindTargetDropped Kind = "target-dropped"
	KindSecondConn    Kind = "second-connection"
	KindRebound       Kind = "rebound"
	KindLocked        Kind = "locked"
	KindUnlocked      Kind = "unlocked"
	KindBrakeOff      Kind = "brake-off"
	KindBrake         Kind = "brake"

	KindSeatAct    Kind = "seat-act"
	KindKeyAdd     Kind = "key-add"
	KindBreakGlass Kind = "break-glass"
	KindAdmitted   Kind = "admitted"
	KindOutcome    Kind = "outcome"
)

// DeskKinds lists the 14 desk event kinds.
func DeskKinds() []Kind {
	return []Kind{
		KindRequested, KindWithdrawn, KindDenied, KindVoid, KindOpened, KindRenewed, KindClosed,
		KindTargetDropped, KindSecondConn, KindRebound, KindLocked, KindUnlocked, KindBrakeOff, KindBrake,
	}
}

// Op is an operation an `admitted` record names, and a break-glass window
// allows.
type Op string

// The operations.
const (
	OpStop      Op = "stop"
	OpBrakeStop Op = "brake-stop"
	OpStart     Op = "start"
	OpSend      Op = "send"
	OpInterrupt Op = "interrupt"
)

func knownOp(o Op) bool {
	return o == OpStop || o == OpStart || o == OpSend || o == OpInterrupt
}

// Result is the word of an `outcome` record.
type Result string

// The results of a command.
const (
	ResultDone      Result = "done"
	ResultNotDone   Result = "not-done"
	ResultUncertain Result = "uncertain"
)

func knownResult(r Result) bool {
	return r == ResultDone || r == ResultNotDone || r == ResultUncertain
}

// TargetLaunch is a target at one launch, as a break-glass window holds it.
// The launch is empty for a target never launched.
type TargetLaunch struct {
	Target   string
	LaunchID string
}

// Record is one line of the journal, of any kind. The zero value of a field
// means that the line does not carry it. Which fields a kind carries, which
// it requires and what each may hold is fixed by the format; [Encode] refuses
// the rest.
type Record struct {
	N    uint64
	Kind Kind
	At   time.Time

	Format    string // header
	JournalID string // header
	RunID     string // run

	DeskSeq uint64 // desk events and admitted

	CommandID   string // admitted, outcome (with issuer and client_id: the principal)
	AdmissionID string // admitted

	Issuer      string
	ClientID    string
	ConnHash    string
	RequestID   string
	WindowEpoch uint64
	Target      string
	Targets     []TargetLaunch // break-glass
	LaunchID    string

	Op            Op   // admitted
	Ops           []Op // break-glass
	PayloadDigest string
	ExpectedTurn  string
	BoundSession  string

	Result Result // outcome
	Reason string
	// RootReason is root's own words for a break-glass window (root_reason),
	// optional there and refused on every other kind. It follows
	// [ValidRootReason].
	RootReason      string // break-glass
	NonceDigest     string
	ShortCodeDigest string
	CardDigest      string
	IdleLimit       time.Duration
	AbsoluteLimit   time.Duration
	RequestTTL      time.Duration
	DecisionDigest  string
	AssertionDigest string
	SeatKeyID       string
	RemoveKeyID     string
	Actor           string

	CardID           string // key-add, on every reason
	Principal        string // key-add raised, omitted for the gate's unbound owner
	NewKeyID         string
	CredentialSHA256 string
	KeySHA256        string
}

// field is one optional key of a line; n, kind and at are on every line.
type field uint64

const (
	fFormat field = 1 << iota
	fJournalID
	fRunID
	fDeskSeq
	fCommandID
	fAdmissionID
	fIssuer
	fClientID
	fConnHash
	fRequestID
	fWindowEpoch
	fTarget
	fTargets
	fLaunchID
	fOp
	fOps
	fPayload
	fExpectedTurn
	fBoundSession
	fResult
	fReason
	fRootReason
	fNonceDigest
	fShortCodeDigest
	fCardDigest
	fIdleLimit
	fAbsoluteLimit
	fRequestTTL
	fDecisionDigest
	fAssertionDigest
	fSeatKeyID
	fActor
	fRemoveKeyID
	fCardID
	fPrincipal
	fNewKeyID
	fCredentialSHA256
	fKeySHA256
)

var fieldNames = []string{
	"format", "journal_id", "run_id", "desk_seq", "command_id", "admission_id", "issuer", "client_id",
	"conn_hash", "request_id", "window_epoch", "target", "targets", "launch_id", "op", "ops",
	"payload_digest", "expected_turn", "bound_session", "outcome", "reason", "root_reason",
	"nonce_digest", "short_code_digest", "card_digest", "idle_limit_ns", "absolute_limit_ns", "request_ttl_ns", "decision_digest", "assertion_digest", "seat_key_id", "actor", "remove_key_id",
	"card_id", "principal", "new_key_id", "credential_sha256", "key_sha256",
}

func (f field) names() string {
	var out []string
	for i, n := range fieldNames {
		if f&(1<<i) != 0 {
			out = append(out, n)
		}
	}
	return strings.Join(out, ", ")
}

type kindSpec struct{ req, opt field }

// deskSpec is the fields of the 14 desk events: the counter is required, and
// the rest is there when the event has it.
var deskSpec = kindSpec{
	req: fDeskSeq,
	opt: fIssuer | fClientID | fConnHash | fRequestID | fWindowEpoch | fTarget | fLaunchID | fReason,
}

var specs = func() map[Kind]kindSpec {
	m := map[Kind]kindSpec{
		KindHeader:     {req: fFormat | fJournalID},
		KindRun:        {req: fRunID},
		KindSeatAct:    {req: fIssuer | fClientID | fSeatKeyID | fReason, opt: fWindowEpoch},
		KindKeyAdd:     {req: fCardID | fReason},
		KindBreakGlass: {req: fIssuer | fClientID | fConnHash | fWindowEpoch | fTargets | fOps, opt: fRootReason},
		KindAdmitted: {
			req: fCommandID | fAdmissionID | fDeskSeq | fIssuer | fClientID | fConnHash | fWindowEpoch | fTarget | fOp | fPayload,
			opt: fLaunchID | fExpectedTurn | fBoundSession,
		},
		KindOutcome: {req: fIssuer | fClientID | fCommandID | fResult, opt: fReason | fLaunchID},
	}
	for _, k := range DeskKinds() {
		m[k] = deskSpec
	}
	return m
}()

// Only these record kinds change at the v2 header or run marker.
const (
	windowPrincipal = fDeskSeq | fIssuer | fClientID
	windowRequest   = windowPrincipal | fConnHash | fRequestID
	windowDecision  = windowRequest | fDecisionDigest | fAssertionDigest | fSeatKeyID
)

var v2Specs = map[Kind]kindSpec{
	KindRun: {req: fRunID, opt: fFormat},
	KindRequested: {
		req: windowRequest | fReason | fTargets | fOps | fNonceDigest | fShortCodeDigest | fIdleLimit | fAbsoluteLimit | fRequestTTL,
		opt: fWindowEpoch | fCardDigest,
	},
	KindOpened:  {req: windowDecision | fWindowEpoch},
	KindRenewed: {req: windowDecision | fWindowEpoch | fReason},
	KindDenied:  {req: windowDecision, opt: fWindowEpoch},
	KindClosed:  {req: windowPrincipal | fConnHash | fWindowEpoch | fReason | fActor, opt: fRequestID},
	KindLocked:  {req: windowPrincipal | fReason | fActor, opt: fConnHash | fWindowEpoch | fRequestID},
}

// IsEvent reports whether [Journal.Event] takes k.
func IsEvent(k Kind) bool {
	if k == KindBreakGlass || k == KindSeatAct || k == KindKeyAdd {
		return true
	}
	for _, d := range DeskKinds() {
		if d == k {
			return true
		}
	}
	return false
}

func (r *Record) present() field {
	var f field
	set := func(ok bool, bit field) {
		if ok {
			f |= bit
		}
	}
	set(r.Format != "", fFormat)
	set(r.JournalID != "", fJournalID)
	set(r.RunID != "", fRunID)
	set(r.DeskSeq != 0, fDeskSeq)
	set(r.CommandID != "", fCommandID)
	set(r.AdmissionID != "", fAdmissionID)
	set(r.Issuer != "", fIssuer)
	set(r.ClientID != "", fClientID)
	set(r.ConnHash != "", fConnHash)
	set(r.RequestID != "", fRequestID)
	set(r.WindowEpoch != 0, fWindowEpoch)
	set(r.Target != "", fTarget)
	set(len(r.Targets) != 0, fTargets)
	set(r.LaunchID != "", fLaunchID)
	set(r.Op != "", fOp)
	set(len(r.Ops) != 0, fOps)
	set(r.PayloadDigest != "", fPayload)
	set(r.ExpectedTurn != "", fExpectedTurn)
	set(r.BoundSession != "", fBoundSession)
	set(r.Result != "", fResult)
	set(r.Reason != "", fReason)
	set(r.RootReason != "", fRootReason)
	set(r.NonceDigest != "", fNonceDigest)
	set(r.ShortCodeDigest != "", fShortCodeDigest)
	set(r.CardDigest != "", fCardDigest)
	set(r.IdleLimit != 0, fIdleLimit)
	set(r.AbsoluteLimit != 0, fAbsoluteLimit)
	set(r.RequestTTL != 0, fRequestTTL)
	set(r.DecisionDigest != "", fDecisionDigest)
	set(r.AssertionDigest != "", fAssertionDigest)
	set(r.SeatKeyID != "", fSeatKeyID)
	set(r.RemoveKeyID != "", fRemoveKeyID)
	set(r.Actor != "", fActor)
	set(r.CardID != "", fCardID)
	set(r.Principal != "", fPrincipal)
	set(r.NewKeyID != "", fNewKeyID)
	set(r.CredentialSHA256 != "", fCredentialSHA256)
	set(r.KeySHA256 != "", fKeySHA256)
	return f
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
}

// idOK is the grammar of an identifier: 1 to 256 bytes of printable ASCII
// (0x21 to 0x7e) that are neither a quote nor a backslash, so that no field can
// hold a space, a line break, a non-ASCII byte or a quote.
func idOK(s string) bool {
	return boundedID(s, maxIDLen)
}

func targetOK(s string, legacy bool) bool {
	const maxDirectoryTarget = 512
	if encoded, ok := strings.CutPrefix(s, "base64 "); ok {
		if len(encoded) > base64.RawURLEncoding.EncodedLen(maxDirectoryTarget) {
			return false
		}
		raw, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
		s := string(raw)
		return err == nil && framedDirectoryTarget(s) &&
			!boundedID(s, maxDirectoryTarget) && !strings.ContainsFunc(s, func(r rune) bool {
			return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
		}) && base64.RawURLEncoding.EncodeToString(raw) == encoded
	}
	// In v1 a short printable target was opaque even with this prefix.
	// In v2 the prefix selects the directory grammar at every length.
	if idOK(s) && (legacy || !strings.HasPrefix(s, "lead2/")) {
		return true
	}
	if !boundedID(s, maxDirectoryTarget) {
		return false
	}
	return framedDirectoryTarget(s)
}

// framedDirectoryTarget checks the complete canonical framing of a directory
// ID. Replay validates these bytes independently of the desk writer.
func framedDirectoryTarget(id string) bool {
	rest, ok := strings.CutPrefix(id, "lead2/")
	if !ok {
		return false
	}
	for i := range 5 {
		n, after, found := strings.Cut(rest, ":")
		size, err := strconv.Atoi(n)
		if !found || err != nil || size <= 0 || size > len(after) || strconv.Itoa(size) != n {
			return false
		}
		field := after[:size]
		if !utf8.ValidString(field) {
			return false
		}
		if i == 3 {
			generation, err := strconv.ParseUint(field, 10, 64)
			if err != nil || generation == 0 || strconv.FormatUint(generation, 10) != field {
				return false
			}
		}
		rest = after[size:]
	}
	return rest == ""
}

func boundedID(s string, limit int) bool {
	if len(s) < 1 || len(s) > limit {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x21 || c > 0x7e || c == '"' || c == '\\' {
			return false
		}
	}
	return true
}

func hexOK(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func wordOK(s string, limit int) bool {
	if len(s) < 1 || len(s) > limit {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// ValidRootReason reports whether s can be root's reason on a break-glass
// record: 1 to [MaxRootReason] bytes of printable ASCII (0x20 to 0x7e) other
// than the quote, the backslash, "<", ">" and "&", with no space at either
// end. It is the one copy of the rule, which root's command and the daemon's
// admin service check before anything is opened.
func ValidRootReason(s string) bool {
	if len(s) < 1 || len(s) > MaxRootReason || s[0] == ' ' || s[len(s)-1] == ' ' {
		return false
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c < 0x20 || c > 0x7e:
			return false
		case c == '"' || c == '\\' || c == '<' || c == '>' || c == '&':
			return false
		}
	}
	return true
}

// TurnToken is the form of `expected_turn`: the canonical decimal of the
// completed turns, followed by "+" when one is in progress ("12", "12+").
func TurnToken(completed uint64, inProgress bool) string {
	s := strconv.FormatUint(completed, 10)
	if inProgress {
		s += "+"
	}
	return s
}

func turnOK(s string) bool {
	if !idOK(s) {
		return false
	}
	digits := strings.TrimSuffix(s, "+")
	v, err := strconv.ParseUint(digits, 10, 64)
	return err == nil && strconv.FormatUint(v, 10) == digits
}

// validate checks the record against the format: its kind, the fields the
// kind allows and requires, and each value's rule.
func (r *Record) validate(legacy bool) error {
	sp, ok := specs[r.Kind]
	if !ok {
		return invalid("unknown kind %q", string(r.Kind))
	}
	if !legacy {
		if current, changed := v2Specs[r.Kind]; changed {
			sp = current
		}
	}
	if r.N == 0 {
		return invalid("n must be at least 1")
	}
	if r.At.IsZero() {
		return invalid("at is required")
	}
	if _, err := time.Parse(atLayout, r.At.UTC().Format(atLayout)); err != nil {
		return invalid("at is out of range")
	}
	// A brake spends the view-tier budget and has no window epoch.
	if r.Kind == KindAdmitted && r.Op == OpBrakeStop {
		sp.req &^= fWindowEpoch
	}
	if r.Kind == KindSeatAct && r.Reason == "key-remove" {
		sp = kindSpec{req: fSeatKeyID | fReason | fRemoveKeyID}
	}
	if r.Kind == KindKeyAdd {
		if legacy {
			return invalid("key-add requires the current journal format")
		}
		switch r.Reason {
		case "raised":
			sp.req |= fCardDigest | fNewKeyID | fCredentialSHA256 | fKeySHA256
			sp.opt |= fPrincipal
		case "approved", "denied":
			sp.req |= fSeatKeyID | fDecisionDigest | fAssertionDigest
		case "applied", "expired", "withdrawn", "void":
			// Only the card id and reason. An uncertain append leaves approved open.
		default:
			return invalid("key-add: unknown reason")
		}
	}
	have := r.present()
	if extra := have &^ (sp.req | sp.opt); extra != 0 {
		return invalid("%s: field not allowed: %s", r.Kind, extra.names())
	}
	if miss := sp.req &^ have; miss != 0 {
		return invalid("%s: missing field: %s", r.Kind, miss.names())
	}
	checks := []struct {
		bit field
		ok  bool
	}{
		{fFormat, r.Format == Format && !legacy || r.Format == legacyFormat && legacy},
		{fJournalID, hexOK(r.JournalID, 32)},
		{fRunID, hexOK(r.RunID, 32)},
		{fCommandID, idOK(r.CommandID)},
		{fAdmissionID, hexOK(r.AdmissionID, 32)},
		{fIssuer, idOK(r.Issuer)},
		{fClientID, idOK(r.ClientID)},
		{fConnHash, hexOK(r.ConnHash, 64)},
		{fRequestID, idOK(r.RequestID)},
		{fTarget, targetOK(r.Target, legacy)},
		{fLaunchID, idOK(r.LaunchID)},
		{fOp, knownOp(r.Op) || (r.Kind == KindAdmitted && r.Op == OpBrakeStop)},
		{fPayload, hexOK(r.PayloadDigest, 64)},
		{fExpectedTurn, turnOK(r.ExpectedTurn)},
		{fBoundSession, idOK(r.BoundSession)},
		{fResult, knownResult(r.Result)},
		{fReason, wordOK(r.Reason, maxReasonLen)},
		{fRootReason, ValidRootReason(r.RootReason)},
		{fNonceDigest, hexOK(r.NonceDigest, 64)},
		{fShortCodeDigest, hexOK(r.ShortCodeDigest, 64)},
		{fCardDigest, hexOK(r.CardDigest, 64)},
		{fIdleLimit, r.IdleLimit > 0},
		{fAbsoluteLimit, r.AbsoluteLimit > 0},
		{fRequestTTL, r.RequestTTL > 0},
		{fDecisionDigest, hexOK(r.DecisionDigest, 64)},
		{fAssertionDigest, hexOK(r.AssertionDigest, 64)},
		{fRemoveKeyID, hexOK(r.RemoveKeyID, 16)},
		{fSeatKeyID, hexOK(r.SeatKeyID, 16)},
		{fActor, r.Actor == "daemon" || r.Actor == "console" || r.Actor == "seat"},
		{fCardID, strings.HasPrefix(r.CardID, "cc-") && wordOK(r.CardID[3:], 48)},
		{fPrincipal, wordOK(r.Principal, 64)},
		{fNewKeyID, hexOK(r.NewKeyID, 16) && strings.HasPrefix(r.CredentialSHA256, r.NewKeyID)},
		{fCredentialSHA256, hexOK(r.CredentialSHA256, 64)},
		{fKeySHA256, hexOK(r.KeySHA256, 64)},
	}
	for _, c := range checks {
		if have&c.bit != 0 && !c.ok {
			return invalid("%s: %s is outside its rule", r.Kind, c.bit.names())
		}
	}
	if !legacy {
		if _, changed := v2Specs[r.Kind]; changed && r.RequestID != "" && !hexOK(r.RequestID, 32) {
			return invalid("%s: invalid request_id", r.Kind)
		}
		switch r.Kind {
		case KindRequested:
			if r.Reason != "window" && r.Reason != "renew" || (r.Reason == "renew") != (r.WindowEpoch != 0) {
				return invalid("requested: invalid request kind or bound epoch")
			}
			if len(r.Targets) > 16 {
				return invalid("requested: too many targets")
			}
			return r.validateTargetsAndOps(legacy)
		case KindRenewed:
			old, err := strconv.ParseUint(r.Reason, 10, 64)
			if err != nil || old == 0 || old >= r.WindowEpoch || strconv.FormatUint(old, 10) != r.Reason {
				return invalid("renewed: invalid previous epoch")
			}
		case KindClosed:
			switch r.Reason {
			case "console", "seat":
				if r.Actor != r.Reason {
					return invalid("closed: wrong actor")
				}
			case "lock":
				if r.Actor == "daemon" {
					return invalid("closed: wrong lock actor")
				}
			case "idle", "absolute", "connection-ended", "second-connection", "no-targets", "refusals":
				if r.Actor != "daemon" {
					return invalid("closed: wrong actor")
				}
			default:
				return invalid("closed: unknown reason")
			}
		case KindLocked:
			if r.Reason != "lock" || r.Actor == "daemon" || (r.Actor == "console" && r.ConnHash == "") {
				return invalid("locked: invalid actor or reason")
			}
		}
	}
	switch r.Kind {
	case KindAdmitted:
		if have&fLaunchID == 0 && r.Op != OpStart {
			return invalid("admitted: launch_id may be empty only for a start")
		}
	case KindSeatAct:
		if legacy {
			return invalid("seat-act requires the current journal format")
		}
		switch r.Reason {
		case "close":
			if r.WindowEpoch == 0 {
				return invalid("seat close requires a window epoch")
			}
		case "lock", "brake-off", "unlock", "key-remove":
			if r.WindowEpoch != 0 {
				return invalid("unexpected epoch for seat act")
			}
		default:
			return invalid("unknown seat act")
		}
	case KindBreakGlass:
		if err := r.validateTargetsAndOps(legacy); err != nil {
			return err
		}
	default:
		if specs[r.Kind] == deskSpec && (have&fIssuer == 0) != (have&fClientID == 0) {
			return invalid("%s: issuer and client_id come together", r.Kind)
		}
	}
	return nil
}

func (r *Record) validateTargetsAndOps(legacy bool) error {
	if len(r.Targets) > maxTargets {
		return invalid("%s: more than %d targets", r.Kind, maxTargets)
	}
	seen := map[string]bool{}
	for _, t := range r.Targets {
		if !targetOK(t.Target, legacy) || (t.LaunchID != "" && !idOK(t.LaunchID)) {
			return invalid("%s: a target is outside its rule", r.Kind)
		}
		if seen[t.Target] {
			return invalid("%s: a target is named twice", r.Kind)
		}
		seen[t.Target] = true
	}
	ops := map[Op]bool{}
	for _, o := range r.Ops {
		if !knownOp(o) || ops[o] {
			return invalid("%s: ops must be distinct operation words", r.Kind)
		}
		if r.Kind == KindBreakGlass && o == OpStart {
			return invalid("break-glass: start is never accepted")
		}
		ops[o] = true
	}
	return nil
}

// wire is the one struct a line is encoded from. Its field order is the
// format's.
type wire struct {
	N               uint64        `json:"n"`
	Kind            string        `json:"kind"`
	At              string        `json:"at"`
	Format          string        `json:"format,omitempty"`
	JournalID       string        `json:"journal_id,omitempty"`
	RunID           string        `json:"run_id,omitempty"`
	DeskSeq         uint64        `json:"desk_seq,omitempty"`
	CommandID       string        `json:"command_id,omitempty"`
	AdmissionID     string        `json:"admission_id,omitempty"`
	Issuer          string        `json:"issuer,omitempty"`
	ClientID        string        `json:"client_id,omitempty"`
	ConnHash        string        `json:"conn_hash,omitempty"`
	RequestID       string        `json:"request_id,omitempty"`
	WindowEpoch     uint64        `json:"window_epoch,omitempty"`
	Target          string        `json:"target,omitempty"`
	Targets         []wireTarget  `json:"targets,omitempty"`
	LaunchID        string        `json:"launch_id,omitempty"`
	Op              string        `json:"op,omitempty"`
	Ops             []string      `json:"ops,omitempty"`
	PayloadDigest   string        `json:"payload_digest,omitempty"`
	ExpectedTurn    string        `json:"expected_turn,omitempty"`
	BoundSession    string        `json:"bound_session,omitempty"`
	Result          string        `json:"outcome,omitempty"`
	Reason          string        `json:"reason,omitempty"`
	RootReason      string        `json:"root_reason,omitempty"`
	NonceDigest     string        `json:"nonce_digest,omitempty"`
	ShortCodeDigest string        `json:"short_code_digest,omitempty"`
	CardDigest      string        `json:"card_digest,omitempty"`
	IdleLimit       time.Duration `json:"idle_limit_ns,omitempty"`
	AbsoluteLimit   time.Duration `json:"absolute_limit_ns,omitempty"`
	RequestTTL      time.Duration `json:"request_ttl_ns,omitempty"`
	DecisionDigest  string        `json:"decision_digest,omitempty"`
	AssertionDigest string        `json:"assertion_digest,omitempty"`
	SeatKeyID       string        `json:"seat_key_id,omitempty"`
	RemoveKeyID     string        `json:"remove_key_id,omitempty"`
	Actor           string        `json:"actor,omitempty"`

	CardID           string `json:"card_id,omitempty"`
	Principal        string `json:"principal,omitempty"`
	NewKeyID         string `json:"new_key_id,omitempty"`
	CredentialSHA256 string `json:"credential_sha256,omitempty"`
	KeySHA256        string `json:"key_sha256,omitempty"`
}

type wireTarget struct {
	Target   string `json:"target"`
	LaunchID string `json:"launch_id,omitempty"`
}

func (r *Record) wire() wire {
	w := wire{
		N: r.N, Kind: string(r.Kind), At: r.At.UTC().Format(atLayout),
		Format: r.Format, JournalID: r.JournalID, RunID: r.RunID, DeskSeq: r.DeskSeq,
		CommandID: r.CommandID, AdmissionID: r.AdmissionID, Issuer: r.Issuer, ClientID: r.ClientID,
		ConnHash: r.ConnHash, RequestID: r.RequestID, WindowEpoch: r.WindowEpoch, Target: r.Target,
		LaunchID: r.LaunchID, Op: string(r.Op), PayloadDigest: r.PayloadDigest,
		ExpectedTurn: r.ExpectedTurn, BoundSession: r.BoundSession, Result: string(r.Result), Reason: r.Reason,
		RootReason:      r.RootReason,
		NonceDigest:     r.NonceDigest,
		ShortCodeDigest: r.ShortCodeDigest,
		CardDigest:      r.CardDigest,
		IdleLimit:       r.IdleLimit,
		AbsoluteLimit:   r.AbsoluteLimit,
		RequestTTL:      r.RequestTTL,
		DecisionDigest:  r.DecisionDigest,
		AssertionDigest: r.AssertionDigest,
		SeatKeyID:       r.SeatKeyID, RemoveKeyID: r.RemoveKeyID,
		Actor:  r.Actor,
		CardID: r.CardID, Principal: r.Principal, NewKeyID: r.NewKeyID,
		CredentialSHA256: r.CredentialSHA256, KeySHA256: r.KeySHA256,
	}
	for _, t := range r.Targets {
		w.Targets = append(w.Targets, wireTarget{t.Target, t.LaunchID})
	}
	for _, o := range r.Ops {
		w.Ops = append(w.Ops, string(o))
	}
	return w
}

func (w *wire) record() (Record, error) {
	at, err := time.Parse(atLayout, w.At)
	if err != nil {
		return Record{}, fmt.Errorf("at: %w", err)
	}
	r := Record{
		N: w.N, Kind: Kind(w.Kind), At: at.UTC(),
		Format: w.Format, JournalID: w.JournalID, RunID: w.RunID, DeskSeq: w.DeskSeq,
		CommandID: w.CommandID, AdmissionID: w.AdmissionID, Issuer: w.Issuer, ClientID: w.ClientID,
		ConnHash: w.ConnHash, RequestID: w.RequestID, WindowEpoch: w.WindowEpoch, Target: w.Target,
		LaunchID: w.LaunchID, Op: Op(w.Op), PayloadDigest: w.PayloadDigest,
		ExpectedTurn: w.ExpectedTurn, BoundSession: w.BoundSession, Result: Result(w.Result), Reason: w.Reason,
		RootReason:      w.RootReason,
		NonceDigest:     w.NonceDigest,
		ShortCodeDigest: w.ShortCodeDigest,
		CardDigest:      w.CardDigest,
		IdleLimit:       w.IdleLimit,
		AbsoluteLimit:   w.AbsoluteLimit,
		RequestTTL:      w.RequestTTL,
		DecisionDigest:  w.DecisionDigest,
		AssertionDigest: w.AssertionDigest,
		SeatKeyID:       w.SeatKeyID, RemoveKeyID: w.RemoveKeyID,
		Actor:  w.Actor,
		CardID: w.CardID, Principal: w.Principal, NewKeyID: w.NewKeyID,
		CredentialSHA256: w.CredentialSHA256, KeySHA256: w.KeySHA256,
	}
	for _, t := range w.Targets {
		r.Targets = append(r.Targets, TargetLaunch{t.Target, t.LaunchID})
	}
	for _, o := range w.Ops {
		r.Ops = append(r.Ops, Op(o))
	}
	return r, nil
}

// Encode returns the line of r: one JSON object and its newline. It refuses
// (with [ErrInvalid]) a record that is outside the format.
func Encode(r Record) ([]byte, error) {
	return encode(r, false)
}

func encode(r Record, legacy bool) ([]byte, error) {
	if err := r.validate(legacy); err != nil {
		return nil, err
	}
	w := r.wire()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(&w); err != nil {
		return nil, invalid("encode: %v", err)
	}
	return buf.Bytes(), nil
}

// Decode reads one line, newline included, strictly: an unknown key, an
// unknown kind, a field the kind does not allow, a missing required field, a
// value outside its rule, bytes after the object, or a line that Encode would
// not write byte for byte (duplicate keys, other spacing, other order) is
// [ErrCorrupt].
func Decode(line []byte) (Record, error) {
	return decode(line, false)
}

func decode(line []byte, legacy bool) (Record, error) {
	fail := func(format string, args ...any) (Record, error) {
		return Record{}, fmt.Errorf("%w: "+format, append([]any{ErrCorrupt}, args...)...)
	}
	if len(line) == 0 || line[len(line)-1] != '\n' {
		return fail("a line ends with a newline")
	}
	dec := json.NewDecoder(bytes.NewReader(line[:len(line)-1]))
	dec.DisallowUnknownFields()
	var w wire
	if err := dec.Decode(&w); err != nil {
		return fail("%v", err)
	}
	r, err := w.record()
	if err != nil {
		return fail("%v", err)
	}
	// The header identifies its own format. A v2 run marker upgrades a
	// legacy file only after every preceding line has replayed under v1.
	if r.Kind == KindHeader {
		legacy = r.Format == legacyFormat
	}
	if r.Kind == KindRun && r.Format == Format {
		legacy = false
	}
	again, err := encode(r, legacy)
	if err != nil {
		return fail("%v", err)
	}
	if !bytes.Equal(again, line) {
		return fail("the line is not in the canonical encoding")
	}
	return r, nil
}
