package client

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"ataniq/internal/peercred"
	"ataniq/internal/renderbroker/ipc"
	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbstate"
)

// The bounds of an exchange. MaxRequest and MaxReply are the server's
// default frame limits (ipc Limits): a request over MaxRequest would be
// refused by the server, so the client refuses it before sending a byte.
const (
	// MaxRequest is the longest request frame body.
	MaxRequest = 4 << 20
	// MaxReply is the longest reply frame body the client reads.
	MaxReply = 96 << 20
	// MaxRecordFile is the largest record file ReadRecordFile reads: its
	// base64 and the frame around it fit MaxRequest.
	MaxRecordFile = 3<<20 - 4096
	// DefaultTimeout bounds one exchange, from the dial to the end of the
	// reply, when Config.Timeout is zero.
	DefaultTimeout = 5 * time.Minute
	// MaxLedger bounds the receipts Ledger collects over its pages.
	MaxLedger = 1 << 16
	// headerLen is the frame's length field.
	headerLen = 4
	// minReply is the smallest reply limit: a refusal and the hello fit.
	minReply = 256
)

var (
	// ErrNotAdmitted is a server that closed the connection before its
	// hello: the socket does not admit this process (the operator socket
	// admits root alone, the gate socket only a gate peer).
	ErrNotAdmitted = errors.New("client: the broker closed the connection before its hello: this process is not admitted on the socket")
	// ErrNotBroker is a first frame that is not the socket's hello, or a
	// hello that does not come from the broker's account.
	ErrNotBroker = errors.New("client: the server is not the broker")
	// ErrTooLarge is a request over MaxRequest, or a record file over
	// MaxRecordFile. Nothing is sent.
	ErrTooLarge = errors.New("client: the request is over the socket's limit")
	// ErrReply is a reply that is not a reply of its form, or over the
	// reply limit.
	ErrReply = errors.New("client: the reply is not of its form")
	// ErrLedger is a page of receipts that does not continue the ledger the
	// pages before it began.
	ErrLedger = errors.New("client: the receipts pages do not make one ledger")
)

// Config is what a [Client] is made of.
type Config struct {
	// Path is the socket's path.
	Path string
	// Socket is the socket at Path: ipc.Gate or ipc.Operator. The hello
	// must name it.
	Socket ipc.Socket
	// BrokerUID is the broker's account: the hello must come from it.
	BrokerUID uint32
	// Project and Role are the gate binding every gate request carries.
	// They are identifiers on the gate socket and empty on the operator
	// socket.
	Project, Role string
	// Timeout bounds one exchange; zero takes DefaultTimeout.
	Timeout time.Duration
	// MaxReply is the longest reply frame body; zero takes MaxReply.
	MaxReply int
}

// Client runs exchanges with one socket of the broker. It holds no
// connection: each call dials a new one.
type Client struct {
	cfg   Config
	hello []byte
}

// New makes a client. It refuses a missing path, an unknown socket, a gate
// binding that is not two identifiers (or one on the operator socket), and
// a negative or too small bound.
func New(cfg Config) (*Client, error) {
	switch {
	case cfg.Path == "":
		return nil, errors.New("client: the socket path is required")
	case cfg.Socket != ipc.Gate && cfg.Socket != ipc.Operator:
		return nil, errors.New("client: the socket is neither the gate socket nor the operator socket")
	case cfg.Socket == ipc.Gate && (!rbjson.ValidIdentifier(cfg.Project) || !rbjson.ValidIdentifier(cfg.Role)):
		return nil, errors.New("client: the gate socket needs a project and a role that are identifiers")
	case cfg.Socket == ipc.Operator && (cfg.Project != "" || cfg.Role != ""):
		return nil, errors.New("client: the operator socket carries no project or role")
	case cfg.Timeout < 0:
		return nil, errors.New("client: the timeout is negative")
	case cfg.MaxReply != 0 && (cfg.MaxReply < minReply || cfg.MaxReply > MaxReply):
		return nil, fmt.Errorf("client: the reply limit is not %d to %d bytes", minReply, MaxReply)
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.MaxReply == 0 {
		cfg.MaxReply = MaxReply
	}
	hello, err := helloFrame(cfg.Socket)
	if err != nil {
		return nil, err
	}
	return &Client{cfg: cfg, hello: hello}, nil
}

// helloFrame is the frame the server's hello on socket is: the canonical
// object of format, kind hello and the socket's name, framed.
func helloFrame(socket ipc.Socket) ([]byte, error) {
	raw, err := json.Marshal(map[string]string{"format": ipc.Format, "kind": "hello", "socket": socket.String()})
	if err != nil {
		return nil, err
	}
	body, err := rbjson.Canonicalize(raw)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	if err := ipc.WriteFrame(&b, body, len(body)); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Do runs one exchange: r, with the gate binding on the gate socket, and the
// reply. A reply is returned whatever it answers, an IPC refusal included;
// the error is the exchange's failure.
func (c *Client) Do(ctx context.Context, r ipc.Request) (ipc.Reply, error) {
	if c.cfg.Socket == ipc.Gate {
		r.Project, r.Role = c.cfg.Project, c.cfg.Role
	}
	body, err := ipc.EncodeRequest(r, c.cfg.Socket)
	switch {
	case errors.Is(err, ipc.ErrNotHere):
		return ipc.Reply{}, fmt.Errorf("client: the %s socket does not serve %s", c.cfg.Socket, r.Kind)
	case err != nil:
		return ipc.Reply{}, fmt.Errorf("client: the %s request cannot be encoded: %w", r.Kind, err)
	}
	deadline := time.Now().Add(c.cfg.Timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	d := net.Dialer{Deadline: deadline, Control: peercred.PassCredControl}
	return c.exchange(ctx, body, deadline, d.DialContext)
}

// exchange owns the encoded request through dial, hello and reply.
func (c *Client) exchange(ctx context.Context, body []byte, deadline time.Time,
	dial func(context.Context, string, string) (net.Conn, error)) (ipc.Reply, error) {
	defer clear(body)
	if len(body) > MaxRequest {
		return ipc.Reply{}, fmt.Errorf("%w: %d bytes over %d", ErrTooLarge, len(body), MaxRequest)
	}
	socket := c.cfg.Socket
	conn, err := dial(ctx, "unix", c.cfg.Path)
	if err != nil {
		return ipc.Reply{}, fmt.Errorf("client: connect to the %s socket: %w", socket, err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err := conn.SetDeadline(deadline); err != nil {
		return ipc.Reply{}, fmt.Errorf("client: set the exchange deadline: %w", err)
	}
	failed := func(what string, err error) error {
		if ctx.Err() != nil {
			return fmt.Errorf("client: %s: %w", what, ctx.Err())
		}
		if isTimeout(err) {
			return fmt.Errorf("client: %s: no answer within the time limit", what)
		}
		return fmt.Errorf("client: %s: %w", what, err)
	}

	// The hello's length first, so that a hello of another length is
	// refused without waiting for bytes that never come.
	head, sender, err := peercred.ReadCredentialed(conn, headerLen)
	switch {
	case err != nil && ctx.Err() == nil && !isTimeout(err) && closedEarly(err):
		return ipc.Reply{}, fmt.Errorf("%w (the %s socket)", ErrNotAdmitted, socket)
	case err != nil:
		return ipc.Reply{}, failed("read the broker's hello", err)
	case !bytes.Equal(head, c.hello[:headerLen]):
		return ipc.Reply{}, fmt.Errorf("%w: the first frame is not the hello of the %s socket", ErrNotBroker, socket)
	}
	rest, restSender, err := peercred.ReadCredentialed(conn, len(c.hello)-headerLen)
	switch {
	case err != nil:
		return ipc.Reply{}, failed("read the broker's hello", err)
	case restSender != sender || !bytes.Equal(rest, c.hello[headerLen:]):
		return ipc.Reply{}, fmt.Errorf("%w: the first frame is not the hello of the %s socket", ErrNotBroker, socket)
	case sender.UID != c.cfg.BrokerUID:
		return ipc.Reply{}, fmt.Errorf("%w: the hello came from user %d, not the broker's account %d", ErrNotBroker, sender.UID, c.cfg.BrokerUID)
	}

	frame := make([]byte, headerLen+len(body))
	binary.BigEndian.PutUint32(frame, uint32(len(body)))
	copy(frame[headerLen:], body)
	_, err = conn.Write(frame)
	clear(frame)
	if err != nil {
		return ipc.Reply{}, failed("send the request", err)
	}

	if !time.Now().Before(deadline) {
		return ipc.Reply{}, fmt.Errorf("client: read the reply: no answer within the time limit")
	}
	// The whole reply by the exchange's deadline: its first byte does not
	// start a new wait.
	reply, err := ipc.ReadFrameBy(conn, c.cfg.MaxReply, deadline)
	switch {
	case errors.Is(err, ipc.ErrTooLarge):
		return ipc.Reply{}, fmt.Errorf("%w: the reply is over %d bytes", ErrReply, c.cfg.MaxReply)
	case errors.Is(err, ipc.ErrMalformed):
		return ipc.Reply{}, fmt.Errorf("%w: an empty frame", ErrReply)
	case errors.Is(err, io.EOF):
		return ipc.Reply{}, fmt.Errorf("client: read the reply: the broker closed the connection with no reply")
	case err != nil:
		return ipc.Reply{}, failed("read the reply", err)
	}
	r, err := ipc.DecodeReply(reply)
	switch {
	case err != nil:
		return ipc.Reply{}, fmt.Errorf("%w: it does not decode", ErrReply)
	case r.Hello:
		return ipc.Reply{}, fmt.Errorf("%w: a second hello", ErrReply)
	}
	return r, nil
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// closedEarly tells whether a read of the hello failed because the server
// closed the connection: the end of the stream, or a reset.
func closedEarly(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) || endedErr.MatchString(err.Error())
}

// endedErr is the text of peercred's error for a stream that ended early.
var endedErr = regexp.MustCompile(`^peercred: the stream ended after [0-9]+ of [0-9]+ bytes$`)

// serverCodes are the server's own refusal codes (package ipc), which the
// client reports beside the codes of formats.md section 10.
var serverCodes = []string{ipc.RefusedMalformed, ipc.RefusedTooLarge, ipc.RefusedNotHere, ipc.RefusedBinding,
	ipc.RefusedReplyTooLarge, ipc.RefusedKeyLabel, ipc.RefusedKeyInvalid, ipc.RefusedKeyStore, ipc.RefusedKeyNoStore}

// answerKinds are the kinds of the broker's answers: those of formats.md
// section 14 (expected.answers) but the test driver's crash, the kind of an
// enter_key answer among them.
var answerKinds = []string{"qualified", "ack", "admitted", "pending", "polling", "receipt", "stored", "history",
	"output", "lookup", "error", "recovered", "ok", "restored", ipc.AnswerKeyEntered}

// ShownCode is code when it is a code of formats.md section 10 or one of the
// server's own refusal codes, and "" otherwise, so no other text of the
// server is shown in its place.
func ShownCode(code string) string {
	if rbrecord.Code(code).Listed() || slices.Contains(serverCodes, code) {
		return code
	}
	return ""
}

// ShownKind is an answer's kind when it is one the broker answers
// (answerKinds), and "" otherwise.
func ShownKind(kind string) string {
	if slices.Contains(answerKinds, kind) {
		return kind
	}
	return ""
}

// Refusal is a reply that does not do what was asked: a refusal of the IPC
// layer (IPC), whose request never reached the broker, or an answer of the
// broker of another kind than the operation's success (its unsigned error
// among them). Code and Kind are shown only when they are of their form
// (ShownCode, ShownKind).
type Refusal struct {
	// IPC is a refusal of the socket.
	IPC bool
	// Kind is the broker's answer's kind, "" for an IPC refusal.
	Kind string
	// Code is the refusal's code, "" for none or one not of its form.
	Code string
	// Answer is the broker's answer, for the caller to show what it means
	// to of it.
	Answer rbstate.Answer
}

func (r *Refusal) Error() string {
	code := r.Code
	if code == "" {
		code = "(no code of its form)"
	}
	switch {
	case r.IPC:
		return "refused by the socket: " + code
	case r.Kind == "error":
		return "refused: " + code
	case r.Kind == "":
		return "answered with a kind not of its form, code " + code
	}
	return "answered " + r.Kind + ", code " + code
}

// Expect answers the broker's answer of rep when its kind is one of want,
// and a *Refusal otherwise.
func Expect(rep ipc.Reply, want ...string) (rbstate.Answer, error) {
	if rep.Refused {
		return rbstate.Answer{}, &Refusal{IPC: true, Code: ShownCode(rep.Code)}
	}
	a := rep.Answer
	if !slices.Contains(want, a.Kind) {
		code := ""
		if a.Code != nil {
			code = ShownCode(string(*a.Code))
		}
		return rbstate.Answer{}, &Refusal{Kind: ShownKind(a.Kind), Code: code, Answer: a}
	}
	return a, nil
}

// success is the kinds of the answer of each record a caller passes through
// that did what was asked (formats.md section 9 and package rbstate):
// a registration is acknowledged (a conflict answers its stop); an owner
// record's receipt is appended, or an identical record's stored one
// returned; a lookup answers; a qualification and an operator change are
// kept.
var success = map[ipc.Kind][]string{
	ipc.KindRegister:  {"ack"},
	ipc.KindReconcile: {"receipt", "stored"},
	ipc.KindRelease:   {"receipt", "stored"},
	ipc.KindLookup:    {"lookup"},
	ipc.KindQualify:   {"qualified"},
	ipc.KindOperator:  {"ok"},
}

// SendRecord sends record, the exact bytes of an owner-signed record
// (register, reconcile, release, lookup, qualify) or of root's operator
// change (operator), unchanged, and answers the broker's answer when it did
// what was asked, a *Refusal when it did not.
func (c *Client) SendRecord(ctx context.Context, kind ipc.Kind, record []byte) (rbstate.Answer, error) {
	want, ok := success[kind]
	if !ok {
		return rbstate.Answer{}, fmt.Errorf("client: %s is not a record the client passes through", kind)
	}
	rep, err := c.Do(ctx, ipc.Request{Kind: kind, Record: record})
	if err != nil {
		return rbstate.Answer{}, err
	}
	return Expect(rep, want...)
}

// ReadRecordFile reads the record file at path as it is, without trimming a
// byte: a regular file, not a link, of 1 to MaxRecordFile bytes. A FIFO or a
// device is refused without a read that could block. No error holds path:
// what was typed in a file's place may be anything pasted there, such as a
// signed URL, and the caller names the argument instead.
func ReadRecordFile(path string) ([]byte, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, errors.New("client: the record file is a symbolic link")
		}
		return nil, fmt.Errorf("client: the record file does not open: %w", err)
	}
	f := os.NewFile(uintptr(fd), "the record file")
	defer f.Close()
	st, err := f.Stat()
	switch {
	case err != nil:
		return nil, fmt.Errorf("client: the record file: %w", err)
	case !st.Mode().IsRegular():
		return nil, errors.New("client: the record file is not a regular file")
	case st.Size() == 0:
		return nil, errors.New("client: the record file is empty")
	case st.Size() > MaxRecordFile:
		return nil, fmt.Errorf("%w: the record file is over %d bytes", ErrTooLarge, MaxRecordFile)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxRecordFile+1))
	switch {
	case err != nil:
		return nil, fmt.Errorf("client: the record file: %w", err)
	case len(data) == 0:
		return nil, errors.New("client: the record file is empty")
	case len(data) > MaxRecordFile:
		return nil, fmt.Errorf("%w: the record file is over %d bytes", ErrTooLarge, MaxRecordFile)
	}
	return data, nil
}

// SendRecordFile reads the record file at path (ReadRecordFile) and sends
// it unchanged (SendRecord).
func (c *Client) SendRecordFile(ctx context.Context, kind ipc.Kind, path string) (rbstate.Answer, error) {
	record, err := ReadRecordFile(path)
	if err != nil {
		return rbstate.Answer{}, err
	}
	return c.SendRecord(ctx, kind, record)
}

// EnterKey sends key under label in an enter_key request on the operator
// socket, and answers nil once the broker's key store kept it, a *Refusal
// otherwise (KEY_LABEL, KEY_INVALID, KEY_STORE, KEY_NO_STORE). The frame
// that carried the key is cleared once written; key is the caller's to
// clear. No error holds a byte of the key.
func (c *Client) EnterKey(ctx context.Context, label string, key []byte) error {
	if c.cfg.Socket != ipc.Operator {
		return errors.New("client: a key enters on the operator socket only")
	}
	rep, err := c.Do(ctx, ipc.Request{Kind: ipc.KindEnterKey, Label: label, Key: ipc.Secret(key)})
	if err != nil {
		return err
	}
	_, err = Expect(rep, ipc.AnswerKeyEntered)
	return err
}

// Status sends a gate-signed render-status/1 record unchanged on the gate
// socket, deferred or not, and answers the broker's answer, whatever its
// kind but an unsigned error, which is a *Refusal.
func (c *Client) Status(ctx context.Context, record []byte, deferred bool) (rbstate.Answer, error) {
	rep, err := c.Do(ctx, ipc.Request{Kind: ipc.KindStatus, Record: record, Defer: deferred})
	if err != nil {
		return rbstate.Answer{}, err
	}
	if !rep.Refused && rep.Answer.Kind != "error" {
		return rep.Answer, nil
	}
	return Expect(rep)
}

// JobAnswer is the lookup member of a job lookup's answer (rbstate
// JobAnswer), decoded strictly.
type JobAnswer = rbstate.JobAnswer

// maxJobIDBytes is the longest provider job id ShownJobID shows: formats.md
// allows 1 to 256 characters, and only visible ASCII is shown.
const maxJobIDBytes = 256

// ShownJobID is the plain provider job id of a lookup when it is safe to put
// in front of the owner, and "" otherwise: 1 to 256 bytes, every one visible
// ASCII (no space, no control byte, no byte outside ASCII, so that a provider
// cannot make the terminal act), and no "://", which no job id holds and a
// URL always does. It does not judge the id further: the owner decided that a
// lookup shows the plain job id, and a provider's ids are of any shape.
func ShownJobID(id string) string {
	if id == "" || len(id) > maxJobIDBytes || strings.Contains(id, "://") {
		return ""
	}
	for i := range len(id) {
		if id[i] < 0x21 || id[i] > 0x7e {
			return ""
		}
	}
	return id
}

// jobAnswerMembers are the members of a job lookup's answer, exactly, and
// termsMembers those of its terms.
var (
	jobAnswerMembers = []string{"attempt_id", "audit_sequence", "envelope_sha256", "job_id", "job_ref", "key_label",
		"recorded", "terms", "vendor"}
	termsMembers = []string{"declared_on", "plan_tier", "source", "url"}
)

// Lookup sends an owner-signed render-job-lookup/1 record unchanged and
// answers the broker's answer with its lookup decoded. The answer is a
// *Refusal unless it is a lookup, and an error when its lookup is not one of
// its form.
func (c *Client) Lookup(ctx context.Context, record []byte) (JobAnswer, rbstate.Answer, error) {
	a, err := c.SendRecord(ctx, ipc.KindLookup, record)
	if err != nil {
		return JobAnswer{}, rbstate.Answer{}, err
	}
	j, err := DecodeJobAnswer(a.Lookup)
	return j, a, err
}

// DecodeJobAnswer decodes the lookup member of a lookup answer strictly: the
// wire rules, and at every level exactly its members, named as the
// specification names them (no other case), each of its type: strings, a job
// reference and a job id that are a string or null, a boolean, an integer,
// and terms that are an object of four strings, never null.
func DecodeJobAnswer(raw []byte) (JobAnswer, error) {
	obj, err := rbjson.Parse(raw)
	if err != nil {
		return JobAnswer{}, fmt.Errorf("%w: the lookup does not parse", ErrReply)
	}
	if err := exactMembers(obj, jobAnswerMembers); err != nil {
		return JobAnswer{}, fmt.Errorf("%w: the lookup %s", ErrReply, err)
	}
	terms, ok := obj["terms"].(map[string]any)
	if !ok {
		return JobAnswer{}, fmt.Errorf("%w: the lookup's terms are not an object", ErrReply)
	}
	if err := exactMembers(terms, termsMembers); err != nil {
		return JobAnswer{}, fmt.Errorf("%w: the lookup's terms %s", ErrReply, err)
	}
	typed := true
	str := func(o map[string]any, name string) string {
		s, ok := o[name].(string)
		typed = typed && ok
		return s
	}
	orNull := func(name string) *string {
		switch v := obj[name].(type) {
		case nil:
			return nil
		case string:
			return &v
		}
		typed = false
		return nil
	}
	j := JobAnswer{
		EnvelopeSHA256: str(obj, "envelope_sha256"), AttemptID: str(obj, "attempt_id"),
		JobRef: orNull("job_ref"), JobID: orNull("job_id"), Vendor: str(obj, "vendor"), KeyLabel: str(obj, "key_label"),
		Terms: rbrecord.ReceiptTerms{URL: str(terms, "url"), PlanTier: str(terms, "plan_tier"),
			Source: str(terms, "source"), DeclaredOn: rbrecord.Date(str(terms, "declared_on"))},
	}
	recorded, ok1 := obj["recorded"].(bool)
	sequence, ok2 := obj["audit_sequence"].(int64)
	if !typed || !ok1 || !ok2 {
		return JobAnswer{}, fmt.Errorf("%w: the lookup's members are not of their types", ErrReply)
	}
	j.Recorded, j.AuditSequence = recorded, sequence
	return j, nil
}

// exactMembers refuses an object whose member names are not exactly names.
func exactMembers(obj map[string]any, names []string) error {
	for _, name := range names {
		if _, ok := obj[name]; !ok {
			return fmt.Errorf("has no %s", name)
		}
	}
	if len(obj) != len(names) {
		return errors.New("has members that are not its own")
	}
	return nil
}

// PageSigner answers the exact bytes of a gate-signed render-receipts/1
// record for the page from sequence from. Only the gate holds the key that
// signs one.
type PageSigner func(from int64) ([]byte, error)

// Ledger is the receipts of one envelope, from the first page's sequence to
// the end of the ledger.
type Ledger struct {
	// From is the first page's sequence.
	From int64
	// Receipts are the receipts in sequence order, each the exact bytes the
	// broker made: Receipts[i] is sequence From+i.
	Receipts []json.RawMessage
	// EnvelopeState is the last page's envelope state, or nil.
	EnvelopeState *string
}

// Receipts sends one gate-signed render-receipts/1 record unchanged and
// answers the page: the broker's history answer, or a *Refusal.
func (c *Client) Receipts(ctx context.Context, record []byte) (rbstate.Answer, error) {
	rep, err := c.Do(ctx, ipc.Request{Kind: ipc.KindReceipts, Record: record})
	if err != nil {
		return rbstate.Answer{}, err
	}
	return Expect(rep, "history")
}

// Ledger reads the receipts from sequence from (1 for the whole ledger) to
// the end of the ledger, one page at a time: sign makes each page's request,
// and the next page starts at the sequence the broker answered. Each page
// must continue the ledger: its sequences follow one another from the page's
// first, one receipt for each, and the next sequence, when more remain,
// follows its last. A page that does not, or a ledger over MaxLedger, is
// ErrLedger. A refusal is a *Refusal; the error of sign is returned as it
// is, with the pages read so far.
func (c *Client) Ledger(ctx context.Context, from int64, sign PageSigner) (Ledger, error) {
	if from < 1 {
		return Ledger{}, fmt.Errorf("%w: the first sequence is %d, not 1 or more", ErrLedger, from)
	}
	l := Ledger{From: from}
	for next := from; ; {
		record, err := sign(next)
		if err != nil {
			return l, err
		}
		a, err := c.Receipts(ctx, record)
		if err != nil {
			return l, err
		}
		if err := continues(a, next); err != nil {
			return l, err
		}
		l.Receipts = append(l.Receipts, a.History...)
		l.EnvelopeState = a.EnvelopeState
		if len(l.Receipts) > MaxLedger {
			return l, fmt.Errorf("%w: over %d receipts", ErrLedger, MaxLedger)
		}
		if a.NextSequence == nil {
			return l, nil
		}
		next = *a.NextSequence
	}
}

// continues checks that a, the page asked from sequence from, continues the
// ledger: one receipt for each returned sequence, the sequences from from
// one after another, each receipt naming its own place's sequence as its
// sequence member, and a next sequence, when set, one after the last.
func continues(a rbstate.Answer, from int64) error {
	if len(a.History) != len(a.Returned) {
		return fmt.Errorf("%w: a page returns %d sequences and %d receipts", ErrLedger, len(a.Returned), len(a.History))
	}
	for i, s := range a.Returned {
		if s != from+int64(i) {
			return fmt.Errorf("%w: a page from sequence %d returns sequence %d in place %d", ErrLedger, from, s, i+1)
		}
		r, err := rbjson.Parse(a.History[i])
		if err != nil {
			return fmt.Errorf("%w: the receipt in place %d of a page does not parse", ErrLedger, i+1)
		}
		if own, ok := r["sequence"].(int64); !ok || own != s {
			return fmt.Errorf("%w: the receipt in place %d of a page from sequence %d is not receipt %d", ErrLedger,
				i+1, from, s)
		}
	}
	if a.NextSequence != nil {
		if len(a.Returned) == 0 || *a.NextSequence != from+int64(len(a.Returned)) {
			return fmt.Errorf("%w: a page from sequence %d with %d receipts goes on at sequence %d", ErrLedger, from,
				len(a.Returned), *a.NextSequence)
		}
	}
	return nil
}
