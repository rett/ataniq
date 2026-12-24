package leaddaemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"

	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/seatauth"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/peercred"
)

// This file is the wire of the daemon's root admin socket (N4 1.4): the home
// gate's frame codec (package frame) with kinds of its own, the bodies of the
// eight operations, the closed set of refusal words, and the one client,
// [AdminCall]. A connection carries the daemon's hello, one request and one
// reply, and ends. No operation starts a lead.

// AdminProtocol is the protocol word of the daemon's hello.
const AdminProtocol = "ataniq.admin/1"

// AdminOp is an operation of the admin socket.
type AdminOp string

// The eight operations. No word holds "start": pairing's first step is
// pair.code.
const (
	AdminBreakGlassList AdminOp = "break-glass.list"
	AdminBreakGlassOpen AdminOp = "break-glass.open"
	AdminPairCode       AdminOp = "pair.code"
	AdminPairStatus     AdminOp = "pair.status"
	AdminPairConfirm    AdminOp = "pair.confirm"
	AdminPairReject     AdminOp = "pair.reject"
	AdminDeskUnlock     AdminOp = "desk.unlock"
	AdminDeskBrakeOff   AdminOp = "desk.brake-off"
)

// The frame kinds of the admin socket: the hello, one per operation, and the
// two replies.
const (
	AdminKindHello   byte = 0x01
	AdminKindOK      byte = 0x80
	AdminKindRefused byte = 0x81
)

// adminKinds is the kind of each operation's request, in the order of
// [AdminOps].
type adminKind struct {
	op   AdminOp
	kind byte
}

var adminKinds = append([]adminKind{
	{AdminBreakGlassList, 0x10},
	{AdminBreakGlassOpen, 0x11},
	{AdminPairCode, 0x20},
	{AdminPairStatus, 0x21},
	{AdminPairConfirm, 0x22},
	{AdminPairReject, 0x23},
	{AdminDeskUnlock, 0x30},
	{AdminDeskBrakeOff, 0x31},
}, devAdminKinds...)

// AdminOps returns this build's root operations, in a fixed order.
func AdminOps() []AdminOp {
	out := make([]AdminOp, 0, len(adminKinds))
	for _, k := range adminKinds {
		out = append(out, k.op)
	}
	return out
}

// AdminOpKind returns the request frame kind of a root operation.
func AdminOpKind(op AdminOp) (byte, bool) {
	for _, k := range adminKinds {
		if k.op == op {
			return k.kind, true
		}
	}
	return 0, false
}

func adminOpOfKind(kind byte) (AdminOp, bool) {
	for _, k := range adminKinds {
		if k.kind == kind {
			return k.op, true
		}
	}
	return "", false
}

// The refusal words of the admin socket, a closed set.
const (
	AdminUnknownOp         = "unknown-op"
	AdminMalformed         = "malformed"
	AdminConnUnknown       = "conn-unknown"
	AdminConnGone          = "conn-gone"
	AdminLocked            = "locked"
	AdminWindowOpen        = "window-open"
	AdminTargetUnknown     = "target-unknown"
	AdminStartNever        = "start-never"
	AdminStopOnly          = "stop-only"
	AdminOpNotBuilt        = "op-not-built"
	AdminMinutes           = "minutes"
	AdminReasonNeeded      = "reason-needed"
	AdminReasonInvalid     = "reason-invalid"
	AdminJournal           = "journal"
	AdminDeskUnknown       = "desk-unknown"
	AdminNotLocked         = "not-locked"
	AdminPairingOpen       = "pairing-open"
	AdminNoPairing         = "no-pairing"
	AdminPairingChanged    = "pairing-changed"
	AdminPairingExpired    = "pairing-expired"
	AdminCredentialInvalid = "credential-invalid"
	AdminOwnerRecovery     = ownerwire.CodeOwnerRecovery
	AdminKeysUnavailable   = "keys-unavailable"
	AdminKeysFull          = "keys-full"
	AdminSeatConfirmNeeded = ownerwire.CodeSeatConfirmNeeded
	AdminNotEnrolled       = "not-enrolled"
	AdminFailed            = "failed"
)

// AdminWords returns the refusal words, in a fixed order.
func AdminWords() []string {
	return append([]string{
		AdminUnknownOp, AdminMalformed, AdminConnUnknown, AdminConnGone, AdminLocked, AdminWindowOpen,
		AdminTargetUnknown, AdminStartNever, AdminStopOnly, AdminOpNotBuilt, AdminMinutes, AdminReasonNeeded, AdminReasonInvalid,
		AdminJournal, AdminDeskUnknown, AdminNotLocked, AdminPairingOpen, AdminNoPairing, AdminPairingChanged,
		AdminPairingExpired, AdminCredentialInvalid, AdminOwnerRecovery, AdminKeysUnavailable, AdminKeysFull, AdminSeatConfirmNeeded, AdminNotEnrolled, AdminFailed,
	}, devAdminWords...)
}

// AdminEmpty is the params of an operation that takes none, and the result of
// one that answers nothing: {}.
type AdminEmpty struct{}

// adminHelloBody is the body of the hello.
type adminHelloBody struct {
	Protocol string `json:"protocol"`
}

// adminRefusal is the body of a refused reply.
type adminRefusal struct {
	CredentialUncertain bool   `json:"credential_uncertain,omitempty"`
	Code                string `json:"code"`
}

// AdminTarget is a lead at its launch.
type AdminTarget struct {
	Target string `json:"target"`
	Launch string `json:"launch"`
}

// AdminConn is one live control connection of break-glass.list.
type AdminConn struct {
	// Conn is the first 16 hex digits of the connection's hash.
	Conn      string `json:"conn"`
	Principal string `json:"principal"`
	Account   string `json:"account"`
	// OpenedAt is when the connection opened, a record time (UTC).
	OpenedAt   string `json:"opened_at"`
	Window     bool   `json:"window"`
	BreakGlass bool   `json:"break_glass"`
	Pending    bool   `json:"pending"`
	Locked     bool   `json:"locked"`
	// Targets are the principal's current directory rows that have a
	// launch.
	Targets []AdminTarget `json:"targets"`
}

// AdminList is the result of break-glass.list.
type AdminList struct {
	Conns  []AdminConn `json:"conns"`
	SeatUp bool        `json:"seat_up"`
}

// AdminOpenParams is the params of break-glass.open.
type AdminOpenParams struct {
	// Conn is a connection's short form from the list.
	Conn    string   `json:"conn"`
	Targets []string `json:"targets"`
	Ops     []string `json:"ops"`
	Minutes int      `json:"minutes"`
	// Reason is root's reason, or "".
	Reason string `json:"reason"`
}

// AdminOpened is the result of break-glass.open: the full record.
type AdminOpened struct {
	Principal    string        `json:"principal"`
	Account      string        `json:"account"`
	Conn         string        `json:"conn"`
	ConnHash     string        `json:"conn_hash"`
	WindowEpoch  frame.Counter `json:"window_epoch"`
	Targets      []AdminTarget `json:"targets"`
	Ops          []string      `json:"ops"`
	OpenedAt     string        `json:"opened_at"`
	ClosesAt     string        `json:"closes_at"`
	Reason       string        `json:"reason"`
	SeatUp       bool          `json:"seat_up"`
	NoticeQueued bool          `json:"notice_queued"`
}

// AdminPairCodeParams is the params of pair.code.
type AdminPairCodeParams struct {
	Replace bool `json:"replace"`
	Add     bool `json:"add,omitempty"`
}

// AdminPairCodeResult is the result of pair.code. The code is in this reply
// and nowhere else.
type AdminPairCodeResult struct {
	Code      string `json:"code"`
	ExpiresAt string `json:"expires_at"`
}

// AdminPendingParams is the params of pair.confirm and pair.reject.
type AdminPendingParams struct {
	PendingID string `json:"pending_id"`
}

// AdminPairState is the result of pair.status: the status of the pairing as
// the seat's authentication gives it (ownerwire.PairStatus), named here so
// that root's command reads it through this package. It never holds the
// code.
type AdminPairState = ownerwire.PairStatus

// The phases of an [AdminPairState].
const (
	AdminPhaseNone    = ownerwire.PairNone
	AdminPhaseWaiting = ownerwire.PairWaiting
	AdminPhasePending = ownerwire.PairPending
	AdminPhaseExpired = ownerwire.PairExpired
	AdminPhaseCard    = seatauth.PairCard
)

// AdminPaired is the result of pair.confirm. A nonempty Card means the
// credential still needs the seat's approval. Code is that card's short code.
type AdminPaired struct {
	ID    string `json:"id"`
	Words string `json:"words"`
	Kind  string `json:"kind"`
	Card  string `json:"card,omitempty"`
	Code  string `json:"code,omitempty"`
}

// AdminDeskParams is the params of desk.unlock and desk.brake-off.
type AdminDeskParams struct {
	Account string `json:"account"`
}

// adminBodyMax is the longest body of a frame of the admin socket.
const adminBodyMax = frame.MaxFrame - 2

// AdminHello returns the bytes of the daemon's hello frame, which it sends
// with its own credentials.
func AdminHello() []byte {
	body, err := frame.Marshal(adminHelloBody{Protocol: AdminProtocol}, adminBodyMax)
	if err != nil {
		panic(err)
	}
	var b bytes.Buffer
	if err := frame.Write(&b, AdminKindHello, body, frame.MaxFrame); err != nil {
		panic(err)
	}
	return b.Bytes()
}

// ErrAdminProtocol is a hello or a reply that is not the admin protocol's:
// another sender, no credentials, other bytes, or a word out of the set.
var ErrAdminProtocol = errors.New("admin: not the daemon's admin protocol")

// AdminRefusedError is a reply that refused the request with a word of the
// closed set.
type AdminRefusedError struct {
	Word                string
	CredentialUncertain bool
}

func (e *AdminRefusedError) Error() string { return "admin: refused: " + e.Word }

// AdminHelloReader reads exactly n bytes of a connection with the
// credentials of their sender, as [peercred.ReadCredentialed] does.
type AdminHelloReader func(c net.Conn, n int) ([]byte, peercred.Sender, error)

// adminCallTimeout bounds a call that has no deadline of its own.
const adminCallTimeout = 30 * time.Second

// AdminCall is the one client of the admin socket. It reads the daemon's
// hello with its sender's credentials (readHello; peercred.ReadCredentialed on
// a real connection, dialled with SO_PASSCRED on): the sender must be
// daemonUID, which is not root, and the bytes exactly the hello. It then
// writes one request of op with params and reads one reply. An ok reply is
// decoded strictly into result; a refused one is an [*AdminRefusedError]
// with its word. A hello or reply that is not the protocol's is
// [ErrAdminProtocol]. The context's deadline, or 30 seconds, bounds the
// call, and the context's end interrupts it.
func AdminCall(ctx context.Context, conn net.Conn, op AdminOp, params, result any, readHello AdminHelloReader, daemonUID uint32) error {
	kind, ok := AdminOpKind(op)
	if !ok {
		return fmt.Errorf("admin: unknown operation %q", op)
	}
	if readHello == nil {
		return errors.New("admin: no hello reader")
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(adminCallTimeout)
	}
	conn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()

	hello := AdminHello()
	got, sender, err := readHello(conn, len(hello))
	switch {
	case err != nil && ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, peercred.ErrNoSenderCredentials):
		return fmt.Errorf("%w: the hello came without its sender's credentials", ErrAdminProtocol)
	case err != nil:
		return fmt.Errorf("%w: no hello: %v", ErrAdminProtocol, err)
	case sender.UID == 0:
		return fmt.Errorf("%w: the hello came from root, not the daemon", ErrAdminProtocol)
	case sender.UID != daemonUID:
		return fmt.Errorf("%w: the hello came from UID %d, not the daemon's %d", ErrAdminProtocol, sender.UID, daemonUID)
	case !bytes.Equal(got, hello):
		return fmt.Errorf("%w: the hello is not the admin protocol's", ErrAdminProtocol)
	}
	if err := frame.WriteValue(conn, kind, params, frame.MaxFrame); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("admin: the request could not be written: %w", err)
	}
	f, err := frame.Read(conn, frame.MaxLarge)
	switch {
	case err != nil && ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		return fmt.Errorf("%w: no reply: %v", ErrAdminProtocol, err)
	}
	switch f.Kind {
	case AdminKindOK:
		if err := frame.Unmarshal(f.Body, result, frame.MaxLarge); err != nil {
			return fmt.Errorf("%w: the reply does not decode: %v", ErrAdminProtocol, err)
		}
		return nil
	case AdminKindRefused:
		var r adminRefusal
		if err := frame.Unmarshal(f.Body, &r, adminBodyMax); err != nil || !slices.Contains(AdminWords(), r.Code) {
			return fmt.Errorf("%w: the refusal is not one of the words", ErrAdminProtocol)
		}
		if r.CredentialUncertain && (op != AdminPairConfirm || r.Code != AdminOwnerRecovery) {
			return fmt.Errorf("%w: unexpected uncertain credential", ErrAdminProtocol)
		}
		return &AdminRefusedError{Word: r.Code, CredentialUncertain: r.CredentialUncertain}
	}
	return fmt.Errorf("%w: a reply of kind %#02x", ErrAdminProtocol, f.Kind)
}
