package ipc

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"time"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbstate"
)

// Format is the format of every frame.
const Format = "render-ipc/1"

const headerLen = 4

var (
	// ErrTooLarge is a frame over the limit. A reader returns it after the
	// four length bytes and nothing more.
	ErrTooLarge = errors.New("ipc: frame too large")
	// ErrMalformed is a frame or a body that the strict decoder refuses.
	ErrMalformed = errors.New("ipc: malformed frame")
)

// Kind is the kind of a request.
type Kind string

// The request kinds, each the rbstate.Broker operation of the same name
// (lookup is JobLookup), but enter_key, which the server answers itself
// through its key store (Config.Keys) and never hands to the broker.
const (
	KindLaunch    Kind = "launch"
	KindExecute   Kind = "execute"
	KindStatus    Kind = "status"
	KindComplete  Kind = "complete"
	KindReceipts  Kind = "receipts"
	KindOutput    Kind = "output"
	KindStop      Kind = "stop"
	KindRegister  Kind = "register"
	KindReconcile Kind = "reconcile"
	KindLookup    Kind = "lookup"
	KindRelease   Kind = "release"
	KindImport    Kind = "import"
	KindQualify   Kind = "qualify"
	KindOperator  Kind = "operator"
	// KindEnterKey enters the owner's provider key under a credential label
	// (members label and key), on the operator socket only.
	KindEnterKey Kind = "enter_key"
)

// Socket names the socket a frame travels on.
type Socket int

const (
	// Gate is the gate socket: qargi's gate, bound to a project and a role.
	Gate Socket = iota + 1
	// Operator is root's operator socket.
	Operator
)

func (s Socket) String() string {
	switch s {
	case Gate:
		return "gate"
	case Operator:
		return "operator"
	}
	return "unknown"
}

// kindSpec is the closed member set of a request kind, besides format, kind
// and (on the gate socket) project and role, and the sockets that serve it.
type kindSpec struct {
	members  []string
	gate     bool
	operator bool
}

var kindSpecs = map[Kind]kindSpec{
	KindLaunch:    {[]string{"defer", "record"}, true, false},
	KindExecute:   {[]string{"attempt_id", "envelope_id"}, true, false},
	KindStatus:    {[]string{"defer", "record"}, true, false},
	KindComplete:  {[]string{"handle"}, true, false},
	KindReceipts:  {[]string{"record"}, true, false},
	KindOutput:    {[]string{"record"}, true, false},
	KindStop:      {[]string{"record"}, true, false},
	KindRegister:  {[]string{"record"}, true, true},
	KindReconcile: {[]string{"record"}, true, true},
	KindLookup:    {[]string{"record"}, true, true},
	KindRelease:   {[]string{"record"}, true, true},
	KindImport:    {[]string{"envelope_id", "receipts"}, true, true},
	KindQualify:   {[]string{"record"}, false, true},
	KindOperator:  {[]string{"change"}, false, true},
	KindEnterKey:  {[]string{"key", "label"}, false, true},
}

// Served reports whether socket serves kind.
func (k Kind) Served(socket Socket) bool {
	spec, ok := kindSpecs[k]
	switch {
	case !ok:
		return false
	case socket == Gate:
		return spec.gate
	case socket == Operator:
		return spec.operator
	}
	return false
}

// Limits of the members of a request that the broker reads as strings or
// counts: they bound the work and are far above any value the broker accepts.
const (
	maxIDLen       = 256
	maxHandleLen   = 64
	maxImportCount = 4096
)

// Request is one decoded request. Record holds the exact bytes of the signed
// record (or the operator change) the client sent; Receipts the exact bytes
// of each receipt of an import; Label and Key the credential label and the
// provider key of an enter_key request.
type Request struct {
	Kind Kind
	// Project and Role are the gate binding: set on the gate socket only.
	Project, Role string
	Record        []byte
	Defer         bool
	EnvelopeID    string
	AttemptID     string
	Handle        string
	Receipts      [][]byte
	Label         string
	Key           Secret
}

// withheld is what a Secret shows in place of its bytes.
const withheld = "[withheld]"

// Secret is the bytes of a provider key in a request. Printed with any verb
// of package fmt, encoded as JSON or logged through log/slog, it shows
// [withheld] in place of the key, so a request printed by mistake shows no
// key.
type Secret []byte

// Format writes [withheld] for every verb.
func (Secret) Format(f fmt.State, _ rune) { io.WriteString(f, withheld) }

// MarshalJSON encodes the string [withheld].
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + withheld + `"`), nil }

// LogValue is [withheld].
func (Secret) LogValue() slog.Value { return slog.StringValue(withheld) }

// Refusal codes of the IPC layer. They are not codes of formats.md section
// 10 and are never signed; the broker never sees the request they refuse.
const (
	// RefusedMalformed is a frame or request the strict decoder refuses.
	RefusedMalformed = "IPC_MALFORMED"
	// RefusedTooLarge is a request frame over the socket's limit.
	RefusedTooLarge = "IPC_TOO_LARGE"
	// RefusedNotHere is a known kind that this socket does not serve.
	RefusedNotHere = "IPC_NOT_HERE"
	// RefusedBinding is a gate request whose project and role are not those
	// of a gate peer that admitted the connection.
	RefusedBinding = "IPC_BINDING"
	// RefusedReplyTooLarge is an answer that does not fit a reply frame. The
	// operation has run.
	RefusedReplyTooLarge = "IPC_REPLY_TOO_LARGE"
)

// Refusal codes of an enter_key request, the server's own answers like the
// IPC layer's: not codes of formats.md section 10, never signed. The key is
// not kept when one is answered.
const (
	// RefusedKeyLabel is a label that is not an identifier of section 2.5.
	RefusedKeyLabel = "KEY_LABEL"
	// RefusedKeyInvalid is a key that is not 1 to 4096 visible ASCII bytes
	// (0x21 to 0x7e).
	RefusedKeyInvalid = "KEY_INVALID"
	// RefusedKeyStore is a key the store refused or could not keep; the
	// server log says why, without the key.
	RefusedKeyStore = "KEY_STORE"
	// RefusedKeyNoStore is a server made without a key store.
	RefusedKeyNoStore = "KEY_NO_STORE"
)

// AnswerKeyEntered is the kind of the answer to an enter_key request whose
// key the store kept.
const AnswerKeyEntered = "ok"

// ErrNotHere is a request of a known kind that the socket does not serve.
var ErrNotHere = errors.New("ipc: the kind is not served on this socket")

// ReadFrame reads one frame from c whose body is at most max bytes. It waits
// at most idle for the first byte and, once a byte has arrived, at most
// started for the rest of the frame (no limit for a zero duration): the
// first byte starts a new wait. It leaves a read deadline on c. A reader
// bound by one overall time limit uses ReadFrameBy.
func ReadFrame(c net.Conn, max int, idle, started time.Duration) ([]byte, error) {
	deadline := func(d time.Duration) error {
		if d > 0 {
			return c.SetReadDeadline(time.Now().Add(d))
		}
		return c.SetReadDeadline(time.Time{})
	}
	if err := deadline(idle); err != nil {
		return nil, err
	}
	return readFrame(c, max, func() error { return deadline(started) })
}

// ReadFrameBy reads one frame from c whose body is at most max bytes, all of
// it by deadline: the first byte does not start a new wait. It leaves the
// read deadline on c.
func ReadFrameBy(c net.Conn, max int, deadline time.Time) ([]byte, error) {
	if err := c.SetReadDeadline(deadline); err != nil {
		return nil, err
	}
	return readFrame(c, max, nil)
}

func readFrame(r io.Reader, max int, begun func() error) ([]byte, error) {
	var head [headerLen]byte
	if _, err := io.ReadFull(r, head[:1]); err != nil {
		return nil, err
	}
	if begun != nil {
		if err := begun(); err != nil {
			return nil, err
		}
	}
	if _, err := io.ReadFull(r, head[1:]); err != nil {
		return nil, unexpected(err)
	}
	n := binary.BigEndian.Uint32(head[:])
	switch {
	case uint64(n) > uint64(max):
		return nil, fmt.Errorf("%w: length %d over %d", ErrTooLarge, n, max)
	case n == 0:
		return nil, fmt.Errorf("%w: empty frame", ErrMalformed)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		clear(body) // A partial operator frame can already contain key bytes.
		return nil, unexpected(err)
	}
	return body, nil
}

func unexpected(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// WriteFrame writes body as one frame in a single call to w. The body must
// be 1 to max bytes.
func WriteFrame(w io.Writer, body []byte, max int) error {
	switch {
	case len(body) > max || uint64(len(body)) > 1<<32-1:
		return fmt.Errorf("%w: %d bytes over %d", ErrTooLarge, len(body), max)
	case len(body) == 0:
		return fmt.Errorf("%w: empty frame", ErrMalformed)
	}
	buf := make([]byte, 0, headerLen+len(body))
	buf = binary.BigEndian.AppendUint32(buf, uint32(len(body)))
	buf = append(buf, body...)
	defer clear(buf)
	_, err := w.Write(buf)
	return err
}

// parseBody parses a frame body strictly and refuses it unless it is exactly
// its own canonical encoding and names the format.
func parseBody(body []byte) (map[string]any, error) {
	obj, err := rbjson.Parse(body)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	canon, err := rbjson.Canonicalize(body)
	defer clear(canon)
	if err != nil || !bytes.Equal(canon, body) {
		return nil, fmt.Errorf("%w: not canonical", ErrMalformed)
	}
	if f, ok := obj["format"].(string); !ok || f != Format {
		return nil, fmt.Errorf("%w: format is not %s", ErrMalformed, Format)
	}
	return obj, nil
}

// canonical encodes v as canonical JSON. Every string the codec writes is
// one the canonical encoding writes as encoding/json does, but the result is
// put through the canonical encoder all the same.
func canonical(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	return rbjson.Canonicalize(raw)
}

// members checks that obj holds exactly the names want.
func members(obj map[string]any, want []string) error {
	if len(obj) != len(want) {
		return fmt.Errorf("%w: members unknown or missing", ErrMalformed)
	}
	for _, name := range want {
		if _, ok := obj[name]; !ok {
			return fmt.Errorf("%w: member %s is missing", ErrMalformed, name)
		}
	}
	return nil
}

func str(obj map[string]any, name string, max int) (string, error) {
	s, ok := obj[name].(string)
	if !ok || s == "" || len(s) > max {
		return "", fmt.Errorf("%w: %s is not a string of 1 to %d bytes", ErrMalformed, name, max)
	}
	return s, nil
}

func bytesOf(obj map[string]any, name string) ([]byte, error) {
	s, ok := obj[name].(string)
	if !ok {
		return nil, fmt.Errorf("%w: %s is not a string", ErrMalformed, name)
	}
	b, err := decodeB64(s)
	if err != nil || len(b) == 0 {
		return nil, fmt.Errorf("%w: %s is not standard base64 of at least one byte", ErrMalformed, name)
	}
	return b, nil
}

// anyString answers the member name of obj, which must be a string of any
// length. The error never holds the member's value.
func anyString(obj map[string]any, name string) (string, error) {
	s, ok := obj[name].(string)
	if !ok {
		return "", fmt.Errorf("%w: %s is not a string", ErrMalformed, name)
	}
	return s, nil
}

func decodeB64(s string) ([]byte, error) { return base64.StdEncoding.Strict().DecodeString(s) }

func encodeB64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// DecodeRequest decodes a request body read on socket. A body that is not a
// request of its closed schema is ErrMalformed; a request of a known kind
// the socket does not serve is ErrNotHere, judged before its members.
func DecodeRequest(body []byte, socket Socket) (Request, error) {
	meta, key, err := splitKey(body)
	if err != nil {
		return Request{}, err
	}
	if key != nil {
		defer clear(meta)
	}
	r, err := decodeRequest(meta, socket)
	if err != nil {
		clear(key)
		return Request{}, err
	}
	r.Key = key
	return r, nil
}

func decodeRequest(meta []byte, socket Socket) (Request, error) {
	obj, err := parseBody(meta)
	if err != nil {
		return Request{}, err
	}
	k, ok := obj["kind"].(string)
	if !ok {
		return Request{}, fmt.Errorf("%w: kind is not a string", ErrMalformed)
	}
	kind := Kind(k)
	spec, known := kindSpecs[kind]
	if !known {
		return Request{}, fmt.Errorf("%w: unknown kind", ErrMalformed)
	}
	if !kind.Served(socket) {
		return Request{}, ErrNotHere
	}
	want := append([]string{"format", "kind"}, spec.members...)
	if socket == Gate {
		want = append(want, "project", "role")
	}
	if err := members(obj, want); err != nil {
		return Request{}, err
	}
	r := Request{Kind: kind}
	if socket == Gate {
		if r.Project, err = str(obj, "project", 64); err != nil {
			return Request{}, err
		}
		if r.Role, err = str(obj, "role", 64); err != nil {
			return Request{}, err
		}
		if !rbjson.ValidIdentifier(r.Project) || !rbjson.ValidIdentifier(r.Role) {
			return Request{}, fmt.Errorf("%w: project or role is not an identifier", ErrMalformed)
		}
	}
	for _, name := range spec.members {
		switch name {
		case "record":
			r.Record, err = bytesOf(obj, name)
		case "change":
			r.Record, err = bytesOf(obj, name)
		case "defer":
			d, ok := obj[name].(bool)
			if !ok {
				err = fmt.Errorf("%w: defer is not a boolean", ErrMalformed)
			}
			r.Defer = d
		case "envelope_id":
			r.EnvelopeID, err = str(obj, name, maxIDLen)
		case "attempt_id":
			r.AttemptID, err = str(obj, name, maxIDLen)
		case "handle":
			r.Handle, err = str(obj, name, maxHandleLen)
		case "receipts":
			r.Receipts, err = receiptList(obj[name])
		case "label":
			r.Label, err = anyString(obj, name)
		case "key":
			_, err = anyString(obj, name) // splitKey replaced the string with ""
		}
		if err != nil {
			return Request{}, err
		}
	}
	return r, nil
}

func receiptList(v any) ([][]byte, error) {
	list, ok := v.([]any)
	if !ok || len(list) > maxImportCount {
		return nil, fmt.Errorf("%w: receipts is not a list of at most %d", ErrMalformed, maxImportCount)
	}
	out := make([][]byte, 0, len(list))
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("%w: a receipt is not a string", ErrMalformed)
		}
		b, err := decodeB64(s)
		if err != nil || len(b) == 0 {
			return nil, fmt.Errorf("%w: a receipt is not standard base64 of at least one byte", ErrMalformed)
		}
		out = append(out, b)
	}
	return out, nil
}

// EncodeRequest encodes r for socket: a client's side of DecodeRequest. The
// records travel as base64 of their exact bytes.
func EncodeRequest(r Request, socket Socket) ([]byte, error) {
	spec, ok := kindSpecs[r.Kind]
	if !ok {
		return nil, fmt.Errorf("%w: unknown kind", ErrMalformed)
	}
	if !r.Kind.Served(socket) {
		return nil, ErrNotHere
	}
	if r.Kind == KindEnterKey {
		return encodeKeyRequest(r)
	}
	obj := map[string]any{"format": Format, "kind": string(r.Kind)}
	if socket == Gate {
		obj["project"], obj["role"] = r.Project, r.Role
	}
	for _, name := range spec.members {
		switch name {
		case "record", "change":
			obj[name] = encodeB64(r.Record)
		case "defer":
			obj[name] = r.Defer
		case "envelope_id":
			obj[name] = r.EnvelopeID
		case "attempt_id":
			obj[name] = r.AttemptID
		case "handle":
			obj[name] = r.Handle
		case "receipts":
			list := make([]string, 0, len(r.Receipts))
			for _, b := range r.Receipts {
				list = append(list, encodeB64(b))
			}
			obj[name] = list
		}
	}
	return canonical(obj)
}

// The kinds of the frames the server writes.
const (
	replyHello   = "hello"
	replyAnswer  = "answer"
	replyRefused = "refused"
)

// helloBody is the hello frame of a socket.
func helloBody(socket Socket) []byte {
	b, err := canonical(map[string]any{"format": Format, "kind": replyHello, "socket": socket.String()})
	if err != nil {
		panic(err)
	}
	return b
}

// refusalBody is the reply that refuses a request with code.
func refusalBody(code string) []byte {
	b, err := canonical(map[string]any{"format": Format, "kind": replyRefused, "code": code})
	if err != nil {
		panic(err)
	}
	return b
}

func optString[T ~string](p *T) any {
	if p == nil {
		return nil
	}
	return string(*p)
}

func optBytes(b json.RawMessage) any {
	if b == nil {
		return nil
	}
	return encodeB64(b)
}

func byteList(list []json.RawMessage) []string {
	out := make([]string, 0, len(list))
	for _, b := range list {
		out = append(out, encodeB64(b))
	}
	return out
}

// EncodeAnswer encodes the broker's answer as a reply. Every record of the
// answer travels as base64 of the exact bytes the broker made. Err is
// internal and is not sent.
func EncodeAnswer(a rbstate.Answer) ([]byte, error) {
	obj := map[string]any{
		"format": Format, "kind": replyAnswer, "answer": a.Kind,
		"handle": optString(a.Handle), "code": optString(a.Code), "envelope_state": optString(a.EnvelopeState),
		"ack": optBytes(a.Ack), "output": optBytes(a.Output), "lookup": optBytes(a.Lookup),
		"receipts": byteList(a.Receipts), "returned": []int64{}, "next_sequence": nil, "history": nil,
	}
	if a.Returned != nil {
		obj["returned"] = a.Returned
	}
	if a.NextSequence != nil {
		obj["next_sequence"] = *a.NextSequence
	}
	if a.History != nil {
		obj["history"] = byteList(a.History)
	}
	return canonical(obj)
}

// Reply is a decoded reply: an answer of the broker, a refusal of the IPC
// layer (Refused, with Code), or the hello (Hello, with Socket).
type Reply struct {
	Hello   bool
	Socket  string
	Refused bool
	Answer  rbstate.Answer
	// Code is the refusal's code; an answer's code is Answer.Code.
	Code string
}

var answerMembers = []string{"ack", "answer", "code", "envelope_state", "format", "handle", "history", "kind", "lookup",
	"next_sequence", "output", "receipts", "returned"}

// DecodeReply decodes a frame the server wrote: a client's side of the
// encoders. Every record of an answer is returned as the exact bytes the
// broker made.
func DecodeReply(body []byte) (Reply, error) {
	obj, err := parseBody(body)
	if err != nil {
		return Reply{}, err
	}
	switch obj["kind"] {
	case replyHello:
		if err := members(obj, []string{"format", "kind", "socket"}); err != nil {
			return Reply{}, err
		}
		s, err := str(obj, "socket", 16)
		return Reply{Hello: true, Socket: s}, err
	case replyRefused:
		if err := members(obj, []string{"code", "format", "kind"}); err != nil {
			return Reply{}, err
		}
		code, err := str(obj, "code", 64)
		return Reply{Refused: true, Code: code}, err
	case replyAnswer:
	default:
		return Reply{}, fmt.Errorf("%w: unknown reply kind", ErrMalformed)
	}
	if err := members(obj, answerMembers); err != nil {
		return Reply{}, err
	}
	var a rbstate.Answer
	if a.Kind, err = str(obj, "answer", 64); err != nil {
		return Reply{}, err
	}
	optStr := func(name string) (*string, error) {
		if obj[name] == nil {
			return nil, nil
		}
		s, err := str(obj, name, 256)
		return &s, err
	}
	optRaw := func(name string) (json.RawMessage, error) {
		if obj[name] == nil {
			return nil, nil
		}
		return bytesOf(obj, name)
	}
	rawList := func(name string) ([]json.RawMessage, error) {
		list, ok := obj[name].([]any)
		if !ok {
			return nil, fmt.Errorf("%w: %s is not a list", ErrMalformed, name)
		}
		out := make([]json.RawMessage, 0, len(list))
		for _, item := range list {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("%w: an item of %s is not a string", ErrMalformed, name)
			}
			b, err := decodeB64(s)
			if err != nil {
				return nil, fmt.Errorf("%w: an item of %s is not standard base64", ErrMalformed, name)
			}
			out = append(out, b)
		}
		return out, nil
	}
	var code *string
	steps := []func() error{
		func() (err error) { a.Handle, err = optStr("handle"); return },
		func() (err error) { code, err = optStr("code"); return },
		func() (err error) { a.EnvelopeState, err = optStr("envelope_state"); return },
		func() (err error) { a.Ack, err = optRaw("ack"); return },
		func() (err error) { a.Output, err = optRaw("output"); return },
		func() (err error) { a.Lookup, err = optRaw("lookup"); return },
		func() (err error) { a.Receipts, err = rawList("receipts"); return },
		func() error {
			if obj["history"] == nil {
				return nil
			}
			var err error
			a.History, err = rawList("history")
			return err
		},
		func() error {
			list, ok := obj["returned"].([]any)
			if !ok {
				return fmt.Errorf("%w: returned is not a list", ErrMalformed)
			}
			a.Returned = make([]int64, 0, len(list))
			for _, item := range list {
				n, ok := item.(int64)
				if !ok {
					return fmt.Errorf("%w: a returned sequence is not an integer", ErrMalformed)
				}
				a.Returned = append(a.Returned, n)
			}
			return nil
		},
		func() error {
			switch n := obj["next_sequence"].(type) {
			case nil:
			case int64:
				a.NextSequence = &n
			default:
				return fmt.Errorf("%w: next_sequence is not an integer", ErrMalformed)
			}
			return nil
		},
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return Reply{}, err
		}
	}
	if code != nil {
		c := rbrecord.Code(*code)
		a.Code = &c
	}
	return Reply{Answer: a}, nil
}
