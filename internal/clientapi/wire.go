package clientapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// Protocol is the legacy protocol used by Client.
const Protocol = "ataniq.client/1"

// ProtocolV2 selects managed operations on servers with a ManagedHandler.
const ProtocolV2 = "ataniq.client/2"

// The limits of the wire. They are advertised in the hello result.
const (
	// MaxRequestBytes is the longest request line, without its LF.
	MaxRequestBytes = 64 << 10
	// MaxResponseBytes is the longest response line, with its LF.
	MaxResponseBytes = 1 << 20
	// MaxRequestIDLen is the longest request_id.
	MaxRequestIDLen = 64
)

// The operations of version 1. Both are read-only.
const (
	// OpHello asks for the protocols, limits and operations the server offers.
	OpHello = "hello"
	// OpStatus asks for the daemon block and the leads.
	OpStatus = "status"
)

// Operations returns the operations version 1 offers, in a fresh slice.
func Operations() []string { return []string{OpHello, OpStatus} }

// SupportedProtocols returns the legacy protocol advertisement in a fresh slice.
func SupportedProtocols() []string { return []string{Protocol} }

// ErrorCode is the machine-readable code of an error response. The codes are
// constants.
type ErrorCode string

// The error codes.
const (
	// CodeInvalidRequest: the line is not UTF-8, not JSON, not an object, or
	// lacks or mistypes a required field.
	CodeInvalidRequest ErrorCode = "invalid-request"
	// CodeTooLarge: the request line is over the request cap. The connection
	// is closed after this response.
	CodeTooLarge ErrorCode = "too-large"
	// CodeUnsupportedProtocol: the protocol name is not spoken by the server.
	// The error carries the supported protocols.
	CodeUnsupportedProtocol ErrorCode = "unsupported-protocol"
	// CodeUnsupportedOperation: the operation is not "hello" or "status".
	CodeUnsupportedOperation ErrorCode = "unsupported-operation"
	// CodeUnauthorized: the peer UID differs from the server's. The
	// connection is closed after this response.
	CodeUnauthorized ErrorCode = "unauthorized"
	// CodeForbidden refuses a wire-supplied principal or a managed request
	// without current proof and permission for the target and operation.
	CodeForbidden ErrorCode = "forbidden"
	// CodeBusy: the server is at its connection cap. The connection is closed
	// after this response.
	CodeBusy ErrorCode = "busy"
	// CodeInternal: the handler failed or panicked, or the response would
	// exceed the response cap.
	CodeInternal ErrorCode = "internal"
)

// Fixed texts of the error messages. None includes anything a peer sent.
const (
	msgInvalidRequest       = "the request is not a valid request object"
	msgTooLarge             = "the request line exceeds the request limit"
	msgUnsupportedProtocol  = "the protocol is not supported"
	msgUnsupportedOperation = "the operation is not supported"
	msgUnauthorized         = "the peer is not authorized"
	msgForbidden            = "the managed request is not authorized"
	msgBusy                 = "the server is at its connection limit"
	msgInternal             = "the request could not be served"
	msgResponseTooLarge     = "the response exceeds the response limit"
)

// ErrorBody is the error member of an error response.
type ErrorBody struct {
	// Code is the machine-readable code.
	Code ErrorCode `json:"code"`
	// Message is a fixed text for the code; it never echoes peer input.
	Message string `json:"message"`
	// SupportedProtocols is set only with CodeUnsupportedProtocol.
	SupportedProtocols []string `json:"supported_protocols,omitempty"`
}

// Request is the request object a client sends.
type Request struct {
	// Protocol is the protocol name.
	Protocol string `json:"protocol"`
	// RequestID is chosen by the client, 1 to 64 printable ASCII characters,
	// and echoed in the response.
	RequestID string `json:"request_id"`
	// Op is "hello" or "status", or the name of an extension operation that
	// the server's hello result lists.
	Op string `json:"op"`
	// Target is the opaque target ID from managed hello, required for a
	// managed operation other than hello. Version 1 ignores it.
	Target string `json:"target,omitempty"`
	// Params is the operation's parameters: optional, and a JSON object when
	// present. "hello" and "status" ignore it. It lies inside the request
	// line cap.
	Params json.RawMessage `json:"params,omitempty"`
}

// Response is a response as a client reads it. The server writes the same
// shape with either Result or Error.
type Response struct {
	// Protocol is the protocol name the server answered in.
	Protocol string `json:"protocol"`
	// RequestID echoes the request's; it is empty only when the server could
	// not read a valid one, or answered a connection-level refusal.
	RequestID string `json:"request_id"`
	// OK is true when Result is set and false when Error is set.
	OK bool `json:"ok"`
	// Result is the operation's result.
	Result json.RawMessage `json:"result,omitempty"`
	// Error describes the failure.
	Error *ErrorBody `json:"error,omitempty"`
}

// Limits are the limits a server advertises.
type Limits struct {
	// MaxRequestBytes is the longest request line, without its LF.
	MaxRequestBytes int `json:"max_request_bytes"`
	// MaxResponseBytes is the longest response line, with its LF.
	MaxResponseBytes int `json:"max_response_bytes"`
	// IdleTimeoutSeconds is how long a connection may wait without a complete
	// request before the server closes it.
	IdleTimeoutSeconds int `json:"idle_timeout_seconds"`
	// MaxConnections is the connection cap.
	MaxConnections int `json:"max_connections"`
}

// HelloResult is the result of the hello operation.
type HelloResult struct {
	// Protocols are the protocol names the server speaks.
	Protocols []string `json:"protocols"`
	// Limits are the server's limits.
	Limits Limits `json:"limits"`
	// Operations are the operations offered.
	Operations []string `json:"operations"`
	// Mutations is false unless a registered extension declares mutations; no
	// release build registers one.
	Mutations bool `json:"mutations"`
	// Version is the daemon's version string.
	Version string `json:"version"`
	// DevLaunch is present only on a daemon built for the dev launch mode, and
	// never on a release daemon. See [DevLaunch].
	DevLaunch *DevLaunch `json:"dev_launch,omitempty"`
}

// TargetCapabilities maps each visible target ID to the operations the
// principal may request for it. IDs are nonempty UTF-8 strings, opaque and
// compared in full. An empty operation list denotes a visible target.
type TargetCapabilities map[string][]string

// forHello checks that each advertised target and operation can be requested.
// Encode empty collections as objects and arrays without modifying the policy.
func (caps TargetCapabilities) forHello() (TargetCapabilities, bool) {
	view := make(TargetCapabilities, len(caps))
	for id, ops := range caps {
		if id == "" || !utf8.ValidString(id) {
			return nil, false
		}
		for _, op := range ops {
			if !validOperationName(op) {
				return nil, false
			}
		}
		if ops == nil {
			ops = []string{}
		}
		view[id] = slices.Clone(ops)
	}
	return view, true
}

// permitsView checks every target (including read-only inventory rows with
// no operations) and operation already encoded into a hello response.
func (caps TargetCapabilities) permitsView(view TargetCapabilities) bool {
	for id, advertised := range view {
		current, ok := caps[id]
		if !ok {
			return false
		}
		if slices.Equal(current, advertised) {
			continue
		}
		allowed := make(map[string]bool, len(current))
		for _, op := range current {
			allowed[op] = true
		}
		for _, op := range advertised {
			if !allowed[op] {
				return false
			}
		}
	}
	return true
}

// ManagedHelloResult advertises the protocols and effective wire limits of
// the server, and only the capabilities visible to the authenticated caller.
type ManagedHelloResult struct {
	Protocols    []string           `json:"protocols"`
	Limits       Limits             `json:"limits"`
	Capabilities TargetCapabilities `json:"capabilities"`
}

// DaemonStatus is the daemon block of the status result.
type DaemonStatus struct {
	// PID is the daemon's process ID.
	PID int `json:"pid"`
	// StartedAt is when the daemon started.
	StartedAt time.Time `json:"started_at"`
	// RegistryRevision is the registry's current revision.
	RegistryRevision uint64 `json:"registry_revision"`
	// BootID is the boot identity the daemon read.
	BootID string `json:"boot_id"`
	// LastReconcileCompleted tells whether the last reconcile ran to its end.
	LastReconcileCompleted bool `json:"last_reconcile_completed"`
	// LastReconcileAt is when the last reconcile ended or stopped; null when
	// none has run.
	LastReconcileAt *time.Time `json:"last_reconcile_at"`
}

// RequestedProfile is the profile a lead was asked to run with.
type RequestedProfile struct {
	// Provider is the provider name.
	Provider string `json:"provider"`
	// Version is the requested provider version.
	Version string `json:"version"`
	// Model is the requested model.
	Model string `json:"model"`
	// Effort is the requested effort.
	Effort string `json:"effort"`
	// PermissionMode is the requested permission mode.
	PermissionMode string `json:"permission_mode"`
	// AccessMode is the requested access mode.
	AccessMode string `json:"access_mode"`
}

// Observed is one observed value: either not observed, or observed with a
// value. On the wire it is {"observed":false} or {"observed":true,"value":"..."}.
type Observed struct {
	// Observed tells whether the value was seen.
	Observed bool
	// Value is the value seen; meaningful only when Observed is true.
	Value string
}

// Observe returns an observed value.
func Observe(value string) Observed { return Observed{Observed: true, Value: value} }

// MarshalJSON writes the wire form; an observed empty value still carries its
// "value" member, and an unobserved one never does.
func (o Observed) MarshalJSON() ([]byte, error) {
	if !o.Observed {
		return []byte(`{"observed":false}`), nil
	}
	v, err := json.Marshal(o.Value)
	if err != nil {
		return nil, err
	}
	return append(append([]byte(`{"observed":true,"value":`), v...), '}'), nil
}

// UnmarshalJSON reads the wire form.
func (o *Observed) UnmarshalJSON(b []byte) error {
	var w struct {
		Observed bool   `json:"observed"`
		Value    string `json:"value"`
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	o.Observed, o.Value = w.Observed, ""
	if w.Observed {
		o.Value = w.Value
	}
	return nil
}

// ObservedProfile is the profile the daemon saw the lead running with, each
// field observed or not.
type ObservedProfile struct {
	// Provider is the observed provider.
	Provider Observed `json:"provider"`
	// Version is the observed provider version.
	Version Observed `json:"version"`
	// Model is the observed model.
	Model Observed `json:"model"`
	// Effort is the observed effort.
	Effort Observed `json:"effort"`
	// PermissionMode is the observed permission mode.
	PermissionMode Observed `json:"permission_mode"`
	// AccessMode is the observed access mode.
	AccessMode Observed `json:"access_mode"`
}

// LaunchIntent is the lead's last journaled launch intent.
type LaunchIntent struct {
	// ID is the intent identifier.
	ID string `json:"id"`
	// Epoch is the epoch the intent opened.
	Epoch uint64 `json:"epoch"`
	// Unit is the unit name the intent named.
	Unit string `json:"unit"`
	// Outcome is the intent's outcome as the registry records it.
	Outcome string `json:"outcome"`
}

// The kinds of an entry in the status result.
const (
	// KindLead is a project's lead.
	KindLead = "lead"
	// KindSupervisor is the supervisor.
	KindSupervisor = "supervisor"
	// KindCoordinator is a feature's coordinator. It is a record, not a lead:
	// it has no seat, gives no approval and is no handoff target.
	KindCoordinator = "coordinator"
)

// The shown states an entry of the status result can have. Every kind uses
// the same vocabulary, and StateStalled is the one a lead and the supervisor
// do not show. The server does not check State against this list; it tells a
// client what to expect.
const (
	// StateDesired: wanted, and nothing launched yet.
	StateDesired = "desired"
	// StateStarting: a launch is under way.
	StateStarting = "starting"
	// StateReady: the entry is up.
	StateReady = "ready"
	// StateDegraded: the entry is up but not fully well.
	StateDegraded = "degraded"
	// StateStalled: a coordinator that is not making progress. It is replaced
	// only after it is proven stopped.
	StateStalled = "stalled"
	// StateStopping: a stop is under way.
	StateStopping = "stopping"
	// StateStopped: proven stopped.
	StateStopped = "stopped"
	// StateEnded: ended, proven.
	StateEnded = "ended"
	// StateUnknown: the state is not proven.
	StateUnknown = "unknown"
)

// LeadStatus is one entry in the status result: a lead, the supervisor or a
// coordinator, told apart by Kind. The fields Feature, Parent, ParentEpoch,
// Instance and Identity belong to a coordinator; they are omitted from the
// wire (not null, not empty) for a lead and the supervisor, and a client
// reads an absent one as unset. The server passes the entries of the handler
// through and does not check them: the handler must leave those fields unset
// for a lead and the supervisor, and must keep the invariants of a
// coordinator's entry (Instance equals Epoch, Identity has the form that the
// leadrole package gives).
type LeadStatus struct {
	// Role is the canonical role string: "<project>/lead", "supervisor" or,
	// for a coordinator, "<project>/coord/<feature>".
	Role string `json:"role"`
	// Kind is the role kind: "lead", "supervisor" or "coordinator".
	Kind string `json:"kind"`
	// Project is the project, empty for the supervisor.
	Project string `json:"project"`
	// Manager is the manager of the entry's unit.
	Manager string `json:"manager"`
	// Epoch is the entry's current epoch. For a coordinator it is the
	// instance number.
	Epoch uint64 `json:"epoch"`
	// Desired is the desired state.
	Desired string `json:"desired"`
	// State is the shown state: one of the State constants.
	State string `json:"state"`
	// ReasonCode is the machine-readable reason of the state.
	ReasonCode string `json:"reason_code"`
	// ReasonDetail is the reason's detail text.
	ReasonDetail string `json:"reason_detail"`
	// EvidenceKind is the kind of evidence behind the state.
	EvidenceKind string `json:"evidence_kind"`
	// Since is when the entry entered the state.
	Since time.Time `json:"since"`
	// Requested is the requested profile. For a coordinator Provider is the
	// launch runtime and Model the launch model.
	Requested RequestedProfile `json:"requested"`
	// Observed is the observed profile.
	Observed ObservedProfile `json:"observed"`
	// LaunchIntent is the last launch intent; null when none was journaled.
	LaunchIntent *LaunchIntent `json:"launch_intent"`
	// Feature is a coordinator's feature. Omitted for a lead and the
	// supervisor.
	Feature string `json:"feature,omitempty"`
	// Parent is the role string of a coordinator's parent lead. Omitted for a
	// lead and the supervisor.
	Parent string `json:"parent,omitempty"`
	// ParentEpoch is the parent lead's epoch at the coordinator's launch. A
	// pointer so that an epoch of 0 is still told from an absent one. Omitted
	// for a lead and the supervisor.
	ParentEpoch *uint64 `json:"parent_epoch,omitempty"`
	// Instance is a coordinator's instance number, which is also its epoch. A
	// pointer for the same reason. Omitted for a lead and the supervisor.
	Instance *uint64 `json:"instance,omitempty"`
	// Identity is a coordinator's identity string,
	// "<project>-lead@e<parent epoch>:coord:<feature>:<instance>". It is an
	// identifier only: a client compares it whole and never uses it as a path
	// or ref component, nor matches a prefix of it. Omitted for a lead and
	// the supervisor.
	Identity string `json:"identity,omitempty"`
}

// ManagedControls describes local control components only. A ready listener
// says nothing about a connected peer, authorization or launch eligibility.
type ManagedControls struct {
	Journal  string `json:"journal"`
	Desk     string `json:"desk"`
	Admin    string `json:"admin"`
	SeatGate string `json:"seat_gate"`
}

const (
	ControlReady    = "ready"
	ControlDegraded = "degraded"
	ControlDisabled = "disabled"
	ControlUnknown  = "unknown"
)

func (c *ManagedControls) UnmarshalJSON(raw []byte) error {
	var fields map[string]string
	bad := errors.New("clientapi: invalid managed controls")
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 4 || repeatsKey(raw) {
		return bad
	}
	for _, key := range []string{"journal", "desk", "admin", "seat_gate"} {
		switch fields[key] {
		case ControlReady:
			if fields["journal"] != ControlReady {
				return bad
			}
		case ControlDegraded, ControlUnknown:
		case ControlDisabled:
			if key != "admin" && key != "seat_gate" {
				return bad
			}
		default:
			return bad
		}
	}
	*c = ManagedControls{Journal: fields["journal"], Desk: fields["desk"], Admin: fields["admin"], SeatGate: fields["seat_gate"]}
	return nil
}

// StatusResult is the result of the status operation.
type StatusResult struct {
	// Daemon is the daemon block.
	Daemon DaemonStatus `json:"daemon"`
	// Leads are the entries the registry holds: leads, the supervisor and
	// coordinators, told apart by their Kind.
	Leads []LeadStatus `json:"leads"`
	// ManagedControls is absent on ordinary and older daemons.
	ManagedControls *ManagedControls `json:"managed_controls,omitempty"`
	// DevLaunch is present only on a daemon built for the dev launch mode, and
	// never on a release daemon. See [DevLaunch].
	DevLaunch *DevLaunch `json:"dev_launch,omitempty"`
}

// Handler supplies the scratch inventory for the local version 1 listener.
// Its status rows and summary must come from scratch state. Both methods
// are read-only and may be called concurrently from several connections.
type Handler interface {
	// Hello returns the hello result. The server fills Protocols, Limits,
	// Operations and Mutations itself, as they describe the server; the
	// handler supplies Version.
	Hello(ctx context.Context) HelloResult
	// Status returns the status result. An error becomes an "internal"
	// response; its text is not sent.
	Status(ctx context.Context) (StatusResult, error)
}

// validRequestID reports whether id is 1 to 64 printable ASCII characters.
func validRequestID(id string) bool {
	if len(id) < 1 || len(id) > MaxRequestIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] < 0x20 || id[i] > 0x7e {
			return false
		}
	}
	return true
}

// repeatsKey reports whether the JSON object in raw, already known to be
// valid, has a top-level key twice, compared after unescaping. A map decode
// keeps the last of two equal keys, so a reader that kept the first, such as a
// logger or a proxy, would see another request than the one that is served.
func repeatsKey(raw []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil { // the opening brace
		return true
	}
	seen := make(map[string]struct{})
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok {
			return true
		}
		if _, dup := seen[key]; dup {
			return true
		}
		seen[key] = struct{}{}
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			return true
		}
	}
	return false
}

// decodeRequest is the gate to dispatch for the two base operations. It
// returns the request ID to echo (valid or empty), the operation (only OpHello
// or OpStatus) and, on failure, the error body to answer with. Fields are
// matched by exact name; unknown fields are ignored; a top-level key that
// appears twice is invalid.
func decodeRequest(line []byte) (id, op string, fail *ErrorBody) {
	id, op, _, fail = decodeRequestExt(line, nil)
	return id, op, fail
}

// decodeRequestExt is [decodeRequest] for a server with extensions: an
// operation that exts has is dispatched too, with its params. For such an
// operation the params member, when present, must be a JSON object without a
// repeated top-level key, or the request is invalid; the returned params are
// nil when the member is absent. For the base operations params is ignored and
// returned nil, as any unknown field is.
func decodeRequestExt(line []byte, exts *extensionSet) (id, op string, params json.RawMessage, fail *ErrorBody) {
	req, fail := parseRequest(line, exts, Protocol)
	return req.RequestID, req.Op, req.Params, fail
}

// parseRequest uses the protocol of the endpoint for every response envelope.
func parseRequest(line []byte, exts *extensionSet, protocol string) (Request, *ErrorBody) {
	req := Request{Protocol: protocol}
	invalid := &ErrorBody{Code: CodeInvalidRequest, Message: msgInvalidRequest}
	if !utf8.Valid(line) {
		return req, invalid
	}
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return req, invalid
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil || fields == nil {
		return req, invalid
	}
	if repeatsKey(trimmed) {
		return req, invalid
	}
	str := func(name string) (string, bool) {
		raw, ok := fields[name]
		if !ok || len(raw) == 0 || raw[0] != '"' {
			return "", false
		}
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return "", false
		}
		return s, true
	}
	proto, hasProtocol := str("protocol")
	rid, ok := str("request_id")
	if !ok || !validRequestID(rid) {
		return req, invalid
	}
	req.RequestID = rid
	if !hasProtocol {
		return req, invalid
	}
	if proto != req.Protocol {
		return req, &ErrorBody{Code: CodeUnsupportedProtocol, Message: msgUnsupportedProtocol, SupportedProtocols: []string{protocol}}
	}
	if _, claim := fields["principal"]; proto == ProtocolV2 && claim {
		return req, &ErrorBody{Code: CodeForbidden, Message: msgForbidden}
	}
	op, ok := str("op")
	if !ok {
		return req, invalid
	}
	if op == OpHello || (proto == Protocol && op == OpStatus) {
		req.Op = op
		return req, nil
	}
	if proto == ProtocolV2 {
		if !validOperationName(op) {
			return req, &ErrorBody{Code: CodeUnsupportedOperation, Message: msgUnsupportedOperation}
		}
		req.Target, ok = str("target")
		if !ok || req.Target == "" || !pairedSurrogates(fields["target"]) {
			return req, invalid
		}
	} else if !exts.has(op) {
		return req, &ErrorBody{Code: CodeUnsupportedOperation, Message: msgUnsupportedOperation}
	}
	if raw, present := fields["params"]; present {
		if len(raw) == 0 || raw[0] != '{' || repeatsKey(raw) {
			return req, invalid
		}
		req.Params = raw
	}
	req.Op = op
	return req, nil
}

// pairedSurrogates checks a syntactically valid JSON string. encoding/json
// silently replaces lone UTF-16 surrogates with U+FFFD, which may itself
// be the ID of a different target.
func pairedSurrogates(raw []byte) bool {
	for {
		i := bytes.IndexByte(raw, '\\')
		if i < 0 {
			return true
		}
		raw = raw[i+1:]
		if raw[0] != 'u' {
			raw = raw[1:]
			continue
		}
		n, _ := strconv.ParseUint(string(raw[1:5]), 16, 16)
		raw = raw[5:]
		if !utf16.IsSurrogate(rune(n)) {
			continue
		}
		if n >= 0xdc00 || len(raw) < 6 || !bytes.HasPrefix(raw, []byte(`\u`)) {
			return false
		}
		low, _ := strconv.ParseUint(string(raw[2:6]), 16, 16)
		if low < 0xdc00 || low > 0xdfff {
			return false
		}
		raw = raw[6:]
	}
}

// DevLaunch is the banner of a daemon in the dev launch mode: the waiver that
// stands in for the signed go on a scratch machine, as the daemon read it when
// it started. It is the `dev_launch` member of the hello and the status result.
//
// It is set only by a daemon built with the dev launch tag, from its verified
// waiver; a release daemon never sets it. A client that shows a daemon's state
// shows it whenever it is present and cannot hide it. A client that decodes
// the member decodes it strictly: a member that is malformed in any way fails
// the whole call, so a malformed banner is never dropped. [Client] does that
// for the hello and status results: it refuses a result whose member is null,
// not an object, spelled in another case or present twice before it decodes
// the result, as a plain decode of a result would drop the member on a null. The waiver's reason
// text is not on the wire; it is in the daemon's log line only.
//
// The methods are on this type and never on the two results: the console's
// client embeds [HelloResult] in a type of its own and decodes it through a
// method it would otherwise promote.
type DevLaunch struct {
	// WaiverSHA256 is the waiver's digest: exactly 64 lower-case hex digits.
	WaiverSHA256 string
	// Words is the digest as the owner reads it: exactly eight words, one space
	// between them, each 1 to 16 bytes of a-z.
	Words string
	// NotAfter is when the waiver ends: in UTC, a whole second. On the wire it
	// is the 20 bytes YYYY-MM-DDTHH:MM:SSZ.
	NotAfter time.Time
	// Epoch is the waiver's activation epoch, at least 1.
	Epoch uint64
	// Projects are the projects the waiver covers: 1 to 64 names, sorted in
	// byte order, none twice, each the grammar of a project name (1 to 63 bytes
	// of a-z, 0-9 and hyphen, not starting or ending with a hyphen).
	Projects []string
}

// The limits and the layout of the banner.
const (
	devLaunchWords       = 8
	devLaunchWordMax     = 16
	devLaunchProjectsMax = 64
	devLaunchProjectMax  = 63
	devLaunchTimeLayout  = "2006-01-02T15:04:05Z"
	devLaunchTimeLen     = len(devLaunchTimeLayout)
)

// The fixed texts of a refusal. They name the member and the rule, never a
// value.
var (
	errDevLaunchObject   = errors.New("clientapi: dev_launch: expected one object with exactly the members waiver_sha256, words, not_after, epoch and projects, each once")
	errDevLaunchDigest   = errors.New("clientapi: dev_launch.waiver_sha256: expected 64 lower-case hex digits")
	errDevLaunchWords    = errors.New("clientapi: dev_launch.words: expected eight words of 1 to 16 letters a-z, one space apart")
	errDevLaunchNotAfter = errors.New("clientapi: dev_launch.not_after: expected a whole second in UTC, YYYY-MM-DDTHH:MM:SSZ")
	errDevLaunchEpoch    = errors.New("clientapi: dev_launch.epoch: expected an integer of at least 1")
	errDevLaunchProjects = errors.New("clientapi: dev_launch.projects: expected 1 to 64 sorted project names with no duplicate")
)

// Validate checks every rule of the member. Its errors are fixed texts that
// name the member and the rule and never a value.
func (d DevLaunch) Validate() error {
	if len(d.WaiverSHA256) != 64 || !lowerHex(d.WaiverSHA256) {
		return errDevLaunchDigest
	}
	words := strings.Split(d.Words, " ")
	if len(words) != devLaunchWords {
		return errDevLaunchWords
	}
	for _, w := range words {
		if len(w) < 1 || len(w) > devLaunchWordMax || !lowerLetters(w) {
			return errDevLaunchWords
		}
	}
	if d.NotAfter.Location() != time.UTC || d.NotAfter.Nanosecond() != 0 ||
		len(d.NotAfter.Format(devLaunchTimeLayout)) != devLaunchTimeLen {
		return errDevLaunchNotAfter
	}
	if d.Epoch < 1 {
		return errDevLaunchEpoch
	}
	if len(d.Projects) < 1 || len(d.Projects) > devLaunchProjectsMax {
		return errDevLaunchProjects
	}
	for i, p := range d.Projects {
		if !validDevLaunchProject(p) || i > 0 && d.Projects[i-1] >= p {
			return errDevLaunchProjects
		}
	}
	return nil
}

// Clone returns a deep copy; nil gives nil.
func (d *DevLaunch) Clone() *DevLaunch {
	if d == nil {
		return nil
	}
	c := *d
	c.Projects = slices.Clone(d.Projects)
	return &c
}

// devLaunchWire is the member as it is written, the names and the order of the
// wire.
type devLaunchWire struct {
	WaiverSHA256 string   `json:"waiver_sha256"`
	Words        string   `json:"words"`
	NotAfter     string   `json:"not_after"`
	Epoch        uint64   `json:"epoch"`
	Projects     []string `json:"projects"`
}

// MarshalJSON refuses a value that does not [DevLaunch.Validate], so that a
// server answers "internal" rather than send a malformed banner.
func (d DevLaunch) MarshalJSON() ([]byte, error) {
	if err := d.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(devLaunchWire{
		WaiverSHA256: d.WaiverSHA256,
		Words:        d.Words,
		NotAfter:     d.NotAfter.Format(devLaunchTimeLayout),
		Epoch:        d.Epoch,
		Projects:     d.Projects,
	})
}

// UnmarshalJSON reads the member strictly: one object with exactly the five
// names, spelled exactly, none repeated, none null, each of its JSON type, then
// [DevLaunch.Validate]. It changes the receiver only when all of that holds.
func (d *DevLaunch) UnmarshalJSON(raw []byte) error {
	fields, ok := strictObject(raw, "waiver_sha256", "words", "not_after", "epoch", "projects")
	if !ok {
		return errDevLaunchObject
	}
	var v DevLaunch
	var err error
	if v.WaiverSHA256, ok = strictString(fields["waiver_sha256"]); !ok {
		return errDevLaunchDigest
	}
	if v.Words, ok = strictString(fields["words"]); !ok {
		return errDevLaunchWords
	}
	at, ok := strictString(fields["not_after"])
	if !ok {
		return errDevLaunchNotAfter
	}
	// time.Parse takes a fraction after the seconds and this layout has none:
	// the round trip refuses what is not exactly the 20 bytes.
	if v.NotAfter, err = time.Parse(devLaunchTimeLayout, at); err != nil ||
		v.NotAfter.Format(devLaunchTimeLayout) != at {
		return errDevLaunchNotAfter
	}
	if v.Epoch, ok = strictUint(fields["epoch"]); !ok {
		return errDevLaunchEpoch
	}
	if raw := fields["projects"]; len(raw) == 0 || raw[0] != '[' || json.Unmarshal(raw, &v.Projects) != nil {
		return errDevLaunchProjects
	}
	if err := v.Validate(); err != nil {
		return err
	}
	*d = v
	return nil
}

// errDevLaunchMember is the fixed text of a refusal of the member as a member
// of its result, before the member itself is read.
var errDevLaunchMember = errors.New("clientapi: dev_launch: expected the member absent, or present once, spelled exactly, holding an object")

// optionalObjectOK checks the member on the result as a whole. A pointer's
// decoder is not called for null and sees one value of a repeated key. The
// member may be absent; when present it must be spelled exactly, occur once
// and hold a JSON object. What is inside the object is the member's
// own decoder's to check. A result that is not an object, or is not JSON, is
// left to the decode that follows.
func optionalObjectOK(raw []byte, name string) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return true
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		return true
	}
	seen := false
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok {
			return true
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return true
		}
		if !strings.EqualFold(key, name) {
			continue
		}
		if key != name || seen {
			return false
		}
		seen = true
		if v := bytes.TrimSpace(value); len(v) == 0 || v[0] != '{' {
			return false
		}
	}
	return true
}

// strictUint reads a JSON integer written as digits only: no sign, fraction or
// exponent.
func strictUint(raw json.RawMessage) (uint64, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || len(raw) > 20 {
		return 0, false
	}
	for _, c := range raw {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(string(raw), 10, 64)
	return n, err == nil
}

func lowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func lowerLetters(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 'a' || c > 'z' {
			return false
		}
	}
	return true
}

// validDevLaunchProject is the grammar of a project name (the lead role's),
// written out here because this package imports no other package of the module:
// 1 to 63 bytes of a-z, 0-9 and hyphen, not starting or ending with a hyphen.
func validDevLaunchProject(p string) bool {
	if len(p) < 1 || len(p) > devLaunchProjectMax || p[0] == '-' || p[len(p)-1] == '-' {
		return false
	}
	for i := 0; i < len(p); i++ {
		if c := p[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}
