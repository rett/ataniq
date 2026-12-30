package evidencelink

import (
	"context"
	"encoding/binary"
	"os"
	"sync/atomic"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	strictMarkerV2 byte = 0xe4
	returnMarkerV2 byte = 0xe5
)

// ReserveStrictGateV2 reserves a rendezvous for one offline attempt. Defer
// Close immediately. Follow BindRecipient with SendPeer and Exchange. Only
// the probe-created private pair ever carries measurement frames.
//
// Both sides must select V2 in advance and meet NewGateV1's admission and
// authentication requirements. Trust the authenticated holder and keep its
// side of the gate and rendezvous exclusive. An alias on the probe side can
// disrupt the handoff. Never retry or downgrade. Independently pin a trusted,
// non-forwarding pre-exec probe. Exclude credential forgery, ptrace and any
// means to duplicate or inherit the private descriptors. Kernel identity
// checks cannot establish those properties or prove confinement.
//
// Reserve before holder filtering. The confined probe must still be allowed
// to create an AF_UNIX stream socketpair and pass a descriptor. The holder
// needs pidfs, message credentials and pidfds, and peer credentials and pidfds.
func ReserveStrictGateV2() (*StrictGateReservation, error) {
	return reserveStrictGate(true)
}

// BindRecipientCheckedV2 consumes a V2 reservation like BindRecipient, also
// checking the GID on both kernel proofs. The trusted, bounded check must
// honor its context and authenticate the same process on every call. It runs
// once here and again after the private return proofs, before any frame.
func (r *StrictGateReservation) BindRecipientCheckedV2(ctx context.Context, pid int, pidfd *os.File, uid, gid uint32, check func(context.Context) bool) (*Holder, error) {
	if r == nil || !r.privateReturn || check == nil || gid == ^uint32(0) {
		r.Close()
		return nil, ErrLink
	}
	h, err := r.BindRecipient(pid, pidfd, uid)
	if err != nil {
		return nil, err
	}
	h.recipient.gid, h.recipient.check = gid, check
	if !h.recipient.confirm(ctx) {
		h.Close()
		return nil, ErrLink
	}
	return h, nil
}

func (r *recipient) confirm(ctx context.Context) bool {
	if r.check == nil {
		return r.live()
	}
	if contextError(ctx) != nil || !r.live() {
		return false
	}
	ok := r.check(ctx)
	return r.live() && ok && contextError(ctx) == nil
}

func (r *recipient) credentials(pid, uid, gid uint32) bool {
	return pid == uint32(r.pid) && uid == r.uid && (r.check == nil || gid == r.gid)
}

// NewStrictGateReceiverV2 borrows the authenticated gate once, after
// confinement and the complete all-OK report. Receive returns the probe's
// exclusive measurement endpoint for Serve. Keep the same caller deadline
// across Receive and Serve to bound both together.
func NewStrictGateReceiverV2(gate syscall.Conn) *GateReceiver {
	return &GateReceiver{gate: gate, used: new(atomic.Bool), marker: strictMarkerV2}
}

// Only this goroutine owns the raw pair. Drop the sent half and rendezvous
// immediately after the one sendmsg, even on an ambiguous result.
func returnPrivate(ctx context.Context, rendezvous *os.File) (*os.File, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		rendezvous.Close()
		return nil, ErrLink
	}
	raw, err := rendezvous.SyscallConn()
	var sent bool
	if err == nil {
		err = raw.Control(func(fd uintptr) {
			if contextError(ctx) == nil {
				n, err := unix.SendmsgN(int(fd), []byte{returnMarkerV2}, unix.UnixRights(fds[0]), nil,
					unix.MSG_DONTWAIT|unix.MSG_NOSIGNAL)
				sent = err == nil && n == 1
			}
		})
	}
	sendClose := unix.Close(fds[0])
	linkClose := rendezvous.Close()
	cause := contextError(ctx)
	if cause != nil || err != nil || !sent || sendClose != nil || linkClose != nil {
		unix.Close(fds[1])
		if cause != nil {
			return nil, cause
		}
		return nil, ErrLink
	}
	return os.NewFile(uintptr(fds[1]), "evidence-child"), nil
}

// transact closes the rendezvous before any frame I/O. Until the swap,
// Exchange owns the returned file and must close it if cancellation or
// another Holder copy's Close intervenes.
func (h *Holder) receivePrivate(ctx context.Context) (*os.File, error) {
	var private *os.File
	err := transact(ctx, h.local, func(context.Context) error {
		raw, err := h.local.SyscallConn()
		if err != nil || !h.recipient.live() {
			return ErrLink
		}
		err = raw.Read(func(fd uintptr) bool {
			var again bool
			private, again = h.recipient.readReturn(fd)
			return !again
		})
		if err != nil || private == nil {
			return ErrLink
		}
		return nil
	})
	if err == nil && h.active.CompareAndSwap(h.local, private) {
		return private, nil
	}
	if private != nil {
		private.Close()
	}
	if err != nil {
		return nil, err
	}
	return nil, ErrLink
}

func (r *recipient) readReturn(rendezvous uintptr) (*os.File, bool) {
	var data [2]byte
	control := make([]byte, unix.CmsgSpace(unix.SizeofUcred)+2*unix.CmsgSpace(4))
	n, size, flags, _, err := unix.Recvmsg(int(rendezvous), data[:], control, unix.MSG_DONTWAIT|unix.MSG_CMSG_CLOEXEC)
	if err == unix.EAGAIN && size == 0 {
		return nil, true
	}
	// Take ownership even on truncation, a bad marker or EOF.
	fd := r.takeReturn(control[:size])
	if fd < 0 {
		return nil, false
	}
	if err != nil || flags&(unix.MSG_CTRUNC|unix.MSG_TRUNC) != 0 || n != 1 || data[0] != returnMarkerV2 ||
		!validPeer(uintptr(fd), rendezvous) || !r.createdByProbe(fd) {
		unix.Close(fd)
		return nil, false
	}
	// Refuse queued trailing data across an ancillary barrier. An alias
	// may hold the rendezvous open, so EOF is allowed but not required.
	n, _, err = unix.Recvfrom(int(rendezvous), data[:1], unix.MSG_DONTWAIT)
	if err != unix.EAGAIN && (err != nil || n != 0) {
		unix.Close(fd)
		return nil, false
	}
	// The private stream must still be open and unused. There can be no
	// reply or queued rights before the bootstrap.
	if _, _, err := unix.Recvfrom(fd, data[:1], unix.MSG_DONTWAIT); err != unix.EAGAIN {
		unix.Close(fd)
		return nil, false
	}
	return os.NewFile(uintptr(fd), "evidence-holder"), false
}

// Sender identity alone cannot rule out a socket supplied by another
// process. Linux records both peer identities at socketpair creation.
func (r *recipient) createdByProbe(fd int) bool {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil || !r.credentials(uint32(cred.Pid), cred.Uid, cred.Gid) {
		return false
	}
	pidfd, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_PEERPIDFD)
	if err != nil {
		return false
	}
	same := sameProcess(r.pin, pidfd)
	return unix.Close(pidfd) == nil && same
}

// Consume one kernel-built control buffer. Keep only a single right after
// checking both proofs on this message. Walk even rejected buffers to close
// every installed descriptor, including those in alignment padding.
func (r *recipient) takeReturn(control []byte) int {
	valid := len(control) == unix.CmsgSpace(unix.SizeofUcred)+2*unix.CmsgSpace(4)
	right := -1
	var credentials, process bool
	for len(control) != 0 {
		if len(control) < unix.CmsgLen(0) {
			valid = false
			break
		}
		h, data, rest, err := unix.ParseOneSocketControlMessage(control)
		if err != nil {
			valid = false
			break
		}
		control = rest
		if h.Level != unix.SOL_SOCKET {
			valid = false
			continue
		}
		switch h.Type {
		case unix.SCM_CREDENTIALS:
			valid = valid && !credentials && len(data) == unix.SizeofUcred &&
				r.credentials(binary.NativeEndian.Uint32(data), binary.NativeEndian.Uint32(data[4:]), binary.NativeEndian.Uint32(data[8:]))
			credentials = true
		case unix.SCM_RIGHTS, unix.SCM_PIDFD:
			valid = valid && len(data) == 4
			for len(data) >= 4 {
				fd := int(int32(binary.NativeEndian.Uint32(data)))
				data = data[4:]
				if fd < 0 {
					valid = false
					continue
				}
				if h.Type == unix.SCM_RIGHTS && right == -1 {
					right = fd
					continue
				}
				valid = valid && h.Type == unix.SCM_PIDFD && !process && sameProcess(r.pin, fd)
				process = true
				if unix.Close(fd) != nil {
					valid = false
				}
			}
		default:
			valid = false
		}
	}
	if !valid || !credentials || !process {
		if right >= 0 {
			unix.Close(right)
		}
		return -1
	}
	return right
}
