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
	strictMarkerV1 byte = 0xe2
	receiptV1      byte = 0xe3
)

type recipient struct {
	pin *os.File
	pid int
	uid uint32
	// Only set together by BindRecipientCheckedV2.
	gid   uint32
	check func(context.Context) bool
}

// StrictGateReservation owns an armed pair for one attempt. Copies share
// ownership. Exactly one BindRecipient or Close can claim the pair.
type StrictGateReservation struct {
	pending       *atomic.Pointer[socketPair]
	privateReturn bool
}

// ReserveStrictGateV1 creates and arms the private pair before the holder
// filter denies socketpair. Defer Close immediately. After the final probe
// identity is known, call BindRecipient once. Never fall back to NewGateV1.
//
// All NewGateV1 prerequisites still apply. Trusted exclusive gate inheritance
// is essential. A receipt identifies a writer and assumes no privilege to
// forge credentials. It cannot exclude other readers or later forwarding.
// The fresh private pair binds the receipt to this attempt.
func ReserveStrictGateV1() (*StrictGateReservation, error) {
	return reserveStrictGate(false)
}

func reserveStrictGate(privateReturn bool) (*StrictGateReservation, error) {
	pair, err := newSocketPair()
	if err != nil {
		return nil, err
	}
	if !receiptOptions(int(pair.local.Fd()), 1) {
		pair.close()
		return nil, ErrLink
	}
	r := &StrictGateReservation{pending: new(atomic.Pointer[socketPair]), privateReturn: privateReturn}
	r.pending.Store(pair)
	return r, nil
}

func (r *StrictGateReservation) take() *socketPair {
	if r == nil || r.pending == nil {
		return nil
	}
	return r.pending.Swap(nil)
}

// Close abandons an unclaimed pair. If BindRecipient wins the race it
// owns cleanup, including on failure. Close the returned Holder separately.
func (r *StrictGateReservation) Close() {
	if pair := r.take(); pair != nil {
		pair.close()
	}
}

// BindRecipient consumes the reservation even on invalid input. Supply an
// independently authenticated live probe PID, process pidfd and UID in the
// holder's namespaces. The pidfd is borrowed only during this call.
// On success defer Holder.Close, then use SendPeer followed by Exchange,
// with the matching version of NewStrictGateReceiver in the probe.
func (r *StrictGateReservation) BindRecipient(pid int, pidfd *os.File, uid uint32) (*Holder, error) {
	pair := r.take()
	if pair == nil {
		return nil, ErrLink
	}
	pin := pinRecipient(pid, pidfd, uid)
	if pin == nil {
		pair.close()
		return nil, ErrLink
	}
	h := pair.holder(awaitingSend, pin)
	if r.privateReturn {
		h.active = new(atomic.Pointer[os.File])
		h.active.Store(h.local)
	}
	return h, nil
}

// NewStrictGateV1 combines ReserveStrictGateV1 and BindRecipient when the
// independently authenticated probe is already known before filtering.
func NewStrictGateV1(pid int, pidfd *os.File, uid uint32) (*Holder, error) {
	r, err := ReserveStrictGateV1()
	if err != nil {
		return nil, err
	}
	return r.BindRecipient(pid, pidfd, uid)
}

func pinRecipient(pid int, pidfd *os.File, uid uint32) *recipient {
	if pid <= 0 || int(int32(pid)) != pid || pid == os.Getpid() || pidfd == nil || uid == ^uint32(0) {
		return nil
	}
	// Retain our own handle only if it names the same live kernel object.
	// PID reuse between authentication and pidfd_open must fail closed.
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return nil
	}
	if !sameProcess(pidfd, fd) {
		unix.Close(fd)
		return nil
	}
	return &recipient{pin: os.NewFile(uintptr(fd), "evidence-probe"), pid: pid, uid: uid}
}

func receiptOptions(fd, value int) bool {
	return unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_PASSCRED, value) == nil &&
		unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_PASSPIDFD, value) == nil
}

// NewStrictGateReceiverV1 has NewGateReceiverV1's prerequisites. Receive
// sends one receipt on the validated private endpoint before returning it.
// The same probe must retain exclusive ownership through Serve.
func NewStrictGateReceiverV1(gate syscall.Conn) *GateReceiver {
	return &GateReceiver{gate: gate, used: new(atomic.Bool), marker: strictMarkerV1}
}

func sendReceipt(ctx context.Context, peer *os.File) error {
	raw, err := peer.SyscallConn()
	if err != nil {
		return ErrLink
	}
	var sent bool
	err = raw.Control(func(fd uintptr) {
		if contextError(ctx) == nil {
			n, err := unix.SendmsgN(int(fd), []byte{receiptV1}, nil, nil, unix.MSG_DONTWAIT|unix.MSG_NOSIGNAL)
			sent = err == nil && n == 1
		}
	})
	if cause := contextError(ctx); cause != nil {
		return cause
	}
	if err != nil || !sent {
		return ErrLink
	}
	return nil
}

// Zero-time poll catches exit even before reap. The caller keeps fd stable
// throughout the check. Only the poll can repeat if a signal interrupts it.
func alive(fd int) bool {
	return aliveWith(fd, unix.Poll)
}

func aliveWith(fd int, poll func([]unix.PollFd, int) (int, error)) bool {
	// Poll silently ignores negative descriptors.
	if fd < 0 || int(int32(fd)) != fd {
		return false
	}
	const maxAttempts = 4
	for range maxAttempts {
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, err := poll(fds, 0)
		if fds[0].Revents != 0 || n > 0 {
			return false
		}
		if err != unix.EINTR {
			return err == nil && n == 0
		}
	}
	return false
}

func (r *recipient) live() bool {
	raw, err := r.pin.SyscallConn()
	var ok bool
	return err == nil && raw.Control(func(fd uintptr) { ok = alive(int(fd)) }) == nil && ok
}

// other is exclusively owned by the caller for the duration of this check.
// Control keeps the pin from being closed and recycled under us. Older
// anonymous-inode pidfds can share device and inode across processes.
func sameProcess(pin *os.File, other int) bool {
	raw, err := pin.SyscallConn()
	if err != nil {
		return false
	}
	var same bool
	err = raw.Control(func(fd uintptr) {
		var fs unix.Statfs_t
		var a, b unix.Stat_t
		same = int(fd) != other && alive(int(fd)) &&
			unix.Fstatfs(int(fd), &fs) == nil && fs.Type == unix.PID_FS_MAGIC &&
			unix.Fstat(int(fd), &a) == nil && unix.Fstat(other, &b) == nil &&
			a.Dev == b.Dev && a.Ino == b.Ino && alive(other) && alive(int(fd))
	})
	return err == nil && same
}

// prove runs inside transact. RawConn.Read waits through the file poller
// so the exchange deadline, cancellation and Close interrupt a silent peer.
func (r *recipient) prove(local *os.File) bool {
	raw, err := local.SyscallConn()
	if err != nil || !r.live() {
		return false
	}
	var data [2]byte
	control := make([]byte, unix.CmsgSpace(unix.SizeofUcred)+unix.CmsgSpace(4))
	var proved bool
	err = raw.Read(func(fd uintptr) bool {
		n, size, flags, _, err := unix.Recvmsg(int(fd), data[:], control, unix.MSG_DONTWAIT|unix.MSG_CMSG_CLOEXEC)
		if err == unix.EAGAIN && size == 0 {
			return false
		}
		// Always consume installed descriptors, even on truncation or EOF.
		valid := r.checkControl(control[:size])
		if !valid || err != nil || flags&(unix.MSG_CTRUNC|unix.MSG_TRUNC) != 0 || n != 1 || data[0] != receiptV1 {
			return true
		}
		// There can be no reply yet. Refuse queued bytes across a control
		// barrier or a half-close. recvfrom discards any further rights.
		_, _, err = unix.Recvfrom(int(fd), data[:1], unix.MSG_DONTWAIT)
		proved = err == unix.EAGAIN && receiptOptions(int(fd), 0)
		return true
	})
	return err == nil && proved && r.live()
}

// Linux builds the control headers and discards descriptors beyond the
// buffer. Close every delivered right, including those in alignment space.
func (r *recipient) checkControl(control []byte) bool {
	valid := len(control) == unix.CmsgSpace(unix.SizeofUcred)+unix.CmsgSpace(4)
	var credentials, process bool
	for len(control) != 0 {
		if len(control) < unix.CmsgLen(0) {
			return false
		}
		h, data, rest, err := unix.ParseOneSocketControlMessage(control)
		if err != nil {
			return false
		}
		control = rest
		if h.Level != unix.SOL_SOCKET {
			valid = false
			continue
		}
		switch h.Type {
		case unix.SCM_CREDENTIALS:
			valid = valid && !credentials && len(data) == unix.SizeofUcred &&
				binary.NativeEndian.Uint32(data) == uint32(r.pid) &&
				binary.NativeEndian.Uint32(data[4:]) == r.uid
			credentials = true
		case unix.SCM_PIDFD, unix.SCM_RIGHTS:
			valid = valid && !process && h.Type == unix.SCM_PIDFD && len(data) == 4
			for len(data) >= 4 {
				fd := int(int32(binary.NativeEndian.Uint32(data)))
				valid = valid && fd >= 0 && sameProcess(r.pin, fd)
				if fd >= 0 && unix.Close(fd) != nil {
					valid = false
				}
				data = data[4:]
			}
			process = true
		default:
			valid = false
		}
	}
	return valid && credentials && process
}
