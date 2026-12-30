package brokerwire

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"ataniq/internal/homegate/frame"
	"ataniq/internal/launchhandoff/definition"
)

// The request kinds, one byte each.
const (
	// KindStartHolder starts the holder unit with the v2 approved definition.
	// The v1 kind (1) is retired.
	KindStartHolder byte = 11
	// KindStartWorkload starts the workload unit of a launch.
	KindStartWorkload byte = 2
	// KindInspect inspects one unit of a launch.
	KindInspect byte = 3
	// KindSignal sends SIGTERM or SIGKILL to the recorded invocation of a unit.
	KindSignal byte = 4
	// KindEmpty asks for the emptiness proof of a recorded invocation.
	KindEmpty byte = 5
	// KindObserve records the first sight of a loaded unit.
	KindObserve byte = 6
	// KindFence removes a unit's go-file and inspects it.
	KindFence byte = 7
	// KindConsumed asks whether a name was consumed and sent.
	KindConsumed byte = 8
	// KindRetire removes a closed launch's runtime folders.
	KindRetire byte = 9
)

// DevExpirySignal is reserved for a dev launcher's expiry stop. Its body is
// exactly KindSignal's. Only the dev endpoints send or accept this frame.
const DevExpirySignal byte = 0x40

// The reply kinds.
const (
	// KindOK is the reply of a request that was served.
	KindOK byte = 0x80
	// KindRefused is the reply of a request that was refused.
	KindRefused byte = 0x81
)

// The closing stages of a name, as [ConsumedBody.Closed] says them.
const (
	StageRefused   = "refused"
	StageNeverSent = "never-sent"
	StageFenced    = "fenced"
	StageGone      = "gone"
	StageBootEnded = "boot-ended"
)

// Stages returns the closing stages of a name.
func Stages() []string {
	return []string{StageRefused, StageNeverSent, StageFenced, StageGone, StageBootEnded}
}

// The two signals the broker accepts, as the request's signal member spells
// them.
const (
	SIGTERM = "SIGTERM"
	SIGKILL = "SIGKILL"
)

// The bounds of the members.
const (
	// MaxLine is the longest launch record line a request carries, without
	// its LF.
	MaxLine = 8 << 10

	maxName         = 255
	maxDetail       = 200
	maxCgroupPath   = 4096
	maxCgroupID     = 128
	maxStateString  = 4096
	maxStateEntries = 64
)

// The refusal codes. The list is closed: [Codes] returns it, and a reply with
// any other code is malformed.
const (
	// The reasons of internal/assignment/launchrec, as they are.
	CodeMalformed       = "malformed"
	CodeBadSignature    = "bad-signature"
	CodeForeignLog      = "foreign-log"
	CodeForeignInstance = "foreign-instance"
	CodeOtherBoot       = "other-boot"
	CodeExpired         = "expired"
	CodeNameMismatch    = "name-mismatch"
	CodeDecisionMissing = "decision-missing"

	// CodeActivationOff: no managed activation record is installed (or the
	// launcher has no reader of it, or its layout names another record), so no
	// unit starts. It is the daemon's own word of N6 3.2.
	CodeActivationOff = "activation-off"
	// CodeActivationInvalid: the installed record, its signature or its pin is
	// damaged or untrusted, or its epoch is lower than the highest one the
	// launcher accepted, or reuses it.
	CodeActivationInvalid = "activation-invalid"
	// CodeActivationMismatch: the record does not match the launch: another
	// instance, a home or project outside its scope, or a launch record that
	// binds another activation digest than the installed one.
	CodeActivationMismatch = "activation-mismatch"
	// CodeBuildMismatch: an executable the start involves (the peer daemon's,
	// the launcher's own, the holder's or the starter's) does not hash to the
	// build the activation record names. It is distinct from digest-mismatch,
	// which is the trust root's digest file.
	CodeBuildMismatch = "build-mismatch"
	// CodeTrustRoot: a path of root's trust root fails its rules.
	CodeTrustRoot = "trust-root"
	// CodeUnknownProject: the record's project is not in root's projects file.
	CodeUnknownProject = "unknown-project"
	// CodeSupervisorRefused: a supervisor is never started by the launcher.
	CodeSupervisorRefused = "supervisor-refused"
	// CodeDigestMismatch: an executable's digest is not the pinned one.
	CodeDigestMismatch = "digest-mismatch"
	// CodeTaggedExecutable: an executable is a canary, owner-channel or dev
	// build, or carries the dev mark, or cannot be read.
	CodeTaggedExecutable = "tagged-executable"
	// CodeDevResidue: the dev configuration folder exists on a release host.
	CodeDevResidue = "dev-residue"
	// CodeLayoutMismatch: a unit name does not start with the layout's prefix.
	CodeLayoutMismatch = "layout-mismatch"
	// CodeNameUsed: the launch's names were consumed already.
	CodeNameUsed = "name-used"
	// CodeNameCollision: a name was consumed for another tuple digest.
	CodeNameCollision = "name-collision"
	// CodeOpenPredecessor: an earlier launch of the role is still open.
	CodeOpenPredecessor = "open-predecessor"
	// CodeParentNotLive: a coordinator's lead launch is not the live one.
	CodeParentNotLive = "parent-not-live"
	// CodeNotNewest: the launch is not the newest consumed launch of its role.
	CodeNotNewest = "not-newest"
	// CodeWorkloadSent: the workload of the launch was sent already.
	CodeWorkloadSent = "workload-sent"
	// CodeHolderNotLive: the holder is not observed, loaded and active.
	CodeHolderNotLive = "holder-not-live"
	// CodeGoFilePresent: the unit's go-file exists before the launcher placed it.
	CodeGoFilePresent = "go-file-present"
	// CodeFolderExists: a runtime folder of the launch exists already.
	CodeFolderExists = "folder-exists"
	// CodePtyLost: the launcher no longer holds the launch's PTY slave.
	CodePtyLost = "pty-lost"
	// CodeRecordRollback: the consumed-name record cannot be trusted, so
	// everything that depends on it is refused.
	CodeRecordRollback = "record-rollback"
	// CodeNotConsumed: the name was never consumed.
	CodeNotConsumed = "not-consumed"
	// CodeNotSent: the name was consumed and never sent.
	CodeNotSent = "not-sent"
	// CodeNotObserved: no first observation is recorded for the name.
	CodeNotObserved = "not-observed"
	// CodeInvocationChanged: the unit's invocation is not the recorded one.
	CodeInvocationChanged = "invocation-changed"
	// CodeUnbound: a loaded unit is not shown to be the unit of the launch.
	CodeUnbound = "unbound"
	// CodeNotLoaded: the unit is not loaded.
	CodeNotLoaded = "not-loaded"
	// CodeStillOpen: a name of the launch is still open.
	CodeStillOpen = "still-open"
	// CodeUnavailable: the manager, or the launcher's own files, did not answer.
	CodeUnavailable = "unavailable"
	// CodeStartLost: the outcome of a start is unknown: the manager's reply
	// was lost, or the launcher failed (to write the result or the first
	// observation, or to remove the go-file) after a start that may have been
	// delivered, or the unit it started is not shown to be the unit of the
	// launch or names no invocation or control group yet, or whose network
	// limit was not proven. Never unavailable or unbound, which say the start
	// was not sent.
	CodeStartLost = "start-lost"
	// CodePartialSignal: a SIGTERM reached some processes of the control
	// group and could not be sent to others (leadunit.ErrPartialSignal). The
	// signal is out: the daemon must not send it again on its next poll.
	CodePartialSignal = "partial-signal"
	// CodePtraceScope: the kernel's ptrace floor (kernel.yama.ptrace_scope)
	// is below 2 or cannot be read. At start-holder no name was consumed; at
	// start-workload no start was sent.
	CodePtraceScope = "ptrace-scope"
	// CodeHolderRefused means the holder returned a preflight refusal on
	// this start's carrier. Its unit was sent and still has to be closed.
	CodeHolderRefused = "holder-refused"
)

// Codes returns the refusal codes, in the order of the list above.
func Codes() []string {
	return []string{
		CodeMalformed, CodeBadSignature, CodeForeignLog, CodeForeignInstance, CodeOtherBoot, CodeExpired,
		CodeNameMismatch, CodeDecisionMissing,
		CodeActivationOff, CodeActivationInvalid, CodeActivationMismatch, CodeBuildMismatch,
		CodeTrustRoot, CodeUnknownProject, CodeSupervisorRefused, CodeDigestMismatch,
		CodeTaggedExecutable, CodeDevResidue, CodeLayoutMismatch, CodeNameUsed, CodeNameCollision,
		CodeOpenPredecessor, CodeParentNotLive, CodeNotNewest, CodeWorkloadSent, CodeHolderNotLive,
		CodeGoFilePresent, CodeFolderExists, CodePtyLost, CodeRecordRollback, CodeNotConsumed, CodeNotSent,
		CodeNotObserved, CodeInvocationChanged, CodeUnbound, CodeNotLoaded, CodeStillOpen, CodeUnavailable,
		CodeStartLost, CodePartialSignal, CodePtraceScope, CodeHolderRefused,
	}
}

// ValidCode reports whether code is in the closed list.
func ValidCode(code string) bool {
	for _, c := range Codes() {
		if c == code {
			return true
		}
	}
	return false
}

var (
	// ErrUnknownKind is returned for a request kind that is not one of the
	// nine.
	ErrUnknownKind = errors.New("brokerwire: unknown kind")
	// ErrInvalid is returned for a body that decodes but breaks a rule of its
	// members. It matches [frame.ErrMalformed].
	ErrInvalid = fmt.Errorf("%w: a member breaks its rule", frame.ErrMalformed)
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// Request is a decoded request body. The shape of a body depends on the kind.
type Request interface {
	// RequestSeq returns the sequence number the reply repeats.
	RequestSeq() uint64
	// Validate checks the rules of the members.
	Validate() error
}

// StartRequest is the body of KindStartWorkload and KindRetire: the signed
// launch record line. Its strict decoder refuses a holder_secret member as
// unknown.
type StartRequest struct {
	Seq  frame.Counter `json:"seq"`
	Line string        `json:"line"`
}

// HolderSecret is the launch's secret as start-holder carries it: the daemon
// drew it, and the launcher hands it only to the launch's holder. Its length
// is LaunchAuthSecretSize of internal/leadholder/wire, which a test of the
// launcher ties to it (this package keeps its imports). It travels as a JSON
// string of exactly 64 lower-case hex digits. Every fmt verb prints
// it as "redacted", and no error of the package holds a digit of it.
type HolderSecret [32]byte

// errHolderSecret names the member and its rule, never the value.
var errHolderSecret = fmt.Errorf("%w: holder_secret is not a string of lower-case hex digits of the secret's length", frame.ErrMalformed)

// MarshalJSON writes the 64 lower-case hex digits as a JSON string.
func (s HolderSecret) MarshalJSON() ([]byte, error) {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, 2*len(s)+2)
	out = append(out, '"')
	for _, b := range s {
		out = append(out, digits[b>>4], digits[b&0x0f])
	}
	return append(out, '"'), nil
}

// UnmarshalJSON reads exactly a JSON string of 64 lower-case hex digits; null,
// a number, another length, an upper-case digit and any other byte are
// refused with an error that matches [frame.ErrMalformed] and holds nothing
// of the input.
func (s *HolderSecret) UnmarshalJSON(b []byte) error {
	if len(b) != 2*len(s)+2 || b[0] != '"' || b[len(b)-1] != '"' {
		return errHolderSecret
	}
	var out HolderSecret
	defer clear(out[:])
	for i := range out {
		hi, ok1 := lowerHex(b[1+2*i])
		lo, ok2 := lowerHex(b[2+2*i])
		if !ok1 || !ok2 {
			return errHolderSecret
		}
		out[i] = hi<<4 | lo
	}
	*s = out
	return nil
}

func lowerHex(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	}
	return 0, false
}

// Format writes "redacted" for every verb, so that no formatted value, error
// or log line holds the secret.
func (s HolderSecret) Format(f fmt.State, _ rune) { io.WriteString(f, "redacted") }

// String returns "redacted".
func (s HolderSecret) String() string { return "redacted" }

// IsZero reports whether every byte of the secret is zero.
func (s *HolderSecret) IsZero() bool {
	var or byte
	for _, b := range s {
		or |= b
	}
	return or == 0
}

// StartHolderRequest is the body of KindStartHolder: the signed launch record
// line, the launch secret and the v2 definition envelope. Only the envelope
// is copied to start.definition. No reply carries the secret.
type StartHolderRequest struct {
	Seq          frame.Counter `json:"seq"`
	Line         string        `json:"line"`
	HolderSecret HolderSecret  `json:"holder_secret"`
	Definition   []byte        `json:"definition"`
	// Only dev endpoints send or accept the daemon's CLOCK_BOOTTIME ceiling.
	BootLimitNS frame.Counter `json:"boot_limit_ns,omitempty"`
}

// NameRequest is the body of KindInspect, KindObserve and KindFence: the line
// and one unit name of the launch.
type NameRequest struct {
	Seq  frame.Counter `json:"seq"`
	Line string        `json:"line"`
	Name string        `json:"name"`
}

// SignalRequest is the body of KindSignal. The invocation and control group
// are the daemon's recorded ones.
type SignalRequest struct {
	Seq            frame.Counter `json:"seq"`
	Line           string        `json:"line"`
	Name           string        `json:"name"`
	Signal         string        `json:"signal"`
	InvocationID   string        `json:"invocation_id"`
	ControlGroup   string        `json:"control_group"`
	ControlGroupID string        `json:"control_group_id"`
}

// EmptyRequest is the body of KindEmpty.
type EmptyRequest struct {
	Seq            frame.Counter `json:"seq"`
	Line           string        `json:"line"`
	Name           string        `json:"name"`
	InvocationID   string        `json:"invocation_id"`
	ControlGroup   string        `json:"control_group"`
	ControlGroupID string        `json:"control_group_id"`
}

// ConsumedRequest is the body of KindConsumed: a name and nothing else.
type ConsumedRequest struct {
	Seq  frame.Counter `json:"seq"`
	Name string        `json:"name"`
}

// RequestSeq returns the sequence number.
func (r *StartRequest) RequestSeq() uint64 { return uint64(r.Seq) }

// RequestSeq returns the sequence number.
func (r *StartHolderRequest) RequestSeq() uint64 { return uint64(r.Seq) }

// RequestSeq returns the sequence number.
func (r *NameRequest) RequestSeq() uint64 { return uint64(r.Seq) }

// RequestSeq returns the sequence number.
func (r *SignalRequest) RequestSeq() uint64 { return uint64(r.Seq) }

// RequestSeq returns the sequence number.
func (r *EmptyRequest) RequestSeq() uint64 { return uint64(r.Seq) }

// RequestSeq returns the sequence number.
func (r *ConsumedRequest) RequestSeq() uint64 { return uint64(r.Seq) }

func checkLine(line string) error {
	switch {
	case line == "" || len(line) > MaxLine:
		return invalid("line is not 1 to %d bytes", MaxLine)
	case strings.ContainsAny(line, "\n\x00"):
		return invalid("line holds an LF or a NUL")
	}
	return nil
}

// checkName checks a unit name by shape: 1 to 255 bytes of printable ASCII
// without a space. Which names the launch has is the server's check.
func checkName(name string) error {
	if name == "" || len(name) > maxName {
		return invalid("name is not 1 to %d bytes", maxName)
	}
	for i := 0; i < len(name); i++ {
		if name[i] <= 0x20 || name[i] >= 0x7f {
			return invalid("name is not printable ASCII without a space")
		}
	}
	return nil
}

func checkRecorded(inv, cg, cgid string) error {
	if len(inv) != 32 || strings.Trim(inv, "0123456789abcdef") != "" {
		return invalid("invocation_id is not 32 lower-case hex digits")
	}
	if cg == "" || cg[0] != '/' || len(cg) > maxCgroupPath || strings.ContainsFunc(cg, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return invalid("control_group is not an absolute path")
	}
	if cgid == "" || len(cgid) > maxCgroupID {
		return invalid("control_group_id is not 1 to %d bytes", maxCgroupID)
	}
	for i := 0; i < len(cgid); i++ {
		if cgid[i] <= 0x20 || cgid[i] >= 0x7f {
			return invalid("control_group_id is not printable ASCII without a space")
		}
	}
	return nil
}

// Validate checks the line.
func (r *StartRequest) Validate() error { return checkLine(r.Line) }

// Validate checks the line, the nonzero secret and the required definition envelope.
func (r *StartHolderRequest) Validate() error {
	if err := checkLine(r.Line); err != nil {
		return err
	}
	if r.HolderSecret.IsZero() {
		return invalid("holder_secret is all zero")
	}
	if _, err := definition.Parse(r.Definition); err != nil {
		return invalid("invalid approved definition")
	}
	return nil
}

// Validate checks the line and the name.
func (r *NameRequest) Validate() error {
	if err := checkLine(r.Line); err != nil {
		return err
	}
	return checkName(r.Name)
}

// Validate checks the members; the signal is SIGTERM or SIGKILL.
func (r *SignalRequest) Validate() error {
	if err := checkLine(r.Line); err != nil {
		return err
	}
	if err := checkName(r.Name); err != nil {
		return err
	}
	if r.Signal != SIGTERM && r.Signal != SIGKILL {
		return invalid("signal is not SIGTERM or SIGKILL")
	}
	return checkRecorded(r.InvocationID, r.ControlGroup, r.ControlGroupID)
}

// Validate checks the members.
func (r *EmptyRequest) Validate() error {
	if err := checkLine(r.Line); err != nil {
		return err
	}
	if err := checkName(r.Name); err != nil {
		return err
	}
	return checkRecorded(r.InvocationID, r.ControlGroup, r.ControlGroupID)
}

// Validate checks the name.
func (r *ConsumedRequest) Validate() error { return checkName(r.Name) }

// newRequest returns an empty request of the shape of kind.
func newRequest(kind byte) (Request, error) {
	switch kind {
	case KindStartHolder:
		return &StartHolderRequest{}, nil
	case KindStartWorkload, KindRetire:
		return &StartRequest{}, nil
	case KindInspect, KindObserve, KindFence:
		return &NameRequest{}, nil
	case KindSignal:
		return &SignalRequest{}, nil
	case KindEmpty:
		return &EmptyRequest{}, nil
	case KindConsumed:
		return &ConsumedRequest{}, nil
	}
	return nil, fmt.Errorf("%w: request kind %d", ErrUnknownKind, kind)
}

// KnownKind reports whether kind is one of the nine request kinds.
func KnownKind(kind byte) bool {
	_, err := newRequest(kind)
	return err == nil
}

// DecodeRequest decodes the body of a request of the given kind, strictly,
// and checks the rules of its members. An unknown kind is [ErrUnknownKind];
// any other failure matches [frame.ErrMalformed].
func DecodeRequest(kind byte, body []byte) (Request, error) {
	r, err := newRequest(kind)
	if err != nil {
		return nil, err
	}
	if err := frame.Unmarshal(body, r, frame.MaxFrame); err != nil {
		return nil, err
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	return r, nil
}

// WriteRequest writes the request as one frame of the given kind. The request
// must be of the shape of the kind and valid.
func WriteRequest(w io.Writer, kind byte, r Request) error {
	want, err := newRequest(kind)
	if err != nil {
		return err
	}
	if fmt.Sprintf("%T", want) != fmt.Sprintf("%T", r) {
		return fmt.Errorf("brokerwire: kind %d takes a %T, not a %T", kind, want, r)
	}
	if err := r.Validate(); err != nil {
		return err
	}
	return frame.WriteValue(w, kind, r, frame.MaxFrame)
}

// ReadFrame reads one frame from c: it waits at most idle for the first byte
// and, once one has arrived, started for the rest.
func ReadFrame(c net.Conn, idle, started time.Duration) (frame.Frame, error) {
	return frame.ReadConn(c, frame.MaxFrame, idle, started)
}

// StateBody is the state of one unit as the broker reports it: every member of
// leadunit.State but Description, Epoch, Intent and Ours, which a managed unit
// never uses. Active is the text of the active state. Names and DropInPaths
// are never null.
type StateBody struct {
	Unit           string   `json:"unit"`
	Loaded         bool     `json:"loaded"`
	Active         string   `json:"active"`
	InvocationID   string   `json:"invocation_id"`
	ControlGroup   string   `json:"control_group"`
	ControlGroupID string   `json:"control_group_id"`
	MainPID        int      `json:"main_pid"`
	BootID         string   `json:"boot_id"`
	Parent         string   `json:"parent"`
	Names          []string `json:"names"`
	Transient      bool     `json:"transient"`
	FragmentPath   string   `json:"fragment_path"`
	SourcePath     string   `json:"source_path"`
	DropInPaths    []string `json:"drop_in_paths"`
	Slice          string   `json:"slice"`
	User           string   `json:"user"`
}

// ConsumedBody answers the consumed-name question: whether the name was
// consumed, whether a start was sent for it, and the stage that closed it, or
// "" while it is open or unknown.
type ConsumedBody struct {
	Consumed bool   `json:"consumed"`
	Sent     bool   `json:"sent"`
	Closed   string `json:"closed"`
}

// OK is the reply of a request that was served. At most one of State, Empty
// and Consumed is set; none is set for the replies of signal and retire.
type OK struct {
	Seq      frame.Counter `json:"seq"`
	State    *StateBody    `json:"state"`
	Empty    *bool         `json:"empty"`
	Consumed *ConsumedBody `json:"consumed"`
}

// Refused is the reply of a request that was refused.
type Refused struct {
	Seq    frame.Counter `json:"seq"`
	Code   string        `json:"code"`
	Detail string        `json:"detail"`
}

func checkText(what, s string, max int) error {
	if len(s) > max {
		return invalid("%s is over %d bytes", what, max)
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] >= 0x7f {
			return invalid("%s is not printable ASCII", what)
		}
	}
	return nil
}

func checkList(what string, l []string) error {
	if l == nil {
		return invalid("%s is null, not a list", what)
	}
	if len(l) > maxStateEntries {
		return invalid("%s has over %d entries", what, maxStateEntries)
	}
	for _, s := range l {
		if err := checkText(what, s, maxStateString); err != nil {
			return err
		}
	}
	return nil
}

// Validate checks the members of the state: printable ASCII, bounded, and
// lists that are lists.
func (s *StateBody) Validate() error {
	for _, f := range []struct{ what, v string }{
		{"unit", s.Unit}, {"active", s.Active}, {"invocation_id", s.InvocationID}, {"control_group", s.ControlGroup},
		{"control_group_id", s.ControlGroupID}, {"boot_id", s.BootID}, {"parent", s.Parent},
		{"fragment_path", s.FragmentPath}, {"source_path", s.SourcePath}, {"slice", s.Slice}, {"user", s.User},
	} {
		if err := checkText(f.what, f.v, maxStateString); err != nil {
			return err
		}
	}
	if s.MainPID < 0 {
		return invalid("main_pid is negative")
	}
	if err := checkList("names", s.Names); err != nil {
		return err
	}
	return checkList("drop_in_paths", s.DropInPaths)
}

// Validate checks that the closing stage is empty or a stage, and that a name
// that was not consumed is not sent and not closed.
func (c *ConsumedBody) Validate() error {
	if c.Closed != "" {
		ok := false
		for _, s := range Stages() {
			ok = ok || s == c.Closed
		}
		if !ok {
			return invalid("closed is not a closing stage")
		}
	}
	if !c.Consumed && (c.Sent || c.Closed != "") {
		return invalid("a name that was not consumed is not sent or closed")
	}
	return nil
}

// Validate checks that at most one answer is set and each is valid.
func (o *OK) Validate() error {
	n := 0
	if o.State != nil {
		n++
		if err := o.State.Validate(); err != nil {
			return err
		}
	}
	if o.Empty != nil {
		n++
	}
	if o.Consumed != nil {
		n++
		if err := o.Consumed.Validate(); err != nil {
			return err
		}
	}
	if n > 1 {
		return invalid("a reply holds more than one answer")
	}
	return nil
}

// Validate checks that the code is in the closed list and the detail is at
// most 200 bytes of printable ASCII.
func (r *Refused) Validate() error {
	if !ValidCode(r.Code) {
		return invalid("code is not in the closed list")
	}
	return checkText("detail", r.Detail, maxDetail)
}

// Detail makes s a detail: printable ASCII only (anything else becomes '?')
// and at most 200 bytes.
func Detail(s string) string {
	b := []byte(s)
	if len(b) > maxDetail {
		b = b[:maxDetail]
	}
	for i, c := range b {
		if c < 0x20 || c >= 0x7f {
			b[i] = '?'
		}
	}
	return string(b)
}

// WriteOK writes an OK reply as one frame. A nil list of the state is written
// as an empty one.
func WriteOK(w io.Writer, o OK) error {
	if o.State != nil {
		s := *o.State
		if s.Names == nil {
			s.Names = []string{}
		}
		if s.DropInPaths == nil {
			s.DropInPaths = []string{}
		}
		o.State = &s
	}
	if err := o.Validate(); err != nil {
		return err
	}
	return frame.WriteValue(w, KindOK, o, frame.MaxFrame)
}

// WriteRefused writes a refusal as one frame; the detail is made printable and
// short first.
func WriteRefused(w io.Writer, r Refused) error {
	r.Detail = Detail(r.Detail)
	if err := r.Validate(); err != nil {
		return err
	}
	return frame.WriteValue(w, KindRefused, r, frame.MaxFrame)
}

// DecodeReply decodes a reply frame: exactly one of the two results is set.
func DecodeReply(f frame.Frame) (*OK, *Refused, error) {
	switch f.Kind {
	case KindOK:
		var o OK
		if err := frame.Unmarshal(f.Body, &o, frame.MaxFrame); err != nil {
			return nil, nil, err
		}
		if err := o.Validate(); err != nil {
			return nil, nil, err
		}
		return &o, nil, nil
	case KindRefused:
		var r Refused
		if err := frame.Unmarshal(f.Body, &r, frame.MaxFrame); err != nil {
			return nil, nil, err
		}
		if err := r.Validate(); err != nil {
			return nil, nil, err
		}
		return nil, &r, nil
	}
	return nil, nil, fmt.Errorf("%w: reply kind %d", ErrUnknownKind, f.Kind)
}
