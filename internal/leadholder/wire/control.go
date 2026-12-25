package wire

import "encoding/json"

// Operation is what the daemon asks of the holder on the control socket.
type Operation string

const (
	// OpTicket gives the holder a single-use attach ticket that the caller
	// minted (see [NewTicket]) for one attach role. The holder does not mint
	// tickets: the daemon gives the holder the ticket and the console the
	// same ticket (the lead-hosting design, section 2.1). A managed holder
	// takes only bound viewer tickets: a viewer ticket with an
	// [AttachBinding], which is the daemon's assertion of the desk stream and
	// the launch, compared by the holder but not verifiable by it. It answers
	// a writer ticket [CodeWriterRefused] and a binding for another launch
	// [CodeWrongLaunch]. A scratch holder refuses a binding.
	OpTicket Operation = "ticket"
	// OpStatus asks for the holder's [Status].
	OpStatus Operation = "status"
	// OpStop asks the holder to stop its lead.
	OpStop Operation = "stop"
	// OpReleaseWriter removes the current writer.
	OpReleaseWriter Operation = "release-writer"
	// OpInject asks the holder to deliver a message to its lead. The request
	// carries the message's id and text; the answer is a [Response] with an
	// [InjectResult], or a refusal ([CodeDisabled], [CodeWrongEpoch],
	// [CodeBusy], [CodeBadRequest]) when nothing was written. A holder that
	// has no deliverer answers [CodeDisabled].
	OpInject Operation = "inject"
	// OpDrain fences the desk connections that a [DrainOrder] names. Only a
	// managed holder takes it, from the enrolled daemon after the
	// authenticated exchange: it refuses the connections' tickets and attaches
	// from then on, voids their registered tickets and takes out their
	// viewers, and answers with a [DrainReceipt] only after the sender of
	// every viewer it took out has returned. A scratch holder answers
	// [CodeBadRequest]; one for another launch answers [CodeWrongLaunch].
	OpDrain Operation = "drain"
	// OpInterrupt asks the holder to write its one interrupt key to the lead.
	// The request carries the epoch and, optionally, a command id, and nothing
	// else. The answer is a bare ok when the key was written whole, or a
	// refusal; every refusal but [CodeInterruptUnproven] means that nothing
	// was written. It is an operation of its own and not a form of [OpInject]:
	// a message waits for an idle screen and an interrupt must not. A holder
	// that writes no interrupt key answers [CodeDisabled].
	OpInterrupt Operation = "interrupt"
)

func (o Operation) check() error {
	switch o {
	case OpTicket, OpStatus, OpStop, OpReleaseWriter, OpInject, OpDrain, OpInterrupt:
		return nil
	}
	return invalidf("op is %q", string(o))
}

// Refusal codes of a [Response]. A decoder accepts any well-formed code.
const (
	// CodeDisabled answers an operation that exists but is off, as inject is.
	CodeDisabled = "disabled"
	// CodeWrongEpoch answers a request for another epoch than the holder's.
	CodeWrongEpoch = "wrong-epoch"
	// CodeBusy answers a request that the holder cannot take now, and its
	// message says why. While the holder closes it answers a ticket, a stop, a
	// release of the writer and an inject. It also answers a spec while the
	// holder waits for none, a ticket request when too many tickets are
	// outstanding, and a drain whose viewer did not stop in time, where the
	// fence stays and the daemon asks again. The rule for a ticket for a role
	// that is taken is this. A writer
	// ticket is accepted only while there is no writer, and a viewer ticket
	// only while there is no viewer. It also answers an inject request while
	// another delivery runs, and an interrupt request when nothing was written
	// and a later try may succeed.
	CodeBusy = "busy"
	// CodeBadRequest answers a request that does not make sense.
	CodeBadRequest = "bad-request"
	// CodeWriterRefused answers a writer ticket given to a managed holder,
	// which issues no writer ticket and never has a writer.
	CodeWriterRefused = "writer-refused"
	// CodeWrongLaunch answers a bound ticket whose launch is not the
	// holder's: another role epoch or another launch intent.
	CodeWrongLaunch = "wrong-launch"
	// CodeFenced answers a ticket request whose binding names a desk
	// connection that the holder has drained.
	CodeFenced = "fenced"
	// CodeInterruptUnproven answers an interrupt request when the holder
	// cannot say whether the key was written.
	CodeInterruptUnproven = "interrupt-unproven"
)

// Request is the payload of a control request. Every request carries the
// epoch it is meant for (1 or more; the holder refuses another).
//
// For OpTicket, Ticket is the ticket the caller minted (its form is checked
// here, whether it is single-use and unexpired is the holder's affair) and
// Role is the attach role it is for: [RoleWriter] or [RoleViewer]. The answer
// is a [Response] that is ok, or a refusal such as [CodeBusy]. No other
// operation has a Ticket or a Role.
//
// Bind is optional and only on OpTicket, and only with [RoleViewer]: a
// writer ticket with a binding is refused on encode and on decode, and so is
// a present "bind": null. A managed holder takes only bound viewer tickets;
// the binding is the daemon's assertion, which the holder compares with the
// Hello's but cannot verify, and a scratch holder refuses it. The member is
// additive: a request without it is written byte for byte as before, the
// control version stays 1, and it goes only to a managed holder after the
// authenticated exchange. Its desk connection hash never goes into a log.
//
// Drain is on OpDrain only, and required there: the [DrainOrder] of the fence.
// An OpDrain request carries no role, ticket, binding, message id or text,
// and a present "drain": null is refused. The member and the operation are
// additive: a request without them is written byte for byte as before and the
// control version stays 1; a holder that predates them refuses the operation
// as a bad request, which the daemon reads as no receipt.
//
// CommandID is optional for every operation: a token the daemon chooses for
// the command, at most [MaxCommandID] bytes, that the holder writes in its
// event log so that the command can be matched with the daemon's record.
//
// For OpInject, MessageID (see [CheckMessageID]) and Text (see
// [CheckInjectText]) carry the message. They are allowed on OpInject only and
// only together; an OpInject with neither is the form of an earlier version
// and still decodes, and the holder answers it with [CodeBadRequest] when it
// would deliver. A MessageID or a Text on any other operation is refused.
//
// Version is the control version of the frame (see [ControlVersion]): 0, the
// member left out, is version 1. [Request.FrameVersion] reads it.
type Request struct {
	Op        Operation      `json:"op" wire:"required"`
	Epoch     uint64         `json:"epoch" wire:"required"`
	Role      Role           `json:"role,omitempty"`
	Ticket    string         `json:"ticket,omitempty"`
	Bind      *AttachBinding `json:"bind,omitempty"`
	Drain     *DrainOrder    `json:"drain,omitempty"`
	CommandID string         `json:"command_id,omitempty"`
	MessageID string         `json:"message_id,omitempty"`
	Text      string         `json:"text,omitempty"`
	Version   int            `json:"version,omitempty"`
}

// ControlVersion is the version of the control frames (a [Request] and a
// [Response]) that this package speaks. The frames are versioned from 1: a
// frame carries its version in the member "version", and a frame without it
// is version 1, which is every frame a build before the member wrote. A
// version 1 frame is written without the member, so it is byte for byte what
// those builds write, and their decoders, which refuse a member they do not
// know, read it as before. A frame of a later version is written only to a
// peer that has said it reads that version. The ordinary request/response
// codec reads version 1 only and refuses a frame
// of any other version, an explicit 0 or null included, as it refuses any
// frame it cannot read.
const ControlVersion = 1

// checkControlVersion checks the version member of a control frame as it was
// decoded: v is the value, and present says the member was in the payload.
func checkControlVersion(v int, present bool) error {
	if v == ControlVersion || (v == 0 && !present) {
		return nil
	}
	return invalidf("control version %d; this build reads version %d", v, ControlVersion)
}

// FrameVersion is the control version of the request: [ControlVersion] when
// the member is left out.
func (r Request) FrameVersion() int { return frameVersion(r.Version) }

// FrameVersion is the control version of the response: [ControlVersion] when
// the member is left out.
func (r Response) FrameVersion() int { return frameVersion(r.Version) }

func frameVersion(v int) int {
	if v == 0 {
		return ControlVersion
	}
	return v
}

// hasMember reports whether the JSON object of a payload that has already
// been decoded has a top-level member named key.
func hasMember(payload []byte, key string) bool {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(payload, &obj); err != nil {
		return false
	}
	_, ok := obj[key]
	return ok
}

// checkCommandID checks a command id: 1 to [MaxCommandID] bytes of letters,
// digits and the signs - _ . : (so a UUID, a ULID and a counter all fit).
func checkCommandID(s string) error {
	if len(s) < 1 || len(s) > MaxCommandID {
		return invalidf("command_id is %d bytes, want 1 to %d", len(s), MaxCommandID)
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == ':') {
			return invalidf("command_id has a character outside A-Z a-z 0-9 - _ . :")
		}
	}
	return nil
}

func (r *Request) validate() error {
	if err := checkControlVersion(r.Version, false); err != nil {
		return err
	}
	if err := r.Op.check(); err != nil {
		return err
	}
	if err := checkEpoch(r.Epoch); err != nil {
		return err
	}
	if r.CommandID != "" {
		if err := checkCommandID(r.CommandID); err != nil {
			return err
		}
	}
	if r.Op != OpInject && (r.MessageID != "" || r.Text != "") {
		return invalidf("message_id or text is set for op %q", string(r.Op))
	}
	if r.Bind != nil && r.Op != OpTicket {
		return invalidf("bind is set for op %q", string(r.Op))
	}
	if r.Drain != nil && r.Op != OpDrain {
		return invalidf("drain is set for op %q", string(r.Op))
	}
	if r.Op == OpDrain {
		if r.Drain == nil {
			return invalidf("a drain request has no drain order")
		}
		if r.Role != "" || r.Ticket != "" {
			return invalidf("role or ticket is set for op %q", string(r.Op))
		}
		return r.Drain.validate()
	}
	if r.Op == OpTicket {
		if err := r.Role.check("role"); err != nil {
			return err
		}
		if r.Bind != nil {
			if r.Role != RoleViewer {
				return invalidf("bind is set for a %s ticket; a binding is for a viewer ticket only", string(r.Role))
			}
			if err := r.Bind.validate(); err != nil {
				return err
			}
		}
		return CheckTicket(r.Ticket)
	}
	if r.Role != "" {
		return invalidf("role is set for op %q", string(r.Op))
	}
	if r.Ticket != "" {
		return invalidf("ticket is set for op %q", string(r.Op))
	}
	if r.Op == OpInject && (r.MessageID != "" || r.Text != "") {
		if err := CheckMessageID(r.MessageID); err != nil {
			return err
		}
		return CheckInjectText(r.Text)
	}
	return nil
}

// EncodeRequest returns the payload of a control request frame. A request of
// version 1 is written without the version member (see [ControlVersion]); a
// request of another version is refused.
func EncodeRequest(r Request) ([]byte, error) {
	if r.Version == ControlVersion {
		r.Version = 0
	}
	return encodeMessage(TypeRequest, &r)
}

// DecodeRequest decodes and validates the payload of a control request frame.
// A request without a version member is version 1; one of another version is
// refused (see [ControlVersion]). A present "bind": null is refused.
func DecodeRequest(payload []byte) (Request, error) {
	var r Request
	err := decodeMessage(&r, payload)
	if err == nil {
		err = checkControlVersion(r.Version, hasMember(payload, "version"))
	}
	if err == nil {
		err = checkBind(r.Bind, hasMember(payload, "bind"))
	}
	if err == nil {
		err = checkDrainOrder(r.Drain, hasMember(payload, "drain"))
	}
	return pick(r, err)
}

// Status is the holder's answer to a status request: what the cockpit shows
// of a lead. Idle is the idle classification ([IdleUnknown] in this feature)
// and Title the title of the lead's screen, as a [State] frame carries them;
// Facts are the three lifetime facts. Start is the start of a managed launch
// as the holder sees it ([StartStatus]); a scratch holder has none. The daemon
// reads it and decides nothing from a reason it does not know, because the
// decoder refuses one.
type Status struct {
	Lead          string            `json:"lead"`
	Epoch         uint64            `json:"epoch" wire:"required"`
	Runtime       string            `json:"runtime"`
	Idle          string            `json:"idle" wire:"required"`
	Title         string            `json:"title" wire:"required"`
	Size          Size              `json:"size"`
	Caps          Caps              `json:"caps"`
	WriterPresent bool              `json:"writer_present" wire:"required"`
	ViewerPresent bool              `json:"viewer_present" wire:"required"`
	Counters      map[string]uint64 `json:"counters"`
	Facts         Facts             `json:"facts"`
	Start         *StartStatus      `json:"start,omitempty"`
	// TakesMessages says that the holder delivers a message to its lead
	// ([OpInject]): the daemon offers the desk's send for the lead only while
	// it is true. The member is additive and optional: it is written only
	// when true, so a status without it is the bytes an earlier build wrote
	// and means no, and a present false or null is refused on decode. An
	// older holder never writes it.
	TakesMessages bool `json:"takes_messages,omitempty"`
	// TakesInterrupt says that the holder writes its interrupt key when it is
	// asked ([OpInterrupt]). It has the rule of TakesMessages: written only
	// when true, absent means no, and a present value that is not true is
	// refused on decode.
	TakesInterrupt bool `json:"takes_interrupt,omitempty"`
}

// checkOnlyTrue refuses what the decoded struct cannot show of the members of
// a response's status that are written only when true (takes_messages and
// takes_interrupt): a present false or null, each of which decodes as an
// absent member.
func checkOnlyTrue(payload []byte) error {
	var top map[string]json.RawMessage
	if json.Unmarshal(payload, &top) != nil {
		return nil
	}
	var status map[string]json.RawMessage
	if json.Unmarshal(top["status"], &status) != nil {
		return nil
	}
	for _, name := range []string{"takes_messages", "takes_interrupt"} {
		raw, ok := status[name]
		if !ok {
			continue
		}
		var v *bool
		if json.Unmarshal(raw, &v) != nil || v == nil || !*v {
			return invalidf("%s is present and not true", name)
		}
	}
	return nil
}

func (s *Status) validate() error {
	if err := checkEpoch(s.Epoch); err != nil {
		return err
	}
	if err := checkText("lead", s.Lead, 1, MaxLead, false); err != nil {
		return err
	}
	if err := checkText("runtime", s.Runtime, 1, MaxRuntime, false); err != nil {
		return err
	}
	if err := checkToken("idle", s.Idle, MaxToken); err != nil {
		return err
	}
	if err := checkText("title", s.Title, 0, MaxTitle, false); err != nil {
		return err
	}
	if err := s.Size.validate(); err != nil {
		return err
	}
	if err := s.Caps.validate(); err != nil {
		return err
	}
	if err := checkCounters(s.Counters); err != nil {
		return err
	}
	if err := s.Facts.validate(); err != nil {
		return err
	}
	if s.Start != nil {
		return s.Start.Validate()
	}
	return nil
}

// Response is the payload of a control response: OK, or a refusal with a
// code and a short text. A status answer carries Status; the answer of a
// delivery that was tried carries Inject; an answer to any other operation is
// a bare OK. A drain answer carries Drain, the [DrainReceipt]. Inject and
// Drain are only on an ok response and never together with each other or with
// Status; a present "drain": null is refused.
// Version is the control version of the frame, as on a [Request].
type Response struct {
	OK      bool          `json:"ok"`
	Code    string        `json:"code,omitempty"`
	Text    string        `json:"text,omitempty"`
	Status  *Status       `json:"status,omitempty"`
	Inject  *InjectResult `json:"inject,omitempty"`
	Drain   *DrainReceipt `json:"drain,omitempty"`
	Version int           `json:"version,omitempty"`
}

func (r *Response) validate() error {
	if err := checkControlVersion(r.Version, false); err != nil {
		return err
	}
	if r.OK {
		if r.Code != "" || r.Text != "" {
			return invalidf("an ok response has a refusal code or text")
		}
		if r.Status != nil && r.Inject != nil {
			return invalidf("a response carries both a status and an inject result")
		}
		if r.Drain != nil {
			if r.Status != nil || r.Inject != nil {
				return invalidf("a response carries a drain receipt with a status or an inject result")
			}
			return r.Drain.validate()
		}
		if r.Inject != nil {
			return r.Inject.Validate()
		}
		if r.Status != nil {
			return r.Status.validate()
		}
		return nil
	}
	if r.Status != nil {
		return invalidf("a refusal carries a status")
	}
	if r.Inject != nil {
		return invalidf("a refusal carries an inject result")
	}
	if r.Drain != nil {
		return invalidf("a refusal carries a drain receipt")
	}
	if err := checkToken("code", r.Code, MaxToken); err != nil {
		return err
	}
	return checkText("text", r.Text, 0, MaxNoticeText, false)
}

// EncodeResponse returns the payload of a control response frame. A response
// of version 1 is written without the version member (see [ControlVersion]);
// a response of another version is refused.
func EncodeResponse(r Response) ([]byte, error) {
	if r.Version == ControlVersion {
		r.Version = 0
	}
	if r.Status != nil && r.Status.Counters == nil {
		s := *r.Status
		s.Counters = map[string]uint64{}
		r.Status = &s
	}
	return encodeMessage(TypeResponse, &r)
}

// DecodeResponse decodes and validates the payload of a control response
// frame. A response without a version member is version 1; one of another
// version is refused (see [ControlVersion]). A present "keys" of an inject
// result that is 0 or null is refused.
func DecodeResponse(payload []byte) (Response, error) {
	var r Response
	err := decodeMessage(&r, payload)
	if err == nil {
		err = checkControlVersion(r.Version, hasMember(payload, "version"))
	}
	if err == nil {
		err = checkDrainReceipt(r.Drain, hasMember(payload, "drain"))
	}
	if err == nil {
		err = checkStartMembers(payload)
	}
	if err == nil {
		err = checkOnlyTrue(payload)
	}
	if err == nil {
		err = checkInjectMembers(payload)
	}
	return pick(r, err)
}
